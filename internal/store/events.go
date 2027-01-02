package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"example.org/auguard/internal/events"
	"example.org/auguard/internal/pipeline"
	"github.com/mattn/go-sqlite3"
)

var ErrDuplicateEvent = errors.New("duplicate event")

func audit(ctx context.Context, tx *sql.Tx, requestID, actor, action, target, hash, now string) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO audit(request_id,actor_id,action,target_id,outcome,details_hash,created_at) VALUES(?,?,?,?,?,?,?)", requestID, actor, action, target, "allowed", hash, now)
	if err != nil {
		return fmt.Errorf("insert audit: %w", err)
	}
	return nil
}

func (s *Store) RecordEvent(ctx context.Context, requestID, actorID string, ev events.Event, d events.Decision) error {
	if err := ev.Validate(); err != nil {
		return err
	}
	expected, err := (pipeline.RuleHandler{}).Handle(ctx, ev)
	if err != nil {
		return err
	}
	if expected != d {
		return errors.New("inconsistent decision")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := stamp(s.now())
	_, err = tx.ExecContext(ctx, "INSERT INTO events(id,kind,severity,message,artifact,created_at) VALUES(?,?,?,?,?,?)", ev.ID, ev.Kind, ev.Severity, ev.Message, ev.Artifact, now)
	if err != nil {
		var se sqlite3.Error
		if errors.As(err, &se) && se.ExtendedCode == sqlite3.ErrConstraintPrimaryKey {
			return ErrDuplicateEvent
		}
		return fmt.Errorf("insert event: %w", err)
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO decisions(event_id,action,reason,created_at) VALUES(?,?,?,?)", d.EventID, d.Action, d.Reason, now); err != nil {
		return fmt.Errorf("insert decision: %w", err)
	}
	if err := audit(ctx, tx, requestID, actorID, "ingest", ev.ID, "", now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ListDecisions(ctx context.Context) ([]events.Decision, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT event_id,action,reason FROM decisions ORDER BY created_at,event_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []events.Decision
	for rows.Next() {
		var d events.Decision
		if err := rows.Scan(&d.EventID, &d.Action, &d.Reason); err != nil {
			return nil, err
		}
		result = append(result, d)
	}
	return result, rows.Err()
}
