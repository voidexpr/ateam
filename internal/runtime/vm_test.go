package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The built-in images: docker on base, sizes and idle stop inherited,
// the embedded scripts read.
func TestVMChainBuiltin(t *testing.T) {
	cfg, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	chain, err := cfg.VMChain("docker")
	if err != nil {
		t.Fatal(err)
	}
	if len(chain) != 2 || chain[0].Name != "base" || chain[1].Name != "docker" {
		t.Fatalf("chain: %+v", chain)
	}
	base, docker := chain[0], chain[1]
	if base.Template != "ubuntu-lts" || base.CPUs != 2 || base.Memory != 4 || base.Disk != 20 || base.IdleStop != "30m" {
		t.Errorf("base: %+v", base.VMConfig)
	}
	if docker.Template != "" || docker.CPUs != 2 || docker.Memory != 4 || docker.IdleStop != "30m" {
		t.Errorf("docker does not inherit: %+v", docker.VMConfig)
	}
	if len(base.Scripts) != 1 || !strings.Contains(string(base.Scripts[0].Content), "apt-get") ||
		len(docker.Scripts) != 1 || !strings.Contains(string(docker.Scripts[0].Content), "download.docker.com") {
		t.Errorf("scripts: %d, %d", len(base.Scripts), len(docker.Scripts))
	}
	if _, err := cfg.VMChain("nope"); err == nil || !strings.Contains(err.Error(), "base, docker") {
		t.Errorf("an unknown vm: %v", err)
	}
}

// A layer changes one attribute of a built-in block and adds a block of
// its own, whose script is beside the file that names it.
func TestVMLayers(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "vm"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vm", "tools.sh"), []byte("echo tools\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeLayer(t, dir, `
vm "base" {
  memory = 8
}
vm "tools" {
  from          = "base"
  cpus          = 6
  idle_stop     = "never"
  build_domains = ["example.com"]
  provision     = ["vm/tools.sh"]
}
`)
	cfg, err := Load([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	chain, err := cfg.VMChain("tools")
	if err != nil {
		t.Fatal(err)
	}
	base, tools := chain[0], chain[1]
	if base.Memory != 8 || base.Template != "ubuntu-lts" || len(base.Scripts) != 1 {
		t.Errorf("base after a layer: %+v", base.VMConfig)
	}
	if tools.CPUs != 6 || tools.Memory != 8 || tools.IdleStop != "never" || string(tools.Scripts[0].Content) != "echo tools\n" {
		t.Errorf("tools: %+v", tools)
	}
	if src, ok := cfg.Source("vm.base.memory"); !ok || src.Value != "8" {
		t.Errorf("source of vm.base.memory: %+v", src)
	}
	// A script that is not there is said when the image is asked for.
	if err := os.Remove(filepath.Join(dir, "vm", "tools.sh")); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.VMChain("tools"); err == nil || !strings.Contains(err.Error(), "tools.sh") {
		t.Errorf("a missing script: %v", err)
	}
}

func TestVMRefused(t *testing.T) {
	for name, tc := range map[string]struct{ hcl, want string }{
		"neither":      {`vm "x" {}`, "one of template"},
		"both":         {"vm \"x\" {\n template = \"ubuntu\"\n from = \"base\"\n}", "one of template"},
		"no parent":    {`vm "x" { from = "nope" }`, "no vm of that name"},
		"a cycle":      {"vm \"x\" { from = \"y\" }\nvm \"y\" { from = \"x\" }", "comes back"},
		"a name":       {`vm "My_VM" { template = "ubuntu" }`, "want a name"},
		"a long name":  {`vm "a-very-long-name-of-a-vm" { template = "ubuntu" }`, "want a name"},
		"an idle stop": {"vm \"x\" {\n template = \"ubuntu\"\n idle_stop = \"soon\"\n}", "idle_stop"},
		"a template":   {`vm "x" { template = "ubuntu --plain" }`, "Lima template"},
		"a script out": {"vm \"x\" {\n template = \"ubuntu\"\n provision = [\"../x.sh\"]\n}", "provision"},
		"a script abs": {"vm \"x\" {\n template = \"ubuntu\"\n provision = [\"/etc/x.sh\"]\n}", "provision"},
		"a size":       {"vm \"x\" {\n template = \"ubuntu\"\n cpus = -1\n}", "positive"},
	} {
		_, err := Load([]string{writeLayer(t, t.TempDir(), tc.hcl)})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestParseIdleStop(t *testing.T) {
	if d, ever, err := ParseIdleStop("30m"); err != nil || !ever || d.Minutes() != 30 {
		t.Errorf("30m: %v %v %v", d, ever, err)
	}
	if d, ever, err := ParseIdleStop("0"); err != nil || !ever || d != 0 {
		t.Errorf("0: %v %v %v", d, ever, err)
	}
	if _, ever, err := ParseIdleStop("never"); err != nil || ever {
		t.Errorf("never: %v %v", ever, err)
	}
	for _, bad := range []string{"", "soon", "-5m"} {
		if _, _, err := ParseIdleStop(bad); err == nil {
			t.Errorf("%q: not refused", bad)
		}
	}
}
