package vm

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func testChain() []ImageLayer {
	return []ImageLayer{
		{Name: "base", Template: "ubuntu-lts", CPUs: 2, Memory: 4, Disk: 20,
			BuildDomains: []string{"archive.ubuntu.com"}, Scripts: []Script{{Name: "vm/base.sh", Content: []byte("echo base\n")}}},
		{Name: "docker", CPUs: 4, Memory: 8, Disk: 20,
			BuildDomains: []string{"download.docker.com"}, Scripts: []Script{{Name: "vm/docker.sh", Content: []byte("echo docker\n")}}},
	}
}

// An image's name follows its recipe: a change in a layer renames it and
// the layers built on it, and no other.
func TestImageNames(t *testing.T) {
	a := ImageNames(testChain())
	if len(a) != 2 || !strings.HasPrefix(a[0], "img-base-") || !strings.HasPrefix(a[1], "img-docker-") || len(a[1]) != len("img-docker-")+8 {
		t.Fatalf("names: %v", a)
	}
	for _, n := range a {
		if err := CheckName(n); err != nil || !IsImage(n) {
			t.Errorf("%s: %v", n, err)
		}
	}
	for what, change := range map[string]func([]ImageLayer){
		"docker's script":  func(c []ImageLayer) { c[1].Scripts[0].Content = []byte("echo docker 2\n") },
		"docker's hosts":   func(c []ImageLayer) { c[1].BuildDomains = append(c[1].BuildDomains, "example.com") },
		"docker's scripts": func(c []ImageLayer) { c[1].Scripts = nil },
	} {
		c := testChain()
		change(c)
		if b := ImageNames(c); b[0] != a[0] || b[1] == a[1] {
			t.Errorf("%s changed: %v, was %v", what, b, a)
		}
	}
	c := testChain()
	c[0].Template = "debian"
	if b := ImageNames(c); b[0] == a[0] || b[1] == a[1] {
		t.Errorf("the template changed: %v, was %v", b, a)
	}
	// A size is not part of the recipe.
	c = testChain()
	c[1].Memory = 16
	if b := ImageNames(c); b[1] != a[1] {
		t.Errorf("a size renamed the image: %v, was %v", b, a)
	}
}

// A build: the template created, each layer started confined with the
// hosts of the chain so far, its scripts run as root with the proxy, and
// stopped; a second build finds it all there.
func TestBuildImage(t *testing.T) {
	fake := newFakeDriver(t, map[string]string{})
	fake.guest = goodGuest
	m, _ := confined(t, fake)
	chain := testChain()
	names := ImageNames(chain)
	var said []string
	image, err := m.BuildImage(t.Context(), chain, func(s string) { said = append(said, s) })
	if err != nil {
		t.Fatal(err)
	}
	if image != names[1] || fake.vms[names[0]] != "Stopped" || fake.vms[names[1]] != "Stopped" {
		t.Errorf("image %s, VMs %v", image, fake.vms)
	}
	// The template's layer, then the second as a copy of it with its own
	// sizes.
	create := fake.called("create")
	if len(create) != 2 || create[0] != "create "+names[0]+" from= template=ubuntu-lts cpus=2 memory=4 disk=20" ||
		create[1] != "create "+names[1]+" from="+names[0]+" template= cpus=4 memory=8 disk=20" {
		t.Errorf("create: %v", create)
	}
	// The scripts, as root, with the proxy the VM was told, in order.
	var scripts []string
	for _, c := range fake.called("exec") {
		if strings.HasSuffix(c, " sudo sh -c set -a; . /etc/environment; set +a; exec sh -s >&2") {
			scripts = append(scripts, strings.Fields(c)[1])
		}
	}
	if len(scripts) != 2 || scripts[0] != names[0] || scripts[1] != names[1] {
		t.Errorf("script runs: %v\n%s", scripts, strings.Join(fake.called("exec"), "\n"))
	}
	if all := strings.Join(fake.stdins, "|"); !strings.Contains(all, "echo base\n") || !strings.Contains(all, "echo docker\n") {
		t.Errorf("scripts given: %q", fake.stdins)
	}
	// The hosts add up along the chain.
	for i, want := range []string{"archive.ubuntu.com\n", "archive.ubuntu.com\ndownload.docker.com\n"} {
		policy, _ := os.ReadFile(m.dir(names[i]) + "/policy")
		if !strings.HasSuffix(string(policy), want) {
			t.Errorf("policy of %s: %q", names[i], policy)
		}
	}
	if len(said) == 0 {
		t.Error("nothing was said of a build that takes minutes")
	}

	fake.calls = nil
	if again, err := m.BuildImage(t.Context(), chain, nil); err != nil || again != image {
		t.Fatalf("a second build: %s, %v", again, err)
	}
	if n := len(fake.called("create")) + len(fake.called("start")); n != 0 {
		t.Errorf("a built image was touched: %v", fake.calls)
	}

	// Another script for docker: a new image, on the same base.
	chain[1].Scripts[0].Content = []byte("echo docker 2\n")
	fake.calls = nil
	other, err := m.BuildImage(t.Context(), chain, nil)
	if err != nil || other == image {
		t.Fatalf("a changed recipe: %s, %v", other, err)
	}
	if create := fake.called("create"); len(create) != 1 || !strings.Contains(create[0], " from="+names[0]+" ") || fake.vms[image] != "Stopped" {
		t.Errorf("the base was built again, or the old image is gone: %v", fake.calls)
	}
}

// A script that fails: no image, and the next build starts that layer
// over.
func TestBuildImageFails(t *testing.T) {
	fake := newFakeDriver(t, map[string]string{})
	fail := true
	fake.guest = func(args []string) ([]byte, error) {
		if fail && strings.Contains(strings.Join(args, " "), "exec sh -s") {
			return nil, errors.New("exit status 100")
		}
		return goodGuest(args)
	}
	m, _ := confined(t, fake)
	chain := testChain()
	names := ImageNames(chain)
	if _, err := m.BuildImage(t.Context(), chain, nil); err == nil || !strings.Contains(err.Error(), "vm/base.sh") || !strings.Contains(err.Error(), "build_domains") {
		t.Fatalf("a failing script: %v", err)
	}
	if fake.vms[names[0]] != "Stopped" {
		t.Errorf("the failed layer is %q", fake.vms[names[0]])
	}
	if _, err := os.Stat(m.builtFile(names[0])); err == nil {
		t.Error("a failed build is marked built")
	}
	fail = false
	fake.calls = nil
	if _, err := m.BuildImage(t.Context(), chain, nil); err != nil {
		t.Fatal(err)
	}
	if len(fake.called("delete")) != 1 || len(fake.called("create")) != 2 {
		t.Errorf("the unfinished layer was not made again: %v", fake.calls)
	}
	if _, err := m.BuildImage(t.Context(), chain[1:], nil); err == nil {
		t.Error("a chain with no template was built")
	}
}
