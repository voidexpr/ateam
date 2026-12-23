package cmd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ateam/internal/runtime"
)

func TestExtractGenFile(t *testing.T) {
	file := "// # p\n// note\nprofile \"p\" {\n  use = [\"dev/go\"]\n}\n"
	for name, output := range map[string]string{
		"as is":                  file,
		"text around":            "Here is the file:\n\n" + file + "\nLet me know.",
		"fenced":                 "Done.\n```hcl\n" + file + "```\nThat's it.",
		"fenced, a fence before": "```\nnot it\n```\n```hcl\n" + file + "```",
	} {
		if got := extractGenFile(output); got != file {
			t.Errorf("%s: got\n%q\nwant\n%q", name, got, file)
		}
	}
}

func TestGenRun(t *testing.T) {
	launchFixture(t)
	cfg, err := runtime.Load(envLayers(nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ agent, profile, onTop string }{
		{"", genProfileDefault, ""},
		{"claude", genProfileDefault, ""},
		{"codex", genProfileDefault + "/codex", ""},
		{"claude-isolated", genProfileDefault, "claude-isolated"}, // a claude agent: profile-gen's arguments fit it
	} {
		profile, onTop, err := genRun(cfg, genProfileDefault, tc.agent, false)
		if err != nil || profile != tc.profile || onTop != tc.onTop {
			t.Errorf("--gen-agent %q: %q + %q, %v; want %q + %q", tc.agent, profile, onTop, err, tc.profile, tc.onTop)
		}
	}
	for name, tc := range map[string]struct {
		agent      string
		profileSet bool
		want       string
	}{
		"another type, no profile of its own": {"codex-tmux", false, `profile "profile-gen/codex-tmux"`},
		"no such agent":                       {"nope", false, "no such agent"},
		"with --gen-profile":                  {"codex", true, "choose one"},
	} {
		if _, _, err := genRun(cfg, genProfileDefault, tc.agent, tc.profileSet); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want an error with %q", name, err, tc.want)
		}
	}
}

func TestGenAgentError(t *testing.T) {
	for output, want := range map[string]string{
		"ERROR: every read fails: sandbox_apply: Operation not permitted": "every read fails: sandbox_apply: Operation not permitted",
		"I could not read the files.\n\nERROR: no file readable\n":        "no file readable",
		"ERROR:":                       "no reason given",
		"// # p\nprofile \"p\" {\n}\n": "",
		"// ERROR: in a note\nprofile \"p\" {\n}\n":    "",
		"ERROR: first\nprofile \"p\" {\n  use = []\n}": "",
	} {
		reason, failed := genAgentError(output)
		if reason != want || failed != (want != "") {
			t.Errorf("genAgentError(%q) = %q, %v; want %q", output, reason, failed, want)
		}
	}
}

func TestFilterLineKey(t *testing.T) {
	for line, want := range map[string]string{
		"~/x":                                  "include ~/x",
		"  include ~/x   # why":                "include ~/x",
		"~/Library/Application Support/go # x": "include ~/Library/Application Support/go",
		"exclude ./a\t# tab comment":           "exclude ./a",
		"override include ~/.ssh/config":       "override include ~/.ssh/config",
		"# only a comment":                     "",
		"":                                     "",
	} {
		if got := filterLineKey(line); got != want {
			t.Errorf("filterLineKey(%q) = %q, want %q", line, got, want)
		}
	}
}

func TestGenRequirementsBase(t *testing.T) {
	work := launchFixture(t)
	layers := envLayers(nil)
	for _, tc := range []struct {
		profiles []string
		want     []string
	}{
		{nil, []string{genBaseProfile}},
		{[]string{"dev/go"}, []string{genBaseProfile, "dev/go"}},
		{[]string{"sandbox/nono/project", "dev/go"}, []string{"sandbox/nono/project", "dev/go"}},
	} {
		req, err := genRequirements(&launchFlags{profiles: tc.profiles}, "p", layers, work)
		if err != nil {
			t.Fatalf("%v: %v", tc.profiles, err)
		}
		if !slices.Equal(req.use, tc.want) {
			t.Errorf("%v: use %v, want %v", tc.profiles, req.use, tc.want)
		}
	}
	if _, err := genRequirements(&launchFlags{profiles: []string{"docker"}}, "p", layers, work); err == nil {
		t.Error("a profile with a docker container must be refused")
	}
	f := &launchFlags{ruleFlags: ruleFlags{write: []string{"~/cache"}, read: []string{"~/.ssh/config"}, domains: []string{"example.com"}}}
	req, err := genRequirements(f, "p", layers, work)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(req.write, []string{"include ~/cache"}) || !slices.Equal(req.read, []string{"include ~/.ssh/config"}) {
		t.Errorf("filter lines: read %v write %v", req.read, req.write)
	}
	if !strings.Contains(req.base, "example.com") {
		t.Errorf("the base, composed, lacks the domain:\n%s", req.base)
	}
}

// writeGen writes an answer where checkGenerated reads it.
func writeGen(t *testing.T, answer string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gen.hcl")
	if err := os.WriteFile(path, []byte(answer), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// programOnPath puts a stand-in for the program name first on the PATH.
func programOnPath(t *testing.T, name string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestCheckGenerated(t *testing.T) {
	work := launchFixture(t)
	// The profiles under test have outside commands: the broker's socket
	// needs a short path, which a test's temporary folder may not give.
	shortHome(t)
	// An outside command's program must be in PATH: gh may not be installed.
	programOnPath(t, "gh")
	layers := envLayers(nil)
	f := &launchFlags{profiles: []string{"dev/go"}, ruleFlags: ruleFlags{domains: []string{"example.com"}, outside: []string{"make release @ unsandboxed"}}}
	req, err := genRequirements(f, "myproj", layers, work)
	if err != nil {
		t.Fatal(err)
	}
	good := `// # myproj: sandbox profile
// ## Decisions
// - dev/go
profile "myproj" {
  use = ["sandbox/ateam-fence/project", "dev/go", "dev/node"]
  read_filter = <<-EOF
    ~/.config/tool   # its settings
  EOF
  write_filter = <<-EOF
    ~/.cache/tool    # its cache
  EOF
  domains = [
    "example.com",
    "registry.example.org", // the registry
  ]
  outside_commands = [
    "make release @ unsandboxed",
    "make build-all @ unsandboxed",
    "gh * @ unsandboxed",
  ]
}
`
	warnings, err := checkGenerated(good, writeGen(t, good), req, layers)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(warnings, "\n")
	for _, want := range []string{"~/.cache/tool: writes outside the project", `"make build-all @ unsandboxed" runs with no sandbox`, `"gh * @ unsandboxed"`} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings lack %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "make release") {
		t.Errorf("an entry of the command line must draw no warning:\n%s", joined)
	}

	for name, tc := range map[string]struct{ from, to, want string }{
		"a required domain missing": {`    "example.com",` + "\n", "", "domains"},
		"the base reordered":        {`"sandbox/ateam-fence/project", "dev/go"`, `"dev/go", "sandbox/ateam-fence/project"`, "use must start with"},
		"another name":              {`profile "myproj"`, `profile "other"`, "named"},
		"a container":               {"  use =", "  container = \"none\"\n  use =", "container"},
		"a command":                 {"  use =", "  command = [\"make\"]\n  use =", "command"},
		"a container block":         {"  use =", "  container \"x\" {}\n  use =", "one vm block at most"},
		"an agent block":            {"profile \"myproj\" {", "agent \"claude\" {\n}\nprofile \"myproj\" {", "one profile block"},
		"a write of the home":       {"~/.cache/tool    # its cache", "~", "writable"},
	} {
		bad := strings.Replace(good, tc.from, tc.to, 1)
		if bad == good {
			t.Fatalf("%s: the replacement changed nothing", name)
		}
		if _, err := checkGenerated(bad, writeGen(t, bad), req, layers); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want one with %q", name, err, tc.want)
		}
	}
}

// A generated profile may hold one vm block, whose mounts are looked at.
func TestCheckGeneratedVM(t *testing.T) {
	work := launchFixture(t)
	shortHome(t)
	layers := envLayers(nil)
	req, err := genRequirements(&launchFlags{}, "myproj", layers, work)
	if err != nil {
		t.Fatal(err)
	}
	text := `profile "myproj" {
  use = ["sandbox/ateam-fence/project", "dev/go", "capability/docker-no-mounts"]
  vm "docker" {
    mounts          = ["./:w", "~/data"]
    domains         = ["ghcr.io"]
    domain_profiles = ["dev/node"]
  }
  outside_commands = [
    "true x @ current,capability/docker-no-mounts",
    "true y @ current --read ~/notes",
  ]
}
`
	warnings, err := checkGenerated(text, writeGen(t, text), req, layers)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(warnings, "\n")
	for _, want := range []string{"mounts ./:w: the VM can write", "mounts ~/data: a folder outside", `"true y @ current --read ~/notes" opens more`} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings lack %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "true x") {
		t.Errorf("a place with a profile draws no warning:\n%s", joined)
	}
	bad := strings.Replace(text, `vm "docker"`, "vm \"docker\" {}\n  vm \"docker\"", 1)
	if _, err := checkGenerated(bad, writeGen(t, bad), req, layers); err == nil || !strings.Contains(err.Error(), "one vm block") {
		t.Errorf("two vm blocks: %v", err)
	}
}

func TestLintGenerated(t *testing.T) {
	req := &genRequired{use: []string{genBaseProfile}, write: []string{"include ~/given"}}
	g := &genFile{
		use:   []string{genBaseProfile, "sandbox/ateam-fence/open", "agent/ateam", "dev/go", "dev/ios"},
		read:  []string{"override include ~/.ssh/config # git over ssh", "~", "./docs"},
		write: []string{"~/given", "./out", "/"},
	}
	cfg, err := runtime.Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(lintGenerated(g, req, cfg), "\n")
	for _, want := range []string{"use sandbox/ateam-fence/open", "use agent/ateam", "override include ~/.ssh/config", "read_filter: include ~: the whole home", "write_filter: include /: the whole home",
		`use dev/ios: outside command "xcodebuild * @ unsandboxed" runs with no sandbox`, `use dev/ios: outside command "xcrun simctl * @ unsandboxed"`} {
		if !strings.Contains(joined, want) {
			t.Errorf("lint lacks %q:\n%s", want, joined)
		}
	}
	// SwiftPM runs in a sandbox of its own; ps is every launch's.
	for _, not := range []string{"dev/go", "./docs", "./out", "~/given", "swift build", "ps *"} {
		if strings.Contains(joined, not) {
			t.Errorf("lint names %q, which is fine:\n%s", not, joined)
		}
	}
}

// The generator is told about the toolchain profiles, Xcode's included,
// with their outside commands; not about the sandbox bases.
func TestProfileCatalog(t *testing.T) {
	cfg, err := runtime.Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	catalog := profileCatalog(cfg, genProfileDefault)
	for _, want := range []string{"### dev/go", "### dev/ios", "### tools/swiftpm", "### capability/docker-no-mounts", `vm "docker": a VM for the command`, `xcodebuild * @ unsandboxed`, `xcrun simctl * @ unsandboxed`} {
		if !strings.Contains(catalog, want) {
			t.Errorf("the catalog lacks %q:\n%s", want, catalog)
		}
	}
	if strings.Contains(catalog, "### sandbox/") {
		t.Errorf("the catalog lists a sandbox base:\n%s", catalog)
	}
}

func TestProfileGenTarget(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "p.hcl")
	o := &profileGenOptions{out: out, systems: genSystems}
	if tgt, err := o.readTarget(); err != nil || tgt.exists || tgt.path != out {
		t.Fatalf("no file yet: %+v %v", tgt, err)
	}
	if err := os.WriteFile(out, []byte("profile \"p\" {\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := o.readTarget(); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Errorf("an existing file without --force: err = %v", err)
	}
	o.printOnly = true
	if tgt, err := o.readTarget(); err != nil || tgt.previous == "" {
		t.Errorf("--print-only reads it back: %+v %v", tgt, err)
	}
	o.printOnly, o.force, o.fresh = false, true, true
	if tgt, err := o.readTarget(); err != nil || tgt.previous != "" || !tgt.exists {
		t.Errorf("--force --fresh: %+v %v", tgt, err)
	}
	if err := os.WriteFile(out, []byte("profile \"a\" {\n}\nprofile \"b\" {\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := o.readTarget(); err == nil || !strings.Contains(err.Error(), "2 profiles") {
		t.Errorf("a file with two profiles: err = %v", err)
	}

	for name, bad := range map[string]profileGenOptions{
		"force and print-only": {out: out, force: true, printOnly: true, systems: genSystems},
		"force without out":    {force: true, systems: genSystems},
		"out not hcl":          {out: "p.txt", systems: genSystems},
		"unknown system":       {systems: []string{"windows"}},
		"a profile file":       {systems: genSystems, launch: launchFlags{profiles: []string{"./x.hcl"}}},
	} {
		if err := bad.validate(); err == nil {
			t.Errorf("%s: must be refused", name)
		}
	}
}

func TestCheckNameFree(t *testing.T) {
	launchFixture(t)
	layers := envLayers(nil)
	if err := checkNameFree(layers, "dev/go"); err == nil {
		t.Error("the name of a built-in profile must be refused")
	}
	if err := checkNameFree(layers, "brand-new"); err != nil {
		t.Error(err)
	}
}

func TestHostFacts(t *testing.T) {
	var (
		mu  sync.Mutex
		ran [][]string
	)
	run := func(argv ...string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		ran = append(ran, argv)
		return "tool 1.2.3\nsecond line\n", nil
	}
	facts := hostFacts(run)
	if !strings.Contains(facts, "Programs in PATH:") {
		t.Errorf("facts:\n%s", facts)
	}
	for _, argv := range ran {
		if filepath.Base(argv[0]) == "go" && argv[1] == "env" && !slices.Contains(argv, "GOMODCACHE") {
			t.Errorf("go env asks for %v", argv)
		}
	}
}

func TestProfileGenFinish(t *testing.T) {
	work := launchFixture(t)
	layers := envLayers(nil)
	req, err := genRequirements(&launchFlags{}, "work", layers, work)
	if err != nil {
		t.Fatal(err)
	}
	answer := "// # work\nprofile \"work\" {\n  use = [\"sandbox/ateam-fence/project\"]\n}\n"
	out := filepath.Join(filepath.Dir(work), "work.hcl")

	o := &profileGenOptions{out: out, printOnly: true, systems: genSystems}
	target, err := o.readTarget()
	if err != nil {
		t.Fatal(err)
	}
	if err := o.finish(answer, req, layers, target); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("--print-only wrote the file")
	}

	o.printOnly = false
	if target, err = o.readTarget(); err != nil {
		t.Fatal(err)
	}
	if err := o.finish(answer, req, layers, target); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(out); string(data) != answer {
		t.Fatalf("written:\n%s", data)
	}
	if _, err := o.readTarget(); err == nil {
		t.Fatal("an existing file needs --force")
	}

	o.force = true
	if target, err = o.readTarget(); err != nil || target.previous != answer {
		t.Fatalf("read back: %+v %v", target, err)
	}
	changed := strings.Replace(answer, "// # work", "// # work, again", 1)
	if err := o.finish(changed, req, layers, target); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(out); string(data) != changed {
		t.Errorf("--force did not replace it:\n%s", data)
	}
	if _, err := os.Stat(out + ".part"); err == nil {
		t.Error("the scratch file was left behind")
	}

	if err := o.finish("not hcl {", req, layers, target); err == nil {
		t.Error("an answer that does not parse must be refused")
	}
	if data, _ := os.ReadFile(out); string(data) != changed {
		t.Errorf("a refused answer touched the file:\n%s", data)
	}
}
