package policy

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"example.org/auguard/internal/authn"
	"example.org/auguard/internal/tools"
)

var (
	ErrForbidden = errors.New("forbidden")
	ErrConflict  = errors.New("approval_conflict")
	ErrExpired   = errors.New("expired")
	ErrMissing   = errors.New("approval_not_found")
)

type Approval struct {
	ID          string    `json:"id"`
	ActorID     string    `json:"actor_id"`
	Tool        Tool      `json:"tool"`
	Digest      string    `json:"digest"`
	ExpiresAt   time.Time `json:"expires_at"`
	Status      string    `json:"status"`
	ConfirmerID string    `json:"confirmer_id,omitempty"`
}

type Review struct {
	EventID        string `json:"event_id"`
	ActorID        string `json:"actor_id"`
	ResolutionCode string `json:"resolution_code"`
	ApprovalID     string `json:"approval_id"`
}

type Store struct {
	mu        sync.Mutex
	now       func() time.Time
	approvals map[string]*Approval
	reviews   []Review
}

func NewStore() *Store {
	return &Store{now: time.Now, approvals: make(map[string]*Approval)}
}

func (s *Store) Create(p authn.Principal, tool Tool, args tools.MarkReviewedArgs) (Approval, error) {
	if !CanRequestApproval(p, tool) || p.ActorID == "" {
		return Approval{}, ErrForbidden
	}
	digest, err := args.Digest()
	if err != nil {
		return Approval{}, err
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return Approval{}, err
	}
	id := hex.EncodeToString(raw[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.approvals[id]; exists {
		return Approval{}, ErrConflict
	}
	a := Approval{ID: id, ActorID: p.ActorID, Tool: tool, Digest: hex.EncodeToString(digest[:]), ExpiresAt: s.now().UTC().Add(2 * time.Minute), Status: "pending"}
	s.approvals[id] = &a
	return a, nil
}

// lookup is called with mu held. Terminal states never become active again.
func (s *Store) lookup(id string) (*Approval, error) {
	a := s.approvals[id]
	if a == nil {
		return nil, ErrMissing
	}
	if (a.Status == "pending" || a.Status == "confirmed") && !s.now().Before(a.ExpiresAt) {
		a.Status = "expired"
	}
	if a.Status == "expired" {
		return nil, ErrExpired
	}
	return a, nil
}

func (s *Store) Confirm(p authn.Principal, id string) error {
	if !CanConfirm(p) || p.ActorID == "" {
		return ErrForbidden
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.lookup(id)
	if err != nil {
		return err
	}
	if a.ActorID == p.ActorID {
		return ErrForbidden
	}
	if a.Status != "pending" {
		return ErrConflict
	}
	a.Status = "confirmed"
	a.ConfirmerID = p.ActorID
	return nil
}

func (s *Store) Cancel(p authn.Principal, id string) error {
	if !CanConfirm(p) {
		return ErrForbidden
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.lookup(id)
	if err != nil {
		return err
	}
	if a.Status != "pending" && a.Status != "confirmed" {
		return ErrConflict
	}
	a.Status = "cancelled"
	return nil
}

func (s *Store) Execute(p authn.Principal, id string, tool Tool, args tools.MarkReviewedArgs) error {
	if !CanRequestApproval(p, tool) || id == "" {
		return ErrForbidden
	}
	digest, err := args.Digest()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.lookup(id)
	if err != nil {
		return err
	}
	if a.ActorID != p.ActorID || a.Tool != tool || a.Digest != hex.EncodeToString(digest[:]) {
		return ErrForbidden
	}
	if a.Status != "confirmed" {
		return ErrConflict
	}
	s.reviews = append(s.reviews, Review{args.EventID, p.ActorID, args.ResolutionCode, id})
	a.Status = "consumed"
	return nil
}
