package application

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/TheQueenIsDead/budge/pkg/database/models"
	"github.com/TheQueenIsDead/budge/pkg/integrations/property"
	"go.opentelemetry.io/otel/trace"
)

// schedulerTick is how often the scheduler wakes to see whether anything is due.
//
// Jobs are not driven by a ticker each: due-ness is worked out from a persisted
// last-run time, so a restart does not reset a cadence and a machine that was
// asleep does not fire a backlog of missed runs when it wakes.
const schedulerTick = time.Minute

// SourceSchedule names notifications raised by the scheduler itself, as opposed
// to the job it was running.
const SourceSchedule = "Scheduled sync"

// scheduler runs the jobs the owner has switched on. It holds no state beyond
// its own lifetime: what is enabled and when it last ran live in the store, so
// the schedule survives a restart.
type scheduler struct {
	app *Application

	// running serialises the jobs. A manual sync and a scheduled one hitting the
	// same buckets at once is not worth the risk, and a slow run should delay the
	// next rather than overlap it.
	running sync.Mutex

	cancel context.CancelFunc
	done   chan struct{}
}

func newScheduler(app *Application) *scheduler {
	return &scheduler{app: app}
}

// start begins the loop. It returns immediately.
func (s *scheduler) start() {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.done = make(chan struct{})

	go func() {
		defer close(s.done)

		ticker := time.NewTicker(schedulerTick)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.runDueSafely(ctx)
			}
		}
	}()
}

// runDueSafely is runDue, with a panic logged rather than ending the loop, or
// the process with it. The next tick tries again.
func (s *scheduler) runDueSafely(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			slog.ErrorContext(ctx, "scheduled job panicked", "panic", r, "stack", string(debug.Stack()))
		}
	}()
	s.runDue(ctx)
}

// stop ends the loop, cancelling a job in flight, and waits for it to
// return. It does not wait for the job to finish its work: a cancelled sync
// gives up reading from Akahu, and as a sync writes everything in one commit
// at the end, it either lands whole or not at all, never half written.
func (s *scheduler) stop() {
	if s.cancel == nil {
		return
	}
	s.cancel()
	<-s.done
}

// runDue runs whichever jobs are due. Each reads the schedule fresh, so toggling
// something off takes effect at the next tick rather than at the next restart.
func (s *scheduler) runDue(ctx context.Context) {
	s.running.Lock()
	defer s.running.Unlock()

	schedule, err := s.app.store.GetScheduleSettings(ctx)
	if err != nil {
		slog.Error("scheduler could not read its settings", "error", err)
		return
	}

	now := time.Now()

	if schedule.AkahuEnabled && models.Due(schedule.AkahuLastRun, schedule.AkahuEvery().Every, now) {
		s.runAkahu(ctx)
	}

	// Re-read: the Akahu run above has written to the same record.
	if schedule, err = s.app.store.GetScheduleSettings(ctx); err != nil {
		slog.Error("scheduler could not read its settings", "error", err)
		return
	}

	if schedule.AssetsEnabled && models.Due(schedule.AssetsLastRun, schedule.AssetsEvery().Every, now) {
		s.runAssets(ctx)
	}
}

// markRun records that a job has run, whether or not it succeeded. A job that
// fails every time should still back off to its cadence rather than retry on
// every tick.
func (s *scheduler) markRun(ctx context.Context, job string, at time.Time) {
	schedule, err := s.app.store.GetScheduleSettings(ctx)
	if err != nil {
		slog.Error("scheduler could not record a run", "error", err)
		return
	}
	switch job {
	case "akahu":
		schedule.AkahuLastRun = at
	case "assets":
		schedule.AssetsLastRun = at
	}
	if err := s.app.store.SaveScheduleSettings(ctx, schedule); err != nil {
		slog.Error("scheduler could not record a run", "error", err)
	}
}

// runAkahu pulls accounts and transactions. Success is silent: a notification
// every hour saying nothing happened would bury the one that matters.
func (s *scheduler) runAkahu(ctx context.Context) {
	ctx, span := tracer().Start(ctx, "scheduled akahu sync", trace.WithNewRoot())
	defer span.End()
	defer s.markRun(ctx, "akahu", time.Now())

	settings, err := s.app.store.GetAkahuSettings(ctx)
	if err != nil {
		s.app.NotifyFailure(ctx, models.NotificationError, SourceAkahuSync,
			"Scheduled sync could not start", "Akahu settings could not be read.")
		return
	}
	if err := settings.Validate(); err != nil {
		s.app.NotifyFailure(ctx, models.NotificationError, SourceAkahuSync,
			"Scheduled sync skipped", "Akahu is not configured: "+err.Error())
		return
	}

	// A sync already running, most likely started from the settings page,
	// covers this one.
	if !s.app.akahuSync.begin() {
		return
	}
	if err := s.app.runAkahuSync(ctx, false); err != nil {
		s.app.NotifyFailure(ctx, models.NotificationError, SourceAkahuSync,
			"Scheduled sync failed", err.Error())
	}
}

// The asset job's failures, named once: recovering from one has to name it
// again, and a title that drifted between the two would never resolve.
const assetsUnreadable = "Estimate refresh failed"

func noEstimateFor(asset models.Asset) string { return "No estimate for " + asset.Name }

func unrecordedEstimateFor(asset models.Asset) string {
	return "Could not record an estimate for " + asset.Name
}

// runAssets refreshes every asset that has a valuation source, and reports the
// ones whose value moved. A property estimate that has not changed is not news.
func (s *scheduler) runAssets(ctx context.Context) {
	ctx, span := tracer().Start(ctx, "scheduled asset estimates", trace.WithNewRoot())
	defer span.End()
	defer s.markRun(ctx, "assets", time.Now())

	assets, err := s.app.store.ReadAssets(ctx)
	if err != nil {
		s.app.NotifyFailure(ctx, models.NotificationError, SourceAssetEstimates,
			assetsUnreadable, "Assets could not be read.")
		return
	}
	s.app.Recovered(ctx, SourceAssetEstimates, assetsUnreadable)

	client := property.New()
	for _, asset := range assets {
		if !asset.Trackable() {
			continue
		}
		select {
		case <-ctx.Done():
			return
		default:
		}
		s.refreshAsset(ctx, client, asset)
	}
}

// refreshAsset fetches one asset's estimate and records it, reporting a move.
func (s *scheduler) refreshAsset(ctx context.Context, client *property.Client, asset models.Asset) {
	// Captured before the write: recording the new figure would otherwise become
	// the thing it is compared against.
	previous := asset.CurrentValue()
	hadValuation := len(asset.Valuations) > 0

	result := client.Estimate(ctx, asset.HomesPropertyID)
	if len(result.Estimates) == 0 {
		s.app.NotifyFailure(ctx, models.NotificationWarning, SourceAssetEstimates,
			noEstimateFor(asset),
			"No source answered. Nothing was recorded.")
		return
	}

	sources := make([]string, 0, len(result.Estimates))
	for _, estimate := range result.Estimates {
		sources = append(sources, fmt.Sprintf("%s %s", estimate.Source, formatShort(estimate.Value)))
	}

	valuation := models.AssetValuation{
		ID:    newID(),
		Date:  time.Now(),
		Value: result.Average,
		Note:  joinSources(sources),
	}
	if err := s.app.store.AddAssetValuation(ctx, asset.Id, valuation); err != nil {
		s.app.NotifyFailure(ctx, models.NotificationError, SourceAssetEstimates,
			unrecordedEstimateFor(asset), err.Error())
		return
	}
	s.app.Recovered(ctx, SourceAssetEstimates, noEstimateFor(asset), unrecordedEstimateFor(asset))

	// The first estimate has nothing to have moved from, so it is recorded
	// quietly rather than announced as a change.
	if !hadValuation || result.Average == previous {
		return
	}

	s.app.Notify(ctx, models.NotificationInfo, SourceAssetEstimates,
		asset.Name+" has been revalued",
		describeMove(previous, result.Average, sources))
}

// joinSources reads the sources back as one line.
func joinSources(sources []string) string {
	return strings.Join(sources, " · ")
}

// describeMove says what changed and by how much, in the direction an owner
// thinks about it: up is a gain.
func describeMove(from, to float64, sources []string) string {
	direction := "up"
	if to < from {
		direction = "down"
	}

	message := fmt.Sprintf("%s to %s, %s %s from %s",
		joinSources(sources),
		formatShort(to),
		direction,
		formatShort(math.Abs(to-from)),
		formatShort(from),
	)
	return message
}
