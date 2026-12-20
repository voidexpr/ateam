package broker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ateam/internal/testenv"
)

func TestParseEntry(t *testing.T) {
	e, err := ParseEntry("make  test-sandbox @ unsandboxed")
	if err != nil || !slices.Equal(e.Asked, []string{"make", "test-sandbox"}) || !slices.Equal(e.Run, e.Asked) {
		t.Errorf("plain entry: %+v, %v", e, err)
	}
	e, err = ParseEntry("cat THAT_FILE => cat /foo/bar @ tools/read")
	if err != nil || !slices.Equal(e.Asked, []string{"cat", "THAT_FILE"}) || !slices.Equal(e.Run, []string{"cat", "/foo/bar"}) {
		t.Errorf("remapped entry: %+v, %v", e, err)
	}
	if e.Where != "tools/read" || e.Open {
		t.Errorf("where = %q, open = %v", e.Where, e.Open)
	}
	// "*" last: any further arguments, which follow what runs.
	e, err = ParseEntry("gh issue * @ sandbox/ateam-fence/open,tools/gh")
	if err != nil || !e.Open || !slices.Equal(e.Asked, []string{"gh", "issue"}) || !slices.Equal(e.Run, e.Asked) || e.Where != "sandbox/ateam-fence/open,tools/gh" {
		t.Errorf("open entry: %+v, %v", e, err)
	}
	e, err = ParseEntry("db * => psql --port 6543 @ unsandboxed")
	if err != nil || !e.Open || !slices.Equal(e.Asked, []string{"db"}) || !slices.Equal(e.Run, []string{"psql", "--port", "6543"}) {
		t.Errorf("open remapped entry: %+v, %v", e, err)
	}
	e, err = ParseEntry("gh issue * @ current,dev/go  --domain *.github.com --read ~/.config/gh")
	profiles, flags := e.Place()
	if err != nil || profiles != "current,dev/go" || !slices.Equal(flags, []string{"--domain", "*.github.com", "--read", "~/.config/gh"}) {
		t.Errorf("flags after the profile: %+v, %v", e, err)
	}
	// Words split as a shell splits them, without a shell: quotes group
	// words and make "@", "=>" and "*" plain; WHERE follows the last @.
	for text, want := range map[string]struct {
		asked, run []string
		open       bool
	}{
		`sandbox-refusals => log show --last 5m --predicate 'sender == "Sandbox"' @ unsandboxed`: {[]string{"sandbox-refusals"}, []string{"log", "show", "--last", "5m", "--predicate", `sender == "Sandbox"`}, false},
		`git log --author=a@b.c @ unsandboxed`:                                                   {[]string{"git", "log", "--author=a@b.c"}, nil, false},
		`echo '@' "*" @ unsandboxed`:                                                             {[]string{"echo", "@", "*"}, nil, false},
		`say "a b" * @ unsandboxed`:                                                              {[]string{"say", "a b"}, nil, true},
		`echo a\ b "q\"uote" @ unsandboxed`:                                                      {[]string{"echo", "a b", `q"uote`}, nil, false},
		`x => y '=>' @ unsandboxed`:                                                              {[]string{"x"}, []string{"y", "=>"}, false},
	} {
		e, err := ParseEntry(text)
		run := want.run
		if run == nil {
			run = want.asked
		}
		if err != nil || !slices.Equal(e.Asked, want.asked) || !slices.Equal(e.Run, run) || e.Open != want.open {
			t.Errorf("ParseEntry(%q) = %q => %q (open %v), %v", text, e.Asked, e.Run, e.Open, err)
		}
	}
	if list, err := ParseList([]string{`say "a b" * @ unsandboxed`}, nil); err != nil || !slices.Equal(list.Asked(), []string{"say 'a b' *"}) {
		t.Errorf("what a quoted entry shows: %q, %v", list.Asked(), err)
	} else if _, ok := list.Match([]string{"say", "a b", "now"}); !ok {
		t.Error("a quoted word matches one argument")
	}
	for _, bad := range []string{
		// quotes are closed, and where it runs has no space
		`echo 'a @ unsandboxed`, `echo "a @ unsandboxed`, `echo a @ unsandboxed\`, `make @ 'a b'`,
		"", "   ", "@ unsandboxed", "=> make @ unsandboxed", "make => @ unsandboxed", "a => b => c @ unsandboxed",
		// where it runs is required, last, and one word
		"make test", "make test @", "make @ unsandboxed test", "make test @ a b", "make @ x @ unsandboxed",
		// "*" is the last asked word only
		"* @ unsandboxed", "go * test @ unsandboxed", "make te* @ unsandboxed", "a => b * @ unsandboxed", "make @ *",
		// flags follow a profile, and only a profile
		"make @ current x --read ~/a", "make @ unsandboxed --read ~/a", "make @ --read ~/a", "make @ current --read {{x}}",
		"deploy --token {{secret.x}} @ unsandboxed",
	} {
		if _, err := ParseEntry(bad); err == nil {
			t.Errorf("ParseEntry(%q) must be refused", bad)
		}
	}
}

func TestParseListAndMatch(t *testing.T) {
	list, err := ParseList([]string{"make test @ unsandboxed", "notes => cat /n @ unsandboxed", "make test @ unsandboxed"}, func(string) string { return "p" })
	if err != nil {
		t.Fatal(err)
	}
	if got := list.Asked(); !slices.Equal(got, []string{"make test", "notes"}) {
		t.Errorf("Asked = %v", got)
	}
	if e, ok := list.Match([]string{"notes"}); !ok || !slices.Equal(e.Run, []string{"cat", "/n"}) || e.Source != "p" {
		t.Errorf("Match(notes) = %+v, %v", e, ok)
	}
	for _, argv := range [][]string{{"make"}, {"make", "test", "V=1"}, {"make", "install"}, {"cat", "/n"}} {
		if _, ok := list.Match(argv); ok {
			t.Errorf("%v must not match", argv)
		}
	}
	for name, pair := range map[string][]string{
		"two commands to run":          {"notes => cat /a @ unsandboxed", "notes => cat /b @ unsandboxed"},
		"two places":                   {"make test @ unsandboxed", "make test @ tools/make"},
		"open and exact, two places":   {"gh issue * @ tools/gh", "gh issue list @ unsandboxed"},
		"open and exact, two commands": {"gh * @ tools/gh", "gh issue => glab issue @ tools/gh"},
	} {
		if _, err := ParseList(pair, nil); err == nil {
			t.Errorf("%s: %v must be refused", name, pair)
		}
	}
	// An open entry and one it covers, answered the same way, add up.
	list, err = ParseList([]string{"gh issue * @ tools/gh", "gh issue list @ tools/gh", "gh pr view * @ tools/gh"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := list.Asked(); !slices.Equal(got, []string{"gh issue *", "gh issue list", "gh pr view *"}) {
		t.Errorf("Asked = %v", got)
	}
	if e, ok := list.Match([]string{"gh", "issue", "view", "12"}); !ok || !slices.Equal(e.Run, []string{"gh", "issue", "view", "12"}) || e.Where != "tools/gh" {
		t.Errorf("open match = %+v, %v", e, ok)
	}
	if e, ok := list.Match([]string{"gh", "issue"}); !ok || !slices.Equal(e.Run, []string{"gh", "issue"}) {
		t.Errorf("an open entry with nothing after it = %+v, %v", e, ok)
	}
	for _, argv := range [][]string{{"gh"}, {"gh", "pr", "merge"}, {"gh", "issues"}} {
		if _, ok := list.Match(argv); ok {
			t.Errorf("%v must not match", argv)
		}
	}
}

// The process trees of the measurements (plans/feature_command_broker.md,
// "Step 0c"): ateam is 10, its sandboxed command 20, the agent 30.
func TestIdentify(t *testing.T) {
	table := map[int]process{
		10: {10, 2, 2},   // ateam
		20: {20, 10, 2},  // the sandbox backend: ateam's direct child
		30: {30, 20, 2},  // the agent
		40: {40, 30, 40}, // a tool's shell, leader of its own session
		41: {41, 40, 40}, // a foreground command of the tool
		42: {42, 1, 40},  // an orphan of that tool, while the tool runs
		52: {52, 1, 50},  // an orphan whose tool has returned: no leader
		60: {60, 2, 2},   // an unrelated process of the same terminal
		70: {70, 10, 2},  // another sandboxed command of the same ateam
		71: {71, 70, 71}, // its tool
	}
	lookup := func(pid int) (process, bool) { p, ok := table[pid]; return p, ok }
	for _, tc := range []struct {
		caller, root int
		how          string
	}{
		{30, 20, "ancestors"}, {41, 20, "ancestors"}, {40, 20, "ancestors"},
		{42, 20, "session leader"},
		{71, 70, "ancestors"},
	} {
		root, how, err := identify(lookup, 10, tc.caller)
		if err != nil || root != tc.root || how != tc.how {
			t.Errorf("identify(%d) = %d, %q, %v; want %d, %q", tc.caller, root, how, err, tc.root, tc.how)
		}
	}
	for _, caller := range []int{52, 60, 99} {
		if root, _, err := identify(lookup, 10, caller); err == nil {
			t.Errorf("identify(%d) = %d: a caller with no link to the launch must be refused", caller, root)
		}
	}
}

// fixture starts a broker for the test process as the caller: the kernel
// is asked for the caller's PID, and the process table says that PID is a
// sandboxed command of the broker.
func fixture(t *testing.T, entries ...string) (b *Broker, work string, log *bytes.Buffer) {
	t.Helper()
	base := testenv.ShortTempDir(t, "brk")
	work = filepath.Join(base, "work")
	if err := os.MkdirAll(filepath.Join(work, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Every test command runs with no sandbox: the broker starts it itself.
	texts := make([]string, len(entries))
	for i, entry := range entries {
		texts[i] = entry + " @ " + Unsandboxed
	}
	list, err := ParseList(texts, func(string) string { return "test" })
	if err != nil {
		t.Fatal(err)
	}
	log = &bytes.Buffer{}
	me := os.Getpid()
	h := &hooks{
		run:    func(root int) (string, bool) { return "exec 7", root == me },
		lookup: func(pid int) (process, bool) { return process{pid: pid, ppid: me, sid: pid}, pid == me },
	}
	b, err = Listen(filepath.Join(base, "b.sock"), Config{
		List: list, WorkDir: work, Log: log, Instance: "1.1", Profile: "test",
		Env:   OutsideEnviron(append(os.Environ(), "ATEAM_IN_SANDBOX=1", SocketEnv+"=x")),
		Grace: 200 * time.Millisecond, RequestWait: 300 * time.Millisecond,
		self: me,
		Run: func(root int) (string, bool) {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.run(root)
		},
		lookup: func(pid int) (process, bool) {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.lookup(pid)
		},
		Command: func(entry Entry, cwd string) (*exec.Cmd, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.command == nil {
				return nil, nil
			}
			return h.command(entry, cwd)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	brokerHooks.Store(b, h)
	t.Cleanup(func() {
		b.Close()
		brokerHooks.Delete(b)
	})
	return b, work, log
}

// hooks are what a test changes of a running broker: who a caller is and
// whether it is served. The broker reads them from its own goroutines.
type hooks struct {
	mu      sync.Mutex
	run     func(root int) (string, bool)
	lookup  processes
	command func(entry Entry, cwd string) (*exec.Cmd, error)
}

var brokerHooks sync.Map // *Broker -> *hooks

func setRun(b *Broker, run func(root int) (string, bool)) {
	h, _ := brokerHooks.Load(b)
	h.(*hooks).mu.Lock()
	defer h.(*hooks).mu.Unlock()
	h.(*hooks).run = run
}

func setCommand(b *Broker, command func(entry Entry, cwd string) (*exec.Cmd, error)) {
	h, _ := brokerHooks.Load(b)
	h.(*hooks).mu.Lock()
	defer h.(*hooks).mu.Unlock()
	h.(*hooks).command = command
}

func setLookup(b *Broker, lookup processes) {
	h, _ := brokerHooks.Load(b)
	h.(*hooks).mu.Lock()
	defer h.(*hooks).mu.Unlock()
	h.(*hooks).lookup = lookup
}

func script(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func logged(t *testing.T, log *bytes.Buffer) []record {
	t.Helper()
	var recs []record
	for _, line := range strings.Split(strings.TrimSpace(log.String()), "\n") {
		if line == "" {
			continue
		}
		var rec record
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		recs = append(recs, rec)
	}
	return recs
}

func TestBrokerRunsAnAllowedCommand(t *testing.T) {
	b, work, log := fixture(t, "sh ./ok.sh", "notes => sh ./secret.sh")
	script(t, work, "ok.sh", `echo "out in $(pwd)"; echo err >&2; echo "sandbox=${ATEAM_IN_SANDBOX:-none} broker=${ATEAM_BROKER:-none} outside=$ATEAM_OUTSIDE_COMMAND caller=${CALLER_ONLY:-none}"; exit 3`)
	script(t, work, "secret.sh", `echo the notes`)
	t.Setenv("CALLER_ONLY", "leaked") // set after the broker took its environment

	var stdout, stderr bytes.Buffer
	code, err := Run(b.Path(), []string{"sh", "./ok.sh"}, filepath.Join(work, "sub", ".."), &stdout, &stderr)
	if err != nil || code != 3 {
		t.Fatalf("Run = %d, %v", code, err)
	}
	if want := "out in " + work + "\nsandbox=none broker=none outside=1 caller=none\n"; stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
	if stderr.String() != "err\n" {
		t.Errorf("stderr = %q", stderr.String())
	}

	// A remapped entry: asked for by one name, run as another.
	stdout.Reset()
	if code, err := Run(b.Path(), []string{"notes"}, work, &stdout, &stderr); err != nil || code != 0 || stdout.String() != "the notes\n" {
		t.Errorf("Run(notes) = %d, %v, %q", code, err, stdout.String())
	}
	// A command runs in the folder it was asked from: below the launch's,
	// ./secret.sh is not there.
	if code, err := Run(b.Path(), []string{"notes"}, filepath.Join(work, "sub"), &stdout, &stderr); err != nil || code == 0 {
		t.Errorf("Run(notes) from a folder below = %d, %v", code, err)
	}

	recs := logged(t, log)
	if len(recs) != 3 {
		t.Fatalf("%d log lines, want 3: %s", len(recs), log.String())
	}
	first, last := recs[0], recs[1]
	if first.Decision != "allowed" || first.Exit == nil || *first.Exit != 3 || first.Run != "exec 7" || first.By != "ancestors" || first.Caller != os.Getpid() || first.Instance != "1.1" {
		t.Errorf("log of the first request: %+v", first)
	}
	if !slices.Equal(last.Asked, []string{"notes"}) || !slices.Equal(last.Ran, []string{"sh", "./secret.sh"}) || last.Entry != "notes => sh ./secret.sh @ unsandboxed" || last.Where != Unsandboxed {
		t.Errorf("log of the remapped request: %+v", last)
	}
	if served, refused := b.Counts(); served != 3 || refused != 0 {
		t.Errorf("Counts = %d, %d", served, refused)
	}
}

func TestBrokerRefuses(t *testing.T) {
	b, work, log := fixture(t, "sh ./ok.sh", "notes => sh ./secret.sh")
	script(t, work, "ok.sh", `echo ran > ran.txt`)
	outside := filepath.Dir(work)
	for name, tc := range map[string]struct {
		argv []string
		cwd  string
		want string
	}{
		"not listed":         {[]string{"sh", "./other.sh"}, work, "not an allowed outside command"},
		"an extra argument":  {[]string{"sh", "./ok.sh", "-x"}, work, "not an allowed outside command"},
		"the run side asked": {[]string{"sh", "./secret.sh"}, work, "not an allowed outside command"},
		"outside the launch": {[]string{"sh", "./ok.sh"}, outside, "outside the launch's"},
		"a folder not there": {[]string{"sh", "./ok.sh"}, filepath.Join(work, "nope"), "cannot be resolved"},
		"nothing to run":     {nil, work, "unknown request"},
	} {
		var stdout, stderr bytes.Buffer
		_, err := Run(b.Path(), tc.argv, tc.cwd, &stdout, &stderr)
		var refused *Refused
		if !errors.As(err, &refused) || !strings.Contains(refused.Reason, tc.want) {
			t.Errorf("%s: %v, want a refusal with %q", name, err, tc.want)
			continue
		}
		// The caller is told what it may ask for, never what runs for it.
		if !slices.Equal(refused.Allowed, []string{"sh ./ok.sh", "notes"}) {
			t.Errorf("%s: allowed = %v", name, refused.Allowed)
		}
	}
	if _, err := os.Stat(filepath.Join(work, "ran.txt")); err == nil {
		t.Error("a refused request ran the command")
	}
	if served, refused := b.Counts(); served != 0 || refused != 6 {
		t.Errorf("Counts = %d, %d", served, refused)
	}
	for _, rec := range logged(t, log) {
		if !strings.HasPrefix(rec.Decision, "refused: ") {
			t.Errorf("log: %+v", rec)
		}
	}

	allowed, err := Allowed(b.Path())
	if err != nil || !slices.Equal(allowed, []string{"sh ./ok.sh", "notes"}) {
		t.Errorf("Allowed = %v, %v", allowed, err)
	}
}

// A caller the process table does not link to a sandboxed command of this
// broker is refused, whatever it asks.
func TestBrokerRefusesAStranger(t *testing.T) {
	b, work, _ := fixture(t, "sh ./ok.sh")
	script(t, work, "ok.sh", `echo ran > ran.txt`)
	setLookup(b, func(pid int) (process, bool) { return process{pid: pid, ppid: 5, sid: pid}, pid == os.Getpid() })
	var out bytes.Buffer
	_, err := Run(b.Path(), []string{"sh", "./ok.sh"}, work, &out, &out)
	var refused *Refused
	if !errors.As(err, &refused) || !strings.Contains(refused.Reason, "not a process of this launch") {
		t.Errorf("a stranger: %v", err)
	}
	// A process of another sandboxed command of the same ateam.
	setLookup(b, func(pid int) (process, bool) {
		return process{pid: pid, ppid: os.Getpid(), sid: pid}, pid == os.Getpid()
	})
	setRun(b, func(int) (string, bool) { return "", false })
	if _, err := Run(b.Path(), []string{"sh", "./ok.sh"}, work, &out, &out); !errors.As(err, &refused) || !strings.Contains(refused.Reason, "another sandboxed command") {
		t.Errorf("another run's caller: %v", err)
	}
	if _, err := Allowed(b.Path()); !errors.As(err, &refused) {
		t.Errorf("a stranger may not even list: %v", err)
	}
	if _, err := os.Stat(filepath.Join(work, "ran.txt")); err == nil {
		t.Error("a refused caller ran the command")
	}
}

// A caller that goes away stops its command, and what the command
// started.
func TestBrokerStopsTheCommandOfACallerThatLeft(t *testing.T) {
	b, work, _ := fixture(t, "sh ./slow.sh")
	script(t, work, "slow.sh", `echo $$ > pid.txt; sleep 60 & echo $! > child.txt; wait`)

	conn, err := net.Dial("unix", b.Path())
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(conn).Encode(request{Op: "run", Argv: []string{"sh", "./slow.sh"}, Cwd: work}); err != nil {
		t.Fatal(err)
	}
	pid := func(name string) int {
		for range 100 {
			if data, err := os.ReadFile(filepath.Join(work, name)); err == nil && len(bytes.TrimSpace(data)) > 0 {
				n, _ := strconv.Atoi(strings.TrimSpace(string(data)))
				return n
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("%s was not written: the command did not start", name)
		return 0
	}
	shell, child := pid("pid.txt"), pid("child.txt")
	conn.Close()
	for _, p := range []int{shell, child} {
		gone := false
		for range 150 {
			if err := syscall.Kill(p, 0); errors.Is(err, syscall.ESRCH) {
				gone = true
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if !gone {
			_ = syscall.Kill(p, syscall.SIGKILL)
			t.Errorf("process %d of the command outlived its caller", p)
		}
	}
}

func TestBrokerServesRequestsAtOnce(t *testing.T) {
	b, work, _ := fixture(t, "sh ./wait.sh")
	// Each request waits until four of them run: served one after the
	// other, none would end.
	script(t, work, "wait.sh", `touch "run.$$"; i=0; while [ "$(ls run.* | wc -l)" -lt 4 ] && [ $i -lt 200 ]; do sleep 0.05; i=$((i+1)); done; ls run.* | wc -l`)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var out, errOut bytes.Buffer
			code, err := Run(b.Path(), []string{"sh", "./wait.sh"}, work, &out, &errOut)
			if err != nil || code != 0 || strings.TrimSpace(out.String()) != "4" {
				t.Errorf("Run = %d, %v, %q %q", code, err, out.String(), errOut.String())
			}
		}()
	}
	wg.Wait()
}

func TestOutsideEnviron(t *testing.T) {
	got := OutsideEnviron([]string{"PATH=/bin", "ATEAM_IN_SANDBOX=1", SocketEnv + "=/s", OutsideEnv + "=0", "HOME=/h"})
	if want := []string{"PATH=/bin", "HOME=/h", OutsideEnv + "=1"}; !slices.Equal(got, want) {
		t.Errorf("OutsideEnviron = %v, want %v", got, want)
	}
	if err := CheckSocketPath("/" + strings.Repeat("x", 120)); err == nil {
		t.Error("a socket path over the limit must be refused")
	}
}

// helperEnv makes the test binary a caller: a real child process, which
// the kernel links to this one.
const helperEnv = "ATEAM_BROKER_TEST_CALL"

func TestMain(m *testing.M) {
	if socket := os.Getenv(helperEnv); socket != "" {
		code, err := Run(socket, strings.Fields(os.Getenv(helperEnv+"_ARGV")), "", os.Stdout, os.Stderr)
		if err != nil {
			fmt.Fprintln(os.Stderr, "refused:", err)
			os.Exit(RefusedExit)
		}
		os.Exit(code)
	}
	testenv.ClearLaunchEnv()
	os.Exit(m.Run())
}

// With the real kernel: a child of this process is recognised as a
// sandboxed command of the broker, through a shell that is the leader of
// a session of its own, as an agent's tool is; a child that is not
// registered is refused.
func TestBrokerIdentifiesARealCaller(t *testing.T) {
	b, work, _ := fixture(t, "sh ./ok.sh")
	script(t, work, "ok.sh", `echo served`)
	setLookup(b, kernelProcess)
	var mu sync.Mutex
	roots := map[int]bool{}
	setRun(b, func(root int) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		return "run", roots[root]
	})
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	call := func(register bool, session bool) (string, error) {
		// sh stands for the sandbox backend, ateam's direct child; the test
		// binary under it is the caller.
		cmd := exec.Command("/bin/sh", "-c", `"$0"; exit $?`, self)
		cmd.Env = append(os.Environ(), helperEnv+"="+b.Path(), helperEnv+"_ARGV=sh ./ok.sh")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: session}
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if register {
			mu.Lock()
			roots[cmd.Process.Pid] = true
			mu.Unlock()
		}
		err := cmd.Wait()
		return out.String(), err
	}
	for _, session := range []bool{false, true} {
		if out, err := call(true, session); err != nil || out != "served\n" {
			t.Errorf("a registered command (own session: %v): %q, %v", session, out, err)
		}
	}
	if out, err := call(false, false); err == nil || !strings.Contains(out, "another sandboxed command") {
		t.Errorf("an unregistered command: %q, %v", out, err)
	}
}

// A shim asks for every call of its name: one that is no entry is told
// so, not refused and not logged; an entry is served as for any caller.
func TestBrokerAnswersAShim(t *testing.T) {
	b, work, log := fixture(t, "sh ./ok.sh", "notes => sh ./ok.sh")
	script(t, work, "ok.sh", `echo ran`)
	var out bytes.Buffer
	_, err := RunShim(b.Path(), []string{"sh", "./other.sh"}, work, &out, &out)
	var refused *Refused
	if !errors.As(err, &refused) || !refused.NoEntry || refused.Hint != "" {
		t.Fatalf("a call that is no entry: %v (hint %q)", err, refused.Hint)
	}
	// An exact entry's words with more after them: the shim is told why.
	if _, err := RunShim(b.Path(), []string{"notes", "--all"}, work, &out, &out); !errors.As(err, &refused) || !refused.NoEntry ||
		!strings.Contains(refused.Hint, `the entry "notes => sh ./ok.sh @ unsandboxed" allows these words alone; end them with * for further arguments`) {
		t.Errorf("an exact entry with further arguments: %v (hint %q)", err, refused.Hint)
	}
	// Asked outright, the refusal says the same.
	if _, err := Run(b.Path(), []string{"notes", "--all"}, work, &out, &out); !errors.As(err, &refused) || !strings.Contains(refused.Reason, "allows these words alone") {
		t.Errorf("asked outright: %v", err)
	}
	// Also for a caller the broker would not serve: nothing runs outside.
	setRun(b, func(int) (string, bool) { return "", false })
	if _, err := RunShim(b.Path(), []string{"sh", "-c", "true"}, work, &out, &out); !errors.As(err, &refused) || !refused.NoEntry {
		t.Errorf("a stranger's call that is no entry: %v", err)
	}
	if _, err := RunShim(b.Path(), []string{"notes"}, work, &out, &out); !errors.As(err, &refused) || refused.NoEntry {
		t.Errorf("a stranger's call of an entry must be refused: %v", err)
	}
	setRun(b, func(int) (string, bool) { return "exec 7", true })
	if code, err := RunShim(b.Path(), []string{"notes"}, work, &out, &out); err != nil || code != 0 || out.String() != "ran\n" {
		t.Errorf("an entry through a shim = %d, %v, %q", code, err, out.String())
	}
	if served, refusals := b.Counts(); served != 1 || refusals != 2 || len(logged(t, log)) != 3 {
		t.Errorf("Counts = %d, %d; log %s", served, refusals, log.String())
	}
	if names := b.cfg.List.Names(); !slices.Equal(names, []string{"sh", "notes"}) {
		t.Errorf("Names = %v", names)
	}
}

// A caller that connects and sends nothing is refused after a short wait,
// not kept; one that takes its time within the wait is served.
func TestBrokerDoesNotWaitForARequest(t *testing.T) {
	b, work, _ := fixture(t, "sh ./ok.sh")
	script(t, work, "ok.sh", `sleep 1; echo ran`)
	conn, err := net.Dial("unix", b.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var f frame
	if err := json.NewDecoder(conn).Decode(&f); err != nil || !strings.Contains(f.Refused, "unreadable request") {
		t.Errorf("a silent caller: %+v, %v", f, err)
	}
	// The wait is for the request only: a command longer than it runs.
	var out bytes.Buffer
	if code, err := Run(b.Path(), []string{"sh", "./ok.sh"}, work, &out, &out); err != nil || code != 0 || out.String() != "ran\n" {
		t.Errorf("a command longer than the wait = %d, %v, %q", code, err, out.String())
	}
}

// An entry that does not run as it is: the broker starts the process its
// Command gives, with its own environment, and reports a place that could
// not be made ready.
func TestBrokerStartsAnEntryInItsPlace(t *testing.T) {
	b, work, _ := fixture(t, "sh ./ok.sh", "boxed", "broken")
	script(t, work, "ok.sh", `echo direct`)
	setCommand(b, func(entry Entry, cwd string) (*exec.Cmd, error) {
		switch entry.Asked[0] {
		case "boxed":
			cmd := exec.Command("/bin/sh", "-c", `echo "in a place, from $0, caller=${CALLER_ONLY:-none}"`, cwd)
			cmd.Env = []string{"CALLER_ONLY=leaked"}
			return cmd, nil
		case "broken":
			return nil, errors.New("the image does not build")
		}
		return nil, nil
	})
	for argv, want := range map[string]string{"boxed": "in a place, from " + work + ", caller=none\n", "sh ./ok.sh": "direct\n"} {
		var out bytes.Buffer
		if code, err := Run(b.Path(), strings.Fields(argv), work, &out, &out); err != nil || code != 0 || out.String() != want {
			t.Errorf("%s = %d, %v, %q; want %q", argv, code, err, out.String(), want)
		}
	}
	var out bytes.Buffer
	if code, err := Run(b.Path(), []string{"broken"}, work, &out, &out); err != nil || code != 127 || !strings.Contains(out.String(), "the image does not build") {
		t.Errorf("a place that cannot be made ready = %d, %v, %q", code, err, out.String())
	}
}
