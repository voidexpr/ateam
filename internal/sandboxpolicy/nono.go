package sandboxpolicy

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// NonoInfo is what the installed nono applies whatever a profile says.
type NonoInfo struct {
	// Blocked lists the paths nono's required groups deny. No profile
	// removes them; a grant plus bypass_protection lifts one path.
	Blocked []string
	// Protected lists the roots of nono's own state (~/.nono,
	// $XDG_STATE_HOME/nono): a grant that contains one needs
	// allow_parent_of_protected. Empty: the default places under the home.
	Protected []string
}

// protectedRoots returns the roots of nono's own state for a policy.
func (info NonoInfo) protectedRoots(home string) []string {
	if len(info.Protected) > 0 {
		return info.Protected
	}
	return []string{filepath.Join(home, ".nono"), filepath.Join(home, ".local", "state", "nono")}
}

// NonoProfile is a nono profile file (`nono profile guide`, nono 0.82).
type NonoProfile struct {
	Extends    string         `json:"extends"`
	Meta       nonoMeta       `json:"meta"`
	Workdir    nonoWorkdir    `json:"workdir"`
	Filesystem nonoFilesystem `json:"filesystem"`
	Network    nonoNetwork    `json:"network"`
	// UnsafeSeatbelt holds raw macOS Seatbelt rules: nono has no read-only
	// rule inside a writable folder, Seatbelt does.
	UnsafeSeatbelt         []string `json:"unsafe_macos_seatbelt_rules,omitempty"`
	AllowParentOfProtected bool     `json:"allow_parent_of_protected,omitempty"`
}

type nonoMeta struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type nonoWorkdir struct {
	Access string `json:"access"`
}

type nonoFilesystem struct {
	Read             []string `json:"read,omitempty"`
	Allow            []string `json:"allow,omitempty"`
	Deny             []string `json:"deny,omitempty"`
	BypassProtection []string `json:"bypass_protection,omitempty"`
	// UnixSocket lists exact socket paths the command may connect to.
	UnixSocket         []string `json:"unix_socket,omitempty"`
	SuppressSavePrompt []string `json:"suppress_save_prompt"`
}

type nonoNetwork struct {
	Block       bool     `json:"block,omitempty"`
	AllowDomain []string `json:"allow_domain,omitempty"`
	OpenPort    []int    `json:"open_port,omitempty"`
}

var nonoNameRe = regexp.MustCompile(`[^A-Za-z0-9]+`)

// nonoName turns a profile name into what nono accepts: letters, digits
// and inner hyphens.
func nonoName(name string) string {
	if out := strings.Trim(nonoNameRe.ReplaceAllString(name, "-"), "-"); out != "" {
		return out
	}
	return "ateam"
}

// RenderNono renders a policy as a nono profile for goos. Nothing is added
// to the policy's paths: each setting follows from a rule.
//
//   - workdir.access is what the rules give on the working folder itself
//     (Policy.WorkDirAccess): readwrite under a profile whose write filter
//     includes ".", none under one that names no working folder.
//   - A grant that contains nono's own state (the home, ~/.local) needs
//     allow_parent_of_protected, which keeps that state closed. Such a
//     grant is wide: what nono's required deny groups block inside it is
//     lifted path by path, where the nearest rule of the policy is a grant.
//     So the profile's excludes decide alone what is unreadable there.
//     nono's required groups (credentials, keychains, browsers, shell
//     configs and history) cannot be removed from a profile.
//   - Any other grant inside a path nono blocks or the policy excludes, or
//     around a path nono blocks, is lifted as a whole.
//
// macOS only. Linux: nono refuses a deny inside a grant, and the listing of
// the home around the excluded paths is not ported yet, so it is refused.
func RenderNono(p *Policy, info NonoInfo, goos string) (*NonoProfile, error) {
	if goos != "darwin" {
		return nil, fmt.Errorf("the nono backend supports macOS only for now (this is %s): on Linux nono refuses a deny inside a grant", goos)
	}
	if err := p.checkRenderable(); err != nil {
		return nil, err
	}
	excluded := func(path string) bool {
		return slices.ContainsFunc(p.Exclude, func(ex Rule) bool { return Within(path, ex.Path) })
	}
	protected := info.protectedRoots(p.Home)
	wide := func(path string) bool {
		return slices.ContainsFunc(protected, func(root string) bool { return Within(root, path) })
	}
	grants := slices.Concat(p.Read, p.Write)
	var bypass []string
	for _, b := range info.Blocked {
		if p.Granted(b) && slices.ContainsFunc(grants, func(g Rule) bool { return wide(g.Path) && Within(b, g.Path) }) {
			bypass = append(bypass, b)
		}
	}
	// A read-only path is a raw Seatbelt deny, and what a write grant
	// inside one does against it was not checked.
	for _, r := range p.ReadOnly {
		if r.Reason != writeExcluded {
			continue
		}
		for _, g := range p.Write {
			if g.Path != r.Path && Within(g.Path, r.Path) {
				return nil, fmt.Errorf("the nono backend has no checked rule for a writable path inside one the write filter excludes (%s inside %s): use the ateam-fence backend, or drop one", g.Path, r.Path)
			}
		}
	}
	// A grant inside an excluded path keeps the exclude and reopens the
	// grant.
	for _, g := range grants {
		// The working folder is given by workdir.access, not listed.
		if wide(g.Path) || g.Path == p.WorkDir {
			continue
		}
		if excluded(g.Path) || slices.ContainsFunc(info.Blocked, func(b string) bool { return Within(g.Path, b) || Within(b, g.Path) }) {
			bypass = append(bypass, g.Path)
		}
	}
	prof := &NonoProfile{
		Extends: "default",
		Meta:    nonoMeta{Name: nonoName("ateam-" + p.Name), Description: "ateam profile " + p.Name},
		Workdir: nonoWorkdir{Access: p.WorkDirAccess()},
		Filesystem: nonoFilesystem{
			// The working folder is given by workdir.access.
			Read:             sortedPaths(withoutPath(p.rootGrant(p.Read), p.WorkDir)),
			Allow:            sortedPaths(withoutPath(p.Write, p.WorkDir)),
			Deny:             sortedPaths(p.Exclude),
			BypassProtection: sortedStrings(bypass),
			UnixSocket:       sortedPaths(p.Sockets),
			// nono's exit menu would save grants into a profile of its own:
			// rules live in ateam profiles only.
			SuppressSavePrompt: []string{"/"},
		},
		// A grant may only cover nono's own state with this flag (macOS
		// only).
		AllowParentOfProtected: slices.ContainsFunc(grants, func(g Rule) bool { return wide(g.Path) }),
	}
	prof.UnsafeSeatbelt = append(readOnlyRules(p), closedServiceRules(p)...)
	if err := p.checkListenIsLocal("nono on macOS"); err != nil {
		return nil, err
	}
	if len(p.Listen) > 0 && !p.HostLocalhost && len(p.Domains) == 0 {
		return nil, fmt.Errorf("the nono backend opens all of localhost or none of it, not one served port (listen %d): add localhost to domains", p.Listen[0].Port)
	}
	switch {
	case len(p.ProxyOnly()) > 0:
		return nil, fmt.Errorf("the nono backend lists hosts by name, with no port and no address (%s): use the ateam-fence backend, whose commands go through ateam's own proxy", strings.Join(p.ProxyOnly(), ", "))
	case len(p.DeniedDomains) > 0:
		return nil, fmt.Errorf("the nono backend has no checked rule to deny a host inside the allowed ones (%s): use the ateam-fence backend, or drop the deny", strings.Join(p.DeniedDomains, ", "))
	case p.NetworkClosed():
		// nono leaves the network open without a domain list.
		prof.Network = nonoNetwork{Block: true}
	case len(p.Domains) == 0:
		// Without a domain list nono leaves the network open, and whether
		// a block plus an open port closes the rest was not checked.
		return nil, fmt.Errorf("the nono backend cannot open localhost alone yet: add at least one host, or use the ateam-fence backend")
	default:
		// Port 0 is all of localhost: it covers the listed ports.
		prof.Network = nonoNetwork{AllowDomain: sortedStrings(p.Domains), OpenPort: []int{0}}
	}
	return prof, nil
}

// readOnlyRules renders the policy's read-only paths as Seatbelt rules:
// no write below the path, and no rename or removal of the folders above
// it up to the writable folder holding it, which would move the path out
// from under its rule.
func readOnlyRules(p *Policy) []string {
	var rules []string
	// A link on the way of a grant: the entry alone, so the name leads to
	// the place nono holds the grant at.
	for _, link := range p.Links {
		rules = append(rules, fmt.Sprintf("(allow file-read* (literal %s))", seatbeltString(link.Path)))
	}
	for _, r := range p.ReadOnly {
		rules = append(rules, fmt.Sprintf("(deny file-write* (subpath %s))", seatbeltString(r.Path)))
	}
	// The same pin for the folders above an excluded path: nono closes a
	// path by its name, and a folder renamed above it would give it another
	// (seen in a run: mv sub sub2, then sub2/secret.env was readable).
	for _, dir := range slices.Concat(p.PinnedDirs(), p.PinnedAboveExcludes()) {
		rules = append(rules, fmt.Sprintf("(deny file-write* (literal %s))", seatbeltString(dir)))
	}
	return sortedStrings(rules)
}

// seatbeltString quotes s as a Seatbelt (Scheme) string.
func seatbeltString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// withoutPath returns rules without the one on path.
func withoutPath(rules []Rule, path string) []Rule {
	return slices.DeleteFunc(slices.Clone(rules), func(r Rule) bool { return r.Path == path })
}

func sortedPaths(rules []Rule) []string {
	paths := make([]string, 0, len(rules))
	for _, r := range rules {
		paths = append(paths, r.Path)
	}
	return sortedStrings(paths)
}

func sortedStrings(in []string) []string {
	out := slices.Clone(in)
	sort.Strings(out)
	return slices.Compact(out)
}

// NonoPrefix is the nono command line up to the command to run. silent
// keeps nono's banner and summary off the terminal: for unattended runs.
// allowCwd: the profile gives the working folder (workdir.access is not
// none), and nono must not ask before sharing it.
func NonoPrefix(nono, profileFile, workDir string, silent, allowCwd bool) []string {
	// nono offers, when a command ends after a refusal, to save a grant
	// for it in a profile of its own: rules live in ateam profiles only.
	// suppress_save_prompt covers paths; a refused system service is
	// offered as a raw Seatbelt rule, which only this variable turns off.
	args := []string{"/usr/bin/env", "NONO_NO_SAVE_PROMPT=1", nono, "run"}
	if silent {
		args = append(args, "--silent")
	}
	cwd := []string{"--workdir", workDir}
	if allowCwd {
		cwd = append(cwd, "--allow-cwd")
	}
	// ATEAM_IN_SANDBOX tells an ateam started inside that a sandbox is
	// already in place: it must not start another, which cannot nest.
	return append(append(append(args, "--profile", profileFile), cwd...), "--", "/usr/bin/env", InSandboxEnv+"=1")
}

// InSandboxEnv is set for every command ateam runs under a sandbox backend.
const InSandboxEnv = "ATEAM_IN_SANDBOX"

// QueryNono asks the installed nono for the paths its required groups
// deny on this platform, keeping those that exist.
func QueryNono(ctx context.Context, nono string) (NonoInfo, error) {
	type group struct {
		Name     string `json:"name"`
		Required bool   `json:"required"`
	}
	var here []group
	if err := nonoJSON(ctx, nono, &here, "profile", "groups"); err != nil {
		return NonoInfo{}, err
	}
	var info NonoInfo
	if home, err := os.UserHomeDir(); err == nil {
		state := os.Getenv("XDG_STATE_HOME")
		if state == "" {
			state = filepath.Join(home, ".local", "state")
		}
		info.Protected = []string{filepath.Join(home, ".nono"), filepath.Join(state, "nono")}
	}
	for _, g := range here {
		if !g.Required {
			continue
		}
		var detail struct {
			Deny struct {
				Access []struct {
					Expanded string `json:"expanded"`
				} `json:"access"`
			} `json:"deny"`
		}
		if err := nonoJSON(ctx, nono, &detail, "profile", "groups", g.Name); err != nil {
			return NonoInfo{}, err
		}
		for _, a := range detail.Deny.Access {
			// nono lists every path it knows; lifting one that is not
			// there only draws a warning per launch.
			if _, err := os.Lstat(a.Expanded); err == nil {
				info.Blocked = append(info.Blocked, filepath.Clean(a.Expanded))
			}
		}
	}
	return info, nil
}

// inspect builds a nono command that only reads or checks profiles. Its
// update check is turned off: it costs seconds per call and a launch makes
// several.
func inspect(ctx context.Context, nono string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, nono, args...)
	cmd.Env = append(os.Environ(), "NONO_NO_UPDATE_CHECK=1")
	return cmd
}

func nonoJSON(ctx context.Context, nono string, out any, args ...string) error {
	args = append(args, "--json")
	data, err := inspect(ctx, nono, args...).Output()
	if err != nil {
		return fmt.Errorf("nono %s: %w", strings.Join(args, " "), err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("nono %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// WriteNonoProfile writes the profile beside dest, has nono validate it,
// then renames it: an invalid profile never replaces a good one.
func WriteNonoProfile(ctx context.Context, nono string, prof *NonoProfile, dest string) error {
	return writeValidated(prof, dest, func(tmp string) error {
		if out, err := inspect(ctx, nono, "profile", "validate", tmp).CombinedOutput(); err != nil {
			return fmt.Errorf("nono refuses the profile: %s", strings.TrimSpace(string(out)))
		}
		return nil
	})
}

// writeValidated writes a backend profile as indented JSON beside dest,
// has validate accept that file, then renames it: a refused profile never
// replaces a good one, and a launch never reads half a file.
func writeValidated(profile any, dest string, validate func(tmp string) error) error {
	data, err := json.MarshalIndent(profile, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	tmp := dest + ".part.json"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	if err := validate(tmp); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dest)
}
