package repository

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMCPModelHistoryRecordsAllowlistedSettingsPerUser(t *testing.T) {
	pool := mcpSettingsHistoryTestDB(t)
	ctx := context.Background()
	userID := createMCPSettingsHistoryTestUser(t, pool)
	otherUserID := createMCPSettingsHistoryTestUser(t, pool)

	if _, err := pool.Exec(ctx, `INSERT INTO user_settings (user_id) VALUES ($1), ($2)`, userID, otherUserID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE user_settings
		SET facts_model = 'mcp-test-model', facts_secondary_rate_percent = 25,
		    anthropic_api_key_enc = 'mcp-test-secret'
		WHERE user_id = $1`, userID); err != nil {
		t.Fatal(err)
	}

	entries, err := NewLLMUsageLogRepo(pool).GetModelChangeHistory(ctx, userID, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("model change history = %#v", entries)
	}
	seenSettings := map[string]string{}
	for _, entry := range entries {
		if entry.NewModel != nil {
			seenSettings[entry.SettingKey] = *entry.NewModel
		}
		if strings.Contains(entry.SettingKey, "secret") || (entry.OldModel != nil && strings.Contains(*entry.OldModel, "secret")) || (entry.NewModel != nil && strings.Contains(*entry.NewModel, "secret")) {
			t.Fatalf("secret data leaked into model change history: %#v", entry)
		}
	}
	if seenSettings["facts_model"] != "mcp-test-model" || seenSettings["facts_secondary_rate_percent"] != "25" {
		t.Fatalf("allowlisted changes = %#v", seenSettings)
	}

	otherEntries, err := NewLLMUsageLogRepo(pool).GetModelChangeHistory(ctx, otherUserID, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(otherEntries) != 0 {
		t.Fatalf("cross-user model history = %#v", otherEntries)
	}
}

func TestMCPSubscriptionUsageProtectsContractsAndSeparatesCosts(t *testing.T) {
	pool := mcpSettingsHistoryTestDB(t)
	ctx := context.Background()
	userID := createMCPSettingsHistoryTestUser(t, pool)
	otherUserID := createMCPSettingsHistoryTestUser(t, pool)
	provider := "mcp-test-" + time.Now().Format("150405.000000000")

	insertPlan := func(userID, planName, start, end string) error {
		_, err := pool.Exec(ctx, `
			INSERT INTO llm_subscription_plans (user_id, provider, plan_name, contract_fee, currency, allocated_fee, effective_from, effective_until)
			VALUES ($1, $2, $3, 10.0000, 'USD', NULL, $4::date, NULLIF($5, '')::date)`, userID, provider, planName, start, end)
		return err
	}
	if err := insertPlan(userID, "MCP test plan", "2026-02-01", "2026-03-01"); err != nil {
		t.Fatal(err)
	}
	if err := insertPlan(userID, "Overlapping plan", "2026-02-15", "2026-04-01"); err == nil {
		t.Fatal("overlapping provider contract should be rejected")
	}
	if err := insertPlan(userID, "Adjacent plan", "2026-03-01", ""); err != nil {
		t.Fatalf("adjacent effective period should be accepted: %v", err)
	}
	if err := insertPlan(otherUserID, "Other user's plan", "2026-02-01", ""); err != nil {
		t.Fatal(err)
	}

	insertUsage := func(userID, idempotencyKey string, estimatedCost, reportedCost float64) error {
		_, err := pool.Exec(ctx, `
			INSERT INTO llm_usage_logs (user_id, provider, model, purpose, input_tokens, output_tokens,
			    cache_creation_input_tokens, cache_read_input_tokens, pricing_source, estimated_cost_usd,
			    openrouter_cost_usd, idempotency_key, created_at)
			VALUES ($1, $2, 'mcp-test-model', 'facts', 100, 20, 5, 7, 'openrouter_billed', $3, $4, $5, '2026-02-10T12:00:00Z')`,
			userID, provider, estimatedCost, reportedCost, idempotencyKey)
		return err
	}
	if err := insertUsage(userID, provider+"-one", 0.20, 0.12); err != nil {
		t.Fatal(err)
	}
	if err := insertUsage(otherUserID, provider+"-two", 9.00, 8.00); err != nil {
		t.Fatal(err)
	}

	since := time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC)
	until := time.Date(2026, time.February, 28, 15, 0, 0, 0, time.UTC)
	entries, err := NewLLMUsageLogRepo(pool).GetSubscriptionUsage(ctx, userID, since, until)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("subscription rows = %#v", entries)
	}
	entry := entries[0]
	if entry.ContractFee != "10.0000" || entry.AllocatedFee != nil || entry.Currency != "USD" || entry.BillingCycle != "monthly" {
		t.Fatalf("contract terms = %#v", entry)
	}
	if entry.ObservedEstimatedCostUSD != 0.20 || entry.ObservedReportedCostUSD != 0.12 {
		t.Fatalf("logged and reported costs must remain separate: %#v", entry)
	}
	if entry.ObservedRequests != 1 || entry.DistinctLinkedItems != 0 || entry.TotalObservedTokens != 120 || entry.CacheCreationInputTokens != 5 || entry.CacheReadInputTokens != 7 {
		t.Fatalf("observed usage = %#v", entry)
	}
}

func mcpSettingsHistoryTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if strings.TrimSpace(os.Getenv("DATABASE_URL")) == "" {
		t.Skip("DATABASE_URL is not configured")
	}
	pool, err := NewPool(context.Background())
	if err != nil {
		t.Fatalf("NewPool() error = %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func createMCPSettingsHistoryTestUser(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var userID string
	if err := pool.QueryRow(context.Background(), `
		INSERT INTO users (email)
		VALUES ('mcp-settings-' || gen_random_uuid()::text || '@example.test')
		RETURNING id`).Scan(&userID); err != nil {
		t.Fatalf("create test user: %v", err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID); err != nil {
			t.Errorf("delete test user: %v", err)
		}
	})
	return userID
}
