package updater

import (
	"cmp"
	"image/color"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/gechr/clive/version"
	"github.com/gechr/clog"
)

// DefaultHintColor is the orange accent for the update hint message.
var DefaultHintColor color.Color = lipgloss.Color("208")

// Message templates. "{name}" expands to the tool's display name and
// "{command}" to its quoted self-update command, which renders bold between
// quotes in a dim variant of the accent.
const (
	// DefaultOutdatedHintMessage is the [OutdatedHint.Log] message.
	DefaultOutdatedHintMessage = "{name} is outdated - run {command} to upgrade!"
	// DefaultOutdatedDeadlineMessage is the [OutdatedHint.LogDeadline] message.
	DefaultOutdatedDeadlineMessage = "{name} is outdated - run {command} before the deadline!"
)

// OutdatedHint renders the shared "you're behind" update hint. Build one with
// [NewOutdatedHint] and options, then call [OutdatedHint.Log].
type OutdatedHint struct {
	accent          color.Color
	command         string
	hintMessage     string
	deadlineMessage string
	installedColor  color.Color
	latestColor     color.Color
	symbol          string
}

// NewOutdatedHint builds a hint with defaults - 💡, an orange message, a red
// installed version and a green latest version - then applies opts.
func NewOutdatedHint(opts ...HintOption) OutdatedHint {
	h := OutdatedHint{
		symbol:         "💡",
		accent:         DefaultHintColor,
		installedColor: lipgloss.Color("1"), // red
		latestColor:    lipgloss.Color("2"), // green
	}
	for _, o := range opts {
		o(&h)
	}
	return h
}

// Log renders the hint: the symbol, the installed (red) and latest (green)
// versions as fields, and the coloured hint message - by default "<name> is
// outdated - run '<binary> update' to upgrade!", overridden with
// [WithOutdatedHintMessage]. The command defaults to "<binary> update" and is
// overridden with [WithOutdatedHintCommand] for a tool whose self-update is
// invoked differently. installed and latest are already display-formatted.
func (h OutdatedHint) Log(displayName, binaryName, installed, latest string) {
	h.event(installed, latest).
		Msg(h.message(cmp.Or(h.hintMessage, DefaultOutdatedHintMessage), displayName, h.Command(binaryName)))
}

// Command returns the self-update command the hint tells the user to run:
// "<binary> update" unless overridden with [WithOutdatedHintCommand].
func (h OutdatedHint) Command(binaryName string) string {
	return cmp.Or(h.command, binaryName+" update")
}

// LogDeadline renders the hint for a tool that will refuse to run once
// remaining elapses: the installed and latest fields of [OutdatedHint.Log], a
// deadline field holding the time remaining, and the coloured deadline message - by default
// "<name> is outdated - run '<binary> update' before the deadline!",
// overridden with [WithOutdatedDeadlineMessage].
func (h OutdatedHint) LogDeadline(
	displayName, binaryName, installed, latest string,
	remaining time.Duration,
) {
	h.event(installed, latest).
		Duration("deadline", remaining.Round(time.Minute)).
		Msg(h.message(cmp.Or(h.deadlineMessage, DefaultOutdatedDeadlineMessage), displayName, h.Command(binaryName)))
}

// message expands template in the accent colour: "{name}" becomes name and
// each "{command}" the command, bold between quotes in a dim variant of the
// accent. Placeholders are only recognised in template itself, never in the
// values substituted for them. With colours disabled it is plain text.
func (h OutdatedHint) message(template, name, command string) string {
	parts := strings.Split(template, "{command}")
	for i, part := range parts {
		parts[i] = strings.ReplaceAll(part, "{name}", name)
	}
	if clog.ColorsDisabled() {
		return strings.Join(parts, "'"+command+"'")
	}
	style := lipgloss.NewStyle().Foreground(h.accent)
	quote := style.Faint(true).Render("'")
	quoted := quote + style.Bold(true).Render(command) + quote
	var b strings.Builder
	for i, part := range parts {
		if i > 0 {
			b.WriteString(quoted)
		}
		if part != "" {
			b.WriteString(style.Render(part))
		}
	}
	return b.String()
}

// event starts the warning with the hint symbol and the installed (red) and
// latest (green) version fields. The colours are applied to the values rather
// than via global clog styles, so a host's own field formatting is unaffected.
func (h OutdatedHint) event(installed, latest string) *clog.Event {
	if !clog.ColorsDisabled() {
		installed = lipgloss.NewStyle().Foreground(h.installedColor).Render(installed)
		latest = lipgloss.NewStyle().Foreground(h.latestColor).Render(latest)
	}
	return clog.Warn().
		Symbol(h.symbol).
		Str("installed", installed).
		Str("latest", latest)
}

// HintFor logs the update hint for a tool, stripping a leading "v" and formatting
// each version through the tool's VersionLink. Options customize the presentation
// (e.g. [WithOutdatedHintSymbol]).
func HintFor(tool Tool, current, latest string, opts ...HintOption) {
	NewOutdatedHint(opts...).Log(
		tool.DisplayName(),
		tool.BinaryName(),
		tool.VersionLink(version.RemovePrefix(current)),
		tool.VersionLink(version.RemovePrefix(latest)),
	)
}
