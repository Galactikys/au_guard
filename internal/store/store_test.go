package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"example.org/auguard/internal/authn"
	"example.org/auguard/internal/events"
	"example.org/auguard/internal/policy"
	"example.org/auguard/internal/tools"
)

func openTest(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func count(t *testing.T, s *Store, table string, want int) {
	t.Helper()
	var got int
	if err := s.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table).Scan(&got); err != nil || got != want {
		t.Fatalf("%s: count=%d want=%d err=%v", table, got, want, err)
	}
}

var event = events.Event{ID: "evt-sql-01", Kind: "auth", Severity: 3, Message: "x'); DROP TABLE audit;--"}
var decision = events.Decision{EventID: event.ID, Action: "observe", Reason: "low_severity"}

func TestMigrations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "var", "state?test#1.db")
	plan, err := Plan(t.Context(), path)
	if err != nil || len(plan) != 2 {
		t.Fatal(plan, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("dry-run created file")
	}
	s := openTest(t, path)
	count(t, s, "schema_migrations", 2)
	for _, name := range []string{path, filepath.Dir(path)} {
		info, err := os.Stat(name)
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal(name, err)
		}
	}
	var fk, timeout int
	if err := s.db.QueryRowContext(t.Context(), "PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Fatal(fk, err)
	}
	if err := s.db.QueryRowContext(t.Context(), "PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != 5000 {
		t.Fatal(timeout, err)
	}
	if _, err := s.db.ExecContext(t.Context(), "INSERT INTO decisions VALUES('missing','observe','low_severity','now')"); err == nil {
		t.Fatal("foreign key not enforced")
	}
	s.Close()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	plan, err = Plan(t.Context(), path)
	if err != nil || len(plan) != 0 {
		t.Fatal(plan, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("dry-run modified database")
	}
	count(t, openTest(t, path), "schema_migrations", 2)
	t.Logf("foreign_keys=%d busy_timeout=%d versions=2 dry-run unchanged", fk, timeout)
}

func TestEventRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "var", "state.db")
	s := openTest(t, path)
	ctx := t.Context()
	bad := decision
	bad.Action = "review"
	if s.RecordEvent(ctx, "r1", "op", event, bad) == nil {
		t.Fatal("inconsistent decision")
	}
	if err := s.RecordEvent(ctx, "r1", "op", event, decision); err != nil {
		t.Fatal(err)
	}
	changed := event
	changed.Message = "different"
	if err := s.RecordEvent(ctx, "r2", "op", changed, decision); !errors.Is(err, ErrDuplicateEvent) {
		t.Fatal(err)
	}
	s.Close()
	s = openTest(t, path)
	for _, table := range []string{"events", "decisions", "audit"} {
		count(t, s, table, 1)
	}
	var message, actor, request, action, target, outcome string
	if err := s.db.QueryRowContext(ctx, "SELECT message FROM events WHERE id=?", event.ID).Scan(&message); err != nil || message != event.Message {
		t.Fatal(err)
	}
	if err := s.db.QueryRowContext(ctx, "SELECT actor_id,request_id,action,target_id,outcome FROM audit").Scan(&actor, &request, &action, &target, &outcome); err != nil || actor != "op" || request != "r1" || action != "ingest" || target != event.ID || outcome != "allowed" {
		t.Fatal(err)
	}
	list, err := s.ListDecisions(ctx)
	if err != nil || len(list) != 1 || list[0] != decision {
		t.Fatal(list, err)
	}
	t.Log("SQL payload preserved, events=1 decisions=1 audit=1, restart: observe")
}

func TestRollback(t *testing.T) {
	s := openTest(t, filepath.Join(t.TempDir(), "var", "state.db"))
	ctx := t.Context()
	if _, err := s.db.ExecContext(ctx, "CREATE TRIGGER fail_audit BEFORE INSERT ON audit BEGIN SELECT RAISE(ABORT,'test failure'); END"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordEvent(ctx, "r", "op", event, decision); err == nil {
		t.Fatal("expected audit failure")
	}
	if _, err := s.db.ExecContext(ctx, "DROP TRIGGER fail_audit"); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"events", "decisions", "audit"} {
		count(t, s, table, 0)
	}
	t.Log("fail_audit: events=0 decisions=0 audit=0")
}

var op = authn.Principal{ActorID: "op", Role: authn.Operator}
var admin = authn.Principal{ActorID: "admin", Role: authn.Administrator}
var args = tools.MarkReviewedArgs{EventID: event.ID, ResolutionCode: "investigated"}

func approved(t *testing.T, s *Store) policy.Approval {
	t.Helper()
	a, err := s.CreateApproval(t.Context(), op, policy.MarkReviewed, args)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ConfirmApproval(t.Context(), admin, a.ID); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestApprovalRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "var", "state.db")
	s := openTest(t, path)
	ctx := t.Context()
	if err := s.RecordEvent(ctx, "r1", op.ActorID, event, decision); err != nil {
		t.Fatal(err)
	}
	a := approved(t, s)
	s.Close()
	s = openTest(t, path)
	got, err := s.Approval(ctx, a.ID)
	if err != nil || got.Status != "confirmed" || got.ConfirmerID != admin.ActorID {
		t.Fatal(got, err)
	}
	first, err := s.MarkReviewed(ctx, op, "r2", "key", a.ID, args)
	if err != nil || first.Replayed {
		t.Fatal(first, err)
	}
	s.Close()
	s = openTest(t, path)
	second, err := s.MarkReviewed(ctx, op, "r3", "key", a.ID, args)
	if err != nil || !second.Replayed || !bytes.Equal(first.JSON, second.JSON) {
		t.Fatal(second, err)
	}
	changed := args
	changed.ResolutionCode = "follow_up"
	if _, err := s.MarkReviewed(ctx, op, "r4", "key", a.ID, changed); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatal(err)
	}
	if _, err := s.MarkReviewed(ctx, op, "r5", "new", a.ID, args); !errors.Is(err, policy.ErrConflict) {
		t.Fatal(err)
	}
	count(t, s, "review_actions", 1)
	count(t, s, "audit", 2)
	count(t, s, "idempotency_keys", 1)
	t.Log("restart: confirmed, consumed, replayed=true, reviews=1 audit=2")
}

func TestActionRollback(t *testing.T) {
	s := openTest(t, filepath.Join(t.TempDir(), "var", "state.db"))
	a := approved(t, s)
	req := ActionRequest{op.ActorID, "key", string(a.Tool), a.Digest, a.ID}
	fail := errors.New("apply failed")
	_, err := s.ExecuteAction(t.Context(), req, func(ctx context.Context, tx *sql.Tx) ([]byte, error) {
		if _, err := tx.ExecContext(ctx, "INSERT INTO events(id,kind,severity,message,created_at) VALUES('temp','auth',1,'','now')"); err != nil {
			return nil, err
		}
		return nil, fail
	})
	if !errors.Is(err, fail) {
		t.Fatal(err)
	}
	got, err := s.Approval(t.Context(), a.ID)
	if err != nil || got.Status != "confirmed" {
		t.Fatal(got, err)
	}
	for _, name := range []string{"events", "audit", "idempotency_keys"} {
		count(t, s, name, 0)
	}
}

func TestConcurrentAction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "var", "state.db")
	s := openTest(t, path)
	other := openTest(t, path)
	a := approved(t, s)
	req := ActionRequest{op.ActorID, "key", string(a.Tool), a.Digest, a.ID}
	var calls atomic.Int32
	type outcome struct {
		r   ActionResult
		err error
	}
	done := make(chan outcome, 2)
	for _, db := range []*Store{s, other} {
		go func() {
			result, err := db.ExecuteAction(t.Context(), req, func(context.Context, *sql.Tx) ([]byte, error) {
				calls.Add(1)
				return []byte("{ \"ok\": true }\n"), nil
			})
			done <- outcome{result, err}
		}()
	}
	x, y := <-done, <-done
	if x.err != nil || y.err != nil || x.r.Replayed == y.r.Replayed || !bytes.Equal(x.r.JSON, y.r.JSON) || calls.Load() != 1 {
		t.Fatal(x, y, calls.Load())
	}
	count(t, s, "audit", 1)
	count(t, s, "idempotency_keys", 1)
	t.Log("two connections: apply=1 replay=1 audit=1")
}

func TestExpiryAndBinding(t *testing.T) {
	s := openTest(t, filepath.Join(t.TempDir(), "var", "state.db"))
	now := time.Now()
	s.now = func() time.Time { return now }
	a := approved(t, s)
	ctx := t.Context()
	for _, tc := range []struct {
		p    authn.Principal
		args tools.MarkReviewedArgs
	}{
		{authn.Principal{ActorID: "other", Role: authn.Operator}, args},
		{op, tools.MarkReviewedArgs{EventID: "evt-002", ResolutionCode: "investigated"}},
		{op, tools.MarkReviewedArgs{EventID: event.ID, ResolutionCode: "follow_up"}},
	} {
		if _, err := s.MarkReviewed(ctx, tc.p, "r", "key", a.ID, tc.args); !errors.Is(err, policy.ErrForbidden) {
			t.Fatal(err)
		}
	}
	now = a.ExpiresAt
	if _, err := s.MarkReviewed(ctx, op, "r", "key", a.ID, args); !errors.Is(err, policy.ErrExpired) {
		t.Fatal(err)
	}
	got, err := s.Approval(ctx, a.ID)
	if err != nil || got.Status != "expired" {
		t.Fatal(got, err)
	}
	count(t, s, "review_actions", 0)
}
