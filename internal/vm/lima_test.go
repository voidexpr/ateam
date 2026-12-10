package vm

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeLima stands for limactl: it records the command lines and keeps the
// VMs it was asked to make, by name and status.
type fakeLima struct {
	calls   []string
	vms     map[string]string
	version string
	t       *testing.T
}

func newFakeLima(t *testing.T, vms map[string]string) (*Lima, *fakeLima) {
	t.Helper()
	// A short home: the test's own temporary folder is too deep for the
	// socket paths Lima needs.
	home, err := os.MkdirTemp("/tmp", "atl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	f := &fakeLima{vms: vms, version: "limactl version 2.2.1\n", t: t}
	return &Lima{Home: home, run: f.run}, f
}

func (f *fakeLima) run(_ context.Context, home string, _ io.Writer, args ...string) ([]byte, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	switch args[0] {
	case "--version":
		return []byte(f.version), nil
	case "list":
		var out strings.Builder
		for _, name := range slices.Sorted(func(yield func(string) bool) {
			for n := range f.vms {
				if !yield(n) {
					return
				}
			}
		}) {
			fmt.Fprintf(&out, `{"name":%q,"status":%q,"dir":%q,"vmType":"vz","cpus":2,"memory":4294967296,"disk":21474836480,"sshLocalPort":60906,"config":{"images":[{"arch":"aarch64"}]}}`+"\n",
				name, f.vms[name], filepath.Join(home, name))
		}
		return []byte(out.String()), nil
	case "clone":
		to := args[3]
		f.vms[to] = "Stopped"
		// As Lima leaves it: no permission at all.
		if err := os.MkdirAll(filepath.Join(home, to), 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(home, to, "sock"), 0); err != nil {
			f.t.Fatal(err)
		}
	case "start":
		f.vms[args[len(args)-1]] = "Running"
	case "stop":
		f.vms[args[len(args)-1]] = "Stopped"
	case "delete":
		delete(f.vms, args[len(args)-1])
	}
	return nil, nil
}

func (f *fakeLima) called(prefix string) []string {
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// A VM that does not exist is cloned from a stopped one, with its mounts,
// its socket folder made usable and a fixed ssh port, then started.
func TestUpClonesAndStarts(t *testing.T) {
	lima, fake := newFakeLima(t, map[string]string{"ref": "Stopped"})
	inst, created, err := lima.Up(t.Context(), UpSpec{Name: "build", From: "ref",
		Mounts: []Mount{{Path: "/Users/x/tools"}, {Path: "/Users/x/proj", Writable: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if !created || !inst.Running() || inst.Name != "build" {
		t.Errorf("created %v, %+v", created, inst)
	}
	clone := fake.called("clone")
	if len(clone) != 1 || clone[0] != "clone --tty=false ref build --mount-only /Users/x/tools --mount-only /Users/x/proj:w" {
		t.Errorf("clone: %v", clone)
	}
	if edit := fake.called("edit"); len(edit) != 1 || !strings.HasPrefix(edit[0], "edit --tty=false --set .ssh.localPort = ") || !strings.HasSuffix(edit[0], " build") {
		t.Errorf("edit: %v", edit)
	}
	if start := fake.called("start"); len(start) != 1 || start[0] != "start --tty=false --timeout 5m build" {
		t.Errorf("start: %v", start)
	}
	if fi, err := os.Stat(filepath.Join(lima.Home, "build", "sock")); err != nil || fi.Mode().Perm() != 0o750 {
		t.Errorf("the clone's socket folder: %v, %v", fi, err)
	}
	if got, want := lima.DockerSocket("build"), filepath.Join(lima.Home, "build", "sock", "docker.sock"); got != want {
		t.Errorf("DockerSocket = %s", got)
	}

	// Again: it exists and runs, nothing is made or started.
	fake.calls = nil
	if _, created, err := lima.Up(t.Context(), UpSpec{Name: "build", From: "ref"}); err != nil || created {
		t.Errorf("a second up: created %v, %v", created, err)
	}
	if n := len(fake.called("clone")) + len(fake.called("start")); n != 0 {
		t.Errorf("a running VM was cloned or started again: %v", fake.calls)
	}

	// Stopped: started, not cloned.
	if err := lima.Stop(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	fake.calls = nil
	if inst, created, err := lima.Up(t.Context(), UpSpec{Name: "build"}); err != nil || created || !inst.Running() {
		t.Errorf("up of a stopped VM: created %v, %+v, %v", created, inst, err)
	}
	if len(fake.called("clone")) != 0 || len(fake.called("start")) != 1 {
		t.Errorf("calls: %v", fake.calls)
	}

	if err := lima.Delete(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := lima.Find(t.Context(), "build"); found {
		t.Error("the VM is still there after its removal")
	}
}

// A clone with no mount is told so: Lima's templates mount the home.
func TestCloneWithoutMounts(t *testing.T) {
	lima, fake := newFakeLima(t, map[string]string{"ref": "Stopped"})
	if _, _, err := lima.Up(t.Context(), UpSpec{Name: "build", From: "ref"}); err != nil {
		t.Fatal(err)
	}
	if clone := fake.called("clone"); len(clone) != 1 || clone[0] != "clone --tty=false ref build --mount-none" {
		t.Errorf("clone: %v", clone)
	}
}

func TestUpRefuses(t *testing.T) {
	lima, fake := newFakeLima(t, map[string]string{"ref": "Running"})
	for _, c := range []struct {
		spec UpSpec
		want string
	}{
		{UpSpec{Name: "Build"}, "lowercase"},
		{UpSpec{Name: "-x"}, "lowercase"},
		{UpSpec{Name: "build"}, "--from"},
		{UpSpec{Name: "build", From: "none"}, `no VM named "none"`},
		{UpSpec{Name: "build", From: "ref"}, "while it is stopped"},
	} {
		if _, _, err := lima.Up(t.Context(), c.spec); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v", c.spec, err)
		}
	}
	if len(fake.called("clone")) != 0 {
		t.Errorf("a refused up cloned: %v", fake.calls)
	}
}

func TestCheck(t *testing.T) {
	lima, fake := newFakeLima(t, map[string]string{})
	if err := lima.Check(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	fake.version = "limactl version 1.0.7\n"
	if err := lima.Check(t.Context(), "build"); err == nil || !strings.Contains(err.Error(), "too old") {
		t.Errorf("an old limactl: %v", err)
	}
	fake.version = "limactl version 2.3.1\n"
	deep := &Lima{Home: filepath.Join(lima.Home, strings.Repeat("d", 60)), run: fake.run}
	if err := deep.Check(t.Context(), "build"); err == nil || !strings.Contains(err.Error(), "too deep") {
		t.Errorf("a deep Lima home: %v", err)
	}
	for _, c := range []struct {
		got, want string
		ok        bool
	}{{"2.2.1", "2.2", true}, {"2.2", "2.2", true}, {"2.10.0", "2.2", true}, {"3.0", "2.2", true}, {"2.1.9", "2.2", false}, {"1.9", "2.2", false}, {"v2.3.1", "2.2", true}} {
		if versionAtLeast(c.got, c.want) != c.ok {
			t.Errorf("versionAtLeast(%s, %s) != %v", c.got, c.want, c.ok)
		}
	}
}

func TestParseMount(t *testing.T) {
	for in, want := range map[string]Mount{
		"/a/b":    {Path: "/a/b"},
		"/a/b/:w": {Path: "/a/b", Writable: true},
		"/a/../c": {Path: "/c"},
	} {
		if got, err := ParseMount(in); err != nil || got != want {
			t.Errorf("ParseMount(%q) = %+v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "a/b", "./x:w", "/", "/..", "/a,b"} {
		if _, err := ParseMount(bad); err == nil {
			t.Errorf("ParseMount(%q) was taken", bad)
		}
	}
}

func TestDiskUsed(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "disk"), make([]byte, 64<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := DiskUsed(dir); got < 64<<10 || got > 1<<20 {
		t.Errorf("DiskUsed = %d for a 64 KiB file", got)
	}
	if got := DiskUsed(filepath.Join(dir, "missing")); got != 0 {
		t.Errorf("DiskUsed of a missing folder = %d", got)
	}
}
