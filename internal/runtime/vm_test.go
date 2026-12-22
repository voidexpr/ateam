package runtime

import (
	"slices"
	"strings"
	"testing"
)

// loadText loads the built-in config with text as a layer on top. The
// layer's file is named "user" in what is said of it.
func loadText(t *testing.T, text string) (*Config, error) {
	t.Helper()
	dir := t.TempDir()
	writeLayer(t, dir, text)
	return Load([]string{dir})
}

// The built-in definitions: Docker in a VM, by a Lima template, and the
// two profiles that give Docker.
func TestVMBuiltin(t *testing.T) {
	cfg, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	docker, ok := cfg.VMs["docker"]
	if !ok || len(cfg.VMs) != 1 {
		t.Fatalf("the built-in vm blocks: %v", cfg.vmNames())
	}
	if !docker.ExportDockerSocket || docker.CloneImage != "" || len(docker.BuildDomains) == 0 || len(docker.Mounts) != 0 ||
		!slices.Contains(docker.Domains, "registry-1.docker.io") {
		t.Errorf("vm docker: %+v", docker)
	}
	for _, want := range []string{"template:_images/ubuntu-lts", "provision:", "docker-ce", "dnsmasq-base", "/var/run/docker.sock"} {
		if !strings.Contains(docker.CreateTemplate, want) {
			t.Errorf("the template of vm docker lacks %q", want)
		}
	}
	if strings.Contains(docker.CreateTemplate, "sshfs") || strings.Contains(docker.CreateTemplate, "_default/mounts") {
		t.Error("the template of vm docker installs sshfs or mounts the home")
	}
	prof := cfg.Profiles["capability/docker-no-mounts"]
	vms, err := cfg.LaunchVMs(&prof)
	if err != nil {
		t.Fatal(err)
	}
	if len(vms) != 1 || vms[0].Name != "docker" || vms[0].Driver != "lima" || len(vms[0].Mounts) != 0 || !vms[0].ExportDockerSocket {
		t.Errorf("the VM of capability/docker-no-mounts: %+v", vms)
	}
	if d, ever, err := ParseIdleStop(vms[0].IdleStop); err != nil || ever || d != 0 {
		t.Errorf("a VM is stopped for being unused by default: %v, %v, %v", d, ever, err)
	}
	project := cfg.Profiles["capability/docker-project"]
	if vms, err := cfg.LaunchVMs(&project); err != nil || len(vms) != 1 || !slices.Equal(vms[0].Mounts, []string{"./:w"}) || !slices.Equal(project.Domains, prof.Domains) {
		t.Errorf("the VM of capability/docker-project: %+v, %v", vms, err)
	}
	if _, ok := cfg.Profiles["capability/docker-host-danger"]; !ok {
		t.Error("no profile capability/docker-host-danger")
	}
	for _, gone := range []string{"tools/docker", "tools/docker-vm", "capability/docker"} {
		if _, ok := cfg.Profiles[gone]; ok {
			t.Errorf("the profile %s is still there", gone)
		}
	}
}

// A layer changes one attribute of a built-in block and adds a block of
// its own; a profile's vm blocks add up across use, on top of the
// definition's.
func TestVMLayersAndProfiles(t *testing.T) {
	cfg, err := loadText(t, `
vm "docker" {
  idle_stop = "10m"
}
vm "tools" {
  clone_image = "my-tools"
  mounts      = ["~/tools"]
  domains     = ["example.com"]
}
profile "a" {
  vm "tools" {
    mounts  = ["./:w"]
    domains = ["a.example.com"]
  }
}
profile "b" {
  use = ["a"]
  vm "tools" {
    domains      = ["b.example.com", "a.example.com"]
    deny_domains = ["bad.example.com"]
  }
}
`)
	if err != nil {
		t.Fatal(err)
	}
	if d := cfg.VMs["docker"]; d.IdleStop != "10m" || d.CreateTemplate == "" || !d.ExportDockerSocket {
		t.Errorf("docker, one attribute changed: idle_stop %q, export %v", d.IdleStop, d.ExportDockerSocket)
	}
	if src, ok := cfg.Source("vm.docker.idle_stop"); !ok || src.Value != "10m" || !strings.HasSuffix(src.File, "ateam.hcl") || src.Line != 3 {
		t.Errorf("source of vm.docker.idle_stop: %+v", src)
	}
	prof := cfg.Profiles["b"]
	vms, err := cfg.LaunchVMs(&prof)
	if err != nil {
		t.Fatal(err)
	}
	if len(vms) != 1 {
		t.Fatalf("VMs of b: %+v", vms)
	}
	v := vms[0]
	if v.Name != "tools" || v.CloneImage != "my-tools" ||
		!slices.Equal(v.Mounts, []string{"~/tools", "./:w"}) ||
		!slices.Equal(v.Domains, []string{"example.com", "a.example.com", "b.example.com"}) ||
		!slices.Equal(v.DenyDomains, []string{"bad.example.com"}) {
		t.Errorf("the VM of b: %+v", v)
	}
	if !prof.HasPolicy() {
		t.Error("a profile with a VM is not held to a sandbox backend")
	}
	// The definition itself is not changed by a profile.
	if def := cfg.VMs["tools"]; !slices.Equal(def.Mounts, []string{"~/tools"}) {
		t.Errorf("the definition's mounts: %v", def.Mounts)
	}
}

func TestVMErrors(t *testing.T) {
	const lima = "create_template = \"base: [template:_images/ubuntu-lts]\"\n"
	for name, c := range map[string]struct{ text, want string }{
		"neither":         {`vm "x" {}`, "one of create_template"},
		"both":            {"vm \"x\" {\n" + lima + "clone_image = \"y\"\n}", "one of create_template"},
		"a name":          {"vm \"My_VM\" {\n" + lima + "}", "want a name"},
		"a long name":     {"vm \"a-very-long-name-of-a-vm\" {\n" + lima + "}", "want a name"},
		"an idle stop":    {"vm \"x\" {\n" + lima + "idle_stop = \"soon\"\n}", "idle_stop"},
		"a driver":        {"vm \"x\" {\n" + lima + "driver = \"qemu\"\n}", `is "lima"`},
		"an image's name": {`vm "x" { clone_image = "My VM" }`, "name of a VM"},
		"build hosts":     {"vm \"x\" {\nclone_image = \"y\"\nbuild_domains = [\"a.com\"]\n}", "build_domains"},
		"template before": {`vm "x" { template = "ubuntu-lts" }`, "ateam.hcl:1) is no longer read: write the VM's own template in create_template"},
		"from before":     {"vm \"x\" {\n" + lima + "from = \"base\"\n}", "ateam.hcl:3) is no longer read"},
		"provision":       {"vm \"x\" {\n" + lima + "provision = [\"a.sh\"]\n}", "`provision:` list of create_template"},
		"a size":          {"vm \"x\" {\n" + lima + "cpus = 4\n}", "`cpus:` in create_template"},
		"profile vm =":    {`profile "p" { vm = "docker" }`, "ateam.hcl:1) is no longer read: write a block, `vm \"docker\" {}`"},
		"profile mounts":  {"profile \"p\" {\n mounts = [\"./\"]\n}", "ateam.hcl:2) is no longer read"},
		"used profile":    {"profile \"p\" { vm = \"docker\" }\nprofile \"q\" { use = [\"p\"] }", "no longer read"},
		"unknown vm":      {"profile \"p\" {\n vm \"nope\" {}\n}", `no vm block of that name (known: docker)`},
		"two sockets": {"vm \"other\" {\n" + lima + "export_docker_socket = true\n}\n" +
			"profile \"p\" {\n vm \"docker\" {}\n vm \"other\" {}\n}", "both export a Docker socket"},
	} {
		if _, err := loadText(t, c.text); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v\nwant: %s", name, err, c.want)
		}
	}
}

func TestParseIdleStop(t *testing.T) {
	for in, want := range map[string]struct {
		d    string
		ever bool
	}{"": {"0s", false}, "never": {"0s", false}, "0": {"0s", true}, "30m": {"30m0s", true}} {
		d, ever, err := ParseIdleStop(in)
		if err != nil || d.String() != want.d || ever != want.ever {
			t.Errorf("ParseIdleStop(%q) = %v, %v, %v", in, d, ever, err)
		}
	}
	for _, bad := range []string{"soon", "-5m"} {
		if _, _, err := ParseIdleStop(bad); err == nil {
			t.Errorf("ParseIdleStop(%q) was taken", bad)
		}
	}
}

// A built-in profile that was renamed: its old name is an error that gives
// the new one, also where a file redeclares it to close the clipboard.
func TestRenamedProfiles(t *testing.T) {
	for text, want := range map[string]string{
		`profile "desktop/clipboard" { mac_services = [] }`: `it is "capability/clipboard" now: rename it`,
		`profile "p" { use = ["tools/docker"] }`:            `it is "capability/docker-host-danger" now`,
		`profile "p" { use = ["desktop/clipboard"] }`:       `it is "capability/clipboard" now`,
	} {
		if _, err := loadText(t, text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", text, err)
		}
	}
	cfg, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ComposeProfiles([]string{"tools/docker-vm"}, ProfileConfig{}); err == nil || !strings.Contains(err.Error(), `it is "capability/docker-project" now`) {
		t.Errorf("an old name on the command line: %v", err)
	}
	// One name for two: the error gives both.
	both := func(err error) bool {
		return err != nil && strings.Contains(err.Error(), `"capability/docker-project"`) && strings.Contains(err.Error(), `"capability/docker-no-mounts"`)
	}
	if _, err := cfg.ComposeProfiles([]string{"capability/docker"}, ProfileConfig{}); !both(err) {
		t.Errorf("the split name on the command line: %v", err)
	}
	// A profile that uses it loads, so that the other profiles still
	// launch; it is refused when used, and so is one that uses it.
	cfg, err = loadText(t, `profile "p" { use = ["capability/docker"] }
profile "q" { use = ["p"] }
profile "fine" { use = ["sandbox"] }`)
	if err != nil {
		t.Fatalf("a profile that uses the split name must load: %v", err)
	}
	for _, name := range []string{"p", "q"} {
		if _, err := cfg.ComposeProfiles([]string{name}, ProfileConfig{}); !both(err) {
			t.Errorf("profile %s used: %v", name, err)
		}
		if _, _, _, err := cfg.ResolveProfile(name); !both(err) {
			t.Errorf("profile %s resolved: %v", name, err)
		}
	}
	if _, err := cfg.ComposeProfiles([]string{"fine"}, ProfileConfig{}); err != nil {
		t.Errorf("another profile of the same configuration: %v", err)
	}
	if got := cfg.UnusableProfiles(); len(got) != 2 || got["p"] == "" || got["q"] == "" {
		t.Errorf("UnusableProfiles = %v", got)
	}
	// Nor does a VM take its hosts.
	cfg, err = loadText(t, `profile "p" { use = ["capability/docker"] }
profile "hosts-of-p" {
  vm "docker" { domain_profiles = ["p"] }
}`)
	if err != nil {
		t.Fatalf("a vm block that names it must load: %v", err)
	}
	prof := cfg.Profiles["hosts-of-p"]
	if _, err := cfg.LaunchVMs(&prof); !both(err) {
		t.Errorf("domain_profiles names it: %v", err)
	}
}

// domain_profiles takes the hosts of profiles and nothing else of them.
// The built-in vm "docker" names "current"; another block names nothing.
func TestVMDomainProfiles(t *testing.T) {
	const text = `
vm "plain" {
  clone_image = "x"
}
profile "hosts" {
  domains      = ["h.example.com", "localhost:5432", "127.0.0.1:99", "::1", "*"]
  deny_domains = ["bad.example.com"]
  write_filter = "~/secret"
}
profile "docker-all" {
  use     = ["hosts"]
  domains = ["mine.example.com"]
  vm "docker" {
    domain_profiles = ["dev/node"]
  }
}
profile "plain" {
  use = ["hosts"]
  vm "plain" {}
}
profile "chosen" {
  domains = ["mine.example.com"]
  vm "plain" { domain_profiles = ["hosts"] }
}
`
	hosts := func(cfg *Config, name string) VMConfig {
		t.Helper()
		prof := cfg.Profiles[name]
		vms, err := cfg.LaunchVMs(&prof)
		if err != nil {
			t.Fatal(err)
		}
		return vms[0]
	}
	cfg, err := loadText(t, text)
	if err != nil {
		t.Fatal(err)
	}
	v := hosts(cfg, "docker-all")
	for host, from := range map[string]string{"h.example.com": CurrentProfile, "mine.example.com": CurrentProfile, "registry.npmjs.org": "dev/node", "auth.docker.io": `vm "docker"`} {
		if v.HostFrom[host] != from {
			t.Errorf("%s comes from %q, want %q", host, v.HostFrom[host], from)
		}
	}
	for _, local := range []string{"localhost:5432", "127.0.0.1:99", "::1", "*"} {
		if slices.Contains(v.Domains, local) {
			t.Errorf("the VM got %s", local)
		}
	}
	if !slices.Contains(v.DenyDomains, "bad.example.com") || len(v.Mounts) != 0 {
		t.Errorf("deny %v, mounts %v", v.DenyDomains, v.Mounts)
	}
	if v = hosts(cfg, "plain"); len(v.Domains) != 0 {
		t.Errorf("a block that names no profile reaches %v", v.Domains)
	}
	if v = hosts(cfg, "chosen"); !slices.Equal(v.Domains, []string{"h.example.com"}) {
		t.Errorf("only the profile named: %v", v.Domains)
	}

	// An empty list, in a layer, turns the built-in inheritance off.
	off := strings.Replace(text, "vm \"plain\" {\n  clone", "vm \"docker\" {\n  domain_profiles = []\n}\nvm \"plain\" {\n  clone", 1)
	if cfg, err = loadText(t, off); err != nil {
		t.Fatal(err)
	}
	if v = hosts(cfg, "docker-all"); slices.Contains(v.Domains, "h.example.com") || !slices.Contains(v.Domains, "registry.npmjs.org") {
		t.Errorf("with domain_profiles = []: %v", v.Domains)
	}
	if _, err = loadText(t, "profile \"x\" {\n  vm \"docker\" { domain_profiles = [\"no-such\"] }\n}\n"); err == nil || !strings.Contains(err.Error(), `unknown profile "no-such"`) {
		t.Errorf("an unknown name: %v", err)
	}
}

// ports: on a vm block and on a profile's block, added up; each a port
// or two, none of this machine under 1024, none twice.
func TestVMPorts(t *testing.T) {
	const text = `
vm "app" {
  clone_image = "x"
  ports       = ["39496"]
}
profile "one" {
  vm "app" { ports = ["8080:3000"] }
}
profile "two" {
  use = ["one"]
  vm "app" { ports = ["39496", "5433:5432"] }
}
`
	cfg, err := loadText(t, text)
	if err != nil {
		t.Fatal(err)
	}
	ports := func(name string) ([]string, error) {
		prof, err := cfg.ComposeProfiles([]string{name}, ProfileConfig{})
		if err != nil {
			return nil, err
		}
		vms, err := cfg.LaunchVMs(&prof)
		if err != nil {
			return nil, err
		}
		return vms[0].Ports, nil
	}
	if got, err := ports("two"); err != nil || !slices.Equal(got, []string{"39496", "8080:3000", "5433:5432"}) {
		t.Errorf("the ports of the definition and of the profiles: %v, %v", got, err)
	}
	for more, want := range map[string]string{
		`profile "twice" {
  use = ["one"]
  vm "app" { ports = ["8080:3001"] }
}`: "the port 8080 of this machine is given twice",
		`profile "same-guest" {
  vm "app" { ports = ["39497:39496"] }
}`: "the port 39496 of the VM is given twice",
	} {
		if _, err := loadText(t, text+more); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", more, err)
		}
	}
	for entry, want := range map[string]string{
		"80":        "under 1024",
		"443:8443":  "under 1024",
		"0":         "from 1 to 65535",
		"70000":     "from 1 to 65535",
		"8080:":     "from 1 to 65535",
		"8080:0":    "from 1 to 65535",
		"a:b":       "from 1 to 65535",
		"08080":     "from 1 to 65535",
		"1:2:3":     "from 1 to 65535",
		"8080/udp":  "from 1 to 65535",
		"127.0.0.1": "from 1 to 65535",
	} {
		if _, _, err := ParseVMPort(entry); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ParseVMPort(%q): %v", entry, err)
		}
		if _, err := loadText(t, `vm "app" {
  clone_image = "x"
  ports       = ["`+entry+`"]
}`); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a vm block with ports = [%q]: %v", entry, err)
		}
	}
	// A port of the VM may be under 1024: it is the VM's.
	if host, guest, err := ParseVMPort("8080:80"); err != nil || host != 8080 || guest != 80 {
		t.Errorf("8080:80: %d, %d, %v", host, guest, err)
	}
	if host, guest, err := ParseVMPort("39496"); err != nil || host != 39496 || guest != 39496 {
		t.Errorf("39496: %d, %d, %v", host, guest, err)
	}
	// A port of this machine left to ateam: no number yet, and two of
	// them in one list are not the same port twice.
	if host, guest, err := ParseVMPort("0:3000"); err != nil || host != 0 || guest != 3000 {
		t.Errorf("0:3000: %d, %d, %v", host, guest, err)
	}
	if err := CheckVMPorts([]string{"0:3000", "0:5173", "8080"}); err != nil {
		t.Errorf("two ports left to ateam: %v", err)
	}
	if err := CheckVMPorts([]string{"0:3000", "8080:3000"}); err == nil || !strings.Contains(err.Error(), "of the VM is given twice") {
		t.Errorf("a port of the VM twice, once left to ateam: %v", err)
	}
}
