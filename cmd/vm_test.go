package cmd

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/vm"
)

const vmLogSample = `{"time":"2026-12-09T10:00:00Z","vm":"ateam-x","event":"tunnel","host":"example.com","port":443,"rule":"example.com"}
{"time":"2026-12-09T10:00:01Z","vm":"ateam-x","event":"blocked","host":"www.google.com","port":443,"reason":"no rule allows it"}
not json
{"time":"2026-12-09T10:00:02Z","vm":"ateam-x","event":"forward","host":"example.com","port":80,"method":"GET","path":"/x","rule":"example.com"}
`

func TestPrintVMLog(t *testing.T) {
	var out bytes.Buffer
	if err := printVMLog(nil, strings.NewReader(vmLogSample), &out, false, false, false); err != nil {
		t.Fatal(err)
	}
	want := "2026-12-09T10:00:00Z  tunnel    example.com:443  (example.com)\n" +
		"2026-12-09T10:00:01Z  blocked   www.google.com:443  (no rule allows it)\n" +
		"2026-12-09T10:00:02Z  forward   example.com:80 GET /x  (example.com)\n"
	if out.String() != want {
		t.Errorf("got:\n%swant:\n%s", out.String(), want)
	}

	out.Reset()
	if err := printVMLog(nil, strings.NewReader(vmLogSample), &out, true, true, false); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Count(got, "\n") != 1 || !strings.HasPrefix(got, `{"time":"2026-12-09T10:00:01Z"`) {
		t.Errorf("blocked, as JSON:\n%s", got)
	}

	// The request of ateam's own check at a start is the log's, not the
	// listing's.
	check := `{"time":"t","vm":"build","event":"blocked","host":"` + vm.SelfCheckHost + `","port":80}` + "\n"
	out.Reset()
	if err := printVMLog(nil, strings.NewReader(check), &out, true, false, false); err != nil || out.Len() != 0 {
		t.Errorf("the start check is listed: %q, %v", out.String(), err)
	}
	if err := printVMLog(nil, strings.NewReader(check), &out, true, true, false); err != nil || out.String() != check {
		t.Errorf("the start check, as JSON: %q, %v", out.String(), err)
	}
}

// With --follow a line the proxy writes in two parts is printed once it
// is whole, and the command ends when it is told to.
func TestPrintVMLogFollows(t *testing.T) {
	r, w := io.Pipe()
	done := make(chan struct{})
	var out bytes.Buffer
	finished := make(chan error, 1)
	go func() { finished <- printVMLog(done, r, &out, false, false, true) }()
	line := strings.SplitN(vmLogSample, "\n", 2)[0] + "\n"
	_, _ = w.Write([]byte(line[:20]))
	_, _ = w.Write([]byte(line[20:]))
	_ = w.Close()
	close(done)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "2026-12-09T10:00:00Z  tunnel    example.com:443  (example.com)\n" {
		t.Errorf("got %q", got)
	}
}

func TestPrintVMList(t *testing.T) {
	var out bytes.Buffer
	printVMList(&out, nil, "proj-0a1b2c-", nil)
	if out.String() != "no VM\n" {
		t.Errorf("no VM: %q", out.String())
	}
	out.Reset()
	printVMList(&out, []vm.Instance{
		{Name: "build", Status: "Running", CPUs: 2, Memory: 4 << 30, Disk: 20 << 30, Dir: t.TempDir()},
		{Name: "img-docker-0a1b2c3d", Status: "Stopped", CPUs: 2, Memory: 4 << 30, Disk: 20 << 30, Dir: t.TempDir()},
		{Name: "proj-0a1b2c-docker", Status: "Stopped", CPUs: 2, Memory: 4 << 30, Disk: 20 << 30, Dir: t.TempDir()},
	}, "proj-0a1b2c-", func(name string) []vm.Port {
		if name == "build" {
			return []vm.Port{{Host: 8080, Guest: 3000}, {Host: 5432, Guest: 5432}}
		}
		return nil
	})
	want := "NAME                 KIND   STATUS   CPUS  MEMORY   ON DISK  DISK MAX  PORTS           FOLDER\n" +
		"proj-0a1b2c-docker   vm     Stopped  2     4.0 GiB  0.0 GiB  20.0 GiB  -               this one\n" +
		"build                vm     Running  2     4.0 GiB  0.0 GiB  20.0 GiB  8080:3000,5432  \n" +
		"img-docker-0a1b2c3d  image  Stopped  2     4.0 GiB  0.0 GiB  20.0 GiB  -               \n"
	if out.String() != want {
		t.Errorf("got:\n%swant:\n%s", out.String(), want)
	}
}

// One VM: its line, what it sees of this machine, and its ports as a
// person types them.
func TestPrintVM(t *testing.T) {
	list := []vm.Instance{{Name: "proj-0a1b2c-docker", Status: "Running", CPUs: 2, Memory: 4 << 30, Disk: 20 << 30, Dir: t.TempDir()}}
	var out bytes.Buffer
	printVM(&out, list, "proj-0a1b2c-", "/src/proj:w\n/data\n", []vm.Port{{Host: 27412, Guest: 3000}})
	want := "NAME                KIND  STATUS   CPUS  MEMORY   ON DISK  DISK MAX  PORTS       FOLDER\n" +
		"proj-0a1b2c-docker  vm    Running  2     4.0 GiB  0.0 GiB  20.0 GiB  27412:3000  this one\n" +
		"mounted: /src/proj:w, /data\n" +
		"localhost:27412 on this machine reaches port 3000 of the VM\n"
	if out.String() != want {
		t.Errorf("got:\n%swant:\n%s", out.String(), want)
	}
	out.Reset()
	printVM(&out, list, "other-", "\n", nil)
	if !strings.HasSuffix(out.String(), "nothing of this machine mounted\nno port of the VM is reachable from this machine\n") {
		t.Errorf("a VM with no mount and no port:\n%s", out.String())
	}
}

// What a vm command means: this folder's VMs with no name, a VM by its
// own name or by its vm block, every folder's with --all; never an image
// unless named.
func TestVMTargets(t *testing.T) {
	list := []vm.Instance{{Name: "img-docker-0a1b2c3d"}, {Name: "other-ffffff-docker"}, {Name: "proj-0a1b2c-docker"}, {Name: "proj-0a1b2c-tools"}}
	const prefix = "proj-0a1b2c-"
	for _, c := range []struct {
		args []string
		all  bool
		want string
	}{
		{nil, false, "proj-0a1b2c-docker proj-0a1b2c-tools"},
		{nil, true, "other-ffffff-docker proj-0a1b2c-docker proj-0a1b2c-tools"},
		{[]string{"docker"}, false, "proj-0a1b2c-docker"},
		{[]string{"other-ffffff-docker"}, false, "other-ffffff-docker"},
		{[]string{"img-docker-0a1b2c3d"}, false, "img-docker-0a1b2c3d"},
	} {
		got, err := vmTargets(list, prefix, c.args, c.all)
		if err != nil || strings.Join(got, " ") != c.want {
			t.Errorf("%v, all %v: %v, %v", c.args, c.all, got, err)
		}
	}
	for what, c := range map[string]struct {
		list []vm.Instance
		args []string
		all  bool
		want string
	}{
		"an unknown name":     {list, []string{"nope"}, false, `no VM named "nope"`},
		"a name with --all":   {list, []string{"docker"}, true, "no name with it"},
		"a folder with no VM": {list[:2], nil, false, "this folder has no VM"},
		"no VM at all":        {list[:1], nil, true, "no VM"},
	} {
		if _, err := vmTargets(c.list, prefix, c.args, c.all); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// The configuration refuses the relay's port by a number of its own:
// the two must be one.
func TestRelayPortIsRefusedByTheConfiguration(t *testing.T) {
	if runtime.VMRelayPort != vm.RelayPort {
		t.Fatalf("runtime.VMRelayPort = %d, vm.RelayPort = %d", runtime.VMRelayPort, vm.RelayPort)
	}
	for _, entry := range []string{"61078", "8080:61078", "0:61078"} {
		if _, _, err := runtime.ParseVMPort(entry); err == nil || !strings.Contains(err.Error(), "relay") {
			t.Errorf("%s: %v", entry, err)
		}
	}
	if _, _, err := runtime.ParseVMPort("61078:3000"); err != nil {
		t.Errorf("the number on this machine's side is any port: %v", err)
	}
}
