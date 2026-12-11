package vm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ateam/internal/vmproxy/daemon"
	"github.com/ateam/internal/vmproxy/guest"
	"github.com/ateam/internal/vmproxy/proxy"
)

// HostInVM is this machine as a Lima VM's default network names it: the
// address a VM reaches its proxy at on macOS (on Linux: ProxyInVM).
const HostInVM = "192.168.5.2"

// Machines runs the VMs with their network held to their proxy.
type Machines struct {
	Lima *Lima
	// State is where ateam keeps what it writes for each VM, a folder a
	// VM: its proxy's config, policy and logs, its sandbox profile, the
	// record of its start, its Docker client config.
	State string
	// Self is the ateam executable, which a VM's proxy is a run of.
	Self string
	// GOOS is the system; "" for this one.
	GOOS string
	// UserDockerPlugins is the folder of the user's Docker plugins
	// (buildx), linked into a VM's Docker client config; "" for none.
	UserDockerPlugins string

	// startProxy starts a VM's proxy, detached, and returns its pid:
	// tests replace it.
	startProxy func(config string, log *os.File) (int, error)
	// waitListen waits for the proxy to listen: tests replace it.
	waitListen func(ctx context.Context, addr string) error
	// processArgs is the command line of a process: tests replace it.
	processArgs func(pid int) ([]string, error)
	// processAlive reports whether a process runs, and startKeeper
	// starts a VM's keeper, detached: tests replace them.
	processAlive func(pid int) bool
	startKeeper  func(name string, idle time.Duration, log *os.File) (int, error)
	// waitDocker waits for a VM's Docker to answer on its socket: tests
	// replace it.
	waitDocker func(ctx context.Context, socket string) error
}

// RunSpec is a VM to have running, and its network.
type RunSpec struct {
	UpSpec
	// Allow and Deny are the hosts the VM reaches and is refused. SetHosts
	// says they were given: without it a VM keeps the list it had.
	Allow, Deny []string
	SetHosts    bool
	// Open starts the VM with Lima's own network, not confined.
	Open bool
}

// Running is a VM that runs.
type Running struct {
	Instance
	Created  bool
	Confined bool
	// DockerHost reaches the VM's Docker daemon from this machine.
	DockerHost string
	// DockerConfig is a Docker client config folder that gives the
	// containers and builds of this VM its proxy; "" for an open VM.
	DockerConfig string
}

func (m *Machines) dir(name string) string { return filepath.Join(m.State, name) }

func (m *Machines) goos() string {
	if m.GOOS != "" {
		return m.GOOS
	}
	return hostOS
}

// Create returns the VM of spec as it is, made as a clone when it does
// not exist, and not started.
func (m *Machines) Create(ctx context.Context, spec UpSpec) (Instance, bool, error) {
	return m.Lima.ensure(ctx, spec)
}

// Up returns the VM of spec running, cloned when it does not exist and
// started when stopped, with its network held to its proxy unless
// spec.Open. A confined VM that cannot be shown to be confined is stopped
// and an error returned: it never runs with more network than asked.
func (m *Machines) Up(ctx context.Context, spec RunSpec) (Running, error) {
	inst, created, err := m.Lima.ensure(ctx, spec.UpSpec)
	if err != nil {
		return Running{}, err
	}
	run := Running{Instance: inst, Created: created, DockerHost: "unix://" + m.Lima.DockerSocket(inst.Name)}
	if spec.Open {
		if inst.Running() {
			if m.startedByUs(inst.Name) {
				return Running{}, fmt.Errorf("the VM %s runs confined: stop it to start it open (ateam vm stop %s)", inst.Name, inst.Name)
			}
			return run, nil
		}
		if err := m.Lima.Start(ctx, inst.Name); err != nil {
			return Running{}, err
		}
		_ = os.Remove(filepath.Join(m.dir(inst.Name), "started"))
		run.Instance, err = m.found(ctx, inst.Name)
		return run, err
	}
	switch {
	case m.goos() != "darwin" && m.goos() != "linux":
		return Running{}, fmt.Errorf("holding a VM's network to its proxy is built for macOS and Linux: on %s, start it with --open (its network is then Lima's own, not confined)", m.goos())
	case m.goos() == "linux" && inst.VMType != "qemu":
		return Running{}, fmt.Errorf("the VM %s runs on %q: on Linux ateam holds the network of a QEMU VM only (--open for Lima's own network, not confined)", inst.Name, inst.VMType)
	}
	run.Confined, run.DockerConfig = true, filepath.Join(m.dir(inst.Name), "docker")
	if inst.Running() {
		return run, m.reuse(inst, spec)
	}
	if err := m.startConfined(ctx, inst, spec); err != nil {
		return Running{}, err
	}
	run.Instance, err = m.found(ctx, inst.Name)
	return run, err
}

func (m *Machines) found(ctx context.Context, name string) (Instance, error) {
	inst, ok, err := m.Lima.Find(ctx, name)
	if err == nil && !ok {
		err = fmt.Errorf("the VM %q is gone after its start", name)
	}
	return inst, err
}

// startedByUs reports whether the VM runs on the host process ateam
// started confined: what its pid file names now is what it named then.
// A VM started another way (limactl start) runs unconfined.
func (m *Machines) startedByUs(name string) bool {
	then, err := os.ReadFile(filepath.Join(m.dir(name), "started"))
	if err != nil || len(bytes.TrimSpace(then)) == 0 {
		return false
	}
	now, err := os.ReadFile(filepath.Join(m.Lima.Dir(name), "ha.pid"))
	return err == nil && bytes.Equal(bytes.TrimSpace(then), bytes.TrimSpace(now))
}

// reuse checks a running VM is the one ateam started confined, with its
// proxy alive, and gives it the hosts of spec when it names some: the
// proxy reads its policy file again by itself.
func (m *Machines) reuse(inst Instance, spec RunSpec) error {
	dir := m.dir(inst.Name)
	if !m.startedByUs(inst.Name) {
		return fmt.Errorf("the VM %s runs, and not as ateam started it: its network is not confined. Stop it (ateam vm stop %s) and start it again, or use --open", inst.Name, inst.Name)
	}
	cfg, err := proxy.ReadConfig(filepath.Join(dir, "proxy.json"))
	if err != nil {
		return fmt.Errorf("the proxy of the VM %s: %w", inst.Name, err)
	}
	if pid, _ := readPID(filepath.Join(dir, "proxy.pid")); !daemon.Alive(pid) {
		return fmt.Errorf("the proxy of the VM %s no longer runs: the VM has no network. ateam vm stop %s, then start it again", inst.Name, inst.Name)
	}
	if !spec.SetHosts {
		return nil
	}
	_, err = WriteProxy(ProxySpec{Name: inst.Name, Dir: dir, Listen: cfg.Listen, Allow: spec.Allow, Deny: spec.Deny, Lifeline: cfg.Lifeline})
	return err
}

// confinement is what holds the network of a VM on this system.
type confinement struct {
	// proxy is the VM's proxy as the VM names it, HOST:PORT.
	proxy string
	// wrap and env are what limactl starts the VM under and with.
	wrap, env []string
}

// confine writes what holds the network of the VM to the proxy on
// proxyPort of this machine: on macOS the sandbox of Lima's host process,
// on Linux the program QEMU is started through.
func (m *Machines) confine(inst Instance, proxyPort int) (confinement, error) {
	dir, port := m.dir(inst.Name), strconv.Itoa(proxyPort)
	if m.goos() == "linux" {
		env, err := m.writeQEMUWrapper(dir, inst.Arch, net.JoinHostPort("127.0.0.1", port))
		return confinement{proxy: ProxyInVM, env: []string{env}}, err
	}
	profile := filepath.Join(dir, "sandbox.sb")
	err := writePrivate(profile, []byte(hostagentProfile(m.Lima.Dir(inst.Name), inst.SSHLocalPort, proxyPort)))
	return confinement{proxy: net.JoinHostPort(HostInVM, port), wrap: []string{sandboxExec, "-f", profile}}, err
}

// startConfined starts a stopped VM with its network held to a proxy
// started for it: the proxy first, then limactl with what lets the VM
// reach that proxy alone, then the VM told where its proxy is, then the
// check that it holds.
func (m *Machines) startConfined(ctx context.Context, inst Instance, spec RunSpec) error {
	name, dir := inst.Name, m.dir(inst.Name)
	if inst.SSHLocalPort == 0 {
		return fmt.Errorf("the VM %s has no fixed ssh port: it was not made by ateam (ateam vm rm %s, then up --from)", name, name)
	}
	listen, err := FreeLoopbackPort()
	if err != nil {
		return err
	}
	_, portText, _ := net.SplitHostPort(listen)
	proxyPort, _ := strconv.Atoi(portText)
	files, err := WriteProxy(ProxySpec{
		Name: name, Dir: dir, Listen: listen, Allow: spec.Allow, Deny: spec.Deny, KeepPolicy: !spec.SetHosts,
		Lifeline: filepath.Join(m.Lima.Dir(name), "ha.pid"),
	})
	if err != nil {
		return err
	}
	held, err := m.confine(inst, proxyPort)
	if err != nil {
		return err
	}
	// The proxy as the VM names it, password included.
	guestURL := strings.Replace(files.URL, "@"+listen, "@"+held.proxy, 1)

	// The VM is told its proxy in its own config, not through limactl's
	// environment: that one is limactl's too, on this machine. The URL
	// holds the proxy's password, and a command line is read by other
	// processes (ps): limactl is given a stand-in, which is then replaced
	// in the VM's config file.
	env := map[string]string{
		"HTTP_PROXY": proxyStandIn, "HTTPS_PROXY": proxyStandIn, "http_proxy": proxyStandIn, "https_proxy": proxyStandIn,
		"NO_PROXY": "localhost,127.0.0.1", "no_proxy": "localhost,127.0.0.1",
	}
	envJSON, _ := json.Marshal(env)
	if err := m.Lima.Edit(ctx, name,
		".propagateProxyEnv = false", ".env = "+string(envJSON),
		// Names resolve in the proxy. Lima's own resolver for the VM would
		// have its host process listen on this machine and ask its DNS:
		// the macOS sandbox refuses both, and Lima does not start without
		// them.
		".hostResolver.enabled = false", `.dns = ["127.0.0.1"]`,
		// No port of the VM is published on this machine: Lima forwards
		// the ports a guest listens on by itself otherwise. Its socket
		// forwards (Docker's) stay.
		`.portForwards = ([(.portForwards // [])[] | select(.guestSocket != null)] + `+ignoreGuestPorts+`)`,
	); err != nil {
		return err
	}
	if err := m.Lima.replaceInConfig(name, proxyStandIn, guestURL); err != nil {
		return err
	}

	_ = os.Remove(filepath.Join(dir, "started"))

	proxyPID, err := m.launchProxy(ctx, files.Config, filepath.Join(LogDir(dir), "proxy.log"), listen)
	if err != nil {
		return err
	}
	if err := writePrivate(filepath.Join(dir, "proxy.pid"), []byte(strconv.Itoa(proxyPID)+"\n")); err != nil {
		return err
	}
	fail := func(err error) error {
		// Whatever went wrong, no VM is left running half confined.
		_ = m.Lima.Stop(context.WithoutCancel(ctx), name)
		_ = daemon.Signal(proxyPID, 15)
		return err
	}
	if err := m.Lima.startUnder(ctx, name, held.wrap, held.env); err != nil {
		return fail(err)
	}
	pid, err := os.ReadFile(filepath.Join(m.Lima.Dir(name), "ha.pid"))
	if err != nil {
		return fail(fmt.Errorf("the VM %s started and Lima's host process cannot be named: %w", name, err))
	}
	if err := writePrivate(filepath.Join(dir, "started"), pid); err != nil {
		return fail(err)
	}
	transparent, err := m.setupTransparent(ctx, name, guestURL)
	if err != nil {
		return fail(err)
	}
	if err := m.setupGuest(ctx, name, guestURL); err != nil {
		return fail(err)
	}
	if err := m.writeDockerConfig(name, guestURL, transparent); err != nil {
		return fail(err)
	}
	if err := m.selfCheck(ctx, name, transparent); err != nil {
		return fail(err)
	}
	if err := m.keepAgain(name); err != nil {
		return fail(err)
	}
	return nil
}

// ignoreGuestPorts are Lima port-forward rules that forward no TCP or UDP
// port of the guest, on any of its addresses.
const ignoreGuestPorts = `[` +
	`{"guestIP":"127.0.0.1","guestPortRange":[1,65535],"proto":"any","ignore":true},` +
	`{"guestIP":"0.0.0.0","guestPortRange":[1,65535],"proto":"any","ignore":true},` +
	`{"guestIP":"::","guestPortRange":[1,65535],"proto":"any","ignore":true}]`

// StartProxy starts a proxy whose files were written (WriteProxy),
// detached, and returns its pid once it listens with its child confined.
func (m *Machines) StartProxy(ctx context.Context, files ProxyFiles, listen string) (int, error) {
	return m.launchProxy(ctx, files.Config, filepath.Join(filepath.Dir(files.Log), "proxy.log"), listen)
}

// StopProxy ends a proxy by its pid.
func StopProxy(pid int) {
	if daemon.Alive(pid) {
		_ = daemon.Signal(pid, 15)
	}
}

// launchProxy starts the proxy of a VM, detached, and waits for it to
// listen.
func (m *Machines) launchProxy(ctx context.Context, config, logPath, listen string) (int, error) {
	log, err := proxy.OpenLog(logPath)
	if err != nil {
		return 0, err
	}
	defer log.Close()
	// What the last proxy of this VM said of its child is not this one's.
	_ = os.Remove(proxy.ConfinedFile(config))
	start, check := m.startProxy, func() error { return nil }
	if start == nil {
		check = func() error { return proxyChildConfined(config) }
		start = func(config string, log *os.File) (int, error) {
			return daemon.Detach(daemon.Cmd{Path: m.Self, Args: []string{ProxyCommand, "-config", config}, Out: log})
		}
	}
	pid, err := start(config, log)
	if err != nil {
		return 0, fmt.Errorf("the VM's proxy: %w", err)
	}
	wait := m.waitListen
	if wait == nil {
		wait = waitListening
	}
	if err := wait(ctx, listen); err != nil {
		_ = daemon.Signal(pid, 15)
		return 0, fmt.Errorf("the VM's proxy did not start (see %s): %w", logPath, err)
	}
	if err := check(); err != nil {
		_ = daemon.Signal(pid, 15)
		return 0, fmt.Errorf("the VM's proxy (see %s): %w", logPath, err)
	}
	return pid, nil
}

// proxyChildConfined refuses a proxy whose child, the process that reads
// the VM's traffic, runs with the access of the user: the proxy itself
// goes on in that case, and says so in the file beside its config.
func proxyChildConfined(config string) error {
	path := proxy.ConfinedFile(config)
	var data []byte
	var err error
	for range 30 {
		if data, err = os.ReadFile(path); err == nil && len(data) > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		return fmt.Errorf("it did not say how its child is confined: %w", err)
	}
	line, _, _ := strings.Cut(string(data), "\n")
	c, err := proxy.ParseConfinement(line)
	if err != nil {
		return fmt.Errorf("how its child is confined: %q: %w", line, err)
	}
	if c.Level == proxy.ConfinedNone {
		hint := ""
		if c.Why == proxy.WhyUnsupported {
			hint = ". On Linux this is an ateam built with cgo: build it with CGO_ENABLED=0 (make build does)"
		}
		return fmt.Errorf("its child is not confined (%s): the process that reads the VM's traffic would run with your access%s", c, hint)
	}
	return nil
}

// ProxyCommand is the hidden ateam command that runs a VM's proxy.
const ProxyCommand = "_vm-proxy"

// waitListening waits for something to listen on addr.
func waitListening(ctx context.Context, addr string) error {
	deadline := time.Now().Add(10 * time.Second)
	for {
		c, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", addr)
		if err == nil {
			_ = c.Close()
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// transparentScript is where the guest's side of transparent mode is put
// in a VM, at each start.
const transparentScript = "/usr/local/lib/ateam/transparent.sh"

// setupTransparent starts transparent mode in a VM: every name resolves
// to one stand-in address there, and what connects to it is carried to
// the VM's proxy, which reads the host in the connection's first bytes
// and judges it like any other. A tool that is told no proxy (a
// container, a build step) then works, and is held to the same list.
// It is DevVM's (internal/vmproxy/guest), given the proxy's URL on its
// input. It is no boundary: the VM is held to its proxy from outside.
//
// False without an error: an image that lacks its programs (dnsmasq,
// socat, nft), made before ateam installed them. Tools in it must be told
// the proxy.
func (m *Machines) setupTransparent(ctx context.Context, name, guestURL string) (bool, error) {
	if _, err := m.Lima.Shell(ctx, name, bytes.NewReader(guest.Transparent), "sudo", "sh", "-c",
		"mkdir -p "+filepath.Dir(transparentScript)+" && cat > "+transparentScript); err != nil {
		return false, fmt.Errorf("transparent mode in the VM %s: %w", name, err)
	}
	out, err := m.Lima.Shell(ctx, name, strings.NewReader(guestURL+"\n"), "sudo", "sh", "-c",
		"bash "+transparentScript+" setup "+proxy.SentinelAddr+" "+proxy.TransparentHost+
			`; rc=$?; if [ "$rc" = 3 ]; then echo no-programs; exit 0; fi; exit "$rc"`)
	if err != nil {
		return false, fmt.Errorf("transparent mode in the VM %s: %w", name, err)
	}
	return !strings.Contains(string(out), "no-programs"), nil
}

// setupGuest tells Docker's daemon in the VM its proxy: it reads no
// /etc/environment, where Lima put the VM's own. A VM without Docker is
// left as it is.
func (m *Machines) setupGuest(ctx context.Context, name, guestURL string) error {
	dropIn := "[Service]\nEnvironment=HTTP_PROXY=" + guestURL + " HTTPS_PROXY=" + guestURL + " NO_PROXY=localhost,127.0.0.1\n"
	script := `command -v dockerd >/dev/null 2>&1 || exit 0
mkdir -p /etc/systemd/system/docker.service.d
cat > /etc/systemd/system/docker.service.d/ateam-proxy.conf
systemctl daemon-reload
systemctl restart docker
echo has-docker`
	out, err := m.Lima.Shell(ctx, name, strings.NewReader(dropIn), "sudo", "sh", "-c", script)
	if err != nil {
		return fmt.Errorf("telling Docker in the VM %s its proxy: %w", name, err)
	}
	if !strings.Contains(string(out), "has-docker") {
		return nil
	}
	// A start returns when Docker answers on this machine: Lima forwards
	// the socket a moment after the VM is ready, and the daemon was just
	// started again.
	wait := m.waitDocker
	if wait == nil {
		wait = waitDockerAnswers
	}
	if err := wait(ctx, m.Lima.DockerSocket(name)); err != nil {
		return fmt.Errorf("the Docker of the VM %s does not answer on %s: %w", name, m.Lima.DockerSocket(name), err)
	}
	return nil
}

// waitDockerAnswers waits for a Docker daemon to answer a ping on its
// socket.
func waitDockerAnswers(ctx context.Context, socket string) error {
	deadline := time.Now().Add(60 * time.Second)
	for {
		err := pingDocker(ctx, socket)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func pingDocker(ctx context.Context, socket string) error {
	conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write([]byte("GET /_ping HTTP/1.0\r\nHost: docker\r\n\r\n")); err != nil {
		return err
	}
	status := make([]byte, 12)
	if _, err := io.ReadFull(conn, status); err != nil {
		return err
	}
	if string(status[9:]) != "200" {
		return fmt.Errorf("it answered %q", status)
	}
	return nil
}

// writeDockerConfig writes the Docker client config of a VM: the docker
// command gives the proxies it names to every container and build step
// it starts, so a Makefile or a Dockerfile needs no change. The user's
// plugins (buildx) are linked in.
func (m *Machines) writeDockerConfig(name, guestURL string, transparent bool) error {
	dir := filepath.Join(m.dir(name), "docker")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// With transparent mode the containers need no setting, and the
	// client's config holds no proxy and no password.
	cfg := map[string]any{}
	if !transparent {
		cfg["proxies"] = map[string]any{"default": map[string]string{
			"httpProxy": guestURL, "httpsProxy": guestURL, "noProxy": "localhost,127.0.0.1",
		}}
	}
	data, _ := json.MarshalIndent(cfg, "", "  ")
	if err := writePrivate(filepath.Join(dir, "config.json"), append(data, '\n')); err != nil {
		return err
	}
	if m.UserDockerPlugins == "" {
		return nil
	}
	link := filepath.Join(dir, "cli-plugins")
	if got, err := os.Readlink(link); err == nil && got == m.UserDockerPlugins {
		return nil
	}
	_ = os.Remove(link)
	return os.Symlink(m.UserDockerPlugins, link)
}

// proxyStandIn is written where the VM's proxy URL goes while limactl
// edits a VM's config, and replaced by the URL in the file after.
const proxyStandIn = "http://ateam:stand-in@proxy.invalid:3128"

// guestProxyEnv starts a shell command run in a VM: it gives the command
// the proxy variables the VM was told (Lima writes them to
// /etc/environment), when the session did not have them already.
const guestProxyEnv = `[ -n "${HTTP_PROXY:-}" ] || { set -a; . /etc/environment; set +a; }; `

// SelfCheckHost is a name no allow list holds: the proxy must refuse it.
// The check of each start asks for it, which a VM's log then shows.
const SelfCheckHost = "ateam-self-check.invalid"

// selfCheck shows, from inside the VM, that its network is held: a
// connection that skips the proxy fails, and the proxy answers and
// refuses a host that is on no list.
func (m *Machines) selfCheck(ctx context.Context, name string, transparent bool) error {
	if m.goos() == "linux" {
		if err := m.checkQEMURestricted(name); err != nil {
			return fmt.Errorf("%w. It was stopped", err)
		}
	}
	// By number: a connection that names no host cannot be the proxy's.
	// And by a name on no list: with transparent mode a name does reach
	// the proxy, which must refuse this one (-f: a refusal is a failure).
	direct, err := m.Lima.Shell(ctx, name, nil, "sh", "-c",
		`if curl -sf -m 5 --noproxy '*' -o /dev/null http://1.1.1.1/ || curl -sf -m 5 --noproxy '*' -o /dev/null http://`+SelfCheckHost+`/; then echo REACHED; else echo held; fi`)
	if err != nil {
		return fmt.Errorf("checking the VM %s is confined: %w", name, err)
	}
	if !strings.Contains(string(direct), "held") {
		return fmt.Errorf("the VM %s is NOT confined: it reached the internet without its proxy. It was stopped", name)
	}
	// The proxy as the VM itself was told it: its URL is not written on
	// a command line of this machine.
	code, err := m.Lima.Shell(ctx, name, nil, "sh", "-c", guestProxyEnv+
		`curl -s -m 8 -o /dev/null -w '%{http_code}' -x "$HTTP_PROXY" http://`+SelfCheckHost+`/`)
	if err != nil || strings.TrimSpace(string(code)) != "403" {
		return fmt.Errorf("the VM %s does not reach its proxy as expected (got %q, want 403 for a host on no list): %w. It was stopped", name, strings.TrimSpace(string(code)), errors.Join(err))
	}
	if !transparent {
		return nil
	}
	// Transparent mode, in its two halves. A name resolves to the
	// stand-in address: asked for a name that is no special one (the
	// VM's resolver answers ".invalid" itself, with no server asked).
	// And a connection to that address is carried to the proxy, which
	// refuses the host it names: the same 403, for a tool told no proxy.
	code, err = m.Lima.Shell(ctx, name, nil, "sh", "-c",
		`a=$(getent ahostsv4 `+transparentCheckName+` | awk 'NR==1 {print $1}'); `+
			`[ "$a" = `+proxy.SentinelAddr+` ] || { echo "names resolve to '$a'"; exit 0; }; `+
			`curl -s -m 8 --noproxy '*' -o /dev/null -w '%{http_code}' -H 'Host: `+SelfCheckHost+`' http://`+proxy.SentinelAddr+`/`)
	if err != nil || strings.TrimSpace(string(code)) != "403" {
		return fmt.Errorf("in the VM %s a tool that is told no proxy does not reach the proxy (got %q; want names to resolve to %s and a 403 for a host on no list): %w. It was stopped", name, strings.TrimSpace(string(code)), proxy.SentinelAddr, errors.Join(err))
	}
	return nil
}

// transparentCheckName is a name the start check resolves in a VM, and
// never connects to: with transparent mode every name gets the stand-in
// address.
const transparentCheckName = "resolve-check.ateam.example.com"

// Stop stops a VM; its proxy ends with it. A VM that does not run is left
// as it is.
func (m *Machines) Stop(ctx context.Context, name string) error {
	inst, found, err := m.Lima.Find(ctx, name)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("no VM named %q (ateam vm ls)", name)
	}
	if inst.Status != "Stopped" {
		err = m.Lima.Stop(ctx, name)
	}
	if pid, perr := readPID(filepath.Join(m.dir(name), "proxy.pid")); perr == nil && daemon.Alive(pid) {
		_ = daemon.Signal(pid, 15)
	}
	m.stopKeeper(name)
	_ = os.Remove(filepath.Join(m.dir(name), "started"))
	return err
}

// SetMounts gives a VM other mounts than it has: stopped when it runs,
// its config changed, and left stopped. Its disk stays as it is.
func (m *Machines) SetMounts(ctx context.Context, name string, mounts []Mount) error {
	if err := m.Stop(ctx, name); err != nil {
		return err
	}
	return m.Lima.SetMounts(ctx, name, mounts)
}

// Remove removes a VM, its disk and what ateam kept for it.
func (m *Machines) Remove(ctx context.Context, name string) error {
	if pid, perr := readPID(filepath.Join(m.dir(name), "proxy.pid")); perr == nil && daemon.Alive(pid) {
		_ = daemon.Signal(pid, 15)
	}
	m.stopKeeper(name)
	if err := m.Lima.Delete(ctx, name); err != nil {
		return err
	}
	return os.RemoveAll(m.dir(name))
}

func readPID(path string) (int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(b)))
}
