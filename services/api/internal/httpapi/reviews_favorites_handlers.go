package httpapi

import (
	"context"
	"fmt"

	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/httpapi/gen"
	"github.com/tutic/itiao-mall/services/api/internal/service"
)

// 商品评价与收藏（P0-7）。

// ---------- 评价 ----------

// ListProductReviews 是公开端点：未登录可读，不需要 claims。
func (h *coreHandler) ListProductReviews(ctx context.Context, req gen.ListProductReviewsRequestObject) (gen.ListProductReviewsResponseObject, error) {
	page := derefInt32(req.Params.Page, 1)
	pageSize := derefInt32(req.Params.PageSize, 20)
	view, err := h.svc.ListProductReviews(ctx, req.ProductId.String(), page, pageSize)
	if err != nil {
		return nil, err
	}
	items := make([]gen.PublicProductReview, 0, len(view.Items))
	for _, rv := range view.Items {
		items = append(items, toGenPublicProductReview(rv))
	}
	return gen.ListProductReviews200JSONResponse{
		Items:     items,
		Total:     int(view.Total),
		Page:      int(page),
		PageSize:  int(pageSize),
		RatingAvg: view.RatingAvg,
	}, nil
}

// CreateOrderReview 仅登录用户可调；订单归属、状态与明细归属都在 service 层裁决。
func (h *coreHandler) CreateOrderReview(ctx context.Context, req gen.CreateOrderReviewRequestObject) (gen.CreateOrderReviewResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fmt.Errorf("%w: 请求体不能为空", domain.ErrValidation)
	}
	view, err := h.svc.CreateOrderReview(ctx, claims.UserID, req.OrderId.String(), service.ReviewInput{
		OrderItemID: req.Body.OrderItemId.String(),
		Rating:      req.Body.Rating,
		Content:     derefStr(req.Body.Content),
	})
	if err != nil {
		return nil, err
	}
	return gen.CreateOrderReview201JSONResponse(toGenProductReview(*view)), nil
}

// ---------- 收藏 ----------

func (h *coreHandler) ListFavorites(ctx context.Context, req gen.ListFavoritesRequestObject) (gen.ListFavoritesResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	page := derefInt32(req.Params.Page, 1)
	pageSize := derefInt32(req.Params.PageSize, 20)
	rows, total, err := h.svc.ListFavorites(ctx, claims.UserID, page, pageSize)
	if err != nil {
		return nil, err
	}
	items := make([]gen.FavoriteItem, 0, len(rows))
	for _, r := range rows {
		cat := r.Category
		cover := r.CoverUrl
		items = append(items, gen.FavoriteItem{
			Product: gen.ProductSummary{
				Id:          toUUID(r.ID),
				Title:       r.Title,
				CoverUrl:    &cover,
				Category:    &cat,
				PriceCents:  gen.Money(r.MinPriceCents),
				Status:      gen.ProductSummaryStatus(r.Status),
				RatingAvg:   r.RatingAvg,
				RatingCount: int(r.RatingCount),
				// 我的收藏列表里的每一条按定义都是已收藏（即使商品后来下架，
				// 这里仍如实反映"你收藏过它"）。
				IsFavorited: true,
			},
			FavoritedAt: r.FavoritedAt.Time,
		})
	}
	return gen.ListFavorites200JSONResponse{
		Items:    items,
		Total:    int(total),
		Page:     int(page),
		PageSize: int(pageSize),
	}, nil
}

// AddFavorite 幂等：收藏成功（或本来就已收藏）都回 200 {favorited:true}。
func (h *coreHandler) AddFavorite(ctx context.Context, req gen.AddFavoriteRequestObject) (gen.AddFavoriteResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.svc.AddFavorite(ctx, claims.UserID, req.ProductId.String()); err != nil {
		return nil, err
	}
	return gen.AddFavorite200JSONResponse{
		ProductId: req.ProductId,
		Favorited: true,
	}, nil
}

// RemoveFavorite 幂等：没收藏过也回 200 {favorited:false}。
func (h *coreHandler) RemoveFavorite(ctx context.Context, req gen.RemoveFavoriteRequestObject) (gen.RemoveFavoriteResponseObject, error) {
	claims, err := mustUser(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.svc.RemoveFavorite(ctx, claims.UserID, req.ProductId.String()); err != nil {
		return nil, err
	}
	return gen.RemoveFavorite200JSONResponse{
		ProductId: req.ProductId,
		Favorited: false,
	}, nil
}
