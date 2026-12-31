package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"example.org/auguard/internal/events"
)

func TestArtifactReport(t *testing.T) {
	r, dir := fixture(t)
	event := events.Event{ID: "demo_1", Kind: "file", Artifact: "alpha.txt"}
	ctx := context.Background()
	if err := r.WriteReport(ctx, event); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "report.json")
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var report ArtifactReport
	want := ArtifactReport{EventID: event.ID, Artifact: event.Artifact, Bytes: len(alpha), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(alpha))), Status: "ok"}
	if err := json.Unmarshal(old, &report); err != nil || report != want || bytes.Contains(old, []byte("lab06 fixture")) {
		t.Fatal(err, report)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal("invalid report mode", err)
	}
	t.Logf("report.json mode=%04o bytes=%d sha256=%s", info.Mode().Perm(), report.Bytes, report.SHA256)
	failure := errors.New("simulated rename failure")
	err = publishReport(ctx, r.root, "report.json", ArtifactReport{EventID: "new"}, func(temp, name string) error {
		if name != "report.json" {
			t.Fatal(name)
		}
		if _, err := r.root.Stat(temp); err != nil {
			t.Fatal(err)
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, old) {
		t.Fatal("old report changed", err)
	}
	temps, err := filepath.Glob(filepath.Join(dir, ".report-*.tmp"))
	if err != nil || len(temps) != 0 {
		t.Fatal("temporary report remains", err)
	}
	t.Log("rename failure: old report intact, no temporary files")
}

func TestEventReports(t *testing.T) {
	r, dir := fixture(t)
	ctx := context.Background()
	for _, id := range []string{"../bad", "a/b", "", "a.txt"} {
		if err := r.WriteEventReport(ctx, events.Event{ID: id, Kind: "file", Artifact: "alpha.txt"}); !errors.Is(err, events.ErrInvalidEvent) {
			t.Fatal(id, err)
		}
	}
	done := make(chan error, 2)
	for _, id := range []string{"first", "second"} {
		go func() {
			done <- r.WriteEventReport(ctx, events.Event{ID: id, Kind: "file", Artifact: "nested/beta.txt"})
		}()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"first", "second"} {
		data, err := os.ReadFile(filepath.Join(dir, "reports", id+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var report ArtifactReport
		if err := json.Unmarshal(data, &report); err != nil || report.EventID != id || report.Bytes != len(beta) {
			t.Fatal(err, report)
		}
	}
}
