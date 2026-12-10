package daemon

import (
	"testing"

	"github.com/ateam/internal/vmproxy/leaktest"
)

// TestMain fails the tests if a goroutine of theirs outlives them.
func TestMain(m *testing.M) { leaktest.Main(m) }
