"use client";

import { useEffect, useState } from "react";
import { api, EvalArticleTaskCostBaseline, EvalGoldenSeries, EvalLabAnalyticsRow } from "@/lib/api";
import { evalLabFieldLabel, evalLabValueLabel } from "./analytics-labels";

function jstYesterday() { return new Date(Date.now() + 9 * 3600000 - 86400000).toISOString().slice(0, 10); }

export function EvalLabLifecyclePanels({ datasetId, costRows, onCostBaselineChange, onGoldenBaselineChange, onVersionCreated, t }: { datasetId: string; costRows: EvalLabAnalyticsRow[]; onCostBaselineChange: () => void; onGoldenBaselineChange: () => void; onVersionCreated: (versionId: string) => void; t: (key: string) => string }) {
  const [series, setSeries] = useState<EvalGoldenSeries[]>([]);
  const [rolling, setRolling] = useState<EvalLabAnalyticsRow[]>([]);
  const [costBaselines, setCostBaselines] = useState<EvalArticleTaskCostBaseline[]>([]);
  const [costPurpose, setCostPurpose] = useState("facts");
  const [selectedCostWindow, setSelectedCostWindow] = useState("");
  const [asOf, setAsOf] = useState("");
  const [seed, setSeed] = useState("initial-review");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const refresh = async () => {
    const [seriesRows, rollingRows, baselineRows] = await Promise.all([api.getEvalGoldenSeries(), datasetId ? api.getEvalRollingVersions(datasetId) : Promise.resolve([]), api.getEvalArticleTaskCostBaselines()]);
    setSeries(seriesRows); setRolling(rollingRows); setCostBaselines(baselineRows);
  };
  useEffect(() => { let live = true; Promise.all([api.getEvalGoldenSeries(), datasetId ? api.getEvalRollingVersions(datasetId) : Promise.resolve([]), api.getEvalArticleTaskCostBaselines()]).then(([rows, versions, baselines]) => { if (live) { setSeries(rows); setRolling(versions); setCostBaselines(baselines); } }).catch((cause) => { if (live) setError(String(cause)); }); return () => { live = false; }; }, [datasetId]);
  useEffect(() => { const timer = window.setTimeout(() => setAsOf(jstYesterday()), 0); return () => window.clearTimeout(timer); }, []);
  const perform = async (run: () => Promise<unknown>) => { setBusy(true); setError(""); try { await run(); await refresh(); } catch (cause) { setError(String(cause)); } finally { setBusy(false); } };
  const review = (row: EvalGoldenSeries, action: "approve" | "restore") => {
    const reason = window.prompt(action === "approve" ? t("evalLab.goldenApproveReason") : t("evalLab.goldenRestoreReason"));
    if (!reason?.trim()) return;
    void perform(async () => {
      if (action === "approve") await api.transitionEvalGoldenSeries(row.id, reason.trim());
      else await api.restoreEvalGoldenSeries(row.id, reason.trim());
      onGoldenBaselineChange();
    });
  };
  const createGoldenCandidate = (row: EvalGoldenSeries) => {
    const reason = window.prompt(t("evalLab.goldenCandidateReason"));
    if (!reason?.trim()) return;
    void perform(async () => {
      await api.activateEvalBaseline({ comparison_fingerprint: row.comparison_fingerprint, reason: reason.trim() });
      onGoldenBaselineChange();
    });
  };
  const costWindows = costRows.flatMap((row) => {
    if (row.purpose !== costPurpose || row.regime_eligible_days !== 7 || row.cost_monitoring_reason !== "candidate_ready_for_admin_review" || typeof row.regime_window_start !== "string" || typeof row.regime_window_end !== "string") return [];
    const start = row.regime_window_start;
    const end = row.regime_window_end;
    return [{ id: `${costPurpose}/${start}/${end}`, start, end }];
  });
  const costBaselinePeriod = costWindows.find((window) => window.id === selectedCostWindow);
  const createCostBaseline = () => {
    if (!costBaselinePeriod) return;
    void perform(async () => {
      await api.createEvalArticleTaskCostBaseline(costPurpose, costBaselinePeriod.start, costBaselinePeriod.end, new Date().toISOString());
      setSelectedCostWindow("");
      onCostBaselineChange();
    });
  };
  const reviewCostBaseline = (row: EvalArticleTaskCostBaseline, action: "approve" | "reject") => {
    const reason = window.prompt(t("evalLab.costBaselineReviewReason"));
    if (!reason?.trim()) return;
    void perform(async () => {
      if (action === "approve") await api.approveEvalArticleTaskCostBaseline(row.id, reason.trim());
      else await api.rejectEvalArticleTaskCostBaseline(row.id, reason.trim());
      onCostBaselineChange();
    });
  };
  return <div className="mt-4 space-y-4">
    {error && <p role="alert" className="rounded-lg bg-amber-50 p-3 text-sm text-amber-900 dark:bg-amber-950/30 dark:text-amber-100">{error}</p>}
    <section className="rounded-2xl border border-slate-200 bg-white p-4 dark:border-slate-700 dark:bg-slate-900 md:p-5">
      <h3 className="mb-4 text-base font-semibold">{t("evalLab.goldenSeries")}</h3>
      {!series.length ? <p className="text-sm text-slate-500">{t("evalLab.noAnalyticsData")}</p> : (
        <ul className="space-y-2">
          {series.map((row) => {
            const needsCandidate = row.status === "pending_review" && !row.baseline_id;
            const canApprove = row.status === "pending_review" && row.baseline_id;
            return (
              <li key={row.id} className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-slate-200 p-3 text-sm dark:border-slate-700">
                <div>
                  <strong>{needsCandidate ? t("evalLab.goldenCandidateMissing") : evalLabValueLabel(row.status, t)}</strong>
                  <div className="font-mono text-xs text-slate-500" title={row.comparison_fingerprint}>
                    {row.comparison_fingerprint.slice(0, 12)}… · {t("evalLab.eligibleDays")}: {row.eligible_days ?? 0}
                  </div>
                  {row.reason && <div className="mt-1 text-xs">{evalLabValueLabel(row.reason, t)}</div>}
                  {needsCandidate && <p className="mt-1 text-xs text-slate-500">{t("evalLab.goldenCandidateNextStep")}</p>}
                </div>
                <div className="flex gap-2">
                  {needsCandidate && <button disabled={busy} className="button-primary" onClick={() => createGoldenCandidate(row)}>{t("evalLab.createGoldenCandidate")}</button>}
                  {canApprove && <button disabled={busy} className="button-primary" onClick={() => review(row, "approve")}>{t("evalLab.approveGoldenSeries")}</button>}
                  {(row.status === "retired" || row.status === "degraded") && row.baseline_id && <button disabled={busy} className="button-secondary" onClick={() => review(row, "restore")}>{t("evalLab.restoreGoldenSeries")}</button>}
                </div>
              </li>
            );
          })}
        </ul>
      )}
    </section>
    <section className="min-w-0 rounded-2xl border border-slate-200 bg-white p-4 dark:border-slate-700 dark:bg-slate-900 md:p-5">
      <h3 className="mb-1 text-base font-semibold">{t("evalLab.articleTaskCostBaselines")}</h3>
      <p className="mb-4 text-sm text-slate-500">{t("evalLab.costBaselineHelp")}</p>
      <div className="mb-4 flex flex-wrap items-end gap-3">
        <label className="block min-w-0 flex-[1_1_15rem] text-sm sm:max-w-xs">
          {t("evalLab.taskPurpose")}
          <select className="field block" value={costPurpose} onChange={(event) => { setCostPurpose(event.target.value); setSelectedCostWindow(""); }}>
            {["facts", "facts_localization", "facts_check", "facts_check_precheck", "faithfulness_check", "faithfulness_check_precheck", "summary"].map((purpose) => (
              <option value={purpose} key={purpose}>{evalLabValueLabel(purpose, t)}</option>
            ))}
          </select>
        </label>
        <label className="block min-w-0 flex-[1_1_15rem] text-sm sm:max-w-xs">
          {t("evalLab.baselinePeriod")}
          <select className="field block" value={costBaselinePeriod?.id ?? ""} onChange={(event) => setSelectedCostWindow(event.target.value)} disabled={busy || costWindows.length === 0}>
            <option value="">{t(costWindows.length ? "evalLab.selectEligibleCostWindow" : "evalLab.noEligibleCostWindow")}</option>
            {costWindows.map((window) => <option key={window.id} value={window.id}>{window.start} – {window.end}</option>)}
          </select>
        </label>
        <button type="button" className="button-primary" disabled={busy || !costBaselinePeriod} onClick={createCostBaseline}>
          {t("evalLab.createCostBaseline")}
        </button>
      </div>
      {!costBaselines.length ? <p className="text-sm text-slate-500">{t("evalLab.noAnalyticsData")}</p> : (
        <ul className="space-y-2">
          {costBaselines.map((row) => (
            <li key={row.id} className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-slate-200 p-3 text-sm dark:border-slate-700">
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-2">
                  <strong className="font-medium">{evalLabValueLabel(row.purpose, t)}</strong>
                  <span className="chip">{evalLabValueLabel(row.status, t)}</span>
                </div>
                <dl className="mt-2 flex flex-wrap gap-x-4 gap-y-2 text-xs">
                  <div>
                    <dt className="text-slate-500">{t("evalLab.baselinePeriod")}</dt>
                    <dd className="tabular-nums">{row.period_start} – {row.period_end}</dd>
                  </div>
                  <div>
                    <dt className="text-slate-500">{t("evalLab.field.cost_per_article_usd")}</dt>
                    <dd className="tabular-nums">${row.baseline_cost_per_article_usd.toFixed(4)}</dd>
                  </div>
                  <div>
                    <dt className="text-slate-500">{t("evalLab.field.pricing_definition_version")}</dt>
                    <dd>{row.pricing_definition_version ?? "—"}</dd>
                  </div>
                </dl>
              </div>
              {row.status === "pending_review" && (
                <div className="flex flex-wrap gap-2">
                  <button type="button" className="button-primary" disabled={busy} onClick={() => reviewCostBaseline(row, "approve")}>{t("evalLab.approveCostBaseline")}</button>
                  <button type="button" className="button-secondary" disabled={busy} onClick={() => reviewCostBaseline(row, "reject")}>{t("evalLab.rejectCostBaseline")}</button>
                </div>
              )}
            </li>
          ))}
        </ul>
      )}
    </section>
    <section className="rounded-2xl border border-slate-200 bg-white p-4 dark:border-slate-700 dark:bg-slate-900 md:p-5">
      <h3 className="mb-1 text-base font-semibold">{t("evalLab.rollingSampling")}</h3><p className="mb-3 text-sm text-slate-500">{t("evalLab.rollingSamplingHelp")}</p>
      <div className="mb-4 flex flex-wrap items-end gap-3"><label className="text-sm">{t("evalLab.asOfDate")}<input type="date" className="field mt-1 block" value={asOf} onChange={(event) => setAsOf(event.target.value)} /></label><label className="text-sm">{t("evalLab.samplingSeed")}<input className="field mt-1 block" value={seed} onChange={(event) => setSeed(event.target.value)} /></label><button className="button-primary" disabled={busy || !datasetId || !seed.trim()} onClick={() => void perform(async () => { const result = await api.createEvalRollingVersion(datasetId, asOf, seed.trim()); if (typeof result.id === "string") onVersionCreated(result.id); })}>{t("evalLab.createRollingDraft")}</button></div>
      {rolling.length ? <div className="overflow-x-auto"><table className="w-full min-w-[560px] text-left text-sm"><thead><tr>{["dataset_version_id", "period_start", "period_end", "population_count", "target_count", "seed"].map((key) => <th className="border-b px-3 py-2 font-medium text-slate-500" key={key}>{evalLabFieldLabel(key, t)}</th>)}</tr></thead><tbody>{rolling.map((row, index) => <tr className="border-b last:border-0" key={String(row.dataset_version_id ?? index)}>{["dataset_version_id", "period_start", "period_end", "population_count", "target_count", "seed"].map((key) => <td className="px-3 py-2" key={key}>{row[key] == null ? "—" : key === "seed" ? String(row[key]) : evalLabValueLabel(String(row[key]), t)}</td>)}</tr>)}</tbody></table></div> : <p className="text-sm text-slate-500">{t("evalLab.noRollingVersions")}</p>}
    </section>
  </div>;
}
