package lima

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"strconv"

	"github.com/ateam/internal/vm"
)

// HostInVM is this machine as a Lima VM's default network names it: the
// address a VM reaches its proxy at on macOS (on Linux: ProxyInVM).
const HostInVM = "192.168.5.2"

// proxyStandIn is written where the VM's proxy URL goes while limactl
// edits a VM's config, and replaced by the URL in the file after.
// socksStandIn is the same for the proxy as a SOCKS client names it: the
// same port, which takes both.
const (
	proxyStandIn = "http://ateam:stand-in@proxy.invalid:3128"
	socksStandIn = "socks5h://ateam:stand-in@proxy.invalid:3128"
)

// ignoreGuestPorts are Lima port-forward rules that forward no TCP or UDP
// port of the guest, on any of its addresses.
const ignoreGuestPorts = `[` +
	`{"guestIP":"127.0.0.1","guestPortRange":[1,65535],"proto":"any","ignore":true},` +
	`{"guestIP":"0.0.0.0","guestPortRange":[1,65535],"proto":"any","ignore":true},` +
	`{"guestIP":"::","guestPortRange":[1,65535],"proto":"any","ignore":true}]`

// portRules are the Lima port-forward rules that publish ports of the
// guest, each on this machine's 127.0.0.1. A rule's guest address is
// Lima's default, 127.0.0.1, which also matches a server that listens on
// every address (0.0.0.0, ::) and on ::1 (Lima's pkg/portfwd).
func portRules(ports []vm.Port) string {
	rules := []map[string]any{}
	for _, p := range ports {
		rules = append(rules, map[string]any{"guestPort": p.Guest, "hostPort": p.Host, "hostIP": "127.0.0.1", "proto": "tcp"})
	}
	text, _ := json.Marshal(rules)
	return string(text)
}

// CanHold refuses a system, or a kind of VM, whose network this driver
// does not hold.
func (l *Driver) CanHold(inst vm.Instance) error {
	switch {
	case l.goos() != "darwin" && l.goos() != "linux":
		return fmt.Errorf("holding a VM's network to its proxy is built for macOS and Linux: on %s, start it with --open (its network is then Lima's own, not confined)", l.goos())
	case l.goos() == "linux" && inst.VMType != "qemu":
		return fmt.Errorf("the VM %s runs on %q: on Linux ateam holds the network of a QEMU VM only (--open for Lima's own network, not confined)", inst.Name, inst.VMType)
	}
	return nil
}

// confinement is what holds the network of a VM on this system.
type confinement struct {
	// proxy is the VM's proxy as the VM names it, HOST:PORT.
	proxy string
	// wrap and env are what limactl starts the VM under and with.
	wrap, env []string
}

// confine writes what holds the network of the VM to the proxy of hold:
// on macOS the sandbox of Lima's host process, on Linux the program QEMU
// is started through.
func (l *Driver) confine(inst vm.Instance, hold vm.Hold) (confinement, error) {
	_, portText, err := net.SplitHostPort(hold.Listen)
	if err != nil {
		return confinement{}, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return confinement{}, err
	}
	if l.goos() == "linux" {
		env, err := l.writeQEMUWrapper(hold.StateDir, inst.Arch, hold.Listen)
		return confinement{proxy: ProxyInVM, env: []string{env}}, err
	}
	profile := filepath.Join(hold.StateDir, "sandbox.sb")
	err = vm.WritePrivate(profile, []byte(hostagentProfile(l.dir(inst.Name), inst.SSHLocalPort, port, hold.Ports)))
	return confinement{proxy: net.JoinHostPort(HostInVM, portText), wrap: []string{vm.SandboxExec, "-f", profile}}, err
}

// Start starts a stopped VM and returns once it is ready. With a hold:
// its config is told the proxy and closed to this machine, and limactl is
// started with what lets the VM reach that proxy alone.
func (l *Driver) Start(ctx context.Context, inst vm.Instance, hold *vm.Hold) (vm.Facts, error) {
	name := inst.Name
	if hold == nil {
		return vm.Facts{}, l.startUnder(ctx, name, nil, nil, startTimeout)
	}
	if inst.SSHLocalPort == 0 {
		return vm.Facts{}, fmt.Errorf("the VM %s has no fixed ssh port: it was not made by ateam (ateam vm rm %s, then up --from)", name, name)
	}
	held, err := l.confine(inst, *hold)
	if err != nil {
		return vm.Facts{}, err
	}
	// The VM is told its proxy in its own config, not through limactl's
	// environment: that one is limactl's too, on this machine. The URL
	// holds the proxy's password, and a command line is read by other
	// processes (ps): limactl is given a stand-in, which is then replaced
	// in the VM's config file.
	env := map[string]string{
		"HTTP_PROXY": proxyStandIn, "HTTPS_PROXY": proxyStandIn, "http_proxy": proxyStandIn, "https_proxy": proxyStandIn,
		"NO_PROXY": "localhost,127.0.0.1", "no_proxy": "localhost,127.0.0.1",
		// What is no HTTP (ssh, a database's client) through the same proxy,
		// by SOCKS, the name resolved by the proxy.
		"ALL_PROXY": socksStandIn, "all_proxy": socksStandIn,
	}
	envJSON, _ := json.Marshal(env)
	if err := l.edit(ctx, name,
		".propagateProxyEnv = false", ".env = "+string(envJSON),
		// Names resolve in the proxy. Lima's own resolver for the VM would
		// have its host process listen on this machine and ask its DNS:
		// the macOS sandbox refuses both, and Lima does not start without
		// them.
		".hostResolver.enabled = false", `.dns = ["127.0.0.1"]`,
		// ssh by the port ateam fixed, not by the VM's vsock: Lima 2.2.1's
		// forwarder for it can fail every accept and log each try with no
		// wait (a log of 600 GB in a night, 2026-12-22), and ssh then never
		// answers.
		".ssh.overVsock = false",
		// No port of the VM is published on this machine but those of the
		// hold: Lima forwards the ports a guest listens on by itself
		// otherwise. Its socket forwards (Docker's) stay. Lima takes the
		// first rule that matches: the ports come before the rules that
		// forward nothing.
		`.portForwards = ([(.portForwards // [])[] | select(.guestSocket != null)] + `+portRules(hold.Ports)+` + `+ignoreGuestPorts+`)`,
	); err != nil {
		return vm.Facts{}, err
	}
	url := hold.URLFor(held.proxy)
	if err := l.replaceInConfig(name, proxyStandIn, url, socksStandIn, vm.SOCKSURL(url)); err != nil {
		return vm.Facts{}, err
	}
	timeout := startTimeout
	if hold.Build {
		timeout = buildTimeout
	}
	return vm.Facts{ProxyInVM: held.proxy}, l.startUnder(ctx, name, held.wrap, held.env, timeout)
}

// CheckHeld shows, on Linux, that the QEMU of a running VM was started
// with its network restricted. On macOS the sandbox of Lima's host
// process shows nothing from outside.
func (l *Driver) CheckHeld(_ context.Context, name string) error {
	if l.goos() != "linux" {
		return nil
	}
	return l.checkQEMURestricted(name)
}
