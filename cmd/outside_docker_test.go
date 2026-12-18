//go:build docker_integration

package cmd

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ateam/internal/broker"
	"github.com/ateam/internal/config"
	"github.com/ateam/internal/root"
	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/testenv"
)

// These tests need a Docker daemon: `make test-docker` runs them in
// Docker-in-Docker, where nothing touches the host.

// dockerProject makes a project with a small image and one file, and
// returns its environment.
func dockerProject(t *testing.T, name, hcl string) (*root.ResolvedEnv, *runtime.Config) {
	t.Helper()
	base := testenv.ShortTempDir(t, "dk")
	home := testHome(t, base)
	proj := filepath.Join(base, name)
	projectDir := filepath.Join(proj, ".ateam")
	for _, dir := range []string{filepath.Join(proj, "web"), projectDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for file, content := range map[string]string{
		filepath.Join(projectDir, "Dockerfile"): "FROM alpine:3.20\n",
		filepath.Join(projectDir, "ateam.hcl"):  hcl,
		filepath.Join(proj, "web", "hello.txt"): "hello\n",
	} {
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env := &root.ResolvedEnv{HomeDir: home, Layers: []string{home, projectDir}, ProjectDir: projectDir, WorkDir: proj, SourceDir: proj, Config: &config.Config{}}
	cfg, err := runtime.Load(env.Layers)
	if err != nil {
		t.Fatal(err)
	}
	return env, cfg
}

// runOutside starts what the broker would start for argv, asked from cwd,
// and returns its output.
func runOutsideEntry(t *testing.T, o *outsideBroker, argv []string, cwd string) (string, error) {
	t.Helper()
	entry, ok := o.list.Match(argv)
	if !ok {
		t.Fatalf("%v matches no entry", argv)
	}
	cmd, err := o.command(entry, cwd)
	if err != nil {
		return "", err
	}
	cmd.Env = broker.OutsideEnviron(os.Environ())
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	return out.String(), err
}

// A one-shot container: the project's image, the project read-only, the
// folder the command was asked from, and nothing of an agent's.
func TestOutsideCommandForRealInDockerRun(t *testing.T) {
	env, cfg := dockerProject(t, "outside-run", "")
	t.Cleanup(func() { _ = exec.Command("docker", "rmi", "-f", deriveDockerImageName(env.ProjectDir)).Run() })
	list, err := broker.ParseList([]string{"sh * @ docker"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	o, _, err := planOutsideBroker(cfg, env, list, env.HomeDir, env.ProjectDir, env.WorkDir, "p", currentLaunch{})
	if err != nil {
		t.Fatal(err)
	}
	if err := o.preparePlaces(); err != nil {
		t.Fatal(err)
	}
	web := filepath.Join(env.WorkDir, "web")
	out, err := runOutsideEntry(t, o, []string{"sh", "-c", "pwd && cat hello.txt && cat /etc/alpine-release"}, web)
	if err != nil || !strings.HasPrefix(out, "/workspace/web\nhello\n3.20") {
		t.Fatalf("in the container: %q, %v", out, err)
	}
	if out, err := runOutsideEntry(t, o, []string{"sh", "-c", "echo x > new.txt"}, web); err == nil {
		t.Errorf("the project must be read-only in the container: %q", out)
	}
	if _, err := os.Stat(filepath.Join(web, "new.txt")); err == nil {
		t.Error("the command wrote into the project")
	}
	out, err = runOutsideEntry(t, o, []string{"sh", "-c", "ls -d /.ateam-home /usr/local/bin/ateam /workspace/.ateam/ateam.hcl 2>&1; env"}, env.WorkDir)
	if err != nil {
		t.Fatalf("%q, %v", out, err)
	}
	if strings.Contains(out, "ATEAM_HOME") || !strings.Contains(out, "/.ateam-home: No such file") || !strings.Contains(out, "/usr/local/bin/ateam: No such file") {
		t.Errorf("the container has what is an agent's:\n%s", out)
	}
	// The exit code of the command comes back.
	if _, err := runOutsideEntry(t, o, []string{"sh", "-c", "exit 7"}, web); err == nil || !strings.Contains(err.Error(), "exit status 7") {
		t.Errorf("exit code: %v", err)
	}
	if _, err := o.command(list[0], filepath.Dir(env.WorkDir)); err == nil {
		t.Error("a folder outside the project must be refused")
	}
}

// A container that runs already (docker-exec): the command runs in it,
// in the folder it was asked from, with the mounts the container has.
func TestOutsideCommandForRealInDockerExec(t *testing.T) {
	const name = "ateam-outside-exec-test"
	env, cfg := dockerProject(t, "outside-exec", `
container "mine" {
  type             = "docker-exec"
  docker_container = "`+name+`"
}

profile "inbox" {
  container = "mine"
}
`)
	_ = exec.Command("docker", "rm", "-f", name).Run()
	start := exec.Command("docker", "run", "-d", "--rm", "--name", name, "-v", env.WorkDir+":/workspace", "-w", "/workspace", "alpine:3.20", "sleep", "300")
	if out, err := start.CombinedOutput(); err != nil {
		t.Fatalf("cannot start the container: %v\n%s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })

	list, err := broker.ParseList([]string{"sh * @ inbox"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	o, _, err := planOutsideBroker(cfg, env, list, env.HomeDir, env.ProjectDir, env.WorkDir, "p", currentLaunch{})
	if err != nil {
		t.Fatal(err)
	}
	if err := o.preparePlaces(); err != nil {
		t.Fatal(err)
	}
	web := filepath.Join(env.WorkDir, "web")
	out, err := runOutsideEntry(t, o, []string{"sh", "-c", "pwd && cat hello.txt && echo x > by-exec.txt"}, web)
	if err != nil || out != "/workspace/web\nhello\n" {
		t.Fatalf("in the running container: %q, %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(web, "by-exec.txt")); err != nil {
		t.Errorf("the container mounts the project writable, and the command did not write: %v", err)
	}
}
