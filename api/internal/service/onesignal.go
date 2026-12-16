package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type OneSignalClient struct {
	appID  string
	apiKey string
	base   string
	http   *http.Client
}

func NewOneSignalClient() *OneSignalClient {
	appID := strings.TrimSpace(os.Getenv("ONESIGNAL_APP_ID"))
	if appID == "" {
		appID = strings.TrimSpace(os.Getenv("NEXT_PUBLIC_ONESIGNAL_APP_ID"))
	}
	return &OneSignalClient{
		appID:  appID,
		apiKey: strings.TrimSpace(os.Getenv("ONESIGNAL_REST_API_KEY")),
		base:   "https://api.onesignal.com",
		http:   &http.Client{Timeout: 15 * time.Second},
	}
}

func (c *OneSignalClient) Enabled() bool {
	return c != nil && c.appID != "" && c.apiKey != ""
}

type OneSignalSendResult struct {
	ID         string `json:"id"`
	Recipients int    `json:"recipients"`
}

func (c *OneSignalClient) SendToSubscriptionID(ctx context.Context, subscriptionID, title, body, targetURL string, data map[string]any) (*OneSignalSendResult, error) {
	if !c.Enabled() {
		return nil, nil
	}
	subscriptionID = strings.TrimSpace(subscriptionID)
	if subscriptionID == "" {
		return nil, fmt.Errorf("subscription_id is required")
	}
	if strings.TrimSpace(title) == "" || strings.TrimSpace(body) == "" {
		return nil, fmt.Errorf("title/body are required")
	}
	payload := map[string]any{
		"app_id":                   c.appID,
		"include_subscription_ids": []string{subscriptionID},
		"headings": map[string]string{
			"en": title,
			"ja": title,
		},
		"contents": map[string]string{
			"en": body,
			"ja": body,
		},
	}
	if targetURL = strings.TrimSpace(targetURL); targetURL != "" {
		payload["url"] = targetURL
	}
	if payloadData := oneSignalPayloadData(data, targetURL); len(payloadData) > 0 {
		payload["data"] = payloadData
	}
	reqBody, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/notifications", bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Key "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var res struct {
		ID         string `json:"id"`
		Recipients int    `json:"recipients"`
		Errors     any    `json:"errors"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&res)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("onesignal: status=%d id=%s errors=%v", resp.StatusCode, res.ID, res.Errors)
	}
	return &OneSignalSendResult{ID: res.ID, Recipients: res.Recipients}, nil
}

func (c *OneSignalClient) SendToExternalID(ctx context.Context, externalID, title, body, targetURL string, data map[string]any) (*OneSignalSendResult, error) {
	return c.sendToExternalID(ctx, externalID, title, body, targetURL, data, "")
}

// SendEvalLabAlert sends to the same authenticated alias used by ordinary Sifto Push.
func (c *OneSignalClient) SendEvalLabAlert(ctx context.Context, externalID, title, body, targetURL, idempotencyKey string) (*OneSignalSendResult, error) {
	if !c.Enabled() || len(os.Getenv("INTERNAL_API_SECRET")) < 32 {
		return nil, &EvalLabDeliveryError{Code: "channel_unavailable", Retry: true}
	}
	if idempotencyKey == "" || strings.TrimSpace(externalID) == "" || strings.TrimSpace(title) == "" || strings.TrimSpace(body) == "" {
		return nil, &EvalLabDeliveryError{Code: "invalid_delivery"}
	}
	return c.sendToExternalID(ctx, externalID, title, body, targetURL, map[string]any{"type": "evaluation_lab_alert"}, idempotencyKey)
}

func (c *OneSignalClient) sendToExternalID(ctx context.Context, externalID, title, body, targetURL string, data map[string]any, idempotencyKey string) (*OneSignalSendResult, error) {
	if !c.Enabled() {
		return nil, nil
	}
	externalID = strings.TrimSpace(externalID)
	if externalID == "" {
		return nil, fmt.Errorf("external_id is required")
	}
	// Web SDK cannot verify login(email). Only server-generated, unguessable
	// identities may receive private notification payloads; legacy aliases stop.
	secret := os.Getenv("INTERNAL_API_SECRET")
	if len(secret) < 32 {
		return nil, fmt.Errorf("push identity secret is not configured")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte("sifto:onesignal:v2:" + strings.ToLower(externalID)))
	externalID = "sifto_v2_" + hex.EncodeToString(mac.Sum(nil))
	if strings.TrimSpace(title) == "" || strings.TrimSpace(body) == "" {
		return nil, fmt.Errorf("title/body are required")
	}
	payload := map[string]any{
		"app_id": c.appID,
		"include_aliases": map[string]any{
			"external_id": []string{externalID},
		},
		"target_channel": "push",
		"headings": map[string]string{
			"en": title,
			"ja": title,
		},
		"contents": map[string]string{
			"en": body,
			"ja": body,
		},
	}
	if idempotencyKey != "" {
		payload["idempotency_key"] = idempotencyKey
	}
	if targetURL = strings.TrimSpace(targetURL); targetURL != "" {
		payload["url"] = targetURL
	}
	if payloadData := oneSignalPayloadData(data, targetURL); len(payloadData) > 0 {
		payload["data"] = payloadData
	}
	reqBody, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/notifications", bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Key "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		if idempotencyKey != "" {
			return nil, &EvalLabDeliveryError{Code: "provider_unavailable", Retry: true}
		}
		return nil, err
	}
	defer resp.Body.Close()
	var res struct {
		ID         string `json:"id"`
		Recipients int    `json:"recipients"`
		Errors     any    `json:"errors"`
	}
	var responseBody io.Reader = resp.Body
	if idempotencyKey != "" {
		responseBody = io.LimitReader(responseBody, 65536)
	}
	decodeErr := json.NewDecoder(responseBody).Decode(&res)
	if idempotencyKey != "" {
		if resp.StatusCode >= 300 {
			return nil, evalLabHTTPDeliveryError(resp, resp.StatusCode == http.StatusConflict)
		}
		if decodeErr != nil {
			return nil, &EvalLabDeliveryError{Code: "invalid_provider_response", Retry: true}
		}
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("onesignal: status=%d id=%s errors=%v", resp.StatusCode, res.ID, res.Errors)
	}
	return &OneSignalSendResult{ID: res.ID, Recipients: res.Recipients}, nil
}

func oneSignalPayloadData(data map[string]any, targetURL string) map[string]any {
	if len(data) == 0 && targetURL == "" {
		return nil
	}
	out := make(map[string]any, len(data)+1)
	for k, v := range data {
		out[k] = v
	}
	if targetURL != "" {
		if _, exists := out["target_url"]; !exists {
			out["target_url"] = targetURL
		}
	}
	return out
}
