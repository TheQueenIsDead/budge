package application

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/TheQueenIsDead/budge/pkg/clock"
	"github.com/TheQueenIsDead/budge/pkg/database/models"
	"github.com/labstack/echo/v5"
)

type DashboardData struct {
	BalanceCard CardData
	SpendCard   CardData
	IncomeCard  CardData
	SavingsCard CardData

	SpendTimeseries TimeseriesData
	SpendDoughnut   DoughnutData

	TopMerchants                []models.MerchantTotal
	HighestOutgoingTransactions []OutgoingTransaction

	// RecentSince is where the last 30 days the merchants cover begin.
	RecentSince time.Time

	// SpendHighlights answer the questions asked most often - what the weekly
	// shop cost, what petrol cost, what the power bill was - before any
	// category is opened below them.
	SpendHighlights []SpendSummary

	// Insights is the category opened on the page, in a panel of its own
	// that changes without the rest.
	Insights InsightsData

	// ComingUp are the soonest of the recurring payments due within the
	// fortnight, a heads-up for the full list on the transactions page.
	ComingUp []RecurringPayment
}

// dashboardComingUp is how many payments due soon the dashboard names.
const dashboardComingUp = 3

// MerchantLink opens a merchant's transactions over the last 30 days, the
// ones behind its total.
func (d DashboardData) MerchantLink(merchant string) string {
	return searchLink(merchant, d.RecentSince, clock.Now())
}

type OutgoingTransaction struct {
	Description string
	Amount      float64
	Date        time.Time
}

// Link opens the transactions page on the day of the payment, with it found.
func (o OutgoingTransaction) Link() string {
	return searchLink(o.Description, o.Date.Local(), o.Date.Local())
}

// searchLink opens what a search finds over a run of local days, both ends
// inclusive.
func searchLink(search string, first, last time.Time) string {
	query := url.Values{
		"search": {search},
		"from":   {first.Format(time.DateOnly)},
		"to":     {last.Format(time.DateOnly)},
	}
	return "/transactions?" + query.Encode()
}

func BuildHighestOutgoingTransactions(current []models.Transaction, n int) []OutgoingTransaction {
	if n <= 0 || len(current) == 0 {
		return nil
	}

	var outgoing []OutgoingTransaction
	for _, tx := range current {
		// Loan interest is a cost of borrowing rather than a payment, and a
		// transfer, even one counted as spending, is money moved between the
		// owner's own accounts: neither is a transaction to pick out here.
		if strings.ToUpper(tx.Description) == "LOAN INTEREST" || tx.IsTransfer() {
			continue
		}
		// Only consider outgoing transactions
		if tx.Amount < 0 {
			description := tx.Merchant.Name
			if description == "" {
				description = tx.Description
			}
			outgoing = append(outgoing, OutgoingTransaction{
				Description: description,
				Amount:      tx.Amount,
				Date:        tx.Date,
			})
		}
	}

	// Sort by absolute amount (highest outgoing first)
	sort.Slice(outgoing, func(i, j int) bool {
		return math.Abs(outgoing[i].Amount) > math.Abs(outgoing[j].Amount)
	})

	// Limit to n elements
	if len(outgoing) >= n {
		outgoing = outgoing[:n]
	}

	return outgoing
}

type CardData struct {
	Total         float64
	PreviousTotal float64
	Delta         float64
}

type TimeseriesData struct {
	Labels []string
	Data   []int
}

type DoughnutData struct {
	Labels []string
	Data   []int
}

// AggregateMonthlyTransactions groups transactions by the month they fall in,
// read in the given location. Akahu stores dates in UTC, so a transaction late
// on the last of the month counts against the next one unless it is read
// locally first.
func AggregateMonthlyTransactions(transactions []models.Transaction, location *time.Location) map[string][]models.Transaction {
	if location == nil {
		location = time.Local
	}
	monthlyTransactions := make(map[string][]models.Transaction)
	for _, tx := range transactions {
		month := tx.Date.In(location).Format("Jan 06")
		if _, ok := monthlyTransactions[month]; !ok {
			monthlyTransactions[month] = []models.Transaction{tx}
		} else {
			monthlyTransactions[month] = append(monthlyTransactions[month], tx)
		}
	}
	return monthlyTransactions
}

// recentSince is where the dashboard's last 30 days begin, counting today. It
// is the start of a local day, so the transactions page opened over the same
// dates holds the same transactions.
func recentSince(now time.Time) time.Time {
	y, m, d := now.Date()
	return time.Date(y, m, d-29, 0, 0, 0, 0, now.Location())
}

// FilterRecentTransactions takes a list of transactions and returns two lists: past and recent.
// Recent transactions occurred in the last 30 days, counting today.
// Past transactions occurred in the 30 days prior to the recent transactions.
// Transactions older than 60 days are excluded from both lists.
func FilterRecentTransactions(transactions []models.Transaction, now time.Time) (past []models.Transaction, recent []models.Transaction) {
	since := recentSince(now)
	before := since.AddDate(0, 0, -30)
	for _, tx := range transactions {
		if !tx.Date.Before(since) {
			recent = append(recent, tx)
		} else if !tx.Date.Before(before) {
			past = append(past, tx)
		}
	}
	return
}

// BuildCards compares the last 30 days with the 30 before them. last and
// current are what the spend, income and savings cards count. moved is every
// transaction of the last 30 days, savings, loan interest and transfers
// among them, which the balance is wound back over: the cards leave those
// out as not spending, but each of them still moved the balance.
func BuildCards(accounts []models.Account, moved, last, current []models.Transaction) (balance, spend, income, savings CardData) {

	// Only the deltas need the earlier window. With none, as in the first
	// month of history, each is left at zero, guarded below by its previous
	// total, while the totals still say where things stand.
	if len(accounts) == 0 {
		return
	}

	// Calculate the current balance across our current accounts
	balance.Total = func() float64 {
		total := 0.0
		for _, account := range accounts {
			total += account.Balance.Current
		}
		return total
	}()

	// Figure out the balance for last month by winding back transactions
	lastBalance := balance.Total
	for _, tx := range moved {
		lastBalance -= tx.Amount
	}

	if lastBalance != 0 {
		balance.Delta = (balance.Total - lastBalance) / math.Abs(lastBalance)
	}
	balance.PreviousTotal = lastBalance

	calculateIncomingAndOutgoing := func(transactions []models.Transaction) (incoming, outgoing float64) {
		for _, transaction := range transactions {
			if transaction.Amount > 0 {
				incoming += transaction.Amount
			} else {
				outgoing += transaction.Amount
			}
		}
		return
	}

	lastIn, lastOut := calculateIncomingAndOutgoing(last)
	currentIn, currentOut := calculateIncomingAndOutgoing(current)

	spend.Total = currentOut
	spend.PreviousTotal = lastOut
	if lastOut != 0 {
		// Use positive values for calculation to make it intuitive
		// An increase in spending is a positive delta
		spend.Delta = ((-currentOut) - (-lastOut)) / (-lastOut)
	}

	income.Total = currentIn
	if lastIn != 0 {
		income.Delta = (currentIn - lastIn) / lastIn
	}
	income.PreviousTotal = lastIn

	savings.Total = currentIn + currentOut
	lastSavings := lastIn + lastOut
	if lastSavings != 0 {
		// Last window's savings can be a loss. Dividing by its size, as the
		// balance does, keeps the sign saying which way things went: a loss
		// turned into savings is up, not down.
		savings.Delta = (savings.Total - lastSavings) / math.Abs(lastSavings)
	}
	savings.PreviousTotal = lastSavings

	return
}
func BuildTimeseriesData(monthlyTransactions map[string][]models.Transaction) TimeseriesData {

	if len(monthlyTransactions) == 0 {
		return TimeseriesData{}
	}

	// For every month, sum the spend
	timeseriesMap := make(map[string]int)
	sumSpend := func(transactions []models.Transaction) int {
		total := 0.0
		for _, tx := range transactions {
			// Only sum the spend
			if tx.Amount < 0 {
				total -= tx.Amount
			}
		}
		return int(total)
	}
	for month, transactions := range monthlyTransactions {
		timeseriesMap[month] = sumSpend(transactions)
	}

	// Sort the labels by date
	timeseriesLabels := slices.Collect(maps.Keys(timeseriesMap))
	sort.Slice(timeseriesLabels, func(i, j int) bool {
		id, _ := time.Parse("Jan 06", timeseriesLabels[i])
		jd, _ := time.Parse("Jan 06", timeseriesLabels[j])
		return id.Before(jd)
	})

	// Build an array of data based on the sorted labels
	timeseriesData := make([]int, len(timeseriesLabels))
	for i, label := range timeseriesLabels {
		timeseriesData[i] = timeseriesMap[label]
	}

	return TimeseriesData{timeseriesLabels, timeseriesData}
}
func BuildDoughnutData(transactions []models.Transaction) DoughnutData {

	if len(transactions) == 0 {
		return DoughnutData{}
	}

	totalSpend := 0.0
	categoryMap := map[string]float64{}
	for _, tx := range transactions {
		spent, ok := spendCategory(tx)
		if !ok {
			continue
		}
		category := spent.Label
		if _, ok := categoryMap[category]; !ok {
			categoryMap[category] = tx.Amount
		} else {
			categoryMap[category] += tx.Amount
		}
		totalSpend += tx.Amount
	}
	var categorySorting []struct {
		category string
		sum      float64
	}
	for k, v := range categoryMap {
		categorySorting = append(categorySorting, struct {
			category string
			sum      float64
		}{category: k, sum: v})
	}
	sort.Slice(categorySorting, func(i, j int) bool {
		return categorySorting[i].sum < categorySorting[j].sum
	})
	var categoryLabels []string
	var categoryData []int
	for _, category := range categorySorting {
		pct := category.sum / totalSpend * 100
		categoryLabels = append(categoryLabels, fmt.Sprintf("%s %.f%%", category.category, pct))
		categoryData = append(categoryData, int(pct))
	}

	return DoughnutData{categoryLabels, categoryData}
}

// BuildTopMerchants ranks merchants by what was spent with them in the current
// window, comparing each against the window before it. Totals are positive
// magnitudes, because a merchant list reads as "what I paid them".
func BuildTopMerchants(last, current []models.Transaction, n int) []models.MerchantTotal {

	if n <= 0 || len(current) == 0 {
		return nil
	}

	spendByMerchant := func(transactions []models.Transaction) map[string]float64 {
		totals := make(map[string]float64)
		for _, tx := range transactions {
			// Money coming back from a merchant is a refund, not a payment.
			// Sync names every transfer's merchant "Transfer", so even one
			// counted as spending is not a merchant.
			if tx.Merchant.Name == "" || tx.Amount >= 0 || tx.IsTransfer() {
				continue
			}
			totals[tx.Merchant.Name] += -tx.Amount
		}
		return totals
	}

	pastSpend := spendByMerchant(last)
	recentSpend := spendByMerchant(current)

	top := make([]models.MerchantTotal, 0, len(recentSpend))
	for merchant, total := range recentSpend {
		entry := models.MerchantTotal{Merchant: merchant, Total: total}
		// A merchant with no spend last window is new, which the template
		// distinguishes from unchanged by the zero PreviousTotal.
		if previous, ok := pastSpend[merchant]; ok && previous != 0 {
			entry.PreviousTotal = previous
			entry.Delta = (total - previous) / previous
		}
		top = append(top, entry)
	}

	// Highest spend first. The name breaks ties so that map iteration order
	// cannot reshuffle the list between renders.
	sort.Slice(top, func(i, j int) bool {
		if top[i].Total == top[j].Total {
			return top[i].Merchant < top[j].Merchant
		}
		return top[i].Total > top[j].Total
	})

	if len(top) > n {
		top = top[:n]
	}

	return top
}

func BuildFrequentMerchants(transactions []models.Transaction, n int) []models.MerchantFrequency {

	// Count all merchant transactions
	merchantCount := make(map[string]int)
	for _, tx := range transactions {
		merchantCount[tx.Merchant.Name]++
	}

	// Parse the counts into objects
	var results []models.MerchantFrequency
	for merchant, count := range merchantCount {
		results = append(results, models.MerchantFrequency{
			Merchant: merchant,
			Count:    count,
		})
	}

	// Sort the list by merchant total to find the ones with the most spend
	sort.Slice(results, func(i, j int) bool {
		return results[i].Count > results[j].Count
	})

	// Limit the results to n elements
	if len(results) < n {
		return results
	}

	return results[:n]
}

// dashboardMonthsStart is where the dashboard's six months begin: the first of
// the month five months back, so this month and the five before it are whole.
// Starting six months back to the day left the first bar holding only its
// last week.
func dashboardMonthsStart(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()).AddDate(0, -5, 0)
}

// Dashboard renders the home page: the headline figures, the category opened
// in its panel, and the charts and lists after. Choosing a category asks for
// the panel alone, which is all that is drawn.
func (app *Application) Dashboard(c *echo.Context) error {
	// The recurring payments were a view of this panel before they moved to
	// the transactions page.
	if c.QueryParam("view") == transactionsRecurring {
		return c.Redirect(http.StatusMovedPermanently, recurringPath)
	}
	insights, err := app.insightsData(c)
	if err != nil {
		return err
	}
	if c.Request().Header.Get("HX-Target") == insightsPanel {
		return c.Render(http.StatusOK, "insights.panel", insights)
	}
	data, err := app.dashboardData(c.Request().Context())
	if err != nil {
		app.Toast(c, "Error", "Could not load dashboard data.")
		return c.NoContent(http.StatusInternalServerError)
	}
	data.Insights = insights
	// The heads-up is worth having, but not worth losing the page over.
	if found, marks, err := app.readRecurring(c.Request().Context(), clock.Now()); err == nil {
		coming := BuildRecurringView(found, marks.Marks).ComingUp
		data.ComingUp = coming[:min(len(coming), dashboardComingUp)]
	}
	return c.Render(http.StatusOK, "dashboard", data)
}

// dashboardData gathers the home page's figures, charts and lists.
func (app *Application) dashboardData(ctx context.Context) (DashboardData, error) {
	now := clock.Now()

	// The spend highlights compare a year of months, so the dashboard reads
	// further back than the six months its own charts cover.
	accounts, accountErr := app.store.ReadAccounts(ctx)
	transactions, transactionErr := app.store.ReadTransactionsByDate(ctx, now.AddDate(0, -insightsHistory, 0), now)
	if err := cmp.Or(accountErr, transactionErr); err != nil {
		return DashboardData{}, err
	}
	// The balance is wound back over everything that moved it, before what
	// is not spending is dropped for the rest of the page.
	_, moved := FilterRecentTransactions(transactions, now)
	transactions = spendingOnly(transactions)

	// Transfers move money between the owner's own accounts, so counting them
	// as spend would double up every dollar that passes through.
	sixMonthsAgo := dashboardMonthsStart(now)
	var nonTransfer, lastSixMonths []models.Transaction
	for _, tx := range transactions {
		if tx.Type == "TRANSFER" {
			continue
		}
		nonTransfer = append(nonTransfer, tx)
		if !tx.Date.Before(sixMonthsAgo) {
			lastSixMonths = append(lastSixMonths, tx)
		}
	}

	monthlyTransactions := AggregateMonthlyTransactions(lastSixMonths, now.Location())
	pastTransactions, recentTransactions := FilterRecentTransactions(lastSixMonths, now)

	// Build cards based on differences between the last 30 days, and the 30 days prior to that
	balance, spend, income, savings := BuildCards(accounts, moved, pastTransactions, recentTransactions)

	return DashboardData{
		BalanceCard:     balance,
		SpendCard:       spend,
		IncomeCard:      income,
		SavingsCard:     savings,
		SpendTimeseries: BuildTimeseriesData(monthlyTransactions),
		SpendDoughnut:   BuildDoughnutData(lastSixMonths),
		TopMerchants:    BuildTopMerchants(pastTransactions, recentTransactions, 6),
		// Scoped to the same 30 days as the merchants beside it, so the two
		// lists describe the same period rather than silently differing.
		HighestOutgoingTransactions: BuildHighestOutgoingTransactions(recentTransactions, 6),
		SpendHighlights:             BuildSpendSummaries(nonTransfer, []string{"groceries", "fuel", "power"}, now),
		RecentSince:                 recentSince(now),
	}, nil
}
func (app *Application) _4XX(c *echo.Context) error {
	return c.Render(http.StatusOK, "4XX", nil)
}
