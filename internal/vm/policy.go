// Package vm is the Linux VM ateam gives a project beside a launch: its
// network proxy, and later its image, its clone and its confinement
// (plans/feature_vm_lima_build_spec.md).
package vm

import (
	"fmt"
	"net/netip"
	"strings"

	"github.com/ateam/internal/vmproxy/proxy"
)

// PolicyText turns a profile's network entries into the policy file of a
// proxy, one rule a line. An allow entry is a host ("example.com"), its
// subdomains ("*.example.com"), an address ("10.0.0.5") or a range of
// addresses ("10.0.0.0/24"), each with or without a port
// ("example.com:22", "[fd00::5]:5432"); without a port the proxy allows
// 443 and 80. A deny entry refuses what it names whatever the allows say.
//
// A loopback, private or link-local address is reached by an entry that
// is the address itself, never by a name: the proxy does not carry a
// name to such an address, whoever answers for the name could point it
// there. So "localhost" is no entry: "127.0.0.1:PORT" is.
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
		const want = "want a host, *.host, an address or a range of addresses, each with or without :PORT"
		if host, port, _ := strings.Cut(entry, ":"); host == "localhost" {
			if port == "" {
				port = "PORT"
			}
			return fmt.Errorf("%s entry %q: a name is never carried to a local address, whoever answers for the name could point it there: write the address itself, 127.0.0.1:%s", kind, entry, port)
		}
		// Not the proxy's wider forms ("**", methods and paths), which a
		// profile's domains do not have. A "/" is a range's alone.
		if strings.ContainsAny(entry, " \t!") || entry == "**" || (strings.Contains(entry, "/") && !isRange(entry)) {
			return fmt.Errorf("%s entry %q: %s", kind, entry, want)
		}
		rule, ok := proxy.CanonicalRule(prefix + entry)
		if !ok {
			return fmt.Errorf("%s entry %q: %s", kind, entry, want)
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

// isRange reports whether entry is a range of addresses, with or without
// a port: "10.0.0.0/8", "10.0.0.0/8:5432", "[fd00::]/8:22".
func isRange(entry string) bool {
	rangeOf := func(s string) bool {
		_, err := netip.ParsePrefix(strings.NewReplacer("[", "", "]", "").Replace(s))
		return err == nil
	}
	if rangeOf(entry) {
		return true
	}
	i := strings.LastIndexByte(entry, ':')
	return i > 0 && rangeOf(entry[:i])
}
