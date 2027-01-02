package authn

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"
)

type Role string

const (
	Reader        Role = "reader"
	Operator      Role = "operator"
	Administrator Role = "administrator"
)

type Principal struct {
	ActorID string
	Role    Role
}
type TokenRecord struct {
	ActorID string
	Role    Role
	SHA256  [32]byte
}
type principalKey struct{}

func FromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

func Middleware(records []TokenRecord, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		values := r.Header.Values("Authorization")
		if len(values) == 1 {
			scheme, token, ok := strings.Cut(values[0], " ")
			if ok && strings.EqualFold(scheme, "Bearer") && validToken(token) {
				digest := sha256.Sum256([]byte(token))
				var p Principal
				for _, rec := range records {
					if subtle.ConstantTimeCompare(digest[:], rec.SHA256[:]) == 1 {
						p = Principal{rec.ActorID, rec.Role}
					}
				}
				if p.ActorID != "" {
					next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
					return
				}
			}
		}
		w.Header().Set("WWW-Authenticate", "Bearer")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("{\"error\":\"unauthenticated\"}\n"))
	})
}
