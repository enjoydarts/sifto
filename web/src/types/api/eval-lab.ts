export type EvalTruth = "supported" | "unsupported" | "ambiguous";
export type EvalAction = "pass" | "review" | "unspecified";
export type EvalItem = {
  id: string;
  case_key: string;
  evaluation_type: "faithfulness" | "facts";
  source_snapshot: string;
  facts_snapshot: string[];
  candidate_snapshot: string;
  extra_context?: Record<string, unknown>;
  expected_truth: EvalTruth;
  expected_action: EvalAction;
  severity: "critical" | "major" | "minor" | "normal";
  issue_tags: string[];
  expected_reason: string;
  origin: string;
  origin_ref?: string;
  review_status: "draft" | "approved";
};
export type EvalDataset = { id: string; name: string; description?: string; evaluation_type: string };
export type EvalVersion = { id: string; dataset_id: string; version: number; status: string; content_hash?: string; item_count: number };
export type EvalTarget = { id: string; name: string; provider: string; model_id: string; evaluation_type: string; config?: Record<string, unknown>; current_model_id?: string; current_config_changed?: boolean; enabled: boolean; approved_at?: string | null; can_delete?: boolean };
export type EvalRun = { id: string; status: string; run_mode: string; experiment_group_id?: string; dataset_version_id: string; rolling_version_id?: string; started_at?: string; finished_at?: string; planned_count: number; valid_count: number; pass_count: number; review_count: number; error_count: number; skipped_count: number; cost_usd?: number; scheduled_for?: string; requested_model?: string; aggregate_metrics?: {pass_rate?: number; rolling_baseline?: Record<string, unknown>; fixed_status?: string; hybrid_status?: string}; target_snapshot?: Record<string, unknown>; comparison_fingerprint?: string; dataset_hash?: string; case_set_hash?: string; prompt_hash?: string; rubric_hash?: string; format_hash?: string; decision_rules_hash?: string; execution_config_hash?: string; request_hash?: string };
export type EvalRunConfigurationDifference = { field: string; baseline_value: unknown; candidate_value: unknown; status: "different" | "unknown"; request_applied: false; purpose: "cost_estimate_only" };
export type EvalRunComparison = Record<string, unknown> & {
  comparison_kind?: string;
  changed_fields?: string[];
  comparison_kind_basis?: "effective_request_conditions";
  configured_comparison_kind?: string;
  configured_changed_fields?: string[];
  configuration_differences?: EvalRunConfigurationDifference[];
  status?: string;
};
export type EvalJevShadowCriterion = { kind: string; name: string; count: number; reference_score_mean: number; candidate_score_mean: number; reference_confidence_mean: number; candidate_confidence_mean: number; reference_score_p10: number; candidate_score_p10: number; reference_confidence_p10: number; candidate_confidence_p10: number };
export type EvalJevShadowReport = { status: "idle" | "scheduled" | "running" | "completed" | "stopped"; campaign?: { id?: string; reference_run_id?: string; candidate_run_id?: string; start_at?: string; end_at?: string; stopped_at?: string } | null; reference_model?: string; candidate_model?: string; days?: { date: string; facts?: number; faithfulness?: number; reserved?: number; valid_pairs?: number; missing?: number; errors?: number }[]; totals?: { pairs?: number; missing?: number; errors?: number }; reversals?: Record<string, number>; criteria?: EvalJevShadowCriterion[]; error_counts?: { kind: string; code: string; count: number }[] };
export type EvalRunResult = { id: string; case_key: string; status: string; expected_truth?: string; expected_action?: string; severity?: string; raw_score?: number; confidence?: number; criteria_scores?: Record<string, unknown>; evaluation_decision?: string; decision_reasons?: string[]; latency_ms?: number; cost_usd?: number; returned_model_id?: string; provider_request_id?: string; error_code?: string };
export type EvalAlert = { id: string; severity: string; status: string; metric_key: string; reason_code?: string; observed_value?: number; baseline_value?: number; delta?: number; sample_count?: number; first_detected_at?: string; signal_source?: string; reason?: string; observed_local_date?: string; run_id?: string; evidence?: Record<string, unknown> };
export type EvalSignal = { local_date: string; signal_source: string; evaluation_type?: string; config_unknown?: boolean; configuration?: Record<string, string | null>; aggregation_cutoff?: string; revision?: number; provider?: string; model_id?: string; pass_rate?: number; valid_count?: number; low_confidence_rate?: number; review_requested_rate?: number; review_dispatched_rate?: number; review_completed_rate?: number; followup_coverage?: number; avg_cost_usd?: number; cost_usd?: number; comparison_fingerprint?: string; baseline_id?: string; criterion_distribution?: Record<string, unknown>; rolling_shadow?: { rolling_baseline?: Record<string, unknown>; fixed_status?: string; hybrid_status?: string } };
export type EvalSchedule = { enabled: boolean; dataset_version_id?: string; target_version_ids: string[]; case_limit?: number; call_limit?: number; group_cost_limit?: number; daily_cost_limit?: number; cron: string; timezone: string };
export type EvalLeadingSettings = { enabled: boolean; cusum_allowance: number; cusum_threshold: number };
export type EvalOverview = { schedule?: EvalSchedule; last_run?: EvalRun | null; next_run_at?: string | null; signals?: EvalSignal[]; alerts?: EvalAlert[]; datasets?: EvalDataset[]; runs?: EvalRun[]; targets?: EvalTarget[] };

/** Read-only analytics rows. Values stay structured so unknown future fields remain visible. */
export type EvalLabAnalyticsRow = Record<string, unknown>;
export type EvalGoldenSeries = { id: string; status: "collecting" | "pending_review" | "active" | "degraded" | "retired"; comparison_fingerprint: string; predecessor_id?: string | null; predecessor_baseline_id?: string | null; baseline_id?: string | null; eligible_days?: number; reason?: string; baseline?: Record<string, unknown> | null };
export type EvalArticleTaskCostBaseline = { pricing_definition_version?: string; id: string; purpose: string; period_start: string; period_end: string; eligible_day_count: number; baseline_cost_per_article_usd: number; status: string; created_at: string; review_reason?: string | null };
export type EvalLabAlertChannelSettings = { user_id?: string; email_enabled_at?: string | null; push_enabled_at?: string | null };
export type EvalLabAuditPeriod = { from: string; to: string; provisional: boolean };
export type EvalLabBudgetReport = {
  as_of: string;
  period: EvalLabAuditPeriod;
  evidence: {
    budget_day: string;
    daily_provider_attempts: number;
    current_daily_call_limit: number | null;
    daily_budget_accounted_usd: number;
    current_daily_limit_usd: number | null;
    daily_known_cost_usd?: number | null;
    daily_unpriced_calls?: number;
    provider_attempts: number;
    known_cost_usd: number | null;
    finished_unpriced_provider_attempts: number;
    gross_reservations_usd: number;
    budget_accounted_usd: number;
    shadow?: {
      daily_reserved?: number;
      daily_call_limit: number | null;
      daily_calls: number;
      daily_known_cost_usd: number;
      daily_unpriced_calls: number;
      daily_unverified_reference_calls: number;
      period_calls: number;
      period_known_cost_usd: number;
      period_unpriced_calls: number;
      period_unverified_reference_calls: number;
    };
  };
};
export type EvalLabDeliverySummary = {
  as_of: string;
  period: EvalLabAuditPeriod;
  summary: {
    channels: {
      channel: "email" | "push";
      current_status: string;
      current_failure_count: number;
      historical_failure_count: number;
      last_accepted_at: string | null;
      last_failure_at: string | null;
      provider_accepted_count: number;
      suppressed_count: number;
    }[];
  };
};
export type EvalLabAlertDelivery = { scope: "golden_drift" | "production_change_point" | "article_task_cost"; alert_id: string; channel: "email" | "push"; status: "pending" | "leased" | "accepted" | "failed" | "suppressed"; failure_code?: string | null; attempt_count?: number; accepted_at?: string | null; last_failure_code?: string | null; terminal_reason?: string | null; first_failure_at?: string | null; last_failure_at?: string | null; retryable?: boolean | null; failure_stage?: string | null; provider_http_status?: number | null };
