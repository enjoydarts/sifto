import type { EvalLabBudgetReport, EvalLabDeliverySummary } from "@/types/api";
import { evalLabValueLabel } from "./analytics-labels";

type Translate = (key: string) => string;
const count = (value?: number | null) => value == null ? "—" : value.toLocaleString();
const usd = (value?: number | null) => value == null ? "—" : `$${value.toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 8 })}`;

export function EvalLabBudgetSummary({ report, t }: { report: EvalLabBudgetReport | null; t: Translate }) {
  if (!report) return <p className="text-sm text-slate-500">{t("evalLab.analyticsViewUnavailable")}</p>;
  const b = report.evidence;
  const shadow = b.shadow;
  const rows = [
    [t("evalLab.auditBudgetDailyCalls"), `${count(b.daily_provider_attempts)} / ${count(b.current_daily_call_limit)}`, count(shadow?.daily_calls)],
    [t("evalLab.auditBudgetDailyReserved"), "—", shadow ? `${count(shadow.daily_reserved)} / ${count(shadow.daily_call_limit)}` : "—"],
    [t("evalLab.auditBudgetDailyAccounted"), `${usd(b.daily_budget_accounted_usd)} / ${usd(b.current_daily_limit_usd)}`, "—"],
    [t("evalLab.auditBudgetDailyKnown"), usd(b.daily_known_cost_usd), usd(shadow?.daily_known_cost_usd)],
    [t("evalLab.auditBudgetDailyUnpriced"), count(b.daily_unpriced_calls), count(shadow?.daily_unpriced_calls)],
    [t("evalLab.auditBudgetPeriodCalls"), count(b.provider_attempts), count(shadow?.period_calls)],
    [t("evalLab.auditBudgetPeriodKnown"), usd(b.known_cost_usd), usd(shadow?.period_known_cost_usd)],
    [t("evalLab.auditBudgetPeriodUnpriced"), count(b.finished_unpriced_provider_attempts), count(shadow?.period_unpriced_calls)],
    [t("evalLab.auditBudgetPeriodUnverified"), "—", count(shadow?.period_unverified_reference_calls)],
    [t("evalLab.auditBudgetPeriodAccounted"), usd(b.budget_accounted_usd), "—"],
  ];
  return <div className="space-y-3">
    <p className="text-xs text-slate-500">{t("evalLab.auditBudgetDay")} {b.budget_day} · {t("evalLab.analyticsWindow")} {report.period.from} – {report.period.to}</p>
    <div className="overflow-x-auto"><table className="w-full min-w-[480px] text-left text-sm">
      <thead><tr><th scope="col" className="border-b px-3 py-2">{t("evalLab.auditBudgetMetric")}</th><th scope="col" className="border-b px-3 py-2">{t("evalLab.auditBudgetGolden")}</th><th scope="col" className="border-b px-3 py-2">{t("evalLab.auditBudgetShadow")}</th></tr></thead>
      <tbody>{rows.map(([label, golden, candidate]) => <tr key={label} className="border-b last:border-0"><th scope="row" className="px-3 py-2 font-normal text-slate-600 dark:text-slate-300">{label}</th><td className="px-3 py-2 tabular-nums">{golden}</td><td className="px-3 py-2 tabular-nums">{candidate}</td></tr>)}</tbody>
    </table></div>
    <p className="text-xs text-slate-500">{t("evalLab.auditBudgetHelp")}</p>
  </div>;
}

export function EvalLabDeliveryState({ report, t, fmtDate }: { report: EvalLabDeliverySummary | null; t: Translate; fmtDate: (value?: string) => string }) {
  if (!report) return <p className="mb-3 text-sm text-slate-500">{t("evalLab.analyticsViewUnavailable")}</p>;
  return <section className="mb-4 space-y-2">
    <h3 className="text-sm font-semibold">{t("evalLab.deliveryCurrentState")}</h3>
    <p className="text-xs text-slate-500">{t("evalLab.analyticsWindow")} {report.period.from} – {report.period.to}</p>
    <div className="grid gap-3 sm:grid-cols-2">{report.summary.channels.map((channel) => <div key={channel.channel} className="rounded-lg border border-slate-200 p-3 text-sm dark:border-slate-700">
      <div className="flex flex-wrap items-center justify-between gap-2"><h4 className="font-medium">{t(channel.channel === "email" ? "evalLab.emailAlerts" : "evalLab.pushAlerts")}</h4><span className="chip">{evalLabValueLabel(channel.current_status, t)}</span></div>
      <dl className="mt-2 grid grid-cols-2 gap-2 text-xs">
        <div><dt className="text-slate-500">{t("evalLab.deliveryCurrentFailures")}</dt><dd>{count(channel.current_failure_count)}</dd></div>
        <div><dt className="text-slate-500">{t("evalLab.deliveryHistoricalFailures")}</dt><dd>{count(channel.historical_failure_count)}</dd></div>
        <div><dt className="text-slate-500">{t("evalLab.deliveryLastAcceptance")}</dt><dd>{fmtDate(channel.last_accepted_at ?? undefined)}</dd></div>
        <div><dt className="text-slate-500">{t("evalLab.deliveryLastFailure")}</dt><dd>{fmtDate(channel.last_failure_at ?? undefined)}</dd></div>
      </dl>
    </div>)}</div>
    <p className="text-xs text-slate-500">{t("evalLab.deliveryCurrentStateHelp")}</p>
  </section>;
}
