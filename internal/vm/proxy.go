package vm

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/ateam/internal/vmproxy/proxy"
	"github.com/ateam/internal/vmproxy/redact"
	"github.com/ateam/internal/vmproxy/vmname"
)

// ProxyUser is the user name of a proxy URL: the proxy checks the
// password alone, and this is the name its clients are given.
const ProxyUser = proxy.ProxyUser

// ProxySpec is what a VM's proxy runs with.
type ProxySpec struct {
	// Name names the VM in the proxy's log lines.
	Name string
	// Dir is the proxy's own folder: its config, its policy file and its
	// logs. Made when missing, for the user alone.
	Dir string
	// Listen is the loopback address and port it listens on.
	Listen string
	// Allow and Deny are the profile's domains and deny_domains.
	Allow, Deny []string
	// Lifeline is the pid file of the VM's host process: the proxy ends
	// when that process does. "" for a proxy that runs until it is stopped.
	Lifeline string
	// Foreground sends the event log to the proxy's output and its own
	// log to its error output, not to files in Dir.
	Foreground bool
	// KeepPolicy leaves a policy file that is already there as it is, and
	// ignores Allow and Deny: for a start that was given no entries, which
	// must not empty the list of the start before.
	KeepPolicy bool
	// Upstream is the proxy this machine itself is behind (EnvUpstream):
	// what the list allows goes through it. nil: connections are direct.
	Upstream *proxy.Upstream
}

// EnvUpstream reads the proxy this process is behind from its
// environment (HTTPS_PROXY, HTTP_PROXY, NO_PROXY, upper case first), as
// getenv gives it: a company's proxy, or the proxy of the VM of ateam's
// that ateam runs in. A proxy of ateam's then sends what its list allows
// through it, where a direct connection would reach nothing. nil when
// the environment names none. skipped are the variables whose proxy is
// of a kind that cannot be an upstream (socks5://, https://).
func EnvUpstream(getenv func(string) string) (up *proxy.Upstream, skipped []string) {
	first := func(names ...string) string {
		for _, name := range names {
			value := strings.TrimSpace(getenv(name))
			if value == "" {
				continue
			}
			if _, err := proxy.ParseUpstream(value); err != nil {
				skipped = append(skipped, name)
				continue
			}
			return value
		}
		return ""
	}
	u := proxy.Upstream{HTTPS: first("HTTPS_PROXY", "https_proxy"), HTTP: first("HTTP_PROXY", "http_proxy")}
	if u.HTTPS == "" && u.HTTP == "" {
		return nil, skipped
	}
	if u.NoProxy = getenv("NO_PROXY"); u.NoProxy == "" {
		u.NoProxy = getenv("no_proxy")
	}
	return &u, skipped
}

// ProxyFiles are the files of a written proxy, and how to reach it.
type ProxyFiles struct {
	Config string // what `-config` takes
	Policy string
	Log    string // the event log, JSON lines; "" in the foreground
	// URL is the proxy as a client on this machine names it, password
	// included: not for a log.
	URL string
}

// WriteProxy writes the config and the policy file of a proxy into
// spec.Dir, for the user alone, and returns where they are. A config
// already there keeps its password, so that a VM told the proxy's URL
// once is not told another at each start.
func WriteProxy(spec ProxySpec) (ProxyFiles, error) {
	name, err := vmname.ParseListed(spec.Name)
	if err != nil {
		return ProxyFiles{}, err
	}
	text, err := PolicyText(spec.Allow, spec.Deny)
	if err != nil {
		return ProxyFiles{}, err
	}
	if err := os.MkdirAll(spec.Dir, 0o700); err != nil {
		return ProxyFiles{}, err
	}
	files := ProxyFiles{Config: filepath.Join(spec.Dir, "proxy.json"), Policy: filepath.Join(spec.Dir, "policy")}
	writePolicy := true
	if spec.KeepPolicy {
		if _, err := os.Stat(files.Policy); err == nil {
			writePolicy = false
		}
	}
	password := ""
	if old, err := proxy.ReadConfig(files.Config); err == nil {
		password = old.Password.Reveal()
	}
	if password == "" {
		raw := make([]byte, 24)
		if _, err := rand.Read(raw); err != nil {
			return ProxyFiles{}, err
		}
		password = hex.EncodeToString(raw)
	}
	cfg := proxy.Config{
		Listen: spec.Listen, VM: name, Password: redact.NewSecret(password),
		Policies: []string{files.Policy}, Lifeline: spec.Lifeline, Upstream: spec.Upstream,
	}
	if !spec.Foreground {
		if err := os.MkdirAll(LogDir(spec.Dir), 0o700); err != nil {
			return ProxyFiles{}, err
		}
		files.Log = filepath.Join(LogDir(spec.Dir), "network.jsonl")
		cfg.Log, cfg.ProxyLog = files.Log, filepath.Join(LogDir(spec.Dir), "proxy.log")
	}
	if writePolicy {
		if err := WritePrivate(files.Policy, []byte(text)); err != nil {
			return ProxyFiles{}, err
		}
	}
	if err := WritePrivate(files.Config, cfg.Encode()); err != nil {
		return ProxyFiles{}, err
	}
	// The proxy reads its config more strictly than it was written: said
	// here, where the cause is known, not at its start.
	if _, err := proxy.ReadConfig(files.Config); err != nil {
		return ProxyFiles{}, fmt.Errorf("the proxy's config: %w", err)
	}
	files.URL = "http://" + ProxyUser + ":" + password + "@" + spec.Listen
	return files, nil
}

// SOCKSURL is a proxy's URL as a SOCKS client names it, from its HTTP
// one: the same port takes both, and the proxy resolves the name.
func SOCKSURL(httpURL string) string { return "socks5h" + strings.TrimPrefix(httpURL, "http") }

// LogDir is where the proxy of the VM kept in dir writes its logs: a
// folder of their own, the one folder the proxy's child reads and writes.
// The config, with the proxy's password, is beside it and out of the
// child's reach: the proxy checks that at each start.
func LogDir(dir string) string { return filepath.Join(dir, "logs") }

// WritePrivate writes a file whole, readable and writable by the user
// alone, through a rename: the proxy reads its files again while it runs
// and must never see half of one.
func WritePrivate(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// FreeLoopbackPort returns a loopback address with a port that is free
// now, for a proxy to listen on.
func FreeLoopbackPort() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer ln.Close()
	return ln.Addr().String(), nil
}
