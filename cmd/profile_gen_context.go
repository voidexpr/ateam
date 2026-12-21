package cmd

import (
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ateam/internal/runtime"
)

// genContextInput is what ateam tells the generator about this run.
type genContextInput struct {
	req      *genRequired
	name     string
	target   genTarget
	systems  []string
	grantDir string
	catalog  string
	facts    string
}

// genContext is the part of the generator's prompt that ateam writes: the
// run, the required content, the base, the profiles available, this
// machine and the previous file.
func genContext(in genContextInput) string {
	var b strings.Builder
	home, _ := os.UserHomeDir()
	file := "printed on stdout"
	if in.target.path != "" {
		file = in.target.path
	}
	b.WriteString("## This run\n\n")
	fmt.Fprintf(&b, "- Profile name: `%s`\n", in.name)
	fmt.Fprintf(&b, "- File: %s\n", file)
	fmt.Fprintf(&b, "- Today: %s. This machine: %s/%s.\n", time.Now().Format("2006-01-02"), goruntime.GOOS, goruntime.GOARCH)
	fmt.Fprintf(&b, "- Systems the profile is for: %s.\n", strings.Join(in.systems, ", "))
	fmt.Fprintf(&b, "- Project folder (`./` in a filter): %s\n", in.grantDir)
	fmt.Fprintf(&b, "- Home (`~` in a filter): %s\n", home)

	b.WriteString("\n## Required content\n\n")
	r := in.req
	fmt.Fprintf(&b, "- `use` starts with, in this order: %s\n", hclList(r.use))
	for _, item := range []struct {
		attr    string
		entries []string
	}{{"read_filter line", r.read}, {"write_filter line", r.write}, {"domains entry", r.domains}, {"deny_domains entry", r.deny}, {"listen entry", r.listen}, {"outside_commands entry", r.outside}} {
		for _, entry := range item.entries {
			fmt.Fprintf(&b, "- %s: `%s`\n", item.attr, entry)
		}
	}
	for _, item := range []struct{ attr, value string }{{"agent", r.agent}, {"model", r.model}} {
		if item.value != "" {
			fmt.Fprintf(&b, "- `%s = %q`\n", item.attr, item.value)
		}
	}
	if len(r.agentArgs) > 0 {
		fmt.Fprintf(&b, "- `agent_extra_args = %s`\n", hclList(r.agentArgs))
	}

	b.WriteString("\n## The required content, composed\n\nWhat the profile allows before you add to it, as `ateam profile show` prints it:\n\n```\n")
	b.WriteString(strings.TrimSpace(r.base))
	b.WriteString("\n```\n")

	b.WriteString("\n## Profiles available\n\nUse them by name in `use` instead of writing their rules again.\n\n")
	b.WriteString(in.catalog)

	b.WriteString("\n## This machine\n\nGathered by ateam outside the sandbox, outside the project folder.\n\n")
	b.WriteString(in.facts)

	b.WriteString("\n## The previous version of the file\n\n")
	if in.target.previous == "" {
		b.WriteString("None: write it from scratch.\n")
	} else {
		b.WriteString("Start from it.\n\n```hcl\n")
		b.WriteString(strings.TrimRight(in.target.previous, "\n"))
		b.WriteString("\n```\n")
	}
	return b.String()
}

// profileCatalog lists the profiles a generated profile may add to its
// use: those with file or network rules, macOS services or outside
// commands. Not the sandbox ones (the base is chosen on the command line
// and shown composed), not the agent ones (ateam adds them to every
// launch), not capability/clipboard (`ateam chat` adds it on its own, and the
// clipboard may hold a password: not for commands and shells), not the
// generator's own.
func profileCatalog(cfg *runtime.Config, genProfile string) string {
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(cfg.Profiles)) {
		p := cfg.Profiles[name]
		switch {
		case strings.HasPrefix(name, "sandbox/"), strings.HasPrefix(name, "agent/"), name == "capability/clipboard",
			name == genProfile, name == genProfileDefault, strings.HasPrefix(name, genProfileDefault+"/"):
			continue
		}
		var lines []string
		if len(p.Use) > 0 {
			lines = append(lines, "use: "+strings.Join(p.Use, ", "))
		}
		for _, filter := range []struct{ attr, text string }{{"read_filter", p.ReadFilter}, {"write_filter", p.WriteFilter}} {
			if keys := filterKeys(strings.Split(filter.text, "\n")); len(keys) > 0 {
				lines = append(lines, filter.attr+": "+strings.Join(keys, "; "))
			}
		}
		for _, list := range []struct {
			attr    string
			entries []string
		}{{"domains", p.Domains}, {"deny_domains", p.DenyDomains}, {"listen", p.Listen}, {"outside_commands", p.OutsideCommands}, {"mac_services", p.Services}, {"mac_sysctls", p.Sysctls}, {"mac_system_info", p.SystemInfo}, {"sockets", p.Sockets}, {"env", p.Env}} {
			if len(list.entries) > 0 {
				lines = append(lines, list.attr+": "+strings.Join(list.entries, ", "))
			}
		}
		for _, v := range p.VMs {
			def := cfg.VMs[v.Name]
			lines = append(lines, fmt.Sprintf("vm %q: a VM for the command, which reaches: %s", v.Name, strings.Join(slices.Concat(def.Domains, v.Domains), ", ")))
			if from := slices.Concat(def.DomainProfiles, v.DomainProfiles); len(from) > 0 {
				lines = append(lines, "the VM also reaches the domains of: "+strings.Join(from, ", "))
			}
		}
		if !p.HasPolicy() && len(p.OutsideCommands) == 0 || len(lines) == 0 {
			continue
		}
		fmt.Fprintf(&b, "### %s\n\n- %s\n\n", name, strings.Join(lines, "\n- "))
	}
	return b.String()
}

// hostTool is a program whose place and version the generator is told,
// with the commands that print where it keeps its files.
type hostTool struct {
	name    string
	version []string // its arguments that print the version; default --version
	places  [][]string
}

var hostTools = []hostTool{
	{name: "go", version: []string{"version"}, places: [][]string{{"env", "GOROOT", "GOPATH", "GOMODCACHE", "GOCACHE", "GOENV", "GOBIN", "GOTOOLCHAIN"}}},
	{name: "cc"}, {name: "clang"}, {name: "gcc"}, {name: "make"}, {name: "cmake"},
	{name: "cargo"}, {name: "rustc"}, {name: "rustup"},
	{name: "node"}, {name: "npm", places: [][]string{{"config", "get", "cache"}, {"config", "get", "prefix"}}},
	{name: "pnpm"}, {name: "yarn"}, {name: "bun"}, {name: "deno"},
	{name: "python3"}, {name: "uv", places: [][]string{{"cache", "dir"}}}, {name: "pip3"},
	{name: "java"}, {name: "mvn"}, {name: "gradle"},
	{name: "xcodebuild", version: []string{"-version"}}, {name: "swift"},
	{name: "docker", places: [][]string{{"context", "inspect", "--format", "{{.Endpoints.docker.Host}}"}}},
	{name: "podman"}, {name: "limactl"},
	{name: "git"}, {name: "gh"},
}

// hostEnv are the variables that move a tool's folders.
var hostEnv = []string{
	"GOPATH", "GOFLAGS", "CARGO_HOME", "RUSTUP_HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME",
	"npm_config_cache", "PNPM_HOME", "BUN_INSTALL", "DENO_DIR", "PYENV_ROOT", "UV_CACHE_DIR", "PIP_CACHE_DIR",
	"JAVA_HOME", "GRADLE_USER_HOME", "MAVEN_OPTS", "DOCKER_HOST", "DOCKER_CONFIG", "DEVELOPER_DIR",
}

// hostCommand runs a program and returns its output.
type hostCommand func(argv ...string) (string, error)

// runHostCommand runs a command for the host facts: on the host, in the
// temporary folder (a project file must not decide what runs outside the
// sandbox), with no input, a local Go toolchain only, and a time limit.
func runHostCommand(argv ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// hostFacts describes the programs of hostTools found in PATH, where they
// keep their files, and the variables of hostEnv that are set.
func hostFacts(run hostCommand) string {
	type found struct {
		path, real, version string
		places              []string
	}
	results := make([]*found, len(hostTools))
	var wg sync.WaitGroup
	for i, tool := range hostTools {
		path, err := exec.LookPath(tool.name)
		if err != nil {
			continue
		}
		wg.Add(1)
		go func(i int, tool hostTool, path string) {
			defer wg.Done()
			f := &found{path: path}
			if real, err := filepath.EvalSymlinks(path); err == nil && real != path {
				f.real = real
			}
			version := tool.version
			if version == nil {
				version = []string{"--version"}
			}
			if out, err := run(append([]string{path}, version...)...); err == nil {
				f.version = firstLine(out)
			}
			for _, args := range tool.places {
				out, err := run(append([]string{path}, args...)...)
				if err != nil || strings.TrimSpace(out) == "" {
					continue
				}
				f.places = append(f.places, fmt.Sprintf("`%s %s`: %s", tool.name, strings.Join(args, " "), strings.Join(strings.Fields(out), " ")))
			}
			results[i] = f
		}(i, tool, path)
	}
	wg.Wait()

	var b strings.Builder
	var missing []string
	b.WriteString("Programs in PATH:\n\n")
	for i, tool := range hostTools {
		f := results[i]
		if f == nil {
			missing = append(missing, tool.name)
			continue
		}
		fmt.Fprintf(&b, "- %s: %s", tool.name, f.path)
		if f.real != "" {
			fmt.Fprintf(&b, " (link to %s)", f.real)
		}
		if f.version != "" {
			fmt.Fprintf(&b, ", %s", f.version)
		}
		b.WriteString("\n")
		for _, place := range f.places {
			fmt.Fprintf(&b, "  - %s\n", place)
		}
	}
	if len(missing) > 0 {
		fmt.Fprintf(&b, "\nNot in PATH: %s.\n", strings.Join(missing, ", "))
	}
	if goruntime.GOOS == "darwin" {
		if out, err := run("xcode-select", "-p"); err == nil {
			fmt.Fprintf(&b, "\nDeveloper tools (`xcode-select -p`): %s\n", firstLine(out))
		}
	}
	var set []string
	for _, name := range hostEnv {
		if value, ok := os.LookupEnv(name); ok {
			set = append(set, fmt.Sprintf("- %s=%s", name, value))
		}
	}
	sort.Strings(set)
	if len(set) > 0 {
		fmt.Fprintf(&b, "\nVariables set:\n\n%s\n", strings.Join(set, "\n"))
	}
	return b.String()
}

// firstLine is the first non-empty line of a command's output, cut to a
// reasonable length.
func firstLine(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if len(line) > 120 {
				line = line[:120] + "..."
			}
			return line
		}
	}
	return ""
}
