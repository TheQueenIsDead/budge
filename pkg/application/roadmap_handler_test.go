package application

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/TheQueenIsDead/budge/pkg/clock"
	"github.com/TheQueenIsDead/budge/pkg/database/models"
	"github.com/TheQueenIsDead/budge/pkg/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// getRoadmap renders the roadmap with query as its query string.
func getRoadmap(t *testing.T, app *Application, query string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	require.NoError(t, app.Roadmap(app.http.NewContext(httptest.NewRequest(http.MethodGet, "/roadmap"+query, nil), rec)))
	require.Equal(t, http.StatusOK, rec.Code)
	return rec.Body.String()
}

func seededApp(t *testing.T) *Application {
	t.Helper()
	app := newTestApp(t)
	require.NoError(t, test.Seed(t.Context(), app.store, clock.Now()))
	return app
}

func TestRoadmapWithNothingChosenAsksWhatCounts(t *testing.T) {
	app := newTestApp(t)
	require.NoError(t, app.store.CreateAccount(t.Context(), account(test.SavingsAccount, "Rainy Day", "Bank", "SAVINGS", 100)))
	page := getRoadmap(t, app, "")

	assert.Contains(t, page, "Choose what counts")
	assert.Contains(t, page, `value="`+test.SavingsAccount+`"`, "every account is on offer")
	assert.NotContains(t, page, "roadmap-chart", "there is nothing to chart")
}

func TestRoadmapSavingTheChoiceChartsTheChosenAccounts(t *testing.T) {
	app := seededApp(t)
	require.NoError(t, app.store.SaveBudgetSalary(t.Context(), models.BudgetSalary{SavingsGoal: 200, SavingsGoalFrequency: "weekly"}))

	c, rec := postForm(t, app, url.Values{
		"accounts": {test.EverydayAccount, test.SavingsAccount},
		"years":    {"3"},
	})
	require.NoError(t, app.RoadmapSaveSettings(c))
	page := rec.Body.String()

	settings, err := app.store.GetRoadmapSettings(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{test.EverydayAccount, test.SavingsAccount}, settings.Accounts)

	assert.Contains(t, page, "roadmap-chart")
	assert.Contains(t, page, "across 2 accounts")
	assert.Contains(t, page, "your savings goal")
	assert.Contains(t, page, `value="3"`, "the span looked ahead is kept across the save")
}

func TestRoadmapLooksAheadOnlyAsFarAsOffered(t *testing.T) {
	app := seededApp(t)
	// Months are counted in UTC, as the balance history counts them.
	ahead := clock.Now().UTC().AddDate(10, 0, 0).Format("Jan 2006")

	assert.Contains(t, getRoadmap(t, app, "?years=10"), "on to "+ahead)
	assert.NotContains(t, getRoadmap(t, app, "?years=7"), "on to "+ahead, "an unoffered span falls back to the default")
}

// roadmapWithRepairs is an instance with five months of pay into one
// account, a roof repair grouped into a Home memory in among them, and that
// account counted.
func roadmapWithRepairs(t *testing.T) *Application {
	t.Helper()
	app := newTestApp(t)
	now := clock.Now()
	main := account("main", "Main", "Bank", "CHECKING", 1000)
	main.Refreshed.Balance = now
	require.NoError(t, app.store.CreateAccount(t.Context(), main))
	for i := 1; i <= 5; i++ {
		tx := transaction("main", 100)
		tx.Id = fmt.Sprintf("pay_%d", i)
		tx.Date = now.AddDate(0, -i, 0)
		require.NoError(t, app.store.CreateTransaction(t.Context(), tx))
	}
	roof := transaction("main", -2000)
	roof.Id = "roof"
	roof.Date = now.AddDate(0, -2, 0)
	require.NoError(t, app.store.CreateTransaction(t.Context(), roof))
	require.NoError(t, app.store.SaveMemory(t.Context(), models.Memory{Id: "repairs", Title: "Roof repairs", Kind: "home", TransactionIDs: []string{"roof"}}))
	require.NoError(t, app.store.SaveRoadmapSettings(t.Context(), models.RoadmapSettings{Accounts: []string{"main"}}))
	return app
}

func TestRoadmapLeavesEveryMemoryOutOfThePaceUnasked(t *testing.T) {
	page := getRoadmap(t, roadmapWithRepairs(t), "")

	assert.Contains(t, page, "leaving out $2,000.00 of memories")
	assert.Contains(t, page, "Pace without memories")
	assert.Regexp(t, `value="home" id="roadmap-kind-home"\s+checked`, page, "Home is switched on, as left out")
	assert.Contains(t, page, "Roof repairs (Home) -$2,000.00, left out of pace", "and it is marked on the chart")
}

func TestRoadmapSwitchingAKindOffKeepsItsMemoriesInThePace(t *testing.T) {
	app := roadmapWithRepairs(t)

	c, rec := postForm(t, app, url.Values{"accounts": {"main"}, "offered_kinds": {"home"}})
	require.NoError(t, app.RoadmapSaveSettings(c))

	settings, err := app.store.GetRoadmapSettings(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"home"}, settings.KeptKinds)

	page := rec.Body.String()
	assert.NotContains(t, page, "of memories")
	assert.Contains(t, page, "Roof repairs (Home) -$2,000.00\"", "still marked on the chart, but counted")
}

func TestBudgetOutlookBarsShareOneScale(t *testing.T) {
	behind := BudgetOutlook{PlanWeekly: 400, PaceWeekly: 300}
	assert.Equal(t, 100.0, behind.PlanWidth())
	assert.Equal(t, 75.0, behind.PaceWidth())
	assert.Equal(t, -100.0, behind.Gap())

	losing := BudgetOutlook{PlanWeekly: 400, PaceWeekly: -50}
	assert.Equal(t, 0.0, losing.PaceWidth(), "losing ground is an empty bar, not a negative one")
}

func TestBudgetOutlookWithNothingChosenPointsToTheRoadmap(t *testing.T) {
	app := newTestApp(t)
	rec := httptest.NewRecorder()
	require.NoError(t, app.BudgetOutlook(app.http.NewContext(httptest.NewRequest(http.MethodGet, "/budget/outlook", nil), rec)))

	assert.Contains(t, rec.Body.String(), "Choose the accounts that count as your money")
}

func TestBudgetOutlookSetsThePlanAgainstThePaceWithoutMemories(t *testing.T) {
	app := roadmapWithRepairs(t)
	require.NoError(t, app.store.SaveBudgetSalary(t.Context(), models.BudgetSalary{SavingsGoal: 50, SavingsGoalFrequency: "weekly"}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/budget/outlook", nil)
	req.Header.Set("HX-Request", "true")
	require.NoError(t, app.BudgetOutlook(app.http.NewContext(req, rec)))
	page := rec.Body.String()

	assert.Contains(t, page, "$50.00/wk", "the savings goal is the plan")
	assert.Contains(t, page, "leaving out $2,000.00 of memories")
	assert.Contains(t, page, `href="/roadmap"`)
}

// planMonth is the month n months from the one in progress, as a plan's
// month field gives it.
func planMonth(n int) string {
	now := clock.Now().UTC()
	return time.Date(now.Year(), now.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC).Format("2006-01")
}

func TestRoadmapListsPlansAndTakesThemOffTheProjections(t *testing.T) {
	app := roadmapWithRepairs(t)
	require.NoError(t, app.store.SaveBudgetSalary(t.Context(), models.BudgetSalary{SavingsGoal: 50, SavingsGoalFrequency: "weekly"}))
	month, err := time.Parse("2006-01", planMonth(3))
	require.NoError(t, err)
	require.NoError(t, app.store.SaveMemory(t.Context(), models.Memory{Id: "japan", Title: "Japan", Kind: "trip", PlannedFor: month, PlannedAmount: 8000}))

	page := getRoadmap(t, app, "")

	assert.Contains(t, page, `href="/memories/japan/edit?return=/roadmap"`, "a plan opens on the memory's page")
	assert.Contains(t, page, `href="/memories/plan?return=/roadmap"`)
	assert.Contains(t, page, "Japan (Trip) planned, -$8,000.00", "marked ahead on the chart")
	assert.NotContains(t, page, `id="roadmap-kind-trip"`, "a plan with nothing linked is no memory to leave out yet")
}

func TestRoadmapIsTheBudgetsSecondView(t *testing.T) {
	page := getRoadmap(t, newTestApp(t), "")

	assert.Contains(t, page, `href="/budget"`)
	assert.Regexp(t, `href="/roadmap" class="active" aria-current="page">Roadmap`, page)
}
