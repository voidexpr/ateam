package sandboxpolicy

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestRenderFence(t *testing.T) {
	in := testInput(t)
	in.Exclude = []string{"~/.ssh"}
	in.Read = []string{"/opt/data"}
	in.Write = []string{"~/go/pkg"}
	in.Domains = []string{"proxy.golang.org", "api.anthropic.com"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := RenderFence(p, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	fs := cfg.Filesystem
	ssh, pkg := filepath.Join(in.Home, ".ssh"), filepath.Join(in.Home, "go/pkg")
	if !fs.DefaultDenyRead {
		t.Error("reading must be closed outside the grants")
	}
	// Every writable path is readable too: fence's write grant alone is not.
	for _, want := range []string{in.Home, "/opt/data", in.WorkDir, pkg} {
		if !slices.Contains(fs.AllowRead, want) {
			t.Errorf("allowRead misses %s: %v", want, fs.AllowRead)
		}
	}
	if !slices.Equal(fs.AllowWrite, sortedStrings([]string{in.WorkDir, pkg})) {
		t.Errorf("allowWrite = %v", fs.AllowWrite)
	}
	// An excluded path is closed for reads and for writes: ateam.hcl lies
	// inside the writable working folder.
	hcl := filepath.Join(in.ProjectDir, "ateam.hcl")
	for _, want := range []string{ssh, in.AteamHome, hcl} {
		if !slices.Contains(fs.DenyRead, want) || !slices.Contains(fs.DenyWrite, want) {
			t.Errorf("%s must be in denyRead and denyWrite: %v / %v", want, fs.DenyRead, fs.DenyWrite)
		}
	}
	net := cfg.Network
	if !slices.Equal(net.AllowedDomains, []string{"api.anthropic.com", "proxy.golang.org"}) || net.AllowLocalBinding || net.AllowLocalOutbound {
		t.Errorf("network = %+v", net)
	}
	if cfg.Command.UseDefaults {
		t.Error("fence's own command list must be off: the policy has no command rule")
	}

	p.Domains = nil
	cfg, _ = RenderFence(p, "darwin")
	if net := cfg.Network; len(net.AllowedDomains) != 0 || net.AllowLocalBinding || net.AllowLocalOutbound {
		t.Errorf("no domain must close the network, localhost included: %+v", net)
	}
	if _, err := RenderFence(p, "windows"); err == nil {
		t.Error("an unsupported system must be refused")
	}
}

// On Linux fence opens localhost one listed port at a time: it stays
// closed, which is said in the notes. The denies are the same; the folder
// above a read-only path is bound onto itself so it cannot be renamed.
func TestRenderFenceLinux(t *testing.T) {
	in := testInput(t)
	if err := os.MkdirAll(filepath.Join(in.WorkDir, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	in.Exclude = []string{"~/.ssh"}
	in.Domains = []string{"example.com"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	mac, err := RenderFence(p, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	linux, err := RenderFence(p, "linux")
	if err != nil {
		t.Fatal(err)
	}
	if net := linux.Network; net.AllowLocalBinding || net.AllowLocalOutbound || !slices.Equal(net.AllowedDomains, []string{"example.com"}) {
		t.Errorf("network = %+v", net)
	}
	if !reflect.DeepEqual(mac.Filesystem.DenyRead, linux.Filesystem.DenyRead) {
		t.Errorf("the read denies must not depend on the system:\n%+v\n%+v", mac.Filesystem, linux.Filesystem)
	}
	// Linux seals the project's .ateam: the folder is a write deny and the
	// entries that stay open are allowed inside it, so nothing new can be
	// created there. macOS closes each name by its path instead.
	if !slices.Equal(p.Sealed, []Rule{{Path: in.ProjectDir, Source: "ateam", Own: true, Reason: p.Sealed[0].Reason}}) {
		t.Fatalf("sealed = %+v", p.Sealed)
	}
	if want := sortedStrings(append(slices.Clone(mac.Filesystem.DenyWrite), in.ProjectDir)); !slices.Equal(linux.Filesystem.DenyWrite, want) {
		t.Errorf("Linux adds the sealed folder to the write denies: %v", linux.Filesystem.DenyWrite)
	}
	runtime := filepath.Join(in.ProjectDir, "runtime")
	if !slices.Contains(linux.Filesystem.AllowWrite, runtime) || slices.Contains(mac.Filesystem.AllowWrite, runtime) {
		t.Errorf("an open entry of the sealed folder is allowed inside it on Linux only: %v", linux.Filesystem.AllowWrite)
	}
	for _, closed := range []string{"ateam.hcl", "notes.md"} {
		if slices.Contains(linux.Filesystem.AllowWrite, filepath.Join(in.ProjectDir, closed)) {
			t.Errorf("%s is ateam's own: not writable in the sealed folder", closed)
		}
	}
	git := filepath.Join(in.WorkDir, ".git")
	if !slices.Contains(linux.Filesystem.AllowWrite, git) || slices.Contains(mac.Filesystem.AllowWrite, git) {
		t.Errorf(".git is pinned by a mount on Linux only: linux %v, mac %v", linux.Filesystem.AllowWrite, mac.Filesystem.AllowWrite)
	}
	if !slices.ContainsFunc(FenceNotes("linux"), func(n string) bool { return strings.Contains(n, "localhost of its own") }) {
		t.Errorf("the notes must say the host's localhost is closed: %v", FenceNotes("linux"))
	}
}

// On Linux fence closes a path with a mount, so a protected path that does
// not exist yet inside a writable folder can be created: it is listed as
// not enforced, never left unsaid.
func TestFenceGaps(t *testing.T) {
	in := testInput(t)
	if err := os.MkdirAll(filepath.Join(in.WorkDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	in.Exclude = []string{"~/.ssh"} // does not exist, but nothing can be created in the home
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	if gaps := FenceGaps(p, "darwin"); len(gaps) != 0 {
		t.Errorf("Seatbelt closes a path that does not exist: %v", paths(gaps))
	}
	gaps := paths(FenceGaps(p, "linux"))
	if want := filepath.Join(in.WorkDir, ".git", "hooks"); !slices.Contains(gaps, want) {
		t.Errorf("%s does not exist and can be created: %v", want, gaps)
	}
	for _, never := range []string{
		filepath.Join(in.ProjectDir, "ateam.hcl"),   // exists
		filepath.Join(in.ProjectDir, "secrets.env"), // in the sealed .ateam: cannot be created
		filepath.Join(in.ProjectDir, "profiles"),
		filepath.Join(in.Home, ".ssh"), in.AteamHome, // outside every writable folder
	} {
		if slices.Contains(gaps, never) {
			t.Errorf("%s is not a gap: %v", never, gaps)
		}
	}

	// A write grant of the project's .ateam itself opens it: not sealed.
	in.Write = []string{in.ProjectDir}
	if p, err = in.build(); err != nil || len(p.Sealed) != 0 {
		t.Errorf("an opened .ateam is not sealed: %+v, %v", p.Sealed, err)
	}
}

// A read inside a folder that stays excluded is opened by the fork's
// carve-out: allowed and denied at once, the deeper path winning in fence.
// A write there cannot be expressed: refused and named, never dropped.
func TestRenderFenceGrantInsideExclude(t *testing.T) {
	in := testInput(t)
	in.Exclude = []string{"~/.ssh"}
	in.Read = []string{"~/.ssh/config"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := RenderFence(p, "darwin")
	if err != nil {
		t.Fatalf("a read inside an excluded folder is a carve-out: %v", err)
	}
	ssh := filepath.Join(in.Home, ".ssh")
	fs := cfg.Filesystem
	if !slices.Contains(fs.AllowRead, filepath.Join(ssh, "config")) || !slices.Contains(fs.DenyRead, ssh) {
		t.Errorf("the folder is denied and the file allowed inside it: %+v", fs)
	}
	if !slices.Contains(fs.DenyWrite, ssh) || slices.Contains(fs.AllowWrite, filepath.Join(ssh, "config")) {
		t.Errorf("the reopened file stays read-only: %+v", fs)
	}

	in.Read, in.Write = nil, []string{"~/.ssh/known_hosts"}
	if p, err = in.build(); err != nil {
		t.Fatal(err)
	}
	// A write there: the same carve-out, for writes, on both systems.
	known := filepath.Join(ssh, "known_hosts")
	for _, goos := range []string{"darwin", "linux"} {
		if cfg, err = RenderFence(p, goos); err != nil {
			t.Fatalf("a write inside an excluded folder is a carve-out on %s: %v", goos, err)
		}
		if fs := cfg.Filesystem; !slices.Contains(fs.AllowWrite, known) || !slices.Contains(fs.AllowRead, known) || !slices.Contains(fs.DenyWrite, ssh) {
			t.Errorf("%s: the folder is denied and the path allowed inside it: %+v", goos, fs)
		}
	}
	// The same policy is one nono expresses.
	if _, err := RenderNono(p, NonoInfo{}, "darwin"); err != nil {
		t.Errorf("nono renders it: %v", err)
	}
}

// A read of exactly an excluded path inside a writable folder, and the
// repository's hooks and config, stay readable and are write-denied.
func TestFenceKeepsReadOnlyInsideWritableFolder(t *testing.T) {
	in := testInput(t)
	if err := os.MkdirAll(filepath.Join(in.WorkDir, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	hcl := filepath.Join(in.ProjectDir, "ateam.hcl")
	in.Read = []string{hcl}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := RenderFence(p, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	fs := cfg.Filesystem
	for _, want := range []string{hcl, filepath.Join(in.WorkDir, ".git", "hooks"), filepath.Join(in.WorkDir, ".git", "config")} {
		if !slices.Contains(fs.DenyWrite, want) {
			t.Errorf("denyWrite misses %s: %v", want, fs.DenyWrite)
		}
		if slices.Contains(fs.DenyRead, want) {
			t.Errorf("%s must stay readable: %v", want, fs.DenyRead)
		}
	}

	in.Read, in.Write = nil, []string{hcl} // opened fully, on purpose
	p, _ = in.build()
	cfg, _ = RenderFence(p, "darwin")
	if slices.Contains(cfg.Filesystem.DenyWrite, hcl) || !slices.Contains(cfg.Filesystem.AllowWrite, hcl) {
		t.Errorf("an explicit write is not read-only: %+v", cfg.Filesystem)
	}
}

func TestWriteFenceConfig(t *testing.T) {
	in := testInput(t)
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := RenderFence(p, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "sub", "fence.json")
	refuse := func(string) error { return errors.New("refused") }
	if err := WriteFenceConfig(cfg, dest, refuse); err == nil {
		t.Fatal("a refused configuration must be an error")
	}
	if entries, _ := os.ReadDir(filepath.Dir(dest)); len(entries) != 0 {
		t.Errorf("a refused configuration leaves no file: %v", entries)
	}
	if err := WriteFenceConfig(cfg, dest, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	// The keys are fence's: a list fence does not find is a rule it drops.
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("%v in %s", err, data)
	}
	for section, keys := range map[string][]string{
		"filesystem": {"defaultDenyRead", "allowRead", "denyRead", "allowWrite", "denyWrite"},
		"network":    {"allowedDomains", "allowLocalBinding", "allowLocalOutbound"},
		"command":    {"useDefaults"},
	} {
		var fields map[string]any
		if err := json.Unmarshal(doc[section], &fields); err != nil {
			t.Fatalf("%s: %v in %s", section, err, data)
		}
		for _, key := range keys {
			if _, ok := fields[key]; !ok {
				t.Errorf("%s.%s is missing in %s", section, key, data)
			}
		}
	}
	if got := FencePrefix("/bin/ateam", dest, in.WorkDir, FenceStart{}); !slices.Equal(got, []string{"/bin/ateam", "fence-exec", "--settings", dest, "--workdir", in.WorkDir, "--"}) {
		t.Errorf("prefix = %v", got)
	}
	if got := FencePrefix("ateam", "f.json", "/w", FenceStart{RefusalTag: "_0123abcde_SBX"}); !slices.Equal(got[len(got)-3:], []string{"--refusal-tag", "_0123abcde_SBX", "--"}) {
		t.Errorf("prefix with a refusal tag = %v", got)
	}
}

// A served port: on Linux fence bridges it out of the sandbox's own
// localhost; on macOS it is reachable when all of localhost is open, and
// never from other machines.
func TestListenPorts(t *testing.T) {
	build := func(domains, listen []string) *Policy {
		t.Helper()
		in := testInput(t)
		in.Domains, in.Listen = domains, listen
		p, err := in.build()
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := build(nil, []string{"3000", "127.0.0.1:8080", "localhost:3000", "0.0.0.0:9000"})
	want := []ListenPort{{Port: 3000}, {Port: 8080}, {Port: 9000, Public: true}}
	if !slices.Equal(p.Listen, want) || p.NetworkClosed() {
		t.Fatalf("listen = %+v", p.Listen)
	}
	if _, err := RenderFence(p, "linux"); err != nil {
		t.Errorf("Linux needs no host for a served port: %v", err)
	}
	if got := FenceExposures(p, "linux"); !slices.Equal(got, []string{"127.0.0.1:3000", "127.0.0.1:8080", "0.0.0.0:9000"}) {
		t.Errorf("exposures = %v", got)
	}
	if got := FencePrefix("ateam", "f.json", "/w", FenceStartOf(p, "linux")); !slices.Equal(got[len(got)-7:], []string{"--expose", "127.0.0.1:3000", "--expose", "127.0.0.1:8080", "--expose", "0.0.0.0:9000", "--"}) {
		t.Errorf("prefix = %v", got)
	}
	if got := FenceCLIPrefix("f.json", []string{"127.0.0.1:3000"}); !slices.Equal(got[len(got)-3:], []string{"-p", "127.0.0.1:3000", "--"}) {
		t.Errorf("fence command prefix = %v", got)
	}
	if len(FenceExposures(p, "darwin")) != 0 {
		t.Error("macOS shares this machine's localhost: nothing to bridge")
	}

	// macOS: other machines never; this machine, that port alone under
	// fence, and only with localhost open under nono.
	if _, err := RenderFence(p, "darwin"); err == nil || !strings.Contains(err.Error(), "0.0.0.0:9000") {
		t.Errorf("a port for other machines must be refused on macOS: %v", err)
	}
	p = build(nil, []string{"3000"})
	if cfg, err := RenderFence(p, "darwin"); err != nil || !slices.Equal(cfg.Network.AllowLocalBindingPorts, []int{3000}) || cfg.Network.AllowLocalBinding {
		t.Errorf("ateam-fence: a served port on its own: %+v, %v", cfg, err)
	}
	if _, err := RenderNono(p, NonoInfo{}, "darwin"); err == nil || !strings.Contains(err.Error(), "listen 3000") {
		t.Errorf("nono: a served port without localhost open must be refused: %v", err)
	}
	p = build([]string{"example.com"}, []string{"3000"})
	if _, err := RenderNono(p, NonoInfo{}, "darwin"); err != nil {
		t.Errorf("with a host, localhost is open: %v", err)
	}

	for _, entry := range []string{"0", "70000", "x", "10.0.0.5:80", "example.com:80", ""} {
		in := testInput(t)
		in.Listen = []string{entry}
		if _, err := in.build(); err == nil {
			t.Errorf("listen entry %q must be refused", entry)
		}
	}
}

// Localhost has three forms and no backend takes all of them on both
// systems: each renders what it has and refuses the rest by name.
func TestNetworkRulesPerBackend(t *testing.T) {
	build := func(domains []string, deny ...string) *Policy {
		t.Helper()
		in := testInput(t)
		in.Domains, in.Deny = domains, deny
		p, err := in.build()
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	refused := func(what string, err error, want string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s must be refused, naming %q: %v", what, want, err)
		}
	}

	// localhost:PORT, with a host
	p := build([]string{"example.com", "localhost:5432", "localhost:3000"})
	if !slices.Equal(p.HostPorts, []int{3000, 5432}) || p.HostLocalhost || !slices.Equal(p.Domains, []string{"example.com"}) {
		t.Fatalf("policy = %+v", p)
	}
	linux, err := RenderFence(p, "linux")
	if err != nil {
		t.Fatal(err)
	}
	if net := linux.Network; !net.AllowLocalOutbound || !slices.Equal(net.AllowLocalOutboundPorts, []int{3000, 5432}) || net.AllowLocalBinding {
		t.Errorf("Linux bridges each listed port: %+v", net)
	}
	mac, err := RenderFence(p, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	if net := mac.Network; !net.AllowLocalOutbound || !slices.Equal(net.AllowLocalOutboundPorts, []int{3000, 5432}) || net.AllowLocalBinding {
		t.Errorf("macOS opens each listed port, and no other: %+v", net)
	}
	// A host alone opens nothing of localhost.
	if mac, err = RenderFence(build([]string{"example.com"}), "darwin"); err != nil || mac.Network.AllowLocalOutbound || mac.Network.AllowLocalBinding {
		t.Errorf("a host opened localhost: %+v, %v", mac.Network, err)
	}
	nono, err := RenderNono(p, NonoInfo{}, "darwin")
	if err != nil || !slices.Equal(nono.Network.OpenPort, []int{0}) {
		t.Errorf("nono with a host opens all of localhost: %+v, %v", nono, err)
	}

	// localhost:PORT alone
	p = build([]string{"localhost:5432"})
	if p.NetworkClosed() {
		t.Error("a port of localhost is not a closed network")
	}
	if linux, err = RenderFence(p, "linux"); err != nil || !slices.Equal(linux.Network.AllowLocalOutboundPorts, []int{5432}) {
		t.Errorf("Linux: %+v, %v", linux, err)
	}
	if mac, err = RenderFence(p, "darwin"); err != nil || !slices.Equal(mac.Network.AllowLocalOutboundPorts, []int{5432}) || mac.Network.AllowLocalBinding {
		t.Errorf("a single port under fence on macOS: %+v, %v", mac, err)
	}
	_, err = RenderNono(p, NonoInfo{}, "darwin")
	refused("localhost alone under nono", err, "localhost alone")

	// all of the host's localhost
	p = build([]string{"localhost"})
	if !p.HostLocalhost {
		t.Fatalf("policy = %+v", p)
	}
	if mac, err = RenderFence(p, "darwin"); err != nil || !mac.Network.AllowLocalOutbound || !mac.Network.AllowLocalBinding {
		t.Errorf("macOS opens all of localhost: %+v, %v", mac, err)
	}
	// Linux: the sandbox has its own, and the host's stays closed.
	if linux, err = RenderFence(p, "linux"); err != nil || linux.Network.AllowLocalOutbound || len(linux.Network.AllowLocalOutboundPorts) != 0 {
		t.Errorf("localhost under fence on Linux: %+v, %v", linux, err)
	}
	for _, goos := range []string{"darwin", "linux"} {
		own, err := Build(Input{Name: "x", Home: "/home/u", WorkDir: "/home/u/w", Backend: backendFence, GOOS: goos, Domains: []string{"localhost", "localhost:5432"}})
		if err != nil {
			t.Fatal(err)
		}
		if onLinux := goos == "linux"; own.HostLocalhost == onLinux || slices.Contains(own.Warnings, LocalhostIgnored) != onLinux || !slices.Equal(own.HostPorts, []int{5432}) {
			t.Errorf("%s: all of localhost %v, ports %v, warnings %v", goos, own.HostLocalhost, own.HostPorts, own.Warnings)
		}
	}

	// a denied host
	p = build([]string{"*.example.com"}, "internal.example.com")
	if mac, err = RenderFence(p, "darwin"); err != nil || !slices.Equal(mac.Network.DeniedDomains, []string{"internal.example.com"}) {
		t.Errorf("fence denies the host: %+v, %v", mac, err)
	}
	_, err = RenderNono(p, NonoInfo{}, "darwin")
	refused("a denied host under nono", err, "internal.example.com")

	// forms no backend takes
	for _, entry := range []string{"example.com:0", "example.com:x", ":22", "*:22", "0.0.0.0:80", "localhost:0", "localhost:x", "http://example.com", "example.com/x", "",
		// a range that holds localhost
		"127.0.0.0/8", "0.0.0.0/0", "0.0.0.0/0:22", "::/0", "10.0.0.0/8:x"} {
		in := testInput(t)
		in.Domains = []string{entry}
		if _, err := in.build(); err == nil {
			t.Errorf("network entry %q must be refused", entry)
		}
	}
	// A host with a port, an address, a range: ateam's proxy holds them,
	// fence's file and nono do not.
	p = build([]string{"example.com", "git.example.com:22", "*.example.org:8443", "10.0.0.5:5432", "192.168.1.0/24", "fd00::5"})
	only := []string{"git.example.com:22", "*.example.org:8443", "10.0.0.5:5432", "192.168.1.0/24", "fd00::5"}
	if !slices.Equal(p.ProxyOnly(), only) || len(p.Domains) != 6 {
		t.Errorf("entries for ateam's proxy: %v of %v", p.ProxyOnly(), p.Domains)
	}
	for _, goos := range []string{"darwin", "linux"} {
		cfg, err := RenderFence(p, goos)
		if err != nil || !slices.Equal(cfg.Network.AllowedDomains, []string{"example.com"}) {
			t.Errorf("fence's own list on %s: %+v, %v", goos, cfg, err)
		}
	}
	if line := strings.Join(FencePrefix("ateam", "f.json", "/w", FenceStartOf(p, "darwin")), " "); strings.Count(line, " --reach ") != 5 || !strings.Contains(line, " --reach git.example.com:22 ") {
		t.Errorf("the command's start: %s", line)
	}
	_, err = RenderNono(p, NonoInfo{}, "darwin")
	refused("a host with a port under nono", err, "git.example.com:22")
	// 127.0.0.1 and ::1 are localhost.
	p = build([]string{"127.0.0.1:5432", "[::1]:3000", "example.com"})
	if !slices.Equal(p.HostPorts, []int{3000, 5432}) || !slices.Equal(p.Domains, []string{"example.com"}) {
		t.Errorf("loopback addresses are localhost: %+v", p)
	}
	if p = build([]string{"127.0.0.1"}); !p.HostLocalhost || len(p.Domains) != 0 {
		t.Errorf("127.0.0.1 is all of localhost, not a host name: %+v", p)
	}
	for _, entry := range []string{"0.0.0.0:3000", "0.0.0.0", "::"} {
		in := testInput(t)
		in.Domains = []string{entry}
		if _, err := in.build(); err == nil {
			t.Errorf("network entry %q must be refused", entry)
		}
	}
	in := testInput(t)
	in.Deny = []string{"localhost"}
	if _, err := in.build(); err == nil {
		t.Error("a deny of localhost must be refused")
	}
}

// The socket of a launch does not exist when the launch is planned and
// does when the command starts: it is not a path the command could create.
func TestFenceGapsLeaveOutTheLaunchSocket(t *testing.T) {
	in := testInput(t)
	in.Sockets = []string{filepath.Join(in.ProjectDir, "state", "1.1", "broker.sock")}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	for _, gap := range FenceGaps(p, "linux") {
		if gap.Path == in.Sockets[0] {
			t.Errorf("the launch's socket is reported as not enforced")
		}
	}
}
