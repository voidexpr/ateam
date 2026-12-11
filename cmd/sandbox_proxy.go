package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/ateam/internal/vm"
	"github.com/fencesandbox/fence/pkg/fence"
)

// The network of a sandboxed command goes through ateam's proxy, the one
// a VM has: one implementation for both, with one kind of rule and one
// kind of log. fence stays what holds the command to one port; what it
// lets through, it hands to that proxy, which decides and logs.
//
// A proxy of its own is started with each sandboxed command, by the
// process that starts the command (ateam fence-exec), and ends with it:
// its port and its password are made then, and are on no command line.

// sandboxProxyKept is how many proxies' folders (their logs) are kept for
// one working folder.
const sandboxProxyKept = 30

// proxyStateDir is where the proxies of sandboxed commands keep their
// files: a folder a working folder, then one a proxy.
func proxyStateDir() string { return filepath.Join(homeDirFlag(), "state", "proxy") }

// sandboxProxyName names the proxy of the commands of a working folder,
// in its log lines.
func sandboxProxyName(workDir string) string { return launchVMName(workDir, "sandbox") }

// startSandboxProxy starts the proxy of one sandboxed command when its
// fence config names hosts, and changes the config so that fence hands
// every request to it: fence's own lists are emptied, ateam's proxy is
// the one that decides. stop ends the proxy. A config with no host has
// no proxy: fence refuses everything, as before.
//
// A list ateam's proxy cannot hold ("*", every host) is left to fence,
// which says so on standard error: such a launch is not logged.
func startSandboxProxy(ctx context.Context, cfg *fence.Config, workDir string) (stop func(), err error) {
	stop = func() {}
	hosts, denied := cfg.Network.AllowedDomains, cfg.Network.DeniedDomains
	if len(hosts) == 0 {
		return stop, nil
	}
	if _, err := vm.PolicyText(hosts, denied); err != nil {
		fmt.Fprintf(os.Stderr, "ateam: the network of this command is decided by fence's own proxy, and not logged: %v\n", err)
		return stop, nil
	}
	machines, err := vmMachines()
	if err != nil {
		return stop, err
	}
	name := sandboxProxyName(workDir)
	if err := vm.CheckName(name); err != nil {
		return stop, err
	}
	base := filepath.Join(proxyStateDir(), name)
	dir := filepath.Join(base, time.Now().UTC().Format("20060102T150405")+"-"+strconv.Itoa(os.Getpid()))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return stop, err
	}
	pruneSandboxProxies(base)
	// The proxy ends when this process does, whatever ends it.
	lifeline := filepath.Join(dir, "owner.pid")
	if err := os.WriteFile(lifeline, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		return stop, err
	}
	listen, err := vm.FreeLoopbackPort()
	if err != nil {
		return stop, err
	}
	files, err := vm.WriteProxy(vm.ProxySpec{Name: name, Dir: dir, Listen: listen, Allow: hosts, Deny: denied, Lifeline: lifeline})
	if err != nil {
		return stop, err
	}
	pid, err := machines.StartProxy(ctx, files, listen)
	if err != nil {
		return stop, err
	}
	cfg.Network.AllowedDomains, cfg.Network.DeniedDomains = nil, nil
	cfg.Network.UpstreamProxy = files.URL
	cfg.Network.DefaultAction = "proxy"
	return func() {
		// What it refused the command, said once the command has ended.
		sayRefused(os.Stderr, "this command", refusedHosts(files.Log, 0), workDir)
		vm.StopProxy(pid)
		// Its logs stay; what holds its password does not.
		_ = os.Remove(files.Config)
		_ = os.Remove(lifeline)
		for _, left := range []string{"proxy.pid", "proxy-child.pid", "proxy.confined"} {
			_ = os.Remove(filepath.Join(dir, left))
		}
	}, nil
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
