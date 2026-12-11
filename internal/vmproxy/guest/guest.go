// Package guest holds what DevVM runs inside a VM, as files.
//
// Written by scripts/sync-devvm-proxy.sh; transparent.sh is DevVM's
// assets/guest/transparent.sh, unedited.
package guest

import _ "embed"

// Transparent is devvm-transparent: in a VM, it gives every name one
// stand-in address and sends what connects there to the VM's proxy, for
// tools that are told no proxy. Run as root: `setup ADDR HOST`, the
// proxy's URL on its input.
//
//go:embed transparent.sh
var Transparent []byte
