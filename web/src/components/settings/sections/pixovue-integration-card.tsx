"use client";

import { useQuery } from "@tanstack/react-query";
import { KeyRound } from "lucide-react";
import { useState } from "react";
import { SectionCard } from "@/components/ui/section-card";
import { api } from "@/lib/api";

type Translate = (key: string, fallback?: string) => string;

export default function PixovueIntegrationCard({ t, news = false }: { t: Translate; news?: boolean }) {
  const status = useQuery({ queryKey: ["pixovue-integration", news], queryFn: news ? api.getPixovueNewsTokenStatus : api.getPixovueTokenStatus, staleTime: 30_000 });
  const [pending, setPending] = useState(false);
  const [token, setToken] = useState<string | null>(null);
  const [message, setMessage] = useState<string | null>(null);
  const [failed, setFailed] = useState(false);

  async function issue() {
    if (status.data?.configured && !window.confirm(t("settings.pixovueRotateConfirm"))) return;
    setPending(true);
    setFailed(false);
    setMessage(null);
    setToken(null);
    try {
      const result = await (news ? api.createPixovueNewsToken() : api.createPixovueToken());
      setToken(result.token);
      await status.refetch();
    } catch {
      setFailed(true);
    } finally {
      setPending(false);
    }
  }

  async function revoke() {
    if (!window.confirm(t("settings.pixovueRevokeConfirm"))) return;
    setPending(true);
    setFailed(false);
    setMessage(null);
    setToken(null);
    try {
      await (news ? api.revokePixovueNewsToken() : api.revokePixovueToken());
      await status.refetch();
    } catch {
      setFailed(true);
    } finally {
      setPending(false);
    }
  }

  async function copy() {
    if (!token) return;
    try {
      await navigator.clipboard.writeText(token);
      setMessage(t("settings.pixovueCopied"));
    } catch {
      setMessage(t("settings.pixovueCopyFailed"));
    }
  }

  return (
    <SectionCard>
      <h3 className="inline-flex items-center gap-2 text-base font-semibold text-[var(--color-editorial-ink)]">
        <KeyRound className="size-4 text-[var(--color-editorial-ink-faint)]" aria-hidden="true" />
        {news ? t("settings.pixovueNewsTitle") : t("settings.pixovueTitle")}
      </h3>
      <p className="mt-2 text-sm text-[var(--color-editorial-ink-soft)]">{news ? t("settings.pixovueNewsDescription") : t("settings.pixovueDescription")}</p>
      {status.isPending ? <p className="mt-3 text-sm">{t("common.loading")}</p> : null}
      {status.isError || failed ? <p className="mt-3 text-sm text-red-600" role="alert">{t("settings.pixovueError")}</p> : null}
      {status.data ? (
        <p className="mt-3 text-sm text-[var(--color-editorial-ink)]">
          {status.data.configured ? `${t("settings.pixovueConfigured")} · ••••${status.data.last_four ?? ""}` : t("settings.pixovueUnconfigured")}
        </p>
      ) : null}
      <div className="mt-4 flex flex-wrap gap-2">
        <button type="button" onClick={issue} disabled={pending || !status.data} className="inline-flex min-h-10 items-center rounded-full border border-[var(--color-editorial-ink)] bg-[var(--color-editorial-ink)] px-4 py-2 text-sm font-medium text-[var(--color-editorial-panel-strong)] disabled:opacity-60">
          {status.data?.configured ? t("settings.pixovueRotate") : t("settings.pixovueCreate")}
        </button>
        {status.data?.configured ? (
          <button type="button" onClick={revoke} disabled={pending} className="inline-flex min-h-10 items-center rounded-full border border-[var(--color-editorial-line)] px-4 py-2 text-sm font-medium text-[var(--color-editorial-ink-soft)] disabled:opacity-60">{t("settings.pixovueRevoke")}</button>
        ) : null}
      </div>
      {token ? (
        <div className="mt-4 space-y-2 rounded-xl border border-[var(--color-editorial-line)] p-3" aria-live="polite">
          <p className="text-sm font-medium">{t("settings.pixovueTokenOnce")}</p>
          <input aria-label={t("settings.pixovueToken")} readOnly value={token} className="w-full rounded-lg border border-[var(--color-editorial-line)] bg-[var(--color-editorial-panel-strong)] p-2 font-mono text-xs" />
          <button type="button" onClick={copy} className="rounded-full border border-[var(--color-editorial-line)] px-4 py-2 text-sm">{t("settings.pixovueCopy")}</button>
          {message ? <p role="status" className="text-xs">{message}</p> : null}
        </div>
      ) : null}
    </SectionCard>
  );
}
