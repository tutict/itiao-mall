package service_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/tutic/itiao-mall/services/api/internal/auth"
	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/payment"
	"github.com/tutic/itiao-mall/services/api/internal/repo"
	"github.com/tutic/itiao-mall/services/api/internal/service"
)

// ---- 测试辅助 ----

func newTestServiceWithPayment(t *testing.T, pay payment.Provider) (*service.Service, *pgxpool.Pool) {
	t.Helper()
	pool := newTestPool(t)
	deadRedis := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	svc := service.New(service.Deps{
		Q:            repo.New(pool),
		Pool:         pool,
		Redis:        deadRedis,
		Issuer:       auth.NewTokenIssuer("test-secret", time.Minute),
		RefreshStore: auth.NewRefreshStore(deadRedis, time.Hour),
		Wechat:       auth.MockExchanger{},
		Payment:      pay,
		Logger:       slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})),
		PendingTTL:   15 * time.Minute,
	})
	return svc, pool
}

// cleanupOrdersForUser 按外键顺序清掉测试用户的订单相关数据（先于 fixture 自己的清理执行）。
func cleanupOrdersForUser(t *testing.T, pool *pgxpool.Pool, userID string) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, _ = pool.Exec(ctx, `DELETE FROM order_refunds WHERE user_id = $1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM resources_download_tickets WHERE user_id = $1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM resources_entitlements WHERE user_id = $1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM payment_events WHERE out_trade_no IN (SELECT order_no FROM orders WHERE user_id = $1)`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM order_items WHERE order_id IN (SELECT id FROM orders WHERE user_id = $1)`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM orders WHERE user_id = $1`, userID)
	})
}

func insertUser(t *testing.T, pool *pgxpool.Pool, role string) string {
	t.Helper()
	id := uuid.NewString()
	var err error
	if role == "user" {
		_, err = pool.Exec(context.Background(),
			`INSERT INTO users (id, role, wechat_openid, nickname) VALUES ($1, $2, $3, $4)`,
			id, role, "test_openid_"+id[:8], "履约测试-"+role)
	} else {
		// merchant / admin 身份约束要求 phone + password_hash 同时非空。
		_, err = pool.Exec(context.Background(),
			`INSERT INTO users (id, role, phone, password_hash, nickname) VALUES ($1, $2, $3, $4, $5)`,
			id, role, "135"+id[:8], "x", "履约测试-"+role)
	}
	if err != nil {
		t.Fatalf("插入 %s 用户失败: %v", role, err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, id)
	})
	return id
}

func merchantIDForSku(t *testing.T, pool *pgxpool.Pool, skuID string) string {
	t.Helper()
	var merchantID string
	if err := pool.QueryRow(context.Background(), `
		SELECT p.merchant_id FROM skus s JOIN products p ON p.id = s.product_id WHERE s.id = $1`, skuID).Scan(&merchantID); err != nil {
		t.Fatalf("查询 SKU 所属商户失败: %v", err)
	}
	return merchantID
}

func payOrder(t *testing.T, svc *service.Service, view *service.OrderView) {
	t.Helper()
	body := []byte(fmt.Sprintf(`{"order_no":%q,"amount_cents":%d}`, view.Order.OrderNo, view.Order.TotalCents))
	res, err := svc.HandleNotify(context.Background(), body, nil)
	if err != nil {
		t.Fatalf("支付回调失败: %v", err)
	}
	if !res.Handled || res.Status != string(domain.OrderPaid) {
		t.Fatalf("支付回调结果 handled=%v status=%s，期望 PAID", res.Handled, res.Status)
	}
}

func stockOf(t *testing.T, pool *pgxpool.Pool, skuID string) int32 {
	t.Helper()
	var stock int32
	if err := pool.QueryRow(context.Background(), `SELECT stock FROM skus WHERE id = $1`, skuID).Scan(&stock); err != nil {
		t.Fatalf("查询库存失败: %v", err)
	}
	return stock
}

func orderDetail(t *testing.T, svc *service.Service, userID, orderID string) *service.OrderView {
	t.Helper()
	view, err := svc.GetOrder(context.Background(), userID, orderID)
	if err != nil {
		t.Fatalf("查询订单失败: %v", err)
	}
	return view
}

// failingRefundProvider 在 mock 基础上让渠道退款返回明确失败（Success=false）。
type failingRefundProvider struct{ *payment.Mock }

func (failingRefundProvider) Refund(context.Context, payment.RefundInput) (payment.RefundOutput, error) {
	return payment.RefundOutput{Provider: "mock", Success: false}, nil
}

// ---- P0-1 取消 / 超时关单 ----

func TestFulfillment_CancelRestoresStockAndIsExclusive(t *testing.T) {
	svc, pool := newTestService(t)
	ctx := context.Background()
	skuID, userID := seedStockFixture(t, pool, 10)
	cleanupOrdersForUser(t, pool, userID)

	view, err := svc.CreateOrder(ctx, userID, "", []service.OrderLineInput{{SkuID: skuID, Qty: 2}})
	if err != nil {
		t.Fatalf("下单失败: %v", err)
	}
	if !view.Order.MerchantID.Valid {
		t.Fatal("新订单必须写入 merchant_id")
	}
	if got := stockOf(t, pool, skuID); got != 8 {
		t.Fatalf("下单后库存 = %d，want 8", got)
	}

	cancelled, err := svc.CancelOrder(ctx, userID, view.Order.ID)
	if err != nil {
		t.Fatalf("取消待支付订单失败: %v", err)
	}
	if cancelled.Order.Status != string(domain.OrderCancelled) || !cancelled.Order.CancelledAt.Valid {
		t.Fatalf("取消后订单状态=%s cancelled_at.Valid=%v", cancelled.Order.Status, cancelled.Order.CancelledAt.Valid)
	}
	if got := stockOf(t, pool, skuID); got != 10 {
		t.Fatalf("取消后库存应恢复为 10，实际 %d", got)
	}

	// 重复取消必须失败且不能再次释放库存。
	if _, err := svc.CancelOrder(ctx, userID, view.Order.ID); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("重复取消错误 = %v，want ErrInvalidTransition", err)
	}
	if got := stockOf(t, pool, skuID); got != 10 {
		t.Fatalf("重复取消失败后库存被重复释放：%d", got)
	}

	// 已支付订单不能走取消，必须走退款。
	second, err := svc.CreateOrder(ctx, userID, "", []service.OrderLineInput{{SkuID: skuID, Qty: 1}})
	if err != nil {
		t.Fatalf("再次下单失败: %v", err)
	}
	payOrder(t, svc, second)
	if _, err := svc.CancelOrder(ctx, userID, second.Order.ID); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("已支付订单取消错误 = %v，want ErrInvalidTransition", err)
	}
	if got := stockOf(t, pool, skuID); got != 9 {
		t.Fatalf("已支付订单取消后库存不应变化，实际 %d", got)
	}
	// 未发货不能确认收货。
	if _, err := svc.ConfirmOrder(ctx, userID, second.Order.ID); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("未发货确认收货错误 = %v，want ErrInvalidTransition", err)
	}
	// 非本人订单取消一律 404。
	if _, err := svc.CancelOrder(ctx, uuid.NewString(), second.Order.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("他人订单取消错误 = %v，want ErrNotFound", err)
	}
}

func TestFulfillment_ShipConfirmAndMerchantIsolation(t *testing.T) {
	svc, pool := newTestService(t)
	ctx := context.Background()
	skuID, userID := seedStockFixture(t, pool, 5)
	cleanupOrdersForUser(t, pool, userID)
	merchantID := merchantIDForSku(t, pool, skuID)
	strangerMerchant := insertUser(t, pool, "merchant")

	view, err := svc.CreateOrder(ctx, userID, "", []service.OrderLineInput{{SkuID: skuID, Qty: 1}})
	if err != nil {
		t.Fatalf("下单失败: %v", err)
	}
	payOrder(t, svc, view)

	// 未支付前不能发货（此时订单 PAID，第一次调用是成功的对照在前；这里先验证跨商户 404）。
	if _, err := svc.ShipOrder(ctx, strangerMerchant, view.Order.ID, "顺丰", "SF000"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("跨商户发货错误 = %v，want ErrNotFound", err)
	}
	if _, err := svc.GetMerchantOrder(ctx, strangerMerchant, view.Order.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("跨商户读单错误 = %v，want ErrNotFound", err)
	}
	if _, err := svc.ShipOrder(ctx, merchantID, view.Order.ID, "  ", "SF000"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("空承运商发货错误 = %v，want ErrValidation", err)
	}

	shipped, err := svc.ShipOrder(ctx, merchantID, view.Order.ID, "顺丰", "SF123456")
	if err != nil {
		t.Fatalf("发货失败: %v", err)
	}
	if shipped.Order.Status != string(domain.OrderShipped) ||
		shipped.Order.ShippingCarrier != "顺丰" || shipped.Order.ShippingTrackingNo != "SF123456" ||
		!shipped.Order.ShippedAt.Valid {
		t.Fatalf("发货后订单 = %+v", shipped.Order)
	}
	if _, err := svc.ShipOrder(ctx, merchantID, view.Order.ID, "顺丰", "SF999"); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("重复发货错误 = %v，want ErrInvalidTransition", err)
	}

	completed, err := svc.ConfirmOrder(ctx, userID, view.Order.ID)
	if err != nil {
		t.Fatalf("确认收货失败: %v", err)
	}
	if completed.Order.Status != string(domain.OrderCompleted) || !completed.Order.CompletedAt.Valid {
		t.Fatalf("确认收货后订单 = %+v", completed.Order)
	}
	if _, err := svc.ConfirmOrder(ctx, userID, view.Order.ID); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("重复确认收货错误 = %v，want ErrInvalidTransition", err)
	}

	// 商户列表：自己的可见且带明细；陌生商户看不到。
	mine, total, err := svc.ListMerchantOrders(ctx, merchantID, "", 1, 20)
	if err != nil {
		t.Fatalf("商户订单列表失败: %v", err)
	}
	if total < 1 {
		t.Fatalf("商户订单 total = %d，期望 >= 1", total)
	}
	found := false
	for _, o := range mine {
		if o.Order.ID == view.Order.ID {
			found = true
			if len(o.Items) != 1 || o.Items[0].SkuID != skuID {
				t.Fatalf("商户订单明细不符: %+v", o.Items)
			}
		}
	}
	if !found {
		t.Fatal("商户订单列表未包含刚完成的订单")
	}
	others, otherTotal, err := svc.ListMerchantOrders(ctx, strangerMerchant, "", 1, 20)
	if err != nil {
		t.Fatalf("陌生商户订单列表失败: %v", err)
	}
	if otherTotal != 0 || len(others) != 0 {
		t.Fatalf("陌生商户看到了他人订单: total=%d items=%d", otherTotal, len(others))
	}
	// 状态过滤：COMPLETED 命中，PAID 不命中。
	paidOnly, _, err := svc.ListMerchantOrders(ctx, merchantID, string(domain.OrderPaid), 1, 20)
	if err != nil {
		t.Fatalf("按状态筛选商户订单失败: %v", err)
	}
	for _, o := range paidOnly {
		if o.Order.ID == view.Order.ID {
			t.Fatal("COMPLETED 订单出现在 PAID 筛选结果里")
		}
	}
}

func TestFulfillment_ExpiredOrdersCancelledOnlyWhenUnpaid(t *testing.T) {
	svc, pool := newTestService(t)
	ctx := context.Background()
	skuID, userID := seedStockFixture(t, pool, 10)
	cleanupOrdersForUser(t, pool, userID)

	expired, err := svc.CreateOrder(ctx, userID, "", []service.OrderLineInput{{SkuID: skuID, Qty: 2}})
	if err != nil {
		t.Fatalf("下单失败: %v", err)
	}
	paidExpired, err := svc.CreateOrder(ctx, userID, "", []service.OrderLineInput{{SkuID: skuID, Qty: 1}})
	if err != nil {
		t.Fatalf("下单失败: %v", err)
	}
	payOrder(t, svc, paidExpired)
	fresh, err := svc.CreateOrder(ctx, userID, "", []service.OrderLineInput{{SkuID: skuID, Qty: 1}})
	if err != nil {
		t.Fatalf("下单失败: %v", err)
	}
	if got := stockOf(t, pool, skuID); got != 6 {
		t.Fatalf("三单预占后库存 = %d，want 6", got)
	}

	// 回拨到足够早的时间，确保在全局过期订单扫描里排在最前（库里可能存在其它历史过期单）。
	if _, err := pool.Exec(ctx, `UPDATE orders SET expires_at = '2000-01-01T00:00:00Z' WHERE id = ANY($1::uuid[])`,
		[]string{expired.Order.ID, paidExpired.Order.ID}); err != nil {
		t.Fatalf("回拨过期时间失败: %v", err)
	}

	if _, err := svc.CancelExpiredOrders(ctx, 100); err != nil {
		t.Fatalf("超时关单失败: %v", err)
	}
	if got := orderDetail(t, svc, userID, expired.Order.ID).Order.Status; got != string(domain.OrderCancelled) {
		t.Fatalf("超时未支付订单状态 = %s，want CANCELLED", got)
	}
	if got := orderDetail(t, svc, userID, paidExpired.Order.ID).Order.Status; got != string(domain.OrderPaid) {
		t.Fatalf("已支付订单不应被超时关单，状态 = %s", got)
	}
	if got := orderDetail(t, svc, userID, fresh.Order.ID).Order.Status; got != string(domain.OrderPendingPayment) {
		t.Fatalf("未过期订单不应被关单，状态 = %s", got)
	}
	if got := stockOf(t, pool, skuID); got != 8 {
		t.Fatalf("仅释放超时单库存，库存应为 8，实际 %d", got)
	}
	// 再跑一轮不能把已取消订单的库存再次释放。
	if _, err := svc.CancelExpiredOrders(ctx, 100); err != nil {
		t.Fatalf("第二次超时关单失败: %v", err)
	}
	if got := stockOf(t, pool, skuID); got != 8 {
		t.Fatalf("重复扫描导致库存被重复释放：%d", got)
	}
}

// ---- P0-4 退款售后 ----

func TestRefund_RequestApproveRevokesDigitalEntitlement(t *testing.T) {
	svc, pool := newTestService(t)
	ctx := context.Background()
	merchantID := insertUser(t, pool, "merchant")
	userID := insertUser(t, pool, "user")
	if _, err := pool.Exec(ctx, `INSERT INTO merchant_profiles (user_id, shop_name, status)
		VALUES ($1, '退款测试店铺', 'APPROVED')`, merchantID); err != nil {
		t.Fatalf("准备商户入驻资料失败: %v", err)
	}
	skuID, resourceID := seedDigitalResourceFixture(t, pool, merchantID, userID, 0)
	cleanupOrdersForUser(t, pool, userID)
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, _ = pool.Exec(c, `DELETE FROM resources_items WHERE sku_id = $1`, skuID)
		_, _ = pool.Exec(c, `DELETE FROM merchant_profiles WHERE user_id = $1`, merchantID)
	})

	order, err := svc.CreateResourceOrder(ctx, userID, resourceID, uuid.NewString())
	if err != nil {
		t.Fatalf("数字资源下单失败: %v", err)
	}
	payOrder(t, svc, order)

	refund, err := svc.RequestOrderRefund(ctx, userID, order.Order.ID, " 不需要了 ")
	if err != nil {
		t.Fatalf("申请退款失败: %v", err)
	}
	if refund.Status != string(domain.RefundRequested) || refund.ResumeStatus != string(domain.OrderPaid) ||
		refund.AmountCents != order.Order.TotalCents || refund.Reason != "不需要了" {
		t.Fatalf("退款单字段不符: %+v", refund)
	}
	if got := orderDetail(t, svc, userID, order.Order.ID).Order.Status; got != string(domain.OrderRefunding) {
		t.Fatalf("申请退款后订单状态 = %s，want REFUNDING", got)
	}

	// 重复申请返回同一张（幂等），不新建。
	again, err := svc.RequestOrderRefund(ctx, userID, order.Order.ID, "重复点击")
	if err != nil || again.ID != refund.ID {
		t.Fatalf("重复申请退款 = (%+v, %v)，want 同一张 %s", again, err, refund.ID)
	}
	// 空原因被拒。
	if _, err := svc.RequestOrderRefund(ctx, userID, order.Order.ID, "   "); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("空原因申请退款错误 = %v，want ErrValidation", err)
	}
	// 非本人订单 / 退款单查询一律 404。
	otherUser := insertUser(t, pool, "user")
	if _, err := svc.RequestOrderRefund(ctx, otherUser, order.Order.ID, "越权"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("他人订单申请退款错误 = %v，want ErrNotFound", err)
	}
	if _, err := svc.GetOrderRefund(ctx, otherUser, order.Order.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("他人读取退款单错误 = %v，want ErrNotFound", err)
	}
	got, err := svc.GetOrderRefund(ctx, userID, order.Order.ID)
	if err != nil || got.ID != refund.ID {
		t.Fatalf("本人读取退款单 = (%+v, %v)", got, err)
	}

	// 跨商户裁决一律 404。
	otherMerchant := insertUser(t, pool, "merchant")
	if _, err := svc.ReviewMerchantRefund(ctx, otherMerchant, refund.ID, "APPROVE", ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("跨商户裁决退款错误 = %v，want ErrNotFound", err)
	}

	approved, err := svc.ReviewMerchantRefund(ctx, merchantID, refund.ID, "APPROVE", "")
	if err != nil {
		t.Fatalf("同意退款失败: %v", err)
	}
	if approved.Status != string(domain.RefundSucceeded) || approved.Provider != "mock" ||
		approved.ProviderRefundID != "mock_refund_"+refund.RefundNo || !approved.CompletedAt.Valid ||
		!approved.ReviewedBy.Valid {
		t.Fatalf("退款成功单字段不符: %+v", approved)
	}
	if got := orderDetail(t, svc, userID, order.Order.ID).Order.Status; got != string(domain.OrderRefunded) {
		t.Fatalf("退款成功后订单状态 = %s，want REFUNDED", got)
	}
	var revoked int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM resources_entitlements
		WHERE order_id = $1 AND revoked_at IS NOT NULL`, order.Order.ID).Scan(&revoked); err != nil {
		t.Fatal(err)
	}
	if revoked != 1 {
		t.Fatalf("退款成功后数字资源权益撤销数 = %d，want 1", revoked)
	}
	// 已终态的退款单不可再裁决；已退款订单不可再申请。
	if _, err := svc.ReviewMerchantRefund(ctx, merchantID, refund.ID, "APPROVE", ""); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("重复裁决错误 = %v，want ErrInvalidTransition", err)
	}
	if _, err := svc.RequestOrderRefund(ctx, userID, order.Order.ID, "再来一次"); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("已退款订单再次申请错误 = %v，want ErrInvalidTransition", err)
	}
}

func TestRefund_RejectResumesOrderAndAllowsResubmit(t *testing.T) {
	svc, pool := newTestService(t)
	ctx := context.Background()
	skuID, userID := seedStockFixture(t, pool, 10)
	cleanupOrdersForUser(t, pool, userID)
	merchantID := merchantIDForSku(t, pool, skuID)

	order, err := svc.CreateOrder(ctx, userID, "", []service.OrderLineInput{{SkuID: skuID, Qty: 1}})
	if err != nil {
		t.Fatalf("下单失败: %v", err)
	}
	payOrder(t, svc, order)

	first, err := svc.RequestOrderRefund(ctx, userID, order.Order.ID, "拍错了")
	if err != nil {
		t.Fatalf("申请退款失败: %v", err)
	}
	// 驳回不给理由必须被拒。
	if _, err := svc.ReviewMerchantRefund(ctx, merchantID, first.ID, "REJECT", "  "); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("无理由驳回错误 = %v，want ErrValidation", err)
	}
	// decision 非法被拒。
	if _, err := svc.ReviewMerchantRefund(ctx, merchantID, first.ID, "MAYBE", "x"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("非法裁决错误 = %v，want ErrValidation", err)
	}
	rejected, err := svc.ReviewMerchantRefund(ctx, merchantID, first.ID, "REJECT", "已备货无法拦截")
	if err != nil {
		t.Fatalf("驳回退款失败: %v", err)
	}
	if rejected.Status != string(domain.RefundRejected) || rejected.RejectReason != "已备货无法拦截" ||
		!rejected.ReviewedAt.Valid || !rejected.CompletedAt.Valid {
		t.Fatalf("驳回后退款单字段不符: %+v", rejected)
	}
	if got := orderDetail(t, svc, userID, order.Order.ID).Order.Status; got != string(domain.OrderPaid) {
		t.Fatalf("驳回后订单状态 = %s，want 恢复为 PAID", got)
	}

	// 恢复后的订单可以正常发货。
	if _, err := svc.ShipOrder(ctx, merchantID, order.Order.ID, "中通", "ZT100"); err != nil {
		t.Fatalf("驳回后发货应成功: %v", err)
	}
	// 再次申请：新建一张，resume_status 记 SHIPPED。
	second, err := svc.RequestOrderRefund(ctx, userID, order.Order.ID, "还是不想要")
	if err != nil {
		t.Fatalf("再次申请退款失败: %v", err)
	}
	if second.ID == first.ID || second.ResumeStatus != string(domain.OrderShipped) {
		t.Fatalf("再次申请退款单 = %+v，期望新单且 resume_status=SHIPPED", second)
	}
	// 驳回后订单回到 SHIPPED，还能继续确认收货。
	rejectedAgain, err := svc.ReviewMerchantRefund(ctx, merchantID, second.ID, "REJECT", "已签收")
	if err != nil || rejectedAgain.Status != string(domain.RefundRejected) {
		t.Fatalf("第二次驳回 = (%+v, %v)", rejectedAgain, err)
	}
	if got := orderDetail(t, svc, userID, order.Order.ID).Order.Status; got != string(domain.OrderShipped) {
		t.Fatalf("第二次驳回后订单状态 = %s，want SHIPPED", got)
	}
	if _, err := svc.ConfirmOrder(ctx, userID, order.Order.ID); err != nil {
		t.Fatalf("驳回后确认收货应成功: %v", err)
	}
	// 已完成订单不能再申请退款。
	if _, err := svc.RequestOrderRefund(ctx, userID, order.Order.ID, "太晚了"); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("已完成订单申请退款错误 = %v，want ErrInvalidTransition", err)
	}
}

func TestRefund_ChannelFailureResumesOrder(t *testing.T) {
	svc, pool := newTestServiceWithPayment(t, failingRefundProvider{Mock: payment.NewMock()})
	ctx := context.Background()
	skuID, userID := seedStockFixture(t, pool, 10)
	cleanupOrdersForUser(t, pool, userID)
	merchantID := merchantIDForSku(t, pool, skuID)

	order, err := svc.CreateOrder(ctx, userID, "", []service.OrderLineInput{{SkuID: skuID, Qty: 1}})
	if err != nil {
		t.Fatalf("下单失败: %v", err)
	}
	payOrder(t, svc, order)
	refund, err := svc.RequestOrderRefund(ctx, userID, order.Order.ID, "渠道会失败")
	if err != nil {
		t.Fatalf("申请退款失败: %v", err)
	}
	failed, err := svc.ReviewMerchantRefund(ctx, merchantID, refund.ID, "APPROVE", "")
	if err != nil {
		t.Fatalf("同意退款（渠道失败）不应返回错误，应落 FAILED 状态: %v", err)
	}
	if failed.Status != string(domain.RefundFailed) || !failed.CompletedAt.Valid {
		t.Fatalf("渠道失败后退款单 = %+v，want FAILED", failed)
	}
	if got := orderDetail(t, svc, userID, order.Order.ID).Order.Status; got != string(domain.OrderPaid) {
		t.Fatalf("渠道失败后订单状态 = %s，want 恢复为 PAID", got)
	}
	// 订单已恢复：可以重新申请退款，也可继续发货。
	if _, err := svc.ShipOrder(ctx, merchantID, order.Order.ID, "圆通", "YT1"); err != nil {
		t.Fatalf("渠道失败恢复后发货应成功: %v", err)
	}
	if _, err := svc.ReviewMerchantRefund(ctx, merchantID, refund.ID, "REJECT", "x"); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("已 FAILED 的退款单再次裁决错误 = %v，want ErrInvalidTransition", err)
	}
}

func TestRefund_AdminCanReviewAnyMerchantRefund(t *testing.T) {
	svc, pool := newTestService(t)
	ctx := context.Background()
	skuID, userID := seedStockFixture(t, pool, 10)
	cleanupOrdersForUser(t, pool, userID)
	adminID := insertUser(t, pool, "admin")

	order, err := svc.CreateOrder(ctx, userID, "", []service.OrderLineInput{{SkuID: skuID, Qty: 1}})
	if err != nil {
		t.Fatalf("下单失败: %v", err)
	}
	payOrder(t, svc, order)
	refund, err := svc.RequestOrderRefund(ctx, userID, order.Order.ID, "商户不处理")
	if err != nil {
		t.Fatalf("申请退款失败: %v", err)
	}
	list, total, err := svc.ListAdminRefunds(ctx, string(domain.RefundRequested), 1, 50)
	if err != nil {
		t.Fatalf("平台退款列表失败: %v", err)
	}
	found := false
	for _, r := range list {
		if r.ID == refund.ID {
			found = true
		}
	}
	if !found || total < 1 {
		t.Fatalf("平台退款列表未包含刚申请的退款单（total=%d）", total)
	}
	done, err := svc.ReviewAdminRefund(ctx, adminID, refund.ID, "APPROVE", "")
	if err != nil {
		t.Fatalf("平台裁决退款失败: %v", err)
	}
	if done.Status != string(domain.RefundSucceeded) {
		t.Fatalf("平台同意后退款单状态 = %s，want SUCCEEDED", done.Status)
	}
	if got := orderDetail(t, svc, userID, order.Order.ID).Order.Status; got != string(domain.OrderRefunded) {
		t.Fatalf("平台裁决后退款订单状态 = %s，want REFUNDED", got)
	}
}

// 退款中不能发货：REFUNDING → SHIPPED 是退款被驳回/渠道失败后的恢复回边，
// 属于 resume 路径而不是 ShipOrder 的许可。放行会让退款单永久卡在 REQUESTED。
func TestFulfillment_ShipRejectedWhileRefunding(t *testing.T) {
	svc, pool := newTestService(t)
	ctx := context.Background()
	skuID, userID := seedStockFixture(t, pool, 5)
	cleanupOrdersForUser(t, pool, userID)
	merchantID := merchantIDForSku(t, pool, skuID)

	view, err := svc.CreateOrder(ctx, userID, "", []service.OrderLineInput{{SkuID: skuID, Qty: 1}})
	if err != nil {
		t.Fatalf("下单失败: %v", err)
	}
	payOrder(t, svc, view)

	refund, err := svc.RequestOrderRefund(ctx, userID, view.Order.ID, "不想要了")
	if err != nil {
		t.Fatalf("申请退款失败: %v", err)
	}
	if got := orderDetail(t, svc, userID, view.Order.ID).Order.Status; got != string(domain.OrderRefunding) {
		t.Fatalf("申请退款后订单状态 = %s，want REFUNDING", got)
	}

	if _, err := svc.ShipOrder(ctx, merchantID, view.Order.ID, "顺丰", "SF-REFUNDING"); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("退款中发货错误 = %v，want ErrInvalidTransition", err)
	}
	detail := orderDetail(t, svc, userID, view.Order.ID)
	if detail.Order.Status != string(domain.OrderRefunding) ||
		detail.Order.ShippingCarrier != "" || detail.Order.ShippingTrackingNo != "" {
		t.Fatalf("退款中被拒发货后订单 = %+v，期望仍 REFUNDING 且无物流", detail.Order)
	}

	// 退款单必须仍可正常裁决：同意后订单进入 REFUNDED。
	approved, err := svc.ReviewMerchantRefund(ctx, merchantID, refund.ID, "APPROVE", "")
	if err != nil {
		t.Fatalf("退款中发货被拒后同意退款应成功: %v", err)
	}
	if approved.Status != string(domain.RefundSucceeded) {
		t.Fatalf("同意后退款单状态 = %s，want SUCCEEDED", approved.Status)
	}
	if got := orderDetail(t, svc, userID, view.Order.ID).Order.Status; got != string(domain.OrderRefunded) {
		t.Fatalf("同意退款后订单状态 = %s，want REFUNDED", got)
	}
}

// 支付回调不能把退款中的订单改回 PAID：REFUNDING → PAID 同样是退款恢复回边，
// 不是支付回调可用边。真实渠道下另一笔 transaction_id 的回调会绕过事件幂等。
func TestHandleNotify_DoesNotReopenRefundingOrder(t *testing.T) {
	svc, pool := newTestService(t)
	ctx := context.Background()
	skuID, userID := seedStockFixture(t, pool, 5)
	cleanupOrdersForUser(t, pool, userID)

	view, err := svc.CreateOrder(ctx, userID, "", []service.OrderLineInput{{SkuID: skuID, Qty: 1}})
	if err != nil {
		t.Fatalf("下单失败: %v", err)
	}
	payOrder(t, svc, view)
	if _, err := svc.RequestOrderRefund(ctx, userID, view.Order.ID, "退款中"); err != nil {
		t.Fatalf("申请退款失败: %v", err)
	}

	// 同一订单的第二笔成功交易：金额一致，但 transaction_id 不同，事件唯一键不拦。
	body := []byte(fmt.Sprintf(`{"order_no":%q,"transaction_id":"mock_txn_second_%s","amount_cents":%d}`,
		view.Order.OrderNo, view.Order.ID, view.Order.TotalCents))
	res, err := svc.HandleNotify(ctx, body, nil)
	if err != nil {
		t.Fatalf("退款中收到重复支付回调不应返回错误: %v", err)
	}
	if res.Handled || res.Status != string(domain.OrderRefunding) {
		t.Fatalf("回调结果 handled=%v status=%s，期望 false/REFUNDING", res.Handled, res.Status)
	}
	if got := orderDetail(t, svc, userID, view.Order.ID).Order.Status; got != string(domain.OrderRefunding) {
		t.Fatalf("退款中收到支付回调后订单状态 = %s，want REFUNDING", got)
	}
	var events int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM payment_events WHERE out_trade_no = $1`, view.Order.OrderNo).Scan(&events); err != nil {
		t.Fatalf("查询支付事件失败: %v", err)
	}
	if events != 1 {
		t.Fatalf("payment_events 条数 = %d，want 1（被拒回调的事件必须随事务回滚）", events)
	}
}

// errorRefundProvider 模拟渠道调用出错（超时/断连）：与「明确失败 Success=false」不同，
// 结果未知，钱可能已经退了。
type errorRefundProvider struct {
	*payment.Mock
	calls int
}

func (p *errorRefundProvider) Refund(context.Context, payment.RefundInput) (payment.RefundOutput, error) {
	p.calls++
	return payment.RefundOutput{}, errors.New("upstream timeout")
}

// 渠道调用出错（结果未知）不能当失败：退款单必须保持 PROCESSING、订单保持 REFUNDING，
// 否则用户再次申请会拿到新的 refund_no，渠道侧可能二次退款。
func TestRefund_ProviderErrorKeepsProcessing(t *testing.T) {
	provider := &errorRefundProvider{Mock: payment.NewMock()}
	svc, pool := newTestServiceWithPayment(t, provider)
	ctx := context.Background()
	skuID, userID := seedStockFixture(t, pool, 10)
	cleanupOrdersForUser(t, pool, userID)
	merchantID := merchantIDForSku(t, pool, skuID)

	order, err := svc.CreateOrder(ctx, userID, "", []service.OrderLineInput{{SkuID: skuID, Qty: 1}})
	if err != nil {
		t.Fatalf("下单失败: %v", err)
	}
	payOrder(t, svc, order)
	refund, err := svc.RequestOrderRefund(ctx, userID, order.Order.ID, "渠道超时")
	if err != nil {
		t.Fatalf("申请退款失败: %v", err)
	}

	if _, err := svc.ReviewMerchantRefund(ctx, merchantID, refund.ID, "APPROVE", ""); err == nil {
		t.Fatal("渠道调用出错时同意退款应返回错误（结果未知），不能当成成功")
	}
	if provider.calls != 1 {
		t.Fatalf("渠道退款调用次数 = %d，want 1", provider.calls)
	}

	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM order_refunds WHERE id = $1`, refund.ID).Scan(&status); err != nil {
		t.Fatalf("查询退款单状态失败: %v", err)
	}
	if status != string(domain.RefundProcessing) {
		t.Fatalf("渠道出错后退款单状态 = %s，want PROCESSING", status)
	}
	got, err := svc.GetOrderRefund(ctx, userID, order.Order.ID)
	if err != nil || got.Status != string(domain.RefundProcessing) {
		t.Fatalf("渠道出错后读取退款单 = (%+v, %v)，want PROCESSING", got, err)
	}
	if gotOrder := orderDetail(t, svc, userID, order.Order.ID).Order.Status; gotOrder != string(domain.OrderRefunding) {
		t.Fatalf("渠道出错后订单状态 = %s，want REFUNDING（不能恢复成可再次申请）", gotOrder)
	}
	// 再次裁决不得进入渠道：PROCESSING 不是可同意状态，状态机直接拒绝。
	if _, err := svc.ReviewMerchantRefund(ctx, merchantID, refund.ID, "APPROVE", ""); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("PROCESSING 重复裁决错误 = %v，want ErrInvalidTransition", err)
	}
	if provider.calls != 1 {
		t.Fatalf("重复裁决不应再次调用渠道，calls = %d", provider.calls)
	}
}

// 同一数字资源重复购买：退后一单时，前一单仍已支付的权益不能被误撤；
// 两单都退完后，权益必须被撤销。
func TestRefund_RepeatPurchaseKeepsEntitlementForOtherPaidOrder(t *testing.T) {
	svc, pool := newTestService(t)
	ctx := context.Background()
	merchantID := insertUser(t, pool, "merchant")
	userID := insertUser(t, pool, "user")
	if _, err := pool.Exec(ctx, `INSERT INTO merchant_profiles (user_id, shop_name, status)
		VALUES ($1, '重复购买测试店铺', 'APPROVED')`, merchantID); err != nil {
		t.Fatalf("准备商户入驻资料失败: %v", err)
	}
	skuID, resourceID := seedDigitalResourceFixture(t, pool, merchantID, userID, 0)
	cleanupOrdersForUser(t, pool, userID)
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, _ = pool.Exec(c, `DELETE FROM resources_items WHERE sku_id = $1`, skuID)
		_, _ = pool.Exec(c, `DELETE FROM merchant_profiles WHERE user_id = $1`, merchantID)
	})

	first, err := svc.CreateResourceOrder(ctx, userID, resourceID, uuid.NewString())
	if err != nil {
		t.Fatalf("第一笔数字资源下单失败: %v", err)
	}
	payOrder(t, svc, first)
	second, err := svc.CreateResourceOrder(ctx, userID, resourceID, uuid.NewString())
	if err != nil {
		t.Fatalf("第二笔数字资源下单失败: %v", err)
	}
	payOrder(t, svc, second)
	if first.Order.ID == second.Order.ID {
		t.Fatal("两笔购买不应是同一订单")
	}

	// 退后一单（B）：权益的 order_id 已被 B 覆盖，但 A 仍已支付，权益必须保留并指回 A。
	refundSecond, err := svc.RequestOrderRefund(ctx, userID, second.Order.ID, "买重了")
	if err != nil {
		t.Fatalf("第二单申请退款失败: %v", err)
	}
	doneSecond, err := svc.ReviewMerchantRefund(ctx, merchantID, refundSecond.ID, "APPROVE", "")
	if err != nil || doneSecond.Status != string(domain.RefundSucceeded) {
		t.Fatalf("第二单同意退款 = (%+v, %v)，want SUCCEEDED", doneSecond, err)
	}
	var entOrderID string
	var revoked bool
	if err := pool.QueryRow(ctx, `SELECT order_id, revoked_at IS NOT NULL FROM resources_entitlements
		WHERE resource_id = $1 AND user_id = $2`, resourceID, userID).Scan(&entOrderID, &revoked); err != nil {
		t.Fatalf("查询数字资源权益失败: %v", err)
	}
	if revoked {
		t.Fatal("退后一单（B）后把仍已支付前一单（A）的权益撤掉了")
	}
	if entOrderID != first.Order.ID {
		t.Fatalf("权益 order_id = %s，want 重新指向仍已支付的 %s", entOrderID, first.Order.ID)
	}

	// 再退前一单（A）：此时没有其他有效订单，权益必须撤销。
	refundFirst, err := svc.RequestOrderRefund(ctx, userID, first.Order.ID, "也退掉")
	if err != nil {
		t.Fatalf("第一单申请退款失败: %v", err)
	}
	doneFirst, err := svc.ReviewMerchantRefund(ctx, merchantID, refundFirst.ID, "APPROVE", "")
	if err != nil || doneFirst.Status != string(domain.RefundSucceeded) {
		t.Fatalf("第一单同意退款 = (%+v, %v)，want SUCCEEDED", doneFirst, err)
	}
	if err := pool.QueryRow(ctx, `SELECT revoked_at IS NOT NULL FROM resources_entitlements
		WHERE resource_id = $1 AND user_id = $2`, resourceID, userID).Scan(&revoked); err != nil {
		t.Fatalf("查询数字资源权益失败: %v", err)
	}
	if !revoked {
		t.Fatal("两单都已退款后数字资源权益必须被撤销")
	}
}
