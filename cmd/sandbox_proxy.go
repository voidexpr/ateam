package cmd

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ateam/internal/vm"
	"github.com/fencesandbox/fence/pkg/fence"
)

// The network of a sandboxed command goes through ateam's proxy, the one
// a VM has: one implementation for both, with one kind of rule and one
// kind of log, HTTP and SOCKS on one port. fence holds the command to
// that port and starts no proxy of its own (fence.SetExternalProxy).
//
// A proxy of its own is started with each sandboxed command, by the
// process that starts the command (ateam fence-exec), and ends with it:
// its port and its password are made then. They reach the command in its
// environment, never on a command line.

// sandboxProxyKept is how many proxies' folders (their logs) are kept for
// one working folder.
const sandboxProxyKept = 30

// proxyStateDir is where the proxies of sandboxed commands keep their
// files: a folder a working folder, then one a proxy.
func proxyStateDir() string { return filepath.Join(homeDirFlag(), "state", "proxy") }

// sandboxProxyName names the proxy of the commands of a working folder,
// in its log lines.
func sandboxProxyName(workDir string) string { return launchVMName(workDir, "sandbox") }

// sandboxProxy is the proxy of one sandboxed command.
type sandboxProxy struct {
	// port is where it listens on this machine's loopback.
	port int
	// url is the proxy as a client on this machine names it, password
	// included.
	url  string
	stop func()
}

// env is what tells a command the proxy, which it reaches at addr
// (HOST:PORT, as fence says the command sees it): HTTP, and SOCKS for
// what is no HTTP, the name resolved by the proxy. The command's own
// loopback is not the proxy's to carry.
func (p *sandboxProxy) env(addr string) []string {
	http := p.url[:strings.LastIndex(p.url, "@")+1] + addr
	socks := vm.SOCKSURL(http)
	const local = "localhost,127.0.0.1,::1"
	return []string{
		"HTTP_PROXY=" + http, "HTTPS_PROXY=" + http, "http_proxy=" + http, "https_proxy=" + http,
		"ALL_PROXY=" + socks, "all_proxy=" + socks,
		"NO_PROXY=" + local, "no_proxy=" + local,
	}
}

// startSandboxProxy starts the proxy of one sandboxed command with the
// hosts of its fence config and those of reach, which that config cannot
// hold (a host with a port, an address), and empties the config's own lists: ateam's
// proxy is the one that decides, fence is given its port and starts none
// (runFenceExec).
//
// nil without an error, in two cases where fence's own proxies stay. A
// config with no host: they refuse everything, and no proxy of ateam's is
// started for a command that has no network. A list ateam's proxy cannot
// hold ("*", every host), which says so on standard error: such a launch
// is not logged.
func startSandboxProxy(ctx context.Context, cfg *fence.Config, reach []string, workDir string) (*sandboxProxy, error) {
	hosts, denied := slices.Concat(cfg.Network.AllowedDomains, reach), cfg.Network.DeniedDomains
	if len(hosts) == 0 {
		return nil, nil
	}
	if _, err := vm.PolicyText(hosts, denied); err != nil {
		fmt.Fprintf(os.Stderr, "ateam: the network of this command is decided by fence's own proxy, and not logged: %v\n", err)
		return nil, nil
	}
	// A proxy is a run of this executable: it needs nothing else of the VMs.
	self, err := ownExecutable()
	if err != nil {
		return nil, err
	}
	machines := &vm.Machines{Self: self, Upstream: envUpstream()}
	name := sandboxProxyName(workDir)
	if err := vm.CheckName(name); err != nil {
		return nil, err
	}
	base := filepath.Join(proxyStateDir(), name)
	dir := filepath.Join(base, time.Now().UTC().Format("20060102T150405")+"-"+strconv.Itoa(os.Getpid()))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	pruneSandboxProxies(base)
	// The proxy ends when this process does, whatever ends it.
	lifeline := filepath.Join(dir, "owner.pid")
	if err := os.WriteFile(lifeline, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		return nil, err
	}
	listen, err := vm.FreeLoopbackPort()
	if err != nil {
		return nil, err
	}
	files, err := vm.WriteProxy(vm.ProxySpec{Name: name, Dir: dir, Listen: listen, Allow: hosts, Deny: denied, Lifeline: lifeline, Upstream: machines.Upstream})
	if err != nil {
		return nil, err
	}
	pid, err := machines.StartProxy(ctx, files, listen)
	// The proxy read its config at its start and does not read it again: the
	// passwords in it (its own, a company proxy's) are not left on the disk
	// for as long as the command runs, or for good when it is killed.
	_ = os.Remove(files.Config)
	if err != nil {
		return nil, err
	}
	cfg.Network.AllowedDomains, cfg.Network.DeniedDomains = nil, nil
	_, portText, _ := net.SplitHostPort(listen)
	port, _ := strconv.Atoi(portText)
	return &sandboxProxy{port: port, url: files.URL, stop: func() {
		// What it refused the command, said once the command has ended.
		sayRefused(os.Stderr, "this command", refusedHosts(files.Log, 0), workDir)
		vm.StopProxy(pid)
		// Its logs stay.
		_ = os.Remove(lifeline)
		for _, left := range []string{"proxy.pid", "proxy-child.pid", "proxy.confined"} {
			_ = os.Remove(filepath.Join(dir, left))
		}
	}}, nil
}

// pruneSandboxProxies removes the oldest folders of the proxies of one
// working folder beyond sandboxProxyKept: their names start with when
// they were made.
func pruneSandboxProxies(base string) {
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	for len(names) > sandboxProxyKept {
		_ = os.RemoveAll(filepath.Join(base, names[0]))
		names = names[1:]
	}
}
