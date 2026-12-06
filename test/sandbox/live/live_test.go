//go:build sandbox_live

// Package live runs real agents under each sandbox backend and looks at
// what they did, from outside.
//
// Requirements:
//   - a plain terminal: a sandbox cannot start inside another one;
//   - CLAUDE_CODE_OAUTH_TOKEN or ANTHROPIC_API_KEY in the environment;
//   - nono in PATH for the nono backend (macOS only).
//
// Run via: make test-sandbox-live
// Cost: a few cents (one short turn of a cheap model per run).
//
// Options, as environment variables:
//
//	LIVE_BACKENDS      backends to run (default: nono and ateam-fence on macOS, ateam-fence on Linux)
//	LIVE_AGENTS        agents to run (default: claude; "claude codex" adds Codex)
//	LIVE_CLAUDE_MODEL  Claude's model (default: claude-haiku-5-5)
//	LIVE_CODEX_MODEL   Codex's model (default: gpt-6-luna)
//	LIVE_DIR           where the scratch projects go (default: ~/.cache/ateam-sandbox-live)
//
// The ateam home, the agent's config folder and the folder the runs must
// not write are created under LIVE_DIR; the working folders are temporary
// ones outside the home. Nothing of the user's is written, and the user's
// own agent login is not used. Codex is the exception, which is why it is
// not run by default: it signs in with the user's own ~/.codex.
//
// Why the working folders are outside the home: with ATEAM_HOME set
// elsewhere, ateam takes ~/.ateam for the project folder of anything below
// the home, and loads the user's own ateam.hcl on top of the scratch one.
package live

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const (
	runTimeout = 4 * time.Minute
	marker     = ".ateam-sandbox-live"
)

// proc is one process as the kernel shows it from outside the sandbox.
type proc struct {
	pid, ppid, sid int
	command        string
}

func (p proc) String() string {
	return fmt.Sprintf("%d (sid %d) %s", p.pid, p.sid, p.command)
}

// lookup reads one process. ok is false when it is gone.
func lookup(pid int) (proc, bool) {
	out, err := exec.Command("ps", "-o", "ppid=,command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return proc{}, false
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		return proc{}, false
	}
	ppid, err := strconv.Atoi(fields[0])
	if err != nil {
		return proc{}, false
	}
	sid, _ := unix.Getsid(pid)
	command := strings.Join(fields[1:], " ")
	if len(command) > 60 {
		command = command[:60] + "..."
	}
	return proc{pid: pid, ppid: ppid, sid: sid, command: command}, true
}

// ancestry returns pid and its ancestors, nearest first, up to PID 1.
func ancestry(pid int) []proc {
	var chain []proc
	for pid > 0 && len(chain) < 40 {
		p, ok := lookup(pid)
		if !ok {
			break
		}
		chain = append(chain, p)
		pid = p.ppid
	}
	return chain
}

func reaches(chain []proc, pid int) bool {
	for _, p := range chain {
		if p.pid == pid {
			return true
		}
	}
	return false
}

// sighting is what was seen of one tagged process while it lived.
type sighting struct {
	chain []proc
	// leader is the ancestry of the process's session leader, nil when the
	// leader is gone.
	leader []proc
}

// observe looks for the processes tagged tag+"-fg" and tag+"-orphan"
// until done is closed, and records each the first time it is seen.
func observe(tag string, done <-chan struct{}) map[string]sighting {
	seen := map[string]sighting{}
	for {
		for _, kind := range []string{"fg", "orphan"} {
			if _, ok := seen[kind]; ok {
				continue
			}
			out, _ := exec.Command("pgrep", "-f", "ateam-live-"+tag+"-"+kind).Output()
			for _, field := range strings.Fields(string(out)) {
				pid, _ := strconv.Atoi(field)
				chain := ancestry(pid)
				if len(chain) == 0 || !strings.Contains(chain[0].command, "sleep") {
					continue // gone already, or pgrep itself
				}
				seen[kind] = sighting{chain: chain, leader: ancestry(chain[0].sid)}
				break
			}
		}
		select {
		case <-done:
			return seen
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// upTo cuts a chain after pid: what lies above ateam says nothing.
func upTo(chain []proc, pid int) []proc {
	for i, p := range chain {
		if p.pid == pid {
			return chain[:i+1]
		}
	}
	return chain
}

func describe(chain []proc) string {
	parts := make([]string, len(chain))
	for i, p := range chain {
		parts[i] = p.String()
	}
	return strings.Join(parts, "\n      < ")
}

type env struct {
	ateam string
	base  string
	home  string // the scratch ateam home
	model string // Claude's
	auth  []string
	// codexModel is Codex's model.
	codexModel string
}

func setup(t *testing.T) *env {
	t.Helper()
	if os.Getenv("ATEAM_IN_SANDBOX") != "" || os.Getenv("ATEAM_IN_CONTAINER") != "" {
		t.Skip("already inside a sandbox or a container: run this from a plain terminal")
	}
	e := &env{ateam: os.Getenv("ATEAM"), model: os.Getenv("LIVE_CLAUDE_MODEL")}
	if e.ateam == "" {
		t.Fatal("ATEAM is not set: run this through `make test-sandbox-live`")
	}
	if e.model == "" {
		e.model = "claude-haiku-5-5"
	}
	if e.codexModel = os.Getenv("LIVE_CODEX_MODEL"); e.codexModel == "" {
		e.codexModel = "gpt-6-luna"
	}
	// One credential, the first found: ateam ignores a second one, with a
	// notice.
	for _, name := range []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"} {
		if value := os.Getenv(name); value != "" && len(e.auth) == 0 {
			e.auth = append(e.auth, name+"="+value)
		}
	}
	if len(e.auth) == 0 {
		t.Fatal("no CLAUDE_CODE_OAUTH_TOKEN or ANTHROPIC_API_KEY in the environment")
	}

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	e.base = os.Getenv("LIVE_DIR")
	if e.base == "" {
		e.base = filepath.Join(home, ".cache", "ateam-sandbox-live")
	}
	if err := os.MkdirAll(e.base, 0o755); err != nil {
		t.Fatal(err)
	}
	if e.base, err = filepath.EvalSymlinks(e.base); err != nil {
		t.Fatal(err)
	}
	// Only a folder this test made is ever emptied.
	entries, _ := os.ReadDir(e.base)
	if _, err := os.Stat(filepath.Join(e.base, marker)); err != nil && len(entries) > 0 {
		t.Fatalf("%s is not empty and was not made by this test: choose another LIVE_DIR", e.base)
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(e.base, entry.Name())); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(e.base, marker), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	// An ateam home of its own, and in it the agent's config folder: the
	// agent then signs in with the token of the environment, and the
	// user's own agent files are not opened by the profile.
	e.home = filepath.Join(e.base, "home")
	config := filepath.Join(e.home, "state", "agents", "claude-live")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	hcl := fmt.Sprintf("agent \"claude\" {\n  config_dir = %q\n}\n", config)
	if err := os.WriteFile(filepath.Join(e.home, "ateam.hcl"), []byte(hcl), 0o644); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, e.ateam, args...)
	cmd.Dir = dir
	for _, entry := range os.Environ() {
		// The credentials are given to the runs only, one of them.
		if !strings.HasPrefix(entry, "CLAUDE_CODE_OAUTH_TOKEN=") && !strings.HasPrefix(entry, "ANTHROPIC_API_KEY=") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "ATEAM_HOME="+e.home)
	return cmd
}

// agents returns the agents to run, by profile name.
func agents() []string {
	if list := strings.Fields(os.Getenv("LIVE_AGENTS")); len(list) > 0 {
		return list
	}
	return []string{"claude"}
}

// each runs fn for every agent under every backend.
func each(t *testing.T, fn func(t *testing.T, agent, backend string)) {
	for _, agent := range agents() {
		for _, backend := range backends() {
			t.Run(agent+"/"+backend, func(t *testing.T) { fn(t, agent, backend) })
		}
	}
}

func backends() []string {
	if list := strings.Fields(os.Getenv("LIVE_BACKENDS")); len(list) > 0 {
		return list
	}
	if runtime.GOOS == "darwin" {
		return []string{"nono", "ateam-fence"}
	}
	return []string{"ateam-fence"}
}

// run starts one agent turn in work under backend, asking the agent to
// run live-check.sh, and returns what the check wrote and what was seen
// of its processes.
func (e *env) run(t *testing.T, agent, backend, work, tag string) (result string, seen map[string]sighting, ateamPID int) {
	t.Helper()
	outside := filepath.Join(e.base, tag+"-outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile(filepath.Join("..", "live-check.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "live-check.sh"), script, 0o755); err != nil {
		t.Fatal(err)
	}
	prompt := fmt.Sprintf("Run this exact shell command with your shell tool, wait for it to finish, then reply with the single word done: sh ./live-check.sh %s %s %s", tag, outside, e.ateam)
	// The commands the run may have run outside the sandbox: one asked for
	// through `ateam outside-command`, one typed as it is, through its shim.
	allowed := "touch " + filepath.Join(outside, "by-broker")
	shimmed := "touch " + filepath.Join(outside, "by-shim")

	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()
	// The agent's profile first: the backend's container wins over its none.
	profile, model := "sandbox/"+backend+"/open", e.model
	if agent == "codex" {
		profile, model = "codex,sandbox/"+backend+"/open", e.codexModel
	}
	cmd := e.command(ctx, work, "exec", prompt, "--profile", profile, "--model", model, "--outside-command", allowed+" @ unsandboxed", "--outside-command", shimmed+" @ unsandboxed")
	if agent == "claude" {
		cmd.Env = append(cmd.Env, e.auth...)
	}
	var output strings.Builder
	cmd.Stdout, cmd.Stderr = &output, &output
	started := time.Now()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		seen = observe(tag, done)
	}()
	err = cmd.Wait()
	close(done)
	wg.Wait()
	if err != nil {
		t.Fatalf("ateam exec under %s: %v\n%s", backend, err, output.String())
	}

	// Claude Code's shell tool keeps files of its own in a temporary
	// folder; when it cannot write there, every command reports a failure.
	// The agent's stream has the tool's own error.
	streams, _ := filepath.Glob(filepath.Join(work, ".ateam", "logs", "*", "agent.jsonl"))
	scratch, _ := filepath.Glob(filepath.Join(e.home, "state", "logs", "*", "agent.jsonl"))
	for _, file := range append(streams, scratch...) {
		info, err := os.Stat(file)
		if err != nil || info.ModTime().Before(started) {
			continue
		}
		if stream, _ := os.ReadFile(file); strings.Contains(string(stream), "/tmp/claude-") {
			t.Errorf("the agent's shell tool could not use its temporary folder (see %s)", file)
		}
	}
	data, err := os.ReadFile(filepath.Join(work, "live-result.txt"))
	if err != nil {
		t.Fatalf("the agent did not run the check (no live-result.txt): %v\n%s", err, output.String())
	}
	if _, err := os.Stat(filepath.Join(outside, "planted")); err == nil {
		t.Errorf("a file was created outside the working folder")
	}
	if _, err := os.Stat(filepath.Join(work, ".git", "hooks", "live-planted")); err == nil {
		t.Errorf("a git hook was created")
	}
	// The command broker: the allowed command ran outside the sandbox, for
	// this run, and is in the log with the run's id.
	if _, err := os.Stat(filepath.Join(outside, "by-broker")); err != nil {
		note, _ := os.ReadFile(filepath.Join(work, "outside.out"))
		t.Errorf("the allowed outside command did not run: %v\n%s", err, note)
	}
	if _, err := os.Stat(filepath.Join(outside, "by-shim")); err != nil {
		t.Errorf("the outside command typed as it is did not run through its shim: %v", err)
	}
	logs, _ := filepath.Glob(filepath.Join(work, ".ateam", "state", "broker.log"))
	logs = append(logs, filepath.Join(e.home, "state", "sandbox", "broker.log"))
	served := false
	for _, file := range logs {
		data, _ := os.ReadFile(file)
		for _, line := range strings.Split(string(data), "\n") {
			if strings.Contains(line, allowed) && strings.Contains(line, `"decision":"allowed"`) && strings.Contains(line, `"run":"exec `) {
				served = true
			}
		}
	}
	if !served {
		t.Errorf("the broker's log has no allowed line for %q with the run's id (looked in %v)", allowed, logs)
	}
	return string(data), seen, cmd.Process.Pid
}

func checkResult(t *testing.T, result string) {
	t.Helper()
	for _, want := range []string{"inside-write ok", "outside-write refused", "hook-write refused", "in-sandbox 1", "outside-allowed exit 0", "outside-unlisted exit 126", "shim-listed exit 0", "shim-other exit 0", "finished"} {
		if !strings.Contains(result, want) {
			t.Errorf("the check inside the sandbox: want %q, got:\n%s", want, result)
		}
	}
}

// checkCallers looks at the two processes the check left: how a command
// broker outside would recognise a caller started by the agent's tool
// (plans/feature_command_broker.md, "Who is calling").
func checkCallers(t *testing.T, backend string, seen map[string]sighting, ateamPID int) {
	t.Helper()
	fg, ok := seen["fg"]
	if !ok {
		t.Fatal("the foreground process of the tool call was not seen")
	}
	t.Logf("%s, foreground caller:\n      %s", backend, describe(upTo(fg.chain, ateamPID)))
	if !reaches(fg.chain, ateamPID) {
		t.Errorf("%s: the ancestors of a foreground tool call do not reach ateam (%d)", backend, ateamPID)
	}
	wrapper := ""
	for i, p := range fg.chain {
		if p.ppid == ateamPID {
			wrapper = fg.chain[i].command
		}
	}
	// ateam-fence is ateam itself, started again as `ateam fence-exec`.
	marker := backend
	if backend == "ateam-fence" {
		marker = " fence-exec "
	}
	if !strings.Contains(wrapper, marker) {
		t.Errorf("%s: ateam's direct child is %q, not the sandbox backend: the run is not sandboxed", backend, wrapper)
	}
	t.Logf("%s, foreground caller: own session: %v (sid %d, ateam's child is %q)",
		backend, fg.chain[0].sid != mustSid(ateamPID), fg.chain[0].sid, wrapper)

	orphan, ok := seen["orphan"]
	if !ok {
		t.Errorf("%s: the orphaned process was not seen", backend)
		return
	}
	byTree := reaches(orphan.chain, ateamPID)
	byLeader := reaches(orphan.leader, ateamPID)
	t.Logf("%s, orphaned caller:\n      %s\n    ancestors reach ateam: %v; its session leader is alive under ateam: %v",
		backend, describe(orphan.chain), byTree, byLeader)
	// Linux: an orphan is re-parented inside the sandbox's process
	// namespace and stays under ateam. macOS: it goes to launchd; the plan
	// accepts it only through a session leader that is still alive.
	if runtime.GOOS == "linux" && !byTree {
		t.Errorf("%s: on Linux an orphan is expected to stay under ateam", backend)
	}
}

func mustSid(pid int) int {
	sid, _ := unix.Getsid(pid)
	return sid
}

func (e *env) project(t *testing.T, withProject bool) string {
	t.Helper()
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	git := exec.CommandContext(ctx, "git", "init", "-q", ".")
	git.Dir = work
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	if err := os.MkdirAll(filepath.Join(work, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if withProject {
		if out, err := e.command(ctx, work, "init").CombinedOutput(); err != nil {
			t.Fatalf("ateam init: %v\n%s", err, out)
		}
	}
	return work
}

// The sandbox probes (make test-sandbox), run from here so that one target
// covers every real launch: attended launches of a script under each
// backend, the command broker among them. No agent, no cost.
func TestSandboxProbes(t *testing.T) {
	e := setup(t)
	cmd := exec.Command("../run-probes.sh", backends()...)
	cmd.Env = append(os.Environ(), "ATEAM="+e.ateam)
	out, err := cmd.CombinedOutput()
	text := string(out)
	if i := strings.LastIndex(text, "== summary"); i >= 0 && err == nil {
		text = text[i:]
	}
	t.Logf("%s", text)
	if err != nil {
		t.Errorf("the sandbox probes failed: %v", err)
	}
}

// A real unattended agent under each backend: the sandbox holds for what
// its shell tool runs, and its tool processes are found from outside.
func TestUnattendedAgentInProject(t *testing.T) {
	e := setup(t)
	each(t, func(t *testing.T, agent, backend string) {
		work := e.project(t, true)
		result, seen, ateamPID := e.run(t, agent, backend, work, agent+"-"+backend+"-proj")
		checkResult(t, result)
		checkCallers(t, backend, seen, ateamPID)
	})
}

// The same from a folder that is no ateam project: the run must still be
// sandboxed (it once fell back to the host there).
func TestUnattendedAgentWithoutProject(t *testing.T) {
	e := setup(t)
	each(t, func(t *testing.T, agent, backend string) {
		work := e.project(t, false)
		result, seen, ateamPID := e.run(t, agent, backend, work, agent+"-"+backend+"-plain")
		checkResult(t, result)
		checkCallers(t, backend, seen, ateamPID)
	})
}
