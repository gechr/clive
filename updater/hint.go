package updater

import (
	"cmp"
	"image/color"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/gechr/clive/version"
	"github.com/gechr/clog"
)

// DefaultHintColor is the orange accent for the update hint message.
var DefaultHintColor color.Color = lipgloss.Color("208")

// OutdatedHint renders the shared "you're behind" update hint. Build one with
// [NewOutdatedHint] and options, then call [OutdatedHint.Log].
type OutdatedHint struct {
	accent         color.Color
	command        string
	installedColor color.Color
	latestColor    color.Color
	symbol         string
}

// HintOption configures an [OutdatedHint].
type HintOption func(*OutdatedHint)

// WithOutdatedHintSymbol overrides the hint's leading glyph (default 💡).
func WithOutdatedHintSymbol(symbol string) HintOption {
	return func(h *OutdatedHint) { h.symbol = symbol }
}

// WithOutdatedHintCommand overrides the command the hint tells the user to run
// (default "<binary> update"). Use this for a tool whose self-update is invoked
// differently, e.g. a flag-only grammar's "<binary> --self-update". An empty
// command is ignored.
func WithOutdatedHintCommand(command string) HintOption {
	return func(h *OutdatedHint) {
		if command != "" {
			h.command = command
		}
	}
}

// WithOutdatedHintColor overrides the message accent colour (default orange). A
// nil colour is ignored.
func WithOutdatedHintColor(c color.Color) HintOption {
	return func(h *OutdatedHint) {
		if c != nil {
			h.accent = c
		}
	}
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
// versions as fields, and a coloured "<name> is outdated - run `<binary> update`
// to upgrade!" message with the command emphasised. The command defaults to
// "<binary> update" and is overridden with [WithOutdatedHintCommand] for a tool
// whose self-update is invoked differently. The colours are applied to the
// values here rather than via global clog styles, so a host's own field
// formatting is never affected. installed and latest are already display-formatted.
func (h OutdatedHint) Log(displayName, binaryName, installed, latest string) {
	h.event(installed, latest).
		Msg(h.message(displayName+" is outdated - run ", h.Command(binaryName)))
}

// Command returns the self-update command the hint tells the user to run:
// "<binary> update" unless overridden with [WithOutdatedHintCommand].
func (h OutdatedHint) Command(binaryName string) string {
	return cmp.Or(h.command, binaryName+" update")
}

// LogDeadline renders the hint for a tool that will refuse to run once
// remaining elapses: the installed and latest fields of [OutdatedHint.Log], a
// remaining duration field, and a coloured "<name> is outdated and will stop
// running soon - run `<binary> update` to upgrade!" message.
func (h OutdatedHint) LogDeadline(
	displayName, binaryName, installed, latest string,
	remaining time.Duration,
) {
	h.event(installed, latest).
		Duration("remaining", remaining.Round(time.Minute)).
		Msg(h.message(displayName+" is outdated and will stop running soon - run ", h.Command(binaryName)))
}

// message renders lead, the quoted command and " to upgrade!" in the accent
// colour: the command bold and its quotes a dim variant of the accent. With
// colours disabled it is plain text.
func (h OutdatedHint) message(lead, command string) string {
	const tail = " to upgrade!"
	if clog.ColorsDisabled() {
		return lead + "'" + command + "'" + tail
	}
	style := lipgloss.NewStyle().Foreground(h.accent)
	quote := style.Faint(true).Render("'")
	return style.Render(
		lead,
	) + quote + style.Bold(true).
		Render(command) +
		quote + style.Render(
		tail,
	)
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
