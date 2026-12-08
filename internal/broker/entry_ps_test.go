package broker

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// ps run outside a sandbox must not print the environment of processes.
func TestPsEnvironmentOptionsAreRefused(t *testing.T) {
	for args, want := range map[string]bool{
		"":               false,
		"aux":            false,
		"-ax":            false,
		"-axo pid,etime": false,
		"-o etime -p 12": false,
		"-oetime":        false,
		"-u eve":         false,
		"-ueve -x":       true,
		"ax -o command":  false,
		"-p 1 extra":     false,
		"-- e":           false,
		"e":              true,
		"auxe":           true,
		"eww":            true,
		"-E":             true,
		"-e":             true,
		"-axE":           true,
		"-ax -E":         true,
		"aux -e":         true,
		"-o pid -E":      true,
		"-p 12 -wwE":     true,
		"-u eve -e":      true,
		"--environment":  true,
	} {
		if got := psShowsEnvironment(strings.Fields(args)); got != want {
			t.Errorf("ps %s: environment option seen = %v, want %v", args, got, want)
		}
	}
	entry, err := ParseEntry("ps * => /bin/ps @ unsandboxed")
	if err != nil || !entry.Guarded() {
		t.Fatalf("the ps entry is guarded: %+v, %v", entry, err)
	}
	if reason := refuses(entry.runFor([]string{"ps", "-axE"})); !strings.Contains(reason, "environment") {
		t.Errorf("ps -axE must be refused: %q", reason)
	}
	if reason := refuses(entry.runFor([]string{"ps", "aux"})); reason != "" {
		t.Errorf("ps aux must run: %q", reason)
	}
	if other, _ := ParseEntry("make test @ unsandboxed"); other.Guarded() || refuses([]string{"make", "-e"}) != "" {
		t.Error("only ps is guarded")
	}
}

// The guard holds in the broker itself: the listed ps runs, but not with
// an option that prints environments.
func TestBrokerRefusesPsWithTheEnvironment(t *testing.T) {
	b, work, _ := fixture(t, "ps * => ./ps")
	script(t, work, "ps", `echo listed "$@"`)
	var stdout, stderr bytes.Buffer
	if code, err := Run(b.Path(), []string{"ps", "aux"}, work, &stdout, &stderr); err != nil || code != 0 || !strings.Contains(stdout.String(), "listed aux") {
		t.Fatalf("ps aux: code %d, %v, %q %q", code, err, stdout.String(), stderr.String())
	}
	_, err := Run(b.Path(), []string{"ps", "-axE"}, work, &stdout, &stderr)
	var refused *Refused
	if !errors.As(err, &refused) || !strings.Contains(refused.Reason, "environment") {
		t.Errorf("ps -axE: %v, want a refusal", err)
	}
}
