package vm

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func testImage() Image {
	return Image{Block: "docker", Template: "base: [template:_images/ubuntu-lts]\n", BuildDomains: []string{"archive.ubuntu.com", "download.docker.com"}}
}

// An image's name follows what it is made of: its template, its build
// hosts and its driver.
func TestImageName(t *testing.T) {
	m := open(t, newFakeDriver(t, map[string]string{}))
	a := m.ImageName(testImage())
	if !strings.HasPrefix(a, "img-docker-") || len(a) != len("img-docker-")+8 || !IsImage(a) || CheckName(a) != nil {
		t.Fatalf("name: %s", a)
	}
	for what, change := range map[string]func(*Image){
		"the template": func(i *Image) { i.Template += "cpus: 4\n" },
		"the hosts":    func(i *Image) { i.BuildDomains = append(i.BuildDomains, "example.com") },
	} {
		i := testImage()
		change(&i)
		if b := m.ImageName(i); b == a || !strings.HasPrefix(b, "img-docker-") {
			t.Errorf("%s changed: %s, was %s", what, b, a)
		}
	}
}

// A build: created from the template, started once with the build hosts,
// stopped; a second use builds nothing; a changed template builds
// another image, beside the one of before.
func TestBuildImage(t *testing.T) {
	fake := newFakeDriver(t, map[string]string{"project-docker": "Stopped", "img-other-00000000": "Stopped"})
	// The template installed Docker: its socket is not waited for, the
	// image is stopped at once.
	fake.guest = func(args []string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), "systemctl restart docker") {
			return []byte("has-docker\n"), nil
		}
		return goodGuest(args)
	}
	m, _ := confined(t, fake)
	m.waitDocker = func(context.Context, string) error { return errors.New("the Docker of a build was waited for") }
	image := testImage()
	var said []string
	name, err := m.BuildImage(t.Context(), image, false, func(s string) { said = append(said, s) })
	if err != nil {
		t.Fatal(err)
	}
	if name != m.ImageName(image) || fake.vms[name] != "Stopped" {
		t.Errorf("image %s, VMs %v", name, fake.vms)
	}
	if create := fake.called("create"); len(create) != 1 || create[0] != "create "+name+" "+image.Template {
		t.Errorf("create: %q", create)
	}
	if len(fake.holds) != 1 || !fake.holds[0].Build {
		t.Errorf("the start of a build is not said to be one: %+v", fake.holds)
	}
	if policy, _ := os.ReadFile(m.Dir(name) + "/policy"); !strings.HasSuffix(string(policy), "archive.ubuntu.com\ndownload.docker.com\n") {
		t.Errorf("policy of the build: %q", policy)
	}
	if len(said) == 0 {
		t.Error("nothing was said of a build that takes minutes")
	}

	fake.calls = nil
	if again, err := m.BuildImage(t.Context(), image, false, nil); err != nil || again != name {
		t.Fatalf("a second build: %s, %v", again, err)
	}
	if len(fake.calls) != 0 {
		t.Errorf("a built image was touched: %v", fake.calls)
	}

	// Asked for again: removed and built.
	if again, err := m.BuildImage(t.Context(), image, true, nil); err != nil || again != name {
		t.Fatalf("a rebuild: %s, %v", again, err)
	}
	if len(fake.called("delete")) != 1 || len(fake.called("create")) != 1 {
		t.Errorf("a rebuild: %v", fake.calls)
	}

	// Another template: a new image. The one of before stays: another
	// folder may define the block that way.
	image.Template += "cpus: 4\n"
	fake.calls = nil
	other, err := m.BuildImage(t.Context(), image, false, nil)
	if err != nil || other == name {
		t.Fatalf("a changed template: %s, %v", other, err)
	}
	if len(fake.vms) != 4 || len(fake.called("delete")) != 0 {
		t.Errorf("VMs after: %v", fake.vms)
	}
	if n := m.leases(other); n != 0 {
		t.Errorf("a finished build still holds its image: %d", n)
	}
}

// The images nothing uses: not a block's now, not the one a VM was
// cloned from, not running, not being built. Never a VM.
func TestUnusedImages(t *testing.T) {
	fake := newFakeDriver(t, map[string]string{
		"project-docker": "Stopped", "img-docker-aaaaaaaa": "Stopped", "img-docker-bbbbbbbb": "Stopped",
		"img-docker-cccccccc": "Stopped", "img-docker-dddddddd": "Running", "img-base-eeeeeeee": "Stopped",
	})
	m := open(t, fake)
	if err := os.MkdirAll(m.Dir("project-docker"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WritePrivate(m.ImageFile("project-docker"), []byte("img-docker-bbbbbbbb\n")); err != nil {
		t.Fatal(err)
	}
	building := true
	m.processAlive = func(pid int) bool { return pid == 4242 && building }
	if err := m.Lease("img-docker-cccccccc", 4242); err != nil {
		t.Fatal(err)
	}
	names := func() string {
		list, err := m.UnusedImages(t.Context(), []string{"img-docker-aaaaaaaa"})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, inst := range list {
			out = append(out, inst.Name)
		}
		return strings.Join(out, " ")
	}
	if got := names(); got != "img-base-eeeeeeee" {
		t.Errorf("unused: %s", got)
	}
	building = false
	if got := names(); got != "img-base-eeeeeeee img-docker-cccccccc" {
		t.Errorf("unused, once its build has ended: %s", got)
	}
}

// An image another ateam is building is not taken for a leftover.
func TestBuildImageUnderAnother(t *testing.T) {
	image := testImage()
	fake := newFakeDriver(t, map[string]string{})
	m := open(t, fake)
	name := m.ImageName(image)
	fake.vms[name] = "Stopped"
	m.processAlive = func(pid int) bool { return pid == 4242 }
	if err := m.Lease(name, 4242); err != nil {
		t.Fatal(err)
	}
	if _, err := m.BuildImage(t.Context(), image, false, nil); err == nil || !strings.Contains(err.Error(), "being built by another") || len(fake.calls) != 0 {
		t.Errorf("a build under another's: %v, %v", err, fake.calls)
	}
}

// A build that fails: no image, the VM stopped, and the next build
// starts over.
func TestBuildImageFails(t *testing.T) {
	fake := newFakeDriver(t, map[string]string{})
	fake.guest = goodGuest
	fake.notHeld = errors.New("not restricted")
	m, _ := confined(t, fake)
	image := testImage()
	name := m.ImageName(image)
	if _, err := m.BuildImage(t.Context(), image, false, nil); err == nil || !strings.Contains(err.Error(), "build_domains") || !strings.Contains(err.Error(), "fake shell "+name) {
		t.Fatalf("a failing build: %v", err)
	}
	if fake.vms[name] != "Stopped" {
		t.Errorf("the failed image is %q", fake.vms[name])
	}
	if _, err := os.Stat(m.builtFile(name)); err == nil {
		t.Error("a failed build is marked built")
	}
	fake.notHeld = nil
	fake.calls = nil
	if _, err := m.BuildImage(t.Context(), image, false, nil); err != nil {
		t.Fatal(err)
	}
	if len(fake.called("delete")) != 1 || len(fake.called("create")) != 1 {
		t.Errorf("the unfinished image was not made again: %v", fake.calls)
	}
}
