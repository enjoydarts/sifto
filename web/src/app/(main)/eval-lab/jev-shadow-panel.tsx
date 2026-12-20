"use client";

import { Play, RefreshCw, Square } from "lucide-react";
import { EvalJevShadowReport } from "@/lib/api";
import { evalLabValueLabel } from "./analytics-labels";

type Props = {
  report: EvalJevShadowReport | null;
  loading: boolean;
  busy: boolean;
  referenceRun: string;
  candidateRun: string;
  canStart: boolean;
  onRefresh: () => void;
  onStart: () => void;
  onStop: () => void;
  t: (key: string) => string;
};
const show = (v: unknown) => v == null ? "—" : String(v);
const jst = (value?: string) => value ? `${new Date(value).toLocaleString("sv-SE", { timeZone: "Asia/Tokyo" }).slice(0, 16)} JST` : "—";
const pct = (v?: number) => v == null ? "—" : `${(v * 100).toFixed(1)}%`;

export function JevShadowPanel({ report, loading, busy, referenceRun, candidateRun, canStart, onRefresh, onStart, onStop, t }: Props) {
  const active = report?.status === "running" || report?.status === "scheduled";
  const campaign = report?.campaign;
  const days = report?.days ?? [];
  const reversals = Object.entries(report?.reversals ?? {});
  const pairs = report?.totals?.pairs ?? 0;
  const reversalRate = pairs ? ((report?.reversals?.reference_only ?? 0) + (report?.reversals?.candidate_only ?? 0)) / pairs : undefined;
  return <section className="rounded-xl border border-[var(--color-editorial-line)] bg-[var(--color-editorial-panel)] p-4">
    <div className="flex flex-wrap items-start justify-between gap-3">
      <div><h3 className="font-semibold">{t("evalLab.jevShadowTitle")}</h3><p className="mt-1 text-sm text-slate-500">{t("evalLab.jevShadowDescription")}</p></div>
      <div className="flex gap-2"><button className="button-secondary" disabled={loading || busy} onClick={onRefresh}><RefreshCw size={14} className="mr-1 inline" />{t("evalLab.refresh")}</button>{active ? <button className="button-secondary" disabled={busy} onClick={onStop}><Square size={14} className="mr-1 inline" />{t("evalLab.jevShadowStop")}</button> : <button className="button-primary" disabled={!canStart || busy} onClick={onStart}><Play size={14} className="mr-1 inline" />{t("evalLab.jevShadowStart")}</button>}</div>
    </div>
    <p className="mt-3 text-xs text-slate-500">{t("evalLab.jevShadowSelection")}: {referenceRun || "—"} → {candidateRun || "—"}</p>
    {report ? <div className="mt-4 space-y-4">
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        {[["status", t(`evalLab.jevShadow.state.${report.status}`)], ["start", jst(campaign?.start_at)], ["end", jst(campaign?.end_at)], ["paired", report.totals?.pairs], ["missing", report.totals?.missing], ["errors", report.totals?.errors], ["reversalRate", pct(reversalRate)]].map(([label, val]) => <div key={String(label)} className="rounded-lg border border-[var(--color-editorial-line)] p-3"><div className="text-xs text-slate-500">{t(`evalLab.jevShadow.${label}`)}</div><div className="mt-1 break-words text-sm font-medium">{show(val)}</div></div>)}
      </div>
      {days.length > 0 && <div><h4 className="mb-2 text-sm font-medium">{t("evalLab.jevShadow.dailyTitle")}</h4><div className="overflow-x-auto"><table className="w-full min-w-[700px] text-left text-sm"><thead><tr>{["date", "facts", "faithfulness", "reserved", "validPairs", "missing", "errors"].map((key) => <th key={key} className="border-b px-3 py-2 font-medium text-slate-500">{t(`evalLab.jevShadow.${key}`)}</th>)}</tr></thead><tbody>{days.map((day) => <tr key={day.date} className="border-b last:border-0"><td className="px-3 py-2">{day.date}</td><td className="px-3 py-2">{show(day.facts)}</td><td className="px-3 py-2">{show(day.faithfulness)}</td><td className="px-3 py-2">{show(day.reserved)}</td><td className="px-3 py-2">{show(day.valid_pairs)}</td><td className="px-3 py-2">{show(day.missing)}</td><td className="px-3 py-2">{show(day.errors)}</td></tr>)}</tbody></table></div></div>}
      {report.criteria?.length ? <div><h4 className="mb-2 text-sm font-medium">{t("evalLab.jevShadow.criteriaTitle")}</h4><div className="overflow-x-auto"><table className="w-full min-w-[850px] text-left text-sm"><thead><tr>{["kind", "criterion", "count", "referenceMean", "candidateMean", "referenceConfidence", "candidateConfidence", "referenceP10", "candidateP10", "referenceConfidenceP10", "candidateConfidenceP10"].map((key) => <th key={key} className="border-b px-3 py-2 font-medium text-slate-500">{t(`evalLab.jevShadow.${key}`)}</th>)}</tr></thead><tbody>{report.criteria.map((row) => <tr key={`${evalLabValueLabel(row.kind, t)}-${t(`itemDetail.jev.dimension.${row.name}`)}`} className="border-b last:border-0"><td className="px-3 py-2">{evalLabValueLabel(row.kind, t)}</td><td className="px-3 py-2">{t(`itemDetail.jev.dimension.${row.name}`)}</td><td className="px-3 py-2">{row.count}</td><td className="px-3 py-2">{pct(row.reference_score_mean)}</td><td className="px-3 py-2">{pct(row.candidate_score_mean)}</td><td className="px-3 py-2">{pct(row.reference_confidence_mean)}</td><td className="px-3 py-2">{pct(row.candidate_confidence_mean)}</td><td className="px-3 py-2">{pct(row.reference_score_p10)}</td><td className="px-3 py-2">{pct(row.candidate_score_p10)}</td><td className="px-3 py-2">{pct(row.reference_confidence_p10)}</td><td className="px-3 py-2">{pct(row.candidate_confidence_p10)}</td></tr>)}</tbody></table></div></div> : null}
      {reversals.length > 0 && <div><h4 className="mb-2 text-sm font-medium">{t("evalLab.jevShadow.reversalTitle")}</h4><div className="flex flex-wrap gap-2">{reversals.map(([key, val]) => <span key={key} className="rounded-lg border border-[var(--color-editorial-line)] px-3 py-2 text-sm">{t(`evalLab.jevShadow.reversal.${key}`)}: {show(val)}</span>)}</div></div>}
      {report.error_counts?.length ? <div><h4 className="mb-2 text-sm font-medium">{t("evalLab.jevShadowErrorCounts")}</h4><div className="overflow-x-auto"><table className="w-full text-left text-sm"><thead><tr><th className="border-b px-3 py-2">{t("evalLab.field.evaluation_type")}</th><th className="border-b px-3 py-2">{t("evalLab.shadowErrorCode")}</th><th className="border-b px-3 py-2">{t("evalLab.jevShadow.count")}</th></tr></thead><tbody>{report.error_counts.map((row) => <tr key={`${row.kind}-${row.code}`} className="border-b last:border-0"><td className="px-3 py-2">{evalLabValueLabel(row.kind, t)}</td><td className="px-3 py-2">{evalLabValueLabel(row.code, t)}</td><td className="px-3 py-2">{row.count}</td></tr>)}</tbody></table></div></div> : null}
      <p className="text-xs text-slate-500">{t("evalLab.jevShadowCaveat")}</p>
    </div> : <p className="mt-4 text-sm text-slate-500">{loading ? t("evalLab.loading") : t("evalLab.jevShadowEmpty")}</p>}
  </section>;
}
