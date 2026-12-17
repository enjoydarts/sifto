package inngest

import (
	"context"
	"time"

	"github.com/enjoydarts/sifto/api/internal/evaluationlab"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/enjoydarts/sifto/api/internal/timeutil"
	"github.com/inngest/inngestgo"
	"github.com/jackc/pgx/v5/pgxpool"
)

func queueEvaluationLabDailyFn(client inngestgo.Client, db *pgxpool.Pool) (inngestgo.ServableFunction, error) {
	store := evaluationlab.Store{DB: db}
	observations := repository.NewEvalLabJobObservationRepo(db)
	return inngestgo.CreateFunction(client,
		inngestgo.FunctionOpts{ID: "queue-evaluation-lab-daily", Name: "Queue Evaluation Lab Daily"},
		inngestgo.CronTrigger("TZ=Asia/Tokyo 0 3 * * *"),
		func(ctx context.Context, input inngestgo.Input[any]) (any, error) {
			at := timeutil.NowJST()
			if input.Event.Timestamp > 0 {
				at = time.UnixMilli(input.Event.Timestamp).In(at.Location())
			}
			invocation := evalLabJobInvocation(input.InputCtx, "queue-evaluation-lab-daily", "run", input.Event.Timestamp, 24*time.Hour)
			queued, err := store.QueueDailyObserved(ctx, at.Format(time.DateOnly), func(ctx context.Context, userID string, planned int) func(string, int, int, int, ...string) {
				return observations.Start(ctx, userID, invocation, planned)
			})
			return map[string]any{"queued_schedules": queued}, err
		},
	)
}

func processEvaluationLabQueueFn(client inngestgo.Client, db *pgxpool.Pool, keys *service.UserKeyProvider) (inngestgo.ServableFunction, error) {
	store := evaluationlab.Store{DB: db}
	observations := repository.NewEvalLabJobObservationRepo(db)
	evaluator := service.NewEvalLabAdapter(keys)
	return inngestgo.CreateFunction(client,
		inngestgo.FunctionOpts{ID: "process-evaluation-lab-queue", Name: "Process Evaluation Lab Queue"},
		inngestgo.CronTrigger("* * * * *"),
		func(ctx context.Context, input inngestgo.Input[any]) (any, error) {
			invocation := evalLabJobInvocation(input.InputCtx, "process-evaluation-lab-queue", "cases", input.Event.Timestamp, time.Minute)
			observedWork := false
			observe := func(segment string) evaluationlab.JobObserver {
				job := invocation
				job.Segment = segment
				return func(ctx context.Context, userID string, planned int) func(string, int, int, int, ...string) {
					observedWork = true
					return observations.Start(ctx, userID, job, planned)
				}
			}
			selected, err := store.ProcessQueueObserved(ctx, evaluator, observe("cases"), observe("expired_cases"))
			if selected == 0 && err == nil && !observedWork {
				observations.ObserveIdle(ctx, invocation)
			}
			return map[string]any{"selected_cases": selected}, err
		},
	)
}
