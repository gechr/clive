// Package notify performs a passive, never-blocking "you're behind" check for a
// Go CLI and prints a one-line hint when a newer release ref exists.
//
// A ref is an opaque release identifier: usually a semver tag, but it may be a
// commit hash or another caller-defined token when [WithLatestFunc] and
// [WithComparator] are supplied. The hint is served from a small cache file - an
// instant disk read, never the network - so it adds no latency to the command.
// When that cache is stale, a background goroutine refreshes it; the refresh is
// abandoned at process exit unless the host calls [AwaitRefresh]. The flush
// re-reads the cache, so a refresh that finishes while the command runs is shown
// that same run; otherwise its result appears on the next invocation. The
// auto-printed hint is itself throttled to once per notify interval (default 24h,
// [WithNotifyInterval]), independent of the refresh interval (default 24h,
// [WithRefreshInterval]); either interval set non-positive disables its throttle.
// A tool describes itself with an [updater.Tool] - the same Config its
// self-update uses, such as a brew.Config, goinstall.Config, or github.Config -
// calls [Check] before dispatching its command, and invokes the returned flush
// function after:
//
//	flush := notify.Check(brew.New(clive.Info{Module: "github.com/example/myapp"}))
//	defer flush()
//
// The per-tool kill switch MYAPP_NO_UPDATE_CHECK (derived from the binary name)
// is a global opt-out: [Check] and [Pending] do not schedule a refresh and
// [Pending] reports no update. A non-terminal stderr only suppresses the
// auto-printed hint returned by [Check]; it does not gate [Pending].
//
// The verdict is failure-tolerant: a background refresh that fails re-stamps the
// last successfully fetched ref to honour the cooldown and records the failure,
// but a known, still-valid newer ref keeps reporting pending. The failure governs
// only refresh scheduling and the cooldown, never whether an update is shown, so a
// transient outage cannot silence an update the tool already discovered. A check
// that has never succeeded has no cached ref and so reports nothing.
//
// [Pending] exposes the same verdict without printing so hosts can render update
// state in their own UI. Its [Result] also carries Failed (the last refresh
// failed, so the ref may be stale) and Dismissed (the ref was dismissed via
// [Skip]), letting a host distinguish no update, a known-but-stale update, and a
// dismissed update. [Skip] records a dismissed ref in the same cache. The
// dismissal suppresses hints only while the latest known ref is exactly the
// dismissed ref; when the latest ref changes, normal comparator-based behavior
// resumes, including for non-semver refs where ordering is undefined. The cache
// file remains mtime-based for cooldowns. New writes use a JSON object holding
// the active track, latest ref, dismissed ref, and last-refresh failure state;
// old single-line files are read as "latest ref for this cache file's active
// track, no dismissal".
//
// By default "latest" is the highest semver tag in the tool's GitHub repository,
// compared with semver ordering and the existing dev-build base-tag rule. A tool
// whose releases are not readable GitHub tags - a private repo, rolling commit
// hashes, or an artifact bucket - overrides lookup, comparison, display, and
// track with [WithLatestFunc], [WithComparator], [WithRefDisplay], and
// [WithChannel] while keeping the same cache and cooldown behavior.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/gechr/clive"
	"github.com/gechr/clive/updater"
	"github.com/gechr/clive/version"
	"github.com/gechr/clog"
	xos "github.com/gechr/x/os"
	"github.com/gechr/x/shell"
	"github.com/gechr/x/terminal"
)

const (
	// defaultRefreshInterval is the minimum gap between network refreshes. The
	// cache mtime records the last refresh, so the network is hit at most once per
	// interval. [WithRefreshInterval] overrides it.
	defaultRefreshInterval = 24 * time.Hour

	// defaultNotifyInterval is the minimum gap between repeat auto-printed hints.
	// A pending update is surfaced at most once per interval rather than on every
	// invocation; [WithNotifyInterval] overrides it, and a non-positive interval
	// disables the throttle so every run prints.
	defaultNotifyInterval = 24 * time.Hour

	// lookupTimeout bounds the background tag fetch.
	lookupTimeout = 2 * time.Second

	// stampPerm is the mode of the cache file.
	stampPerm = 0o644

	// dirPerm is the mode of the per-tool cache directory.
	dirPerm = 0o755

	// stampDirName is the subdirectory of the per-tool cache directory holding
	// the stamp files.
	stampDirName = "last-update"

	// refreshStampName is the cache file under the stamp directory. Its content
	// records the latest known ref and dismissed ref; its mtime is when that was
	// last refreshed.
	refreshStampName = "check"

	// notifyStampName is the marker file whose mtime records when the auto-printed
	// hint was last shown. It is kept separate from refreshStampName so recording a
	// hint never disturbs the refresh mtime, and is empty - only its mtime matters.
	notifyStampName = "notify"

	// stampVersion is the current structured cache file format.
	stampVersion = 1

	// envSuffix is appended to the upper-cased binary name to form the kill
	// switch: "myapp" becomes "MYAPP_NO_UPDATE_CHECK".
	envSuffix = "_NO_UPDATE_CHECK"

	// allowOutdatedSuffix is appended to the upper-cased binary name to form the
	// [Require] override: "myapp" becomes "MYAPP_ALLOW_OUTDATED".
	allowOutdatedSuffix = "_ALLOW_OUTDATED"

	// updateGraceSuffix is appended to the upper-cased binary name to form the
	// [Require] grace override: "myapp" becomes "MYAPP_UPDATE_GRACE".
	updateGraceSuffix = "_UPDATE_GRACE"

	// updateColor is the orange (256-colour 208) accent for the update message.
	updateColor = "208"
)

var refreshes = newRefreshTracker()

// ErrOutdated is matched by every [*OutdatedError] via errors.Is.
var ErrOutdated = errors.New("notify: build is outdated")

// OutdatedError reports that [Require] refused to run a build whose pending
// update has been available for longer than the grace period.
type OutdatedError struct {
	// Name is the tool's display name.
	Name string
	// Command is the self-update command the user should run.
	Command string
	// AllowEnv is the environment variable that permits running anyway.
	AllowEnv string
	// Installed and Latest are the display-formatted refs, without a leading "v".
	Installed string
	Latest    string
	// Since is when the latest ref became available (see [Result.Since]).
	Since time.Time
	// Grace is the grace period that has elapsed since then.
	Grace time.Duration
}

func (e *OutdatedError) Error() string {
	return fmt.Sprintf(
		"%s %s is outdated - run '%s' to upgrade to %s (or set %s=1 to run anyway)",
		e.Name, e.Installed, e.Command, e.Latest, e.AllowEnv,
	)
}

// Is reports whether target is [ErrOutdated].
func (e *OutdatedError) Is(target error) bool {
	return target == ErrOutdated
}

// Check serves an "update available" hint from the per-tool cache and, when that
// cache is stale, refreshes it in the background for the next invocation. It
// never blocks and never touches the network on the calling path. tool describes
// the tool: its binary name forms the kill-switch env var, the cache namespace,
// and the `<binary> update` command, and its display name opens the message.
//
// The returned function prints the hint; the caller invokes it after its command
// completes, so the hint follows the command's own output. It is a no-op when no
// update is pending, when the check is disabled, or when stderr is not a
// terminal. Non-terminal stderr suppresses only printing; stale caches may still
// refresh in the background.
func Check(tool updater.Tool, opts ...Option) func() {
	c := newChecker(tool, opts...)

	if os.Getenv(c.envVar()) != "" {
		return func() {}
	}

	flush := c.hint()
	if !terminal.Is(os.Stderr) {
		return func() {}
	}
	return flush
}

// Result is the update verdict read from the notify cache.
type Result struct {
	// Published is when LatestRef was released, as reported by the lookup (see
	// [Release]). It is zero when the lookup does not report publication times.
	Published time.Time
	// Seen is when this machine first cached LatestRef. It is zero until a
	// refresh records it.
	Seen time.Time
	// CurrentRef is the running build's raw ref.
	CurrentRef string
	// LatestRef is the latest raw ref known for Track.
	LatestRef string
	// LatestIsUpdate reports the comparator verdict before dismissal is applied.
	LatestIsUpdate bool
	// Failed reports that the last background refresh failed, so LatestRef may be
	// stale - it is the last successfully fetched ref, not a fresh lookup. A known
	// update is still reported through a transient failure; this flag only lets a
	// host annotate that the data behind it could not be confirmed this run.
	Failed bool
	// Dismissed reports that LatestRef was dismissed via [Skip] and still matches
	// the dismissed ref, so the update is suppressed. It distinguishes "you
	// dismissed this" from "no update". A newer LatestRef clears it.
	Dismissed bool
	// Track is the active release track name.
	Track string
	// CurrentDisplay is CurrentRef after [WithRefDisplay].
	CurrentDisplay string
	// LatestDisplay is LatestRef after [WithRefDisplay].
	LatestDisplay string
}

// Since is when the latest ref became available: the earlier of its
// publication time, when the lookup reported one, and when this machine first
// cached it. A publication time can precede first observation, but never moves
// the baseline later: the ref was demonstrably available once seen, so a
// publication time learned afterwards (say, a re-upload) cannot restart the
// [Require] grace period. It is zero when neither is known.
func (r Result) Since() time.Time {
	switch {
	case r.Published.IsZero():
		return r.Seen
	case r.Seen.IsZero() || r.Published.Before(r.Seen):
		return r.Published
	default:
		return r.Seen
	}
}

// Pending returns the cached update verdict without printing. The bool is
// LatestIsUpdate && !Dismissed: it reports whether there is an update to act on
// after the comparator, track, cache, and dismissal state are applied. It is not
// gated by a failed refresh - a known newer ref keeps reporting true through a
// transient failure - so consult [Result.Failed] to learn the data may be stale
// and [Result.Dismissed] to tell a dismissal from no update. It uses the same
// stale-cache background refresh path as [Check], but unlike the auto-printed
// hint it does not require a TTY.
func Pending(tool updater.Tool, opts ...Option) (Result, bool) {
	c := newChecker(tool, opts...)
	if os.Getenv(c.envVar()) != "" {
		return Result{}, false
	}
	c.scheduleRefresh()
	return c.pending()
}

// Skip dismisses ref on the active track until the latest known ref changes.
// The dismissal is persisted in the notify cache and survives process restarts.
func Skip(tool updater.Tool, ref string, opts ...Option) error {
	c := newChecker(tool, opts...)
	st, _, cached := c.readStamp()
	if !cached || st.Track != c.channel {
		st = stamp{Track: c.channel}
	}
	st.Track = c.channel
	st.Skipped = ref
	return c.saveStamp(st)
}

// Require is [Check] for a tool that refuses to run once it falls too far behind.
// When an update is pending and has been available ([Result.Since]) for at
// least grace, it returns an [*OutdatedError] instead of letting the command
// run. Until then it warns before every command with the time remaining, in
// place of the throttled hint. Both print whether or not stderr is a terminal,
// since they report that the tool is about to stop working. A ref dismissed
// with [Skip] only silences the passive hint: it is still enforced.
//
// grace is the tool's default. The per-tool MYAPP_UPDATE_GRACE (derived from
// the binary name) overrides it with a Go duration such as "24h", so a user can
// shorten, lengthen or - with a positive value - opt into enforcement for a
// tool whose default is zero; "0" turns enforcement off. A malformed or negative
// value is ignored in favour of the default. MYAPP_ALLOW_OUTDATED set to any
// non-empty value - even "0" or "false" - downgrades the refusal to a warning,
// and MYAPP_NO_UPDATE_CHECK disables the whole check, refusal included.
//
// A pending update whose availability time is not yet known falls back to the
// passive hint, as does a non-positive grace. Like [Check], the verdict comes
// from the cache and never blocks on the network, so the refusal takes effect
// from the first invocation after a refresh learns of the update.
//
// The grace period is per release: it runs from when the latest ref became
// available, not from when the installed build fell behind. A tool releasing
// more often than its grace period can therefore keep an old installation
// runnable indefinitely. Equally, a publication time can predate the release
// becoming installable, so the grace period must cover any packaging delay.
//
// The returned flush function is never nil. Invoke it after the command
// completes, as with [Check].
func Require(tool updater.Tool, grace time.Duration, opts ...Option) (func(), error) {
	c := newChecker(tool, opts...)
	if os.Getenv(c.envVar()) != "" {
		return func() {}, nil
	}
	return c.require(c.updateGrace(grace))
}

// updateGrace applies the MYAPP_UPDATE_GRACE override to the tool's default.
// The value is never logged, only the variable name.
func (c *checker) updateGrace(fallback time.Duration) time.Duration {
	name := c.updateGraceEnvVar()
	raw := os.Getenv(name)
	if raw == "" {
		return fallback
	}
	grace, err := time.ParseDuration(raw)
	if err != nil || grace < 0 {
		clog.Debug().Str("env", name).Msg("Ignoring invalid update grace override")
		return fallback
	}
	return grace
}

// require implements [Require] once the kill switch has been checked.
func (c *checker) require(grace time.Duration) (func(), error) {
	flush := c.hint()
	if !terminal.Is(os.Stderr) {
		flush = func() {}
	}
	if grace <= 0 {
		return flush, nil
	}
	// Dismissal only silences the passive hint, so enforcement consults the
	// comparator verdict directly.
	res, _ := c.pending()
	since := res.Since()
	if !res.LatestIsUpdate || since.IsZero() {
		return flush, nil
	}

	noop := func() {}
	installed, latest := c.hintRefs(res)
	if remaining := since.Add(grace).Sub(c.now()); remaining > 0 {
		c.hintStyle().
			LogDeadline(c.tool.DisplayName(), c.tool.BinaryName(), installed, latest, remaining)
		return noop, nil
	}
	if os.Getenv(c.allowOutdatedEnvVar()) != "" {
		clog.Warn().
			Str("installed", installed).
			Str("latest", latest).
			Msgf("Running an outdated %s because %s is set", c.tool.DisplayName(), c.allowOutdatedEnvVar())
		return noop, nil
	}
	return noop, &OutdatedError{
		Name:      c.tool.DisplayName(),
		Command:   c.hintStyle().Command(c.tool.BinaryName()),
		AllowEnv:  c.allowOutdatedEnvVar(),
		Installed: version.RemovePrefix(res.CurrentDisplay),
		Latest:    version.RemovePrefix(res.LatestDisplay),
		Since:     since,
		Grace:     grace,
	}
}

// AwaitRefresh waits for in-flight background refreshes to finish, returning
// true when there were none or all completed before timeout. It returns false
// when timeout elapses, and never waits longer than timeout.
func AwaitRefresh(timeout time.Duration) bool {
	return refreshes.wait(timeout)
}

// checker holds the resolved configuration for one check.
type checker struct {
	tool            updater.Tool
	current         string
	channel         string
	client          *http.Client
	cacheDir        string
	stampDir        string
	refreshStamp    string
	notifyStamp     string
	color           color.Color
	latest          ReleaseFunc
	now             func() time.Time
	comparator      func(current, latest string) bool
	display         func(string) string
	hintOpts        []updater.HintOption
	refreshInterval time.Duration
	notifyInterval  time.Duration
}

// stamp is the structured cache file format. Published is the lookup-reported
// release time of Latest and Seen is when Latest was first cached; both are
// omitted when unknown, so older readers ignore them.
type stamp struct {
	Version   int       `json:"version"`
	Track     string    `json:"track"`
	Latest    string    `json:"latest"`
	Published time.Time `json:"published,omitzero"`
	Seen      time.Time `json:"seen,omitzero"`
	Skipped   string    `json:"skipped,omitempty"`
	Failed    bool      `json:"failed,omitempty"`
}

// newChecker builds a checker with real-run defaults, then applies opts.
func newChecker(tool updater.Tool, opts ...Option) *checker {
	c := &checker{
		tool:         tool,
		current:      clive.Current(),
		client:       &http.Client{Timeout: lookupTimeout},
		cacheDir:     defaultCacheDir(tool.BinaryName()),
		stampDir:     stampDirName,
		refreshStamp: refreshStampName,
		notifyStamp:  notifyStampName,
		color:        lipgloss.Color(updateColor),
		comparator:   newer,
		now:          time.Now,
		display: func(s string) string {
			return s
		},
		refreshInterval: defaultRefreshInterval,
		notifyInterval:  defaultNotifyInterval,
	}
	// Default to the tool's own latest-ref lookup, reading c.client at call time so
	// a WithTransport seam still applies; WithLatestFunc replaces it wholesale.
	c.latest = func(ctx context.Context) (Release, error) {
		ref, err := c.tool.LatestRef(ctx, c.client)
		return Release{Ref: ref}, err
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// hint schedules a background refresh when the cache is missing or stale and
// returns a function that prints the "update available" line. The returned
// function re-reads the cache when invoked, so a refresh that completes while
// the command runs is reflected this run; otherwise the result appears on the
// next invocation. It performs no network I/O on the calling path.
func (c *checker) hint() func() {
	c.scheduleRefresh()

	return func() {
		res, ok := c.pending()
		if !ok || !c.notifyDue() {
			return
		}
		c.printHint(res)
		c.markNotified()
	}
}

// notifyDue reports whether enough time has elapsed since the last auto-printed
// hint for another to be shown. A non-positive interval, an absent cache, or an
// unreadable marker all mean due, so a hint that cannot record itself simply
// shows again next time.
func (c *checker) notifyDue() bool {
	if c.notifyInterval <= 0 || c.cacheDir == "" {
		return true
	}
	info, err := os.Stat(c.notifyPath())
	if err != nil {
		return true
	}
	return time.Since(info.ModTime()) >= c.notifyInterval
}

// markNotified stamps the notify marker's mtime to now, starting the interval
// before the next hint. The file content is irrelevant - only its mtime matters
// - and failures are ignored.
func (c *checker) markNotified() {
	if c.cacheDir == "" {
		return
	}
	path := c.notifyPath()
	if err := xos.EnsureDir(filepath.Dir(path), dirPerm); err != nil {
		return
	}
	_ = xos.AtomicWrite(path, nil, stampPerm)
}

// scheduleRefresh starts a background refresh when the active track's cache is
// missing, stale, or belongs to another track.
func (c *checker) scheduleRefresh() {
	st, checkedAt, cached := c.readStamp()
	if !cached || st.Track != c.channel || time.Since(checkedAt) >= c.refreshInterval {
		c.startRefresh()
	}
}

// startRefresh runs refresh in the background and registers it for
// [AwaitRefresh].
func (c *checker) startRefresh() {
	refreshes.start()
	go func() {
		defer refreshes.done()
		c.refresh()
	}()
}

// shouldHint reports the latest cached tag and whether it is newer than the
// running build. It re-reads the cache, so a background refresh that has since
// completed is taken into account.
func (c *checker) shouldHint() (string, bool) {
	res, ok := c.pending()
	return res.LatestRef, ok
}

// pending reads the active track's cache and evaluates the shared update
// verdict used by Check and Pending.
func (c *checker) pending() (Result, bool) {
	res := Result{
		CurrentRef:     c.current,
		Track:          c.channel,
		CurrentDisplay: c.display(c.current),
	}

	st, _, cached := c.readStamp()
	if !cached || st.Track != c.channel {
		return res, false
	}
	res.LatestRef = st.Latest
	res.LatestDisplay = c.display(st.Latest)
	res.Published = st.Published
	res.Seen = st.Seen
	res.Failed = st.Failed
	// A check that has never succeeded leaves Latest empty, so the failure case on
	// a first run reports not-pending here regardless of res.Failed.
	if st.Latest == "" {
		return res, false
	}
	res.LatestIsUpdate = c.comparator(c.current, st.Latest)
	// Failure is deliberately not consulted below: a known, still-valid newer ref
	// keeps reporting pending through a transient refresh failure. st.Failed only
	// drives refresh scheduling and the cooldown re-stamp, recorded on Result.
	res.Dismissed = st.Skipped != "" && st.Latest == st.Skipped
	if res.Dismissed {
		return res, false
	}
	return res, res.LatestIsUpdate
}

// refresh fetches the latest ref and rewrites the cache. On failure it re-stamps
// the prior active-track value, so a failing check still respects the cooldown
// instead of refetching on every invocation. It is meant to run in its own
// goroutine.
func (c *checker) refresh() {
	ctx, cancel := context.WithTimeout(context.Background(), lookupTimeout)
	defer cancel()

	st, _, cached := c.readStamp()
	if !cached || st.Track != c.channel {
		st = stamp{Track: c.channel}
	}
	st.Track = c.channel

	release, err := c.latest(ctx)
	if err != nil {
		clog.Debug().Err(err).Msg("Update check failed")
		st.Failed = true
		_ = c.saveStamp(st)
		return
	}
	c.record(&st, release)
	_ = c.saveStamp(st)
}

// record stores release as the latest known ref. A new ref starts Seen afresh
// and takes the lookup's publication time. The same ref keeps the earliest
// publication time known for it, so a refresh without metadata or a re-upload
// of the same release never restarts the [Require] grace period; Seen is only
// filled in when an older cache lacks it.
func (c *checker) record(st *stamp, release Release) {
	if st.Latest != release.Ref {
		st.Latest = release.Ref
		st.Published = release.Published
		st.Seen = c.now()
		st.Failed = false
		return
	}
	if st.Seen.IsZero() {
		st.Seen = c.now()
	}
	if st.Published.IsZero() ||
		(!release.Published.IsZero() && release.Published.Before(st.Published)) {
		st.Published = release.Published
	}
	st.Failed = false
}

// readStamp returns the cached latest ref and when it was written. cached is
// false on the first run or when no cache directory is available.
func (c *checker) readStamp() (stamp, time.Time, bool) {
	if c.cacheDir == "" {
		return stamp{}, time.Time{}, false
	}
	path := c.stampPath()
	data, err := os.ReadFile(path)
	if err != nil {
		return stamp{}, time.Time{}, false
	}
	info, err := os.Stat(path)
	if err != nil {
		return stamp{}, time.Time{}, false
	}
	st, ok := c.decodeStamp(data)
	if !ok {
		return stamp{}, time.Time{}, false
	}
	return st, info.ModTime(), true
}

// decodeStamp reads both the current JSON cache and the old one-line format.
func (c *checker) decodeStamp(data []byte) (stamp, bool) {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return stamp{Track: c.channel}, true
	}
	if strings.HasPrefix(trimmed, "{") {
		var st stamp
		if err := json.Unmarshal([]byte(trimmed), &st); err != nil {
			return stamp{}, false
		}
		return st, true
	}
	return stamp{Track: c.channel, Latest: trimmed}, true
}

// writeStamp records latest as the cache content for the active track, stamping
// the file's mtime to now. Failures are ignored: a check that cannot persist
// simply runs again next time, which is harmless.
func (c *checker) writeStamp(latest string) {
	st, _, cached := c.readStamp()
	if !cached || st.Track != c.channel {
		st = stamp{Track: c.channel}
	}
	st.Track = c.channel
	c.record(&st, Release{Ref: latest})
	_ = c.saveStamp(st)
}

// saveStamp persists st atomically using the cache mtime as the refresh stamp.
func (c *checker) saveStamp(st stamp) error {
	if c.cacheDir == "" {
		return fmt.Errorf("notify: no cache directory")
	}
	path := c.stampPath()
	if err := xos.EnsureDir(filepath.Dir(path), dirPerm); err != nil {
		return err
	}
	st.Version = stampVersion
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return xos.AtomicWrite(path, data, stampPerm)
}

// stampPath returns the active track's refresh cache file.
func (c *checker) stampPath() string {
	return c.cacheFile(c.refreshStamp)
}

// notifyPath returns the active track's hint marker file.
func (c *checker) notifyPath() string {
	return c.cacheFile(c.notifyStamp)
}

// cacheFile returns base under the stamp directory, namespaced for the active
// track so each track keeps an independent cache.
func (c *checker) cacheFile(base string) string {
	if c.channel != "" {
		base += "-" + url.PathEscape(c.channel)
	}
	return filepath.Join(c.cacheDir, c.stampDir, base)
}

// refreshTracker tracks background refreshes without spawning wait goroutines.
type refreshTracker struct {
	mu       sync.Mutex
	inFlight int
	idle     chan struct{}
}

func newRefreshTracker() *refreshTracker {
	idle := make(chan struct{})
	close(idle)
	return &refreshTracker{idle: idle}
}

func (t *refreshTracker) start() {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.inFlight == 0 {
		t.idle = make(chan struct{})
	}
	t.inFlight++
}

func (t *refreshTracker) done() {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.inFlight--
	if t.inFlight == 0 {
		close(t.idle)
	}
}

func (t *refreshTracker) wait(timeout time.Duration) bool {
	t.mu.Lock()
	if t.inFlight == 0 {
		t.mu.Unlock()
		return true
	}
	idle := t.idle
	t.mu.Unlock()

	if timeout <= 0 {
		select {
		case <-idle:
			return true
		default:
			return false
		}
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-idle:
		return true
	case <-timer.C:
		return false
	}
}

// envVar is the per-tool kill switch, such as "MYAPP_NO_UPDATE_CHECK".
func (c *checker) envVar() string {
	return strings.ToUpper(c.tool.BinaryName()) + envSuffix
}

// allowOutdatedEnvVar is the per-tool [Require] override, such as
// "MYAPP_ALLOW_OUTDATED".
func (c *checker) allowOutdatedEnvVar() string {
	return strings.ToUpper(c.tool.BinaryName()) + allowOutdatedSuffix
}

// updateGraceEnvVar is the per-tool [Require] grace override, such as
// "MYAPP_UPDATE_GRACE".
func (c *checker) updateGraceEnvVar() string {
	return strings.ToUpper(c.tool.BinaryName()) + updateGraceSuffix
}

// hintStyle builds the update hint with the checker's colour and options.
func (c *checker) hintStyle() updater.OutdatedHint {
	opts := append([]updater.HintOption{updater.WithOutdatedHintColor(c.color)}, c.hintOpts...)
	return updater.NewOutdatedHint(opts...)
}

// printHint logs the one-line "update available" hint: the 💡 symbol, the
// installed and latest refs as fields, and a coloured message whose
// `<binary> update` command is bold.
func (c *checker) printHint(res Result) {
	installed, latest := c.hintRefs(res)
	c.hintStyle().Log(c.tool.DisplayName(), c.tool.BinaryName(), installed, latest)
}

// hintRefs returns the rendered installed/latest fields used by printHint, with a
// leading "v" stripped so they read like a from→to version change.
func (c *checker) hintRefs(res Result) (string, string) {
	return c.tool.VersionLink(version.RemovePrefix(res.CurrentDisplay)),
		c.tool.VersionLink(version.RemovePrefix(res.LatestDisplay))
}

// defaultCacheDir namespaces the cache file under the user cache directory
// ($XDG_CACHE_HOME or ~/.cache) by tool name.
func defaultCacheDir(name string) string {
	dir, err := shell.CacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, name)
}

// newer reports whether latest is a strictly greater release than current. A dev
// build sits ahead of its base tag, so it is compared on that base release:
// being a commit or two past the latest tag is not "behind" it. Unparseable
// versions yield false, so a malformed tag never nags.
func newer(current, latest string) bool {
	cur, err := version.Parse(current)
	if err != nil {
		return false
	}
	lat, err := version.Parse(latest)
	if err != nil {
		return false
	}
	if version.IsDev(current) {
		cur = cur.Core()
	}
	return version.GreaterThan(lat, cur)
}

// maxLatestBody bounds how much of a [WithLatestURL] document is read: the ref
// is its first line, so anything larger is not a version document.
const maxLatestBody = 4 << 10

// fetchLatestURL implements [WithLatestURL].
func (c *checker) fetchLatestURL(
	ctx context.Context,
	url string,
	header http.Header,
) (Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Release{}, fmt.Errorf("notify: create latest request: %w", err)
	}
	for key, values := range header {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("notify: fetch latest: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("notify: fetch latest: unexpected status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxLatestBody))
	if err != nil {
		return Release{}, fmt.Errorf("notify: read latest: %w", err)
	}
	line, _, _ := strings.Cut(string(body), "\n")
	ref := strings.TrimSpace(line)
	if ref == "" {
		return Release{}, errors.New("notify: latest document is empty")
	}
	release := Release{Ref: ref}
	if published, err := http.ParseTime(resp.Header.Get("Last-Modified")); err == nil {
		release.Published = published.UTC()
	}
	return release, nil
}
