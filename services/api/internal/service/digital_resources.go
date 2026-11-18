package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/repo"
)

const (
	DeliveryPhysical     = "PHYSICAL"
	DeliveryDigital      = "DIGITAL"
	ResourceScanPending  = "PENDING"
	ResourceScanClean    = "CLEAN"
	ResourceScanInfected = "INFECTED"
	ResourceScanError    = "ERROR"
)

func mergeOrderDeliveryType(current, next string) (string, error) {
	if next != DeliveryPhysical && next != DeliveryDigital {
		return "", domain.ErrConflict
	}
	if current != "" && current != next {
		return "", domain.UserFacingf("实物与数字资源必须分开结算", domain.ErrConflict)
	}
	return next, nil
}

type ResourceInput struct {
	Title       string
	Description string
	Category    string
	CoverURL    string
	PriceCents  int64
}

type ResourceView struct {
	ID                string
	MerchantID        string
	ProductID         string
	SkuID             string
	Title             string
	Description       string
	Category          string
	CoverURL          string
	PriceCents        int64
	Status            string
	ProductStatus     string
	ScanStatus        string
	ScanError         string
	RejectReason      string
	OriginalFilename  string
	FileSizeBytes     int64
	Version           int32
	ShopName          string
	CreatedAt         time.Time
	PreviousObjectKey string
}

type ResourceEntitlementView struct {
	ID         string
	ResourceID string
	OrderID    *string
	GrantedAt  time.Time
	RevokedAt  *time.Time
	Active     bool
	Resource   ResourceView
}

type ResourceUploadMetadata struct {
	ObjectKey        string
	OriginalFilename string
	ContentType      string
	FileSizeBytes    int64
	SHA256           string
}

type ResourceDownloadFile struct {
	ResourceID       string
	UserID           string
	TicketHash       []byte
	ObjectKey        string
	OriginalFilename string
	FileSizeBytes    int64
	Title            string
}

func IsResourceStatus(status string) bool {
	switch status {
	case "DRAFT", "SCANNING", "SCAN_FAILED", "READY_FOR_REVIEW", "PENDING_REVIEW", "REJECTED", "PUBLISHED", "OFF_SALE":
		return true
	default:
		return false
	}
}

func (s *Service) CreateResourceDraft(ctx context.Context, merchantID string, in ResourceInput) (ResourceView, error) {
	productInput := ProductInput{
		Title: in.Title, Description: in.Description, Category: in.Category, CoverURL: in.CoverURL,
		Skus: []SkuInput{{Name: "数字下载", PriceCents: in.PriceCents, Stock: 0}},
	}
	if err := validateProductInput(productInput); err != nil {
		return ResourceView{}, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return ResourceView{}, fmt.Errorf("开启资源草稿事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)
	product, err := q.CreateDigitalProduct(ctx, repo.CreateDigitalProductParams{
		MerchantID: merchantID,
		Title:      strings.TrimSpace(in.Title), Description: strings.TrimSpace(in.Description),
		Category: strings.TrimSpace(in.Category), CoverUrl: strings.TrimSpace(in.CoverURL),
	})
	if err != nil {
		return ResourceView{}, fmt.Errorf("创建数字资源商品失败: %w", err)
	}
	sku, err := q.CreateDigitalSku(ctx, repo.CreateDigitalSkuParams{
		ProductID: product.ID, Name: "数字下载", PriceCents: in.PriceCents,
	})
	if err != nil {
		return ResourceView{}, fmt.Errorf("创建数字资源 SKU 失败: %w", err)
	}
	resource, err := q.CreateResourceDraft(ctx, repo.CreateResourceDraftParams{
		MerchantID: merchantID, ProductID: product.ID, SkuID: sku.ID,
	})
	if err != nil {
		return ResourceView{}, fmt.Errorf("创建资源记录失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return ResourceView{}, fmt.Errorf("提交资源草稿失败: %w", err)
	}
	row, err := s.Q.GetResourceForMerchant(ctx, repo.GetResourceForMerchantParams{ID: resource.ID, MerchantID: merchantID})
	if err != nil {
		return ResourceView{}, fmt.Errorf("读取资源草稿失败: %w", err)
	}
	return resourceViewFromMerchant(row), nil
}

func (s *Service) UpdateResource(ctx context.Context, merchantID, resourceID string, in ResourceInput) (ResourceView, error) {
	if err := validateProductInput(ProductInput{
		Title: in.Title, Description: in.Description, Category: in.Category, CoverURL: in.CoverURL,
		Skus: []SkuInput{{Name: "数字下载", PriceCents: in.PriceCents}},
	}); err != nil {
		return ResourceView{}, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return ResourceView{}, fmt.Errorf("开启资源更新事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)
	if _, err := q.UpdateResourceDraft(ctx, repo.UpdateResourceDraftParams{
		Title: strings.TrimSpace(in.Title), Description: strings.TrimSpace(in.Description),
		Category: strings.TrimSpace(in.Category), CoverUrl: strings.TrimSpace(in.CoverURL),
		ResourceID: resourceID, MerchantID: merchantID,
	}); err != nil {
		return ResourceView{}, resourceMutationError(ctx, s.Q, merchantID, resourceID, err)
	}
	if _, err := q.UpdateResourcePrice(ctx, repo.UpdateResourcePriceParams{
		PriceCents: in.PriceCents, ResourceID: resourceID, MerchantID: merchantID,
	}); err != nil {
		return ResourceView{}, resourceMutationError(ctx, s.Q, merchantID, resourceID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return ResourceView{}, fmt.Errorf("提交资源更新失败: %w", err)
	}
	return s.GetMerchantResource(ctx, merchantID, resourceID)
}

func (s *Service) GetResource(ctx context.Context, resourceID string) (ResourceView, error) {
	row, err := s.Q.GetResource(ctx, resourceID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ResourceView{}, domain.ErrNotFound
		}
		return ResourceView{}, fmt.Errorf("查询资源失败: %w", err)
	}
	if row.Status != "PUBLISHED" || row.ProductStatus != ProductOnSale || row.MerchantStatus != "APPROVED" {
		return ResourceView{}, domain.ErrNotFound
	}
	return resourceViewFromGet(row), nil
}

func (s *Service) GetMerchantResource(ctx context.Context, merchantID, resourceID string) (ResourceView, error) {
	row, err := s.Q.GetResourceForMerchant(ctx, repo.GetResourceForMerchantParams{ID: resourceID, MerchantID: merchantID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ResourceView{}, domain.ErrNotFound
		}
		return ResourceView{}, fmt.Errorf("查询商户资源失败: %w", err)
	}
	return resourceViewFromMerchant(row), nil
}

// ValidateResourceUpload is a preflight before the handler accepts package bytes.
// StartResourceScan repeats the ownership/state test in its update query so this
// early check does not replace the race-safe state transition.
func (s *Service) ValidateResourceUpload(ctx context.Context, merchantID, resourceID string) error {
	row, err := s.Q.GetResourceUploadTarget(ctx, repo.GetResourceUploadTargetParams{
		ID: resourceID, MerchantID: merchantID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrNotFound
		}
		return fmt.Errorf("校验资源上传权限失败: %w", err)
	}
	switch row {
	case "DRAFT", "SCAN_FAILED", "READY_FOR_REVIEW", "REJECTED":
		return nil
	default:
		return domain.ErrConflict
	}
}

func (s *Service) ListResources(ctx context.Context, query, category string, page, pageSize int32) ([]ResourceView, int64, error) {
	limit, offset := normalizePage(page, pageSize)
	params := repo.ListPublicResourcesParams{Q: normalizeSearch(query), Category: normalizeSearch(category), Lim: limit, Off: offset}
	rows, err := s.Q.ListPublicResources(ctx, params)
	if err != nil {
		return nil, 0, fmt.Errorf("查询资源目录失败: %w", err)
	}
	total, err := s.Q.CountPublicResources(ctx, repo.CountPublicResourcesParams{Q: params.Q, Category: params.Category})
	if err != nil {
		return nil, 0, fmt.Errorf("统计资源目录失败: %w", err)
	}
	items := make([]ResourceView, 0, len(rows))
	for _, row := range rows {
		items = append(items, ResourceView{
			ID: row.ID, ProductID: row.ProductID, SkuID: row.SkuID, Status: row.Status,
			OriginalFilename: row.OriginalFilename, FileSizeBytes: row.FileSizeBytes,
			Title: row.Title, Description: row.Description, Category: row.Category, CoverURL: row.CoverUrl,
			PriceCents: row.PriceCents, ShopName: row.ShopName, CreatedAt: pgTime(row.CreatedAt),
		})
	}
	return items, total, nil
}

func (s *Service) ListMerchantResources(ctx context.Context, merchantID, status string, page, pageSize int32) ([]ResourceView, int64, error) {
	if status != "" && !IsResourceStatus(status) {
		return nil, 0, domain.UserFacingf("未知的资源状态", domain.ErrValidation)
	}
	limit, offset := normalizePage(page, pageSize)
	statusArg := normalizeSearch(status)
	rows, err := s.Q.ListMerchantResources(ctx, repo.ListMerchantResourcesParams{
		MerchantID: merchantID, Status: statusArg, Lim: limit, Off: offset,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("查询商户资源失败: %w", err)
	}
	total, err := s.Q.CountMerchantResources(ctx, repo.CountMerchantResourcesParams{MerchantID: merchantID, Status: statusArg})
	if err != nil {
		return nil, 0, fmt.Errorf("统计商户资源失败: %w", err)
	}
	items := make([]ResourceView, 0, len(rows))
	for _, row := range rows {
		items = append(items, resourceViewFromMerchantList(row))
	}
	return items, total, nil
}

func (s *Service) ListResourcesForReview(ctx context.Context, status string, page, pageSize int32) ([]ResourceView, int64, error) {
	if status != "" && !IsResourceStatus(status) {
		return nil, 0, domain.UserFacingf("未知的资源状态", domain.ErrValidation)
	}
	limit, offset := normalizePage(page, pageSize)
	statusArg := normalizeSearch(status)
	rows, err := s.Q.ListResourcesForReview(ctx, repo.ListResourcesForReviewParams{Status: statusArg, Lim: limit, Off: offset})
	if err != nil {
		return nil, 0, fmt.Errorf("查询资源审核队列失败: %w", err)
	}
	total, err := s.Q.CountResourcesForReview(ctx, statusArg)
	if err != nil {
		return nil, 0, fmt.Errorf("统计资源审核队列失败: %w", err)
	}
	items := make([]ResourceView, 0, len(rows))
	for _, row := range rows {
		items = append(items, resourceViewFromReview(row))
	}
	return items, total, nil
}

func (s *Service) StartResourceScan(ctx context.Context, merchantID, resourceID string, upload ResourceUploadMetadata) (ResourceView, error) {
	if upload.FileSizeBytes <= 0 || len(upload.OriginalFilename) == 0 || len(upload.OriginalFilename) > 255 {
		return ResourceView{}, domain.UserFacingf("资源文件无效", domain.ErrValidation)
	}
	if len(upload.ContentType) > 200 || len(upload.ObjectKey) > 100 || len(upload.SHA256) != sha256.Size*2 {
		return ResourceView{}, domain.UserFacingf("资源文件元信息无效", domain.ErrValidation)
	}
	if _, err := hex.DecodeString(upload.SHA256); err != nil {
		return ResourceView{}, domain.UserFacingf("资源文件校验值无效", domain.ErrValidation)
	}
	existing, err := s.Q.GetResourceForMerchant(ctx, repo.GetResourceForMerchantParams{ID: resourceID, MerchantID: merchantID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ResourceView{}, domain.ErrNotFound
		}
		return ResourceView{}, fmt.Errorf("读取待上传资源失败: %w", err)
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return ResourceView{}, fmt.Errorf("开启资源上传事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)
	item, err := q.SetResourceScanning(ctx, repo.SetResourceScanningParams{
		ObjectKey: &upload.ObjectKey, OriginalFilename: upload.OriginalFilename,
		ContentType: upload.ContentType, FileSizeBytes: upload.FileSizeBytes,
		Sha256: strings.ToLower(upload.SHA256), ID: resourceID, MerchantID: merchantID,
	})
	if err != nil {
		return ResourceView{}, resourceMutationError(ctx, s.Q, merchantID, resourceID, err)
	}
	if _, err := q.CreateResourceScanJob(ctx, repo.CreateResourceScanJobParams{ResourceID: item.ID, ObjectKey: upload.ObjectKey}); err != nil {
		return ResourceView{}, fmt.Errorf("创建资源扫描任务失败: %w", err)
	}
	return finishResourceUpload(ctx, q, tx.Commit, merchantID, resourceID, existing.ObjectKey)
}

// Load the response through the transaction before commit. Any lookup failure
// must leave the new object unreferenced so handler cleanup remains safe.
func finishResourceUpload(ctx context.Context, q *repo.Queries, commit func(context.Context) error, merchantID, resourceID string, previousObjectKey *string) (ResourceView, error) {
	row, err := q.GetResourceForMerchant(ctx, repo.GetResourceForMerchantParams{ID: resourceID, MerchantID: merchantID})
	if err != nil {
		return ResourceView{}, fmt.Errorf("读取资源上传结果失败: %w", err)
	}
	if err := commit(ctx); err != nil {
		return ResourceView{}, fmt.Errorf("提交资源扫描任务失败: %w", err)
	}
	view := resourceViewFromMerchant(row)
	if previousObjectKey != nil {
		view.PreviousObjectKey = *previousObjectKey
	}
	return view, nil
}

func (s *Service) SubmitResource(ctx context.Context, merchantID, resourceID string) (ResourceView, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return ResourceView{}, fmt.Errorf("开启资源提交事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)
	if _, err := q.SubmitResourceForReview(ctx, repo.SubmitResourceForReviewParams{ID: resourceID, MerchantID: merchantID}); err != nil {
		return ResourceView{}, resourceMutationError(ctx, s.Q, merchantID, resourceID, err)
	}
	if _, err := q.SubmitDigitalProductForReview(ctx, repo.SubmitDigitalProductForReviewParams{ResourceID: resourceID, MerchantID: merchantID}); err != nil {
		return ResourceView{}, fmt.Errorf("提交数字资源商品审核失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return ResourceView{}, fmt.Errorf("提交资源审核失败: %w", err)
	}
	return s.GetMerchantResource(ctx, merchantID, resourceID)
}

func (s *Service) WithdrawResource(ctx context.Context, merchantID, resourceID string) (ResourceView, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return ResourceView{}, fmt.Errorf("开启资源撤回事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)
	if _, err := q.WithdrawResourceForReview(ctx, repo.WithdrawResourceForReviewParams{ID: resourceID, MerchantID: merchantID}); err != nil {
		return ResourceView{}, resourceMutationError(ctx, s.Q, merchantID, resourceID, err)
	}
	if _, err := q.WithdrawDigitalProductForReview(ctx, repo.WithdrawDigitalProductForReviewParams{ResourceID: resourceID, MerchantID: merchantID}); err != nil {
		return ResourceView{}, fmt.Errorf("撤回资源商品审核失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return ResourceView{}, fmt.Errorf("提交资源撤回失败: %w", err)
	}
	return s.GetMerchantResource(ctx, merchantID, resourceID)
}

func (s *Service) ReviewResource(ctx context.Context, adminID, resourceID, decision, rejectReason string, version int32) (ResourceView, error) {
	productStatus := ""
	switch decision {
	case "PUBLISHED":
		productStatus = ProductOnSale
	case "REJECTED":
		productStatus = ProductRejected
		if strings.TrimSpace(rejectReason) == "" || len([]rune(rejectReason)) > maxRejectReasonLen {
			return ResourceView{}, domain.UserFacingf("驳回资源必须填写不超过 500 字的理由", domain.ErrValidation)
		}
	default:
		return ResourceView{}, domain.UserFacingf("审核结论无效", domain.ErrValidation)
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return ResourceView{}, fmt.Errorf("开启资源审核事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)
	if _, err := q.ReviewResource(ctx, repo.ReviewResourceParams{
		Status: decision, RejectReason: rejectReason, ReviewedBy: adminID, ID: resourceID, Version: version,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ResourceView{}, domain.ErrConflict
		}
		return ResourceView{}, fmt.Errorf("审核资源失败: %w", err)
	}
	if _, err := q.ReviewDigitalProduct(ctx, repo.ReviewDigitalProductParams{
		Status: productStatus, RejectReason: rejectReason, ReviewedBy: adminID, ResourceID: resourceID,
	}); err != nil {
		return ResourceView{}, fmt.Errorf("审核资源商品失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return ResourceView{}, fmt.Errorf("提交资源审核结果失败: %w", err)
	}
	return s.GetResourceForAdmin(ctx, resourceID)
}

func (s *Service) GetResourceForAdmin(ctx context.Context, resourceID string) (ResourceView, error) {
	row, err := s.Q.GetResource(ctx, resourceID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ResourceView{}, domain.ErrNotFound
		}
		return ResourceView{}, err
	}
	return resourceViewFromGet(row), nil
}

func (s *Service) SetResourceShelf(ctx context.Context, merchantID, resourceID string, onShelf bool) (ResourceView, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return ResourceView{}, fmt.Errorf("开启资源上下架事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)
	if onShelf {
		if _, err := q.SetResourceOnSale(ctx, repo.SetResourceOnSaleParams{ID: resourceID, MerchantID: merchantID}); err != nil {
			return ResourceView{}, resourceMutationError(ctx, s.Q, merchantID, resourceID, err)
		}
		if _, err := q.SetDigitalProductOnSale(ctx, repo.SetDigitalProductOnSaleParams{ResourceID: resourceID, MerchantID: merchantID}); err != nil {
			return ResourceView{}, fmt.Errorf("资源商品上架失败: %w", err)
		}
	} else {
		if _, err := q.SetResourceOffSale(ctx, repo.SetResourceOffSaleParams{ID: resourceID, MerchantID: merchantID}); err != nil {
			return ResourceView{}, resourceMutationError(ctx, s.Q, merchantID, resourceID, err)
		}
		if _, err := q.SetDigitalProductOffSale(ctx, repo.SetDigitalProductOffSaleParams{ResourceID: resourceID, MerchantID: merchantID}); err != nil {
			return ResourceView{}, fmt.Errorf("资源商品下架失败: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return ResourceView{}, fmt.Errorf("提交资源上下架失败: %w", err)
	}
	return s.GetMerchantResource(ctx, merchantID, resourceID)
}

func (s *Service) ClaimFreeResource(ctx context.Context, userID, resourceID string) (ResourceEntitlementView, error) {
	resource, err := s.GetResource(ctx, resourceID)
	if err != nil {
		return ResourceEntitlementView{}, err
	}
	if resource.PriceCents != 0 {
		return ResourceEntitlementView{}, domain.ErrConflict
	}
	if err := s.Q.CreateFreeResourceEntitlement(ctx, repo.CreateFreeResourceEntitlementParams{ResourceID: resourceID, UserID: userID}); err != nil {
		return ResourceEntitlementView{}, fmt.Errorf("领取免费资源失败: %w", err)
	}
	row, err := s.Q.GetResourceEntitlement(ctx, repo.GetResourceEntitlementParams{ResourceID: resourceID, UserID: userID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ResourceEntitlementView{}, domain.ErrNotFound
		}
		return ResourceEntitlementView{}, fmt.Errorf("读取资源权益失败: %w", err)
	}
	return resourceEntitlementFromRow(row, resource), nil
}

func (s *Service) CreateResourceOrder(ctx context.Context, userID, resourceID, idempotencyKey string) (*OrderView, error) {
	resource, err := s.GetResource(ctx, resourceID)
	if err != nil {
		return nil, err
	}
	if resource.PriceCents <= 0 {
		return nil, domain.ErrConflict
	}
	return s.CreateOrder(ctx, userID, idempotencyKey, []OrderLineInput{{SkuID: resource.SkuID, Qty: 1}})
}

func (s *Service) CreateResourceDownloadTicket(ctx context.Context, userID, resourceID string) (string, time.Time, error) {
	if _, err := s.GetResource(ctx, resourceID); err != nil {
		return "", time.Time{}, err
	}
	entitlement, err := s.Q.GetResourceEntitlement(ctx, repo.GetResourceEntitlementParams{ResourceID: resourceID, UserID: userID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", time.Time{}, domain.ErrForbidden
		}
		return "", time.Time{}, fmt.Errorf("查询下载权益失败: %w", err)
	}
	if entitlement.RevokedAt.Valid {
		return "", time.Time{}, domain.ErrForbidden
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", time.Time{}, fmt.Errorf("生成下载票据失败: %w", err)
	}
	ticket := base64.RawURLEncoding.EncodeToString(raw[:])
	hash := sha256.Sum256([]byte(ticket))
	expiresAt := s.clock().Add(2 * time.Minute)
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("开启下载票据事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)
	if err := q.CreateResourceDownloadTicket(ctx, repo.CreateResourceDownloadTicketParams{
		TokenHash: hash[:], ResourceID: resourceID, UserID: userID, ExpiresAt: pgtypeTimestamptz(expiresAt),
	}); err != nil {
		return "", time.Time{}, fmt.Errorf("写入下载票据失败: %w", err)
	}
	if err := q.RecordResourceDownloadAudit(ctx, repo.RecordResourceDownloadAuditParams{
		ResourceID: pgUUID(resourceID), UserID: pgUUID(userID), TicketHash: hash[:], Action: "TICKET_ISSUED", Outcome: "OK",
	}); err != nil {
		return "", time.Time{}, fmt.Errorf("记录下载票据审计失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", time.Time{}, fmt.Errorf("提交下载票据失败: %w", err)
	}
	return ticket, expiresAt, nil
}

func (s *Service) ConsumeResourceDownloadTicket(ctx context.Context, ticket string) (ResourceDownloadFile, error) {
	if len(ticket) < 40 || len(ticket) > 64 {
		// This endpoint is public and the ticket is a bearer credential. Do not
		// persist arbitrary malformed input: one permanent row per request would
		// let unauthenticated callers grow the audit table without bound.
		return ResourceDownloadFile{}, domain.ErrNotFound
	}
	hash := sha256.Sum256([]byte(ticket))
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return ResourceDownloadFile{}, fmt.Errorf("开启下载审计事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)
	used, err := q.ConsumeResourceDownloadTicket(ctx, hash[:])
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Random ticket guesses are public input and must not create a row
			// per request. If this hash belongs to a ticket we actually issued,
			// preserve one attributable denial audit (the partial unique index
			// makes replays idempotent).
			owner, ownerErr := q.GetResourceDownloadTicketOwner(ctx, hash[:])
			if ownerErr != nil && !errors.Is(ownerErr, pgx.ErrNoRows) {
				return ResourceDownloadFile{}, fmt.Errorf("读取已签发下载票据失败: %w", ownerErr)
			}
			if ownerErr == nil {
				if err := q.RecordResourceDownloadAudit(ctx, repo.RecordResourceDownloadAuditParams{
					ResourceID: pgUUID(owner.ResourceID), UserID: pgUUID(owner.UserID), TicketHash: hash[:],
					Action: "DOWNLOAD", Outcome: "DENIED",
				}); err != nil {
					return ResourceDownloadFile{}, fmt.Errorf("记录已签发票据拒绝审计失败: %w", err)
				}
				if err := tx.Commit(ctx); err != nil {
					return ResourceDownloadFile{}, fmt.Errorf("提交已签发票据拒绝审计失败: %w", err)
				}
			}
			return ResourceDownloadFile{}, domain.ErrNotFound
		}
		return ResourceDownloadFile{}, fmt.Errorf("兑换下载票据失败: %w", err)
	}
	entitlement, err := q.GetResourceEntitlement(ctx, repo.GetResourceEntitlementParams{
		ResourceID: used.ResourceID, UserID: used.UserID,
	})
	if err != nil || entitlement.RevokedAt.Valid {
		_ = q.RecordResourceDownloadAudit(ctx, repo.RecordResourceDownloadAuditParams{
			ResourceID: pgUUID(used.ResourceID), UserID: pgUUID(used.UserID), TicketHash: hash[:],
			Action: "DOWNLOAD", Outcome: "DENIED",
		})
		if err := tx.Commit(ctx); err != nil {
			return ResourceDownloadFile{}, err
		}
		return ResourceDownloadFile{}, domain.ErrNotFound
	}
	file, err := q.GetPublishedResourceFile(ctx, used.ResourceID)
	if err != nil || file.ObjectKey == nil {
		_ = q.RecordResourceDownloadAudit(ctx, repo.RecordResourceDownloadAuditParams{
			ResourceID: pgUUID(used.ResourceID), UserID: pgUUID(used.UserID), TicketHash: hash[:],
			Action: "DOWNLOAD", Outcome: "DENIED",
		})
		if commitErr := tx.Commit(ctx); commitErr != nil {
			return ResourceDownloadFile{}, commitErr
		}
		return ResourceDownloadFile{}, domain.ErrNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return ResourceDownloadFile{}, fmt.Errorf("提交下载审计失败: %w", err)
	}
	return ResourceDownloadFile{
		ResourceID: file.ID, UserID: used.UserID, TicketHash: hash[:], ObjectKey: *file.ObjectKey,
		OriginalFilename: file.OriginalFilename, FileSizeBytes: file.FileSizeBytes, Title: file.Title,
	}, nil
}

func (s *Service) RecordResourceDownloadFailure(ctx context.Context, file ResourceDownloadFile) {
	s.recordResourceDownloadResult(ctx, file, "FAILED")
}

func (s *Service) RecordResourceDownloadSuccess(ctx context.Context, file ResourceDownloadFile) {
	s.recordResourceDownloadResult(ctx, file, "OK")
}

func (s *Service) recordResourceDownloadResult(ctx context.Context, file ResourceDownloadFile, outcome string) {
	_ = s.Q.RecordResourceDownloadAudit(ctx, repo.RecordResourceDownloadAuditParams{
		ResourceID: pgUUID(file.ResourceID), UserID: pgUUID(file.UserID), TicketHash: file.TicketHash,
		Action: "DOWNLOAD", Outcome: outcome,
	})
}

func (s *Service) ListUserResourceEntitlements(ctx context.Context, userID string, page, pageSize int32) ([]ResourceEntitlementView, int64, error) {
	limit, offset := normalizePage(page, pageSize)
	rows, err := s.Q.ListUserResourceEntitlements(ctx, repo.ListUserResourceEntitlementsParams{UserID: userID, Lim: limit, Off: offset})
	if err != nil {
		return nil, 0, fmt.Errorf("查询资源下载权益失败: %w", err)
	}
	total, err := s.Q.CountUserResourceEntitlements(ctx, userID)
	if err != nil {
		return nil, 0, fmt.Errorf("统计资源下载权益失败: %w", err)
	}
	items := make([]ResourceEntitlementView, 0, len(rows))
	for _, row := range rows {
		resource := ResourceView{
			ID: row.ResourceID, Title: row.Title, Description: row.Description, Category: row.Category,
			CoverURL: row.CoverUrl, PriceCents: row.PriceCents, Status: row.ResourceStatus,
			FileSizeBytes: row.FileSizeBytes, OriginalFilename: row.OriginalFilename,
		}
		view := ResourceEntitlementView{
			ID: row.EntitlementID, ResourceID: row.ResourceID, GrantedAt: pgTime(row.GrantedAt),
			RevokedAt: pgTimePtr(row.RevokedAt), Active: !row.RevokedAt.Valid, Resource: resource,
		}
		if row.OrderID.Valid {
			orderID := uuid.UUID(row.OrderID.Bytes).String()
			view.OrderID = &orderID
		}
		items = append(items, view)
	}
	return items, total, nil
}

func resourceMutationError(ctx context.Context, q *repo.Queries, merchantID, resourceID string, err error) error {
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("资源状态变更失败: %w", err)
	}
	if _, ownErr := q.GetResourceForMerchant(ctx, repo.GetResourceForMerchantParams{ID: resourceID, MerchantID: merchantID}); ownErr != nil {
		if errors.Is(ownErr, pgx.ErrNoRows) {
			return domain.ErrNotFound
		}
		return fmt.Errorf("读取商户资源失败: %w", ownErr)
	}
	return domain.UserFacingf("资源当前状态不允许此操作", domain.ErrInvalidTransition)
}

func resourceViewFromGet(r repo.GetResourceRow) ResourceView {
	return ResourceView{
		ID: r.ID, MerchantID: r.MerchantID, ProductID: r.ProductID, SkuID: r.SkuID,
		Title: r.Title, Description: r.Description, Category: r.Category, CoverURL: r.CoverUrl,
		PriceCents: r.PriceCents, Status: r.Status, ProductStatus: r.ProductStatus,
		ScanStatus: r.ScanStatus, ScanError: r.ScanError, RejectReason: r.RejectReason,
		OriginalFilename: r.OriginalFilename, FileSizeBytes: r.FileSizeBytes, Version: r.Version,
		ShopName: r.ShopName, CreatedAt: pgTime(r.CreatedAt),
	}
}

func resourceViewFromMerchant(r repo.GetResourceForMerchantRow) ResourceView {
	return ResourceView{
		ID: r.ID, MerchantID: r.MerchantID, ProductID: r.ProductID, SkuID: r.SkuID,
		Title: r.Title, Description: r.Description, Category: r.Category, CoverURL: r.CoverUrl,
		PriceCents: r.PriceCents, Status: r.Status, ProductStatus: r.ProductStatus,
		ScanStatus: r.ScanStatus, ScanError: r.ScanError, RejectReason: r.RejectReason,
		OriginalFilename: r.OriginalFilename, FileSizeBytes: r.FileSizeBytes, Version: r.Version,
		ShopName: r.ShopName, CreatedAt: pgTime(r.CreatedAt),
	}
}

func resourceViewFromMerchantList(r repo.ListMerchantResourcesRow) ResourceView {
	return ResourceView{
		ID: r.ID, MerchantID: r.MerchantID, ProductID: r.ProductID, SkuID: r.SkuID,
		Title: r.Title, Description: r.Description, Category: r.Category, CoverURL: r.CoverUrl,
		PriceCents: r.PriceCents, Status: r.Status, ProductStatus: r.ProductStatus,
		ScanStatus: r.ScanStatus, ScanError: r.ScanError, RejectReason: r.RejectReason,
		OriginalFilename: r.OriginalFilename, FileSizeBytes: r.FileSizeBytes, Version: r.Version,
		ShopName: r.ShopName, CreatedAt: pgTime(r.CreatedAt),
	}
}

func resourceViewFromReview(r repo.ListResourcesForReviewRow) ResourceView {
	return ResourceView{
		ID: r.ID, MerchantID: r.MerchantID, ProductID: r.ProductID, SkuID: r.SkuID,
		Title: r.Title, Description: r.Description, Category: r.Category, CoverURL: r.CoverUrl,
		PriceCents: r.PriceCents, Status: r.Status, ProductStatus: r.ProductStatus,
		ScanStatus: r.ScanStatus, ScanError: r.ScanError, RejectReason: r.RejectReason,
		OriginalFilename: r.OriginalFilename, FileSizeBytes: r.FileSizeBytes, Version: r.Version,
		ShopName: r.ShopName, CreatedAt: pgTime(r.CreatedAt),
	}
}

func resourceEntitlementFromRow(row repo.ResourcesEntitlement, resource ResourceView) ResourceEntitlementView {
	view := ResourceEntitlementView{
		ID: row.ID, ResourceID: row.ResourceID, GrantedAt: pgTime(row.GrantedAt),
		RevokedAt: pgTimePtr(row.RevokedAt), Active: !row.RevokedAt.Valid, Resource: resource,
	}
	if row.OrderID.Valid {
		orderID := uuid.UUID(row.OrderID.Bytes).String()
		view.OrderID = &orderID
	}
	return view
}

func pgUUID(value string) pgtype.UUID {
	var out pgtype.UUID
	if value == "" {
		return out
	}
	if err := out.Scan(value); err != nil {
		return pgtype.UUID{}
	}
	return out
}
