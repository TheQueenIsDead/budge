package application

import (
	"testing"
	"time"

	"github.com/TheQueenIsDead/budge/pkg/database/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var roadmapNow = time.Date(2026, time.June, 15, 0, 0, 0, 0, time.UTC)

func roadmapAccount(id string, balance float64) models.Account {
	a := account(id, id, "Bank", "SAVINGS", balance)
	a.Refreshed.Balance = roadmapNow
	return a
}

func dated(accountId string, amount float64, year int, month time.Month) models.Transaction {
	t := transaction(accountId, amount)
	t.Date = time.Date(year, month, 10, 0, 0, 0, 0, time.UTC)
	return t
}

func TestRoadmapHistoryAddsAccountsUpAndCountsEachFromWhatItOpenedWith(t *testing.T) {
	accounts := []models.Account{
		roadmapAccount("main", 1500),
		// Opened in May with a 1000 deposit, so it held nothing before.
		roadmapAccount("new", 1000),
		// No transactions at all: it held its balance throughout.
		roadmapAccount("quiet", 5000),
	}
	transactions := []models.Transaction{
		dated("main", 500, 2026, time.March),
		dated("main", 500, 2026, time.April),
		dated("main", 500, 2026, time.June),
		dated("new", 1000, 2026, time.May),
	}

	roadmap := BuildRoadmap(accounts, transactions, RoadmapPlan{}, 0, 0, roadmapNow)

	assert.Equal(t, []MonthBalance{
		{Month: month(2026, time.March), Balance: 500 + 0 + 5000},
		{Month: month(2026, time.April), Balance: 1000 + 0 + 5000},
		{Month: month(2026, time.May), Balance: 1000 + 1000 + 5000},
		{Month: month(2026, time.June), Balance: 1500 + 1000 + 5000},
	}, roadmap.History)
	assert.Equal(t, 7500.0, roadmap.Now)
}

func TestRoadmapWithNoTransactionsIsTodaysBalanceAlone(t *testing.T) {
	roadmap := BuildRoadmap([]models.Account{roadmapAccount("quiet", 5000)}, nil, RoadmapPlan{}, 0, 12, roadmapNow)

	assert.Equal(t, []MonthBalance{{Month: month(2026, time.June), Balance: 5000}}, roadmap.History)
	assert.False(t, roadmap.HasTrend())
	assert.NotEmpty(t, roadmap.Note)
}

func TestRoadmapTrendAveragesWholeMonthsAndLeavesTheMonthInProgressOut(t *testing.T) {
	transactions := []models.Transaction{
		dated("main", 1000, 2026, time.January),
		dated("main", 200, 2026, time.February),
		dated("main", 400, 2026, time.March),
		dated("main", 300, 2026, time.April),
		dated("main", 500, 2026, time.May),
		// Pay landed early this month; it is not yet a month's saving.
		dated("main", 5000, 2026, time.June),
	}

	roadmap := BuildRoadmap([]models.Account{roadmapAccount("main", 7400)}, transactions, RoadmapPlan{}, 0, 3, roadmapNow)

	require.True(t, roadmap.HasTrend())
	assert.Equal(t, 4, roadmap.TrendMonths, "January to May is four whole months of change")
	assert.Equal(t, 350.0, roadmap.TrendMonthly)
	assert.Equal(t, []MonthBalance{
		{Month: month(2026, time.July), Balance: 7750},
		{Month: month(2026, time.August), Balance: 8100},
		{Month: month(2026, time.September), Balance: 8450},
	}, roadmap.Trend)
}

func TestRoadmapTrendNeedsAFewWholeMonths(t *testing.T) {
	transactions := []models.Transaction{
		dated("main", 100, 2026, time.April),
		dated("main", 100, 2026, time.May),
		dated("main", 100, 2026, time.June),
	}

	roadmap := BuildRoadmap([]models.Account{roadmapAccount("main", 300)}, transactions, RoadmapPlan{}, 0, 12, roadmapNow)

	assert.False(t, roadmap.HasTrend())
	assert.Empty(t, roadmap.Trend)
	assert.NotEmpty(t, roadmap.Note)
}

func TestRoadmapPlanSavesTheBudgetsWeeklyAmountAndCompoundsIt(t *testing.T) {
	accounts := []models.Account{roadmapAccount("main", 12000)}
	plan := RoadmapPlan{Weekly: 120, Source: RoadmapPlanGoal}

	flat := BuildRoadmap(accounts, nil, plan, 0, 12, roadmapNow)
	assert.Equal(t, 520.0, flat.PlanMonthly, "120 a week is 520 a month")
	require.Len(t, flat.Projected, 12)
	assert.Equal(t, MonthBalance{Month: month(2026, time.July), Balance: 12520}, flat.Projected[0])
	assert.Equal(t, 12000+520*12.0, flat.PlanEnd())

	grown := BuildRoadmap(accounts, nil, plan, 12, 2, roadmapNow)
	// 1% a month: 12000 grows 120 and takes 520, then 12640 grows 126.40.
	assert.Equal(t, []MonthBalance{
		{Month: month(2026, time.July), Balance: 12640},
		{Month: month(2026, time.August), Balance: 13286.4},
	}, grown.Projected)
}

func TestRoadmapWithoutABudgetHasNoPlan(t *testing.T) {
	roadmap := BuildRoadmap([]models.Account{roadmapAccount("main", 12000)}, nil, RoadmapPlan{}, 3, 12, roadmapNow)

	assert.False(t, roadmap.HasPlan())
	assert.Empty(t, roadmap.Projected)
}

func TestRoadmapGapIsHowFarTheTrendRunsAheadOfThePlan(t *testing.T) {
	assert.Equal(t, -90.0, Roadmap{TrendMonthly: 430, PlanMonthly: 520}.Gap())
}
