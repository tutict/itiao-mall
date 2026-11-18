package resources

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tutic/itiao-mall/services/api/internal/repo"
	"github.com/tutic/itiao-mall/services/api/internal/resources/scanner"
	"github.com/tutic/itiao-mall/services/api/internal/resources/storage"
)

const scanRetryLimit = 3
const resourceOpsLogInterval = 30 * time.Second

type Worker struct {
	q        *repo.Queries
	pool     *pgxpool.Pool
	storage  storage.Storage
	scanner  scanner.Scanner
	logger   *slog.Logger
	interval time.Duration
}

func NewWorker(pool *pgxpool.Pool, store storage.Storage, malwareScanner scanner.Scanner, logger *slog.Logger) *Worker {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Worker{
		q: repo.New(pool), pool: pool, storage: store, scanner: malwareScanner,
		logger: logger, interval: time.Second,
	}
}

// Run claims persistent PostgreSQL jobs and stops with the API process context.
func (w *Worker) Run(ctx context.Context) error {
	go w.reportOperationalStatus(ctx)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		err := w.ProcessOne(ctx)
		if err == nil {
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, context.Canceled) {
			w.logger.Error("资源扫描任务处理失败", slog.Any("err", err))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (w *Worker) reportOperationalStatus(ctx context.Context) {
	ticker := time.NewTicker(resourceOpsLogInterval)
	defer ticker.Stop()
	for {
		w.logOperationalStatus(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) logOperationalStatus(ctx context.Context) {
	queryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	status, err := w.q.GetResourceScanQueueStatus(queryCtx)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			w.logger.Warn("resource.ops.snapshot_failed", slog.Any("err", err))
		}
		return
	}
	attrs := []slog.Attr{
		slog.Int64("scan_pending", status.Pending),
		slog.Int64("scan_processing", status.Processing),
		slog.Int64("scan_done", status.Done),
		slog.Int64("scan_failed", status.Failed),
		slog.Int64("scan_failed_recent", status.FailedRecent),
	}
	if reporter, ok := w.storage.(interface{ UsageSnapshot() storage.Usage }); ok {
		usage := reporter.UsageSnapshot()
		attrs = append(attrs,
			slog.Int64("storage_used_bytes", usage.UsedBytes),
			slog.Int64("storage_reserved_bytes", usage.ReservedBytes),
			slog.Int64("storage_quota_bytes", usage.MaxBytes),
		)
	}
	w.logger.LogAttrs(ctx, slog.LevelInfo, "resource.ops.snapshot", attrs...)
}

// ProcessOne scans at most one queued package. It is exported to keep the worker
// independently driveable by integration tests and local maintenance tools.
func (w *Worker) ProcessOne(ctx context.Context) error {
	started := time.Now()
	job, err := w.q.ClaimResourceScanJob(ctx)
	if err != nil {
		return err
	}
	resource, err := w.q.GetResourceScanState(ctx, job.ResourceID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return w.completeObsoleteJob(ctx, job)
		}
		return w.finishFailure(ctx, job, "无法读取资源扫描记录", err)
	}
	if resource.Status != string(ResourceScanning) || resource.ObjectKey == nil || *resource.ObjectKey != job.ObjectKey {
		return w.completeObsoleteJob(ctx, job)
	}
	file, err := w.storage.Open(job.ObjectKey)
	if err != nil {
		return w.finishFailure(ctx, job, "隔离文件不可读取", err)
	}
	checksum := &sha256Counter{hash: sha256.New()}
	clean, scanErr := w.scanner.Scan(ctx, io.TeeReader(file, checksum))
	closeErr := file.Close()
	if scanErr != nil {
		return w.finishFailure(ctx, job, "扫描器不可用或无法完成扫描", scanErr)
	}
	if closeErr != nil {
		return w.finishFailure(ctx, job, "扫描文件关闭失败", closeErr)
	}
	if checksum.size != resource.FileSizeBytes || !strings.EqualFold(fmt.Sprintf("%x", checksum.hash.Sum(nil)), resource.Sha256) {
		return w.finishFailure(ctx, job, "文件哈希与上传记录不一致", nil)
	}
	status := ResourceScanInfected
	scanMessage := "检测到恶意内容"
	if clean {
		status = ResourceScanClean
		scanMessage = ""
	}
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("开启扫描结果事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := w.q.WithTx(tx)
	completed, err := q.CompleteResourceScanJob(ctx, repo.CompleteResourceScanJobParams{
		ID: job.ID, Attempts: job.Attempts,
	})
	if err != nil {
		return fmt.Errorf("完成资源扫描任务失败: %w", err)
	}
	if completed != 1 {
		return nil
	}
	if _, err := q.FinishResourceScan(ctx, repo.FinishResourceScanParams{
		Clean: clean, ScanStatus: status, ScanError: scanMessage, ResourceID: job.ResourceID, ObjectKey: job.ObjectKey,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			if err := tx.Commit(ctx); err != nil {
				return fmt.Errorf("提交过期扫描任务失败: %w", err)
			}
			return nil
		}
		return fmt.Errorf("记录资源扫描结果失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	result := "infected"
	if clean {
		result = "clean"
	}
	w.logger.Info("resource.scan.completed",
		slog.String("resource_id", job.ResourceID),
		slog.String("result", result),
		slog.Int64("file_size_bytes", resource.FileSizeBytes),
		slog.Int64("duration_ms", time.Since(started).Milliseconds()),
	)
	return nil
}

func (w *Worker) completeObsoleteJob(ctx context.Context, job repo.ResourcesScanJob) error {
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("开启过期扫描任务清理事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := w.q.WithTx(tx)
	completed, err := q.CompleteResourceScanJob(ctx, repo.CompleteResourceScanJobParams{
		ID: job.ID, Attempts: job.Attempts,
	})
	if err != nil {
		return fmt.Errorf("关闭过期扫描任务失败: %w", err)
	}
	if completed == 0 {
		return nil
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("提交过期扫描任务清理失败: %w", err)
	}
	w.logger.Info("resource.scan.superseded",
		slog.String("resource_id", job.ResourceID),
		slog.String("object_key", job.ObjectKey),
	)
	return nil
}

func (w *Worker) finishFailure(ctx context.Context, job repo.ResourcesScanJob, publicReason string, cause error) error {
	if cause != nil {
		w.logger.Error("资源包扫描失败", slog.String("resource_id", job.ResourceID), slog.Any("err", cause))
	}
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("开启扫描重试事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := w.q.WithTx(tx)
	retried, err := q.RetryResourceScanJob(ctx, repo.RetryResourceScanJobParams{
		LastError: publicReason, ID: job.ID, Attempts: job.Attempts,
	})
	if err != nil {
		return fmt.Errorf("更新资源扫描任务状态失败: %w", err)
	}
	if retried == 0 {
		return nil
	}
	if job.Attempts >= scanRetryLimit {
		if _, err := q.FinishResourceScan(ctx, repo.FinishResourceScanParams{
			Clean: false, ScanStatus: ResourceScanError, ScanError: publicReason,
			ResourceID: job.ResourceID, ObjectKey: job.ObjectKey,
		}); err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("关闭失败资源扫描任务失败: %w", err)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("提交扫描重试状态失败: %w", err)
	}
	return cause
}

type sha256Counter struct {
	hash hash.Hash
	size int64
}

func (c *sha256Counter) Write(p []byte) (int, error) {
	n, err := c.hash.Write(p)
	c.size += int64(n)
	return n, err
}
