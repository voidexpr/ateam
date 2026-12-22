package cmd

import (
	"fmt"
	"io"
	"maps"
	goruntime "runtime"
	"slices"
	"strings"

	"github.com/ateam/internal/display"
	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/sandboxpolicy"
)

// The summary of a launch: what `ateam profile show` and --dry-run print.
// Its sections are always the same, in the same order, and each is there
// when it is empty too: what a launch does not get is as much of an answer
// as what it gets. describe (--full) lists every rule instead.

// How many values of one profile a section names before it counts them:
// what is writable or reachable matters most.
const (
	summaryWrites = 12
	summaryReads  = 6
	summaryDenies = 3
)

type summaryWriter struct {
	w       io.Writer
	workDir string
}

func (s summaryWriter) section(name, text string) {
	fmt.Fprintf(s.w, "%s\n", strings.TrimRight(fmt.Sprintf("%-17s %s", name, text), " "))
}

// row is a line of a section: what it is about, its value, where the
// value comes from. The label is said once for lines that share it.
func (s summaryWriter) row(label, value, source string) {
	line := fmt.Sprintf("  %-15s %s", label, value)
	if source != "" {
		line = fmt.Sprintf("  %-15s %-44s  %s", label, value, source)
	}
	fmt.Fprintln(s.w, strings.TrimRight(line, " "))
}

// rows prints values by where they come from, in the order given; more
// than most of one source are counted. none is said when there are none.
func (s summaryWriter) rows(label string, values []sourced, most int, unit, none string) {
	if len(values) == 0 {
		s.row(label, none, "")
		return
	}
	var order []string
	groups := map[string][]string{}
	for _, v := range values {
		if _, seen := groups[v.source]; !seen {
			order = append(order, v.source)
		}
		if !slices.Contains(groups[v.source], v.value) {
			groups[v.source] = append(groups[v.source], v.value)
		}
	}
	for _, source := range order {
		group := groups[source]
		if len(group) > most {
			group = []string{fmt.Sprintf("%d %s", len(group), unit)}
		}
		for _, value := range group {
			s.row(label, value, source)
			label = ""
		}
	}
}

type sourced struct{ value, source string }

// path is a path as a filter writes it: "." for the launch's folder, "~"
// for the home.
func (s summaryWriter) path(path string) string {
	if path == s.workDir {
		return "."
	}
	if rest, ok := strings.CutPrefix(path, s.workDir+"/"); ok {
		return "./" + rest
	}
	return display.TildeHome(path)
}

func (s summaryWriter) rules(rules []sandboxpolicy.Rule) []sourced {
	out := make([]sourced, len(rules))
	for i, r := range rules {
		out[i] = sourced{s.path(r.Path), r.Source}
	}
	return out
}

// entriesOf are the values of a list attribute, each with its profile.
func entriesOf(p *runtime.ProfileConfig, attr string, values []string) []sourced {
	out := make([]sourced, len(values))
	for i, v := range values {
		source := p.EntryOrigin(attr, v)
		if source == "" {
			source = "ateam's configuration"
		}
		out[i] = sourced{v, source}
	}
	return out
}

// summarize prints the launch by sections.
func (p *launchPlan) summarize(out io.Writer) {
	s := summaryWriter{w: out, workDir: p.grantDir}
	s.section("PROFILE", strings.ReplaceAll(p.prof.Name, "+", " + "))
	for _, line := range p.cfg.UseTree(p.prof.Use) {
		s.row("", line, "")
	}
	s.row("agent", p.agentCfg.Name, p.prof.Origin("agent"))
	s.row("container", p.container.Name, p.prof.Origin("container"))
	if p.policy == nil {
		fmt.Fprintln(out)
		s.section("SANDBOX", "none: the command runs with your own access")
		return
	}
	policy := p.policy
	fence := p.container.Type == runtime.ContainerTypeFence
	privateLocalhost := fence && goruntime.GOOS == "linux"

	fmt.Fprintln(out)
	reading := "left to " + p.container.Type + " where no rule below says otherwise"
	switch policy.ReadRoot {
	case "closed":
		reading = "closed unless listed"
	case "open":
		reading = "open unless denied"
	}
	s.section("FILES", "reading "+reading+"; writing closed unless listed")
	s.row("folder", display.TildeHome(p.grantDir), "\".\" below")
	s.rows("write", s.rules(policy.Write), summaryWrites, "paths", "nothing")
	s.rows("read", s.rules(policy.Read), summaryReads, "paths", "nothing more")
	if len(policy.ReadOnly) > 0 {
		s.rows("read only", s.rules(policy.ReadOnly), summaryReads, "paths", "")
	}
	s.rows("deny", s.rules(policy.Exclude), summaryDenies, "paths", "nothing")
	if n := len(policy.Replaced); n > 0 {
		s.row("overrides", fmt.Sprintf("%d (--full lists what each replaces)", n), "")
	}

	fmt.Fprintln(out)
	s.section("NETWORK", "closed unless listed")
	reach := entriesOf(p.prof, "domains", slices.DeleteFunc(slices.Clone(p.prof.Domains), func(d string) bool { return !slices.Contains(policy.Domains, d) }))
	if !privateLocalhost && policy.LocalhostOpen() {
		source := ""
		if !policy.HostLocalhost {
			source = "nono, with any host"
		}
		reach = append(reach, sourced{"localhost: allowed to access any local port", source})
	} else {
		for _, port := range policy.HostPorts {
			reach = append(reach, sourced{fmt.Sprintf("localhost:%d", port), ""})
		}
	}
	s.rows("reach", reach, summaryWrites, "hosts", "nothing")
	s.rows("deny", entriesOf(p.prof, "deny_domains", policy.DeniedDomains), summaryWrites, "hosts", "nothing")
	var serves []sourced
	for _, l := range policy.Listen {
		serves = append(serves, sourced{l.Addr(), ""})
	}
	s.rows("serve", serves, summaryWrites, "ports", "nothing")

	fmt.Fprintln(out)
	p.summarizeVM(s)

	fmt.Fprintln(out)
	if len(p.outside) == 0 {
		s.section("OUTSIDE COMMANDS", "none")
	} else {
		s.section("OUTSIDE COMMANDS", "run by ateam, outside this sandbox")
		for _, entry := range p.outside {
			s.row("", entry.Text, entry.Source)
		}
		if p.broker != nil {
			for _, where := range slices.Sorted(maps.Keys(p.broker.places)) {
				p.summarizePlace(s, where)
			}
		}
	}

	fmt.Fprintln(out)
	s.section("IPC", "closed unless listed")
	var sockets []sourced
	for _, r := range policy.Sockets {
		source := r.Source
		if r.Own && r.Reason != "" {
			source += ": " + r.Reason
		}
		sockets = append(sockets, sourced{s.path(r.Path), source})
	}
	s.rows("sockets", sockets, summaryWrites, "sockets", "none")
	if goruntime.GOOS == "darwin" {
		for _, group := range sandboxpolicy.ServiceGroups() {
			state, source := "closed", ""
			if slices.Contains(policy.Services, group) {
				state, source = "open", p.prof.EntryOrigin("mac_services", group)
			}
			s.row(group, state, source)
		}
		s.rows("system values", entriesOf(p.prof, "mac_sysctls", policy.Sysctls), summaryReads, "values", "none")
		s.rows("system info", entriesOf(p.prof, "mac_system_info", policy.SystemInfo), summaryReads, "kinds", "none")
		if policy.ReportAllowed {
			s.row("report allowed", "every service, value and kind above is open, and logged when used", "--report-allowed")
		}
	} else {
		s.row("clipboard", "no rule on Linux: what the display's socket allows", "")
	}

	fmt.Fprintln(out)
	s.section("ENVIRONMENT", "yours, with")
	var env []sourced
	for _, v := range policy.SetEnv {
		env = append(env, sourced{v.Name + "=" + display.TildeHome(v.Value), v.Source})
	}
	for _, v := range p.env {
		source := "attended launch"
		if p.mode == modeExec {
			source = "unattended run"
		}
		env = append(env, sourced{v, source})
	}
	s.rows("set", env, summaryWrites, "variables", "nothing")
	if len(policy.DropEnv) > 0 {
		s.row("removed", strings.Join(policy.DropEnv, ", "), "a terminal multiplexer, closed")
	}
}

func (p *launchPlan) summarizeVM(s summaryWriter) {
	v := p.vm
	if v == nil {
		s.section("VM", "none")
		return
	}
	s.section("VM", fmt.Sprintf("%s (vm %q)", v.name, v.block))
	values := func(list []string) []sourced {
		out := make([]sourced, len(list))
		for i, value := range list {
			out[i] = sourced{value, ""}
		}
		return out
	}
	var mounts []string
	for _, m := range v.mounts {
		access := "read"
		if m.Writable {
			access = "read and write"
		}
		mounts = append(mounts, s.path(m.Path)+" ("+access+")")
	}
	docker := "not given to the command"
	if v.docker {
		docker = "given to the command (DOCKER_HOST)"
	}
	s.row("docker", docker, "")
	s.rows("mounts", values(mounts), summaryWrites, "folders", "nothing of this machine")
	var reach []sourced
	for _, host := range v.allow {
		reach = append(reach, sourced{host, v.from[host]})
	}
	s.rows("reach", reach, summaryWrites, "hosts", "nothing")
	s.rows("deny", values(v.deny), summaryWrites, "hosts", "nothing")
	var ports []string
	for _, p := range v.ports {
		ports = append(ports, fmt.Sprintf("127.0.0.1:%d to its port %d", p.Host, p.Guest))
	}
	s.rows("ports", values(ports), summaryWrites, "ports", "none published on this machine")
	idle := "never"
	if v.idleEver {
		idle = "after " + v.idle.String() + " unused"
	}
	s.row("stopped", idle, "")
}

// summarizePlace prints a place outside commands run in: a sandbox or a
// container of its own.
func (p *launchPlan) summarizePlace(s summaryWriter, where string) {
	place := p.broker.places[where]
	s.row("in", where, "")
	if place.docker != nil {
		s.row("", "a "+place.container.Type+" container", "")
		return
	}
	var writes []string
	for _, r := range place.policy.Write {
		writes = append(writes, s.path(r.Path))
	}
	s.row("", "writes "+orNothing(strings.Join(writes, ", ")), "")
	for _, flag := range place.replacing() {
		s.row("", flag, "")
	}
	s.row("", "network "+networkSummary(place.policy, place.container.Type == runtime.ContainerTypeFence && goruntime.GOOS == "linux"), "")
	if place.vm != nil {
		s.row("", "VM "+place.vm.name, "")
	}
}

func orNothing(s string) string {
	if s == "" {
		return "nothing"
	}
	return s
}

// summarizeWarnings prints what is open against what the rules suggest:
// never counted, a warning is read or it is nothing.
func (p *launchPlan) summarizeWarnings(out io.Writer) {
	var warnings []string
	if p.policy != nil {
		warnings = append(slices.Clone(p.policy.Warnings), outsideWarnings(p.outside, p.policy)...)
		if p.broker != nil {
			for _, where := range slices.Sorted(maps.Keys(p.broker.places)) {
				if place := p.broker.places[where]; place.policy != nil {
					for _, w := range place.policy.Warnings {
						warnings = append(warnings, "outside in "+where+": "+w)
					}
				}
			}
		}
		if p.container.Type == runtime.ContainerTypeFence {
			for _, r := range sandboxpolicy.FenceGaps(p.policy, goruntime.GOOS) {
				warnings = append(warnings, fmt.Sprintf("not enforced: %s does not exist yet and can be created (%s)", display.TildeHome(r.Path), r.Source))
			}
		}
	}
	s := summaryWriter{w: out}
	fmt.Fprintln(out)
	if len(warnings) == 0 {
		s.section("WARNINGS", "none")
		return
	}
	s.section("WARNINGS", fmt.Sprintf("%d", len(warnings)))
	for _, w := range warnings {
		fmt.Fprintf(out, "  - %s\n", strings.ReplaceAll(w, "\n", "\n  "))
	}
}

// summarizeByLaunch prints what each kind of launch adds to the profile:
// profile show describes a run, the one that adds nothing.
func (p *launchPlan) summarizeByLaunch(out io.Writer, extraDomains []string) {
	s := summaryWriter{w: out}
	agentProfile := runtime.AgentProfilePrefix + p.agentCfg.TypeName()
	attended := p.cfg.WithAgentProfile(p.cfg.WithChatProfile(*p.prof), p.agentCfg.TypeName())
	var hosts []string
	for _, d := range attended.Domains {
		if !slices.Contains(p.prof.Domains, d) {
			hosts = append(hosts, d)
		}
	}
	row := func(label string, hosts []string, source string) {
		if len(hosts) > 0 {
			s.row(label, "reaches "+strings.Join(hosts, ", "), "")
			label = ""
		}
		if _, ok := p.cfg.Profiles[agentProfile]; ok {
			s.row(label, "the agent's own files", agentProfile)
		}
	}
	fmt.Fprintln(out)
	s.section("BY LAUNCH", "what each kind adds to the above")
	s.row("run, shell", "nothing", "")
	row("chat", hosts, agentProfile)
	for _, group := range attended.Services {
		if !slices.Contains(p.prof.Services, group) {
			s.row("", "the "+group+" (--no-clipboard keeps it closed)", runtime.ChatProfile)
		}
	}
	for _, d := range extraDomains {
		if !slices.Contains(attended.Domains, d) {
			hosts = append(hosts, d)
		}
	}
	row("exec", hosts, agentProfile)
	s.row("", "the run's output folder", "ateam")
}
