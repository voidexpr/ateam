package container

import (
	"os"
	"testing"

	"github.com/ateam/internal/testenv"
)

// TestMain isolates the tests from the developer's home and from the
// variables of an ateam launch they may run in.
func TestMain(m *testing.M) {
	os.Exit(testenv.RunWithTempHome(m))
}
