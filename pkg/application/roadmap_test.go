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

	roadmap := BuildRoadmap(accounts, transactions, nil, nil, RoadmapPlan{}, 0, roadmapNow)

	assert.Equal(t, []MonthBalance{
		{Month: month(2026, time.March), Balance: 500 + 0 + 5000},
		{Month: month(2026, time.April), Balance: 1000 + 0 + 5000},
		{Month: month(2026, time.May), Balance: 1000 + 1000 + 5000},
		{Month: month(2026, time.June), Balance: 1500 + 1000 + 5000},
	}, roadmap.History)
	assert.Equal(t, 7500.0, roadmap.Now)
}

func TestRoadmapWithNoTransactionsIsTodaysBalanceAlone(t *testing.T) {
	roadmap := BuildRoadmap([]models.Account{roadmapAccount("quiet", 5000)}, nil, nil, nil, RoadmapPlan{}, 12, roadmapNow)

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

	roadmap := BuildRoadmap([]models.Account{roadmapAccount("main", 7400)}, transactions, nil, nil, RoadmapPlan{}, 3, roadmapNow)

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

	roadmap := BuildRoadmap([]models.Account{roadmapAccount("main", 300)}, transactions, nil, nil, RoadmapPlan{}, 12, roadmapNow)

	assert.False(t, roadmap.HasTrend())
	assert.Empty(t, roadmap.Trend)
	assert.NotEmpty(t, roadmap.Note)
}

func TestRoadmapPlanAddsUpTheBudgetsWeeklySaving(t *testing.T) {
	plan := RoadmapPlan{Weekly: 120, Source: RoadmapPlanGoal}

	roadmap := BuildRoadmap([]models.Account{roadmapAccount("main", 12000)}, nil, nil, nil, plan, 12, roadmapNow)

	assert.Equal(t, 520.0, roadmap.PlanMonthly, "120 a week is 520 a month")
	require.Len(t, roadmap.Projected, 12)
	assert.Equal(t, MonthBalance{Month: month(2026, time.July), Balance: 12520}, roadmap.Projected[0])
	assert.Equal(t, 12000+520*12.0, roadmap.PlanEnd())
}

func TestRoadmapWithoutABudgetHasNoPlan(t *testing.T) {
	roadmap := BuildRoadmap([]models.Account{roadmapAccount("main", 12000)}, nil, nil, nil, RoadmapPlan{}, 12, roadmapNow)

	assert.False(t, roadmap.HasPlan())
	assert.Empty(t, roadmap.Projected)
}

func TestRoadmapGapIsHowFarTheTrendRunsAheadOfThePlan(t *testing.T) {
	assert.Equal(t, -90.0, Roadmap{TrendMonthly: 430, PlanMonthly: 520}.Gap())
}

func TestRoadmapCountsWhatCanBeDrawnOnAnOffsetLoan(t *testing.T) {
	offset := roadmapAccount("offset", -11000)
	offset.Type = "LOAN"
	offset.Balance.Available = 8000
	transactions := []models.Transaction{
		dated("offset", -2000, 2026, time.May),
		dated("offset", 500, 2026, time.June),
	}

	roadmap := BuildRoadmap([]models.Account{offset}, transactions, nil, nil, RoadmapPlan{}, 0, roadmapNow)

	assert.Equal(t, []MonthBalance{
		{Month: month(2026, time.May), Balance: 7500},
		{Month: month(2026, time.June), Balance: 8000},
	}, roadmap.History, "the history keeps its shape, drawn from what is available today")
}

func TestRoadmapBalance(t *testing.T) {
	loan := func(current, available float64) models.Account {
		a := account("loan", "Loan", "Bank", "LOAN", current)
		a.Balance.Available = available
		return a
	}
	card := account("card", "Visa", "Bank", "CREDITCARD", -640)
	card.Balance.Available = 9360

	assert.Equal(t, 8000.0, RoadmapBalance(loan(-11000, 8000)), "an offset loan counts what can be drawn")
	assert.Equal(t, -250000.0, RoadmapBalance(loan(-250000, 0)), "an ordinary loan counts what is owed")
	assert.Equal(t, -640.0, RoadmapBalance(card), "a credit card's limit is not money of the owner's")
	assert.Equal(t, 12800.0, RoadmapBalance(account("saver", "Saver", "Bank", "SAVINGS", 12800)))
}

func TestRoadmapTrendLeavesOneOffsOut(t *testing.T) {
	oneOff := func(id, accountId string, amount float64, m time.Month) models.Transaction {
		t := dated(accountId, amount, 2026, m)
		t.Id = id
		return t
	}
	transactions := []models.Transaction{
		// Before the trend's months, so it was never in the pace.
		oneOff("grom", "main", -6000, time.January),
		dated("main", 200, 2026, time.February),
		dated("main", 400, 2026, time.March),
		oneOff("roof", "main", -2000, time.March),
		dated("main", 300, 2026, time.April),
		dated("main", 500, 2026, time.May),
		// In an account that does not count.
		oneOff("gift", "partner", -500, time.April),
	}
	oneOffs := map[string]bool{"grom": true, "roof": true, "gift": true}

	roadmap := BuildRoadmap([]models.Account{roadmapAccount("main", -600)}, transactions, oneOffs, nil, RoadmapPlan{}, 1, roadmapNow)

	require.True(t, roadmap.HasOneOffs())
	assert.Equal(t, -2000.0, roadmap.OneOffs, "only the roof fell in the trend's months, in an account that counts")
	assert.Equal(t, -150.0, roadmap.RawTrendMonthly, "February to May fell 600 with the roof in")
	assert.Equal(t, 350.0, roadmap.TrendMonthly, "and rose 1400 without it")
	assert.Equal(t, -1400.0, roadmap.History[2].Balance, "the history still shows the roof, in March")
}

func TestRoadmapMarkersPinMemoriesToTheMonthMostOfTheirMoneyMoved(t *testing.T) {
	tx := func(id, accountId string, amount float64, year int, m time.Month) models.Transaction {
		t := dated(accountId, amount, year, m)
		t.Id = id
		return t
	}
	transactions := []models.Transaction{
		tx("flights", "main", -2400, 2026, time.March),
		tx("coffee", "main", -6, 2026, time.April),
		tx("roof", "main", -9000, 2026, time.March),
		tx("bike", "partner", -7000, 2026, time.April),
		tx("old", "main", -500, 2025, time.December),
	}
	memory := func(title, kind string, leftOut bool, ids ...string) RoadmapMemory {
		return RoadmapMemory{Memory: models.Memory{Title: title, Kind: kind, TransactionIDs: ids}, LeftOut: leftOut, Total: -100}
	}
	memories := []RoadmapMemory{
		memory("Japan", "trip", false, "flights", "coffee"),
		memory("Roof", "home", true, "roof"),
		memory("Partner's bike", "purchase", false, "bike"),
		memory("Before the history", "other", false, "old"),
	}
	history := []MonthBalance{
		{Month: month(2026, time.March)},
		{Month: month(2026, time.April)},
	}

	markers := roadmapMarkers(history, memories, []models.Account{roadmapAccount("main", 0)}, transactions)

	require.Len(t, markers, 1, "only March has a memory: the bike is in an account not counted, and the oldest is before the history")
	require.Len(t, markers[0], 2, "Japan goes where its flights did, alongside the roof")
	assert.Equal(t, "Japan (Trip) -$100.00", markers[0][0].Note())
	assert.Equal(t, "Roof (Home) -$100.00, left out of pace", markers[0][1].Note())
}

func TestRoadmapTakesUpcomingMemoriesOffBothProjectionsFromTheirMonth(t *testing.T) {
	transactions := []models.Transaction{
		dated("main", 100, 2026, time.February),
		dated("main", 100, 2026, time.March),
		dated("main", 100, 2026, time.April),
		dated("main", 100, 2026, time.May),
	}
	upcoming := func(title string, m time.Month, amount float64) RoadmapUpcoming {
		return RoadmapUpcoming{Memory: models.Memory{Title: title}, Month: month(2026, m), Amount: amount}
	}
	plans := []RoadmapUpcoming{
		upcoming("Japan", time.September, 8000),
		upcoming("Rego", time.June, 300), // this month, so still to come
		upcoming("Gone", time.May, 999),  // already past
		upcoming("Far off", time.December, 999),
	}

	roadmap := BuildRoadmap([]models.Account{roadmapAccount("main", 12000)}, transactions, nil, plans,
		RoadmapPlan{Weekly: 120, Source: RoadmapPlanGoal}, 4, roadmapNow)

	require.Len(t, roadmap.Upcoming, 2, "only what falls within the four months projected")
	assert.Equal(t, month(2026, time.July), roadmap.Upcoming[0].Month, "this month's lands on the first month projected")
	assert.Equal(t, []float64{12220, 12740, 5260, 5780}, monthAmounts(roadmap.Projected),
		"520 a month saved, less 300 in July and 8000 in September")
	assert.Equal(t, []float64{11800, 11900, 4000, 4100}, monthAmounts(roadmap.Trend),
		"100 a month at pace, less the same")
}
