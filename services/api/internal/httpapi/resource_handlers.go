package httpapi

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/httpapi/gen"
	"github.com/tutic/itiao-mall/services/api/internal/platform/logging"
	resourceStorage "github.com/tutic/itiao-mall/services/api/internal/resources/storage"
	"github.com/tutic/itiao-mall/services/api/internal/service"
)

type resourceHandler struct {
	svc          *service.Service
	storage      resourceStorage.Storage
	maxFileBytes int64
}

func newResourceHandler(svc *service.Service, store resourceStorage.Storage, maxFileBytes int64) *resourceHandler {
	return &resourceHandler{svc: svc, storage: store, maxFileBytes: maxFileBytes}
}

func (h *resourceHandler) ListResources(ctx context.Context, req gen.ListResourcesRequestObject) (gen.ListResourcesResponseObject, error) {
	page, size := derefInt32(req.Params.Page, 1), derefInt32(req.Params.PageSize, 20)
	items, total, err := h.svc.ListResources(ctx, derefStr(req.Params.Q), derefStr(req.Params.Category), page, size)
	if err != nil {
		return nil, err
	}
	result := make([]gen.ResourceSummary, 0, len(items))
	for _, item := range items {
		result = append(result, toGenResourceSummary(item))
	}
	return gen.ListResources200JSONResponse(gen.ResourcePage{Items: result, Total: int(total), Page: int(page), PageSize: int(size)}), nil
}

func (h *resourceHandler) CreateResource(ctx context.Context, req gen.CreateResourceRequestObject) (gen.CreateResourceResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, domain.ErrValidation
	}
	view, err := h.svc.CreateResourceDraft(ctx, claims.UserID, service.ResourceInput{
		Title: req.Body.Title, Description: derefStr(req.Body.Description), Category: derefStr(req.Body.Category),
		CoverURL: derefStr(req.Body.CoverUrl), PriceCents: req.Body.PriceCents,
	})
	if err != nil {
		return nil, err
	}
	return gen.CreateResource201JSONResponse(toGenManagedResource(view)), nil
}

func (h *resourceHandler) GetResource(ctx context.Context, req gen.GetResourceRequestObject) (gen.GetResourceResponseObject, error) {
	view, err := h.svc.GetResource(ctx, uuid.UUID(req.ResourceId).String())
	if err != nil {
		return nil, err
	}
	return gen.GetResource200JSONResponse(toGenResourceDetail(view)), nil
}

func (h *resourceHandler) ListMyResources(ctx context.Context, req gen.ListMyResourcesRequestObject) (gen.ListMyResourcesResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	status := ""
	if req.Params.Status != nil {
		status = string(*req.Params.Status)
	}
	page, size := derefInt32(req.Params.Page, 1), derefInt32(req.Params.PageSize, 20)
	items, total, err := h.svc.ListMerchantResources(ctx, claims.UserID, status, page, size)
	if err != nil {
		return nil, err
	}
	result := make([]gen.ManagedResource, 0, len(items))
	for _, item := range items {
		result = append(result, toGenManagedResource(item))
	}
	return gen.ListMyResources200JSONResponse(gen.ManagedResourcePage{Items: result, Total: int(total), Page: int(page), PageSize: int(size)}), nil
}

func (h *resourceHandler) ListResourcesForReview(ctx context.Context, req gen.ListResourcesForReviewRequestObject) (gen.ListResourcesForReviewResponseObject, error) {
	status := ""
	if req.Params.Status != nil {
		status = string(*req.Params.Status)
	}
	page, size := derefInt32(req.Params.Page, 1), derefInt32(req.Params.PageSize, 20)
	items, total, err := h.svc.ListResourcesForReview(ctx, status, page, size)
	if err != nil {
		return nil, err
	}
	result := make([]gen.ManagedResource, 0, len(items))
	for _, item := range items {
		result = append(result, toGenManagedResource(item))
	}
	return gen.ListResourcesForReview200JSONResponse(gen.ManagedResourcePage{Items: result, Total: int(total), Page: int(page), PageSize: int(size)}), nil
}

func (h *resourceHandler) UpdateResource(ctx context.Context, req gen.UpdateResourceRequestObject) (gen.UpdateResourceResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, domain.ErrValidation
	}
	view, err := h.svc.UpdateResource(ctx, claims.UserID, uuid.UUID(req.ResourceId).String(), service.ResourceInput{
		Title: req.Body.Title, Description: derefStr(req.Body.Description), Category: derefStr(req.Body.Category),
		CoverURL: derefStr(req.Body.CoverUrl), PriceCents: req.Body.PriceCents,
	})
	if err != nil {
		return nil, err
	}
	return gen.UpdateResource200JSONResponse(toGenManagedResource(view)), nil
}

func (h *resourceHandler) UploadResourceFile(ctx context.Context, req gen.UploadResourceFileRequestObject) (gen.UploadResourceFileResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if h.storage == nil || h.maxFileBytes <= 0 {
		return nil, fmt.Errorf("资源文件存储未配置")
	}
	if req.Body == nil {
		return nil, domain.ErrValidation
	}
	resourceID := uuid.UUID(req.ResourceId).String()
	metadata, err := storeResourceMultipartForMerchant(
		ctx, h.svc.ValidateResourceUpload, claims.UserID, resourceID,
		h.storage, req.Body, h.maxFileBytes,
	)
	if err != nil {
		return nil, err
	}
	view, err := h.svc.StartResourceScan(ctx, claims.UserID, resourceID, metadata)
	if err != nil {
		_ = h.storage.Delete(metadata.ObjectKey)
		return nil, err
	}
	if view.PreviousObjectKey != "" && view.PreviousObjectKey != metadata.ObjectKey {
		if err := h.storage.Delete(view.PreviousObjectKey); err != nil {
			logging.From(ctx).Warn("旧资源包清理失败", "resource_id", view.ID, "err", err)
		}
	}
	return gen.UploadResourceFile202JSONResponse(toGenManagedResource(view)), nil
}

func (h *resourceHandler) SubmitResource(ctx context.Context, req gen.SubmitResourceRequestObject) (gen.SubmitResourceResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.svc.SubmitResource(ctx, claims.UserID, uuid.UUID(req.ResourceId).String())
	if err != nil {
		return nil, err
	}
	return gen.SubmitResource200JSONResponse(toGenManagedResource(view)), nil
}

func (h *resourceHandler) WithdrawResource(ctx context.Context, req gen.WithdrawResourceRequestObject) (gen.WithdrawResourceResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.svc.WithdrawResource(ctx, claims.UserID, uuid.UUID(req.ResourceId).String())
	if err != nil {
		return nil, err
	}
	return gen.WithdrawResource200JSONResponse(toGenManagedResource(view)), nil
}

func (h *resourceHandler) ReviewResource(ctx context.Context, req gen.ReviewResourceRequestObject) (gen.ReviewResourceResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, domain.ErrValidation
	}
	view, err := h.svc.ReviewResource(ctx, claims.UserID, uuid.UUID(req.ResourceId).String(),
		string(req.Body.Decision), derefStr(req.Body.RejectReason), int32(req.Body.Version))
	if err != nil {
		return nil, err
	}
	return gen.ReviewResource200JSONResponse(toGenManagedResource(view)), nil
}

func (h *resourceHandler) OffShelfResource(ctx context.Context, req gen.OffShelfResourceRequestObject) (gen.OffShelfResourceResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.svc.SetResourceShelf(ctx, claims.UserID, uuid.UUID(req.ResourceId).String(), false)
	if err != nil {
		return nil, err
	}
	return gen.OffShelfResource200JSONResponse(toGenManagedResource(view)), nil
}

func (h *resourceHandler) OnShelfResource(ctx context.Context, req gen.OnShelfResourceRequestObject) (gen.OnShelfResourceResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.svc.SetResourceShelf(ctx, claims.UserID, uuid.UUID(req.ResourceId).String(), true)
	if err != nil {
		return nil, err
	}
	return gen.OnShelfResource200JSONResponse(toGenManagedResource(view)), nil
}

func (h *resourceHandler) ClaimFreeResource(ctx context.Context, req gen.ClaimFreeResourceRequestObject) (gen.ClaimFreeResourceResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.svc.ClaimFreeResource(ctx, claims.UserID, uuid.UUID(req.ResourceId).String())
	if err != nil {
		return nil, err
	}
	return gen.ClaimFreeResource200JSONResponse(toGenResourceEntitlement(view)), nil
}

func (h *resourceHandler) PurchaseResource(ctx context.Context, req gen.PurchaseResourceRequestObject) (gen.PurchaseResourceResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.svc.CreateResourceOrder(ctx, claims.UserID, uuid.UUID(req.ResourceId).String(), req.Params.IdempotencyKey)
	if err != nil {
		return nil, err
	}
	return gen.PurchaseResource201JSONResponse(toGenOrder(view)), nil
}

func (h *resourceHandler) ListMyResourceEntitlements(ctx context.Context, req gen.ListMyResourceEntitlementsRequestObject) (gen.ListMyResourceEntitlementsResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	page, size := derefInt32(req.Params.Page, 1), derefInt32(req.Params.PageSize, 20)
	items, total, err := h.svc.ListUserResourceEntitlements(ctx, claims.UserID, page, size)
	if err != nil {
		return nil, err
	}
	result := make([]gen.ResourceEntitlement, 0, len(items))
	for _, item := range items {
		result = append(result, toGenResourceEntitlement(item))
	}
	return gen.ListMyResourceEntitlements200JSONResponse(gen.ResourceEntitlementPage{Items: result, Total: int(total), Page: int(page), PageSize: int(size)}), nil
}

func (h *resourceHandler) CreateResourceDownloadTicket(ctx context.Context, req gen.CreateResourceDownloadTicketRequestObject) (gen.CreateResourceDownloadTicketResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	ticket, expiresAt, err := h.svc.CreateResourceDownloadTicket(ctx, claims.UserID, uuid.UUID(req.ResourceId).String())
	if err != nil {
		return nil, err
	}
	return gen.CreateResourceDownloadTicket201JSONResponse(gen.ResourceDownloadTicket{
		Ticket: ticket, Url: "/api/v1/resources/download", ExpiresAt: expiresAt,
	}), nil
}

func (h *resourceHandler) DownloadResourceWithTicket(ctx context.Context, req gen.DownloadResourceWithTicketRequestObject) (gen.DownloadResourceWithTicketResponseObject, error) {
	if h.storage == nil {
		return nil, fmt.Errorf("资源文件存储未配置")
	}
	file, err := h.svc.ConsumeResourceDownloadTicket(ctx, req.Params.XDownloadTicket)
	if err != nil {
		return nil, err
	}
	body, err := h.storage.Open(file.ObjectKey)
	if err != nil {
		h.svc.RecordResourceDownloadFailure(ctx, file)
		return nil, fmt.Errorf("读取已授权资源文件失败: %w", err)
	}
	return resourceDownloadResponse{
		file: body, metadata: file,
		onFailure: func() { h.svc.RecordResourceDownloadFailure(ctx, file) },
		onSuccess: func() { h.svc.RecordResourceDownloadSuccess(ctx, file) },
	}, nil
}

func toGenResourceSummary(v service.ResourceView) gen.ResourceSummary {
	return gen.ResourceSummary{
		Id: toUUID(v.ID), ProductId: toUUID(v.ProductID), SkuId: toUUID(v.SkuID),
		Title: v.Title, Description: &v.Description, Category: v.Category, CoverUrl: &v.CoverURL,
		PriceCents: gen.Money(v.PriceCents), FileSizeBytes: v.FileSizeBytes, ShopName: v.ShopName,
		CreatedAt: timePointer(v.CreatedAt), OriginalFilename: v.OriginalFilename,
		Status: gen.ResourceStatus(v.Status),
	}
}

func toGenResourceDetail(v service.ResourceView) gen.ResourceDetail {
	return gen.ResourceDetail{
		Id: toUUID(v.ID), ProductId: toUUID(v.ProductID), SkuId: toUUID(v.SkuID),
		Title: v.Title, Description: &v.Description, Category: v.Category, CoverUrl: &v.CoverURL,
		PriceCents: gen.Money(v.PriceCents), FileSizeBytes: v.FileSizeBytes, ShopName: v.ShopName,
		OriginalFilename: v.OriginalFilename, CreatedAt: timePointer(v.CreatedAt),
	}
}

func toGenManagedResource(v service.ResourceView) gen.ManagedResource {
	return gen.ManagedResource{
		Id: toUUID(v.ID), MerchantId: toUUID(v.MerchantID), ProductId: toUUID(v.ProductID), SkuId: toUUID(v.SkuID),
		Title: v.Title, Description: &v.Description, Category: v.Category, CoverUrl: &v.CoverURL,
		PriceCents: gen.Money(v.PriceCents), FileSizeBytes: v.FileSizeBytes, Status: gen.ResourceStatus(v.Status),
		ScanStatus: gen.ManagedResourceScanStatus(v.ScanStatus), ScanError: &v.ScanError,
		RejectReason: &v.RejectReason, Version: int(v.Version), ShopName: v.ShopName,
		CreatedAt: timePointer(v.CreatedAt), OriginalFilename: v.OriginalFilename,
	}
}

func toGenResourceEntitlement(v service.ResourceEntitlementView) gen.ResourceEntitlement {
	out := gen.ResourceEntitlement{
		Id: toUUID(v.ID), ResourceId: toUUID(v.ResourceID), GrantedAt: v.GrantedAt,
		RevokedAt: v.RevokedAt, Active: v.Active,
	}
	if v.OrderID != nil {
		orderID := toUUID(*v.OrderID)
		out.OrderId = &orderID
	}
	if v.Resource.ID != "" {
		resource := toGenResourceSummary(v.Resource)
		out.Resource = &resource
	}
	return out
}

func timePointer(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	return &value
}

func safeResourceFilename(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, `/\\`) || len([]rune(name)) > 255 {
		return "", domain.UserFacingf("文件名无效", domain.ErrValidation)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", domain.UserFacingf("文件名含控制字符", domain.ErrValidation)
		}
	}
	return name, nil
}

func resourceExtensionMatches(filename, detectedContentType string) error {
	expected := mime.TypeByExtension(strings.ToLower(filepath.Ext(filename)))
	if expected == "" {
		return nil
	}
	expectedType, _, _ := mime.ParseMediaType(expected)
	detectedType, _, _ := mime.ParseMediaType(detectedContentType)
	if detectedType == "application/octet-stream" || expectedType == detectedType {
		return nil
	}
	if detectedType == "application/zip" && strings.HasPrefix(expectedType, "application/vnd.openxmlformats-officedocument.") {
		return nil
	}
	return domain.UserFacingf("文件内容与扩展名不匹配", domain.ErrValidation)
}

func resourceFileType(filename string, sample []byte) (string, error) {
	filename, err := safeResourceFilename(filename)
	if err != nil {
		return "", err
	}
	if len(sample) == 0 {
		return "", domain.UserFacingf("资源文件不能为空", domain.ErrValidation)
	}
	contentType := http.DetectContentType(sample)
	if strings.EqualFold(filepath.Ext(filename), ".zip") && hasZipSignature(sample) {
		return "application/zip", nil
	}
	if err := resourceExtensionMatches(filename, contentType); err != nil {
		return "", err
	}
	return contentType, nil
}

func hasZipSignature(sample []byte) bool {
	if len(sample) < 4 || sample[0] != 'P' || sample[1] != 'K' {
		return false
	}
	return sample[2] == 3 && sample[3] == 4 || sample[2] == 5 && sample[3] == 6 || sample[2] == 7 && sample[3] == 8
}

func storeResourceMultipart(ctx context.Context, store resourceStorage.Storage, reader *multipart.Reader, maxBytes int64) (service.ResourceUploadMetadata, error) {
	if store == nil || reader == nil || maxBytes <= 0 {
		return service.ResourceUploadMetadata{}, domain.ErrValidation
	}
	part, err := reader.NextPart()
	if err != nil || part.FormName() != "file" {
		if part != nil {
			_ = part.Close()
		}
		return service.ResourceUploadMetadata{}, domain.UserFacingf("上传表单必须包含 file 字段", domain.ErrValidation)
	}
	filename, err := safeResourceFilename(part.FileName())
	if err != nil {
		_ = part.Close()
		return service.ResourceUploadMetadata{}, err
	}
	buffered := bufio.NewReaderSize(part, 512)
	sample, peekErr := buffered.Peek(512)
	if len(sample) == 0 || (peekErr != nil && !errors.Is(peekErr, io.EOF)) {
		_ = part.Close()
		return service.ResourceUploadMetadata{}, domain.UserFacingf("资源文件为空或格式无效", domain.ErrValidation)
	}
	contentType, err := resourceFileType(filename, sample)
	if err != nil {
		_ = part.Close()
		return service.ResourceUploadMetadata{}, err
	}
	key := uuid.NewString()
	hasher := sha256.New()
	counter := &countingReader{reader: buffered}
	if err := store.Put(ctx, key, io.TeeReader(counter, hasher), maxBytes); err != nil {
		_ = part.Close()
		_ = store.Delete(key)
		if counter.count > maxBytes {
			return service.ResourceUploadMetadata{}, domain.ErrPayloadTooLarge
		}
		return service.ResourceUploadMetadata{}, fmt.Errorf("写入资源隔离文件失败: %w", err)
	}
	if err := part.Close(); err != nil {
		_ = store.Delete(key)
		return service.ResourceUploadMetadata{}, domain.ErrValidation
	}
	if counter.count == 0 {
		_ = store.Delete(key)
		return service.ResourceUploadMetadata{}, domain.UserFacingf("资源文件不能为空", domain.ErrValidation)
	}
	if _, err := reader.NextPart(); !errors.Is(err, io.EOF) {
		_ = store.Delete(key)
		return service.ResourceUploadMetadata{}, domain.UserFacingf("每个资源只能上传一个下载包", domain.ErrValidation)
	}
	return service.ResourceUploadMetadata{
		ObjectKey: key, OriginalFilename: filename, ContentType: contentType,
		FileSizeBytes: counter.count, SHA256: hex.EncodeToString(hasher.Sum(nil)),
	}, nil
}

func storeResourceMultipartForMerchant(
	ctx context.Context,
	validate func(context.Context, string, string) error,
	merchantID, resourceID string,
	store resourceStorage.Storage,
	reader *multipart.Reader,
	maxBytes int64,
) (service.ResourceUploadMetadata, error) {
	if validate == nil {
		return service.ResourceUploadMetadata{}, domain.ErrValidation
	}
	if err := validate(ctx, merchantID, resourceID); err != nil {
		return service.ResourceUploadMetadata{}, err
	}
	return storeResourceMultipart(ctx, store, reader, maxBytes)
}

type countingReader struct {
	reader io.Reader
	count  int64
}

func (r *countingReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.count += int64(n)
	return n, err
}

type resourceDownloadResponse struct {
	file      io.ReadCloser
	metadata  service.ResourceDownloadFile
	onFailure func()
	onSuccess func()
}

func (r resourceDownloadResponse) VisitDownloadResourceWithTicketResponse(w http.ResponseWriter) error {
	name := strings.ReplaceAll(strings.ReplaceAll(r.metadata.OriginalFilename, "\\", "_"), "/", "_")
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": name})
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Content-Length", fmt.Sprint(r.metadata.FileSizeBytes))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, copyErr := io.Copy(w, r.file)
	closeErr := r.file.Close()
	if copyErr != nil || closeErr != nil {
		if r.onFailure != nil {
			r.onFailure()
		}
		// Headers and status are already committed. Returning an error would append a
		// JSON problem document to the truncated archive, so close the stream only.
		return nil
	}
	if r.onSuccess != nil {
		r.onSuccess()
	}
	return nil
}

var _ gen.StrictServerInterface = (*Handler)(nil)
