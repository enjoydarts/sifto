package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// EvalLabDeliveryError carries a safe, structured reason for the outbox. Provider
// bodies can contain addresses, subscription details, and proprietary data.
type EvalLabDeliveryError struct {
	Code       string
	Retry      bool
	RetryAfter time.Duration
	HTTPStatus *int
}

func (e *EvalLabDeliveryError) Error() string { return e.Code }

func evalLabHTTPDeliveryError(resp *http.Response, concurrent bool) error {
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		retryAfter := retryAfterDelay(resp.Header.Get("Retry-After"), time.Now())
		return &EvalLabDeliveryError{Code: "provider_rate_limited", Retry: true, RetryAfter: retryAfter, HTTPStatus: &resp.StatusCode}
	case resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusGatewayTimeout:
		return &EvalLabDeliveryError{Code: "provider_timeout", Retry: true, HTTPStatus: &resp.StatusCode}
	case resp.StatusCode >= 500 || concurrent:
		return &EvalLabDeliveryError{Code: "provider_unavailable", Retry: true, HTTPStatus: &resp.StatusCode}
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return &EvalLabDeliveryError{Code: "provider_authentication", HTTPStatus: &resp.StatusCode}
	default:
		return &EvalLabDeliveryError{Code: "provider_rejected", HTTPStatus: &resp.StatusCode}
	}
}

func evalLabTransportDeliveryError(err error) *EvalLabDeliveryError {
	var networkErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &networkErr) && networkErr.Timeout()) {
		return &EvalLabDeliveryError{Code: "provider_timeout", Retry: true}
	}
	return &EvalLabDeliveryError{Code: "provider_unavailable", Retry: true}
}

func retryAfterDelay(value string, now time.Time) time.Duration {
	if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 {
		return time.Duration(min(seconds, 86400)) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return at.Sub(now)
	}
	return 0
}

// SendEvalLabAlert uses the same verified sender configuration as Sifto's
// existing email delivery. The caller reuses the outbox UUID for every retry.
func (r *ResendClient) SendEvalLabAlert(ctx context.Context, to, subject, text, idempotencyKey string) (string, error) {
	return r.sendIdempotentText(ctx, to, subject, text, idempotencyKey)
}

func (r *ResendClient) sendIdempotentText(ctx context.Context, to, subject, text, idempotencyKey string) (string, error) {
	if !r.Enabled() {
		return "", &EvalLabDeliveryError{Code: "channel_unavailable", Retry: true}
	}
	if strings.TrimSpace(to) == "" || idempotencyKey == "" {
		return "", &EvalLabDeliveryError{Code: "invalid_delivery"}
	}
	body, err := json.Marshal(map[string]any{
		"from": r.formattedFrom(), "to": []string{to}, "subject": subject, "text": text,
	})
	if err != nil {
		return "", &EvalLabDeliveryError{Code: "invalid_delivery"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.resend.com/emails", bytes.NewReader(body))
	if err != nil {
		return "", &EvalLabDeliveryError{Code: "invalid_delivery"}
	}
	req.Header.Set("Authorization", "Bearer "+r.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", idempotencyKey)
	resp, err := r.http.Do(req)
	if err != nil {
		return "", evalLabTransportDeliveryError(err)
	}
	defer resp.Body.Close()
	var result struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&result)
	if resp.StatusCode >= 300 {
		return "", evalLabHTTPDeliveryError(resp, resp.StatusCode == http.StatusConflict && result.Name == "concurrent_idempotent_requests")
	}
	if decodeErr != nil || strings.TrimSpace(result.ID) == "" {
		return "", &EvalLabDeliveryError{Code: "invalid_provider_response", Retry: true, HTTPStatus: &resp.StatusCode}
	}
	return result.ID, nil
}
