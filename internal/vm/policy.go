// Package vm is the Linux VM ateam gives a project beside a launch: its
// network proxy, and later its image, its clone and its confinement
// (plans/feature_vm_lima_build_spec.md).
package vm

import (
	"fmt"
	"strings"

	"github.com/ateam/internal/vmproxy/proxy"
)

// PolicyText turns a profile's network entries into the policy file of a
// VM's proxy, one rule a line. An allow entry is a host ("example.com"),
// its subdomains ("*.example.com"), or either with a port
// ("example.com:22"); without a port the proxy allows 443 and 80. A deny
// entry refuses what it names whatever the allows say.
//
// An entry the proxy cannot hold as a rule is an error that names it: a
// VM must never run with less than its profile asked to refuse, or more
// than it asked to allow.
func PolicyText(allow, deny []string) (string, error) {
	var b strings.Builder
	b.WriteString("# Written by ateam from the profile's domains: not edited by hand.\n")
	seen := map[string]bool{}
	add := func(kind, entry, prefix string) error {
		entry = strings.TrimSpace(entry)
		if host, _, _ := strings.Cut(entry, ":"); host == "localhost" {
			return fmt.Errorf("%s entry %q: this machine's localhost is not reachable from a VM yet; name another host", kind, entry)
		}
		// One host, or its subdomains, with an optional port: not the
		// proxy's wider forms (an address range, "**", methods and paths),
		// which a profile's domains do not have.
		if strings.ContainsAny(entry, " \t!/") || entry == "**" {
			return fmt.Errorf("%s entry %q: want a host, *.host, or either with :PORT", kind, entry)
		}
		rule, ok := proxy.CanonicalRule(prefix + entry)
		if !ok {
			return fmt.Errorf("%s entry %q: want a host, *.host, or either with :PORT", kind, entry)
		}
		if !seen[rule] {
			seen[rule] = true
			b.WriteString(rule + "\n")
		}
		return nil
	}
	for _, entry := range allow {
		if err := add("domains", entry, ""); err != nil {
			return "", err
		}
	}
	for _, entry := range deny {
		if err := add("deny_domains", entry, "!"); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}
