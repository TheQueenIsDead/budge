package application

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TheQueenIsDead/budge/pkg/clock"
	"github.com/TheQueenIsDead/budge/pkg/database/models"
	"github.com/labstack/echo/v5"
)

// MemoryPage is a memory being made or changed, on a page of its own: its
// name, kind and note, the purchases in it, and what else was bought around
// them, in case any were forgotten. Every purchase is a tick box, and the
// memory holds what is ticked when it is saved.
type MemoryPage struct {
	Memory models.Memory
	New    bool
	Kinds  []models.MemoryKind

	// Rows are the purchases in the memory, or ticked to start one.
	Rows []TransactionRow
	// Nearby is what else was bought over their days, or around each of them
	// for a memory too long to list all of; see nearbyPurchases.
	Nearby []TimelineContextRow

	// Return is where the page was opened from, to go back to once done.
	Return string

	// Plan is a memory planned ahead, with a month and a cost to set, which
	// can be saved before any purchases are in it. Month is the month in
	// progress, the soonest a new plan can be for.
	Plan  bool
	Month time.Time
}

// Total is what the purchases in the memory come to, as on the timeline.
func (p MemoryPage) Total() float64 {
	total := 0.0
	for _, row := range p.Rows {
		total -= row.Amount
	}
	return total
}

// PlanGap is how far what a plan's purchases came to runs over what was
// planned; negative is under.
func (p MemoryPage) PlanGap() float64 { return roundCents(p.Total() - p.Memory.PlannedAmount) }

// Kind is what the memory is, which its header wears.
func (p MemoryPage) Kind() models.MemoryKind {
	return models.MemoryKindByKey(p.Memory.Kind)
}

// Looks is each kind's icon and colour, for the header to follow the kind
// picked before it is saved.
func (p MemoryPage) Looks() map[string]map[string]string {
	looks := make(map[string]map[string]string, len(p.Kinds))
	for _, kind := range p.Kinds {
		looks[kind.Key] = map[string]string{"icon": kind.Icon, "accent": kind.Accent}
	}
	return looks
}

// Span is the days the memory's purchases fall on, as the timeline says it.
func (p MemoryPage) Span() string {
	if len(p.Rows) == 0 {
		return ""
	}
	return TimelineEntry{Start: p.Rows[0].Date, End: p.Rows[len(p.Rows)-1].Date}.Span()
}

// memoriesHome is where a memory's page goes back to when it was opened from
// nowhere it can return to.
const memoriesHome = "/timeline?view=memories"

// returnPath is the page to go back to: the one named, so long as it is one
// of budge's own, so a link can't send the owner off to another site.
//
// A browser reads "//host" and "/\host" alike as another site, so a path's
// second character is checked, as well as its first. A tab or newline,
// which a browser drops to make "/<tab>/host" into "//host", fails to parse.
func returnPath(raw string) string {
	if raw == "" || raw[0] != '/' || len(raw) > 1 && (raw[1] == '/' || raw[1] == '\\') {
		return memoriesHome
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || strings.ContainsRune(raw, '\\') {
		return memoriesHome
	}
	return raw
}

// goBack answers a save or a delete by going back to the page the memory's
// page was opened from. htmx is told where, to load it as any page is loaded.
func goBack(c *echo.Context, to string) error {
	if c.Request().Header.Get("HX-Request") == "" {
		return c.Redirect(http.StatusSeeOther, to)
	}
	location, err := json.Marshal(map[string]string{"path": to, "target": "#main"})
	if err != nil {
		return err
	}
	c.Response().Header().Set("HX-Location", string(location))
	return c.NoContent(http.StatusOK)
}

// memoryPage gathers the page for a memory holding ids. self is the memory's
// own id, empty for a new one, so its purchases aren't marked as another's.
func (app *Application) memoryPage(c *echo.Context, memory models.Memory, ids []string) (MemoryPage, error) {
	ctx := c.Request().Context()
	transactions, err := app.store.ReadTransactions(ctx)
	if err != nil {
		return MemoryPage{}, err
	}
	memories, err := app.store.ReadMemories(ctx)
	if err != nil {
		return MemoryPage{}, err
	}
	location := clock.Now().Location()
	rows, nearby := memoryContext(transactions, memories, ids, memory.Id, location)
	now := clock.Now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	// A plan with nothing in it yet has no days of its own to look around,
	// so once its month has come, everything bought in that month is offered
	// instead, to tick what it turned out to be.
	if memory.Planned() && len(rows) == 0 && !memory.PlannedFor.After(month) {
		nearby = plannedMonthPurchases(transactions, memories, memory, location)
	}
	return MemoryPage{
		Memory: memory,
		New:    memory.Id == "",
		Kinds:  models.MemoryKinds,
		Rows:   rows,
		Nearby: nearby,
		Return: returnPath(c.QueryParam("return")),
		Plan:   memory.Planned(),
		Month:  month,
	}, nil
}

// plannedMonthPurchases is everything bought in a plan's month, as its page
// offers it once the month has come.
func plannedMonthPurchases(transactions []models.Transaction, memories []models.Memory, plan models.Memory, location *time.Location) []TimelineContextRow {
	claimed := map[string]bool{}
	for _, memory := range memories {
		if memory.Id == plan.Id {
			continue
		}
		for _, id := range memory.TransactionIDs {
			claimed[id] = true
		}
	}
	days := map[string]bool{}
	byDay := map[string][]models.Transaction{}
	for _, tx := range transactions {
		if !timelineSpend(tx) || !inMonth(plan.PlannedFor, tx.Date) {
			continue
		}
		day := tx.Date.In(location).Format(time.DateOnly)
		days[day] = true
		byDay[day] = append(byDay[day], tx)
	}
	return purchasesOn(days, nil, byDay, claimed)
}

// readPlan reads a plan's month and cost from its form. A plan being made is
// for this month or later; one already made may have passed, and is being
// filled in with what it turned out to be.
func readPlan(c *echo.Context, memory *models.Memory, making bool) error {
	month, err := time.Parse("2006-01", c.FormValue("planned_for"))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "Choose the month it's planned for.")
	}
	now := clock.Now().UTC()
	if making && month.Before(time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)) {
		return echo.NewHTTPError(http.StatusBadRequest, "A plan is for this month or later.")
	}
	amount, err := strconv.ParseFloat(c.FormValue("planned_amount"), 64)
	if err != nil || amount <= 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "Say roughly what it will cost.")
	}
	memory.PlannedFor, memory.PlannedAmount = month, roundCents(amount)
	return nil
}

// memoryContext finds the purchases a memory holds, by date, and what else
// was bought around them that it doesn't. A purchase in another memory is
// marked, as it would be taken from it.
func memoryContext(transactions []models.Transaction, memories []models.Memory, ids []string, self string, location *time.Location) ([]TransactionRow, []TimelineContextRow) {
	held := make(map[string]bool, len(ids))
	for _, id := range ids {
		held[id] = true
	}
	claimed := map[string]bool{}
	for _, memory := range memories {
		if memory.Id == self {
			continue
		}
		for _, id := range memory.TransactionIDs {
			claimed[id] = true
		}
	}

	var entry TimelineEntry
	byDay := map[string][]models.Transaction{}
	for _, tx := range transactions {
		if held[tx.Id] {
			entry.Rows = append(entry.Rows, BuildTransactionRow(tx))
		}
		if timelineSpend(tx) {
			day := tx.Date.In(location).Format(time.DateOnly)
			byDay[day] = append(byDay[day], tx)
		}
	}
	slices.SortFunc(entry.Rows, func(a, b TransactionRow) int {
		if c := a.Date.Compare(b.Date); c != 0 {
			return c
		}
		return strings.Compare(a.Id, b.Id)
	})
	for i := range entry.Rows {
		entry.Rows[i].Title = timelineTitle(entry.Rows[i])
	}
	return entry.Rows, nearbyPurchases(entry, byDay, claimed, location)
}

// MemoryNew opens the page to start a memory from the purchases ticked.
func (app *Application) MemoryNew(c *echo.Context) error {
	form, err := c.FormValues()
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}
	ids := uniqueValues(form["tx"])
	if len(ids) == 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "Tick at least one purchase for the memory.")
	}
	page, err := app.memoryPage(c, models.Memory{Kind: "trip"}, ids)
	if err != nil {
		return err
	}
	return c.Render(http.StatusOK, "memory", page)
}

// MemoryPlan opens the page to plan a memory still to come: a goal, a trip,
// a repair. It needs no purchases yet; they are ticked on its page once it
// has happened.
func (app *Application) MemoryPlan(c *echo.Context) error {
	now := clock.Now().UTC()
	next := time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	page, err := app.memoryPage(c, models.Memory{Kind: "trip", PlannedFor: next}, nil)
	if err != nil {
		return err
	}
	return c.Render(http.StatusOK, "memory", page)
}

// MemoryEdit opens the page to change a memory.
func (app *Application) MemoryEdit(c *echo.Context) error {
	memory, err := app.store.GetMemory(c.Request().Context(), c.Param("id"))
	if err != nil {
		return lookupError(err, "That memory no longer exists.")
	}
	page, err := app.memoryPage(c, memory, memory.TransactionIDs)
	if err != nil {
		return err
	}
	return c.Render(http.StatusOK, "memory", page)
}

// MemoryCreate saves a new memory of the purchases ticked, and goes back.
func (app *Application) MemoryCreate(c *echo.Context) error {
	form, err := c.FormValues()
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}
	ids := uniqueValues(form["tx"])
	if c.FormValue("memory") != "" {
		return echo.NewHTTPError(http.StatusBadRequest, "A new memory can't name an existing one.")
	}
	if c.FormValue("planned_for") != "" {
		return app.createPlan(c, ids)
	}
	if len(ids) == 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "Tick at least one purchase for the memory.")
	}
	memory, err := app.addToMemory(c, ids)
	if err != nil {
		return err
	}
	app.Toast(c, "Saved", "Made “"+memory.Title+"”.")
	return goBack(c, returnPath(c.FormValue("return")))
}

// createPlan saves a new plan, with any purchases ticked already, and goes
// back.
func (app *Application) createPlan(c *echo.Context, ids []string) error {
	kind := models.MemoryKindByKey(c.FormValue("kind"))
	memory := models.Memory{
		Id:             newID(),
		Title:          strings.TrimSpace(c.FormValue("title")),
		Kind:           kind.Key,
		Note:           strings.TrimSpace(c.FormValue("note")),
		TransactionIDs: ids,
		CreatedAt:      time.Now(),
	}
	if memory.Title == "" {
		return echo.NewHTTPError(http.StatusBadRequest, "Give the plan a name.")
	}
	if err := readPlan(c, &memory, true); err != nil {
		return err
	}
	if err := app.store.SaveMemory(c.Request().Context(), memory); err != nil {
		return err
	}
	if err := app.unhide(c, ids); err != nil {
		return err
	}
	app.Toast(c, "Saved", "Planned “"+memory.Title+"”.")
	return goBack(c, returnPath(c.FormValue("return")))
}

// MemoryUpdate saves a memory's name, kind and note, and makes it hold
// exactly the purchases ticked, then goes back. A plan can hold none, and its
// month and cost are saved too.
func (app *Application) MemoryUpdate(c *echo.Context) error {
	ctx := c.Request().Context()
	memory, err := app.store.GetMemory(ctx, c.Param("id"))
	if err != nil {
		return lookupError(err, "That memory no longer exists.")
	}
	form, err := c.FormValues()
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}
	ids := uniqueValues(form["tx"])
	if memory.Planned() {
		if err := readPlan(c, &memory, false); err != nil {
			return err
		}
	} else if len(ids) == 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "A memory needs at least one purchase. Delete it instead, if it's no longer wanted.")
	}

	memory.Kind = models.MemoryKindByKey(c.FormValue("kind")).Key
	memory.Note = strings.TrimSpace(c.FormValue("note"))
	if title := strings.TrimSpace(c.FormValue("title")); title != "" {
		memory.Title = title
	}
	added := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return slices.Contains(memory.TransactionIDs, id) })
	memory.TransactionIDs = ids
	if err := app.store.SaveMemory(ctx, memory); err != nil {
		return err
	}
	if err := app.unhide(c, added); err != nil {
		return err
	}
	app.Toast(c, "Saved", "Saved “"+memory.Title+"”.")
	return goBack(c, returnPath(c.FormValue("return")))
}

// MemoryDelete deletes a memory from its page, and goes back. Its purchases
// go back on the timeline rather than being lost with it.
func (app *Application) MemoryDelete(c *echo.Context) error {
	ctx := c.Request().Context()
	memory, err := app.store.GetMemory(ctx, c.Param("id"))
	if err != nil {
		return lookupError(err, "That memory no longer exists.")
	}
	if err := app.store.DeleteMemory(ctx, memory.Id); err != nil {
		return err
	}
	app.Toast(c, "Deleted", "Deleted “"+memory.Title+"”.")
	return goBack(c, returnPath(c.FormValue("return")))
}
