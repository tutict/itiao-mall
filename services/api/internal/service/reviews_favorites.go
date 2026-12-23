package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/repo"
)

// 商品评价与收藏（P0-7）。

// maxReviewContentRunes 是评价内容上限（按字符数而非字节数：中文一条 3 字节，
// 用 len() 会把 333 个汉字就拦掉）。与迁移 0008 的 char_length CHECK 对齐。
const maxReviewContentRunes = 1000

// ReviewInput 是提交评价的领域输入。OrderItemID 必须是该订单下的一条明细。
type ReviewInput struct {
	OrderItemID string
	Rating      int
	Content     string
}

// ReviewView 是评价在传输层的完整展示形态。
//   - OrderItemID 只在创建响应与订单详情里填充（供前端按明细标记已评）；
//     公开评价列表不填 —— 匿名读模型不返回其他用户的订单明细主键；
//   - ProductID 在创建时由调用方/明细归属补齐；
//   - SkuName 是下单时的规格名快照（order_items.title_snapshot）；
//   - 刻意不含 UserID：对外的评价列表不暴露评价人身份。
type ReviewView struct {
	ID          string
	OrderItemID string
	ProductID   string
	Rating      int
	Content     string
	SkuName     string
	CreatedAt   time.Time
}

// ProductReviewPageView 是商品评价分页 + 聚合均分。
// Total 同时就是该商品的评价条数（与 ProductSummary.rating_count 同一口径）。
type ProductReviewPageView struct {
	Items     []ReviewView
	Total     int64
	RatingAvg float64
}

// CreateOrderReview 为已完成订单的某条明细写入一条评价。
//
// 四道闸按顺序：
//  1. 评分 1–5、内容 ≤1000 字（纯校验，不碰库）；
//  2. 订单必须属于当前用户（GetOrderForUser，跨用户/不存在都是 404）；
//  3. 订单状态必须是 COMPLETED（否则 409，提前评价 = 刷评价）；
//  4. 明细必须属于该订单（GetOrderItemForReview，拿别的订单的明细 ID 回 404）；
//  5. 一明细一评由 order_item_id 唯一约束兜底，并发重复提交翻 409。
func (s *Service) CreateOrderReview(ctx context.Context, userID, orderID string, in ReviewInput) (*ReviewView, error) {
	if in.Rating < 1 || in.Rating > 5 {
		return nil, domain.UserFacingf("评分需在 1–5 星之间", domain.ErrValidation)
	}
	content := strings.TrimSpace(in.Content)
	if utf8.RuneCountInString(content) > maxReviewContentRunes {
		return nil, domain.UserFacingf("评价内容不能超过 1000 字", domain.ErrValidation)
	}

	order, err := s.Q.GetOrderForUser(ctx, repo.GetOrderForUserParams{ID: orderID, UserID: userID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("查询订单失败: %w", err)
	}
	if order.Status != string(domain.OrderCompleted) {
		return nil, domain.UserFacingf("订单完成后才能评价", domain.ErrInvalidTransition)
	}

	item, err := s.Q.GetOrderItemForReview(ctx, repo.GetOrderItemForReviewParams{
		OrderItemID: in.OrderItemID,
		OrderID:     order.ID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("查询订单明细失败: %w", err)
	}

	review, err := s.Q.CreateProductReview(ctx, repo.CreateProductReviewParams{
		OrderItemID: item.OrderItemID,
		OrderID:     order.ID,
		ProductID:   item.ProductID,
		UserID:      userID,
		Rating:      int16(in.Rating),
		Content:     content,
	})
	if err != nil {
		if isUniqueViolation(err) {
			return nil, domain.UserFacingf("该商品已评价过", domain.ErrConflict)
		}
		return nil, fmt.Errorf("创建评价失败: %w", err)
	}

	return &ReviewView{
		ID:          review.ID,
		OrderItemID: review.OrderItemID,
		ProductID:   review.ProductID,
		Rating:      int(review.Rating),
		Content:     review.Content,
		SkuName:     item.SkuName,
		CreatedAt:   review.CreatedAt.Time,
	}, nil
}

// ListProductReviews 公开分页读取某商品的评价与聚合均分。
// 商品不存在（或不是目录里的实物商品）返回 ErrNotFound，而不是空列表 ——
// 空列表会让客户端以为"这个商品还没人评价"。
func (s *Service) ListProductReviews(ctx context.Context, productID string, page, pageSize int32) (*ProductReviewPageView, error) {
	if _, err := s.Q.GetProductByID(ctx, productID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("查询商品失败: %w", err)
	}

	lim, off := normalizePage(page, pageSize)
	rows, err := s.Q.ListProductReviews(ctx, repo.ListProductReviewsParams{
		ProductID: productID, Lim: lim, Off: off,
	})
	if err != nil {
		return nil, fmt.Errorf("查询商品评价失败: %w", err)
	}
	stats, err := s.Q.ProductReviewStats(ctx, productID)
	if err != nil {
		return nil, fmt.Errorf("统计商品评价失败: %w", err)
	}

	items := make([]ReviewView, 0, len(rows))
	for _, r := range rows {
		// 刻意不填 OrderItemID：这是匿名可读的公开列表，不暴露其他用户的订单明细主键。
		items = append(items, ReviewView{
			ID:        r.ID,
			ProductID: productID,
			Rating:    int(r.Rating),
			Content:   r.Content,
			SkuName:   r.SkuName,
			CreatedAt: r.CreatedAt.Time,
		})
	}
	return &ProductReviewPageView{Items: items, Total: stats.Total, RatingAvg: stats.AverageRating}, nil
}

// ListOrderReviews 列出本单已有评价（按 order_item_id 供前端标记已评明细）。
func (s *Service) ListOrderReviews(ctx context.Context, orderID string) ([]ReviewView, error) {
	rows, err := s.Q.ListOrderReviews(ctx, orderID)
	if err != nil {
		return nil, fmt.Errorf("查询订单评价失败: %w", err)
	}
	out := make([]ReviewView, 0, len(rows))
	for _, r := range rows {
		out = append(out, ReviewView{
			ID:          r.ID,
			OrderItemID: r.OrderItemID,
			ProductID:   r.ProductID,
			Rating:      int(r.Rating),
			Content:     r.Content,
			CreatedAt:   r.CreatedAt.Time,
		})
	}
	return out, nil
}

// ============ 收藏 ============

// ensurePhysicalCatalogProduct 确认商品存在于目录（GetProductByID 自带
// delivery_type='PHYSICAL' 过滤）：不存在或为数字资源都返回 ErrNotFound。
func (s *Service) ensurePhysicalCatalogProduct(ctx context.Context, productID string) error {
	if _, err := s.Q.GetProductByID(ctx, productID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrNotFound
		}
		return fmt.Errorf("查询商品失败: %w", err)
	}
	return nil
}

// AddFavorite 幂等收藏：重复收藏不报错、不刷新收藏时间。
// 数字资源不在商品目录里（GetProductByID 只认 PHYSICAL），统一回 404。
func (s *Service) AddFavorite(ctx context.Context, userID, productID string) error {
	if err := s.ensurePhysicalCatalogProduct(ctx, productID); err != nil {
		return err
	}
	if _, err := s.Q.AddFavorite(ctx, repo.AddFavoriteParams{UserID: userID, ProductID: productID}); err != nil {
		return fmt.Errorf("收藏商品失败: %w", err)
	}
	return nil
}

// RemoveFavorite 幂等取消收藏：没收藏过也成功（状态已经是"未收藏"）。
func (s *Service) RemoveFavorite(ctx context.Context, userID, productID string) error {
	if err := s.ensurePhysicalCatalogProduct(ctx, productID); err != nil {
		return err
	}
	if _, err := s.Q.RemoveFavorite(ctx, repo.RemoveFavoriteParams{UserID: userID, ProductID: productID}); err != nil {
		return fmt.Errorf("取消收藏失败: %w", err)
	}
	return nil
}

// IsFavorite 查询单个商品是否被该用户收藏；匿名（userID 为空）恒为 false。
func (s *Service) IsFavorite(ctx context.Context, userID, productID string) (bool, error) {
	if userID == "" {
		return false, nil
	}
	fav, err := s.Q.IsFavorite(ctx, repo.IsFavoriteParams{UserID: userID, ProductID: productID})
	if err != nil {
		return false, fmt.Errorf("查询收藏状态失败: %w", err)
	}
	return fav, nil
}

// FavoriteProductIDs 一次取回一页商品里当前用户已收藏的那些（避免列表 N+1 查询）。
// 匿名用户不查库，直接返回空集合。
func (s *Service) FavoriteProductIDs(ctx context.Context, userID string, productIDs []string) (map[string]bool, error) {
	out := make(map[string]bool, len(productIDs))
	if userID == "" || len(productIDs) == 0 {
		return out, nil
	}
	ids, err := s.Q.ListFavoriteProductIDs(ctx, repo.ListFavoriteProductIDsParams{
		UserID: userID, ProductIds: productIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("查询收藏集合失败: %w", err)
	}
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// ListFavorites 我的收藏分页（只含目录里的实物商品，按收藏时间倒序）。
func (s *Service) ListFavorites(ctx context.Context, userID string, page, pageSize int32) ([]repo.ListFavoritesForUserRow, int64, error) {
	lim, off := normalizePage(page, pageSize)
	rows, err := s.Q.ListFavoritesForUser(ctx, repo.ListFavoritesForUserParams{
		UserID: userID, Lim: lim, Off: off,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("查询收藏列表失败: %w", err)
	}
	total, err := s.Q.CountFavoritesForUser(ctx, userID)
	if err != nil {
		return nil, 0, fmt.Errorf("统计收藏数失败: %w", err)
	}
	return rows, total, nil
}
