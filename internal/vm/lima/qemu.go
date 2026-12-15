package lima

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/ateam/internal/vm"
)

// On Linux a VM runs on QEMU, whose own user network is what holds it:
// with restrict=on the guest reaches nothing of this machine or of the
// internet, and one guestfwd gives it one address, ProxyInVM, that QEMU
// carries to the VM's proxy. Lima writes QEMU's command line, so ateam
// has Lima start QEMU through a wrapper (the program QEMU_SYSTEM_<ARCH>
// names) that adds the two. Root in the VM cannot change it: they are
// arguments of a process of this machine.

// ProxyInVM is the address a VM reaches its proxy at on Linux: one of
// its own network's, which QEMU carries to the proxy on this machine.
const ProxyInVM = "192.168.5.4:3128"

// QEMUCommand is the hidden ateam command Lima starts QEMU through, and
// PipeCommand the one QEMU runs for each connection of the VM to its
// proxy.
const (
	QEMUCommand = "_vm-qemu"
	PipeCommand = "_vm-pipe"
)

// limaNetdev is how Lima's one network of a VM starts, on QEMU's command
// line.
const limaNetdev = "user,id=net0"

// bootArgs are QEMU arguments of a machine that runs something. A run
// with none of them is Lima asking QEMU what it can do; so is one where
// a helpArg is given "help", for which QEMU prints a list and ends.
var (
	bootArgs = []string{"-drive", "-blockdev", "-device", "-kernel", "-cdrom", "-hda", "-boot", "-m", "-smp"}
	helpArgs = []string{"-device", "-machine", "-M", "-cpu", "-accel"}
)

// RestrictQEMUArgs returns QEMU's arguments with the VM's network held:
// Lima's one user network gets restrict=on and the address of the proxy,
// carried by pipe, a command line run for each connection. A run that
// asks QEMU what it has ("-netdev help", "-device help", "--version")
// goes through as it is. Any other shape is an error: QEMU never starts a machine whose
// network was not restricted here.
func RestrictQEMUArgs(args []string, pipe string) ([]string, error) {
	out := make([]string, 0, len(args))
	nets, restricted, boots, asks := 0, 0, false, false
	for i := 0; i < len(args); i++ {
		a := args[i]
		out = append(out, a)
		boots = boots || slices.Contains(bootArgs, a)
		asks = asks || (slices.Contains(helpArgs, a) && i+1 < len(args) && args[i+1] == "help")
		if a != "-netdev" && a != "-nic" && a != "-net" {
			continue
		}
		if i+1 == len(args) {
			return nil, fmt.Errorf("%s has no value", a)
		}
		i++
		value := args[i]
		switch {
		case value == "help":
			asks = true
		case a == "-netdev" && (value == limaNetdev || strings.HasPrefix(value, limaNetdev+",")):
			if strings.Contains(value, "restrict=") || strings.Contains(value, "guestfwd=") {
				return nil, fmt.Errorf("the network %q is already restricted or forwarded: not the one Lima writes", value)
			}
			nets++
			restricted++
			// A comma in an option's value is written twice.
			value += ",restrict=on,guestfwd=tcp:" + ProxyInVM + "-cmd:" + strings.ReplaceAll(pipe, ",", ",,")
		default:
			return nil, fmt.Errorf("unexpected network argument %s %s: ateam restricts Lima's one user network and starts no other", a, value)
		}
		out = append(out, value)
	}
	switch {
	case nets == 0 && (asks || !boots):
		return out, nil
	case nets == 1 && restricted == 1:
		return out, nil
	case nets == 0:
		return nil, errors.New("a machine with no network argument: QEMU would give it an open one")
	}
	return nil, fmt.Errorf("%d networks: ateam restricts Lima's one user network and starts no other", nets)
}

// plainPath is a path written as it is on a shell's and on QEMU's command
// line: nothing in it to quote.
var plainPath = regexp.MustCompile(`^/[A-Za-z0-9_./+@-]+$`)

// qemuArch is the machine of a VM as QEMU's programs are named.
func qemuArch(arch string) string {
	if arch == "" {
		arch = runtime.GOARCH
	}
	switch arch {
	case "arm64":
		return "aarch64"
	case "amd64":
		return "x86_64"
	}
	return arch
}

// writeQEMUWrapper writes the program Lima starts QEMU through for the
// VM in dir, whose proxy listens on proxyAddr, and returns the variable
// that names it to Lima, NAME=VALUE.
func (l *Driver) writeQEMUWrapper(dir, arch, proxyAddr string) (string, error) {
	arch = qemuArch(arch)
	variable := "QEMU_SYSTEM_" + strings.ToUpper(arch)
	// The user's own choice of QEMU stays the one that runs.
	real := os.Getenv(variable)
	if real == "" {
		var err error
		if real, err = exec.LookPath("qemu-system-" + arch); err != nil {
			return "", fmt.Errorf("qemu-system-%s is not installed: on Linux the VMs of ateam run on QEMU", arch)
		}
	}
	real, err := filepath.Abs(real)
	if err != nil {
		return "", err
	}
	wrapper := filepath.Join(dir, "qemu")
	for _, p := range []string{l.Self, real, wrapper} {
		if !plainPath.MatchString(p) {
			return "", fmt.Errorf("the path %q has a character QEMU's command line does not take as it is (a space, a quote...): ateam cannot restrict the VM's network through it", p)
		}
	}
	script := "#!/bin/sh\n# Written by ateam at each start of this VM: QEMU with its network held to the VM's proxy.\n" +
		"exec " + l.Self + " " + QEMUCommand + " " + real + " " + proxyAddr + ` "$@"` + "\n"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tmp := wrapper + ".tmp"
	if err := os.WriteFile(tmp, []byte(script), 0o700); err != nil {
		return "", err
	}
	return variable + "=" + wrapper, os.Rename(tmp, wrapper)
}

// QEMUExec is what the wrapper runs: the real QEMU and the arguments of
// Lima with the network restricted, proxyAddr being where the VM's proxy
// listens on this machine and self the ateam that carries to it.
func QEMUExec(self, proxyAddr string, args []string) ([]string, error) {
	if err := CheckLoopback(proxyAddr); err != nil {
		return nil, err
	}
	return RestrictQEMUArgs(args, self+" "+PipeCommand+" "+proxyAddr)
}

// CheckLoopback refuses an address that is not a port of this machine's
// loopback, by number.
func CheckLoopback(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("%s is not a loopback address", addr)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("%s has no port", addr)
	}
	return nil
}

// Pipe carries in and out to the proxy at addr, a loopback port, until
// either side ends.
func Pipe(ctx context.Context, addr string, in io.Reader, out io.Writer) error {
	if err := CheckLoopback(addr); err != nil {
		return err
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	go func() {
		_, _ = io.Copy(conn, in)
		_ = conn.(*net.TCPConn).CloseWrite()
	}()
	_, err = io.Copy(out, conn)
	return err
}

// checkQEMURestricted shows that the QEMU of a running VM was started
// with its network restricted: its command line, as the system has it.
func (l *Driver) checkQEMURestricted(name string) error {
	pid, err := vm.ReadPID(filepath.Join(l.dir(name), "qemu.pid"))
	if err != nil {
		return fmt.Errorf("the QEMU of the VM %s cannot be named: %w", name, err)
	}
	read := l.processArgs
	if read == nil {
		read = procArgs
	}
	args, err := read(pid)
	if err != nil {
		return fmt.Errorf("the QEMU of the VM %s: %w", name, err)
	}
	for _, a := range args {
		if strings.HasPrefix(a, limaNetdev) && strings.Contains(a, ",restrict=on,") && strings.Contains(a, "guestfwd=tcp:"+ProxyInVM+"-cmd:") {
			return nil
		}
	}
	return fmt.Errorf("the QEMU of the VM %s (pid %d) does not run with its network restricted", name, pid)
}

// procArgs is the command line of a process, on Linux.
func procArgs(pid int) ([]string, error) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimRight(string(data), "\x00"), "\x00"), nil
}
