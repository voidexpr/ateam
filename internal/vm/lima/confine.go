package lima

import (
	"bytes"
	"text/template"

	"github.com/ateam/internal/vm"
)

// The macOS sandbox of Lima's host process for a VM (its "hostagent"),
// through which all of the VM's traffic leaves this machine. The shape is
// DevVM's (internal/backend/lima/seatbelt.go, MIT): everything allowed,
// then the network closed but what the VM's own working needs and the one
// port of its proxy. Root in the VM cannot change it: the rule is on a
// process of this machine.
//
// It limits the network only. A host process taken over from the guest
// still reads and writes the user's files: tightening it is a later step
// (plans/feature_vm_remaining_work.md, phase 4).
var hostagentTmpl = template.Must(template.New("sb").Funcs(template.FuncMap{"sb": vm.SeatbeltString}).Parse(`(version 1)
(allow default)
(deny network-outbound)
(allow network-outbound (remote unix-socket (subpath {{sb .LimaDir}})))
(deny mach-lookup (global-name "com.apple.dnssd.service"))
(allow network-outbound (remote ip "localhost:{{.SSHPort}}"))
(allow network-outbound (remote ip "localhost:{{.ProxyPort}}"))
(deny network-bind)
(allow network-bind (local tcp "localhost:{{.SSHPort}}"))
(allow network-bind (local unix-socket (subpath {{sb .LimaDir}})))
{{range .Ports}}(allow network-bind (local tcp "localhost:{{.Host}}"))
{{end}}`))

// hostagentProfile is the Seatbelt profile limactl starts a VM under:
// limaDir is the VM's Lima folder, where its sockets are, sshPort the
// port Lima reaches the VM's ssh on, proxyPort the VM's proxy's. ports
// are the VM's ports to publish: Lima's host process listens itself on
// each, on this machine, and carries a connection to its agent in the
// guest over the link it already has (a vsock with vz, a socket of the
// VM's folder with QEMU). So a bind is all a port opens here.
func hostagentProfile(limaDir string, sshPort, proxyPort int, ports []vm.Port) string {
	var b bytes.Buffer
	_ = hostagentTmpl.Execute(&b, struct {
		LimaDir            string
		SSHPort, ProxyPort int
		Ports              []vm.Port
	}{vm.Physical(limaDir), sshPort, proxyPort, ports})
	return b.String()
}
