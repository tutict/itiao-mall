package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/tutic/itiao-mall/services/api/internal/auth"
	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/httpapi/gen"
	"github.com/tutic/itiao-mall/services/api/internal/payment"
	resourceStorage "github.com/tutic/itiao-mall/services/api/internal/resources/storage"
	"github.com/tutic/itiao-mall/services/api/internal/service"
)

// coreHandler 实现**核心交易链路**的契约方法（auth / me / products / cart /
// orders / payment / merchant / admin）。它是 Handler 的一部分，不是 Handler 本身。
//
// 拆开是为了模块化：核心方法与模块方法在同一份契约里（单一 yaml 是真源），
// 但实现必须能分开演进。模块在里程碑 B 起各自实现自己的方法，
// 由 Handler 嵌入组合（见下）。
//
// 这里刻意不做错误 → 状态码的映射：业务方法直接返回哨兵错误，
// 由 NewStrictHandlerWithOptions 的 ResponseErrorHandlerFunc 统一调用 WriteProblem。
// 映射只存在一处，加接口时不可能漏掉。
type coreHandler struct {
	svc *service.Service
}

func newCoreHandler(svc *service.Service) *coreHandler { return &coreHandler{svc: svc} }

// Handler 是最终对外暴露的 StrictServerInterface：核心 + 若干模块的嵌入组合。
//
// 用 Go 嵌入而不是把模块方法并进一个大 struct：模块的依赖构造留在自己的包里，
// 核心包不需要知道 community 有几个方法、依赖什么。
//
// 一个被当作特性用的副作用：两个模块若出现同名方法（oapi-codegen 按
// operationId 生成方法名），嵌入会产生 ambiguous selector **编译错误**。
// 这强制契约的 operationId 全局唯一 —— 而它本来就该唯一，
// 否则 TypeScript 侧的客户端方法也会互相覆盖。
//
// 里程碑 B 起在此追加模块，形如：
//
//	type Handler struct {
//		*coreHandler
//		*moduleAdminHandler
//		*community.StrictHandler
//		*video.StrictHandler
//	}
type Handler struct {
	*coreHandler
	*moduleAdminHandler
	*resourceHandler
}

// 编译期断言：契约里每条端点都必须有实现。
//
// 模块化之后这条断言比之前更重要 —— 它是"模块加了契约端点却忘了写 handler"
// 的唯一自动防线。漏一个方法，这里立刻红；没有它，
// 现象是运行期某个端点 500，而排查的人会先去看数据库。
var _ gen.StrictServerInterface = (*Handler)(nil)

func NewHandler(svc *service.Service, store resourceStorage.Storage, maxResourceFileBytes int64) *Handler {
	return &Handler{
		coreHandler:        newCoreHandler(svc),
		moduleAdminHandler: newModuleAdminHandler(svc),
		resourceHandler:    newResourceHandler(svc, store, maxResourceFileBytes),
	}
}

// mustUser 取出当前登录用户；未认证返回 ErrUnauthorized。
func mustUser(ctx context.Context) (*auth.Claims, error) {
	claims, ok := auth.FromContext(ctx)
	if !ok {
		return nil, domain.ErrUnauthorized
	}
	return claims, nil
}

// ---------- 运维 ----------

func (h *coreHandler) Healthz(_ context.Context, _ gen.HealthzRequestObject) (gen.HealthzResponseObject, error) {
	return gen.Healthz200JSONResponse{Status: "ok"}, nil
}

// ---------- 认证 ----------

func (h *coreHandler) LoginWechat(ctx context.Context, req gen.LoginWechatRequestObject) (gen.LoginWechatResponseObject, error) {
	if req.Body == nil {
		return nil, fmt.Errorf("%w: 请求体为空", auth.ErrInvalidCredentials)
	}
	sess, err := h.svc.LoginWechat(ctx, req.Body.Code, derefStr(req.Body.Nickname), derefStr(req.Body.AvatarUrl))
	if err != nil {
		return nil, err
	}
	return gen.LoginWechat200JSONResponse(toGenSession(sess)), nil
}

func (h *coreHandler) LoginMerchant(ctx context.Context, req gen.LoginMerchantRequestObject) (gen.LoginMerchantResponseObject, error) {
	if req.Body == nil {
		return nil, fmt.Errorf("%w: 请求体为空", domain.ErrInvalidCredentials)
	}
	sess, err := h.svc.LoginMerchant(ctx, req.Body.Phone, req.Body.Password)
	if err != nil {
		return nil, err
	}
	return gen.LoginMerchant200JSONResponse(toGenSession(sess)), nil
}

// LoginAdmin 管理员端登录。与 LoginMerchant 是同一套实现的两个入口，
// 差别只在各自要求的角色（见 service 层 loginWithPassword）。
func (h *coreHandler) LoginAdmin(ctx context.Context, req gen.LoginAdminRequestObject) (gen.LoginAdminResponseObject, error) {
	if req.Body == nil {
		return nil, fmt.Errorf("%w: 请求体为空", domain.ErrInvalidCredentials)
	}
	sess, err := h.svc.LoginAdmin(ctx, req.Body.Phone, req.Body.Password)
	if err != nil {
		return nil, err
	}
	return gen.LoginAdmin200JSONResponse(toGenSession(sess)), nil
}

func (h *coreHandler) RefreshToken(ctx context.Context, req gen.RefreshTokenRequestObject) (gen.RefreshTokenResponseObject, error) {
	if req.Body == nil {
		return nil, auth.ErrRefreshInvalid
	}
	sess, err := h.svc.Refresh(ctx, req.Body.RefreshToken)
	if err != nil {
		return nil, err
	}
	return gen.RefreshToken200JSONResponse(toGenSession(sess)), nil
}

func (h *coreHandler) Logout(ctx context.Context, req gen.LogoutRequestObject) (gen.LogoutResponseObject, error) {
	if req.Body != nil {
		if err := h.svc.Logout(ctx, req.Body.RefreshToken); err != nil {
			return nil, err
		}
	}
	return gen.Logout204Response{}, nil
}

// ---------- 当前用户 ----------

func (h *coreHandler) GetMe(ctx context.Context, _ gen.GetMeRequestObject) (gen.GetMeResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	user, err := h.svc.GetUser(ctx, claims.UserID)
	if err != nil {
		return nil, err
	}
	return gen.GetMe200JSONResponse(toGenUser(user)), nil
}

// ---------- 商品 ----------

// optionalUserID 取可选的登录用户：公开端点在带合法 token 时也会注入 claims
// （见 authGate 的公开路径分支），用它计算 is_favorited 这类"随登录态变化"的字段。
// 匿名或 token 无效时返回空串。
func optionalUserID(ctx context.Context) string {
	if claims, ok := auth.FromContext(ctx); ok {
		return claims.UserID
	}
	return ""
}

func (h *coreHandler) ListProducts(ctx context.Context, req gen.ListProductsRequestObject) (gen.ListProductsResponseObject, error) {
	page := derefInt32(req.Params.Page, 1)
	pageSize := derefInt32(req.Params.PageSize, 20)

	rows, total, err := h.svc.ListProducts(ctx, derefStr(req.Params.Q), derefStr(req.Params.Category), page, pageSize)
	if err != nil {
		return nil, err
	}
	// 评价聚合随行返回（rating_avg/rating_count）；收藏态只对当前登录用户查一次，
	// 匿名不查库、恒为 false。
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	favorited, err := h.svc.FavoriteProductIDs(ctx, optionalUserID(ctx), ids)
	if err != nil {
		return nil, err
	}
	items := make([]gen.ProductSummary, 0, len(rows))
	for _, r := range rows {
		items = append(items, toGenProductSummary(r, favorited[r.ID]))
	}
	return gen.ListProducts200JSONResponse{
		Items:    items,
		Total:    int(total),
		Page:     int(page),
		PageSize: int(pageSize),
	}, nil
}

func (h *coreHandler) GetProduct(ctx context.Context, req gen.GetProductRequestObject) (gen.GetProductResponseObject, error) {
	p, skus, err := h.svc.GetProduct(ctx, req.ProductId.String())
	if err != nil {
		return nil, err
	}
	favorited, err := h.svc.IsFavorite(ctx, optionalUserID(ctx), p.ID)
	if err != nil {
		return nil, err
	}
	return gen.GetProduct200JSONResponse(toGenProductDetail(p, skus, favorited)), nil
}

// ---------- 购物车 ----------

func (h *coreHandler) GetCart(ctx context.Context, _ gen.GetCartRequestObject) (gen.GetCartResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	items, total, err := h.svc.GetCart(ctx, claims.UserID)
	if err != nil {
		return nil, err
	}
	return gen.GetCart200JSONResponse(toGenCart(items, total)), nil
}

func (h *coreHandler) PutCartItem(ctx context.Context, req gen.PutCartItemRequestObject) (gen.PutCartItemResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fmt.Errorf("%w: 请求体为空", domain.ErrConflict)
	}
	if err := h.svc.PutCartItem(ctx, claims.UserID, req.SkuId.String(), int32(req.Body.Qty)); err != nil {
		return nil, err
	}
	items, total, err := h.svc.GetCart(ctx, claims.UserID)
	if err != nil {
		return nil, err
	}
	return gen.PutCartItem200JSONResponse(toGenCart(items, total)), nil
}

func (h *coreHandler) DeleteCartItem(ctx context.Context, req gen.DeleteCartItemRequestObject) (gen.DeleteCartItemResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.svc.DeleteCartItem(ctx, claims.UserID, req.SkuId.String()); err != nil {
		return nil, err
	}
	items, total, err := h.svc.GetCart(ctx, claims.UserID)
	if err != nil {
		return nil, err
	}
	return gen.DeleteCartItem200JSONResponse(toGenCart(items, total)), nil
}

// ---------- 订单 ----------

func (h *coreHandler) CreateOrder(ctx context.Context, req gen.CreateOrderRequestObject) (gen.CreateOrderResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil || len(req.Body.Items) == 0 {
		return nil, fmt.Errorf("%w: 下单明细为空", domain.ErrCartEmpty)
	}

	lines := make([]service.OrderLineInput, 0, len(req.Body.Items))
	for _, it := range req.Body.Items {
		lines = append(lines, service.OrderLineInput{SkuID: it.SkuId.String(), Qty: int32(it.Qty)})
	}

	idempotencyKey := ""
	if req.Params.IdempotencyKey != nil {
		idempotencyKey = *req.Params.IdempotencyKey
	}
	addressID := ""
	if req.Body.AddressId != nil {
		addressID = req.Body.AddressId.String()
	}

	view, err := h.svc.CreateOrderWithAddress(ctx, claims.UserID, idempotencyKey, lines, addressID)
	if err != nil {
		return nil, err
	}
	return gen.CreateOrder201JSONResponse(toGenOrder(view)), nil
}

func (h *coreHandler) ListOrders(ctx context.Context, req gen.ListOrdersRequestObject) (gen.ListOrdersResponseObject, error) {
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

	orders, total, err := h.svc.ListOrders(ctx, claims.UserID, status, page, pageSize)
	if err != nil {
		return nil, err
	}

	items := make([]gen.Order, 0, len(orders))
	for _, o := range orders {
		itemsList, err := h.svc.GetOrder(ctx, claims.UserID, o.ID)
		if err != nil {
			return nil, err
		}
		items = append(items, toGenOrder(itemsList))
	}
	return gen.ListOrders200JSONResponse{
		Items:    items,
		Total:    int(total),
		Page:     int(page),
		PageSize: int(pageSize),
	}, nil
}

func (h *coreHandler) GetOrder(ctx context.Context, req gen.GetOrderRequestObject) (gen.GetOrderResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.svc.GetOrder(ctx, claims.UserID, req.OrderId.String())
	if err != nil {
		return nil, err
	}
	return gen.GetOrder200JSONResponse(toGenOrder(view)), nil
}

// ---------- 商户入驻 ----------

// RegisterMerchant 商户自助注册。注册即建号，但入驻资料是 PENDING ——
// 在平台放行之前，除 profile 之外的商户接口都会被 merchantStatusGate 挡掉。
func (h *coreHandler) RegisterMerchant(ctx context.Context, req gen.RegisterMerchantRequestObject) (gen.RegisterMerchantResponseObject, error) {
	if req.Body == nil {
		return nil, fmt.Errorf("%w: 请求体为空", domain.ErrValidation)
	}
	sess, err := h.svc.RegisterMerchant(ctx, service.MerchantRegisterInput{
		Phone:        strings.TrimSpace(req.Body.Phone),
		Password:     req.Body.Password,
		ShopName:     strings.TrimSpace(req.Body.ShopName),
		ContactName:  strings.TrimSpace(derefStr(req.Body.ContactName)),
		ContactPhone: strings.TrimSpace(derefStr(req.Body.ContactPhone)),
	})
	if err != nil {
		return nil, err
	}
	return gen.RegisterMerchant201JSONResponse(toGenSession(sess)), nil
}

func (h *coreHandler) GetMerchantProfile(ctx context.Context, _ gen.GetMerchantProfileRequestObject) (gen.GetMerchantProfileResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.svc.GetMerchantProfile(ctx, claims.UserID)
	if err != nil {
		return nil, err
	}
	return gen.GetMerchantProfile200JSONResponse(toGenMerchantProfile(view)), nil
}

func (h *coreHandler) UpdateMerchantProfile(ctx context.Context, req gen.UpdateMerchantProfileRequestObject) (gen.UpdateMerchantProfileResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fmt.Errorf("%w: 请求体为空", domain.ErrValidation)
	}
	view, err := h.svc.UpdateMerchantProfile(ctx, claims.UserID, service.MerchantProfileInput{
		ShopName:     strings.TrimSpace(req.Body.ShopName),
		ContactName:  strings.TrimSpace(derefStr(req.Body.ContactName)),
		ContactPhone: strings.TrimSpace(derefStr(req.Body.ContactPhone)),
		Description:  strings.TrimSpace(derefStr(req.Body.Description)),
		LogoURL:      strings.TrimSpace(derefStr(req.Body.LogoUrl)),
	})
	if err != nil {
		return nil, err
	}
	return gen.UpdateMerchantProfile200JSONResponse(toGenMerchantProfile(view)), nil
}

// ---------- 平台审核 ----------

func (h *coreHandler) ListMerchants(ctx context.Context, req gen.ListMerchantsRequestObject) (gen.ListMerchantsResponseObject, error) {
	page := derefInt32(req.Params.Page, 1)
	pageSize := derefInt32(req.Params.PageSize, 20)

	status := ""
	if req.Params.Status != nil {
		status = string(*req.Params.Status)
	}

	views, total, err := h.svc.ListMerchantProfiles(ctx, status, page, pageSize)
	if err != nil {
		return nil, err
	}

	items := make([]gen.MerchantProfile, 0, len(views))
	for i := range views {
		items = append(items, toGenMerchantProfile(&views[i]))
	}
	return gen.ListMerchants200JSONResponse{
		Items:    items,
		Total:    int(total),
		Page:     int(page),
		PageSize: int(pageSize),
	}, nil
}

func (h *coreHandler) ReviewMerchant(ctx context.Context, req gen.ReviewMerchantRequestObject) (gen.ReviewMerchantResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fmt.Errorf("%w: 请求体为空", domain.ErrValidation)
	}
	view, err := h.svc.ReviewMerchant(
		ctx,
		claims.UserID,
		req.MerchantId.String(),
		string(req.Body.Decision),
		derefStr(req.Body.RejectReason),
	)
	if err != nil {
		return nil, err
	}
	return gen.ReviewMerchant200JSONResponse(toGenMerchantProfile(view)), nil
}

// ---------- 商户商品 ----------

func (h *coreHandler) ListMerchantProducts(ctx context.Context, req gen.ListMerchantProductsRequestObject) (gen.ListMerchantProductsResponseObject, error) {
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

	views, total, err := h.svc.ListMerchantProducts(ctx, claims.UserID, status, page, pageSize)
	if err != nil {
		return nil, err
	}
	items := make([]gen.MerchantProduct, 0, len(views))
	for i := range views {
		items = append(items, toGenMerchantProduct(&views[i]))
	}
	return gen.ListMerchantProducts200JSONResponse{
		Items: items, Total: int(total), Page: int(page), PageSize: int(pageSize),
	}, nil
}

func (h *coreHandler) CreateMerchantProduct(ctx context.Context, req gen.CreateMerchantProductRequestObject) (gen.CreateMerchantProductResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fmt.Errorf("%w: 请求体为空", domain.ErrValidation)
	}
	view, err := h.svc.CreateProduct(ctx, claims.UserID, toServiceProductInput(req.Body))
	if err != nil {
		return nil, err
	}
	return gen.CreateMerchantProduct201JSONResponse(toGenMerchantProduct(view)), nil
}

func (h *coreHandler) GetMerchantProduct(ctx context.Context, req gen.GetMerchantProductRequestObject) (gen.GetMerchantProductResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.svc.GetMerchantProduct(ctx, claims.UserID, req.ProductId.String())
	if err != nil {
		return nil, err
	}
	return gen.GetMerchantProduct200JSONResponse(toGenMerchantProduct(view)), nil
}

func (h *coreHandler) UpdateMerchantProduct(ctx context.Context, req gen.UpdateMerchantProductRequestObject) (gen.UpdateMerchantProductResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fmt.Errorf("%w: 请求体为空", domain.ErrValidation)
	}
	view, err := h.svc.UpdateProduct(ctx, claims.UserID, req.ProductId.String(), toServiceProductInput(req.Body))
	if err != nil {
		return nil, err
	}
	return gen.UpdateMerchantProduct200JSONResponse(toGenMerchantProduct(view)), nil
}

func (h *coreHandler) DeleteMerchantProduct(ctx context.Context, req gen.DeleteMerchantProductRequestObject) (gen.DeleteMerchantProductResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.svc.DeleteProduct(ctx, claims.UserID, req.ProductId.String()); err != nil {
		return nil, err
	}
	return gen.DeleteMerchantProduct204Response{}, nil
}

// 四个状态流转动作的 handler 形状完全一样，抽成一个辅助。
//
// 抽出来的收益是"回 200 + 读回详情"这条链只存在一份：
// 之前入驻审核的 CAS 分散在两处，那种重复的代价是"有一处忘了读回"，
// 而响应里就会缺字段，客户端按缺字段的分支渲染出一个空页面。
func merchantProductAction(
	ctx context.Context, h *coreHandler, userID, productID string,
	action func(context.Context, string, string) (*service.ProductView, error),
) (gen.MerchantProduct, error) {
	view, err := action(ctx, userID, productID)
	if err != nil {
		return gen.MerchantProduct{}, err
	}
	return toGenMerchantProduct(view), nil
}

func (h *coreHandler) SubmitMerchantProduct(ctx context.Context, req gen.SubmitMerchantProductRequestObject) (gen.SubmitMerchantProductResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	product, err := merchantProductAction(ctx, h, claims.UserID, req.ProductId.String(), h.svc.SubmitProduct)
	if err != nil {
		return nil, err
	}
	return gen.SubmitMerchantProduct200JSONResponse(product), nil
}

func (h *coreHandler) WithdrawMerchantProduct(ctx context.Context, req gen.WithdrawMerchantProductRequestObject) (gen.WithdrawMerchantProductResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	product, err := merchantProductAction(ctx, h, claims.UserID, req.ProductId.String(), h.svc.WithdrawProduct)
	if err != nil {
		return nil, err
	}
	return gen.WithdrawMerchantProduct200JSONResponse(product), nil
}

func (h *coreHandler) OffShelfMerchantProduct(ctx context.Context, req gen.OffShelfMerchantProductRequestObject) (gen.OffShelfMerchantProductResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	product, err := merchantProductAction(ctx, h, claims.UserID, req.ProductId.String(), h.svc.OffShelfProduct)
	if err != nil {
		return nil, err
	}
	return gen.OffShelfMerchantProduct200JSONResponse(product), nil
}

func (h *coreHandler) OnShelfMerchantProduct(ctx context.Context, req gen.OnShelfMerchantProductRequestObject) (gen.OnShelfMerchantProductResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	product, err := merchantProductAction(ctx, h, claims.UserID, req.ProductId.String(), h.svc.OnShelfProduct)
	if err != nil {
		return nil, err
	}
	return gen.OnShelfMerchantProduct200JSONResponse(product), nil
}

// ---------- 商品审核 ----------

func (h *coreHandler) ListProductsForReview(ctx context.Context, req gen.ListProductsForReviewRequestObject) (gen.ListProductsForReviewResponseObject, error) {
	page := derefInt32(req.Params.Page, 1)
	pageSize := derefInt32(req.Params.PageSize, 20)
	status := ""
	if req.Params.Status != nil {
		status = string(*req.Params.Status)
	}

	views, total, err := h.svc.ListProductsForReview(ctx, status, page, pageSize)
	if err != nil {
		return nil, err
	}
	items := make([]gen.ReviewProduct, 0, len(views))
	for i := range views {
		items = append(items, toGenReviewProduct(&views[i]))
	}
	return gen.ListProductsForReview200JSONResponse{
		Items: items, Total: int(total), Page: int(page), PageSize: int(pageSize),
	}, nil
}

func (h *coreHandler) GetProductForReview(ctx context.Context, req gen.GetProductForReviewRequestObject) (gen.GetProductForReviewResponseObject, error) {
	view, err := h.svc.GetProductForReview(ctx, req.ProductId.String())
	if err != nil {
		return nil, err
	}
	return gen.GetProductForReview200JSONResponse(toGenReviewProduct(view)), nil
}

func (h *coreHandler) ReviewProduct(ctx context.Context, req gen.ReviewProductRequestObject) (gen.ReviewProductResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fmt.Errorf("%w: 请求体为空", domain.ErrValidation)
	}
	view, err := h.svc.ReviewProduct(
		ctx, claims.UserID, req.ProductId.String(),
		string(req.Body.Decision), derefStr(req.Body.RejectReason),
	)
	if err != nil {
		return nil, err
	}
	return gen.ReviewProduct200JSONResponse(toGenReviewProduct(view)), nil
}

// ---------- 支付 ----------

func (h *coreHandler) PrepayOrder(ctx context.Context, req gen.PrepayOrderRequestObject) (gen.PrepayOrderResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	out, order, err := h.svc.Prepay(ctx, claims.UserID, req.OrderId.String())
	if err != nil {
		return nil, err
	}

	prepayID := out.PrepayID
	return gen.PrepayOrder200JSONResponse{
		OrderId:     toUUID(order.ID),
		OrderNo:     order.OrderNo,
		Provider:    gen.PrepayResultProvider(out.Provider),
		PrepayId:    &prepayID,
		AmountCents: gen.Money(order.TotalCents),
		Params:      out.Params,
	}, nil
}

// MockPayNotify 是 mock 支付专用入口：把请求体重新序列化后交给 provider 的
// ParseNotify 处理，这样"解析 → 幂等 → 改单"走的是与真实回调完全相同的那条路径，
// 而不是另开一条捷径（捷径测不出真问题）。
func (h *coreHandler) MockPayNotify(ctx context.Context, req gen.MockPayNotifyRequestObject) (gen.MockPayNotifyResponseObject, error) {
	if req.Body == nil || req.Body.OrderNo == "" {
		return nil, fmt.Errorf("%w: 缺少 order_no", payment.ErrInvalidNotify)
	}
	body, err := json.Marshal(map[string]any{
		"order_no":     req.Body.OrderNo,
		"amount_cents": int64(req.Body.AmountCents),
	})
	if err != nil {
		// 原文只进日志：不拼进返回的 error，否则 json.Marshal 的错误会带着
		// 内部类型信息一路走到 WriteProblem（那里只外泄显式声明过的文案）。
		slog.Error("构造支付回调报文失败", slog.Any("err", err))
		return nil, fmt.Errorf("%w: 构造回调报文失败", payment.ErrInvalidNotify)
	}

	res, err := h.svc.HandleNotify(ctx, body, http.Header{})
	if err != nil {
		return nil, err
	}
	return gen.MockPayNotify200JSONResponse{
		Handled: res.Handled,
		OrderNo: res.OrderNo,
		Status:  gen.OrderStatus(res.Status),
	}, nil
}
