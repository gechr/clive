package updater

import (
	"bytes"
	"testing"
	"time"

	"github.com/gechr/clog"
	"github.com/stretchr/testify/require"
)

//nolint:paralleltest // clog colour mode is global
func TestOutdatedHintMessage(t *testing.T) {
	t.Cleanup(func() { clog.SetColorMode(clog.ColorAuto) })
	hint := NewOutdatedHint()

	clog.SetColorMode(clog.ColorNever)
	for _, test := range []struct {
		name     string
		template string
		value    string
		want     string
	}{
		{name: "hint default", template: DefaultOutdatedHintMessage, want: "myapp is outdated - run 'myapp update' to upgrade!"},
		{
			name:     "deadline default",
			template: DefaultOutdatedDeadlineMessage,
			want:     "myapp is outdated - run 'myapp update' before the deadline!",
		},
		{name: "command first", template: "{command} updates {name}", want: "'myapp update' updates myapp"},
		{name: "repeated placeholders", template: "{name}: {command} or {command}", want: "myapp: 'myapp update' or 'myapp update'"},
		{name: "no command", template: "{name} is old", want: "myapp is old"},
		{
			name:     "placeholders in values stay literal",
			template: DefaultOutdatedHintMessage,
			value:    "{command} {name}",
			want:     "{command} {name} is outdated - run '{name} {command}' to upgrade!",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			name, command := "myapp", "myapp update"
			if test.value != "" {
				name, command = test.value, "{name} {command}"
			}
			require.Equal(t, test.want, hint.message(test.template, name, command))
		})
	}

	clog.SetColorMode(clog.ColorAlways)
	require.Equal(t,
		"\x1b[38;5;208mmyapp is outdated - run \x1b[m"+
			"\x1b[2;38;5;208m'\x1b[m"+
			"\x1b[1;38;5;208mmyapp update\x1b[m"+
			"\x1b[2;38;5;208m'\x1b[m"+
			"\x1b[38;5;208m to upgrade!\x1b[m",
		hint.message(DefaultOutdatedHintMessage, "myapp", "myapp update"),
		"the quotes are a dim variant of the accent around the bold command",
	)
	require.Equal(t,
		"\x1b[2;38;5;208m'\x1b[m"+
			"\x1b[1;38;5;208mmyapp update\x1b[m"+
			"\x1b[2;38;5;208m'\x1b[m",
		hint.message("{command}", "myapp", "myapp update"),
		"empty literal parts render nothing",
	)
	require.Equal(t,
		"\x1b[38;5;208m{command} is old \x1b[m"+
			"\x1b[2;38;5;208m'\x1b[m"+
			"\x1b[1;38;5;208m{name}\x1b[m"+
			"\x1b[2;38;5;208m'\x1b[m",
		hint.message("{name} is old {command}", "{command}", "{name}"),
		"placeholders in values stay literal",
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

func TestOutdatedHintMessageOptionsIgnoreEmpty(t *testing.T) {
	t.Parallel()

	hint := NewOutdatedHint(WithOutdatedHintMessage(""), WithOutdatedDeadlineMessage(""))
	require.Empty(t, hint.hintMessage, "an empty template leaves the default in force")
	require.Empty(t, hint.deadlineMessage)
}

// captureLog runs fn with clog writing plain text to a buffer.
func captureLog(t *testing.T, fn func()) string {
	t.Helper()
	var buf bytes.Buffer
	clog.SetOutput(clog.NewOutput(&buf, clog.ColorNever))
	t.Cleanup(func() { clog.SetOutput(clog.Stdout(clog.ColorAuto)) })
	fn()
	return buf.String()
}

//nolint:paralleltest // clog output is global
func TestOutdatedHintLogs(t *testing.T) {
	custom := NewOutdatedHint(
		WithOutdatedHintMessage("Upgrade {name} with {command}"),
		WithOutdatedDeadlineMessage("{name} expires - run {command}"),
	)
	for _, test := range []struct {
		name string
		log  func()
		want string
	}{
		{
			name: "hint",
			log:  func() { NewOutdatedHint().Log("Myapp", "myapp", "1.0.0", "1.4.0") },
			want: "WRN 💡 Myapp is outdated - run 'myapp update' to upgrade! installed=1.0.0 latest=1.4.0\n",
		},
		{
			name: "deadline",
			log: func() {
				NewOutdatedHint().LogDeadline("Myapp", "myapp", "1.0.0", "1.4.0", 32*time.Hour+29*time.Second)
			},
			want: "WRN 💡 Myapp is outdated - run 'myapp update' before the deadline! installed=1.0.0 latest=1.4.0 deadline=1d8h\n",
		},
		{
			name: "custom hint",
			log:  func() { custom.Log("Myapp", "myapp", "1.0.0", "1.4.0") },
			want: "WRN 💡 Upgrade Myapp with 'myapp update' installed=1.0.0 latest=1.4.0\n",
		},
		{
			name: "custom deadline",
			log:  func() { custom.LogDeadline("Myapp", "myapp", "1.0.0", "1.4.0", 90*time.Minute) },
			want: "WRN 💡 Myapp expires - run 'myapp update' installed=1.0.0 latest=1.4.0 deadline=1h30m\n",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.want, captureLog(t, test.log))
		})
	}
}

//nolint:paralleltest // clog output is global
func TestOutdatedHintZeroValue(t *testing.T) {
	var hint OutdatedHint
	require.Equal(t,
		"WRN Myapp is outdated - run 'myapp update' to upgrade! installed=1.0.0 latest=1.4.0\n",
		captureLog(t, func() { hint.Log("Myapp", "myapp", "1.0.0", "1.4.0") }),
	)
	require.Equal(
		t,
		"WRN Myapp is outdated - run 'myapp update' before the deadline! installed=1.0.0 latest=1.4.0 deadline=1h30m\n",
		captureLog(
			t,
			func() { hint.LogDeadline("Myapp", "myapp", "1.0.0", "1.4.0", 90*time.Minute) },
		),
	)
}
