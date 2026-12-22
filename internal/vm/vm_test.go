package vm

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ateam/internal/vmproxy/proxy"
)

// A profile's entries become rules the proxy reads as the profile means
// them: a host is that host alone, on 443 and 80; *.host its subdomains;
// a port names one port; a deny wins.
func TestPolicyText(t *testing.T) {
	text, err := PolicyText(
		[]string{"example.com", "*.github.com", "git.example.org:22", " Example.COM ", "10.0.0.5:5432", "192.168.1.0/24", "127.0.0.1:8080", "10.9.0.0/16:22", "*.example.net:22"},
		[]string{"gist.github.com", "10.9.0.7", "fd00::7", "bad.example.net"},
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range proxy.ParsePolicy(text) {
		if !l.OK {
			t.Errorf("line %d, %q, is not a rule of the proxy's", l.N, l.Text)
		}
	}
	if strings.Count(text, "example.com\n") != 1 {
		t.Errorf("the same host twice:\n%s", text)
	}
	file := filepath.Join(t.TempDir(), "policy")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := proxy.ReadAllowlist(fstest.MapFS{}, nil, []string{file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		host string
		port int
		want bool
	}{
		{"example.com", 443, true},
		{"example.com", 80, true},
		{"example.com", 22, false},
		{"www.example.com", 443, false},
		{"api.github.com", 443, true},
		{"github.com", 443, false},
		{"gist.github.com", 443, false},
		{"git.example.org", 22, true},
		{"git.example.org", 443, false},
		{"www.google.com", 443, false},
		// An address, and a range of addresses, each with or without a port.
		{"10.0.0.5", 5432, true},
		{"10.0.0.5", 443, false},
		{"10.0.0.6", 5432, false},
		{"192.168.1.7", 443, true},
		{"192.168.2.7", 443, false},
		{"127.0.0.1", 8080, true},
		{"10.9.3.4", 22, true},
		{"10.9.3.4", 443, false},
		// A deny with no port refuses every port, not 443 and 80 alone.
		{"good.example.net", 22, true},
		{"bad.example.net", 22, false},
		{"10.9.0.7", 22, false},
	} {
		if got := list.Allows(c.host, c.port); got != c.want {
			t.Errorf("%s:%d allowed = %v, want %v", c.host, c.port, got, c.want)
		}
	}
}

// An entry the proxy cannot hold is refused by name, never dropped.
func TestPolicyTextRefuses(t *testing.T) {
	for _, bad := range []string{"localhost", "localhost:3000", "**", "example.com GET /x", "!example.com", "exa mple.com", "http://example.com", "example.com/path", "10.0.0.0/40", ""} {
		if _, err := PolicyText([]string{bad}, nil); err == nil || !strings.Contains(err.Error(), `"`+strings.TrimSpace(bad)+`"`) {
			t.Errorf("allow %q: %v", bad, err)
		}
		if _, err := PolicyText(nil, []string{bad}); err == nil {
			t.Errorf("deny %q was taken", bad)
		}
	}
	if _, err := PolicyText(nil, []string{"fd00::/8"}); err == nil || !strings.Contains(err.Error(), "every port") {
		t.Errorf("a denied range of IPv6 addresses: %v", err)
	}
	// localhost is no entry, and the error says what to write.
	if _, err := PolicyText([]string{"localhost:3000"}, nil); err == nil || !strings.Contains(err.Error(), "127.0.0.1:3000") || !strings.Contains(err.Error(), "never carried to a local address") {
		t.Errorf("localhost:3000: %v", err)
	}
	if text, err := PolicyText(nil, nil); err != nil || len(proxy.ParsePolicy(text)) != 0 && strings.Contains(text, "\n\n") {
		t.Errorf("no entries: %q, %v", text, err)
	}
}

// The files of a proxy are the user's alone, the proxy reads the config
// as written, and a second write keeps the password.
func TestWriteProxy(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "proxy")
	spec := ProxySpec{Name: "ateam-x", Dir: dir, Listen: "127.0.0.1:18080", Allow: []string{"example.com"}}
	files, err := WriteProxy(spec)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{files.Config, files.Policy} {
		fi, err := os.Stat(f)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", f, fi, err)
		}
	}
	cfg, err := proxy.ReadConfig(files.Config)
	if err != nil {
		t.Fatal(err)
	}
	password := cfg.Password.Reveal()
	if len(password) < 32 || files.URL != "http://ateam:"+password+"@127.0.0.1:18080" {
		t.Errorf("URL %q for a password of %d characters", files.URL, len(password))
	}
	if cfg.Log != files.Log || files.Log == "" || cfg.ProxyLog == "" || cfg.Listen != spec.Listen || len(cfg.Policies) != 1 {
		t.Errorf("config %+v, files %+v", cfg, files)
	}
	spec.Allow = append(spec.Allow, "example.org")
	again, err := WriteProxy(spec)
	if err != nil || again.URL != files.URL {
		t.Errorf("a second write changed the URL: %v", err)
	}
	if text, _ := os.ReadFile(again.Policy); !strings.Contains(string(text), "example.org\n") {
		t.Errorf("the policy file was not rewritten: %s", text)
	}

	spec.Foreground = true
	// The logs' folder is the child's to read: the config is not in it.
	if filepath.Dir(cfg.Log) == filepath.Dir(files.Config) || filepath.Dir(cfg.ProxyLog) != filepath.Dir(cfg.Log) {
		t.Errorf("the logs are beside the config: %s, %s, %s", cfg.Log, cfg.ProxyLog, files.Config)
	}
	if fg, err := WriteProxy(spec); err != nil || fg.Log != "" {
		t.Errorf("in the foreground: log %q, %v", fg.Log, err)
	}
	for _, bad := range []ProxySpec{
		{Name: "../x", Dir: dir, Listen: "127.0.0.1:1"},
		{Name: "x", Dir: dir, Listen: "0.0.0.0:8080"},
		{Name: "x", Dir: dir, Listen: "127.0.0.1:1", Allow: []string{"localhost"}},
	} {
		if _, err := WriteProxy(bad); err == nil {
			t.Errorf("%+v was written", bad)
		}
	}
}

func TestFreeLoopbackPort(t *testing.T) {
	addr, err := FreeLoopbackPort()
	if err != nil || !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("%q, %v", addr, err)
	}
}

// The child's profile names what it was asked to and refuses a path that
// would open the whole disk.
func TestChildProfile(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	policy := filepath.Join(dir, "policy")
	p, err := childProfile(proxy.ChildNeeds{Exe: "/opt/ateam/ateam", Folders: []string{dir}, Watched: []string{policy}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"(deny default)",
		`(allow process-exec (literal "/opt/ateam/ateam"))`,
		`(allow file-read* file-write* (subpath "` + real + `"))`,
		`(allow file-read-metadata (literal "` + filepath.Join(real, "policy") + `"))`,
	} {
		if !strings.Contains(p, want) {
			t.Errorf("the profile lacks %s:\n%s", want, p)
		}
	}
	if strings.Contains(p, "network") {
		t.Errorf("the child's profile names the network: it must have none\n%s", p)
	}
	for _, bad := range []proxy.ChildNeeds{
		{Exe: "ateam"},
		{Exe: "/opt/ateam/ateam", Folders: []string{"/"}},
		{Exe: "/opt/ateam/ateam", Watched: []string{"relative"}},
	} {
		if _, err := childProfile(bad); err == nil {
			t.Errorf("%+v was taken", bad)
		}
	}
	if got := SeatbeltString(`a"b\c`); got != `"a\"b\\c"` {
		t.Errorf("SeatbeltString = %s", got)
	}
}

// A port of this machine left to ateam follows the VM's name and the
// port of the VM: the same at each call, another for another VM, never
// one the list already holds.
func TestAutoPorts(t *testing.T) {
	fixed := []Port{{Host: 8080, Guest: 80}}
	if got := AutoPorts("proj-0a1b2c-app", fixed); !slices.Equal(got, fixed) {
		t.Errorf("a list with no port to give: %v", got)
	}
	ports := []Port{{Guest: 3000}, {Host: 8080, Guest: 80}, {Guest: 5173}}
	got := AutoPorts("proj-0a1b2c-app", ports)
	if ports[0].Host != 0 {
		t.Error("the list given was changed")
	}
	if !slices.Equal(got, AutoPorts("proj-0a1b2c-app", ports)) {
		t.Error("two calls give two answers")
	}
	if got[1] != ports[1] || got[0].Guest != 3000 || got[2].Guest != 5173 || got[0].Host == got[2].Host {
		t.Errorf("got %v", got)
	}
	for _, p := range []Port{got[0], got[2]} {
		if p.Host < autoPortFirst || p.Host >= autoPortFirst+autoPortCount {
			t.Errorf("%v is outside the range", p)
		}
	}
	if other := AutoPorts("proj-ffffff-app", ports); other[0].Host == got[0].Host {
		t.Errorf("two VMs get the same port: %v", other)
	}
	// The number a port would get is in the list already: the next one.
	clash := AutoPorts("proj-0a1b2c-app", []Port{{Guest: 3000}, {Host: got[0].Host, Guest: 81}})
	if clash[0].Host != got[0].Host+1 {
		t.Errorf("a number the list holds: %v, the port alone gets %d", clash, got[0].Host)
	}
}

func TestSamePorts(t *testing.T) {
	a := []Port{{Host: 3000, Guest: 3000}, {Host: 8080, Guest: 80}}
	if !SamePorts(a, []Port{{Host: 8080, Guest: 80}, {Host: 3000, Guest: 3000}}) {
		t.Error("the same ports in another order are other ports")
	}
	if SamePorts(a, []Port{{Host: 3000, Guest: 3000}, {Host: 8081, Guest: 80}}) || SamePorts(a, a[:1]) {
		t.Error("other ports are the same ports")
	}
	if !SamePorts(nil, []Port{}) {
		t.Error("no port and an empty list differ")
	}
}

// The proxy this process is behind is read from its environment, upper
// case first, and a proxy that cannot be an upstream is left out and named.
func TestEnvUpstream(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if up, skipped := EnvUpstream(env(nil)); up != nil || len(skipped) != 0 {
		t.Errorf("no variable: %+v %v", up, skipped)
	}
	up, skipped := EnvUpstream(env(map[string]string{
		"HTTPS_PROXY": "http://127.0.0.1:61078", "http_proxy": "http://u:p@proxy.corp:3128", "no_proxy": "localhost,.corp",
	}))
	if up == nil || up.HTTPS != "http://127.0.0.1:61078" || up.HTTP != "http://u:p@proxy.corp:3128" || up.NoProxy != "localhost,.corp" || len(skipped) != 0 {
		t.Errorf("both: %+v %v", up, skipped)
	}
	up, skipped = EnvUpstream(env(map[string]string{"HTTPS_PROXY": "socks5://127.0.0.1:1080", "https_proxy": "http://127.0.0.1:8080"}))
	if up == nil || up.HTTPS != "http://127.0.0.1:8080" || len(skipped) != 1 || skipped[0] != "HTTPS_PROXY" {
		t.Errorf("a kind that cannot be an upstream: %+v %v", up, skipped)
	}
	if up, skipped := EnvUpstream(env(map[string]string{"HTTPS_PROXY": "socks5://127.0.0.1:1080"})); up != nil || len(skipped) != 1 {
		t.Errorf("only such a proxy: %+v %v", up, skipped)
	}
}
