package authn

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type entry struct {
	ActorID string `json:"actor_id"`
	Role    Role   `json:"role"`
	File    string `json:"token_file"`
}
type manifest struct {
	Tokens []entry `json:"tokens"`
}

var invalid = errors.New("invalid token configuration")

func validToken(token string) bool {
	if len(token) != 43 {
		return false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(token)
	return err == nil && len(b) == 32
}

func outsideCheckout(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return invalid
	}
	for dir := path; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return invalid
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if dir == filepath.Dir(dir) {
			return nil
		}
	}
}

func readPrivate(path string) ([]byte, error) {
	if !filepath.IsAbs(path) {
		return nil, invalid
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != path || outsideCheckout(filepath.Dir(path)) != nil {
		return nil, invalid
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, invalid
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 65536 {
		return nil, invalid
	}
	data, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil || len(data) > 65536 {
		return nil, invalid
	}
	return data, nil
}

func Load(path string) ([]TokenRecord, error) {
	data, err := readPrivate(path)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var cfg manifest
	if d.Decode(&cfg) != nil || d.Decode(new(any)) != io.EOF || len(cfg.Tokens) == 0 {
		return nil, invalid
	}
	actors := map[string]bool{}
	seen := map[[32]byte]bool{}
	records := make([]TokenRecord, 0, len(cfg.Tokens))
	for _, e := range cfg.Tokens {
		if e.ActorID == "" || len(e.ActorID) > 64 || strings.Trim(e.ActorID, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") != "" || actors[e.ActorID] {
			return nil, invalid
		}
		switch e.Role {
		case Reader, Operator, Administrator:
		default:
			return nil, invalid
		}
		raw, err := readPrivate(e.File)
		token := strings.TrimSuffix(string(raw), "\n")
		if err != nil || !validToken(token) {
			return nil, invalid
		}
		sum := sha256.Sum256([]byte(token))
		if seen[sum] {
			return nil, invalid
		}
		seen[sum] = true
		actors[e.ActorID] = true
		records = append(records, TokenRecord{e.ActorID, e.Role, sum})
	}
	return records, nil
}

func createPrivate(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

func Init(dir string, out io.Writer) error {
	dir, err := filepath.Abs(dir)
	if err != nil || outsideCheckout(dir) != nil {
		return invalid
	}
	parent := dir
	for {
		if _, err := os.Lstat(parent); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		parent = filepath.Dir(parent)
	}
	realParent, err := filepath.EvalSymlinks(parent)
	if err != nil || realParent != parent {
		return invalid
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || real != dir {
		return invalid
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0700 {
		return invalid
	}
	cfg := manifest{Tokens: []entry{
		{"student-reader", Reader, filepath.Join(dir, "reader.token")},
		{"student-operator", Operator, filepath.Join(dir, "operator.token")},
		{"course-admin", Administrator, filepath.Join(dir, "admin.token")},
	}}
	var created []string
	success := false
	defer func() {
		if !success {
			for _, name := range created {
				os.Remove(name)
			}
		}
	}()
	for _, e := range cfg.Tokens {
		var data [32]byte
		if _, err := rand.Read(data[:]); err != nil {
			return err
		}
		if err := createPrivate(e.File, []byte(base64.RawURLEncoding.EncodeToString(data[:])+"\n")); err != nil {
			return err
		}
		created = append(created, e.File)
	}
	path := filepath.Join(dir, "tokens.json")
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := createPrivate(path, append(data, '\n')); err != nil {
		return err
	}
	success = true
	for _, e := range cfg.Tokens {
		fmt.Fprintln(out, e.ActorID, e.File)
	}
	fmt.Fprintln(out, path)
	return nil
}
