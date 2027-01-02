package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"sync"
	"time"
	"unicode/utf8"

	"example.org/auguard/internal/authn"
	"example.org/auguard/internal/events"
	"example.org/auguard/internal/policy"
	"example.org/auguard/internal/store"
	"example.org/auguard/internal/tools"
)

const (
	maxBody  = 1 << 20
	jsonType = "application/json; charset=utf-8"
)

type Ingestor interface {
	Ingest(context.Context, events.Event) (events.Decision, error)
}

type Readiness interface {
	Ping(context.Context) error
}

type Server struct {
	Tokens    []authn.TokenRecord
	Store     *store.Store
	Artifacts *tools.ArtifactReader
	Hash      *tools.HashArtifact
	Ingestor  Ingestor
	Readiness Readiness
	Logger    *slog.Logger
	// EventsPerSecond enables a local, per-server limit for POST requests.
	EventsPerSecond int
}

type requestIDKey struct{}

type response struct {
	http.ResponseWriter
	status   int
	actor    authn.Principal
	tool     policy.Tool
	approval string
	outcome  string
}

func (w *response) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *response) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (s *Server) withRequestID(next http.Handler) http.Handler {
	logger := s.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		var random [16]byte
		if _, err := rand.Read(random[:]); err != nil {
			writeProblem(w, http.StatusServiceUnavailable, "request_id_unavailable")
			return
		}
		id := hex.EncodeToString(random[:])
		w.Header().Set("X-Request-ID", id)
		ctx := context.WithValue(r.Context(), requestIDKey{}, id)
		req := r.WithContext(ctx)
		out := &response{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(out, req)
		route := req.Pattern
		if route == "" || route == "/" {
			route = "unknown"
		}
		if out.status == http.StatusUnauthorized {
			out.outcome = "unauthenticated"
		}
		if out.outcome == "" {
			out.outcome = "ok"
			if out.status >= 400 {
				out.outcome = "denied"
			}
		}
		logger.Info("http_request", "request_id", ctx.Value(requestIDKey{}), "route", route,
			"status", out.status, "duration_ms", time.Since(start).Milliseconds(),
			"actor_id", out.actor.ActorID, "role", out.actor.Role, "tool", out.tool, "outcome", out.outcome, "approval_id", out.approval)
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", jsonType)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeProblem(w http.ResponseWriter, status int, code string) {
	if out, ok := w.(*response); ok {
		out.outcome = code
	}
	writeJSON(w, status, map[string]string{"error": code})
}

func method(expected string, handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != expected {
			w.Header().Set("Allow", expected)
			writeProblem(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		handler(w, r)
	}
}

// A fixed window suffices for the optional local classroom limit.
func limitEvents(limit int, next http.HandlerFunc) http.HandlerFunc {
	if limit <= 0 {
		return next
	}
	var mu sync.Mutex
	var start time.Time
	var count int
	return func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		now := time.Now()
		if now.Sub(start) >= time.Second {
			start, count = now, 0
		}
		count++
		allowed := count <= limit
		mu.Unlock()
		if !allowed {
			w.Header().Set("Retry-After", "1")
			writeProblem(w, http.StatusTooManyRequests, "rate_limited")
			return
		}
		next(w, r)
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", method(http.MethodGet, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}))
	mux.HandleFunc("/readyz", method(http.MethodGet, s.ready))
	s.protectedRoutes(mux)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, http.StatusNotFound, "not_found")
	})
	return s.withRequestID(mux)
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 500*time.Millisecond)
	defer cancel()
	if s.Readiness == nil || s.Readiness.Ping(ctx) != nil || ctx.Err() != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not_ready"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

var (
	errBadJSON        = errors.New("bad_json")
	errMultipleValues = errors.New("one_value_required")
	errTooLarge       = errors.New("body_too_large")
)

func decodeEvent(raw []byte, max int) (events.Event, error) {
	if len(raw) > max {
		return events.Event{}, errTooLarge
	}
	if !utf8.Valid(raw) {
		return events.Event{}, errBadJSON
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	var ev *events.Event
	if err := d.Decode(&ev); err != nil || ev == nil {
		return events.Event{}, errBadJSON
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return events.Event{}, errMultipleValues
	}
	if err := ev.Validate(); err != nil {
		return events.Event{}, err
	}
	return *ev, nil
}

func (s *Server) ingest(w http.ResponseWriter, r *http.Request) {
	if !policy.CanIngest(w.(*response).actor) {
		writeProblem(w, 403, "forbidden")
		return
	}
	raw, ok := readBody(w, r)
	if !ok {
		return
	}
	ev, err := decodeEvent(raw, maxBody)
	if err != nil {
		switch {
		case errors.Is(err, events.ErrInvalidEvent):
			writeProblem(w, http.StatusUnprocessableEntity, "invalid_event")
		case errors.Is(err, errMultipleValues):
			writeProblem(w, http.StatusBadRequest, "one_value_required")
		default:
			writeProblem(w, http.StatusBadRequest, "bad_json")
		}
		return
	}
	decision, err := s.Ingestor.Ingest(r.Context(), ev)
	if err == nil && s.Store != nil {
		err = s.Store.RecordEvent(r.Context(), r.Context().Value(requestIDKey{}).(string), w.(*response).actor.ActorID, ev, decision)
	}
	switch {
	case errors.Is(err, store.ErrDuplicateEvent):
		writeProblem(w, http.StatusConflict, "duplicate_event")
	case errors.Is(err, context.Canceled) || r.Context().Err() != nil:
		writeProblem(w, http.StatusRequestTimeout, "request_canceled")
	case err != nil:
		writeProblem(w, http.StatusInternalServerError, "processing_failed")
	default:
		writeJSON(w, http.StatusOK, decision)
	}
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" {
		writeProblem(w, http.StatusUnsupportedMediaType, "unsupported_media_type")
		return nil, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	defer r.Body.Close()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var overflow *http.MaxBytesError
		if errors.As(err, &overflow) {
			writeProblem(w, http.StatusRequestEntityTooLarge, "body_too_large")
		} else {
			writeProblem(w, http.StatusBadRequest, "bad_json")
		}
		return nil, false
	}
	return raw, true
}
