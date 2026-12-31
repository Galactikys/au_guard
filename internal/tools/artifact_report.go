package tools

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"

	"example.org/auguard/internal/events"
)

type ArtifactReport struct {
	EventID  string `json:"event_id"`
	Artifact string `json:"artifact"`
	Bytes    int    `json:"bytes"`
	SHA256   string `json:"sha256"`
	Status   string `json:"status"`
}

func (r *ArtifactReader) WriteReport(ctx context.Context, event events.Event) error {
	return r.writeReport(ctx, event, false)
}

// WriteEventReport publishes a separate report for each validated event ID.
func (r *ArtifactReader) WriteEventReport(ctx context.Context, event events.Event) error {
	return r.writeReport(ctx, event, true)
}

func (r *ArtifactReader) writeReport(ctx context.Context, event events.Event, separate bool) error {
	if err := event.Validate(); err != nil {
		return err
	}
	data, err := r.Read(ctx, event.Artifact)
	if err != nil {
		return err
	}
	report := ArtifactReport{
		EventID: event.ID, Artifact: event.Artifact, Bytes: len(data),
		SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Status: "ok",
	}
	root, name := r.root, "report.json"
	if separate {
		if err := root.Mkdir("reports", 0700); err != nil && !os.IsExist(err) {
			return fmt.Errorf("create reports: %w", unwrapPath(err))
		}
		root, err = root.OpenRoot("reports")
		if err != nil {
			return fmt.Errorf("open reports: %w", unwrapPath(err))
		}
		defer root.Close()
		name = event.ID + ".json"
	}
	return publishReport(ctx, root, name, report, root.Rename)
}

func publishReport(ctx context.Context, root *os.Root, name string, report ArtifactReport, rename func(string, string) error) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	temp := fmt.Sprintf(".report-%x.tmp", nonce)
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("create temporary report: %w", unwrapPath(err))
	}
	published := false
	defer func() {
		if !published {
			_ = root.Remove(temp)
		}
	}()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return fmt.Errorf("write report: %w", unwrapPath(err))
	}
	if closeErr != nil {
		return fmt.Errorf("close report: %w", unwrapPath(closeErr))
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("publish report: %w", err)
	}
	if err := rename(temp, name); err != nil {
		return fmt.Errorf("publish report: %w", unwrapPath(err))
	}
	published = true
	return nil
}
