package cmd

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/ateam/internal/broker"
	"github.com/ateam/internal/runtime"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// genRequired is what a generated profile must hold: the flags of the
// command line, as `profile save` would write them.
type genRequired struct {
	name      string
	use       []string
	read      []string // read_filter lines
	write     []string // write_filter lines
	domains   []string
	deny      []string
	listen    []string
	outside   []string
	agent     string
	model     string
	agentArgs []string
	// cfg is the configuration the base was composed with; base the base
	// as `profile show` prints it.
	cfg  *runtime.Config
	base string
}

// genRequirements composes the profiles and flags of the command line:
// the start of the generated profile. Without a sandbox among the
// profiles, genBaseProfile comes first.
func genRequirements(f *launchFlags, name string, layers []string, grantDir string) (*genRequired, error) {
	names := slices.Clone(f.profiles)
	cfg, composed, _, err := composeLaunch(&launchFlags{profiles: names}, layers)
	if err != nil {
		return nil, err
	}
	_, _, cc, err := cfg.ResolveComposed(composed)
	if err != nil {
		return nil, err
	}
	switch {
	case cc.EnforcesPolicy():
	case !cc.Launches():
		names = append([]string{genBaseProfile}, names...)
	default:
		return nil, fmt.Errorf("--profile gives container %q (type %s), not a sandbox: a generated profile is for a sandbox backend", cc.Name, cc.Type)
	}
	full := *f
	full.profiles = names
	cfg, composed, _, err = composeLaunch(&full, layers)
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	filters, err := cfg.FilterSource().Resolve(launchFilters(&composed), grantDir, home)
	if err != nil {
		return nil, err
	}
	prof, _, _, err := cfg.ResolveComposed(composed)
	if err != nil {
		return nil, err
	}
	read, write := filterLines(filters.Flags)
	var base bytes.Buffer
	printComposedProfile(&base, prof)
	printCombinedFilters(&base, cfg, prof, grantDir)
	return &genRequired{
		name: name, use: names, read: read, write: write,
		domains: f.domains, deny: f.denied, listen: f.listen, outside: f.outside,
		agent: f.agent, model: f.model, agentArgs: f.agentArgs,
		cfg: cfg, base: base.String(),
	}, nil
}

// checkNameFree refuses a name another layer defines a profile with:
// loaded by path, the file would add to that profile instead of defining
// its own.
func checkNameFree(layers []string, name string) error {
	cfg, err := runtime.Load(layers)
	if err != nil {
		return err
	}
	if _, ok := cfg.Profiles[name]; ok {
		return fmt.Errorf("a profile named %q exists already (`ateam profile show %s`): the generated file would add to it; --name sets another name", name, name)
	}
	return nil
}

// genFile is what the profile block of a generated file writes itself.
type genFile struct {
	name      string
	use       []string
	read      []string
	write     []string
	domains   []string
	deny      []string
	listen    []string
	outside   []string
	agent     string
	model     string
	agentArgs []string
	vm        *genVM // its vm block, nil without one
}

// genVM is the vm block of a generated profile.
type genVM struct {
	Name           string
	Mounts         []string `hcl:"mounts,optional"`
	Domains        []string `hcl:"domains,optional"`
	DenyDomains    []string `hcl:"deny_domains,optional"`
	DomainProfiles []string `hcl:"domain_profiles,optional"`
}

// genListAttrs maps each list attribute a generated profile may write to
// its field.
func (g *genFile) lists() map[string]*[]string {
	return map[string]*[]string{
		"use": &g.use, "domains": &g.domains, "deny_domains": &g.deny, "listen": &g.listen,
		"outside_commands": &g.outside, "agent_extra_args": &g.agentArgs,
	}
}

func (g *genFile) scalars() map[string]*string {
	return map[string]*string{"agent": &g.agent, "model": &g.model}
}

// allowedAttrs lists the attributes a generated profile may write: what a
// sandbox profile needs, and the agent's settings when the command line
// gave them.
func (r *genRequired) allowedAttrs() []string {
	attrs := []string{"use", "read_filter", "write_filter", "domains", "deny_domains", "listen", "outside_commands"}
	if r.agent != "" {
		attrs = append(attrs, "agent")
	}
	if r.model != "" {
		attrs = append(attrs, "model")
	}
	if len(r.agentArgs) > 0 {
		attrs = append(attrs, "agent_extra_args")
	}
	return attrs
}

func parseHCLBody(src []byte, filename string) (*hclsyntax.Body, error) {
	file, diags := hclsyntax.ParseConfig(src, filename, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, diags
	}
	return file.Body.(*hclsyntax.Body), nil
}

// countProfiles counts the profile blocks of an HCL file.
func countProfiles(src []byte, filename string) (int, error) {
	body, err := parseHCLBody(src, filename)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, b := range body.Blocks {
		if b.Type == "profile" {
			n++
		}
	}
	return n, nil
}

// parseGenFile reads a generated file: one profile block and nothing
// else, writing only the attributes allowed.
func parseGenFile(src []byte, filename string, allowed []string) (*genFile, error) {
	body, err := parseHCLBody(src, filename)
	if err != nil {
		return nil, err
	}
	if len(body.Attributes) > 0 || len(body.Blocks) != 1 || body.Blocks[0].Type != "profile" || len(body.Blocks[0].Labels) != 1 {
		return nil, fmt.Errorf("the file must hold one profile block and nothing else")
	}
	block := body.Blocks[0]
	g := &genFile{name: block.Labels[0]}
	for _, b := range block.Body.Blocks {
		if b.Type != "vm" || len(b.Labels) != 1 || g.vm != nil {
			return nil, fmt.Errorf("profile %q holds a %s block: a generated profile holds one vm block at most, and no other", g.name, b.Type)
		}
		g.vm = &genVM{Name: b.Labels[0]}
		if diags := gohcl.DecodeBody(b.Body, nil, g.vm); diags.HasErrors() {
			return nil, diags
		}
	}
	lists, scalars := g.lists(), g.scalars()
	filters := map[string]*[]string{"read_filter": &g.read, "write_filter": &g.write}
	var refused []string
	for _, name := range slices.Sorted(maps.Keys(block.Body.Attributes)) {
		if !slices.Contains(allowed, name) {
			refused = append(refused, name)
			continue
		}
		expr := block.Body.Attributes[name].Expr
		var diags hcl.Diagnostics
		switch {
		case lists[name] != nil:
			diags = gohcl.DecodeExpression(expr, nil, lists[name])
		case scalars[name] != nil:
			diags = gohcl.DecodeExpression(expr, nil, scalars[name])
		case filters[name] != nil:
			var text string
			diags = gohcl.DecodeExpression(expr, nil, &text)
			*filters[name] = strings.Split(text, "\n")
		}
		if diags.HasErrors() {
			return nil, diags
		}
	}
	if len(refused) > 0 {
		return nil, fmt.Errorf("profile %q writes %s; a generated profile writes only %s", g.name, strings.Join(refused, ", "), strings.Join(allowed, ", "))
	}
	return g, nil
}

// filterComment is the start of a comment in a filter line: at the start
// of the line or after a space.
var filterComment = regexp.MustCompile(`(^|\s)#`)

// filterLineKey is a filter line without its comment and with its keyword:
// "~/x # why" and "include ~/x" are the same rule. "" for a line with no
// rule.
func filterLineKey(line string) string {
	if loc := filterComment.FindStringIndex(line); loc != nil {
		line = line[:loc[0]]
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	switch fields[0] {
	case "include", "exclude", "override", "use":
	default:
		fields = append([]string{"include"}, fields...)
	}
	return strings.Join(fields, " ")
}

func filterKeys(lines []string) []string {
	var keys []string
	for _, line := range lines {
		if key := filterLineKey(line); key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}

// missing lists what the command line asked for that the file does not
// hold.
func (r *genRequired) missing(g *genFile) []string {
	var out []string
	if len(g.use) < len(r.use) || !slices.Equal(g.use[:len(r.use)], r.use) {
		out = append(out, fmt.Sprintf("use must start with %s", hclList(r.use)))
	}
	for _, list := range []struct {
		attr      string
		want, got []string
	}{{"domains", r.domains, g.domains}, {"deny_domains", r.deny, g.deny}, {"listen", r.listen, g.listen}, {"outside_commands", r.outside, g.outside}} {
		for _, entry := range list.want {
			if !slices.Contains(list.got, entry) {
				out = append(out, fmt.Sprintf("%s: %q", list.attr, entry))
			}
		}
	}
	for _, filter := range []struct {
		attr      string
		want, got []string
	}{{"read_filter", r.read, g.read}, {"write_filter", r.write, g.write}} {
		keys := filterKeys(filter.got)
		for _, line := range filter.want {
			if !slices.Contains(keys, filterLineKey(line)) {
				out = append(out, fmt.Sprintf("%s: %s", filter.attr, line))
			}
		}
	}
	if g.agent != r.agent {
		out = append(out, fmt.Sprintf("agent = %q", r.agent))
	}
	if g.model != r.model {
		out = append(out, fmt.Sprintf("model = %q", r.model))
	}
	if !slices.Equal(g.agentArgs, r.agentArgs) {
		out = append(out, fmt.Sprintf("agent_extra_args = %s", hclList(r.agentArgs)))
	}
	return out
}

// lintGenerated names the risky grants the agent added: what the command
// line asked for is the owner's choice and draws nothing. cfg holds the
// profiles the file uses, composed.
func lintGenerated(g *genFile, r *genRequired, cfg *runtime.Config) []string {
	var out []string
	for _, use := range g.use {
		if slices.Contains(r.use, use) {
			continue
		}
		if strings.HasSuffix(use, "/open") || strings.Contains(use, "/native") || use == "agent/ateam" {
			out = append(out, fmt.Sprintf("use %s: it opens far more than a project needs", use))
		}
		// What a profile used runs with no sandbox (dev/ios: xcodebuild),
		// as for an entry the agent wrote. Not the built-in ps.
		p := cfg.Profiles[use]
		for _, entry := range p.OutsideCommands {
			_, where, _ := strings.Cut(entry, "@")
			if strings.TrimSpace(where) == broker.Unsandboxed && p.EntryOrigin("outside_commands", entry) != psProfile && !slices.Contains(r.outside, entry) {
				out = append(out, fmt.Sprintf("use %s: outside command %q runs with no sandbox", use, entry))
			}
		}
	}
	required := map[string][]string{"read_filter": filterKeys(r.read), "write_filter": filterKeys(r.write)}
	for _, filter := range []struct {
		attr  string
		lines []string
	}{{"read_filter", g.read}, {"write_filter", g.write}} {
		for _, key := range filterKeys(filter.lines) {
			if slices.Contains(required[filter.attr], key) {
				continue
			}
			keyword, path, _ := strings.Cut(strings.TrimPrefix(key, "override "), " ")
			include := keyword == "include"
			switch {
			case strings.HasPrefix(key, "override "):
				out = append(out, fmt.Sprintf("%s: %s: it reopens what a profile used closes", filter.attr, key))
			case include && (path == "~" || path == "~/" || path == "/"):
				out = append(out, fmt.Sprintf("%s: %s: the whole home or filesystem", filter.attr, key))
			case include && filter.attr == "write_filter" && path != "." && !strings.HasPrefix(path, "./"):
				out = append(out, fmt.Sprintf("%s: %s: writes outside the project", filter.attr, key))
			}
		}
	}
	for _, entry := range g.outside {
		if slices.Contains(r.outside, entry) {
			continue
		}
		asked, where, _ := strings.Cut(entry, "@")
		asked, _, _ = strings.Cut(asked, "=>")
		words := strings.Fields(asked)
		switch {
		case strings.TrimSpace(where) == "unsandboxed":
			out = append(out, fmt.Sprintf("outside_commands: %q runs with no sandbox", entry))
		case len(words) > 0 && words[len(words)-1] == "*":
			out = append(out, fmt.Sprintf("outside_commands: %q takes any arguments", entry))
		}
		for _, flag := range []string{"--read", "--write", "--socket", "--domain localhost"} {
			if strings.Contains(where+" ", " "+flag+" ") {
				out = append(out, fmt.Sprintf("outside_commands: %q opens more than the session has (%s), to what the session can make it run", entry, flag))
			}
		}
	}
	if slices.Contains(g.domains, "localhost") && !slices.Contains(r.domains, "localhost") {
		out = append(out, "domains: localhost: every service of this machine's localhost, on macOS")
	}
	if g.vm != nil {
		for _, mount := range g.vm.Mounts {
			path, writable := strings.CutSuffix(mount, ":w")
			switch {
			case path != "." && !strings.HasPrefix(path, "./"):
				out = append(out, fmt.Sprintf("vm %q: mounts %s: a folder outside the project", g.vm.Name, mount))
			case writable:
				out = append(out, fmt.Sprintf("vm %q: mounts %s: the VM can write all of it, .git/hooks and .ateam included", g.vm.Name, mount))
			}
		}
	}
	return out
}

// checkGenerated checks a generated file written at scratch: its form,
// what the command line asked for, that it loads with the configuration
// and plans a launch on this machine. It returns the warnings of the lint.
func checkGenerated(answer, scratch string, r *genRequired, layers []string) ([]string, error) {
	g, err := parseGenFile([]byte(answer), scratch, r.allowedAttrs())
	if err != nil {
		return nil, err
	}
	if g.name != r.name {
		return nil, fmt.Errorf("the profile is named %q, not %q", g.name, r.name)
	}
	if miss := r.missing(g); len(miss) > 0 {
		return nil, fmt.Errorf("it does not hold what the command line asked for:\n  %s", strings.Join(miss, "\n  "))
	}
	cfg, err := loadProfileFile(layers, scratch, r.name)
	if err != nil {
		return nil, err
	}
	if _, err := planLaunch(&launchFlags{profiles: []string{scratch}}, modeShell, nil); err != nil {
		return nil, fmt.Errorf("it plans no launch on this machine: %w", err)
	}
	return lintGenerated(g, r, cfg), nil
}

// loadProfileFile loads the configuration with a profile file, and checks
// that the file defines the profile name.
func loadProfileFile(layers []string, file, name string) (*runtime.Config, error) {
	cfg, err := runtime.LoadWithFiles(layers, []string{file})
	if err != nil {
		return nil, fmt.Errorf("the profile does not load: %w", err)
	}
	if !slices.Contains(cfg.ProfilesDefinedIn(file), name) {
		return nil, fmt.Errorf("the profile %q did not load from %s", name, file)
	}
	return cfg, nil
}

// genAgentError reports an answer in which the agent says it could not
// work (the prompt asks for `ERROR: what failed`), with that reason. An
// answer that holds a profile block is not one.
func genAgentError(output string) (string, bool) {
	reason := ""
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "profile ") {
			return "", false
		}
		if rest, ok := strings.CutPrefix(line, "ERROR:"); ok && reason == "" {
			reason = strings.TrimSpace(rest)
			if reason == "" {
				reason = "no reason given"
			}
		}
	}
	return reason, reason != ""
}

// extractGenFile takes the file out of the agent's final message: the
// fenced block when it wrapped one, from the first comment or profile
// line to the profile block's closing brace.
func extractGenFile(output string) string {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if fenced := fencedBlock(lines); fenced != nil {
		lines = fenced
	}
	start, end := 0, len(lines)
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "//") || strings.HasPrefix(t, "profile ") {
			start = i
			break
		}
	}
	for i := len(lines) - 1; i > start; i-- {
		if strings.TrimSpace(lines[i]) == "}" {
			end = i + 1
			break
		}
	}
	return strings.Join(lines[start:end], "\n") + "\n"
}

// fencedBlock returns the lines of the first ``` block that holds a
// profile, nil without one.
func fencedBlock(lines []string) []string {
	open := -1
	for i, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), "```") {
			continue
		}
		if open < 0 {
			open = i
			continue
		}
		block := lines[open+1 : i]
		for _, l := range block {
			if strings.HasPrefix(strings.TrimSpace(l), "profile ") {
				return block
			}
		}
		open = -1
	}
	return nil
}
