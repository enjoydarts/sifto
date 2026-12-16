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
	return inngestgo.CreateFunction(client,
		inngestgo.FunctionOpts{ID: "aggregate-production-leading-signals", Name: "Aggregate Production Leading Signals"},
		// 18:00 UTC is 03:00 the following day in the reporting timezone Asia/Tokyo.
		inngestgo.CronTrigger("0 18 * * *"),
		func(ctx context.Context, input inngestgo.Input[any]) (any, error) {
			users, err := repo.ListEnabledUsers(ctx)
			if err != nil {
				return nil, err
			}
			at := timeutil.NowJST()
			if input.Event.Timestamp > 0 {
				at = time.UnixMilli(input.Event.Timestamp).In(at.Location())
			}
			day := at.AddDate(0, 0, -1)
			failed := 0
			for _, userID := range users {
				if err := repo.BackfillSignalsAsOf(ctx, userID, day.AddDate(0, 0, -2), day, at); err != nil {
					failed++
					log.Printf("aggregate production signals user=%s day=%s: %v", userID, day.Format("2006-01-02"), err)
				} else if err := repo.DetectChangesAsOf(ctx, userID, day, at); err != nil {
					failed++
					log.Printf("detect production changes user=%s day=%s: %v", userID, day.Format("2006-01-02"), err)
				}
				// Article cohorts mature 24 hours after their day ends.
				matureDay := day.AddDate(0, 0, -1)
				if err := repo.EvaluateArticleTaskCostAlerts(ctx, userID, matureDay.AddDate(0, 0, -2), matureDay, at); err != nil {
					failed++
					log.Printf("detect article task changes user=%s day=%s: %v", userID, matureDay.Format("2006-01-02"), err)
				}
			}
			log.Printf("aggregated production evaluation signals day=%s users=%d failed=%d", day.Format("2006-01-02"), len(users), failed)
			return map[string]any{"status": "completed", "local_date": day.Format("2006-01-02"), "timezone": "Asia/Tokyo", "users": len(users), "failed": failed, "aggregated_at": time.Now().UTC()}, nil
		},
	)
}
