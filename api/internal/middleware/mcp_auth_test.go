package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMCPAuthMiddlewareRejectsForeignOrigin(t *testing.T) {
	handler := MCPAuthMiddleware(nil, nil, "https://sifto.example/mcp")(
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Fatal("downstream handler must not run")
		}),
	)
	request := httptest.NewRequest(http.MethodPost, "https://sifto.example/mcp", nil)
	request.Header.Set("Origin", "https://attacker.example")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusForbidden)
	}
	if got := response.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
}

func TestMCPAuthMiddlewareChallengesMissingToken(t *testing.T) {
	handler := MCPAuthMiddleware(nil, nil, "https://sifto.example/mcp")(
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Fatal("downstream handler must not run")
		}),
	)
	request := httptest.NewRequest(http.MethodPost, "https://sifto.example/mcp", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusUnauthorized)
	}
	wantChallenge := `Bearer resource_metadata="https://sifto.example/.well-known/oauth-protected-resource/mcp", scope="llm_usage:read"`
	if got := response.Header().Get("WWW-Authenticate"); got != wantChallenge {
		t.Fatalf("WWW-Authenticate = %q, want %q", got, wantChallenge)
	}
}

func TestValidMCPOriginAllowsMissingAndMatchingOrigin(t *testing.T) {
	for _, origin := range []string{"", "https://sifto.example"} {
		request := httptest.NewRequest(http.MethodPost, "https://sifto.example/mcp", nil)
		if origin != "" {
			request.Header.Set("Origin", origin)
		}
		if !validMCPOrigin(request, "https://sifto.example/mcp") {
			t.Errorf("origin %q should be allowed", origin)
		}
	}
}

func TestHasScopeRequiresWholeScopeToken(t *testing.T) {
	if !hasScope("profile llm_usage:read", llmUsageReadScope) {
		t.Fatal("expected requested scope to be found")
	}
	if hasScope("llm_usage:reader", llmUsageReadScope) {
		t.Fatal("partial scope match must be rejected")
	}
}
