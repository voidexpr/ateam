package proxy

import "testing"

// Written by scripts/sync-devvm-proxy.sh, in place of DevVM's fixture tests:
// ateam has no frozen state of DevVM's releases to read.

// fixtureFile is a file in a VM's run folder of a release's frozen state.
type fixtureFile struct{ path, release, goos string }

// fixtureFiles returns none.
func fixtureFiles(*testing.T, string) []fixtureFile { return nil }
