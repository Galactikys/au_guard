package httpapi

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"unicode/utf8"

	"context"
	"example.org/auguard/internal/authn"
	"example.org/auguard/internal/policy"
	"example.org/auguard/internal/store"
	"example.org/auguard/internal/tools"
)

func (s *Server) protectedRoutes(mux *http.ServeMux) {
	register := func(path string, tool policy.Tool, fn http.HandlerFunc) {
		protected := authn.Middleware(s.Tokens, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := authn.FromContext(r.Context())
			if !ok {
				writeProblem(w, 401, "unauthenticated")
				return
			}
			out := w.(*response)
			out.actor = p
			out.tool = tool
			if tool == policy.MarkReviewed && s.Store == nil {
				writeProblem(w, 503, "unavailable")
				return
			}
			fn(w, r)
		}))
		mux.HandleFunc(path, method(http.MethodPost, protected.ServeHTTP))
	}
	register("/v1/events", "", limitEvents(s.EventsPerSecond, s.ingest))
	register("/v1/tools/read_artifact", policy.ReadArtifact, s.artifact)
	register("/v1/tools/hash_artifact", policy.HashArtifact, s.artifact)
	register("/v1/approvals", policy.MarkReviewed, s.create)
	register("/v1/approvals/{id}/confirm", policy.MarkReviewed, s.confirm)
	register("/v1/approvals/{id}/cancel", policy.MarkReviewed, s.cancel)
	register("/v1/tools/mark_reviewed", policy.MarkReviewed, s.execute)
}

func decodeBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	raw, ok := readBody(w, r)
	if !ok {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if !utf8.Valid(raw) || !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) || d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		writeProblem(w, 400, "bad_json")
		return false
	}
	return true
}

func (s *Server) artifact(w http.ResponseWriter, r *http.Request) {
	out := w.(*response)
	if !policy.CanInvoke(out.actor, out.tool) {
		writeProblem(w, 403, "forbidden")
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if s.Artifacts == nil || (out.tool == policy.HashArtifact && s.Hash == nil) {
		writeProblem(w, 503, "unavailable")
		return
	}
	var result any
	var err error
	if out.tool == policy.ReadArtifact {
		var data []byte
		data, err = s.Artifacts.Read(r.Context(), req.Path)
		result = struct {
			Bytes []byte `json:"bytes"`
		}{data}
	} else {
		result, err = s.Hash.Run(r.Context(), req.Path)
	}
	if err != nil {
		writeProblem(w, 422, "artifact_error")
		return
	}
	writeJSON(w, 200, result)
}

func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	out := w.(*response)
	if !policy.CanRequestApproval(out.actor, out.tool) {
		writeProblem(w, 403, "forbidden")
		return
	}
	var req struct {
		Tool      policy.Tool            `json:"tool"`
		Arguments tools.MarkReviewedArgs `json:"arguments"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Tool != policy.MarkReviewed {
		writeProblem(w, 422, "invalid_tool")
		return
	}
	if _, err := req.Arguments.Digest(); err != nil {
		writeProblem(w, 422, "invalid_arguments")
		return
	}
	a, err := s.Store.CreateApproval(r.Context(), out.actor, req.Tool, req.Arguments)
	if err != nil {
		approvalError(w, err)
		return
	}
	out.approval = a.ID
	out.outcome = "pending"
	writeJSON(w, 201, a)
}

func approvalError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrIdempotencyConflict):
		writeProblem(w, 409, "idempotency_conflict")
	case errors.Is(err, policy.ErrForbidden):
		writeProblem(w, 403, "forbidden")
	case errors.Is(err, policy.ErrConflict):
		writeProblem(w, 409, "approval_conflict")
	case errors.Is(err, policy.ErrExpired):
		writeProblem(w, 410, "expired")
	case errors.Is(err, policy.ErrMissing):
		writeProblem(w, 404, "approval_not_found")
	default:
		writeProblem(w, 500, "processing_failed")
	}
}

func approvalID(out *response, id string) bool {
	if len(id) != 32 {
		return false
	}
	if _, err := hex.DecodeString(id); err != nil {
		return false
	}
	out.approval = id
	return true
}

func (s *Server) confirm(w http.ResponseWriter, r *http.Request) {
	s.transition(w, r, "confirmed", s.Store.ConfirmApproval)
}
func (s *Server) cancel(w http.ResponseWriter, r *http.Request) {
	s.transition(w, r, "cancelled", s.Store.CancelApproval)
}
func (s *Server) transition(w http.ResponseWriter, r *http.Request, status string, fn func(context.Context, authn.Principal, string) error) {
	out := w.(*response)
	validID := approvalID(out, r.PathValue("id"))
	if !policy.CanConfirm(out.actor) {
		writeProblem(w, 403, "forbidden")
		return
	}
	if !validID {
		writeProblem(w, 404, "approval_not_found")
		return
	}
	if !decodeBody(w, r, &struct{}{}) {
		return
	}
	if err := fn(r.Context(), out.actor, out.approval); err != nil {
		approvalError(w, err)
		return
	}
	out.outcome = status
	writeJSON(w, 200, map[string]string{"status": status})
}

func (s *Server) execute(w http.ResponseWriter, r *http.Request) {
	out := w.(*response)
	if !policy.CanRequestApproval(out.actor, out.tool) {
		writeProblem(w, 403, "forbidden")
		return
	}
	var req struct {
		ID        string                 `json:"approval_id"`
		Arguments tools.MarkReviewedArgs `json:"arguments"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if !approvalID(out, req.ID) {
		writeProblem(w, 403, "forbidden")
		return
	}
	if r.Context().Err() != nil {
		writeProblem(w, 408, "request_canceled")
		return
	}
	if _, err := req.Arguments.Digest(); err != nil {
		writeProblem(w, 422, "invalid_arguments")
		return
	}
	requestID := r.Context().Value(requestIDKey{}).(string)
	key := requestID
	if keys := r.Header.Values("Idempotency-Key"); len(keys) > 0 {
		if len(keys) != 1 || len(keys[0]) == 0 || len(keys[0]) > 128 {
			writeProblem(w, 400, "invalid_idempotency_key")
			return
		}
		key = keys[0]
	}
	result, err := s.Store.MarkReviewed(r.Context(), out.actor, requestID, key, req.ID, req.Arguments)
	if err != nil {
		approvalError(w, err)
		return
	}
	out.outcome = "consumed"
	if result.Replayed {
		out.outcome = "replayed"
		w.Header().Set("Idempotency-Replayed", "true")
	}
	w.Header().Set("Content-Type", jsonType)
	w.WriteHeader(200)
	_, _ = w.Write(result.JSON)
}
