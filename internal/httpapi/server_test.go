package httpapi

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"crypto/sha256"
	"encoding/base64"
	"example.org/auguard/internal/authn"
	"example.org/auguard/internal/events"
)

type ingestFunc func(context.Context, events.Event) (events.Decision, error)

func (f ingestFunc) Ingest(ctx context.Context, e events.Event) (events.Decision, error) {
	return f(ctx, e)
}

type pingFunc func(context.Context) error

func (f pingFunc) Ping(ctx context.Context) error { return f(ctx) }

const valid = `{"id":"evt-001","kind":"auth","severity":2,"message":"private-message"}`

var testToken = base64.RawURLEncoding.EncodeToString(make([]byte, 32))

func testHandler(api *Server) http.Handler {
	api.Tokens = []authn.TokenRecord{{ActorID: "operator", Role: authn.Operator, SHA256: sha256.Sum256([]byte(testToken))}}
	return api.Handler()
}

func request(t *testing.T, handler http.Handler, method, path, body, media string, status int, want string) string {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", media)
	r.Header.Set("X-Request-ID", "client-id")
	r.Header.Set("Authorization", "Bearer "+testToken)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != status || w.Header().Get("Content-Type") != jsonType || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("%s %s: status=%d body=%s", method, path, w.Code, w.Body.String())
	}
	id := w.Header().Get("X-Request-ID")
	raw, err := hex.DecodeString(id)
	if err != nil || len(raw) != 16 {
		t.Fatalf("invalid server ID %q", id)
	}
	t.Logf("%s %s status=%d request_id=%s", method, path, status, id)
	return id
}

func TestRoutes(t *testing.T) {
	var logs bytes.Buffer
	calls := 0
	api := &Server{
		Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
		Ingestor: ingestFunc(func(ctx context.Context, e events.Event) (events.Decision, error) {
			calls++
			if ctx.Value(requestIDKey{}) == nil || e.ID != "evt-001" {
				t.Fatal("event or request ID missing")
			}
			return events.Decision{EventID: e.ID, Action: "observe", Reason: "low_severity"}, nil
		}),
		Readiness: pingFunc(func(ctx context.Context) error {
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > 500*time.Millisecond {
				t.Fatal("readiness deadline missing")
			}
			return nil
		}),
	}
	handler := testHandler(api)
	ids := map[string]bool{}
	for _, tc := range []struct {
		method, path, body, want string
		status                   int
	}{
		{"GET", "/healthz", "", `{"status":"ok"}`, 200},
		{"GET", "/readyz", "", `{"status":"ready"}`, 200},
		{"POST", "/v1/events", valid, `{"event_id":"evt-001","action":"observe","reason":"low_severity"}`, 200},
		{"GET", "/v1/events", "", `{"error":"method_not_allowed"}`, 405},
		{"POST", "/healthz", "", `{"error":"method_not_allowed"}`, 405},
		{"POST", "/readyz", "", `{"error":"method_not_allowed"}`, 405},
		{"GET", "/unknown/private-path?token=private-query", "", `{"error":"not_found"}`, 404},
	} {
		id := request(t, handler, tc.method, tc.path, tc.body, "application/json; charset=utf-8", tc.status, tc.want)
		if ids[id] {
			t.Fatal("duplicate ID")
		}
		ids[id] = true
		var log map[string]any
		if err := json.Unmarshal(logs.Bytes(), &log); err != nil || log["request_id"] != id || log["status"] != float64(tc.status) || log["duration_ms"] == nil || log["route"] == nil {
			t.Fatal("incorrect log", err)
		}
		if strings.Contains(logs.String(), "private-") || strings.Contains(logs.String(), "client-id") || strings.Contains(logs.String(), "evt-001") {
			t.Fatal("sensitive input in log")
		}
		logs.Reset()
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestEventRejections(t *testing.T) {
	calls := 0
	api := &Server{Ingestor: ingestFunc(func(context.Context, events.Event) (events.Decision, error) {
		calls++
		return events.Decision{}, nil
	})}
	handler := testHandler(api)
	for _, tc := range []struct {
		name, body, media, code string
		status                  int
	}{
		{"unknown_field", `{"id":"evt-001","kind":"auth","role":"administrator"}`, "application/json", "bad_json", 400},
		{"two_objects", `{"id":"evt-001"} {"id":"evt-002"}`, "application/json", "one_value_required", 400},
		{"severity", `{"id":"evt-001","kind":"auth","severity":11}`, "application/json", "invalid_event", 422},
		{"too_large", valid + strings.Repeat(" ", maxBody-len(valid)+1), "application/json", "body_too_large", 413},
		{"malformed", "{", "application/json", "bad_json", 400},
		{"null", "null", "application/json", "bad_json", 400},
		{"invalid_utf8", valid + "\xff", "application/json", "bad_json", 400},
		{"wrong_media", valid, "text/plain", "unsupported_media_type", 415},
		{"missing_media", valid, "", "unsupported_media_type", 415},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request(t, handler, "POST", "/v1/events", tc.body, tc.media, tc.status, `{"error":"`+tc.code+`"}`)
		})
	}
	if calls != 0 {
		t.Fatal("invalid events reached ingestor")
	}
	if _, err := decodeEvent([]byte(valid), len(valid)-1); !errors.Is(err, errTooLarge) {
		t.Fatal(err)
	}
	request(t, handler, "POST", "/v1/events", valid+strings.Repeat(" ", maxBody-len(valid)), "application/json", 200, `{"event_id":"","action":"","reason":""}`)
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestReadinessFailure(t *testing.T) {
	calls := 0
	api := &Server{Readiness: pingFunc(func(ctx context.Context) error {
		calls++
		return errors.New("private-dependency-error")
	})}
	handler := api.Handler()
	request(t, handler, "GET", "/healthz", "", "", 200, `{"status":"ok"}`)
	if calls != 0 {
		t.Fatal("healthz called Ping")
	}
	request(t, handler, "GET", "/readyz", "", "", 503, `{"status":"not_ready"}`)
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestReadinessDeadline(t *testing.T) {
	api := &Server{Readiness: pingFunc(func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})}
	request(t, api.Handler(), "GET", "/readyz", "", "", 503, `{"status":"not_ready"}`)
}

func TestProcessingErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{context.Canceled, 408, "request_canceled"},
		{errors.New("private-failure"), 500, "processing_failed"},
	} {
		api := &Server{Ingestor: ingestFunc(func(context.Context, events.Event) (events.Decision, error) {
			return events.Decision{}, tc.err
		})}
		request(t, testHandler(api), "POST", "/v1/events", valid, "application/json", tc.status, `{"error":"`+tc.code+`"}`)
	}
}

func TestLocalRateLimit(t *testing.T) {
	api := &Server{EventsPerSecond: 1, Ingestor: ingestFunc(func(context.Context, events.Event) (events.Decision, error) {
		return events.Decision{EventID: "evt-001"}, nil
	})}
	handler := testHandler(api)
	request(t, handler, "POST", "/v1/events", valid, "application/json", 200, `{"event_id":"evt-001","action":"","reason":""}`)
	request(t, handler, "POST", "/v1/events", valid, "application/json", 429, `{"error":"rate_limited"}`)
	request(t, handler, "GET", "/healthz", "", "", 200, `{"status":"ok"}`)
}
