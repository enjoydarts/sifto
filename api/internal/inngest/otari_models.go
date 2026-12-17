package inngest

import (
	"context"

	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/inngest/inngestgo"
	"github.com/jackc/pgx/v5/pgxpool"
)

func syncOtariModelsFn(client inngestgo.Client, db *pgxpool.Pool, email *service.ResendClient, push *service.OneSignalClient) (inngestgo.ServableFunction, error) {
	models := service.NewOtariModelSyncService(
		repository.NewUserSettingsRepo(db), repository.NewOtariModelRepo(db), repository.NewUserRepo(db),
		service.NewSecretCipher(), push, email,
	)
	opts, err := functionOptsWithStepConcurrency(
		inngestgo.FunctionOpts{ID: "sync-otari-models", Name: "Sync Otari.ai Models"},
		[]inngestgo.ConfigStepConcurrency{{Limit: 1}},
	)
	if err != nil {
		return nil, err
	}
	return inngestgo.CreateFunction(client, opts, inngestgo.CronTrigger("20 */6 * * *"),
		func(ctx context.Context, input inngestgo.Input[any]) (any, error) {
			return models.SyncAll(ctx)
		},
	)
}
