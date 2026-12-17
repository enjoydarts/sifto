"use client";

import type { EvalLabAlertChannelSettings } from "@/types/api/eval-lab";

export function AlertNotifications({
  settings,
  saving,
  onToggle,
  t,
}: {
  settings: EvalLabAlertChannelSettings;
  saving: boolean;
  onToggle: (channel: "email" | "push", enabled: boolean) => void;
  t: (key: string) => string;
}) {
  return (
    <section className="mb-4 rounded-xl border border-slate-200 bg-slate-50 p-4 dark:border-slate-700 dark:bg-slate-900/60">
      <h3 className="font-medium">{t("evalLab.alertNotifications")}</h3>
      <p className="mt-1 max-w-3xl text-sm text-slate-600 dark:text-slate-300">{t("evalLab.alertNotificationsHelp")}</p>
      <div className="mt-3 flex flex-wrap gap-4">
        {([
          ["email", "evalLab.emailAlerts", settings.email_enabled_at],
          ["push", "evalLab.pushAlerts", settings.push_enabled_at],
        ] as const).map(([channel, label, enabledAt]) => (
          <label key={channel} className="flex items-center gap-2 text-sm">
            <input
              type="checkbox"
              checked={Boolean(enabledAt)}
              disabled={saving}
              onChange={(event) => onToggle(channel, event.currentTarget.checked)}
              className="h-4 w-4 rounded border-slate-300"
            />
            <span>{t(label)}</span>
          </label>
        ))}
      </div>
    </section>
  );
}
