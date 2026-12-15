package vm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// An image is a VM built once from the template of a vm block, stopped,
// and never started again: the VMs that run are clones of it. There is
// one image a block, built again when what it is made of changes.

// Image is what the image of a vm block is made of.
type Image struct {
	// Block is the vm block's name.
	Block string
	// Template is the VM's template, in the driver's own format.
	Template string
	// BuildDomains are the hosts the VM reaches while it is built.
	BuildDomains []string
}

// key names what an image is made of: its driver, its template and the
// hosts its build reaches. An image is built again when its key changes.
func (i Image) key(driver string) string {
	h := sha256.New()
	field := func(parts ...string) {
		for _, p := range parts {
			fmt.Fprintf(h, "%d:%s\n", len(p), p)
		}
	}
	field("ateam-vm-image-2", driver, i.Template)
	field(i.BuildDomains...)
	return hex.EncodeToString(h.Sum(nil))
}

// ImagePrefix starts the name of every image.
const ImagePrefix = "img-"

// keyLen is how much of an image's key its name holds.
const keyLen = 8

// ImageName is the name of the VM that is the image: "img-BLOCK-KEY".
func (m *Machines) ImageName(i Image) string {
	return ImagePrefix + i.Block + "-" + i.key(m.Driver.Name())[:keyLen]
}

// imageOf matches the names of the images of a block, whatever their
// key.
func imageOf(block string) *regexp.Regexp {
	return regexp.MustCompile(`^` + regexp.QuoteMeta(ImagePrefix+block) + fmt.Sprintf(`-[0-9a-f]{%d}$`, keyLen))
}

// builtFile marks an image whose build ended well: a VM without it is a
// build that failed, and is made again.
func (m *Machines) builtFile(name string) string { return filepath.Join(m.dir(name), "built") }

// BuildImage returns the name of the image of i, a stopped VM, building
// it when it is missing: created from its template, started once with
// its network held to the build hosts (the driver runs what the template
// provisions, and the start returns when that is done), stopped. The
// block's images of before are then removed. With again, an image that
// is there is built anew. say gets a line for each step that takes time;
// nil for none.
func (m *Machines) BuildImage(ctx context.Context, i Image, again bool, say func(string)) (string, error) {
	if say == nil {
		say = func(string) {}
	}
	name := m.ImageName(i)
	if err := CheckName(name); err != nil {
		return "", err
	}
	inst, found, err := m.Find(ctx, name)
	if err != nil {
		return "", err
	}
	_, statErr := os.Stat(m.builtFile(name))
	built := found && statErr == nil
	switch {
	case built && inst.Status != "Stopped":
		return "", fmt.Errorf("the image %s is %s: an image stays stopped (ateam vm stop %s)", name, inst.Status, name)
	case built && !again:
		return name, nil
	case found:
		if !built {
			say(fmt.Sprintf("the image %s was left unfinished: removing it", name))
		}
		if err := m.Remove(ctx, name); err != nil {
			return "", err
		}
	}
	if err := m.build(ctx, name, i, say); err != nil {
		return "", fmt.Errorf("building the image %s (vm %q): %w\nThe VM is kept as it failed, stopped, and is made again at the next build (%s, after a start, to look). %s", name, i.Block, err, m.Driver.LookCommand(name), m.blockedHint(name))
	}
	return name, m.removeFormerImages(ctx, i.Block, name, say)
}

func (m *Machines) build(ctx context.Context, name string, i Image, say func(string)) error {
	say(fmt.Sprintf("image %s: creating it from the template of vm %q (its disk image is downloaded once)", name, i.Block))
	if err := m.Driver.CreateBase(ctx, name, BaseDefinition{Template: i.Template}); err != nil {
		return err
	}
	say(fmt.Sprintf("image %s: starting it, its network held to %d build host(s); what its template installs is installed now (minutes)", name, len(i.BuildDomains)))
	_, err := m.Up(ctx, RunSpec{UpSpec: UpSpec{Name: name}, Allow: i.BuildDomains, SetHosts: true, Build: true})
	// Stopped whatever the start said: a start that failed half way may
	// have left it running.
	stopErr := m.Stop(context.WithoutCancel(ctx), name)
	if err != nil {
		return err
	}
	if stopErr != nil {
		return stopErr
	}
	return WritePrivate(m.builtFile(name), []byte(name+"\n"))
}

// removeFormerImages removes the images a block had before keep: the
// VMs cloned from them are copies, and stay.
func (m *Machines) removeFormerImages(ctx context.Context, block, keep string, say func(string)) error {
	list, err := m.Driver.List(ctx)
	if err != nil {
		return err
	}
	former := imageOf(block)
	for _, inst := range list {
		if inst.Name == keep || !former.MatchString(inst.Name) {
			continue
		}
		say(fmt.Sprintf("image %s: no longer the image of vm %q, removing it", inst.Name, block))
		if err := m.Remove(ctx, inst.Name); err != nil {
			return err
		}
	}
	return nil
}

// blockedHint says where a build's refused hosts are: the usual reason a
// build fails.
func (m *Machines) blockedHint(name string) string {
	return fmt.Sprintf("If a host was refused, `ateam vm log %s --blocked` names it: add it to the vm block's build_domains", name)
}

// IsImage reports whether a VM's name is an image's.
func IsImage(name string) bool { return strings.HasPrefix(name, ImagePrefix) }
