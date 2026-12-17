package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
)

const llmUsageReadScope = "llm_usage:read"

type mcpOAuthTokenVerifier interface {
	VerifyOAuthToken(context.Context, string, string) (*service.ClerkOAuthClaims, error)
}

// MCPAuthMiddleware protects a Streamable HTTP MCP endpoint using Clerk's
// resource-bound OAuth JWT access tokens.
func MCPAuthMiddleware(identityRepo *repository.UserIdentityRepo, verifier mcpOAuthTokenVerifier, resourceURL string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "private, no-store")
			if !validMCPOrigin(r, resourceURL) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}

			token := extractBearerToken(r)
			if token == "" || verifier == nil || identityRepo == nil {
				writeMCPAuthChallenge(w, resourceURL)
				return
			}

			claims, err := verifier.VerifyOAuthToken(r.Context(), token, resourceURL)
			if err != nil {
				writeMCPAuthChallenge(w, resourceURL)
				return
			}
			if !hasScope(claims.Scope, llmUsageReadScope) {
				writeMCPInsufficientScope(w, resourceURL)
				return
			}

			identity, err := identityRepo.GetByProviderUserID(r.Context(), "clerk", claims.Subject)
			if err != nil || identity == nil || !uuidPattern.MatchString(identity.UserID) {
				writeMCPAuthChallenge(w, resourceURL)
				return
			}

			ctx := context.WithValue(r.Context(), UserIDKey, identity.UserID)
			ctx = service.WithWorkerTraceMetadata(ctx, "", &identity.UserID, nil, nil, nil)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// MCPProtectedResourceMetadataHandler serves RFC 9728 metadata for Clerk OAuth discovery.
func MCPProtectedResourceMetadataHandler(resourceURL, authorizationServerURL string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"resource":                 resourceURL,
			"authorization_servers":    []string{strings.TrimRight(authorizationServerURL, "/")},
			"scopes_supported":         []string{llmUsageReadScope},
			"bearer_methods_supported": []string{"header"},
		})
	}
}

func writeMCPAuthChallenge(w http.ResponseWriter, resourceURL string) {
	resource, err := url.Parse(resourceURL)
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	metadataURL := resource.Scheme + "://" + resource.Host + "/.well-known/oauth-protected-resource" + resource.EscapedPath()
	w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+metadataURL+`", scope="`+llmUsageReadScope+`"`)
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

func writeMCPInsufficientScope(w http.ResponseWriter, resourceURL string) {
	resource, err := url.Parse(resourceURL)
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	metadataURL := resource.Scheme + "://" + resource.Host + "/.well-known/oauth-protected-resource" + resource.EscapedPath()
	w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+metadataURL+`", error="insufficient_scope", scope="`+llmUsageReadScope+`"`)
	http.Error(w, "forbidden", http.StatusForbidden)
}

func hasScope(scopeList, expected string) bool {
	for _, scope := range strings.Fields(scopeList) {
		if scope == expected {
			return true
		}
	}
	return false
}

func validMCPOrigin(r *http.Request, resourceURL string) bool {
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return true
	}
	if len(origins) != 1 {
		return false
	}
	origin := strings.TrimSpace(origins[0])
	if origin == "" || strings.Contains(origin, ",") {
		return false
	}
	resource, err := url.Parse(resourceURL)
	if err != nil {
		return false
	}
	parsedOrigin, err := url.Parse(origin)
	if err != nil || parsedOrigin.Scheme == "" || parsedOrigin.Host == "" || parsedOrigin.User != nil || parsedOrigin.Path != "" || parsedOrigin.RawQuery != "" || parsedOrigin.Fragment != "" {
		return false
	}
	return strings.EqualFold(parsedOrigin.Scheme, resource.Scheme) && strings.EqualFold(parsedOrigin.Host, resource.Host)
}
