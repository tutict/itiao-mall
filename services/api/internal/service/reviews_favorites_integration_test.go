package service_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/service"
)

// P0-7 商品评价与收藏。
//
// 这些用例钉住的不变量：
//  1. 只有 COMPLETED 订单的明细可评（其它状态 409），评分 1–5、内容 ≤1000 字（400）。
//  2. 只能评自己的订单；明细必须属于该订单（跨用户/跨订单都是 404）。
//  3. 一条明细只能评一次：重复提交（含并发，靠唯一约束）回 409。
//  4. 商品详情/列表返回的 rating_avg/rating_count 与评价表一致；公开评价列表不暴露 user_id。
//  5. 收藏幂等（重复收藏/重复取消都成功），跨用户隔离，数字资源与不存在商品 404。
//  6. GetOrder 返回本单评价，供前端按 order_item_id 标记已评。

func productIDForSku(t *testing.T, pool *pgxpool.Pool, skuID string) string {
	t.Helper()
	var productID string
	if err := pool.QueryRow(context.Background(), `SELECT product_id FROM skus WHERE id = $1`, skuID).Scan(&productID); err != nil {
		t.Fatalf("查询 SKU 所属商品失败: %v", err)
	}
	return productID
}

// completedOrderFor 走完整链路把订单推到 COMPLETED：下单 → 支付回调 → 商户发货 → 用户确认收货。
func completedOrderFor(t *testing.T, svc *service.Service, pool *pgxpool.Pool, userID, skuID string, qty int32) *service.OrderView {
	t.Helper()
	ctx := context.Background()
	view, err := svc.CreateOrder(ctx, userID, "", []service.OrderLineInput{{SkuID: skuID, Qty: qty}})
	if err != nil {
		t.Fatalf("下单失败: %v", err)
	}
	payOrder(t, svc, view)
	if _, err := svc.ShipOrder(ctx, merchantIDForSku(t, pool, skuID), view.Order.ID, "测试快递", "TRK-"+view.Order.OrderNo); err != nil {
		t.Fatalf("商户发货失败: %v", err)
	}
	done, err := svc.ConfirmOrder(ctx, userID, view.Order.ID)
	if err != nil {
		t.Fatalf("确认收货失败: %v", err)
	}
	return done
}

func TestReview_CreateRulesAndAggregates(t *testing.T) {
	svc, pool := newTestService(t)
	ctx := context.Background()
	skuID, userA := seedStockFixture(t, pool, 20)
	cleanupOrdersForUser(t, pool, userA)
	productID := productIDForSku(t, pool, skuID)
	userB := insertUser(t, pool, "user")

	// 未完成订单（CREATED/PENDING_PAYMENT）不可评。
	pending, err := svc.CreateOrder(ctx, userA, "", []service.OrderLineInput{{SkuID: skuID, Qty: 1}})
	if err != nil {
		t.Fatalf("下单失败: %v", err)
	}
	if _, err := svc.CreateOrderReview(ctx, userA, pending.Order.ID, service.ReviewInput{
		OrderItemID: pending.Items[0].ID, Rating: 5, Content: "提前评价",
	}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("未完成订单评价错误 = %v，want ErrInvalidTransition", err)
	}

	// 完成一单：两条不同订单明细（两单同一 SKU）各自可评。
	done1 := completedOrderFor(t, svc, pool, userA, skuID, 1)
	done2 := completedOrderFor(t, svc, pool, userA, skuID, 1)
	item1, item2 := done1.Items[0].ID, done2.Items[0].ID

	// 参数校验：越界评分与超长内容（含中文按字符数而非字节数计）。
	for _, tc := range []struct {
		name string
		in   service.ReviewInput
	}{
		{"评分 0", service.ReviewInput{OrderItemID: item1, Rating: 0}},
		{"评分 6", service.ReviewInput{OrderItemID: item1, Rating: 6}},
		{"内容超 1000 字", service.ReviewInput{OrderItemID: item1, Rating: 5, Content: strings.Repeat("好", 1001)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.CreateOrderReview(ctx, userA, done1.Order.ID, tc.in); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("错误 = %v，want ErrValidation", err)
			}
		})
	}
	// 非法输入一条都不能落库。
	if page, err := svc.ListProductReviews(ctx, productID, 1, 20); err != nil || page.Total != 0 {
		t.Fatalf("非法输入不应写入评价：total=%d err=%v", page.Total, err)
	}

	// 跨用户订单 / 不存在的订单 → 404；明细不属于该订单 → 404。
	if _, err := svc.CreateOrderReview(ctx, userB, done1.Order.ID, service.ReviewInput{OrderItemID: item1, Rating: 5}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("跨用户评价错误 = %v，want ErrNotFound", err)
	}
	if _, err := svc.CreateOrderReview(ctx, userA, uuid.NewString(), service.ReviewInput{OrderItemID: item1, Rating: 5}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("不存在订单评价错误 = %v，want ErrNotFound", err)
	}
	if _, err := svc.CreateOrderReview(ctx, userA, done1.Order.ID, service.ReviewInput{OrderItemID: uuid.NewString(), Rating: 5}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("不存在明细评价错误 = %v，want ErrNotFound", err)
	}
	if _, err := svc.CreateOrderReview(ctx, userA, done1.Order.ID, service.ReviewInput{OrderItemID: item2, Rating: 5}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("明细属于别的订单时错误 = %v，want ErrNotFound", err)
	}

	// 第一条评价：content 去首尾空白，sku_name 取明细 title_snapshot。
	first, err := svc.CreateOrderReview(ctx, userA, done1.Order.ID, service.ReviewInput{
		OrderItemID: item1, Rating: 5, Content: "  很好用  ",
	})
	if err != nil {
		t.Fatalf("创建评价失败: %v", err)
	}
	if first.Content != "很好用" || first.Rating != 5 || first.OrderItemID != item1 ||
		first.ProductID != productID || first.SkuName != done1.Items[0].TitleSnapshot {
		t.Fatalf("评价字段不对: %+v", first)
	}

	// 同一明细重复评价 → 409。
	if _, err := svc.CreateOrderReview(ctx, userA, done1.Order.ID, service.ReviewInput{OrderItemID: item1, Rating: 4}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("重复评价错误 = %v，want ErrConflict", err)
	}

	// 第二条评价（另一订单明细，评 2 星）→ 聚合均分 (5+2)/2 = 3.5，条数 2。
	if _, err := svc.CreateOrderReview(ctx, userA, done2.Order.ID, service.ReviewInput{
		OrderItemID: item2, Rating: 2,
	}); err != nil {
		t.Fatalf("第二条评价失败: %v", err)
	}

	// 公开评价列表：倒序（最新在前），含规格名、不含评价人身份。
	page, err := svc.ListProductReviews(ctx, productID, 1, 20)
	if err != nil {
		t.Fatalf("查询商品评价失败: %v", err)
	}
	if page.Total != 2 || len(page.Items) != 2 || page.RatingAvg != 3.5 {
		t.Fatalf("评价聚合不对: total=%d len=%d avg=%v", page.Total, len(page.Items), page.RatingAvg)
	}
	if page.Items[0].Rating != 2 || page.Items[0].OrderItemID != "" || page.Items[0].SkuName == "" {
		t.Fatalf("公开评价应按最新在前，且不带内部 order_item_id: first=%+v", page.Items[0])
	}
	if page.Items[1].Rating != 5 || page.Items[1].Content != "很好用" {
		t.Fatalf("第二条评价不对: %+v", page.Items[1])
	}
	// 分页：每页 1 条，第 2 页是较老那条。
	page2, err := svc.ListProductReviews(ctx, productID, 2, 1)
	if err != nil || len(page2.Items) != 1 || page2.Items[0].Rating != 5 || page2.Total != 2 {
		t.Fatalf("评价第二页不对: %+v err=%v", page2, err)
	}
	// 不存在的商品不是"空评价列表"，而是 404。
	if _, err := svc.ListProductReviews(ctx, uuid.NewString(), 1, 20); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("不存在商品评价列表错误 = %v，want ErrNotFound", err)
	}

	// 商品详情与列表的聚合字段与评价表一致。
	p, _, err := svc.GetProduct(ctx, productID)
	if err != nil {
		t.Fatalf("查询商品详情失败: %v", err)
	}
	if p.RatingCount != 2 || p.RatingAvg != 3.5 {
		t.Fatalf("商品详情聚合不对: count=%d avg=%v", p.RatingCount, p.RatingAvg)
	}
	rows, _, err := svc.ListProducts(ctx, "", "", 1, 20)
	if err != nil {
		t.Fatalf("查询商品列表失败: %v", err)
	}
	found := false
	for _, r := range rows {
		if r.ID == productID {
			found = true
			if r.RatingCount != 2 || r.RatingAvg != 3.5 {
				t.Fatalf("商品列表聚合不对: count=%d avg=%v", r.RatingCount, r.RatingAvg)
			}
		}
	}
	if !found {
		t.Fatal("商品列表里找不到测试商品（seedStockFixture 建的是 ON_SALE）")
	}

	// 订单详情带出本单评价（按 order_item_id 映射）；另一单只有它自己那条。
	detail1, err := svc.GetOrder(ctx, userA, done1.Order.ID)
	if err != nil {
		t.Fatalf("查询订单详情失败: %v", err)
	}
	if len(detail1.Reviews) != 1 || detail1.Reviews[0].OrderItemID != item1 || detail1.Reviews[0].Rating != 5 {
		t.Fatalf("订单 1 评价列表不对: %+v", detail1.Reviews)
	}
	detail2, err := svc.GetOrder(ctx, userA, done2.Order.ID)
	if err != nil {
		t.Fatalf("查询订单详情 2 失败: %v", err)
	}
	if len(detail2.Reviews) != 1 || detail2.Reviews[0].OrderItemID != item2 {
		t.Fatalf("订单 2 评价列表不对: %+v", detail2.Reviews)
	}
}

func TestFavorite_IdempotentIsolationAndListing(t *testing.T) {
	svc, pool := newTestService(t)
	ctx := context.Background()
	skuID, userA := seedStockFixture(t, pool, 10)
	cleanupOrdersForUser(t, pool, userA)
	productID := productIDForSku(t, pool, skuID)
	userB := insertUser(t, pool, "user")

	// 初始：未收藏；匿名恒为 false。
	if fav, err := svc.IsFavorite(ctx, userA, productID); err != nil || fav {
		t.Fatalf("初始收藏状态 = %v err=%v，want false", fav, err)
	}
	// 给商品加一条评价，验证收藏列表里的 rating 字段与商品口径一致。
	done := completedOrderFor(t, svc, pool, userA, skuID, 1)
	if _, err := svc.CreateOrderReview(ctx, userA, done.Order.ID, service.ReviewInput{
		OrderItemID: done.Items[0].ID, Rating: 4,
	}); err != nil {
		t.Fatalf("准备评价失败: %v", err)
	}

	// 收藏幂等：重复收藏不报错、不重复计数。
	for i := 0; i < 2; i++ {
		if err := svc.AddFavorite(ctx, userA, productID); err != nil {
			t.Fatalf("第 %d 次收藏失败: %v", i+1, err)
		}
	}
	if fav, err := svc.IsFavorite(ctx, userA, productID); err != nil || !fav {
		t.Fatalf("收藏后状态 = %v err=%v，want true", fav, err)
	}
	// 匿名与用户 B 都看不到用户 A 的收藏。
	if fav, _ := svc.IsFavorite(ctx, "", productID); fav {
		t.Fatal("匿名用户不应看到任何收藏")
	}
	if fav, _ := svc.IsFavorite(ctx, userB, productID); fav {
		t.Fatal("收藏必须按用户隔离")
	}
	// 批量查询只返回属于本人的商品 ID。
	set, err := svc.FavoriteProductIDs(ctx, userA, []string{productID, uuid.NewString()})
	if err != nil || !set[productID] || len(set) != 1 {
		t.Fatalf("批量收藏集合不对: %v err=%v", set, err)
	}
	if empty, err := svc.FavoriteProductIDs(ctx, userB, []string{productID}); err != nil || len(empty) != 0 {
		t.Fatalf("用户 B 的收藏集合应为空: %v err=%v", empty, err)
	}

	// 我的收藏列表：1 条，含商品摘要（含评价聚合）与收藏时间。
	rows, total, err := svc.ListFavorites(ctx, userA, 1, 20)
	if err != nil || total != 1 || len(rows) != 1 {
		t.Fatalf("我的收藏 total=%d len=%d err=%v", total, len(rows), err)
	}
	row := rows[0]
	if row.ID != productID || row.Title != "并发守卫商品" || row.MinPriceCents != 1234 ||
		row.RatingCount != 1 || row.RatingAvg != 4 || row.Status != "ON_SALE" || !row.FavoritedAt.Valid {
		t.Fatalf("收藏列表行不对: %+v", row)
	}
	// 用户 B 的收藏列表为空。
	if rowsB, totalB, err := svc.ListFavorites(ctx, userB, 1, 20); err != nil || totalB != 0 || len(rowsB) != 0 {
		t.Fatalf("用户 B 收藏列表应为空: total=%d len=%d err=%v", totalB, len(rowsB), err)
	}

	// 取消收藏幂等：第一次之后为 false，再取消一次仍成功。
	for i := 0; i < 2; i++ {
		if err := svc.RemoveFavorite(ctx, userA, productID); err != nil {
			t.Fatalf("第 %d 次取消收藏失败: %v", i+1, err)
		}
	}
	if fav, _ := svc.IsFavorite(ctx, userA, productID); fav {
		t.Fatal("取消收藏后状态应为 false")
	}
	if _, total, _ := svc.ListFavorites(ctx, userA, 1, 20); total != 0 {
		t.Fatalf("取消收藏后 total = %d，want 0", total)
	}

	// 不存在的商品 / 数字资源商品：收藏与取消都 404（不泄露"存在但不是实物"）。
	if err := svc.AddFavorite(ctx, userA, uuid.NewString()); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("收藏不存在商品错误 = %v，want ErrNotFound", err)
	}
	if err := svc.RemoveFavorite(ctx, userA, uuid.NewString()); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("取消收藏不存在商品错误 = %v，want ErrNotFound", err)
	}
	merchantID := merchantIDForSku(t, pool, skuID)
	digitalProductID := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO products (id, merchant_id, title, status, delivery_type)
		VALUES ($1, $2, '数字收藏守卫', 'ON_SALE', 'DIGITAL')`, digitalProductID, merchantID); err != nil {
		t.Fatalf("准备数字资源商品失败: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM products WHERE id = $1`, digitalProductID)
	})
	if err := svc.AddFavorite(ctx, userA, digitalProductID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("收藏数字资源商品错误 = %v，want ErrNotFound", err)
	}
}
