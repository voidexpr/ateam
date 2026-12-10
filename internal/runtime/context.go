package runtime

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ateam/internal/display"
)

// The modes of a launch: attended (ateam chat, shell, run, and what runs
// inside them) or unattended (exec, report, review, code...). They name
// the agent's attended / unattended blocks.
const (
	ModeAttended   = "attended"
	ModeUnattended = "unattended"
)

// ModeEnv is set to ModeAttended for the command of an attended launch,
// so an ateam started inside it (ateam exec typed in a chat) runs its
// agents attended too: the same config dir as the chat.
const ModeEnv = "ATEAM_MODE"

// contextSides are the Sources key segments of the two context blocks an
// agent may carry; modeSides those of the two mode blocks.
var (
	contextSides = []string{"inside_container.", "outside_container."}
	modeSides    = []string{ModeAttended + ".", ModeUnattended + "."}
	overlaySides = append(append([]string(nil), contextSides...), modeSides...)
)

// overlayAttrNames are the scalar and list attributes of a context block
// in a stable order; env and the args additions are handled apart.
var overlayAttrNames = []string{"args", "config_dir", "effort", "max_budget_usd", "model", "sandbox", "settings"}

// isOverlayBlock reports whether attr names one of the agent's blocks:
// a context block or a mode block.
func isOverlayBlock(attr string) bool {
	for _, side := range overlaySides {
		if attr+"." == side {
			return true
		}
	}
	return false
}

// overlayOf returns the block of ac for one side ("inside_container.").
func overlayOf(ac *AgentConfig, side string) *AgentOverlay {
	switch side {
	case contextSides[0]:
		return &ac.InsideContainer
	case modeSides[0]:
		return &ac.Attended
	case modeSides[1]:
		return &ac.Unattended
	}
	return &ac.OutsideContainer
}

func overlayFromHCL(h hclOverlay) AgentOverlay {
	return AgentOverlay{
		Args:         h.Args,
		Env:          h.Env,
		Sandbox:      h.Sandbox,
		Settings:     h.Settings,
		ConfigDir:    h.ConfigDir,
		Model:        h.Model,
		Effort:       h.Effort,
		MaxBudgetUSD: h.MaxBudgetUSD,
	}
}

// copyOverlayAttr copies one block attribute from src to dst and renders
// it for provenance.
func copyOverlayAttr(dst, src *AgentOverlay, attr string) string {
	switch attr {
	case "args":
		dst.Args = src.Args
		return renderList(src.Args)
	case "sandbox":
		dst.Sandbox = src.Sandbox
		return src.Sandbox
	case "settings":
		dst.Settings = src.Settings
		return src.Settings
	case "config_dir":
		dst.ConfigDir = src.ConfigDir
		return src.ConfigDir
	case "model":
		dst.Model = src.Model
		return src.Model
	case "effort":
		dst.Effort = src.Effort
		return src.Effort
	case "max_budget_usd":
		dst.MaxBudgetUSD = src.MaxBudgetUSD
		return src.MaxBudgetUSD
	}
	return ""
}

// mergeOverlay merges one context block of a layer into o. key is
// "agent.<name>.<side>."; attributes are recorded under it.
func (c *Config) mergeOverlay(key, label string, o *AgentOverlay, h hclOverlay) {
	src := overlayFromHCL(h)
	present, attrs := presentAttrs(h.Body, overlaySchema)
	for attr, line := range present {
		switch attr {
		case "env":
			keyLines := mapKeyLines(attrs["env"], src.Env)
			for k, v := range src.Env {
				o.Env = setMapKey(o.Env, k, v)
				c.record(key+"env."+k, label, v, keyLines[k])
			}
		case "args_prepend":
			c.addList(key, attr, label, h.ArgsPrepend, line)
		case "args_append":
			c.addList(key, attr, label, h.ArgsAppend, line)
		default:
			c.record(key+attr, label, copyOverlayAttr(o, &src, attr), line)
		}
	}
}

// additions returns the *_prepend / *_append lists accumulated for key.
func (c *Config) additions(key string) (prepend, appended []string) {
	if a := c.adds[key]; a != nil {
		return a.prepend, a.append
	}
	return nil, nil
}

// inheritOverlay copies the base's block attributes the child does not
// set. The base's args additions are taken only when the child has no args
// of its own, the rule a plain args_append on a base follows; the child's
// own additions wrap them.
func (c *Config) inheritOverlay(childKey, baseKey, baseLabel string, child, base *AgentOverlay, childSetArgs bool) {
	if _, set := c.Sources[childKey+"args"]; set {
		childSetArgs = true // the block's own args replace the base's list as well
	}
	for _, attr := range overlayAttrNames {
		if _, set := c.Sources[childKey+attr]; set {
			continue
		}
		from, inBase := c.Source(baseKey + attr)
		if !inBase {
			continue
		}
		c.inherit(childKey+attr, baseLabel, copyOverlayAttr(child, base, attr), from)
	}
	for k, v := range base.Env {
		if _, set := c.Sources[childKey+"env."+k]; set {
			continue
		}
		from, _ := c.Source(baseKey + "env." + k)
		child.Env = setMapKey(child.Env, k, v)
		c.inherit(childKey+"env."+k, baseLabel, v, from)
	}
	if childSetArgs {
		return
	}
	if len(base.ArgsPrepend) > 0 {
		from, _ := c.Source(baseKey + "args_prepend")
		child.ArgsPrepend = append(append([]string(nil), child.ArgsPrepend...), base.ArgsPrepend...)
		c.inherit(childKey+"args_prepend", baseLabel, renderList(base.ArgsPrepend), from)
	}
	if len(base.ArgsAppend) > 0 {
		from, _ := c.Source(baseKey + "args_append")
		child.ArgsAppend = append(append([]string(nil), base.ArgsAppend...), child.ArgsAppend...)
		c.inherit(childKey+"args_append", baseLabel, renderList(base.ArgsAppend), from)
	}
}

// ForContext returns ac with its inside_container block applied when
// inside is true (ateam itself runs in a container, or the run launches
// one), else its outside_container block. Block attributes replace the
// agent's, the block's args additions wrap the result, and Context names
// the block applied.
func (c *Config) ForContext(ac AgentConfig, inside bool) AgentConfig {
	side := contextSides[1]
	if inside {
		side = contextSides[0]
	}
	ac = c.applyOverlay(ac, side)
	ac.Context = side[:len(side)-1]
	return ac
}

// ForMode returns ac with its attended or unattended block applied, and
// Mode naming it. An empty mode applies nothing.
func (c *Config) ForMode(ac AgentConfig, mode string) AgentConfig {
	if mode == "" {
		return ac
	}
	ac = c.applyOverlay(ac, mode+".")
	ac.Mode = mode
	return ac
}

// applyOverlay returns ac with the attributes one of its blocks sets.
func (c *Config) applyOverlay(ac AgentConfig, side string) AgentConfig {
	o := *overlayOf(&ac, side)
	key := "agent." + ac.Name + "." + side
	for _, attr := range overlayAttrNames {
		if _, set := c.Sources[key+attr]; !set {
			continue
		}
		switch attr {
		case "args":
			ac.Args = o.Args
		case "sandbox":
			ac.Sandbox = o.Sandbox
		case "settings":
			ac.Settings = o.Settings
		case "config_dir":
			ac.ConfigDir = o.ConfigDir
		case "model":
			ac.Model = o.Model
		case "effort":
			ac.Effort = o.Effort
		case "max_budget_usd":
			ac.MaxBudgetUSD = o.MaxBudgetUSD
		}
	}
	if len(o.ArgsPrepend)+len(o.ArgsAppend) > 0 {
		args := make([]string, 0, len(o.ArgsPrepend)+len(ac.Args)+len(o.ArgsAppend))
		args = append(args, o.ArgsPrepend...)
		args = append(args, ac.Args...)
		ac.Args = append(args, o.ArgsAppend...)
	}
	for k, v := range o.Env {
		ac.Env = setMapKey(ac.Env, k, v)
	}
	return ac
}

// AttrSource returns where an agent attribute's effective value comes
// from: the context block ForContext applied when it sets the attribute,
// else the mode block ForMode applied, else the attribute itself.
func (c *Config) AttrSource(ac *AgentConfig, attr string) (Contribution, bool) {
	key := "agent." + ac.Name + "."
	for _, block := range []string{ac.Context, ac.Mode} {
		if block == "" {
			continue
		}
		if src, ok := c.Source(key + block + "." + attr); ok {
			return src, true
		}
	}
	return c.Source(key + attr)
}

// AgentForRun returns the agent a run uses: ac with the block of its mode
// applied, then the block for the run's context (a container's needs win
// over the mode's: Claude's sandbox cannot run inside one), then the
// profile's pins (model, effort, max_budget_usd), which win over the
// agent's own. prof may be nil; mode "" applies no mode block.
func (c *Config) AgentForRun(prof *ProfileConfig, ac *AgentConfig, inside bool, mode string) AgentConfig {
	out := c.ForContext(c.ForMode(*ac, mode), inside)
	if prof == nil {
		return out
	}
	if prof.Model != "" {
		out.Model = prof.Model
	}
	if prof.Effort != "" {
		out.Effort = prof.Effort
	}
	if prof.MaxBudgetUSD != "" {
		out.MaxBudgetUSD = prof.MaxBudgetUSD
	}
	return out
}

// validateAgentModes refuses what belongs to a mode block elsewhere:
// config_dir on the agent or in a context block (it would move ateam chat
// off the CLI's own config dir without saying so), and settings on an
// agent whose CLI takes none (only Claude has a --settings).
func (c *Config) validateAgentModes() error {
	for _, name := range slices.Sorted(maps.Keys(c.Agents)) {
		ac := c.Agents[name]
		key := "agent." + name + "."
		// What a base set is reported on the base itself.
		own := func(attr string) (Contribution, bool) {
			src, ok := c.Source(key + attr)
			return src, ok && !strings.HasSuffix(src.Layer, "(base)")
		}
		for _, side := range []string{"", contextSides[0], contextSides[1]} {
			src, ok := own(side + "config_dir")
			if !ok {
				continue
			}
			return fmt.Errorf("agent %q: config_dir (%s) goes in an attended or unattended block now. To keep what it did (unattended runs use it, ateam chat uses the CLI's own):\n  agent %q {\n    unattended { config_dir = %q }\n  }\nAdd attended { config_dir = ... } for ateam chat, shell and run",
				name, c.Where(src, display.TildeHome), name, src.Value)
		}
		if ac.TypeName() == "claude" {
			continue
		}
		for _, side := range append([]string{""}, overlaySides...) {
			if src, ok := own(side + "settings"); ok {
				return fmt.Errorf("agent %q (type %s): settings (%s) is for Claude only", name, ac.TypeName(), c.Where(src, display.TildeHome))
			}
		}
	}
	return nil
}
