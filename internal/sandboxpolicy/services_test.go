package sandboxpolicy

import (
	"slices"
	"strings"
	"testing"
)

// fileRules leaves out the rules on system services, which every nono
// profile holds.
func fileRules(rules []string) []string {
	return slices.DeleteFunc(slices.Clone(rules), func(rule string) bool { return strings.HasPrefix(rule, "(deny mach-lookup ") })
}

// A group of system services a policy opens is allowed by name under
// fence, which refuses the others on its own; under nono, which allows
// them all, the groups left out are denied.
func TestServices(t *testing.T) {
	deny := func(name string) string { return `(deny mach-lookup (global-name "` + name + `"))` }
	const clipboard, disk = "com.apple.pasteboard.1", "com.apple.DiskArbitration.diskarbitrationd"

	in := testInput(t)
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	fence, err := RenderFence(p, "darwin")
	if err != nil || fence.MacOS != nil {
		t.Errorf("no group, nothing for fence: %+v, %v", fence.MacOS, err)
	}
	nono, err := RenderNono(p, NonoInfo{}, "darwin")
	if err != nil || !slices.Contains(nono.UnsafeSeatbelt, deny(clipboard)) || !slices.Contains(nono.UnsafeSeatbelt, deny(disk)) {
		t.Errorf("no group, nono closes each: %v, %v", nono.UnsafeSeatbelt, err)
	}

	in.Services = []string{"clipboard", "clipboard"}
	if p, err = in.build(); err != nil || !slices.Equal(p.Services, []string{"clipboard"}) {
		t.Fatalf("services = %v, %v", p.Services, err)
	}
	if fence, err = RenderFence(p, "darwin"); err != nil || fence.MacOS == nil || !slices.Equal(fence.MacOS.Mach.Lookup, []string{clipboard}) {
		t.Errorf("fence looks up the clipboard only: %+v, %v", fence.MacOS, err)
	}
	if nono, err = RenderNono(p, NonoInfo{}, "darwin"); err != nil || slices.Contains(nono.UnsafeSeatbelt, deny(clipboard)) || !slices.Contains(nono.UnsafeSeatbelt, deny(disk)) {
		t.Errorf("nono leaves the clipboard and closes the disks: %v, %v", nono.UnsafeSeatbelt, err)
	}
	// Not a Linux notion.
	if fence, err = RenderFence(p, "linux"); err != nil || fence.MacOS != nil {
		t.Errorf("fence on Linux: %+v, %v", fence.MacOS, err)
	}

	in.Services = []string{"keychain"}
	if _, err = in.build(); err == nil || !strings.Contains(err.Error(), "clipboard") {
		t.Errorf("an unknown group names the known ones: %v", err)
	}
}

// Chrome registers a service of its own, under a name that ends in its
// process id: both backends get the prefix, to offer and to reach.
func TestServicesChrome(t *testing.T) {
	const name = "com.google.Chrome.MachPortRendezvousServer."
	register := `(allow mach-register (global-name-prefix "` + name + `"))`
	deny := `(deny mach-lookup (global-name-prefix "` + name + `"))`

	in := testInput(t)
	for _, open := range []bool{false, true} {
		in.Services = []string{"clipboard"}
		if open {
			in.Services = append(in.Services, "chrome")
		}
		p, err := in.build()
		if err != nil {
			t.Fatal(err)
		}
		fence, err := RenderFence(p, "darwin")
		if err != nil || slices.Contains(fence.MacOS.Mach.Register, name+"*") != open || slices.Contains(fence.MacOS.Mach.Lookup, name+"*") != open {
			t.Errorf("open %v, fence: %+v, %v", open, fence.MacOS, err)
		}
		if slices.Contains(fence.MacOS.Mach.Register, "com.apple.pasteboard.1") {
			t.Error("the clipboard is reached, never offered")
		}
		nono, err := RenderNono(p, NonoInfo{}, "darwin")
		if err != nil || slices.Contains(nono.UnsafeSeatbelt, register) != open || slices.Contains(nono.UnsafeSeatbelt, deny) == open {
			t.Errorf("open %v, nono: %v, %v", open, nono.UnsafeSeatbelt, err)
		}
	}
}

// Sound is a prefix of names (com.apple.audio.*): fence reaches it when
// the group is open; nono, which reaches every service, denies the prefix
// when it is not.
func TestServicesAudio(t *testing.T) {
	const prefix = "com.apple.audio."
	deny := `(deny mach-lookup (global-name-prefix "` + prefix + `"))`
	in := testInput(t)
	for _, open := range []bool{false, true} {
		in.Services = []string{"clipboard"}
		if open {
			in.Services = append(in.Services, "audio")
		}
		p, err := in.build()
		if err != nil {
			t.Fatal(err)
		}
		fence, err := RenderFence(p, "darwin")
		if err != nil || slices.Contains(fence.MacOS.Mach.Lookup, prefix+"*") != open || slices.Contains(fence.MacOS.Mach.Register, prefix+"*") {
			t.Errorf("open %v, fence: %+v, %v", open, fence.MacOS, err)
		}
		nono, err := RenderNono(p, NonoInfo{}, "darwin")
		if err != nil || slices.Contains(nono.UnsafeSeatbelt, deny) == open {
			t.Errorf("open %v, nono: %v, %v", open, nono.UnsafeSeatbelt, err)
		}
	}
}

// speech is closed under both backends when unlisted; extensions, which
// much of macOS asks for, is opened under fence when listed and never
// denied under nono.
func TestServicesSpeechAndExtensions(t *testing.T) {
	deny := func(name string) string { return `(deny mach-lookup (global-name "` + name + `"))` }
	const voices, pkd = "com.apple.accessibility.voices", "com.apple.pluginkit.pkd"
	in := testInput(t)
	for _, open := range []bool{false, true} {
		in.Services = []string{"clipboard"}
		if open {
			in.Services = append(in.Services, "speech", "extensions", "preferences")
		}
		p, err := in.build()
		if err != nil {
			t.Fatal(err)
		}
		fence, err := RenderFence(p, "darwin")
		if err != nil || slices.Contains(fence.MacOS.Mach.Lookup, voices) != open || slices.Contains(fence.MacOS.Mach.Lookup, pkd) != open {
			t.Errorf("open %v, fence: %+v, %v", open, fence.MacOS, err)
		}
		nono, err := RenderNono(p, NonoInfo{}, "darwin")
		if err != nil || slices.Contains(nono.UnsafeSeatbelt, deny(voices)) == open || slices.Contains(nono.UnsafeSeatbelt, deny(pkd)) || slices.Contains(nono.UnsafeSeatbelt, deny("com.apple.cfprefsd.daemon")) {
			t.Errorf("open %v, nono: %v, %v", open, nono.UnsafeSeatbelt, err)
		}
	}
}

// The system values a policy lists are given to fence, which reads its own
// list only; nono reads them all and gets no rule.
func TestSysctls(t *testing.T) {
	in := testInput(t)
	in.Sysctls = []string{"net.inet.*", "kern.hostid", "kern.hostid"}
	p, err := in.build()
	if err != nil || !slices.Equal(p.Sysctls, []string{"kern.hostid", "net.inet.*"}) {
		t.Fatalf("sysctls = %v, %v", p.Sysctls, err)
	}
	fence, err := RenderFence(p, "darwin")
	if err != nil || fence.MacOS == nil || !slices.Equal(fence.MacOS.Sysctl.Read, p.Sysctls) || len(fence.MacOS.Mach.Lookup) != 0 {
		t.Errorf("fence reads the two, and looks up no service: %+v, %v", fence.MacOS, err)
	}
	if fence, err = RenderFence(p, "linux"); err != nil || fence.MacOS != nil {
		t.Errorf("fence on Linux: %+v, %v", fence.MacOS, err)
	}
	nono, err := RenderNono(p, NonoInfo{}, "darwin")
	if err != nil || slices.ContainsFunc(nono.UnsafeSeatbelt, func(rule string) bool { return strings.Contains(rule, "sysctl") }) {
		t.Errorf("nono gets no rule on system values: %v, %v", nono.UnsafeSeatbelt, err)
	}

	in.Sysctls = []string{"*"}
	if p, err = in.build(); err != nil || !slices.Equal(p.Sysctls, []string{"*"}) {
		t.Errorf("every value: %v, %v", p.Sysctls, err)
	}
	for _, bad := range []string{"", "net.*.tcp", "kern hostid", `kern."x`, "**"} {
		in.Sysctls = []string{bad}
		if _, err = in.build(); err == nil || !strings.Contains(err.Error(), "mac_sysctls") {
			t.Errorf("%q must be refused: %v", bad, err)
		}
	}
}
