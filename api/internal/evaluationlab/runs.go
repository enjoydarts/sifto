package evaluationlab

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type TargetConfigInput struct {
	service.EvalLabTarget
	DecisionPolicy *service.JevGatePolicy `json:"decision_policy,omitempty"`
}

type TargetInput struct {
	Name           string            `json:"name"`
	Provider       string            `json:"provider"`
	ModelID        string            `json:"model_id"`
	EvaluationType string            `json:"evaluation_type"`
	Config         TargetConfigInput `json:"config"`
	Enabled        bool              `json:"enabled"`
	Approve        bool              `json:"approve"`
}

type Schedule struct {
	Enabled          bool     `json:"enabled"`
	DatasetVersionID *string  `json:"dataset_version_id"`
	TargetVersionIDs []string `json:"target_version_ids"`
	CaseLimit        int      `json:"case_limit"`
	CallLimit        int      `json:"call_limit"`
	GroupCostLimit   float64  `json:"group_cost_limit"`
	DailyCostLimit   float64  `json:"daily_cost_limit"`
	Cron             string   `json:"cron"`
	Timezone         string   `json:"timezone"`
}

type RunInput struct {
	DatasetVersionID string   `json:"dataset_version_id"`
	TargetVersionIDs []string `json:"target_version_ids"`
	RunMode          string   `json:"run_mode"`
	RequestID        string   `json:"request_id"`
	CaseKeys         []string `json:"case_keys"`
	Replicates       int      `json:"replicates"`
	EstimateOnly     bool     `json:"estimate_only"`
	ParentRunID      string   `json:"-"`
	scheduled        bool
}

type runPlan struct {
	Target             service.EvalLabTarget   `json:"target"`
	Catalog            service.JevCatalog      `json:"catalog"`
	Manifest           service.EvalLabManifest `json:"manifest"`
	Full               bool                    `json:"full"`
	RollingVersionID   string                  `json:"rolling_version_id,omitempty"`
	ConfigHash         string                  `json:"configuration_hash"`
	RequestFingerprint string                  `json:"request_fingerprint"`
	CaseSetHash        string                  `json:"case_set_hash"`
}

type plannedRun struct {
	Plan       runPlan
	Items      []service.EvalLabManifest
	TargetID   string
	Repetition int
}

const targetDocument = `to_jsonb(t)-'user_id'`

func catalogFor(provider string) (service.JevCatalog, error) {
	switch provider {
	case "jev":
		return service.LoadJevCatalog()
	case "d1":
		return service.LoadD1Catalog()
	default:
		return service.JevCatalog{}, ErrInvalid
	}
}

func targetConfigHash(m service.EvalLabManifest) string {
	return hash([]string{m.Provider, m.RequestedModel, m.PromptHash, m.RubricHash, m.FormatHash, m.DecisionRulesHash, m.ExecutionConfigHash})
}

func approvedConfig(target service.EvalLabTarget, catalog service.JevCatalog) (string, error) {
	p, err := service.PlanEvalLabFaithfulness(catalog, target, []service.EvalLabFaithfulnessCase{
		{CaseKey: "configuration-check", Title: "Configuration check", Facts: []string{"Configuration check."}, Summary: "Configuration check."},
	})
	if err != nil {
		return "", err
	}
	return targetConfigHash(p.Cases[0]), nil
}

func validDecisionPolicy(policy, original service.JevGatePolicy) bool {
	if !caseKey.MatchString(policy.Version) || len(policy.SignalThresholds) != len(original.SignalThresholds) {
		return false
	}
	for _, value := range []float64{policy.AggregateThreshold, policy.MinimumDimensionScore, policy.MinimumConfidence,
		policy.ConfidenceScoreMargin, policy.MinPassingProbability, policy.CriticalDimensionScore} {
		if math.IsNaN(value) || value < 0 || value > 1 {
			return false
		}
	}
	for key, value := range policy.SignalThresholds {
		if _, ok := original.SignalThresholds[key]; !ok || math.IsNaN(value) || value < 0 || value > 1 {
			return false
		}
	}
	return true
}

func (s Store) Targets(ctx context.Context, user string) ([]Document, error) {
	out, err := documents(ctx, s.DB, `SELECT (`+targetDocument+`) || jsonb_build_object('can_delete',
		NOT EXISTS (SELECT 1 FROM eval_runs r WHERE r.user_id=t.user_id AND r.target_version_id=t.id) AND
		NOT EXISTS (SELECT 1 FROM eval_schedules s WHERE s.user_id=t.user_id AND t.id=ANY(s.target_version_ids)))
		FROM eval_targets t WHERE user_id=$1 ORDER BY created_at DESC LIMIT 200`, user)
	if err != nil {
		return nil, err
	}
	for _, row := range out {
		provider, _ := row["provider"].(string)
		catalog, err := catalogFor(provider)
		if err != nil {
			row["current_config_status"] = "unknown"
			continue
		}
		config, _ := row["config"].(Document)
		current, _ := approvedConfig(service.EvalLabTarget{Provider: provider, RequestedModel: catalog.DefaultModel, UnknownCostCapUSD: 1}, catalog)
		row["current_model_id"] = catalog.DefaultModel
		row["current_config_hash"] = current
		row["current_config_changed"] = current == "" || current != config["approval_hash"]
	}
	return out, nil
}

// DeleteUnusedTarget removes a target version only when no run or schedule
// refers to it. The same per-user lock used by run queuing and schedule saves
// closes the race between checking those references and deleting the target.
func (s Store) DeleteUnusedTarget(ctx context.Context, user, targetVersionID string) (Document, error) {
	return transact(ctx, s.DB, func(tx pgx.Tx) (Document, error) {
		if err := reserveLock(ctx, tx, user); err != nil {
			return nil, err
		}
		var target Document
		if err := tx.QueryRow(ctx, `SELECT `+targetDocument+` FROM eval_targets t WHERE user_id=$1 AND id=$2 FOR UPDATE`, user, targetVersionID).Scan(&target); err != nil {
			return nil, err
		}
		var referenced bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM eval_runs WHERE user_id=$1 AND target_version_id=$2) OR
			EXISTS (SELECT 1 FROM eval_schedules WHERE user_id=$1 AND $2=ANY(target_version_ids))`, user, targetVersionID).Scan(&referenced); err != nil {
			return nil, err
		}
		if referenced {
			return nil, fmt.Errorf("%w: target is referenced by a run or schedule", ErrConflict)
		}
		if err := audit(ctx, tx, user, "target_version_deleted", Document{"target_id": targetVersionID, "target": target}); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM eval_targets WHERE user_id=$1 AND id=$2`, user, targetVersionID); err != nil {
			return nil, err
		}
		return Document{"id": targetVersionID}, nil
	})
}

func (s Store) SaveTarget(ctx context.Context, user, previous string, in TargetInput) (Document, error) {
	in.Name, in.ModelID = strings.TrimSpace(in.Name), strings.TrimSpace(in.ModelID)
	if in.Name == "" || len(in.Name) > 200 || in.EvaluationType != "" && in.EvaluationType != "faithfulness" ||
		len(in.ModelID) > 200 || in.ModelID == "" || !oneOf(in.Provider, "jev", "d1") || in.Enabled && !in.Approve ||
		in.Config.UnknownCostCapUSD < 0 || in.Config.UnknownCostCapUSD > 100 {
		return nil, ErrInvalid
	}
	catalog, err := catalogFor(in.Provider)
	if err != nil {
		return nil, err
	}
	if in.Config.DecisionPolicy != nil {
		policy := *in.Config.DecisionPolicy
		if !validDecisionPolicy(policy, catalog.GatePolicy) {
			return nil, fmt.Errorf("%w: decision policy is outside the supported score scale", ErrInvalid)
		}
		catalog.GatePolicy = policy
	}
	target := service.EvalLabTarget{Provider: in.Provider, RequestedModel: in.ModelID, MaxOutputTokens: in.Config.MaxOutputTokens, UnknownCostCapUSD: in.Config.UnknownCostCapUSD}
	fingerprint, err := approvedConfig(target, catalog)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid model, pricing or evaluation parameters", ErrInvalid)
	}
	config := Document{"target": target, "catalog": catalog, "approval_hash": fingerprint}
	return transact(ctx, s.DB, func(tx pgx.Tx) (Document, error) {
		if previous != "" {
			var existing Document
			var sameConfig bool
			if err := tx.QueryRow(ctx, `SELECT `+targetDocument+`, t.config=$3::jsonb FROM eval_targets t WHERE id=$1 AND user_id=$2 FOR UPDATE`, previous, user, config).Scan(&existing, &sameConfig); err != nil {
				return nil, err
			}
			oldEnabled, _ := existing["enabled"].(bool)
			oldProvider, _ := existing["provider"].(string)
			oldModel, _ := existing["model_id"].(string)
			oldName, _ := existing["name"].(string)
			approved := existing["approved_at"] != nil
			if in.Name == oldName && in.Provider == oldProvider && in.ModelID == oldModel &&
				in.Enabled == oldEnabled && in.Approve == approved && sameConfig {
				return existing, nil
			}
		}
		doc, err := document(ctx, tx, `INSERT INTO eval_targets AS t(user_id,name,provider,model_id,config,enabled,approved_at)
			VALUES ($1,$2,$3,$4,$5,$6,CASE WHEN $7 THEN now() END) RETURNING `+targetDocument, user, in.Name, in.Provider, in.ModelID, config, in.Enabled, in.Approve)
		if err != nil {
			return nil, err
		}
		return doc, audit(ctx, tx, user, "target_version_created", Document{"target_id": doc["id"], "previous_target_id": previous, "approved": in.Approve})
	})
}

const scheduleFields = `enabled,dataset_version_id::text,target_version_ids::text[],case_limit,call_limit,group_cost_limit::float8,daily_cost_limit::float8,cron,timezone`

func getSchedule(ctx context.Context, q queryer, user string) (Schedule, error) {
	s := Schedule{TargetVersionIDs: []string{}, CaseLimit: 100, CallLimit: 200, GroupCostLimit: 1, DailyCostLimit: 2, Cron: "0 3 * * *", Timezone: "Asia/Tokyo"}
	err := q.QueryRow(ctx, `SELECT `+scheduleFields+` FROM eval_schedules WHERE user_id=$1`, user).
		Scan(&s.Enabled, &s.DatasetVersionID, &s.TargetVersionIDs, &s.CaseLimit, &s.CallLimit, &s.GroupCostLimit, &s.DailyCostLimit, &s.Cron, &s.Timezone)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, nil
	}
	return s, err
}

func (s Store) Schedule(ctx context.Context, user string) (Schedule, error) {
	return getSchedule(ctx, s.DB, user)
}

func reserveLock(ctx context.Context, tx pgx.Tx, user string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('sifto-eval-lab:' || $1, 0))`, user)
	return err
}

func (s Store) SaveSchedule(ctx context.Context, user string, in Schedule) (Schedule, error) {
	if in.CaseLimit <= 0 || in.CaseLimit > 2000 || in.CallLimit <= 0 || in.CallLimit > 5000 ||
		!positiveAmount(in.GroupCostLimit) || !positiveAmount(in.DailyCostLimit) || in.GroupCostLimit > in.DailyCostLimit ||
		len(in.TargetVersionIDs) > 8 || in.Enabled && (in.DatasetVersionID == nil || len(in.TargetVersionIDs) == 0) ||
		in.Cron != "" && in.Cron != "0 3 * * *" || in.Timezone != "" && in.Timezone != "Asia/Tokyo" {
		return Schedule{}, ErrInvalid
	}
	if in.TargetVersionIDs == nil {
		in.TargetVersionIDs = []string{}
	}
	return transact(ctx, s.DB, func(tx pgx.Tx) (Schedule, error) {
		if err := reserveLock(ctx, tx, user); err != nil {
			return Schedule{}, err
		}
		if in.DatasetVersionID != nil {
			status, kind, err := lockVersion(ctx, tx, user, *in.DatasetVersionID)
			if err != nil {
				return Schedule{}, err
			}
			if in.Enabled && (status != "published" || kind != "faithfulness") {
				return Schedule{}, ErrConflict
			}
			if in.Enabled {
				var count int
				if err := tx.QueryRow(ctx, `SELECT count(*) FROM eval_dataset_items WHERE dataset_version_id=$1`, *in.DatasetVersionID).Scan(&count); err != nil {
					return Schedule{}, err
				}
				if count != 50 {
					return Schedule{}, fmt.Errorf("%w: pinned daily schedule requires the frozen 50-case dataset", ErrConflict)
				}
			}
			var rolling bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM eval_rolling_versions WHERE dataset_version_id=$1)`, *in.DatasetVersionID).Scan(&rolling); err != nil {
				return Schedule{}, err
			}
			if in.Enabled && rolling {
				return Schedule{}, fmt.Errorf("%w: rolling datasets cannot be used for pinned daily runs", ErrConflict)
			}
		}
		var targets int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM eval_targets WHERE user_id=$1 AND id=ANY($2::text[]::uuid[])
			AND (NOT $3 OR (enabled AND approved_at IS NOT NULL))`, user, in.TargetVersionIDs, in.Enabled).Scan(&targets); err != nil {
			return Schedule{}, err
		}
		if targets != len(in.TargetVersionIDs) {
			return Schedule{}, fmt.Errorf("%w: select distinct approved targets", ErrConflict)
		}
		_, err := tx.Exec(ctx, `INSERT INTO eval_schedules(user_id,enabled,dataset_version_id,target_version_ids,case_limit,call_limit,group_cost_limit,daily_cost_limit)
			VALUES ($1,$2,$3,$4::text[]::uuid[],$5,$6,$7,$8) ON CONFLICT (user_id) DO UPDATE SET
				enabled=excluded.enabled,dataset_version_id=excluded.dataset_version_id,target_version_ids=excluded.target_version_ids,
				case_limit=excluded.case_limit,call_limit=excluded.call_limit,group_cost_limit=excluded.group_cost_limit,daily_cost_limit=excluded.daily_cost_limit`,
			user, in.Enabled, in.DatasetVersionID, in.TargetVersionIDs, in.CaseLimit, in.CallLimit, in.GroupCostLimit, in.DailyCostLimit)
		if err != nil {
			return Schedule{}, err
		}
		in.Cron, in.Timezone = "0 3 * * *", "Asia/Tokyo"
		return in, audit(ctx, tx, user, "schedule_saved", Document{"schedule": in})
	})
}

func positiveAmount(amount float64) bool {
	return amount > 0 && amount <= 1000 && !math.IsNaN(amount) && !math.IsInf(amount, 0)
}

func caseInput(item ItemInput) service.EvalLabFaithfulnessCase {
	title, _ := item.ExtraContext["title"].(string)
	return service.EvalLabFaithfulnessCase{CaseKey: item.CaseKey, Title: title, Facts: item.FactsSnapshot,
		Summary: item.CandidateSnapshot, ExpectedTruth: item.ExpectedTruth, ExpectedAction: item.ExpectedAction, Severity: item.Severity}
}

func localDay(t time.Time) string {
	return t.In(time.FixedZone("Asia/Tokyo", 9*3600)).Format(time.DateOnly)
}

func (s Store) Queue(ctx context.Context, user string, in RunInput, day string) (Document, error) {
	if len(in.TargetVersionIDs) == 0 || len(in.TargetVersionIDs) > 8 || len(in.CaseKeys) > 200 ||
		!oneOf(in.RunMode, "pinned_daily", "current_config", "candidate_compare", "confirmation") ||
		(in.RunMode == "pinned_daily" && !in.scheduled) || (in.RunMode == "confirmation" && in.ParentRunID == "") ||
		in.Replicates < 0 || in.Replicates > 5 || in.Replicates > 1 && in.RunMode != "confirmation" ||
		!caseKey.MatchString(in.RequestID) {
		return nil, ErrInvalid
	}
	in.Replicates = max(1, in.Replicates)
	requestKey := hash([]string{in.RunMode, in.RequestID})
	requestFingerprint := hash(Document{"dataset_version_id": in.DatasetVersionID, "targets": in.TargetVersionIDs,
		"run_mode": in.RunMode, "case_keys": in.CaseKeys, "replicates": in.Replicates, "parent_run_id": in.ParentRunID})
	return transact(ctx, s.DB, func(tx pgx.Tx) (Document, error) {
		if err := reserveLock(ctx, tx, user); err != nil {
			return nil, err
		}
		if !in.EstimateOnly {
			old, err := documents(ctx, tx, `SELECT (`+runDocument+`) || jsonb_build_object('request_fingerprint',plan->'request_fingerprint') FROM eval_runs r
				WHERE user_id=$1 AND idempotency_key LIKE $2 ORDER BY created_at,id`, user, requestKey+":%")
			if err != nil {
				return nil, err
			}
			if len(old) > 0 {
				if prior := old[0]["request_fingerprint"]; prior != requestFingerprint && !in.scheduled {
					return nil, fmt.Errorf("%w: request_id already belongs to a different run request", ErrConflict)
				}
				for _, row := range old {
					delete(row, "request_fingerprint")
				}
				return Document{"experiment_group_id": old[0]["experiment_group_id"], "runs": old, "duplicate": true}, nil
			}
		}
		status, kind, err := lockVersion(ctx, tx, user, in.DatasetVersionID)
		if err != nil {
			return nil, err
		}
		if status != "published" || kind != "faithfulness" {
			return nil, fmt.Errorf("%w: choose a published faithfulness version", ErrConflict)
		}
		schedule, err := getSchedule(ctx, tx, user)
		if err != nil {
			return nil, err
		}
		if in.scheduled && (!schedule.Enabled || schedule.DatasetVersionID == nil || *schedule.DatasetVersionID != in.DatasetVersionID ||
			!slices.Equal(schedule.TargetVersionIDs, in.TargetVersionIDs)) {
			return nil, ErrConflict
		}
		var datasetHash string
		var total int
		if err := tx.QueryRow(ctx, `SELECT content_hash,(SELECT count(*) FROM eval_dataset_items i WHERE i.dataset_version_id=v.id)
			FROM eval_dataset_versions v WHERE id=$1`, in.DatasetVersionID).Scan(&datasetHash, &total); err != nil {
			return nil, err
		}
		var rollingVersionID, rollingStatus string
		if err := tx.QueryRow(ctx, `SELECT coalesce(dataset_version_id::text,''),status FROM eval_rolling_versions WHERE dataset_version_id=$1`, in.DatasetVersionID).Scan(&rollingVersionID, &rollingStatus); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if rollingVersionID != "" && (rollingStatus != "published" || in.RunMode != "candidate_compare" || in.scheduled || len(in.CaseKeys) > 0 || in.Replicates > 1) {
			return nil, fmt.Errorf("%w: rolling versions require one full approved candidate comparison", ErrConflict)
		}
		if rollingVersionID != "" {
			var used bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM eval_runs WHERE rolling_version_id=$1)`, rollingVersionID).Scan(&used); err != nil {
				return nil, err
			}
			if used {
				return nil, fmt.Errorf("%w: this rolling version already has its one comparison run", ErrConflict)
			}
		}
		rows, err := tx.Query(ctx, `SELECT id::text,snapshot FROM eval_dataset_items WHERE dataset_version_id=$1
			AND ($2::boolean OR case_key=ANY($3::text[])) ORDER BY case_key`, in.DatasetVersionID, len(in.CaseKeys) == 0, in.CaseKeys)
		if err != nil {
			return nil, err
		}
		type selected struct {
			ID   string
			Item service.EvalLabFaithfulnessCase
		}
		chosen, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (selected, error) {
			var id string
			var entry ItemInput
			err := row.Scan(&id, &entry)
			return selected{ID: id, Item: caseInput(entry)}, err
		})
		if err != nil {
			return nil, err
		}
		if len(chosen) == 0 || len(in.CaseKeys) > 0 && len(chosen) != len(in.CaseKeys) {
			return nil, ErrInvalid
		}
		full := len(chosen) == total
		caseKeys := make([]string, len(chosen))
		for index, entry := range chosen {
			caseKeys[index] = entry.Item.CaseKey
		}
		caseSetHash := hash(caseKeys)
		cases := make([]service.EvalLabFaithfulnessCase, len(chosen))
		for index, entry := range chosen {
			cases[index] = entry.Item
		}
		plans := make([]plannedRun, 0, len(in.TargetVersionIDs)*in.Replicates)
		var estimate float64
		seen := map[string]bool{}
		for _, id := range in.TargetVersionIDs {
			if seen[id] {
				return nil, ErrInvalid
			}
			seen[id] = true
			var config struct {
				Target       service.EvalLabTarget `json:"target"`
				Catalog      service.JevCatalog    `json:"catalog"`
				ApprovalHash string                `json:"approval_hash"`
			}
			var approved bool
			err := tx.QueryRow(ctx, `SELECT config,(enabled AND approved_at IS NOT NULL) FROM eval_targets WHERE user_id=$1 AND id=$2`,
				user, id).Scan(&config, &approved)
			if err != nil {
				return nil, err
			}
			if !approved && !in.EstimateOnly {
				return nil, fmt.Errorf("%w: all targets need approval", ErrConflict)
			}
			if in.RunMode == "current_config" {
				config.Catalog, err = catalogFor(config.Target.Provider)
				if err != nil {
					return nil, err
				}
				config.Target.RequestedModel = config.Catalog.DefaultModel
			}
			config.Target.DatasetHash = datasetHash
			p, err := service.PlanEvalLabFaithfulness(config.Catalog, config.Target, cases)
			if err != nil {
				return nil, fmt.Errorf("%w: unable to plan fixed evaluation request", ErrConflict)
			}
			configHash := targetConfigHash(p.Cases[0])
			if configHash != config.ApprovalHash && !in.EstimateOnly {
				return nil, fmt.Errorf("%w: approve updated evaluation configuration before execution", ErrConflict)
			}
			root := p.Cases[0]
			// Keep each result manifest's comparison fingerprint tied to the exact
			// per-case request. The run-level fingerprint identifies the baseline
			// series, including the published version and selected subset.
			root.ComparisonFingerprint = hash([]string{p.Manifest.ComparisonFingerprint, in.DatasetVersionID, caseSetHash})
			root.RequestHash = p.Manifest.RequestHash
			root.SemanticInputHash = ""
			root.EstimatedCostUSD, root.CostEstimateKnown = p.Manifest.EstimatedCostUSD, p.Manifest.CostEstimateKnown
			for repetition := 0; repetition < in.Replicates; repetition++ {
				estimate += root.EstimatedCostUSD
				plans = append(plans, plannedRun{Plan: runPlan{Target: config.Target, Catalog: config.Catalog, Manifest: root, Full: full, RollingVersionID: rollingVersionID, ConfigHash: configHash, RequestFingerprint: requestFingerprint, CaseSetHash: caseSetHash},
					Items: p.Cases, TargetID: id, Repetition: repetition})
			}
		}
		count := len(plans) * len(cases)
		var alreadyPlanned int
		if err := tx.QueryRow(ctx, `SELECT coalesce(sum(planned_count),0) FROM eval_runs WHERE user_id=$1 AND scheduled_for=$2::date AND status<>'canceled'`,
			user, day).Scan(&alreadyPlanned); err != nil {
			return nil, err
		}
		within := estimate <= schedule.GroupCostLimit && estimate <= schedule.DailyCostLimit && count+alreadyPlanned <= schedule.CaseLimit
		if in.EstimateOnly {
			return Document{"planned_count": count, "estimated_cost_usd": estimate, "within_limits": within, "case_limit": schedule.CaseLimit,
				"group_cost_limit": schedule.GroupCostLimit, "daily_cost_limit": schedule.DailyCostLimit}, nil
		}
		if !within {
			return nil, fmt.Errorf("%w: planned evaluations exceed schedule limits", ErrConflict)
		}
		group := uuid.NewString()
		out := make([]Document, 0, len(plans))
		for _, p := range plans {
			doc, err := document(ctx, tx, `INSERT INTO eval_runs AS r(user_id,dataset_version_id,target_version_id,experiment_group_id,run_mode,
				replicate_index,parent_run_id,scheduled_for,idempotency_key,plan,planned_count,rolling_version_id)
				VALUES ($1,$2,$3,$4,$5,$6,NULLIF($7,'')::uuid,$8::date,$9,$10,$11,NULLIF($12,'')::uuid) RETURNING `+runDocument,
				user, in.DatasetVersionID, p.TargetID, group, in.RunMode, p.Repetition, in.ParentRunID, day,
				fmt.Sprintf("%s:%s:%d", requestKey, p.TargetID, p.Repetition), p.Plan, len(chosen), p.Plan.RollingVersionID)
			if err != nil {
				return nil, err
			}
			for index, entry := range chosen {
				_, err := tx.Exec(ctx, `INSERT INTO eval_run_results(run_id,dataset_item_id,case_key,manifest) VALUES ($1,$2,$3,$4)`,
					doc["id"], entry.ID, entry.Item.CaseKey, p.Items[index])
				if err != nil {
					return nil, err
				}
			}
			out = append(out, doc)
		}
		return Document{"experiment_group_id": group, "estimated_cost_usd": estimate, "runs": out},
			audit(ctx, tx, user, "experiment_queued", Document{"experiment_group_id": group, "run_mode": in.RunMode, "request_id": in.RequestID})
	})
}

const runDocument = `(to_jsonb(r)-'user_id'-'plan'-'idempotency_key') || (r.plan->'manifest') ||
	jsonb_build_object('configuration_hash',r.plan->'configuration_hash','full_dataset',r.plan->'full','case_set_hash',r.plan->'case_set_hash','criterion_threshold',r.plan->'catalog'->'gate_policy'->'minimum_dimension_score')`

type RunFilter struct {
	ID, DatasetVersionID, Provider, Model, From, To string
	Mode, Status, ComparisonFingerprint             string
	Limit, Offset                                   int
}

func (s Store) Runs(ctx context.Context, user string, f RunFilter) ([]Document, error) {
	return documents(ctx, s.DB, `SELECT `+runDocument+` FROM eval_runs r WHERE user_id=$1
		AND ($2='' OR id::text=$2) AND ($3='' OR dataset_version_id::text=$3)
		AND ($4='' OR plan->'manifest'->>'provider'=$4) AND ($5='' OR plan->'manifest'->>'requested_model'=$5)
		AND ($6='' OR scheduled_for>=NULLIF($6,'')::date) AND ($7='' OR scheduled_for<=NULLIF($7,'')::date)
		AND ($8='' OR run_mode=$8) AND ($9='' OR status=$9) AND ($10='' OR plan->'manifest'->>'comparison_fingerprint'=$10)
		ORDER BY created_at DESC,id LIMIT $11 OFFSET $12`, user, f.ID, f.DatasetVersionID, f.Provider, f.Model, f.From, f.To,
		f.Mode, f.Status, f.ComparisonFingerprint, max(1, min(f.Limit, 200)), max(f.Offset, 0))
}

func (s Store) Run(ctx context.Context, user, id string) (Document, error) {
	return document(ctx, s.DB, `SELECT `+runDocument+` FROM eval_runs r WHERE user_id=$1 AND id=$2`, user, id)
}

func (s Store) Results(ctx context.Context, user, run string, limit, offset int) ([]Document, error) {
	return documents(ctx, s.DB, `SELECT (to_jsonb(x)-'manifest'-'observation') || x.manifest || x.observation ||
		jsonb_build_object('expected_truth',i.snapshot->'expected_truth','expected_action',i.snapshot->'expected_action','severity',i.snapshot->'severity','issue_tags',i.snapshot->'issue_tags')
		FROM eval_run_results x JOIN eval_runs r ON r.id=x.run_id JOIN eval_dataset_items i ON i.id=x.dataset_item_id
		WHERE r.user_id=$1 AND x.run_id=$2 ORDER BY x.case_key LIMIT $3 OFFSET $4`, user, run, max(1, min(limit, 200)), max(0, offset))
}

func (s Store) Cancel(ctx context.Context, user, run string) (Document, error) {
	return transact(ctx, s.DB, func(tx pgx.Tx) (Document, error) {
		doc, err := document(ctx, tx, `UPDATE eval_runs r SET status='canceled',finished_at=now()
			WHERE user_id=$1 AND id=$2 AND status IN ('queued','running') RETURNING `+runDocument, user, run)
		if err != nil {
			return nil, err
		}
		_, err = tx.Exec(ctx, `UPDATE eval_run_results SET status='skipped',finished_at=now(),error_code='canceled' WHERE run_id=$1 AND status='pending'`, run)
		if err != nil {
			return nil, err
		}
		if err := updateRunMetrics(ctx, tx, run); err != nil {
			return nil, err
		}
		doc, err = document(ctx, tx, `SELECT `+runDocument+` FROM eval_runs r WHERE id=$1`, run)
		if err != nil {
			return nil, err
		}
		return doc, audit(ctx, tx, user, "run_canceled", Document{"run_id": run})
	})
}

func (s Store) Confirm(ctx context.Context, user, run string, in RunInput) (Document, error) {
	doc, err := s.Run(ctx, user, run)
	if err != nil {
		return nil, err
	}
	if !oneOf(doc["status"].(string), "completed", "partial", "failed", "canceled") {
		return nil, ErrConflict
	}
	in.DatasetVersionID, in.ParentRunID = doc["dataset_version_id"].(string), run
	in.TargetVersionIDs = []string{doc["target_version_id"].(string)}
	in.RunMode = "confirmation"
	return s.Queue(ctx, user, in, localDay(time.Now()))
}

func (s Store) QueueDaily(ctx context.Context, day string) (int, error) {
	return s.QueueDailyObserved(ctx, day, nil)
}

func (s Store) QueueDailyObserved(ctx context.Context, day string, observe JobObserver) (int, error) {
	rows, err := s.DB.Query(ctx, `SELECT user_id::text,dataset_version_id::text,target_version_ids::text[]
		FROM eval_schedules WHERE enabled AND dataset_version_id IS NOT NULL ORDER BY user_id`)
	if err != nil {
		return 0, err
	}
	type daily struct {
		User, Version string
		Targets       []string
	}
	schedules, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (daily, error) {
		var entry daily
		err := row.Scan(&entry.User, &entry.Version, &entry.Targets)
		return entry, err
	})
	if err != nil {
		return 0, err
	}
	count := 0
	var failures error
	for _, entry := range schedules {
		finish := startJobObservation(ctx, observe, entry.User, 1)
		result, err := s.Queue(ctx, entry.User, RunInput{DatasetVersionID: entry.Version, TargetVersionIDs: entry.Targets,
			RunMode: "pinned_daily", RequestID: "daily-" + day, scheduled: true}, day)
		if err != nil {
			failures = errors.Join(failures, err)
			finish("failed", 1, 0, 1, "queue_daily_failed")
		} else {
			count++
			if result["duplicate"] == true {
				finish("noop", 0, 0, 0)
			} else {
				finish("succeeded", 1, 1, 0)
			}
		}
	}
	return count, failures
}
