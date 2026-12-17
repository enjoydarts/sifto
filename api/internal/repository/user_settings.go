package repository

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/enjoydarts/sifto/api/internal/model"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type UserSettingsRepo struct{ db *pgxpool.Pool }

func NewUserSettingsRepo(db *pgxpool.Pool) *UserSettingsRepo { return &UserSettingsRepo{db: db} }

type BudgetAlertTarget struct {
	UserID                  string
	Email                   string
	Name                    *string
	MonthlyBudgetUSD        float64
	BudgetAlertThresholdPct int
}

func (r *UserSettingsRepo) ListUserIDsWithPoeAPIKey(ctx context.Context) ([]string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT user_id
		FROM user_settings
		WHERE poe_api_key_enc IS NOT NULL
		  AND poe_api_key_enc <> ''
		ORDER BY user_id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var userID string
		if err := rows.Scan(&userID); err != nil {
			return nil, err
		}
		out = append(out, userID)
	}
	return out, rows.Err()
}

func (r *UserSettingsRepo) ListUserIDsWithAINavigatorBriefEnabled(ctx context.Context) ([]string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT user_id
		FROM user_settings
		WHERE ai_navigator_brief_enabled = TRUE
		ORDER BY user_id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var userID string
		if err := rows.Scan(&userID); err != nil {
			return nil, err
		}
		out = append(out, userID)
	}
	return out, rows.Err()
}

func (r *UserSettingsRepo) GetByUserID(ctx context.Context, userID string) (*model.UserSettings, error) {
	var v model.UserSettings
	var anthropicKeyEnc *string
	var openAIKeyEnc *string
	var cerebrasAPIKeyEnc *string
	var miniMaxAPIKeyEnc *string
	var pLaMoAPIKeyEnc *string
	var xiaomiMiMoAPIKeyEnc *string
	var deepinfraAPIKeyEnc *string
	var featherlessAPIKeyEnc *string
	var googleAPIKeyEnc *string
	var groqAPIKeyEnc *string
	var deepseekAPIKeyEnc *string
	var alibabaAPIKeyEnc *string
	var mistralAPIKeyEnc *string
	var moonshotAPIKeyEnc *string
	var xaiAPIKeyEnc *string
	var zaiAPIKeyEnc *string
	var fireworksAPIKeyEnc *string
	var togetherAPIKeyEnc *string
	var poeAPIKeyEnc *string
	var siliconflowAPIKeyEnc *string
	var azureSpeechAPIKeyEnc *string
	var openrouterAPIKeyEnc *string
	var otariAPIKeyEnc *string
	var aivisAPIKeyEnc *string
	var fishAPIKeyEnc *string
	var elevenLabsAPIKeyEnc *string
	var cartesiaAPIKeyEnc *string
	var jevAPIKeyEnc *string
	var d1APIKeyEnc *string
	var inoreaderAccessTokenEnc *string
	err := r.db.QueryRow(ctx, `
		SELECT user_id,
		       anthropic_api_key_enc,
		       anthropic_api_key_last4,
		       openai_api_key_enc,
		       openai_api_key_last4,
		       cerebras_api_key_enc,
		       cerebras_api_key_last4,
		       minimax_api_key_enc,
		       minimax_api_key_last4,
		       plamo_api_key_enc,
		       plamo_api_key_last4,
		       xiaomi_mimo_api_key_enc,
		       xiaomi_mimo_api_key_last4,
		       deepinfra_api_key_enc,
		       deepinfra_api_key_last4,
		       featherless_api_key_enc,
		       featherless_api_key_last4,
		       google_api_key_enc,
		       google_api_key_last4,
		       groq_api_key_enc,
		       groq_api_key_last4,
		       deepseek_api_key_enc,
		       deepseek_api_key_last4,
		       alibaba_api_key_enc,
		       alibaba_api_key_last4,
		       alibaba_workspace_id,
		       mistral_api_key_enc,
		       mistral_api_key_last4,
		       moonshot_api_key_enc,
		       moonshot_api_key_last4,
		       xai_api_key_enc,
		       xai_api_key_last4,
		       zai_api_key_enc,
		       zai_api_key_last4,
		       fireworks_api_key_enc,
		       fireworks_api_key_last4,
		       together_api_key_enc,
		       together_api_key_last4,
		       poe_api_key_enc,
		       poe_api_key_last4,
		       siliconflow_api_key_enc,
		       siliconflow_api_key_last4,
		       azure_speech_api_key_enc,
		       azure_speech_api_key_last4,
		       azure_speech_region,
		       openrouter_api_key_enc,
		       openrouter_api_key_last4,
		       otari_api_key_enc,
		       otari_api_key_last4,
		       aivis_api_key_enc,
		       aivis_api_key_last4,
		       fish_api_key_enc,
		       fish_api_key_last4,
		       elevenlabs_api_key_enc,
		       elevenlabs_api_key_last4,
		       cartesia_api_key_enc,
		       cartesia_api_key_last4,
		       jev_api_key_enc,
		       jev_api_key_last4,
		       d1_api_key_enc,
		       d1_api_key_last4,
		       aivis_user_dictionary_uuid,
		       podcast_enabled,
		       podcast_feed_slug,
		       podcast_title,
		       podcast_description,
		       podcast_author,
		       podcast_language,
		       podcast_category,
		       podcast_subcategory,
		       podcast_explicit,
		       podcast_artwork_url,
		       monthly_budget_usd,
		       budget_alert_enabled,
		       budget_alert_threshold_pct,
		       digest_email_enabled,
		       reading_plan_window,
		       reading_plan_size,
		       reading_plan_diversify_topics,
		       reading_plan_exclude_read,
		       facts_model,
		       facts_secondary_model,
		       facts_secondary_rate_percent,
		       facts_fallback_model,
		       summary_model,
		       summary_secondary_model,
		       summary_secondary_rate_percent,
		       summary_fallback_model,
		       digest_cluster_model,
		       digest_model,
		       ask_model,
		       source_suggestion_model,
		       embedding_model,
		       facts_check_model,
		       facts_check_fallback_model,
		       faithfulness_check_model,
		       faithfulness_check_fallback_model,
		       navigator_enabled,
	       ai_navigator_brief_enabled,
	       navigator_persona_mode,
	       navigator_persona,
		       navigator_model,
	       navigator_fallback_model,
	       ai_navigator_brief_model,
	       ai_navigator_brief_fallback_model,
		       audio_briefing_script_model,
		       audio_briefing_script_fallback_model,
		       tts_markup_preprocess_model,
		       ui_font_sans_key,
		       ui_font_serif_key,
	       inoreader_access_token_enc,
		       inoreader_token_expires_at,
		       created_at,
		       updated_at
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(
		&v.UserID,
		&anthropicKeyEnc,
		&v.AnthropicAPIKeyLast4,
		&openAIKeyEnc,
		&v.OpenAIAPIKeyLast4,
		&cerebrasAPIKeyEnc,
		&v.CerebrasAPIKeyLast4,
		&miniMaxAPIKeyEnc,
		&v.MiniMaxAPIKeyLast4,
		&pLaMoAPIKeyEnc,
		&v.PLaMoAPIKeyLast4,
		&xiaomiMiMoAPIKeyEnc,
		&v.XiaomiMiMoAPIKeyLast4,
		&deepinfraAPIKeyEnc,
		&v.DeepInfraAPIKeyLast4,
		&featherlessAPIKeyEnc,
		&v.FeatherlessAPIKeyLast4,
		&googleAPIKeyEnc,
		&v.GoogleAPIKeyLast4,
		&groqAPIKeyEnc,
		&v.GroqAPIKeyLast4,
		&deepseekAPIKeyEnc,
		&v.DeepSeekAPIKeyLast4,
		&alibabaAPIKeyEnc,
		&v.AlibabaAPIKeyLast4,
		&v.AlibabaWorkspaceID,
		&mistralAPIKeyEnc,
		&v.MistralAPIKeyLast4,
		&moonshotAPIKeyEnc,
		&v.MoonshotAPIKeyLast4,
		&xaiAPIKeyEnc,
		&v.XAIAPIKeyLast4,
		&zaiAPIKeyEnc,
		&v.ZAIAPIKeyLast4,
		&fireworksAPIKeyEnc,
		&v.FireworksAPIKeyLast4,
		&togetherAPIKeyEnc,
		&v.TogetherAPIKeyLast4,
		&poeAPIKeyEnc,
		&v.PoeAPIKeyLast4,
		&siliconflowAPIKeyEnc,
		&v.SiliconFlowAPIKeyLast4,
		&azureSpeechAPIKeyEnc,
		&v.AzureSpeechAPIKeyLast4,
		&v.AzureSpeechRegion,
		&openrouterAPIKeyEnc,
		&v.OpenRouterAPIKeyLast4,
		&otariAPIKeyEnc,
		&v.OtariAPIKeyLast4,
		&aivisAPIKeyEnc,
		&v.AivisAPIKeyLast4,
		&fishAPIKeyEnc,
		&v.FishAudioAPIKeyLast4,
		&elevenLabsAPIKeyEnc,
		&v.ElevenLabsAPIKeyLast4,
		&cartesiaAPIKeyEnc,
		&v.CartesiaAPIKeyLast4,
		&jevAPIKeyEnc,
		&v.JevAPIKeyLast4,
		&d1APIKeyEnc,
		&v.D1APIKeyLast4,
		&v.AivisUserDictionaryUUID,
		&v.PodcastEnabled,
		&v.PodcastFeedSlug,
		&v.PodcastTitle,
		&v.PodcastDescription,
		&v.PodcastAuthor,
		&v.PodcastLanguage,
		&v.PodcastCategory,
		&v.PodcastSubcategory,
		&v.PodcastExplicit,
		&v.PodcastArtworkURL,
		&v.MonthlyBudgetUSD,
		&v.BudgetAlertEnabled,
		&v.BudgetAlertThresholdPct,
		&v.DigestEmailEnabled,
		&v.ReadingPlanWindow,
		&v.ReadingPlanSize,
		&v.ReadingPlanDiversifyTopics,
		&v.ReadingPlanExcludeRead,
		&v.FactsModel,
		&v.FactsSecondaryModel,
		&v.FactsSecondaryRatePercent,
		&v.FactsFallbackModel,
		&v.SummaryModel,
		&v.SummarySecondaryModel,
		&v.SummarySecondaryRatePercent,
		&v.SummaryFallbackModel,
		&v.DigestClusterModel,
		&v.DigestModel,
		&v.AskModel,
		&v.SourceSuggestionModel,
		&v.EmbeddingModel,
		&v.FactsCheckModel,
		&v.FactsCheckFallbackModel,
		&v.FaithfulnessCheckModel,
		&v.FaithfulnessCheckFallbackModel,
		&v.NavigatorEnabled,
		&v.AINavigatorBriefEnabled,
		&v.NavigatorPersonaMode,
		&v.NavigatorPersona,
		&v.NavigatorModel,
		&v.NavigatorFallbackModel,
		&v.AINavigatorBriefModel,
		&v.AINavigatorBriefFallbackModel,
		&v.AudioBriefingScriptModel,
		&v.AudioBriefingScriptFallbackModel,
		&v.TTSMarkupPreprocessModel,
		&v.UIFontSansKey,
		&v.UIFontSerifKey,
		&inoreaderAccessTokenEnc,
		&v.InoreaderTokenExpiresAt,
		&v.CreatedAt,
		&v.UpdatedAt,
	)
	if err != nil {
		return nil, mapDBError(err)
	}
	v.HasAnthropicAPIKey = anthropicKeyEnc != nil && *anthropicKeyEnc != ""
	v.HasOpenAIAPIKey = openAIKeyEnc != nil && *openAIKeyEnc != ""
	v.HasCerebrasAPIKey = cerebrasAPIKeyEnc != nil && *cerebrasAPIKeyEnc != ""
	v.HasMiniMaxAPIKey = miniMaxAPIKeyEnc != nil && *miniMaxAPIKeyEnc != ""
	v.HasPLaMoAPIKey = pLaMoAPIKeyEnc != nil && *pLaMoAPIKeyEnc != ""
	v.HasXiaomiMiMoAPIKey = xiaomiMiMoAPIKeyEnc != nil && *xiaomiMiMoAPIKeyEnc != ""
	v.HasDeepInfraAPIKey = deepinfraAPIKeyEnc != nil && *deepinfraAPIKeyEnc != ""
	v.HasFeatherlessAPIKey = featherlessAPIKeyEnc != nil && *featherlessAPIKeyEnc != ""
	v.HasGoogleAPIKey = googleAPIKeyEnc != nil && *googleAPIKeyEnc != ""
	v.HasGroqAPIKey = groqAPIKeyEnc != nil && *groqAPIKeyEnc != ""
	v.HasDeepSeekAPIKey = deepseekAPIKeyEnc != nil && *deepseekAPIKeyEnc != ""
	v.HasAlibabaAPIKey = alibabaAPIKeyEnc != nil && *alibabaAPIKeyEnc != ""
	v.HasMistralAPIKey = mistralAPIKeyEnc != nil && *mistralAPIKeyEnc != ""
	v.HasMoonshotAPIKey = moonshotAPIKeyEnc != nil && *moonshotAPIKeyEnc != ""
	v.HasXAIAPIKey = xaiAPIKeyEnc != nil && *xaiAPIKeyEnc != ""
	v.HasZAIAPIKey = zaiAPIKeyEnc != nil && *zaiAPIKeyEnc != ""
	v.HasFireworksAPIKey = fireworksAPIKeyEnc != nil && *fireworksAPIKeyEnc != ""
	v.HasTogetherAPIKey = togetherAPIKeyEnc != nil && *togetherAPIKeyEnc != ""
	v.HasPoeAPIKey = poeAPIKeyEnc != nil && *poeAPIKeyEnc != ""
	v.HasSiliconFlowAPIKey = siliconflowAPIKeyEnc != nil && *siliconflowAPIKeyEnc != ""
	v.HasAzureSpeechAPIKey = azureSpeechAPIKeyEnc != nil && *azureSpeechAPIKeyEnc != ""
	v.HasOpenRouterAPIKey = openrouterAPIKeyEnc != nil && *openrouterAPIKeyEnc != ""
	v.HasOtariAPIKey = otariAPIKeyEnc != nil && *otariAPIKeyEnc != ""
	v.HasAivisAPIKey = aivisAPIKeyEnc != nil && *aivisAPIKeyEnc != ""
	v.HasFishAudioAPIKey = fishAPIKeyEnc != nil && *fishAPIKeyEnc != ""
	v.HasElevenLabsAPIKey = elevenLabsAPIKeyEnc != nil && *elevenLabsAPIKeyEnc != ""
	v.HasCartesiaAPIKey = cartesiaAPIKeyEnc != nil && *cartesiaAPIKeyEnc != ""
	v.HasJevAPIKey = jevAPIKeyEnc != nil && *jevAPIKeyEnc != ""
	v.HasD1APIKey = d1APIKeyEnc != nil && *d1APIKeyEnc != ""
	v.HasInoreaderOAuth = inoreaderAccessTokenEnc != nil && *inoreaderAccessTokenEnc != ""
	return &v, nil
}

func (r *UserSettingsRepo) GetByPodcastFeedSlug(ctx context.Context, slug string) (*model.UserSettings, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return nil, nil
	}
	var v model.UserSettings
	err := r.db.QueryRow(ctx, `
		SELECT us.user_id,
		       podcast_enabled,
		       podcast_feed_slug,
		       podcast_title,
		       podcast_description,
		       podcast_author,
		       u.email,
		       podcast_language,
		       podcast_category,
		       podcast_subcategory,
		       podcast_explicit,
		       podcast_artwork_url,
		       us.created_at,
		       us.updated_at
		FROM user_settings us
		JOIN users u ON u.id = us.user_id
		WHERE us.podcast_feed_slug = $1
	`, slug).Scan(
		&v.UserID,
		&v.PodcastEnabled,
		&v.PodcastFeedSlug,
		&v.PodcastTitle,
		&v.PodcastDescription,
		&v.PodcastAuthor,
		&v.PodcastOwnerEmail,
		&v.PodcastLanguage,
		&v.PodcastCategory,
		&v.PodcastSubcategory,
		&v.PodcastExplicit,
		&v.PodcastArtworkURL,
		&v.CreatedAt,
		&v.UpdatedAt,
	)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &v, nil
}

func (r *UserSettingsRepo) EnsureDefaults(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id)
		VALUES ($1)
		ON CONFLICT (user_id) DO NOTHING`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) GetAnthropicAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT anthropic_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) UpsertBudgetConfig(ctx context.Context, userID string, monthlyBudgetUSD *float64, enabled bool, thresholdPct int, digestEmailEnabled bool) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (
			user_id,
			monthly_budget_usd,
			budget_alert_enabled,
			budget_alert_threshold_pct,
			digest_email_enabled
		) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (user_id) DO UPDATE
		SET monthly_budget_usd = EXCLUDED.monthly_budget_usd,
		    budget_alert_enabled = EXCLUDED.budget_alert_enabled,
		    budget_alert_threshold_pct = EXCLUDED.budget_alert_threshold_pct,
		    digest_email_enabled = EXCLUDED.digest_email_enabled,
		    updated_at = NOW()`,
		userID, monthlyBudgetUSD, enabled, thresholdPct, digestEmailEnabled,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) UpsertPodcastConfig(ctx context.Context, userID string, enabled bool, feedSlug string, title, description, author *string, language string, category, subcategory *string, explicit bool, artworkURL *string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (
			user_id,
			podcast_enabled,
			podcast_feed_slug,
			podcast_title,
			podcast_description,
			podcast_author,
			podcast_language,
			podcast_category,
			podcast_subcategory,
			podcast_explicit,
			podcast_artwork_url
		) VALUES ($1, $2, NULLIF($3, ''), $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (user_id) DO UPDATE
		SET podcast_enabled = EXCLUDED.podcast_enabled,
		    podcast_feed_slug = EXCLUDED.podcast_feed_slug,
		    podcast_title = EXCLUDED.podcast_title,
		    podcast_description = EXCLUDED.podcast_description,
		    podcast_author = EXCLUDED.podcast_author,
		    podcast_language = EXCLUDED.podcast_language,
		    podcast_category = EXCLUDED.podcast_category,
		    podcast_subcategory = EXCLUDED.podcast_subcategory,
		    podcast_explicit = EXCLUDED.podcast_explicit,
		    podcast_artwork_url = EXCLUDED.podcast_artwork_url,
		    updated_at = NOW()
	`, userID, enabled, feedSlug, title, description, author, language, category, subcategory, explicit, artworkURL)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetPodcastArtworkURL(ctx context.Context, userID string, artworkURL *string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, podcast_artwork_url)
		VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE
		SET podcast_artwork_url = $2,
		    updated_at = NOW()
	`, userID, artworkURL)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) IsDigestEmailEnabled(ctx context.Context, userID string) (bool, error) {
	var enabled bool
	err := r.db.QueryRow(ctx, `
		INSERT INTO user_settings (user_id)
		VALUES ($1)
		ON CONFLICT (user_id) DO UPDATE SET user_id = EXCLUDED.user_id
		RETURNING digest_email_enabled`,
		userID,
	).Scan(&enabled)
	if err != nil {
		return false, err
	}
	return enabled, nil
}

func (r *UserSettingsRepo) UpsertReadingPlanConfig(ctx context.Context, userID, window string, size int, diversifyTopics, excludeRead bool) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (
			user_id,
			reading_plan_window,
			reading_plan_size,
			reading_plan_diversify_topics,
			reading_plan_exclude_read
		) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (user_id) DO UPDATE
		SET reading_plan_window = EXCLUDED.reading_plan_window,
		    reading_plan_size = EXCLUDED.reading_plan_size,
		    reading_plan_diversify_topics = EXCLUDED.reading_plan_diversify_topics,
		    reading_plan_exclude_read = EXCLUDED.reading_plan_exclude_read,
		    updated_at = NOW()`,
		userID, window, size, diversifyTopics, excludeRead,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) UpsertUIFontConfig(ctx context.Context, userID, sansKey, serifKey string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (
			user_id,
			ui_font_sans_key,
			ui_font_serif_key
		) VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET ui_font_sans_key = EXCLUDED.ui_font_sans_key,
		    ui_font_serif_key = EXCLUDED.ui_font_serif_key,
		    updated_at = NOW()`,
		userID, sansKey, serifKey,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) UpsertLLMModelConfig(
	ctx context.Context,
	userID string,
	factsModel, factsSecondaryModel *string, factsSecondaryRatePercent int, factsFallbackModel, summaryModel, summarySecondaryModel *string, summarySecondaryRatePercent int, summaryFallbackModel, digestClusterModel, digestModel, askModel, sourceSuggestionModel, embeddingModel, factsCheckModel, factsCheckFallbackModel, faithfulnessCheckModel, faithfulnessCheckFallbackModel *string,
	navigatorEnabled bool, aiNavigatorBriefEnabled bool, navigatorPersonaMode string, navigatorPersona string, navigatorModel, navigatorFallbackModel, aiNavigatorBriefModel, aiNavigatorBriefFallbackModel, audioBriefingScriptModel, audioBriefingScriptFallbackModel, ttsMarkupPreprocessModel *string,
) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (
			user_id,
				facts_model,
				facts_secondary_model,
				facts_secondary_rate_percent,
				facts_fallback_model,
				summary_model,
				summary_secondary_model,
				summary_secondary_rate_percent,
				summary_fallback_model,
				digest_cluster_model,
				digest_model,
				ask_model,
				source_suggestion_model,
				embedding_model,
				facts_check_model,
				facts_check_fallback_model,
				faithfulness_check_model,
				faithfulness_check_fallback_model,
				navigator_enabled,
				ai_navigator_brief_enabled,
				navigator_persona_mode,
				navigator_persona,
				navigator_model,
				navigator_fallback_model,
				ai_navigator_brief_model,
				ai_navigator_brief_fallback_model,
				audio_briefing_script_model,
				audio_briefing_script_fallback_model,
				tts_markup_preprocess_model
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29)
			ON CONFLICT (user_id) DO UPDATE
			SET facts_model = EXCLUDED.facts_model,
			    facts_secondary_model = EXCLUDED.facts_secondary_model,
			    facts_secondary_rate_percent = EXCLUDED.facts_secondary_rate_percent,
			    facts_fallback_model = EXCLUDED.facts_fallback_model,
			    summary_model = EXCLUDED.summary_model,
			    summary_secondary_model = EXCLUDED.summary_secondary_model,
			    summary_secondary_rate_percent = EXCLUDED.summary_secondary_rate_percent,
			    summary_fallback_model = EXCLUDED.summary_fallback_model,
			    digest_cluster_model = EXCLUDED.digest_cluster_model,
			    digest_model = EXCLUDED.digest_model,
			    ask_model = EXCLUDED.ask_model,
			    source_suggestion_model = EXCLUDED.source_suggestion_model,
			    embedding_model = EXCLUDED.embedding_model,
			    facts_check_model = EXCLUDED.facts_check_model,
			    facts_check_fallback_model = EXCLUDED.facts_check_fallback_model,
			    faithfulness_check_model = EXCLUDED.faithfulness_check_model,
			    faithfulness_check_fallback_model = EXCLUDED.faithfulness_check_fallback_model,
			    navigator_enabled = EXCLUDED.navigator_enabled,
			    ai_navigator_brief_enabled = EXCLUDED.ai_navigator_brief_enabled,
			    navigator_persona_mode = EXCLUDED.navigator_persona_mode,
			    navigator_persona = EXCLUDED.navigator_persona,
			    navigator_model = EXCLUDED.navigator_model,
			    navigator_fallback_model = EXCLUDED.navigator_fallback_model,
			    ai_navigator_brief_model = EXCLUDED.ai_navigator_brief_model,
			    ai_navigator_brief_fallback_model = EXCLUDED.ai_navigator_brief_fallback_model,
			    audio_briefing_script_model = EXCLUDED.audio_briefing_script_model,
			    audio_briefing_script_fallback_model = EXCLUDED.audio_briefing_script_fallback_model,
			    tts_markup_preprocess_model = EXCLUDED.tts_markup_preprocess_model,
			    updated_at = NOW()`,
		userID,
		factsModel,
		factsSecondaryModel,
		factsSecondaryRatePercent,
		factsFallbackModel,
		summaryModel,
		summarySecondaryModel,
		summarySecondaryRatePercent,
		summaryFallbackModel,
		digestClusterModel,
		digestModel,
		askModel,
		sourceSuggestionModel,
		embeddingModel,
		factsCheckModel,
		factsCheckFallbackModel,
		faithfulnessCheckModel,
		faithfulnessCheckFallbackModel,
		navigatorEnabled,
		aiNavigatorBriefEnabled,
		navigatorPersonaMode,
		navigatorPersona,
		navigatorModel,
		navigatorFallbackModel,
		aiNavigatorBriefModel,
		aiNavigatorBriefFallbackModel,
		audioBriefingScriptModel,
		audioBriefingScriptFallbackModel,
		ttsMarkupPreprocessModel,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) GetOpenAIAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT openai_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetCerebrasAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT cerebras_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetMiniMaxAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT minimax_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetPLaMoAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT plamo_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetXiaomiMiMoAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT xiaomi_mimo_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetFeatherlessAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT featherless_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetDeepInfraAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT deepinfra_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetGoogleAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT google_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetGroqAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT groq_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetDeepSeekAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT deepseek_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetAlibabaAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT alibaba_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetAlibabaWorkspaceID(ctx context.Context, userID string) (*string, error) {
	var workspace *string
	err := r.db.QueryRow(ctx, `SELECT alibaba_workspace_id FROM user_settings WHERE user_id = $1`, userID).Scan(&workspace)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return workspace, err
}

func (r *UserSettingsRepo) SetAlibabaConfig(ctx context.Context, userID, encryptedKey, last4, workspaceID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, alibaba_api_key_enc, alibaba_api_key_last4, alibaba_workspace_id)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id) DO UPDATE SET
		    alibaba_api_key_enc = EXCLUDED.alibaba_api_key_enc,
		    alibaba_api_key_last4 = EXCLUDED.alibaba_api_key_last4,
		    alibaba_workspace_id = EXCLUDED.alibaba_workspace_id,
		    updated_at = NOW()`, userID, encryptedKey, last4, workspaceID)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) GetMistralAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT mistral_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetMoonshotAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT moonshot_api_key_enc
		FROM user_settings
		WHERE user_id = $1
	`, userID).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetXAIAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT xai_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetZAIAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT zai_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetFireworksAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT fireworks_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetTogetherAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT together_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetOpenRouterAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT openrouter_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetOtariAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT otari_api_key_enc
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&v)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetPoeAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT poe_api_key_enc
		FROM user_settings
		WHERE user_id = $1
	`, userID).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return v, nil
}

func (r *UserSettingsRepo) GetSiliconFlowAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT siliconflow_api_key_enc
		FROM user_settings
		WHERE user_id = $1
	`, userID).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetAivisAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT aivis_api_key_enc
		FROM user_settings
		WHERE user_id = $1
	`, userID).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetFishAudioAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT fish_api_key_enc
		FROM user_settings
		WHERE user_id = $1
	`, userID).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetElevenLabsAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT elevenlabs_api_key_enc
		FROM user_settings
		WHERE user_id = $1
	`, userID).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetCartesiaAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT cartesia_api_key_enc
		FROM user_settings
		WHERE user_id = $1
	`, userID).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetJevAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `SELECT jev_api_key_enc FROM user_settings WHERE user_id = $1`, userID).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if v == nil || strings.TrimSpace(*v) == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetD1APIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `SELECT d1_api_key_enc FROM user_settings WHERE user_id = $1`, userID).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if v == nil || strings.TrimSpace(*v) == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetAzureSpeechAPIKeyEncrypted(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT azure_speech_api_key_enc
		FROM user_settings
		WHERE user_id = $1
	`, userID).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetAzureSpeechRegion(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT azure_speech_region
		FROM user_settings
		WHERE user_id = $1
	`, userID).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if v == nil || strings.TrimSpace(*v) == "" {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*v)
	return &trimmed, nil
}

func (r *UserSettingsRepo) GetAivisUserDictionaryUUID(ctx context.Context, userID string) (*string, error) {
	var v *string
	err := r.db.QueryRow(ctx, `
		SELECT aivis_user_dictionary_uuid
		FROM user_settings
		WHERE user_id = $1
	`, userID).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if v == nil || *v == "" {
		return nil, nil
	}
	return v, nil
}

func (r *UserSettingsRepo) GetInoreaderTokensEncrypted(ctx context.Context, userID string) (accessTokenEnc, refreshTokenEnc *string, expiresAt *time.Time, err error) {
	err = r.db.QueryRow(ctx, `
		SELECT inoreader_access_token_enc, inoreader_refresh_token_enc, inoreader_token_expires_at
		FROM user_settings
		WHERE user_id = $1`,
		userID,
	).Scan(&accessTokenEnc, &refreshTokenEnc, &expiresAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil, nil, nil
		}
		return nil, nil, nil, err
	}
	return accessTokenEnc, refreshTokenEnc, expiresAt, nil
}

func (r *UserSettingsRepo) SetInoreaderOAuthTokens(ctx context.Context, userID, accessTokenEnc string, refreshTokenEnc *string, expiresAt *time.Time) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, inoreader_access_token_enc, inoreader_refresh_token_enc, inoreader_token_expires_at)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id) DO UPDATE
		SET inoreader_access_token_enc = EXCLUDED.inoreader_access_token_enc,
		    inoreader_refresh_token_enc = EXCLUDED.inoreader_refresh_token_enc,
		    inoreader_token_expires_at = EXCLUDED.inoreader_token_expires_at,
		    updated_at = NOW()`,
		userID, accessTokenEnc, refreshTokenEnc, expiresAt,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearInoreaderOAuthTokens(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, inoreader_access_token_enc, inoreader_refresh_token_enc, inoreader_token_expires_at)
		VALUES ($1, NULL, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET inoreader_access_token_enc = NULL,
		    inoreader_refresh_token_enc = NULL,
		    inoreader_token_expires_at = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetAnthropicAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, anthropic_api_key_enc, anthropic_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET anthropic_api_key_enc = EXCLUDED.anthropic_api_key_enc,
		    anthropic_api_key_last4 = EXCLUDED.anthropic_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetOpenAIAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, openai_api_key_enc, openai_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET openai_api_key_enc = EXCLUDED.openai_api_key_enc,
		    openai_api_key_last4 = EXCLUDED.openai_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetCerebrasAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, cerebras_api_key_enc, cerebras_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET cerebras_api_key_enc = EXCLUDED.cerebras_api_key_enc,
		    cerebras_api_key_last4 = EXCLUDED.cerebras_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetMiniMaxAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, minimax_api_key_enc, minimax_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET minimax_api_key_enc = EXCLUDED.minimax_api_key_enc,
		    minimax_api_key_last4 = EXCLUDED.minimax_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetPLaMoAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, plamo_api_key_enc, plamo_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET plamo_api_key_enc = EXCLUDED.plamo_api_key_enc,
		    plamo_api_key_last4 = EXCLUDED.plamo_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetXiaomiMiMoAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, xiaomi_mimo_api_key_enc, xiaomi_mimo_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET xiaomi_mimo_api_key_enc = $2,
		    xiaomi_mimo_api_key_last4 = $3,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetDeepInfraAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, deepinfra_api_key_enc, deepinfra_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET deepinfra_api_key_enc = EXCLUDED.deepinfra_api_key_enc,
		    deepinfra_api_key_last4 = EXCLUDED.deepinfra_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetFeatherlessAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, featherless_api_key_enc, featherless_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET featherless_api_key_enc = EXCLUDED.featherless_api_key_enc,
		    featherless_api_key_last4 = EXCLUDED.featherless_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetGoogleAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, google_api_key_enc, google_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET google_api_key_enc = EXCLUDED.google_api_key_enc,
		    google_api_key_last4 = EXCLUDED.google_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetGroqAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, groq_api_key_enc, groq_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET groq_api_key_enc = EXCLUDED.groq_api_key_enc,
		    groq_api_key_last4 = EXCLUDED.groq_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetDeepSeekAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, deepseek_api_key_enc, deepseek_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET deepseek_api_key_enc = EXCLUDED.deepseek_api_key_enc,
		    deepseek_api_key_last4 = EXCLUDED.deepseek_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetAlibabaAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, alibaba_api_key_enc, alibaba_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET alibaba_api_key_enc = EXCLUDED.alibaba_api_key_enc,
		    alibaba_api_key_last4 = EXCLUDED.alibaba_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetMistralAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, mistral_api_key_enc, mistral_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET mistral_api_key_enc = EXCLUDED.mistral_api_key_enc,
		    mistral_api_key_last4 = EXCLUDED.mistral_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetMoonshotAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, moonshot_api_key_enc, moonshot_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET moonshot_api_key_enc = EXCLUDED.moonshot_api_key_enc,
		    moonshot_api_key_last4 = EXCLUDED.moonshot_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetXAIAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, xai_api_key_enc, xai_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET xai_api_key_enc = EXCLUDED.xai_api_key_enc,
		    xai_api_key_last4 = EXCLUDED.xai_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetZAIAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, zai_api_key_enc, zai_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET zai_api_key_enc = EXCLUDED.zai_api_key_enc,
		    zai_api_key_last4 = EXCLUDED.zai_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetFireworksAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, fireworks_api_key_enc, fireworks_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET fireworks_api_key_enc = EXCLUDED.fireworks_api_key_enc,
		    fireworks_api_key_last4 = EXCLUDED.fireworks_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetTogetherAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, together_api_key_enc, together_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET together_api_key_enc = EXCLUDED.together_api_key_enc,
		    together_api_key_last4 = EXCLUDED.together_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetAzureSpeechAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, azure_speech_api_key_enc, azure_speech_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET azure_speech_api_key_enc = EXCLUDED.azure_speech_api_key_enc,
		    azure_speech_api_key_last4 = EXCLUDED.azure_speech_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetAzureSpeechRegion(ctx context.Context, userID, region string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, azure_speech_region)
		VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE
		SET azure_speech_region = EXCLUDED.azure_speech_region,
		    updated_at = NOW()`,
		userID, region,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetPoeAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, poe_api_key_enc, poe_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET poe_api_key_enc = EXCLUDED.poe_api_key_enc,
		    poe_api_key_last4 = EXCLUDED.poe_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetSiliconFlowAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, siliconflow_api_key_enc, siliconflow_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET siliconflow_api_key_enc = EXCLUDED.siliconflow_api_key_enc,
		    siliconflow_api_key_last4 = EXCLUDED.siliconflow_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetOpenRouterAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, openrouter_api_key_enc, openrouter_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET openrouter_api_key_enc = EXCLUDED.openrouter_api_key_enc,
		    openrouter_api_key_last4 = EXCLUDED.openrouter_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetOtariAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, otari_api_key_enc, otari_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET otari_api_key_enc = EXCLUDED.otari_api_key_enc,
		    otari_api_key_last4 = EXCLUDED.otari_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetAivisAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, aivis_api_key_enc, aivis_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET aivis_api_key_enc = EXCLUDED.aivis_api_key_enc,
		    aivis_api_key_last4 = EXCLUDED.aivis_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetFishAudioAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, fish_api_key_enc, fish_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET fish_api_key_enc = EXCLUDED.fish_api_key_enc,
		    fish_api_key_last4 = EXCLUDED.fish_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetElevenLabsAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, elevenlabs_api_key_enc, elevenlabs_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET elevenlabs_api_key_enc = EXCLUDED.elevenlabs_api_key_enc,
		    elevenlabs_api_key_last4 = EXCLUDED.elevenlabs_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetCartesiaAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, cartesia_api_key_enc, cartesia_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET cartesia_api_key_enc = EXCLUDED.cartesia_api_key_enc,
		    cartesia_api_key_last4 = EXCLUDED.cartesia_api_key_last4,
		    updated_at = NOW()`,
		userID, encryptedKey, last4,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetJevAPIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, jev_api_key_enc, jev_api_key_last4)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET jev_api_key_enc = EXCLUDED.jev_api_key_enc,
		    jev_api_key_last4 = EXCLUDED.jev_api_key_last4,
		    updated_at = NOW()`, userID, encryptedKey, last4)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetD1APIKey(ctx context.Context, userID, encryptedKey, last4 string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `INSERT INTO user_settings (user_id, d1_api_key_enc, d1_api_key_last4)
		VALUES ($1, $2, $3) ON CONFLICT (user_id) DO UPDATE
		SET d1_api_key_enc = EXCLUDED.d1_api_key_enc, d1_api_key_last4 = EXCLUDED.d1_api_key_last4, updated_at = NOW()`, userID, encryptedKey, last4)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) SetAivisUserDictionaryUUID(ctx context.Context, userID, uuid string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, aivis_user_dictionary_uuid)
		VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE
		SET aivis_user_dictionary_uuid = EXCLUDED.aivis_user_dictionary_uuid,
		    updated_at = NOW()`,
		userID, uuid,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearAnthropicAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, anthropic_api_key_enc, anthropic_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET anthropic_api_key_enc = NULL,
		    anthropic_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearOpenAIAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, openai_api_key_enc, openai_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET openai_api_key_enc = NULL,
		    openai_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearCerebrasAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, cerebras_api_key_enc, cerebras_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET cerebras_api_key_enc = NULL,
		    cerebras_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearMiniMaxAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, minimax_api_key_enc, minimax_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET minimax_api_key_enc = NULL,
		    minimax_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearPLaMoAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, plamo_api_key_enc, plamo_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET plamo_api_key_enc = NULL,
		    plamo_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearXiaomiMiMoAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, xiaomi_mimo_api_key_enc, xiaomi_mimo_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET xiaomi_mimo_api_key_enc = NULL,
		    xiaomi_mimo_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearDeepInfraAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, deepinfra_api_key_enc, deepinfra_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET deepinfra_api_key_enc = NULL,
		    deepinfra_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearFeatherlessAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, featherless_api_key_enc, featherless_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET featherless_api_key_enc = NULL,
		    featherless_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearGoogleAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, google_api_key_enc, google_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET google_api_key_enc = NULL,
		    google_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearGroqAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, groq_api_key_enc, groq_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET groq_api_key_enc = NULL,
		    groq_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearDeepSeekAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, deepseek_api_key_enc, deepseek_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET deepseek_api_key_enc = NULL,
		    deepseek_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearAlibabaAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, alibaba_api_key_enc, alibaba_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET alibaba_api_key_enc = NULL,
		    alibaba_api_key_last4 = NULL,
		    alibaba_workspace_id = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearMistralAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, mistral_api_key_enc, mistral_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET mistral_api_key_enc = NULL,
		    mistral_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearMoonshotAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, moonshot_api_key_enc, moonshot_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET moonshot_api_key_enc = NULL,
		    moonshot_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearXAIAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, xai_api_key_enc, xai_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET xai_api_key_enc = NULL,
		    xai_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearZAIAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, zai_api_key_enc, zai_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET zai_api_key_enc = NULL,
		    zai_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearFireworksAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, fireworks_api_key_enc, fireworks_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET fireworks_api_key_enc = NULL,
		    fireworks_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearTogetherAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, together_api_key_enc, together_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET together_api_key_enc = NULL,
		    together_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearAzureSpeechAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, azure_speech_api_key_enc, azure_speech_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET azure_speech_api_key_enc = NULL,
		    azure_speech_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearAzureSpeechRegion(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, azure_speech_region)
		VALUES ($1, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET azure_speech_region = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearPoeAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, poe_api_key_enc, poe_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET poe_api_key_enc = NULL,
		    poe_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearSiliconFlowAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, siliconflow_api_key_enc, siliconflow_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET siliconflow_api_key_enc = NULL,
		    siliconflow_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearOpenRouterAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, openrouter_api_key_enc, openrouter_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET openrouter_api_key_enc = NULL,
		    openrouter_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearOtariAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, otari_api_key_enc, otari_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET otari_api_key_enc = NULL,
		    otari_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearAivisAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, aivis_api_key_enc, aivis_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET aivis_api_key_enc = NULL,
		    aivis_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearFishAudioAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, fish_api_key_enc, fish_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET fish_api_key_enc = NULL,
		    fish_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearElevenLabsAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, elevenlabs_api_key_enc, elevenlabs_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET elevenlabs_api_key_enc = NULL,
		    elevenlabs_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearCartesiaAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, cartesia_api_key_enc, cartesia_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET cartesia_api_key_enc = NULL,
		    cartesia_api_key_last4 = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearJevAPIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, jev_api_key_enc, jev_api_key_last4)
		VALUES ($1, NULL, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET jev_api_key_enc = NULL,
		    jev_api_key_last4 = NULL,
		    updated_at = NOW()`, userID)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearD1APIKey(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `INSERT INTO user_settings (user_id, d1_api_key_enc, d1_api_key_last4)
		VALUES ($1, NULL, NULL) ON CONFLICT (user_id) DO UPDATE
		SET d1_api_key_enc = NULL, d1_api_key_last4 = NULL, updated_at = NOW()`, userID)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ClearAivisUserDictionaryUUID(ctx context.Context, userID string) (*model.UserSettings, error) {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_settings (user_id, aivis_user_dictionary_uuid)
		VALUES ($1, NULL)
		ON CONFLICT (user_id) DO UPDATE
		SET aivis_user_dictionary_uuid = NULL,
		    updated_at = NOW()`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	return r.GetByUserID(ctx, userID)
}

func (r *UserSettingsRepo) ListBudgetAlertTargets(ctx context.Context) ([]BudgetAlertTarget, error) {
	rows, err := r.db.Query(ctx, `
		SELECT u.id, u.email, u.name,
		       us.monthly_budget_usd,
		       us.budget_alert_threshold_pct
		FROM user_settings us
		JOIN users u ON u.id = us.user_id
		WHERE us.budget_alert_enabled = TRUE
		  AND us.monthly_budget_usd IS NOT NULL
		  AND us.monthly_budget_usd > 0
		ORDER BY u.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []BudgetAlertTarget
	for rows.Next() {
		var v BudgetAlertTarget
		if err := rows.Scan(&v.UserID, &v.Email, &v.Name, &v.MonthlyBudgetUSD, &v.BudgetAlertThresholdPct); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
