package service_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/repo"
	resourceworker "github.com/tutic/itiao-mall/services/api/internal/resources"
	"github.com/tutic/itiao-mall/services/api/internal/resources/scanner"
	"github.com/tutic/itiao-mall/services/api/internal/resources/storage"
)

func TestSuspendedMerchantCannotCreateOrMutateDigitalResource(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := repo.New(tx)

	merchantID := uuid.NewString()
	productID, skuID, resourceID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := tx.Exec(ctx, `INSERT INTO users (id, role, phone, password_hash, nickname)
		VALUES ($1, 'merchant', $2, 'x', '停用资源商户')`, merchantID, "135"+merchantID[:8]); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO merchant_profiles (user_id, shop_name, status)
		VALUES ($1, '停用资源商户', 'APPROVED')`, merchantID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO products (id, merchant_id, title, status, delivery_type)
		VALUES ($1, $2, '待操作资源', 'DRAFT', 'DIGITAL')`, productID, merchantID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO skus (id, product_id, name, price_cents, stock)
		VALUES ($1, $2, '下载包', 100, 0)`, skuID, productID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO resources_items
		(id, merchant_id, product_id, sku_id, status, object_key, original_filename,
		 content_type, file_size_bytes, sha256, scan_status)
		VALUES ($1, $2, $3, $4, 'DRAFT', 'old-object', 'package.zip',
		 'application/zip', 4, repeat('a', 64), 'PENDING')`, resourceID, merchantID, productID, skuID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE merchant_profiles SET status = 'SUSPENDED' WHERE user_id = $1`, merchantID); err != nil {
		t.Fatal(err)
	}

	expectNoRows := func(name string, err error) {
		t.Helper()
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("%s error = %v, want pgx.ErrNoRows", name, err)
		}
	}

	_, err = q.CreateDigitalProduct(ctx, repo.CreateDigitalProductParams{
		MerchantID: merchantID, Title: "停用后新建", Description: "", Category: "misc", CoverUrl: "",
	})
	expectNoRows("CreateDigitalProduct", err)
	_, err = q.CreateDigitalSku(ctx, repo.CreateDigitalSkuParams{ProductID: productID, Name: "停用后 SKU", PriceCents: 100})
	expectNoRows("CreateDigitalSku", err)

	draftProductID, draftSkuID := uuid.NewString(), uuid.NewString()
	if _, err := tx.Exec(ctx, `INSERT INTO products (id, merchant_id, title, status, delivery_type)
		VALUES ($1, $2, '旁路草稿', 'DRAFT', 'DIGITAL')`, draftProductID, merchantID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO skus (id, product_id, name, price_cents, stock)
		VALUES ($1, $2, '下载包', 100, 0)`, draftSkuID, draftProductID); err != nil {
		t.Fatal(err)
	}
	_, err = q.CreateResourceDraft(ctx, repo.CreateResourceDraftParams{
		MerchantID: merchantID, ProductID: draftProductID, SkuID: draftSkuID,
	})
	expectNoRows("CreateResourceDraft", err)

	_, err = q.SetResourceScanning(ctx, repo.SetResourceScanningParams{
		ObjectKey: ptr("new-object"), OriginalFilename: "package.zip", ContentType: "application/zip",
		FileSizeBytes: 4, Sha256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		ID: resourceID, MerchantID: merchantID,
	})
	expectNoRows("SetResourceScanning", err)
	if _, err := tx.Exec(ctx, `UPDATE resources_items SET status='DRAFT', object_key='old-object' WHERE id=$1`, resourceID); err != nil {
		t.Fatal(err)
	}
	_, err = q.UpdateResourceDraft(ctx, repo.UpdateResourceDraftParams{
		Title: "停用后修改", Description: "", Category: "misc", CoverUrl: "",
		ResourceID: resourceID, MerchantID: merchantID,
	})
	expectNoRows("UpdateResourceDraft", err)
	_, err = q.UpdateResourcePrice(ctx, repo.UpdateResourcePriceParams{
		PriceCents: 200, ResourceID: resourceID, MerchantID: merchantID,
	})
	expectNoRows("UpdateResourcePrice", err)

	if _, err := tx.Exec(ctx, `UPDATE resources_items SET status='READY_FOR_REVIEW', scan_status='CLEAN' WHERE id=$1`, resourceID); err != nil {
		t.Fatal(err)
	}
	_, err = q.SubmitResourceForReview(ctx, repo.SubmitResourceForReviewParams{ID: resourceID, MerchantID: merchantID})
	expectNoRows("SubmitResourceForReview", err)
	if _, err := tx.Exec(ctx, `UPDATE resources_items SET status='PENDING_REVIEW' WHERE id=$1`, resourceID); err != nil {
		t.Fatal(err)
	}
	_, err = q.SubmitDigitalProductForReview(ctx, repo.SubmitDigitalProductForReviewParams{ResourceID: resourceID, MerchantID: merchantID})
	expectNoRows("SubmitDigitalProductForReview", err)

	if _, err := tx.Exec(ctx, `UPDATE products SET status='PENDING_REVIEW' WHERE id=$1`, productID); err != nil {
		t.Fatal(err)
	}
	_, err = q.WithdrawResourceForReview(ctx, repo.WithdrawResourceForReviewParams{ID: resourceID, MerchantID: merchantID})
	expectNoRows("WithdrawResourceForReview", err)
	_, err = q.WithdrawDigitalProductForReview(ctx, repo.WithdrawDigitalProductForReviewParams{ResourceID: resourceID, MerchantID: merchantID})
	expectNoRows("WithdrawDigitalProductForReview", err)

	if _, err := tx.Exec(ctx, `UPDATE resources_items SET status='PUBLISHED' WHERE id=$1`, resourceID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE products SET status='ON_SALE' WHERE id=$1`, productID); err != nil {
		t.Fatal(err)
	}
	_, err = q.SetResourceOffSale(ctx, repo.SetResourceOffSaleParams{ID: resourceID, MerchantID: merchantID})
	expectNoRows("SetResourceOffSale", err)
	_, err = q.SetDigitalProductOffSale(ctx, repo.SetDigitalProductOffSaleParams{ResourceID: resourceID, MerchantID: merchantID})
	expectNoRows("SetDigitalProductOffSale", err)

	if _, err := tx.Exec(ctx, `UPDATE resources_items SET status='OFF_SALE' WHERE id=$1`, resourceID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE products SET status='OFF_SALE' WHERE id=$1`, productID); err != nil {
		t.Fatal(err)
	}
	_, err = q.SetResourceOnSale(ctx, repo.SetResourceOnSaleParams{ID: resourceID, MerchantID: merchantID})
	expectNoRows("SetResourceOnSale", err)
	_, err = q.SetDigitalProductOnSale(ctx, repo.SetDigitalProductOnSaleParams{ResourceID: resourceID, MerchantID: merchantID})
	expectNoRows("SetDigitalProductOnSale", err)
}

func TestResourceUploadPreflightRequiresOwnerAndUploadableState(t *testing.T) {
	svc, pool := newTestService(t)
	ctx := context.Background()
	merchantID, otherMerchantID := uuid.NewString(), uuid.NewString()
	productID, skuID, resourceID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for index, id := range []string{merchantID, otherMerchantID} {
		phonePrefix := "132"
		if index == 1 {
			phonePrefix = "131"
		}
		if _, err := pool.Exec(ctx, `INSERT INTO users (id, role, phone, password_hash, nickname)
			VALUES ($1, 'merchant', $2, 'x', '上传隔离商户')`, id, phonePrefix+id[:8]); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO merchant_profiles (user_id, shop_name, status)
			VALUES ($1, '上传隔离商户', 'APPROVED')`, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO products (id, merchant_id, title, status, delivery_type)
		VALUES ($1, $2, '上传授权资源', 'DRAFT', 'DIGITAL')`, productID, merchantID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO skus (id, product_id, name, price_cents, stock)
		VALUES ($1, $2, '下载包', 100, 0)`, skuID, productID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO resources_items (id, merchant_id, product_id, sku_id, status)
		VALUES ($1, $2, $3, $4, 'DRAFT')`, resourceID, merchantID, productID, skuID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM resources_items WHERE id=$1`, resourceID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM skus WHERE id=$1`, skuID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM products WHERE id=$1`, productID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM merchant_profiles WHERE user_id=ANY($1::uuid[])`, []string{merchantID, otherMerchantID})
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM users WHERE id=ANY($1::uuid[])`, []string{merchantID, otherMerchantID})
	})

	if err := svc.ValidateResourceUpload(ctx, merchantID, resourceID); err != nil {
		t.Fatalf("owner with draft should pass upload preflight: %v", err)
	}
	if err := svc.ValidateResourceUpload(ctx, otherMerchantID, resourceID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-merchant upload preflight = %v, want ErrNotFound", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE resources_items SET status='PUBLISHED' WHERE id=$1`, resourceID); err != nil {
		t.Fatal(err)
	}
	if err := svc.ValidateResourceUpload(ctx, merchantID, resourceID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("published resource upload preflight = %v, want ErrConflict", err)
	}
}

func ptr[T any](v T) *T { return &v }

type trackingResourceStorage struct{ opens int }

func (*trackingResourceStorage) Put(context.Context, string, io.Reader, int64) error {
	return errors.New("unexpected Put")
}
func (s *trackingResourceStorage) Open(string) (io.ReadCloser, error) {
	s.opens++
	return nil, errors.New("unexpected Open")
}
func (*trackingResourceStorage) Delete(string) error { return nil }

type trackingResourceScanner struct{ calls int }

func (s *trackingResourceScanner) Scan(context.Context, io.Reader) (bool, error) {
	s.calls++
	return true, nil
}

var _ storage.Storage = (*trackingResourceStorage)(nil)
var _ scanner.Scanner = (*trackingResourceScanner)(nil)

func TestResourceWorkerSkipsObsoleteScanJob(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	merchantID := uuid.NewString()
	productID, skuID, resourceID, jobID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, role, phone, password_hash, nickname)
		VALUES ($1, 'merchant', $2, 'x', '扫描商户')`, merchantID, "134"+merchantID[:8]); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO merchant_profiles (user_id, shop_name, status)
		VALUES ($1, '扫描商户', 'APPROVED')`, merchantID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO products (id, merchant_id, title, status, delivery_type)
		VALUES ($1, $2, '扫描资源', 'DRAFT', 'DIGITAL')`, productID, merchantID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO skus (id, product_id, name, price_cents, stock)
		VALUES ($1, $2, '下载包', 100, 0)`, skuID, productID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO resources_items
		(id, merchant_id, product_id, sku_id, status, object_key, original_filename,
		 content_type, file_size_bytes, sha256, scan_status)
		VALUES ($1, $2, $3, $4, 'SCANNING', 'current-object', 'package.zip',
		 'application/zip', 4, repeat('b', 64), 'PENDING')`, resourceID, merchantID, productID, skuID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO resources_scan_jobs (id, resource_id, object_key)
		VALUES ($1, $2, 'obsolete-object')`, jobID, resourceID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM resources_items WHERE id=$1`, resourceID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM skus WHERE id=$1`, skuID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM products WHERE id=$1`, productID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM merchant_profiles WHERE user_id=$1`, merchantID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM users WHERE id=$1`, merchantID)
	})

	store, malwareScanner := &trackingResourceStorage{}, &trackingResourceScanner{}
	worker := resourceworker.NewWorker(pool, store, malwareScanner, slog.New(slog.DiscardHandler))
	if err := worker.ProcessOne(ctx); err != nil {
		t.Fatalf("过期上传任务应被安全关闭：%v", err)
	}
	if store.opens != 0 || malwareScanner.calls != 0 {
		t.Fatalf("过期任务仍读取或扫描了旧文件：opens=%d scans=%d", store.opens, malwareScanner.calls)
	}
	var jobStatus, resourceStatus, objectKey string
	if err := pool.QueryRow(ctx, `SELECT status FROM resources_scan_jobs WHERE id=$1`, jobID).Scan(&jobStatus); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT status, object_key FROM resources_items WHERE id=$1`, resourceID).Scan(&resourceStatus, &objectKey); err != nil {
		t.Fatal(err)
	}
	if jobStatus != "DONE" || resourceStatus != "SCANNING" || objectKey != "current-object" {
		t.Fatalf("旧任务改动了当前资源：job=%s resource=%s key=%s", jobStatus, resourceStatus, objectKey)
	}
	queue, err := repo.New(pool).GetResourceScanQueueStatus(ctx)
	if err != nil {
		t.Fatalf("读取扫描队列状态失败: %v", err)
	}
	if queue.Done < 1 {
		t.Fatalf("扫描队列状态没有反映已完成任务: %+v", queue)
	}
	_, err = repo.New(pool).FinishResourceScan(ctx, repo.FinishResourceScanParams{
		Clean: true, ScanStatus: "CLEAN", ResourceID: resourceID, ObjectKey: "obsolete-object",
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("旧对象的扫描结果错误地应用到当前上传：%v", err)
	}
}

func TestFreeResourceClaimIsIdempotentAndDownloadTicketExpires(t *testing.T) {
	svc, pool := newTestService(t)
	ctx := context.Background()
	merchantID, userID := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, role, phone, password_hash, nickname)
		VALUES ($1, 'merchant', $2, 'x', '免费资源店铺')`, merchantID, "133"+merchantID[:8]); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO merchant_profiles (user_id, shop_name, status)
		VALUES ($1, '免费资源店铺', 'APPROVED')`, merchantID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, role, wechat_openid, nickname)
		VALUES ($1, 'user', $2, '免费资源用户')`, userID, "free_resource_"+userID[:8]); err != nil {
		t.Fatal(err)
	}
	_, resourceID := seedDigitalResourceFixture(t, pool, merchantID, userID, 0)
	if _, err := pool.Exec(ctx, `UPDATE skus SET price_cents=0 WHERE product_id=(SELECT product_id FROM resources_items WHERE id=$1)`, resourceID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM resources_download_tickets WHERE resource_id=$1`, resourceID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM resources_entitlements WHERE resource_id=$1`, resourceID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM resources_items WHERE id=$1`, resourceID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM skus WHERE product_id IN (SELECT id FROM products WHERE merchant_id=$1)`, merchantID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM products WHERE merchant_id=$1`, merchantID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM merchant_profiles WHERE user_id=$1`, merchantID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM users WHERE id=ANY($1::uuid[])`, []string{merchantID, userID})
	})

	first, err := svc.ClaimFreeResource(ctx, userID, resourceID)
	if err != nil {
		t.Fatalf("首次领取免费资源失败: %v", err)
	}
	second, err := svc.ClaimFreeResource(ctx, userID, resourceID)
	if err != nil {
		t.Fatalf("重复领取免费资源失败: %v", err)
	}
	if first.ID != second.ID || !second.Active {
		t.Fatalf("重复领取未保持单一有效权益：first=%+v second=%+v", first, second)
	}
	var grants int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM resources_entitlements WHERE resource_id=$1 AND user_id=$2 AND revoked_at IS NULL`, resourceID, userID).Scan(&grants); err != nil {
		t.Fatal(err)
	}
	if grants != 1 {
		t.Fatalf("重复领取后有效权益数=%d, want 1", grants)
	}

	ticket, _, err := svc.CreateResourceDownloadTicket(ctx, userID, resourceID)
	if err != nil {
		t.Fatalf("签发免费资源下载票据失败: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE resources_download_tickets SET expires_at=now()-interval '1 second' WHERE resource_id=$1 AND user_id=$2 AND consumed_at IS NULL`, resourceID, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConsumeResourceDownloadTicket(ctx, ticket); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("过期票据未被拒绝：%v", err)
	}
	if _, err := svc.ConsumeResourceDownloadTicket(ctx, ticket); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("过期票据重放错误=%v, want ErrNotFound", err)
	}
	var denied int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM resources_download_audit
		WHERE resource_id=$1 AND user_id=$2 AND action='DOWNLOAD' AND outcome='DENIED'`, resourceID, userID).Scan(&denied); err != nil {
		t.Fatal(err)
	}
	if denied != 1 {
		t.Fatalf("已签发过期票据重复拒绝审计数=%d, want 1", denied)
	}
}
