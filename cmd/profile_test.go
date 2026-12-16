package cmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ateam/internal/runtime"
)

// A vm block's lists print in one order, run after run.
func TestPrintComposedProfileVMOrder(t *testing.T) {
	p := &runtime.ProfileConfig{Name: "p", VMs: []runtime.ProfileVM{{
		Name: "docker", Mounts: []string{"/work:w"}, Domains: []string{"example.org"}, DenyDomains: []string{"bad.example.org"},
	}}}
	for range 20 {
		var out bytes.Buffer
		printComposedProfile(&out, p)
		text := out.String()
		mounts, domains, deny := strings.Index(text, "mounts /work:w"), strings.Index(text, " domains example.org"), strings.Index(text, "deny_domains bad.example.org")
		if mounts < 0 || mounts > domains || domains > deny {
			t.Fatalf("mounts, domains, deny_domains at %d, %d, %d in:\n%s", mounts, domains, deny, text)
		}
	}
}
