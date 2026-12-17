package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func workerTestStringPtr(v string) *string { return &v }

func TestWorkerSendsAlibabaWorkspaceForRequestUser(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		want := "ws-" + r.Header.Get("X-Sifto-User-Id")
		if got := r.Header.Get("X-Alibaba-Workspace-Id"); r.Header.Get("X-Sifto-LLM-Provider") != "anthropic" && got != want {
			t.Errorf("workspace=%q want=%q", got, want)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	client := &WorkerClient{baseURL: server.URL, http: server.Client()}
	client.SetAlibabaWorkspaceResolver(func(ctx context.Context, userID string) (*string, error) {
		if userID == "missing" {
			return nil, nil
		}
		return workerTestStringPtr("ws-" + userID), nil
	})
	for _, userID := range []string{"first", "second"} {
		ctx := WithWorkerTraceMetadata(context.Background(), "ask", &userID, nil, nil, nil)
		if _, err := postWithHeaders[map[string]any](ctx, client, "/ask", nil, map[string]string{"X-Alibaba-Api-Key": "user-key"}); err != nil {
			t.Fatal(err)
		}
	}
	userID := "missing"
	ctx := WithWorkerTraceMetadata(context.Background(), "ask", &userID, nil, nil, nil)
	if _, err := postWithHeaders[map[string]any](ctx, client, "/ask", nil, map[string]string{"X-Alibaba-Api-Key": "user-key"}); err == nil || !strings.Contains(err.Error(), "workspace") {
		t.Fatalf("missing workspace error=%v", err)
	}
	if requests != 2 {
		t.Fatalf("requests=%d want=2", requests)
	}
	if _, err := postWithHeaders[map[string]any](ctx, client, "/summary", nil, map[string]string{"X-Alibaba-Api-Key": "unused-key", "X-Anthropic-Api-Key": "chosen-key", "X-Sifto-LLM-Provider": "anthropic"}); err != nil {
		t.Fatalf("another provider must not require Alibaba workspace: %v", err)
	}
}

func TestSelectOpenAICompatibleKeyPrefersProviderSpecificKey(t *testing.T) {
	togetherKey := workerTestStringPtr("together-key")
	moonshotKey := workerTestStringPtr("moonshot-key")
	openRouterKey := workerTestStringPtr("openrouter-key")
	poeKey := workerTestStringPtr("poe-key")
	siliconFlowKey := workerTestStringPtr("siliconflow-key")
	minimaxKey := workerTestStringPtr("minimax-key")
	xiaomiKey := workerTestStringPtr("xiaomi-key")
	featherlessKey := workerTestStringPtr("featherless-key")
	deepinfraKey := workerTestStringPtr("deepinfra-key")
	cerebrasKey := workerTestStringPtr("cerebras-key")
	otariKey := workerTestStringPtr("otari-key")
	openAIKey := workerTestStringPtr("openai-key")

	tests := []struct {
		name  string
		model *string
		want  *string
	}{
		{name: "together", model: workerTestStringPtr("together::openai/gpt-oss-20b"), want: togetherKey},
		{name: "moonshot", model: workerTestStringPtr("kimi-k2-turbo-preview"), want: moonshotKey},
		{name: "openrouter", model: workerTestStringPtr("openrouter::openai/gpt-5.4-mini"), want: openRouterKey},
		{name: "otari", model: workerTestStringPtr("otari::nebius:vendor/model"), want: otariKey},
		{name: "poe", model: workerTestStringPtr("poe::claude-sonnet-4"), want: poeKey},
		{name: "siliconflow", model: workerTestStringPtr("siliconflow::Qwen/Qwen3-Next-80B-A3B-Instruct"), want: siliconFlowKey},
		{name: "minimax", model: workerTestStringPtr("MiniMax-M2.5"), want: minimaxKey},
		{name: "plamo", model: workerTestStringPtr("plamo-3.0-prime"), want: openAIKey},
		{name: "xiaomi mimo", model: workerTestStringPtr("mimo-v2.6-pro"), want: xiaomiKey},
		{name: "featherless", model: workerTestStringPtr("featherless::Qwen/Qwen3.5-9B"), want: featherlessKey},
		{name: "deepinfra", model: workerTestStringPtr("deepinfra::meta-llama/Meta-Llama-3.3-70B-Instruct-Turbo"), want: deepinfraKey},
		{name: "cerebras", model: workerTestStringPtr("cerebras::llama-4-scout-17b-16e-instruct"), want: cerebrasKey},
		{name: "openai fallback", model: workerTestStringPtr("gpt-5.4-mini"), want: openAIKey},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := selectOpenAICompatibleKey(tt.model, togetherKey, moonshotKey, openRouterKey, poeKey, siliconFlowKey, minimaxKey, xiaomiKey, featherlessKey, deepinfraKey, cerebrasKey, otariKey, openAIKey)
			if got == nil || tt.want == nil || *got != *tt.want {
				t.Fatalf("got %v, want %v", workerTestDerefString(got), workerTestDerefString(tt.want))
			}
		})
	}
}

func TestWorkerHeadersUsesMinimaxHeaderForMiniMaxModels(t *testing.T) {
	headers := workerHeadersForModel(
		workerTestStringPtr("MiniMax-M2.5"),
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		workerTestStringPtr("minimax-key"),
		nil,
		nil,
		nil,
		"",
	)
	if got := headers["X-Minimax-Api-Key"]; got != "minimax-key" {
		t.Fatalf("X-Minimax-Api-Key = %q, want %q", got, "minimax-key")
	}
	if _, ok := headers["X-Openai-Api-Key"]; ok {
		t.Fatalf("X-Openai-Api-Key should not be set for MiniMax models")
	}
}

func TestWorkerHeadersUsesCerebrasHeaderForCerebrasModels(t *testing.T) {
	headers := workerHeadersForModel(
		workerTestStringPtr("cerebras::llama-4-scout-17b-16e-instruct"),
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		workerTestStringPtr("cerebras-key"),
		nil,
		nil,
		nil,
		"",
	)
	if got := headers["X-Cerebras-Api-Key"]; got != "cerebras-key" {
		t.Fatalf("X-Cerebras-Api-Key = %q, want %q", got, "cerebras-key")
	}
	if _, ok := headers["X-Openai-Api-Key"]; ok {
		t.Fatalf("X-Openai-Api-Key should not be set for Cerebras models")
	}
}

func TestWorkerHeadersUsesPLaMoHeaderForPLaMoModels(t *testing.T) {
	headers := workerHeadersForModel(
		workerTestStringPtr("plamo-3.0-prime"),
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		workerTestStringPtr("plamo-key"),
		nil,
		nil,
		nil,
		"",
	)
	if got := headers["X-Plamo-Api-Key"]; got != "plamo-key" {
		t.Fatalf("X-Plamo-Api-Key = %q, want %q", got, "plamo-key")
	}
	if _, ok := headers["X-Openai-Api-Key"]; ok {
		t.Fatalf("X-Openai-Api-Key should not be set for PLaMo models")
	}
}

func TestWorkerHeadersIncludesExplicitProviderForDeepSeekModel(t *testing.T) {
	headers := workerHeadersForModel(
		workerTestStringPtr("deepseek-flash"),
		nil,
		nil,
		nil,
		workerTestStringPtr("deepseek-key"),
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		"",
	)
	if got := headers["X-Sifto-LLM-Provider"]; got != "deepseek" {
		t.Fatalf("X-Sifto-LLM-Provider = %q, want %q", got, "deepseek")
	}
}

func TestExtractFactsWithModelUsesMinimaxHeader(t *testing.T) {
	var gotMinimax string
	var gotOpenAI string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMinimax = r.Header.Get("X-Minimax-Api-Key")
		gotOpenAI = r.Header.Get("X-Openai-Api-Key")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"facts":["ok"]}`))
	}))
	defer server.Close()

	client := &WorkerClient{
		baseURL: server.URL,
		http:    server.Client(),
	}
	model := "MiniMax-M2.5"
	key := "minimax-key"

	if _, err := client.ExtractFactsWithModel(context.Background(), nil, "content", nil, nil, nil, nil, nil, nil, nil, nil, nil, &key, &model, nil); err != nil {
		t.Fatalf("ExtractFactsWithModel: %v", err)
	}
	if gotMinimax != "minimax-key" {
		t.Fatalf("X-Minimax-Api-Key = %q, want %q", gotMinimax, "minimax-key")
	}
	if gotOpenAI != "" {
		t.Fatalf("X-Openai-Api-Key = %q, want empty", gotOpenAI)
	}
}

func TestSummarizeWithModelDecodesGenre(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/summarize" {
			t.Fatalf("path = %q, want /summarize", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"summary":"ok","topics":["ai"],"score":0.8,"genre":"analysis","other_label":"Observability"}`))
	}))
	defer server.Close()

	client := &WorkerClient{
		baseURL: server.URL,
		http:    server.Client(),
	}
	model := "gpt-5.4-mini"
	openAIKey := "openai-key"

	resp, err := client.SummarizeWithModel(context.Background(), nil, []string{"fact"}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, &openAIKey, &model, nil)
	if err != nil {
		t.Fatalf("SummarizeWithModel: %v", err)
	}
	if resp.Genre == nil || *resp.Genre != "analysis" {
		t.Fatalf("Genre = %v, want analysis", workerTestDerefString(resp.Genre))
	}
	if resp.OtherGenreLabel == nil || *resp.OtherGenreLabel != "Observability" {
		t.Fatalf("OtherGenreLabel = %v, want Observability", workerTestDerefString(resp.OtherGenreLabel))
	}
}

func workerTestDerefString(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
