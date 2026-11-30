package application

import (
	"net/http"
	"net/url"
	"time"

	"github.com/TheQueenIsDead/budge/pkg/clock"
	"github.com/TheQueenIsDead/budge/pkg/database/models"
	"github.com/labstack/echo/v5"
)

// InsightsData drives the per-category deep dive in the home page's panel. It
// shows one group at a time so a phone screen carries a full chart rather
// than five cramped ones.
type InsightsData struct {
	Groups   []SpendGroup
	Selected SpendGroup
	Cadence  Cadence

	Summary   SpendSummary
	Merchants []models.MerchantTotal

	WindowStart time.Time
	WindowEnd   time.Time

	// Links open the transactions behind each bar of the chart, oldest first,
	// so the last two are this period and the one before.
	Links []string
}

// insightsPanel is the id of the home page's panel, which htmx names as the
// target of anything that changes it alone.
const insightsPanel = "insights-panel"

// CurrentLink opens the transactions behind the period in progress.
func (d InsightsData) CurrentLink() string { return d.link(1) }

// PreviousLink opens the transactions behind the last completed period.
func (d InsightsData) PreviousLink() string { return d.link(2) }

// MerchantLink opens a merchant's transactions behind its total: in the
// selected category, over the window the chart covers.
func (d InsightsData) MerchantLink(merchant string) string {
	return transactionsLink([]string{d.Selected.Key}, d.WindowStart, d.WindowEnd) + "&search=" + url.QueryEscape(merchant)
}

// link is the nth bar's link counting back from the last, or none.
func (d InsightsData) link(n int) string {
	if len(d.Links) < n {
		return ""
	}
	return d.Links[len(d.Links)-n]
}

// insightsHistory is how far back the page reads. Twelve monthly buckets need
// a year, plus a month of slack so the oldest bucket is not clipped.
const insightsHistory = 14

// Insights was a page of its own before it joined the home page. Its
// categories land on the same view there, and its recurring payments on the
// transactions page, where they went after.
func (app *Application) Insights(c *echo.Context) error {
	if c.QueryParam("view") == transactionsRecurring {
		return c.Redirect(http.StatusMovedPermanently, recurringPath)
	}
	target := "/"
	if query := c.Request().URL.RawQuery; query != "" {
		target += "?" + query
	}
	return c.Redirect(http.StatusMovedPermanently, target)
}

// insightsData reads the category asked for.
func (app *Application) insightsData(c *echo.Context) (InsightsData, error) {
	ctx := c.Request().Context()

	now := clock.Now()

	transactions, err := app.store.ReadTransactionsByDate(ctx, now.AddDate(0, -insightsHistory, 0), now)
	transactions = spendingOnly(transactions)
	if err != nil {
		app.Toast(c, "Error", "Could not load spending insights.")
		return InsightsData{}, echo.NewHTTPError(http.StatusInternalServerError, err.Error())
	}

	groups := SpendGroups()
	if len(groups) == 0 {
		return InsightsData{}, echo.NewHTTPError(http.StatusNotFound, "Every tracked category has been deleted.")
	}

	// An unknown or missing group falls back to the first tracked one rather
	// than erroring, so a stale bookmark still lands somewhere useful.
	selected := groups[0]
	if group, ok := SpendGroupFor(c.QueryParam("group")); ok {
		selected = group
		// A category opened from the budget joins the tracked ones while it
		// is looked at, so the pills say what is shown.
		if _, tracked := SpendGroupByKey(group.Key); !tracked {
			groups = append(groups, group)
		}
	}

	cadence := Cadence(c.QueryParam("cadence"))
	if !cadence.Valid() {
		cadence = selected.Cadence
	}

	summary := BuildSpendSummary(transactions, selected, cadence, now)
	start, end := summary.Window()

	return InsightsData{
		Groups:      groups,
		Selected:    selected,
		Cadence:     cadence,
		Summary:     summary,
		Merchants:   BuildSpendMerchants(transactions, selected, start, end, 12),
		WindowStart: start,
		WindowEnd:   end,
		Links:       summary.Links(),
	}, nil
}
