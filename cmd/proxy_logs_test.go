package cmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fencesandbox/fence/pkg/fence"
)

// The decisions of a folder's proxies, a sandboxed command's and a VM's,
// merged in the order they were made, each line naming its proxy; the
// proxies of another folder are left out unless asked for.
func TestProxyLogsMerge(t *testing.T) {
	home := t.TempDir()
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, "state", "proxy", "app-0a1b2c-sandbox", "20261210T100000-1", "logs", "network.jsonl"),
		`{"time":"2026-12-10T10:00:02Z","vm":"app-0a1b2c-sandbox","event":"tunnel","host":"api.example.com","port":443,"rule":"api.example.com"}`+"\n"+
			`{"time":"2026-12-10T10:00:05Z","vm":"app-0a1b2c-sandbox","event":"blocked","host":"other.example","port":443,"reason":"not on the allowlist"}`+"\n"+
			`{"time":"2026-12-10T10:00:09Z","vm":"app-0a1b2c-sandbox","event":"tun`) // being written
	write(filepath.Join(home, "state", "vm", "app-0a1b2c-docker", "logs", "network.jsonl"),
		`{"time":"2026-12-10T10:00:03Z","vm":"app-0a1b2c-docker","event":"blocked","host":"deb.debian.org","port":80,"reason":"not on the allowlist"}`+"\n")
	write(filepath.Join(home, "state", "vm", "web-ffffff-docker", "logs", "network.jsonl"),
		`{"time":"2026-12-10T10:00:01Z","vm":"web-ffffff-docker","event":"tunnel","host":"x.example","port":443}`+"\n")

	lines, err := proxyLogLines(proxyLogFiles(home, "app-0a1b2c-"))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for _, l := range lines {
		printProxyEvent(&out, l.raw, l.event, false, false, true)
	}
	want := "2026-12-10T10:00:02Z  app-0a1b2c-sandbox           tunnel    api.example.com:443  (api.example.com)\n" +
		"2026-12-10T10:00:03Z  app-0a1b2c-docker            blocked   deb.debian.org:80  (not on the allowlist)\n" +
		"2026-12-10T10:00:05Z  app-0a1b2c-sandbox           blocked   other.example:443  (not on the allowlist)\n"
	if out.String() != want {
		t.Errorf("got:\n%swant:\n%s", out.String(), want)
	}
	if all, _ := proxyLogLines(proxyLogFiles(home, "")); len(all) != 4 || all[0].event.Host != "x.example" {
		t.Errorf("every folder: %d lines", len(all))
	}
}

// A command with no host has no proxy, and a list ateam's proxy cannot
// hold stays fence's: neither starts anything.
func TestSandboxProxyNotStarted(t *testing.T) {
	shortHome(t)
	work := t.TempDir()
	cfg := &fence.Config{}
	stop, err := startSandboxProxy(context.Background(), cfg, work)
	if err != nil || cfg.Network.UpstreamProxy != "" {
		t.Fatalf("no host: %v, %+v", err, cfg.Network)
	}
	stop()
	cfg.Network.AllowedDomains = []string{"*"}
	if _, err := startSandboxProxy(context.Background(), cfg, work); err != nil || cfg.Network.UpstreamProxy != "" || len(cfg.Network.AllowedDomains) != 1 {
		t.Fatalf("every host: %v, %+v", err, cfg.Network)
	}
	if dirExists(proxyStateDir()) {
		t.Error("a proxy's folder was made for a command that has none")
	}
	if name := sandboxProxyName("/x/My App"); !strings.HasPrefix(name, "my-app-") || !strings.HasSuffix(name, "-sandbox") {
		t.Errorf("name: %s", name)
	}
}

func TestPruneSandboxProxies(t *testing.T) {
	base := t.TempDir()
	for i := range sandboxProxyKept + 3 {
		if err := os.Mkdir(filepath.Join(base, "20261210T1000"+string(rune('0'+i/10))+string(rune('0'+i%10))+"-1"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	pruneSandboxProxies(base)
	left, _ := os.ReadDir(base)
	if len(left) != sandboxProxyKept || left[0].Name() != "20261210T100003-1" {
		t.Errorf("%d left, the oldest %s", len(left), left[0].Name())
	}
}
