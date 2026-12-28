package extensions

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jingkaihe/kodelet/pkg/slashcommands"
)

const maxToolCardBytes = 64 << 10

// Bind display declarations only to effective registrations from this process.
// Like panel templates, invalid declarations don't disable the extension.
func (r *Runtime) registerToolCards(ctx context.Context, proc *Process, cards []ToolCardRegistration) {
	for _, card := range cards {
		tool := r.tools[card.Tool]
		var reason string
		switch {
		case !r.toolEnabled(card.Tool):
			continue
		case tool == nil || tool.process != proc || strings.TrimSpace(card.Tool) == "":
			reason = "the extension must register this tool"
		case tool.cardHTML != "":
			reason = "the tool already has a card"
		case len(card.HTML) > maxToolCardBytes || !utf8.ValidString(card.HTML) || strings.TrimSpace(card.HTML) == "":
			reason = "HTML must be nonempty UTF-8 text of at most 64 KiB"
		default:
			tool.cardHTML = card.HTML
			continue
		}
		r.reportDiagnostic(ctx, proc.Extension.ID, fmt.Sprintf("skipped tool card %q: %s", card.Tool, reason))
	}
}

func (r *Runtime) registerComposerButtons(ctx context.Context, proc *Process, buttons []ComposerButtonRegistration) {
	for _, button := range buttons {
		index := slices.IndexFunc(r.commands, func(command Command) bool {
			return command.Process == proc && normalizeCommandName(command.Registration.Name) == button.Command
		})
		var reason string
		switch {
		case index < 0 || strings.Contains(button.Command, "/") || strings.ContainsFunc(button.Command, unicode.IsSpace):
			reason = "use the extension's primary command name without a slash or arguments"
		case button.Command == slashcommands.RenameCommandName || button.Command == slashcommands.ReloadCommandName:
			reason = "this name is reserved for a built-in command"
		case r.commands[index].button.Title != "":
			reason = "the command already has a button"
		case !utf8.ValidString(button.Title) || strings.TrimSpace(button.Title) == "" || utf8.RuneCountInString(button.Title) > 40:
			reason = "title must contain 1 to 40 characters"
		case button.Icon != "" && !slices.Contains([]string{"check", "play", "sparkles", "search", "terminal", "wand"}, button.Icon):
			reason = "unknown button icon"
		default:
			r.commands[index].button = slashcommands.Button{Title: button.Title, Icon: button.Icon}
			continue
		}
		r.reportDiagnostic(ctx, proc.Extension.ID, fmt.Sprintf("skipped composer button %q: %s", button.Command, reason))
	}
}
