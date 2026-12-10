package cmd

import (
	"bytes"
	"io"
	"strings"
	"testing"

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
	printVMList(&out, nil)
	if out.String() != "no VM\n" {
		t.Errorf("no VM: %q", out.String())
	}
	out.Reset()
	printVMList(&out, []vm.Instance{
		{Name: "build", Status: "Running", CPUs: 2, Memory: 4 << 30, Disk: 20 << 30, Dir: t.TempDir()},
		{Name: "img-base-0a1b2c3d", Status: "Stopped", CPUs: 2, Memory: 4 << 30, Disk: 20 << 30, Dir: t.TempDir()},
	})
	want := "NAME               KIND   STATUS   CPUS  MEMORY   ON DISK  DISK MAX\n" +
		"build              vm     Running  2     4.0 GiB  0.0 GiB  20.0 GiB\n" +
		"img-base-0a1b2c3d  image  Stopped  2     4.0 GiB  0.0 GiB  20.0 GiB\n"
	if out.String() != want {
		t.Errorf("got:\n%swant:\n%s", out.String(), want)
	}
}
