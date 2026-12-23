package httpapi

import (
	"context"
	"fmt"

	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/httpapi/gen"
)

// 履约与退款售后（P0-2 / P0-3 / P0-4）的核心契约方法。
// 错误映射与其他 handler 一致：业务层返回哨兵错误，由 WriteProblem 统一映射状态码。

// ---------- 用户端：取消 / 确认收货 / 退款申请 ----------

func (h *coreHandler) CancelOrder(ctx context.Context, req gen.CancelOrderRequestObject) (gen.CancelOrderResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.svc.CancelOrder(ctx, claims.UserID, req.OrderId.String())
	if err != nil {
		return nil, err
	}
	return gen.CancelOrder200JSONResponse(toGenOrder(view)), nil
}

func (h *coreHandler) ConfirmOrder(ctx context.Context, req gen.ConfirmOrderRequestObject) (gen.ConfirmOrderResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.svc.ConfirmOrder(ctx, claims.UserID, req.OrderId.String())
	if err != nil {
		return nil, err
	}
	return gen.ConfirmOrder200JSONResponse(toGenOrder(view)), nil
}

func (h *coreHandler) GetOrderRefund(ctx context.Context, req gen.GetOrderRefundRequestObject) (gen.GetOrderRefundResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	refund, err := h.svc.GetOrderRefund(ctx, claims.UserID, req.OrderId.String())
	if err != nil {
		return nil, err
	}
	return gen.GetOrderRefund200JSONResponse(toGenOrderRefund(*refund)), nil
}

func (h *coreHandler) RequestOrderRefund(ctx context.Context, req gen.RequestOrderRefundRequestObject) (gen.RequestOrderRefundResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fmt.Errorf("%w: 请求体为空", domain.ErrValidation)
	}
	refund, err := h.svc.RequestOrderRefund(ctx, claims.UserID, req.OrderId.String(), req.Body.Reason)
	if err != nil {
		return nil, err
	}
	return gen.RequestOrderRefund201JSONResponse(toGenOrderRefund(*refund)), nil
}

// ---------- 商户端：订单 / 发货 / 退款裁决 ----------

func (h *coreHandler) ListMerchantOrders(ctx context.Context, req gen.ListMerchantOrdersRequestObject) (gen.ListMerchantOrdersResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	page := derefInt32(req.Params.Page, 1)
	pageSize := derefInt32(req.Params.PageSize, 20)
	status := ""
	if req.Params.Status != nil {
		status = string(*req.Params.Status)
	}
	views, total, err := h.svc.ListMerchantOrders(ctx, claims.UserID, status, page, pageSize)
	if err != nil {
		return nil, err
	}
	items := make([]gen.Order, 0, len(views))
	for i := range views {
		items = append(items, toGenOrder(&views[i]))
	}
	return gen.ListMerchantOrders200JSONResponse{
		Items: items, Total: int(total), Page: int(page), PageSize: int(pageSize),
	}, nil
}

func (h *coreHandler) GetMerchantOrder(ctx context.Context, req gen.GetMerchantOrderRequestObject) (gen.GetMerchantOrderResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.svc.GetMerchantOrder(ctx, claims.UserID, req.OrderId.String())
	if err != nil {
		return nil, err
	}
	return gen.GetMerchantOrder200JSONResponse(toGenOrder(view)), nil
}

func (h *coreHandler) ShipMerchantOrder(ctx context.Context, req gen.ShipMerchantOrderRequestObject) (gen.ShipMerchantOrderResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fmt.Errorf("%w: 请求体为空", domain.ErrValidation)
	}
	view, err := h.svc.ShipOrder(ctx, claims.UserID, req.OrderId.String(), req.Body.Carrier, req.Body.TrackingNo)
	if err != nil {
		return nil, err
	}
	return gen.ShipMerchantOrder200JSONResponse(toGenOrder(view)), nil
}

func (h *coreHandler) ListMerchantRefunds(ctx context.Context, req gen.ListMerchantRefundsRequestObject) (gen.ListMerchantRefundsResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	page := derefInt32(req.Params.Page, 1)
	pageSize := derefInt32(req.Params.PageSize, 20)
	var statuses []string
	if req.Params.Status != nil {
		for _, st := range *req.Params.Status {
			statuses = append(statuses, string(st))
		}
	}
	refunds, total, err := h.svc.ListMerchantRefunds(ctx, claims.UserID, statuses, page, pageSize)
	if err != nil {
		return nil, err
	}
	items := make([]gen.OrderRefund, 0, len(refunds))
	for i := range refunds {
		items = append(items, toGenOrderRefund(refunds[i]))
	}
	return gen.ListMerchantRefunds200JSONResponse{
		Items: items, Total: int(total), Page: int(page), PageSize: int(pageSize),
	}, nil
}

func (h *coreHandler) ReviewMerchantRefund(ctx context.Context, req gen.ReviewMerchantRefundRequestObject) (gen.ReviewMerchantRefundResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fmt.Errorf("%w: 请求体为空", domain.ErrValidation)
	}
	refund, err := h.svc.ReviewMerchantRefund(ctx, claims.UserID, req.RefundId.String(),
		string(req.Body.Decision), derefStr(req.Body.RejectReason))
	if err != nil {
		return nil, err
	}
	return gen.ReviewMerchantRefund200JSONResponse(toGenOrderRefund(*refund)), nil
}

// ---------- 平台端：退款裁决 ----------

func (h *coreHandler) ListAdminRefunds(ctx context.Context, req gen.ListAdminRefundsRequestObject) (gen.ListAdminRefundsResponseObject, error) {
	page := derefInt32(req.Params.Page, 1)
	pageSize := derefInt32(req.Params.PageSize, 20)
	var statuses []string
	if req.Params.Status != nil {
		for _, st := range *req.Params.Status {
			statuses = append(statuses, string(st))
		}
	}
	refunds, total, err := h.svc.ListAdminRefunds(ctx, statuses, page, pageSize)
	if err != nil {
		return nil, err
	}
	items := make([]gen.OrderRefund, 0, len(refunds))
	for i := range refunds {
		items = append(items, toGenOrderRefund(refunds[i]))
	}
	return gen.ListAdminRefunds200JSONResponse{
		Items: items, Total: int(total), Page: int(page), PageSize: int(pageSize),
	}, nil
}

func (h *coreHandler) ReviewAdminRefund(ctx context.Context, req gen.ReviewAdminRefundRequestObject) (gen.ReviewAdminRefundResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fmt.Errorf("%w: 请求体为空", domain.ErrValidation)
	}
	refund, err := h.svc.ReviewAdminRefund(ctx, claims.UserID, req.RefundId.String(),
		string(req.Body.Decision), derefStr(req.Body.RejectReason))
	if err != nil {
		return nil, err
	}
	return gen.ReviewAdminRefund200JSONResponse(toGenOrderRefund(*refund)), nil
}
