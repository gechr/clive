package updater

import (
	"image/color"
	"time"
)

// ConfigOption overrides one of the updater's log glyphs, colours, or spinner
// timing thresholds. Apply it with [SetConfig].
type ConfigOption func(*Config)

// HintOption configures an [OutdatedHint].
type HintOption func(*OutdatedHint)

// WithDoneColor colours the completed-spinner-step glyph (default none, or
// green under [clog.SymbolSetText]); nil leaves clog's per-level symbol style
// in charge.
func WithDoneColor(clr color.Color) ConfigOption {
	return func(c *Config) { c.done.color, c.done.colorSet = clr, true }
}

// WithDoneSymbol overrides the completed-spinner-step glyph (default ✅, or ✔︎
// under [clog.SymbolSetText]).
func WithDoneSymbol(s string) ConfigOption {
	return func(c *Config) { c.done.symbol = s }
}

// WithDowngradedColor colours the downgrade glyph (default none, or red under
// [clog.SymbolSetText]); nil leaves clog's per-level symbol style in charge.
func WithDowngradedColor(clr color.Color) ConfigOption {
	return func(c *Config) { c.downgraded.color, c.downgraded.colorSet = clr, true }
}

// WithDowngradedSymbol overrides the downgrade glyph (default ⬇️, or ↓ under
// [clog.SymbolSetText]).
func WithDowngradedSymbol(s string) ConfigOption {
	return func(c *Config) { c.downgraded.symbol = s }
}

// WithElapsedMinimum overrides the minimum duration a spinner step must run
// before its elapsed field is shown (default 3s).
func WithElapsedMinimum(d time.Duration) ConfigOption {
	return func(c *Config) { c.elapsedMinimum = d }
}

// WithGradientMax overrides the duration mapped to the end of the elapsed and
// duration gradients on spinner lines (default 20s).
func WithGradientMax(d time.Duration) ConfigOption {
	return func(c *Config) { c.gradientMax = d }
}

// WithMessageColor colours the message text on the updater's lines. The default
// (nil) renders the message plain, ignoring the host's per-level message style
// so the updater's lines read consistently regardless of the host's theme.
func WithMessageColor(clr color.Color) ConfigOption {
	return func(c *Config) { c.messageColor = clr }
}

// WithOutdatedDeadlineMessage overrides the [OutdatedHint.LogDeadline] message
// template (default [DefaultOutdatedDeadlineMessage]). An empty template is
// ignored.
func WithOutdatedDeadlineMessage(template string) HintOption {
	return func(h *OutdatedHint) {
		if template != "" {
			h.deadlineMessage = template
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

// WithOutdatedHintMessage overrides the [OutdatedHint.Log] message template
// (default [DefaultOutdatedHintMessage]). An empty template is ignored.
func WithOutdatedHintMessage(template string) HintOption {
	return func(h *OutdatedHint) {
		if template != "" {
			h.hintMessage = template
		}
	}
}

// WithOutdatedHintSymbol overrides the hint's leading glyph (default 💡).
func WithOutdatedHintSymbol(symbol string) HintOption {
	return func(h *OutdatedHint) { h.symbol = symbol }
}

// WithTrashColor colours the stray-copy glyph (default yellow); nil leaves
// clog's per-level symbol style in charge.
func WithTrashColor(clr color.Color) ConfigOption {
	return func(c *Config) { c.trash.color, c.trash.colorSet = clr, true }
}

// WithTrashSymbol overrides the glyph on the line reporting a stray non-Homebrew
// copy being trashed or removed (default 🗑️, or ✘ under [clog.SymbolSetText]).
func WithTrashSymbol(s string) ConfigOption {
	return func(c *Config) { c.trash.symbol = s }
}

// WithUpToDateColor colours the "already up-to-date" glyph (default none, or
// green under [clog.SymbolSetText]); nil leaves clog's per-level symbol style
// in charge.
func WithUpToDateColor(clr color.Color) ConfigOption {
	return func(c *Config) { c.upToDate.color, c.upToDate.colorSet = clr, true }
}

// WithUpToDateSymbol overrides the "already up-to-date" glyph (default 🚀,
// or ✔︎ under [clog.SymbolSetText]).
func WithUpToDateSymbol(s string) ConfigOption {
	return func(c *Config) { c.upToDate.symbol = s }
}

// WithUpgradedColor colours the upgrade glyph (default none, or green under
// [clog.SymbolSetText]); nil leaves clog's per-level symbol style in charge.
func WithUpgradedColor(clr color.Color) ConfigOption {
	return func(c *Config) { c.upgraded.color, c.upgraded.colorSet = clr, true }
}

// WithUpgradedSymbol overrides the upgrade glyph (default ⬆️, or ↑ under
// [clog.SymbolSetText]).
func WithUpgradedSymbol(s string) ConfigOption {
	return func(c *Config) { c.upgraded.symbol = s }
}
