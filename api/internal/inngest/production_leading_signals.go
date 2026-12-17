package inngest

import (
	"context"
	"log"
	"time"

	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/timeutil"
	"github.com/inngest/inngestgo"
	"github.com/jackc/pgx/v5/pgxpool"
)

func aggregateProductionLeadingSignalsFn(client inngestgo.Client, db *pgxpool.Pool) (inngestgo.ServableFunction, error) {
	repo := repository.NewEvaluationLabProductionRepo(db)
	observations := repository.NewEvalLabJobObservationRepo(db)
	return inngestgo.CreateFunction(client,
		inngestgo.FunctionOpts{ID: "aggregate-production-leading-signals", Name: "Aggregate Production Leading Signals"},
		// 18:00 UTC is 03:00 the following day in the reporting timezone Asia/Tokyo.
		inngestgo.CronTrigger("0 18 * * *"),
		func(ctx context.Context, input inngestgo.Input[any]) (any, error) {
			defer observations.Prune(ctx)
			users, err := repo.ListEnabledUsers(ctx)
			if err != nil {
				return nil, err
			}
			at := timeutil.NowJST()
			if input.Event.Timestamp > 0 {
				at = time.UnixMilli(input.Event.Timestamp).In(at.Location())
			}
			day := at.AddDate(0, 0, -1)
			invocation := evalLabJobInvocation(input.InputCtx, "aggregate-production-leading-signals", "run", input.Event.Timestamp, 24*time.Hour)
			failed := 0
			for _, userID := range users {
				finish := observations.Start(ctx, userID, invocation, 3)
				var codes []string
				succeeded := 0
				if err := repo.BackfillSignalsAsOf(ctx, userID, day.AddDate(0, 0, -2), day, at); err != nil {
					failed++
					codes = append(codes, "signal_backfill_failed")
					log.Printf("aggregate production signals user=%s day=%s: %v", userID, day.Format("2006-01-02"), err)
				} else {
					succeeded++
					if err := repo.DetectChangesAsOf(ctx, userID, day, at); err != nil {
						failed++
						codes = append(codes, "change_detection_failed")
						log.Printf("detect production changes user=%s day=%s: %v", userID, day.Format("2006-01-02"), err)
					} else {
						succeeded++
					}
				}
				// Article cohorts mature 24 hours after their day ends.
				matureDay := day.AddDate(0, 0, -1)
				if err := repo.EvaluateArticleTaskCostAlerts(ctx, userID, matureDay.AddDate(0, 0, -2), matureDay, at); err != nil {
					failed++
					codes = append(codes, "article_cost_failed")
					log.Printf("detect article task changes user=%s day=%s: %v", userID, matureDay.Format("2006-01-02"), err)
				} else {
					succeeded++
				}
				finishAggregateObservation(finish, succeeded, codes)
			}
			log.Printf("aggregated production evaluation signals day=%s users=%d failed=%d", day.Format("2006-01-02"), len(users), failed)
			return map[string]any{"status": "completed", "local_date": day.Format("2006-01-02"), "timezone": "Asia/Tokyo", "users": len(users), "failed": failed, "aggregated_at": time.Now().UTC()}, nil
		},
	)
}

func finishAggregateObservation(finish func(string, int, int, int, ...string), succeeded int, codes []string) {
	status := "succeeded"
	if len(codes) > 0 {
		if succeeded > 0 {
			status = "partial"
		} else {
			status = "failed"
		}
	}
	finish(status, succeeded+len(codes), succeeded, len(codes), codes...)
}
