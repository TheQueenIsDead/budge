package application

import (
	"time"

	"github.com/TheQueenIsDead/budge/pkg/database/models"
)

const (
	// roadmapTrendMonths is how many whole months the trend averages over:
	// long enough that one big month does not swing it, short enough to
	// follow a change in habits.
	roadmapTrendMonths = 12
	// roadmapMinTrendMonths is the fewest whole months a trend is read from.
	roadmapMinTrendMonths = 3
)

// RoadmapPlan is what the budget says will be saved each week, and where that
// came from: the savings goal, or what is left of take-home pay once the
// targets are met. No source means the budget is not set up, and there is no
// plan to chart.
type RoadmapPlan struct {
	Weekly float64
	Source string
}

const (
	RoadmapPlanGoal   = "goal"
	RoadmapPlanBudget = "budget"
)

// Roadmap is where the chosen accounts have been and where they are heading,
// at the pace they have kept and at the pace the budget plans.
type Roadmap struct {
	// History is the chosen accounts added up at the end of each month,
	// oldest first, the last being the month now falls in.
	History []MonthBalance
	Now     float64

	// TrendMonthly is the average monthly change over the last TrendMonths
	// whole months, interest and all. Zero TrendMonths means there was too
	// little history, and Note says so.
	TrendMonthly float64
	TrendMonths  int
	Trend        []MonthBalance
	Note         string

	// PlanMonthly is the budget's weekly saving, as a month. The plan grows
	// it at the assumed rate.
	Plan        RoadmapPlan
	PlanMonthly float64
	Projected   []MonthBalance
}

// HasTrend reports whether there was enough history to project a trend.
func (r Roadmap) HasTrend() bool { return r.TrendMonths > 0 }

// HasPlan reports whether the budget gave a plan to project.
func (r Roadmap) HasPlan() bool { return r.Plan.Source != "" }

// TrendEnd and PlanEnd are where each projection finishes.
func (r Roadmap) TrendEnd() float64 { return lastBalance(r.Trend) }
func (r Roadmap) PlanEnd() float64  { return lastBalance(r.Projected) }

// Gap is how far the trend runs ahead of the plan each month; negative is
// behind it.
func (r Roadmap) Gap() float64 { return roundCents(r.TrendMonthly - r.PlanMonthly) }

func lastBalance(months []MonthBalance) float64 {
	if len(months) == 0 {
		return 0
	}
	return months[len(months)-1].Balance
}

// BuildRoadmap adds up the accounts given at the end of every month, then
// projects them months ahead two ways: on at the average pace of the last
// year, and on at the plan's saving, growing at growthRate percent a year.
func BuildRoadmap(accounts []models.Account, transactions []models.Transaction, plan RoadmapPlan, growthRate float64, months int, now time.Time) Roadmap {
	roadmap := Roadmap{Plan: plan, History: roadmapHistory(accounts, transactions, now)}
	last := len(roadmap.History) - 1
	roadmap.Now = roadmap.History[last].Balance
	start := roadmap.History[last].Month

	// The month in progress is left out of the trend, as its pay or its
	// bills may not have landed yet.
	complete := last - 1
	if span := min(roadmapTrendMonths, complete); span >= roadmapMinTrendMonths {
		roadmap.TrendMonths = span
		roadmap.TrendMonthly = roundCents((roadmap.History[complete].Balance - roadmap.History[complete-span].Balance) / float64(span))
		for i := 1; i <= months; i++ {
			roadmap.Trend = append(roadmap.Trend, MonthBalance{
				Month:   start.AddDate(0, i, 0),
				Balance: roundCents(roadmap.Now + roadmap.TrendMonthly*float64(i)),
			})
		}
	} else {
		roadmap.Note = "needs a few months of history to find a trend"
	}

	if roadmap.HasPlan() {
		roadmap.PlanMonthly = roundCents(plan.Weekly * 52 / 12)
		rate := growthRate / 100 / 12
		balance := roadmap.Now
		for i := 1; i <= months; i++ {
			balance = balance*(1+rate) + roadmap.PlanMonthly
			roadmap.Projected = append(roadmap.Projected, MonthBalance{Month: start.AddDate(0, i, 0), Balance: roundCents(balance)})
		}
	}
	return roadmap
}

// roadmapHistory adds the accounts up at the end of each month, from the
// earliest any of them has a transaction to the month now falls in. Before
// an account's own history starts it is taken to have held what it opened
// that history with, so an account that was quiet for years is not counted
// as empty, and one newly opened starts from nothing.
func roadmapHistory(accounts []models.Account, transactions []models.Transaction, now time.Time) []MonthBalance {
	byAccount := make(map[string][]models.Transaction)
	for _, t := range transactions {
		byAccount[t.Account] = append(byAccount[t.Account], t)
	}

	current := time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	first := current
	type history struct {
		opening  float64
		balances map[time.Time]float64
		start    time.Time
		current  float64
	}
	histories := make([]history, 0, len(accounts))
	for _, account := range accounts {
		h := history{current: account.Balance.Current}
		_, _, balances := BuildAccountBalanceAllTime(account, byAccount[account.Id], now)
		if len(balances) > 0 {
			h.start = balances[0].Month
			h.balances = make(map[time.Time]float64, len(balances))
			for _, b := range balances {
				h.balances[b.Month] = b.Balance
			}
			h.opening = balances[0].Balance
			for _, t := range byAccount[account.Id] {
				if inMonth(h.start, t.Date) {
					h.opening -= t.Amount
				}
			}
			if h.start.Before(first) {
				first = h.start
			}
		}
		histories = append(histories, h)
	}

	var months []MonthBalance
	for month := first; !month.After(current); month = month.AddDate(0, 1, 0) {
		total := 0.0
		for _, h := range histories {
			switch {
			case h.balances == nil:
				total += h.current
			case month.Before(h.start):
				total += h.opening
			default:
				total += h.balances[month]
			}
		}
		months = append(months, MonthBalance{Month: month, Balance: roundCents(total)})
	}
	return months
}
