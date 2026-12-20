package container

import (
	"slices"
	"strings"
	"testing"
)

// A run resolves {{VAR}} in the prefix of its own clone: the values of the
// profiles' env, set there. The shared container keeps them as written.
func TestSandboxContainerResolvesTemplatesOnItsClone(t *testing.T) {
	shared := &SandboxContainer{Kind: "nono", Prefix: []string{"nono", "run", "--", "/usr/bin/env", "RUN={{EXEC_ID}}", "ATEAM_IN_SANDBOX=1"}}
	clone := shared.Clone()
	clone.ResolveTemplates(strings.NewReplacer("{{EXEC_ID}}", "42"))
	if got := clone.(*SandboxContainer).Prefix; !slices.Equal(got, []string{"nono", "run", "--", "/usr/bin/env", "RUN=42", "ATEAM_IN_SANDBOX=1"}) {
		t.Errorf("clone prefix = %v", got)
	}
	if shared.Prefix[4] != "RUN={{EXEC_ID}}" {
		t.Errorf("the shared container changed: %v", shared.Prefix)
	}
}
