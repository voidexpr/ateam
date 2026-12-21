package skills

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every skill ateam has is a skill file as Claude Code reads one: a
// header with its name and when to use it, then its text.
func TestTexts(t *testing.T) {
	for _, name := range []string{VM} {
		text, err := Text(name)
		if err != nil {
			t.Fatal(err)
		}
		head, body, ok := strings.Cut(strings.TrimPrefix(string(text), "---\n"), "\n---\n")
		if !strings.HasPrefix(string(text), "---\n") || !ok || strings.TrimSpace(body) == "" {
			t.Fatalf("%s: no header, or no text", name)
		}
		if !strings.Contains(head, "name: "+prefix+name+"\n") || !strings.Contains(head, "\ndescription: ") {
			t.Errorf("%s: header:\n%s", name, head)
		}
	}
	for _, bad := range []string{"", "nope", "../ateam", "VM"} {
		if _, err := Text(bad); err == nil {
			t.Errorf("Text(%q) was taken", bad)
		}
	}
}

// An installed skill is where each agent looks for it (Claude Code,
// Codex), replaces the one before, and keeps itself out of git.
func TestInstall(t *testing.T) {
	work := t.TempDir()
	if err := Install(work, VM, ""); err != nil {
		t.Fatal(err)
	}
	want, _ := Text(VM)
	files := []string{
		filepath.Join(work, ".claude", "skills", "ateam-vm", "SKILL.md"),
		filepath.Join(work, ".agents", "skills", "ateam-vm", "SKILL.md"),
	}
	for _, file := range files {
		if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("the installed skill %s: %v", file, err)
		}
		if ignore, err := os.ReadFile(filepath.Join(filepath.Dir(file), ".gitignore")); err != nil || !strings.Contains(string(ignore), "\n*\n") {
			t.Errorf("the skill's folder does not ignore itself: %q, %v", ignore, err)
		}
		if err := os.WriteFile(file, []byte("edited"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := Install(work, VM, ""); err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if got, _ := os.ReadFile(file); !bytes.Equal(got, want) {
			t.Errorf("a second install kept the edited %s", file)
		}
		if left, _ := filepath.Glob(filepath.Join(filepath.Dir(file), ".skill-*")); len(left) != 0 {
			t.Errorf("temporary files left: %v", left)
		}
	}
	// What is the launch's own comes after the text.
	if err := Install(work, VM, "\n## More\n"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(files[0]); !bytes.Equal(got, append(bytes.Clone(want), "\n## More\n"...)) {
		t.Errorf("the skill with more:\n%s", got)
	}
	// One agent's folder that cannot be written: the other is told all the
	// same, and the error says which was not.
	blocked := t.TempDir()
	if err := os.WriteFile(filepath.Join(blocked, ".claude"), []byte("a file, not a folder"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Install(blocked, VM, ""); err == nil || !strings.Contains(err.Error(), ".claude") {
		t.Errorf("an agent's folder that cannot be made: %v", err)
	}
	if _, err := os.Stat(filepath.Join(blocked, ".agents", "skills", "ateam-vm", "SKILL.md")); err != nil {
		t.Errorf("the other agent was not told: %v", err)
	}
}
