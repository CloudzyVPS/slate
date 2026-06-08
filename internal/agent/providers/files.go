package providers

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"slate/internal/config"
)

// Files is a docroot-scoped file manager. Every operation resolves the target
// path inside the site's document root and refuses any path that escapes it.
type Files struct{ dev bool }

// NewFiles builds the Files provider.
func NewFiles(cfg config.Config) *Files { return &Files{dev: cfg.Dev} }

// FileEntry is a single directory entry.
type FileEntry struct {
	Name  string `json:"name"`
	IsDir bool   `json:"isDir"`
	Size  int64  `json:"size"`
}

const maxEditBytes = 1 << 20 // 1 MiB

// safePath joins rel under root and guarantees the result stays within root.
func safePath(root, rel string) (string, error) {
	clean := filepath.Clean("/" + strings.TrimSpace(rel))
	full := filepath.Join(root, clean)
	if full != root && !strings.HasPrefix(full, root+string(os.PathSeparator)) {
		return "", fmt.Errorf("invalid path")
	}
	return full, nil
}

// List returns the entries in root/rel (directories first, then alphabetical).
func (f *Files) List(root, rel string) ([]FileEntry, error) {
	full, err := safePath(root, rel)
	if err != nil {
		return nil, err
	}
	ents, err := os.ReadDir(full)
	if err != nil {
		return nil, err
	}
	out := make([]FileEntry, 0, len(ents))
	for _, e := range ents {
		var size int64
		if info, err := e.Info(); err == nil {
			size = info.Size()
		}
		out = append(out, FileEntry{Name: e.Name(), IsDir: e.IsDir(), Size: size})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// Read returns a text file's contents (rejecting files that are too large).
func (f *Files) Read(root, rel string) (string, error) {
	full, err := safePath(root, rel)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("is a directory")
	}
	if info.Size() > maxEditBytes {
		return "", fmt.Errorf("file is too large to edit (>1 MiB)")
	}
	b, err := os.ReadFile(full)
	return string(b), err
}

// Write saves text content to a file and chowns it to the site user.
func (f *Files) Write(root, rel, content, owner string) error {
	full, err := safePath(root, rel)
	if err != nil {
		return err
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		return err
	}
	f.chown(full, owner)
	return nil
}

// Upload writes base64-encoded bytes to a file (used for binary uploads).
func (f *Files) Upload(root, rel, contentB64, owner string) error {
	data, err := base64.StdEncoding.DecodeString(contentB64)
	if err != nil {
		return fmt.Errorf("bad upload encoding")
	}
	full, err := safePath(root, rel)
	if err != nil {
		return err
	}
	if err := os.WriteFile(full, data, 0o644); err != nil {
		return err
	}
	f.chown(full, owner)
	return nil
}

// Mkdir creates a directory.
func (f *Files) Mkdir(root, rel, owner string) error {
	full, err := safePath(root, rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(full, 0o755); err != nil {
		return err
	}
	f.chown(full, owner)
	return nil
}

// Delete removes a file or directory (never the docroot itself).
func (f *Files) Delete(root, rel string) error {
	full, err := safePath(root, rel)
	if err != nil {
		return err
	}
	if full == root {
		return fmt.Errorf("refusing to delete the document root")
	}
	return os.RemoveAll(full)
}

func (f *Files) chown(path, owner string) {
	if f.dev || owner == "" {
		return
	}
	_ = exec.Command("chown", owner+":"+owner, path).Run()
}
