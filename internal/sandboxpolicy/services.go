package sandboxpolicy

import (
	"fmt"
	"slices"
	"strings"
)

// serviceGroups names the macOS system services a profile can open, by
// what they are for. A program reaches such a service by its name (a Mach
// lookup), not through a file or the network, so no file or network rule
// covers it: the clipboard is read through one.
//
// The names were read in the system's log of refusals, from pbpaste,
// diskutil list, system_profiler SPStorageDataType and
// networksetup -listallhardwareports under ateam-fence (macOS 26,
// 2026-12-07). A tool may ask for more once these answer.
var serviceGroups = map[string][]string{
	// The pasteboard: what was copied last, a password included.
	"clipboard": {"com.apple.pasteboard.1"},
	// Disks and volumes: diskutil, system_profiler.
	"disks": {"com.apple.DiskArbitration.diskarbitrationd", "com.apple.storagekitd", "com.apple.storagekitd.dm"},
	// The authorization service: networksetup asks it even to list.
	"authorization": {"com.apple.authd"},
}

// ServiceGroups lists the names a profile's services may hold.
func ServiceGroups() []string {
	names := make([]string, 0, len(serviceGroups))
	for name := range serviceGroups {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// addServices records the service groups of a launch, each once.
func (p *Policy) addServices(groups []string) error {
	for _, group := range groups {
		if _, ok := serviceGroups[group]; !ok {
			return fmt.Errorf("mac_services entry %q: want one of %s", group, strings.Join(ServiceGroups(), ", "))
		}
		if !slices.Contains(p.Services, group) {
			p.Services = append(p.Services, group)
		}
	}
	slices.Sort(p.Services)
	return nil
}

// machServices returns the service names of the groups the policy opens
// (open) or of every other group ateam knows.
func (p *Policy) machServices(open bool) []string {
	var names []string
	for _, group := range ServiceGroups() {
		if slices.Contains(p.Services, group) == open {
			names = append(names, serviceGroups[group]...)
		}
	}
	return names
}

// closedServiceRules are the raw Seatbelt rules that close, under nono,
// the groups a policy does not open: nono lets a command look up every
// service but the keychain's.
func closedServiceRules(p *Policy) []string {
	var rules []string
	for _, name := range p.machServices(false) {
		rules = append(rules, fmt.Sprintf("(deny mach-lookup (global-name %s))", seatbeltString(name)))
	}
	return rules
}
