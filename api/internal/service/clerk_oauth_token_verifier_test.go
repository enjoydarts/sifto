package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestVerifyOAuthTokenRequiresResourceBoundAccessToken(t *testing.T) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		payload := map[string]any{"keys": []map[string]string{{
			"kid": "test-key", "kty": "RSA", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(privateKey.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(privateKey.E)).Bytes()),
		}}}
		_ = json.NewEncoder(w).Encode(payload)
	}))
	defer server.Close()

	verifier := &ClerkTokenVerifier{
		jwksURL: server.URL, issuer: "https://clerk.example",
		client: server.Client(), keys: map[string]*rsa.PublicKey{},
	}
	resourceURL := "https://sifto.example/mcp"

	token := signMCPTestToken(t, privateKey, "at+jwt", jwt.MapClaims{
		"iss": "https://clerk.example", "sub": "user_123", "aud": resourceURL,
		"scope": "llm_usage:read", "iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(),
	})
	claims, err := verifier.VerifyOAuthToken(context.Background(), token, resourceURL)
	if err != nil {
		t.Fatalf("VerifyOAuthToken returned error: %v", err)
	}
	if claims.Subject != "user_123" || claims.Scope != "llm_usage:read" {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	wrongType := signMCPTestToken(t, privateKey, "JWT", jwt.MapClaims{
		"iss": "https://clerk.example", "sub": "user_123", "aud": resourceURL,
		"exp": time.Now().Add(time.Minute).Unix(),
	})
	if _, err := verifier.VerifyOAuthToken(context.Background(), wrongType, resourceURL); err == nil {
		t.Fatal("expected session token type to be rejected")
	}

	wrongAudience := signMCPTestToken(t, privateKey, "at+jwt", jwt.MapClaims{
		"iss": "https://clerk.example", "sub": "user_123", "aud": "https://other.example/mcp",
		"exp": time.Now().Add(time.Minute).Unix(),
	})
	if _, err := verifier.VerifyOAuthToken(context.Background(), wrongAudience, resourceURL); err == nil {
		t.Fatal("expected wrong audience to be rejected")
	}
}

func signMCPTestToken(t *testing.T, key *rsa.PrivateKey, tokenType string, claims jwt.MapClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = "test-key"
	token.Header["typ"] = tokenType
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}
