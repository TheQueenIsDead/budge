//go:build e2e

package e2e

import (
	"fmt"
	"testing"

	"github.com/chromedp/chromedp"
)

// TestInsightsCadenceRedrawsTheChart switches the dashboard's category panel
// between weekly and monthly. Only the panel is swapped, and the chart's canvas is kept across
// it, so the chart must be redrawn with the new cadence's bars rather than
// left showing the old ones until a reload.
func TestInsightsCadenceRedrawsTheChart(t *testing.T) {
	p := open(t)
	p.visit("/?cadence=weekly")
	bars := func() string {
		return eval[string](p, `JSON.stringify(Chart.getChart(document.getElementById('insightsChart'))?.data.labels ?? null)`)
	}
	weekly := bars()

	p.clickText("#insights-panel .b-segment a", "Monthly")
	p.settle()
	p.eventually(p.contains("#insights-panel .b-segment a.active", "Monthly"))
	p.eventually(func() error {
		if got := bars(); got == weekly {
			return fmt.Errorf("the chart still has the weekly bars, %s", got)
		}
		return nil
	})

	p.clickText("#insights-panel .b-segment a", "Weekly")
	p.settle()
	p.eventually(func() error {
		if got := bars(); got != weekly {
			return fmt.Errorf("the chart has %s, not the weekly bars %s", got, weekly)
		}
		return nil
	})
}

// TestOldInsightsLinksLandWhereTheyMoved follows a bookmark to the Insights
// page as it was. A category lands on the dashboard with it open in the
// panel, and the recurring payments on the transactions page.
func TestOldInsightsLinksLandWhereTheyMoved(t *testing.T) {
	p := open(t)

	p.do(chromedp.Navigate(p.base + "/insights?group=fuel"))
	p.settle()
	p.eventually(p.at("/?group=fuel"))
	p.eventually(p.contains("#insights-panel .b-pill-active", "Fuel"))

	p.do(chromedp.Navigate(p.base + "/insights?view=recurring"))
	p.settle()
	p.eventually(p.at("/transactions?view=recurring"))
	p.eventually(p.contains("#main .b-segment a.active", "Recurring"))
}
