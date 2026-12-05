package sandboxpolicy

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The files a global git configuration includes.
//
// git stops on an included file it cannot reach ("fatal: unable to access
// '~/.gitconfig-work'"), so a launch that makes the user's global git
// configuration readable also makes readable, as exact paths, the files
// its include.path and includeIf.*.path lines name.
//
// This is a stopgap, to remove once git is a capability
// (plans/feature_capability_git.md), which finds these files as part of
// its own discovery. It is kept narrow, because following a reference
// found in a file is a way out of a sandbox when a sandboxed command can
// choose the reference:
//   - reading only, never a write grant;
//   - only ~/.gitconfig and ~/.config/git/config, and only when the rules
//     of the launch already make them readable: not a repository's
//     .git/config, not the system configuration, not GIT_CONFIG_*;
//   - a file the launch makes writable is not followed, whatever names it:
//     a command could have written its includes;
//   - ateam reads the files itself and runs nothing;
//   - a plain grant, never an override: a file an exclude covers, or one
//     the backend blocks on its own, stays closed, with a warning;
//   - nested includes to gitIncludeDepth, no cycle;
//   - each file added is listed by the launch with the line that named it.

// gitIncludeDepth is how many levels of includes are followed.
const gitIncludeDepth = 3

// gitInclude is one path line of an include or includeIf section.
type gitInclude struct {
	path string // as written
	line int
}

// parseGitIncludes returns the path values of the [include] and
// [includeIf "..."] sections of a git configuration file, whatever the
// condition: ateam cannot know which repository a command will use.
func parseGitIncludes(file string) ([]gitInclude, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []gitInclude
	including := false
	scanner := bufio.NewScanner(f)
	for n := 1; scanner.Scan(); n++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			end := strings.IndexByte(line, ']')
			if end < 0 {
				including = false
				continue
			}
			name, _, _ := strings.Cut(strings.TrimSpace(line[1:end]), " ")
			name = strings.ToLower(name)
			including = name == "include" || name == "includeif"
			// A key may follow the section on its line.
			if line = strings.TrimSpace(line[end+1:]); line == "" {
				continue
			}
		}
		if !including {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.ToLower(strings.TrimSpace(key)) != "path" {
			continue
		}
		if value = gitValue(value); value != "" {
			out = append(out, gitInclude{path: value, line: n})
		}
	}
	return out, scanner.Err()
}

// gitValue reads a configuration value: quotes are removed, a comment
// outside quotes ends it.
func gitValue(raw string) string {
	var b strings.Builder
	quoted := false
	raw = strings.TrimSpace(raw)
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; {
		case c == '\\' && i+1 < len(raw):
			i++
			b.WriteByte(raw[i])
		case c == '"':
			quoted = !quoted
		case (c == '#' || c == ';') && !quoted:
			return strings.TrimSpace(b.String())
		default:
			b.WriteByte(c)
		}
	}
	return strings.TrimSpace(b.String())
}

// addGitIncludes applies the rule above to the policy, once its grants
// and excludes are settled.
func (p *Policy) addGitIncludes() {
	short := func(path string) string {
		if rest, ok := strings.CutPrefix(path, p.Home+"/"); ok {
			return "~/" + rest
		}
		return path
	}
	writable := func(path string) bool {
		return slices.ContainsFunc(withRealPath(path), func(at string) bool {
			return slices.ContainsFunc(p.Write, func(w Rule) bool { return Within(at, w.Path) })
		})
	}
	excludedBy := func(path string) *Rule {
		for _, at := range withRealPath(path) {
			for i := range p.Exclude {
				if Within(at, p.Exclude[i].Path) {
					return &p.Exclude[i]
				}
			}
			// What the backend blocks on its own stays blocked too: a
			// grant would lift the block.
			for i := range p.BackendExclude {
				if Within(at, p.BackendExclude[i].Path) {
					return &p.BackendExclude[i]
				}
			}
		}
		return nil
	}
	seen := map[string]bool{}
	var follow func(config string, depth int)
	follow = func(config string, depth int) {
		if seen[RealPath(config)] {
			return
		}
		seen[RealPath(config)] = true
		if writable(config) {
			p.Warnings = append(p.Warnings, fmt.Sprintf("%s is writable in this launch: the files its include lines name are not made readable (a command could have written the lines)", short(config)))
			return
		}
		includes, err := parseGitIncludes(config)
		if err != nil {
			return
		}
		for _, inc := range includes {
			file := inc.path
			switch {
			case file == "~" || strings.HasPrefix(file, "~/"):
				file = filepath.Join(p.Home, file[1:])
			case strings.HasPrefix(file, "~"):
				continue // another user's home
			case !filepath.IsAbs(file):
				file = filepath.Join(filepath.Dir(config), file)
			}
			file = filepath.Clean(file)
			by := fmt.Sprintf("git: included by %s, line %d", short(config), inc.line)
			if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
				continue
			}
			if ex := excludedBy(file); ex != nil {
				if !seen["excluded "+file] {
					seen["excluded "+file] = true
					p.Warnings = append(p.Warnings, fmt.Sprintf("%s, line %d includes %s, which %s excludes (%s): it stays closed, and git may stop on it", short(config), inc.line, short(file), ex.Source, short(ex.Path)))
				}
				continue
			}
			if !p.Granted(file) {
				rule := Rule{Path: RealPath(file), Source: by}
				if rule.Path != file {
					rule.Given = file
				}
				p.Read = append(p.Read, rule)
				p.GitIncludes = append(p.GitIncludes, rule)
			}
			if depth < gitIncludeDepth {
				follow(file, depth+1)
			}
		}
	}
	for _, config := range []string{filepath.Join(p.Home, ".gitconfig"), filepath.Join(p.Home, ".config", "git", "config")} {
		if info, err := os.Stat(config); err != nil || !info.Mode().IsRegular() || !p.Granted(config) {
			continue
		}
		follow(config, 1)
	}
}
