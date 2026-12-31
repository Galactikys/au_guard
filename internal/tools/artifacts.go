package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const ArtifactLimit = 64 * 1024

var (
	ErrInvalidArtifact  = errors.New("invalid artifact name")
	ErrArtifactTooLarge = errors.New("artifact exceeds 64 KiB")
	ErrNotRegular       = errors.New("artifact is not a regular file")
)

type ArtifactReader struct {
	root     *os.Root
	maxBytes int64
}

func NewArtifactReader(directory string, maxBytes int64) (*ArtifactReader, error) {
	if maxBytes != ArtifactLimit {
		return nil, errors.New("artifact limit must be 64 KiB")
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, fmt.Errorf("open artifact root: %w", unwrapPath(err))
	}
	return &ArtifactReader{root: root, maxBytes: maxBytes}, nil
}

func (r *ArtifactReader) Close() error {
	return unwrapPath(r.root.Close())
}

// Keep the trusted directory name out of errors returned to callers.
func unwrapPath(err error) error {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	return err
}

func validArtifact(name string) bool {
	if name == "" || len(name) > 256 || filepath.IsAbs(name) || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\\x00") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "." || part == ".." || part == "" {
			return false
		}
	}
	return true
}

func (r *ArtifactReader) Read(ctx context.Context, name string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("read artifact: %w", err)
	}
	if !validArtifact(name) {
		return nil, ErrInvalidArtifact
	}
	f, err := r.root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open artifact: %w", unwrapPath(err))
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat artifact: %w", unwrapPath(err))
	}
	if !info.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	if info.Size() < 0 || info.Size() > r.maxBytes {
		return nil, ErrArtifactTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, r.maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read artifact: %w", unwrapPath(err))
	}
	if int64(len(data)) > r.maxBytes {
		return nil, ErrArtifactTooLarge
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("read artifact: %w", err)
	}
	return data, nil
}

type ReadArtifactTool struct {
	Reader *ArtifactReader
}

func (ReadArtifactTool) Name() string { return "read_artifact" }

func (t ReadArtifactTool) Run(ctx context.Context, input json.RawMessage) (json.RawMessage, error) {
	var request struct {
		Artifact string `json:"artifact"`
	}
	if err := json.Unmarshal(input, &request); err != nil {
		return nil, fmt.Errorf("decode artifact request: %w", err)
	}
	data, err := t.Reader.Read(ctx, request.Artifact)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		Bytes  int    `json:"bytes"`
		SHA256 string `json:"sha256"`
	}{len(data), fmt.Sprintf("%x", sha256.Sum256(data))})
}

var _ Tool = ReadArtifactTool{}
