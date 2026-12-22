// Package guest holds what DevVM runs inside a VM, as files.
//
// transparent.sh was DevVM's assets/guest/transparent.sh; the relay in
// it is ateam's.
package guest

import _ "embed"

// Transparent is devvm-transparent: in a VM, it gives every name one
// stand-in address and sends what connects there to the VM's proxy, for
// tools that are told no proxy; and it runs the relay, a proxy on the
// VM's loopback that asks no password, for tools that are told one. Run
// as root: `setup ADDR HOST RELAY_HOST`, the proxy's URL on its input.
//
//go:embed transparent.sh
var Transparent []byte
