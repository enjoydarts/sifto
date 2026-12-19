package middleware

import (
	"context"
	"crypto/sha256"
	"net/http"
	"strings"
)

type pixovueTokenLookup interface {
	UserIDForTokenHash(context.Context, []byte) (string, error)
}

func PixovueIntegrationAuth(tokens pixovueTokenLookup) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "private, no-store")
			header := r.Header.Get("Authorization")
			if !strings.HasPrefix(header, "Bearer ") {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			token := strings.TrimPrefix(header, "Bearer ")
			if !validPixovueToken(token) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			hash := sha256.Sum256([]byte(token))
			userID, err := tokens.UserIDForTokenHash(r.Context(), hash[:])
			if err != nil || userID == "" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			ctx := context.WithValue(r.Context(), UserIDKey, userID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func validPixovueToken(token string) bool {
	if len(token) != 47 || !strings.HasPrefix(token, "pxv_") {
		return false
	}
	for _, char := range token[4:] {
		if !((char >= 'A' && char <= 'Z') || (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '-' || char == '_') {
			return false
		}
	}
	return true
}
