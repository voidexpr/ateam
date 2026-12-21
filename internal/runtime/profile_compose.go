package runtime

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/ateam/internal/sandboxpolicy"
)

// DefaultProfile supplies the agent and container of a profile that sets
// neither, itself or through `use`.
const DefaultProfile = "default"

// originKey is the From key of one entry of a list attribute.
func originKey(attr, entry string) string { return attr + "\x00" + entry }

// Origin returns the profile a composed scalar attribute came from.
func (p *ProfileConfig) Origin(attr string) string { return p.From[attr] }

// EntryOrigin returns the profile one entry of a list attribute came from.
func (p *ProfileConfig) EntryOrigin(attr, entry string) string {
	return p.From[originKey(attr, entry)]
}

// composeProfiles replaces every profile by its composition with the
// profiles it uses. An unknown name or a cycle is an error: a profile that
// cannot be resolved must never run with less than it asked for.
func (c *Config) composeProfiles() error {
	raw := c.Profiles
	done := make(map[string]ProfileConfig, len(raw))
	for _, name := range sortedKeys(raw) {
		if _, err := c.composeProfile(raw, done, name, nil); err != nil {
			return err
		}
	}
	c.Profiles = done
	return nil
}

func sortedKeys(m map[string]ProfileConfig) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func (c *Config) composeProfile(raw, done map[string]ProfileConfig, name string, stack []string) (ProfileConfig, error) {
	if p, ok := done[name]; ok {
		return p, nil
	}
	if slices.Contains(stack, name) {
		return ProfileConfig{}, fmt.Errorf("profile %q uses itself: %s", name, strings.Join(append(stack, name), " -> "))
	}
	own, ok := raw[name]
	if ok && own.AteamFiles != "" && own.AteamFiles != "open" && own.AteamFiles != "closed" {
		return ProfileConfig{}, fmt.Errorf("profile %q: ateam_files = %q; want \"open\" or \"closed\"", name, own.AteamFiles)
	}
	if !ok {
		if len(stack) == 0 {
			return ProfileConfig{}, fmt.Errorf("unknown profile %q%s", name, c.unknownProfileHint(name))
		}
		return ProfileConfig{}, fmt.Errorf("profile %q uses unknown profile %q%s", stack[len(stack)-1], name, c.unknownProfileHint(name))
	}
	out := ProfileConfig{Name: name, From: map[string]string{}}
	for _, used := range own.Use {
		// A profile for another system gives nothing, its filters included:
		// it is not in Use, which the filters follow.
		if u, ok := raw[used]; ok && u.OS != "" && u.OS != HostOS {
			out.LeftOut = appendNew(out.LeftOut, used)
			continue
		}
		// One name that became two: the profile loads, and is refused
		// when it is used, so that one stale file does not stop every launch.
		if _, ok := raw[used]; !ok && splitProfiles[used] != "" {
			if out.Unusable == "" {
				out.Unusable = fmt.Sprintf("it uses %q%s", used, renamedHint(used))
			}
			continue
		}
		out.Use = append(out.Use, used)
		p, err := c.composeProfile(raw, done, used, append(stack, name))
		if err != nil {
			return ProfileConfig{}, err
		}
		if out.Unusable == "" {
			out.Unusable = p.Unusable
		}
		mergeComposed(&out, &p, func(key string) string { return p.From[key] })
	}
	mergeComposed(&out, &own, func(string) string { return name })
	// The profile keeps its own filters: they use the filters of the
	// profiles it uses, which are not copied into it.
	out.ReadFilter, out.WriteFilter, out.FilterUses = own.ReadFilter, own.WriteFilter, []string{name}
	out.BackendDefaults, out.OS = own.BackendDefaults, own.OS
	out.hasFilters = out.hasFilters || out.FilterRules() > 0
	done[name] = out
	return out, nil
}

// UnusableProfiles are the profiles that load and are refused when used,
// each with its reason.
func (c *Config) UnusableProfiles() map[string]string {
	out := map[string]string{}
	for name, p := range c.Profiles {
		if p.Unusable != "" {
			out[name] = p.Unusable
		}
	}
	return out
}

// appendNew appends name to names unless it is there.
func appendNew(names []string, name string) []string {
	if slices.Contains(names, name) {
		return names
	}
	return append(names, name)
}

// mergeComposed adds src to dst: lists add up, a scalar src sets wins, and
// dst uses the filters src uses.
// origin names the profile to record for a value src contributes.
func mergeComposed(dst, src *ProfileConfig, origin func(key string) string) {
	scalar := func(attr string, d *string, s string) {
		if s != "" {
			*d = s
			dst.From[attr] = origin(attr)
		}
	}
	scalar("agent", &dst.Agent, src.Agent)
	scalar("container", &dst.Container, src.Container)
	scalar("model", &dst.Model, src.Model)
	scalar("effort", &dst.Effort, src.Effort)
	scalar("max_budget_usd", &dst.MaxBudgetUSD, src.MaxBudgetUSD)
	scalar("ateam_files", &dst.AteamFiles, src.AteamFiles)
	number := func(attr string, d *int, s int) {
		if s != 0 {
			*d = s
			dst.From[attr] = origin(attr)
		}
	}
	number("wildcard_max_paths", &dst.WildcardMaxPaths, src.WildcardMaxPaths)
	number("wildcard_max_entries", &dst.WildcardMaxEntries, src.WildcardMaxEntries)
	if len(src.Command) > 0 {
		dst.Command = slices.Clone(src.Command)
		dst.From["command"] = origin("command")
	}
	set := func(attr string, d *[]string, s []string) {
		for _, entry := range s {
			if slices.Contains(*d, entry) {
				continue
			}
			*d = append(*d, entry)
			dst.From[originKey(attr, entry)] = origin(originKey(attr, entry))
		}
	}
	// Filters are not merged: dst uses the filters src uses.
	for _, name := range src.FilterUses {
		if !slices.Contains(dst.FilterUses, name) {
			dst.FilterUses = append(dst.FilterUses, name)
		}
	}
	dst.hasFilters = dst.hasFilters || src.hasFilters
	dst.Extra = append(dst.Extra, src.Extra...)
	set("domains", &dst.Domains, src.Domains)
	set("deny_domains", &dst.DenyDomains, src.DenyDomains)
	set("listen", &dst.Listen, src.Listen)
	set("mac_services", &dst.Services, src.Services)
	set("mac_sysctls", &dst.Sysctls, src.Sysctls)
	set("mac_system_info", &dst.SystemInfo, src.SystemInfo)
	set("sockets", &dst.Sockets, src.Sockets)
	set("env", &dst.Env, src.Env)
	for _, v := range src.VMs {
		if !slices.ContainsFunc(dst.VMs, func(d ProfileVM) bool { return d.Name == v.Name }) {
			dst.From["vm."+v.Name] = origin("vm." + v.Name)
		}
	}
	dst.VMs = addProfileVMs(slices.Clone(dst.VMs), src.VMs)
	if src.gone != "" {
		dst.gone = src.gone
	}
	set("outside_commands", &dst.OutsideCommands, src.OutsideCommands)
	for _, name := range src.LeftOut {
		dst.LeftOut = appendNew(dst.LeftOut, name)
	}
	// Arguments may repeat on purpose, so they are not deduplicated.
	dst.AgentExtraArgs = append(dst.AgentExtraArgs, src.AgentExtraArgs...)
	dst.ContainerExtraArgs = append(dst.ContainerExtraArgs, src.ContainerExtraArgs...)
}

// ComposeProfiles composes the named profiles in order, then extra on top:
// what a launch with several --profile flags and its own paths runs with.
// The result is named after its profiles ("a+b"), or "(flags)" without one.
func (c *Config) ComposeProfiles(names []string, extra ProfileConfig) (ProfileConfig, error) {
	out := ProfileConfig{Name: "(flags)", Use: names, From: map[string]string{}}
	for _, name := range names {
		p, ok := c.Profiles[name]
		if !ok {
			if hint := c.unknownProfileHint(name); hint != "" {
				return ProfileConfig{}, fmt.Errorf("unknown profile %q%s", name, hint)
			}
			return ProfileConfig{}, fmt.Errorf("unknown profile %q (known: %s)", name, strings.Join(sortedKeys(c.Profiles), ", "))
		}
		if err := usableHere(p); err != nil {
			return ProfileConfig{}, err
		}
		mergeComposed(&out, &p, func(key string) string { return p.From[key] })
	}
	if len(names) > 0 {
		out.Name = strings.Join(names, "+")
	}
	// A model named by a profile is a model of that profile's agent: it does
	// not follow to another agent the command line picks.
	if extra.Agent != "" && out.Model != "" && c.agentOf(&out) != extra.Agent {
		out.Model = ""
		delete(out.From, "model")
	}
	mergeComposed(&out, &extra, func(string) string { return "command line" })
	return out, nil
}

// CurrentProfile, in the place of an outside command, stands for the
// profile of the launch.
const CurrentProfile = "current"

// ComposePlace composes the profiles of an outside command's place, in
// order, then its flags on top. CurrentProfile among names is the launch's
// own composed profile, its flags included. Where a flag of the place and
// one of the launch say the opposite of one path, the place's holds.
// source names the place, for what its flags add. A place has no outside
// commands.
func (c *Config) ComposePlace(names []string, current *ProfileConfig, flags ProfileConfig, source string) (ProfileConfig, error) {
	out := ProfileConfig{Name: strings.Join(names, "+"), Use: names, From: map[string]string{}}
	for _, name := range names {
		if name == CurrentProfile {
			if _, ok := c.Profiles[name]; ok {
				return ProfileConfig{}, fmt.Errorf("a profile is named %q, which stands for the profile of the launch here: rename it", name)
			}
			if current == nil {
				return ProfileConfig{}, fmt.Errorf("%q: there is no launch to take the profile of", name)
			}
			own := *current
			own.Extra = slices.DeleteFunc(slices.Clone(current.Extra), func(rule sandboxpolicy.LaunchRule) bool {
				return slices.ContainsFunc(flags.Extra, func(flag sandboxpolicy.LaunchRule) bool {
					return flag.Path == rule.Path && (flag.Kind == sandboxpolicy.LaunchExclude) != (rule.Kind == sandboxpolicy.LaunchExclude)
				})
			})
			mergeComposed(&out, &own, func(key string) string { return own.From[key] })
			continue
		}
		expanded, _, err := c.ExpandProfiles([]string{name})
		if err != nil {
			return ProfileConfig{}, err
		}
		for _, name := range expanded {
			p, ok := c.Profiles[name]
			if !ok {
				return ProfileConfig{}, fmt.Errorf("unknown profile %q%s", name, c.unknownProfileHint(name))
			}
			if err := usableHere(p); err != nil {
				return ProfileConfig{}, err
			}
			mergeComposed(&out, &p, func(key string) string { return p.From[key] })
		}
	}
	mergeComposed(&out, &flags, func(string) string { return source })
	out.OutsideCommands = nil
	return out, nil
}

// agentOf returns the agent a composed profile runs: its own, else the
// default profile's.
func (c *Config) agentOf(prof *ProfileConfig) string {
	if prof.Agent != "" {
		return prof.Agent
	}
	return c.Profiles[DefaultProfile].Agent
}

// ResolveComposed returns the agent and container blocks a composed
// profile runs with, taking from the default profile what it leaves unset.
func (c *Config) ResolveComposed(prof ProfileConfig) (*ProfileConfig, *AgentConfig, *ContainerConfig, error) {
	return c.resolveBlocks(prof)
}

func (c *Config) resolveBlocks(prof ProfileConfig) (*ProfileConfig, *AgentConfig, *ContainerConfig, error) {
	prof.From = cloneFrom(prof.From)
	if def, ok := c.Profiles[DefaultProfile]; ok {
		if prof.Agent == "" {
			prof.Agent = def.Agent
			prof.From["agent"] = DefaultProfile
		}
		if prof.Container == "" {
			prof.Container = def.Container
			prof.From["container"] = DefaultProfile
		}
	}
	ac, ok := c.Agents[prof.Agent]
	if !ok {
		return nil, nil, nil, fmt.Errorf("profile %q references unknown agent %q", prof.Name, prof.Agent)
	}
	if name := AgentProfilePrefix + ac.TypeName(); prof.FilterAgent == "" {
		if _, ok := c.Profiles[name]; ok {
			prof.FilterAgent = name
		}
	}
	cc, ok := c.Containers[prof.Container]
	if !ok {
		return nil, nil, nil, fmt.Errorf("profile %q references unknown container %q", prof.Name, prof.Container)
	}
	return &prof, &ac, &cc, nil
}

func cloneFrom(from map[string]string) map[string]string {
	out := make(map[string]string, len(from)+2)
	for k, v := range from {
		out[k] = v
	}
	return out
}

// ProfilesDefinedIn returns the names of the profiles a file defines,
// sorted: what `--profile FILE` selects.
func (c *Config) ProfilesDefinedIn(file string) []string {
	var names []string
	for name := range c.Profiles {
		if slices.Contains(c.profileLayers(name), file) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// ProfileOverrides returns the profiles a file defines that other layers
// define too, each with those layers, sorted: loaded by path, the file
// adds to their profile instead of defining a new one.
func (c *Config) ProfileOverrides(file string) map[string][]string {
	out := map[string][]string{}
	for _, name := range c.ProfilesDefinedIn(file) {
		others := slices.DeleteFunc(c.profileLayers(name), func(layer string) bool { return layer == file })
		if len(others) > 0 {
			out[name] = others
		}
	}
	return out
}

// profileLayers returns the layers that set an attribute of a profile,
// sorted.
func (c *Config) profileLayers(name string) []string {
	prefix := "profile." + name + "."
	var layers []string
	for key, chain := range c.Sources {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		for _, src := range chain {
			if !slices.Contains(layers, src.Layer) {
				layers = append(layers, src.Layer)
			}
		}
	}
	slices.Sort(layers)
	return layers
}

// ChatProfile names the profile an attended agent gets on top of its own:
// what a person at the terminal uses and an unattended run does not (the
// clipboard, to paste an image or copy an answer).
const ChatProfile = "capability/clipboard"

// WithChatProfile returns prof with the services of ChatProfile added,
// when that profile exists.
func (c *Config) WithChatProfile(prof ProfileConfig) ProfileConfig {
	own, ok := c.Profiles[ChatProfile]
	if !ok {
		return prof
	}
	prof.From = maps.Clone(prof.From)
	prof.Services = slices.Clone(prof.Services)
	for _, group := range own.Services {
		if !slices.Contains(prof.Services, group) {
			prof.Services = append(prof.Services, group)
			prof.From[originKey("mac_services", group)] = own.From[originKey("mac_services", group)]
		}
	}
	return prof
}

// renamedProfiles are built-in profiles that have another name now.
var renamedProfiles = map[string]string{
	"desktop/clipboard": ChatProfile,
	"tools/docker":      "capability/docker-host-danger",
	"tools/docker-vm":   "capability/docker-project",
}

// splitProfiles are built-in profiles that are gone for two that say
// what the one left to guess: the hint names both.
var splitProfiles = map[string]string{
	"capability/docker": `it is "capability/docker-project" (the working folder mounted in the VM, writable) or "capability/docker-no-mounts" (no folder of this machine in the VM) now`,
}

func renamedHint(name string) string {
	if now, ok := renamedProfiles[name]; ok {
		return fmt.Sprintf(": it is %q now", now)
	}
	if now, ok := splitProfiles[name]; ok {
		return ": " + now
	}
	return ""
}

// unknownProfileHint is what an error about an unknown profile adds: its
// new name, or the profiles a saved file of that name defines.
func (c *Config) unknownProfileHint(name string) string {
	if hint := renamedHint(name); hint != "" {
		return hint
	}
	return c.profileFileHint(name)
}

// profileFileHint names the profiles defined by a loaded file of a
// profiles folder named after name (as `ateam profile save` names its
// files): a profile is named by its block, not by its file.
func (c *Config) profileFileHint(name string) string {
	want := strings.ReplaceAll(name, "/", "_") + ".hcl"
	for _, layer := range c.Layers {
		if !layer.Found || filepath.Base(layer.Label) != want || filepath.Base(filepath.Dir(layer.Label)) != ProfilesSubdir {
			continue
		}
		defined := c.ProfilesDefinedIn(layer.Label)
		if len(defined) == 0 {
			continue
		}
		quoted := make([]string, len(defined))
		for i, d := range defined {
			quoted[i] = strconv.Quote(d)
		}
		what := "profile"
		if len(defined) > 1 {
			what = "profiles"
		}
		return fmt.Sprintf(": %s defines %s %s (a profile is named by its block, not by its file)", layer.Label, what, strings.Join(quoted, ", "))
	}
	return ""
}

// UseTree is the profiles of a composition as they include each other,
// one a line, indented under the profile that uses it. A profile used
// twice is listed where it comes first.
func (c *Config) UseTree(names []string) []string {
	var out []string
	seen := map[string]bool{}
	var walk func(names []string, depth int)
	walk = func(names []string, depth int) {
		for _, name := range names {
			if seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, strings.Repeat("  ", depth)+name)
			walk(c.Profiles[name].Use, depth+1)
		}
	}
	walk(names, 0)
	return out
}

// AgentProfilePrefix names the profiles holding what an agent type needs
// under a sandbox backend: its own files and API hosts ("agent/claude").
const AgentProfilePrefix = "agent/"

// WithAgentProfile returns prof with the agent/<type> profile merged in
// beneath it, when one exists: a sandboxed agent must reach its own files
// whatever profile launched it. For the filters the order is the other
// way: the agent's profile uses the filters of prof.
func (c *Config) WithAgentProfile(prof ProfileConfig, agentType string) ProfileConfig {
	own, ok := c.Profiles[AgentProfilePrefix+agentType]
	if !ok {
		return prof
	}
	out := ProfileConfig{Name: prof.Name, Use: prof.Use, From: map[string]string{}}
	mergeComposed(&out, &own, func(key string) string { return own.From[key] })
	mergeComposed(&out, &prof, func(key string) string { return prof.From[key] })
	// The agent's filters are not beside the profile's: they use them.
	out.FilterUses = slices.DeleteFunc(slices.Clone(prof.FilterUses), func(name string) bool { return name == own.Name })
	out.FilterAgent, out.FilterAgentAdded = own.Name, true
	before := prof.withoutAgent()
	out.beforeAgent = &before
	return out
}

// withoutAgent returns the hosts of the profile without those ateam added
// for its agent. Those the user's profiles name stay.
func (p *ProfileConfig) withoutAgent() ProfileConfig {
	if p.beforeAgent != nil {
		return *p.beforeAgent
	}
	return ProfileConfig{Domains: p.Domains, DenyDomains: p.DenyDomains}
}
