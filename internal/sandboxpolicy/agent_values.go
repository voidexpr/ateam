package sandboxpolicy

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

// The values a filter of an agent/TYPE profile may name: facts of the
// launch, put in the text before it is parsed. A profile holds no
// condition: it names a value, and the launch decides what it is.
const (
	// valueConfigDir is the folder the agent's CLI keeps its files in.
	valueConfigDir = "{{agent.config_dir}}"
	// valueConfigFile is Claude's main file: beside its folder when that is
	// ~/.claude, inside it when it is another one.
	valueConfigFile = "{{agent.config_file}}"
)

const agentProfilePrefix = "agent/"

// agentValues returns the values the filters of a profile may name: none
// for a profile that is not an agent's. dir is the config dir of the
// launch's agent, "" for the CLI's own.
func agentValues(profile, dir, home string) (map[string]string, error) {
	var own string
	agentType, _ := strings.CutPrefix(profile, agentProfilePrefix)
	switch profile {
	case agentProfilePrefix + "claude":
		own = "~/.claude"
	case agentProfilePrefix + "codex":
		own = "~/.codex"
	default:
		return nil, nil
	}
	values := map[string]string{valueConfigDir: own}
	file := own + ".json"
	if dir != "" {
		written, err := filterPath(dir, home)
		if err != nil {
			return nil, fmt.Errorf("the config dir of agent type %s: %w", agentType, err)
		}
		file = written + "/.claude.json"
		// The CLI's own folder under another name (~/.claude is a link) is
		// written as the other profiles write it: their rules on its
		// login and this profile's are then on one path.
		if RealPath(dir) != RealPath(home+own[1:]) {
			values[valueConfigDir] = written
		}
	}
	if agentType == "claude" {
		values[valueConfigFile] = file
	}
	return values, nil
}

// filterPath writes an absolute path as a filter rule does, under ~ when
// it is in the home. The syntax has no escape: a path that holds one of
// its characters is refused.
func filterPath(path, home string) (string, error) {
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%q is not an absolute path", path)
	}
	if strings.ContainsAny(path, "*?[]{},\\$!\t\r\n") || strings.Contains(path, " #") || strings.HasSuffix(path, " ") {
		return "", fmt.Errorf("%q holds a character of the filter syntax: rename the folder", path)
	}
	if rel, ok := strings.CutPrefix(path, home+"/"); ok {
		return "~/" + rel, nil
	}
	return path, nil
}

// putValues replaces the values named in a filter text. A name that is not
// one of values is an error: where says which filter it is in.
func putValues(text string, values map[string]string, where string) (string, error) {
	if !strings.Contains(text, "{{") {
		return text, nil
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		for name, value := range values {
			line = strings.ReplaceAll(line, name, value)
		}
		if at := strings.Index(line, "{{"); at >= 0 {
			known := "a value is for the filters of agent/claude and agent/codex"
			if len(values) > 0 {
				known = "known here: " + strings.Join(slices.Sorted(maps.Keys(values)), ", ")
			}
			return "", &filterError{fmt.Sprintf("%s: unknown value in %q: %s", atLine(where, i+1), strings.TrimSpace(line), known)}
		}
		lines[i] = line
	}
	return strings.Join(lines, "\n"), nil
}
