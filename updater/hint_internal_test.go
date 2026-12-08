package updater

import (
	"testing"

	"github.com/gechr/clog"
	"github.com/stretchr/testify/require"
)

//nolint:paralleltest // clog colour mode is global
func TestOutdatedHintMessage(t *testing.T) {
	t.Cleanup(func() { clog.SetColorMode(clog.ColorAuto) })
	hint := NewOutdatedHint()

	clog.SetColorMode(clog.ColorNever)
	require.Equal(t,
		"myapp is outdated - run 'myapp update' to upgrade!",
		hint.message("myapp is outdated - run ", "myapp update"),
	)

	clog.SetColorMode(clog.ColorAlways)
	require.Equal(t,
		"\x1b[38;5;208mmyapp is outdated - run \x1b[m"+
			"\x1b[2;38;5;208m'\x1b[m"+
			"\x1b[1;38;5;208mmyapp update\x1b[m"+
			"\x1b[2;38;5;208m'\x1b[m"+
			"\x1b[38;5;208m to upgrade!\x1b[m",
		hint.message("myapp is outdated - run ", "myapp update"),
		"the quotes are a dim variant of the accent around the bold command",
	)
}

func TestOutdatedHintCommand(t *testing.T) {
	t.Parallel()

	require.Equal(t, "myapp update", NewOutdatedHint().Command("myapp"))
	require.Equal(
		t,
		"myapp --self-update",
		NewOutdatedHint(WithOutdatedHintCommand("myapp --self-update")).Command("myapp"),
	)
}
