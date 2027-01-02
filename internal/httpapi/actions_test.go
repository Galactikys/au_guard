package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"context"
	"example.org/auguard/internal/authn"
	"example.org/auguard/internal/config"
	"example.org/auguard/internal/pipeline"
	"example.org/auguard/internal/policy"
	"example.org/auguard/internal/store"
	"example.org/auguard/internal/tools"
	"path/filepath"
)

func TestProtectedAPI(t *testing.T) {
	reader, err := tools.NewArtifactReader("../../testdata/artifacts", tools.ArtifactLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	hash, err := tools.NewHashArtifact(reader, config.Default())
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "var", "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Server{Artifacts: reader, Hash: hash, Store: db, Ingestor: ingestFunc((pipeline.RuleHandler{}).Handle), Logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	tokens := map[string]string{}
	for i, role := range []authn.Role{authn.Reader, authn.Operator, authn.Administrator, authn.Operator} {
		actor := fmt.Sprintf("actor-%d", i)
		token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
		tokens[actor] = "Bearer " + token
		s.Tokens = append(s.Tokens, authn.TokenRecord{ActorID: actor, Role: role, SHA256: sha256.Sum256([]byte(token))})
	}
	handler := s.Handler()
	call := func(actor, path, body string, status int) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Role", "administrator")
		if actor != "" {
			req.Header.Set("Authorization", tokens[actor])
		}
		if actor == "duplicate" {
			req.Header.Add("Authorization", tokens["actor-1"])
			req.Header.Add("Authorization", tokens["actor-1"])
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != status || !json.Valid(w.Body.Bytes()) || w.Header().Get("X-Request-ID") == "" {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	const read = "/v1/tools/read_artifact"
	const digest = "/v1/tools/hash_artifact"
	const approve = "/v1/approvals"
	const execute = "/v1/tools/mark_reviewed"
	const file = `{"path":"alpha.txt"}`
	const args = `{"event_id":"evt-007","resolution_code":"investigated"}`
	const create = `{"tool":"mark_reviewed","arguments":` + args + `}`
	tokens["bad"] = "Bearer invalid"
	for _, actor := range []string{"", "bad", "duplicate"} {
		call(actor, read, file, 401)
	}
	call("actor-0", read, file, 200)
	call("actor-0", digest, file, 403)
	call("actor-0", "/v1/events", valid, 403)
	call("actor-1", "/v1/events", `{"id":"evt-007","kind":"auth","severity":3}`, 200)
	call("actor-1", "/v1/events", `{"id":"evt-007","kind":"auth","severity":3}`, 409)
	call("actor-1", digest, file, 200)
	call("actor-2", digest, file, 200)
	call("actor-1", digest, `{"path":"alpha.txt","executable":"bad"}`, 400)
	call("actor-1", read, `{"path":"../outside.txt"}`, 422)
	call("actor-1", approve, `{"tool":"hash_artifact"}`, 422)
	call("actor-1", approve, `{"role":"administrator"}`, 400)
	call("actor-1", approve, `{"confirmer_id":"a"}`, 400)
	call("actor-1", approve, `{"tool":"mark_reviewed","arguments":{"hash":"x"}}`, 400)
	call("actor-1", approve, create+create, 400)
	call("actor-1", execute, `{"arguments":`+args+`}`, 403)
	var a policy.Approval
	if err := json.Unmarshal([]byte(call("actor-1", approve, create, 201)), &a); err != nil || a.Status != "pending" || a.ActorID != "actor-1" {
		t.Fatal(err)
	}
	path := approve + "/" + a.ID
	body := `{"approval_id":"` + a.ID + `","arguments":` + args + `}`
	call("actor-1", path+"/confirm", "{}", 403)
	call("actor-2", path+"/confirm", `{"actor_id":"a"}`, 400)
	call("actor-2", path+"/confirm", "{}", 200)
	call("actor-2", path+"/confirm", "{}", 409)
	call("actor-3", execute, body, 403)
	call("actor-1", execute, strings.Replace(body, "investigated", "follow_up", 1), 403)
	call("actor-1", execute, body, 200)
	call("actor-1", execute, body, 409)
	for _, value := range tokens {
		if strings.Contains(logs.String(), value) {
			t.Fatal("token leaked")
		}
	}
	if strings.Contains(logs.String(), "investigated") || strings.Contains(logs.String(), "evt-007") || !strings.Contains(logs.String(), a.ID) {
		t.Fatal("invalid audit")
	}
}

func TestExpiredResponse(t *testing.T) {
	w := httptest.NewRecorder()
	approvalError(w, policy.ErrExpired)
	if w.Code != 410 || strings.TrimSpace(w.Body.String()) != `{"error":"expired"}` {
		t.Fatal(w.Code, w.Body.String())
	}
}
