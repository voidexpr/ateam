package sandboxpolicy

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"time"
)

// The software a BackendStamp names.
const (
	SoftwareNono  = "nono"
	SoftwareFence = "fence"
)

const backendAnswer = 20 * time.Second

// fenceModule is the module ateam builds fence from, whatever go.mod
// replaces it with.
const fenceModule = "github.com/fencesandbox/fence"

// BackendLists is what a sandbox opens and closes with no rule of ateam's,
// as absolute paths.
type BackendLists struct {
	Read    []string
	Write   []string
	Blocked []string
}

// Installed is the backend a launch would start, as far as it can be told
// without starting a sandbox. Version is "" when it cannot be told: no
// drift is reported then. Lists is nil for a backend that cannot print
// its lists.
type Installed struct {
	Software string
	Version  string
	Lists    func() (*BackendLists, error)
}

// InstalledBackend says what is installed for a backend of ateam ("nono",
// "ateam-fence"). nono is asked for its version; fence is the module
// ateam was built with. nono is the nono binary, "" when it is not in
// PATH. Each question to nono has backendAnswer to be answered.
func InstalledBackend(backend, nono string) Installed {
	switch backend {
	case backendNono:
		in := Installed{Software: SoftwareNono}
		if nono == "" {
			return in
		}
		ctx, cancel := context.WithTimeout(context.Background(), backendAnswer)
		defer cancel()
		out, err := inspect(ctx, nono, "--version").Output()
		if err != nil {
			return in
		}
		// "nono 0.82.0"
		if fields := strings.Fields(string(out)); len(fields) > 0 {
			in.Version = fields[len(fields)-1]
		}
		in.Lists = func() (*BackendLists, error) {
			ctx, cancel := context.WithTimeout(context.Background(), backendAnswer)
			defer cancel()
			return nonoLists(ctx, nono)
		}
		return in
	case backendFence:
		return Installed{Software: SoftwareFence, Version: fenceVersion()}
	}
	return Installed{}
}

// fenceVersion is the version of the fence module in this binary, "" when
// the binary does not say.
func fenceVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, dep := range info.Deps {
		if dep.Path != fenceModule {
			continue
		}
		if dep.Replace != nil {
			return dep.Replace.Version
		}
		return dep.Version
	}
	return ""
}

// nonoLists asks the installed nono for the groups of its default profile
// on this system and the paths of each. No sandbox is started. A path
// nono sets per launch ($TMPDIR) is left out: no rule describes it.
func nonoLists(ctx context.Context, nono string) (*BackendLists, error) {
	var profile struct {
		Groups struct {
			Include []string `json:"include"`
		} `json:"groups"`
	}
	if err := nonoJSON(ctx, nono, &profile, "profile", "show", "default"); err != nil {
		return nil, err
	}
	var here []struct {
		Name string `json:"name"`
	}
	if err := nonoJSON(ctx, nono, &here, "profile", "groups"); err != nil {
		return nil, err
	}
	type path struct {
		Raw      string `json:"raw"`
		Expanded string `json:"expanded"`
	}
	add := func(to *[]string, paths []path) {
		for _, p := range paths {
			if !strings.Contains(p.Raw, "$") {
				*to = append(*to, filepath.Clean(p.Expanded))
			}
		}
	}
	lists := &BackendLists{}
	for _, name := range profile.Groups.Include {
		if !slices.ContainsFunc(here, func(g struct {
			Name string `json:"name"`
		}) bool {
			return g.Name == name
		}) {
			continue
		}
		var group struct {
			Allow struct {
				Read      []path `json:"read"`
				Write     []path `json:"write"`
				ReadWrite []path `json:"readwrite"`
			} `json:"allow"`
			Deny struct {
				Access []path `json:"access"`
			} `json:"deny"`
		}
		if err := nonoJSON(ctx, nono, &group, "profile", "groups", name); err != nil {
			return nil, err
		}
		add(&lists.Read, group.Allow.Read)
		add(&lists.Write, group.Allow.Write)
		add(&lists.Write, group.Allow.ReadWrite)
		add(&lists.Blocked, group.Deny.Access)
	}
	return lists, nil
}

// driftShown is how many differences between the lists a warning names.
const driftShown = 4

// Drift returns the warning for a policy whose native rules were taken
// from another version of the backend than the one installed, "" when
// they agree or when the installed version cannot be told. It is a
// warning, never a refusal: the rules that describe a backend are not
// sent to it, so the sandbox does what the installed version does; what
// ateam says of a path no rule of the launch covers may be out of date.
// The lists are compared with the profile's own rules, as f holds them,
// whatever the launch replaced.
func (p *Policy) Drift(in Installed, f Filters, goos string) string {
	if in.Version == "" {
		return ""
	}
	var stamp *BackendStamp
	for i, s := range p.Stamps {
		if s.Software == in.Software && s.Version != in.Version {
			stamp = &p.Stamps[i]
			break
		}
	}
	if stamp == nil {
		return ""
	}
	msg := fmt.Sprintf("the installed %s is %s, and profile %s describes %s %s: what the sandbox opens and closes on its own is the installed version's, and the rules of the profile may no longer say it",
		in.Software, in.Version, stamp.Profile, stamp.Software, stamp.Version)
	if in.Lists == nil {
		return msg
	}
	lists, err := in.Lists()
	if err != nil {
		return msg + fmt.Sprintf(" (its lists could not be read: %v)", err)
	}
	own, err := f.Resolve(Launch{Profiles: []string{stamp.Profile}, NoExpand: true, GOOS: goos}, p.WorkDir, p.Home)
	if err != nil {
		return msg
	}
	var diffs []string
	compare := func(what string, profile []FilterRule, exclude bool, installed []string) {
		var described []string
		for _, rule := range profile {
			if !rule.Pattern && rule.Include != exclude {
				described = append(described, rule.Path)
			}
		}
		for _, path := range installed {
			if !slices.Contains(described, path) {
				diffs = append(diffs, fmt.Sprintf("%s %s, not in the profile", path, what))
			}
		}
		for _, path := range described {
			if !slices.Contains(installed, path) {
				diffs = append(diffs, fmt.Sprintf("%s no longer %s", path, what))
			}
		}
	}
	compare("readable", own.BackendRead, false, lists.Read)
	compare("writable", own.BackendWrite, false, lists.Write)
	compare("blocked", own.BackendRead, true, lists.Blocked)
	switch n := len(diffs); {
	case n == 0:
		return msg + ". Its lists are the same as the profile's"
	case n > driftShown:
		return msg + fmt.Sprintf(". %d differences, the first: %s", n, strings.Join(diffs[:driftShown], "; "))
	default:
		return msg + ". Differences: " + strings.Join(diffs, "; ")
	}
}
