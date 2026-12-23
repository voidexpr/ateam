package runtime

import (
	"fmt"
	"maps"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ateam/internal/display"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
)

// VMConfig is a top-level `vm` block: the definition of a VM. A VM is not
// a container: it is a resource beside a launch, its image built once,
// cloned for a project, started and stopped on its own. A profile gives a
// launch a VM by a `vm "NAME" {}` block of its own (ProfileVM).
type VMConfig struct {
	Name string
	// Driver is the VM technology; "" for VMDefaultDriver.
	Driver string
	// CreateTemplate is what the VM's image is made of, in the driver's
	// own format (for Lima: a Lima template, as text). CloneImage names
	// instead a stopped VM of the driver to use as the image, which ateam
	// does not build. One or the other.
	CreateTemplate string
	CloneImage     string
	// BuildDomains are the hosts reachable while the image is built.
	BuildDomains []string
	// IdleStop is how long a VM stays up with no launch and no request:
	// a duration, "0" (stops with its last launch) or "never". "" is
	// VMDefaultIdleStop.
	IdleStop string
	// ExportDockerSocket gives a launch the Docker daemon of the VM: its
	// socket, DOCKER_HOST and DOCKER_CONFIG.
	ExportDockerSocket bool
	// Mounts are the folders of this machine the VM sees, at the same
	// path: "PATH" or "PATH:w"; "./" is the launch's working folder.
	// Domains and DenyDomains are the hosts the VM reaches and is
	// refused. DomainProfiles names profiles whose domains and
	// deny_domains count too, and nothing else of them: CurrentProfile is
	// the profile of the command that gets the VM. A profile's vm block
	// adds to the four.
	Mounts, Domains, DenyDomains, DomainProfiles []string
	// Ports are the ports of the VM reachable from this machine's
	// localhost, and no other is: "PORT" or "HOST_PORT:GUEST_PORT"
	// (ParseVMPort). A profile's vm block adds to them.
	Ports []string
	// HostFrom says where each host of Domains comes from, for a VM of a
	// launch (LaunchVMs).
	HostFrom map[string]string

	// gone are the attributes of the block that are no longer read, with
	// where they were written.
	gone map[string]string
}

// The driver of a block that names none, and how long a VM idles before
// it is stopped: it is not.
const (
	VMDefaultDriver   = "lima"
	VMDefaultIdleStop = "never"
)

// ProfileVM is a `vm "NAME" {}` block of a profile: the launch gets the
// VM of that definition for its folder, with these mounts and hosts on
// top of the definition's.
type ProfileVM struct {
	Name                                                string
	Mounts, Domains, DenyDomains, DomainProfiles, Ports []string
}

type hclVM struct {
	DefRange           hcl.Range `hcl:",def_range"`
	Name               string    `hcl:"name,label"`
	Body               hcl.Body  `hcl:",body"`
	Driver             string    `hcl:"driver,optional"`
	CreateTemplate     string    `hcl:"create_template,optional"`
	CloneImage         string    `hcl:"clone_image,optional"`
	BuildDomains       []string  `hcl:"build_domains,optional"`
	IdleStop           string    `hcl:"idle_stop,optional"`
	ExportDockerSocket bool      `hcl:"export_docker_socket,optional"`
	Mounts             []string  `hcl:"mounts,optional"`
	Domains            []string  `hcl:"domains,optional"`
	DenyDomains        []string  `hcl:"deny_domains,optional"`
	DomainProfiles     []string  `hcl:"domain_profiles,optional"`
	Ports              []string  `hcl:"ports,optional"`

	// No longer read: declared so that a config written before gets an
	// error that says what to write (vmGone).
	Template  string   `hcl:"template,optional"`
	From      string   `hcl:"from,optional"`
	Provision []string `hcl:"provision,optional"`
	CPUs      int      `hcl:"cpus,optional"`
	Memory    int      `hcl:"memory,optional"`
	Disk      int      `hcl:"disk,optional"`
}

type hclProfileVM struct {
	DefRange       hcl.Range `hcl:",def_range"`
	Name           string    `hcl:"name,label"`
	Body           hcl.Body  `hcl:",body"`
	Mounts         []string  `hcl:"mounts,optional"`
	Domains        []string  `hcl:"domains,optional"`
	DenyDomains    []string  `hcl:"deny_domains,optional"`
	DomainProfiles []string  `hcl:"domain_profiles,optional"`
	Ports          []string  `hcl:"ports,optional"`
}

var (
	vmSchema, _        = gohcl.ImpliedBodySchema(hclVM{})
	profileVMSchema, _ = gohcl.ImpliedBodySchema(hclProfileVM{})
)

// vmGone says, for each attribute a vm block had before, what to write
// now.
var vmGone = map[string]string{
	"template":  "write the VM's own template in create_template (for Lima: `base: [template:_images/ubuntu-lts]`, then what the VM needs)",
	"from":      "a vm block is no longer built on another: write the whole template in create_template",
	"provision": "write the scripts in the `provision:` list of create_template",
	"cpus":      "write `cpus:` in create_template",
	"memory":    "write `memory:` in create_template",
	"disk":      "write `disk:` in create_template",
}

// mergeVM merges a `vm` block: a later layer sets only the attributes it
// writes, lists replace.
func (c *Config) mergeVM(h hclVM, label string) {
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
		case "driver":
			vc.Driver, value = h.Driver, h.Driver
		case "create_template":
			vc.CreateTemplate, value = h.CreateTemplate, firstLine(h.CreateTemplate)
		case "clone_image":
			vc.CloneImage, value = h.CloneImage, h.CloneImage
		case "build_domains":
			vc.BuildDomains, value = h.BuildDomains, renderList(h.BuildDomains)
		case "idle_stop":
			vc.IdleStop, value = h.IdleStop, h.IdleStop
		case "export_docker_socket":
			vc.ExportDockerSocket, value = h.ExportDockerSocket, strconv.FormatBool(h.ExportDockerSocket)
		case "mounts":
			vc.Mounts, value = h.Mounts, renderList(h.Mounts)
		case "domains":
			vc.Domains, value = h.Domains, renderList(h.Domains)
		case "deny_domains":
			vc.DenyDomains, value = h.DenyDomains, renderList(h.DenyDomains)
		case "domain_profiles":
			vc.DomainProfiles, value = h.DomainProfiles, renderList(h.DomainProfiles)
		case "ports":
			vc.Ports, value = h.Ports, renderList(h.Ports)
		default:
			if vc.gone == nil {
				vc.gone = map[string]string{}
			}
			vc.gone[attr] = fmt.Sprintf("%s:%d", label, line)
			continue
		}
		c.record(key+attr, label, value, line)
	}
	c.VMs[h.Name] = vc
}

// firstLine is the start of a text, for a listing.
func firstLine(s string) string {
	line, rest, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if rest != "" {
		line += " ..."
	}
	return line
}

// mergeProfileVMs merges the vm blocks of a profile block into p: a later
// layer sets only the attributes it writes, lists replace.
func (c *Config) mergeProfileVMs(p *ProfileConfig, blocks []hclProfileVM, label string) {
	for _, h := range blocks {
		i := slices.IndexFunc(p.VMs, func(v ProfileVM) bool { return v.Name == h.Name })
		if i < 0 {
			p.VMs = append(slices.Clone(p.VMs), ProfileVM{Name: h.Name})
			i = len(p.VMs) - 1
		} else {
			p.VMs = slices.Clone(p.VMs)
		}
		key := "profile." + p.Name + ".vm." + h.Name
		c.record(key, label, h.Name, h.DefRange.Start.Line)
		present, _ := presentAttrs(h.Body, profileVMSchema)
		for attr, line := range present {
			var value string
			switch attr {
			case "mounts":
				p.VMs[i].Mounts, value = h.Mounts, renderList(h.Mounts)
			case "domains":
				p.VMs[i].Domains, value = h.Domains, renderList(h.Domains)
			case "deny_domains":
				p.VMs[i].DenyDomains, value = h.DenyDomains, renderList(h.DenyDomains)
			case "domain_profiles":
				p.VMs[i].DomainProfiles, value = h.DomainProfiles, renderList(h.DomainProfiles)
			case "ports":
				p.VMs[i].Ports, value = h.Ports, renderList(h.Ports)
			}
			c.record(key+"."+attr, label, value, line)
		}
	}
}

// addProfileVMs adds the vm blocks of src to those of dst: a block of the
// same name adds its lists to the one there.
func addProfileVMs(dst, src []ProfileVM) []ProfileVM {
	for _, v := range src {
		i := slices.IndexFunc(dst, func(d ProfileVM) bool { return d.Name == v.Name })
		if i < 0 {
			dst = append(dst, ProfileVM{Name: v.Name})
			i = len(dst) - 1
		}
		dst[i] = ProfileVM{
			Name:           v.Name,
			Mounts:         union(dst[i].Mounts, v.Mounts),
			Domains:        union(dst[i].Domains, v.Domains),
			DenyDomains:    union(dst[i].DenyDomains, v.DenyDomains),
			DomainProfiles: union(dst[i].DomainProfiles, v.DomainProfiles),
			Ports:          union(dst[i].Ports, v.Ports),
		}
	}
	return dst
}

// union is the entries of a then those of b, each once, in a list of its
// own.
func union(a, b []string) []string {
	var out []string
	for _, entry := range slices.Concat(a, b) {
		if !slices.Contains(out, entry) {
			out = append(out, entry)
		}
	}
	return out
}

// vmNameRE is a `vm` block's name: it is part of a VM's name, which is
// short (the sockets Lima keeps in a VM's folder).
var vmNameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,14}[a-z0-9])?$`)

// vmImageRE is a clone_image: the name of a VM of the driver.
var vmImageRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

// VMRelayPort is the port of a VM that is never published: its relay's
// (vm.RelayPort, the same number: a test of cmd holds them together).
const VMRelayPort = 61078

// ParseVMPort reads a port of a VM to reach from this machine's
// localhost: "PORT", the same on both sides, "HOST_PORT:GUEST_PORT", or
// "0:GUEST_PORT" for a port of this machine left to ateam (host is 0
// then: vm.AutoPorts gives it its number, which follows the VM's name).
// TCP only.
func ParseVMPort(entry string) (host, guest int, err error) {
	hostText, guestText, two := strings.Cut(entry, ":")
	if !two {
		guestText = hostText
	}
	number := func(text string) (int, error) {
		n, err := strconv.Atoi(text)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != text {
			return 0, fmt.Errorf("port %q: want \"PORT\", \"HOST_PORT:GUEST_PORT\" or \"0:GUEST_PORT\", each port a number from 1 to 65535", entry)
		}
		return n, nil
	}
	if guest, err = number(guestText); err != nil {
		return 0, 0, err
	}
	if guest == VMRelayPort {
		return 0, 0, fmt.Errorf("port %q: %d is the port of a VM's relay, a proxy that asks no password: it is not published on this machine, where anything could then use the VM's hosts", entry, VMRelayPort)
	}
	if two && hostText == "0" {
		return 0, guest, nil
	}
	if host, err = number(hostText); err != nil {
		return 0, 0, err
	}
	if host < 1024 {
		// Lima listens on every address of this machine for such a port
		// on macOS, and filters after: not on 127.0.0.1 alone. On Linux
		// it cannot listen there at all without root.
		return 0, 0, fmt.Errorf("port %q: a port of this machine under 1024 is not forwarded (it could not be held to 127.0.0.1): write another one before the VM's, \"8080:%d\"", entry, guest)
	}
	return host, guest, nil
}

// CheckVMPorts checks the ports of one VM: each is a port (ParseVMPort),
// and no port of this machine or of the VM comes twice (a port of this
// machine left to ateam, "0:GUEST_PORT", is given a number of its own). A VM's port that
// came twice would be reached by the first one only.
func CheckVMPorts(entries []string) error {
	hosts, guests := map[int]string{}, map[int]string{}
	for _, entry := range entries {
		host, guest, err := ParseVMPort(entry)
		if err != nil {
			return err
		}
		if before, ok := hosts[host]; ok && host != 0 {
			return fmt.Errorf("ports %q and %q: the port %d of this machine is given twice", before, entry, host)
		}
		if before, ok := guests[guest]; ok {
			return fmt.Errorf("ports %q and %q: the port %d of the VM is given twice", before, entry, guest)
		}
		hosts[host], guests[guest] = entry, entry
	}
	return nil
}

// ParseIdleStop reads an idle_stop: how long, whether ever (false for
// "never" and for ""). "0" is no wait at all.
func ParseIdleStop(s string) (time.Duration, bool, error) {
	switch s {
	case "", "never":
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
	for _, name := range c.vmNames() {
		vc := c.VMs[name]
		where := func(attr string) string {
			src, _ := c.Source("vm." + name + "." + attr)
			return c.Where(src, display.TildeHome)
		}
		for _, attr := range slices.Sorted(maps.Keys(vc.gone)) {
			return fmt.Errorf("vm %q: %s (%s) is no longer read: %s (CONFIG.md, \"VMs\")", name, attr, vc.gone[attr], vmGone[attr])
		}
		switch {
		case !vmNameRE.MatchString(name):
			return fmt.Errorf("vm %q (%s): want a name of lowercase letters, digits and dashes, at most 16", name, where("name"))
		case vc.Driver != "" && vc.Driver != VMDefaultDriver:
			return fmt.Errorf("vm %q: driver = %q (%s): the one driver there is is %q", name, vc.Driver, where("driver"), VMDefaultDriver)
		case (strings.TrimSpace(vc.CreateTemplate) == "") == (vc.CloneImage == ""):
			return fmt.Errorf("vm %q (%s): want one of create_template (the VM's template, in its driver's format) and clone_image (a stopped VM to use as the image)", name, where("name"))
		case vc.CloneImage != "" && !vmImageRE.MatchString(vc.CloneImage):
			return fmt.Errorf("vm %q: clone_image = %q (%s): want the name of a VM (ateam vm ls)", name, vc.CloneImage, where("clone_image"))
		case vc.CloneImage != "" && len(vc.BuildDomains) > 0:
			return fmt.Errorf("vm %q (%s): build_domains are for an image ateam builds, and clone_image names one it does not", name, where("build_domains"))
		}
		if _, _, err := ParseIdleStop(vc.IdleStop); err != nil {
			return fmt.Errorf("vm %q (%s): %w", name, where("idle_stop"), err)
		}
		if err := CheckVMPorts(vc.Ports); err != nil {
			return fmt.Errorf("vm %q (%s): %w", name, where("ports"), err)
		}
	}
	return nil
}

func (c *Config) vmNames() []string {
	return slices.Sorted(maps.Keys(c.VMs))
}

// validateProfileVMs checks the vm blocks of a composed profile: each
// names a definition, and one at most gives the launch a Docker socket
// (there is one DOCKER_HOST).
func (c *Config) validateProfileVMs(p *ProfileConfig) error {
	if p.gone != "" {
		return fmt.Errorf("profile %q: %s (CONFIG.md, \"VMs\")", p.Name, p.gone)
	}
	exporter := ""
	for _, v := range p.VMs {
		def, ok := c.VMs[v.Name]
		if !ok {
			return fmt.Errorf("profile %q: vm %q: no vm block of that name (known: %s)", p.Name, v.Name, strings.Join(c.vmNames(), ", "))
		}
		for _, name := range slices.Concat(def.DomainProfiles, v.DomainProfiles) {
			if _, ok := c.Profiles[name]; !ok && name != CurrentProfile {
				return fmt.Errorf("profile %q: vm %q: domain_profiles names an unknown profile %q%s", p.Name, v.Name, name, c.unknownProfileHint(name))
			}
		}
		if err := CheckVMPorts(union(def.Ports, v.Ports)); err != nil {
			return fmt.Errorf("profile %q: vm %q: %w", p.Name, v.Name, err)
		}
		if !def.ExportDockerSocket {
			continue
		}
		if exporter != "" {
			return fmt.Errorf("profile %q: vm %q and vm %q both export a Docker socket: a launch has one DOCKER_HOST", p.Name, exporter, v.Name)
		}
		exporter = v.Name
	}
	return nil
}

// inheritable is hosts without what a VM does not take from a profile:
// this machine's localhost (it has its own) and "*", every host, which a
// VM's proxy has no rule for.
func inheritable(hosts []string) []string {
	return slices.DeleteFunc(slices.Clone(hosts), func(entry string) bool {
		host := entry
		if h, _, err := net.SplitHostPort(entry); err == nil {
			host = h
		}
		ip, err := netip.ParseAddr(host)
		return entry == "*" || host == "localhost" || err == nil && ip.IsLoopback()
	})
}

// LaunchVMs returns the VMs a composed profile gives a launch, in the
// order its vm blocks were written: each its definition, with the
// profile's mounts and hosts on top of the definition's.
func (c *Config) LaunchVMs(p *ProfileConfig) ([]VMConfig, error) {
	if err := c.validateProfileVMs(p); err != nil {
		return nil, err
	}
	out := make([]VMConfig, 0, len(p.VMs))
	for _, v := range p.VMs {
		def := c.VMs[v.Name]
		def.Mounts = union(def.Mounts, v.Mounts)
		def.DomainProfiles = union(def.DomainProfiles, v.DomainProfiles)
		def.Ports = union(def.Ports, v.Ports)
		def.HostFrom = map[string]string{}
		own := def.Domains
		def.Domains, def.DenyDomains = nil, union(def.DenyDomains, v.DenyDomains)
		add := func(source string, hosts []string) {
			for _, host := range hosts {
				if _, seen := def.HostFrom[host]; !seen {
					def.HostFrom[host] = source
					def.Domains = append(def.Domains, host)
				}
			}
		}
		add(fmt.Sprintf("vm %q", v.Name), own)
		add("profile", v.Domains)
		for _, name := range def.DomainProfiles {
			from := c.Profiles[name]
			if name == CurrentProfile {
				from = p.withoutAgent()
			} else if from.Unusable != "" {
				return nil, fmt.Errorf("profile %q: vm %q: domain_profiles names the profile %q, which cannot be used: %s", p.Name, v.Name, name, from.Unusable)
			}
			add(name, inheritable(from.Domains))
			def.DenyDomains = union(def.DenyDomains, inheritable(from.DenyDomains))
		}
		if def.Driver == "" {
			def.Driver = VMDefaultDriver
		}
		out = append(out, def)
	}
	return out, nil
}
