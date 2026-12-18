package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/enjoydarts/sifto/api/internal/evaluationlab"
	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type evalLabCaseScoresMCPStore struct {
	EvalLabMCPStore
	inputUser string
	oldID     string
	newID     string
	limit     int
	offset    int
	calls     int
	scoreErr  error
}

func (s *evalLabCaseScoresMCPStore) Compare(_ context.Context, _ string, _, _ string) (evaluationlab.Document, error) {
	return evaluationlab.Document{"comparison_kind": "model_only"}, nil
}

func (s *evalLabCaseScoresMCPStore) CompareCaseScores(_ context.Context, user, oldID, newID string, limit, offset int) (evaluationlab.Document, error) {
	s.inputUser, s.oldID, s.newID, s.limit, s.offset = user, oldID, newID, limit, offset
	s.calls++
	if s.scoreErr != nil {
		return nil, s.scoreErr
	}
	cases := make([]any, 0, limit)
	for i := 0; i < limit; i++ {
		cases = append(cases, map[string]any{
			"case_key":  fmt.Sprintf("golden.case-%02d", i),
			"baseline":  map[string]any{"raw_score": 0.7, "confidence": 0.8, "criteria": map[string]any{"facts_support": map[string]any{"score": 0.6, "raw_score": 2.4, "confidence": 0.75}}},
			"candidate": map[string]any{"raw_score": 0.8, "confidence": nil, "criteria": map[string]any{"facts_support": map[string]any{"score": 0.7, "raw_score": 2.8, "confidence": nil}}},
		})
	}
	return evaluationlab.Document{
		"provider_raw_response_status": "not_saved_not_available",
		"returned_count":               len(cases),
		"cases":                        cases,
		"raw_response":                 "private provider body",
	}, nil
}

func TestCompareEvalRunsOptionallyReturnsSafeCaseScores(t *testing.T) {
	userID := "00000000-0000-4000-8000-000000000001"
	store := &evalLabCaseScoresMCPStore{EvalLabMCPStore: &evalLabMCPTestStore{}}
	handler := NewLLMSpendMCPHandler(nil, EvalLabMCPDependencies{
		Store: store, Users: evalLabMCPTestUsers{email: "admin@example.com"},
		Auth: service.NewPromptAdminAuthService([]string{"admin@example.com"}),
	})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), middleware.UserIDKey, userID)))
	}))
	defer endpoint.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "case-scores-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_eval_runs", Arguments: map[string]any{
		"old_run_id": "old", "new_run_id": "new", "include_case_scores": true, "case_limit": 75, "case_offset": 4,
	}})
	if err != nil || result.IsError {
		t.Fatalf("compare call=%+v err=%v", result, err)
	}
	if store.inputUser != userID || store.oldID != "old" || store.newID != "new" || store.limit != 50 || store.offset != 4 {
		t.Fatalf("case score reader scope or pagination incorrect: %+v", store)
	}
	encoded, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "private provider body") || strings.Contains(string(encoded), "raw_response\"") {
		t.Fatalf("private provider response leaked: %s", encoded)
	}
	comparison := result.StructuredContent.(map[string]any)["comparison"].(map[string]any)
	caseScores := comparison["case_scores"].(map[string]any)
	if caseScores["provider_raw_response_status"] != "not_saved_not_available" {
		t.Fatalf("missing raw response availability disclosure: %#v", caseScores)
	}
	if _, exists := comparison["case_scores"]; exists == false {
		t.Fatal("case_scores extension was not attached")
	}
}

func TestCompareEvalRunsReturnsFiftyCaseScoresByDefault(t *testing.T) {
	userID := "00000000-0000-4000-8000-000000000001"
	store := &evalLabCaseScoresMCPStore{EvalLabMCPStore: &evalLabMCPTestStore{}}
	handler := NewLLMSpendMCPHandler(nil, EvalLabMCPDependencies{
		Store: store, Users: evalLabMCPTestUsers{email: "admin@example.com"},
		Auth: service.NewPromptAdminAuthService([]string{"admin@example.com"}),
	})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), middleware.UserIDKey, userID)))
	}))
	defer endpoint.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "case-scores-default-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_eval_runs", Arguments: map[string]any{"old_run_id": "old", "new_run_id": "new"}})
	if err != nil || result.IsError {
		t.Fatalf("compare call=%+v err=%v", result, err)
	}
	comparison := result.StructuredContent.(map[string]any)["comparison"].(map[string]any)
	caseScores, exists := comparison["case_scores"]
	if !exists {
		t.Fatalf("default case scores were omitted: %#v", comparison)
	}
	caseScoreDocument := caseScores.(map[string]any)
	if caseScoreDocument["returned_count"] != json.Number("50") || len(caseScoreDocument["cases"].([]any)) != 50 {
		t.Fatalf("default must return up to 50 cases: %#v", caseScoreDocument)
	}
	availability := comparison["case_score_availability"].(map[string]any)
	if availability["supported"] != true || availability["input_parameter"] != "include_case_scores" || availability["included"] != true || availability["provider_raw_response_status"] != "not_saved_not_available" {
		t.Fatalf("case score availability metadata missing: %#v", availability)
	}
	if store.inputUser != userID || store.oldID != "old" || store.newID != "new" || store.limit != 50 || store.offset != 0 || store.calls != 1 {
		t.Fatalf("default case score reader scope or limit incorrect: %+v", store)
	}
}

func TestCompareEvalRunsExplicitFalseOmitsCaseScores(t *testing.T) {
	userID := "00000000-0000-4000-8000-000000000001"
	store := &evalLabCaseScoresMCPStore{EvalLabMCPStore: &evalLabMCPTestStore{}}
	handler := NewLLMSpendMCPHandler(nil, EvalLabMCPDependencies{
		Store: store, Users: evalLabMCPTestUsers{email: "admin@example.com"},
		Auth: service.NewPromptAdminAuthService([]string{"admin@example.com"}),
	})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), middleware.UserIDKey, userID)))
	}))
	defer endpoint.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "case-scores-false-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_eval_runs", Arguments: map[string]any{
		"old_run_id": "old", "new_run_id": "new", "include_case_scores": false,
	}})
	if err != nil || result.IsError {
		t.Fatalf("compare call=%+v err=%v", result, err)
	}
	comparison := result.StructuredContent.(map[string]any)["comparison"].(map[string]any)
	if _, exists := comparison["case_scores"]; exists {
		t.Fatalf("explicit false should omit case score detail: %#v", comparison)
	}
	availability := comparison["case_score_availability"].(map[string]any)
	if availability["included"] != false {
		t.Fatalf("explicit false metadata is incorrect: %#v", availability)
	}
	if store.calls != 0 {
		t.Fatal("case score reader was called when explicitly disabled")
	}
}

func TestCompareEvalRunsDefaultScoreFailureKeepsComparison(t *testing.T) {
	userID := "00000000-0000-4000-8000-000000000001"
	store := &evalLabCaseScoresMCPStore{EvalLabMCPStore: &evalLabMCPTestStore{}, scoreErr: errors.New("private database error")}
	handler := NewLLMSpendMCPHandler(nil, EvalLabMCPDependencies{
		Store: store, Users: evalLabMCPTestUsers{email: "admin@example.com"},
		Auth: service.NewPromptAdminAuthService([]string{"admin@example.com"}),
	})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), middleware.UserIDKey, userID)))
	}))
	defer endpoint.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "case-scores-error-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_eval_runs", Arguments: map[string]any{"old_run_id": "old", "new_run_id": "new"}})
	if err != nil || result.IsError {
		t.Fatalf("aggregate comparison should survive detail failure: result=%+v err=%v", result, err)
	}
	comparison := result.StructuredContent.(map[string]any)["comparison"].(map[string]any)
	if comparison["comparison_kind"] != "model_only" {
		t.Fatalf("aggregate comparison missing: %#v", comparison)
	}
	availability := comparison["case_score_availability"].(map[string]any)
	if availability["included"] != false || availability["status"] != "source_unavailable" {
		t.Fatalf("unavailable score status missing: %#v", availability)
	}
	if _, exists := comparison["case_scores"]; exists {
		t.Fatalf("unavailable score payload should be omitted: %#v", comparison)
	}
	encoded, err := json.Marshal(comparison)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "private database error") {
		t.Fatalf("private source error leaked: %s", encoded)
	}
}

func TestCompareEvalRunsExplicitTrueSurfacesScoreFailure(t *testing.T) {
	userID := "00000000-0000-4000-8000-000000000001"
	store := &evalLabCaseScoresMCPStore{EvalLabMCPStore: &evalLabMCPTestStore{}, scoreErr: errors.New("source unavailable")}
	handler := NewLLMSpendMCPHandler(nil, EvalLabMCPDependencies{
		Store: store, Users: evalLabMCPTestUsers{email: "admin@example.com"},
		Auth: service.NewPromptAdminAuthService([]string{"admin@example.com"}),
	})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), middleware.UserIDKey, userID)))
	}))
	defer endpoint.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "case-scores-required-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_eval_runs", Arguments: map[string]any{
		"old_run_id": "old", "new_run_id": "new", "include_case_scores": true,
	}})
	if err != nil {
		t.Fatalf("explicit score failure should be a tool error, got transport error: %v", err)
	}
	if !result.IsError {
		t.Fatalf("explicit score request unexpectedly succeeded: %+v", result)
	}
}
