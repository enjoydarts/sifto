package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/jackc/pgx/v5/pgxpool"
)

func testSettingsHandlerDB(t *testing.T) *pgxpool.Pool {
	t.Helper()

	pool, err := repository.NewPool(context.Background())
	if err != nil {
		t.Fatalf("NewPool() error = %v", err)
	}
	t.Cleanup(pool.Close)
	lockSettingsHandlerTestDB(t, pool)

	if _, err := pool.Exec(context.Background(), `
		DELETE FROM user_settings WHERE user_id = '00000000-0000-4000-8000-000000000051';
		DELETE FROM users WHERE id = '00000000-0000-4000-8000-000000000051';
		INSERT INTO users (id, email, name)
		VALUES ('00000000-0000-4000-8000-000000000051', 'settings-handler@example.com', 'Settings Handler');
	`); err != nil {
		t.Fatalf("reset settings handler tables: %v", err)
	}

	return pool
}

func lockSettingsHandlerTestDB(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()

	const key int64 = 74231006
	if _, err := pool.Exec(context.Background(), `SELECT pg_advisory_lock($1)`, key); err != nil {
		t.Fatalf("pg_advisory_lock() error = %v", err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, key); err != nil {
			t.Fatalf("pg_advisory_unlock() error = %v", err)
		}
	})
	if _, err := pool.Exec(context.Background(), `ALTER TABLE user_settings ADD COLUMN IF NOT EXISTS featherless_api_key_enc text`); err != nil {
		t.Fatalf("ensure user_settings.featherless_api_key_enc: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `ALTER TABLE user_settings ADD COLUMN IF NOT EXISTS featherless_api_key_last4 text`); err != nil {
		t.Fatalf("ensure user_settings.featherless_api_key_last4: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `ALTER TABLE user_settings ADD COLUMN IF NOT EXISTS deepinfra_api_key_enc text`); err != nil {
		t.Fatalf("ensure user_settings.deepinfra_api_key_enc: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `ALTER TABLE user_settings ADD COLUMN IF NOT EXISTS deepinfra_api_key_last4 text`); err != nil {
		t.Fatalf("ensure user_settings.deepinfra_api_key_last4: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `ALTER TABLE user_settings ADD COLUMN IF NOT EXISTS cerebras_api_key_enc text`); err != nil {
		t.Fatalf("ensure user_settings.cerebras_api_key_enc: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `ALTER TABLE user_settings ADD COLUMN IF NOT EXISTS cerebras_api_key_last4 text`); err != nil {
		t.Fatalf("ensure user_settings.cerebras_api_key_last4: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `ALTER TABLE user_settings ADD COLUMN IF NOT EXISTS cartesia_api_key_enc text`); err != nil {
		t.Fatalf("ensure user_settings.cartesia_api_key_enc: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `ALTER TABLE user_settings ADD COLUMN IF NOT EXISTS cartesia_api_key_last4 text`); err != nil {
		t.Fatalf("ensure user_settings.cartesia_api_key_last4: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `ALTER TABLE user_settings ADD COLUMN IF NOT EXISTS facts_check_fallback_model text`); err != nil {
		t.Fatalf("ensure user_settings.facts_check_fallback_model: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `ALTER TABLE user_settings ADD COLUMN IF NOT EXISTS faithfulness_check_fallback_model text`); err != nil {
		t.Fatalf("ensure user_settings.faithfulness_check_fallback_model: %v", err)
	}
}

func newSettingsHandlerForAPIKeyTest(t *testing.T) *SettingsHandler {
	t.Helper()

	t.Setenv("USER_SECRET_ENCRYPTION_KEY", "settings-handler-minimax-test-key")
	pool := testSettingsHandlerDB(t)
	return &SettingsHandler{
		settings: service.NewSettingsService(
			repository.NewUserSettingsRepo(pool),
			repository.NewUserRepo(pool),
			nil,
			nil,
			nil,
			repository.NewObsidianExportRepo(pool),
			nil,
			nil,
			service.NewSecretCipher(),
			nil,
		),
	}
}

func TestSettingsHandlerSetMiniMaxAPIKey(t *testing.T) {
	handler := newSettingsHandlerForAPIKeyTest(t)

	req := httptest.NewRequest(http.MethodPost, "/api/settings/minimax-key", bytes.NewBufferString(`{"api_key":"minimax-handler-key"}`))
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, "00000000-0000-4000-8000-000000000051"))
	rec := httptest.NewRecorder()

	handler.SetMiniMaxAPIKey(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		UserID             string  `json:"user_id"`
		HasMiniMaxAPIKey   bool    `json:"has_minimax_api_key"`
		MiniMaxAPIKeyLast4 *string `json:"minimax_api_key_last4"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.HasMiniMaxAPIKey {
		t.Fatal("has_minimax_api_key = false, want true")
	}
	if resp.MiniMaxAPIKeyLast4 == nil || *resp.MiniMaxAPIKeyLast4 != "-key" {
		t.Fatalf("minimax_api_key_last4 = %#v, want %q", resp.MiniMaxAPIKeyLast4, "-key")
	}
}

func TestAlibabaSettingsWorkspaceSaveAndDelete(t *testing.T) {
	h := newSettingsHandlerForAPIKeyTest(t)
	userID := "00000000-0000-4000-8000-000000000051"
	call := func(body string, remove bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/settings/alibaba-key", bytes.NewBufferString(body))
		req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))
		rec := httptest.NewRecorder()
		if remove {
			h.DeleteAlibabaAPIKey(rec, req)
		} else {
			h.SetAlibabaAPIKey(rec, req)
		}
		return rec
	}
	for _, body := range []string{`{"api_key":"first-key"}`, `{"api_key":"first-key","workspace_id":"ws-a.evil"}`} {
		if rec := call(body, false); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid workspace: status=%d body=%s", rec.Code, rec.Body.String())
		}
	}
	rec := call(`{"api_key":"first-key","workspace_id":" ws-first "}`, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("save: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["alibaba_workspace_id"] != "ws-first" {
		t.Fatalf("workspace=%v", payload["alibaba_workspace_id"])
	}
	// Workspace changes can reuse the stored key, and invalid changes are rejected.
	if rec = call(`{"workspace_id":"ws-second"}`, false); rec.Code != http.StatusOK {
		t.Fatalf("reuse: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec = call(`{"api_key":"replacement-9999","workspace_id":"https://evil"}`, false); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid update status=%d", rec.Code)
	}
	if rec = call(`{"workspace_id":"ws-second"}`, false); rec.Code != http.StatusOK {
		t.Fatalf("after invalid update status=%d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["alibaba_api_key_last4"] != "-key" || payload["alibaba_workspace_id"] != "ws-second" {
		t.Fatalf("unexpected update=%v", payload)
	}
	rec = call("", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["has_alibaba_api_key"] != false || payload["alibaba_workspace_id"] != nil {
		t.Fatalf("delete payload=%v", payload)
	}
}

func TestSettingsHandlerDeleteMiniMaxAPIKey(t *testing.T) {
	handler := newSettingsHandlerForAPIKeyTest(t)
	userID := "00000000-0000-4000-8000-000000000051"

	setReq := httptest.NewRequest(http.MethodPost, "/api/settings/minimax-key", bytes.NewBufferString(`{"api_key":"minimax-handler-key"}`))
	setReq = setReq.WithContext(context.WithValue(setReq.Context(), middleware.UserIDKey, userID))
	setRec := httptest.NewRecorder()
	handler.SetMiniMaxAPIKey(setRec, setReq)
	if setRec.Code != http.StatusOK {
		t.Fatalf("setup status = %d, want 200 body=%s", setRec.Code, setRec.Body.String())
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/settings/minimax-key", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))
	rec := httptest.NewRecorder()

	handler.DeleteMiniMaxAPIKey(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		HasMiniMaxAPIKey   bool    `json:"has_minimax_api_key"`
		MiniMaxAPIKeyLast4 *string `json:"minimax_api_key_last4"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.HasMiniMaxAPIKey {
		t.Fatal("has_minimax_api_key = true, want false")
	}
	if resp.MiniMaxAPIKeyLast4 != nil {
		t.Fatalf("minimax_api_key_last4 = %#v, want nil", resp.MiniMaxAPIKeyLast4)
	}
}

func TestSettingsHandlerSetXiaomiMiMoAPIKey(t *testing.T) {
	handler := newSettingsHandlerForAPIKeyTest(t)

	req := httptest.NewRequest(http.MethodPost, "/api/settings/xiaomi-mimo-key", bytes.NewBufferString(`{"api_key":"sk-mimo-handler-key"}`))
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, "00000000-0000-4000-8000-000000000051"))
	rec := httptest.NewRecorder()

	handler.SetXiaomiMiMoAPIKey(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		UserID                string  `json:"user_id"`
		HasXiaomiMiMoAPIKey   bool    `json:"has_xiaomi_mimo_api_key"`
		XiaomiMiMoAPIKeyLast4 *string `json:"xiaomi_mimo_api_key_last4"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.HasXiaomiMiMoAPIKey {
		t.Fatal("has_xiaomi_mimo_api_key = false, want true")
	}
	if resp.XiaomiMiMoAPIKeyLast4 == nil || *resp.XiaomiMiMoAPIKeyLast4 != "-key" {
		t.Fatalf("xiaomi_mimo_api_key_last4 = %#v, want %q", resp.XiaomiMiMoAPIKeyLast4, "-key")
	}
}

func TestSettingsHandlerRejectsXiaomiMiMoTokenPlanAPIKeys(t *testing.T) {
	handler := &SettingsHandler{}
	for _, key := range []string{"tp-test", "ttp-test", "sk-"} {
		t.Run(key, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/settings/xiaomi-mimo-key", bytes.NewBufferString(`{"api_key":"`+key+`"}`))
			rec := httptest.NewRecorder()
			handler.SetXiaomiMiMoAPIKey(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
		})
	}
}

func TestSettingsHandlerDeleteXiaomiMiMoAPIKey(t *testing.T) {
	handler := newSettingsHandlerForAPIKeyTest(t)
	userID := "00000000-0000-4000-8000-000000000051"

	setReq := httptest.NewRequest(http.MethodPost, "/api/settings/xiaomi-mimo-key", bytes.NewBufferString(`{"api_key":"sk-mimo-handler-key"}`))
	setReq = setReq.WithContext(context.WithValue(setReq.Context(), middleware.UserIDKey, userID))
	setRec := httptest.NewRecorder()
	handler.SetXiaomiMiMoAPIKey(setRec, setReq)
	if setRec.Code != http.StatusOK {
		t.Fatalf("setup status = %d, want 200 body=%s", setRec.Code, setRec.Body.String())
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/settings/xiaomi-mimo-key", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))
	rec := httptest.NewRecorder()

	handler.DeleteXiaomiMiMoAPIKey(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		HasXiaomiMiMoAPIKey   bool    `json:"has_xiaomi_mimo_api_key"`
		XiaomiMiMoAPIKeyLast4 *string `json:"xiaomi_mimo_api_key_last4"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.HasXiaomiMiMoAPIKey {
		t.Fatal("has_xiaomi_mimo_api_key = true, want false")
	}
	if resp.XiaomiMiMoAPIKeyLast4 != nil {
		t.Fatalf("xiaomi_mimo_api_key_last4 = %#v, want nil", resp.XiaomiMiMoAPIKeyLast4)
	}
}

func TestSettingsHandlerSetFeatherlessAPIKey(t *testing.T) {
	handler := newSettingsHandlerForAPIKeyTest(t)

	req := httptest.NewRequest(http.MethodPost, "/api/settings/featherless-key", bytes.NewBufferString(`{"api_key":"featherless-handler-key"}`))
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, "00000000-0000-4000-8000-000000000051"))
	rec := httptest.NewRecorder()

	handler.SetFeatherlessAPIKey(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		UserID                 string  `json:"user_id"`
		HasFeatherlessAPIKey   bool    `json:"has_featherless_api_key"`
		FeatherlessAPIKeyLast4 *string `json:"featherless_api_key_last4"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.HasFeatherlessAPIKey {
		t.Fatal("has_featherless_api_key = false, want true")
	}
	if resp.FeatherlessAPIKeyLast4 == nil || *resp.FeatherlessAPIKeyLast4 != "-key" {
		t.Fatalf("featherless_api_key_last4 = %#v, want %q", resp.FeatherlessAPIKeyLast4, "-key")
	}
}

func TestSettingsHandlerDeleteFeatherlessAPIKey(t *testing.T) {
	handler := newSettingsHandlerForAPIKeyTest(t)
	userID := "00000000-0000-4000-8000-000000000051"

	setReq := httptest.NewRequest(http.MethodPost, "/api/settings/featherless-key", bytes.NewBufferString(`{"api_key":"featherless-handler-key"}`))
	setReq = setReq.WithContext(context.WithValue(setReq.Context(), middleware.UserIDKey, userID))
	setRec := httptest.NewRecorder()
	handler.SetFeatherlessAPIKey(setRec, setReq)
	if setRec.Code != http.StatusOK {
		t.Fatalf("setup status = %d, want 200 body=%s", setRec.Code, setRec.Body.String())
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/settings/featherless-key", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))
	rec := httptest.NewRecorder()

	handler.DeleteFeatherlessAPIKey(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		HasFeatherlessAPIKey   bool    `json:"has_featherless_api_key"`
		FeatherlessAPIKeyLast4 *string `json:"featherless_api_key_last4"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.HasFeatherlessAPIKey {
		t.Fatal("has_featherless_api_key = true, want false")
	}
	if resp.FeatherlessAPIKeyLast4 != nil {
		t.Fatalf("featherless_api_key_last4 = %#v, want nil", resp.FeatherlessAPIKeyLast4)
	}
}

func TestSettingsHandlerSetDeepInfraAPIKey(t *testing.T) {
	handler := newSettingsHandlerForAPIKeyTest(t)

	req := httptest.NewRequest(http.MethodPost, "/api/settings/deepinfra-key", bytes.NewBufferString(`{"api_key":"deepinfra-handler-key"}`))
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, "00000000-0000-4000-8000-000000000051"))
	rec := httptest.NewRecorder()

	handler.SetDeepInfraAPIKey(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		UserID               string  `json:"user_id"`
		HasDeepInfraAPIKey   bool    `json:"has_deepinfra_api_key"`
		DeepInfraAPIKeyLast4 *string `json:"deepinfra_api_key_last4"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.HasDeepInfraAPIKey {
		t.Fatal("has_deepinfra_api_key = false, want true")
	}
	if resp.DeepInfraAPIKeyLast4 == nil || *resp.DeepInfraAPIKeyLast4 != "-key" {
		t.Fatalf("deepinfra_api_key_last4 = %#v, want %q", resp.DeepInfraAPIKeyLast4, "-key")
	}
}

func TestSettingsHandlerDeleteDeepInfraAPIKey(t *testing.T) {
	handler := newSettingsHandlerForAPIKeyTest(t)
	userID := "00000000-0000-4000-8000-000000000051"

	setReq := httptest.NewRequest(http.MethodPost, "/api/settings/deepinfra-key", bytes.NewBufferString(`{"api_key":"deepinfra-handler-key"}`))
	setReq = setReq.WithContext(context.WithValue(setReq.Context(), middleware.UserIDKey, userID))
	setRec := httptest.NewRecorder()
	handler.SetDeepInfraAPIKey(setRec, setReq)
	if setRec.Code != http.StatusOK {
		t.Fatalf("setup status = %d, want 200 body=%s", setRec.Code, setRec.Body.String())
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/settings/deepinfra-key", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))
	rec := httptest.NewRecorder()

	handler.DeleteDeepInfraAPIKey(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		HasDeepInfraAPIKey   bool    `json:"has_deepinfra_api_key"`
		DeepInfraAPIKeyLast4 *string `json:"deepinfra_api_key_last4"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.HasDeepInfraAPIKey {
		t.Fatal("has_deepinfra_api_key = true, want false")
	}
	if resp.DeepInfraAPIKeyLast4 != nil {
		t.Fatalf("deepinfra_api_key_last4 = %#v, want nil", resp.DeepInfraAPIKeyLast4)
	}
}

func TestSettingsHandlerSetCerebrasAPIKey(t *testing.T) {
	handler := newSettingsHandlerForAPIKeyTest(t)

	req := httptest.NewRequest(http.MethodPost, "/api/settings/cerebras-key", bytes.NewBufferString(`{"api_key":"cerebras-handler-key"}`))
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, "00000000-0000-4000-8000-000000000051"))
	rec := httptest.NewRecorder()

	handler.SetCerebrasAPIKey(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		UserID              string  `json:"user_id"`
		HasCerebrasAPIKey   bool    `json:"has_cerebras_api_key"`
		CerebrasAPIKeyLast4 *string `json:"cerebras_api_key_last4"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.HasCerebrasAPIKey {
		t.Fatal("has_cerebras_api_key = false, want true")
	}
	if resp.CerebrasAPIKeyLast4 == nil || *resp.CerebrasAPIKeyLast4 != "-key" {
		t.Fatalf("cerebras_api_key_last4 = %#v, want %q", resp.CerebrasAPIKeyLast4, "-key")
	}
}

func TestSettingsHandlerDeleteCerebrasAPIKey(t *testing.T) {
	handler := newSettingsHandlerForAPIKeyTest(t)
	userID := "00000000-0000-4000-8000-000000000051"

	setReq := httptest.NewRequest(http.MethodPost, "/api/settings/cerebras-key", bytes.NewBufferString(`{"api_key":"cerebras-handler-key"}`))
	setReq = setReq.WithContext(context.WithValue(setReq.Context(), middleware.UserIDKey, userID))
	setRec := httptest.NewRecorder()
	handler.SetCerebrasAPIKey(setRec, setReq)
	if setRec.Code != http.StatusOK {
		t.Fatalf("setup status = %d, want 200 body=%s", setRec.Code, setRec.Body.String())
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/settings/cerebras-key", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))
	rec := httptest.NewRecorder()

	handler.DeleteCerebrasAPIKey(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		HasCerebrasAPIKey   bool    `json:"has_cerebras_api_key"`
		CerebrasAPIKeyLast4 *string `json:"cerebras_api_key_last4"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.HasCerebrasAPIKey {
		t.Fatal("has_cerebras_api_key = true, want false")
	}
	if resp.CerebrasAPIKeyLast4 != nil {
		t.Fatalf("cerebras_api_key_last4 = %#v, want nil", resp.CerebrasAPIKeyLast4)
	}
}

func TestSettingsHandlerSetCartesiaAPIKey(t *testing.T) {
	handler := newSettingsHandlerForAPIKeyTest(t)

	req := httptest.NewRequest(http.MethodPost, "/api/settings/cartesia-key", bytes.NewBufferString(`{"api_key":"cartesia-handler-key"}`))
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, "00000000-0000-4000-8000-000000000051"))
	rec := httptest.NewRecorder()

	handler.SetCartesiaAPIKey(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		UserID              string  `json:"user_id"`
		HasCartesiaAPIKey   bool    `json:"has_cartesia_api_key"`
		CartesiaAPIKeyLast4 *string `json:"cartesia_api_key_last4"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.HasCartesiaAPIKey {
		t.Fatal("has_cartesia_api_key = false, want true")
	}
	if resp.CartesiaAPIKeyLast4 == nil || *resp.CartesiaAPIKeyLast4 != "-key" {
		t.Fatalf("cartesia_api_key_last4 = %#v, want %q", resp.CartesiaAPIKeyLast4, "-key")
	}
}

func TestSettingsHandlerDeleteCartesiaAPIKey(t *testing.T) {
	handler := newSettingsHandlerForAPIKeyTest(t)
	userID := "00000000-0000-4000-8000-000000000051"

	setReq := httptest.NewRequest(http.MethodPost, "/api/settings/cartesia-key", bytes.NewBufferString(`{"api_key":"cartesia-handler-key"}`))
	setReq = setReq.WithContext(context.WithValue(setReq.Context(), middleware.UserIDKey, userID))
	setRec := httptest.NewRecorder()
	handler.SetCartesiaAPIKey(setRec, setReq)
	if setRec.Code != http.StatusOK {
		t.Fatalf("setup status = %d, want 200 body=%s", setRec.Code, setRec.Body.String())
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/settings/cartesia-key", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))
	rec := httptest.NewRecorder()

	handler.DeleteCartesiaAPIKey(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		HasCartesiaAPIKey   bool    `json:"has_cartesia_api_key"`
		CartesiaAPIKeyLast4 *string `json:"cartesia_api_key_last4"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.HasCartesiaAPIKey {
		t.Fatal("has_cartesia_api_key = true, want false")
	}
	if resp.CartesiaAPIKeyLast4 != nil {
		t.Fatalf("cartesia_api_key_last4 = %#v, want nil", resp.CartesiaAPIKeyLast4)
	}
}

func TestSettingsHandlerOtariKeySaveAndDelete(t *testing.T) {
	handler := newSettingsHandlerForAPIKeyTest(t)
	const userID = "00000000-0000-4000-8000-000000000051"
	const key = "otari-test-value-abcd"
	setReq := httptest.NewRequest(http.MethodPost, "/api/settings/otari-key", bytes.NewBufferString(`{"api_key":"`+key+`"}`))
	setReq = setReq.WithContext(context.WithValue(setReq.Context(), middleware.UserIDKey, userID))
	rec := httptest.NewRecorder()
	handler.SetOtariAPIKey(rec, setReq)
	if rec.Code != http.StatusOK || bytes.Contains(rec.Body.Bytes(), []byte(key)) {
		t.Fatalf("unexpected key save response: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var status struct {
		HasKey bool    `json:"has_otari_api_key"`
		Last4  *string `json:"otari_api_key_last4"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil || !status.HasKey || status.Last4 == nil || *status.Last4 != "abcd" {
		t.Fatalf("unexpected saved key status %+v: %v", status, err)
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/api/settings/otari-key", nil)
	delReq = delReq.WithContext(context.WithValue(delReq.Context(), middleware.UserIDKey, userID))
	rec = httptest.NewRecorder()
	handler.DeleteOtariAPIKey(rec, delReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected delete response: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil || status.HasKey || status.Last4 != nil {
		t.Fatalf("unexpected cleared key status %+v: %v", status, err)
	}
}
