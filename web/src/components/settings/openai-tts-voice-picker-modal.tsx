"use client";

import { useMemo, useState } from "react";
import Link from "next/link";
import { RefreshCw, Search, X } from "lucide-react";
import { useI18n } from "@/components/i18n-provider";
import type { OpenAITTSVoiceSnapshot } from "@/lib/api";

function parseOpenAITTSMetadata(metadataJSON?: string | null): Record<string, unknown> | null {
  if (!metadataJSON) return null;
  try {
    const parsed = JSON.parse(metadataJSON);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return null;
    return parsed as Record<string, unknown>;
  } catch {
    return null;
  }
}

function getOpenAITTSSupportedModels(voice: OpenAITTSVoiceSnapshot): string[] {
  const metadata = parseOpenAITTSMetadata(voice.metadata_json);
  const supportedModels = metadata?.supported_models;
  if (!Array.isArray(supportedModels)) return [];
  return supportedModels.filter((item): item is string => typeof item === "string" && item.trim().length > 0);
}

function isVoiceCompatibleWithModel(voice: OpenAITTSVoiceSnapshot, model: string): boolean {
  const normalizedModel = model.trim();
  if (normalizedModel === "gpt-realtime-2.1-mini") {
    return ["alloy", "ash", "ballad", "coral", "echo", "sage", "shimmer", "verse", "marin", "cedar"].includes(voice.voice_id);
  }
  const supportedModels = getOpenAITTSSupportedModels(voice);
  return supportedModels.length === 0 || supportedModels.includes(normalizedModel);
}

type OpenAITTSVoicePickerModalProps = {
  open: boolean;
  loading: boolean;
  syncing: boolean;
  error: string | null;
  voices: OpenAITTSVoiceSnapshot[];
  currentVoiceID: string;
  currentTTSModel: string;
  onClose: () => void;
  onSync: () => Promise<void> | void;
  onSelect: (selection: { voice_id: string }) => void;
};

export default function OpenAITTSVoicePickerModal({
  open,
  loading,
  syncing,
  error,
  voices,
  currentVoiceID,
  currentTTSModel,
  onClose,
  onSync,
  onSelect,
}: OpenAITTSVoicePickerModalProps) {
  const { t } = useI18n();
  const [query, setQuery] = useState("");
  const [selectedVoiceID, setSelectedVoiceID] = useState<string | null>(null);

  const filteredVoices = useMemo(() => {
    const q = query.trim().toLowerCase();
    const compatibleVoices = voices.filter((voice) => isVoiceCompatibleWithModel(voice, currentTTSModel));
    if (!q) return compatibleVoices;
    return compatibleVoices.filter((voice) =>
      [voice.voice_id, voice.name, voice.description, voice.language, getOpenAITTSSupportedModels(voice).join(" ")]
        .join(" ")
        .toLowerCase()
        .includes(q),
    );
  }, [currentTTSModel, query, voices]);

  const selectedVoice = useMemo(() => {
    const activeVoiceID = selectedVoiceID ?? currentVoiceID;
    return (
      filteredVoices.find((voice) => voice.voice_id === activeVoiceID) ??
      null
    );
  }, [currentVoiceID, filteredVoices, selectedVoiceID]);

  if (!open) return null;

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-zinc-950/45 px-4 py-6" onClick={onClose}>
      <div
        className="flex max-h-[92vh] w-full max-w-6xl flex-col overflow-hidden rounded-[28px] border border-[var(--color-editorial-line)] bg-[var(--color-editorial-panel)] shadow-[0_30px_80px_rgba(35,24,12,0.24)]"
        onClick={(event) => event.stopPropagation()}
      >
        <div className="flex flex-wrap items-start justify-between gap-4 border-b border-[var(--color-editorial-line)] px-5 py-4">
          <div>
            <h2 className="text-base font-semibold text-[var(--color-editorial-ink)]">{t("settings.audioBriefing.openAITTSPickerTitle")}</h2>
            <p className="mt-1 text-sm text-[var(--color-editorial-ink-soft)]">{t("settings.audioBriefing.openAITTSPickerSubtitle")}</p>
          </div>
          <div className="flex items-center gap-2">
            <Link
              href="/openai-tts-voices"
              className="inline-flex min-h-10 items-center rounded-full border border-[var(--color-editorial-line)] bg-white px-4 py-2 text-sm font-medium text-[var(--color-editorial-ink-soft)] hover:bg-[var(--color-editorial-panel-strong)]"
            >
              {t("settings.audioBriefing.openOpenAITTSVoices")}
            </Link>
            <button
              type="button"
              onClick={() => void onSync()}
              disabled={syncing}
              className="inline-flex min-h-10 items-center gap-2 rounded-full border border-[var(--color-editorial-line)] bg-white px-4 py-2 text-sm font-medium text-[var(--color-editorial-ink-soft)] hover:bg-[var(--color-editorial-panel-strong)] disabled:opacity-60"
            >
              <RefreshCw className={`size-4 ${syncing ? "animate-spin" : ""}`} />
              {syncing ? t("settings.audioBriefing.syncingOpenAITTSCatalog") : t("settings.audioBriefing.refreshOpenAITTSCatalog")}
            </button>
            <button
              type="button"
              onClick={onClose}
              className="inline-flex size-10 items-center justify-center rounded-full border border-[var(--color-editorial-line)] bg-white text-[var(--color-editorial-ink-soft)] hover:bg-[var(--color-editorial-panel-strong)]"
              aria-label={t("common.close")}
            >
              <X className="size-4" />
            </button>
          </div>
        </div>

        <div className="border-b border-[var(--color-editorial-line)] px-5 py-4">
          <div className="flex items-center gap-3 rounded-full border border-[var(--color-editorial-line)] bg-white px-4 py-3">
            <Search className="size-4 text-[var(--color-editorial-ink-soft)]" />
            <input
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={t("settings.audioBriefing.openAITTSPickerSearch")}
              className="w-full bg-transparent text-sm text-[var(--color-editorial-ink)] outline-none placeholder:text-[var(--color-editorial-ink-faint)]"
            />
          </div>
          {error ? <p className="mt-3 text-sm text-red-600">{error}</p> : null}
        </div>

        <div className="grid min-h-0 flex-1 gap-0 lg:grid-cols-[minmax(0,1fr)_minmax(320px,0.85fr)]">
          <div className="min-h-0 overflow-auto border-b border-[var(--color-editorial-line)] lg:border-b-0 lg:border-r">
            <div className="overflow-x-auto">
              <table className="min-w-[900px] divide-y divide-[var(--color-editorial-line)] text-sm">
                <thead className="bg-[var(--color-editorial-panel-strong)]">
                  <tr className="text-left text-xs uppercase tracking-[0.08em] text-[var(--color-editorial-ink-faint)]">
                    <th className="px-4 py-3">{t("settings.audioBriefing.openAITTSVoiceTable.voice")}</th>
                    <th className="px-4 py-3">{t("settings.audioBriefing.openAITTSVoiceTable.language")}</th>
                    <th className="px-4 py-3">{t("settings.audioBriefing.openAITTSVoiceTable.models")}</th>
                    <th className="px-4 py-3">{t("settings.audioBriefing.openAITTSVoiceTable.description")}</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--color-editorial-line)] bg-white">
                  {loading ? (
                    <tr>
                      <td colSpan={4} className="px-4 py-8 text-center text-sm text-[var(--color-editorial-ink-soft)]">
                        {t("common.loading")}
                      </td>
                    </tr>
                  ) : filteredVoices.length === 0 ? (
                    <tr>
                      <td colSpan={4} className="px-4 py-8 text-center text-sm text-[var(--color-editorial-ink-soft)]">
                        {t("settings.audioBriefing.openAITTSPickerNoResults")}
                      </td>
                    </tr>
                  ) : (
                    filteredVoices.map((voice) => {
                      const supportedModels = getOpenAITTSSupportedModels(voice);
                      return (
                        <tr
                          key={voice.voice_id}
                          className={`cursor-pointer transition hover:bg-[var(--color-editorial-panel)] ${selectedVoice?.voice_id === voice.voice_id ? "bg-[var(--color-editorial-panel)]" : ""}`}
                          onClick={() => setSelectedVoiceID(voice.voice_id)}
                        >
                          <td className="px-4 py-3">
                            <div className="font-medium text-[var(--color-editorial-ink)]">{voice.name || voice.voice_id}</div>
                            <div className="mt-1 text-xs text-[var(--color-editorial-ink-soft)]">{voice.voice_id}</div>
                          </td>
                          <td className="px-4 py-3 text-[var(--color-editorial-ink)]">{voice.language || "—"}</td>
                          <td className="px-4 py-3 text-[var(--color-editorial-ink-soft)]">
                            {supportedModels.length > 0 ? supportedModels.join(", ") : "—"}
                          </td>
                          <td className="px-4 py-3 text-[var(--color-editorial-ink-soft)]">{voice.description || "—"}</td>
                        </tr>
                      );
                    })
                  )}
                </tbody>
              </table>
            </div>
          </div>

          <div className="min-h-0 overflow-auto px-5 py-5">
            {selectedVoice ? (
              <div className="space-y-5">
                <div>
                  <div className="text-xs uppercase tracking-[0.08em] text-[var(--color-editorial-ink-faint)]">{t("settings.audioBriefing.openAITTSPickerSelected")}</div>
                  <h3 className="mt-2 text-lg font-semibold text-[var(--color-editorial-ink)]">{selectedVoice.name || selectedVoice.voice_id}</h3>
                  <p className="mt-2 text-sm leading-7 text-[var(--color-editorial-ink-soft)]">
                    {selectedVoice.description || t("settings.audioBriefing.openAITTSPickerNoDescription")}
                  </p>
                </div>

                <div className="grid gap-3 sm:grid-cols-2">
                  <div className="rounded-[18px] border border-[var(--color-editorial-line)] bg-white p-4">
                    <div className="text-xs uppercase tracking-[0.08em] text-[var(--color-editorial-ink-faint)]">{t("settings.audioBriefing.openAITTSVoiceTable.language")}</div>
                    <div className="mt-2 text-sm font-semibold text-[var(--color-editorial-ink)]">{selectedVoice.language || "—"}</div>
                  </div>
                  <div className="rounded-[18px] border border-[var(--color-editorial-line)] bg-white p-4">
                    <div className="text-xs uppercase tracking-[0.08em] text-[var(--color-editorial-ink-faint)]">{t("settings.audioBriefing.openAITTSVoiceTable.voice")}</div>
                    <div className="mt-2 text-sm font-semibold text-[var(--color-editorial-ink)]">{selectedVoice.voice_id}</div>
                  </div>
                </div>

                <div className="rounded-[18px] border border-[var(--color-editorial-line)] bg-white p-4">
                  <div className="text-xs uppercase tracking-[0.08em] text-[var(--color-editorial-ink-faint)]">{t("settings.audioBriefing.openAITTSVoiceTable.models")}</div>
                  <div className="mt-3 flex flex-wrap gap-2">
                    {getOpenAITTSSupportedModels(selectedVoice).length > 0 ? (
                      getOpenAITTSSupportedModels(selectedVoice).map((model) => (
                        <span
                          key={`${selectedVoice.voice_id}-${model}`}
                          className="rounded-full border border-[var(--color-editorial-line)] bg-[var(--color-editorial-panel-strong)] px-3 py-1 text-xs text-[var(--color-editorial-ink-soft)]"
                        >
                          {model}
                        </span>
                      ))
                    ) : (
                      <span className="text-sm text-[var(--color-editorial-ink-soft)]">—</span>
                    )}
                  </div>
                </div>

                {selectedVoice.preview_url ? (
                  <div>
                    <div className="text-xs uppercase tracking-[0.08em] text-[var(--color-editorial-ink-faint)]">{t("settings.audioBriefing.openAITTSPreview")}</div>
                    <div className="mt-3 rounded-[18px] border border-[var(--color-editorial-line)] bg-white p-4">
                      <audio controls preload="none" className="w-full" src={selectedVoice.preview_url} />
                    </div>
                  </div>
                ) : null}

                <div className="flex justify-end">
                  <button
                    type="button"
                    onClick={() => {
                      onSelect({ voice_id: selectedVoice.voice_id });
                      onClose();
                    }}
                    className="inline-flex min-h-10 items-center rounded-full border border-[var(--color-editorial-ink)] bg-[var(--color-editorial-ink)] px-4 py-2 text-sm font-medium text-[var(--color-editorial-panel-strong)] hover:opacity-90"
                  >
                    {t("settings.audioBriefing.openAITTSPickerSelect")}
                  </button>
                </div>
              </div>
            ) : (
              <div className="rounded-[22px] border border-dashed border-[var(--color-editorial-line)] bg-white/70 px-5 py-8 text-sm leading-7 text-[var(--color-editorial-ink-soft)]">
                {t("settings.audioBriefing.openAITTSPickerEmptySelection")}
              </div>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
