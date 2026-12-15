package inngest

import (
	"context"
	"time"

	"github.com/enjoydarts/sifto/api/internal/evaluationlab"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/enjoydarts/sifto/api/internal/timeutil"
	"github.com/inngest/inngestgo"
	"github.com/jackc/pgx/v5/pgxpool"
)

func queueEvaluationLabDailyFn(client inngestgo.Client, db *pgxpool.Pool) (inngestgo.ServableFunction, error) {
	store := evaluationlab.Store{DB: db}
	return inngestgo.CreateFunction(client,
		inngestgo.FunctionOpts{ID: "queue-evaluation-lab-daily", Name: "Queue Evaluation Lab Daily"},
		inngestgo.CronTrigger("TZ=Asia/Tokyo 0 3 * * *"),
		func(ctx context.Context, input inngestgo.Input[any]) (any, error) {
			at := timeutil.NowJST()
			if input.Event.Timestamp > 0 {
				at = time.UnixMilli(input.Event.Timestamp).In(at.Location())
			}
			queued, err := store.QueueDaily(ctx, at.Format(time.DateOnly))
			return map[string]any{"queued_schedules": queued}, err
		},
	)
}

func processEvaluationLabQueueFn(client inngestgo.Client, db *pgxpool.Pool, keys *service.UserKeyProvider) (inngestgo.ServableFunction, error) {
	store := evaluationlab.Store{DB: db}
	evaluator := service.NewEvalLabAdapter(keys)
	return inngestgo.CreateFunction(client,
		inngestgo.FunctionOpts{ID: "process-evaluation-lab-queue", Name: "Process Evaluation Lab Queue"},
		inngestgo.CronTrigger("* * * * *"),
		func(ctx context.Context, _ inngestgo.Input[any]) (any, error) {
			selected, err := store.ProcessQueue(ctx, evaluator)
			return map[string]any{"selected_cases": selected}, err
		},
	)
}
