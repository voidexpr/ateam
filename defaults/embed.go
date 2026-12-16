package defaults

import "embed"

// v1 prompt tree is the single source of truth. The legacy
// {roles,supervisor,report_base_prompt.md,code_base_prompt.md} entries
// that used to live here were dropped once all callers (cmd/*, runner,
// web, internal/prompts/embed.go) switched to read from prompts/.
//
//go:embed prompts/*.md prompts/report/*.md
//go:embed ateam.hcl Dockerfile
//go:embed probes/*.sh
//go:embed skills/*.md
var FS embed.FS
