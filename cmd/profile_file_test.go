package cmd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ateam/internal/runtime"
	"github.com/spf13/cobra"
)

// --profile takes a file by path for every command: the file is read by
// whatever loads the configuration, and stands for the profiles it
// defines, for an unattended run as for a launch.
func TestProfileFileForEveryCommand(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "mine.hcl")
	if err := os.WriteFile(file, []byte(`profile "mine" {
  use     = ["sandbox/ateam-fence/project"]
  domains = ["example.com"]
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { runtime.UseProfileFiles(nil) })

	// The flags of any command: --profile, repeated or with commas, and
	// the flags that end in -profile.
	var profile, codeProfile string
	var launch []string
	cmd := &cobra.Command{Use: "x", RunE: func(*cobra.Command, []string) error { return nil }}
	addProfileFlag(cmd, &profile, "profile", "")
	cmd.Flags().StringVar(&codeProfile, "code-profile", "", "")
	if err := cmd.ParseFlags([]string{"--profile", "dev/go," + file, "--code-profile", "other.hcl"}); err != nil {
		t.Fatal(err)
	}
	files := profileFilesOfFlags(cmd)
	if len(files) != 2 || !slices.Contains(files, file) || !slices.ContainsFunc(files, func(f string) bool { return filepath.Base(f) == "other.hcl" }) {
		t.Fatalf("files of the flags: %v", files)
	}
	launchCmd := &cobra.Command{Use: "y"}
	launchCmd.Flags().StringSliceVar(&launch, "profile", nil, "")
	if err := launchCmd.ParseFlags([]string{"--profile", "dev/go", "--profile", file}); err != nil {
		t.Fatal(err)
	}
	if got := profileFilesOfFlags(launchCmd); len(got) != 1 || got[0] != file {
		t.Errorf("files of a launch's flags: %v", got)
	}

	// Without the file read, its path is said to be missing from the
	// configuration, not taken for a profile's name.
	cfg, err := runtime.Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := resolveRunProfile(cfg, file, noRules); err == nil || !strings.Contains(err.Error(), "not loaded") {
		t.Errorf("a file that was not read: %v", err)
	}

	runtime.UseProfileFiles([]string{file})
	if cfg, err = runtime.Load(nil); err != nil {
		t.Fatal(err)
	}
	prof, _, _, label, err := resolveRunProfile(cfg, file, noRules)
	if err != nil || label != "mine" || len(prof.Domains) != 1 {
		t.Fatalf("the file alone: %v, label %q, %+v", err, label, prof)
	}
	// Composed with names, in order, as `ateam run` composes them.
	prof, _, _, _, err = resolveRunProfile(cfg, "dev/go,"+file, noRules)
	if err != nil || !strings.Contains(strings.Join(prof.Use, ","), "mine") {
		t.Errorf("composed with a name: %v, %+v", err, prof)
	}
	names, got, err := cfg.ExpandProfiles([]string{"dev/go", file})
	if err != nil || len(names) != 2 || names[1] != "mine" || len(got) != 1 {
		t.Errorf("ExpandProfiles: %v %v %v", names, got, err)
	}

	// A file that is not there is an error of the load, for any command.
	runtime.UseProfileFiles([]string{filepath.Join(dir, "gone.hcl")})
	if _, err := runtime.Load(nil); err == nil {
		t.Error("a missing profile file was not said")
	}
}
