package application

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TheQueenIsDead/budge/pkg/clock"
	"github.com/TheQueenIsDead/budge/pkg/database/models"
	"github.com/labstack/echo/v5"
)

const (
	// roadmapTrendMonths is how many whole months the trend averages over:
	// long enough that one big month does not swing it, short enough to
	// follow a change in habits.
	roadmapTrendMonths = 12
	// roadmapMinTrendMonths is the fewest whole months a trend is read from.
	roadmapMinTrendMonths = 3
)

// RoadmapUpcoming is a planned memory still to come: the month it is planned
// for and what is left to spend on it, positive.
type RoadmapUpcoming struct {
	Memory models.Memory
	Month  time.Time
	Amount float64
}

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
	// whole months, interest and all, less any one-offs. Zero TrendMonths
	// means there was too little history, and Note says so.
	TrendMonthly float64
	TrendMonths  int
	Trend        []MonthBalance
	Note         string

	// OneOffs is what the one-offs left out of the trend came to over its
	// months, spending negative, and RawTrendMonthly the pace with them in.
	OneOffs         float64
	RawTrendMonthly float64

	// Upcoming are the planned memories still to come within the
	// projections, each taken off both of them from its month on.
	Upcoming []RoadmapUpcoming

	// PlanMonthly is the budget's weekly saving, as a month. The plan adds it
	// up as it is, with no growth assumed: what the accounts earn is too
	// little to plan on.
	Plan        RoadmapPlan
	PlanMonthly float64
	Projected   []MonthBalance
}

// HasTrend reports whether there was enough history to project a trend.
func (r Roadmap) HasTrend() bool { return r.TrendMonths > 0 }

// HasOneOffs reports whether any one-offs were left out of the trend.
func (r Roadmap) HasOneOffs() bool { return r.OneOffs != 0 }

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
// year, and on at the plan's saving. The transactions named in oneOffs, such
// as a year of house repairs, are left out of the pace, as spending not
// expected again; they still count in the history, which is what happened.
// What is upcoming is taken off both projections from its month on, so the
// one-offs to come are planned for rather than averaged in.
func BuildRoadmap(accounts []models.Account, transactions []models.Transaction, oneOffs map[string]bool, upcoming []RoadmapUpcoming, plan RoadmapPlan, months int, now time.Time) Roadmap {
	roadmap := Roadmap{Plan: plan, History: roadmapHistory(accounts, transactions, now)}
	last := len(roadmap.History) - 1
	roadmap.Now = roadmap.History[last].Balance
	start := roadmap.History[last].Month

	// Something planned for the month in progress is still to come, and
	// lands at the first month projected; anything planned beyond the end of
	// the projections, or already past, does not.
	end := start.AddDate(0, months, 0)
	for _, u := range upcoming {
		if u.Month.Before(start) || u.Month.After(end) || u.Amount <= 0 {
			continue
		}
		if !u.Month.After(start) {
			u.Month = start.AddDate(0, 1, 0)
		}
		roadmap.Upcoming = append(roadmap.Upcoming, u)
	}
	slices.SortFunc(roadmap.Upcoming, func(a, b RoadmapUpcoming) int { return a.Month.Compare(b.Month) })

	// The month in progress is left out of the trend, as its pay or its
	// bills may not have landed yet.
	complete := last - 1
	if span := min(roadmapTrendMonths, complete); span >= roadmapMinTrendMonths {
		roadmap.TrendMonths = span
		from, to := roadmap.History[complete-span+1].Month, roadmap.History[complete+1].Month
		counted := make(map[string]bool, len(accounts))
		for _, account := range accounts {
			counted[account.Id] = true
		}
		for _, t := range transactions {
			if oneOffs[t.Id] && counted[t.Account] && !t.Date.Before(from) && t.Date.Before(to) {
				roadmap.OneOffs += t.Amount
			}
		}
		roadmap.OneOffs = roundCents(roadmap.OneOffs)
		change := roadmap.History[complete].Balance - roadmap.History[complete-span].Balance
		roadmap.RawTrendMonthly = roundCents(change / float64(span))
		roadmap.TrendMonthly = roundCents((change - roadmap.OneOffs) / float64(span))
		for i := 1; i <= months; i++ {
			month := start.AddDate(0, i, 0)
			roadmap.Trend = append(roadmap.Trend, MonthBalance{
				Month:   month,
				Balance: roundCents(roadmap.Now + roadmap.TrendMonthly*float64(i) - spentBy(roadmap.Upcoming, month)),
			})
		}
	} else {
		roadmap.Note = "needs a few months of history to find a trend"
	}

	if roadmap.HasPlan() {
		roadmap.PlanMonthly = roundCents(plan.Weekly * 52 / 12)
		for i := 1; i <= months; i++ {
			month := start.AddDate(0, i, 0)
			roadmap.Projected = append(roadmap.Projected, MonthBalance{
				Month:   month,
				Balance: roundCents(roadmap.Now + roadmap.PlanMonthly*float64(i) - spentBy(roadmap.Upcoming, month)),
			})
		}
	}
	return roadmap
}

// monthsBetween is how many months on to is from from, both firsts of months.
func monthsBetween(from, to time.Time) int {
	return (to.Year()-from.Year())*12 + int(to.Month()) - int(from.Month())
}

// spentBy is what the upcoming memories will have cost by the end of month.
func spentBy(upcoming []RoadmapUpcoming, month time.Time) float64 {
	spent := 0.0
	for _, u := range upcoming {
		if !u.Month.After(month) {
			spent += u.Amount
		}
	}
	return spent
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
		// The history walks back from what the account holds, so moving
		// that moves every month with it.
		shift := RoadmapBalance(account) - account.Balance.Current
		h := history{current: account.Balance.Current + shift}
		_, _, balances := BuildAccountBalanceAllTime(account, byAccount[account.Id], now)
		if len(balances) > 0 {
			h.start = balances[0].Month
			h.balances = make(map[time.Time]float64, len(balances))
			for _, b := range balances {
				h.balances[b.Month] = b.Balance + shift
			}
			h.opening = balances[0].Balance + shift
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

// RoadmapBalance is what an account counts for on the roadmap. An offset or
// revolving home loan reports what is owed against its limit, say -11,000
// on a limit of 19,000, but what it holds of the owner's is the 8,000 that
// can be drawn. An ordinary loan reports nothing available, so a loan that
// does is one of these.
func RoadmapBalance(account models.Account) float64 {
	if IsLoanAccount(account.Type) && account.Balance.Available > 0 {
		return account.Balance.Available
	}
	return account.Balance.Current
}

// roadmapYears are the spans ahead the roadmap can look, the first the default.
var roadmapYears = []int{5, 1, 3, 10}

// RoadmapAccount is an account on the roadmap's list, ticked when it counts.
type RoadmapAccount struct {
	models.Account
	Chosen bool
}

// RoadmapMemory is a memory as the roadmap sees it: what it came to, and
// whether its kind is left out of the pace.
type RoadmapMemory struct {
	models.Memory
	LeftOut bool
	Total   float64
}

// RoadmapKind is a kind of memory on the roadmap's switches, on when its
// memories are left out of the pace, with how many there are.
type RoadmapKind struct {
	models.MemoryKind
	LeftOut bool
	Count   int
}

// MemoryKind is the kind of memory it is, for its icon and colour.
func (m RoadmapMemory) MemoryKind() models.MemoryKind { return models.MemoryKindByKey(m.Kind) }

// Counted is what the account counts for, and Drawable whether that is what
// can be drawn on a loan rather than its balance.
func (a RoadmapAccount) Counted() float64 { return RoadmapBalance(a.Account) }
func (a RoadmapAccount) Drawable() bool   { return a.Counted() != a.Balance.Current }

// RoadmapData is the view-model rendered by GET /roadmap. The chart's series
// run over Labels together, each null where it has nothing to show, so the
// history and both projections meet at the month in progress.
type RoadmapData struct {
	Roadmap  Roadmap
	Accounts []RoadmapAccount
	Memories []RoadmapMemory
	Kinds    []RoadmapKind
	// Plans are the planned memories, soonest first, and AllKinds what a
	// new one can be.
	Plans    []RoadmapMemory
	AllKinds []models.MemoryKind
	// Month is the month in progress, the soonest a plan can be for.
	Month      time.Time
	Chosen     int
	Years      int
	YearsShown []int

	Labels  []string
	History []*float64
	Trend   []*float64
	Plan    []*float64

	// Markers pin memories to the months they happened in, along the
	// history: a point on its balance, a line for each memory to show on
	// hover, and the accent of the first, null where there is none.
	Markers       []*float64
	MarkerNotes   [][]string
	MarkerAccents []string

	// Planned pin what is upcoming to the months it is planned for, along
	// the plan, or the pace where there is no plan, as Markers do the
	// memories along the history.
	Planned        []*float64
	PlannedNotes   [][]string
	PlannedAccents []string
}

// Passed reports whether a plan's month has gone by.
func (d RoadmapData) Passed(memory RoadmapMemory) bool { return memory.PlannedFor.Before(d.Month) }

// RoadmapMarker is a memory pinned to the month on the chart where most of
// its money moved.
type RoadmapMarker struct {
	Title   string
	Kind    models.MemoryKind
	Total   float64
	LeftOut bool
}

// Note is the line the marker shows on hover.
func (m RoadmapMarker) Note() string {
	note := fmt.Sprintf("%s (%s) %s", m.Title, m.Kind.Label, fmtCurrency(m.Total))
	if m.LeftOut {
		note += ", left out of pace"
	}
	return note
}

// roadmapMarkers places each memory on the history at the month of its
// largest transaction in the accounts counted, a trip's flights rather than
// its last coffee. A memory with nothing in those accounts, or from before
// the history, is left off.
func roadmapMarkers(history []MonthBalance, memories []RoadmapMemory, accounts []models.Account, transactions []models.Transaction) map[int][]RoadmapMarker {
	counted := make(map[string]bool, len(accounts))
	for _, account := range accounts {
		counted[account.Id] = true
	}
	byID := make(map[string]models.Transaction)
	for _, t := range transactions {
		if counted[t.Account] {
			byID[t.Id] = t
		}
	}
	index := make(map[time.Time]int, len(history))
	for i, m := range history {
		index[m.Month] = i
	}

	markers := make(map[int][]RoadmapMarker)
	for _, memory := range memories {
		var largest *models.Transaction
		for _, id := range memory.TransactionIDs {
			if t, ok := byID[id]; ok && (largest == nil || math.Abs(t.Amount) > math.Abs(largest.Amount)) {
				largest = &t
			}
		}
		if largest == nil {
			continue
		}
		date := largest.Date.UTC()
		i, ok := index[time.Date(date.Year(), date.Month(), 1, 0, 0, 0, 0, time.UTC)]
		if !ok {
			continue
		}
		markers[i] = append(markers[i], RoadmapMarker{Title: memory.Title, Kind: memory.MemoryKind(), Total: memory.Total, LeftOut: memory.LeftOut})
	}
	return markers
}

// Since is the month the history starts.
func (d RoadmapData) Since() time.Time { return d.Roadmap.History[0].Month }

// ChosenNote says how many accounts are added up.
func (d RoadmapData) ChosenNote() string {
	if d.Chosen == 1 {
		return "in 1 account"
	}
	return fmt.Sprintf("across %d accounts", d.Chosen)
}

// Ahead is when the projections end.
func (d RoadmapData) Ahead() time.Time {
	return d.Roadmap.History[len(d.Roadmap.History)-1].Month.AddDate(d.Years, 0, 0)
}

// Roadmap renders the chosen accounts' history and where they are heading.
func (app *Application) Roadmap(c *echo.Context) error {
	return app.renderRoadmap(c)
}

// RoadmapSaveSettings saves which accounts count and which kinds of memory
// are left out of the pace, then renders the roadmap with them. The switches
// say what is left out, but what is kept is saved, so a kind the switches did
// not offer, having no memories yet, starts out left out like the rest.
func (app *Application) RoadmapSaveSettings(c *echo.Context) error {
	ctx := c.Request().Context()
	form, err := c.FormValues()
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "could not read the form")
	}
	settings, err := app.store.GetRoadmapSettings(ctx)
	if err != nil {
		return err
	}
	settings.Accounts = uniqueValues(form["accounts"])
	settings.KeptKinds = nil
	for _, kind := range uniqueValues(form["offered_kinds"]) {
		if !slices.Contains(form["left_out"], kind) {
			settings.KeptKinds = append(settings.KeptKinds, kind)
		}
	}
	if err := app.store.SaveRoadmapSettings(ctx, settings); err != nil {
		return err
	}
	return app.renderRoadmap(c)
}

func (app *Application) renderRoadmap(c *echo.Context) error {
	years := roadmapYears[0]
	if y, err := strconv.Atoi(c.FormValue("years")); err == nil && slices.Contains(roadmapYears, y) {
		years = y
	}
	data, err := app.roadmapData(c.Request().Context(), years)
	if err != nil {
		return err
	}
	return c.Render(http.StatusOK, "roadmap", data)
}

// roadmapData works the roadmap out from what is stored, looking years
// ahead. With no accounts chosen it carries only the lists to choose from.
func (app *Application) roadmapData(ctx context.Context, years int) (RoadmapData, error) {
	now := clock.Now().UTC()
	data := RoadmapData{
		Years:      years,
		YearsShown: slices.Sorted(slices.Values(roadmapYears)),
		AllKinds:   models.MemoryKinds,
		Month:      time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC),
	}
	settings, err := app.store.GetRoadmapSettings(ctx)
	if err != nil {
		return data, err
	}
	accounts, err := app.store.ReadAccounts(ctx)
	if err != nil {
		return data, err
	}

	var chosen []models.Account
	for _, account := range accounts {
		pick := slices.Contains(settings.Accounts, account.Id)
		data.Accounts = append(data.Accounts, RoadmapAccount{Account: account, Chosen: pick})
		if pick {
			chosen = append(chosen, account)
		}
	}
	data.Chosen = len(chosen)

	transactions, err := app.store.ReadTransactions(ctx)
	if err != nil {
		return data, err
	}
	memories, err := app.store.ReadMemories(ctx)
	if err != nil {
		return data, err
	}
	amounts := make(map[string]float64, len(transactions))
	for _, t := range transactions {
		amounts[t.Id] = t.Amount
	}
	oneOffs := make(map[string]bool)
	counts := make(map[string]int)
	var upcoming []RoadmapUpcoming
	for _, memory := range memories {
		kind := models.MemoryKindByKey(memory.Kind)
		item := RoadmapMemory{Memory: memory, LeftOut: !slices.Contains(settings.KeptKinds, kind.Key)}
		if len(memory.TransactionIDs) > 0 {
			counts[kind.Key]++
		}
		for _, id := range memory.TransactionIDs {
			item.Total += amounts[id]
			if item.LeftOut {
				oneOffs[id] = true
			}
		}
		item.Total = roundCents(item.Total)
		data.Memories = append(data.Memories, item)
		if memory.Planned() {
			data.Plans = append(data.Plans, item)
			// What is already spent on it, such as a deposit, has happened;
			// only the rest is still to come.
			upcoming = append(upcoming, RoadmapUpcoming{Memory: memory, Month: memory.PlannedFor, Amount: roundCents(memory.PlannedAmount + item.Total)})
		}
	}
	slices.SortFunc(data.Plans, func(a, b RoadmapMemory) int { return a.PlannedFor.Compare(b.PlannedFor) })
	for _, kind := range models.MemoryKinds {
		if counts[kind.Key] > 0 {
			data.Kinds = append(data.Kinds, RoadmapKind{MemoryKind: kind, LeftOut: !slices.Contains(settings.KeptKinds, kind.Key), Count: counts[kind.Key]})
		}
	}

	if data.Chosen == 0 {
		return data, nil
	}
	plan, err := app.roadmapPlan(ctx)
	if err != nil {
		return data, err
	}
	data.Roadmap = BuildRoadmap(chosen, transactions, oneOffs, upcoming, plan, data.Years*12, clock.Now())
	data.chart(roadmapMarkers(data.Roadmap.History, data.Memories, chosen, transactions))
	return data, nil
}

// roadmapPlan is what the budget says will be saved: the savings goal when
// one is set, as the saving aimed for, otherwise what take-home pay leaves
// once the targets are met.
func (app *Application) roadmapPlan(ctx context.Context) (RoadmapPlan, error) {
	cards, err := app.buildBudgetCards(ctx)
	if err != nil {
		return RoadmapPlan{}, err
	}
	switch {
	case cards.SavingsGoalWeekly > 0:
		return RoadmapPlan{Weekly: cards.SavingsGoalWeekly, Source: RoadmapPlanGoal}, nil
	case cards.HasSalary:
		return RoadmapPlan{Weekly: cards.WeeklySavings, Source: RoadmapPlanBudget}, nil
	}
	return RoadmapPlan{}, nil
}

// chart lays the history and projections out over one run of months.
func (d *RoadmapData) chart(markers map[int][]RoadmapMarker) {
	r := d.Roadmap
	last := len(r.History) - 1
	point := func(v float64) *float64 { return &v }
	for i, m := range r.History {
		d.Labels = append(d.Labels, m.Month.Format("Jan 2006"))
		d.History = append(d.History, point(m.Balance))
		d.Trend = append(d.Trend, nil)
		d.Plan = append(d.Plan, nil)
		if i == last {
			if r.HasTrend() {
				d.Trend[i] = point(m.Balance)
			}
			if r.HasPlan() {
				d.Plan[i] = point(m.Balance)
			}
		}
	}
	ahead := max(len(r.Trend), len(r.Projected))
	for i := range ahead {
		d.Labels = append(d.Labels, r.History[last].Month.AddDate(0, i+1, 0).Format("Jan 2006"))
		d.History = append(d.History, nil)
		d.Trend = append(d.Trend, nil)
		d.Plan = append(d.Plan, nil)
		if i < len(r.Trend) {
			d.Trend[len(d.Trend)-1] = point(r.Trend[i].Balance)
		}
		if i < len(r.Projected) {
			d.Plan[len(d.Plan)-1] = point(r.Projected[i].Balance)
		}
	}
	for range d.Labels {
		d.Markers = append(d.Markers, nil)
		d.MarkerNotes = append(d.MarkerNotes, nil)
		d.MarkerAccents = append(d.MarkerAccents, "")
	}
	for i, pinned := range markers {
		d.Markers[i] = point(r.History[i].Balance)
		d.MarkerAccents[i] = pinned[0].Kind.Accent
		for _, marker := range pinned {
			d.MarkerNotes[i] = append(d.MarkerNotes[i], marker.Note())
		}
	}
	last = len(r.History) - 1
	for range d.Labels {
		d.Planned = append(d.Planned, nil)
		d.PlannedNotes = append(d.PlannedNotes, nil)
		d.PlannedAccents = append(d.PlannedAccents, "")
	}
	along := d.Plan
	if !r.HasPlan() {
		along = d.Trend
	}
	for _, u := range r.Upcoming {
		i := last + monthsBetween(r.History[last].Month, u.Month)
		if i >= len(along) || along[i] == nil {
			continue
		}
		kind := models.MemoryKindByKey(u.Memory.Kind)
		if d.Planned[i] == nil {
			d.Planned[i] = along[i]
			d.PlannedAccents[i] = kind.Accent
		}
		d.PlannedNotes[i] = append(d.PlannedNotes[i], fmt.Sprintf("%s (%s) planned, %s", u.Memory.Title, kind.Label, fmtCurrency(-u.Amount)))
	}
}

// BudgetOutlook is the roadmap brought to the budget page: what the budget
// plans to save each week against what the counted accounts have saved,
// with spending in memories left out, as the roadmap leaves it out.
type BudgetOutlook struct {
	Configured bool
	HasPlan    bool
	HasPace    bool
	PlanWeekly float64
	PaceWeekly float64
	// LeftOut is what memories came to over the pace's months, spending
	// negative.
	LeftOut float64
	// PaceEnd is where the pace leads by Ahead, a year on.
	PaceEnd float64
	Ahead   time.Time
}

// Gap is how far the pace runs ahead of the plan each week; negative is
// behind it.
func (o BudgetOutlook) Gap() float64 { return roundCents(o.PaceWeekly - o.PlanWeekly) }

// PlanWidth and PaceWidth size the bars against the larger of the two, so
// the longer one fills its track. Saving nothing, or losing ground, is an
// empty bar.
func (o BudgetOutlook) PlanWidth() float64 { return o.width(o.PlanWeekly) }
func (o BudgetOutlook) PaceWidth() float64 { return o.width(o.PaceWeekly) }

func (o BudgetOutlook) width(weekly float64) float64 {
	most := math.Max(o.PlanWeekly, o.PaceWeekly)
	if most <= 0 || weekly <= 0 {
		return 0
	}
	return math.Round(weekly / most * 100)
}

// budgetOutlook reads the outlook off a roadmap a year long.
func budgetOutlook(data RoadmapData) BudgetOutlook {
	r := data.Roadmap
	outlook := BudgetOutlook{Configured: data.Chosen > 0, HasPlan: r.HasPlan(), HasPace: r.HasTrend()}
	if !outlook.Configured {
		return outlook
	}
	outlook.PlanWeekly = roundCents(r.Plan.Weekly)
	outlook.PaceWeekly = roundCents(r.TrendMonthly * 12 / 52)
	outlook.LeftOut = r.OneOffs
	outlook.PaceEnd = r.TrendEnd()
	outlook.Ahead = data.Ahead()
	return outlook
}

// BudgetOutlook renders the savings outlook on the budget page, redrawn
// whenever a target changes, as the plan is what the targets leave.
func (app *Application) BudgetOutlook(c *echo.Context) error {
	data, err := app.roadmapData(c.Request().Context(), 1)
	if err != nil {
		return err
	}
	return c.Render(http.StatusOK, "budget.outlook", budgetOutlook(data))
}

// RoadmapAddPlan plans a memory still to come, for a month and an amount, and
// renders the roadmap with it taken off the projections.
func (app *Application) RoadmapAddPlan(c *echo.Context) error {
	title := strings.TrimSpace(c.FormValue("title"))
	if title == "" {
		return echo.NewHTTPError(http.StatusBadRequest, "Give the plan a name.")
	}
	month, err := time.Parse("2006-01", c.FormValue("month"))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "Choose the month it's planned for.")
	}
	now := clock.Now().UTC()
	if month.Before(time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)) {
		return echo.NewHTTPError(http.StatusBadRequest, "A plan is for this month or later.")
	}
	amount, err := strconv.ParseFloat(c.FormValue("amount"), 64)
	if err != nil || amount <= 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "Say roughly what it will cost.")
	}
	memory := models.Memory{
		Id:            newID(),
		Title:         title,
		Kind:          models.MemoryKindByKey(c.FormValue("kind")).Key,
		CreatedAt:     time.Now(),
		PlannedFor:    month,
		PlannedAmount: roundCents(amount),
	}
	if err := app.store.SaveMemory(c.Request().Context(), memory); err != nil {
		return err
	}
	return app.renderRoadmap(c)
}

// RoadmapDeletePlan drops a plan, and renders the roadmap without it. Only a
// plan nothing has been linked to goes from here: a memory with purchases in
// it is deleted from its own page, where they are listed.
func (app *Application) RoadmapDeletePlan(c *echo.Context) error {
	ctx := c.Request().Context()
	memory, err := app.store.GetMemory(ctx, c.Param("id"))
	if err != nil {
		return lookupError(err, "That plan no longer exists.")
	}
	if !memory.Planned() || len(memory.TransactionIDs) > 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "Delete a memory with purchases in it from its own page.")
	}
	if err := app.store.DeleteMemory(ctx, memory.Id); err != nil {
		return err
	}
	return app.renderRoadmap(c)
}
