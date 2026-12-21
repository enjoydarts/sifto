package inngest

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
	"regexp"
	"strings"
	"time"

	"github.com/inngest/inngestgo"
	"github.com/jackc/pgx/v5/pgxpool"
)

const pixovueEvidenceBucket = 5 * time.Minute
const pixovueEvidenceMaxRows = 128
const pixovueEvidenceMaxBytes = 32 * 1024

var evidenceKeyPart = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)

type pixovueEvidenceWindow struct {
	Producer        string  `json:"producer"`
	Provider        string  `json:"provider"`
	Route           string  `json:"route"`
	Region          string  `json:"region"`
	Tier            string  `json:"tier"`
	Operation       string  `json:"operation"`
	Model           string  `json:"model,omitempty"`
	BucketID        string  `json:"bucketId"`
	WindowEnd       string  `json:"windowEnd"`
	SuccessCount    int     `json:"successCount"`
	TimeoutCount    int     `json:"timeoutCount"`
	HTTP5xx         int     `json:"http5xx"`
	RateLimited     int     `json:"rateLimited"`
	AuthOrQuota     int     `json:"authOrQuota"`
	InvalidData     int     `json:"invalidDataCount"`
	ExpectedRequest int     `json:"expectedRequests"`
	P95MS           *int    `json:"p95Ms"`
	LastSuccess     *string `json:"lastSuccess"`
	SampledAt       string  `json:"sampledAt"`
}

type pixovueEvidenceAttempt struct {
	Provider        string
	Model           string
	Status          string
	ErrorKind       *string
	ErrorMessage    *string
	WorkerElapsedMS *int
	CreatedAt       time.Time
}

type pixovueEvidenceSummary struct {
	Rows int `json:"rows"`
}

func sendPixovueEvidenceFn(client inngestgo.Client, db *pgxpool.Pool) (inngestgo.ServableFunction, error) {
	return inngestgo.CreateFunction(client, inngestgo.FunctionOpts{
		ID: "send-pixovue-passive-evidence", Name: "Send Pixovue Passive Evidence",
	}, inngestgo.CronTrigger("*/5 * * * *"), func(ctx context.Context, _ inngestgo.Input[any]) (any, error) {
		endpoint := strings.TrimSpace(os.Getenv("PIXOVUE_EVIDENCE_URL"))
		key := os.Getenv("PIXOVUE_EVIDENCE_KEY")
		if endpoint == "" || key == "" {
			return pixovueEvidenceSummary{}, nil
		}
		if endpoint != "https://api.pixovue.com/internal/infra/evidence" {
			return nil, fmt.Errorf("Pixovue evidence endpoint is not the approved destination")
		}
		now := time.Now().UTC()
		end := now.Truncate(pixovueEvidenceBucket).Add(-pixovueEvidenceBucket)
		rows, err := loadPixovueEvidence(ctx, db, end)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			return pixovueEvidenceSummary{}, nil
		}
		for _, batch := range chunkPixovueEvidence(rows) {
			if err := postPixovueEvidence(ctx, endpoint, key, now, batch); err != nil {
				return nil, err
			}
		}
		return pixovueEvidenceSummary{Rows: len(rows)}, nil
	})
}

func loadPixovueEvidence(ctx context.Context, db *pgxpool.Pool, end time.Time) ([]pixovueEvidenceWindow, error) {
	start := end.Add(-pixovueEvidenceBucket)
	rows, err := db.Query(ctx, `
		SELECT provider, model, status, error_kind, error_message, worker_elapsed_ms, created_at
		FROM llm_execution_events
		WHERE created_at >= $1 AND created_at < $2
		  AND provider IN ('gemini', 'mimo', 'otari')
		ORDER BY provider, model, created_at`, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type key struct{ provider, model string }
	groups := map[key][]pixovueEvidenceAttempt{}
	for rows.Next() {
		var a pixovueEvidenceAttempt
		if err := rows.Scan(&a.Provider, &a.Model, &a.Status, &a.ErrorKind, &a.ErrorMessage, &a.WorkerElapsedMS, &a.CreatedAt); err != nil {
			return nil, err
		}
		if !evidenceKeyPart.MatchString(a.Model) {
			continue
		}
		k := key{a.Provider, a.Model}
		groups[k] = append(groups[k], a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	keys := make([]key, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	// Sort for stable request bodies and deterministic HMACs.
	for i := 0; i < len(keys); i++ {
		for j := i + 1; j < len(keys); j++ {
			if keys[j].provider < keys[i].provider || keys[j].provider == keys[i].provider && keys[j].model < keys[i].model {
				keys[i], keys[j] = keys[j], keys[i]
			}
		}
	}

	out := make([]pixovueEvidenceWindow, 0, len(keys))
	for _, k := range keys {
		group := groups[k]
		w := pixovueEvidenceWindow{Producer: "sifto", Provider: k.provider, Route: "other", Region: "nrt", Tier: "production", Operation: "llm", Model: k.model,
			BucketID: end.Format("20060102T150405Z"), WindowEnd: isoEvidenceTime(end), SampledAt: isoEvidenceTime(end.Add(pixovueEvidenceBucket))}
		for _, a := range group {
			if a.Status == "success" {
				w.SuccessCount++
				if w.LastSuccess == nil || a.CreatedAt.After(parseEvidenceTime(*w.LastSuccess)) {
					value := isoEvidenceTime(a.CreatedAt)
					w.LastSuccess = &value
				}
				continue
			}
			kind := ""
			if a.ErrorKind != nil {
				kind = strings.ToLower(*a.ErrorKind)
			}
			message := ""
			if a.ErrorMessage != nil {
				message = strings.ToLower(*a.ErrorMessage)
			}
			switch {
			case kind == "timeout" || strings.Contains(message, "timeout") || strings.Contains(message, "deadline exceeded"):
				w.TimeoutCount++
			case kind == "rate_limit" || strings.Contains(message, "status=429") || strings.Contains(message, "status 429"):
				w.RateLimited++
			case containsHTTP5xx(message):
				w.HTTP5xx++
			case strings.Contains(message, "status=401") || strings.Contains(message, "status 401") || strings.Contains(message, "status=403") || strings.Contains(message, "status 403") || strings.Contains(message, "quota") || strings.Contains(message, "unauthorized"):
				w.AuthOrQuota++
			case kind == "empty_response" || kind == "schema_error" || kind == "parse_error" || kind == "incomplete_output":
				w.InvalidData++
			default:
				// Worker-side errors do not prove an upstream HTTP outcome.
			}
		}
		out = append(out, w)
	}
	return out, nil
}

func isoEvidenceTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func chunkPixovueEvidence(rows []pixovueEvidenceWindow) [][]pixovueEvidenceWindow {
	var batches [][]pixovueEvidenceWindow
	for _, row := range rows {
		if len(batches) == 0 {
			batches = append(batches, []pixovueEvidenceWindow{})
		}
		last := len(batches) - 1
		candidate := append(append([]pixovueEvidenceWindow(nil), batches[last]...), row)
		body, _ := json.Marshal(candidate)
		if len(candidate) > pixovueEvidenceMaxRows || len(body) > pixovueEvidenceMaxBytes {
			batches = append(batches, []pixovueEvidenceWindow{row})
			continue
		}
		batches[last] = candidate
	}
	return batches
}

func parseEvidenceTime(raw string) time.Time { t, _ := time.Parse(time.RFC3339, raw); return t }

var httpStatusPattern = regexp.MustCompile(`(?:status[= ]|http[ =])5\d\d\b`)

func containsHTTP5xx(message string) bool {
	return httpStatusPattern.MatchString(strings.ToLower(message))
}

func postPixovueEvidence(ctx context.Context, endpoint, key string, now time.Time, rows []pixovueEvidenceWindow) error {
	body, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	if len(rows) == 0 || len(rows) > pixovueEvidenceMaxRows || len(body) > pixovueEvidenceMaxBytes {
		return fmt.Errorf("Pixovue evidence batch exceeds receiver limits")
	}
	timestamp := fmt.Sprintf("%d", now.Unix())
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte(timestamp + "."))
	_, _ = mac.Write(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Pixovue/2.0")
	req.Header.Set("x-pixovue-producer", "sifto")
	req.Header.Set("x-pixovue-timestamp", timestamp)
	req.Header.Set("x-pixovue-signature", hex.EncodeToString(mac.Sum(nil)))
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("Pixovue evidence post failed: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Pixovue evidence endpoint returned HTTP %d", resp.StatusCode)
	}
	return nil
}
