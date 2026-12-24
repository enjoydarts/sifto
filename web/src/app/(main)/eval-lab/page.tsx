"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { AlertTriangle, BarChart3, Beaker, Database, Play, RefreshCw, ShieldCheck } from "lucide-react";
import { PageHeader } from "@/components/ui/page-header";
import { PageTransition } from "@/components/page-transition";
import { useI18n } from "@/components/i18n-provider";
import { useToast } from "@/components/toast-provider";
import { api, EvalAlert, EvalDataset, EvalItem, EvalLabAlertChannelSettings, EvalLabAlertDelivery, EvalLeadingSettings, EvalRun, EvalRunComparison, EvalRunResult, EvalSchedule, EvalSignal, EvalTarget, EvalVersion } from "@/lib/api";
import { CartesianGrid, Legend, Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import { DisplayValue, EvalLabAnalyticsPanels } from "./analytics-panels";
import { AlertNotifications } from "./alert-notifications";
import { JevShadowPanel } from "./jev-shadow-panel";
import { EvalLabBudgetSummary, EvalLabDeliveryState } from "./audit-summary-panels";
import { evalLabFieldLabel, evalLabMetricLabel, evalLabValueLabel, formatReviewWorkloadRate } from "./analytics-labels";

type Tab = "overview" | "datasets" | "runs" | "compare" | "insights" | "alerts";
const tabs: Tab[] = ["overview", "datasets", "runs", "compare", "insights", "alerts"];
const reviewWorkloadVersion = "review-workload-v1";
const runHashFields = ["dataset_hash", "case_set_hash", "prompt_hash", "rubric_hash", "format_hash", "decision_rules_hash", "execution_config_hash", "request_hash", "comparison_fingerprint"] as const;
const getProductionSeriesKey = (signal: EvalSignal) => [signal.evaluation_type, signal.provider, signal.model_id, signal.comparison_fingerprint].join("|");
const initialSchedule: EvalSchedule = { enabled: false, target_version_ids: [], case_limit: 100, call_limit: 200, group_cost_limit: 1, daily_cost_limit: 2, cron: "0 3 * * *", timezone: "Asia/Tokyo" };
const evalValue = (value: unknown, t: (key: string) => string) => typeof value === "string" ? evalLabValueLabel(value, t) : value == null ? "—" : String(value);

export default function EvalLabPage() {
  const { t, locale } = useI18n();
  const { showToast } = useToast();
  const [tab, setTab] = useState<Tab>("overview");
  const [lookback, setLookback] = useState(30);
  const [manualMode, setManualMode] = useState("candidate_compare");
  const [allowed, setAllowed] = useState<boolean | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [datasets, setDatasets] = useState<EvalDataset[]>([]);
  const [versions, setVersions] = useState<EvalVersion[]>([]);
  const [items, setItems] = useState<EvalItem[]>([]);
  const [targets, setTargets] = useState<EvalTarget[]>([]);
  const [targetConfigs, setTargetConfigs] = useState<Record<string, string>>({});
  const [newTarget, setNewTarget] = useState({ name: "", provider: "d1", model_id: "", config: '{"max_output_tokens":512,"unknown_cost_cap_usd":0}' });
  const [runs, setRuns] = useState<EvalRun[]>([]);
  const [selectedRunId, setSelectedRunId] = useState("");
  const [runResults, setRunResults] = useState<EvalRunResult[]>([]);
  const [alerts, setAlerts] = useState<EvalAlert[]>([]);
  const [alertChannels, setAlertChannels] = useState<EvalLabAlertChannelSettings | null>(null);
  const [alertDeliveries, setAlertDeliveries] = useState<EvalLabAlertDelivery[]>([]);
  const [budgetReport, setBudgetReport] = useState<Awaited<ReturnType<typeof api.getEvalLabBudget>> | null>(null);
  const [deliverySummary, setDeliverySummary] = useState<Awaited<ReturnType<typeof api.getEvalLabDeliverySummary>> | null>(null);
  const [linkedAlertId, setLinkedAlertId] = useState("");
  const [signals, setSignals] = useState<EvalSignal[]>([]);
  const [changePoints, setChangePoints] = useState<Record<string, unknown>[]>([]);
  const [schedule, setSchedule] = useState<EvalSchedule>(initialSchedule);
  const [leadingSettings, setLeadingSettings] = useState<EvalLeadingSettings>({ enabled: false, cusum_allowance: 0.05, cusum_threshold: 0.25 });
  const [datasetId, setDatasetId] = useState("");
  const [versionId, setVersionId] = useState("");
  const [itemId, setItemId] = useState("");
  const [newDatasetName, setNewDatasetName] = useState("");
  const [jsonInput, setJsonInput] = useState("");
  const [baselineRun, setBaselineRun] = useState("");
  const [candidateRun, setCandidateRun] = useState("");
  const [comparison, setComparison] = useState<{ baselineRunId: string; candidateRunId: string; result: EvalRunComparison } | null>(null);
  const compareRequestId = useRef(0);
  const [itemEdits, setItemEdits] = useState<Record<string, Partial<EvalItem>>>({});
  const [importPreview, setImportPreview] = useState<number | null>(null);
  const [workload, setWorkload] = useState<Awaited<ReturnType<typeof api.getEvalEscalationWorkload>>>([]);
  const [productionBaselines, setProductionBaselines] = useState<Awaited<ReturnType<typeof api.getEvalLeadingBaselines>>>([]);
  const [productionPairBaselines, setProductionPairBaselines] = useState<Awaited<ReturnType<typeof api.getEvalProductionPairBaselines>>>([]);
  const [pairBaselineLoadError, setPairBaselineLoadError] = useState("");
  const [period, setPeriod] = useState({ start: "", end: "" });
  const [workloadBaselineType, setWorkloadBaselineType] = useState("facts");
  const [baselines, setBaselines] = useState<Awaited<ReturnType<typeof api.getEvalBaselines>>>([]);
  const [upgradeReviews, setUpgradeReviews] = useState<Awaited<ReturnType<typeof api.getEvalUpgradeReviews>>>([]);
  const [jevShadow, setJevShadow] = useState<Awaited<ReturnType<typeof api.getEvalJevShadow>> | null>(null);
  const [baselineFingerprint, setBaselineFingerprint] = useState("");
  const [signalFingerprint, setSignalFingerprint] = useState("");
  const [focusDate, setFocusDate] = useState("");
  const [todayDateJST, setTodayDateJST] = useState("");
  const [investigationAlert, setInvestigationAlert] = useState<EvalAlert | null>(null);
  const [busy, setBusy] = useState(false);
  const [compareBusy, setCompareBusy] = useState(false);
  const selectedItem = items.find((item) => item.id === itemId) ?? null;
  const scheduleHasEligibleTargets = schedule.target_version_ids.length > 0
    && schedule.target_version_ids.every((id) => targets.some((target) => target.id === id && target.enabled && Boolean(target.approved_at)));
  const { case_limit: caseLimit = 0, call_limit: callLimit = 0, group_cost_limit: groupBudget = 0, daily_cost_limit: dailyBudget = 0 } = schedule;
  const scheduleLimitsValid = Number.isInteger(caseLimit) && caseLimit >= 1 && caseLimit <= 2000
    && Number.isInteger(callLimit) && callLimit >= 1 && callLimit <= 5000
    && Number.isFinite(groupBudget) && groupBudget > 0 && groupBudget <= 1000
    && Number.isFinite(dailyBudget) && dailyBudget > 0 && dailyBudget <= 1000
    && groupBudget <= dailyBudget;
  const scheduleMissingSelection = !schedule.dataset_version_id || !scheduleHasEligibleTargets;
  const scheduleTooManyTargets = schedule.target_version_ids.length > 8;
  const scheduleInvalid = !scheduleLimitsValid || scheduleTooManyTargets || (schedule.enabled && scheduleMissingSelection);
  const monitoringRulesValid = Number.isFinite(leadingSettings.cusum_allowance) && leadingSettings.cusum_allowance > 0 && leadingSettings.cusum_allowance < 1
    && Number.isFinite(leadingSettings.cusum_threshold) && leadingSettings.cusum_threshold > 0 && leadingSettings.cusum_threshold <= 10;

  const reviewedItem = selectedItem ? { ...selectedItem, ...itemEdits[selectedItem.id] } : null;
  const editItem = (changes: Partial<EvalItem>) => {
    if (selectedItem) setItemEdits((current) => ({ ...current, [selectedItem.id]: { ...current[selectedItem.id], ...changes } }));
  };

  const loadAll = useCallback(async () => {
    try {
      const capability = await api.getEvalLabCapabilities();
      setAllowed(capability.can_manage_eval_lab);
      if (!capability.can_manage_eval_lab) return;
      const start = new Date(Date.now() + 9 * 3600000 - lookback * 86400000).toISOString().slice(0, 10);
      const pairBaselinePromise = api.getEvalProductionPairBaselines().then((rows) => {
        setPairBaselineLoadError("");
        return rows;
      }, (error) => {
        setPairBaselineLoadError(String(error));
        return [];
      });
      const [datasetRows, targetRows, runRows, alertRows, signalRows, changePointRows, scheduleRow, leadingSettingsRow, baselineRows, upgradeRows, productionBaselineRows, pairBaselineRows, workloadRows, channelSettings, deliveries, shadowReport, budget, delivery] = await Promise.all([
        api.getEvalDatasets(), api.getEvalTargets(), api.getEvalRuns(), api.getEvalAlerts(), api.getEvalSignals(start), api.getEvalChangePoints(start), api.getEvalSchedule(), api.getEvalLeadingSettings(), api.getEvalBaselines(), api.getEvalUpgradeReviews(), api.getEvalLeadingBaselines(), pairBaselinePromise, api.getEvalEscalationWorkload(start), api.getEvalLabAlertChannels().catch(() => null), api.getEvalLabAlertDeliveries().catch(() => []), api.getEvalJevShadow().catch(() => null),
        api.getEvalLabBudget().catch(() => null), api.getEvalLabDeliverySummary().catch(() => null),
      ]);
      setDatasets(datasetRows); setTargets(targetRows); setRuns(runRows); setAlerts(alertRows); setAlertChannels(channelSettings); setAlertDeliveries(deliveries ?? []); setSignals(signalRows ?? []); setChangePoints(changePointRows ?? []); setSchedule(scheduleRow); setLeadingSettings(leadingSettingsRow);
      setBaselines(baselineRows); setUpgradeReviews(upgradeRows); setProductionBaselines(productionBaselineRows ?? []); setWorkload(workloadRows);
      setProductionPairBaselines(pairBaselineRows ?? []);
      setJevShadow(shadowReport);
      setBudgetReport(budget); setDeliverySummary(delivery);
      setTargetConfigs((current) => ({ ...Object.fromEntries(targetRows.map((target) => [target.id, JSON.stringify(target.config?.target ?? { max_output_tokens: 512, unknown_cost_cap_usd: 0 }, null, 2)])), ...current }));
      setDatasetId((current) => current || datasetRows[0]?.id || "");
    } catch (e) { setError(String(e)); }
    finally { setLoading(false); }
  }, [lookback]);

  useEffect(() => {
    const initial = window.setTimeout(() => {
      setTodayDateJST(new Date(Date.now() + 9 * 3600000).toISOString().slice(0, 10));
      const params = new URLSearchParams(window.location.search);
      const alertId = params.get("alert");
      if (alertId) {
        setLinkedAlertId(alertId);
        setTab("alerts");
      } else if (params.get("tab") === "compare") {
        setTab("compare");
      }
    }, 0);
    return () => window.clearTimeout(initial);
  }, []);
  useEffect(() => {
    const initial = window.setTimeout(() => void loadAll(), 0);
    return () => window.clearTimeout(initial);
  }, [loadAll]);
  useEffect(() => {
    if (linkedAlertId && tab === "alerts" && !loading) document.getElementById(`eval-alert-${linkedAlertId}`)?.scrollIntoView({ block: "center" });
  }, [linkedAlertId, tab, loading]);
  useEffect(() => {
    if (!datasetId) return;
    let current = true;
    api.getEvalVersions(datasetId).then((rows) => {
      if (!current) return;
      setVersions(rows); setVersionId((id) => rows.some((version) => version.id === id) ? id : rows[0]?.id ?? "");
    }).catch((e) => { if (current) setError(String(e)); });
    return () => { current = false; };
  }, [datasetId]);
  useEffect(() => {
    if (!versionId) return;
    let current = true;
    api.getEvalItems(versionId).then((rows) => {
      if (!current) return;
      setItems(rows); setItemId((id) => rows.some((item) => item.id === id) ? id : rows[0]?.id ?? "");
    }).catch((e) => { if (current) setError(String(e)); });
    return () => { current = false; };
  }, [versionId]);

  const act = async (operation: () => Promise<unknown>, successKey: string) => {
    setBusy(true); setError("");
    try { await operation(); showToast(t(successKey), "success"); await loadAll(); }
    catch (e) { setError(String(e)); }
    finally { setBusy(false); }
  };
  const referenceShadowRun = runs.find((run) => run.id === baselineRun);
  const candidateShadowRun = runs.find((run) => run.id === candidateRun);
  const canStartShadow = Boolean(referenceShadowRun && candidateShadowRun && referenceShadowRun.status === "completed" && candidateShadowRun.status === "completed" && referenceShadowRun.id !== candidateShadowRun.id && referenceShadowRun.run_mode === "candidate_compare" && candidateShadowRun.run_mode === "candidate_compare" && referenceShadowRun.experiment_group_id && referenceShadowRun.experiment_group_id === candidateShadowRun.experiment_group_id && referenceShadowRun.dataset_version_id === candidateShadowRun.dataset_version_id && referenceShadowRun.requested_model === "jev-1.14.0" && candidateShadowRun.requested_model === "jev-1.16.0");
  const refreshJevShadow = async () => { try { setJevShadow(await api.getEvalJevShadow()); } catch (e) { setError(String(e)); } };
  const startJevShadow = () => act(async () => { setJevShadow(await api.startEvalJevShadow(baselineRun, candidateRun)); }, "evalLab.saved");
  const stopJevShadow = () => act(async () => { setJevShadow(await api.stopEvalJevShadow()); }, "evalLab.saved");
  const refreshItems = async () => { if (versionId) setItems(await api.getEvalItems(versionId)); };
  const createDataset = () => act(async () => {
    const created = await api.createEvalDataset({ name: newDatasetName.trim(), description: "", evaluation_type: "faithfulness" });
    setDatasetId(created.id); setNewDatasetName("");
  }, "evalLab.saved");
  const createVersion = () => act(async () => {
    const version = await api.createEvalVersion(datasetId, selectedVersion?.id);
    setVersions(await api.getEvalVersions(datasetId));
    setVersionId(version.id);
  }, "evalLab.saved");
  const importItems = (preview: boolean) => act(async () => {
    const value = JSON.parse(jsonInput) as EvalItem | EvalItem[] | { items: EvalItem[] };
    const candidates = Array.isArray(value) ? value : "items" in value ? value.items : [value];
    const result = await api.importEvalItems(versionId, candidates, preview);
    setImportPreview(preview ? result.items.length : null);
    if (!preview) { setJsonInput(""); await refreshItems(); }
  }, preview ? "evalLab.previewValidated" : "evalLab.imported");
  const exportItems = () => act(async () => {
    const file = await api.exportEvalItems(versionId);
    const url = URL.createObjectURL(new Blob([JSON.stringify(file, null, 2)], { type: "application/json" }));
    const link = document.createElement("a");
    link.href = url;
    link.download = "evaluation-lab-cases.json";
    link.click();
    URL.revokeObjectURL(url);
  }, "evalLab.exported");
  const approveItem = (id: string) => act(async () => { await api.approveEvalItem(id); await refreshItems(); }, "evalLab.approved");
  const saveItem = () => reviewedItem && act(async () => {
    const { id, case_key, evaluation_type, source_snapshot, facts_snapshot, candidate_snapshot, extra_context,
      expected_truth, expected_action, severity, issue_tags, expected_reason, origin, origin_ref } = reviewedItem;
    await api.updateEvalItem(versionId, id, { case_key, evaluation_type, source_snapshot, facts_snapshot: facts_snapshot.map((fact) => fact.trim()).filter(Boolean), candidate_snapshot, extra_context,
      expected_truth, expected_action, severity, issue_tags, expected_reason, origin, origin_ref });
    setItemEdits((current) => ({ ...current, [id]: {} }));
    await refreshItems();
  }, "evalLab.saved");
  const publishVersion = () => act(async () => { await api.publishEvalVersion(versionId); setVersions(await api.getEvalVersions(datasetId)); }, "evalLab.published");
  const archiveVersion = () => act(async () => { await api.archiveEvalVersion(versionId); setVersions(await api.getEvalVersions(datasetId)); }, "evalLab.saved");
  const estimateConfirmation = (estimate: { estimated_cost_usd: number; planned_count?: number; within_limits?: boolean }) => {
    if (!estimate.within_limits) throw new Error(t("evalLab.overBudget"));
    return window.confirm(t("evalLab.confirmEstimate").replace("{count}", String(estimate.planned_count ?? 0)).replace("{cost}", estimate.estimated_cost_usd.toFixed(4)));
  };
  const startRun = async () => {
    if (!schedule.dataset_version_id || !schedule.target_version_ids.length) return;
    const body = { dataset_version_id: schedule.dataset_version_id, target_version_ids: schedule.target_version_ids, run_mode: manualMode, request_id: crypto.randomUUID() };
    setBusy(true);
    setError("");
    try {
      if (!estimateConfirmation(await api.createEvalRun({ ...body, estimate_only: true }))) return;
      const response = await api.createEvalRun(body);
      setRuns((current) => [...(response.runs ?? []), ...current]);
      showToast(t("evalLab.runQueued"), "success");
    } catch (e) { setError(String(e)); }
    finally { setBusy(false); }
  };
  const confirmRun = async () => {
    setBusy(true);
    setError("");
    try {
      const requestId = crypto.randomUUID();
      if (!estimateConfirmation(await api.confirmEvalRun(selectedRunId, requestId, true))) return;
      await api.confirmEvalRun(selectedRunId, requestId, false);
      showToast(t("evalLab.runQueued"), "success");
      await loadAll();
    } catch (e) { setError(String(e)); }
    finally { setBusy(false); }
  };
  const createGoldenCandidate = () => {
    const reason = window.prompt(t("evalLab.goldenCandidateReason"));
    if (reason?.trim()) void act(() => api.activateEvalBaseline({ comparison_fingerprint: selectedGoldenFingerprint ?? "", reason: reason.trim() }), "evalLab.saved");
  };
  const saveUpgradeReview = (baselineRunId: string, candidateRunId: string, status: string) => {
    const reason = window.prompt(t("evalLab.reviewReason"));
    if (reason?.trim()) void act(() => api.saveEvalUpgradeReview({ baseline_run_id: baselineRunId, candidate_run_id: candidateRunId, status, reason }), "evalLab.saved");
  };
  const runCompare = async () => {
    if (!baselineRun || !candidateRun) return;
    const requestId = ++compareRequestId.current;
    const baselineRunId = baselineRun;
    const candidateRunId = candidateRun;
    setCompareBusy(true);
    try {
      const result = await api.compareEvalRuns(baselineRunId, candidateRunId);
      if (requestId === compareRequestId.current) setComparison({ baselineRunId, candidateRunId, result });
    }
    catch (e) { if (requestId === compareRequestId.current) setError(String(e)); }
    finally { if (requestId === compareRequestId.current) setCompareBusy(false); }
  };
  const selectCompareRun = (which: "baseline" | "candidate", runId: string) => {
    compareRequestId.current++;
    setComparison(null);
    setCompareBusy(false);
    if (which === "baseline") setBaselineRun(runId);
    else setCandidateRun(runId);
  };
  const openRun = async (runId: string) => {
    setSelectedRunId(runId);
    try { setRunResults(await api.getEvalRunResults(runId)); }
    catch (e) { setError(String(e)); }
  };
  const inspectAlert = (alert: EvalAlert) => {
    if (alert.signal_source === "golden" && alert.run_id) {
      setTab("runs");
      void openRun(alert.run_id);
      return;
    }
    setInvestigationAlert(alert);
    setFocusDate(alert.observed_local_date ?? "");
    setTab("insights");
  };
  const setAlertChannel = (channel: "email" | "push", enabled: boolean) => act(async () => {
    setAlertChannels(await api.setEvalLabAlertChannel(channel, enabled));
  }, "evalLab.saved");
  const approveTarget = (target: EvalTarget) => act(async () => {
    const config = JSON.parse(targetConfigs[target.id] ?? "{}") as Record<string, unknown>;
    await api.updateEvalTarget(target.id, { name: target.name, provider: target.provider, model_id: target.model_id, evaluation_type: target.evaluation_type, config: { max_output_tokens: Number(config.max_output_tokens ?? 0), unknown_cost_cap_usd: Number(config.unknown_cost_cap_usd ?? 0), decision_policy: config.decision_policy }, enabled: true, approve: true });
    setTargetConfigs((current) => ({ ...current, [target.id]: JSON.stringify(config, null, 2) }));
  }, "evalLab.targetApproved");
  const createTarget = () => act(async () => {
    const config = JSON.parse(newTarget.config) as Record<string, unknown>;
    const target = await api.createEvalTarget({ name: newTarget.name, provider: newTarget.provider, model_id: newTarget.model_id, evaluation_type: "faithfulness", config: { max_output_tokens: Number(config.max_output_tokens ?? 512), unknown_cost_cap_usd: Number(config.unknown_cost_cap_usd ?? 0), decision_policy: config.decision_policy }, enabled: true, approve: true });
    setTargetConfigs((current) => ({ ...current, [target.id]: JSON.stringify(config, null, 2) }));
    setNewTarget({ name: "", provider: "d1", model_id: "", config: '{"max_output_tokens":512,"unknown_cost_cap_usd":0}' });
  }, "evalLab.targetApproved");
  const deleteTarget = (target: EvalTarget) => {
    if (target.can_delete !== true) return;
    const confirmation = t("evalLab.confirmDeleteTarget")
      .replace("{name}", target.name)
      .replace("{provider}", target.provider)
      .replace("{model}", target.model_id);
    if (window.confirm(confirmation)) void act(() => api.deleteEvalTarget(target.id), "evalLab.targetDeleted");
  };

  const selectedVersion = versions.find((v) => v.id === versionId);
  const reviewedCount = items.filter((item) => item.review_status === "approved").length;
  const criticalAlerts = alerts.filter((alert) => alert.status === "open" && alert.severity === "critical").length;
  const analyticsEnd = todayDateJST ? new Date(new Date(`${todayDateJST}T00:00:00Z`).getTime() - 86400000).toISOString().slice(0, 10) : "";
  const analyticsStart = todayDateJST ? new Date(new Date(`${todayDateJST}T00:00:00Z`).getTime() - lookback * 86400000).toISOString().slice(0, 10) : "";
  const productionSeries = [...new Map(signals.filter((signal) => signal.comparison_fingerprint).map((signal) => [
    getProductionSeriesKey(signal), [signal.evaluation_type, signal.model_id, signal.comparison_fingerprint?.slice(0, 14)].filter(Boolean).join(" · "),
  ])).entries()];
  const selectedSignalFingerprint = signalFingerprint || productionSeries[0]?.[0];
  const selectedSignals = signals.filter((signal) => getProductionSeriesKey(signal) === selectedSignalFingerprint).sort((a, b) => a.local_date.localeCompare(b.local_date));
  const latestSignal = selectedSignals.at(-1);
  const goldenSeries = [...new Map(runs.filter((run) => run.run_mode === "pinned_daily" && run.comparison_fingerprint).map((run) => [run.comparison_fingerprint!, run.requested_model ?? run.comparison_fingerprint!])).entries()];
  const selectedGoldenFingerprint = baselineFingerprint || goldenSeries[0]?.[0];
  const goldenSignals = runs.filter((run) => run.run_mode === "pinned_daily" && run.status === "completed" && run.comparison_fingerprint === selectedGoldenFingerprint)
    .map((run) => ({ local_date: run.scheduled_for ?? "", pass_rate: run.aggregate_metrics?.pass_rate })).sort((a, b) => a.local_date.localeCompare(b.local_date));
  const openRunRow = runs.find((run) => run.id === selectedRunId);
  const fmtDate = (value?: string) => value ? new Intl.DateTimeFormat(locale === "ja" ? "ja-JP" : "en-US", { dateStyle: "medium", timeStyle: "short", timeZone: "Asia/Tokyo" }).format(new Date(value)) : "—";
  const pct = (value?: number) => value == null ? "—" : `${(value * 100).toFixed(1)}%`;

  if (allowed === false) return <PageTransition><PageHeader title={t("evalLab.title")} description={t("evalLab.forbidden")} /></PageTransition>;
  return <PageTransition>
    <PageHeader title={t("evalLab.title")} description={t("evalLab.description")} />
    <div className="mt-5 flex flex-wrap items-center justify-between gap-3">
      <div className="flex flex-wrap gap-2" role="tablist">{tabs.map((key) => <button key={key} role="tab" aria-selected={tab === key} onClick={() => setTab(key)} className={`rounded-full px-4 py-2 text-sm ${tab === key ? "bg-slate-900 text-white dark:bg-white dark:text-slate-900" : "border border-slate-200 text-slate-600 dark:border-slate-700 dark:text-slate-300"}`}>{t(`evalLab.tab.${key}`)}</button>)}</div>
      <button onClick={() => { setLoading(true); void loadAll(); }} disabled={loading} className="inline-flex items-center gap-2 rounded-lg border px-3 py-2 text-sm"><RefreshCw size={15} />{t("evalLab.refresh")}</button>
    </div>
    {error && <div role="alert" className="mt-4 rounded-xl border border-red-300 bg-red-50 p-3 text-sm text-red-800 dark:bg-red-950/30 dark:text-red-200">{error}</div>}
    {loading ? <p className="py-12 text-center text-sm text-slate-500">{t("evalLab.loading")}</p> : <>
      {tab === "overview" && <section className="mt-5 space-y-5">
        <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
          <Metric icon={ShieldCheck} label={t("evalLab.scheduleStatus")} value={schedule.enabled ? t("evalLab.enabled") : t("evalLab.disabled")} note={`${schedule.cron} · ${schedule.timezone}`} />
          <Metric icon={Play} label={t("evalLab.latestRun")} value={runs[0] ? evalValue(runs[0].status, t) : t("evalLab.noRuns")} note={runs[0] ? fmtDate(runs[0].finished_at ?? runs[0].started_at) : t("evalLab.emptyState")} />
          <Metric icon={BarChart3} label={t("evalLab.productionPassRate")} value={pct(latestSignal?.pass_rate)} note={`${latestSignal?.model_id ?? "—"} · ${latestSignal?.valid_count ?? 0} ${t("evalLab.samples")}`} />
          <Metric icon={AlertTriangle} label={t("evalLab.openAlerts")} value={String(alerts.filter((alert) => alert.status === "open").length)} note={criticalAlerts ? `${criticalAlerts} ${t("evalLab.critical")}` : t("evalLab.noCriticalAlerts")} />
        </div>
        <div className="grid gap-4 xl:grid-cols-2">
          <Panel title={t("evalLab.leadingIndicators")} icon={BarChart3}>
            <label className="mb-2 inline-flex items-center gap-2 text-sm">{t("evalLab.reportingWindow")}
              <select value={lookback} onChange={(event) => setLookback(Number(event.target.value))} className="field">
                {[7, 30, 90].map((days) => <option key={days} value={days}>{t("evalLab.days").replace("{count}", String(days))}</option>)}
              </select>
            </label>
            <div className="overflow-x-auto"><table className="w-full min-w-[650px] text-left text-sm"><thead><tr>{["date", "source", "model", "pass", "requested", "dispatched", "completed", "coverage", "cost"].map((key) => <th key={key} className="border-b px-3 py-2 font-medium text-slate-500">{t(`evalLab.col.${key}`)}</th>)}</tr></thead><tbody>{selectedSignals.slice(-10).reverse().map((signal, i) => <tr key={`${signal.local_date}-${signal.comparison_fingerprint}-${i}`} className="border-b last:border-0"><td className="px-3 py-2">{signal.local_date.slice(0, 10)}</td><td className="px-3 py-2">{evalValue(signal.signal_source, t)}</td><td className="max-w-36 truncate px-3 py-2">{signal.model_id ?? "—"}</td><td className="px-3 py-2">{pct(signal.pass_rate)}</td><td className="px-3 py-2">{pct(signal.review_requested_rate)}</td><td className="px-3 py-2">{pct(signal.review_dispatched_rate)}</td><td className="px-3 py-2">{pct(signal.review_completed_rate)}</td><td className="px-3 py-2">{pct(signal.followup_coverage)}</td><td className="px-3 py-2">{signal.avg_cost_usd == null ? "—" : `$${signal.avg_cost_usd.toFixed(3)}`}</td></tr>)}</tbody></table>{!signals.length && <Empty text={t("evalLab.emptyState")} />}</div>
          </Panel>
          <Panel title={t("evalLab.recentRuns")} icon={Beaker}><RunTable runs={runs.slice(0, 8)} t={t} fmtDate={fmtDate} /></Panel>
        </div>
        <Panel title={t("evalLab.scheduleSettings")} icon={ShieldCheck}>
          <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-4">
            <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={schedule.enabled} onChange={(e) => setSchedule({ ...schedule, enabled: e.target.checked })} />{t("evalLab.enableSchedule")}</label>
            <label className="text-sm">{t("evalLab.cron")}<input className="mt-1 w-full rounded-lg border border-slate-300 bg-transparent px-3 py-2 dark:border-slate-700" value={schedule.cron} readOnly /></label>
            <label className="text-sm">{t("evalLab.timezone")}<input className="mt-1 w-full rounded-lg border border-slate-300 bg-transparent px-3 py-2 dark:border-slate-700" value={schedule.timezone} readOnly /></label>
            <label className="text-sm">{t("evalLab.datasetVersion")}<select className="mt-1 w-full rounded-lg border border-slate-300 bg-transparent px-3 py-2 dark:border-slate-700" value={schedule.dataset_version_id ?? ""} onChange={(e) => setSchedule({ ...schedule, dataset_version_id: e.target.value || undefined })}><option value="">{t("evalLab.select")}</option>{versions.filter((v) => v.status === "published").map((v) => <option key={v.id} value={v.id}>{v.version} · {v.item_count}</option>)}</select></label>
            <label className="text-sm md:col-span-2">{t("evalLab.targets")}<select multiple className="mt-1 h-24 w-full rounded-lg border border-slate-300 bg-transparent px-3 py-2 dark:border-slate-700" value={schedule.target_version_ids} onChange={(e) => setSchedule({ ...schedule, target_version_ids: Array.from(e.target.selectedOptions, (option) => option.value) })}>{targets.map((target) => <option key={target.id} value={target.id} disabled={!target.enabled || !target.approved_at}>{target.name} · {target.provider}/{target.model_id}{!target.approved_at ? ` · ${t("evalLab.notApproved")}` : ""}</option>)}</select><span className="mt-1 block text-xs text-slate-500">{t("evalLab.targetApprovalHelp")}</span></label>
            <NumberField label={t("evalLab.caseLimit")} value={schedule.case_limit} min={1} max={2000} step={1} onChange={(value) => setSchedule({ ...schedule, case_limit: value })} />
            <NumberField label={t("evalLab.callLimit")} value={schedule.call_limit} min={1} max={5000} step={1} onChange={(value) => setSchedule({ ...schedule, call_limit: value })} />
            <NumberField label={t("evalLab.groupBudget")} value={schedule.group_cost_limit} onChange={(value) => setSchedule({ ...schedule, group_cost_limit: value })} />
            <NumberField label={t("evalLab.dailyBudget")} value={schedule.daily_cost_limit} onChange={(value) => setSchedule({ ...schedule, daily_cost_limit: value })} />
          </div>
          {schedule.enabled && scheduleMissingSelection && <p className="mt-2 text-xs text-amber-700 dark:text-amber-300" role="status">{t("evalLab.scheduleNeedsConfig")}</p>}
          {scheduleTooManyTargets && <p className="mt-2 text-xs text-amber-700 dark:text-amber-300" role="status">{t("evalLab.scheduleTooManyTargets")}</p>}
          {!scheduleLimitsValid && <p className="mt-2 text-xs text-amber-700 dark:text-amber-300" role="status">{t("evalLab.scheduleInvalidLimits")}</p>}
          <div className="mt-4 flex flex-wrap gap-2"><button disabled={busy || scheduleInvalid} onClick={() => void act(() => api.updateEvalSchedule(schedule), "evalLab.saved")} className="rounded-lg bg-slate-900 px-4 py-2 text-sm text-white disabled:opacity-50 dark:bg-white dark:text-slate-900">{t("evalLab.saveSchedule")}</button><button disabled={busy || !schedule.dataset_version_id || !schedule.target_version_ids.length} onClick={() => void startRun()} className="inline-flex items-center gap-2 rounded-lg border px-4 py-2 text-sm disabled:opacity-50"><Play size={15} />{t("evalLab.runNow")}</button>
            <select className="rounded-lg border px-2 text-sm" aria-label={t("evalLab.col.mode")} value={manualMode} onChange={(e) => setManualMode(e.target.value)}>
              <option value="candidate_compare">{t("evalLab.candidateRun")}</option><option value="current_config">{t("evalLab.currentConfig")}</option>
            </select><span className="self-center text-xs text-slate-500">{t("evalLab.scheduledDisabledNotice")}</span></div>
        </Panel>
        <Panel title={t("evalLab.auditBudgetTitle")} icon={BarChart3}><EvalLabBudgetSummary report={budgetReport} t={t} /></Panel>
        <Panel title={t("evalLab.productionMonitoring")} icon={BarChart3}>
          <div className="flex flex-wrap items-center justify-between gap-3"><label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={leadingSettings.enabled} onChange={(e) => setLeadingSettings({ ...leadingSettings, enabled: e.target.checked })} />{t("evalLab.enableLeadingSignals")}</label><button className="button-secondary" disabled={busy || !monitoringRulesValid} onClick={() => void act(() => api.updateEvalLeadingSettings(leadingSettings), "evalLab.saved")}>{t("evalLab.saveSchedule")}</button></div><div className="mt-3 grid gap-3 sm:grid-cols-2"><label className="text-sm">{t("evalLab.cusumAllowance")}<input type="number" min="0.001" max="0.999" step="0.01" className="field mt-1 block" value={leadingSettings.cusum_allowance} onChange={(e) => setLeadingSettings({ ...leadingSettings, cusum_allowance: Number(e.target.value) })} /></label><label className="text-sm">{t("evalLab.cusumThreshold")}<input type="number" min="0.001" max="10" step="0.01" className="field mt-1 block" value={leadingSettings.cusum_threshold} onChange={(e) => setLeadingSettings({ ...leadingSettings, cusum_threshold: Number(e.target.value) })} /></label></div><p className="mt-2 text-xs text-slate-500">{t("evalLab.leadingSettingsHelp")}</p>
        </Panel>
        <Panel title={t("evalLab.productionBaselines")} icon={ShieldCheck}>
          <div className="flex flex-wrap items-end gap-2">
            <label className="text-sm">{t("evalLab.baselineStart")}<input type="date" className="field" value={period.start} onChange={(e) => setPeriod({ ...period, start: e.target.value })} /></label>
            <label className="text-sm">{t("evalLab.baselineEnd")}<input type="date" className="field" value={period.end} onChange={(e) => setPeriod({ ...period, end: e.target.value })} /></label>
            <button className="button-secondary" disabled={busy || !period.start || !period.end} onClick={() => void act(() => api.backfillEvalLeadingSignals(period.start, period.end), "evalLab.saved")}>{t("evalLab.backfillSignals")}</button>
            <button className="button-secondary" disabled={busy || !period.start || !period.end || !latestSignal?.evaluation_type || !latestSignal.provider || !latestSignal.model_id || !latestSignal.comparison_fingerprint} onClick={() => {
              if (!latestSignal?.evaluation_type || !latestSignal.provider || !latestSignal.model_id || !latestSignal.comparison_fingerprint) return;
              const { evaluation_type, provider, model_id, comparison_fingerprint } = latestSignal;
              void act(() => api.createEvalLeadingBaseline(period.start, period.end, { evaluation_type, provider, model_id, comparison_fingerprint }), "evalLab.saved");
            }}>{t("evalLab.createBaselineCandidate")}</button>
          </div>
          <div className="mt-4 border-t border-slate-200 pt-3 dark:border-slate-700">
            <div className="flex flex-wrap items-end gap-2">
              <label className="text-sm">
                {t("evalLab.col.evaluation_type")}
                <select className="field" value={workloadBaselineType} onChange={(event) => setWorkloadBaselineType(event.target.value)}>
                  <option value="facts">{evalLabValueLabel("facts", t)}</option>
                  <option value="faithfulness">{evalLabValueLabel("faithfulness", t)}</option>
                </select>
              </label>
              <button type="button" className="button-secondary" disabled={busy || !period.start || !period.end || period.start > period.end} onClick={() => void act(() => api.createEvalLeadingBaseline(period.start, period.end, {
                evaluation_type: workloadBaselineType,
                provider: "review_workload",
                model_id: reviewWorkloadVersion,
                comparison_fingerprint: reviewWorkloadVersion,
              }), "evalLab.saved")}>
                {t("evalLab.createReviewWorkloadBaseline")}
              </button>
            </div>
            <p className="mt-2 text-xs text-slate-500">{t("evalLab.reviewWorkloadBaselineHelp")}</p>
          </div>
          <ul className="mt-4 space-y-2">{productionBaselines.map((baseline) => {
            const isWorkload = baseline.provider === "review_workload";
            return <li key={baseline.id} id={`eval-production-baseline-${baseline.id}`} className="flex scroll-mt-20 flex-wrap items-center gap-2 text-sm">
              <strong>{isWorkload ? `${t("evalLab.historicalWorkload")} · ${evalLabValueLabel(baseline.evaluation_type, t)}` : baseline.model_id}</strong>
              <span>{baseline.period_start.slice(0, 10)} – {baseline.period_end.slice(0, 10)} · {baseline.day_count} · {evalValue(baseline.status, t)}</span>
              {isWorkload && <span>{t("evalLab.col.logs_per_100")} {formatReviewWorkloadRate(baseline.logs_per_100_articles)}</span>}
              {baseline.config_unknown && <span className="chip">{t("evalLab.unknownConfig")}</span>}
              {baseline.status === "pending" && <button disabled={busy} className="button-secondary" onClick={() => {
                const reason = window.prompt(t("evalLab.baselineReason"));
                if (reason?.trim()) void act(() => api.approveEvalLeadingBaseline(baseline.id, reason), "evalLab.saved");
              }}>{t("evalLab.activateBaseline")}</button>}
            </li>;
          })}</ul>
          <div className="mt-5 border-t border-slate-200 pt-3 dark:border-slate-700">
            <h3 className="font-medium">{t("evalLab.pairBaselines")}</h3>
            <p className="mt-1 text-xs text-slate-500">{t("evalLab.pairBaselinesHelp")}</p>
            <ul className="mt-3 space-y-2">{productionPairBaselines.map((baseline) => {
              const fixedA = productionBaselines.find((fixed) => fixed.id === baseline.a_baseline_id);
              const fixedB = productionBaselines.find((fixed) => fixed.id === baseline.b_baseline_id);
              return <li key={baseline.id} className="flex flex-wrap items-center gap-2 rounded-lg border border-slate-200 p-2 text-sm dark:border-slate-700">
              <strong>{evalLabValueLabel(baseline.evaluation_type, t)}</strong>
              <span>{baseline.period_start.slice(0, 10)} – {baseline.period_end.slice(0, 10)} · {baseline.day_count} {t("evalLab.pairDays")}</span>
              <span>D1 {fixedA?.model_id ?? baseline.a_baseline_id.slice(0, 8)} · {fixedA?.comparison_fingerprint.slice(0, 12) ?? baseline.a_baseline_id.slice(0, 8)}</span>
              <span>Jev {fixedB?.model_id ?? baseline.b_baseline_id.slice(0, 8)} · {fixedB?.comparison_fingerprint.slice(0, 12) ?? baseline.b_baseline_id.slice(0, 8)}</span>
              <span>{t("evalLab.pairDisagreement")}: {(baseline.disagreement_rate * 100).toFixed(1)}% · n={baseline.sample_count}</span>
              <span className="chip">{evalValue(baseline.status, t)}</span>
              {baseline.status === "pending_review" && <>
                <button disabled={busy} className="button-secondary" onClick={() => {
                  const reason = window.prompt(t("evalLab.baselineReason"));
                  if (reason?.trim()) void act(() => api.reviewEvalProductionPairBaseline(baseline.id, "approve", reason), "evalLab.saved");
                }}>{t("evalLab.approvePairBaseline")}</button>
                <button disabled={busy} className="button-secondary" onClick={() => {
                  const reason = window.prompt(t("evalLab.baselineReason"));
                  if (reason?.trim()) void act(() => api.reviewEvalProductionPairBaseline(baseline.id, "reject", reason), "evalLab.saved");
                }}>{t("evalLab.rejectPairBaseline")}</button>
              </>}
            </li>;
            })}</ul>
            {pairBaselineLoadError && <p className="mt-2 text-sm text-red-700 dark:text-red-300">{t("evalLab.pairBaselineLoadError")}: {pairBaselineLoadError}</p>}
            {!pairBaselineLoadError && !productionPairBaselines.length && <p className="mt-2 text-xs text-slate-500">{t("evalLab.noPairBaselineCandidates")}</p>}
          </div>
        </Panel>
        <Panel title={t("evalLab.targetSettings")} icon={Beaker}>
          <div className="mb-4 grid gap-2 rounded-xl border border-dashed border-slate-300 p-3 dark:border-slate-700 md:grid-cols-2"><input className="field" placeholder={t("evalLab.targetName")} value={newTarget.name} onChange={(e) => setNewTarget({ ...newTarget, name: e.target.value })} /><select className="field" value={newTarget.provider} onChange={(e) => setNewTarget({ ...newTarget, provider: e.target.value })}><option value="jev">Jev</option><option value="d1">Liquid D1</option></select><input className="field" placeholder={t("evalLab.modelId")} value={newTarget.model_id} onChange={(e) => setNewTarget({ ...newTarget, model_id: e.target.value })} /><textarea className="field min-h-20 font-mono text-xs" value={newTarget.config} onChange={(e) => setNewTarget({ ...newTarget, config: e.target.value })} /><button disabled={busy || !newTarget.name.trim() || !newTarget.model_id.trim()} onClick={() => void createTarget()} className="button-primary md:col-span-2">{t("evalLab.addTarget")}</button></div>
          <div className="space-y-3">{targets.map((target) => <div key={target.id} className="rounded-xl border border-slate-200 p-3 dark:border-slate-700"><div className="flex flex-wrap items-center justify-between gap-2"><div><strong>{target.name}</strong><div className="text-xs text-slate-500">{target.provider}/{target.model_id} · {evalValue(target.evaluation_type, t)}{target.current_config_changed && ` · ${t("evalLab.currentConfigChanged")} ${target.current_model_id ?? ""}`}</div></div><span className="chip">{target.approved_at ? t("evalLab.approvedState") : t("evalLab.needsApproval")}</span></div><label className="mt-3 block text-xs text-slate-500">{t("evalLab.targetConfigJSON")}<textarea className="field min-h-24 font-mono text-xs" value={targetConfigs[target.id] ?? "{}"} onChange={(e) => setTargetConfigs((current) => ({ ...current, [target.id]: e.target.value }))} /></label><div className="mt-2 flex flex-wrap items-center gap-2"><button disabled={busy} onClick={() => void approveTarget(target)} className="button-secondary">{t("evalLab.approveTarget")}</button>{target.can_delete === true && <button disabled={busy} onClick={() => deleteTarget(target)} className="button-secondary text-red-700 dark:text-red-300">{t("evalLab.deleteTarget")}</button>}{target.can_delete === false && <span className="text-xs text-slate-500">{t("evalLab.targetProtected")}</span>}</div></div>)}{!targets.length && <Empty text={t("evalLab.noTargets")} />}</div>
        </Panel>
        <Panel title={t("evalLab.signalTrend")} icon={BarChart3}>
          <select className="field mb-3" aria-label={t("evalLab.leadingIndicators")} value={selectedSignalFingerprint ?? ""} onChange={(e) => setSignalFingerprint(e.target.value)}>{productionSeries.map(([id, model]) => <option key={id} value={id}>{model}</option>)}</select>
          {latestSignal && <details className="mb-3 text-sm">
            <summary className="cursor-pointer">{t("evalLab.runHashes")} · {latestSignal.config_unknown ? t("evalLab.unknownConfig") : fmtDate(latestSignal.aggregation_cutoff)}</summary>
            <dl className="mt-2 space-y-1">{Object.entries(latestSignal.configuration ?? {}).map(([key, value]) => <div key={key} className="grid gap-1 sm:grid-cols-[12rem_1fr]"><dt>{key}</dt><dd className="break-all font-mono text-xs">{value ?? "—"}</dd></div>)}</dl>
          </details>}
          {selectedSignals.length ? <div className="h-72 w-full"><ResponsiveContainer width="100%" height="100%"><LineChart data={selectedSignals.slice(-30)} margin={{ top: 8, right: 16, bottom: 4, left: 0 }}><CartesianGrid strokeDasharray="3 3" stroke="#cbd5e1" /><XAxis dataKey="local_date" tick={{ fontSize: 11 }} /><YAxis domain={[0, 1]} tickFormatter={(value) => `${Math.round(Number(value) * 100)}%`} tick={{ fontSize: 11 }} /><Tooltip formatter={(value) => value == null ? "—" : `${(Number(value) * 100).toFixed(1)}%`} /><Legend /><Line type="monotone" dataKey="pass_rate" name={t("evalLab.productionPassRate")} stroke="#2563eb" connectNulls={false} dot={false} /><Line type="monotone" dataKey="review_requested_rate" name={t("evalLab.col.requested")} stroke="#dc2626" connectNulls={false} dot={false} /><Line type="monotone" dataKey="review_dispatched_rate" name={t("evalLab.col.dispatched")} stroke="#d97706" connectNulls={false} dot={false} /><Line type="monotone" dataKey="review_completed_rate" name={t("evalLab.col.completed")} stroke="#059669" connectNulls={false} dot={false} /></LineChart></ResponsiveContainer></div> : <Empty text={t("evalLab.emptyState")} />}
        </Panel>
        {workload.length > 0 && <Panel title={t("evalLab.historicalWorkload")} icon={BarChart3}>
          <p className="mb-3 text-sm text-slate-500">{t("evalLab.reviewWorkloadHelp")}</p>
          <div className="max-h-96 overflow-auto"><table className="w-full min-w-[860px] text-left text-sm">
            <thead><tr>{["date", "evaluation_type", "summarized_articles", "detail_logs", "logs_per_100"].map((key) => <th scope="col" key={key} className="border-b px-3 py-2">{t(`evalLab.col.${key}`)}</th>)}
              {["baseline_id", "baseline_logs_per_100_articles", "delta_logs_per_100_articles", "comparison_status"].map((key) => <th scope="col" key={key} className="border-b px-3 py-2">{evalLabFieldLabel(key, t)}</th>)}
            </tr></thead>
            <tbody>{[...workload].reverse().map((row) => <tr key={`${row.local_date}-${row.evaluation_type}`} className="border-b last:border-0">
              <td className="px-3 py-2">{row.local_date}</td><td className="px-3 py-2">{evalValue(row.evaluation_type, t)}</td>
              <td className="px-3 py-2">{row.summarized_articles}</td><td className="px-3 py-2">{row.detailed_review_logs}</td>
              <td className="px-3 py-2">{formatReviewWorkloadRate(row.logs_per_100_articles)}</td>
              <td className="px-3 py-2">{row.baseline_id ? <a className="font-mono text-blue-700 underline dark:text-blue-300" href={`#eval-production-baseline-${row.baseline_id}`} title={row.baseline_id}>{row.baseline_id.slice(0, 8)}</a> : "—"}</td>
              <td className="px-3 py-2">{formatReviewWorkloadRate(row.baseline_logs_per_100_articles)}</td>
              <td className="px-3 py-2">{formatReviewWorkloadRate(row.delta_logs_per_100_articles, true)}</td>
              <td className="px-3 py-2">{evalLabValueLabel(row.comparison_status, t)}{row.comparison_status === "insufficient_articles" && ` (${t("evalLab.minimumDailyArticles").replace("{count}", String(row.minimum_daily_articles))})`}</td>
            </tr>)}</tbody>
          </table></div>
        </Panel>}
        <QualityComparisonChart signals={selectedSignals} runs={runs} goldenFingerprint={selectedGoldenFingerprint} start={analyticsStart} end={analyticsEnd} t={t} />
        <Panel title={t("evalLab.changePoints")} icon={AlertTriangle}>{changePoints.length ? <div className="space-y-2">{changePoints.slice(-10).reverse().map((point, index) => <dl key={index} className="grid gap-x-4 gap-y-2 rounded-xl border border-slate-200 p-3 text-sm dark:border-slate-700 sm:grid-cols-[minmax(10rem,auto)_1fr]">{Object.entries(point).map(([key, value]) => <div className="contents" key={key}><dt className="text-slate-500">{evalLabFieldLabel(key, t)}</dt><dd className="break-words">{key === "metric_key" && typeof value === "string" ? evalLabMetricLabel(value, t) : value != null && typeof value === "object" ? <details><summary className="cursor-pointer">{t("evalLab.analyticsNestedDetails")}</summary><pre className="mt-2 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-slate-50 p-2 text-xs dark:bg-slate-800">{JSON.stringify(value, null, 2)}</pre></details> : evalValue(value, t)}</dd></div>)}</dl>)}</div> : <Empty text={t("evalLab.noChangePoints")} />}</Panel>
      </section>}
      {tab === "insights" && (analyticsEnd ? <EvalLabAnalyticsPanels start={focusDate || analyticsStart} end={focusDate || analyticsEnd} lookback={lookback} onLookbackChange={setLookback} datasetId={datasetId} runs={runs} onGoldenBaselineChange={() => { void api.getEvalBaselines().then(setBaselines).catch((cause) => setError(String(cause))); }} onVersionCreated={(id) => { setTab("datasets"); setVersionId(id); void api.getEvalVersions(datasetId).then(setVersions); }} alertContext={investigationAlert} onClearAlert={() => { setFocusDate(""); setInvestigationAlert(null); }} t={t} /> : <p className="mt-5 text-sm text-slate-500">{t("evalLab.loading")}</p>)}
      {tab === "datasets" && <section className="mt-5 grid gap-4 xl:grid-cols-[minmax(0,0.8fr)_minmax(0,1.2fr)]">
        <Panel title={t("evalLab.datasets")} icon={Database}>
          <div className="flex gap-2"><input className="min-w-0 flex-1 rounded-lg border border-slate-300 bg-transparent px-3 py-2 dark:border-slate-700" placeholder={t("evalLab.datasetName")} value={newDatasetName} onChange={(e) => setNewDatasetName(e.target.value)} /><button disabled={busy || !newDatasetName.trim()} className="shrink-0 rounded-lg bg-slate-900 px-3 py-2 text-sm text-white disabled:opacity-50 dark:bg-white dark:text-slate-900" onClick={() => void createDataset()}>{t("evalLab.createDataset")}</button></div>
          <div className="mt-4 space-y-2">{datasets.map((dataset) => <button key={dataset.id} onClick={() => { if (dataset.id !== datasetId) { setVersions([]); setVersionId(""); setItems([]); setItemId(""); setDatasetId(dataset.id); } }} className={`w-full rounded-xl border p-3 text-left ${dataset.id === datasetId ? "border-blue-500 bg-blue-50 dark:bg-blue-950/20" : "border-slate-200 dark:border-slate-700"}`}><span className="font-medium">{dataset.name}</span><span className="ml-2 text-xs text-slate-500">{evalValue(dataset.evaluation_type, t)}</span><div className="mt-1 text-xs text-slate-500">{dataset.description || "—"}</div></button>)}</div>
          {datasetId && <div className="mt-4 border-t pt-4"><div className="flex items-center justify-between"><h3 className="font-medium">{t("evalLab.versions")}</h3><button disabled={busy} className="button-secondary" onClick={() => void createVersion()}>{t("evalLab.newVersion")}</button></div><div className="mt-2 space-y-2">{versions.map((version) => <button key={version.id} onClick={() => { if (version.id !== versionId) { setItems([]); setItemId(""); setVersionId(version.id); } }} className={`flex w-full items-center justify-between rounded-lg border px-3 py-2 text-sm ${versionId === version.id ? "border-blue-500" : "border-slate-200 dark:border-slate-700"}`}><span>v{version.version} · {version.item_count} {t("evalLab.cases")}</span><span className="rounded-full bg-slate-100 px-2 py-1 text-xs dark:bg-slate-800">{evalValue(version.status, t)}</span></button>)}</div></div>}
        </Panel>
        <div className="space-y-4"><Panel title={t("evalLab.caseReview")} icon={ShieldCheck}>
          {selectedVersion ? <><div className="mb-3 flex flex-wrap items-center justify-between gap-2 text-sm"><span>{t("evalLab.reviewedCount").replace("{approved}", String(reviewedCount)).replace("{total}", String(items.length))}</span>{selectedVersion.status === "draft" && <button className="button-secondary" disabled={busy || items.length === 0 || reviewedCount !== items.length} onClick={() => void publishVersion()}>{t("evalLab.publish")}</button>}{selectedVersion.status === "published" && <button className="button-secondary" disabled={busy} onClick={() => void archiveVersion()}>{t("evalLab.archive")}</button>}<button className="button-secondary" disabled={busy} onClick={() => void exportItems()}>{t("evalLab.export")}</button></div>
            {items.length > 0 ? <><select className="field" value={itemId} onChange={(e) => setItemId(e.target.value)}>{items.map((item) => <option key={item.id} value={item.id}>{item.case_key} · {evalValue(item.review_status, t)}</option>)}</select>{selectedItem && <div className="mt-3 grid gap-3 md:grid-cols-2"><SnapshotField label={t("evalLab.source")} value={reviewedItem?.source_snapshot ?? ""} readonly={selectedVersion.status !== "draft"} onChange={(source_snapshot) => editItem({ source_snapshot })} /><SnapshotField label={t("evalLab.candidate")} value={reviewedItem?.candidate_snapshot ?? ""} readonly={selectedVersion.status !== "draft"} onChange={(candidate_snapshot) => editItem({ candidate_snapshot })} /><SnapshotField label={t("evalLab.facts")} value={reviewedItem?.facts_snapshot?.join("\n") ?? ""} readonly={selectedVersion.status !== "draft"} onChange={(text) => editItem({ facts_snapshot: text.split("\n") })} /><div className="space-y-2"><label className="block text-xs font-medium text-slate-500">{t("evalLab.expectedTruth")}<select disabled={selectedVersion.status !== "draft"} className="field" value={reviewedItem?.expected_truth} onChange={(e) => editItem({ expected_truth: e.target.value as EvalItem["expected_truth"] })}><option value="supported">{evalValue("supported", t)}</option><option value="unsupported">{evalValue("unsupported", t)}</option><option value="ambiguous">{evalValue("ambiguous", t)}</option></select></label><label className="block text-xs font-medium text-slate-500">{t("evalLab.expectedAction")}<select disabled={selectedVersion.status !== "draft"} className="field" value={reviewedItem?.expected_action} onChange={(e) => editItem({ expected_action: e.target.value as EvalItem["expected_action"] })}><option value="pass">{evalValue("pass", t)}</option><option value="review">{evalValue("review", t)}</option><option value="unspecified">{evalValue("unspecified", t)}</option></select></label><label className="block text-xs font-medium text-slate-500">{t("evalLab.expectedReason")}<textarea disabled={selectedVersion.status !== "draft"} className="field min-h-20" value={reviewedItem?.expected_reason} onChange={(e) => editItem({ expected_reason: e.target.value })} /></label></div><div className="flex flex-wrap items-center gap-2 text-xs"><span className="chip">{evalValue(selectedItem.severity, t)}</span>{selectedItem.issue_tags?.map((tag) => <span className="chip" key={tag}>{tag}</span>)}</div>{selectedVersion.status === "draft" && <div className="flex flex-wrap gap-2"><button disabled={busy} onClick={() => void saveItem()} className="button-secondary">{t("evalLab.saveCase")}</button>{selectedItem.review_status === "draft" && <button disabled={busy || Object.keys(itemEdits[selectedItem.id] ?? {}).length > 0} onClick={() => void approveItem(selectedItem.id)} className="button-primary">{t("evalLab.approveCase")}</button>}</div>}</div>}</> : <Empty text={t("evalLab.noCases")} />}</> : <Empty text={t("evalLab.selectVersionFirst")} />}
        </Panel>
        {selectedVersion?.status === "draft" && <Panel title={t("evalLab.importCases")} icon={Database}><p className="mb-2 text-xs text-slate-500">{t("evalLab.importDescription")}</p><textarea className="field min-h-36 font-mono text-xs" value={jsonInput} onChange={(e) => { setJsonInput(e.target.value); setImportPreview(null); }} placeholder='[{"case_key":"...","source_snapshot":"..."}]' /><button disabled={busy || !jsonInput.trim()} onClick={() => void importItems(false)} className="button-primary mt-2">{t("evalLab.import")}</button><button disabled={busy || !jsonInput.trim()} onClick={() => void importItems(true)} className="button-secondary ml-2">{t("evalLab.preview")}</button>{importPreview !== null && <p className="mt-2 text-sm">{t("evalLab.previewCount").replace("{count}", String(importPreview))}</p>}</Panel>}</div>
      </section>}
      {tab === "runs" && <section className="mt-5 space-y-4"><Panel title={t("evalLab.runs")} icon={Beaker}><RunTable runs={runs} t={t} fmtDate={fmtDate} onSelect={(id) => { selectCompareRun("baseline", baselineRun || id); selectCompareRun("candidate", id); void openRun(id); }} /><div className="mt-4"><button className="button-secondary" onClick={() => { if (selectedRunId) { setTab("compare"); } }} disabled={!selectedRunId}>{t("evalLab.compareSelected")}</button></div></Panel>{selectedRunId && <Panel title={`${t("evalLab.runDetails")} · ${selectedRunId}`} icon={Database}>{openRunRow && <div className="mb-3 flex gap-2">{["queued", "running"].includes(openRunRow.status) ? <button className="button-secondary" disabled={busy} onClick={() => void act(() => api.cancelEvalRun(selectedRunId), "evalLab.saved")}>{t("evalLab.cancelRun")}</button> : <button className="button-secondary" disabled={busy} onClick={() => void confirmRun()}>{t("evalLab.confirmRun")}</button>}</div>}{openRunRow && <details className="mb-4 text-sm">
          <summary className="cursor-pointer font-medium">{t("evalLab.runHashes")}</summary>
          <dl className="mt-2 space-y-1">{runHashFields.map((field) => <div key={field} className="grid gap-1 sm:grid-cols-[12rem_1fr]">
            <dt>{field}</dt><dd className="break-all font-mono text-xs">{openRunRow[field] ?? "—"}</dd>
          </div>)}</dl>
        </details>}<RunResultTable rows={runResults} t={t} /></Panel>}</section>}
      {tab === "compare" && <section className="mt-5 space-y-4"><JevShadowPanel report={jevShadow} loading={loading} busy={busy} referenceRun={baselineRun} candidateRun={candidateRun} canStart={canStartShadow} onRefresh={() => void refreshJevShadow()} onStart={() => void startJevShadow()} onStop={() => void stopJevShadow()} t={t} /><Panel title={t("evalLab.compareRuns")} icon={BarChart3}><div className="grid gap-3 md:grid-cols-[1fr_1fr_auto]"><select className="field" value={baselineRun} onChange={(e) => selectCompareRun("baseline", e.target.value)}><option value="">{t("evalLab.baselineRun")}</option>{runs.map((run) => <option key={run.id} value={run.id}>{run.requested_model ?? "—"} · {fmtDate(run.started_at ?? run.scheduled_for)} · {evalValue(run.status, t)} · {run.id.slice(0, 8)}</option>)}</select><select className="field" value={candidateRun} onChange={(e) => selectCompareRun("candidate", e.target.value)}><option value="">{t("evalLab.candidateRun")}</option>{runs.map((run) => <option key={run.id} value={run.id}>{run.requested_model ?? "—"} · {fmtDate(run.started_at ?? run.scheduled_for)} · {evalValue(run.status, t)} · {run.id.slice(0, 8)}</option>)}</select><button disabled={busy || compareBusy || !baselineRun || !candidateRun} onClick={() => void runCompare()} className="button-primary">{t("evalLab.compare")}</button></div>{comparison && comparison.baselineRunId === baselineRun && comparison.candidateRunId === candidateRun && <><ComparisonView comparison={comparison.result} t={t} /><div className="mt-4 flex gap-2"><button className="button-primary" disabled={busy || compareBusy || comparison.result.status === "inconclusive"} onClick={() => saveUpgradeReview(comparison.baselineRunId, comparison.candidateRunId, "approved")}>{t("evalLab.approveUpgrade")}</button><button className="button-secondary" disabled={busy || compareBusy} onClick={() => saveUpgradeReview(comparison.baselineRunId, comparison.candidateRunId, "rejected")}>{t("evalLab.rejectUpgrade")}</button></div></>}</Panel><Panel title={t("evalLab.baselineRuns")} icon={ShieldCheck}>
        <div className="mb-3 flex flex-wrap gap-2"><select className="field" value={selectedGoldenFingerprint ?? ""} onChange={(e) => setBaselineFingerprint(e.target.value)}><option value="">{t("evalLab.select")}</option>{goldenSeries.map(([id, model]) => <option key={id} value={id}>{model} · {id.slice(0, 10)}</option>)}</select><button className="button-secondary" disabled={busy || !selectedGoldenFingerprint} onClick={createGoldenCandidate}>{t("evalLab.createGoldenCandidate")}</button></div>
        {goldenSignals.length > 0 && <div className="h-56 w-full"><ResponsiveContainer width="100%" height="100%"><LineChart data={goldenSignals}><CartesianGrid strokeDasharray="3 3" /><XAxis dataKey="local_date" /><YAxis domain={[0, 1]} tickFormatter={pct} /><Tooltip /><Line type="monotone" dataKey="pass_rate" name={t("evalLab.goldenPassRate")} stroke="#2563eb" connectNulls={false} /></LineChart></ResponsiveContainer></div>}
        <ul className="space-y-2">{baselines.map((baseline) => <li key={baseline.id} className="text-sm"><code title={baseline.comparison_fingerprint}>{baseline.comparison_fingerprint.slice(0, 12)}</code> · {evalValue(baseline.status, t)} · {baseline.source_run_count} · {evalValue(baseline.reason, t)}</li>)}</ul>
      </Panel><Panel title={t("evalLab.upgradeReviews")} icon={ShieldCheck}><ul className="space-y-2">{upgradeReviews.map((review) => <li key={review.id} className="text-sm">{evalValue(review.review_status, t)} · {review.baseline_run_id.slice(0, 8)} → {review.candidate_run_id.slice(0, 8)} · {review.reason}</li>)}</ul>{!upgradeReviews.length && <Empty text={t("evalLab.emptyState")} />}</Panel></section>}
      {tab === "alerts" && <section className="mt-5"><Panel title={t("evalLab.alerts")} icon={AlertTriangle}>
        {alertChannels ? <AlertNotifications settings={alertChannels} saving={busy} onToggle={setAlertChannel} t={t} /> : <p className="mb-3 text-sm text-slate-500">{t("evalLab.alertChannelsUnavailable")}</p>}
        <EvalLabDeliveryState report={deliverySummary} t={t} fmtDate={fmtDate} />
        <div className="space-y-2">{alerts.map((alert) => {
          const workloadEvidence = alert.evidence?.metric_unit === "logs_per_100_articles" ? alert.evidence : null;
          const observed = workloadEvidence ? formatReviewWorkloadRate(workloadEvidence.current_logs_per_100_articles) : alert.observed_value ?? "—";
          const baseline = workloadEvidence ? formatReviewWorkloadRate(workloadEvidence.baseline_logs_per_100_articles) : alert.baseline_value ?? "—";
          return <div key={alert.id} id={`eval-alert-${alert.id}`} className={`flex flex-wrap items-center justify-between gap-3 rounded-xl border border-slate-200 p-3 dark:border-slate-700 ${alert.id === linkedAlertId ? "ring-2 ring-blue-500" : ""}`}>
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-2"><span className={`chip ${alert.severity === "critical" ? "bg-red-100 text-red-800" : ""}`}>{evalValue(alert.severity, t)}</span><strong>{alert.metric_key.split(" · ").map((part) => evalLabMetricLabel(part, t)).join(" · ")}</strong><span className="chip">{evalValue(alert.signal_source, t)}</span><span className="text-xs text-slate-500">{evalValue(alert.status, t)} · {fmtDate(alert.first_detected_at)}</span></div>
              <p className="mt-1 text-sm text-slate-600 dark:text-slate-300">{evalValue(alert.reason ?? alert.reason_code, t)} · {t("evalLab.observed")} {observed} · {t("evalLab.baseline")} {baseline} · n={alert.sample_count ?? "—"}</p>
              <AlertDeliverySummary alert={alert} deliveries={alertDeliveries} t={t} fmtDate={fmtDate} />
            </div>
            <div className="flex flex-wrap gap-2">
              <button className="button-secondary" onClick={() => inspectAlert(alert)}>{t("evalLab.inspectAlert")}</button>
              {alert.status === "open" && <button disabled={busy} className="button-secondary" onClick={() => { const reason = window.prompt(t("evalLab.ackReason")); if (reason) void act(() => api.acknowledgeEvalAlert(alert.id, reason), "evalLab.acknowledged"); }}>{t("evalLab.acknowledge")}</button>}
              {alert.status === "acknowledged" && <button disabled={busy} className="button-secondary" onClick={() => {
                const reason = window.prompt(t("evalLab.ackReason"));
                if (reason?.trim()) void act(() => api.resolveEvalAlert(alert.id, reason), "evalLab.saved");
              }}>{t("evalLab.resolve")}</button>}
            </div>
          </div>;
        })}{!alerts.length && <Empty text={t("evalLab.noAlerts")} />}</div></Panel></section>}
    </>}
  </PageTransition>;
}

function Metric({ icon: Icon, label, value, note }: { icon: typeof BarChart3; label: string; value: string; note: string }) { return <div className="rounded-2xl border border-slate-200 bg-white p-4 dark:border-slate-700 dark:bg-slate-900"><div className="flex items-center gap-2 text-xs font-medium uppercase tracking-wide text-slate-500"><Icon size={15} />{label}</div><div className="mt-2 text-2xl font-semibold">{value}</div><div className="mt-1 truncate text-xs text-slate-500">{note}</div></div>; }

function QualityComparisonChart({ signals, runs, goldenFingerprint, start, end, t }: { signals: EvalSignal[]; runs: EvalRun[]; goldenFingerprint?: string; start: string; end: string; t: (key: string) => string }) {
  if (!start || !end) return null;
  const production = new Map(signals.map((signal) => [signal.local_date.slice(0, 10), signal.pass_rate]));
  const dates = new Map<string, Record<string, string | number | undefined>>();
  const startAt = Date.parse(`${start}T00:00:00Z`);
  const endAt = Date.parse(`${end}T00:00:00Z`);
  for (let current = startAt; current <= endAt; current += 86400000) {
    const day = new Date(current).toISOString().slice(0, 10);
    dates.set(day, { date: day, production: production.get(day) });
  }
  const rolling = new Map<string, string>();
  for (const run of runs) {
    const day = dates.get(run.scheduled_for?.slice(0, 10) ?? "");
    if (!day || run.status !== "completed" || run.aggregate_metrics?.pass_rate == null) continue;
    if (run.run_mode === "pinned_daily" && run.comparison_fingerprint === goldenFingerprint && day.frozen == null) {
      day.frozen = run.aggregate_metrics.pass_rate;
    } else if (run.rolling_version_id && run.valid_count >= 36 && run.valid_count / run.planned_count >= .9) {
      const label = `${t("evalLab.rollingSampling")} · ${run.requested_model ?? ""} · ${run.rolling_version_id.slice(0, 8)}`;
      rolling.set(run.id, label);
      day[run.id] = run.aggregate_metrics.pass_rate;
    }
  }
  const points = [...dates.values()];
  if (!points.some((row) => row.production != null || row.frozen != null) && rolling.size === 0) return null;
  return <Panel title={t("evalLab.crossScopePassRates")} icon={BarChart3}>
    <div className="h-64 w-full"><ResponsiveContainer width="100%" height="100%"><LineChart data={points}>
      <CartesianGrid strokeDasharray="3 3" opacity={.3} /><XAxis dataKey="date" tickFormatter={(date: string) => date.slice(5)} />
      <YAxis domain={[0, 1]} tickFormatter={(value: number) => `${Math.round(value * 100)}%`} />
      <Tooltip formatter={(value) => value == null ? "—" : `${(Number(value) * 100).toFixed(1)}%`} /><Legend />
      <Line dataKey="production" name={t("evalLab.productionPassRate")} stroke="#2563eb" connectNulls={false} dot={false} isAnimationActive={false} />
      <Line dataKey="frozen" name={t("evalLab.goldenPassRate")} stroke="#047857" connectNulls={false} dot={false} isAnimationActive={false} />
      {[...rolling].map(([id, label]) => <Line key={id} dataKey={id} name={label} stroke="#a21caf" strokeWidth={0} dot={{ fill: "#a21caf", r: 5 }} legendType="none" isAnimationActive={false} />)}
      {rolling.size > 0 && <Line dataKey="rolling_legend" name={t("evalLab.rollingSampling")} stroke="#a21caf" legendType="circle" tooltipType="none" isAnimationActive={false} />}
    </LineChart></ResponsiveContainer></div>
  </Panel>;
}
function Panel({ title, icon: Icon, children }: { title: string; icon: typeof BarChart3; children: React.ReactNode }) { return <section className="rounded-2xl border border-slate-200 bg-white p-4 dark:border-slate-700 dark:bg-slate-900 md:p-5"><h2 className="mb-4 flex items-center gap-2 text-base font-semibold"><Icon size={17} className="text-slate-500" />{title}</h2>{children}</section>; }
function Empty({ text }: { text: string }) { return <div className="rounded-xl border border-dashed border-slate-300 px-4 py-8 text-center text-sm text-slate-500 dark:border-slate-700">{text}</div>; }
function NumberField({ label, value, min = 0, max, step = "any", onChange }: { label: string; value?: number; min?: number; max?: number; step?: number | "any"; onChange: (value: number) => void }) { return <label className="text-sm">{label}<input type="number" min={min} max={max} step={step} className="mt-1 w-full rounded-lg border border-slate-300 bg-transparent px-3 py-2 dark:border-slate-700" value={value ?? ""} onChange={(e) => onChange(Number(e.target.value))} /></label>; }
function TextBlock({ label, value }: { label: string; value: string }) { return <div><div className="mb-1 text-xs font-medium text-slate-500">{label}</div><pre className="max-h-48 overflow-auto whitespace-pre-wrap rounded-lg bg-slate-50 p-3 text-xs dark:bg-slate-800">{value || "—"}</pre></div>; }
function SnapshotField({ label, value, readonly, onChange }: { label: string; value: string; readonly: boolean; onChange: (value: string) => void }) {
  if (readonly) return <TextBlock label={label} value={value} />;
  return <label className="block text-xs font-medium text-slate-500">{label}<textarea className="field mt-1 min-h-24" value={value} onChange={(event) => onChange(event.target.value)} /></label>;
}
function ComparisonView({ comparison, t }: { comparison: EvalRunComparison; t: (key: string) => string }) {
  const transitions = comparison.transitions && typeof comparison.transitions === "object" ? comparison.transitions as Record<string, number> : {};
  const paired = comparison.paired_summary && typeof comparison.paired_summary === "object" ? comparison.paired_summary as Record<string, unknown> : null;
  const pairedCounts = paired?.counts && typeof paired.counts === "object" ? paired.counts as Record<string, number> : {};
  const percent = (value: unknown) => typeof value === "number" ? `${(value * 100).toFixed(1)}%` : "—";
  const caseAudit = comparison.case_audit && typeof comparison.case_audit === "object" ? comparison.case_audit as Record<string, unknown> : null;
  const cases = Array.isArray(comparison.cases) ? comparison.cases as Record<string, unknown>[] : [];
  const flags = Array.isArray(comparison.policy_flags) ? comparison.policy_flags : [];
  const summary = (key: string) => comparison[key] == null ? "—" : String(comparison[key]);
  const configurationDifferences = comparison.configuration_differences ?? [];
  return <div className="mt-4 space-y-4">
    <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4"><Metric icon={Database} label={t("evalLab.matchedCases")} value={summary("matched_count")} note={`${t("evalLab.coverage")}: ${summary("coverage")}`} /><Metric icon={BarChart3} label={t("evalLab.calibrationDelta")} value={comparison.calibration_delta_pp == null ? "—" : `${Number(comparison.calibration_delta_pp).toFixed(1)} pp`} note={evalValue(comparison.comparison_kind, t)} /><Metric icon={ShieldCheck} label={t("evalLab.comparisonStatus")} value={evalValue(comparison.status, t)} note={evalValue(comparison.comparison_kind, t)} /><Metric icon={AlertTriangle} label={t("evalLab.policyFlags")} value={String(flags.length)} note={flags.map((flag) => evalValue(flag, t)).join(", ") || t("evalLab.noPolicyFlags")} /></div>
    <section className="rounded-xl border border-slate-200 p-3 text-sm dark:border-slate-700">
      <h3 className="mb-2 font-semibold">{t("evalLab.comparisonConditions")}</h3>
      <dl className="grid gap-3 sm:grid-cols-2">
        <div><dt className="text-slate-500">{t("evalLab.effectiveRequestComparison")}</dt><dd>{evalValue(comparison.comparison_kind, t)} · {Array.isArray(comparison.changed_fields) && comparison.changed_fields.length ? (comparison.changed_fields as string[]).map((field) => evalLabFieldLabel(field, t)).join(", ") : t("evalLab.noConditionChanges")}</dd></div>
        <div><dt className="text-slate-500">{t("evalLab.configuredComparison")}</dt><dd>{evalValue(comparison.configured_comparison_kind, t)} · {Array.isArray(comparison.configured_changed_fields) && comparison.configured_changed_fields.length ? (comparison.configured_changed_fields as string[]).map((field) => evalLabFieldLabel(field, t)).join(", ") : t("evalLab.noConditionChanges")}</dd></div>
      </dl>
      {configurationDifferences.length > 0 && <ul className="mt-3 space-y-2">{configurationDifferences.map((difference, index) => <li key={`${String(difference.field)}-${index}`} className="rounded-lg bg-amber-50 p-3 text-amber-950 dark:bg-amber-950/30 dark:text-amber-100">
        <strong>{evalLabFieldLabel(String(difference.field ?? ""), t)}: {String(difference.baseline_value ?? "—")} → {String(difference.candidate_value ?? "—")}</strong>
        <p className="mt-1">{t(difference.status === "unknown" ? "evalLab.outputLimitUnknown" : "evalLab.outputLimitNotSent")}</p>
      </li>)}</ul>}
    </section>
    <div className="grid gap-2 sm:grid-cols-2 xl:grid-cols-4">{[["pass_to_pass", t("evalLab.transition.pass_to_pass")], ["pass_to_review", t("evalLab.transition.pass_to_review")], ["review_to_pass", t("evalLab.transition.review_to_pass")], ["review_to_review", t("evalLab.transition.review_to_review")]].map(([key, label]) => <div key={key} className="rounded-xl border border-slate-200 p-3 text-sm dark:border-slate-700"><span className="text-slate-500">{label}</span><strong className="ml-2">{transitions[key] ?? 0}</strong></div>)}</div>
    {paired && <section className="rounded-xl border border-slate-200 p-3 text-sm dark:border-slate-700">
      <h3 className="mb-2 font-semibold">{t("evalLab.pairedDecisions")}</h3>
      {paired.comparison_status !== "comparable" && <p className="mb-2 text-slate-600 dark:text-slate-300">{t(`evalLab.pairStatus.${String(paired.comparison_status)}`)}</p>}
      {paired.counts != null && <dl className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <div><dt>{t("evalLab.coverage")}</dt><dd>{pairedCounts.common_valid} / {pairedCounts.planned_pairs} ({percent(paired.pair_coverage)})</dd></div>
        <div><dt>{t("evalLab.pairDisagreement")}</dt><dd>{percent(paired.disagreement_rate)}</dd></div>
        <div><dt>{t("evalLab.pairMissing")}</dt><dd>A {pairedCounts.missing_a} · B {pairedCounts.missing_b}</dd></div>
        <div><dt>{t("evalLab.pairActionAgreement")}</dt><dd>A {percent(paired.a_action_agreement_rate)} · B {percent(paired.b_action_agreement_rate)}</dd></div>
        <div><dt>{t("evalLab.pairUnexpectedPass")}</dt><dd>A {percent(paired.a_unexpected_pass_rate)} · B {percent(paired.b_unexpected_pass_rate)}</dd></div>
        <div><dt>{t("evalLab.pairExtraReview")}</dt><dd>A {percent(paired.a_extra_review_rate)} · B {percent(paired.b_extra_review_rate)}</dd></div>
        <div><dt>{t("evalLab.pairBothWrong")}</dt><dd>{percent(paired.both_wrong_expected_action_rate)}</dd></div>
        <div><dt>{t("evalLab.pairUnsafeBothPass")}</dt><dd>{pairedCounts.unsafe_both_pass} ({pairedCounts.unsupported_both_pass} / {pairedCounts.unsupported_common})</dd></div>
      </dl>}
    </section>}
    {caseAudit && <section className="rounded-xl border border-slate-200 p-3 text-sm dark:border-slate-700">
      <h3 className="mb-3 font-semibold">{t("evalLab.caseAudit")}</h3>
      <dl className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
        {Object.entries(caseAudit).map(([key, value]) => <div className="min-w-0" key={key}><dt className="text-slate-500">{evalLabFieldLabel(key, t)}</dt><dd className="break-words"><DisplayValue value={value} column={key} details={t("evalLab.analyticsDetails")} t={t} /></dd></div>)}
      </dl>
    </section>}
    {cases.length > 0 && <div className="overflow-x-auto"><table className="w-full min-w-[650px] text-left text-sm"><thead><tr>{["case_key", "expected_truth", "expected_action", "baseline_decision", "candidate_decision"].map((key) => <th key={key} className="border-b px-3 py-2 font-medium text-slate-500">{t(`evalLab.col.${key}`)}</th>)}</tr></thead><tbody>{cases.map((item, index) => <tr key={String(item.case_key ?? index)} className="border-b last:border-0">{["case_key", "expected_truth", "expected_action", "baseline_decision", "candidate_decision"].map((key) => <td key={key} className="px-3 py-2">{item[key] == null ? "—" : ["expected_truth", "expected_action", "baseline_decision", "candidate_decision"].includes(key) ? evalValue(item[key], t) : String(item[key])}</td>)}</tr>)}</tbody></table></div>}
  </div>;
}
function RunResultTable({ rows, t }: { rows: EvalRunResult[]; t: (key: string) => string }) {
  if (rows.length === 0) return <Empty text={t("evalLab.emptyState")} />;
  const columns = ["case_key", "status", "decision", "truth", "action", "score", "confidence", "latency", "cost", "model", "criteria"];
  return <div className="overflow-x-auto">
    <table className="w-full min-w-[1040px] text-left text-sm">
      <thead><tr>{columns.map((key) => <th key={key} className="border-b px-3 py-2 font-medium text-slate-500">{t(`evalLab.col.${key}`)}</th>)}</tr></thead>
      <tbody>{rows.map((row) => <tr key={row.case_key} className="border-b align-top last:border-0">
        <td className="px-3 py-2">{row.case_key}</td><td className="px-3 py-2" title={row.error_code}>{evalValue(row.status, t)}</td>
        <td className="px-3 py-2" title={row.decision_reasons?.join(", ")}>{evalValue(row.evaluation_decision, t)}</td>
        <td className="px-3 py-2">{evalValue(row.expected_truth, t)}</td><td className="px-3 py-2">{evalValue(row.expected_action, t)}</td>
        <td className="px-3 py-2">{row.raw_score ?? "—"}</td><td className="px-3 py-2">{row.confidence ?? "—"}</td>
        <td className="px-3 py-2">{row.latency_ms == null ? "—" : `${row.latency_ms} ms`}</td>
        <td className="px-3 py-2">{row.cost_usd == null ? "—" : `$${row.cost_usd.toFixed(4)}`}</td>
        <td className="max-w-48 break-all px-3 py-2" title={row.provider_request_id}>{row.returned_model_id ?? "—"}</td>
        <td className="px-3 py-2">{row.criteria_scores && Object.keys(row.criteria_scores).length > 0 && <details>
          <summary className="cursor-pointer">{Object.keys(row.criteria_scores).length}</summary>
          <dl className="grid gap-1">{Object.entries(row.criteria_scores).map(([criterion, value]) => {
            const dimension = value as { score?: number; confidence?: number };
            return <div key={criterion} className="grid grid-cols-[1fr_auto] gap-2 text-xs">
              <dt>{evalLabValueLabel(criterion, t)}</dt><dd>{dimension.score?.toFixed(2) ?? "—"} · {dimension.confidence?.toFixed(2) ?? "—"}</dd>
            </div>;
          })}</dl>
        </details>}</td>
      </tr>)}</tbody>
    </table>
  </div>;
}
function RunTable({ runs, t, fmtDate, onSelect }: { runs: EvalRun[]; t: (key: string) => string; fmtDate: (value?: string) => string; onSelect?: (id: string) => void }) { return <div className="overflow-x-auto"><table className="w-full min-w-[620px] text-left text-sm"><thead><tr>{["started", "status", "mode", "coverage", "pass", "review", "errors", "cost"].map((key) => <th key={key} className="border-b px-3 py-2 font-medium text-slate-500">{t(`evalLab.col.${key}`)}</th>)}</tr></thead><tbody>{runs.map((run) => <tr key={run.id} className="border-b last:border-0"><td className="px-3 py-2">{onSelect ? <button className="text-blue-700 underline dark:text-blue-300" onClick={() => onSelect(run.id)}>{fmtDate(run.started_at ?? run.scheduled_for)}</button> : fmtDate(run.started_at ?? run.scheduled_for)}</td><td className="px-3 py-2">{evalValue(run.status, t)}</td><td className="px-3 py-2">{evalValue(run.run_mode, t)}</td><td className="px-3 py-2">{run.planned_count ? `${Math.round((run.valid_count / run.planned_count) * 100)}%` : "—"}</td><td className="px-3 py-2">{run.pass_count}</td><td className="px-3 py-2">{run.review_count}</td><td className="px-3 py-2">{run.error_count + run.skipped_count}</td><td className="px-3 py-2">{run.cost_usd == null ? "—" : `$${run.cost_usd.toFixed(3)}`}</td></tr>)}</tbody></table>{!runs.length && <Empty text={t("evalLab.noRuns")} />}</div>; }

function AlertDeliverySummary({ alert, deliveries, t, fmtDate }: { alert: EvalAlert; deliveries: EvalLabAlertDelivery[]; t: (key: string) => string; fmtDate: (value?: string) => string }) {
  const scope = alert.signal_source === "golden" ? "golden_drift"
    : alert.signal_source === "production" ? "production_change_point"
      : alert.signal_source === "article_cost" ? "article_task_cost" : null;
  const matches = deliveries.filter((delivery) => delivery.scope === scope && delivery.alert_id === alert.id);
  if (matches.length === 0) return <p className="mt-1 text-xs text-slate-500">{t("evalLab.deliveryStatus")} · {t("evalLab.deliveryUnavailable")}</p>;
  const statusKeys: Record<string, string> = { pending: "evalLab.deliveryPending", leased: "evalLab.deliveryLeased", accepted: "evalLab.deliverySent", failed: "evalLab.deliveryFailed", suppressed: "evalLab.deliverySuppressed" };
  return <div className="mt-2 space-y-2 text-xs text-slate-600 dark:text-slate-300">
    {matches.map((delivery) => {
      const status = delivery.status === "suppressed" && delivery.failure_code === "push_subscription_missing" ? "evalLab.deliveryNoPushSubscription"
        : delivery.status === "pending" && (delivery.attempt_count ?? 0) > 0 ? "evalLab.deliveryRetryWaiting"
          : statusKeys[delivery.status] ?? "evalLab.deliveryUnavailable";
      const metadata = [
        ["last_failure_code", evalLabValueLabel(delivery.last_failure_code, t)],
        ["terminal_reason", evalLabValueLabel(delivery.terminal_reason, t)],
        ["first_failure_at", fmtDate(delivery.first_failure_at ?? undefined)],
        ["last_failure_at", fmtDate(delivery.last_failure_at ?? undefined)],
        ["retryable", delivery.retryable == null ? "—" : evalLabValueLabel(String(delivery.retryable), t)],
        ["failure_stage", evalLabValueLabel(delivery.failure_stage, t)],
        ["provider_http_status", delivery.provider_http_status ?? "—"],
        ["accepted_at", fmtDate(delivery.accepted_at ?? undefined)],
      ];
      return <details key={delivery.channel} className="rounded-lg border border-slate-200 p-2 dark:border-slate-700">
        <summary className="cursor-pointer font-medium">{t(delivery.channel === "email" ? "evalLab.emailAlerts" : "evalLab.pushAlerts")} · {t(status)}</summary>
        <dl className="mt-2 grid gap-2 sm:grid-cols-2 xl:grid-cols-4">
          {metadata.map(([field, value]) => <div key={field}><dt className="text-slate-500">{evalLabFieldLabel(String(field), t)}</dt><dd className="break-words">{value}</dd></div>)}
        </dl>
      </details>;
    })}
  </div>;
}
