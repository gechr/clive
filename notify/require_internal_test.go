package notify

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var published = time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)

func releaseFunc(ref string, at time.Time) ReleaseFunc {
	return func(context.Context) (Release, error) {
		return Release{Ref: ref, Published: at}, nil
	}
}

func fixedClock(at time.Time) Option {
	return func(c *checker) { c.now = func() time.Time { return at } }
}

func TestRefreshRecordsPublishedAndSeen(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	first := published.Add(time.Hour)
	newChecker(
		cfg(),
		WithCacheDir(dir),
		fixedClock(first),
		WithReleaseFunc(releaseFunc("v2.0.0", published)),
	).refresh()

	st, _, cached := newChecker(cfg(), WithCacheDir(dir)).readStamp()
	require.True(t, cached)
	require.Equal(t, "v2.0.0", st.Latest)
	require.True(t, published.Equal(st.Published))
	require.True(t, first.Equal(st.Seen))

	// The same ref keeps its first-seen time.
	newChecker(
		cfg(),
		WithCacheDir(dir),
		fixedClock(first.Add(time.Hour)),
		WithReleaseFunc(releaseFunc("v2.0.0", published)),
	).refresh()
	st, _, _ = newChecker(cfg(), WithCacheDir(dir)).readStamp()
	require.True(t, first.Equal(st.Seen))

	// A new ref is seen afresh, and a lookup without publication times clears it.
	later := first.Add(48 * time.Hour)
	newChecker(
		cfg(),
		WithCacheDir(dir),
		fixedClock(later),
		WithLatestFunc(func(context.Context) (string, error) {
			return "v2.1.0", nil
		}),
	).refresh()
	st, _, _ = newChecker(cfg(), WithCacheDir(dir)).readStamp()
	require.Equal(t, "v2.1.0", st.Latest)
	require.True(t, st.Published.IsZero())
	require.True(t, later.Equal(st.Seen))
}

func TestOldFormatCacheGainsSeenOnRefresh(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, stampDirName, refreshStampName)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), dirPerm))
	require.NoError(t, os.WriteFile(path, []byte("v2.0.0\n"), stampPerm))

	res, _ := Pending(
		cfg(),
		WithCacheDir(dir),
		WithCurrentVersion("v1.0.0"),
		WithRefreshInterval(time.Hour),
	)
	require.True(t, res.Since().IsZero(), "an old cache has no availability time")

	now := published.Add(time.Hour)
	newChecker(
		cfg(),
		WithCacheDir(dir),
		fixedClock(now),
		WithLatestFunc(func(context.Context) (string, error) {
			return "v2.0.0", nil
		}),
	).refresh()
	res, _ = Pending(
		cfg(),
		WithCacheDir(dir),
		WithCurrentVersion("v1.0.0"),
		WithRefreshInterval(time.Hour),
	)
	require.True(t, now.Equal(res.Since()), "the next refresh starts the clock")
}

func TestResultSinceIsEarliestKnown(t *testing.T) {
	t.Parallel()

	seen := published.Add(24 * time.Hour)
	require.True(
		t,
		published.Equal(Result{Published: published, Seen: seen}.Since()),
		"publication before first sight",
	)
	require.True(
		t,
		published.Equal(Result{Published: seen, Seen: published}.Since()),
		"publication learned after first sight",
	)
	require.True(t, published.Equal(Result{Published: published}.Since()))
	require.True(t, seen.Equal(Result{Seen: seen}.Since()))
	require.True(t, Result{}.Since().IsZero())
}

func TestRequireStaysExpiredWhenPublicationArrivesLate(t *testing.T) {
	t.Parallel()

	// Seen long ago with no publication time, so already refused. A later
	// refresh reports a publication time of now for the same ref.
	now := published.Add(100 * time.Hour)
	c := newChecker(cfg(), WithCacheDir(t.TempDir()), WithCurrentVersion("v1.0.0"), fixedClock(now))
	require.NoError(t, c.saveStamp(stamp{Latest: "v1.4.0", Seen: published}))
	_, err := c.require(72 * time.Hour)
	require.ErrorIs(t, err, ErrOutdated)

	WithReleaseFunc(releaseFunc("v1.4.0", now))(c)
	c.refresh()
	_, err = c.require(72 * time.Hour)
	require.ErrorIs(t, err, ErrOutdated)
}

func TestWithLatestURL(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name         string
		status       int
		body         string
		lastModified string
		want         Release
		err          string
	}{
		{
			name:         "ref and publication time",
			status:       http.StatusOK,
			body:         "v1.4.0\n",
			lastModified: "Sun, 01 Mar 2026 09:00:00 GMT",
			want:         Release{Ref: "v1.4.0", Published: published},
		},
		{name: "first line only", status: http.StatusOK, body: " v1.4.0 \nnotes\n", want: Release{Ref: "v1.4.0"}},
		{name: "malformed last modified", status: http.StatusOK, body: "v1.4.0", lastModified: "soon", want: Release{Ref: "v1.4.0"}},
		{name: "empty document", status: http.StatusOK, body: "\n", err: "notify: latest document is empty"},
		{name: "server error", status: http.StatusForbidden, err: "notify: fetch latest: unexpected status 403"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var agent string
			transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				agent = r.Header.Get("User-Agent")
				resp := response(test.status, test.body)
				if test.lastModified != "" {
					resp.Header.Set("Last-Modified", test.lastModified)
				}
				return resp, nil
			})
			c := newChecker(
				cfg(),
				WithCacheDir(t.TempDir()),
				WithLatestURL(
					"https://example.com/myapp/latest.txt",
					http.Header{"User-Agent": {"myapp-check"}},
				),
				WithTransport(transport),
			)
			got, err := c.latest(t.Context())
			require.Equal(t, "myapp-check", agent)
			if test.err != "" {
				require.EqualError(t, err, test.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, test.want.Ref, got.Ref)
			require.True(t, test.want.Published.Equal(got.Published))
		})
	}
}

// requireChecker caches latest as the pending update, published at the given
// time, and returns a checker whose clock reads now.
func requireChecker(t *testing.T, latest string, at, now time.Time) *checker {
	t.Helper()
	dir := t.TempDir()
	c := newChecker(cfg(), WithCacheDir(dir), WithCurrentVersion("v1.0.0"), fixedClock(now))
	require.NoError(t, c.saveStamp(stamp{Latest: latest, Published: at, Seen: at}))
	return c
}

func TestRequire(t *testing.T) {
	t.Parallel()

	grace := 72 * time.Hour
	for _, test := range []struct {
		name   string
		latest string
		at     time.Time
		now    time.Time
		grace  time.Duration
		err    string
	}{
		{name: "up to date", latest: "v1.0.0", at: published, now: published.Add(30 * grace), grace: grace},
		{name: "within grace", latest: "v1.4.0", at: published, now: published.Add(time.Hour), grace: grace},
		{name: "availability unknown", latest: "v1.4.0", now: published.Add(30 * grace), grace: grace},
		{name: "enforcement disabled", latest: "v1.4.0", at: published, now: published.Add(30 * grace)},
		{
			name:   "grace elapsed",
			latest: "v1.4.0",
			at:     published,
			now:    published.Add(grace),
			grace:  grace,
			err:    "myapp 1.0.0 is outdated - run 'myapp update' to upgrade to 1.4.0 (or set MYAPP_ALLOW_OUTDATED=1 to run anyway)",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			flush, err := requireChecker(t, test.latest, test.at, test.now).require(test.grace)
			require.NotNil(t, flush)
			if test.err == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrOutdated)
			require.EqualError(t, err, test.err)
			outdated, ok := errors.AsType[*OutdatedError](err)
			require.True(t, ok)
			require.Equal(t, &OutdatedError{
				Name:      "myapp",
				Command:   "myapp update",
				AllowEnv:  "MYAPP_ALLOW_OUTDATED",
				Installed: "1.0.0",
				Latest:    "1.4.0",
				Since:     published,
				Grace:     grace,
			}, outdated)
		})
	}
}

func TestRequireHonoursHintCommand(t *testing.T) {
	t.Parallel()

	c := requireChecker(t, "v1.4.0", published, published.Add(time.Hour*100))
	WithOutdatedHintCommand("myapp --self-update")(c)
	_, err := c.require(time.Hour)
	require.EqualError(
		t,
		err,
		"myapp 1.0.0 is outdated - run 'myapp --self-update' to upgrade to 1.4.0 (or set MYAPP_ALLOW_OUTDATED=1 to run anyway)",
	)
}

//nolint:paralleltest // t.Setenv
func TestRequireAllowOutdated(t *testing.T) {
	t.Setenv("MYAPP_ALLOW_OUTDATED", "1")

	_, err := requireChecker(
		t,
		"v1.4.0",
		published,
		published.Add(time.Hour*100),
	).require(time.Hour)
	require.NoError(t, err)
}

//nolint:paralleltest // t.Setenv
func TestRequireKillSwitch(t *testing.T) {
	t.Setenv("MYAPP_NO_UPDATE_CHECK", "1")

	dir := t.TempDir()
	c := newChecker(cfg(), WithCacheDir(dir), WithCurrentVersion("v1.0.0"))
	require.NoError(t, c.saveStamp(stamp{Latest: "v1.4.0", Published: published, Seen: published}))

	flush, err := Require(cfg(), time.Hour, WithCacheDir(dir), WithCurrentVersion("v1.0.0"))
	require.NotNil(t, flush)
	require.NoError(t, err)
}

func TestRecordKeepsEarliestPublishedForSameRef(t *testing.T) {
	t.Parallel()

	seen := published.Add(time.Hour)
	st := stamp{}
	c := newChecker(cfg(), fixedClock(seen))
	c.record(&st, Release{Ref: "v2.0.0", Published: published})

	for _, release := range []Release{
		{Ref: "v2.0.0"}, // a refresh without metadata
		{Ref: "v2.0.0", Published: published.Add(24 * time.Hour)}, // a re-upload
	} {
		newChecker(cfg(), fixedClock(seen.Add(48*time.Hour))).record(&st, release)
		require.True(t, published.Equal(st.Published))
		require.True(t, seen.Equal(st.Seen))
	}

	earlier := published.Add(-time.Hour)
	c.record(&st, Release{Ref: "v2.0.0", Published: earlier})
	require.True(t, earlier.Equal(st.Published), "an earlier publication time wins")

	later := seen.Add(72 * time.Hour)
	newChecker(cfg(), fixedClock(later)).record(&st, Release{Ref: "v2.1.0"})
	require.True(t, st.Published.IsZero(), "a new ref clears the old publication time")
	require.True(t, later.Equal(st.Seen))
}

func TestRequireStaysExpiredAcrossRefreshWithoutMetadata(t *testing.T) {
	t.Parallel()

	// Seen is recent, as on a machine that only learned of the release lately,
	// so losing the publication time would restart the grace period.
	now := published.Add(100 * time.Hour)
	c := newChecker(cfg(), WithCacheDir(t.TempDir()), WithCurrentVersion("v1.0.0"), fixedClock(now))
	require.NoError(
		t,
		c.saveStamp(stamp{Latest: "v1.4.0", Published: published, Seen: now.Add(-time.Hour)}),
	)
	WithLatestFunc(func(context.Context) (string, error) { return "v1.4.0", nil })(c)
	c.refresh()

	_, err := c.require(72 * time.Hour)
	require.ErrorIs(t, err, ErrOutdated)
}

func TestRequireEnforcesDismissedRef(t *testing.T) {
	t.Parallel()

	expired := requireChecker(t, "v1.4.0", published, published.Add(100*time.Hour))
	require.NoError(t, Skip(cfg(), "v1.4.0", WithCacheDir(expired.cacheDir)))
	_, err := expired.require(72 * time.Hour)
	require.ErrorIs(t, err, ErrOutdated, "dismissal silences the hint, not the refusal")

	pending := requireChecker(t, "v1.4.0", published, published.Add(time.Hour))
	require.NoError(t, Skip(cfg(), "v1.4.0", WithCacheDir(pending.cacheDir)))
	_, err = pending.require(72 * time.Hour)
	require.NoError(t, err)
}

//nolint:paralleltest // t.Setenv
func TestRequireUpdateGraceOverride(t *testing.T) {
	now := published.Add(10 * time.Hour)
	for _, test := range []struct {
		name     string
		value    string
		fallback time.Duration
		outdated bool
	}{
		{name: "shortens the default", value: "1h", fallback: 72 * time.Hour, outdated: true},
		{name: "opts a passive tool in", value: "5h", outdated: true},
		{name: "zero turns enforcement off", value: "0", fallback: time.Hour},
		{name: "lengthens the default", value: "24h", fallback: time.Hour},
		{name: "malformed keeps the default", value: "soon", fallback: time.Hour, outdated: true},
		{name: "negative keeps the default", value: "-1h", fallback: time.Hour, outdated: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("MYAPP_UPDATE_GRACE", test.value)
			c := requireChecker(t, "v1.4.0", published, now)

			_, err := Require(
				cfg(),
				test.fallback,
				WithCacheDir(c.cacheDir),
				WithCurrentVersion("v1.0.0"),
				fixedClock(now),
			)
			if test.outdated {
				require.ErrorIs(t, err, ErrOutdated)
				return
			}
			require.NoError(t, err)
		})
	}
}
