package proxy

import "testing"

// In place of DevVM's fixture tests, which were not copied:
// ateam has no frozen state of DevVM's releases to read.

// fixtureFile is a file in a VM's run folder of a release's frozen state.
type fixtureFile struct{ path, release, goos string }

// fixtureFiles returns none.
func fixtureFiles(*testing.T, string) []fixtureFile { return nil }
