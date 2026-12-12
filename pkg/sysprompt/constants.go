// Package sysprompt renders system prompts from embedded templates.
package sysprompt

import "embed"

// TemplateFS contains the embedded template files for system prompts.
//
//go:embed templates/*.tmpl templates/sections/*.tmpl
var TemplateFS embed.FS

// PersistentInstructions is the standing guidance recorded on entering persistent Codex mode.
//
//go:embed templates/persistent.md
var PersistentInstructions string

const (
	// ProductName is the name of the product used in prompts and documentation.
	ProductName = "kodelet"

	// AgentsMd is the filename for agent-specific documentation.
	AgentsMd = "AGENTS.md"
	// ReadmeMd is the filename for README documentation.
	ReadmeMd = "README.md"

	// SystemTemplate is the path to the main system prompt template.
	SystemTemplate = "templates/system.tmpl"
	// CodexTemplate is the path to the Codex-specific system prompt template.
	CodexTemplate = "templates/codex.tmpl"
)
