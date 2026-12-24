package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/enjoydarts/sifto/api/internal/evaluationlab"
	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type evalEndpoint func(user string, r *http.Request) (any, error)

func serveEval(fn evalEndpoint) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
		out, err := fn(middleware.GetUserID(r), r)
		if err == nil {
			writeJSON(w, out)
			return
		}
		var dbErr *pgconn.PgError
		switch {
		case errors.Is(err, evaluationlab.ErrInvalid), errors.Is(err, repository.ErrReviewWorkloadBaselineInvalid):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case errors.Is(err, evaluationlab.ErrConflict), errors.Is(err, repository.ErrJevShadowConflict), errors.Is(err, repository.ErrProductionPairBaselineConflict):
			http.Error(w, err.Error(), http.StatusConflict)
		case errors.Is(err, pgx.ErrNoRows):
			http.Error(w, "not found", http.StatusNotFound)
		case errors.As(err, &dbErr) && (dbErr.Code == "22P02" || dbErr.Code == "22007"):
			http.Error(w, "invalid identifier or date", http.StatusBadRequest)
		case dbErr != nil && (dbErr.Code == "23505" || dbErr.Code == "23514"):
			http.Error(w, "duplicate record or incompatible state", http.StatusConflict)
		default:
			log.Printf("evaluation lab endpoint %s: %T", r.URL.Path, err)
			http.Error(w, "evaluation lab operation failed", http.StatusInternalServerError)
		}
	}
}

func evalBody[T any](r *http.Request) (T, error) {
	var in T
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return in, evaluationlab.ErrInvalid
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return in, evaluationlab.ErrInvalid
	}
	return in, nil
}

func evalWrite[T any, U any](fn func(context.Context, string, T) (U, error)) http.HandlerFunc {
	return serveEval(func(user string, r *http.Request) (any, error) {
		in, err := evalBody[T](r)
		if err != nil {
			return nil, err
		}
		return fn(r.Context(), user, in)
	})
}

func evalRead[T any](fn func(context.Context, string) (T, error)) http.HandlerFunc {
	return serveEval(func(user string, r *http.Request) (any, error) { return fn(r.Context(), user) })
}

var evalJST = time.FixedZone("Asia/Tokyo", 9*3600)

func evalLimit(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if n <= 0 {
		return 100
	}
	return min(n, 200)
}

func evalOffset(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	return max(0, min(n, 10000))
}

func evalDates(r *http.Request) (time.Time, time.Time, error) {
	today := time.Now().In(evalJST)
	until := today.AddDate(0, 0, -1)
	since := today.AddDate(0, 0, -30)
	for key, out := range map[string]*time.Time{"start_date": &since, "end_date": &until} {
		if value := r.URL.Query().Get(key); value != "" {
			date, err := time.ParseInLocation(time.DateOnly, value, evalJST)
			if err != nil {
				return since, until, evaluationlab.ErrInvalid
			}
			*out = date
		}
	}
	if since.After(until) || until.Sub(since) > 366*24*time.Hour {
		return since, until, evaluationlab.ErrInvalid
	}
	return since, until, nil
}

func evalAnalyticsDates(r *http.Request, startName, endName string) (time.Time, time.Time, error) {
	query := r.URL.Query()
	startRaw, endRaw := query.Get(startName), query.Get(endName)
	if startRaw == "" && startName == "start_date" {
		startRaw = query.Get("since")
	}
	if endRaw == "" && endName == "end_date" {
		endRaw = query.Get("until")
	}
	today := time.Now().In(evalJST)
	end := today.AddDate(0, 0, -1)
	start := end.AddDate(0, 0, -29)
	var err error
	if startRaw != "" {
		start, err = time.ParseInLocation(time.DateOnly, startRaw, evalJST)
		if err != nil {
			return start, end, evaluationlab.ErrInvalid
		}
	}
	if endRaw != "" {
		end, err = time.ParseInLocation(time.DateOnly, endRaw, evalJST)
		if err != nil {
			return start, end, evaluationlab.ErrInvalid
		}
	}
	if start.After(end) || end.Sub(start) > 366*24*time.Hour || end.Format(time.DateOnly) > today.Format(time.DateOnly) {
		return start, end, evaluationlab.ErrInvalid
	}
	return start, end, nil
}

func evalAnalyticsPeriod(r *http.Request, sinceKey, untilKey string) (time.Time, time.Time, error) {
	query := r.URL.Query()
	return evalAnalyticsRange(query.Get(sinceKey), query.Get(untilKey))
}

func evalAnalyticsRange(sinceRaw, untilRaw string) (time.Time, time.Time, error) {
	if sinceRaw == "" || untilRaw == "" {
		return time.Time{}, time.Time{}, evaluationlab.ErrInvalid
	}
	since, err := time.ParseInLocation(time.DateOnly, sinceRaw, evalJST)
	if err != nil {
		return time.Time{}, time.Time{}, evaluationlab.ErrInvalid
	}
	until, err := time.ParseInLocation(time.DateOnly, untilRaw, evalJST)
	if err != nil || since.After(until) || until.Sub(since) > 366*24*time.Hour || until.Format(time.DateOnly) > time.Now().In(evalJST).Format(time.DateOnly) {
		return time.Time{}, time.Time{}, evaluationlab.ErrInvalid
	}
	return since, until, nil
}

func RegisterEvalLabRoutes(r chi.Router, store evaluationlab.Store, production *repository.EvaluationLabProductionRepo,
	users adminUserStore, auth *service.PromptAdminAuthService) {
	allowed := func(r *http.Request) bool {
		return canRunAdminOperation(r, users, auth)
	}
	r.Route("/admin/eval-lab", func(r chi.Router) {
		r.Get("/capabilities", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, evaluationlab.Document{"can_manage_eval_lab": allowed(r)})
		})
		r.Group(func(r chi.Router) {
			r.Use(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if !allowed(r) {
						http.Error(w, "forbidden", http.StatusForbidden)
						return
					}
					next.ServeHTTP(w, r)
				})
			})
			registerEvalDatasetRoutes(r, store)
			registerEvalRunRoutes(r, store)
			registerEvalProductionRoutes(r, store, production)
			registerEvalLabAlertNotificationRoutes(r, repository.NewEvalLabAlertDeliveryRepo(store.DB))
			registerJevUpgradeShadowRoutes(r, repository.NewJevShadowRepo(store.DB))
			r.Get("/budget", serveEval(func(user string, r *http.Request) (any, error) {
				window := evalLabScreenAuditWindow(time.Now())
				budget, err := repository.NewEvalLabAuditHealthRepo(store.DB).AuditBudget(r.Context(), user, window)
				if err != nil {
					return nil, err
				}
				return struct {
					evalLabAuditMeta
					repository.EvalLabAuditBudgetSnapshot
				}{auditMeta(window), budget}, nil
			}))
			r.Get("/overview", serveEval(func(user string, r *http.Request) (any, error) {
				ctx := r.Context()
				schedule, err := store.Schedule(ctx, user)
				if err != nil {
					return nil, err
				}
				runs, err := store.Runs(ctx, user, evaluationlab.RunFilter{Limit: 20})
				if err != nil {
					return nil, err
				}
				var last, next any
				if len(runs) > 0 {
					last = runs[0]
				}
				now := time.Now().In(evalJST)
				if schedule.Enabled {
					at := time.Date(now.Year(), now.Month(), now.Day(), 3, 0, 0, 0, evalJST)
					if !at.After(now) {
						at = at.AddDate(0, 0, 1)
					}
					next = at
				}
				return evaluationlab.Document{"schedule": schedule, "last_run": last, "next_run_at": next, "runs": runs}, nil
			}))
			r.Get("/golden-series", evalRead(store.GoldenSeries))
			r.Post("/golden-series/{id}/transition", serveEval(func(user string, r *http.Request) (any, error) {
				in, err := evalBody[evaluationlab.GoldenSeriesTransitionInput](r)
				if err != nil {
					return nil, err
				}
				return store.TransitionGoldenSeries(r.Context(), user, chi.URLParam(r, "id"), in)
			}))
			r.Post("/golden-series/{id}/restore", serveEval(func(user string, r *http.Request) (any, error) {
				in, err := evalBody[struct {
					Reason string `json:"reason"`
				}](r)
				if err != nil {
					return nil, err
				}
				return store.RestoreGoldenSeries(r.Context(), user, chi.URLParam(r, "id"), in.Reason)
			}))
			r.Post("/datasets/{id}/rolling", serveEval(func(user string, r *http.Request) (any, error) {
				in, err := evalBody[struct {
					AsOf string `json:"as_of"`
					Seed string `json:"seed"`
				}](r)
				if err != nil {
					return nil, err
				}
				return store.CreateRollingVersion(r.Context(), user, chi.URLParam(r, "id"), in.AsOf, in.Seed)
			}))
			r.Get("/rolling-versions", serveEval(func(user string, r *http.Request) (any, error) {
				return store.RollingVersions(r.Context(), user, r.URL.Query().Get("dataset_id"))
			}))
		})
	})
}

func registerJevUpgradeShadowRoutes(r chi.Router, repo *repository.JevShadowRepo) {
	r.Get("/jev-upgrade-shadow", serveEval(func(user string, r *http.Request) (any, error) {
		return repo.Report(r.Context(), user, time.Now())
	}))
	r.Post("/jev-upgrade-shadow/start", serveEval(func(user string, r *http.Request) (any, error) {
		in, err := evalBody[struct {
			ReferenceRunID string `json:"reference_run_id"`
			CandidateRunID string `json:"candidate_run_id"`
		}](r)
		if err != nil || in.ReferenceRunID == "" || in.CandidateRunID == "" {
			return nil, evaluationlab.ErrInvalid
		}
		now := time.Now()
		if _, err := repo.Start(r.Context(), user, in.ReferenceRunID, in.CandidateRunID, now); err != nil {
			return nil, err
		}
		return repo.Report(r.Context(), user, now)
	}))
	r.Post("/jev-upgrade-shadow/stop", serveEval(func(user string, r *http.Request) (any, error) {
		now := time.Now()
		if err := repo.Stop(r.Context(), user, now); err != nil {
			return nil, err
		}
		return repo.Report(r.Context(), user, now)
	}))
}

func registerEvalLabAlertNotificationRoutes(r chi.Router, repo *repository.EvalLabAlertDeliveryRepo) {
	r.Get("/alert-delivery-summary", serveEval(func(user string, r *http.Request) (any, error) {
		window := evalLabScreenAuditWindow(time.Now())
		report, err := repo.AuditDeliveries(r.Context(), user, repository.EvalLabAuditDeliveryFilter{Window: window, Limit: 1})
		if err != nil {
			return nil, err
		}
		return struct {
			evalLabAuditMeta
			Summary repository.EvalLabAuditDeliverySummary `json:"summary"`
		}{auditMeta(window), report.Summary}, nil
	}))
	r.Get("/alert-channels", evalRead(func(ctx context.Context, user string) (repository.EvalLabAlertChannelSettings, error) {
		return repo.GetEvalLabAlertChannelSettings(ctx, user)
	}))
	r.Patch("/alert-channels", evalWrite(func(ctx context.Context, user string, in struct {
		Channel string `json:"channel"`
		Enabled *bool  `json:"enabled"`
	}) (repository.EvalLabAlertChannelSettings, error) {
		if (in.Channel != "email" && in.Channel != "push") || in.Enabled == nil {
			return repository.EvalLabAlertChannelSettings{}, evaluationlab.ErrInvalid
		}
		return repo.SetEvalLabAlertChannel(ctx, user, in.Channel, *in.Enabled)
	}))
	r.Get("/alert-deliveries", serveEval(func(user string, r *http.Request) (any, error) {
		rows, err := repo.ListEvalLabAlertDeliveries(r.Context(), user, evalLimit(r))
		if err != nil {
			return nil, err
		}
		out := make([]evalLabAlertDeliveryView, 0, len(rows))
		for _, row := range rows {
			out = append(out, evalLabAlertDeliveryView{Scope: row.Scope, AlertID: row.AlertID, Channel: row.Channel,
				Status: row.Status, FailureCode: row.FailureCode, AttemptCount: row.AttemptCount, AcceptedAt: row.AcceptedAt,
				LastFailureCode: row.LastFailureCode, TerminalReason: row.TerminalReason, FirstFailureAt: row.FirstFailureAt,
				LastFailureAt: row.LastFailureAt, Retryable: row.Retryable, FailureStage: row.FailureStage, ProviderHTTPStatus: row.ProviderHTTPStatus})
		}
		return out, nil
	}))
}

type evalLabAlertDeliveryView struct {
	Scope              string     `json:"scope"`
	AlertID            string     `json:"alert_id"`
	Channel            string     `json:"channel"`
	Status             string     `json:"status"`
	FailureCode        *string    `json:"failure_code,omitempty"`
	AttemptCount       int        `json:"attempt_count"`
	AcceptedAt         *time.Time `json:"accepted_at,omitempty"`
	LastFailureCode    *string    `json:"last_failure_code"`
	TerminalReason     *string    `json:"terminal_reason"`
	FirstFailureAt     *time.Time `json:"first_failure_at"`
	LastFailureAt      *time.Time `json:"last_failure_at"`
	Retryable          *bool      `json:"retryable"`
	FailureStage       *string    `json:"failure_stage"`
	ProviderHTTPStatus *int       `json:"provider_http_status"`
}

// The dashboard uses the same JST half-open date range as the auditor, with
// today's partial activity included in the 30-day reporting window.
func evalLabScreenAuditWindow(now time.Time) repository.EvalLabAuditWindow {
	now = now.In(evalJST)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, evalJST)
	return repository.EvalLabAuditWindow{From: today.AddDate(0, 0, -29), Until: today.AddDate(0, 0, 1), AsOf: now}
}

func registerEvalDatasetRoutes(r chi.Router, store evaluationlab.Store) {
	r.Get("/datasets", evalRead(store.Datasets))
	r.Post("/datasets", evalWrite(store.CreateDataset))
	r.Get("/datasets/{id}/versions", serveEval(func(user string, r *http.Request) (any, error) {
		return store.Versions(r.Context(), user, chi.URLParam(r, "id"))
	}))
	r.Post("/datasets/{id}/versions", serveEval(func(user string, r *http.Request) (any, error) {
		in, err := evalBody[struct {
			Copy string `json:"copy_from_version_id"`
		}](r)
		if err != nil {
			return nil, err
		}
		return store.CreateVersion(r.Context(), user, chi.URLParam(r, "id"), in.Copy)
	}))
	items := func(user string, r *http.Request) (any, error) {
		return store.Items(r.Context(), user, chi.URLParam(r, "id"))
	}
	r.Get("/versions/{id}/items", serveEval(items))
	r.Get("/versions/{id}/export", serveEval(func(user string, r *http.Request) (any, error) {
		out, err := store.Items(r.Context(), user, chi.URLParam(r, "id"))
		if err != nil {
			return nil, err
		}
		for _, item := range out {
			for _, key := range []string{"id", "dataset_version_id", "input_hash", "reviewed_by", "reviewed_at"} {
				delete(item, key)
			}
			item["review_status"] = "draft"
		}
		return evaluationlab.Document{"items": out}, nil
	}))
	writeItem := serveEval(func(user string, r *http.Request) (any, error) {
		in, err := evalBody[evaluationlab.ItemInput](r)
		if err != nil {
			return nil, err
		}
		out, err := store.WriteItems(r.Context(), user, chi.URLParam(r, "id"), chi.URLParam(r, "itemID"), []evaluationlab.ItemInput{in}, false)
		if err != nil {
			return nil, err
		}
		return out[0], nil
	})
	r.Post("/versions/{id}/items", writeItem)
	r.Patch("/versions/{id}/items/{itemID}", writeItem)
	r.Post("/items/{id}/approve", serveEval(func(user string, r *http.Request) (any, error) {
		return store.Approve(r.Context(), user, chi.URLParam(r, "id"))
	}))
	for action, state := range map[string]string{"publish": "published", "archive": "archived"} {
		r.Post("/versions/{id}/"+action, serveEval(func(user string, r *http.Request) (any, error) {
			return store.SetVersionStatus(r.Context(), user, chi.URLParam(r, "id"), state)
		}))
	}
	r.Post("/versions/{id}/import-article", serveEval(func(user string, r *http.Request) (any, error) {
		in, err := evalBody[struct {
			Article string                  `json:"article_id"`
			Case    evaluationlab.ItemInput `json:"case"`
			Preview bool                    `json:"preview"`
		}](r)
		if err != nil {
			return nil, err
		}
		if in.Article == "" {
			return nil, evaluationlab.ErrInvalid
		}
		return store.ImportArticle(r.Context(), user, chi.URLParam(r, "id"), in.Article, in.Case, in.Preview)
	}))
	r.Post("/versions/{id}/import", serveEval(func(user string, r *http.Request) (any, error) {
		in, err := evalBody[struct {
			Items   []evaluationlab.ItemInput `json:"items"`
			Preview bool                      `json:"preview"`
		}](r)
		if err != nil {
			return nil, err
		}
		out, err := store.WriteItems(r.Context(), user, chi.URLParam(r, "id"), "", in.Items, in.Preview)
		if err != nil {
			return nil, err
		}
		count := len(out)
		if in.Preview {
			count = 0
		}
		return evaluationlab.Document{"imported_count": count, "items": out, "preview": in.Preview}, nil
	}))
}

func registerEvalRunRoutes(r chi.Router, store evaluationlab.Store) {
	r.Get("/targets", evalRead(store.Targets))
	writeTarget := serveEval(func(user string, r *http.Request) (any, error) {
		in, err := evalBody[evaluationlab.TargetInput](r)
		if err != nil {
			return nil, err
		}
		return store.SaveTarget(r.Context(), user, chi.URLParam(r, "id"), in)
	})
	r.Post("/targets", writeTarget)
	r.Patch("/targets/{id}", writeTarget)
	r.Delete("/targets/{id}", serveEval(func(user string, r *http.Request) (any, error) {
		return store.DeleteUnusedTarget(r.Context(), user, chi.URLParam(r, "id"))
	}))
	r.Get("/schedule", evalRead(store.Schedule))
	r.Patch("/schedule", evalWrite(store.SaveSchedule))
	r.Get("/runs", serveEval(func(user string, r *http.Request) (any, error) {
		q := r.URL.Query()
		return store.Runs(r.Context(), user, evaluationlab.RunFilter{Limit: evalLimit(r), Offset: evalOffset(r), DatasetVersionID: q.Get("dataset_version_id"),
			Provider: q.Get("provider"), Model: q.Get("model_id"), From: q.Get("start_date"), To: q.Get("end_date")})
	}))
	r.Post("/runs", evalWrite(func(ctx context.Context, user string, in evaluationlab.RunInput) (evaluationlab.Document, error) {
		return store.Queue(ctx, user, in, time.Now().In(evalJST).Format(time.DateOnly))
	}))
	r.Get("/runs/{id}", serveEval(func(user string, r *http.Request) (any, error) {
		return store.Run(r.Context(), user, chi.URLParam(r, "id"))
	}))
	r.Get("/runs/{id}/results", serveEval(func(user string, r *http.Request) (any, error) {
		return store.Results(r.Context(), user, chi.URLParam(r, "id"), evalLimit(r), evalOffset(r))
	}))
	r.Post("/runs/{id}/cancel", serveEval(func(user string, r *http.Request) (any, error) {
		return store.Cancel(r.Context(), user, chi.URLParam(r, "id"))
	}))
	r.Post("/runs/{id}/confirm", serveEval(func(user string, r *http.Request) (any, error) {
		in, err := evalBody[evaluationlab.RunInput](r)
		if err != nil {
			return nil, err
		}
		return store.Confirm(r.Context(), user, chi.URLParam(r, "id"), in)
	}))
	r.Get("/compare", serveEval(func(user string, r *http.Request) (any, error) {
		return store.Compare(r.Context(), user, r.URL.Query().Get("baseline_run_id"), r.URL.Query().Get("candidate_run_id"))
	}))
	r.Get("/baselines", evalRead(store.Baselines))
	r.Post("/baselines", evalWrite(store.ActivateBaseline))
	r.Get("/upgrade-reviews", serveEval(func(user string, r *http.Request) (any, error) {
		return store.UpgradeReviews(r.Context(), user, evalLimit(r))
	}))
	r.Post("/upgrade-reviews", evalWrite(store.ReviewUpgrade))
}

func registerEvalProductionRoutes(r chi.Router, store evaluationlab.Store, production *repository.EvaluationLabProductionRepo) {
	r.Get("/leading-settings", evalRead(func(ctx context.Context, user string) (repository.ProductionMonitoringSettings, error) {
		return production.ProductionMonitoringSettings(ctx, user)
	}))
	r.Patch("/leading-settings", evalWrite(func(ctx context.Context, user string, in struct {
		Enabled   *bool    `json:"enabled"`
		Allowance *float64 `json:"cusum_allowance"`
		Threshold *float64 `json:"cusum_threshold"`
	}) (repository.ProductionMonitoringSettings, error) {
		if in.Enabled == nil && in.Allowance == nil && in.Threshold == nil ||
			in.Allowance != nil && !(*in.Allowance > 0 && *in.Allowance < 1) ||
			in.Threshold != nil && !(*in.Threshold > 0 && *in.Threshold <= 10) {
			return repository.ProductionMonitoringSettings{}, evaluationlab.ErrInvalid
		}
		return production.UpdateProductionMonitoringSettings(ctx, user, in.Enabled, in.Allowance, in.Threshold)
	}))
	r.Get("/leading-baselines", evalRead(production.ListProductionBaselines))
	r.Post("/leading-baselines", serveEval(func(user string, r *http.Request) (any, error) {
		in, err := evalBody[struct {
			EvaluationType string `json:"evaluation_type"`
			Provider       string `json:"provider"`
			ModelID        string `json:"model_id"`
			Fingerprint    string `json:"comparison_fingerprint"`
			repository.ProductionBaselineCriteria
		}](r)
		if err != nil {
			return nil, err
		}
		if in.Fingerprint == "" || in.Provider == "" || in.ModelID == "" ||
			in.EvaluationType != "faithfulness" && in.EvaluationType != "facts" {
			return nil, evaluationlab.ErrInvalid
		}
		since, until, err := evalDates(r)
		if err != nil {
			return nil, err
		}
		id, err := production.CreateBaselineCandidate(r.Context(), user, in.EvaluationType, in.Provider, in.ModelID, in.Fingerprint, since, until, &user, in.ProductionBaselineCriteria)
		return evaluationlab.Document{"id": id, "status": "pending"}, err
	}))
	r.Post("/leading-baselines/{id}/approve", serveEval(func(user string, r *http.Request) (any, error) {
		in, err := evalBody[struct {
			Reason string `json:"reason"`
		}](r)
		if err != nil {
			return nil, err
		}
		if in.Reason == "" || len(in.Reason) > 4000 {
			return nil, evaluationlab.ErrInvalid
		}
		err = production.ApproveBaseline(r.Context(), user, chi.URLParam(r, "id"), &user, in.Reason)
		return evaluationlab.Document{"ok": err == nil}, err
	}))
	r.Post("/leading-baselines/{id}/restore", serveEval(func(user string, r *http.Request) (any, error) {
		in, err := evalBody[struct {
			Reason string `json:"reason"`
		}](r)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(in.Reason) == "" || len(in.Reason) > 4000 {
			return nil, evaluationlab.ErrInvalid
		}
		err = production.RestoreProductionBaseline(r.Context(), user, chi.URLParam(r, "id"), &user, in.Reason)
		return evaluationlab.Document{"ok": err == nil}, err
	}))
	r.Post("/leading-signals/backfill", serveEval(func(user string, r *http.Request) (any, error) {
		since, until, err := evalDates(r)
		if err != nil {
			return nil, err
		}
		if until.Sub(since) > 31*24*time.Hour || until.Format(time.DateOnly) >= time.Now().In(evalJST).Format(time.DateOnly) {
			return nil, evaluationlab.ErrInvalid
		}
		err = production.BackfillSignals(r.Context(), user, since, until)
		return evaluationlab.Document{"ok": err == nil}, err
	}))
	r.Get("/leading-signals", serveEval(func(user string, r *http.Request) (any, error) {
		since, until, err := evalDates(r)
		if err != nil {
			return nil, err
		}
		return production.ListSignals(r.Context(), user, since, until)
	}))

	r.Get("/escalation-workload", serveEval(func(user string, r *http.Request) (any, error) {
		since, until, err := evalDates(r)
		if err != nil {
			return nil, err
		}
		return production.ListEscalationWorkload(r.Context(), user, since, until)
	}))
	r.Get("/article-task-costs", serveEval(func(user string, r *http.Request) (any, error) {
		since, until, err := evalAnalyticsDates(r, "start_date", "end_date")
		if err != nil {
			return nil, err
		}
		return production.ListArticleTaskCosts(r.Context(), user, since, until)
	}))
	r.Get("/article-task-cost-alerts", serveEval(func(user string, r *http.Request) (any, error) {
		since, until, err := evalAnalyticsDates(r, "start_date", "end_date")
		if err != nil {
			return nil, err
		}
		return production.ListArticleTaskCostAlerts(r.Context(), user, since, until)
	}))
	r.Get("/article-task-cost-revisions", serveEval(func(user string, r *http.Request) (any, error) {
		since, until, err := evalAnalyticsDates(r, "start_date", "end_date")
		if err != nil {
			return nil, err
		}
		return production.ListArticleTaskCostSnapshots(r.Context(), user, since, until, r.URL.Query().Get("history") == "true")
	}))
	r.Get("/article-task-cost-baselines", evalRead(func(ctx context.Context, user string) ([]repository.ArticleTaskCostBaseline, error) {
		return production.ListArticleTaskCostBaselines(ctx, user)
	}))
	r.Post("/article-task-cost-baselines", serveEval(func(user string, r *http.Request) (any, error) {
		in, err := evalBody[struct {
			Purpose string `json:"purpose"`
			Start   string `json:"start_date"`
			End     string `json:"end_date"`
			AsOf    string `json:"as_of"`
		}](r)
		if err != nil {
			return nil, err
		}
		since, until, err := evalAnalyticsRange(in.Start, in.End)
		if err != nil {
			return nil, err
		}
		asOf, err := time.Parse(time.RFC3339, in.AsOf)
		if err != nil || asOf.After(time.Now()) {
			return nil, evaluationlab.ErrInvalid
		}
		return production.CreateArticleTaskCostBaselineCandidate(r.Context(), user, in.Purpose, since, until, asOf, &user)
	}))
	for _, action := range []string{"approve", "reject"} {
		r.Post("/article-task-cost-baselines/{id}/"+action, serveEval(func(user string, r *http.Request) (any, error) {
			in, err := evalBody[struct {
				Reason string `json:"reason"`
			}](r)
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.Reason) == "" || len(in.Reason) > 4000 {
				return nil, evaluationlab.ErrInvalid
			}
			if action == "approve" {
				err = production.ApproveArticleTaskCostBaseline(r.Context(), user, chi.URLParam(r, "id"), user, in.Reason)
			} else {
				err = production.RejectArticleTaskCostBaseline(r.Context(), user, chi.URLParam(r, "id"), user, in.Reason)
			}
			return evaluationlab.Document{"ok": err == nil}, err
		}))
	}
	r.Get("/production-pairs", serveEval(func(user string, r *http.Request) (any, error) {
		since, until, err := evalAnalyticsDates(r, "start_date", "end_date")
		if err != nil {
			return nil, err
		}
		version, cutoff, err := evalPairViewParameters(r.URL.Query().Get("metric_definition_version"), r.URL.Query().Get("as_of"))
		if err != nil {
			return nil, err
		}
		return production.ListProductionPairsAsOf(r.Context(), user, since, until, version, cutoff)
	}))
	r.Get("/production-pair-baselines", evalRead(production.ListProductionPairBaselines))
	for _, decision := range []struct {
		action  string
		approve bool
	}{{"approve", true}, {"reject", false}} {
		decision := decision
		r.Post("/production-pair-baselines/{id}/"+decision.action, serveEval(func(user string, r *http.Request) (any, error) {
			in, err := evalBody[struct {
				Reason string `json:"reason"`
			}](r)
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.Reason) == "" || len(in.Reason) > 2000 {
				return nil, evaluationlab.ErrInvalid
			}
			err = production.ReviewProductionPairBaseline(r.Context(), user, chi.URLParam(r, "id"), &user, decision.approve, in.Reason)
			return evaluationlab.Document{"ok": err == nil}, err
		}))
	}
	r.Get("/input-composition", serveEval(func(user string, r *http.Request) (any, error) {
		beforeSince, beforeUntil, err := evalAnalyticsPeriod(r, "before_since", "before_until")
		if err != nil {
			return nil, err
		}
		afterSince, afterUntil, err := evalAnalyticsPeriod(r, "after_since", "after_until")
		if err != nil {
			return nil, err
		}
		if !beforeUntil.Before(afterSince) && !afterUntil.Before(beforeSince) {
			return nil, evaluationlab.ErrInvalid
		}
		return production.CompareInputComposition(r.Context(), user, beforeSince, beforeUntil, afterSince, afterUntil)
	}))
	r.Get("/backtests", serveEval(func(user string, r *http.Request) (any, error) {
		since, until, err := evalAnalyticsDates(r, "start_date", "end_date")
		if err != nil {
			return nil, err
		}
		return production.ListBacktests(r.Context(), user, since, until)
	}))
	r.Get("/baseline-transitions", serveEval(func(user string, r *http.Request) (any, error) {
		since, until, err := evalAnalyticsDates(r, "start_date", "end_date")
		if err != nil {
			return nil, err
		}
		return production.ListProductionTransitions(r.Context(), user, since, until)
	}))
	r.Post("/backtests", serveEval(func(user string, r *http.Request) (any, error) {
		in, err := evalBody[repository.EvaluationBacktestSummary](r)
		if err != nil {
			return nil, err
		}
		return production.SaveBacktestSummary(r.Context(), user, in)
	}))
	r.Get("/change-points", serveEval(func(user string, r *http.Request) (any, error) {
		since, until, err := evalDates(r)
		if err != nil {
			return nil, err
		}
		return production.ListChangePoints(r.Context(), user, since, until)
	}))
	r.Get("/alerts", serveEval(func(user string, r *http.Request) (any, error) {
		alerts, err := store.Alerts(r.Context(), user, evalLimit(r))
		if err != nil {
			return nil, err
		}
		since, until, err := evalDates(r)
		if err != nil {
			return nil, err
		}
		points, err := production.ListChangePoints(r.Context(), user, since, until)
		if err != nil {
			return nil, err
		}
		for _, point := range points {
			reason, _ := point.Evidence["reason_code"].(string)
			if reason == "" {
				reason = point.Algorithm
			}
			level, _ := point.Evidence["severity"].(string)
			if level == "" {
				level = "warning"
				if point.DeltaPP != nil && (*point.DeltaPP >= 20 || *point.DeltaPP <= -20) {
					level = "critical"
				}
			}
			observedDay, _ := point.Evidence["observed_local_date"].(string)
			if observedDay == "" {
				observedDay = point.SuspectedStartDay.Format(time.DateOnly)
			}
			alerts = append(alerts, evaluationlab.Document{"id": point.ID, "severity": level, "status": point.State,
				"metric_key": point.MetricKey, "reason_code": reason, "observed_value": point.PostRate, "baseline_value": point.PreRate,
				"delta": point.DeltaPP, "sample_count": point.SampleCount, "first_detected_at": point.DetectedAt, "signal_source": "production",
				"observed_local_date": observedDay, "evidence": point.Evidence})
		}
		costAlerts, err := production.ListArticleTaskCostAlerts(r.Context(), user, since, until)
		if err != nil {
			return nil, err
		}
		for _, alert := range costAlerts {
			alerts = append(alerts, evaluationlab.Document{"id": alert.ID, "severity": alert.Severity, "status": alert.Status,
				"metric_key": alert.Purpose + " · " + alert.MetricKey, "reason_code": alert.ReasonCode,
				"observed_value": alert.Evidence["value"], "baseline_value": alert.Evidence["baseline_value"],
				"delta": alert.Evidence["delta_pct"], "sample_count": alert.Evidence["articles"], "first_detected_at": alert.CreatedAt,
				"signal_source": "article_cost", "observed_local_date": alert.LastSeenDay, "evidence": alert.Evidence})
		}
		return alerts, nil
	}))
	for _, action := range []string{"acknowledge", "resolve"} {
		r.Post("/alerts/{id}/"+action, serveEval(func(user string, r *http.Request) (any, error) {
			in, err := evalBody[struct {
				Reason string `json:"reason"`
			}](r)
			if err != nil {
				return nil, err
			}
			in.Reason = strings.TrimSpace(in.Reason)
			if in.Reason == "" || len(in.Reason) > 4000 {
				return nil, evaluationlab.ErrInvalid
			}
			doc, err := store.AckAlert(r.Context(), user, chi.URLParam(r, "id"), in.Reason, action == "resolve")
			if !errors.Is(err, pgx.ErrNoRows) {
				return doc, err
			}
			state := "acknowledged"
			if action == "resolve" {
				state = "resolved"
			}
			err = production.UpdateChangePointState(r.Context(), user, chi.URLParam(r, "id"), state, &in.Reason, &user)
			if errors.Is(err, pgx.ErrNoRows) {
				err = production.ReviewArticleTaskCostAlert(r.Context(), user, chi.URLParam(r, "id"), in.Reason, action == "resolve")
			}
			return evaluationlab.Document{"ok": err == nil}, err
		}))
	}
}

func evalPairViewParameters(version, rawCutoff string) (string, *time.Time, error) {
	if version == "" {
		version = "latest"
	}
	if version != "latest" && version != "v3" && version != "v3.1" {
		return "", nil, evaluationlab.ErrInvalid
	}
	if rawCutoff == "" {
		return version, nil, nil
	}
	cutoff, err := time.Parse(time.RFC3339, rawCutoff)
	if err != nil {
		return "", nil, evaluationlab.ErrInvalid
	}
	return version, &cutoff, nil
}
