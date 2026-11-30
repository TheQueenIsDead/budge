package application

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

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
	ahead := clock.Now().AddDate(10, 0, 0).Format("Jan 2006")

	assert.Contains(t, getRoadmap(t, app, "?years=10"), "on to "+ahead)
	assert.NotContains(t, getRoadmap(t, app, "?years=7"), "on to "+ahead, "an unoffered span falls back to the default")
}

func TestRoadmapSavingOneOffsLeavesThemOutOfThePace(t *testing.T) {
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

	c, rec := postForm(t, app, url.Values{"accounts": {"main"}, "one_offs": {"repairs"}})
	require.NoError(t, app.RoadmapSaveSettings(c))

	settings, err := app.store.GetRoadmapSettings(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"repairs"}, settings.OneOffs)

	page := rec.Body.String()
	assert.Contains(t, page, "Roof repairs")
	assert.Contains(t, page, "leaving out $2,000.00 of one-offs")
	assert.Contains(t, page, "Pace without one-offs")
}
