package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/enjoydarts/sifto/api/internal/repository"
)

var ErrOtariAPIKeyRequired = errors.New("Otari.ai API key is required")

type OtariModelChange struct {
	ModelID    string `json:"model_id"`
	ChangeType string `json:"change_type"`
}

type OtariCatalogSnapshot struct {
	Models            []OtariModel
	FetchedAt         time.Time
	RecentChanges     []OtariModelChange
	ChangesDetectedAt *time.Time
}

type OtariModelSyncService struct {
	settings *repository.UserSettingsRepo
	models   *repository.OtariModelRepo
	users    *repository.UserRepo
	cipher   *SecretCipher
	catalog  *OtariCatalogService
	push     *OneSignalClient
	email    *ResendClient
}

func NewOtariModelSyncService(settings *repository.UserSettingsRepo, models *repository.OtariModelRepo, users *repository.UserRepo, cipher *SecretCipher, push *OneSignalClient, email *ResendClient) *OtariModelSyncService {
	return &OtariModelSyncService{settings: settings, models: models, users: users, cipher: cipher, catalog: NewOtariCatalogService(), push: push, email: email}
}

func (s *OtariModelSyncService) Get(ctx context.Context, userID string) (*OtariCatalogSnapshot, error) {
	return s.catalogForUser(ctx, userID, false)
}

func (s *OtariModelSyncService) Refresh(ctx context.Context, userID string) (*OtariCatalogSnapshot, error) {
	return s.catalogForUser(ctx, userID, true)
}

func (s *OtariModelSyncService) encryptedKey(ctx context.Context, userID string) (string, error) {
	encrypted, err := s.settings.GetOtariAPIKeyEncrypted(ctx, userID)
	if err != nil {
		return "", err
	}
	if encrypted == nil {
		return "", ErrOtariAPIKeyRequired
	}
	return *encrypted, nil
}

func (s *OtariModelSyncService) catalogForUser(ctx context.Context, userID string, refresh bool) (*OtariCatalogSnapshot, error) {
	encrypted, err := s.encryptedKey(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !refresh {
		snapshot, err := s.models.GetSnapshot(ctx, userID, encrypted)
		if err != nil {
			return nil, err
		}
		if snapshot != nil {
			return decodeOtariSnapshot(snapshot)
		}
	}
	if s.cipher == nil || !s.cipher.Enabled() {
		return nil, ErrSecretEncryptionNotConfigured
	}
	apiKey, err := s.cipher.DecryptString(encrypted)
	if err != nil {
		return nil, err
	}
	fetchedAt := time.Now().UTC()
	models, err := s.catalog.FetchModels(ctx, strings.TrimSpace(apiKey))
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(models)
	if err != nil {
		return nil, err
	}
	snapshot, err := s.models.SaveSnapshot(ctx, userID, encrypted, fetchedAt, encoded, func(before json.RawMessage) (json.RawMessage, error) {
		var previous []OtariModel
		if err := json.Unmarshal(before, &previous); err != nil {
			return nil, err
		}
		changes := diffOtariModels(previous, models)
		if len(changes) == 0 {
			return nil, nil
		}
		return json.Marshal(changes)
	})
	if err != nil {
		return nil, err
	}
	return decodeOtariSnapshot(snapshot)
}

func decodeOtariSnapshot(snapshot *repository.OtariSnapshot) (*OtariCatalogSnapshot, error) {
	out := &OtariCatalogSnapshot{FetchedAt: snapshot.FetchedAt, ChangesDetectedAt: snapshot.ChangesDetectedAt}
	if err := json.Unmarshal(snapshot.Models, &out.Models); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(snapshot.RecentChanges, &out.RecentChanges); err != nil {
		return nil, err
	}
	return out, nil
}

func diffOtariModels(prior, current []OtariModel) []OtariModelChange {
	remaining := make(map[string]OtariModel, len(prior))
	for _, model := range prior {
		remaining[model.ID] = model
	}
	changes := make([]OtariModelChange, 0)
	for _, model := range current {
		before, existed := remaining[model.ID]
		if !existed {
			changes = append(changes, OtariModelChange{OtariAliasModelID(model.ID), "added"})
			continue
		}
		delete(remaining, model.ID)
		beforeRates := [4]*float64{before.PromptUSD, before.CompletionUSD, before.CacheReadUSD, before.CacheWriteUSD}
		afterRates := [4]*float64{model.PromptUSD, model.CompletionUSD, model.CacheReadUSD, model.CacheWriteUSD}
		if !reflect.DeepEqual(beforeRates, afterRates) {
			changes = append(changes, OtariModelChange{OtariAliasModelID(model.ID), "pricing_changed"})
		}
		beforeCaps, afterCaps := slices.Clone(before.SupportedParams), slices.Clone(model.SupportedParams)
		slices.Sort(beforeCaps)
		slices.Sort(afterCaps)
		if !slices.Equal(beforeCaps, afterCaps) || !reflect.DeepEqual(before.ContextLength, model.ContextLength) {
			changes = append(changes, OtariModelChange{OtariAliasModelID(model.ID), "availability_changed"})
		}
	}
	for id := range remaining {
		changes = append(changes, OtariModelChange{OtariAliasModelID(id), "removed"})
	}
	slices.SortFunc(changes, func(a, b OtariModelChange) int {
		if order := strings.Compare(a.ModelID, b.ModelID); order != 0 {
			return order
		}
		return strings.Compare(a.ChangeType, b.ChangeType)
	})
	return changes
}

type OtariModelSyncResult struct {
	Users          int `json:"users"`
	FailedRefresh  int `json:"failed_refresh"`
	FailedDelivery int `json:"failed_delivery"`
}

func (s *OtariModelSyncService) SyncAll(ctx context.Context) (*OtariModelSyncResult, error) {
	users, err := s.models.ListUserIDsWithOtariKey(ctx)
	if err != nil {
		return nil, err
	}
	result := &OtariModelSyncResult{Users: len(users)}
	for _, userID := range users {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := s.Refresh(ctx, userID); err != nil && !errors.Is(err, ErrOtariAPIKeyRequired) && !errors.Is(err, repository.ErrOtariCredentialChanged) {
			result.FailedRefresh++
			log.Printf("otari model sync failed user=%s: %v", userID, err)
		}
		if err := s.deliverNotifications(ctx, userID); err != nil && !errors.Is(err, ErrOtariAPIKeyRequired) {
			result.FailedDelivery++
			log.Printf("otari model update delivery failed user=%s: %v", userID, err)
		}
	}
	return result, nil
}

func (s *OtariModelSyncService) deliverNotifications(ctx context.Context, userID string) error {
	pushEnabled, emailEnabled := s.push != nil && s.push.Enabled(), s.email.Enabled()
	if !pushEnabled && !emailEnabled {
		return nil
	}
	encrypted, err := s.encryptedKey(ctx, userID)
	if err != nil {
		return err
	}
	pending, err := s.models.ListPendingNotifications(ctx, userID, encrypted, pushEnabled, emailEnabled)
	if err != nil || len(pending) == 0 {
		return err
	}
	user, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return err
	}
	recipient := strings.TrimSpace(user.Email)
	if recipient == "" {
		return nil
	}
	var deliveryErr error
	targetURL := appPageURL("/otari-models")
	for _, event := range pending {
		var changes []OtariModelChange
		if err := json.Unmarshal(event.Changes, &changes); err != nil {
			return err
		}
		counts := make(map[string]int)
		for _, change := range changes {
			counts[change.ChangeType]++
		}
		title := "Sifto · Otari.ai モデル更新"
		message := fmt.Sprintf("追加 %d件・削除 %d件・価格変更 %d件・対応状況の変更 %d件", counts["added"], counts["removed"], counts["pricing_changed"], counts["availability_changed"])
		if pushEnabled && event.PushSentAt == nil {
			_, err := s.push.sendToExternalID(ctx, recipient, title, message, targetURL, map[string]any{
				"type": "otari_model_update", "target_url": "/otari-models",
				"added": counts["added"], "removed": counts["removed"], "pricing_changed": counts["pricing_changed"],
				"availability_changed": counts["availability_changed"],
			}, event.ID)
			if err == nil {
				err = s.models.MarkNotificationDelivered(ctx, event.ID, true)
			}
			deliveryErr = errors.Join(deliveryErr, err)
		}
		if emailEnabled && event.EmailSentAt == nil {
			_, err := s.email.sendIdempotentText(ctx, recipient, title, strings.TrimSpace(message+"\n\n"+targetURL), "otari-model-update-"+event.ID)
			if err == nil {
				err = s.models.MarkNotificationDelivered(ctx, event.ID, false)
			}
			deliveryErr = errors.Join(deliveryErr, err)
		}
	}
	return deliveryErr
}
