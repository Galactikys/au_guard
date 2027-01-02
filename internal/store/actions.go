package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"example.org/auguard/internal/authn"
	"example.org/auguard/internal/policy"
	"example.org/auguard/internal/tools"
	"github.com/mattn/go-sqlite3"
)

type ActionRequest struct {
	ActorID, Key, Tool, ArgsHash, ApprovalID string
}
type ActionResult struct {
	JSON     []byte
	Replayed bool
}

var ErrIdempotencyConflict = errors.New("idempotency conflict")

func replay(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, req ActionRequest) (ActionResult, error) {
	var tool, hash string
	var data []byte
	err := q.QueryRowContext(ctx, "SELECT tool_name,args_hash,result_json FROM idempotency_keys WHERE actor_id=? AND key=?", req.ActorID, req.Key).Scan(&tool, &hash, &data)
	if err != nil {
		return ActionResult{}, err
	}
	if tool != req.Tool || hash != req.ArgsHash {
		return ActionResult{}, ErrIdempotencyConflict
	}
	return ActionResult{JSON: data, Replayed: true}, nil
}

func (s *Store) ExecuteAction(ctx context.Context, req ActionRequest, apply func(context.Context, *sql.Tx) ([]byte, error)) (ActionResult, error) {
	return s.execute(ctx, req, "", req.Key, apply)
}

func (s *Store) execute(ctx context.Context, req ActionRequest, target, requestID string, apply func(context.Context, *sql.Tx) ([]byte, error)) (ActionResult, error) {
	if req.ActorID == "" || req.Key == "" || req.ApprovalID == "" || apply == nil {
		return ActionResult{}, policy.ErrForbidden
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ActionResult{}, err
	}
	defer tx.Rollback()
	cached, err := replay(ctx, tx, req)
	if !errors.Is(err, sql.ErrNoRows) {
		return cached, err
	}
	if target == "" {
		err = tx.QueryRowContext(ctx, "SELECT target_id FROM approvals WHERE id=?", req.ApprovalID).Scan(&target)
		if errors.Is(err, sql.ErrNoRows) {
			return ActionResult{}, policy.ErrMissing
		}
		if err != nil {
			return ActionResult{}, err
		}
	}
	if err := s.ConsumeApproval(ctx, tx, req, target); err != nil {
		return ActionResult{}, err
	}
	data, err := apply(ctx, tx)
	if err != nil {
		return ActionResult{}, fmt.Errorf("apply action: %w", err)
	}
	if !json.Valid(data) {
		return ActionResult{}, errors.New("invalid action result")
	}
	now := stamp(s.now())
	if err := audit(ctx, tx, requestID, req.ActorID, req.Tool, target, req.ArgsHash, now); err != nil {
		return ActionResult{}, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO idempotency_keys(actor_id,key,tool_name,args_hash,state,result_json,created_at) VALUES(?,?,?,?,'complete',?,?)", req.ActorID, req.Key, req.Tool, req.ArgsHash, string(data), now)
	if err != nil {
		var se sqlite3.Error
		if errors.As(err, &se) && (se.ExtendedCode == sqlite3.ErrConstraintPrimaryKey || se.ExtendedCode == sqlite3.ErrConstraintUnique) {
			if err := tx.Rollback(); err != nil {
				return ActionResult{}, err
			}
			return replay(ctx, s.db, req)
		}
		return ActionResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return ActionResult{}, err
	}
	return ActionResult{JSON: data}, nil
}

func (s *Store) MarkReviewed(ctx context.Context, p authn.Principal, requestID, key, id string, args tools.MarkReviewedArgs) (ActionResult, error) {
	if !policy.CanRequestApproval(p, policy.MarkReviewed) {
		return ActionResult{}, policy.ErrForbidden
	}
	digest, err := args.Digest()
	if err != nil {
		return ActionResult{}, err
	}
	req := ActionRequest{ActorID: p.ActorID, Key: key, Tool: string(policy.MarkReviewed), ArgsHash: hex.EncodeToString(digest[:]), ApprovalID: id}
	return s.execute(ctx, req, args.EventID, requestID, func(ctx context.Context, tx *sql.Tx) ([]byte, error) {
		_, err := tx.ExecContext(ctx, "INSERT INTO review_actions(approval_id,event_id,actor_id,resolution_code,created_at) VALUES(?,?,?,?,?)", id, args.EventID, p.ActorID, args.ResolutionCode, stamp(s.now()))
		if err != nil {
			return nil, err
		}
		return []byte("{\"status\":\"consumed\"}\n"), nil
	})
}
