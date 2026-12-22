package httpapi

import (
	"context"
	"fmt"

	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/httpapi/gen"
	"github.com/tutic/itiao-mall/services/api/internal/repo"
	"github.com/tutic/itiao-mall/services/api/internal/service"
)

// 收货地址簿（P0-7）。全部是用户端接口：只操作当前登录用户自己的地址，
// 跨用户访问由 service 层按 (id, user_id) 查询后返回 ErrNotFound（404，不泄露存在性）。
func toGenAddress(a repo.UserAddress) gen.Address {
	return gen.Address{
		Id:            toUUID(a.ID),
		RecipientName: a.RecipientName,
		Phone:         a.Phone,
		Region:        a.Region,
		Detail:        a.Detail,
		IsDefault:     a.IsDefault,
		CreatedAt:     a.CreatedAt.Time,
		UpdatedAt:     a.UpdatedAt.Time,
	}
}

func addressInput(recipientName, phone string, region *string, detail string, isDefault bool) service.AddressInput {
	r := ""
	if region != nil {
		r = *region
	}
	return service.AddressInput{
		RecipientName: recipientName,
		Phone:         phone,
		Region:        r,
		Detail:        detail,
		IsDefault:     isDefault,
	}
}

func (h *coreHandler) ListAddresses(ctx context.Context, _ gen.ListAddressesRequestObject) (gen.ListAddressesResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	items, err := h.svc.ListAddresses(ctx, claims.UserID)
	if err != nil {
		return nil, err
	}
	out := make([]gen.Address, 0, len(items))
	for _, a := range items {
		out = append(out, toGenAddress(a))
	}
	return gen.ListAddresses200JSONResponse{Items: out}, nil
}

func (h *coreHandler) CreateAddress(ctx context.Context, req gen.CreateAddressRequestObject) (gen.CreateAddressResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fmt.Errorf("%w: 请求体不能为空", domain.ErrValidation)
	}
	isDefault := req.Body.IsDefault != nil && *req.Body.IsDefault
	addr, err := h.svc.CreateAddress(ctx, claims.UserID,
		addressInput(req.Body.RecipientName, req.Body.Phone, req.Body.Region, req.Body.Detail, isDefault))
	if err != nil {
		return nil, err
	}
	return gen.CreateAddress201JSONResponse(toGenAddress(addr)), nil
}

func (h *coreHandler) UpdateAddress(ctx context.Context, req gen.UpdateAddressRequestObject) (gen.UpdateAddressResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fmt.Errorf("%w: 请求体不能为空", domain.ErrValidation)
	}
	addr, err := h.svc.UpdateAddress(ctx, claims.UserID, req.AddressId.String(),
		addressInput(req.Body.RecipientName, req.Body.Phone, req.Body.Region, req.Body.Detail, false))
	if err != nil {
		return nil, err
	}
	return gen.UpdateAddress200JSONResponse(toGenAddress(addr)), nil
}

func (h *coreHandler) DeleteAddress(ctx context.Context, req gen.DeleteAddressRequestObject) (gen.DeleteAddressResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.svc.DeleteAddress(ctx, claims.UserID, req.AddressId.String()); err != nil {
		return nil, err
	}
	return gen.DeleteAddress204Response{}, nil
}

func (h *coreHandler) SetDefaultAddress(ctx context.Context, req gen.SetDefaultAddressRequestObject) (gen.SetDefaultAddressResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	addr, err := h.svc.SetDefaultAddress(ctx, claims.UserID, req.AddressId.String())
	if err != nil {
		return nil, err
	}
	return gen.SetDefaultAddress200JSONResponse(toGenAddress(addr)), nil
}
