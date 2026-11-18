package storage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPutOpenDelete(t *testing.T) {
	s, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(context.Background(), "asset-1", strings.NewReader("payload"), 7); err != nil {
		t.Fatal(err)
	}
	r, err := s.Open("asset-1")
	if err != nil {
		t.Fatal(err)
	}

	got, err := io.ReadAll(r)
	if err != nil || string(got) != "payload" {
		t.Fatalf("read = %q, %v", got, err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("asset-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open("asset-1"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Open after delete = %v", err)
	}
}
func TestPutRejectsOversizeAndCleansTemp(t *testing.T) {
	root := t.TempDir()
	s, _ := NewLocal(root)
	if err := s.Put(context.Background(), "asset", strings.NewReader("1234"), 3); err == nil {
		t.Fatal("expected oversize error")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("left files: %v", entries)
	}
}
func TestKeysRejectPaths(t *testing.T) {
	s, _ := NewLocal(t.TempDir())
	for _, key := range []string{"../x", `..\x`, "/x", `C:\x`, "a/b", `a\b`, "..", ".", "asset:stream", "asset.", "asset ", "asset\x00", "CON", "NUL", "COM1"} {
		if err := s.Put(context.Background(), key, strings.NewReader("x"), 1); err == nil {
			t.Errorf("accepted key %q", key)
		}
	}
}

func TestLocalQuotaRejectsAggregateUploadWithoutOverwritingExistingData(t *testing.T) {
	root := t.TempDir()
	s, err := NewLocalWithQuota(root, 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(context.Background(), "first", strings.NewReader("1234"), 5); err != nil {
		t.Fatal(err)
	}
	err = s.Put(context.Background(), "second", strings.NewReader("xy"), 5)
	if err == nil || !strings.Contains(err.Error(), "quota") {
		t.Fatalf("second upload error = %v, want quota error", err)
	}
	f, err := s.Open("first")
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil || string(got) != "1234" {
		t.Fatalf("existing file changed: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(root, "second")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("over-quota file exists: %v", err)
	}
}

func TestUsageSnapshotReportsUsedReservedAndConfiguredQuota(t *testing.T) {
	s, err := NewLocalWithQuota(t.TempDir(), 9)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(context.Background(), "one", strings.NewReader("1234"), 9); err != nil {
		t.Fatal(err)
	}
	got := s.UsageSnapshot()
	if got.UsedBytes != 4 || got.ReservedBytes != 0 || got.MaxBytes != 9 {
		t.Fatalf("UsageSnapshot() = %+v, want used=4 reserved=0 max=9", got)
	}
}

func TestRootSymlinkRejected(t *testing.T) {
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := NewLocal(link); err == nil {
		t.Fatal("accepted symlink root")
	}
}
func TestPutCancellationCleansTemp(t *testing.T) {
	root := t.TempDir()
	s, _ := NewLocal(root)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Put(ctx, "asset", strings.NewReader("x"), 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("Put error = %v", err)
	}
	entries, _ := os.ReadDir(root)
	if len(entries) != 0 {
		t.Fatalf("left files: %v", entries)
	}
}
