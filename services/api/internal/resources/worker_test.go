package resources

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/tutic/itiao-mall/services/api/internal/repo"
	"github.com/tutic/itiao-mall/services/api/internal/resources/storage"
)

// Only the database round trip is replaced; the query scanning, storage quota,
// and structured operational log all use their production implementations.
type scanQueueSnapshotDB struct{ repo.DBTX }

func (scanQueueSnapshotDB) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	return scanQueueSnapshotRow{}
}

type scanQueueSnapshotRow struct{}

func (scanQueueSnapshotRow) Scan(dest ...any) error {
	values := [...]int64{2, 1, 7, 3, 2}
	for i, value := range dest {
		out, ok := value.(*int64)
		if !ok || i >= len(values) {
			return fmt.Errorf("unexpected scan destination %d", i)
		}
		*out = values[i]
	}
	return nil
}

func TestOperationalSnapshotIncludesRecentScanFailuresAndStorageUsage(t *testing.T) {
	store, err := storage.NewLocalWithQuota(t.TempDir(), 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(context.Background(), "object", strings.NewReader("data"), 32); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	worker := &Worker{
		q:       repo.New(scanQueueSnapshotDB{}),
		storage: store,
		logger:  slog.New(slog.NewJSONHandler(&output, nil)),
	}
	worker.logOperationalStatus(context.Background())

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(output.Bytes(), &fields); err != nil {
		t.Fatalf("invalid operational log: %v (%s)", err, output.String())
	}
	for key, want := range map[string]int64{
		"scan_pending":           2,
		"scan_processing":        1,
		"scan_done":              7,
		"scan_failed":            3,
		"scan_failed_recent":     2,
		"storage_used_bytes":     4,
		"storage_reserved_bytes": 0,
		"storage_quota_bytes":    100,
	} {
		var got int64
		if raw, ok := fields[key]; !ok {
			t.Errorf("operational log missing %s: %s", key, output.String())
		} else if err := json.Unmarshal(raw, &got); err != nil || got != want {
			t.Errorf("%s = %s, want %d", key, raw, want)
		}
	}
}
