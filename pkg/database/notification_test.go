package database

import (
	"fmt"
	"testing"
	"time"

	"github.com/TheQueenIsDead/budge/pkg/database/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tempStore opens a store against a throwaway database, so these exercise real
// bolt behaviour without going near anybody's actual data.
func tempStore(t *testing.T) *Store {
	t.Helper()
	t.Setenv("BUDGE_BOLT_PATH", t.TempDir())

	store, err := NewStore()
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func notification(id string, age time.Duration) models.Notification {
	return models.Notification{
		Id:        id,
		Level:     models.NotificationError,
		Title:     "Sync failed",
		Source:    "Akahu sync",
		CreatedAt: time.Now().Add(-age),
	}
}

func TestNotificationRoundTrip(t *testing.T) {
	store := tempStore(t)

	require.NoError(t, store.CreateNotification(t.Context(), notification("a", time.Hour)))
	require.NoError(t, store.CreateNotification(t.Context(), notification("b", time.Minute)))

	got, err := store.ReadNotifications(t.Context())
	require.NoError(t, err)
	require.Len(t, got, 2)
	for _, n := range got {
		assert.True(t, n.Unread(), "a new notification has not been read")
	}
}

func TestMarkNotificationsRead(t *testing.T) {
	store := tempStore(t)
	require.NoError(t, store.CreateNotification(t.Context(), notification("a", time.Hour)))
	require.NoError(t, store.CreateNotification(t.Context(), notification("b", time.Minute)))

	at := time.Now()
	require.NoError(t, store.MarkNotificationsRead(t.Context(), at))

	got, err := store.ReadNotifications(t.Context())
	require.NoError(t, err)
	for _, n := range got {
		assert.False(t, n.Unread())
	}

	t.Run("a later read does not disturb the first", func(t *testing.T) {
		before, err := store.ReadNotifications(t.Context())
		require.NoError(t, err)
		require.NoError(t, store.MarkNotificationsRead(t.Context(), time.Now().Add(time.Hour)))

		after, err := store.ReadNotifications(t.Context())
		require.NoError(t, err)
		assert.Equal(t, before[0].ReadAt, after[0].ReadAt,
			"already-read entries keep the time they were first read")
	})
}

func TestNotificationRetention(t *testing.T) {
	store := tempStore(t)

	// Oldest first, so the ones dropped are the ones at the far end.
	total := notificationRetention + 25
	for i := 0; i < total; i++ {
		age := time.Duration(total-i) * time.Minute
		require.NoError(t, store.CreateNotification(t.Context(), notification(fmt.Sprintf("n%03d", i), age)))
	}

	got, err := store.ReadNotifications(t.Context())
	require.NoError(t, err)
	assert.Len(t, got, notificationRetention, "the log is capped, not an archive")

	kept := make(map[string]bool, len(got))
	for _, n := range got {
		kept[n.Id] = true
	}
	assert.False(t, kept["n000"], "the oldest is dropped first")
	assert.True(t, kept[fmt.Sprintf("n%03d", total-1)], "the newest is always kept")
}

func TestDeleteNotifications(t *testing.T) {
	store := tempStore(t)
	require.NoError(t, store.CreateNotification(t.Context(), notification("a", time.Hour)))
	require.NoError(t, store.CreateNotification(t.Context(), notification("b", time.Minute)))

	t.Run("one at a time", func(t *testing.T) {
		require.NoError(t, store.DeleteNotification(t.Context(), "a"))
		got, err := store.ReadNotifications(t.Context())
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "b", got[0].Id)
	})

	t.Run("all at once", func(t *testing.T) {
		require.NoError(t, store.DeleteNotifications(t.Context()))
		got, err := store.ReadNotifications(t.Context())
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}

// failure is a scheduled sync failing at a given time, as the scheduler raises
// it.
func failure(id string, at time.Time, message string) models.Notification {
	return models.Notification{
		Id:        id,
		Level:     models.NotificationError,
		Title:     "Scheduled sync failed",
		Message:   message,
		Source:    "Akahu sync",
		Group:     models.NotificationGroup("Akahu sync", "Scheduled sync failed"),
		CreatedAt: at,
	}
}

// notificationsByID reads every notification back, keyed by id.
func notificationsByID(t *testing.T, store *Store) map[string]models.Notification {
	t.Helper()
	got, err := store.ReadNotifications(t.Context())
	require.NoError(t, err)
	byID := map[string]models.Notification{}
	for _, n := range got {
		byID[n.Id] = n
	}
	return byID
}

func TestRaiseNotification(t *testing.T) {
	store := tempStore(t)
	start := time.Now().Add(-3 * time.Hour)

	require.NoError(t, store.RaiseNotification(t.Context(), failure("a", start, "timed out")))
	require.NoError(t, store.MarkNotificationsRead(t.Context(), start.Add(time.Minute)))
	require.NoError(t, store.RaiseNotification(t.Context(), failure("b", start.Add(time.Hour), "timed out")))
	require.NoError(t, store.RaiseNotification(t.Context(), failure("c", start.Add(2*time.Hour), "401 unauthorised")))

	got := notificationsByID(t, store)
	group := got["a"]

	t.Run("the same failure again is one entry", func(t *testing.T) {
		assert.Len(t, got, 1)
		assert.Contains(t, got, "a", "the first failure is the one kept")
	})

	t.Run("which counts every time it failed", func(t *testing.T) {
		assert.Equal(t, 3, group.Times())
		assert.WithinDuration(t, start, group.CreatedAt, time.Second, "it began with the first")
		assert.WithinDuration(t, start.Add(2*time.Hour), group.LastSeen(), time.Second)
	})

	t.Run("and says what the latest one said", func(t *testing.T) {
		assert.Equal(t, "401 unauthorised", group.Message)
		require.Len(t, group.Occurrences, 3)
		assert.Equal(t, "timed out", group.Occurrences[0].Message)
	})

	t.Run("failing again is unread again", func(t *testing.T) {
		assert.True(t, group.Unread(), "the owner had read the first, but not that it is still failing")
	})

	t.Run("a different failure is a different entry", func(t *testing.T) {
		other := failure("d", start.Add(3*time.Hour), "Akahu is not configured")
		other.Title = "Scheduled sync skipped"
		other.Group = models.NotificationGroup("Akahu sync", other.Title)
		require.NoError(t, store.RaiseNotification(t.Context(), other))
		assert.Len(t, notificationsByID(t, store), 2)
	})
}

func TestRaiseNotificationRemembersOnlyTheRecent(t *testing.T) {
	store := tempStore(t)
	start := time.Now().Add(-100 * time.Hour)
	for i := 0; i < 30; i++ {
		require.NoError(t, store.RaiseNotification(t.Context(),
			failure(fmt.Sprintf("n%02d", i), start.Add(time.Duration(i)*time.Hour), fmt.Sprintf("failure %d", i))))
	}

	got := notificationsByID(t, store)
	require.Len(t, got, 1)
	group := got["n00"]
	assert.Equal(t, 30, group.Times(), "the count carries on past what is remembered")
	require.Len(t, group.Occurrences, 20)
	assert.Equal(t, "failure 29", group.Occurrences[19].Message, "the newest is always remembered")
	assert.Equal(t, "failure 29", group.Recent()[0].Message, "and read first")
}

func TestResolveNotifications(t *testing.T) {
	store := tempStore(t)
	start := time.Now().Add(-3 * time.Hour)
	require.NoError(t, store.RaiseNotification(t.Context(), failure("a", start, "timed out")))
	require.NoError(t, store.RaiseNotification(t.Context(), failure("b", start.Add(time.Hour), "timed out")))

	// A one-off from the same source is not something a later success fixes.
	require.NoError(t, store.CreateNotification(t.Context(), notification("once", 2*time.Hour)))

	recovered := start.Add(2 * time.Hour)
	everything := func(models.Notification) bool { return true }
	require.NoError(t, store.ResolveNotifications(t.Context(), recovered, everything))

	t.Run("a success resolves the open group", func(t *testing.T) {
		group := notificationsByID(t, store)["a"]
		assert.True(t, group.Resolved())
		assert.WithinDuration(t, recovered, group.ResolvedAt, time.Second)
		assert.Equal(t, 2, group.Times(), "what it went through is kept")
	})

	t.Run("but leaves a one-off alone", func(t *testing.T) {
		assert.False(t, notificationsByID(t, store)["once"].Resolved())
	})

	t.Run("a later success does not move when it recovered", func(t *testing.T) {
		require.NoError(t, store.ResolveNotifications(t.Context(), recovered.Add(time.Hour), everything))
		assert.WithinDuration(t, recovered, notificationsByID(t, store)["a"].ResolvedAt, time.Second)
	})

	t.Run("failing after recovering starts a new group", func(t *testing.T) {
		require.NoError(t, store.RaiseNotification(t.Context(), failure("c", recovered.Add(2*time.Hour), "timed out")))
		got := notificationsByID(t, store)
		require.Len(t, got, 3)
		assert.Equal(t, 2, got["a"].Times(), "the recovered group is closed")
		assert.Equal(t, 1, got["c"].Times())
		assert.True(t, got["c"].Open())
	})

	t.Run("only what it picks out", func(t *testing.T) {
		none := func(models.Notification) bool { return false }
		require.NoError(t, store.ResolveNotifications(t.Context(), time.Now(), none))
		assert.True(t, notificationsByID(t, store)["c"].Open())
	})
}

func TestRetentionKeepsAGroupStillFailing(t *testing.T) {
	store := tempStore(t)

	// The group began before everything else, but failed again after it, and
	// the log is full by the time one more arrives.
	require.NoError(t, store.RaiseNotification(t.Context(), failure("group", time.Now().Add(-1000*time.Hour), "timed out")))
	for i := 0; i < notificationRetention-1; i++ {
		require.NoError(t, store.CreateNotification(t.Context(), notification(fmt.Sprintf("n%03d", i), time.Duration(500-i)*time.Hour)))
	}
	require.NoError(t, store.RaiseNotification(t.Context(), failure("again", time.Now().Add(-time.Minute), "timed out")))
	require.NoError(t, store.CreateNotification(t.Context(), notification("newest", 0)))

	kept := notificationsByID(t, store)
	assert.Contains(t, kept, "group", "a group is as recent as its last failure")
	assert.NotContains(t, kept, "n000", "the oldest one-off goes instead")
}

func TestNotificationsStoredBeforeGroupingStillRead(t *testing.T) {
	// No group, count or occurrences, as everything stored before had.
	old := notification("old", time.Hour)

	assert.Equal(t, 1, old.Times())
	assert.Equal(t, old.CreatedAt, old.LastSeen())
	assert.False(t, old.Open(), "a one-off is never folded into")
	assert.False(t, old.Resolved())
	assert.Empty(t, old.Recent())
	assert.Equal(t, "brick", old.Accent())
}
