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
	"strings"
	"syscall"
	"testing"
	"time"
)

const alpha = "lab06 fixture alpha\n"
const beta = "lab06 fixture beta\n"

func fixture(t *testing.T) (*ArtifactReader, string) {
	t.Helper()
	parent := t.TempDir()
	dir := filepath.Join(parent, "root")
	if err := os.MkdirAll(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"alpha.txt": alpha, "nested/beta.txt": beta, "../outside.txt": "outside fixture only",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	reader, err := NewArtifactReader(dir, ArtifactLimit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reader.Close(); err != nil {
			t.Error(err)
		}
	})
	return reader, dir
}

func TestArtifactRoot(t *testing.T) {
	dir := t.TempDir()
	for _, limit := range []int64{0, ArtifactLimit - 1, ArtifactLimit + 1} {
		if r, err := NewArtifactReader(dir, limit); err == nil {
			r.Close()
			t.Fatalf("accepted limit %d", limit)
		}
	}
	if _, err := NewArtifactReader(filepath.Join(dir, "missing"), ArtifactLimit); !errors.Is(err, os.ErrNotExist) || strings.Contains(err.Error(), dir) {
		t.Fatal(err)
	}
}

func TestReadArtifact(t *testing.T) {
	r, dir := fixture(t)
	ctx := context.Background()
	for name, want := range map[string]string{"alpha.txt": alpha, "nested/beta.txt": beta} {
		got, err := r.Read(ctx, name)
		if err != nil || string(got) != want {
			t.Fatal(name, err)
		}
	}
	if _, err := r.Read(ctx, "missing.txt"); !errors.Is(err, os.ErrNotExist) || strings.Contains(err.Error(), dir) {
		t.Fatal(err)
	}
	if _, err := r.Read(ctx, "nested"); !errors.Is(err, ErrNotRegular) {
		t.Fatal(err)
	}
	for _, name := range []string{"", "../outside.txt", filepath.Join(filepath.Dir(dir), "outside.txt"), "nested/../../outside.txt", "nested/./beta.txt", ".", "..", "a\\b", "a\x00b", strings.Repeat("я", 129)} {
		if _, err := r.Read(ctx, name); !errors.Is(err, ErrInvalidArtifact) {
			t.Fatalf("name %q: %v", name, err)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := r.Read(canceled, "alpha.txt"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestArtifactSymlinks(t *testing.T) {
	r, dir := fixture(t)
	for link, target := range map[string]string{"inside-link.txt": "alpha.txt", "escape-link.txt": "../outside.txt"} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
	}
	data, err := r.Read(context.Background(), "inside-link.txt")
	if err != nil || string(data) != alpha {
		t.Fatal(err)
	}
	data, err = r.Read(context.Background(), "escape-link.txt")
	if err == nil || data != nil || strings.Contains(err.Error(), dir) {
		t.Fatal("external symlink was accepted or leaked its root")
	}
	t.Logf("inside-link.txt accepted, escape-link.txt refused: %v", err)
}

func TestArtifactFIFO(t *testing.T) {
	r, dir := fixture(t)
	if err := syscall.Mkfifo(filepath.Join(dir, "fifo"), 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := r.Read(context.Background(), "fifo")
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrNotRegular) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("FIFO blocked without a writer")
	}
}

func TestArtifactSize(t *testing.T) {
	r, dir := fixture(t)
	for _, size := range []int{ArtifactLimit, ArtifactLimit + 1} {
		input := bytes.Repeat([]byte("x"), size)
		if err := os.WriteFile(filepath.Join(dir, "size.txt"), input, 0600); err != nil {
			t.Fatal(err)
		}
		got, err := r.Read(context.Background(), "size.txt")
		if size == ArtifactLimit && (err != nil || !bytes.Equal(input, got)) {
			t.Fatal(err, len(got))
		}
		if size > ArtifactLimit && (!errors.Is(err, ErrArtifactTooLarge) || got != nil) {
			t.Fatal(err, len(got))
		}
		t.Logf("size=%d returned=%d err=%v", size, len(got), err)
	}
}

func TestReadArtifactTool(t *testing.T) {
	r, dir := fixture(t)
	tool := ReadArtifactTool{Reader: r}
	got, err := tool.Run(context.Background(), json.RawMessage(`{"artifact":"alpha.txt"}`))
	want := fmt.Sprintf(`{"bytes":%d,"sha256":"%x"}`, len(alpha), sha256.Sum256([]byte(alpha)))
	if err != nil || tool.Name() != "read_artifact" || string(got) != want {
		t.Fatal(err, string(got))
	}
	data, err := os.ReadFile(filepath.Join(dir, "alpha.txt"))
	if err != nil || string(data) != alpha {
		t.Fatal("artifact changed")
	}
}

func ExampleReadArtifactTool() {
	r, err := NewArtifactReader("../../testdata/artifacts", ArtifactLimit)
	if err != nil {
		panic(err)
	}
	defer r.Close()
	result, err := (ReadArtifactTool{Reader: r}).Run(context.Background(), json.RawMessage(`{"artifact":"alpha.txt"}`))
	if err != nil {
		panic(err)
	}
	fmt.Println(string(result))
	// Output: {"bytes":20,"sha256":"a5063a52898ce0d67a3ebed2dc17398783a76f42143c68a0466c22ef1c3c258b"}
}
