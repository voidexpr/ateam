package cmd

import (
	"slices"
	"strings"
	"testing"
)

// Lines as `log show --style compact` prints them. A refusal under
// ateam-fence is two lines, the second fence's tag; another sandbox's
// rule may have a message of its own. The first refusal is as given by
// the owner (2026-12-21); the others were read in a run of the suite
// "refusals" (make test-sandbox, 2026-12-22), the tag lines apart.
const recordedRefusals = `Timestamp               Ty Process[PID:TID]
2026-12-21 21:50:30.407 E  kernel[0:1c99418] (Sandbox) Sandbox: cat(44507) deny(1) file-read-metadata /Users/nicolas/.ssh
CMD64_L3Vzci9iaW4vY2F0IC9Vc2Vycy9uaWNvbGFzLy5zc2gvY29uZmln_END_0dadb945c_SBX
2026-12-22 14:22:24.455 E  kernel[0:2801] (Sandbox) Sandbox: sysctl(24052) deny(1) sysctl-read sysctl.name.1.173
CMD64_c3lzY3RsIC1uIGtlcm4uYm9vdHNlc3Npb251dWlk_END_0dadb945c_SBX
2026-12-22 14:22:24.458 E  kernel[0:2804] (Sandbox) Sandbox: pbpaste(24053) deny(1) system-info vfs.disk-space
CMD64_cGJwYXN0ZQ==_END_0dadb945c_SBX
2026-12-22 14:22:24.460 E  kernel[0:2806] (Sandbox) 1 duplicate report for Sandbox: pbpaste(24053) deny(1) system-info vfs.disk-space
CMD64_cGJwYXN0ZQ==_END_0dadb945c_SBX
2026-12-22 14:22:24.470 E  kernel[0:2809] (Sandbox) Sandbox: pbpaste(24053) deny(1) mach-lookup com.apple.pasteboard.1
CMD64_cGJwYXN0ZQ==_END_0dadb945c_SBX
2026-12-22 14:16:46.155 E  kernel[0:1e61d6c] (Sandbox) 17 duplicate reports for Sandbox: Messages(1257) deny(1) syscall-unix 186
syscall-unix-denied
2026-12-22 14:16:47.000 E  kernel[0:1e61d70] (Sandbox) Sandbox: Google Chrome Helper (Renderer)(44520) deny(1) sysctl-read kern.bootargs
2026-12-22 14:16:48.000 E  kernel[0:1e61d71] (Sandbox) Sandbox: ContextStoreAgent(702) allow file-read-data /private/var/folders/p9/x
2026-12-22 14:16:49.000 Df sandboxd[150:1c99430] some other form
its second line
`

func TestTrimRefusals(t *testing.T) {
	var out strings.Builder
	n, err := trimRefusals(strings.NewReader(recordedRefusals), &out)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"21:50:30 cat(44507) file-read-metadata /Users/nicolas/.ssh",
		"14:22:24 sysctl(24052) sysctl-read sysctl.name.1.173",
		"14:22:24 pbpaste(24053) system-info vfs.disk-space",
		"14:22:24 pbpaste(24053) system-info vfs.disk-space (1 more)",
		"14:22:24 pbpaste(24053) mach-lookup com.apple.pasteboard.1",
		"14:16:46 Messages(1257) syscall-unix 186 (17 more)",
		"14:16:47 Google Chrome Helper (Renderer)(44520) sysctl-read kern.bootargs",
		"14:16:48 ContextStoreAgent(702) allow file-read-data /private/var/folders/p9/x",
		"2026-12-22 14:16:49.000 Df sandboxd[150:1c99430] some other form",
		"its second line",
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
