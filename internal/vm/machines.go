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
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ateam/internal/vmproxy/daemon"
	"github.com/ateam/internal/vmproxy/guest"
	"github.com/ateam/internal/vmproxy/proxy"
)

// Machines runs the VMs with their network held to their proxy.
type Machines struct {
	// Driver is the VM technology.
	Driver Driver
	// State is where ateam keeps what it writes for each VM, a folder a
	// VM: its proxy's config, policy and logs, its sandbox profile, the
	// record of its start, its Docker client config.
	State string
	// Self is the ateam executable, which a VM's proxy is a run of.
	Self string
	// Upstream is the proxy this machine is behind (EnvUpstream), which
	// the VMs' proxies send what they allow through. nil: none.
	Upstream *proxy.Upstream
	// UserDockerPlugins is the folder of the user's Docker plugins
	// (buildx), linked into a VM's Docker client config; "" for none.
	UserDockerPlugins string

	// startProxy starts a VM's proxy, detached, and returns its pid:
	// tests replace it.
	startProxy func(config string, log *os.File) (int, error)
	// waitListen waits for the proxy to listen: tests replace it.
	waitListen func(ctx context.Context, addr string) error
	// processAlive reports whether a process runs, and startKeeper
	// starts a VM's keeper, detached: tests replace them.
	processAlive func(pid int) bool
	startKeeper  func(name string, idle time.Duration, log *os.File) (int, error)
	// waitDocker waits for a VM's Docker to answer on its socket: tests
	// replace it.
	waitDocker func(ctx context.Context, socket string) error
	// readPort connects to a port of this machine's 127.0.0.1 and
	// returns the first bytes it is sent: tests replace it.
	readPort func(ctx context.Context, port int) (string, error)
}

// RunSpec is a VM to have running, and its network.
type RunSpec struct {
	UpSpec
	// Allow and Deny are the hosts the VM reaches and is refused. SetHosts
	// says they were given: without it a VM keeps the list it had.
	Allow, Deny []string
	SetHosts    bool
	// Ports are the ports of the VM published on this machine's
	// 127.0.0.1. SetPorts says they were given: without it a VM keeps
	// the ports it had.
	Ports    []Port
	SetPorts bool
	// Open starts the VM with the driver's own network, not confined.
	Open bool
	// Build says the start is the one an image is built by.
	Build bool
}

// Running is a VM that runs.
type Running struct {
	Instance
	Created  bool
	Confined bool
	// NoRelay: this call started the VM, and it has no relay (its image
	// lacks the programs of transparent mode): its tools are told the
	// proxy with its password, which a browser drops.
	NoRelay bool
	// OtherUpstream: the VM ran already, and its proxy was started with
	// another upstream than Machines.Upstream, which it keeps.
	OtherUpstream bool
	// DockerHost reaches the VM's Docker daemon from this machine.
	DockerHost string
	// DockerConfig is a Docker client config folder that gives the
	// containers and builds of this VM its proxy; "" for an open VM.
	DockerConfig string
}

// Dir is ateam's folder for a VM.
func (m *Machines) Dir(name string) string { return filepath.Join(m.State, name) }

// DockerConfig is the Docker client config folder ateam writes for a VM.
func (m *Machines) DockerConfig(name string) string { return filepath.Join(m.Dir(name), "docker") }

// startedFile records the host process a VM was started confined on.
func (m *Machines) startedFile(name string) string { return filepath.Join(m.Dir(name), "started") }

// portsFile records the ports of a VM published on this machine.
func (m *Machines) portsFile(name string) string { return filepath.Join(m.Dir(name), "ports") }

// Ports are the ports of a VM published on this machine, as its last
// confined start set them. A clone has none until it is given some: they
// are ateam's record, not part of the VM.
func (m *Machines) Ports(name string) []Port {
	data, err := os.ReadFile(m.portsFile(name))
	if err != nil {
		return nil
	}
	var ports []Port
	for line := range strings.Lines(string(data)) {
		var p Port
		if _, err := fmt.Sscanf(strings.TrimSpace(line), "%d:%d", &p.Host, &p.Guest); err == nil {
			ports = append(ports, p)
		}
	}
	return ports
}

func (m *Machines) writePorts(name string, ports []Port) error {
	var b strings.Builder
	for _, p := range ports {
		fmt.Fprintf(&b, "%d:%d\n", p.Host, p.Guest)
	}
	return WritePrivate(m.portsFile(name), []byte(b.String()))
}

// portsFree refuses ports of this machine that something listens on
// already: Lima would log that it cannot listen there, and start the VM
// all the same.
func portsFree(name string, ports []Port) error {
	for _, p := range ports {
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p.Host)))
		if err != nil {
			return fmt.Errorf("the port %d of this machine, which the VM %s publishes its port %d on, is taken (%w): the VM is not started. End what uses it, or write another port (ports = [\"OTHER:%d\"])", p.Host, name, p.Guest, err, p.Guest)
		}
		_ = l.Close()
	}
	return nil
}

// stopProxy ends the proxy of a VM, when one runs.
func (m *Machines) stopProxy(name string) {
	if pid, err := ReadPID(filepath.Join(m.Dir(name), "proxy.pid")); err == nil {
		StopProxy(pid)
	}
	m.forgetUpstream(name)
}

// forgetUpstream takes the upstream out of the config of a VM's proxy that
// has ended: its URL may hold a company's password, and each start writes
// the one of its own environment.
func (m *Machines) forgetUpstream(name string) {
	path := filepath.Join(m.Dir(name), "proxy.json")
	cfg, err := proxy.ReadConfig(path)
	if err != nil || cfg.Upstream == nil {
		return
	}
	cfg.Upstream = nil
	_ = WritePrivate(path, cfg.Encode())
}

// Up returns the VM of spec running, cloned when it does not exist and
// started when stopped, with its network held to its proxy unless
// spec.Open. A confined VM that cannot be shown to be confined is stopped
// and an error returned: it never runs with more network than asked.
func (m *Machines) Up(ctx context.Context, spec RunSpec) (Running, error) {
	spec.Ports = AutoPorts(spec.Name, spec.Ports)
	inst, created, err := m.Create(ctx, spec.UpSpec)
	if err != nil {
		return Running{}, err
	}
	run := Running{Instance: inst, Created: created, DockerHost: "unix://" + m.Driver.DockerSocket(inst.Name)}
	if spec.Open {
		if inst.Running() {
			if m.startedByUs(inst.Name) {
				return Running{}, fmt.Errorf("the VM %s runs confined: stop it to start it open (ateam vm stop %s)", inst.Name, inst.Name)
			}
			return run, nil
		}
		if _, err := m.Driver.Start(ctx, inst, nil); err != nil {
			return Running{}, err
		}
		_ = os.Remove(m.startedFile(inst.Name))
		run.Instance, err = m.found(ctx, inst.Name)
		return run, err
	}
	if err := m.Driver.CanHold(inst); err != nil {
		return Running{}, err
	}
	run.Confined, run.DockerConfig = true, m.DockerConfig(inst.Name)
	if inst.Running() {
		run.OtherUpstream, err = m.reuse(inst, spec)
		return run, err
	}
	relay, err := m.startConfined(ctx, inst, spec)
	if err != nil {
		return Running{}, err
	}
	run.NoRelay = !relay
	run.Instance, err = m.found(ctx, inst.Name)
	return run, err
}

// Find returns the VM of that name, and whether there is one.
func (m *Machines) Find(ctx context.Context, name string) (Instance, bool, error) {
	list, err := m.Driver.List(ctx)
	if err != nil {
		return Instance{}, false, err
	}
	for _, inst := range list {
		if inst.Name == name {
			return inst, true, nil
		}
	}
	return Instance{}, false, nil
}

func (m *Machines) found(ctx context.Context, name string) (Instance, error) {
	inst, ok, err := m.Find(ctx, name)
	if err == nil && !ok {
		err = fmt.Errorf("the VM %q is gone after its start", name)
	}
	return inst, err
}

// startedByUs reports whether the VM runs on the host process ateam
// started confined: what its pid file names now is what it named then.
// A VM started another way (the driver's own command) runs unconfined.
func (m *Machines) startedByUs(name string) bool {
	then, err := os.ReadFile(m.startedFile(name))
	if err != nil || len(bytes.TrimSpace(then)) == 0 {
		return false
	}
	now, err := os.ReadFile(m.Driver.PIDFile(name))
	return err == nil && bytes.Equal(bytes.TrimSpace(then), bytes.TrimSpace(now))
}

// reuse checks a running VM is the one ateam started confined, with its
// proxy alive, and gives it the hosts of spec when it names some: the
// proxy reads its policy file again by itself. Its upstream it reads at its
// start alone: the config keeps that one, and otherUpstream says it is not
// m.Upstream.
func (m *Machines) reuse(inst Instance, spec RunSpec) (otherUpstream bool, err error) {
	dir := m.Dir(inst.Name)
	if !m.startedByUs(inst.Name) {
		return false, fmt.Errorf("the VM %s runs, and not as ateam started it: its network is not confined. Stop it (ateam vm stop %s) and start it again, or use --open", inst.Name, inst.Name)
	}
	cfg, err := proxy.ReadConfig(filepath.Join(dir, "proxy.json"))
	if err != nil {
		return false, fmt.Errorf("the proxy of the VM %s: %w", inst.Name, err)
	}
	if pid, _ := ReadPID(filepath.Join(dir, "proxy.pid")); !daemon.Alive(pid) {
		return false, fmt.Errorf("the proxy of the VM %s no longer runs: the VM has no network. ateam vm stop %s, then start it again", inst.Name, inst.Name)
	}
	if had := m.Ports(inst.Name); spec.SetPorts && !SamePorts(had, spec.Ports) {
		return false, fmt.Errorf("the VM %s runs, and publishes other ports on this machine (%s) than asked (%s): ports are set at a start. ateam vm stop %s, then start it again", inst.Name, PortsText(had), PortsText(spec.Ports), inst.Name)
	}
	otherUpstream = !sameUpstream(cfg.Upstream, m.Upstream)
	if !spec.SetHosts {
		return otherUpstream, nil
	}
	_, err = WriteProxy(ProxySpec{Name: inst.Name, Dir: dir, Listen: cfg.Listen, Allow: spec.Allow, Deny: spec.Deny, Lifeline: cfg.Lifeline, Upstream: cfg.Upstream})
	return otherUpstream, err
}

func sameUpstream(a, b *proxy.Upstream) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// startConfined starts a stopped VM with its network held to a proxy
// started for it: the proxy first, then the driver's start, which lets
// the VM reach that proxy alone and tells it where its proxy is, then the
// setup in the guest, then the check that it holds. It reports whether
// the VM has a relay (setupRelay).
func (m *Machines) startConfined(ctx context.Context, inst Instance, spec RunSpec) (relay bool, err error) {
	name, dir := inst.Name, m.Dir(inst.Name)
	ports := spec.Ports
	if !spec.SetPorts {
		ports = m.Ports(name)
	}
	// Before anything is started: a VM is not left half started.
	if slices.ContainsFunc(ports, func(p Port) bool { return p.Guest == RelayPort }) {
		return false, fmt.Errorf("the port %d of the VM %s is its relay, a proxy that asks no password: it is not published on this machine, where anything could then use the VM's hosts", RelayPort, name)
	}
	if err := portsFree(name, ports); err != nil {
		return false, err
	}
	listen, err := FreeLoopbackPort()
	if err != nil {
		return false, err
	}
	files, err := WriteProxy(ProxySpec{
		Name: name, Dir: dir, Listen: listen, Allow: spec.Allow, Deny: spec.Deny, KeepPolicy: !spec.SetHosts,
		Lifeline: m.Driver.PIDFile(name), Upstream: m.Upstream,
	})
	if err != nil {
		return false, err
	}
	_ = os.Remove(m.startedFile(name))
	if err := m.writePorts(name, ports); err != nil {
		m.forgetUpstream(name)
		return false, err
	}

	proxyPID, err := m.launchProxy(ctx, files.Config, filepath.Join(LogDir(dir), "proxy.log"), listen)
	if err != nil {
		m.forgetUpstream(name)
		return false, err
	}
	if err := WritePrivate(filepath.Join(dir, "proxy.pid"), []byte(strconv.Itoa(proxyPID)+"\n")); err != nil {
		// No record of the proxy: nothing would end it later.
		_ = daemon.Signal(proxyPID, 15)
		m.forgetUpstream(name)
		return false, err
	}
	fail := func(err error) (bool, error) {
		// Whatever went wrong, no VM is left running half confined.
		_ = m.Driver.Stop(context.WithoutCancel(ctx), name)
		_ = daemon.Signal(proxyPID, 15)
		m.forgetUpstream(name)
		return false, err
	}
	hold := Hold{Listen: listen, URL: files.URL, StateDir: dir, Build: spec.Build, Ports: ports}
	facts, err := m.Driver.Start(ctx, inst, &hold)
	if err != nil {
		return fail(err)
	}
	// The proxy as the VM names it, password included.
	guestURL := hold.URLFor(facts.ProxyInVM)
	pid, err := os.ReadFile(m.Driver.PIDFile(name))
	if err != nil {
		return fail(fmt.Errorf("the VM %s started and its host process cannot be named: %w", name, err))
	}
	if err := WritePrivate(m.startedFile(name), pid); err != nil {
		return fail(err)
	}
	transparent, err := m.setupTransparent(ctx, name, guestURL)
	if err != nil {
		return fail(err)
	}
	if transparent {
		if err := m.setupRelay(ctx, name); err != nil {
			return fail(err)
		}
	}
	if !spec.Build {
		if err := m.remountWritable(ctx, name); err != nil {
			return fail(err)
		}
	}
	if err := m.setupGuest(ctx, name, guestURL, !spec.Build); err != nil {
		return fail(err)
	}
	if err := m.writeDockerConfig(name, guestURL, transparent); err != nil {
		return fail(err)
	}
	if err := m.selfCheck(ctx, name, transparent); err != nil {
		return fail(err)
	}
	if err := m.checkPorts(ctx, name, ports); err != nil {
		return fail(err)
	}
	if err := m.keepAgain(name); err != nil {
		return fail(err)
	}
	return transparent, nil
}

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
// the proxy, password included: it has no relay either (setupRelay).
func (m *Machines) setupTransparent(ctx context.Context, name, guestURL string) (bool, error) {
	if _, err := m.Driver.Exec(ctx, name, bytes.NewReader(guest.Transparent), "sudo", "sh", "-c",
		"mkdir -p "+filepath.Dir(transparentScript)+" && cat > "+transparentScript); err != nil {
		return false, fmt.Errorf("transparent mode in the VM %s: %w", name, err)
	}
	out, err := m.Driver.Exec(ctx, name, strings.NewReader(guestURL+"\n"), "sudo", "sh", "-c",
		"bash "+transparentScript+" setup "+proxy.SentinelAddr+" "+proxy.TransparentHost+" "+proxy.RelayHost+
			`; rc=$?; if [ "$rc" = 3 ]; then echo no-programs; exit 0; fi; exit "$rc"`)
	if err != nil {
		return false, fmt.Errorf("transparent mode in the VM %s: %w", name, err)
	}
	return !strings.Contains(string(out), "no-programs"), nil
}

// RelayPort is the port of a VM's relay, on the VM's own 127.0.0.1: a
// proxy that asks no password, which the VM's proxy variables name. The
// guest's side of transparent mode runs it (guest.Transparent, "relay"):
// each of its connections is handed to the VM's proxy with the VM's
// password (proxy.RelayHost).
const RelayPort = 61078

// relayURL and relaySOCKS are the relay as the VM's tools are told it.
var (
	relayURL   = "http://127.0.0.1:" + strconv.Itoa(RelayPort)
	relaySOCKS = "socks5h://127.0.0.1:" + strconv.Itoa(RelayPort)
)

// relayUp is the file, in a VM, that says its relay runs with the proxy
// of this start. /run is emptied at boot: until ateam has set the relay
// up again, nothing is told a relay that names the last start's proxy.
const relayUp = "/run/ateam/relay"

// relayProfile gives a login shell in a VM the relay as its proxy.
// Lima's shell runs each command in a login shell, over one ssh session
// opened before /etc/environment was changed.
var relayProfile = `# ateam: the proxy of this VM, as a tool is told it. A relay on the VM's
# own loopback, which asks no password: it hands each connection to the
# VM's proxy and adds the password itself.
if [ -e ` + relayUp + ` ]; then
  export HTTP_PROXY=` + relayURL + ` HTTPS_PROXY=` + relayURL + ` http_proxy=` + relayURL + ` https_proxy=` + relayURL + `
  export ALL_PROXY=` + relaySOCKS + ` all_proxy=` + relaySOCKS + `
fi
`

// relayScript puts the relay where the driver wrote the VM's proxy
// (/etc/environment, which PAM reads for sudo, cron and a new session),
// and writes relayProfile, its input.
var relayScript = `sed -i -E -e 's#^(HTTPS?_PROXY|https?_proxy)=.*#\1=` + relayURL + `#' -e 's#^(ALL_PROXY|all_proxy)=.*#\1=` + relaySOCKS + `#' /etc/environment
cat > /etc/profile.d/ateam-proxy.sh
mkdir -p ` + filepath.Dir(relayUp) + ` && : > ` + relayUp

// setupRelay tells the tools of a VM the relay as their proxy, in place
// of the URL with the password its driver wrote: a tool that takes a
// proxy's host and port and drops the rest (a browser) then works with
// the variables as they are. The driver's own config keeps the password:
// the relay is not there at an image's first boot, and the image's build
// needs the proxy.
func (m *Machines) setupRelay(ctx context.Context, name string) error {
	if _, err := m.Driver.Exec(ctx, name, strings.NewReader(relayProfile), "sudo", "sh", "-c", relayScript); err != nil {
		return fmt.Errorf("the proxy variables of the VM %s: %w", name, err)
	}
	return nil
}

// remountScript mounts writable the shared folders the VM's fstab says
// writable and that are read-only now. findmnt reads the fstab: a path
// with a space is written \040 there.
const remountScript = `findmnt -s -n -t virtiofs,9p -o TARGET | while IFS= read -r mp; do
  case ",$(findmnt -s -n -o OPTIONS -M "$mp")," in *,ro,*) continue ;; esac
  case ",$(findmnt -n -o OPTIONS -M "$mp" 2>/dev/null)," in *,ro,*) mount -o remount,rw "$mp" || exit 1 ;; esac
done`

// remountWritable gives a VM's writable mounts their write access at its
// first start as a clone of a VM that had the same folder read-only: the
// guest mounts by the fstab its disk was cloned with, before the driver
// writes the new one, and what is mounted is not mounted again. What
// this machine shares read-only stays so, whatever the guest asks.
func (m *Machines) remountWritable(ctx context.Context, name string) error {
	if _, err := m.Driver.Exec(ctx, name, nil, "sudo", "sh", "-c", remountScript); err != nil {
		return fmt.Errorf("the writable mounts of the VM %s: %w", name, err)
	}
	return nil
}

// setupGuest tells Docker's daemon in the VM its proxy: it reads no
// /etc/environment, where its driver put the VM's own. A VM without Docker is
// left as it is. With wait, it returns once Docker answers on this
// machine. Not for the start an image is built by: Docker was installed
// during that start, the VM's user was given its socket after the
// driver's session began, and the image is stopped at once.
func (m *Machines) setupGuest(ctx context.Context, name, guestURL string, wait bool) error {
	dropIn := "[Service]\nEnvironment=HTTP_PROXY=" + guestURL + " HTTPS_PROXY=" + guestURL + " NO_PROXY=localhost,127.0.0.1\n"
	script := `command -v dockerd >/dev/null 2>&1 || exit 0
mkdir -p /etc/systemd/system/docker.service.d
cat > /etc/systemd/system/docker.service.d/ateam-proxy.conf
systemctl daemon-reload
systemctl restart docker
echo has-docker`
	out, err := m.Driver.Exec(ctx, name, strings.NewReader(dropIn), "sudo", "sh", "-c", script)
	if err != nil {
		return fmt.Errorf("telling Docker in the VM %s its proxy: %w", name, err)
	}
	if !wait || !strings.Contains(string(out), "has-docker") {
		return nil
	}
	// A start returns when Docker answers on this machine: Lima forwards
	// the socket a moment after the VM is ready, and the daemon was just
	// started again.
	answers := m.waitDocker
	if answers == nil {
		answers = waitDockerAnswers
	}
	if err := answers(ctx, m.Driver.DockerSocket(name)); err != nil {
		return fmt.Errorf("the Docker of the VM %s does not answer on %s: %w", name, m.Driver.DockerSocket(name), err)
	}
	return nil
}

// HasDocker reports whether a running VM has a Docker. The VM is asked: on
// this machine the socket is there for a VM without Docker too, as its
// driver forwards it whatever the VM holds, and it is not there yet right
// after an open start.
func (m *Machines) HasDocker(ctx context.Context, name string) (bool, error) {
	out, err := m.Driver.Exec(ctx, name, nil, "sh", "-c",
		"if [ -S /var/run/docker.sock ] || command -v dockerd >/dev/null 2>&1; then echo has-docker; fi")
	if err != nil {
		return false, fmt.Errorf("asking the VM %s for its Docker: %w", name, err)
	}
	return strings.Contains(string(out), "has-docker"), nil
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
	dir := m.DockerConfig(name)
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
	if err := WritePrivate(filepath.Join(dir, "config.json"), append(data, '\n')); err != nil {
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

// guestProxyEnv starts a shell command run in a VM: it gives the command
// the proxy variables the VM was told (the relay, or what its driver
// wrote to /etc/environment), when the session did not have them already.
const guestProxyEnv = `[ -n "${HTTP_PROXY:-}" ] || { set -a; . /etc/environment; set +a; }; `

// SelfCheckHost is a name no allow list holds: the proxy must refuse it.
// The check of each start asks for it, which a VM's log then shows.
const SelfCheckHost = "ateam-self-check.invalid"

// selfCheck shows, from inside the VM, that its network is held: a
// connection that skips the proxy fails, and the proxy answers and
// refuses a host that is on no list.
func (m *Machines) selfCheck(ctx context.Context, name string, transparent bool) error {
	if err := m.Driver.CheckHeld(ctx, name); err != nil {
		return fmt.Errorf("%w. It was stopped", err)
	}
	// By number: a connection that names no host cannot be the proxy's.
	// And by a name on no list: with transparent mode a name does reach
	// the proxy, which must refuse this one (-f: a refusal is a failure).
	direct, err := m.Driver.Exec(ctx, name, nil, "sh", "-c",
		`if curl -sf -m 5 --noproxy '*' -o /dev/null http://1.1.1.1/ || curl -sf -m 5 --noproxy '*' -o /dev/null http://`+SelfCheckHost+`/; then echo REACHED; else echo held; fi`)
	if err != nil {
		return fmt.Errorf("checking the VM %s is confined: %w", name, err)
	}
	if !strings.Contains(string(direct), "held") {
		return fmt.Errorf("the VM %s is NOT confined: it reached the internet without its proxy. It was stopped", name)
	}
	// The proxy as the VM itself was told it, which is its relay when it
	// has one: its URL is not written on a command line of this machine.
	code, err := m.Driver.Exec(ctx, name, nil, "sh", "-c", guestProxyEnv+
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
	code, err = m.Driver.Exec(ctx, name, nil, "sh", "-c",
		// Asked again for a while: right after a start that follows a stop
		// closely, the VM's resolver was seen to answer nothing at first
		// (2026-12-21, 2026-12-22).
		`i=1; until a=$(getent ahostsv4 `+transparentCheckName+` | awk 'NR==1 {print $1}'); `+
			`[ "$a" = `+proxy.SentinelAddr+` ] || [ "$i" -ge 10 ]; do sleep 1; i=$((i+1)); done; `+
			`[ "$a" = `+proxy.SentinelAddr+` ] || { echo "names resolve to '$a' (asked $i times, a second apart; resolver: $(resolvectl dns 2>/dev/null | tr '\n' ' '))"; exit 0; }; `+
			`curl -s -m 8 --noproxy '*' -o /dev/null -w '%{http_code}' -H 'Host: `+SelfCheckHost+`' http://`+proxy.SentinelAddr+`/`)
	if err != nil || strings.TrimSpace(string(code)) != "403" {
		return fmt.Errorf("in the VM %s a tool that is told no proxy does not reach the proxy (got %q; want names to resolve to %s and a 403 for a host on no list): %w. It was stopped", name, strings.TrimSpace(string(code)), proxy.SentinelAddr, errors.Join(err))
	}
	// The relay, by its address and with no password, as a browser asks.
	code, err = m.Driver.Exec(ctx, name, nil, "sh", "-c",
		`curl -s -m 8 --noproxy '' -o /dev/null -w '%{http_code}' -x `+relayURL+` http://`+SelfCheckHost+`/`)
	if err != nil || strings.TrimSpace(string(code)) != "403" {
		return fmt.Errorf("in the VM %s the relay (%s, the proxy its tools are told, which asks no password) does not reach the proxy (got %q, want 403 for a host on no list): %w. It was stopped", name, relayURL, strings.TrimSpace(string(code)), errors.Join(err))
	}
	return nil
}

// portCheckSays is what the listener of the port check answers.
const portCheckSays = "ateam-port-check"

// portCheckScript listens for a while, in a VM, on the port it is
// given, on every address, and answers portCheckSays.
const portCheckScript = `command -v socat >/dev/null 2>&1 || { echo no-socat; exit 0; }
setsid timeout 60 socat TCP-LISTEN:"$1",bind=0.0.0.0,reuseaddr,fork SYSTEM:'echo ` + portCheckSays + `' </dev/null >/dev/null 2>&1 &
echo listening`

// portCheckWait is how long a listener of a VM is given to show up on
// this machine: Lima's agent in the guest reports a new one within 3
// seconds. Tests shorten it.
var portCheckWait = 6 * time.Second

// checkPorts shows, for a VM that publishes ports, that a port of the VM
// which is not listed does not answer on this machine: a listener is
// started in the VM on such a port, given the time to be published, and
// asked for from here.
//
// The listed ports are left alone: a listener of ateam's on one of them
// would take it from the VM's own server, which starts at the same time.
// A VM with no port to publish has the rules of before, and is not
// checked.
func (m *Machines) checkPorts(ctx context.Context, name string, ports []Port) error {
	if len(ports) == 0 {
		return nil
	}
	unlisted, err := unlistedPort(ports)
	if err != nil {
		return err
	}
	out, err := m.Driver.Exec(ctx, name, nil, "sudo", "sh", "-c", portCheckScript, "sh", strconv.Itoa(unlisted))
	if err != nil {
		return fmt.Errorf("checking the ports of the VM %s: %w. It was stopped", name, err)
	}
	if strings.Contains(string(out), "no-socat") {
		// An image from before ateam installed it: its ports are not checked.
		return nil
	}
	defer func() {
		// [T]: the pattern is not on its own command line.
		_, _ = m.Driver.Exec(context.WithoutCancel(ctx), name, nil, "sudo", "pkill", "-f", "[T]CP-LISTEN.*"+portCheckSays)
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(portCheckWait):
	}
	read := m.readPort
	if read == nil {
		read = readLoopbackPort
	}
	if said, err := read(ctx, unlisted); err == nil && strings.Contains(said, portCheckSays) {
		return fmt.Errorf("the VM %s is NOT held: its port %d, which no rule lists, answers on this machine. It was stopped", name, unlisted)
	}
	return nil
}

// unlistedPort is a port free on this machine now that ports does not
// name, on either side.
func unlistedPort(ports []Port) (int, error) {
	for range 20 {
		addr, err := FreeLoopbackPort()
		if err != nil {
			return 0, err
		}
		_, text, _ := net.SplitHostPort(addr)
		port, _ := strconv.Atoi(text)
		if !slices.ContainsFunc(ports, func(p Port) bool { return p.Host == port || p.Guest == port }) {
			return port, nil
		}
	}
	return 0, errors.New("no free port of this machine to check the VM's ports with")
}

// readLoopbackPort connects to a port of this machine's 127.0.0.1 and
// returns the first bytes it is sent within a moment, "" for none.
func readLoopbackPort(ctx context.Context, port int) (string, error) {
	conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 64)
	n, _ := conn.Read(buf)
	return string(buf[:n]), nil
}

// transparentCheckName is a name the start check resolves in a VM, and
// never connects to: with transparent mode every name gets the stand-in
// address.
const transparentCheckName = "resolve-check.ateam.example.com"

// Stop stops a VM; its proxy ends with it. A VM that does not run is left
// as it is.
func (m *Machines) Stop(ctx context.Context, name string) error {
	inst, found, err := m.Find(ctx, name)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("no VM named %q (ateam vm ls)", name)
	}
	if inst.Status != "Stopped" {
		err = m.Driver.Stop(ctx, name)
	}
	m.stopProxy(name)
	m.stopKeeper(name)
	_ = os.Remove(m.startedFile(name))
	return err
}

// SetMounts gives a VM other mounts than it has: stopped when it runs,
// its config changed, and left stopped. Its disk stays as it is.
func (m *Machines) SetMounts(ctx context.Context, name string, mounts []Mount) error {
	if err := m.Stop(ctx, name); err != nil {
		return err
	}
	return m.Driver.SetMounts(ctx, name, mounts)
}

// Remove removes a VM, its disk and what ateam kept for it.
func (m *Machines) Remove(ctx context.Context, name string) error {
	m.stopProxy(name)
	m.stopKeeper(name)
	if err := m.Driver.Delete(ctx, name); err != nil {
		return err
	}
	return os.RemoveAll(m.Dir(name))
}

// ReadPID reads a file that holds a process's number.
func ReadPID(path string) (int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(b)))
}
