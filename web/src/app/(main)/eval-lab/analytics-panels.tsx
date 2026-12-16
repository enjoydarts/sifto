"use client";

import { useEffect, useState } from "react";
import { api, EvalLabAnalyticsRow } from "@/lib/api";
import { EvalLabLifecyclePanels } from "./lifecycle-panels";
import { EvalAlert, EvalSignal } from "@/types/api";
import { CartesianGrid, Legend, Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";

type PanelData = { productionPairs: EvalLabAnalyticsRow[]; articleTaskCosts: EvalLabAnalyticsRow[]; costAlerts: EvalLabAnalyticsRow[]; inputComposition: EvalLabAnalyticsRow | null; backtests: EvalLabAnalyticsRow[]; baselineTransitions: EvalLabAnalyticsRow[]; signals: EvalSignal[] };
type CriterionDistribution = { count?: number; histogram?: number[]; mean?: number; p10?: number; median?: number; iqr?: number; missing_count?: number; threshold?: number; low_rate?: number; scale?: string; rubric_hash?: string };

function DisplayValue({ value, column, details }: { value: unknown; column: string; details: string }) {
  if (value == null) return <>—</>;
  if (typeof value === "object") {
    const raw = JSON.stringify(value);
    return <details><summary className="cursor-pointer text-blue-700 dark:text-blue-300">{details}{Array.isArray(value) && ` (${value.length})`}</summary><pre className="mt-2 max-w-xl overflow-auto whitespace-pre-wrap break-all rounded bg-slate-50 p-2 text-xs dark:bg-slate-800">{raw}</pre></details>;
  }
  if (typeof value === "string" && /(?:hash|fingerprint)/i.test(column) && value.length > 16) {
    return <details><summary className="cursor-pointer font-mono">{value.slice(0, 12)}…</summary><code className="break-all">{value}</code></details>;
  }
  if (typeof value === "number" && /(?:_rate|_coverage)$/.test(column)) {
    return <>{(value * 100).toFixed(1)}%</>;
  }
  return <>{String(value)}</>;
}

function DataTable({ title, rows, preferred, empty, details, onRestore, restoreLabel }: { title: string; rows: EvalLabAnalyticsRow[]; preferred: string[]; empty: string; details: string; onRestore?: (row: EvalLabAnalyticsRow) => void; restoreLabel?: string }) {
  const keys = [...new Set(rows.flatMap((row) => Object.keys(row)))].filter((key) => !/raw_response|article_text|source_snapshot|candidate_snapshot|facts_snapshot|response_body|private/i.test(key));
  const columns = preferred.filter((key) => keys.includes(key));
  const remaining = keys.filter((key) => !columns.includes(key));
  return <section className="rounded-xl border border-slate-200 p-4 dark:border-slate-700">
    <h3 className="mb-3 font-semibold">{title}</h3>
    {!rows.length ? <p className="text-sm text-slate-500">{empty}</p> : <div className="max-h-96 overflow-auto">
      <table className="w-full min-w-[640px] text-left text-sm">
        <thead><tr>
          {columns.map((column) => <th className="border-b px-2 py-2 font-medium text-slate-500" key={column}>{column.replaceAll("_", " ")}</th>)}
          {remaining.length > 0 && <th className="border-b px-2 py-2 font-medium text-slate-500">{details}</th>}
          {onRestore && <th className="border-b px-2 py-2 font-medium text-slate-500">{restoreLabel}</th>}
        </tr></thead>
        <tbody>{rows.map((row, index) => <tr className="border-b last:border-0" key={String(row.id ?? `${row.local_date ?? row.name ?? "row"}-${index}`)}>
          {columns.map((column) => <td className="max-w-64 px-2 py-2 align-top" key={column}><DisplayValue value={row[column]} column={column} details={details} /></td>)}
          {remaining.length > 0 && <td className="px-2 py-2 align-top"><details>
            <summary className="cursor-pointer text-blue-700 dark:text-blue-300">{details}</summary>
            <dl className="mt-2 w-64 space-y-2">{remaining.map((column) => <div key={column}>
              <dt className="text-xs text-slate-500">{column.replaceAll("_", " ")}</dt>
              <dd><DisplayValue value={row[column]} column={column} details={details} /></dd>
            </div>)}</dl>
          </details></td>}
          {onRestore && <td className="px-2 py-2 align-top">{(row.state === "active" || row.state === "degraded") && typeof row.predecessor_baseline_id === "string" ? <button className="button-secondary" onClick={() => onRestore(row)}>{restoreLabel}</button> : "—"}</td>}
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
  return <section className="rounded-xl border border-slate-200 p-4 dark:border-slate-700">
    <h3 className="mb-3 font-semibold">{t("evalLab.criterionHistogram")}</h3>
    {distributions.map(({ signal, criterion, observed, baseline }) => <details className="border-t py-2 text-sm" key={[signal.local_date, signal.comparison_fingerprint, criterion].join(":")}>
      <summary className="cursor-pointer">{[signal.evaluation_type, signal.model_id, criterion].join(" · ")} · n={observed.count ?? 0}</summary>
      <div className="mt-2 space-y-3">
        {[{ label: t("evalLab.currentDistribution"), series: observed }, { label: t("evalLab.baselineDistribution"), series: baseline }].map(({ label, series }) => {
          return <div key={label}>
            <p className="mb-1 text-xs">{label} · n={series?.count ?? "—"} · P10 {fixed(series?.p10)} · IQR {fixed(series?.iqr)} · {t("evalLab.criterionLowRate")} {percent(series?.low_rate)}</p>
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
        group = { label: [signal.evaluation_type, signal.provider, signal.model_id, signal.comparison_fingerprint?.slice(0, 8), criterion].join(" · "), observations: [] };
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
  return <section className="rounded-xl border border-slate-200 p-4 dark:border-slate-700">
    <h3 className="mb-3 font-semibold">{t("evalLab.criterionHistory")}</h3>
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
        <Line dataKey="p10" name="P10" stroke="#a21caf" isAnimationActive={false} />
        <Line dataKey="lowRate" name={t("evalLab.criterionLowRate")} stroke="#b45309" isAnimationActive={false} />
      </LineChart></ResponsiveContainer>
    </div>
  </section>;
}

export function EvalLabAnalyticsPanels({ start, end, lookback, onLookbackChange, datasetId, onVersionCreated, alertContext, onClearAlert, t }: { start: string; end: string; lookback: number; onLookbackChange: (value: number) => void; datasetId: string; onVersionCreated: (versionId: string) => void; alertContext: EvalAlert | null; onClearAlert: () => void; t: (key: string) => string }) {
  const [data, setData] = useState<PanelData>({ productionPairs: [], articleTaskCosts: [], costAlerts: [], inputComposition: null, backtests: [], baselineTransitions: [], signals: [] });
  const [criterionBaselines, setCriterionBaselines] = useState<Awaited<ReturnType<typeof api.getEvalLeadingBaselines>>>([]);
  const [error, setError] = useState("");
  const [reload, setReload] = useState(0);
  useEffect(() => {
    let active = true;
    const afterSince = new Date(`${start}T00:00:00Z`);
    const afterUntil = new Date(`${end}T00:00:00Z`);
    const days = Math.max(1, Math.round((afterUntil.getTime() - afterSince.getTime()) / 86400000) + 1);
    const beforeUntil = new Date(afterSince.getTime() - 86400000);
    const beforeSince = new Date(beforeUntil.getTime() - (days - 1) * 86400000);
    const date = (value: Date) => value.toISOString().slice(0, 10);
    Promise.allSettled([api.getEvalProductionPairs(start, end), api.getEvalArticleTaskCosts(start, end), api.getEvalInputComposition(date(beforeSince), date(beforeUntil), start, end), api.getEvalBacktests(start, end), api.getEvalBaselineTransitions(start, end), api.getEvalArticleTaskCostAlerts(start, end), api.getEvalSignals(start, end)])
      .then((results) => {
        if (!active) return;
        const value = <T,>(index: number, fallback: T): T => results[index].status === "fulfilled" ? results[index].value as T : fallback;
        setData({ productionPairs: value(0, []), articleTaskCosts: value(1, []), inputComposition: value(2, null), backtests: value(3, []), baselineTransitions: value(4, []), costAlerts: value(5, []), signals: value(6, []) });
        const failures = results.filter((result) => result.status === "rejected");
        setError(failures.length ? t("evalLab.partialAnalyticsError").replace("{count}", String(failures.length)) : "");
      });
    return () => { active = false; };
  }, [start, end, t, reload]);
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
    try {
      await api.restoreEvalLeadingBaseline(id, reason.trim());
      setReload((value) => value + 1);
    } catch (cause) { setError(String(cause)); }
  };
  const inputRows = Array.isArray(data.inputComposition?.dimensions) ? data.inputComposition.dimensions as EvalLabAnalyticsRow[] : [];
  const empty = t("evalLab.noAnalyticsData");
  const details = t("evalLab.analyticsDetails");
  return <div className="mt-5 space-y-4">
    <div className="flex flex-wrap items-center justify-between gap-3"><p className="text-sm text-slate-500">{t("evalLab.analyticsWindow")}: {start} – {end}. {t("evalLab.analyticsReadOnly")}</p><label className="text-sm">{t("evalLab.reportingWindow")}<select className="field ml-2" value={lookback} onChange={(event) => onLookbackChange(Number(event.target.value))}><option value={7}>{t("evalLab.days").replace("{count}", "7")}</option><option value={30}>{t("evalLab.days").replace("{count}", "30")}</option><option value={90}>{t("evalLab.days").replace("{count}", "90")}</option></select></label></div>
    {alertContext && <section className="rounded-xl border border-amber-300 bg-amber-50 p-4 text-sm dark:border-amber-900 dark:bg-amber-950/20"><div className="flex flex-wrap items-center justify-between gap-2"><strong>{t("evalLab.alertInvestigation")}: {alertContext.metric_key}</strong><button className="button-secondary" onClick={onClearAlert}>{t("evalLab.clearAlertFocus")}</button></div><p className="mt-2">{alertContext.reason ?? alertContext.reason_code ?? "—"} · {t("evalLab.observed")}: {alertContext.observed_value ?? "—"} · {t("evalLab.baseline")}: {alertContext.baseline_value ?? "—"} · n={alertContext.sample_count ?? "—"} · {alertContext.first_detected_at ?? "—"}</p><p className="mt-1 text-xs text-slate-600 dark:text-slate-300">{t("evalLab.alertInvestigationHint")}</p></section>}
    {error && <p role="alert" className="rounded-lg bg-amber-50 p-3 text-sm text-amber-900 dark:bg-amber-950/30 dark:text-amber-100">{error}</p>}
    {alertContext && <DataTable title={t("evalLab.productionSignalDetails")} rows={data.signals} empty={empty} details={details} preferred={["local_date", "evaluation_type", "provider", "model_id", "valid_count", "pass_rate", "low_confidence_rate", "review_requested_rate", "followup_coverage", "criterion_distribution", "configuration"]} />}
    {alertContext && <CriterionHistograms signals={data.signals} baselines={criterionBaselines} t={t} />}
    {!alertContext && <CriterionHistory signals={data.signals} t={t} />}
    <DataTable title={t("evalLab.productionPairs")} rows={data.productionPairs} empty={empty} details={details} preferred={["local_date", "evaluation_type", "a_model", "b_model", "valid_pairs", "both_pass", "a_only_pass", "b_only_pass", "both_review", "disagreement_rate", "pair_coverage"]} />
    <DataTable title={t("evalLab.articleTaskCosts")} rows={data.articleTaskCosts} empty={empty} details={details} preferred={["local_date", "purpose", "articles", "reached_articles", "cost_per_article_usd", "cost_per_reached_article_usd", "price_coverage", "runtime_p95_ms", "cost_eligibility"]} />
    <DataTable title={t("evalLab.articleTaskCostAlerts")} rows={data.costAlerts} empty={empty} details={details} preferred={["last_seen_day", "purpose", "metric_key", "direction", "severity", "status"]} />
    <DataTable title={t("evalLab.inputComposition")} rows={inputRows} empty={empty} details={details} preferred={["name", "before_count", "after_count", "tvd", "raw_before_pass_rate", "raw_after_pass_rate", "common_layer_before_pass_rate", "common_layer_after_pass_rate", "comparable"]} />
    <DataTable title={t("evalLab.storedBacktests")} rows={data.backtests} empty={empty} details={details} preferred={["period_start", "period_end", "source", "recorded_days", "reconstructed_days", "no_observation_days", "metrics"]} />
    <DataTable title={t("evalLab.baselineTransitions")} rows={data.baselineTransitions} empty={empty} details={details} preferred={["evaluation_type", "provider", "model_id", "state", "latest_day", "eligible_days", "latest_samples", "degraded_reasons"]} onRestore={restorePredecessor} restoreLabel={t("evalLab.restoreBaseline")} />
    <EvalLabLifecyclePanels datasetId={datasetId} start={start} end={end} onVersionCreated={onVersionCreated} t={t} />
  </div>;
}
