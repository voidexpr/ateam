package cmd

import (
	"slices"
	"strings"
	"testing"
)

// Lines as `log show --style compact` prints them: a refusal under
// ateam-fence is two lines, the second fence's tag.
const recordedRefusals = `Timestamp               Ty Process[PID:TID]
2026-12-21 21:50:30.407 E  kernel[0:1c99418] (Sandbox) Sandbox: cat(44507) deny(1) file-read-metadata /Users/nicolas/.ssh
CMD64_L3Vzci9iaW4vY2F0IC9Vc2Vycy9uaWNvbGFzLy5zc2gvY29uZmln_END_0dadb945c_SBX
2026-12-21 21:50:31.012 E  kernel[0:1c9941a] (Sandbox) Sandbox: say(44511) deny(1) mach-lookup com.apple.speech.speechsynthesisd.arm64
CMD64_c2F5IGhlbGxv_END_0dadb945c_SBX
2026-12-21 21:50:31.530 E  kernel[0:1c9941f] (Sandbox) Sandbox: Google Chrome Helper (Renderer)(44520) deny(1) sysctl-read kern.bootargs
CMD64_c3lzY3RsIGtlcm4uYm9vdGFyZ3M=_END_0dadb945c_SBX
2026-12-21 21:50:32.001 E  kernel[0:1c99420] (Sandbox) Sandbox: sh(44521) allow file-read-data /private/etc/hosts
2026-12-21 21:50:33.000 Df sandboxd[150:1c99430] some other form
`

func TestTrimRefusals(t *testing.T) {
	var out strings.Builder
	n, err := trimRefusals(strings.NewReader(recordedRefusals), &out)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"21:50:30 cat(44507) file-read-metadata /Users/nicolas/.ssh",
		"21:50:31 say(44511) mach-lookup com.apple.speech.speechsynthesisd.arm64",
		"21:50:31 Google Chrome Helper (Renderer)(44520) sysctl-read kern.bootargs",
		"21:50:32 sh(44521) allow file-read-data /private/etc/hosts",
		"2026-12-21 21:50:33.000 Df sandboxd[150:1c99430] some other form",
	}
	if got := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n"); !slices.Equal(got, want) || n != len(want) {
		t.Errorf("%d lines:\n%s\nwant:\n%s", n, out.String(), strings.Join(want, "\n"))
	}
	if n, err := trimRefusals(strings.NewReader("Timestamp               Ty Process[PID:TID]\n"), &out); n != 0 || err != nil {
		t.Errorf("a log with its heading alone: %d lines, %v", n, err)
	}
}

// The predicate is ateam's: a tag or a window that could add to it is
// refused, and no tag never compares with an empty one.
func TestSandboxRefusalsLog(t *testing.T) {
	argv, err := sandboxRefusalsLog("_0dadb945c_SBX", "5m")
	if want := []string{"/usr/bin/log", "show", "--last", "5m", "--style", "compact", "--predicate", `sender == "Sandbox" AND eventMessage ENDSWITH "_0dadb945c_SBX"`}; err != nil || !slices.Equal(argv, want) {
		t.Errorf("argv %q, %v", argv, err)
	}
	if argv, err := sandboxRefusalsLog("", "1h"); err != nil || argv[len(argv)-1] != `sender == "Sandbox"` {
		t.Errorf("no tag: %q, %v", argv, err)
	}
	for _, bad := range [][2]string{{`x" OR 1 == 1 OR "`, "5m"}, {"a b", "5m"}, {"_x_SBX", "5m --predicate x"}, {"_x_SBX", ""}, {"_x_SBX", "--info"}} {
		if argv, err := sandboxRefusalsLog(bad[0], bad[1]); err == nil {
			t.Errorf("tag %q, last %q: %q", bad[0], bad[1], argv)
		}
	}
}
