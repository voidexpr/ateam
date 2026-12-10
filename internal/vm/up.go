package vm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"path/filepath"
	"regexp"
	"strconv"
	"syscall"
)

// validName is a VM's name as ateam makes one: it goes into limactl's
// command line and into a folder name, and counts toward the length of
// the socket paths in that folder.
var validName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

// CheckName refuses a name that is not a VM's.
func CheckName(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("VM name %q: want lowercase letters, digits and dashes, at most 40, not starting or ending with a dash", name)
	}
	return nil
}

// UpSpec is a VM to have running.
type UpSpec struct {
	Name string
	// From names the stopped VM to clone when Name does not exist yet.
	From string
	// Mounts are what a new clone sees of this machine. A VM that exists
	// keeps the mounts it was made with.
	Mounts []Mount
}

// Up returns the VM of spec running: made as a clone of spec.From when it
// does not exist, started when it is stopped. created says a clone was
// made.
func (l *Lima) Up(ctx context.Context, spec UpSpec) (inst Instance, created bool, err error) {
	if err := CheckName(spec.Name); err != nil {
		return Instance{}, false, err
	}
	if err := l.Check(ctx, spec.Name); err != nil {
		return Instance{}, false, err
	}
	inst, found, err := l.Find(ctx, spec.Name)
	if err != nil {
		return Instance{}, false, err
	}
	if !found {
		if spec.From == "" {
			return Instance{}, false, fmt.Errorf("no VM named %q: name the VM to clone it from (--from)", spec.Name)
		}
		ref, ok, err := l.Find(ctx, spec.From)
		if err != nil {
			return Instance{}, false, err
		}
		if !ok {
			return Instance{}, false, fmt.Errorf("no VM named %q to clone %q from (ateam vm ls)", spec.From, spec.Name)
		}
		if ref.Status != "Stopped" {
			return Instance{}, false, fmt.Errorf("the VM %q is %s: a VM is cloned while it is stopped (ateam vm stop %s)", spec.From, ref.Status, spec.From)
		}
		port, err := freePort()
		if err != nil {
			return Instance{}, false, err
		}
		if err := l.Clone(ctx, spec.From, spec.Name, spec.Mounts, port); err != nil {
			return Instance{}, false, err
		}
		created = true
	}
	if !inst.Running() {
		if err := l.Start(ctx, spec.Name); err != nil {
			return Instance{}, created, err
		}
	}
	inst, found, err = l.Find(ctx, spec.Name)
	if err == nil && !found {
		err = fmt.Errorf("the VM %q is gone after its start", spec.Name)
	}
	return inst, created, err
}

// freePort returns a TCP port of the loopback that is free now.
func freePort() (int, error) {
	addr, err := FreeLoopbackPort()
	if err != nil {
		return 0, err
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(port)
}

// DiskUsed is what a VM's folder really takes on disk, in bytes: its
// disks are sparse files, far smaller than their ceiling. On APFS a clone
// shares blocks with the VM it was cloned from, which this counts in both.
func DiskUsed(dir string) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrPermission) && d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		var st syscall.Stat_t
		if syscall.Lstat(path, &st) == nil {
			total += st.Blocks * 512
		}
		return nil
	})
	return total
}
