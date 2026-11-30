package application

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TheQueenIsDead/budge/pkg/database/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func note(level models.NotificationLevel, title string, age time.Duration, read bool) models.Notification {
	n := models.Notification{
		Id:        title,
		Level:     level,
		Title:     title,
		Message:   "something went wrong",
		Source:    SourceAkahuSync,
		CreatedAt: time.Now().Add(-age),
	}
	if read {
		n.ReadAt = time.Now()
	}
	return n
}

func TestNotificationLevel(t *testing.T) {
	tests := []struct {
		level  models.NotificationLevel
		accent string
		icon   string
	}{
		{models.NotificationError, "brick", "bi-exclamation-octagon"},
		{models.NotificationWarning, "clay", "bi-exclamation-triangle"},
		{models.NotificationInfo, "slate", "bi-info-circle"},
		// An unrecognised level still renders as something.
		{models.NotificationLevel("shouting"), "slate", "bi-info-circle"},
	}

	for _, test := range tests {
		t.Run(string(test.level), func(t *testing.T) {
			assert.Equal(t, test.accent, test.level.Accent())
			assert.Equal(t, test.icon, test.level.Icon())
		})
	}
}

func TestNotificationUnread(t *testing.T) {
	assert.True(t, note(models.NotificationError, "a", 0, false).Unread())
	assert.False(t, note(models.NotificationError, "b", 0, true).Unread())
}

func TestRenderNotifications(t *testing.T) {

	notifications := []models.Notification{
		note(models.NotificationError, "Sync failed", time.Hour, false),
		note(models.NotificationWarning, "Partial sync", 26*time.Hour, true),
	}

	page := renderTemplate(t, "notifications", NotificationsProps{
		Notifications: notifications,
		Unread:        1,
	})

	t.Run("lists what happened", func(t *testing.T) {
		assert.Contains(t, page, "Sync failed")
		assert.Contains(t, page, "Partial sync")
		assert.Contains(t, page, SourceAkahuSync)
	})

	t.Run("colours each entry by its level", func(t *testing.T) {
		assert.Contains(t, page, "b-accent-brick")
		assert.Contains(t, page, "b-accent-clay")
	})

	t.Run("marks only the unread one", func(t *testing.T) {
		assert.Equal(t, 1, strings.Count(page, "b-note-unread"))
	})

	t.Run("marks read from a post, not from rendering", func(t *testing.T) {
		// Opening the list stays a plain GET, so a prefetch cannot clear the
		// badge without the owner having seen anything.
		assert.Contains(t, page, `hx-post="/notifications/read"`)
		assert.Contains(t, page, `hx-trigger="load"`)
	})

	t.Run("offers dismissal and a clear-all", func(t *testing.T) {
		assert.Contains(t, page, `hx-delete="/notifications/Sync failed"`)
		assert.Contains(t, page, `hx-delete="/notifications"`)
	})

	t.Run("tells the badge to recount after any change", func(t *testing.T) {
		assert.Contains(t, page, "htmx.trigger(document.body, 'notifications')")
	})

	t.Run("says so when there is nothing", func(t *testing.T) {
		empty := renderTemplate(t, "notifications", NotificationsProps{})
		assert.Contains(t, empty, "Nothing to report")
		// Nothing to clear, so no control for it.
		assert.NotContains(t, empty, "Clear all")
	})
}

func TestRenderNotificationBadge(t *testing.T) {
	tests := []struct {
		name   string
		unread int
		expect string
	}{
		{"nothing unread shows no badge", 0, ""},
		{"a count is shown", 3, "3"},
		{"large counts are capped", 12, "9+"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			badge := strings.TrimSpace(renderTemplate(t, "notifications.badge", test.unread))
			if test.expect == "" {
				assert.Empty(t, badge)
				return
			}
			assert.Contains(t, badge, test.expect)
			assert.Contains(t, badge, "b-bell-count")
		})
	}
}

func TestLayoutCarriesTheBell(t *testing.T) {
	page := renderTemplate(t, "layout", map[string]interface{}{"content": ""})

	t.Run("the bell is on every page", func(t *testing.T) {
		assert.Contains(t, page, `href="/notifications"`)
		assert.Contains(t, page, "bi-bell")
	})

	t.Run("the count fetches itself rather than the layout carrying data", func(t *testing.T) {
		assert.Contains(t, page, `hx-get="/notifications/badge"`)
		assert.Contains(t, page, `hx-trigger="load, notifications from:body"`)
	})

	t.Run("it opens a page rather than a popover", func(t *testing.T) {
		require.Contains(t, page, `data-nav href="/notifications"`)
	})
}

// TestBadgeDoesNotInheritTheNavTarget guards a bug that blanked every page a
// moment after it loaded. The badge sits inside the bell link, which targets
// #main, and hx-target is inherited: without pinning it to itself the badge
// swapped its own response over the page body.
func TestBadgeDoesNotInheritTheNavTarget(t *testing.T) {
	page := renderTemplate(t, "layout", map[string]interface{}{"content": ""})

	start := strings.Index(page, `id="notification-badge"`)
	require.NotEqual(t, -1, start, "badge not found")
	end := strings.Index(page[start:], ">") + start
	badge := page[start:end]

	assert.Contains(t, badge, `hx-target="this"`,
		"the badge must not inherit the nav's #main target")
	assert.Contains(t, badge, `hx-swap="innerHTML"`)
}

// stored reads every notification back, keyed by title.
func stored(t *testing.T, app *Application) map[string]models.Notification {
	t.Helper()
	notes, err := app.store.ReadNotifications(t.Context())
	require.NoError(t, err)
	byTitle := map[string]models.Notification{}
	for _, n := range notes {
		byTitle[n.Title] = n
	}
	return byTitle
}

// badgeCount renders the bell's count as the layout asks for it.
func badgeCount(t *testing.T, app *Application) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/notifications/badge", nil)
	rec := httptest.NewRecorder()
	require.NoError(t, app.NotificationBadge(app.http.NewContext(req, rec)))
	return strings.TrimSpace(rec.Body.String())
}

func TestAScheduledSyncFailingAgainIsOneNotification(t *testing.T) {
	app := newTestApp(t)
	s := newScheduler(app)

	// Akahu was never set up, so every scheduled run is skipped, the same way.
	for range 3 {
		s.runAkahu(t.Context())
	}

	notes := stored(t, app)
	require.Len(t, notes, 1, "three skipped runs are one problem")
	skipped := notes["Scheduled sync skipped"]
	assert.Equal(t, 3, skipped.Times())
	assert.True(t, skipped.Open())

	t.Run("and counts once on the badge", func(t *testing.T) {
		assert.Contains(t, badgeCount(t, app), ">1<")
	})
}

func TestARunThatSucceedsMarksTheFailureRecovered(t *testing.T) {
	app := newTestApp(t)
	app.NotifyFailure(t.Context(), models.NotificationError, SourceAkahuSync, "Scheduled sync failed", "timed out")
	app.NotifyFailure(t.Context(), models.NotificationError, SourceAkahuSync, "Scheduled sync failed", "timed out")
	app.NotifyFailure(t.Context(), models.NotificationError, SourceAssetEstimates, assetsUnreadable, "Assets could not be read.")
	// A one-off is a report of something that happened, not a state to recover.
	app.Notify(t.Context(), models.NotificationError, SourceAkahuSync, "Something else", "once")

	app.Recovered(t.Context(), SourceAkahuSync)
	notes := stored(t, app)

	t.Run("the failure is recovered rather than removed", func(t *testing.T) {
		failed := notes["Scheduled sync failed"]
		assert.True(t, failed.Resolved())
		assert.Equal(t, 2, failed.Times(), "it still says how often it failed")
		assert.Equal(t, "sage", failed.Accent())
	})

	t.Run("without a second notification to say so", func(t *testing.T) {
		assert.Len(t, notes, 3)
	})

	t.Run("another job's failure is left open", func(t *testing.T) {
		assert.True(t, notes[assetsUnreadable].Open())
	})

	t.Run("and a one-off is left as it was", func(t *testing.T) {
		assert.False(t, notes["Something else"].Resolved())
	})

	t.Run("failing again afterwards is a new problem", func(t *testing.T) {
		app.NotifyFailure(t.Context(), models.NotificationError, SourceAkahuSync, "Scheduled sync failed", "timed out")
		notes, err := app.store.ReadNotifications(t.Context())
		require.NoError(t, err)

		var open, recovered int
		for _, n := range notes {
			if n.Title != "Scheduled sync failed" {
				continue
			}
			if n.Open() {
				open++
				assert.Equal(t, 1, n.Times(), "the new group starts counting afresh")
			} else {
				recovered++
			}
		}
		assert.Equal(t, 1, open)
		assert.Equal(t, 1, recovered, "the recovery stays on record")
	})
}

func TestRecoveringOnePartLeavesTheOthersOpen(t *testing.T) {
	app := newTestApp(t)
	house := models.Asset{Name: "House"}
	bach := models.Asset{Name: "Bach"}
	app.NotifyFailure(t.Context(), models.NotificationWarning, SourceAssetEstimates, noEstimateFor(house), "No source answered.")
	app.NotifyFailure(t.Context(), models.NotificationWarning, SourceAssetEstimates, noEstimateFor(bach), "No source answered.")

	app.Recovered(t.Context(), SourceAssetEstimates, noEstimateFor(house), unrecordedEstimateFor(house))

	notes := stored(t, app)
	assert.True(t, notes["No estimate for House"].Resolved())
	assert.True(t, notes["No estimate for Bach"].Open(), "the bach still has no estimate")
}

func TestAScheduledEstimateRefreshRecovers(t *testing.T) {
	app := newTestApp(t)
	app.NotifyFailure(t.Context(), models.NotificationError, SourceAssetEstimates, assetsUnreadable, "Assets could not be read.")

	// Nothing to value, so nothing goes out to a valuation source, but the
	// assets were read, which is what had failed.
	newScheduler(app).runAssets(t.Context())

	assert.True(t, stored(t, app)[assetsUnreadable].Resolved())
}
