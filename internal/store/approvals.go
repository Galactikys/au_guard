package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"example.org/auguard/internal/authn"
	"example.org/auguard/internal/policy"
	"example.org/auguard/internal/tools"
)

func (s *Store) CreateApproval(ctx context.Context, p authn.Principal, tool policy.Tool, args tools.MarkReviewedArgs) (policy.Approval, error) {
	if !policy.CanRequestApproval(p, tool) || p.ActorID == "" {
		return policy.Approval{}, policy.ErrForbidden
	}
	digest, err := args.Digest()
	if err != nil {
		return policy.Approval{}, err
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return policy.Approval{}, err
	}
	now := s.now().UTC()
	a := policy.Approval{ID: hex.EncodeToString(raw[:]), ActorID: p.ActorID, Tool: tool, Digest: hex.EncodeToString(digest[:]), ExpiresAt: now.Add(2 * time.Minute), Status: "pending"}
	_, err = s.db.ExecContext(ctx, "INSERT INTO approvals(id,actor_id,tool_name,target_id,args_hash,status,created_at,expires_at) VALUES(?,?,?,?,?,?,?,?)", a.ID, a.ActorID, a.Tool, args.EventID, a.Digest, a.Status, stamp(now), stamp(a.ExpiresAt))
	if err != nil {
		return policy.Approval{}, err
	}
	return a, nil
}

func (s *Store) Approval(ctx context.Context, id string) (policy.Approval, error) {
	var a policy.Approval
	var expires string
	err := s.db.QueryRowContext(ctx, "SELECT id,actor_id,tool_name,args_hash,status,expires_at,coalesce(confirmer_id,'') FROM approvals WHERE id=?", id).Scan(&a.ID, &a.ActorID, &a.Tool, &a.Digest, &a.Status, &expires, &a.ConfirmerID)
	if errors.Is(err, sql.ErrNoRows) {
		return a, policy.ErrMissing
	}
	if err != nil {
		return a, err
	}
	a.ExpiresAt, err = time.Parse(time.RFC3339Nano, expires)
	return a, err
}

func (s *Store) ConfirmApproval(ctx context.Context, p authn.Principal, id string) error {
	return s.transition(ctx, p, id, false)
}
func (s *Store) CancelApproval(ctx context.Context, p authn.Principal, id string) error {
	return s.transition(ctx, p, id, true)
}

func (s *Store) transition(ctx context.Context, p authn.Principal, id string, cancel bool) error {
	if !policy.CanConfirm(p) || p.ActorID == "" {
		return policy.ErrForbidden
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := stamp(s.now())
	var result sql.Result
	if cancel {
		result, err = tx.ExecContext(ctx, "UPDATE approvals SET status='cancelled' WHERE id=? AND status IN ('pending','confirmed') AND expires_at>?", id, now)
	} else {
		result, err = tx.ExecContext(ctx, "UPDATE approvals SET status='confirmed',confirmer_id=?,confirmed_at=? WHERE id=? AND actor_id<>? AND status='pending' AND expires_at>?", p.ActorID, now, id, p.ActorID, now)
	}
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 1 {
		return tx.Commit()
	}
	return classify(ctx, tx, id, now, p.ActorID, !cancel)
}

func classify(ctx context.Context, tx *sql.Tx, id, now, actor string, confirm bool) error {
	var owner, status, expiry string
	err := tx.QueryRowContext(ctx, "SELECT actor_id,status,expires_at FROM approvals WHERE id=?", id).Scan(&owner, &status, &expiry)
	if errors.Is(err, sql.ErrNoRows) {
		return policy.ErrMissing
	}
	if err != nil {
		return err
	}
	if status == "expired" {
		return policy.ErrExpired
	}
	if (status == "pending" || status == "confirmed") && expiry <= now {
		if _, err := tx.ExecContext(ctx, "UPDATE approvals SET status='expired' WHERE id=?", id); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		return policy.ErrExpired
	}
	if confirm && owner == actor {
		return policy.ErrForbidden
	}
	return policy.ErrConflict
}

// ConsumeApproval is part of the caller's transaction, before any review is written.
func (s *Store) ConsumeApproval(ctx context.Context, tx *sql.Tx, req ActionRequest, target string) error {
	now := stamp(s.now())
	result, err := tx.ExecContext(ctx, "UPDATE approvals SET status='consumed',consumed_at=? WHERE id=? AND actor_id=? AND tool_name=? AND target_id=? AND args_hash=? AND status='confirmed' AND expires_at>?", now, req.ApprovalID, req.ActorID, req.Tool, target, req.ArgsHash, now)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 1 {
		return nil
	}
	var actor, tool, storedTarget, hash string
	err = tx.QueryRowContext(ctx, "SELECT actor_id,tool_name,target_id,args_hash FROM approvals WHERE id=?", req.ApprovalID).Scan(&actor, &tool, &storedTarget, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return policy.ErrMissing
	}
	if err != nil {
		return err
	}
	if actor != req.ActorID || tool != req.Tool || storedTarget != target || hash != req.ArgsHash {
		return policy.ErrForbidden
	}
	return classify(ctx, tx, req.ApprovalID, now, req.ActorID, false)
}
