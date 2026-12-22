"use client";

import { useEffect, useState } from "react";
import { BarChart3, RefreshCw } from "lucide-react";
import { api, EvalLabAnalyticsRow } from "@/lib/api";
import { EvalLabLifecyclePanels } from "./lifecycle-panels";
import { evalLabFieldLabel, evalLabMetricLabel, evalLabValueLabel, formatReviewWorkloadRate } from "./analytics-labels";
import { useEvalLabAnalytics } from "./use-eval-lab-analytics";
import { EvalAlert, EvalRun, EvalSignal } from "@/types/api";
import { CartesianGrid, Legend, Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";

type CriterionDistribution = { count?: number; histogram?: number[]; mean?: number; p10?: number; median?: number; iqr?: number; missing_count?: number; threshold?: number; low_rate?: number; scale?: string; rubric_hash?: string };
const hiddenField = /raw_response|article_text|source_snapshot|candidate_snapshot|facts_snapshot|response_body|private/i;
const pairCountColumns = ["planned_pairs", "valid_pairs", "pair_coverage", "missing_a", "missing_b", "missing_both", "missing_either", "unassigned_planned_pairs", "unverified_configuration", "unverified_material", "unplanned_valid_pairs", "unknown_plan_valid_pairs"];
const pairDecisionColumns = ["both_pass", "a_only_pass", "b_only_pass", "both_review", "disagreement_rate", "comparison_status"];
const pairIdentityColumns = ["local_date", "evaluation_type", "metric_definition_version"];
const articleCostColumns = ["local_date", "purpose", "cost_monitoring_state", "cost_monitoring_reason", "regime_eligible_days", "regime_window_start", "regime_window_end", "pricing_definition_version", "recorded_pricing_basis", "pricing_changes", "prior_day_pricing_changes", "model_mix_calls", "pricing_source_costs_usd", "articles", "reached_articles", "known_cost_usd", "cost_per_article_usd", "cost_per_reached_article_usd", "price_coverage", "priced_calls", "unpriced_calls", "input_tokens", "output_tokens", "token_coverage", "calls", "retries", "reference_cost_delta_pct", "runtime_p95_ms", "detailed_review_logs", "detailed_review_logs_per_100_articles", "cost_eligibility"];
const articleCompletionColumns = ["local_date", "articles", "article_completion_observed_articles", "article_completion_coverage", "article_completion_p50_ms", "article_completion_p95_ms", "article_completion_source"];

export function DisplayValue({ value, column, details, t }: { value: unknown; column: string; details: string; t: (key: string) => string }) {
  if (value == null) return <>—</>;
  if (Array.isArray(value) && value.length === 0) return <>—</>;
  if (typeof value === "object") {
    const identifierMap = column === "model_mix_calls" || column === "pricing_source_costs_usd";
    const entries = Array.isArray(value)
      ? value.map((item, index) => [String(index + 1), item] as const)
      : Object.entries(value).filter(([key]) => !hiddenField.test(key));
    return <details>
      <summary className="cursor-pointer text-blue-700 dark:text-blue-300">{details}{Array.isArray(value) && ` (${value.length})`}</summary>
      <dl className="mt-2 space-y-2 rounded-lg bg-slate-50 p-3 text-xs dark:bg-slate-800">
        {entries.map(([key, item]) => <div key={key}>
          <dt className="break-all text-slate-500">{identifierMap ? key : evalLabFieldLabel(key, t)}</dt>
          <dd className="break-words"><DisplayValue value={item} column={identifierMap || column === "pricing_changes" || column === "prior_day_pricing_changes" ? column : key} details={details} t={t} /></dd>
        </div>)}
      </dl>
    </details>;
  }
  if (typeof value === "string" && /(?:hash|fingerprint)/i.test(column) && value.length > 16) {
    return <details><summary className="cursor-pointer font-mono">{value.slice(0, 12)}…</summary><code className="break-all">{value}</code></details>;
  }
  if (typeof value === "number" && /(?:_usd)$/.test(column)) return <>${value.toFixed(4)}</>;
  if (typeof value === "number" && column === "reference_cost_delta_pct") {
    return <>{value > 0 ? "+" : ""}{value.toFixed(1)}%</>;
  }
  if (typeof value === "number" && /(?:_rate|_coverage)$/.test(column)) {
    return <>{(value * 100).toFixed(1)}%</>;
  }
  if (column === "detailed_review_logs_per_100_articles") return <>{formatReviewWorkloadRate(value)}</>;
  if (typeof value === "number" && /^article_completion_p(?:50|95)_ms$/.test(column)) return <>{Math.round(value)}</>;
  if (typeof value === "string") {
    if (column === "pricing_changes" || column === "prior_day_pricing_changes") {
      const separator = value.indexOf(":");
      if (separator !== -1) {
        const reason = value.slice(0, separator);
        const evidence = value.slice(separator + 1);
        return <>{evalLabValueLabel(reason, t)} · {reason === "recorded_basis" ? evidence.split("->").map((basis) => evalLabValueLabel(basis, t)).join(" → ") : evidence}</>;
      }
    }
    if (column === "metric_key" || column === "metric") return <>{evalLabMetricLabel(value, t)}</>;
    if (column === "article_completion_source") return <span title={value}>{evalLabValueLabel(value, t)}</span>;
    return <>{/model|provider|(?:^|_)id$|fingerprint|hash/.test(column) ? value : evalLabValueLabel(value, t)}</>;
  }
  if (typeof value === "boolean") {
    return <>{evalLabValueLabel(String(value), t)}</>;
  }
  return <>{String(value)}</>;
}

function DataTable({ title, description, rows, preferred, empty, details, onRestore, restoreLabel, t }: { title: string; description?: string; rows: EvalLabAnalyticsRow[]; preferred: string[]; empty: string; details: string; onRestore?: (row: EvalLabAnalyticsRow) => void; restoreLabel?: string; t: (key: string) => string }) {
  const keys = [...new Set(rows.flatMap((row) => Object.keys(row)))].filter((key) => !hiddenField.test(key));
  const columns = preferred.filter((key) => keys.includes(key));
  const remaining = keys.filter((key) => !columns.includes(key));
  return <section className="min-w-0 rounded-2xl border border-slate-200 bg-white p-4 dark:border-slate-700 dark:bg-slate-900 md:p-5">
    <h3 className={`flex items-center gap-2 text-base font-semibold ${description ? "mb-1" : "mb-4"}`}><BarChart3 size={17} className="text-slate-500" />{title}</h3>
    {description && <p className="mb-4 text-sm text-slate-500">{description}</p>}
    {!rows.length ? <p className="text-sm text-slate-500">{empty}</p> : <div className="max-h-96 overflow-auto">
      <table className="w-full min-w-[640px] text-left text-sm">
        <thead><tr>
          {columns.map((column) => <th className="border-b px-3 py-2 font-medium text-slate-500" key={column}>{evalLabFieldLabel(column, t)}</th>)}
          {remaining.length > 0 && <th className="border-b px-3 py-2 font-medium text-slate-500">{details}</th>}
          {onRestore && <th className="border-b px-3 py-2 font-medium text-slate-500">{restoreLabel}</th>}
        </tr></thead>
        <tbody>{rows.map((row, index) => <tr className="border-b last:border-0" key={String(row.id ?? `${row.local_date ?? row.name ?? "row"}-${index}`)}>
          {columns.map((column) => <td className="max-w-64 px-3 py-2 align-top" key={column}>{/(?:status|state|severity)$/.test(column) && typeof row[column] === "string" ? <span className="chip">{evalLabValueLabel(String(row[column]), t)}</span> : <DisplayValue value={row[column]} column={column} details={details} t={t} />}</td>)}
          {remaining.length > 0 && <td className="px-3 py-2 align-top"><details>
            <summary className="cursor-pointer text-blue-700 dark:text-blue-300">{details}</summary>
            <dl className="mt-2 w-64 space-y-2">{remaining.map((column) => <div key={column}>
              <dt className="text-xs text-slate-500">{evalLabFieldLabel(column, t)}</dt>
              <dd><DisplayValue value={row[column]} column={column} details={details} t={t} /></dd>
            </div>)}</dl>
          </details></td>}
          {onRestore && <td className="px-3 py-2 align-top">{(row.state === "active" || row.state === "degraded") && typeof row.predecessor_baseline_id === "string" ? <button className="button-secondary" onClick={() => onRestore(row)}>{restoreLabel}</button> : "—"}</td>}
        </tr>)}</tbody>
      </table>
    </div>}
  </section>;
}

function CriterionHistograms({ signals, baselines, t }: { signals: EvalSignal[]; baselines: Awaited<ReturnType<typeof api.getEvalLeadingBaselines>>; t: (key: string) => string }) {
  const baselineById = new Map(baselines.map((baseline) => [baseline.id, baseline]));
  const distributions = signals.flatMap((signal) => Object.entries(signal.criterion_distribution ?? {}).map(([criterion, value]) => {
    const observed = value as CriterionDistribution;
    const baseline = baselineById.get(signal.baseline_id ?? "")?.criterion_metrics?.[criterion] as CriterionDistribution | undefined;
    return { signal, criterion, observed, baseline: baseline && observed.rubric_hash && observed.rubric_hash === baseline.rubric_hash && observed.scale === baseline.scale ? baseline : undefined };
  }));
  if (distributions.length === 0) return null;

  const fixed = (value?: number) => value?.toFixed(2) ?? "—";
  const percent = (value?: number) => value == null ? "—" : `${(value * 100).toFixed(1)}%`;
  return <section className="rounded-2xl border border-slate-200 bg-white p-4 dark:border-slate-700 dark:bg-slate-900 md:p-5">
    <h3 className="mb-4 text-base font-semibold">{t("evalLab.criterionHistogram")}</h3>
    {distributions.map(({ signal, criterion, observed, baseline }) => <details className="border-t py-2 text-sm" key={[signal.local_date, signal.comparison_fingerprint, criterion].join(":")}>
      <summary className="cursor-pointer">{[evalLabValueLabel(signal.evaluation_type, t), signal.model_id, evalLabFieldLabel(criterion, t)].join(" · ")} · {t("evalLab.field.count")} {observed.count ?? 0}</summary>
      <div className="mt-2 space-y-3">
        {[{ label: t("evalLab.currentDistribution"), series: observed }, { label: t("evalLab.baselineDistribution"), series: baseline }].map(({ label, series }) => {
          return <div key={label}>
            <p className="mb-1 text-xs">{label} · {t("evalLab.field.count")} {series?.count ?? "—"} · {t("evalLab.field.p10")} {fixed(series?.p10)} · {t("evalLab.field.iqr")} {fixed(series?.iqr)} · {t("evalLab.criterionLowRate")} {percent(series?.low_rate)}</p>
            {series?.histogram?.length === 10 && !!series.count && <ol className="flex max-w-lg items-end gap-1 text-center text-[10px] text-slate-600 dark:text-slate-300">
              {series.histogram.map((count, bin) => <li className="min-w-0 flex-1" key={bin}>
                <span>{count}</span>
                <div className="relative h-8 overflow-hidden rounded-sm bg-slate-100 dark:bg-slate-800"><div className="absolute inset-x-0 bottom-0 bg-blue-600 dark:bg-blue-400" style={{ height: percent(count / (series.count ?? 1)) }} /></div>
                <span>{(bin / 10).toFixed(1)}</span>
              </li>)}
            </ol>}
          </div>;
        })}
      </div>
    </details>)}
  </section>;
}

function CriterionHistory({ signals, t }: { signals: EvalSignal[]; t: (key: string) => string }) {
  const [selected, setSelected] = useState("");
  const series = new Map<string, { label: string; observations: { day: string; mean?: number; p10?: number; lowRate?: number }[] }>();
  for (const signal of signals) {
    for (const [criterion, value] of Object.entries(signal.criterion_distribution ?? {})) {
      const observed = value as CriterionDistribution;
      const key = [signal.evaluation_type, signal.provider, signal.model_id, signal.comparison_fingerprint, criterion].join("|");
      let group = series.get(key);
      if (!group) {
        group = { label: [evalLabValueLabel(signal.evaluation_type, t), signal.provider, signal.model_id, signal.comparison_fingerprint?.slice(0, 8), evalLabFieldLabel(criterion, t)].join(" · "), observations: [] };
        series.set(key, group);
      }
      group.observations.push({ day: signal.local_date.slice(0, 10), mean: observed.mean, p10: observed.p10, lowRate: observed.low_rate });
    }
  }
  const selectedKey = series.has(selected) ? selected : series.keys().next().value;
  if (!selectedKey) return null;
  const observations = series.get(selectedKey)?.observations ?? [];
  const byDate = new Map(observations.map((observation) => [observation.day, observation]));
  const allDates = [...new Set(signals.map((signal) => signal.local_date.slice(0, 10)))].sort();
  const rows = allDates.map((day) => byDate.get(day) ?? { day });
  return <section className="rounded-2xl border border-slate-200 bg-white p-4 dark:border-slate-700 dark:bg-slate-900 md:p-5">
    <h3 className="mb-4 text-base font-semibold">{t("evalLab.criterionHistory")}</h3>
    <select aria-label={t("evalLab.criterionHistory")} className="field max-w-full" value={selectedKey} onChange={(event) => setSelected(event.target.value)}>
      {[...series].map(([key, group]) => <option key={key} value={key}>{group.label}</option>)}
    </select>
    <div className="mt-3 h-52 min-w-0">
      <ResponsiveContainer width="100%" height="100%"><LineChart data={rows}>
        <CartesianGrid strokeDasharray="3 3" opacity={0.3} />
        <XAxis dataKey="day" tickFormatter={(day: string) => day.slice(5)} />
        <YAxis domain={[0, 1]} />
        <Tooltip /><Legend />
        <Line dataKey="mean" name={t("evalLab.criterionMean")} stroke="#2563eb" isAnimationActive={false} />
        <Line dataKey="p10" name={t("evalLab.field.p10")} stroke="#a21caf" isAnimationActive={false} />
        <Line dataKey="lowRate" name={t("evalLab.criterionLowRate")} stroke="#b45309" isAnimationActive={false} />
      </LineChart></ResponsiveContainer>
    </div>
  </section>;
}

export function EvalLabAnalyticsPanels({ start, end, lookback, onLookbackChange, datasetId, onVersionCreated, runs, onGoldenBaselineChange, alertContext, onClearAlert, t }: { start: string; end: string; lookback: number; onLookbackChange: (value: number) => void; datasetId: string; onVersionCreated: (versionId: string) => void; runs: EvalRun[]; onGoldenBaselineChange: () => void; alertContext: EvalAlert | null; onClearAlert: () => void; t: (key: string) => string }) {
  const { data, failedTitles, loading, refresh } = useEvalLabAnalytics(start, end);
  const [criterionBaselines, setCriterionBaselines] = useState<Awaited<ReturnType<typeof api.getEvalLeadingBaselines>>>([]);
  const [error, setError] = useState("");
  useEffect(() => {
    if (!alertContext) return;
    let active = true;
    api.getEvalLeadingBaselines().then((rows) => { if (active) setCriterionBaselines(rows); }, () => { if (active) setCriterionBaselines([]); });
    return () => { active = false; };
  }, [alertContext]);
  const restorePredecessor = async (row: EvalLabAnalyticsRow) => {
    const id = row.predecessor_baseline_id;
    if (typeof id !== "string") return;
    const reason = window.prompt(t("evalLab.restoreBaselineReason"));
    if (!reason?.trim()) return;
    setError("");
    try {
      await api.restoreEvalLeadingBaseline(id, reason.trim());
      refresh();
    } catch (cause) { setError(String(cause)); }
  };
  const inputRows = Array.isArray(data.inputComposition?.dimensions) ? data.inputComposition.dimensions as EvalLabAnalyticsRow[] : [];
  const currentPairs = data.productionPairs.filter((row) => row.metric_definition_version === "v3.1");
  const legacyPairs = data.productionPairs.filter((row) => row.metric_definition_version !== "v3.1").map((row) => {
    const unavailableFields = ["pair_coverage", "missing_both", "missing_either", "unassigned_planned_pairs", "unverified_configuration", "unplanned_valid_pairs", "unknown_plan_valid_pairs"];
    const legacy = Object.fromEntries(Object.entries(row).filter(([key]) => !unavailableFields.includes(key)));
    return { ...legacy, metric_definition_version: row.metric_definition_version ?? "v3", legacy_pair_coverage: row.pair_coverage };
  });
  const articleTaskRows = data.articleTaskCosts.map((row) => Object.fromEntries(Object.entries(row).filter(([key]) => !key.startsWith("article_completion_"))));
  const articleCompletionRows = data.articleTaskCosts.filter((row) => row.purpose === "summary").map((row) => Object.fromEntries(articleCompletionColumns.map((key) => [key, row[key]])));
  const workloadEvidence = alertContext?.evidence?.metric_unit === "logs_per_100_articles" ? alertContext.evidence : null;
  const previousWorkloadDay = typeof workloadEvidence?.previous_local_date === "string" ? workloadEvidence.previous_local_date : "—";
  const empty = (title: string) => failedTitles.includes(title) ? t("evalLab.analyticsViewUnavailable") : t("evalLab.noAnalyticsData");
  const detectorComparisons = data.backtests.flatMap((report) => Array.isArray(report.detector_comparisons) ? (report.detector_comparisons as EvalLabAnalyticsRow[]).map((row) => ({
    ...row,
    study_id: report.study_id,
    detection_delay_hours: row.detection_delay_hours ?? "N/A",
    lead_before_cost_hours: row.lead_before_cost_hours ?? "N/A",
    quiet_false_alerts: row.quiet_false_alerts ?? "N/A",
    quiet_alerts_per_30_evaluable_days: row.quiet_alerts_per_30_evaluable_days ?? "N/A",
    quiet_alert_day_fraction: row.quiet_alert_day_fraction ?? "N/A",
  })) : []);
  const rollingRows: EvalLabAnalyticsRow[] = [
    ...runs.filter((run) => {
      const scheduledDay = run.scheduled_for?.slice(0, 10);
      return Boolean(run.aggregate_metrics?.rolling_baseline && scheduledDay && scheduledDay >= start && scheduledDay <= end);
    }).map((run) => ({
      scope: "golden", local_date: run.scheduled_for?.slice(0, 10), model_id: run.requested_model,
      comparison_fingerprint: run.comparison_fingerprint, fixed_status: run.aggregate_metrics?.fixed_status,
      hybrid_status: run.aggregate_metrics?.hybrid_status, ...run.aggregate_metrics?.rolling_baseline,
    })),
    ...data.signals.filter((signal) => signal.rolling_shadow?.rolling_baseline).map((signal) => ({
      scope: "production", model_id: signal.model_id, comparison_fingerprint: signal.comparison_fingerprint,
      fixed_status: signal.rolling_shadow?.fixed_status, hybrid_status: signal.rolling_shadow?.hybrid_status,
      ...signal.rolling_shadow?.rolling_baseline,
    })),
  ];
  const details = t("evalLab.analyticsDetails");
  return <div className="mt-5 space-y-5">
    <div className="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-slate-200 bg-white p-4 dark:border-slate-700 dark:bg-slate-900"><p className="text-sm text-slate-500">{t("evalLab.analyticsWindow")}: {start} – {end}. {t("evalLab.analyticsReadOnly")}</p><label className="inline-flex flex-wrap items-center gap-2 text-sm font-medium">{t("evalLab.reportingWindow")}<select className="field" value={lookback} onChange={(event) => onLookbackChange(Number(event.target.value))}><option value={7}>{t("evalLab.days").replace("{count}", "7")}</option><option value={30}>{t("evalLab.days").replace("{count}", "30")}</option><option value={90}>{t("evalLab.days").replace("{count}", "90")}</option></select></label></div>
    {alertContext && <section className="rounded-xl border border-amber-300 bg-amber-50 p-4 text-sm dark:border-amber-900 dark:bg-amber-950/20">
      <div className="flex flex-wrap items-center justify-between gap-2"><strong>{t("evalLab.alertInvestigation")} · {evalLabMetricLabel(alertContext.metric_key, t)}</strong><button className="button-secondary" onClick={onClearAlert}>{t("evalLab.clearAlertFocus")}</button></div>
      {workloadEvidence ? <>
        <p className="mt-2">{evalLabValueLabel(alertContext.reason_code, t)} · {evalLabValueLabel(String(workloadEvidence.evaluation_type ?? ""), t)}</p>
        <dl className="mt-2 flex flex-wrap gap-x-5 gap-y-2">
          <div><dt className="text-xs text-slate-600 dark:text-slate-300">{t("evalLab.observed")} ({alertContext.observed_local_date ?? "—"})</dt><dd>{formatReviewWorkloadRate(workloadEvidence.current_logs_per_100_articles)}</dd></div>
          <div><dt className="text-xs text-slate-600 dark:text-slate-300">{t("evalLab.previousWorkloadDay")} ({previousWorkloadDay})</dt><dd>{formatReviewWorkloadRate(workloadEvidence.previous_logs_per_100_articles)}</dd></div>
          <div><dt className="text-xs text-slate-600 dark:text-slate-300">{t("evalLab.baseline")}</dt><dd>{formatReviewWorkloadRate(workloadEvidence.baseline_logs_per_100_articles)}</dd></div>
          <div><dt className="text-xs text-slate-600 dark:text-slate-300">{t("evalLab.field.delta_logs_per_100_articles")}</dt><dd>{formatReviewWorkloadRate(workloadEvidence.delta_logs_per_100_articles, true)}</dd></div>
        </dl>
        <p className="mt-2 text-xs text-slate-600 dark:text-slate-300">{t("evalLab.reviewWorkloadAlertHelp")}</p>
      </> : <>
        <p className="mt-2">{alertContext.reason ?? evalLabValueLabel(alertContext.reason_code, t)} · {t("evalLab.observed")} {alertContext.observed_value ?? "—"} · {t("evalLab.baseline")} {alertContext.baseline_value ?? "—"} · {t("evalLab.sampleCount")} {alertContext.sample_count ?? "—"} · {alertContext.first_detected_at ?? "—"}</p>
        <p className="mt-1 text-xs text-slate-600 dark:text-slate-300">{t("evalLab.alertInvestigationHint")}</p>
      </>}
    </section>}
    {error && <p role="alert" className="rounded-lg bg-amber-50 p-3 text-sm text-amber-900 dark:bg-amber-950/30 dark:text-amber-100">{error}</p>}
    {failedTitles.length > 0 && <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg bg-amber-50 p-4 text-sm text-amber-900 dark:bg-amber-950/30 dark:text-amber-100">
      <div role="alert">
        <p className="font-medium">{t("evalLab.partialAnalyticsError").replace("{count}", String(failedTitles.length))}</p>
        <ul className="mt-1 list-inside list-disc">{failedTitles.map((title) => <li key={title}>{t(title)}</li>)}</ul>
      </div>
      <button type="button" className="button-secondary" onClick={refresh}><RefreshCw size={15} />{t("evalLab.refresh")}</button>
    </div>}
    <div className="space-y-5" aria-busy={loading}>
      {loading ? <p role="status" className="text-sm text-slate-500">{t("evalLab.analyticsLoading")}</p> : <>
        {alertContext && <DataTable title={t("evalLab.productionSignalDetails")} rows={data.signals} empty={empty("evalLab.productionSignalDetails")} details={details} t={t} preferred={["local_date", "evaluation_type", "provider", "model_id", "valid_count", "pass_rate", "low_confidence_rate", "review_requested_rate", "followup_coverage", "criterion_distribution", "configuration"]} />}
        {alertContext && <CriterionHistograms signals={data.signals} baselines={criterionBaselines} t={t} />}
        {!alertContext && <CriterionHistory signals={data.signals} t={t} />}
        <DataTable title={t("evalLab.productionPairsOverall")} description={t("evalLab.productionPairsOverallHelp")} rows={currentPairs.filter((row) => row.aggregation_level === "overall")} empty={empty("evalLab.productionPairs")} details={details} t={t} preferred={[...pairIdentityColumns, ...pairCountColumns, ...pairDecisionColumns]} />
        <DataTable title={t("evalLab.productionPairsSeries")} description={t("evalLab.productionPairsSeriesHelp")} rows={currentPairs.filter((row) => row.aggregation_level === "series")} empty={empty("evalLab.productionPairs")} details={details} t={t} preferred={[...pairIdentityColumns, "a_model", "b_model", "series_key", ...pairCountColumns, ...pairDecisionColumns]} />
        <DataTable title={t("evalLab.productionPairsUnassigned")} rows={currentPairs.filter((row) => row.aggregation_level === "unassigned")} empty={empty("evalLab.productionPairs")} details={details} t={t} preferred={[...pairIdentityColumns, ...pairCountColumns, ...pairDecisionColumns]} />
        <DataTable title={t("evalLab.productionPairsLegacy")} description={t("evalLab.productionPairsLegacyHelp")} rows={legacyPairs} empty={empty("evalLab.productionPairs")} details={details} t={t} preferred={[...pairIdentityColumns, "a_model", "b_model", "planned_pairs", "valid_pairs", "legacy_pair_coverage", "missing_a", "missing_b", "unverified_material", ...pairDecisionColumns]} />
        <DataTable title={t("evalLab.articleTaskCosts")} description={t("evalLab.costMonitoringHelp")} rows={articleTaskRows} empty={empty("evalLab.articleTaskCosts")} details={details} t={t} preferred={articleCostColumns} />
        <DataTable title={t("evalLab.articleCompletionTime")} description={t("evalLab.articleCompletionTimeHelp")} rows={articleCompletionRows} empty={empty("evalLab.articleTaskCosts")} details={details} t={t} preferred={articleCompletionColumns} />
        <DataTable title={t("evalLab.articleTaskCostAlerts")} rows={data.costAlerts} empty={empty("evalLab.articleTaskCostAlerts")} details={details} t={t} preferred={["last_seen_day", "purpose", "metric_key", "direction", "severity", "status"]} />
        <DataTable title={t("evalLab.inputComposition")} rows={inputRows} empty={empty("evalLab.inputComposition")} details={details} t={t} preferred={["name", "before_count", "after_count", "tvd", "raw_before_pass_rate", "raw_after_pass_rate", "common_layer_before_pass_rate", "common_layer_after_pass_rate", "comparable"]} />
        <DataTable title={t("evalLab.rollingShadow")} description={t("evalLab.rollingShadowHelp")} rows={rollingRows} empty={t("evalLab.noAnalyticsData")} details={details} t={t} preferred={["scope", "local_date", "model_id", "fixed_status", "status", "hybrid_status", "current_value", "center", "lower", "upper", "count", "frozen", "reason"]} />
        {detectorComparisons.length > 0 && <DataTable title={t("evalLab.detectorStudy")} description={t("evalLab.detectorStudyHelp")} rows={detectorComparisons} empty={t("evalLab.noAnalyticsData")} details={details} t={t} preferred={["series_key", "detector_mode", "rules", "rolling", "step_threshold", "shift_threshold", "detection_status", "detection_delay_hours", "lead_before_cost_hours", "quiet_false_alerts", "quiet_evaluable_days", "quiet_alerts_per_30_evaluable_days", "quiet_alert_day_fraction", "quiet_status", "quiet_reason", "reason", "lead_reason"]} />}
        <DataTable title={t("evalLab.storedBacktests")} rows={data.backtests} empty={empty("evalLab.storedBacktests")} details={details} t={t} preferred={["period_start", "period_end", "source", "recorded_days", "reconstructed_days", "no_observation_days", "metrics"]} />
        <DataTable title={t("evalLab.baselineTransitions")} rows={data.baselineTransitions} empty={empty("evalLab.baselineTransitions")} details={details} t={t} preferred={["evaluation_type", "provider", "model_id", "state", "observation_status", "latest_requested_date", "latest_due_date", "latest_observed_date", "next_expected_at", "current_series", "approved_baseline", "degradation_kind", "eligible_days", "latest_samples", "degraded_reasons"]} onRestore={restorePredecessor} restoreLabel={t("evalLab.restoreBaseline")} />
      </>}
    </div>
    <EvalLabLifecyclePanels datasetId={datasetId} costRows={data.articleTaskCosts} onCostBaselineChange={refresh} onGoldenBaselineChange={onGoldenBaselineChange} onVersionCreated={onVersionCreated} t={t} />
  </div>;
}
