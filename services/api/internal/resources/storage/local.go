package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Storage stores opaque server-generated resource keys.
type Storage interface {
	Put(ctx context.Context, key string, src io.Reader, maxBytes int64) error
	Open(key string) (io.ReadCloser, error)
	Delete(key string) error
}

type Local struct {
	root      string
	maxBytes  int64
	usedBytes int64
	reserved  int64
	mu        sync.Mutex
}

// Usage is an atomic local-storage capacity snapshot for operational logging.
type Usage struct {
	UsedBytes     int64
	ReservedBytes int64
	MaxBytes      int64
}

func (s *Local) UsageSnapshot() Usage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Usage{UsedBytes: s.usedBytes, ReservedBytes: s.reserved, MaxBytes: s.maxBytes}
}

// NewLocal opens or creates root with owner-only permissions. The root must not
// be a symlink and should be configured outside the web root.
func NewLocal(root string) (*Local, error) {
	return NewLocalWithQuota(root, 0)
}

// NewLocalWithQuota configures an aggregate durable-object quota; maxBytes=0
// preserves the unlimited behavior for direct library/test construction.
func NewLocalWithQuota(root string, maxBytes int64) (*Local, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("storage root is required")
	}
	if maxBytes < 0 {
		return nil, errors.New("storage quota must not be negative")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(abs, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, errors.New("storage root must be a real directory")
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	if filepath.Clean(real) != filepath.Clean(abs) {
		return nil, errors.New("storage root path traverses a symlink")
	}
	if err := os.Chmod(abs, 0700); err != nil {
		return nil, err
	}
	store := &Local{root: abs, maxBytes: maxBytes}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		path := filepath.Join(abs, entry.Name())
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			if strings.HasPrefix(entry.Name(), ".resource-") && strings.HasSuffix(entry.Name(), "tmp") && info.Mode()&os.ModeSymlink == 0 {
				if err := os.Remove(path); err != nil {
					return nil, err
				}
				continue
			}
			return nil, errors.New("storage root must contain only regular object files")
		}
		store.usedBytes += info.Size()
	}
	if maxBytes > 0 && store.usedBytes > maxBytes {
		return nil, fmt.Errorf("existing storage usage %d exceeds configured quota %d", store.usedBytes, maxBytes)
	}
	return store, nil
}

func validKey(key string) bool {
	if key == "" || key == "." || key == ".." || filepath.IsAbs(key) || strings.ContainsAny(key, `/\\`) || filepath.VolumeName(key) != "" {
		return false
	}
	if filepath.Base(key) != key || strings.TrimRight(key, ". ") != key {
		return false
	}
	for _, r := range key {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	stem := strings.ToUpper(strings.SplitN(key, ".", 2)[0])
	if stem == "CON" || stem == "PRN" || stem == "AUX" || stem == "NUL" {
		return false
	}
	if len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '1' && stem[3] <= '9' {
		return false
	}
	return true
}
func (s *Local) path(key string) (string, error) {
	if !validKey(key) {
		return "", fmt.Errorf("invalid storage key")
	}
	return filepath.Join(s.root, key), nil
}

func (s *Local) Put(ctx context.Context, key string, src io.Reader, maxBytes int64) error {
	if maxBytes < 0 {
		return errors.New("maxBytes must not be negative")
	}
	if src == nil {
		return errors.New("source reader is required")
	}
	dst, err := s.path(key)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Do not replace a symlink or non-regular destination.
	if info, e := os.Lstat(dst); e == nil && (!info.Mode().IsRegular()) {
		return errors.New("storage destination is not a regular file")
	} else if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	tmp, err := os.CreateTemp(s.root, ".resource-*tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	quotaWriter := &quotaWriter{store: s, dst: tmp}
	committed := false
	defer func() {
		if !committed {
			quotaWriter.rollback()
		}
	}()
	n, err := copyBounded(ctx, quotaWriter, src, maxBytes)
	if err != nil {
		tmp.Close()
		return err
	}
	if n > maxBytes {
		tmp.Close()
		return fmt.Errorf("resource exceeds maximum size of %d bytes", maxBytes)
	}
	if err := ctx.Err(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	quotaWriter.commit()
	committed = true
	return nil
}

func copyBounded(ctx context.Context, dst io.Writer, src io.Reader, max int64) (int64, error) {
	var n int64
	buf := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		limit := int64(len(buf))
		if remain := max - n + 1; remain < limit {
			limit = remain
		}
		if limit <= 0 {
			return n, nil
		}
		nr, er := src.Read(buf[:limit])
		if nr > 0 {
			nw, ew := dst.Write(buf[:nr])
			n += int64(nw)
			if ew != nil {
				return n, ew
			}
			if nw != nr {
				return n, io.ErrShortWrite
			}
		}
		if n > max {
			return n, nil
		}
		if er == io.EOF {
			return n, nil
		}
		if er != nil {
			return n, er
		}
		if nr == 0 {
			return n, io.ErrNoProgress
		}
	}
}

func (s *Local) Open(key string) (io.ReadCloser, error) {
	p, err := s.path(key)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("storage object is not a regular file")
	}
	return os.Open(p)
}
func (s *Local) Delete(key string) error {
	p, err := s.path(key)
	if err != nil {
		return err
	}
	info, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("storage object is not a regular file")
	}
	if err := os.Remove(p); err != nil {
		return err
	}
	s.mu.Lock()
	s.usedBytes -= info.Size()
	if s.usedBytes < 0 {
		s.usedBytes = 0
	}
	s.mu.Unlock()
	return nil
}

type quotaWriter struct {
	store    *Local
	dst      *os.File
	reserved int64
}

func (w *quotaWriter) Write(p []byte) (int, error) {
	w.store.mu.Lock()
	if w.store.maxBytes > 0 && w.store.usedBytes+w.store.reserved+int64(len(p)) > w.store.maxBytes {
		w.store.mu.Unlock()
		return 0, errors.New("storage quota exceeded")
	}
	w.store.reserved += int64(len(p))
	w.reserved += int64(len(p))
	w.store.mu.Unlock()
	n, err := w.dst.Write(p)
	if n < len(p) {
		w.release(int64(len(p) - n))
	}
	return n, err
}

func (w *quotaWriter) release(n int64) {
	if n <= 0 {
		return
	}
	w.store.mu.Lock()
	w.store.reserved -= n
	w.reserved -= n
	w.store.mu.Unlock()
}

func (w *quotaWriter) rollback() { w.release(w.reserved) }

func (w *quotaWriter) commit() {
	w.store.mu.Lock()
	w.store.reserved -= w.reserved
	w.store.usedBytes += w.reserved
	w.reserved = 0
	w.store.mu.Unlock()
}
