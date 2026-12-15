package vm

// The macOS sandbox of a proxy's child, adapted from DevVM's
// internal/seatbelt (seatbelt.go, proxychild.go) and internal/paths
// (resolve.go), MIT, Copyright (c) 2026 w3cj: see
// internal/vmproxy/LICENSE. They are not copied with the proxy because
// they import DevVM's own paths and messages.

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"

	"github.com/ateam/internal/vmproxy/proxy"
)

// SandboxExec is macOS's sandbox-exec, by its full path: never one found
// on PATH.
const SandboxExec = "/usr/bin/sandbox-exec"

// ProxyChildSandbox is the command that starts a proxy's child confined
// to what it needs, for proxy.IO.Seatbelt: sandbox-exec and the child's
// profile, given as an argument, so it is never a file on disk. The error
// is fs.ErrNotExist when sandbox-exec is not there.
func ProxyChildSandbox(n proxy.ChildNeeds) ([]string, error) {
	if _, err := os.Stat(SandboxExec); err != nil {
		return nil, err
	}
	p, err := childProfile(n)
	if err != nil {
		return nil, err
	}
	return []string{SandboxExec, "-p", p}, nil
}

// SeatbeltString quotes s as a Seatbelt string: backslashes and double quotes
// escaped, so s cannot end the string.
func SeatbeltString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// Physical returns path with its symlinks resolved, as far as it exists:
// Seatbelt sees real paths.
func Physical(path string) string {
	rest := ""
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(r, rest)
		}
		if filepath.Dir(p) == p {
			return path
		}
		rest = filepath.Join(filepath.Base(p), rest)
	}
}

// physicalParent returns path with its folder's symlinks resolved and its
// last element as named.
func physicalParent(path string) string {
	if d, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		return filepath.Join(d, filepath.Base(path))
	}
	return filepath.Clean(path)
}

// linksMax bounds how many links linksOf follows, as the system's own
// lookups do.
const linksMax = 32

// linksOf are the symbolic links a lookup of p goes through, p itself
// included when it is one, and those on the way to each link's target:
// a sandboxed lookup through a link needs its metadata.
func linksOf(p string) []string {
	var out []string
	seen := map[string]bool{}
	todo := []string{filepath.Clean(p)}
	for len(todo) > 0 && len(seen) < linksMax {
		q := todo[0]
		todo = todo[1:]
		for ; ; q = filepath.Dir(q) {
			if fi, err := os.Lstat(q); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
				l := physicalParent(q)
				if !seen[l] {
					seen[l] = true
					out = append(out, l)
					if t, err := os.Readlink(q); err == nil {
						if !filepath.IsAbs(t) {
							t = filepath.Join(filepath.Dir(l), t)
						}
						todo = append(todo, filepath.Clean(t))
					}
				}
			}
			if filepath.Dir(q) == q {
				break
			}
		}
	}
	return out
}

// The child's profile denies everything it does not allow: no read of the
// home folder, no keychain, no network out at all (the broker looks up
// its names, opens its connections and hands them over), no bind, no
// fork, no exec but its own start, no signal but to itself, no look at
// another process. dyld-support.sb is the system's own rules for starting
// a program. Its folders take regular files alone.
var childTmpl = template.Must(template.New("sb").Funcs(template.FuncMap{"sb": SeatbeltString}).Parse(`(version 1)
(deny default)
(import "dyld-support.sb")
(allow file-read* file-map-executable (subpath "/usr/lib") (subpath "/System/Library"))
(allow process-exec (literal {{sb .Exe}}))
(allow file-read* (literal {{sb .Exe}}))
(allow file-read-metadata (literal {{sb .ExeDir}}))
(allow file-read-metadata (literal "/etc") (literal "/var") (literal "/tmp"))
(allow file-read* (literal "/private/etc/localtime") (subpath "/private/var/db/timezone") (subpath "/usr/share/zoneinfo"))
(allow sysctl-read)
(deny sysctl-read (sysctl-name-prefix "kern.proc"))
(deny process-info* (target others))
(deny process-info-listpids)
(allow mach-lookup (global-name "com.apple.trustd") (global-name "com.apple.trustd.agent"))
(allow signal (target self))
{{- range .Dirs}}
(allow file-read* file-write* (subpath {{sb .}}))
(deny file-write-create (require-all (subpath {{sb .}}) (require-not (vnode-type REGULAR-FILE))))
{{- end}}
(deny file-link)
(deny file-write-flags file-write-acl file-write-owner file-write-setugid file-write-xattr)
(deny file-write-unlink (vnode-type DIRECTORY))
{{- range .Files}}
(allow file-read-metadata (literal {{sb .}}))
{{- end}}
{{- range .Links}}
(allow file-read-metadata (literal {{sb .}}))
{{- end}}
`))

// childProfile is the Seatbelt profile of a proxy's child that needs n.
// A path that is not absolute, or that is or resolves to the root, which
// would open the whole disk, is refused.
func childProfile(n proxy.ChildNeeds) (string, error) {
	data := struct {
		Exe, ExeDir        string
		Dirs, Files, Links []string
	}{Exe: n.Exe, ExeDir: filepath.Dir(n.Exe)}
	if err := checkChildPath(n.Exe, n.Exe); err != nil {
		return "", err
	}
	for _, d := range n.Folders {
		r := Physical(d)
		if err := checkChildPath(d, r); err != nil {
			return "", err
		}
		data.Dirs = append(data.Dirs, r)
		data.Links = append(data.Links, linksOf(d)...)
	}
	for _, f := range n.Watched {
		pp := physicalParent(f)
		if err := checkChildPath(f, pp); err != nil {
			return "", err
		}
		data.Files = append(data.Files, pp)
		if r := Physical(f); r != pp {
			data.Files = append(data.Files, r) // a link's target, which a stat that follows it reads
		}
		data.Links = append(data.Links, linksOf(f)...)
	}
	slices.Sort(data.Links)
	data.Links = slices.Compact(data.Links)
	var b bytes.Buffer
	if err := childTmpl.Execute(&b, data); err != nil {
		return "", err
	}
	return b.String(), nil
}

func checkChildPath(p, resolved string) error {
	if !filepath.IsAbs(p) || filepath.Clean(resolved) == "/" || filepath.Clean(p) == "/" {
		return fmt.Errorf("the proxy child's sandbox cannot take the path %q", p)
	}
	return nil
}
