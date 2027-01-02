package policy

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"example.org/auguard/internal/authn"
	"example.org/auguard/internal/tools"
)

func TestPolicy(t *testing.T) {
	for _, tc := range []struct {
		role                         authn.Role
		read, hash, request, confirm bool
	}{
		{authn.Reader, true, false, false, false},
		{authn.Operator, true, true, true, false},
		{authn.Administrator, true, true, false, true},
		{"owner", false, false, false, false},
	} {
		p := authn.Principal{ActorID: "a", Role: tc.role}
		for _, tool := range []Tool{ReadArtifact, HashArtifact, MarkReviewed, "unknown"} {
			allow := tool == ReadArtifact && tc.read || tool == HashArtifact && tc.hash
			if CanInvoke(p, tool) != allow || CanRequestApproval(p, tool) != (tool == MarkReviewed && tc.request) {
				t.Fatal(tc.role, tool)
			}
		}
		if CanConfirm(p) != tc.confirm || CanIngest(p) != tc.hash {
			t.Fatal(tc.role)
		}
	}
}

func TestApprovalBindings(t *testing.T) {
	op := authn.Principal{ActorID: "op", Role: authn.Operator}
	admin := authn.Principal{ActorID: "admin", Role: authn.Administrator}
	args := tools.MarkReviewedArgs{EventID: "evt-007", ResolutionCode: "investigated"}
	s := NewStore()
	now := time.Now()
	s.now = func() time.Time { return now }
	a, err := s.Create(op, MarkReviewed, args)
	if err != nil || !a.ExpiresAt.Equal(now.Add(2*time.Minute)) {
		t.Fatal(err)
	}
	if !errors.Is(s.Execute(op, a.ID, MarkReviewed, args), ErrConflict) {
		t.Fatal("pending")
	}
	if !errors.Is(s.Confirm(authn.Principal{ActorID: op.ActorID, Role: authn.Administrator}, a.ID), ErrForbidden) {
		t.Fatal("self approval")
	}
	if err := s.Confirm(admin, a.ID); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.Confirm(admin, a.ID), ErrConflict) {
		t.Fatal("repeat confirmation")
	}
	for _, tc := range []struct {
		name  string
		actor authn.Principal
		tool  Tool
		args  tools.MarkReviewedArgs
	}{
		{"actor", authn.Principal{ActorID: "other", Role: authn.Operator}, MarkReviewed, args},
		{"tool", op, HashArtifact, args},
		{"event", op, MarkReviewed, tools.MarkReviewedArgs{EventID: "evt-008", ResolutionCode: "investigated"}},
		{"resolution", op, MarkReviewed, tools.MarkReviewedArgs{EventID: "evt-007", ResolutionCode: "follow_up"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !errors.Is(s.Execute(tc.actor, a.ID, tc.tool, tc.args), ErrForbidden) {
				t.Fatal("binding accepted")
			}
		})
	}
	if len(s.reviews) != 0 {
		t.Fatal("unexpected review")
	}
	now = a.ExpiresAt
	if !errors.Is(s.Execute(op, a.ID, MarkReviewed, args), ErrExpired) || !errors.Is(s.Confirm(admin, a.ID), ErrExpired) {
		t.Fatal("expired")
	}
	if s.approvals[a.ID].Status != "expired" {
		t.Fatal("wrong state")
	}
	pending, err := s.Create(op, MarkReviewed, args)
	if err != nil {
		t.Fatal(err)
	}
	now = pending.ExpiresAt.Add(time.Second)
	if !errors.Is(s.Confirm(admin, pending.ID), ErrExpired) {
		t.Fatal("expired pending")
	}
	if !errors.Is(s.Confirm(admin, pending.ID), ErrExpired) {
		t.Fatal("revived")
	}
	b, err := s.Create(op, MarkReviewed, args)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Confirm(admin, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Cancel(admin, b.ID); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.Execute(op, b.ID, MarkReviewed, args), ErrConflict) {
		t.Fatal("cancelled")
	}
}

func TestCanonical(t *testing.T) {
	var a, b tools.MarkReviewedArgs
	if json.Unmarshal([]byte(`{"event_id":"evt-007","resolution_code":"investigated"}`), &a) != nil || json.Unmarshal([]byte(`{"resolution_code":"investigated","event_id":"evt-007"}`), &b) != nil {
		t.Fatal("decode")
	}
	x, err := a.Digest()
	y, err2 := b.Digest()
	if err != nil || err2 != nil || x != y {
		t.Fatal("digest")
	}
}

func TestConcurrentConsume(t *testing.T) {
	s := NewStore()
	p := authn.Principal{ActorID: "op", Role: authn.Operator}
	args := tools.MarkReviewedArgs{EventID: "evt-007", ResolutionCode: "investigated"}
	a, err := s.Create(p, MarkReviewed, args)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Confirm(authn.Principal{ActorID: "admin", Role: authn.Administrator}, a.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- s.Execute(p, a.ID, MarkReviewed, args) }()
	}
	x, y := <-done, <-done
	if !((x == nil && errors.Is(y, ErrConflict)) || (y == nil && errors.Is(x, ErrConflict))) || len(s.reviews) != 1 || s.reviews[0] != (Review{"evt-007", "op", "investigated", a.ID}) {
		t.Fatal(x, y)
	}
	t.Log("one success, one conflict, one review")
}
