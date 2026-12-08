package penalties

import (
	"context"
	"log/slog"
	"time"
)

// StartNightlyScheduler launches the background nightly penalty evaluation loop in Africa/Addis_Ababa.
// Every execution is idempotent so overlapping restarts or retries never duplicate adjustments.
func StartNightlyScheduler(ctx context.Context, svc *Service, logger *slog.Logger) {
	if svc == nil {
		return
	}
	loc, err := time.LoadLocation("Africa/Addis_Ababa")
	if err != nil {
		loc = time.FixedZone("EAT", 3*3600)
	}

	go func() {
		for {
			now := svc.nowFn().In(loc)
			nextRun := time.Date(now.Year(), now.Month(), now.Day(), 0, 5, 0, 0, loc)
			if !nextRun.After(now) {
				nextRun = nextRun.AddDate(0, 0, 1)
			}
			wait := nextRun.Sub(now)
			if wait < time.Second {
				wait = time.Second
			}
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
				results, err := svc.RunPenaltyJob(runCtx)
				cancel()
				if logger != nil {
					if err != nil {
						logger.Error("nightly_penalty_job_failed", "error", err)
					} else {
						logger.Info("nightly_penalty_job_completed", "org_count", len(results))
					}
				}
			}
		}
	}()
}
