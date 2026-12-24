"use client";

import { FormEvent, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "next/navigation";
import { useQueryClient } from "@tanstack/react-query";
import { api, AudioBriefingPersonaVoice, AudioBriefingPreset, AzureSpeechVoiceCatalogEntry, CartesiaVoiceCatalogEntry, ElevenLabsVoiceCatalogEntry, GeminiTTSVoiceCatalogEntry, LLMCatalog, NavigatorPersonaDefinition, NotificationPriorityRule, OpenAITTSVoiceSnapshot, PodcastCategoryOption, PreferenceProfile, UserSettings, XAIVoiceSnapshot } from "@/lib/api";
import { useI18n } from "@/components/i18n-provider";
import { useToast } from "@/components/toast-provider";
import { useConfirm } from "@/components/confirm-provider";
import { getSummaryAudioReadiness } from "@/lib/summary-audio-readiness";
import { queryKeys } from "@/lib/query-keys";
import { settingsQueryOptions } from "@/lib/settings-query";
import { normalizeAudioBriefingPresetVoices } from "@/components/settings/audio-briefing-preset-modal-helpers";
import { type SettingsSectionID } from "@/components/settings/settings-page-shell";
import {
  buildSettingsRailNotes,
  buildSettingsSectionMeta,
  buildSettingsSectionNavItems,
} from "@/components/settings/settings-page-descriptors";
import { copyToClipboardAction, readFileAsBase64DataURL } from "@/components/settings/settings-media-actions";
import {
  runSavingAction,
  submitSavingFormAction,
} from "@/components/settings/settings-submit-actions";
import {
  openAudioBriefingPresetApplyAction,
  saveAudioBriefingPresetAction,
} from "@/components/settings/settings-preset-actions";
import {
  clearAivisUserDictionaryAction,
  deleteInoreaderOAuthAction,
  resetPreferenceProfileAction,
  runObsidianExportNowAction,
  saveAivisUserDictionaryAction,
  saveBudgetSettingsAction,
  saveDigestDeliveryAction,
  saveObsidianExportAction,
  saveReadingPlanAction,
} from "@/components/settings/settings-domain-actions";
import {
  buildAudioBriefingSettingsPayload,
  buildPodcastSettingsAfterArtworkUpload,
  buildPodcastSettingsPayload,
  buildSummaryAudioSettingsPayload,
  mergeAudioBriefingIntoSettings,
  mergeAudioBriefingVoicesIntoSettings,
  mergePodcastIntoSettings,
  mergeSummaryAudioIntoSettings,
} from "@/components/settings/settings-persistence-helpers";
import {
  buildAudioBriefingPickerOpeners,
  buildAudioBriefingPickerSelectActions,
  buildSummaryAudioPickerOpenAction,
  buildSummaryAudioPickerSelectActions,
  buildVoicePickerCatalogData,
  findAudioBriefingActiveVoice,
} from "@/components/settings/settings-picker-helpers";
import { buildUIFontState } from "@/components/settings/settings-system-helpers";
import { resolveAccessCardSelection } from "@/components/settings/system-access-cards";
import { useSettingsDialogState } from "@/components/settings/use-settings-dialog-state";
import { useSettingsApiKeys } from "./use-settings-api-keys";
import { useSettingsLLMModels } from "./use-settings-llm-models";
import { useSettingsResources } from "./use-settings-resources";
import {
  AudioBriefingNumericInputField,
  AudioBriefingScheduleSelection,
  AudioBriefingVoiceInputDrafts,
  buildAudioBriefingPresetRequest,
  buildAudioBriefingVoiceInputDrafts,
  buildDefaultAudioBriefingVoices,
  buildDefaultSummaryAudioVoiceSettings,
  buildPodcastRSSURL,
  buildSummaryAudioVoiceInputDrafts,
  EMPTY_NAVIGATOR_PERSONA,
  formatAudioBriefingScheduleSelection,
  formatAudioBriefingDecimalInput,
  isCompleteDecimalInput,
  isSettingsSectionID,
  localizePreferenceProfileErrorMessage,
  NAVIGATOR_PERSONA_KEYS,
  resolveAudioBriefingScheduleSelection,
  SummaryAudioNumericInputField,
  SummaryAudioVoiceInputDrafts,
  tWithVars,
} from "@/components/settings/settings-page-helpers";
import {
  getAudioBriefingTTSProviderDefaultModel,
  getTTSProviderDefaultModel,
} from "@/components/settings/providers/tts-provider-metadata";
import { isOpenAITTSVoiceCompatible } from "@/components/settings/providers/tts-model-options";
import { resolveTTSVoiceDisplay } from "@/components/settings/providers/tts-voice-display";
import {
  getAudioBriefingProviderCapabilities,
  getAudioBriefingVoiceStatus,
  getSummaryAudioVoiceStatus,
  resolveAivisVoiceSelection,
  resolveCartesiaVoiceSelection,
  resolveElevenLabsVoiceSelection,
  resolveGeminiTTSVoiceSelection,
  resolveOpenAITTSVoiceSelection,
  resolveAzureSpeechVoiceSelection,
  resolveXAIVoiceSelection,
} from "@/components/settings/providers/tts-provider-readiness";
import {
  buildAudioBriefingDictionaryState,
  buildAudioBriefingDuoReadiness,
  buildAudioBriefingSettingsState,
  buildAudioBriefingVoiceMatrixAvailability,
  buildAudioBriefingVoiceMatrixCatalogs,
  buildAudioBriefingVoiceMatrixStatus,
  buildBudgetActions,
  buildBudgetState,
  buildDigestActions,
  buildDigestState,
  buildIntegrationsState,
  buildPodcastState,
  buildReadingPlanActions,
  buildReadingPlanState,
  buildSummaryAudioIntegrations,
  buildSummaryAudioState,
  buildSystemAccessState,
} from "@/components/settings/sections/settings-page-adapters";
import { DEFAULT_UI_FONT_SANS_KEY, DEFAULT_UI_FONT_SERIF_KEY, ensureUIFontPreviewLoaded, getSelectableSansFonts, getSelectableSerifFonts, persistUIFontSelection } from "@/lib/ui-fonts";

export function useSettingsPageData() {
  const queryClient = useQueryClient();
  const { t } = useI18n();
  const { showToast } = useToast();
  const { confirm } = useConfirm();
  const searchParams = useSearchParams();
  const [loading, setLoading] = useState(true);
  const [savingAudioBriefing, setSavingAudioBriefing] = useState(false);
  const [savingPodcast, setSavingPodcast] = useState(false);
  const [uploadingPodcastArtwork, setUploadingPodcastArtwork] = useState(false);
  const [savingAudioBriefingVoices, setSavingAudioBriefingVoices] = useState(false);
  const [savingBudget, setSavingBudget] = useState(false);
  const [savingDigestDelivery, setSavingDigestDelivery] = useState(false);
  const [savingReadingPlan, setSavingReadingPlan] = useState(false);
  const [savingObsidianExport, setSavingObsidianExport] = useState(false);
  const [runningObsidianExport, setRunningObsidianExport] = useState(false);
  const [savingAivisDictionary, setSavingAivisDictionary] = useState(false);
  const [deletingAivisDictionary, setDeletingAivisDictionary] = useState(false);
  const [deletingInoreaderOAuth, setDeletingInoreaderOAuth] = useState(false);
  const [resettingPreferenceProfile, setResettingPreferenceProfile] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [settings, setSettings] = useState<UserSettings | null>(null);
  const [preferenceProfile, setPreferenceProfile] = useState<PreferenceProfile | null>(null);
  const [preferenceProfileError, setPreferenceProfileError] = useState<string | null>(null);
  const [budgetUSD, setBudgetUSD] = useState<string>("");
  const [alertEnabled, setAlertEnabled] = useState(false);
  const [thresholdPct, setThresholdPct] = useState<number>(20);
  const [digestEmailEnabled, setDigestEmailEnabled] = useState(true);
  const [aivisUserDictionaryUUID, setAivisUserDictionaryUUID] = useState("");
  const [activeAccessProvider, setActiveAccessProvider] = useState("anthropic");
  const sectionQuery = searchParams.toString();
  const requestedSection = searchParams.get("section");
  const defaultSection = isSettingsSectionID(requestedSection) ? requestedSection : "models";
  const [sectionSelection, setSectionSelection] = useState({ query: sectionQuery, section: defaultSection });
  if (sectionSelection.query !== sectionQuery) {
    setSectionSelection({ query: sectionQuery, section: defaultSection });
  }
  const activeSection = sectionSelection.query === sectionQuery ? sectionSelection.section : defaultSection;
  const setActiveSection = (section: SettingsSectionID) => setSectionSelection({ query: sectionQuery, section });
  const [uiFontSansKey, setUIFontSansKey] = useState(DEFAULT_UI_FONT_SANS_KEY);
  const [uiFontSerifKey, setUIFontSerifKey] = useState(DEFAULT_UI_FONT_SERIF_KEY);
  const [savingUIFontSettings, setSavingUIFontSettings] = useState(false);
  const [readingPlanWindow, setReadingPlanWindow] = useState<"24h" | "today_jst" | "7d">("24h");
  const [readingPlanSize, setReadingPlanSize] = useState<string>("15");
  const [readingPlanDiversifyTopics, setReadingPlanDiversifyTopics] = useState(true);
  const [audioBriefingEnabled, setAudioBriefingEnabled] = useState(false);
  const [audioBriefingScheduleSelection, setAudioBriefingScheduleSelection] = useState<AudioBriefingScheduleSelection>("interval6h");
  const [audioBriefingArticlesPerEpisode, setAudioBriefingArticlesPerEpisode] = useState("5");
  const [audioBriefingTargetDurationMinutes, setAudioBriefingTargetDurationMinutes] = useState("20");
  const [audioBriefingChunkTrailingSilenceSeconds, setAudioBriefingChunkTrailingSilenceSeconds] = useState("1.0");
  const [audioBriefingProgramName, setAudioBriefingProgramName] = useState("");
  const [audioBriefingDefaultPersonaMode, setAudioBriefingDefaultPersonaMode] = useState<"fixed" | "random">("fixed");
  const [audioBriefingDefaultPersona, setAudioBriefingDefaultPersona] = useState("editor");
  const [audioBriefingConversationMode, setAudioBriefingConversationMode] = useState<"single" | "duo">("single");
  const [audioBriefingBGMEnabled, setAudioBriefingBGMEnabled] = useState(false);
  const [audioBriefingBGMR2Prefix, setAudioBriefingBGMR2Prefix] = useState("");
  const [summaryAudioProvider, setSummaryAudioProvider] = useState("aivis");
  const [summaryAudioTTSModel, setSummaryAudioTTSModel] = useState("");
  const [summaryAudioVoiceModel, setSummaryAudioVoiceModel] = useState("");
  const [summaryAudioVoiceStyle, setSummaryAudioVoiceStyle] = useState("");
  const [summaryAudioProviderVoiceLabel, setSummaryAudioProviderVoiceLabel] = useState("");
  const [summaryAudioProviderVoiceDescription, setSummaryAudioProviderVoiceDescription] = useState("");
  const [summaryAudioSpeechRate, setSummaryAudioSpeechRate] = useState("1");
  const [summaryAudioEmotionalIntensity, setSummaryAudioEmotionalIntensity] = useState("1");
  const [summaryAudioTempoDynamics, setSummaryAudioTempoDynamics] = useState("1");
  const [summaryAudioLineBreakSilenceSeconds, setSummaryAudioLineBreakSilenceSeconds] = useState("0.4");
  const [summaryAudioPitch, setSummaryAudioPitch] = useState("0");
  const [summaryAudioVolumeGain, setSummaryAudioVolumeGain] = useState("0");
  const [summaryAudioAivisUserDictionaryUUID, setSummaryAudioAivisUserDictionaryUUID] = useState("");
  const [summaryAudioVoiceInputDrafts, setSummaryAudioVoiceInputDrafts] = useState<SummaryAudioVoiceInputDrafts>(() =>
    buildSummaryAudioVoiceInputDrafts(buildDefaultSummaryAudioVoiceSettings())
  );
  const [summaryAudioSaving, setSummaryAudioSaving] = useState(false);
  const [podcastEnabled, setPodcastEnabled] = useState(false);
  const [podcastFeedSlug, setPodcastFeedSlug] = useState("");
  const [podcastRSSURLFallback, setPodcastRSSURL] = useState("");
  const podcastRSSURL = buildPodcastRSSURL(podcastFeedSlug, podcastRSSURLFallback);
  const [podcastTitle, setPodcastTitle] = useState("");
  const [podcastDescription, setPodcastDescription] = useState("");
  const [podcastAuthor, setPodcastAuthor] = useState("");
  const [podcastLanguage, setPodcastLanguage] = useState("ja");
  const [podcastCategory, setPodcastCategory] = useState("");
  const [podcastSubcategory, setPodcastSubcategory] = useState("");
  const [podcastAvailableCategories, setPodcastAvailableCategories] = useState<PodcastCategoryOption[]>([]);
  const [podcastExplicit, setPodcastExplicit] = useState(false);
  const [podcastArtworkURL, setPodcastArtworkURL] = useState("");
  const [audioBriefingVoices, setAudioBriefingVoices] = useState<AudioBriefingPersonaVoice[]>(buildDefaultAudioBriefingVoices(NAVIGATOR_PERSONA_KEYS));
  const [audioBriefingVoiceInputDrafts, setAudioBriefingVoiceInputDrafts] = useState<AudioBriefingVoiceInputDrafts>(() =>
    buildAudioBriefingVoiceInputDrafts(buildDefaultAudioBriefingVoices(NAVIGATOR_PERSONA_KEYS))
  );
  const [audioBriefingPresets, setAudioBriefingPresets] = useState<AudioBriefingPreset[]>([]);
  const [audioBriefingPresetsRefreshing, setAudioBriefingPresetsRefreshing] = useState(false);
  const [audioBriefingPresetsLoaded, setAudioBriefingPresetsLoaded] = useState(false);
  const [audioBriefingPresetsError, setAudioBriefingPresetsError] = useState<string | null>(null);
  const uiFontSansOptions = useMemo(() => getSelectableSansFonts(), []);
  const uiFontSerifOptions = useMemo(() => getSelectableSerifFonts(), []);
  const [expandedAudioBriefingPersonas, setExpandedAudioBriefingPersonas] = useState<string[]>(["editor"]);
  const [obsidianEnabled, setObsidianEnabled] = useState(false);
  const [notificationPriority, setNotificationPriority] = useState<NotificationPriorityRule>({
    sensitivity: "medium",
    daily_cap: 3,
    theme_weight: 1,
    immediate_enabled: true,
    briefing_enabled: true,
    review_enabled: true,
    goal_match_enabled: true,
  });
  const [obsidianRepoOwner, setObsidianRepoOwner] = useState("");
  const [obsidianRepoName, setObsidianRepoName] = useState("");
  const [obsidianRepoBranch, setObsidianRepoBranch] = useState("main");
  const [obsidianRootPath, setObsidianRootPath] = useState("Sifto/Favorites");
  const dialogState = useSettingsDialogState();
  const { uiFonts, llm, presets, audioBriefingPickers, summaryAudioPickers } = dialogState;
  const shouldLoadAudioBriefingPresets = activeSection === "audio-briefing" || presets.audioBriefingPresetSaveOpen || presets.audioBriefingPresetApplyOpen;
  const audioBriefingPresetsLoading = audioBriefingPresetsRefreshing || (shouldLoadAudioBriefingPresets && !audioBriefingPresetsLoaded);
  const [navigatorPersonaDefinitions, setNavigatorPersonaDefinitions] = useState<Record<string, NavigatorPersonaDefinition>>({});
  const loadSeqRef = useRef(0);
  const uiFontsDirtyRef = useRef(false);
  const {
    catalog,
    setCatalog,
    providerModelUpdates,
    dismissedModelUpdatesAt,
    dismissProviderModelUpdates,
    restoreProviderModelUpdates,
    aivisModelsData,
    aivisModelsLoading,
    aivisModelsSyncing,
    aivisModelsError,
    xaiVoicesData,
    xaiVoicesLoading,
    xaiVoicesSyncing,
    xaiVoicesError,
    openAITTSVoicesData,
    openAITTSVoicesLoading,
    openAITTSVoicesSyncing,
    openAITTSVoicesError,
    elevenLabsVoicesData,
    elevenLabsVoicesLoading,
    elevenLabsVoicesError,
    cartesiaTTSCatalogData,
    setCartesiaTTSCatalogData,
    cartesiaTTSCatalogLoading,
    cartesiaTTSCatalogError,
    setCartesiaTTSCatalogError,
    geminiTTSVoicesData,
    geminiTTSVoicesLoading,
    geminiTTSVoicesError,
    azureSpeechVoicesData,
    azureSpeechVoicesLoading,
    azureSpeechVoicesError,
    aivisUserDictionaries,
    aivisUserDictionariesLoading,
    aivisUserDictionariesError,
    loadAivisModels,
    loadXAIVoices,
    loadOpenAITTSVoices,
    loadElevenLabsVoices,
    loadCartesiaTTSCatalog,
    loadGeminiTTSVoices,
    loadAzureSpeechVoices,
    syncAivisModels,
    syncXAIVoices,
    syncOpenAITTSVoices,
    loadAivisUserDictionaries,
    resetXAIVoices,
    resetElevenLabsVoices,
    resetAivisUserDictionaries,
    markAivisUserDictionariesStale,
  } = useSettingsResources({ activeSection, settings, showToast, t });
  const summaryAudioVoiceStatus = useMemo(() => {
    return getSummaryAudioVoiceStatus(
      {
        tts_provider: summaryAudioProvider,
        tts_model: summaryAudioTTSModel,
        voice_model: summaryAudioVoiceModel,
        voice_style: summaryAudioVoiceStyle,
        provider_voice_label: summaryAudioProviderVoiceLabel,
        provider_voice_description: summaryAudioProviderVoiceDescription,
        speech_rate: Number(summaryAudioSpeechRate),
        emotional_intensity: Number(summaryAudioEmotionalIntensity),
        tempo_dynamics: Number(summaryAudioTempoDynamics),
        line_break_silence_seconds: Number(summaryAudioLineBreakSilenceSeconds),
        pitch: Number(summaryAudioPitch),
        volume_gain: Number(summaryAudioVolumeGain),
        aivis_user_dictionary_uuid: summaryAudioAivisUserDictionaryUUID || null,
      },
      aivisModelsData?.models ?? [],
      [],
      xaiVoicesData?.voices ?? [],
      openAITTSVoicesData?.voices ?? [],
      geminiTTSVoicesData?.voices ?? [],
      elevenLabsVoicesData?.voices ?? [],
      cartesiaTTSCatalogData?.voices ?? [],
      azureSpeechVoicesData?.voices ?? [],
      Boolean(settings?.has_aivis_api_key),
      Boolean(settings?.has_fish_api_key),
      Boolean(settings?.has_xai_api_key),
      Boolean(settings?.has_openai_api_key),
      Boolean(settings?.has_elevenlabs_api_key),
      Boolean(settings?.has_azure_speech_api_key),
      Boolean(settings?.has_cartesia_api_key),
      settings?.azure_speech_region ?? "",
      Boolean(settings?.gemini_tts_enabled),
      t
    );
  }, [
    aivisModelsData?.models,
    azureSpeechVoicesData?.voices,
    cartesiaTTSCatalogData?.voices,
    elevenLabsVoicesData?.voices,
    geminiTTSVoicesData?.voices,
    openAITTSVoicesData?.voices,
    settings?.has_fish_api_key,
    settings?.has_elevenlabs_api_key,
    settings?.has_azure_speech_api_key,
    settings?.has_cartesia_api_key,
    settings?.gemini_tts_enabled,
    settings?.has_aivis_api_key,
    settings?.has_openai_api_key,
    settings?.has_xai_api_key,
    settings?.azure_speech_region,
    summaryAudioAivisUserDictionaryUUID,
    summaryAudioEmotionalIntensity,
    summaryAudioLineBreakSilenceSeconds,
    summaryAudioPitch,
    summaryAudioProvider,
    summaryAudioProviderVoiceDescription,
    summaryAudioProviderVoiceLabel,
    summaryAudioSpeechRate,
    summaryAudioTempoDynamics,
    summaryAudioTTSModel,
    summaryAudioVoiceModel,
    summaryAudioVoiceStyle,
    summaryAudioVolumeGain,
    t,
    xaiVoicesData?.voices,
  ]);
  const summaryAudioConfigured = getSummaryAudioReadiness(settings).ready;
  const navigatorPersonaCards = useMemo(
    () =>
      NAVIGATOR_PERSONA_KEYS.map((key) => ({
        key,
        ...EMPTY_NAVIGATOR_PERSONA,
        ...(navigatorPersonaDefinitions[key] as NavigatorPersonaDefinition | undefined),
      })),
    [navigatorPersonaDefinitions]
  );
  const llmModels = useSettingsLLMModels({
    settings,
    setSettings,
    catalog,
    providerModelUpdates,
    dismissedModelUpdatesAt,
    dismissProviderModelUpdates,
    restoreProviderModelUpdates,
    navigatorPersonaCards,
    queryClient,
    showToast,
    t,
    llm,
  });
  const syncAudioBriefingVoiceForm = useCallback((voices?: UserSettings["audio_briefing_persona_voices"] | AudioBriefingPersonaVoice[] | null) => {
    const defaults = buildDefaultAudioBriefingVoices(NAVIGATOR_PERSONA_KEYS);
    const byPersona = new Map((voices ?? []).map((voice) => [voice.persona, voice] as const));
    const nextVoices = defaults.map((voice) => byPersona.get(voice.persona) ?? voice);
    setAudioBriefingVoices(nextVoices);
    setAudioBriefingVoiceInputDrafts(buildAudioBriefingVoiceInputDrafts(nextVoices));
  }, []);

  const syncAudioBriefingSettingsForm = useCallback((audioBriefing?: UserSettings["audio_briefing"] | null) => {
    setAudioBriefingEnabled(Boolean(audioBriefing?.enabled));
    setAudioBriefingScheduleSelection(resolveAudioBriefingScheduleSelection(audioBriefing));
    setAudioBriefingArticlesPerEpisode(String(audioBriefing?.articles_per_episode ?? 5));
    setAudioBriefingTargetDurationMinutes(String(audioBriefing?.target_duration_minutes ?? 20));
    setAudioBriefingChunkTrailingSilenceSeconds(formatAudioBriefingDecimalInput(audioBriefing?.chunk_trailing_silence_seconds ?? 1.0));
    setAudioBriefingProgramName(audioBriefing?.program_name ?? "");
    setAudioBriefingDefaultPersonaMode(audioBriefing?.default_persona_mode === "random" ? "random" : "fixed");
    setAudioBriefingDefaultPersona(audioBriefing?.default_persona ?? "editor");
    setAudioBriefingConversationMode(audioBriefing?.conversation_mode === "duo" ? "duo" : "single");
    setAudioBriefingBGMEnabled(Boolean(audioBriefing?.bgm_enabled));
    setAudioBriefingBGMR2Prefix(audioBriefing?.bgm_r2_prefix ?? "");
  }, []);

  const syncAudioBriefingForm = useCallback(
    (audioBriefing?: UserSettings["audio_briefing"] | null, voices?: UserSettings["audio_briefing_persona_voices"] | null) => {
      syncAudioBriefingSettingsForm(audioBriefing);
      syncAudioBriefingVoiceForm(voices);
    },
    [syncAudioBriefingSettingsForm, syncAudioBriefingVoiceForm]
  );

  const syncAudioBriefingPresetForm = useCallback((preset: AudioBriefingPreset) => {
    syncAudioBriefingSettingsForm({
      enabled: audioBriefingEnabled,
      schedule_mode: audioBriefingScheduleSelection === "fixed3x" ? "fixed_slots_3x" : "interval",
      interval_hours: audioBriefingScheduleSelection === "interval3h" ? 3 : 6,
      articles_per_episode: Number(audioBriefingArticlesPerEpisode),
      target_duration_minutes: Number(audioBriefingTargetDurationMinutes),
      chunk_trailing_silence_seconds: Number(audioBriefingChunkTrailingSilenceSeconds),
      program_name: audioBriefingProgramName.trim() || null,
      default_persona_mode: preset.default_persona_mode === "random" ? "random" : "fixed",
      default_persona: preset.default_persona || "editor",
      conversation_mode: preset.conversation_mode === "duo" ? "duo" : "single",
      bgm_enabled: audioBriefingBGMEnabled,
      bgm_r2_prefix: audioBriefingBGMR2Prefix.trim() || null,
    });
    syncAudioBriefingVoiceForm(normalizeAudioBriefingPresetVoices(preset.voices ?? []));
    setExpandedAudioBriefingPersonas((prev) =>
      prev.includes(preset.default_persona) ? prev : [preset.default_persona]
    );
  }, [
    audioBriefingArticlesPerEpisode,
    audioBriefingBGMEnabled,
    audioBriefingBGMR2Prefix,
    audioBriefingChunkTrailingSilenceSeconds,
    audioBriefingEnabled,
    audioBriefingProgramName,
    audioBriefingScheduleSelection,
    audioBriefingTargetDurationMinutes,
    syncAudioBriefingSettingsForm,
    syncAudioBriefingVoiceForm,
  ]);

  const syncSummaryAudioForm = useCallback((summaryAudio?: UserSettings["summary_audio"] | null) => {
    const next = summaryAudio ?? buildDefaultSummaryAudioVoiceSettings();
    setSummaryAudioProvider(next.tts_provider || "aivis");
    setSummaryAudioTTSModel(next.tts_model ?? "");
    setSummaryAudioVoiceModel(next.voice_model ?? "");
    setSummaryAudioVoiceStyle(next.voice_style ?? "");
    setSummaryAudioProviderVoiceLabel(next.provider_voice_label ?? "");
    setSummaryAudioProviderVoiceDescription(next.provider_voice_description ?? "");
    setSummaryAudioSpeechRate(formatAudioBriefingDecimalInput(next.speech_rate ?? 1));
    setSummaryAudioEmotionalIntensity(formatAudioBriefingDecimalInput(next.emotional_intensity ?? 1));
    setSummaryAudioTempoDynamics(formatAudioBriefingDecimalInput(next.tempo_dynamics ?? 1));
    setSummaryAudioLineBreakSilenceSeconds(formatAudioBriefingDecimalInput(next.line_break_silence_seconds ?? 0.4));
    setSummaryAudioPitch(formatAudioBriefingDecimalInput(next.pitch ?? 0));
    setSummaryAudioVolumeGain(formatAudioBriefingDecimalInput(next.volume_gain ?? 0));
    setSummaryAudioAivisUserDictionaryUUID(next.aivis_user_dictionary_uuid ?? "");
    setSummaryAudioVoiceInputDrafts(buildSummaryAudioVoiceInputDrafts(next));
  }, []);

  const syncUIFontForm = useCallback((nextSettings?: UserSettings | null) => {
    setUIFontSansKey(nextSettings?.ui_font_sans_key?.trim() || DEFAULT_UI_FONT_SANS_KEY);
    setUIFontSerifKey(nextSettings?.ui_font_serif_key?.trim() || DEFAULT_UI_FONT_SERIF_KEY);
  }, []);

  const presetsLoadSeqRef = useRef(0);
  const fetchAudioBriefingPresets = useCallback(() => {
    const sequence = ++presetsLoadSeqRef.current;
    return api.listAudioBriefingPresets().then((presets) => {
      if (sequence !== presetsLoadSeqRef.current) return;
      setAudioBriefingPresets(presets ?? []);
      setAudioBriefingPresetsError(null);
    }).catch((e) => {
      if (sequence !== presetsLoadSeqRef.current) return;
      setAudioBriefingPresets([]);
      setAudioBriefingPresetsError(String(e));
    }).finally(() => {
      if (sequence === presetsLoadSeqRef.current) {
        setAudioBriefingPresetsLoaded(true);
        setAudioBriefingPresetsRefreshing(false);
      }
    });
  }, []);
  const loadAudioBriefingPresets = useCallback(() => {
    setAudioBriefingPresetsRefreshing(true);
    setAudioBriefingPresetsError(null);
    return fetchAudioBriefingPresets();
  }, [fetchAudioBriefingPresets]);

  const syncPodcastForm = useCallback((podcast?: UserSettings["podcast"] | null) => {
    setPodcastEnabled(Boolean(podcast?.enabled));
    setPodcastFeedSlug(podcast?.feed_slug ?? "");
    setPodcastRSSURL(buildPodcastRSSURL(podcast?.feed_slug, podcast?.rss_url));
    setPodcastTitle(podcast?.title ?? "");
    setPodcastDescription(podcast?.description ?? "");
    setPodcastAuthor(podcast?.author ?? "");
    setPodcastLanguage(podcast?.language ?? "ja");
    setPodcastCategory(podcast?.category ?? "");
    setPodcastSubcategory(podcast?.subcategory ?? "");
    setPodcastAvailableCategories(podcast?.available_categories ?? []);
    setPodcastExplicit(Boolean(podcast?.explicit));
    setPodcastArtworkURL(podcast?.artwork_url ?? "");
  }, []);

  const selectedPodcastCategory = useMemo(
    () => podcastAvailableCategories.find((option) => option.category === podcastCategory) ?? null,
    [podcastAvailableCategories, podcastCategory]
  );

  const isLLMModelsDirty = llmModels.isDirty;
  const syncLLMModelsForm = llmModels.syncForm;

  const fetchAndSyncSettings = useCallback(() => {
    const seq = ++loadSeqRef.current;
    return Promise.allSettled([
      queryClient.fetchQuery(settingsQueryOptions()),
      api.getLLMCatalog(),
      api.getNavigatorPersonas(),
      api.getPreferenceProfile(),
    ]).then(([settingsResult, catalogResult, personasResult, profileResult]) => {
      const data: UserSettings | null = settingsResult.status === "fulfilled" ? settingsResult.value : null;
      const nextCatalog: LLMCatalog | null = catalogResult.status === "fulfilled" ? catalogResult.value : null;
      const navigatorPersonas: Record<string, NavigatorPersonaDefinition> | null =
        personasResult.status === "fulfilled" ? personasResult.value : null;
      const preferenceProfileResult: { profile: PreferenceProfile | null; error: string | null } =
        profileResult.status === "fulfilled"
          ? { profile: profileResult.value, error: null }
          : { profile: null, error: localizePreferenceProfileErrorMessage(profileResult.reason, t) };
      if (seq !== loadSeqRef.current) return;
      if (!data) {
        setError(t("settings.loadFailed"));
        return;
      }
      if (data) {
        setSettings(data);
        setAivisUserDictionaryUUID(data.aivis_user_dictionary_uuid ?? "");
        if (!data.has_aivis_api_key) {
          resetAivisUserDictionaries();
        }
        if (!data.has_elevenlabs_api_key) {
          resetElevenLabsVoices();
        }
        if (!data.has_cartesia_api_key) {
          setCartesiaTTSCatalogData(null);
          setCartesiaTTSCatalogError(null);
        }
        if (!data.has_xai_api_key) {
          resetXAIVoices();
        }
        setBudgetUSD(data.monthly_budget_usd == null ? "" : String(data.monthly_budget_usd));
        setAlertEnabled(Boolean(data.budget_alert_enabled));
        setThresholdPct(data.budget_alert_threshold_pct ?? 20);
        setDigestEmailEnabled(Boolean(data.digest_email_enabled ?? true));
        syncAudioBriefingForm(data.audio_briefing, data.audio_briefing_persona_voices);
        syncPodcastForm(data.podcast);
        setReadingPlanWindow((data.reading_plan?.window as "24h" | "today_jst" | "7d") ?? "24h");
        const rpSize = data.reading_plan?.size;
        setReadingPlanSize(String(rpSize === 7 || rpSize === 15 || rpSize === 25 ? rpSize : 15));
        setReadingPlanDiversifyTopics(Boolean(data.reading_plan?.diversify_topics ?? true));
        setObsidianEnabled(Boolean(data.obsidian_export?.enabled));
        setNotificationPriority(data.notification_priority ?? { sensitivity: "medium", daily_cap: 3, theme_weight: 1, immediate_enabled: true, briefing_enabled: true, review_enabled: true, goal_match_enabled: true });
        setObsidianRepoOwner(data.obsidian_export?.github_repo_owner ?? "");
        setObsidianRepoName(data.obsidian_export?.github_repo_name ?? "");
        setObsidianRepoBranch(data.obsidian_export?.github_repo_branch ?? "main");
        setObsidianRootPath(data.obsidian_export?.vault_root_path ?? "Sifto/Favorites");
        syncSummaryAudioForm(data.summary_audio ?? null);
        if (!uiFontsDirtyRef.current) {
          syncUIFontForm(data);
        }
        if (!isLLMModelsDirty()) {
          syncLLMModelsForm(data.llm_models);
        }
      }
      if (nextCatalog) setCatalog(nextCatalog);
      if (navigatorPersonas) setNavigatorPersonaDefinitions(navigatorPersonas);
      setPreferenceProfile(preferenceProfileResult.profile);
      setPreferenceProfileError(preferenceProfileResult.error);
      setError(null);
    }).catch((e) => {
      if (seq !== loadSeqRef.current) return;
      setError(String(e));
    }).finally(() => {
      if (seq === loadSeqRef.current) {
        setLoading(false);
      }
    });
  }, [
    resetAivisUserDictionaries,
    resetElevenLabsVoices,
    resetXAIVoices,
    setCartesiaTTSCatalogData,
    setCartesiaTTSCatalogError,
    setCatalog,
    syncAudioBriefingForm,
    isLLMModelsDirty,
    syncLLMModelsForm,
    syncPodcastForm,
    syncSummaryAudioForm,
    syncUIFontForm,
    queryClient,
    setNotificationPriority,
    t,
  ]);
  const load = useCallback(() => {
    setLoading(true);
    setError(null);
    return fetchAndSyncSettings();
  }, [fetchAndSyncSettings]);

  useEffect(() => {
    void fetchAndSyncSettings();
    return () => { loadSeqRef.current += 1; };
  }, [fetchAndSyncSettings]);

  useEffect(() => {
    if (!shouldLoadAudioBriefingPresets || audioBriefingPresetsLoaded || audioBriefingPresetsRefreshing || audioBriefingPresets.length > 0) {
      return;
    }
    void fetchAudioBriefingPresets();
    const sequence = presetsLoadSeqRef.current;
    return () => {
      if (presetsLoadSeqRef.current === sequence) presetsLoadSeqRef.current += 1;
    };
  }, [
    shouldLoadAudioBriefingPresets,
    audioBriefingPresets.length,
    audioBriefingPresetsLoaded,
    audioBriefingPresetsRefreshing,
    fetchAudioBriefingPresets,
  ]);
  useEffect(() => () => { presetsLoadSeqRef.current += 1; }, []);

  useEffect(() => {
    ensureUIFontPreviewLoaded(uiFontSansKey);
  }, [uiFontSansKey]);

  useEffect(() => {
    ensureUIFontPreviewLoaded(uiFontSerifKey);
  }, [uiFontSerifKey]);

  const [previousDefaultPersona, setPreviousDefaultPersona] = useState(audioBriefingDefaultPersona);
  if (previousDefaultPersona !== audioBriefingDefaultPersona) {
    setPreviousDefaultPersona(audioBriefingDefaultPersona);
    setExpandedAudioBriefingPersonas((prev) => {
      if (prev.length === 0) return [audioBriefingDefaultPersona];
      if (prev.length === 1 && prev[0] === "editor" && audioBriefingDefaultPersona !== "editor") {
        return [audioBriefingDefaultPersona];
      }
      return prev;
    });
  }

  const [previousConversationMode, setPreviousConversationMode] = useState(audioBriefingConversationMode);
  if (previousConversationMode !== audioBriefingConversationMode) {
    setPreviousConversationMode(audioBriefingConversationMode);
    if (audioBriefingConversationMode === "duo") setAudioBriefingVoices((prev) =>
      prev.map((voice) =>
        voice.tts_provider === "elevenlabs" && voice.tts_model !== "eleven_v3"
          ? { ...voice, tts_model: "eleven_v3" }
          : voice,
      ),
    );
  }

  useEffect(() => {
    const params = new URLSearchParams(window.location.search);
    const inoreaderStatus = params.get("inoreader");
    if (inoreaderStatus === "connected") {
      showToast(t("settings.toast.inoreaderConnected"), "success");
    } else if (inoreaderStatus === "error") {
      showToast(t("settings.toast.inoreaderConnectError"), "error");
    }
    const obsidianStatus = params.get("obsidian_github");
    if (obsidianStatus === "connected") {
      showToast(t("settings.toast.obsidianGithubConnected"), "success");
    } else if (obsidianStatus === "error") {
      showToast(t("settings.toast.obsidianGithubConnectError"), "error");
    }
    if (inoreaderStatus || obsidianStatus) {
      params.delete("inoreader");
      params.delete("obsidian_github");
      const qs = params.toString();
      const nextURL = `${window.location.pathname}${qs ? `?${qs}` : ""}${window.location.hash}`;
      window.history.replaceState(null, "", nextURL);
    }
  }, [showToast, t]);

  const budgetRemainingTone = useMemo(() => {
    const v = settings?.current_month.remaining_budget_pct;
    if (v == null) return "text-zinc-700";
    if (v < 0) return "text-red-600";
    if (v < thresholdPct) return "text-amber-600";
    return "text-zinc-700";
  }, [settings?.current_month.remaining_budget_pct, thresholdPct]);

  const { accessCards, apiKeyCardLabels, llmProviders } = useSettingsApiKeys({
    settings,
    reload: load,
    confirm,
    showToast,
    t,
    onResetXAIVoices: resetXAIVoices,
    onMarkAivisUserDictionariesStale: markAivisUserDictionariesStale,
    onResetAivisUserDictionaries: resetAivisUserDictionaries,
    onClearAivisUserDictionarySelection: () => setAivisUserDictionaryUUID(""),
    onResetElevenLabsVoices: resetElevenLabsVoices,
  });

  // Pure data-driven filter for LLM (from llm_api_keys / catalog). No fallback to static/ full registry for LLM cards.
  // TTS/special always included via explicit small list (LLM providers are exclusively data-driven).
  const nonLLMSpecials = ['azure_speech', 'aivis', 'elevenlabs', 'cartesia', 'fish'];
  const filteredAccessCards = Array.isArray(accessCards)
    ? accessCards.filter((c: unknown) => {
        const card = c as { id?: string };
        const id = card?.id || '';
        if (!id) return true;
        if (llmProviders && llmProviders.length > 0) {
          return llmProviders.includes(id) || nonLLMSpecials.includes(id);
        }
        // no LLM data: explicitly exclude any LLM cards; only TTS/special
        return nonLLMSpecials.includes(id);
      })
    : accessCards;

  const { configuredProviderCount, activeAccessCard } = resolveAccessCardSelection(filteredAccessCards, activeAccessProvider);
  const {
    savedSansKey: savedUIFontSansKey,
    savedSerifKey: savedUIFontSerifKey,
    selectedSans: selectedUIFontSans,
    selectedSerif: selectedUIFontSerif,
    dirty: uiFontsDirty,
  } = buildUIFontState(settings, uiFontSansKey, uiFontSerifKey);

  useEffect(() => {
    uiFontsDirtyRef.current = uiFontsDirty;
  }, [uiFontsDirty]);

  async function submitBudget(e: FormEvent) {
    e.preventDefault();
    await saveBudgetSettingsAction({
      budgetUSD,
      alertEnabled,
      thresholdPct,
      digestEmailEnabled,
      setSaving: setSavingBudget,
      showToast,
      t,
      reload: load,
    });
  }

  async function submitUIFontSettings(e: FormEvent) {
    await submitSavingFormAction({
      event: e,
      setSaving: setSavingUIFontSettings,
      showToast,
      successMessage: t("settings.uiFonts.saved"),
      run: async () => {
        const resp = await api.updateUIFontSettings({
          ui_font_sans_key: uiFontSansKey,
          ui_font_serif_key: uiFontSerifKey,
        });
        persistUIFontSelection({
          sansKey: resp.ui_font_sans_key,
          serifKey: resp.ui_font_serif_key,
        });
        setSettings((prev) =>
          prev
            ? {
                ...prev,
                ui_font_sans_key: resp.ui_font_sans_key,
                ui_font_serif_key: resp.ui_font_serif_key,
              }
            : prev
        );
        void queryClient.invalidateQueries({ queryKey: queryKeys.settings.all() });
      },
    });
  }

  async function submitDigestDelivery(e: FormEvent) {
    e.preventDefault();
    if (!settings) return;
    await saveDigestDeliveryAction({
      monthlyBudgetUSD: settings.monthly_budget_usd,
      budgetAlertEnabled: settings.budget_alert_enabled,
      budgetAlertThresholdPct: settings.budget_alert_threshold_pct,
      digestEmailEnabled,
      setSaving: setSavingDigestDelivery,
      showToast,
      t,
      reload: load,
    });
  }

  async function submitReadingPlan(e: FormEvent) {
    e.preventDefault();
    await saveReadingPlanAction({
      readingPlanWindow,
      readingPlanSize,
      readingPlanDiversifyTopics,
      setSaving: setSavingReadingPlan,
      showToast,
      t,
      reload: load,
    });
  }

  async function submitObsidianExport(e: FormEvent) {
    e.preventDefault();
    await saveObsidianExportAction({
      enabled: obsidianEnabled,
      repoOwner: obsidianRepoOwner,
      repoName: obsidianRepoName,
      repoBranch: obsidianRepoBranch,
      rootPath: obsidianRootPath,
      setSaving: setSavingObsidianExport,
      showToast,
      t,
      setSettings,
    });
  }

  async function runObsidianExportNow() {
    await runObsidianExportNowAction({
      setSaving: setRunningObsidianExport,
      showToast,
      t,
      reload: load,
    });
  }

  async function saveAivisUserDictionary() {
    await saveAivisUserDictionaryAction({
      dictionaryUUID: aivisUserDictionaryUUID,
      setSaving: setSavingAivisDictionary,
      showToast,
      t,
      setDictionaryUUID: setAivisUserDictionaryUUID,
      setSettings,
    });
  }

  async function clearAivisUserDictionary() {
    await clearAivisUserDictionaryAction({
      setSaving: setDeletingAivisDictionary,
      showToast,
      t,
      setDictionaryUUID: setAivisUserDictionaryUUID,
      setSettings,
    });
  }

  async function handleDeleteInoreaderOAuth() {
    await deleteInoreaderOAuthAction({
      confirm,
      setSaving: setDeletingInoreaderOAuth,
      showToast,
      t,
      reload: load,
    });
  }

  async function handleResetPreferenceProfile() {
    await resetPreferenceProfileAction({
      confirm,
      setSaving: setResettingPreferenceProfile,
      showToast,
      t,
      reload: load,
    });
  }

  async function persistAudioBriefingSettings() {
    if (audioBriefingConversationMode === "duo" && configuredAudioBriefingVoiceCount < 2) {
      showToast(t("settings.audioBriefing.duoRequiresTwoVoices"), "error");
      return;
    }
    await runSavingAction({
      setSaving: setSavingAudioBriefing,
      showToast,
      successMessage: t("settings.toast.audioBriefingSaved"),
      run: async () => {
        const resp = await api.updateAudioBriefingSettings(
          buildAudioBriefingSettingsPayload({
            scheduleSelection: audioBriefingScheduleSelection,
            enabled: audioBriefingEnabled,
            articlesPerEpisode: audioBriefingArticlesPerEpisode,
            targetDurationMinutes: audioBriefingTargetDurationMinutes,
            chunkTrailingSilenceSeconds: audioBriefingChunkTrailingSilenceSeconds,
            programName: audioBriefingProgramName,
            defaultPersonaMode: audioBriefingDefaultPersonaMode,
            defaultPersona: audioBriefingDefaultPersona,
            conversationMode: audioBriefingConversationMode,
            bgmEnabled: audioBriefingBGMEnabled,
            bgmPrefix: audioBriefingBGMR2Prefix,
          })
        );
        setSettings((prev) => mergeAudioBriefingIntoSettings(prev, resp.audio_briefing));
        syncAudioBriefingSettingsForm(resp.audio_briefing);
      },
    });
  }

  async function submitAudioBriefingSettings(e: FormEvent) {
    e.preventDefault();
    await persistAudioBriefingSettings();
  }

  async function persistPodcastSettings() {
    await runSavingAction({
      setSaving: setSavingPodcast,
      showToast,
      successMessage: t("settings.toast.podcastSaved"),
      run: async () => {
        const resp = await api.updatePodcastSettings(
          buildPodcastSettingsPayload({
            enabled: podcastEnabled,
            feedSlug: podcastFeedSlug,
            rssURL: podcastRSSURL,
            title: podcastTitle,
            description: podcastDescription,
            author: podcastAuthor,
            language: podcastLanguage,
            category: podcastCategory,
            subcategory: podcastSubcategory,
            explicit: podcastExplicit,
            artworkURL: podcastArtworkURL,
          })
        );
        setSettings((prev) => mergePodcastIntoSettings(prev, resp.podcast));
        syncPodcastForm(resp.podcast);
      },
    });
  }

  async function submitPodcastSettings(e: FormEvent) {
    e.preventDefault();
    await persistPodcastSettings();
  }

  async function copyPodcastRSSURL() {
    await copyToClipboardAction({
      value: podcastRSSURL,
      writeText: (value) => navigator.clipboard.writeText(value),
      showToast,
      successMessage: t("settings.toast.podcastRSSCopied"),
    });
  }

  async function handlePodcastArtworkFileChange(file: File | null) {
    if (!file) return;
    setUploadingPodcastArtwork(true);
    try {
      const contentBase64 = await readFileAsBase64DataURL(file);
      const resp = await api.uploadPodcastArtwork({
        content_type: file.type || "image/jpeg",
        content_base64: contentBase64,
      });
      setPodcastArtworkURL(resp.artwork_url ?? "");
      setSettings((prev) =>
        buildPodcastSettingsAfterArtworkUpload({
          previousSettings: prev,
          artworkURL: resp.artwork_url ?? null,
          enabled: podcastEnabled,
          feedSlug: podcastFeedSlug,
          rssURL: podcastRSSURL,
          title: podcastTitle,
          description: podcastDescription,
          author: podcastAuthor,
          language: podcastLanguage,
          category: podcastCategory,
          subcategory: podcastSubcategory,
          availableCategories: podcastAvailableCategories,
          explicit: podcastExplicit,
        })
      );
      showToast(t("settings.toast.podcastArtworkUploaded"), "success");
    } catch (e) {
      showToast(String(e), "error");
    } finally {
      setUploadingPodcastArtwork(false);
    }
  }

  async function persistAudioBriefingVoices() {
    await runSavingAction({
      setSaving: setSavingAudioBriefingVoices,
      showToast,
      successMessage: t("settings.toast.audioBriefingVoicesSaved"),
      run: async () => {
        const resp = await api.updateAudioBriefingPersonaVoices(audioBriefingVoices);
        setSettings((prev) => mergeAudioBriefingVoicesIntoSettings(prev, resp.audio_briefing_persona_voices));
        syncAudioBriefingVoiceForm(resp.audio_briefing_persona_voices);
      },
    });
  }

  async function submitAudioBriefingVoices(e: FormEvent) {
    e.preventDefault();
    await persistAudioBriefingVoices();
  }

  async function submitAudioBriefingPresetSave() {
    await saveAudioBriefingPresetAction({
      name: presets.audioBriefingPresetName,
      presetsLoaded: audioBriefingPresetsLoaded,
      presets: audioBriefingPresets,
      loadPresets: api.listAudioBriefingPresets,
      setPresets: setAudioBriefingPresets,
      setPresetsLoaded: setAudioBriefingPresetsLoaded,
      setPresetsError: setAudioBriefingPresetsError,
      buildPayload: () =>
        buildAudioBriefingPresetRequest(
          presets.audioBriefingPresetName,
          audioBriefingDefaultPersonaMode,
          audioBriefingDefaultPersona,
          audioBriefingConversationMode,
          audioBriefingVoices,
        ),
      createPreset: api.createAudioBriefingPreset,
      updatePreset: api.updateAudioBriefingPreset,
      confirmOverwrite: async (name) =>
        confirm({
          title: t("settings.audioBriefing.presetOverwriteTitle"),
          message: t("settings.audioBriefing.presetOverwriteMessage").replace("{{name}}", name),
          confirmLabel: t("settings.audioBriefing.presetOverwriteConfirm"),
        }),
      onSaved: () => {
        presets.setAudioBriefingPresetSaveOpen(false);
        presets.setAudioBriefingPresetName("");
      },
      showToast,
      requiredNameMessage: t("settings.audioBriefing.presetNameRequired"),
      updatedMessage: t("settings.audioBriefing.presetUpdated"),
      savedMessage: t("settings.audioBriefing.presetSaved"),
      setSaving: presets.setAudioBriefingPresetSaving,
    });
  }

  function openAudioBriefingPresetSaveModal() {
    presets.setAudioBriefingPresetName("");
    presets.setAudioBriefingPresetSaveOpen(true);
  }

  async function openAudioBriefingPresetApplyModal() {
    await openAudioBriefingPresetApplyAction({
      presetsCount: audioBriefingPresets.length,
      setSelection: presets.setAudioBriefingPresetApplySelection,
      setOpen: presets.setAudioBriefingPresetApplyOpen,
      loadPresets: loadAudioBriefingPresets,
    });
  }

  function applyAudioBriefingPreset(preset: AudioBriefingPreset) {
    syncAudioBriefingPresetForm(preset);
    presets.setAudioBriefingPresetApplySelection(preset.id);
    presets.setAudioBriefingPresetApplyOpen(false);
    showToast(t("settings.audioBriefing.presetApplied"), "success");
  }

  async function persistSummaryAudioSettings() {
    await runSavingAction({
      setSaving: setSummaryAudioSaving,
      showToast,
      successMessage: t("settings.toast.summaryAudioSaved"),
      run: async () => {
        const resp = await api.updateSummaryAudioSettings(
          buildSummaryAudioSettingsPayload({
            provider: summaryAudioProvider,
            ttsModel: summaryAudioTTSModel,
            voiceModel: summaryAudioVoiceModel,
            voiceStyle: summaryAudioVoiceStyle,
            providerVoiceLabel: summaryAudioProviderVoiceLabel,
            providerVoiceDescription: summaryAudioProviderVoiceDescription,
            speechRate: summaryAudioSpeechRate,
            emotionalIntensity: summaryAudioEmotionalIntensity,
            tempoDynamics: summaryAudioTempoDynamics,
            lineBreakSilenceSeconds: summaryAudioLineBreakSilenceSeconds,
            pitch: summaryAudioPitch,
            volumeGain: summaryAudioVolumeGain,
            aivisUserDictionaryUUID: summaryAudioAivisUserDictionaryUUID,
          })
        );
        const nextSettings = mergeSummaryAudioIntoSettings(settings, resp.summary_audio ?? null);
        setSettings(nextSettings);
        if (nextSettings) {
          queryClient.setQueryData(queryKeys.settings.all(), nextSettings);
        }
        syncSummaryAudioForm(resp.summary_audio ?? null);
        void queryClient.invalidateQueries({ queryKey: queryKeys.settings.all() });
      },
    });
  }

  async function submitSummaryAudioSettings(e: FormEvent) {
    e.preventDefault();
    await persistSummaryAudioSettings();
  }

  function updateSummaryAudioProvider(nextProvider: string) {
    const normalized = nextProvider.trim().toLowerCase();
    const capabilities = getAudioBriefingProviderCapabilities(normalized);
    setSummaryAudioProvider(normalized);
    setSummaryAudioVoiceModel("");
    setSummaryAudioVoiceStyle("");
    setSummaryAudioProviderVoiceLabel("");
    setSummaryAudioProviderVoiceDescription("");
    setSummaryAudioTTSModel(getTTSProviderDefaultModel(normalized));
    if (!capabilities.requiresVoiceStyle) {
      setSummaryAudioVoiceStyle("");
    }
  }

  function updateSummaryAudioTTSModel(nextModel: string) {
    const currentVoice = openAITTSVoicesData?.voices.find((voice) => voice.voice_id === summaryAudioVoiceModel) ?? {
      voice_id: summaryAudioVoiceModel,
      metadata_json: null,
    };
    if (summaryAudioProvider === "openai" && summaryAudioVoiceModel && !isOpenAITTSVoiceCompatible(currentVoice, nextModel)) {
      setSummaryAudioVoiceModel("");
      setSummaryAudioProviderVoiceLabel("");
      setSummaryAudioProviderVoiceDescription("");
    }
    setSummaryAudioTTSModel(nextModel);
  }

  function updateSummaryAudioVoiceNumberInput(
    field: SummaryAudioNumericInputField,
    raw: string,
    applyParsedValue: (value: number) => void
  ) {
    setSummaryAudioVoiceInputDrafts((prev) => ({
      ...prev,
      [field]: raw,
    }));
    if (!raw || !isCompleteDecimalInput(raw)) return;
    const parsed = Number(raw);
    if (!Number.isFinite(parsed)) return;
    applyParsedValue(parsed);
  }

  function resetSummaryAudioVoiceNumberInput(field: SummaryAudioNumericInputField) {
    setSummaryAudioVoiceInputDrafts((prev) => ({
      ...prev,
      [field]: buildSummaryAudioVoiceInputDrafts({
        tts_provider: summaryAudioProvider,
        tts_model: summaryAudioTTSModel,
        voice_model: summaryAudioVoiceModel,
        voice_style: summaryAudioVoiceStyle,
        provider_voice_label: summaryAudioProviderVoiceLabel,
        provider_voice_description: summaryAudioProviderVoiceDescription,
        speech_rate: Number(summaryAudioSpeechRate),
        emotional_intensity: Number(summaryAudioEmotionalIntensity),
        tempo_dynamics: Number(summaryAudioTempoDynamics),
        line_break_silence_seconds: Number(summaryAudioLineBreakSilenceSeconds),
        pitch: Number(summaryAudioPitch),
        volume_gain: Number(summaryAudioVolumeGain),
        aivis_user_dictionary_uuid: summaryAudioAivisUserDictionaryUUID || null,
      })[field],
    }));
  }

  function updateAudioBriefingVoice(persona: string, patch: Partial<AudioBriefingPersonaVoice>) {
    setAudioBriefingVoices((prev) =>
      prev.map((voice) => {
        if (voice.persona !== persona) return voice;
        const nextVoice = { ...voice, ...patch };
        if ("tts_provider" in patch) {
          const nextProvider = nextVoice.tts_provider.trim().toLowerCase();
          const capabilities = getAudioBriefingProviderCapabilities(nextProvider);
          nextVoice.tts_model = getAudioBriefingTTSProviderDefaultModel(nextProvider, audioBriefingConversationMode);
          if (!capabilities.requiresVoiceStyle) {
            nextVoice.voice_style = "";
          }
          if (nextProvider !== "fish" && nextProvider !== "elevenlabs") {
            nextVoice.provider_voice_label = "";
            nextVoice.provider_voice_description = "";
          }
          setAudioBriefingVoiceInputDrafts((drafts) => ({
            ...drafts,
            [persona]: buildAudioBriefingVoiceInputDrafts([nextVoice])[persona],
          }));
        }
        return nextVoice;
      })
    );
  }

  function updateAudioBriefingVoiceNumberInput(
    persona: string,
    field: AudioBriefingNumericInputField,
    raw: string,
    applyParsedValue: (value: number) => Partial<AudioBriefingPersonaVoice>
  ) {
    setAudioBriefingVoiceInputDrafts((prev) => ({
      ...prev,
      [persona]: {
        ...prev[persona],
        [field]: raw,
      },
    }));
    if (!raw || !isCompleteDecimalInput(raw)) return;
    const parsed = Number(raw);
    if (!Number.isFinite(parsed)) return;
    updateAudioBriefingVoice(persona, applyParsedValue(parsed));
  }

  function resetAudioBriefingVoiceNumberInput(persona: string, field: AudioBriefingNumericInputField) {
    setAudioBriefingVoiceInputDrafts((prev) => {
      const voice = audioBriefingVoices.find((item) => item.persona === persona);
      if (!voice) return prev;
      return {
        ...prev,
        [persona]: {
          ...prev[persona],
          [field]: buildAudioBriefingVoiceInputDrafts([voice])[persona][field],
        },
      };
    });
  }

  function toggleAudioBriefingPersona(persona: string) {
    setExpandedAudioBriefingPersonas((prev) =>
      prev.includes(persona) ? prev.filter((item) => item !== persona) : [...prev, persona]
    );
  }

  const {
    openAivisPicker,
    openXAIPicker,
    openFishPicker,
    openElevenLabsPicker,
    openOpenAITTSPicker,
    openGeminiTTSPicker,
    openAzureSpeechPicker,
  } = buildAudioBriefingPickerOpeners({
    pickers: {
      setAivisPickerPersona: audioBriefingPickers.setAivisPickerPersona,
      setFishPickerPersona: audioBriefingPickers.setFishPickerPersona,
      setXAIPickerPersona: audioBriefingPickers.setXAIPickerPersona,
      setElevenLabsPickerPersona: audioBriefingPickers.setElevenLabsPickerPersona,
      setOpenAITTPickerPersona: audioBriefingPickers.setOpenAITTPickerPersona,
      setGeminiTTSPickerPersona: audioBriefingPickers.setGeminiTTSPickerPersona,
      setAzureSpeechPickerPersona: audioBriefingPickers.setAzureSpeechPickerPersona,
    },
    aivisModelsData,
    xaiVoicesData,
    elevenLabsVoicesData,
    openAITTSVoicesData,
    geminiTTSVoicesData,
    azureSpeechVoicesData,
    loadAivisModels,
    loadXAIVoices,
    loadElevenLabsVoices,
    loadOpenAITTSVoices,
    loadGeminiTTSVoices,
    loadAzureSpeechVoices,
  });

  if (loading) return { loading: true as const, error: null, settings: null, t, load };
  if (error) return { loading: false as const, error, settings: null, t, load };
  if (!settings) return { loading: false as const, error: t("settings.loadFailed"), settings: null, t, load };

  const activeAivisVoice = findAudioBriefingActiveVoice(audioBriefingVoices, audioBriefingPickers.aivisPickerPersona);
  const activeXAIVoice = findAudioBriefingActiveVoice(audioBriefingVoices, audioBriefingPickers.xaiPickerPersona);
  const activeElevenLabsVoice = findAudioBriefingActiveVoice(audioBriefingVoices, audioBriefingPickers.elevenLabsPickerPersona);
  const activeOpenAITTSVoice = findAudioBriefingActiveVoice(audioBriefingVoices, audioBriefingPickers.openAITTPickerPersona);
  const activeGeminiTTSVoice = findAudioBriefingActiveVoice(audioBriefingVoices, audioBriefingPickers.geminiTTSPickerPersona);
  const activeAzureSpeechVoice = findAudioBriefingActiveVoice(audioBriefingVoices, audioBriefingPickers.azureSpeechPickerPersona);
  const {
    audioBriefingAivisModels,
    audioBriefingXAIVoices,
    audioBriefingElevenLabsVoices,
    audioBriefingOpenAITTSVoices,
    audioBriefingGeminiTTSVoices,
    audioBriefingAzureSpeechVoices,
    summaryAudioAivisModels,
    summaryAudioXAIVoices,
    summaryAudioElevenLabsVoices,
    summaryAudioOpenAITTSVoices,
    summaryAudioGeminiTTSVoices,
    summaryAudioAzureSpeechVoices,
    summaryAudioCartesiaVoices,
    summaryAudioCartesiaTTSModels,
  } = buildVoicePickerCatalogData(aivisModelsData, xaiVoicesData, elevenLabsVoicesData, openAITTSVoicesData, geminiTTSVoicesData, azureSpeechVoicesData, cartesiaTTSCatalogData);
  const hasUserAivisAPIKey = Boolean(settings?.has_aivis_api_key);
  const hasUserFishAPIKey = Boolean(settings?.has_fish_api_key);
  const hasUserXAIAPIKey = Boolean(settings?.has_xai_api_key);
  const hasUserElevenLabsAPIKey = Boolean(settings?.has_elevenlabs_api_key);
  const hasUserOpenAIAPIKey = Boolean(settings?.has_openai_api_key);
  const hasUserAzureSpeechAPIKey = Boolean(settings?.has_azure_speech_api_key);
  const hasUserCartesiaAPIKey = Boolean(settings?.has_cartesia_api_key);
  const azureSpeechRegion = settings?.azure_speech_region?.trim() || "";
  const geminiTTSEnabled = Boolean(settings?.gemini_tts_enabled);
  const summaryAudioProviderCapabilities = getAudioBriefingProviderCapabilities(summaryAudioProvider);
  const summaryAudioResolvedVoice = summaryAudioProvider === "aivis"
    ? resolveAivisVoiceSelection(summaryAudioAivisModels, {
        voice_model: summaryAudioVoiceModel,
        voice_style: summaryAudioVoiceStyle,
      })
    : summaryAudioProvider === "fish"
      ? null
      : summaryAudioProvider === "cartesia"
        ? resolveCartesiaVoiceSelection(summaryAudioCartesiaVoices, { voice_model: summaryAudioVoiceModel })
      : summaryAudioProvider === "xai"
        ? resolveXAIVoiceSelection(summaryAudioXAIVoices, { voice_model: summaryAudioVoiceModel })
        : summaryAudioProvider === "elevenlabs"
          ? resolveElevenLabsVoiceSelection(summaryAudioElevenLabsVoices, { voice_model: summaryAudioVoiceModel })
        : summaryAudioProvider === "openai"
        ? resolveOpenAITTSVoiceSelection(summaryAudioOpenAITTSVoices, { voice_model: summaryAudioVoiceModel })
        : summaryAudioProvider === "gemini_tts"
          ? resolveGeminiTTSVoiceSelection(summaryAudioGeminiTTSVoices, { voice_model: summaryAudioVoiceModel })
          : summaryAudioProvider === "azure_speech"
            ? resolveAzureSpeechVoiceSelection(summaryAudioAzureSpeechVoices, { voice_model: summaryAudioVoiceModel })
          : null;
  const summaryAudioResolvedAivisVoice = summaryAudioProvider === "aivis"
    ? (summaryAudioResolvedVoice as ReturnType<typeof resolveAivisVoiceSelection> | null)
    : null;
  const summaryAudioResolvedXAIVoice = summaryAudioProvider === "xai"
    ? (summaryAudioResolvedVoice as XAIVoiceSnapshot | null)
    : null;
  const summaryAudioResolvedElevenLabsVoice = summaryAudioProvider === "elevenlabs"
    ? (summaryAudioResolvedVoice as ElevenLabsVoiceCatalogEntry | null)
    : null;
  const summaryAudioResolvedCartesiaVoice = summaryAudioProvider === "cartesia"
    ? (summaryAudioResolvedVoice as CartesiaVoiceCatalogEntry | null)
    : null;
  const summaryAudioResolvedOpenAIVoice = summaryAudioProvider === "openai"
    ? (summaryAudioResolvedVoice as OpenAITTSVoiceSnapshot | null)
    : null;
  const summaryAudioResolvedGeminiVoice = summaryAudioProvider === "gemini_tts"
    ? (summaryAudioResolvedVoice as GeminiTTSVoiceCatalogEntry | null)
    : null;
  const summaryAudioResolvedAzureSpeechVoice = summaryAudioProvider === "azure_speech"
    ? (summaryAudioResolvedVoice as AzureSpeechVoiceCatalogEntry | null)
    : null;
  const audioBriefingVoiceSummaries = audioBriefingVoices.map((voice) => ({
    voice,
    resolved: voice.tts_provider === "aivis"
      ? resolveAivisVoiceSelection(audioBriefingAivisModels, voice)
      : voice.tts_provider === "fish"
        ? null
      : voice.tts_provider === "xai"
        ? resolveXAIVoiceSelection(audioBriefingXAIVoices, voice)
        : voice.tts_provider === "elevenlabs"
          ? resolveElevenLabsVoiceSelection(audioBriefingElevenLabsVoices, voice)
        : voice.tts_provider === "openai"
        ? resolveOpenAITTSVoiceSelection(audioBriefingOpenAITTSVoices, voice)
          : voice.tts_provider === "gemini_tts"
            ? resolveGeminiTTSVoiceSelection(audioBriefingGeminiTTSVoices, voice)
          : voice.tts_provider === "azure_speech"
            ? resolveAzureSpeechVoiceSelection(audioBriefingAzureSpeechVoices, voice)
        : null,
    status: getAudioBriefingVoiceStatus(
      voice,
      audioBriefingAivisModels,
      [],
      audioBriefingXAIVoices,
      audioBriefingOpenAITTSVoices,
      audioBriefingGeminiTTSVoices,
      audioBriefingElevenLabsVoices,
      audioBriefingAzureSpeechVoices,
      hasUserAivisAPIKey,
      hasUserFishAPIKey,
      hasUserXAIAPIKey,
      hasUserOpenAIAPIKey,
      hasUserElevenLabsAPIKey,
      hasUserAzureSpeechAPIKey,
      azureSpeechRegion,
      geminiTTSEnabled,
      audioBriefingConversationMode,
      t
    ),
  }));
  const configuredAudioBriefingVoiceCount = audioBriefingVoiceSummaries.filter((entry) => entry.status.configured).length;
  const audioBriefingVoiceAttentionCount = audioBriefingVoiceSummaries.filter((entry) => entry.status.tone === "warn").length;
  const audioBriefingVoiceReadyCount = audioBriefingVoiceSummaries.filter((entry) => entry.status.tone === "ok").length;
  const summaryAudioVoiceDisplay = resolveTTSVoiceDisplay({
    provider: summaryAudioProvider,
    voiceModel: summaryAudioVoiceModel,
    voiceStyle: summaryAudioVoiceStyle,
    providerVoiceLabel: summaryAudioProviderVoiceLabel,
    providerVoiceDescription: summaryAudioProviderVoiceDescription,
    unsetText: t("settings.summaryAudio.unsetShort"),
    t,
    aivisResolved: summaryAudioResolvedAivisVoice,
    xaiResolved: summaryAudioResolvedXAIVoice,
    openAIResolved: summaryAudioResolvedOpenAIVoice,
    geminiResolved: summaryAudioResolvedGeminiVoice,
    elevenLabsResolved: summaryAudioResolvedElevenLabsVoice,
    cartesiaResolved: summaryAudioResolvedCartesiaVoice,
    azureSpeechResolved: summaryAudioResolvedAzureSpeechVoice,
  });
  const summaryAudioResolvedVoiceLabel = summaryAudioVoiceDisplay.label;
  const summaryAudioResolvedVoiceDetail = summaryAudioVoiceDisplay.detail;
  const audioBriefingUsesAivisCloud = audioBriefingVoices.some((voice) => voice.tts_provider === "aivis");
  const audioBriefingNeedsAivisAPIKey = audioBriefingUsesAivisCloud && !hasUserAivisAPIKey;
  const audioBriefingUsesFish = audioBriefingVoices.some((voice) => voice.tts_provider === "fish");
  const audioBriefingNeedsFishAPIKey = audioBriefingUsesFish && !hasUserFishAPIKey;
  const audioBriefingUsesXAI = audioBriefingVoices.some((voice) => voice.tts_provider === "xai");
  const audioBriefingNeedsXAIAPIKey = audioBriefingUsesXAI && !hasUserXAIAPIKey;
  const audioBriefingUsesElevenLabs = audioBriefingVoices.some((voice) => voice.tts_provider === "elevenlabs");
  const audioBriefingNeedsElevenLabsAPIKey = audioBriefingUsesElevenLabs && !hasUserElevenLabsAPIKey;
  const audioBriefingUsesOpenAI = audioBriefingVoices.some((voice) => voice.tts_provider === "openai");
  const audioBriefingNeedsOpenAIAPIKey = audioBriefingUsesOpenAI && !hasUserOpenAIAPIKey;
  const audioBriefingUsesAzureSpeech = audioBriefingVoices.some((voice) => voice.tts_provider === "azure_speech");
  const audioBriefingNeedsAzureSpeechAPIKey = audioBriefingUsesAzureSpeech && !hasUserAzureSpeechAPIKey;
  const audioBriefingNeedsAzureSpeechRegion = audioBriefingUsesAzureSpeech && !azureSpeechRegion;
  const audioBriefingUsesGeminiTTS = audioBriefingVoices.some((voice) => voice.tts_provider === "gemini_tts");
  const audioBriefingNeedsGeminiAccess = audioBriefingUsesGeminiTTS && !geminiTTSEnabled;
  const geminiDuoModelCounts = audioBriefingVoices.reduce((acc, voice) => {
    if (voice.tts_provider !== "gemini_tts") return acc;
    const model = voice.tts_model.trim();
    const selectedVoice = voice.voice_model.trim();
    if (!model || !selectedVoice) return acc;
    acc.set(model, (acc.get(model) ?? 0) + 1);
    return acc;
  }, new Map<string, number>());
  const geminiDuoBestModelEntry = Array.from(geminiDuoModelCounts.entries()).sort((a, b) => b[1] - a[1])[0] ?? null;
  const geminiDuoCompatiblePersonaCount = geminiDuoBestModelEntry?.[1] ?? 0;
  const geminiDuoCompatibleModel = geminiDuoBestModelEntry?.[0] ?? "";
  const geminiDuoReady = geminiTTSEnabled && geminiDuoCompatiblePersonaCount >= 2;
  const fishDuoVoicesByModel = new Map<string, Set<string>>();
  for (const voice of audioBriefingVoices) {
    if (voice.tts_provider !== "fish" || !["s2-pro", "s3-pro"].includes(voice.tts_model) || !voice.voice_model.trim()) continue;
    const voices = fishDuoVoicesByModel.get(voice.tts_model) ?? new Set<string>();
    voices.add(voice.voice_model.trim());
    fishDuoVoicesByModel.set(voice.tts_model, voices);
  }
  const fishDuoBestModelEntry = Array.from(fishDuoVoicesByModel.entries())
    .sort((a, b) => b[1].size - a[1].size || (a[0] === "s2-pro" ? -1 : 1))[0] ?? null;
  const fishDuoCompatibleModel = fishDuoBestModelEntry?.[0] ?? "s2-pro";
  const fishDuoDistinctVoiceCount = fishDuoBestModelEntry?.[1].size ?? 0;
  const fishDuoReady = hasUserFishAPIKey && fishDuoDistinctVoiceCount >= 2;
  const elevenLabsDuoCompatibleVoices = audioBriefingVoices.filter((voice) =>
    voice.tts_provider === "elevenlabs" && voice.tts_model === "eleven_v3" && voice.voice_model.trim().length > 0
  );
  const elevenLabsDuoDistinctVoiceCount = new Set(elevenLabsDuoCompatibleVoices.map((voice) => voice.voice_model.trim())).size;
  const elevenLabsDuoReady = hasUserElevenLabsAPIKey && elevenLabsDuoDistinctVoiceCount >= 2;

  const sectionNavItems = buildSettingsSectionNavItems({
    t,
    configuredProviderCount,
    accessCardCount: filteredAccessCards.length,
    readingPlanWindow,
    readingPlanSize,
    readingPlanDiversifyTopics,
    navigatorEnabled: llmModels.navigatorSummary.enabled,
    navigatorPersonaMode: llmModels.navigatorSummary.personaMode,
    navigatorPersona: llmModels.navigatorSummary.persona,
    navigatorModel: llmModels.navigatorSummary.model,
    audioBriefingEnabled,
    audioBriefingScheduleSummary: formatAudioBriefingScheduleSelection(audioBriefingScheduleSelection, t),
    audioBriefingArticlesPerEpisode,
    summaryAudioProvider,
    summaryAudioVoiceModel,
    preferenceProfileStatus: preferenceProfile?.status ?? null,
    preferenceProfileConfidence: preferenceProfile?.confidence ?? null,
    preferenceProfileError: Boolean(preferenceProfileError),
    digestEmailEnabled,
    notificationBriefingEnabled: notificationPriority.briefing_enabled,
    notificationDailyCap: notificationPriority.daily_cap,
    hasInoreaderOAuth: settings.has_inoreader_oauth,
    hasObsidianGithubInstallation: Boolean(settings.obsidian_export?.github_authorized),
    monthlyBudgetUSD: settings.monthly_budget_usd,
    remainingBudgetPct: settings.current_month.remaining_budget_pct,
  });

  const railNotes = buildSettingsRailNotes({
    t,
    providerModelUpdateCount: llmModels.visibleProviderModelUpdates.length,
    notificationBriefingEnabled: notificationPriority.briefing_enabled,
    notificationImmediateEnabled: notificationPriority.immediate_enabled,
    notificationDailyCap: notificationPriority.daily_cap,
    currentMonthJST: settings.current_month.month_jst,
    remainingBudgetPct: settings.current_month.remaining_budget_pct,
  });

  const selectedSectionMeta = buildSettingsSectionMeta(activeSection, t);

  const audioBriefingOpenSystemForProvider = (provider: string) => {
    setActiveSection("system");
    setActiveAccessProvider(provider);
  };

  const audioBriefingSettingsForm = {
    onSubmitSettings: submitAudioBriefingSettings,
    savingSettings: savingAudioBriefing,
    onSubmitModels: llmModels.audioBriefingSettingsForm.onSubmitModels,
    savingModels: llmModels.audioBriefingSettingsForm.savingModels,
  };

  const audioBriefingSettingsState = buildAudioBriefingSettingsState({
    presetsLoading: audioBriefingPresetsLoading,
    presetsCount: audioBriefingPresets.length,
    enabled: audioBriefingEnabled,
    programName: audioBriefingProgramName,
    scheduleSelection: audioBriefingScheduleSelection,
    articlesPerEpisode: audioBriefingArticlesPerEpisode,
    targetDurationMinutes: audioBriefingTargetDurationMinutes,
    chunkTrailingSilenceSeconds: audioBriefingChunkTrailingSilenceSeconds,
    conversationMode: audioBriefingConversationMode,
    defaultPersonaMode: audioBriefingDefaultPersonaMode,
    defaultPersona: audioBriefingDefaultPersona,
    navigatorPersonaCards,
    bgmEnabled: audioBriefingBGMEnabled,
    bgmPrefix: audioBriefingBGMR2Prefix,
  });

  const audioBriefingDuoReadiness = buildAudioBriefingDuoReadiness({
    geminiDuoReady,
    geminiDuoCompatiblePersonaCount,
    geminiDuoCompatibleModel,
    fishDuoReady,
    fishDuoDistinctVoiceCount,
    fishDuoCompatibleModel,
    elevenLabsDuoReady,
    elevenLabsDuoDistinctVoiceCount,
  });

  const audioBriefingDictionaryState = buildAudioBriefingDictionaryState({
    hasAivisAPIKey: Boolean(settings?.has_aivis_api_key),
    aivisUserDictionariesLoading,
    aivisUserDictionariesError,
    aivisUserDictionaries,
    aivisUserDictionaryUUID,
    savingAivisDictionary,
    deletingAivisDictionary,
    savedAivisUserDictionaryUUID: settings?.aivis_user_dictionary_uuid ?? "",
  });

  const audioBriefingSettingsActions = {
    onOpenPresetApplyModal: () => {
      void openAudioBriefingPresetApplyModal();
    },
    onOpenPresetSaveModal: () => {
      void openAudioBriefingPresetSaveModal();
    },
    onChangeEnabled: setAudioBriefingEnabled,
    onChangeProgramName: setAudioBriefingProgramName,
    onChangeScheduleSelection: setAudioBriefingScheduleSelection,
    onChangeArticlesPerEpisode: setAudioBriefingArticlesPerEpisode,
    onChangeTargetDurationMinutes: setAudioBriefingTargetDurationMinutes,
    onChangeChunkTrailingSilenceSeconds: setAudioBriefingChunkTrailingSilenceSeconds,
    onChangeConversationMode: setAudioBriefingConversationMode,
    onChangeDefaultPersonaMode: setAudioBriefingDefaultPersonaMode,
    onChangeDefaultPersona: setAudioBriefingDefaultPersona,
    onChangeBGMEnabled: setAudioBriefingBGMEnabled,
    onChangeBGMPrefix: setAudioBriefingBGMR2Prefix,
    onChangeAudioBriefingScriptModel: llmModels.audioBriefingScriptActions.onChangeAudioBriefingScriptModel,
    onChangeAudioBriefingScriptFallbackModel: llmModels.audioBriefingScriptActions.onChangeAudioBriefingScriptFallbackModel,
    onRefreshAivisUserDictionaries: () => {
      void loadAivisUserDictionaries(true).catch(() => undefined);
    },
    onChangeAivisUserDictionaryUUID: setAivisUserDictionaryUUID,
    onSaveAivisUserDictionary: () => {
      void saveAivisUserDictionary();
    },
    onClearAivisUserDictionary: () => {
      void clearAivisUserDictionary();
    },
    onOpenSystem: () => setActiveSection("system"),
    onOpenSystemForProvider: audioBriefingOpenSystemForProvider,
  };

  const audioBriefingVoiceMatrixForm = {
    onSubmit: submitAudioBriefingVoices,
    saving: savingAudioBriefingVoices,
    onPersistAudioBriefingVoices: () => {
      void persistAudioBriefingVoices();
    },
  };

  const audioBriefingVoiceMatrixStatus = buildAudioBriefingVoiceMatrixStatus({
    readyCount: audioBriefingVoiceReadyCount,
    attentionCount: audioBriefingVoiceAttentionCount,
    configuredCount: configuredAudioBriefingVoiceCount,
    totalCount: audioBriefingVoiceSummaries.length,
    aivisModelsError,
    xaiVoicesError,
    elevenLabsVoicesError,
    geminiTTSVoicesError,
    needsAivisAPIKey: audioBriefingNeedsAivisAPIKey,
    needsXAIAPIKey: audioBriefingNeedsXAIAPIKey,
    needsFishAPIKey: audioBriefingNeedsFishAPIKey,
    needsElevenLabsAPIKey: audioBriefingNeedsElevenLabsAPIKey,
    needsOpenAIAPIKey: audioBriefingNeedsOpenAIAPIKey,
    needsAzureSpeechAPIKey: audioBriefingNeedsAzureSpeechAPIKey,
    needsAzureSpeechRegion: audioBriefingNeedsAzureSpeechRegion,
    needsGeminiAccess: audioBriefingNeedsGeminiAccess,
    aivisLatestSyncedAt: aivisModelsData?.latest_run?.finished_at ?? undefined,
    openAITTSLatestSyncedAt: openAITTSVoicesData?.latest_run?.finished_at ?? undefined,
  });

  const audioBriefingVoiceMatrixAvailability = buildAudioBriefingVoiceMatrixAvailability({
    voiceSummaries: audioBriefingVoiceSummaries,
    expandedPersonas: expandedAudioBriefingPersonas,
    defaultPersona: audioBriefingDefaultPersona,
    conversationMode: audioBriefingConversationMode,
    hasUserFishAPIKey,
    hasUserXAIAPIKey,
    hasUserOpenAIAPIKey,
    hasUserElevenLabsAPIKey,
    hasUserAzureSpeechAPIKey,
    geminiTTSEnabled,
  });

  const audioBriefingVoiceMatrixCatalogs = buildAudioBriefingVoiceMatrixCatalogs({
    audioBriefingAivisModels,
    audioBriefingXAIVoices,
    audioBriefingOpenAITTSVoices,
    audioBriefingGeminiTTSVoices,
    audioBriefingAzureSpeechVoices,
    audioBriefingElevenLabsVoices,
    audioBriefingVoiceInputDrafts,
    aivisModelsSyncing,
    xaiVoicesSyncing,
    openAITTSVoicesSyncing,
    geminiTTSVoicesLoading,
    azureSpeechVoicesLoading,
  });

  const audioBriefingVoiceMatrixActions = {
    onOpenSystemForProvider: audioBriefingOpenSystemForProvider,
    onSyncAivisModels: () => {
      void syncAivisModels();
    },
    onTogglePersona: toggleAudioBriefingPersona,
    onUpdateVoice: updateAudioBriefingVoice,
    onOpenAivisPicker: (persona: string) => {
      void openAivisPicker(persona);
    },
    onOpenFishPicker: (persona: string) => {
      void openFishPicker(persona);
    },
    onOpenXAIPicker: (persona: string) => {
      void openXAIPicker(persona);
    },
    onOpenOpenAITTSPicker: (persona: string) => {
      void openOpenAITTSPicker(persona);
    },
    onOpenGeminiTTSPicker: (persona: string) => {
      void openGeminiTTSPicker(persona);
    },
    onOpenAzureSpeechPicker: (persona: string) => {
      void openAzureSpeechPicker(persona);
    },
    onOpenElevenLabsPicker: (persona: string) => {
      void openElevenLabsPicker(persona);
    },
    onUpdateVoiceNumberInput: (
      persona: string,
      field: "speech_rate" | "tempo_dynamics" | "emotional_intensity" | "line_break_silence_seconds" | "aivis_volume" | "pitch" | "volume_gain",
      raw: string
    ) => {
      const handlers = {
        speech_rate: (value: number) => ({ speech_rate: value }),
        tempo_dynamics: (value: number) => ({ tempo_dynamics: value }),
        emotional_intensity: (value: number) => ({ emotional_intensity: value }),
        line_break_silence_seconds: (value: number) => ({ line_break_silence_seconds: value }),
        aivis_volume: (value: number) => ({ volume_gain: value - 1 }),
        pitch: (value: number) => ({ pitch: value }),
        volume_gain: (value: number) => ({ volume_gain: value }),
      } as const;
      updateAudioBriefingVoiceNumberInput(persona, field, raw, handlers[field]);
    },
    onResetVoiceNumberInput: resetAudioBriefingVoiceNumberInput,
    onSyncXAIVoices: () => {
      void syncXAIVoices();
    },
    onSyncOpenAITTSVoices: () => {
      void syncOpenAITTSVoices().catch(() => undefined);
    },
    onLoadGeminiTTSVoices: () => {
      void loadGeminiTTSVoices().catch(() => undefined);
    },
    onLoadAzureSpeechVoices: () => {
      void loadAzureSpeechVoices().catch(() => undefined);
    },
  };

  const podcastForm = {
    onSubmit: submitPodcastSettings,
    saving: savingPodcast,
  };

  const podcastState = buildPodcastState({
    enabled: podcastEnabled,
    rssURL: podcastRSSURL,
    feedSlug: podcastFeedSlug,
    language: podcastLanguage,
    category: podcastCategory,
    subcategory: podcastSubcategory,
    availableCategories: podcastAvailableCategories,
    selectedCategory: selectedPodcastCategory,
    title: podcastTitle,
    author: podcastAuthor,
    description: podcastDescription,
    artworkURL: podcastArtworkURL,
    uploadingArtwork: uploadingPodcastArtwork,
    explicit: podcastExplicit,
  });

  const podcastActions = {
    onChangeEnabled: setPodcastEnabled,
    onCopyRSSURL: copyPodcastRSSURL,
    onChangeLanguage: setPodcastLanguage,
    onChangeCategory: (value: string) => {
      setPodcastCategory(value);
      setPodcastSubcategory("");
    },
    onChangeSubcategory: setPodcastSubcategory,
    onChangeTitle: setPodcastTitle,
    onChangeAuthor: setPodcastAuthor,
    onChangeDescription: setPodcastDescription,
    onChangeArtworkURL: setPodcastArtworkURL,
    onUploadArtwork: (file: File | null) => {
      void handlePodcastArtworkFileChange(file);
    },
    onUseDefaultArtwork: () => setPodcastArtworkURL(""),
    onChangeExplicit: setPodcastExplicit,
  };

  const summaryAudioForm = {
    onSubmit: submitSummaryAudioSettings,
    saving: summaryAudioSaving,
  };

  const summaryAudioState = buildSummaryAudioState({
    voiceStatus: summaryAudioVoiceStatus,
    configured: summaryAudioConfigured,
    provider: summaryAudioProvider,
    providerCapabilities: summaryAudioProviderCapabilities,
    ttsModel: summaryAudioTTSModel,
    voiceModel: summaryAudioVoiceModel,
    cartesiaTTSModels: summaryAudioCartesiaTTSModels,
    resolvedVoiceLabel: summaryAudioResolvedVoiceLabel,
    resolvedVoiceDetail: summaryAudioResolvedVoiceDetail,
    voicePickerDisabled:
      (summaryAudioProvider === "elevenlabs" && !hasUserElevenLabsAPIKey && !summaryAudioElevenLabsVoices.length)
      || (summaryAudioProvider === "cartesia" && !hasUserCartesiaAPIKey && !summaryAudioCartesiaVoices.length),
    voiceStyle: summaryAudioVoiceStyle,
    voiceInputDrafts: summaryAudioVoiceInputDrafts,
  });

  const summaryAudioActions = {
    onChangeProvider: updateSummaryAudioProvider,
    onChangeTTSModel: updateSummaryAudioTTSModel,
    onChangeVoiceModel: setSummaryAudioVoiceModel,
    onOpenVoicePicker: buildSummaryAudioPickerOpenAction({
      provider: summaryAudioProvider,
      openers: {
        setSummaryAudioAivisPickerOpen: summaryAudioPickers.setSummaryAudioAivisPickerOpen,
        setSummaryAudioFishPickerOpen: summaryAudioPickers.setSummaryAudioFishPickerOpen,
        setSummaryAudioElevenLabsPickerOpen: summaryAudioPickers.setSummaryAudioElevenLabsPickerOpen,
        setSummaryAudioXAIPickerOpen: summaryAudioPickers.setSummaryAudioXAIPickerOpen,
        setSummaryAudioOpenAITTPickerOpen: summaryAudioPickers.setSummaryAudioOpenAITTPickerOpen,
        setSummaryAudioGeminiTTSPickerOpen: summaryAudioPickers.setSummaryAudioGeminiTTSPickerOpen,
        setSummaryAudioAzureSpeechPickerOpen: summaryAudioPickers.setSummaryAudioAzureSpeechPickerOpen,
        setSummaryAudioCartesiaPickerOpen: summaryAudioPickers.setSummaryAudioCartesiaPickerOpen,
      },
      aivisModelsData,
      xaiVoicesData,
      elevenLabsVoicesData,
      openAITTSVoicesData,
      geminiTTSVoicesData,
      azureSpeechVoicesData,
      cartesiaTTSCatalogData,
      loadAivisModels,
      loadXAIVoices,
      loadElevenLabsVoices,
      loadOpenAITTSVoices,
      loadGeminiTTSVoices,
      loadAzureSpeechVoices,
      loadCartesiaTTSCatalog,
    }),
    onChangeVoiceStyle: setSummaryAudioVoiceStyle,
    onChangeNumberInput: (field: "speech_rate" | "tempo_dynamics" | "emotional_intensity" | "line_break_silence_seconds" | "pitch" | "volume_gain", raw: string) => {
      const handlers = {
        speech_rate: (value: number) => setSummaryAudioSpeechRate(String(value)),
        emotional_intensity: (value: number) => setSummaryAudioEmotionalIntensity(String(value)),
        tempo_dynamics: (value: number) => setSummaryAudioTempoDynamics(String(value)),
        line_break_silence_seconds: (value: number) => setSummaryAudioLineBreakSilenceSeconds(String(value)),
        pitch: (value: number) => setSummaryAudioPitch(String(value)),
        volume_gain: (value: number) => setSummaryAudioVolumeGain(String(value)),
      } as const;
      updateSummaryAudioVoiceNumberInput(field, raw, handlers[field]);
    },
    onBlurNumberInput: resetSummaryAudioVoiceNumberInput,
    onOpenSystem: () => setActiveSection("system"),
    onChangeAivisUserDictionaryUUID: setSummaryAudioAivisUserDictionaryUUID,
  };

  const audioBriefingPickerSelectActions = buildAudioBriefingPickerSelectActions({
    pickers: audioBriefingPickers,
    audioBriefingVoices,
    activeOpenAITTSVoice,
    activeGeminiTTSVoice,
    activeElevenLabsVoice,
    conversationMode: audioBriefingConversationMode,
    updateAudioBriefingVoice,
  });

  const summaryAudioPickerSelectActions = buildSummaryAudioPickerSelectActions({
    setSummaryAudioProvider,
    setSummaryAudioTTSModel,
    summaryAudioTTSModel,
    setSummaryAudioVoiceModel,
    setSummaryAudioVoiceStyle,
    setSummaryAudioProviderVoiceLabel,
    setSummaryAudioProviderVoiceDescription,
  });

  const summaryAudioIntegrations = buildSummaryAudioIntegrations({
    hasAivisAPIKey: Boolean(settings?.has_aivis_api_key),
    hasFishAPIKey: Boolean(settings?.has_fish_api_key),
    hasCartesiaAPIKey: hasUserCartesiaAPIKey,
    aivisUserDictionaryUUID: summaryAudioAivisUserDictionaryUUID,
    aivisUserDictionariesLoading,
    aivisUserDictionaries,
  });

  const integrationsState = buildIntegrationsState({
    hasInoreaderOAuth: Boolean(settings.has_inoreader_oauth),
    inoreaderTokenExpiresAt: settings.inoreader_token_expires_at,
    deletingInoreaderOAuth,
    obsidianEnabled,
    obsidianGithubConnected: Boolean(settings.obsidian_export?.github_authorized),
    obsidianRepoOwner,
    obsidianRepoName,
    obsidianRepoBranch,
    obsidianRootPath,
    obsidianLastSuccessAt: settings.obsidian_export?.last_success_at,
    savingObsidianExport,
    runningObsidianExport,
  });

  const integrationsActions = {
    onDeleteInoreaderOAuth: handleDeleteInoreaderOAuth,
    onSubmitObsidianExport: submitObsidianExport,
    onChangeObsidianEnabled: setObsidianEnabled,
    onChangeObsidianRepoOwner: setObsidianRepoOwner,
    onChangeObsidianRepoName: setObsidianRepoName,
    onChangeObsidianRepoBranch: setObsidianRepoBranch,
    onChangeObsidianRootPath: setObsidianRootPath,
    onRunObsidianExportNow: () => {
      void runObsidianExportNow();
    },
  };

  const systemUIFontState = {
    onSubmit: submitUIFontSettings,
    saving: savingUIFontSettings,
    dirty: uiFontsDirty,
    selectedSans: selectedUIFontSans,
    selectedSerif: selectedUIFontSerif,
    onOpenSansPicker: uiFonts.openSansPicker,
    onOpenSerifPicker: uiFonts.openSerifPicker,
  };

  const systemAccessState = buildSystemAccessState({
    configuredProviderCount,
    accessCards: filteredAccessCards,
    activeAccessCard,
    apiKeyCardLabels,
    onSelectProvider: setActiveAccessProvider,
  });

  const readingPlanForm = {
    onSubmit: submitReadingPlan,
    saving: savingReadingPlan,
  };

  const readingPlanState = buildReadingPlanState({
    window: readingPlanWindow,
    size: readingPlanSize,
    diversifyTopics: readingPlanDiversifyTopics,
  });

  const readingPlanActions = buildReadingPlanActions({
    onChangeWindow: setReadingPlanWindow,
    onChangeSize: setReadingPlanSize,
    onChangeDiversifyTopics: setReadingPlanDiversifyTopics,
    windowValue: readingPlanWindow,
    sizeValue: readingPlanSize,
  });

  const digestForm = {
    onSubmit: submitDigestDelivery,
    saving: savingDigestDelivery,
  };

  const digestState = buildDigestState({
    enabled: digestEmailEnabled,
  });

  const digestActions = buildDigestActions({
    onChangeEnabled: setDigestEmailEnabled,
  });

  const budgetForm = {
    onSubmit: submitBudget,
    saving: savingBudget,
  };

  const budgetState = buildBudgetState({
    budgetUSD,
    alertEnabled,
    thresholdPct,
    budgetRemainingTone,
    monthJst: settings.current_month.month_jst,
  });

  const budgetActions = buildBudgetActions({
    onChangeBudgetUSD: setBudgetUSD,
    onChangeAlertEnabled: setAlertEnabled,
    onChangeThresholdPct: setThresholdPct,
    budgetValue: budgetUSD,
    thresholdValue: thresholdPct,
  });

  const saveNotificationPriority = async (rule: NotificationPriorityRule) => {
    const res = await api.updateNotificationPriority(rule);
    setNotificationPriority(res.notification_priority);
    setSettings((prev) => (prev ? { ...prev, notification_priority: res.notification_priority } : prev));
  };

  return {
    loading: false as const,
    error: null,
    settings,
    t,
    activeSection,
    setActiveSection,
    sectionNavItems,
    railNotes,
    selectedSectionMeta,
    applyCostPerformancePreset: llmModels.applyCostPerformancePreset,
    toggleLLMExtras: llmModels.toggleLLMExtras,
    llm,
    modelSelectLabels: llmModels.modelSelectLabels,
    audioBriefingSettingsForm,
    audioBriefingSettingsState,
    audioBriefingDuoReadiness,
    audioBriefingScriptModels: llmModels.audioBriefingScriptModels,
    audioBriefingDictionaryState,
    audioBriefingSettingsActions,
    audioBriefingVoiceMatrixForm,
    audioBriefingVoiceMatrixStatus,
    audioBriefingVoiceMatrixAvailability,
    audioBriefingVoiceMatrixCatalogs,
    audioBriefingVoiceMatrixActions,
    podcastForm,
    podcastState,
    podcastActions,
    summaryAudioForm,
    summaryAudioState,
    summaryAudioActions,
    summaryAudioIntegrations,
    readingPlanForm,
    readingPlanState,
    readingPlanActions,
    preferenceProfile,
    preferenceProfileError,
    resettingPreferenceProfile,
    handleResetPreferenceProfile,
    load,
    digestForm,
    digestState,
    digestActions,
    notificationPriority,
    saveNotificationPriority,
    integrationsState,
    integrationsActions,
    llmModelsForm: llmModels.llmModelsForm,
    llmModelsState: llmModels.llmModelsState,
    llmModelsActions: llmModels.llmModelsActions,
    llmModelsExtras: llmModels.llmModelsExtras,
    unavailableSelectedModelWarnings: llmModels.unavailableSelectedModelWarnings,
    navigatorForm: llmModels.navigatorForm,
    navigatorState: llmModels.navigatorState,
    navigatorActions: llmModels.navigatorActions,
    budgetForm,
    budgetState,
    budgetActions,
    systemUIFontState,
    systemAccessState,
    audioBriefingPickers,
    summaryAudioPickers,
    audioBriefingVoices,
    audioBriefingVoiceSummaries,
    activeAivisVoice,
    activeXAIVoice,
    activeElevenLabsVoice,
    activeOpenAITTSVoice,
    activeGeminiTTSVoice,
    activeAzureSpeechVoice,
    aivisModelsData,
    aivisModelsLoading,
    aivisModelsSyncing,
    aivisModelsError,
    xaiVoicesLoading,
    xaiVoicesSyncing,
    xaiVoicesError,
    openAITTSVoicesLoading,
    openAITTSVoicesSyncing,
    openAITTSVoicesError,
    elevenLabsVoicesLoading,
    elevenLabsVoicesError,
    cartesiaTTSCatalogLoading,
    cartesiaTTSCatalogError,
    geminiTTSVoicesLoading,
    geminiTTSVoicesError,
    azureSpeechVoicesLoading,
    azureSpeechVoicesError,
    audioBriefingPresets,
    audioBriefingPresetsLoading,
    audioBriefingPresetsError,
    audioBriefingDefaultPersonaMode,
    audioBriefingDefaultPersona,
    audioBriefingConversationMode,
    audioBriefingVoiceInputDrafts,
    syncAivisModels,
    syncXAIVoices,
    syncOpenAITTSVoices,
    loadElevenLabsVoices,
    loadCartesiaTTSCatalog,
    loadGeminiTTSVoices,
    loadAzureSpeechVoices,
    audioBriefingPickerSelectActions,
    summaryAudioPickerSelectActions,
    summaryAudioVoiceModel,
    summaryAudioVoiceStyle,
    uiFonts,
    presets,
    uiFontSansOptions,
    uiFontSerifOptions,
    savedUIFontSansKey,
    savedUIFontSerifKey,
    uiFontSansKey,
    uiFontSerifKey,
    setUIFontSansKey,
    setUIFontSerifKey,
    modelComparisonEntries: llmModels.modelComparisonEntries,
    llmExtrasRef: llmModels.llmExtrasRef,
    audioBriefingAivisModels,
    audioBriefingXAIVoices,
    audioBriefingOpenAITTSVoices,
    audioBriefingGeminiTTSVoices,
    audioBriefingAzureSpeechVoices,
    audioBriefingElevenLabsVoices,
    summaryAudioAivisModels,
    summaryAudioXAIVoices,
    summaryAudioElevenLabsVoices,
    summaryAudioCartesiaVoices,
    summaryAudioCartesiaTTSModels,
    summaryAudioOpenAITTSVoices,
    summaryAudioGeminiTTSVoices,
    summaryAudioAzureSpeechVoices,
    openAudioBriefingPresetApplyModal,
    applyAudioBriefingPreset,
    submitAudioBriefingPresetSave,
    loadAudioBriefingPresets,
    tWithVars,
  };
}
