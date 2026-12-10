package runtime

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ateam/defaults"
	"github.com/ateam/internal/display"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
)

// VMConfig is a `vm` block: the recipe of a VM image. A VM is not a
// container: it is a resource beside a launch, built once, cloned for a
// project, started and stopped on its own.
type VMConfig struct {
	Name string
	// Template is the Lima template the image starts from; From the `vm`
	// whose image it is built on. One or the other.
	Template string
	From     string
	// CPUs, Memory (GiB) and Disk (GiB, a ceiling); 0: the parent's, or
	// the defaults for a template.
	CPUs, Memory, Disk int
	// IdleStop is how long a VM stays up with no launch and no request:
	// a duration, "0" (stops with its last launch) or "never". "": the
	// parent's.
	IdleStop string
	// BuildDomains are the hosts reachable while the image is built, on
	// top of the parents'.
	BuildDomains []string
	// Provision are the scripts run in the VM, as root, while the image
	// is built: paths relative to the file that wrote the list.
	Provision []string
	// provisionDir is the folder of that file; "" for the built-in
	// defaults, whose scripts are embedded.
	provisionDir      string
	provisionEmbedded bool
}

// The sizes of a VM made from a template that names none, and how long a
// VM idles before it is stopped.
const (
	VMDefaultCPUs     = 2
	VMDefaultMemory   = 4
	VMDefaultDisk     = 20
	VMDefaultIdleStop = "30m"
)

type hclVM struct {
	DefRange     hcl.Range `hcl:",def_range"`
	Name         string    `hcl:"name,label"`
	Body         hcl.Body  `hcl:",body"`
	Template     string    `hcl:"template,optional"`
	From         string    `hcl:"from,optional"`
	CPUs         int       `hcl:"cpus,optional"`
	Memory       int       `hcl:"memory,optional"`
	Disk         int       `hcl:"disk,optional"`
	IdleStop     string    `hcl:"idle_stop,optional"`
	BuildDomains []string  `hcl:"build_domains,optional"`
	Provision    []string  `hcl:"provision,optional"`
}

var vmSchema, _ = gohcl.ImpliedBodySchema(hclVM{})

// mergeVM merges a `vm` block of the file filename: a later layer sets
// only the attributes it writes, lists replace.
func (c *Config) mergeVM(h hclVM, filename, label string) {
	vc := c.VMs[h.Name]
	vc.Name = h.Name
	key := "vm." + h.Name + "."
	if _, seen := c.VMs[h.Name]; !seen {
		c.record(key+"name", label, h.Name, h.DefRange.Start.Line)
	}
	present, _ := presentAttrs(h.Body, vmSchema)
	for attr, line := range present {
		var value string
		switch attr {
		case "template":
			vc.Template, value = h.Template, h.Template
		case "from":
			vc.From, value = h.From, h.From
		case "cpus":
			vc.CPUs, value = h.CPUs, strconv.Itoa(h.CPUs)
		case "memory":
			vc.Memory, value = h.Memory, strconv.Itoa(h.Memory)
		case "disk":
			vc.Disk, value = h.Disk, strconv.Itoa(h.Disk)
		case "idle_stop":
			vc.IdleStop, value = h.IdleStop, h.IdleStop
		case "build_domains":
			vc.BuildDomains, value = h.BuildDomains, renderList(h.BuildDomains)
		case "provision":
			vc.Provision, value = h.Provision, renderList(h.Provision)
			vc.provisionEmbedded = label == BuiltinLayer
			vc.provisionDir = filepath.Dir(filename)
		}
		c.record(key+attr, label, value, line)
	}
	c.VMs[h.Name] = vc
}

// vmNameRE is a `vm` block's name: it is part of a Lima VM's name, which
// is short (the sockets Lima keeps in a VM's folder).
var vmNameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,14}[a-z0-9])?$`)

// ParseIdleStop reads an idle_stop: how long, whether ever (false for
// "never"). "0" is no wait at all.
func ParseIdleStop(s string) (time.Duration, bool, error) {
	switch s {
	case "never":
		return 0, false, nil
	case "0":
		return 0, true, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, false, fmt.Errorf("idle_stop %q: want a duration (\"30m\"), \"0\" or \"never\"", s)
	}
	return d, true, nil
}

func (c *Config) validateVMs() error {
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for n := range c.VMs {
			if !yield(n) {
				return
			}
		}
	}) {
		vc := c.VMs[name]
		where := func(attr string) string {
			src, _ := c.Source("vm." + name + "." + attr)
			return c.Where(src, display.TildeHome)
		}
		switch {
		case !vmNameRE.MatchString(name):
			return fmt.Errorf("vm %q (%s): want a name of lowercase letters, digits and dashes, at most 16", name, where("name"))
		case (vc.Template == "") == (vc.From == ""):
			return fmt.Errorf("vm %q (%s): want one of template (a Lima template) and from (another vm)", name, where("name"))
		case vc.CPUs < 0 || vc.Memory < 0 || vc.Disk < 0:
			return fmt.Errorf("vm %q (%s): cpus, memory and disk are positive numbers", name, where("name"))
		}
		if vc.Template != "" && !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`).MatchString(vc.Template) {
			return fmt.Errorf("vm %q: template %q (%s): want the name of a Lima template, as in `limactl create template:NAME`", name, vc.Template, where("template"))
		}
		if vc.IdleStop != "" {
			if _, _, err := ParseIdleStop(vc.IdleStop); err != nil {
				return fmt.Errorf("vm %q (%s): %w", name, where("idle_stop"), err)
			}
		}
		for _, p := range vc.Provision {
			if p == "" || filepath.IsAbs(p) || !filepath.IsLocal(p) {
				return fmt.Errorf("vm %q: provision %q (%s): want a path under the folder of the file that names it", name, p, where("provision"))
			}
		}
		// The chain of from ends at a template.
		seen := map[string]bool{name: true}
		for at := vc; at.From != ""; {
			parent, ok := c.VMs[at.From]
			if !ok {
				return fmt.Errorf("vm %q: from = %q (%s): no vm of that name", at.Name, at.From, where("from"))
			}
			if seen[parent.Name] {
				return fmt.Errorf("vm %q: its from chain comes back to %q", name, parent.Name)
			}
			seen[parent.Name] = true
			at = parent
		}
	}
	return nil
}

// VMScript is a provision script, by the name its block gave it.
type VMScript struct {
	Name    string
	Content []byte
}

// VMLayer is a `vm` block as it is built: its sizes and idle stop with
// what it inherits through from, and its scripts read.
type VMLayer struct {
	VMConfig
	Scripts []VMScript
}

// VMChain returns the `vm` name and the ones it is built on, the template
// one first: what builds its image, in order.
func (c *Config) VMChain(name string) ([]VMLayer, error) {
	if _, ok := c.VMs[name]; !ok {
		var known []string
		for n := range c.VMs {
			known = append(known, n)
		}
		slices.Sort(known)
		return nil, fmt.Errorf("no vm named %q (known: %s)", name, strings.Join(known, ", "))
	}
	var chain []VMLayer
	for at := name; at != ""; at = c.VMs[at].From {
		vc := c.VMs[at]
		layer := VMLayer{VMConfig: vc}
		for _, p := range vc.Provision {
			var data []byte
			var err error
			if vc.provisionEmbedded {
				data, err = defaults.FS.ReadFile(filepath.ToSlash(p))
			} else {
				data, err = os.ReadFile(filepath.Join(vc.provisionDir, p))
			}
			if err != nil {
				return nil, fmt.Errorf("vm %q: provision script %q: %w", at, p, err)
			}
			layer.Scripts = append(layer.Scripts, VMScript{Name: p, Content: data})
		}
		chain = append(chain, layer)
	}
	slices.Reverse(chain)
	// Sizes and idle stop come down the chain.
	cpus, memory, disk, idle := VMDefaultCPUs, VMDefaultMemory, VMDefaultDisk, VMDefaultIdleStop
	for i := range chain {
		l := &chain[i]
		if l.CPUs == 0 {
			l.CPUs = cpus
		}
		if l.Memory == 0 {
			l.Memory = memory
		}
		if l.Disk == 0 {
			l.Disk = disk
		}
		if l.IdleStop == "" {
			l.IdleStop = idle
		}
		cpus, memory, disk, idle = l.CPUs, l.Memory, l.Disk, l.IdleStop
	}
	return chain, nil
}
