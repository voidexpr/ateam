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
