package authn

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestTokenFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	var out bytes.Buffer
	if err := Init(dir, &out); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "tokens.json")
	records, err := Load(config)
	if err != nil || len(records) != 3 {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "operator.token")
	secret, err := os.ReadFile(path)
	if err != nil || bytes.Contains(out.Bytes(), bytes.TrimSpace(secret)) {
		t.Fatal("invalid output")
	}
	if Init(dir, io.Discard) == nil {
		t.Fatal("duplicate init")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(secret, after) {
		t.Fatal("secret changed")
	}
	if err := os.Chmod(config, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(config); err == nil {
		t.Fatal("permissive config")
	}
	if err := os.Chmod(config, 0600); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{"student-reader", "student-operator"}, {`"reader"`, `"owner"`}, {`"role"`, `"unknown"`}, {path, "relative.token"}, {path, filepath.Join(dir, "reader.token")}} {
		if err := os.WriteFile(config, bytes.Replace(raw, []byte(pair[0]), []byte(pair[1]), 1), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(config); err == nil {
			t.Fatal("invalid configuration accepted")
		}
	}
}

func TestCheckout(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if Init(filepath.Join(root, "private"), io.Discard) == nil {
		t.Fatal("checkout accepted")
	}
}
