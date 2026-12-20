package runtime

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ateam/internal/sandboxpolicy"
)

func loadLayer(t *testing.T, hcl string) (*Config, error) {
	t.Helper()
	dir := t.TempDir()
	writeLayer(t, dir, hcl)
	return Load([]string{dir})
}

func TestProfileUseAddsListsAndNearestScalarWins(t *testing.T) {
	cfg, err := loadLayer(t, `
profile "go" {
  write_filter = "~/go/pkg"
  domains      = ["proxy.golang.org"]
  model        = "sonnet"
}
profile "node" {
  write_filter = <<-EOF
    ~/.npm
    ~/go/pkg
  EOF
  domains = ["registry.npmjs.org", "proxy.golang.org"]
  model   = "haiku"
}
profile "proj" {
  use          = ["go", "node"]
  write_filter = "~/dotfiles"
  read_filter  = "exclude ~/other"
  domains      = ["example.com"]
  command      = ["make", "test"]
}
profile "pinned" {
  use   = ["proj"]
  model = "opus"
}
`)
	if err != nil {
		t.Fatal(err)
	}
	proj := cfg.Profiles["proj"]
	if want := []string{"proxy.golang.org", "registry.npmjs.org", "example.com"}; !slices.Equal(proj.Domains, want) {
		t.Errorf("domains = %v, want %v", proj.Domains, want)
	}
	// A profile keeps its own filters: the library combines them with the
	// filters of the profiles it uses.
	if proj.WriteFilter != "~/dotfiles" || proj.ReadFilter != "exclude ~/other" || !slices.Equal(proj.FilterUses, []string{"proj"}) {
		t.Errorf("filters: write %q, read %q, uses %v", proj.WriteFilter, proj.ReadFilter, proj.FilterUses)
	}
	filters, err := cfg.FilterSource().Resolve(sandboxpolicy.Launch{Profiles: proj.FilterUses}, "/work", "/home/u")
	if err != nil {
		t.Fatal(err)
	}
	var write []string
	for _, r := range filters.Write {
		write = append(write, r.Path+" "+r.Source)
	}
	if want := []string{"/home/u/dotfiles proj", "/home/u/go/pkg go", "/home/u/.npm node"}; !slices.Equal(write, want) {
		t.Errorf("combined write filter = %v, want %v", write, want)
	}
	if len(filters.Read) != 1 || filters.Read[0].Include || filters.Read[0].Path != "/home/u/other" {
		t.Errorf("combined read filter = %+v", filters.Read)
	}
	if proj.Model != "haiku" {
		t.Errorf("model = %q, want the later use (haiku)", proj.Model)
	}
	if got := proj.EntryOrigin("domains", "proxy.golang.org"); got != "go" {
		t.Errorf("origin of proxy.golang.org = %q, want go", got)
	}
	if got := proj.Origin("model"); got != "node" {
		t.Errorf("origin of model = %q, want node", got)
	}
	pinned := cfg.Profiles["pinned"]
	if pinned.Model != "opus" || pinned.Origin("model") != "pinned" {
		t.Errorf("own scalar must win: model=%q from %q", pinned.Model, pinned.Origin("model"))
	}
	if !slices.Equal(pinned.Command, []string{"make", "test"}) || pinned.Origin("command") != "proj" {
		t.Errorf("command = %v from %q", pinned.Command, pinned.Origin("command"))
	}
	if !pinned.HasPolicy() {
		t.Error("pinned inherits a policy")
	}
}

// A profile whose only rules are the filters of a profile it uses still
// has a policy; one with empty filters has none.
func TestHasPolicyFromFilters(t *testing.T) {
	cfg, err := loadLayer(t, `
profile "rules" { read_filter = "exclude ~/x" }
profile "user"  { use = ["rules"] }
profile "blank" {
  read_filter  = "# nothing yet"
  write_filter = ""
}
`)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"rules": true, "user": true, "blank": false} {
		p := cfg.Profiles[name]
		if p.HasPolicy() != want {
			t.Errorf("%s: HasPolicy = %v, want %v", name, p.HasPolicy(), want)
		}
	}
	composed, err := cfg.ComposeProfiles([]string{"blank", "user"}, ProfileConfig{})
	if err != nil || !composed.HasPolicy() || !slices.Equal(composed.FilterUses, []string{"blank", "user"}) {
		t.Errorf("composed: HasPolicy %v, uses %v, %v", composed.HasPolicy(), composed.FilterUses, err)
	}
}

// The filters of every profile are checked when the configuration loads.
func TestProfileFilterErrorsAtLoad(t *testing.T) {
	for name, tc := range map[string]struct{ hcl, want string }{
		"the old lists":             {`profile "a" { read = ["~/x"] }`, "read"},
		"a root line":               {"profile \"a\" { read_filter = \"root ~\\nexclude ./x\" }", "no root line"},
		"version 1":                 {"profile \"a\" { write_filter = \"version 1\\n/x\" }", "autoversion filter convert"},
		"a type":                    {`profile "a" { read_filter = "exclude f:./.env" }`, "no f: or d: on a literal path"},
		"a wildcard":                {`profile "a" { read_filter = "exclude ~/**/.env" }`, "** directly under ~ or /"},
		"a contradiction":           {"profile \"a\" { read_filter = \"exclude ~/x\" }\nprofile \"b\" {\n  use = [\"a\"]\n  read_filter = \"~/x\"\n}", "contradiction"},
		"read and write":            {"profile \"a\" {\n  read_filter = \"exclude ~/x\"\n  write_filter = \"~/x\"\n}", "the read filter excludes a path that the write filter includes"},
		"a profile on use":          {"profile \"a\" {}\nprofile \"b\" { read_filter = \"use a\" }", "a is a profile"},
		"a sibling's override":      {"profile \"a\" { write_filter = \"override include ~/.ssh\" }\nprofile \"b\" { use = [\"sandbox/secrets\", \"a\"] }", "contradiction"},
		"over the agent's override": {"profile \"t/top\" {\n  use = [\"sandbox/nono/open\", \"agent/claude\"]\n  read_filter = \"exclude ~/Library/Keychains\"\n}", "contradiction"},
		"a filter's name":           {"profile \"a\" {}\nfilter \"a\" { rules = \"version 2\\n~/x\" }", "name of a profile"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadLayer(t, tc.hcl)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("want a load error containing %q, got %v", tc.want, err)
			}
		})
	}
	// Warnings do not stop the load.
	if _, err := loadLayer(t, "profile \"a\" { read_filter = \"max-file-size 1M\\nexclude marker:x\\noverride include ~/y\" }"); err != nil {
		t.Errorf("a filter with what a sandbox ignores must load: %v", err)
	}
}

func TestProfileUseErrors(t *testing.T) {
	for name, tc := range map[string]struct{ hcl, want string }{
		"cycle":   {`profile "a" { use = ["b"] }` + "\n" + `profile "b" { use = ["a"] }`, "a -> b -> a"},
		"self":    {`profile "a" { use = ["a"] }`, "a -> a"},
		"unknown": {`profile "a" { use = ["nope"] }`, `unknown profile "nope"`},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadLayer(t, tc.hcl)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("want an error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestFragmentProfileTakesDefaultAgentAndContainer(t *testing.T) {
	cfg, err := loadLayer(t, `profile "go" { write_filter = "~/go/pkg" }`)
	if err != nil {
		t.Fatal(err)
	}
	prof, ac, cc, err := cfg.ResolveProfile("go")
	if err != nil {
		t.Fatal(err)
	}
	def := cfg.Profiles[DefaultProfile]
	if ac.Name != def.Agent || cc.Name != def.Container {
		t.Errorf("got agent %q container %q, want the default profile's %q %q", ac.Name, cc.Name, def.Agent, def.Container)
	}
	if prof.Origin("agent") != DefaultProfile {
		t.Errorf("agent origin = %q", prof.Origin("agent"))
	}
	if cfg.Profiles["go"].Agent != "" {
		t.Error("the stored profile must stay a fragment")
	}
}

func TestComposeProfilesFromFlags(t *testing.T) {
	cfg, err := loadLayer(t, `
profile "go" {
  write_filter = "~/go/pkg"
  domains      = ["proxy.golang.org"]
}
profile "docker2" {
  agent     = "claude"
  container = "docker"
}
`)
	if err != nil {
		t.Fatal(err)
	}
	flag := sandboxpolicy.LaunchRule{Kind: sandboxpolicy.LaunchWrite, Path: "/tmp/x", Source: "command line", Flag: "--write /tmp/x"}
	p, err := cfg.ComposeProfiles([]string{"docker2", "go"}, ProfileConfig{Extra: []sandboxpolicy.LaunchRule{flag}, Domains: []string{"example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.Container != "docker" || !slices.Equal(p.Domains, []string{"proxy.golang.org", "example.com"}) {
		t.Errorf("got container %q domains %v", p.Container, p.Domains)
	}
	// The launch uses the filters of its profiles, and keeps its own
	// rules beside them.
	if !slices.Equal(p.FilterUses, []string{"docker2", "go"}) || !slices.Equal(p.Extra, []sandboxpolicy.LaunchRule{flag}) || p.ReadFilter+p.WriteFilter != "" {
		t.Errorf("filter uses %v, extra %v, own filters %q %q", p.FilterUses, p.Extra, p.ReadFilter, p.WriteFilter)
	}
	if p.EntryOrigin("domains", "example.com") != "command line" {
		t.Errorf("origin = %q", p.EntryOrigin("domains", "example.com"))
	}
	// The agent's own profile is used beneath the launch's.
	withAgent := cfg.WithAgentProfile(p, "claude")
	if !slices.Equal(withAgent.FilterUses, []string{"docker2", "go"}) || withAgent.FilterAgent != "agent/claude" || !withAgent.FilterAgentAdded || len(withAgent.Extra) != 1 {
		t.Errorf("with the agent profile: uses %v, agent %q, extra %v", withAgent.FilterUses, withAgent.FilterAgent, withAgent.Extra)
	}
	// Listed by the user too: once, at the agent's level.
	listed, err := cfg.ComposeProfiles([]string{"agent/claude", "go"}, ProfileConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if withAgent = cfg.WithAgentProfile(listed, "claude"); !slices.Equal(withAgent.FilterUses, []string{"go"}) || withAgent.FilterAgent != "agent/claude" {
		t.Errorf("listed and added: uses %v, agent %q", withAgent.FilterUses, withAgent.FilterAgent)
	}
	// A resolved profile knows its agent's profile without adding it.
	resolved, _, _, err := cfg.ResolveComposed(listed)
	if err != nil || resolved.FilterAgent != "agent/claude" || resolved.FilterAgentAdded {
		t.Errorf("resolved: agent %q added %v, %v", resolved.FilterAgent, resolved.FilterAgentAdded, err)
	}
	if _, err := cfg.ComposeProfiles([]string{"nope"}, ProfileConfig{}); err == nil {
		t.Error("an unknown profile must be an error")
	}
}

func TestBuiltinProfilesUnchangedByComposition(t *testing.T) {
	cfg, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, p := range cfg.Profiles {
		if strings.Contains(name, "/") {
			continue // the composable sandbox profiles, checked below
		}
		if name == "profile-gen" {
			continue // the run of `ateam profile gen`: built on a sandbox profile on purpose
		}
		if name == "sandbox" {
			// The short name of sandbox/ateam-fence/project: the same
			// profile, by another name.
			short, err := cfg.ComposeProfiles([]string{"sandbox"}, ProfileConfig{})
			if err != nil {
				t.Fatal(err)
			}
			full, err := cfg.ComposeProfiles([]string{"sandbox/ateam-fence/project"}, ProfileConfig{})
			if err != nil {
				t.Fatal(err)
			}
			if short.Container != full.Container || !slices.Equal(short.Domains, full.Domains) || !slices.Equal(short.OutsideCommands, full.OutsideCommands) || short.FilterRules() != full.FilterRules() {
				t.Errorf("sandbox is not sandbox/ateam-fence/project:\n%+v\n%+v", short, full)
			}
			continue
		}
		if p.Agent == "" || p.Container == "" {
			t.Errorf("built-in profile %q lost its agent or container", name)
		}
		if p.HasPolicy() || len(p.Use) > 0 {
			t.Errorf("built-in profile %q gained a policy", name)
		}
	}
}

func TestBuiltinSandboxProfilesCompose(t *testing.T) {
	cfg, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	home, work := "/home/u", "/work/proj"
	for _, backend := range []string{ContainerTypeNono, ContainerTypeFence} {
		p, err := cfg.ComposeProfiles([]string{"sandbox/" + backend + "/open", "agent/claude", "dev/all"}, ProfileConfig{})
		if err != nil {
			t.Fatal(err)
		}
		prof, _, cc, err := cfg.ResolveComposed(p)
		if err != nil {
			t.Fatal(err)
		}
		if cc.Type != backend {
			t.Errorf("container type = %q", cc.Type)
		}
		for _, host := range []string{"api.anthropic.com", "platform.claude.com"} {
			if !slices.Contains(prof.Domains, host) {
				t.Errorf("domains lack %s: %v", host, prof.Domains)
			}
		}
		filters, err := cfg.FilterSource().Resolve(sandboxpolicy.Launch{Profiles: prof.FilterUses, Agent: prof.FilterAgent, AddAgent: prof.FilterAgentAdded}, work, home)
		if err != nil {
			t.Fatal(err)
		}
		excluded, readable, writable := map[string]string{}, map[string]string{}, map[string]string{}
		for _, r := range filters.Read {
			if r.Include {
				readable[r.Path] = r.Source
			} else {
				excluded[r.Path] = r.Source
			}
		}
		for _, r := range filters.Write {
			if !r.Include {
				t.Errorf("no built-in write filter excludes: %+v", r)
			}
			writable[r.Path] = r.Source
		}
		for path, source := range map[string]string{
			"/home/u/.ssh": "sandbox/secrets", "/home/u/.zsh_history": "sandbox/secrets",
			"/home/u/Library/Application Support": "sandbox/secrets", "/home/u/.config/gh": "sandbox/secrets",
			"/Volumes": "sandbox/secrets", "/run/user": "sandbox/secrets", "/var/run/docker.sock": "sandbox/secrets",
			"/home/u/.local/state/herdr-core": "sandbox/secrets",
			"/home/u/Documents":               "sandbox/private-files", "/home/u/Pictures": "sandbox/private-files",
			"/home/u/Movies": "sandbox/private-files", "/home/u/Music": "sandbox/private-files",
			"/home/u/Library/Mobile Documents": "sandbox/private-files", "/home/u/Library/Mail": "sandbox/private-files",
			"/home/u/.thunderbird": "sandbox/private-files",
		} {
			if excluded[path] != source {
				t.Errorf("%s: excluded by %q, want %q", path, excluded[path], source)
			}
		}
		if readable["/home/u/Library/Application Support/go"] != "dev/go" {
			t.Errorf("readable = %v", readable)
		}
		for path, source := range map[string]string{
			"/home/u/.claude": "agent/claude", "/home/u/go/pkg": "dev/go", "/home/u/.npm": "dev/node",
			"/home/u/.cargo/registry": "dev/rust", "/home/u/.cache/uv": "dev/python", "/home/u/.cache/deno": "dev/deno",
			// Claude's override opens the login keychain, which
			// sandbox/secrets excludes by the same path.
			"/home/u/Library/Keychains": "agent/claude",
		} {
			if writable[path] != source {
				t.Errorf("%s: writable by %q, want %q", path, writable[path], source)
			}
		}
		if _, closed := excluded["/home/u/Library/Keychains"]; closed {
			t.Error("the keychain folder is still excluded with agent/claude")
		}
		if len(filters.Warnings) != 0 {
			t.Errorf("the built-in profiles draw warnings: %v", filters.Warnings)
		}
	}
	// Without Claude's profile the keychains stay closed, and the built-in
	// profiles use no named filter.
	filters, err := cfg.FilterSource().Resolve(sandboxpolicy.Launch{Profiles: []string{"sandbox/nono/open"}}, work, home)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(filters.Read, func(r sandboxpolicy.FilterRule) bool { return !r.Include && r.Path == "/home/u/Library/Keychains" }) {
		t.Error("sandbox/secrets must exclude the keychains")
	}
	if len(cfg.Filters) != 0 {
		t.Errorf("built-in named filters: %v", cfg.Filters)
	}
	for _, gone := range []string{"sandbox/fence", "sandbox/fence/open", "agent/secrets"} {
		if _, ok := cfg.Profiles[gone]; ok {
			t.Errorf("profile %q is still there", gone)
		}
	}
}

// A profile redeclared in a later layer replaces the attributes it
// writes: a user's sandbox/private-files replaces the built-in list as a
// whole, for every profile that uses it.
func TestLayerReplacesPrivateFiles(t *testing.T) {
	cfg, err := loadLayer(t, `profile "sandbox/private-files" { read_filter = "exclude ~/Private" }`)
	if err != nil {
		t.Fatal(err)
	}
	filters, err := cfg.FilterSource().Resolve(sandboxpolicy.Launch{Profiles: []string{"sandbox/ateam-fence/open"}}, "/work", "/home/u")
	if err != nil {
		t.Fatal(err)
	}
	var private []string
	for _, r := range filters.Read {
		if r.Source == "sandbox/private-files" {
			private = append(private, r.Path)
		}
	}
	if !slices.Equal(private, []string{"/home/u/Private"}) {
		t.Errorf("private files = %v", private)
	}
	if !slices.ContainsFunc(filters.Read, func(r sandboxpolicy.FilterRule) bool { return r.Path == "/home/u/.ssh" }) {
		t.Error("sandbox/secrets is left as it is")
	}
}

// The nearer layer wins per attribute, and an empty string is a set value:
// a project layer redeclares the secrets, and clears the private files.
func TestProjectLayerRedeclaresBuiltinLists(t *testing.T) {
	user, project := t.TempDir(), t.TempDir()
	writeLayer(t, user, `profile "sandbox/private-files" { read_filter = "exclude ~/Private" }`)
	writeLayer(t, project, `
profile "sandbox/secrets" {
  read_filter = <<-EOF
    exclude ~/.ssh
    exclude ./.env
  EOF
}
profile "sandbox/private-files" { read_filter = "" }
`)
	cfg, err := Load([]string{user, project})
	if err != nil {
		t.Fatal(err)
	}
	if p := cfg.Profiles["sandbox/private-files"]; p.ReadFilter != "" || p.HasPolicy() {
		t.Errorf("an empty read_filter in the nearer layer clears the list: %q", p.ReadFilter)
	}
	filters, err := cfg.FilterSource().Resolve(sandboxpolicy.Launch{Profiles: []string{"sandbox/ateam-fence/open"}}, "/work", "/home/u")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range filters.Read {
		got = append(got, r.Written+" "+r.Source)
	}
	if want := []string{"include ~ sandbox/ateam-fence/open", "exclude ~/.ssh sandbox/secrets", "exclude ./.env sandbox/secrets"}; !slices.Equal(got, want) {
		t.Errorf("read filter = %v, want %v", got, want)
	}
	// With the built-in secrets gone, Claude's override of the keychain
	// folder replaces nothing. It is a built-in profile's line, not one
	// the user wrote: nothing is said.
	filters, err = cfg.FilterSource().Resolve(sandboxpolicy.Launch{Profiles: []string{"sandbox/ateam-fence/open"}, Agent: "agent/claude", AddAgent: true}, "/work", "/home/u")
	if err != nil || len(filters.Warnings) != 0 {
		t.Errorf("warnings = %v, %v", filters.Warnings, err)
	}
}

// A filter file of a layer is a named filter, and a filter block in the
// layer's ateam.hcl replaces the file of the same name.
func TestLayerFilterFilesOverride(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "filters", "dev"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"dev/caches.filter": "version 2\n~/mygo\n",
		"dev/mine.filter":   "version 2\n~/mine\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, "filters", name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeLayer(t, dir, "filter \"dev/mine\" {\n  rules = \"version 2\\n~/block\\n\"\n}\n")
	cfg, err := Load([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cfg.Filters["dev/caches"], "~/mygo") {
		t.Errorf("the layer's file is a named filter: %q", cfg.Filters["dev/caches"])
	}
	if !strings.Contains(cfg.Filters["dev/mine"], "~/block") {
		t.Errorf("the filter block must replace the layer's file: %q", cfg.Filters["dev/mine"])
	}
}

func TestFilterBlocks(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "secrets.filter"), []byte("version 2\nexclude ~/.ssh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeLayer(t, dir, `
filter "my/secrets" {
  file = "secrets.filter"
}
filter "my/go-write" {
  rules = <<-EOF
    version 2
    ~/go/pkg
  EOF
}
profile "p" {
  read_filter = "use my/secrets"
  write_filter = <<-EOF
    use my/go-write
    ~/x
  EOF
}
`)
	cfg, err := Load([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cfg.Filters["my/secrets"], "exclude ~/.ssh") || !strings.Contains(cfg.Filters["my/go-write"], "~/go/pkg") {
		t.Errorf("filters = %v", cfg.Filters)
	}
	filters, err := cfg.FilterSource().Resolve(sandboxpolicy.Launch{Profiles: []string{"p"}}, "/work", "/home/u")
	if err != nil || len(filters.Read) != 1 || filters.Read[0].Source != "filter my/secrets" || len(filters.Write) != 2 {
		t.Errorf("the profile's filters use the named ones: %+v, %v", filters, err)
	}

	for name, tc := range map[string]struct{ hcl, want string }{
		"both":     {"filter \"f\" {\n  file = \"a\"\n  rules = \"version 2\"\n}", "one of file or rules"},
		"neither":  {`filter "f" {}`, "one of file or rules"},
		"missing":  {`filter "f" { file = "nope.filter" }`, "nope.filter"},
		"wildcard": {`filter "f" { rules = "version 2\nexclude /**/*.pem\n" }`, "** directly under ~ or /"},
		"version1": {`filter "f" { rules = "version 1\nexclude /x\n" }`, "autoversion filter convert"},
		"no line":  {`filter "f" { rules = "exclude ~/x\n" }`, "starts with `version 2`"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadLayer(t, tc.hcl)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("want a load error containing %q, got %v", tc.want, err)
			}
		})
	}
}

// A file loaded by path that redeclares a profile of a layer adds to it:
// ProfileOverrides names the layers, and not for a profile of its own.
func TestProfileOverrides(t *testing.T) {
	file := filepath.Join(t.TempDir(), "mine.hcl")
	hcl := `
profile "cheap" { effort = "low" }
profile "mine"  { model = "sonnet" }
`
	if err := os.WriteFile(file, []byte(hcl), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadWithFiles(nil, []string{file})
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.ProfilesDefinedIn(file); !slices.Equal(got, []string{"cheap", "mine"}) {
		t.Errorf("defined in the file: %v", got)
	}
	got := cfg.ProfileOverrides(file)
	if len(got) != 1 || !slices.Equal(got["cheap"], []string{BuiltinLayer}) {
		t.Errorf("overrides = %v, want cheap of the built-in layer only", got)
	}
}

// A profile is named by its block: a name that is only a saved file's is
// unknown, and the error names the file and the profile it defines.
func TestUnknownProfileNamesTheFileOfThatName(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, ProfilesSubdir, "targy_sandbox.hcl")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`profile "targy" { model = "sonnet" }`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	want := file + ` defines profile "targy"`
	if _, err := cfg.ComposeProfiles([]string{"targy_sandbox"}, ProfileConfig{}); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("--profile targy_sandbox: %v, want it to hold %q", err, want)
	}
	if _, _, _, err := cfg.ResolveProfile("targy_sandbox"); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("ResolveProfile: %v, want it to hold %q", err, want)
	}
	if _, err := cfg.ComposeProfiles([]string{"nothing"}, ProfileConfig{}); err == nil || !strings.Contains(err.Error(), "(known: ") {
		t.Errorf("a name with no file of its own: %v, want the known profiles", err)
	}
	writeLayer(t, dir, `profile "mine" { use = ["targy_sandbox"] }`)
	if _, err := Load([]string{dir}); err == nil || !strings.Contains(err.Error(), `uses unknown profile "targy_sandbox": `+want) {
		t.Errorf("use = [\"targy_sandbox\"]: %v", err)
	}
}

// A profile with an os gives nothing, through use, on another system: its
// outside commands and filters are left out, and said to be. Selected
// directly there, it is an error. os is not passed on through use.
func TestProfileForAnotherOS(t *testing.T) {
	was := HostOS
	HostOS = "macos"
	t.Cleanup(func() { HostOS = was })
	cfg, err := loadLayer(t, `
profile "logs" { use = ["logs/macos", "logs/linux"] }
profile "logs/macos" {
  os               = "macos"
  outside_commands = ["mac-logs => log show @ unsandboxed"]
}
profile "logs/linux" {
  os               = "linux"
  outside_commands = ["linux-logs => journalctl @ unsandboxed"]
  read_filter      = "/var/log/journal"
}
`)
	if err != nil {
		t.Fatal(err)
	}
	logs := cfg.Profiles["logs"]
	if !slices.Equal(logs.OutsideCommands, []string{"mac-logs => log show @ unsandboxed"}) || !slices.Equal(logs.Use, []string{"logs/macos"}) ||
		!slices.Equal(logs.LeftOut, []string{"logs/linux"}) || logs.OS != "" {
		t.Errorf("logs = use %v, left out %v, outside %v, os %q", logs.Use, logs.LeftOut, logs.OutsideCommands, logs.OS)
	}
	if got := cfg.FilterSource().Profiles["logs"].Use; slices.Contains(got, "logs/linux") {
		t.Errorf("the filters of logs use %v", got)
	}
	want := `profile "logs/linux" is for linux, and this system is macos`
	if _, err := cfg.ComposeProfiles([]string{"logs/linux"}, ProfileConfig{}); err == nil || err.Error() != want {
		t.Errorf("--profile logs/linux: %v", err)
	}
	if _, _, _, err := cfg.ResolveProfile("logs/linux"); err == nil || err.Error() != want {
		t.Errorf("ResolveProfile: %v", err)
	}
}

// An os that is no system is an error at load, with the file: a typo
// would leave the profile out everywhere.
func TestProfileOSIsChecked(t *testing.T) {
	_, err := loadLayer(t, `profile "x" { os = "darwin" }`)
	if err == nil || !strings.Contains(err.Error(), `os = "darwin": want "macos" or "linux" (macOS is "macos")`) || !strings.Contains(err.Error(), "ateam.hcl:1") {
		t.Errorf("os = darwin: %v", err)
	}
	if _, err := loadLayer(t, `profile "x" { os = "windows" }`); err == nil {
		t.Error("os = windows must be refused")
	}
}
