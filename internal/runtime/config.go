// Package runtime handles runtime configuration parsing from HCL files and environment setup for agent execution.
package runtime

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/ateam/defaults"
	"github.com/ateam/internal/config"
	"github.com/ateam/internal/container"
	"github.com/ateam/internal/display"
	"github.com/ateam/internal/sandboxpolicy"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// Config is the configuration merged from every ateam.hcl layer: the
// agent, container and profile blocks plus the project settings.
type Config struct {
	Agents     map[string]AgentConfig
	Containers map[string]ContainerConfig
	// VMs are the `vm` blocks, by name: the definitions of VMs.
	VMs      map[string]VMConfig
	Profiles map[string]ProfileConfig
	// Filters holds the named filters (filter blocks, filters/ files), name
	// -> text in the shared filter syntax: what a `use NAME` line inside a
	// profile's read_filter or write_filter names.
	Filters  map[string]string
	Settings config.Config
	// walks holds the folder listings read to expand wildcard rules: one
	// configuration is loaded per launch, so everything that builds a
	// policy for it shares them.
	walks *sandboxpolicy.Walks

	// SandboxDetection toggles auto-detection of an outer sandbox
	// (fence, firejail, macOS Seatbelt, Linux bwrap-style). nil = use
	// the embedded default. Set via top-level scalar in runtime.hcl
	// (`sandbox_detection = true|false`). The last file in the load
	// order to set it explicitly wins. See
	// container.SandboxDetectionEnabled for the default and rationale.
	SandboxDetection *bool

	// DockerDetection toggles auto-detection of /.dockerenv and
	// /run/.containerenv. Same shape as SandboxDetection. See
	// container.DockerDetectionEnabled for the default and rationale.
	DockerDetection *bool

	// ExpensiveOutputPerMTok is the output price (USD per million tokens)
	// above which a pinned model draws a warning. nil = not set anywhere;
	// 0 or negative disables the warning. Top-level scalar
	// `expensive_output_per_mtok`, last file to set it wins.
	ExpensiveOutputPerMTok *float64

	// PricingAsOf is the date (YYYY-MM-DD) the pricing tables were last
	// refreshed; top-level scalar `pricing_as_of`, last file to set it wins.
	PricingAsOf string

	// Layers lists every runtime.hcl source consulted by Load, lowest
	// precedence first, including files that did not exist.
	Layers []Layer

	// Sources records, per block attribute, every layer that set it, in
	// load order. Keys are "<block>.<name>.<attr>", e.g. "agent.claude.model",
	// "agent.claude.env.CLAUDECODE", "profile.default.agent". The last
	// contribution is the effective value. Values inherited through
	// `base` are recorded with the base agent as the layer.
	Sources map[string][]Contribution

	// adds accumulates the *_prepend / *_append written for a list
	// attribute across layers, keyed like Sources ("agent.claude.args"),
	// until Load folds them into the list.
	adds map[string]*listAdditions
}

// listAdditions is what the layers added around one list attribute.
type listAdditions struct {
	prepend []string // nearest layer first
	append  []string // in layer order
}

// Layer is one runtime.hcl source in load order.
type Layer struct {
	Label string // "built-in" or the file path
	Found bool   // false when the file does not exist
}

// Contribution is what one layer set for one block attribute.
type Contribution struct {
	Layer string // Layer.Label, or `agent "<name>" (base)` for inherited values
	Value string // attribute value rendered for display
	File  string // Layer.Label of the file holding the attribute; for inherited values, the base agent's file
	Line  int    // 1-based line of the attribute (or block header) in File; 0 when unknown
}

// Source returns the effective contribution for a Sources key.
func (c *Config) Source(key string) (Contribution, bool) {
	chain := c.Sources[key]
	if len(chain) == 0 {
		return Contribution{}, false
	}
	return chain[len(chain)-1], true
}

// BuiltinLayer is the label of the embedded defaults layer.
const BuiltinLayer = "built-in"

type AgentConfig struct {
	Name             string
	Base             string // inherit unset fields from this agent
	Command          string
	Args             []string
	Model            string
	Effort           string            // reasoning effort, passed verbatim to the agent CLI
	MaxBudgetUSD     string            // per-agent USD spend cap (claude native; codex unsupported)
	Type             string            // "builtin" for mock, "codex", or "" for claude
	StartTimeout     string            // codex-tmux duration string, e.g. "15s"
	BusyTimeout      string            // codex-tmux duration string, e.g. "20m"
	QuiescenceWindow string            // codex-tmux duration string, e.g. "2s"
	TmuxWidth        int               // codex-tmux pane width
	TmuxHeight       int               // codex-tmux pane height
	Env              map[string]string // env vars to set (empty string = unset from parent)
	Sandbox          string            // inline JSON settings template
	Settings         string            // claude: plain settings JSON, passed under the sandbox settings
	RWPaths          []string          // additional read-write paths merged into sandbox allowWrite
	ROPaths          []string          // additional read-only paths merged into sandbox additionalDirectories
	DeniedPaths      []string          // paths merged into sandbox denyWrite
	ConfigDir        string            // sets CLAUDE_CONFIG_DIR; only from an attended / unattended block; relative paths resolve from .ateam/
	Pricing          *AgentPricing     // cost estimation config (nil = no pricing)
	RequiredEnv      []string          // env var names that must be set; "A|B" means at least one of A or B
	ModelPattern     string            // regexp a model id must match when it is not in the pricing table; empty = no check
	ModelDocs        string            // URL of the provider's model list, shown when a model fails the check

	// InsideContainer / OutsideContainer hold the attributes that replace
	// the ones above when the run is inside a container (ateam itself runs
	// in one, or the profile launches one) or on the host. ForContext
	// applies the right one and records which in Context.
	InsideContainer  AgentOverlay
	OutsideContainer AgentOverlay
	Context          string // "inside_container" or "outside_container" once ForContext applied a block; "" before

	// Attended / Unattended hold the attributes for an attended launch
	// (ateam chat, shell, run, and what runs inside them) or an unattended
	// run: config_dir, sandbox, settings. ForMode applies one, before the
	// context block, and records which in Mode.
	Attended   AgentOverlay
	Unattended AgentOverlay
	Mode       string // ModeAttended or ModeUnattended once ForMode applied a block; "" before
}

// AgentOverlay is the body of an inside_container / outside_container
// block: the agent attributes that may differ by context. Which fields a
// block sets is known from Config.Sources.
type AgentOverlay struct {
	Args         []string
	ArgsPrepend  []string // folded *_prepend / *_append, wrapped around the agent's args
	ArgsAppend   []string
	Env          map[string]string
	Sandbox      string
	Settings     string
	ConfigDir    string
	Model        string
	Effort       string
	MaxBudgetUSD string
}

// TypeName is the agent type with the claude default applied.
func (ac *AgentConfig) TypeName() string {
	if ac.Type == "" {
		return "claude"
	}
	return ac.Type
}

type AgentPricing struct {
	DefaultModel   string
	SuggestedModel string // the model `ateam setup --model` proposes: the tier below the top, current generation
	Models         map[string]ModelPricing
}

type ModelPricing struct {
	InputPerMTok       float64
	CachedInputPerMTok float64
	OutputPerMTok      float64
}

// ContainerTypeNono runs the command under nono (https://nono.sh), an
// OS-level sandbox, with a profile rendered from the ateam profile.
const ContainerTypeNono = "nono"

// ContainerTypeFence runs the command under ateam-fence: fence
// (https://github.com/fencesandbox/fence), an OS-level sandbox embedded in
// ateam as a library, with a configuration rendered from the ateam profile.
const ContainerTypeFence = "ateam-fence"

// IsSandboxBackend reports whether a container type is an OS-level sandbox
// on this host, which enforces the file and network rules of a profile.
func IsSandboxBackend(containerType string) bool {
	return containerType == ContainerTypeNono || containerType == ContainerTypeFence
}

// The questions launch code asks of a container configuration. A nil
// configuration, like type "none" or no type, is no container.

// Launches reports whether a run starts something around the agent: a
// container or a sandbox. The agent then runs as "inside a container".
func (c *ContainerConfig) Launches() bool {
	if c == nil {
		return false
	}
	switch c.Type {
	case "docker", "docker-exec", ContainerTypeNono, ContainerTypeFence:
		return true
	}
	return false
}

// EnforcesPolicy reports whether the container applies the file and
// network rules of a profile: only a sandbox backend does.
func (c *ContainerConfig) EnforcesPolicy() bool {
	return c != nil && IsSandboxBackend(c.Type)
}

// RunsOnHost reports whether the agent runs with this host's files, paths
// and login: without a container, or under a sandbox backend. Otherwise it
// runs in an image of its own, which needs its credentials up front and
// its paths translated.
func (c *ContainerConfig) RunsOnHost() bool {
	return !c.Launches() || c.EnforcesPolicy()
}

type ContainerConfig struct {
	Name            string
	Type            string   // "none", "docker", "docker-exec", "nono", "ateam-fence"
	Dockerfile      string   // docker: relative to .ateam/ dir
	DockerContainer string   // docker-exec: name of user-managed container
	ExecTemplate    string   // docker-exec: custom exec command (default: "docker exec {{CONTAINER}} {{CMD}}")
	ForwardEnv      []string // env var names to forward from host into container
	ExtraVolumes    []string // additional volume mounts, e.g. "../data:/data:ro"
	Precheck        []string // docker/docker-exec: precheck command, e.g. ["sh", "precheck.sh"] or ["make", "restart"]
	CopyAteam       bool     // docker-exec: copy ateam binary into container via docker cp
	Strict          bool     // ateam-fence: a rule the backend does not enforce here is an error, not a warning
}

type ProfileConfig struct {
	Name               string
	Agent              string   // references AgentConfig name
	Container          string   // references ContainerConfig name
	AgentExtraArgs     []string // appended to AgentExecutor.ExtraArgs
	ContainerExtraArgs []string // reserved for container launch args
	Model              string   // pins for the run; they win over the agent's own
	Effort             string
	MaxBudgetUSD       string

	// Use names the profiles merged into this one, in order. After Load,
	// every other field already holds the composed result (see compose).
	Use []string
	// ReadFilter and WriteFilter are the profile's own filters, in version
	// 2 of the shared filter syntax: an include of the read filter is
	// readable and an exclude is not; an include of the write filter is
	// writable and an exclude is not writable. The filters of the profiles
	// it uses are not merged in here: the filter library combines them,
	// see sandboxpolicy.Filters.
	ReadFilter  string
	WriteFilter string
	// FilterUses names the profiles whose filters a launch of this profile
	// uses: the profile itself when it is declared, the profiles composed
	// for a launch otherwise.
	FilterUses []string
	// FilterAgent names the profile of the agent the launch runs
	// ("agent/claude"), "" before the profile is resolved or without such a
	// profile. Its filters are used once, above the ones of FilterUses: so
	// its override lines reach them. FilterAgentAdded: ateam adds it, also
	// when no profile names it (an attended agent, an unattended run).
	FilterAgent      string
	FilterAgentAdded bool
	// beforeAgent holds the hosts of the profile before ateam added its
	// agent's, nil when it did not: what a VM's `current` is.
	beforeAgent *ProfileConfig
	// AgentConfigDir is the config dir of that agent in this launch,
	// absolute: what its profile names {{agent.config_dir}}. "" for the
	// CLI's own.
	AgentConfigDir string
	// WildcardMaxPaths and WildcardMaxEntries are the limits of the
	// expansion of wildcard rules at a launch: the paths they may produce
	// and the entries the walk may visit. 0: the defaults
	// (sandboxpolicy.DefaultMaxPaths, DefaultMaxEntries).
	WildcardMaxPaths   int
	WildcardMaxEntries int
	// BackendDefaults marks the profile's own filters as a description of
	// what a sandbox does on its own, with where they were taken from:
	// "SOFTWARE VERSION SYSTEM" ("nono 0.82.0 darwin"). See
	// sandboxpolicy.BackendStamp. Not merged through `use`.
	BackendDefaults string
	// Extra holds the paths a launch adds on top of the filters: the
	// command line's --read, --write and --exclude, and what an unattended
	// run needs.
	Extra []sandboxpolicy.LaunchRule
	// hasFilters: the profile or one it uses has a filter with a rule.
	hasFilters bool
	// Domains lists what is reachable: hosts, "localhost" or
	// "localhost:PORT"; none closes the network under a sandbox backend.
	// DenyDomains lists hosts refused even when a Domains entry covers them.
	Domains     []string
	DenyDomains []string
	// Listen lists the ports the command serves on for others to reach:
	// "PORT" or "127.0.0.1:PORT" (this machine only), "0.0.0.0:PORT".
	Listen []string
	// Services lists the groups of macOS system services the command may
	// reach ("clipboard"): sandboxpolicy.ServiceGroups.
	Services []string
	// Sysctls lists the macOS system values the command may read besides
	// those a backend gives on its own: a name, or a prefix ending in "*".
	Sysctls []string
	// SystemInfo lists the kinds of macOS system information the command
	// may ask the kernel for ("vfs.disk-space"), or "*".
	SystemInfo []string
	// Sockets lists the Unix sockets the command may connect to, by path
	// ("~/.colima/default/docker.sock"). A read rule shows a socket; only
	// an entry here lets the command connect to it.
	Sockets []string
	// Env lists variables set in the command's environment, "NAME=VALUE";
	// a value starting with "~/" is under the home. The last entry of a
	// name wins.
	Env []string
	// OutsideCommands lists the command lines a sandboxed command may have
	// run with no sandbox, through ateam's command broker: "COMMAND", or
	// "ASKED => COMMAND" (internal/broker).
	OutsideCommands []string
	// AteamFiles is "open" to let the command reach ateam's own files (its
	// user directory and the project's .ateam), which a sandbox closes by
	// default: for a command that runs ateam itself. "" or "closed" otherwise.
	AteamFiles string
	// OS is the system the profile is for, "macos" or "linux"; "" for any.
	// Used by a profile on another system, it gives nothing; selected on
	// another system, it is an error. It is not passed on through use.
	OS string
	// LeftOut names the profiles its use left out, with those its used
	// profiles left out: they are for another system.
	LeftOut []string
	// Unusable is why the profile is refused when it is used, though it
	// loads: it uses a name that became two profiles.
	Unusable string
	// VMs are the profile's `vm "NAME" {}` blocks: the launch gets, for
	// its folder, the VM of each definition named, with the block's
	// mounts and hosts on top of the definition's.
	VMs []ProfileVM
	// gone says what the profile wrote that is no longer read, and what
	// to write instead.
	gone    string
	Command []string // saved command for `ateam run`

	// From records which profile each composed value came from: the
	// attribute name for scalars ("agent"), originKey for list entries.
	From map[string]string
}

// HasPolicy reports whether the profile restricts or grants file or
// network access, which only a sandbox backend can enforce.
func (p *ProfileConfig) HasPolicy() bool {
	return p.hasFilters || len(p.Extra)+len(p.Domains)+len(p.DenyDomains)+len(p.Listen)+len(p.Services)+len(p.Sysctls)+len(p.SystemInfo)+len(p.Sockets)+len(p.Env) > 0 || p.AteamFiles != "" || len(p.VMs) > 0
}

// FilterRules counts the rule lines of the profile's own filters.
func (p *ProfileConfig) FilterRules() int {
	n := 0
	for _, line := range strings.Split(p.ReadFilter+"\n"+p.WriteFilter, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			n++
		}
	}
	return n
}

// Walks returns the folder listings the configuration reads wildcard
// rules against; UseWalks makes it share another configuration's, when one
// command loads the configuration twice for one launch.
func (c *Config) Walks() *sandboxpolicy.Walks { return c.walks }

func (c *Config) UseWalks(walks *sandboxpolicy.Walks) { c.walks = walks }

// FilterSource returns the filters of the configuration: the named ones,
// and per profile its own two with the profiles it uses.
func (c *Config) FilterSource() sandboxpolicy.Filters {
	profiles := make(map[string]sandboxpolicy.ProfileFilters, len(c.Profiles))
	for name, p := range c.Profiles {
		builtin := true
		for _, attr := range []string{"read_filter", "write_filter"} {
			if src, ok := c.Source("profile." + name + "." + attr); ok && src.Layer != BuiltinLayer {
				builtin = false
			}
		}
		profiles[name] = sandboxpolicy.ProfileFilters{Read: p.ReadFilter, Write: p.WriteFilter, Use: p.Use, Backend: p.BackendDefaults, Builtin: builtin}
	}
	return sandboxpolicy.Filters{Named: c.Filters, Profiles: profiles, Walks: c.walks}
}

// hclFile is the HCL schema for ateam.hcl.
type hclFile struct {
	SandboxDetection *bool               `hcl:"sandbox_detection,optional"`
	DockerDetection  *bool               `hcl:"docker_detection,optional"`
	ExpensiveOutput  *float64            `hcl:"expensive_output_per_mtok,optional"`
	PricingAsOf      string              `hcl:"pricing_as_of,optional"`
	Agents           []hclAgent          `hcl:"agent,block"`
	Containers       []hclContainer      `hcl:"container,block"`
	VMs              []hclVM             `hcl:"vm,block"`
	Profiles         []hclProfile        `hcl:"profile,block"`
	Filters          []hclFilter         `hcl:"filter,block"`
	Projects         []hclProject        `hcl:"project,block"`
	Roles            []hclRole           `hcl:"role,block"`
	Supervisors      []hclSupervisor     `hcl:"supervisor,block"`
	SandboxExtras    []hclSandboxExtra   `hcl:"sandbox_extra,block"`
	ContainerExtras  []hclContainerExtra `hcl:"container_extra,block"`
	Remain           hcl.Body            `hcl:",remain"`
}

type hclAgent struct {
	DefRange         hcl.Range         `hcl:",def_range"`
	Name             string            `hcl:"name,label"`
	Body             hcl.Body          `hcl:",body"`
	Base             string            `hcl:"base,optional"`
	Command          string            `hcl:"command,optional"`
	Args             []string          `hcl:"args,optional"`
	Model            string            `hcl:"model,optional"`
	Effort           string            `hcl:"effort,optional"`
	MaxBudgetUSD     string            `hcl:"max_budget_usd,optional"`
	Type             string            `hcl:"type,optional"`
	StartTimeout     string            `hcl:"start_timeout,optional"`
	BusyTimeout      string            `hcl:"busy_timeout,optional"`
	QuiescenceWindow string            `hcl:"quiescence_window,optional"`
	TmuxWidth        int               `hcl:"tmux_width,optional"`
	TmuxHeight       int               `hcl:"tmux_height,optional"`
	Env              map[string]string `hcl:"env,optional"`
	Sandbox          string            `hcl:"sandbox,optional"`
	Settings         string            `hcl:"settings,optional"`
	RWPaths          []string          `hcl:"rw_paths,optional"`
	ROPaths          []string          `hcl:"ro_paths,optional"`
	DeniedPaths      []string          `hcl:"denied_paths,optional"`
	ConfigDir        string            `hcl:"config_dir,optional"` // refused at load: config_dir is a mode block's
	RequiredEnv      []string          `hcl:"required_env,optional"`
	ModelPattern     string            `hcl:"model_pattern,optional"`
	ModelDocs        string            `hcl:"model_docs,optional"`
	ArgsPrepend      []string          `hcl:"args_prepend,optional"`
	ArgsAppend       []string          `hcl:"args_append,optional"`
	Pricing          []hclPricing      `hcl:"pricing,block"`
	InsideContainer  []hclOverlay      `hcl:"inside_container,block"`
	OutsideContainer []hclOverlay      `hcl:"outside_container,block"`
	Attended         []hclModeBlock    `hcl:"attended,block"`
	Unattended       []hclModeBlock    `hcl:"unattended,block"`
}

// hclModeBlock is an attended / unattended block: only these three
// attributes differ by mode, so any other is a decode error.
type hclModeBlock struct {
	Body      hcl.Body `hcl:",body"`
	ConfigDir string   `hcl:"config_dir,optional"`
	Sandbox   string   `hcl:"sandbox,optional"`
	Settings  string   `hcl:"settings,optional"`
}

// hclOverlay is an inside_container / outside_container block.
type hclOverlay struct {
	Body         hcl.Body          `hcl:",body"`
	Args         []string          `hcl:"args,optional"`
	ArgsPrepend  []string          `hcl:"args_prepend,optional"`
	ArgsAppend   []string          `hcl:"args_append,optional"`
	Env          map[string]string `hcl:"env,optional"`
	Sandbox      string            `hcl:"sandbox,optional"`
	Settings     string            `hcl:"settings,optional"`
	ConfigDir    string            `hcl:"config_dir,optional"` // refused at load in a context block
	Model        string            `hcl:"model,optional"`
	Effort       string            `hcl:"effort,optional"`
	MaxBudgetUSD string            `hcl:"max_budget_usd,optional"`
}

type hclPricing struct {
	DefaultModel   string     `hcl:"default_model,optional"`
	SuggestedModel string     `hcl:"suggested_model,optional"`
	Models         []hclModel `hcl:"model,block"`
}

type hclModel struct {
	Name               string  `hcl:"name,label"`
	InputPerMTok       float64 `hcl:"input_per_mtok"`
	CachedInputPerMTok float64 `hcl:"cached_input_per_mtok,optional"`
	OutputPerMTok      float64 `hcl:"output_per_mtok"`
}

type hclContainer struct {
	DefRange        hcl.Range `hcl:",def_range"`
	Name            string    `hcl:"name,label"`
	Body            hcl.Body  `hcl:",body"`
	Type            string    `hcl:"type,optional"`
	Dockerfile      string    `hcl:"dockerfile,optional"`
	DockerContainer string    `hcl:"docker_container,optional"`
	ExecTemplate    string    `hcl:"exec,optional"`
	ForwardEnv      []string  `hcl:"forward_env,optional"`
	ExtraVolumes    []string  `hcl:"extra_volumes,optional"`
	Precheck        []string  `hcl:"precheck,optional"`
	CopyAteam       bool      `hcl:"copy_ateam,optional"`
	Strict          bool      `hcl:"strict,optional"`
}

// hclFilter is a named filter: its rules inline, or the file holding them
// (relative to the HCL file).
type hclFilter struct {
	DefRange hcl.Range `hcl:",def_range"`
	Name     string    `hcl:"name,label"`
	File     string    `hcl:"file,optional"`
	Rules    string    `hcl:"rules,optional"`
}

type hclProfile struct {
	DefRange           hcl.Range `hcl:",def_range"`
	Name               string    `hcl:"name,label"`
	Body               hcl.Body  `hcl:",body"`
	Agent              string    `hcl:"agent,optional"`
	Container          string    `hcl:"container,optional"`
	AgentExtraArgs     []string  `hcl:"agent_extra_args,optional"`
	ContainerExtraArgs []string  `hcl:"container_extra_args,optional"`
	Model              string    `hcl:"model,optional"`
	Effort             string    `hcl:"effort,optional"`
	MaxBudgetUSD       string    `hcl:"max_budget_usd,optional"`
	Use                []string  `hcl:"use,optional"`
	ReadFilter         string    `hcl:"read_filter,optional"`
	WriteFilter        string    `hcl:"write_filter,optional"`
	BackendDefaults    string    `hcl:"backend_defaults,optional"`
	WildcardMaxPaths   int       `hcl:"wildcard_max_paths,optional"`
	WildcardMaxEntries int       `hcl:"wildcard_max_entries,optional"`
	Domains            []string  `hcl:"domains,optional"`
	DenyDomains        []string  `hcl:"deny_domains,optional"`
	Listen             []string  `hcl:"listen,optional"`
	Services           []string  `hcl:"mac_services,optional"`
	Sysctls            []string  `hcl:"mac_sysctls,optional"`
	SystemInfo         []string  `hcl:"mac_system_info,optional"`
	Sockets            []string  `hcl:"sockets,optional"`
	Env                []string  `hcl:"env,optional"`
	OutsideCommands    []string  `hcl:"outside_commands,optional"`
	AteamFiles         string    `hcl:"ateam_files,optional"`
	OS                 string    `hcl:"os,optional"`
	// VM and Mounts are no longer read: a config written before gets an
	// error that says what to write (profileGone).
	VM      string         `hcl:"vm,optional"`
	Mounts  []string       `hcl:"mounts,optional"`
	VMBlock []hclProfileVM `hcl:"vm,block"`
	Command []string       `hcl:"command,optional"`

	AgentExtraArgsPrepend     []string `hcl:"agent_extra_args_prepend,optional"`
	AgentExtraArgsAppend      []string `hcl:"agent_extra_args_append,optional"`
	ContainerExtraArgsPrepend []string `hcl:"container_extra_args_prepend,optional"`
	ContainerExtraArgsAppend  []string `hcl:"container_extra_args_append,optional"`
}

// Body schemas used to detect which attributes a block actually wrote.
// gohcl decoding cannot tell an absent attribute from one set to its zero
// value, and per-field layering needs to.
var (
	agentSchema, _     = gohcl.ImpliedBodySchema(hclAgent{})
	containerSchema, _ = gohcl.ImpliedBodySchema(hclContainer{})
	profileSchema, _   = gohcl.ImpliedBodySchema(hclProfile{})
	overlaySchema, _   = gohcl.ImpliedBodySchema(hclOverlay{})

	fileSchema, _ = gohcl.ImpliedBodySchema(hclFile{})
)

// Load reads the embedded defaults, then the ateam.hcl of every layer
// directory in order (lowest precedence first: the user's ~/.ateam, any
// ancestor .ateam/ of the project, the project's .ateam/). A later layer
// overrides only the attributes it sets on a same-name block; `env` maps
// merge per key, lists replace. Every value is recorded in Sources with
// the layer that set it. Missing files are listed in Layers and skipped.
func Load(layerDirs []string) (*Config, error) {
	return LoadWithFiles(layerDirs, nil)
}

// commandFiles are the profile files the command line of this process
// names by path (UseProfileFiles): every load reads them, last.
var commandFiles []string

// UseProfileFiles sets the profile files the command line names by path,
// absolute: every configuration this process loads from then on reads
// them after its layers, whichever command loads it.
func UseProfileFiles(files []string) { commandFiles = slices.Clone(files) }

// ProfileFiles returns the profile files of the command line.
func ProfileFiles() []string { return slices.Clone(commandFiles) }

// ProfileFileArg reports whether a --profile entry names a profile file,
// not a profile, and returns its absolute path: a path to a file that
// exists, or anything ending in .hcl (so a file that is missing is said
// to be missing, not an unknown profile).
func ProfileFileArg(arg string) (string, bool) {
	isFile := strings.HasSuffix(arg, ".hcl")
	if !isFile && strings.ContainsRune(arg, filepath.Separator) {
		info, err := os.Stat(arg)
		isFile = err == nil && !info.IsDir()
	}
	if !isFile {
		return "", false
	}
	abs, err := filepath.Abs(arg)
	if err != nil {
		return "", false
	}
	return abs, true
}

// ExpandProfiles turns the entries of a --profile into profile names, in
// order: a name as it is, a file into the profiles it defines. files are
// the files among them. The one reading of --profile for every command.
func (c *Config) ExpandProfiles(entries []string) (names, files []string, err error) {
	for _, entry := range entries {
		file, ok := ProfileFileArg(entry)
		if !ok {
			names = append(names, entry)
			continue
		}
		defined := c.ProfilesDefinedIn(file)
		if len(defined) == 0 {
			if !slices.ContainsFunc(c.Layers, func(l Layer) bool { return l.Label == file }) {
				return nil, nil, fmt.Errorf("profile file %s was not loaded with the configuration", entry)
			}
			return nil, nil, fmt.Errorf("%s defines no profile", entry)
		}
		names = append(names, defined...)
		files = append(files, file)
	}
	return names, files, nil
}

// ProfilesSubdir holds one profile per file in a layer directory, read
// after its ateam.hcl: where `ateam profile save` writes.
const ProfilesSubdir = "profiles"

// LoadWithFiles is Load plus extra HCL files merged last, highest
// precedence: profile files a launch names by path. A missing extra file
// is an error.
func LoadWithFiles(layerDirs, files []string) (*Config, error) {
	cfg := newConfig()
	for _, file := range commandFiles {
		if !slices.Contains(files, file) {
			files = append(slices.Clone(files), file)
		}
	}

	defaultData, err := defaults.FS.ReadFile(ConfigFile)
	if err != nil {
		return nil, fmt.Errorf("cannot read embedded defaults: %w", err)
	}
	cfg.Layers = append(cfg.Layers, Layer{Label: BuiltinLayer, Found: true})
	if err := mergeHCL(cfg, defaultData, "defaults/"+ConfigFile, BuiltinLayer); err != nil {
		return nil, fmt.Errorf("cannot parse embedded defaults: %w", err)
	}

	for _, dir := range layerDirs {
		if dir == "" {
			continue
		}
		// A layer's filter files come before its ateam.hcl, whose filter
		// blocks win over a file of the same name.
		filterDir := filepath.Join(dir, FiltersSubdir)
		if info, err := os.Stat(filterDir); err == nil && info.IsDir() {
			if err := cfg.loadFilterFiles(os.DirFS(filterDir), ".", filterDir); err != nil {
				return nil, err
			}
		}
		if err := mergeHCLFile(cfg, filepath.Join(dir, ConfigFile)); err != nil {
			return nil, err
		}
		saved, err := filepath.Glob(filepath.Join(dir, ProfilesSubdir, "*.hcl"))
		if err != nil {
			return nil, err
		}
		for _, file := range saved {
			if err := mergeHCLFile(cfg, file); err != nil {
				return nil, err
			}
		}
	}
	for _, file := range files {
		if _, err := os.Stat(file); err != nil {
			return nil, fmt.Errorf("profile file: %w", err)
		}
		if err := mergeHCLFile(cfg, file); err != nil {
			return nil, err
		}
	}

	// Resolve agent inheritance (base references)
	if err := cfg.resolveInheritance(); err != nil {
		return nil, err
	}
	if err := cfg.validateAgentModes(); err != nil {
		return nil, err
	}
	if err := cfg.validateModelPatterns(); err != nil {
		return nil, err
	}
	if err := cfg.validateProfileOS(); err != nil {
		return nil, err
	}
	if err := cfg.validateContainerTypes(); err != nil {
		return nil, err
	}
	if err := cfg.validateVMs(); err != nil {
		return nil, err
	}
	for name, p := range cfg.Profiles {
		key := "profile." + name + "."
		p.AgentExtraArgs = cfg.withAdditions(key+"agent_extra_args", p.AgentExtraArgs)
		p.ContainerExtraArgs = cfg.withAdditions(key+"container_extra_args", p.ContainerExtraArgs)
		cfg.Profiles[name] = p
	}
	if err := cfg.composeProfiles(); err != nil {
		return nil, err
	}
	// A file that still closes the clipboard of a chat by the name the
	// profile had would close nothing, and not say so.
	if _, ok := cfg.Profiles["desktop/clipboard"]; ok {
		src, _ := cfg.Source("profile.desktop/clipboard.name")
		return nil, fmt.Errorf("profile \"desktop/clipboard\" (%s:%d)%s: rename it", src.File, src.Line, renamedHint("desktop/clipboard"))
	}
	for _, name := range sortedKeys(cfg.Profiles) {
		p := cfg.Profiles[name]
		if err := cfg.validateProfileVMs(&p); err != nil {
			return nil, err
		}
	}
	if err := cfg.FilterSource().Check(); err != nil {
		return nil, err
	}
	cfg.Settings.ContainerExtra.ExtraArgs = cfg.withAdditions("container_extra.extra_args", cfg.Settings.ContainerExtra.ExtraArgs)

	// Apply detection settings to the container package — but only if
	// a CLI flag (or earlier caller) hasn't already locked them.
	if cfg.SandboxDetection != nil {
		container.SetSandboxDetectionIfUnset(*cfg.SandboxDetection)
	}
	if cfg.DockerDetection != nil {
		container.SetDockerDetectionIfUnset(*cfg.DockerDetection)
	}

	return cfg, nil
}

func newConfig() *Config {
	return &Config{
		Agents:     make(map[string]AgentConfig),
		Containers: make(map[string]ContainerConfig),
		VMs:        make(map[string]VMConfig),
		Profiles:   make(map[string]ProfileConfig),
		Filters:    make(map[string]string),
		walks:      sandboxpolicy.NewWalks(),
		Sources:    make(map[string][]Contribution),
	}
}

// resolveInheritance resolves base references in agent configs. An
// attribute no layer set on the child is inherited from the (already
// resolved) base, and recorded in Sources with the base as its layer.
// `env` inherits per key.
func (c *Config) resolveInheritance() error {
	resolved := make(map[string]bool)
	var resolve func(name string, visited map[string]bool) error

	resolve = func(name string, visited map[string]bool) error {
		if resolved[name] {
			return nil
		}
		if visited[name] {
			return fmt.Errorf("circular agent base reference: %s", name)
		}
		visited[name] = true

		ac, ok := c.Agents[name]
		if !ok {
			return fmt.Errorf("unknown agent %q", name)
		}
		childKey := "agent." + name + "."
		_, childSetArgs := c.Sources[childKey+"args"]
		for _, side := range overlaySides {
			o := overlayOf(&ac, side)
			o.ArgsPrepend, o.ArgsAppend = c.additions(childKey + side + "args")
		}
		if ac.Base != "" {
			if err := resolve(ac.Base, visited); err != nil {
				return err
			}
			base, ok := c.Agents[ac.Base]
			if !ok {
				return fmt.Errorf("agent %q references unknown base %q", name, ac.Base)
			}
			baseKey := "agent." + ac.Base + "."
			baseLabel := fmt.Sprintf("agent %q (base)", ac.Base)
			for _, attr := range agentAttrNames(agentSchema) {
				if attr == "base" || attr == "env" || IsListAddition(attr) || isOverlayBlock(attr) {
					continue
				}
				if _, set := c.Sources[childKey+attr]; set {
					continue
				}
				from, inBase := c.Source(baseKey + attr)
				if !inBase {
					continue
				}
				c.inherit(childKey+attr, baseLabel, copyAgentAttr(&ac, &base, attr), from)
			}
			for k, v := range base.Env {
				if _, set := c.Sources[childKey+"env."+k]; set {
					continue
				}
				from, _ := c.Source(baseKey + "env." + k)
				c.setEnvKey(&ac, k, v)
				c.inherit(childKey+"env."+k, baseLabel, v, from)
			}
			for _, side := range overlaySides {
				c.inheritOverlay(childKey+side, baseKey+side, baseLabel, overlayOf(&ac, side), overlayOf(&base, side), childSetArgs)
			}
		}
		// The agent's own additions wrap the list it ended up with, its
		// own or the base's (already folded) one.
		ac.Args = c.withAdditions(childKey+"args", ac.Args)
		c.Agents[name] = ac
		resolved[name] = true
		return nil
	}

	for name := range c.Agents {
		if err := resolve(name, make(map[string]bool)); err != nil {
			return err
		}
	}
	return nil
}

// validateContainerTypes rejects a container type the runner cannot launch,
// so a typo never degrades into an unsandboxed run on the host.
// HostOS is the system ateam runs on, as a profile's os names it.
var HostOS = hostOS(goruntime.GOOS)

func hostOS(goos string) string {
	if goos == "darwin" {
		return "macos"
	}
	return goos
}

// profileOSes are the values of a profile's os.
var profileOSes = []string{"macos", "linux"}

// validateProfileOS refuses an os that is no system: a typo would leave
// the profile out everywhere, and say nothing.
func (c *Config) validateProfileOS() error {
	for _, name := range sortedKeys(c.Profiles) {
		os := c.Profiles[name].OS
		if os == "" || slices.Contains(profileOSes, os) {
			continue
		}
		hint := ""
		if strings.EqualFold(os, "darwin") || strings.EqualFold(os, "macos") || strings.EqualFold(os, "mac") || strings.EqualFold(os, "osx") {
			hint = " (macOS is \"macos\")"
		}
		src, _ := c.Source("profile." + name + ".os")
		return fmt.Errorf("profile %q (%s:%d): os = %q: want %q or %q%s", name, src.File, src.Line, os, profileOSes[0], profileOSes[1], hint)
	}
	return nil
}

// usableHere is the error of a profile selected though it cannot be used,
// or on a system it is not for.
func usableHere(p ProfileConfig) error {
	if p.Unusable != "" {
		return fmt.Errorf("profile %q cannot be used: %s", p.Name, p.Unusable)
	}
	if p.OS == "" || p.OS == HostOS {
		return nil
	}
	return fmt.Errorf("profile %q is for %s, and this system is %s", p.Name, p.OS, HostOS)
}

func (c *Config) validateContainerTypes() error {
	for name, cc := range c.Containers {
		switch cc.Type {
		case "", "none", "docker", "docker-exec", ContainerTypeNono, ContainerTypeFence:
			continue
		}
		src, _ := c.Source("container." + name + ".type")
		return fmt.Errorf("container %q: unknown type %q (%s); want none, docker, docker-exec, nono or ateam-fence", name, cc.Type, c.Where(src, display.TildeHome))
	}
	return nil
}

// agentAttrNames returns the attribute and nested-block names of a body
// schema in a stable order, so provenance is recorded deterministically.
func agentAttrNames(schema *hcl.BodySchema) []string {
	names := make([]string, 0, len(schema.Attributes)+len(schema.Blocks))
	for _, a := range schema.Attributes {
		names = append(names, a.Name)
	}
	for _, b := range schema.Blocks {
		names = append(names, b.Type)
	}
	sort.Strings(names)
	return names
}

// presentAttrs returns the attribute and nested-block names written in
// body with the line each starts on, plus the attributes themselves.
func presentAttrs(body hcl.Body, schema *hcl.BodySchema) (map[string]int, hcl.Attributes) {
	present := make(map[string]int)
	if body == nil {
		return present, nil
	}
	content, _, _ := body.PartialContent(schema)
	for name, a := range content.Attributes {
		present[name] = a.Range.Start.Line
	}
	for _, b := range content.Blocks {
		present[b.Type] = b.DefRange.Start.Line
	}
	return present, content.Attributes
}

// mapKeyLines returns the line of each key of a map attribute written as
// an object literal (`env = { KEY = "v" }`). Keys set through an
// expression that is not a literal get the attribute's own line.
func mapKeyLines(attr *hcl.Attribute, keys map[string]string) map[string]int {
	lines := make(map[string]int, len(keys))
	if attr == nil {
		return lines
	}
	for k := range keys {
		lines[k] = attr.Range.Start.Line
	}
	obj, ok := attr.Expr.(*hclsyntax.ObjectConsExpr)
	if !ok {
		return lines
	}
	for _, item := range obj.Items {
		v, diags := item.KeyExpr.Value(nil)
		if diags.HasErrors() || v.Type() != cty.String || v.IsNull() {
			continue
		}
		lines[v.AsString()] = item.KeyExpr.Range().Start.Line
	}
	return lines
}

// IsListAddition reports whether attr (or a Sources key) is a *_prepend /
// *_append of a list.
func IsListAddition(attr string) bool {
	return strings.HasSuffix(attr, "_prepend") || strings.HasSuffix(attr, "_append")
}

// addList records one layer's *_prepend or *_append for a list attribute
// and accumulates it: prepends of nearer layers come first, appends keep
// layer order. attr is the full attribute name, e.g. "args_append".
func (c *Config) addList(key, attr, label string, items []string, line int) {
	if c.adds == nil {
		c.adds = make(map[string]*listAdditions)
	}
	listKey := key + strings.TrimSuffix(strings.TrimSuffix(attr, "_prepend"), "_append")
	a := c.adds[listKey]
	if a == nil {
		a = &listAdditions{}
		c.adds[listKey] = a
	}
	if strings.HasSuffix(attr, "_prepend") {
		a.prepend = append(append([]string(nil), items...), a.prepend...)
	} else {
		a.append = append(a.append, items...)
	}
	c.record(key+attr, label, renderList(items), line)
}

// withAdditions returns list wrapped in the additions recorded for key.
func (c *Config) withAdditions(key string, list []string) []string {
	a := c.adds[key]
	if a == nil {
		return list
	}
	out := make([]string, 0, len(a.prepend)+len(list)+len(a.append))
	out = append(out, a.prepend...)
	out = append(out, list...)
	return append(out, a.append...)
}

func (c *Config) record(key, layer, value string, line int) {
	c.Sources[key] = append(c.Sources[key], Contribution{Layer: layer, Value: value, File: layer, Line: line})
}

// inherit records a value copied from a base agent: the layer is the base
// label, the file and line are where the base agent set it.
func (c *Config) inherit(key, baseLabel, value string, from Contribution) {
	c.Sources[key] = append(c.Sources[key], Contribution{Layer: baseLabel, Value: value, File: from.File, Line: from.Line})
}

// setEnvKey sets one env key on ac, cloning the map so a base agent's map
// is never shared.
func (c *Config) setEnvKey(ac *AgentConfig, k, v string) {
	ac.Env = setMapKey(ac.Env, k, v)
}

// setMapKey returns a copy of m with k set to v.
func setMapKey(m map[string]string, k, v string) map[string]string {
	out := make(map[string]string, len(m)+1)
	for ek, ev := range m {
		out[ek] = ev
	}
	out[k] = v
	return out
}

// copyAgentAttr copies one attribute from src to dst and returns its
// rendered value. "env" and "base" are handled by the callers.
func copyAgentAttr(dst, src *AgentConfig, attr string) string {
	switch attr {
	case "command":
		dst.Command = src.Command
		return src.Command
	case "args":
		dst.Args = src.Args
		return renderList(src.Args)
	case "model":
		dst.Model = src.Model
		return src.Model
	case "effort":
		dst.Effort = src.Effort
		return src.Effort
	case "max_budget_usd":
		dst.MaxBudgetUSD = src.MaxBudgetUSD
		return src.MaxBudgetUSD
	case "type":
		dst.Type = src.Type
		return src.Type
	case "start_timeout":
		dst.StartTimeout = src.StartTimeout
		return src.StartTimeout
	case "busy_timeout":
		dst.BusyTimeout = src.BusyTimeout
		return src.BusyTimeout
	case "quiescence_window":
		dst.QuiescenceWindow = src.QuiescenceWindow
		return src.QuiescenceWindow
	case "tmux_width":
		dst.TmuxWidth = src.TmuxWidth
		return strconv.Itoa(src.TmuxWidth)
	case "tmux_height":
		dst.TmuxHeight = src.TmuxHeight
		return strconv.Itoa(src.TmuxHeight)
	case "sandbox":
		dst.Sandbox = src.Sandbox
		return src.Sandbox
	case "settings":
		dst.Settings = src.Settings
		return src.Settings
	case "rw_paths":
		dst.RWPaths = src.RWPaths
		return renderList(src.RWPaths)
	case "ro_paths":
		dst.ROPaths = src.ROPaths
		return renderList(src.ROPaths)
	case "denied_paths":
		dst.DeniedPaths = src.DeniedPaths
		return renderList(src.DeniedPaths)
	case "config_dir":
		dst.ConfigDir = src.ConfigDir
		return src.ConfigDir
	case "required_env":
		dst.RequiredEnv = src.RequiredEnv
		return renderList(src.RequiredEnv)
	case "model_pattern":
		dst.ModelPattern = src.ModelPattern
		return src.ModelPattern
	case "model_docs":
		dst.ModelDocs = src.ModelDocs
		return src.ModelDocs
	case "pricing":
		dst.Pricing = src.Pricing
		if src.Pricing == nil {
			return ""
		}
		return fmt.Sprintf("%d models, default_model = %q, suggested_model = %q", len(src.Pricing.Models), src.Pricing.DefaultModel, src.Pricing.SuggestedModel)
	}
	return ""
}

func renderList(items []string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = strconv.Quote(s)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// mergeHCLFile reads a file (following symlinks) and merges it into cfg.
// Returns nil if the file doesn't exist. Emits a stderr warning when the
// file references ALL_CAPS template tokens the runner doesn't recognize
// — the prompt lifecycle refactor (Step 6) removed the engine-side
// compat shim so unknown ALL_CAPS pass through literally instead of
// being mapped to the dotted form; the warning catches typos early.
// Embedded defaults skip this check (they're shipped with the binary
// and trusted to be correct).
func mergeHCLFile(cfg *Config, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			cfg.Layers = append(cfg.Layers, Layer{Label: path})
			return nil
		}
		return fmt.Errorf("cannot read %s: %w", path, err)
	}
	cfg.Layers = append(cfg.Layers, Layer{Label: path, Found: true})
	warnStrayAllCaps(path, data)
	if err := mergeHCL(cfg, data, path, path); err != nil {
		return fmt.Errorf("cannot parse %s: %w", path, err)
	}
	return nil
}

// mergeHCL merges one layer into cfg. filename names the source in parse
// diagnostics; label is the layer name recorded in cfg.Sources.
func mergeHCL(cfg *Config, data []byte, filename, label string) error {
	file, diags := hclparse.NewParser().ParseHCL(data, filename)
	if diags.HasErrors() {
		return diags
	}
	evalCtx, err := localsContext(file.Body, filename)
	if err != nil {
		return err
	}

	var hf hclFile
	diags = gohcl.DecodeBody(file.Body, evalCtx, &hf)
	if diags.HasErrors() {
		return diags
	}

	lines, _ := presentAttrs(file.Body, fileSchema)
	if hf.SandboxDetection != nil {
		v := *hf.SandboxDetection
		cfg.SandboxDetection = &v
		cfg.record("sandbox_detection", label, strconv.FormatBool(v), lines["sandbox_detection"])
	}
	if hf.DockerDetection != nil {
		v := *hf.DockerDetection
		cfg.DockerDetection = &v
		cfg.record("docker_detection", label, strconv.FormatBool(v), lines["docker_detection"])
	}
	if hf.PricingAsOf != "" {
		cfg.PricingAsOf = hf.PricingAsOf
		cfg.record("pricing_as_of", label, hf.PricingAsOf, lines["pricing_as_of"])
	}
	if hf.ExpensiveOutput != nil {
		v := *hf.ExpensiveOutput
		cfg.ExpensiveOutputPerMTok = &v
		cfg.record("expensive_output_per_mtok", label, strconv.FormatFloat(v, 'f', -1, 64), lines["expensive_output_per_mtok"])
	}

	for _, a := range hf.Agents {
		cfg.mergeAgent(a, label)
	}
	for _, c := range hf.Containers {
		cfg.mergeContainer(c, label)
	}
	for _, v := range hf.VMs {
		cfg.mergeVM(v, label)
	}
	for _, f := range hf.Filters {
		if err := cfg.mergeFilter(f, filename, label); err != nil {
			return err
		}
	}
	for _, p := range hf.Profiles {
		cfg.mergeProfile(p, label)
	}
	for _, p := range hf.Projects {
		cfg.mergeProject(p, label)
	}
	for _, r := range hf.Roles {
		cfg.mergeRole(r, label)
	}
	for _, s := range hf.Supervisors {
		cfg.mergeSupervisor(s, label)
	}
	for _, s := range hf.SandboxExtras {
		cfg.mergeSandboxExtra(s, label)
	}
	for _, s := range hf.ContainerExtras {
		cfg.mergeContainerExtra(s, label)
	}
	return nil
}

func agentFromHCL(a hclAgent) AgentConfig {
	var pricing *AgentPricing
	if len(a.Pricing) > 0 {
		hp := a.Pricing[0]
		models := make(map[string]ModelPricing, len(hp.Models))
		for _, m := range hp.Models {
			models[m.Name] = ModelPricing{
				InputPerMTok:       m.InputPerMTok,
				CachedInputPerMTok: m.CachedInputPerMTok,
				OutputPerMTok:      m.OutputPerMTok,
			}
		}
		pricing = &AgentPricing{
			DefaultModel:   hp.DefaultModel,
			SuggestedModel: hp.SuggestedModel,
			Models:         models,
		}
	}
	return AgentConfig{
		Name:             a.Name,
		Base:             a.Base,
		Command:          a.Command,
		Args:             a.Args,
		Model:            a.Model,
		Effort:           a.Effort,
		MaxBudgetUSD:     a.MaxBudgetUSD,
		Type:             a.Type,
		StartTimeout:     a.StartTimeout,
		BusyTimeout:      a.BusyTimeout,
		QuiescenceWindow: a.QuiescenceWindow,
		TmuxWidth:        a.TmuxWidth,
		TmuxHeight:       a.TmuxHeight,
		Env:              a.Env,
		Sandbox:          a.Sandbox,
		Settings:         a.Settings,
		RWPaths:          a.RWPaths,
		ROPaths:          a.ROPaths,
		DeniedPaths:      a.DeniedPaths,
		ConfigDir:        a.ConfigDir,
		Pricing:          pricing,
		RequiredEnv:      a.RequiredEnv,
		ModelPattern:     a.ModelPattern,
		ModelDocs:        a.ModelDocs,
	}
}

// mergeAgent applies the attributes block a wrote onto the agent of the
// same name from earlier layers (or a new one).
func (c *Config) mergeAgent(a hclAgent, label string) {
	src := agentFromHCL(a)
	ac := c.Agents[a.Name]
	ac.Name = a.Name
	key := "agent." + a.Name + "."
	if _, seen := c.Agents[a.Name]; !seen {
		c.record(key+"name", label, a.Name, a.DefRange.Start.Line)
	}
	present, attrs := presentAttrs(a.Body, agentSchema)
	for attr, line := range present {
		switch attr {
		case "base":
			ac.Base = src.Base
			c.record(key+"base", label, src.Base, line)
		case "env":
			keyLines := mapKeyLines(attrs["env"], src.Env)
			for k, v := range src.Env {
				c.setEnvKey(&ac, k, v)
				c.record(key+"env."+k, label, v, keyLines[k])
			}
		case "args_prepend":
			c.addList(key, attr, label, a.ArgsPrepend, line)
		case "args_append":
			c.addList(key, attr, label, a.ArgsAppend, line)
		case "inside_container":
			for _, b := range a.InsideContainer {
				c.mergeOverlay(key+"inside_container.", label, &ac.InsideContainer, b)
			}
		case "outside_container":
			for _, b := range a.OutsideContainer {
				c.mergeOverlay(key+"outside_container.", label, &ac.OutsideContainer, b)
			}
		case ModeAttended, ModeUnattended:
			blocks := a.Attended
			if attr == ModeUnattended {
				blocks = a.Unattended
			}
			for _, b := range blocks {
				h := hclOverlay{Body: b.Body, ConfigDir: b.ConfigDir, Sandbox: b.Sandbox, Settings: b.Settings}
				c.mergeOverlay(key+attr+".", label, overlayOf(&ac, attr+"."), h)
			}
		default:
			c.record(key+attr, label, copyAgentAttr(&ac, &src, attr), line)
		}
	}
	c.Agents[a.Name] = ac
}

func (c *Config) mergeContainer(h hclContainer, label string) {
	cc := c.Containers[h.Name]
	cc.Name = h.Name
	key := "container." + h.Name + "."
	if _, seen := c.Containers[h.Name]; !seen {
		c.record(key+"name", label, h.Name, h.DefRange.Start.Line)
	}
	present, _ := presentAttrs(h.Body, containerSchema)
	for attr, line := range present {
		var value string
		switch attr {
		case "type":
			cc.Type = h.Type
			value = h.Type
		case "dockerfile":
			cc.Dockerfile = h.Dockerfile
			value = h.Dockerfile
		case "docker_container":
			cc.DockerContainer = h.DockerContainer
			value = h.DockerContainer
		case "exec":
			cc.ExecTemplate = h.ExecTemplate
			value = h.ExecTemplate
		case "forward_env":
			cc.ForwardEnv = h.ForwardEnv
			value = renderList(h.ForwardEnv)
		case "extra_volumes":
			cc.ExtraVolumes = h.ExtraVolumes
			value = renderList(h.ExtraVolumes)
		case "precheck":
			cc.Precheck = h.Precheck
			value = renderList(h.Precheck)
		case "copy_ateam":
			cc.CopyAteam = h.CopyAteam
			value = strconv.FormatBool(h.CopyAteam)
		case "strict":
			cc.Strict = h.Strict
			value = strconv.FormatBool(h.Strict)
		}
		c.record(key+attr, label, value, line)
	}
	c.Containers[h.Name] = cc
}

// FiltersSubdir holds the filter files of a layer directory:
// filters/shared/caches.filter is the filter "shared/caches".
const FiltersSubdir = "filters"

const filterExt = ".filter"

// loadFilterFiles records every *.filter file below root in fsys, named by
// its path without the extension. label names the source for provenance.
func (c *Config) loadFilterFiles(fsys fs.FS, root, label string) error {
	return fs.WalkDir(fsys, root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, filterExt) {
			return err
		}
		data, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(strings.TrimSuffix(rel, filterExt))
		c.Filters[name] = string(data)
		c.record("filter."+name+".name", label, filepath.Join(label, rel), 0)
		return nil
	})
}

// mergeFilter records a filter block: a later layer replaces a filter of
// the same name whole. `file` is read from beside the HCL file.
func (c *Config) mergeFilter(h hclFilter, filename, label string) error {
	where := fmt.Sprintf("filter %q (%s:%d)", h.Name, label, h.DefRange.Start.Line)
	if (h.File == "") == (h.Rules == "") {
		return fmt.Errorf("%s: set one of file or rules", where)
	}
	text := h.Rules
	if h.File != "" {
		path := display.ExpandHome(h.File)
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(filename), path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		text = string(data)
	}
	c.Filters[h.Name] = text
	c.record("filter."+h.Name+".name", label, h.Name, h.DefRange.Start.Line)
	return nil
}

func (c *Config) mergeProfile(h hclProfile, label string) {
	p := c.Profiles[h.Name]
	p.Name = h.Name
	key := "profile." + h.Name + "."
	if _, seen := c.Profiles[h.Name]; !seen {
		c.record(key+"name", label, h.Name, h.DefRange.Start.Line)
	}
	present, _ := presentAttrs(h.Body, profileSchema)
	for attr, line := range present {
		var value string
		switch attr {
		case "agent":
			p.Agent = h.Agent
			value = h.Agent
		case "container":
			p.Container = h.Container
			value = h.Container
		case "agent_extra_args":
			p.AgentExtraArgs = h.AgentExtraArgs
			value = renderList(h.AgentExtraArgs)
		case "container_extra_args":
			p.ContainerExtraArgs = h.ContainerExtraArgs
			value = renderList(h.ContainerExtraArgs)
		case "model":
			p.Model = h.Model
			value = h.Model
		case "effort":
			p.Effort = h.Effort
			value = h.Effort
		case "max_budget_usd":
			p.MaxBudgetUSD = h.MaxBudgetUSD
			value = h.MaxBudgetUSD
		case "use":
			p.Use = h.Use
			value = renderList(h.Use)
		case "read_filter":
			p.ReadFilter = h.ReadFilter
			value = h.ReadFilter
		case "write_filter":
			p.WriteFilter = h.WriteFilter
			value = h.WriteFilter
		case "backend_defaults":
			p.BackendDefaults = h.BackendDefaults
			value = h.BackendDefaults
		case "wildcard_max_paths":
			p.WildcardMaxPaths = h.WildcardMaxPaths
			value = strconv.Itoa(h.WildcardMaxPaths)
		case "wildcard_max_entries":
			p.WildcardMaxEntries = h.WildcardMaxEntries
			value = strconv.Itoa(h.WildcardMaxEntries)
		case "domains":
			p.Domains = h.Domains
			value = renderList(h.Domains)
		case "deny_domains":
			p.DenyDomains = h.DenyDomains
			value = renderList(h.DenyDomains)
		case "listen":
			p.Listen = h.Listen
			value = renderList(h.Listen)
		case "mac_services":
			p.Services = h.Services
			value = renderList(h.Services)
		case "mac_sysctls":
			p.Sysctls = h.Sysctls
			value = renderList(h.Sysctls)
		case "mac_system_info":
			p.SystemInfo = h.SystemInfo
			value = renderList(h.SystemInfo)
		case "sockets":
			p.Sockets = h.Sockets
			value = renderList(h.Sockets)
		case "env":
			p.Env = h.Env
			value = renderList(h.Env)
		case "outside_commands":
			p.OutsideCommands = h.OutsideCommands
			value = renderList(h.OutsideCommands)
		case "ateam_files":
			p.AteamFiles = h.AteamFiles
			value = h.AteamFiles
		case "os":
			p.OS = h.OS
			value = h.OS
		case "vm":
			if len(h.VMBlock) == 0 {
				p.gone = fmt.Sprintf("vm = %q (%s:%d) is no longer read: write a block, `vm %q {}`", h.VM, label, line, h.VM)
			}
			c.mergeProfileVMs(&p, h.VMBlock, label)
			continue
		case "mounts":
			p.gone = fmt.Sprintf("mounts (%s:%d) is no longer read: a VM's mounts go in the profile's block for it, `vm \"NAME\" { mounts = [...] }`", label, line)
			continue
		case "command":
			p.Command = h.Command
			value = renderList(h.Command)
		case "agent_extra_args_prepend":
			c.addList(key, attr, label, h.AgentExtraArgsPrepend, line)
			continue
		case "agent_extra_args_append":
			c.addList(key, attr, label, h.AgentExtraArgsAppend, line)
			continue
		case "container_extra_args_prepend":
			c.addList(key, attr, label, h.ContainerExtraArgsPrepend, line)
			continue
		case "container_extra_args_append":
			c.addList(key, attr, label, h.ContainerExtraArgsAppend, line)
			continue
		}
		c.record(key+attr, label, value, line)
	}
	c.Profiles[h.Name] = p
}

// localsContext evaluates the locals blocks of a parsed file into an eval
// context for its other blocks. Locals are scoped to their file.
func localsContext(body hcl.Body, filename string) (*hcl.EvalContext, error) {
	type localsFile struct {
		Locals []struct {
			Remain hcl.Body `hcl:",remain"`
		} `hcl:"locals,block"`
		Remain hcl.Body `hcl:",remain"`
	}

	var lf localsFile
	if diags := gohcl.DecodeBody(body, nil, &lf); diags.HasErrors() {
		return nil, diags
	}

	if len(lf.Locals) == 0 {
		return nil, nil
	}

	locals := make(map[string]cty.Value)
	for _, lb := range lf.Locals {
		attrs, diags := lb.Remain.JustAttributes()
		if diags.HasErrors() {
			return nil, diags
		}
		for name, attr := range attrs {
			val, diags := attr.Expr.Value(nil)
			if diags.HasErrors() {
				return nil, fmt.Errorf("cannot evaluate local %q in %s: %s", name, filename, diags.Error())
			}
			locals[name] = val
		}
	}

	return &hcl.EvalContext{
		Variables: map[string]cty.Value{
			"local": cty.ObjectVal(locals),
		},
	}, nil
}

// layerFileCandidates lists <layer>/<name> for every layer, highest
// precedence first (project, then its ancestors, then ~/.ateam), with
// <project>/roles/<role>/<name> in front when a role is given.
func layerFileCandidates(layerDirs []string, roleID, name string) []string {
	var candidates []string
	for i := len(layerDirs) - 1; i >= 0; i-- {
		if layerDirs[i] == "" {
			continue
		}
		if i == len(layerDirs)-1 && roleID != "" {
			candidates = append(candidates, filepath.Join(layerDirs[i], "roles", roleID, name))
		}
		candidates = append(candidates, filepath.Join(layerDirs[i], name))
	}
	return candidates
}

// ResolveDockerfile finds the Dockerfile named by the container config
// (cc.Dockerfile, typically "Dockerfile"): <project>/roles/<role>/ first
// when a role is given, then each layer nearest first, then the embedded
// default (written to a temp file). Returns the absolute path.
func ResolveDockerfile(cc *ContainerConfig, layerDirs []string, roleID string) (dockerfilePath string, tmpDir string, err error) {
	name := cc.Dockerfile
	if name == "" {
		name = "Dockerfile"
	}
	for _, path := range layerFileCandidates(layerDirs, roleID, name) {
		if _, err := os.Stat(path); err == nil {
			return path, "", nil
		}
	}

	// Final fallback: embedded default
	data, err := defaults.FS.ReadFile("Dockerfile")
	if err != nil {
		return "", "", fmt.Errorf("no Dockerfile found and embedded default missing: %w", err)
	}
	tmpDir, err = os.MkdirTemp("", "ateam-dockerfile-*")
	if err != nil {
		return "", "", fmt.Errorf("cannot create temp dir for Dockerfile: %w", err)
	}
	tmpFile := filepath.Join(tmpDir, "Dockerfile")
	if err := os.WriteFile(tmpFile, data, 0600); err != nil {
		os.RemoveAll(tmpDir)
		return "", "", fmt.Errorf("cannot write embedded Dockerfile: %w", err)
	}
	return tmpFile, tmpDir, nil
}

// ResolvePrecheckCmd resolves the precheck command for a container config.
//
// When cc.Precheck is set (explicit), the first element is resolved relative
// to the project dir (the last layer) and the slice is returned as-is.
//
// When cc.Precheck is empty, docker-agent-precheck.sh is searched in
// <project>/roles/<role>/ (if a role is given), then each layer nearest
// first. Convention-discovered scripts are wrapped as
// ["sh", "<path>", "{{CONTAINER_NAME}}"] so the container name is passed
// as $1 at execution time (after docker ps resolution).
//
// Returns nil if no precheck is configured or found.
func ResolvePrecheckCmd(cc *ContainerConfig, layerDirs []string, roleID string) []string {
	if len(cc.Precheck) > 0 {
		resolved := make([]string, len(cc.Precheck))
		copy(resolved, cc.Precheck)
		// Resolve the first element relative to the project dir when it
		// looks like a file path (contains a separator). Bare command names
		// like "make" or "sh" are left for PATH resolution.
		projectDir := ""
		if n := len(layerDirs); n > 0 {
			projectDir = layerDirs[n-1]
		}
		if strings.Contains(resolved[0], string(filepath.Separator)) && !filepath.IsAbs(resolved[0]) && projectDir != "" {
			resolved[0] = filepath.Join(projectDir, resolved[0])
		}
		return resolved
	}

	for _, path := range layerFileCandidates(layerDirs, roleID, "docker-agent-precheck.sh") {
		if _, err := os.Stat(path); err == nil {
			return []string{"sh", path, "{{CONTAINER_NAME}}"}
		}
	}
	return nil
}

// ResolveProfile looks up a composed profile by name and validates its
// agent and container references. A profile that sets neither, after
// composition, takes them from the "default" profile.
func (c *Config) ResolveProfile(name string) (*ProfileConfig, *AgentConfig, *ContainerConfig, error) {
	prof, ok := c.Profiles[name]
	if !ok {
		return nil, nil, nil, fmt.Errorf("unknown profile %q%s", name, c.unknownProfileHint(name))
	}
	if err := usableHere(prof); err != nil {
		return nil, nil, nil, err
	}
	return c.resolveBlocks(prof)
}
