package vm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/ateam/internal/vmproxy/proxy"
)

// An image is a VM built once from a recipe, stopped, and never started
// again: the VMs that run are clones of it. It is made of layers, each a
// Lima VM of its own: a template, then each recipe built on the one
// before, so two recipes built on the same base share that base.

// Script is a provision script: run as root in the VM while an image is
// built.
type Script struct {
	Name    string
	Content []byte
}

// ImageLayer is one recipe of an image's chain.
type ImageLayer struct {
	// Name is the recipe's.
	Name string
	// Template is the Lima template of the first layer; "" for a layer
	// built on the one before.
	Template string
	// CPUs, Memory (GiB), Disk (GiB): Disk is used by the template's
	// layer alone, a disk does not shrink.
	CPUs, Memory, Disk int
	// BuildDomains are the hosts this layer adds to what the VM reaches
	// while it is built.
	BuildDomains []string
	Scripts      []Script
}

// imageKey names what an image layer is made of: the key of the layer it
// is built on, its template, its scripts and the hosts they reach. An
// image is rebuilt when its key changes, and with it the ones built on
// it.
func imageKey(parent string, l ImageLayer) string {
	h := sha256.New()
	field := func(parts ...string) {
		for _, p := range parts {
			fmt.Fprintf(h, "%d:%s\n", len(p), p)
		}
	}
	field("ateam-vm-image-1", parent, l.Template)
	field(l.BuildDomains...)
	for _, s := range l.Scripts {
		field("script", s.Name, string(s.Content))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ImagePrefix starts the Lima name of every image.
const ImagePrefix = "img-"

// ImageNames returns the Lima name of each layer of chain, the template's
// first: "img-NAME-KEY", the last being the image itself.
func ImageNames(chain []ImageLayer) []string {
	names := make([]string, len(chain))
	key := ""
	for i, l := range chain {
		key = imageKey(key, l)
		names[i] = ImagePrefix + l.Name + "-" + key[:8]
	}
	return names
}

// builtFile marks an image whose build ended well: a VM without it is a
// build that failed, and is made again.
func (m *Machines) builtFile(name string) string { return filepath.Join(m.dir(name), "built") }

// BuildImage returns the Lima name of the image of chain, a stopped VM,
// building each layer that is missing: created from its template or
// cloned from the layer before, started with its network held to the
// build hosts of the chain so far, its scripts run as root, stopped.
// say gets a line for each step that takes time; nil for none.
func (m *Machines) BuildImage(ctx context.Context, chain []ImageLayer, say func(string)) (string, error) {
	if len(chain) == 0 || chain[0].Template == "" {
		return "", fmt.Errorf("an image starts from a template")
	}
	if say == nil {
		say = func(string) {}
	}
	names := ImageNames(chain)
	var hosts []string
	for i, layer := range chain {
		name := names[i]
		hosts = append(hosts, layer.BuildDomains...)
		if err := CheckName(name); err != nil {
			return "", err
		}
		inst, found, err := m.Lima.Find(ctx, name)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(m.builtFile(name)); found && err == nil {
			if inst.Status != "Stopped" {
				return "", fmt.Errorf("the image %s is %s: an image stays stopped (ateam vm stop %s)", name, inst.Status, name)
			}
			continue
		}
		if found {
			say(fmt.Sprintf("the image %s was left unfinished: removing it", name))
			if err := m.Remove(ctx, name); err != nil {
				return "", err
			}
		}
		parent := ""
		if i > 0 {
			parent = names[i-1]
		}
		if err := m.buildLayer(ctx, name, parent, layer, hosts, say); err != nil {
			return "", fmt.Errorf("building the image %s (vm %q): %w\nThe VM is kept as it failed, stopped, and is made again at the next build (LIMA_HOME=%s limactl shell %s, after a start, to look)", name, layer.Name, err, m.Lima.Home, name)
		}
	}
	return names[len(names)-1], nil
}

func (m *Machines) buildLayer(ctx context.Context, name, parent string, layer ImageLayer, hosts []string, say func(string)) error {
	port, err := freePort()
	if err != nil {
		return err
	}
	if parent == "" {
		say(fmt.Sprintf("image %s: creating it from Lima's template %s (its disk image is downloaded once)", name, layer.Template))
		err = m.Lima.Create(ctx, name, layer, port)
	} else {
		say(fmt.Sprintf("image %s: cloning %s", name, parent))
		if err = m.Lima.Clone(ctx, parent, name, nil, port); err == nil {
			err = m.Lima.Edit(ctx, name, fmt.Sprintf(".cpus = %d", layer.CPUs), fmt.Sprintf(`.memory = "%dGiB"`, layer.Memory))
		}
	}
	if err != nil {
		return err
	}
	say(fmt.Sprintf("image %s: starting it, its network held to %d build host(s)", name, len(hosts)))
	if _, err := m.Up(ctx, RunSpec{UpSpec: UpSpec{Name: name}, Allow: hosts, SetHosts: true}); err != nil {
		return err
	}
	stop := func() error { return m.Stop(context.WithoutCancel(ctx), name) }
	guestURL, err := m.guestProxyURL(name)
	if err != nil {
		_ = stop()
		return err
	}
	for _, s := range layer.Scripts {
		say(fmt.Sprintf("image %s: running %s", name, s.Name))
		// sudo gives a command none of the caller's environment: the
		// script is told the VM's proxy here.
		_, err := m.Lima.Shell(ctx, name, bytes.NewReader(s.Content), "sudo", "env",
			"HTTP_PROXY="+guestURL, "HTTPS_PROXY="+guestURL, "http_proxy="+guestURL, "https_proxy="+guestURL,
			"NO_PROXY=localhost,127.0.0.1", "no_proxy=localhost,127.0.0.1",
			// Its output beside its errors: shown when asked for, and
			// the end of it in the error when it fails.
			"sh", "-c", "exec sh -s >&2")
		if err != nil {
			_ = stop()
			return fmt.Errorf("%s: %w\n%s", s.Name, err, m.blockedHint(name))
		}
	}
	if err := stop(); err != nil {
		return err
	}
	return writePrivate(m.builtFile(name), []byte(name+"\n"))
}

// blockedHint says what a build was refused, when it was: the usual
// reason a script fails.
func (m *Machines) blockedHint(name string) string {
	return fmt.Sprintf("If a host was refused, `ateam vm log %s --blocked` names it: add it to the vm block's build_domains", name)
}

// guestProxyURL is the proxy of a VM ateam started confined, as the VM
// names it, password included.
func (m *Machines) guestProxyURL(name string) (string, error) {
	cfg, err := proxy.ReadConfig(filepath.Join(m.dir(name), "proxy.json"))
	if err != nil {
		return "", fmt.Errorf("the proxy of the VM %s: %w", name, err)
	}
	at := ProxyInVM
	if m.goos() != "linux" {
		_, port, err := net.SplitHostPort(cfg.Listen)
		if err != nil {
			return "", err
		}
		at = net.JoinHostPort(HostInVM, port)
	}
	return "http://" + ProxyUser + ":" + cfg.Password.Reveal() + "@" + at, nil
}

// IsImage reports whether a Lima VM's name is an image's.
func IsImage(name string) bool { return strings.HasPrefix(name, ImagePrefix) }
