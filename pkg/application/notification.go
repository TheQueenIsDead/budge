package application

import (
	"context"
	"log/slog"
	"net/http"
	"sort"
	"time"

	"github.com/TheQueenIsDead/budge/pkg/database/models"
	"github.com/labstack/echo/v5"
)

// Sources a notification can come from. Naming them here rather than passing
// strings at each call site keeps a run of failures from one place grouped
// under one name.
const (
	SourceAkahuSync      = "Akahu sync"
	SourceAssetEstimates = "Asset estimates"
)

// NotificationsProps drives the list.
type NotificationsProps struct {
	Notifications []models.Notification
	Unread        int
}

// Notify records something worth telling the owner about later.
//
// It deliberately takes no *echo.Context. The callers that matter most are
// background jobs with nobody watching - a scheduled sync failing overnight -
// and a toast needs somebody looking at a page when it fires. A failure to
// record is logged rather than returned: losing the note about a problem should
// not become a second problem for the caller to handle.
func (app *Application) Notify(ctx context.Context, level models.NotificationLevel, source, title, message string) {
	notification := models.Notification{
		Id:        newID(),
		Level:     level,
		Title:     title,
		Message:   message,
		Source:    source,
		CreatedAt: time.Now(),
	}

	if err := app.store.CreateNotification(ctx, notification); err != nil {
		slog.Error("could not record notification", "title", title, "error", err)
	}
}

// NotifyFailure records a failure from a job that runs again, such as a
// scheduled sync. Unlike Notify, the same failure again is folded into the one
// already reported, so a sync failing every hour is one entry counting up
// rather than a page of copies. Like Notify, a failure to record is only
// logged.
func (app *Application) NotifyFailure(ctx context.Context, level models.NotificationLevel, source, title, message string) {
	notification := models.Notification{
		Id:        newID(),
		Level:     level,
		Title:     title,
		Message:   message,
		Source:    source,
		Group:     models.NotificationGroup(source, title),
		CreatedAt: time.Now(),
	}

	if err := app.store.RaiseNotification(ctx, notification); err != nil {
		slog.Error("could not record notification", "title", title, "error", err)
	}
}

// Recovered marks what a job had reported failing as fixed, now that it has
// run cleanly. With titles, only those failures are, for a job whose parts fail
// on their own, such as one asset's estimate; without, everything the source
// still has open is.
//
// The failure is marked rather than a second "recovered" notification raised
// beside it: the owner reads one entry that says what went wrong and that it
// came right, and a sync that wobbles does not double the noise it makes.
func (app *Application) Recovered(ctx context.Context, source string, titles ...string) {
	groups := make(map[string]bool, len(titles))
	for _, title := range titles {
		groups[models.NotificationGroup(source, title)] = true
	}
	fixed := func(n models.Notification) bool {
		if len(groups) > 0 {
			return groups[n.Group]
		}
		return n.Source == source
	}

	if err := app.store.ResolveNotifications(ctx, time.Now(), fixed); err != nil {
		slog.Error("could not resolve notifications", "source", source, "error", err)
	}
}

// sortedNotifications returns the log newest first, with the count still unread.
func (app *Application) sortedNotifications(ctx context.Context) ([]models.Notification, int, error) {
	notifications, err := app.store.ReadNotifications(ctx)
	if err != nil {
		return nil, 0, err
	}

	// By when each last happened, so a failure that is still going, or has
	// just come right, sits at the top however long ago it began.
	sort.Slice(notifications, func(i, j int) bool {
		return notifications[i].Latest().After(notifications[j].Latest())
	})

	unread := 0
	for _, notification := range notifications {
		if notification.Unread() {
			unread++
		}
	}
	return notifications, unread, nil
}

func (app *Application) Notifications(c *echo.Context) error {
	ctx := c.Request().Context()
	notifications, unread, err := app.sortedNotifications(ctx)
	if err != nil {
		app.Toast(c, "Error", "Could not load notifications.")
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
	}

	return c.Render(http.StatusOK, "notifications", NotificationsProps{
		Notifications: notifications,
		Unread:        unread,
	})
}

// NotificationBadge renders just the count on the bell. It is its own endpoint
// so the layout can stay a dumb shell: the badge asks for itself on load and
// again whenever something says the log changed.
func (app *Application) NotificationBadge(c *echo.Context) error {
	ctx := c.Request().Context()
	_, unread, err := app.sortedNotifications(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "request failed", "error", err)
		// A badge that cannot be counted is not worth an error page.
		return c.Render(http.StatusOK, "notifications.badge", 0)
	}
	return c.Render(http.StatusOK, "notifications.badge", unread)
}

// NotificationsRead marks everything read. The list fires this on load rather
// than the page doing it while rendering, so opening the list stays a plain GET
// with no side effect of its own.
func (app *Application) NotificationsRead(c *echo.Context) error {
	ctx := c.Request().Context()
	if err := app.store.MarkNotificationsRead(ctx, time.Now()); err != nil {
		slog.ErrorContext(ctx, "request failed", "error", err)
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
	}
	return c.NoContent(http.StatusNoContent)
}

func (app *Application) NotificationDelete(c *echo.Context) error {
	ctx := c.Request().Context()
	if err := app.store.DeleteNotification(ctx, c.Param("id")); err != nil {
		app.Toast(c, "Error", "Could not remove the notification.")
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
	}
	return app.Notifications(c)
}

func (app *Application) NotificationsClear(c *echo.Context) error {
	ctx := c.Request().Context()
	if err := app.store.DeleteNotifications(ctx); err != nil {
		app.Toast(c, "Error", "Could not clear notifications.")
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
	}
	return app.Notifications(c)
}
