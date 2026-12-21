package sandboxpolicy

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// serviceGroups names the macOS system services a profile can open, by
// what they are for. A program reaches such a service by its name (a Mach
// lookup), not through a file or the network, so no file or network rule
// covers it: the clipboard is read through one. A name ending in "*" is a
// prefix.
//
// The names were read in the system's log of refusals, from pbpaste,
// diskutil list, system_profiler SPStorageDataType and
// networksetup -listallhardwareports under ateam-fence (macOS 26,
// 2026-12-07), and from say (2026-12-17, 2026-12-21). A tool may ask for
// more once these answer.
var serviceGroups = map[string][]string{
	// The pasteboard: what was copied last, a password included.
	"clipboard": {"com.apple.pasteboard.1"},
	// Disks and volumes: diskutil, system_profiler.
	"disks": {"com.apple.DiskArbitration.diskarbitrationd", "com.apple.storagekitd", "com.apple.storagekitd.dm"},
	// The authorization service: networksetup asks it even to list.
	"authorization": {"com.apple.authd"},
	// Core Audio: playing and recording sound (say, afplay). Recording
	// still needs the microphone permission macOS gives the terminal.
	"audio": {"com.apple.audio.*", "com.apple.audioanalyticsd"},
	// Speech: the list of voices say and the speech synthesizers read.
	"speech": {"com.apple.accessibility.voices", "com.apple.ax.MauiTTSSupport.*"},
	// App extensions: finding and starting one (a speech synthesizer is
	// an audio extension, run as its own process outside the sandbox), and
	// the privacy checks (TCC) it makes. A group of openOnlyGroups.
	"extensions": {"com.apple.pluginkit.pkd", "com.apple.CoreServices.coreservicesd", "com.apple.tccd", "com.apple.tccd.system", "com.apple.runningboard"},
	// The preferences daemon: a program reads its preferences through it.
	// fence allows reading preferences, but not reaching the daemon, so a
	// program falls back on the files, which a profile closes; say then
	// produces nothing. Refused without a trace in the system's log. A group
	// of openOnlyGroups.
	"preferences": {"com.apple.cfprefsd.daemon", "com.apple.cfprefsd.agent"},
	// Chrome's own: its first process registers the service, and the ones
	// it starts (a tab, the network) look it up to be given their part.
	// Without it Chrome stops at launch. A group of registeredGroups.
	"chrome": {
		"com.google.Chrome.MachPortRendezvousServer.*",
		"com.google.Chrome.beta.MachPortRendezvousServer.*",
		"com.google.Chrome.dev.MachPortRendezvousServer.*",
		"com.google.Chrome.canary.MachPortRendezvousServer.*",
		"com.google.chrome.for.testing.MachPortRendezvousServer.*",
		"org.chromium.Chromium.MachPortRendezvousServer.*",
	},
}

// registeredGroups are the groups whose services the command offers
// itself (a Mach register), besides reaching them. Both backends refuse
// every other registration.
var registeredGroups = []string{"chrome"}

// openOnlyGroups are the groups that listing opens under ateam-fence, and
// that nono leaves as it is when they are not listed: services much of
// macOS asks for, which nono reaches by default; denying them in every
// launch that does not list the group would break unrelated tools.
var openOnlyGroups = []string{"extensions", "preferences"}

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
// (open) or of every other group ateam knows, but openOnlyGroups.
func (p *Policy) machServices(open bool) []string {
	var names []string
	for _, group := range ServiceGroups() {
		if slices.Contains(p.Services, group) == open && (open || !slices.Contains(openOnlyGroups, group)) {
			names = append(names, serviceGroups[group]...)
		}
	}
	return names
}

// registeredServices returns the names the policy lets a command register.
func (p *Policy) registeredServices() []string {
	var names []string
	for _, group := range registeredGroups {
		if slices.Contains(p.Services, group) {
			names = append(names, serviceGroups[group]...)
		}
	}
	return names
}

// machName is the Seatbelt filter for a service name, or for a prefix
// ending in "*".
func machName(name string) string {
	if prefix, ok := strings.CutSuffix(name, "*"); ok {
		return fmt.Sprintf("(global-name-prefix %s)", seatbeltString(prefix))
	}
	return fmt.Sprintf("(global-name %s)", seatbeltString(name))
}

// serviceRules are the raw Seatbelt rules that close, under nono,
// the groups a policy does not open (nono lets a command look up every
// service but the keychain's), and let it register those it may offer.
func serviceRules(p *Policy) []string {
	var rules []string
	for _, name := range p.machServices(false) {
		rules = append(rules, fmt.Sprintf("(deny mach-lookup %s)", machName(name)))
	}
	for _, name := range p.registeredServices() {
		rules = append(rules, fmt.Sprintf("(allow mach-register %s)", machName(name)))
	}
	return rules
}

// systemInfoEntry is a kind of system information, or "*".
var systemInfoEntry = regexp.MustCompile(`^(\*|[A-Za-z0-9_][A-Za-z0-9_.-]*)$`)

// addSystemInfo records the kinds of system information a launch may ask
// the kernel for (Seatbelt system-info), each once: the free space of a
// volume ("vfs.disk-space"), which say asks for. A program gets it by kind,
// not through a file or a system value. fence refuses every kind; nono
// gives them, so the entries change nothing there.
func (p *Policy) addSystemInfo(kinds []string) error {
	for _, kind := range kinds {
		if !systemInfoEntry.MatchString(kind) {
			return fmt.Errorf(`mac_system_info entry %q: want a kind ("vfs.disk-space") or "*"`, kind)
		}
		if !slices.Contains(p.SystemInfo, kind) {
			p.SystemInfo = append(p.SystemInfo, kind)
		}
	}
	slices.Sort(p.SystemInfo)
	return nil
}

// sysctlEntry is a system value's name, a prefix ending in "*", or "*".
var sysctlEntry = regexp.MustCompile(`^(\*|[A-Za-z0-9_][A-Za-z0-9_.-]*\*?)$`)

// addSysctls records the system values a launch may read besides the
// backend's own list, each once. A program reads such a value by name
// (sysctl), not through a file: a refused one fails with "Operation not
// permitted", often far from its cause. fence gives a fixed list; nono
// gives them all, so the entries change nothing there.
func (p *Policy) addSysctls(names []string) error {
	for _, name := range names {
		if !sysctlEntry.MatchString(name) {
			return fmt.Errorf(`mac_sysctls entry %q: want a name ("kern.hostid"), a prefix ("net.inet.*") or "*"`, name)
		}
		if !slices.Contains(p.Sysctls, name) {
			p.Sysctls = append(p.Sysctls, name)
		}
	}
	slices.Sort(p.Sysctls)
	return nil
}
