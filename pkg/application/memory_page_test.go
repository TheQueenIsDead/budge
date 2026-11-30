package application

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/TheQueenIsDead/budge/pkg/database/models"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMemoryPage(t *testing.T) {
	app := newTestApp(t)
	for _, tx := range append(ordinaryYear(),
		purchase("flights", "Air NZ", 1400, time.March, 1),
		purchase("hotel", "Hotel", 900, time.March, 10),
		purchase("taxi", "Taxi", 60, time.March, 11),
		purchase("souvenir", "Souvenirs", 40, time.March, 10),
	) {
		require.NoError(t, app.store.CreateTransaction(t.Context(), tx))
	}
	require.NoError(t, app.store.SaveMemory(t.Context(), models.Memory{Id: "gifts", Title: "Gifts", TransactionIDs: []string{"souvenir"}}))

	get := func(path string, id string, handler func(*echo.Context) error) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("HX-Request", "true")
		rec := httptest.NewRecorder()
		c := app.http.NewContext(req, rec)
		if id != "" {
			c.SetPathValues(echo.PathValues{{Name: "id", Value: id}})
		}
		require.NoError(t, handler(c))
		return rec.Body.String()
	}
	send := func(values url.Values, id string, handler func(*echo.Context) error) *httptest.ResponseRecorder {
		t.Helper()
		c, rec := postForm(t, app, values)
		c.Request().Header.Set("HX-Request", "true")
		if id != "" {
			c.SetPathValues(echo.PathValues{{Name: "id", Value: id}})
		}
		require.NoError(t, handler(c))
		return rec
	}

	t.Run("a new memory opens with what was ticked, and what was bought around it", func(t *testing.T) {
		page := get("/memories/new?tx=hotel&return=%2Ftransactions%3Fsearch%3Dhotel", "", app.MemoryNew)
		assert.Contains(t, page, `name="tx" value="hotel" checked`)
		assert.Contains(t, page, `name="tx" value="taxi"`, "the day after is offered")
		assert.NotContains(t, page, `name="tx" value="taxi" checked`, "but not ticked")
		assert.NotContains(t, page, `value="souvenir"`, "one in another memory is marked, not offered")
		assert.Contains(t, page, `name="return" value="/transactions?search=hotel"`)
		assert.Contains(t, page, `hx-post="/memories"`)
	})

	var id string
	t.Run("making it saves what is ticked, and goes back", func(t *testing.T) {
		rec := send(url.Values{"title": {"Japan"}, "kind": {"trip"}, "tx": {"hotel", "taxi"}, "return": {"/transactions?search=hotel"}}, "", app.MemoryCreate)
		assert.JSONEq(t, `{"path": "/transactions?search=hotel", "target": "#main"}`, rec.Header().Get("HX-Location"))
		assert.Contains(t, toastMessage(t, rec.Header().Get("Hx-Trigger")), "Japan")

		memories, err := app.store.ReadMemories(t.Context())
		require.NoError(t, err)
		for _, memory := range memories {
			if memory.Title == "Japan" {
				id = memory.Id
				assert.Equal(t, []string{"hotel", "taxi"}, memory.TransactionIDs)
			}
		}
		require.NotEmpty(t, id)
	})

	t.Run("editing holds exactly what is ticked", func(t *testing.T) {
		page := get("/memories/"+id+"/edit", id, app.MemoryEdit)
		assert.Contains(t, page, `hx-post="/memories/`+id+`"`)
		assert.Contains(t, page, `name="tx" value="taxi" checked`)
		assert.Contains(t, page, `name="return" value="`+memoriesHome+`"`, "opened from nowhere, it goes back to the memories")

		send(url.Values{"title": {"Japan 2026"}, "kind": {"experience"}, "note": {"Cherry blossoms"}, "tx": {"hotel", "flights"}}, id, app.MemoryUpdate)
		memory, err := app.store.GetMemory(t.Context(), id)
		require.NoError(t, err)
		assert.Equal(t, "Japan 2026", memory.Title)
		assert.Equal(t, "experience", memory.Kind)
		assert.Equal(t, "Cherry blossoms", memory.Note)
		assert.ElementsMatch(t, []string{"hotel", "flights"}, memory.TransactionIDs, "the taxi unticked, the flights ticked")
	})

	t.Run("untick everything and it's refused, rather than emptied", func(t *testing.T) {
		c, _ := postForm(t, app, url.Values{"title": {"Japan"}})
		c.SetPathValues(echo.PathValues{{Name: "id", Value: id}})
		var refused *echo.HTTPError
		require.True(t, errors.As(app.MemoryUpdate(c), &refused))
		assert.Equal(t, http.StatusBadRequest, refused.Code)
	})

	t.Run("deleting goes back too", func(t *testing.T) {
		rec := send(url.Values{"return": {"/timeline?view=memories"}}, id, app.MemoryDelete)
		assert.JSONEq(t, `{"path": "/timeline?view=memories", "target": "#main"}`, rec.Header().Get("HX-Location"))
		_, err := app.store.GetMemory(t.Context(), id)
		assert.Error(t, err)
	})
}

func TestReturnPathStaysInBudge(t *testing.T) {
	for _, ok := range []string{"/transactions?search=hotel&account=a", "/timeline?view=memories", "/"} {
		assert.Equal(t, ok, returnPath(ok))
	}
	for _, away := range []string{"", "https://evil.example/", "//evil.example/", "/\\evil.example", "javascript:alert(1)", "transactions",
		"/\t/evil.example", "/\n/evil.example", "/x\\..\\\\evil.example"} {
		assert.Equal(t, memoriesHome, returnPath(away), away)
	}
}

func TestMemoryPageForPlans(t *testing.T) {
	app := newTestApp(t)
	for _, tx := range []models.Transaction{
		purchase("flights", "Air NZ", 1400, time.March, 1),
		purchase("hotel", "Hotel", 900, time.March, 10),
		purchase("april", "Cafe", 5, time.April, 2),
	} {
		require.NoError(t, app.store.CreateTransaction(t.Context(), tx))
	}
	get := func(path, id string, handler func(*echo.Context) error) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("HX-Request", "true")
		rec := httptest.NewRecorder()
		c := app.http.NewContext(req, rec)
		if id != "" {
			c.SetPathValues(echo.PathValues{{Name: "id", Value: id}})
		}
		require.NoError(t, handler(c))
		return rec.Body.String()
	}
	send := func(values url.Values, id string, handler func(*echo.Context) error) error {
		t.Helper()
		c, _ := postForm(t, app, values)
		c.Request().Header.Set("HX-Request", "true")
		if id != "" {
			c.SetPathValues(echo.PathValues{{Name: "id", Value: id}})
		}
		return handler(c)
	}

	t.Run("a new plan asks when and what it will cost", func(t *testing.T) {
		page := get("/memories/plan", "", app.MemoryPlan)
		assert.Contains(t, page, "New plan")
		assert.Contains(t, page, `name="planned_for"`)
		assert.Contains(t, page, `name="planned_amount"`)
		assert.Contains(t, page, "Make plan")
	})

	t.Run("a plan is made with no purchases in it", func(t *testing.T) {
		require.NoError(t, send(url.Values{"title": {"Japan"}, "kind": {"trip"}, "planned_for": {planMonth(3)}, "planned_amount": {"8000"}}, "", app.MemoryCreate))
		memories, err := app.store.ReadMemories(t.Context())
		require.NoError(t, err)
		require.Len(t, memories, 1)
		assert.True(t, memories[0].Planned())
		assert.Equal(t, planMonth(3), memories[0].PlannedFor.Format("2006-01"))
		assert.Equal(t, 8000.0, memories[0].PlannedAmount)
		assert.Empty(t, memories[0].TransactionIDs)

		page := get("/memories/"+memories[0].Id+"/edit", memories[0].Id, app.MemoryEdit)
		assert.Contains(t, page, "Edit plan")
		assert.Contains(t, page, "what was bought then is listed here", "its month has not come, so there is nothing to tick yet")
	})

	t.Run("a plan that cannot be charted is refused", func(t *testing.T) {
		for name, form := range map[string]url.Values{
			"no name":    {"planned_for": {planMonth(1)}, "planned_amount": {"100"}},
			"past month": {"title": {"Rego"}, "planned_for": {planMonth(-1)}, "planned_amount": {"100"}},
			"no cost":    {"title": {"Rego"}, "planned_for": {planMonth(1)}},
		} {
			var httpErr *echo.HTTPError
			require.ErrorAs(t, send(form, "", app.MemoryCreate), &httpErr, name)
			assert.Equal(t, http.StatusBadRequest, httpErr.Code, name)
		}
	})

	march := time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, app.store.SaveMemory(t.Context(), models.Memory{Id: "trip", Title: "Trip", Kind: "trip", PlannedFor: march, PlannedAmount: 2000}))

	t.Run("once its month has come, what was bought in it is offered", func(t *testing.T) {
		page := get("/memories/trip/edit", "trip", app.MemoryEdit)
		assert.Contains(t, page, "Bought in March 2026")
		assert.Contains(t, page, `name="tx" value="flights"`)
		assert.NotContains(t, page, `value="april"`, "only that month")
	})

	t.Run("ticking purchases links them, and says how they came against the plan", func(t *testing.T) {
		require.NoError(t, send(url.Values{"title": {"Trip"}, "kind": {"trip"}, "planned_for": {"2026-03"}, "planned_amount": {"2000"},
			"tx": {"flights", "hotel"}}, "trip", app.MemoryUpdate))
		trip, err := app.store.GetMemory(t.Context(), "trip")
		require.NoError(t, err)
		assert.Equal(t, []string{"flights", "hotel"}, trip.TransactionIDs)
		assert.True(t, trip.Planned(), "it stays a plan, to compare against")

		page := get("/memories/trip/edit", "trip", app.MemoryEdit)
		assert.Contains(t, page, "Planned $2,000.00")
		assert.Contains(t, page, "$300.00 over")
	})

	t.Run("a plan can be emptied again", func(t *testing.T) {
		require.NoError(t, send(url.Values{"title": {"Trip"}, "planned_for": {"2026-03"}, "planned_amount": {"2000"}}, "trip", app.MemoryUpdate))
		trip, err := app.store.GetMemory(t.Context(), "trip")
		require.NoError(t, err)
		assert.Empty(t, trip.TransactionIDs)
	})
}
