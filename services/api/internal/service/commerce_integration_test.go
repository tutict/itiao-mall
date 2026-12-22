package service_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/tutic/itiao-mall/services/api/internal/auth"
	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/payment"
	"github.com/tutic/itiao-mall/services/api/internal/platform/postgres"
	"github.com/tutic/itiao-mall/services/api/internal/repo"
	"github.com/tutic/itiao-mall/services/api/internal/service"
)

// newTestPool 打开一个连到 DATABASE_URL 的连接池；未配置则跳过用例。
//
// ★ 这是全库**唯一**一处允许保留的 t.Skip。
//
// 为什么它不能像 Redis 那几处一样改成默认进程内替身：Postgres 没有 miniredis
// 那样的等价物 —— 这些用例验的正是行锁、唯一约束、条件更新这些**数据库本身的语义**，
// 用假实现替代等于把要验的东西换成自己的假设。
//
// 但"允许 skip"不等于"允许静默"。兜底在 check-all.sh：它在 DATABASE_URL 未设时
// 会**直接失败**（而不是让测试 skip 后仍报绿），并断言 PASS 条数下限 ——
// 少了 100 多条的绿灯没有意义。
func newTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("未设置 DATABASE_URL，跳过需要数据库的集成测试（check-all.sh 会在这种情况下直接判定失败）")
	}

	pool, err := postgres.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("连接数据库失败: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// newTestService 建一个接真实 PG 的 Service。Redis 客户端是惰性连接的，
// 而本文件测的路径（下单/库存）不碰 Redis，所以不需要 Redis 实际在线。
func newTestService(t *testing.T) (*service.Service, *pgxpool.Pool) {
	t.Helper()

	pool := newTestPool(t)

	svc := service.New(service.Deps{
		Q:            repo.New(pool),
		Pool:         pool,
		Redis:        redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"}), // 不连接，仅占位
		Issuer:       auth.NewTokenIssuer("test-secret", time.Minute),
		RefreshStore: auth.NewRefreshStore(redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"}), time.Hour),
		Wechat:       auth.MockExchanger{},
		Payment:      payment.NewMock(),
		Logger:       slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})),
		PendingTTL:   15 * time.Minute,
	})
	return svc, pool
}

// seedStockFixture 建一个商户、一个用户、一个商品和一个指定库存的 SKU。
func seedStockFixture(t *testing.T, pool *pgxpool.Pool, stock int32) (skuID, userID string) {
	t.Helper()
	ctx := context.Background()

	merchantID := uuid.NewString()
	userID = uuid.NewString()
	productID := uuid.NewString()
	skuID = uuid.NewString()

	exec := func(sql string, args ...any) {
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("准备测试数据失败: %v\nSQL: %s", err, sql)
		}
	}

	exec(`INSERT INTO users (id, role, phone, password_hash, nickname)
	      VALUES ($1, 'merchant', $2, 'x', '压测守卫-商户')`,
		merchantID, "139"+merchantID[:8])
	exec(`INSERT INTO users (id, role, wechat_openid, nickname)
	      VALUES ($1, 'user', $2, '压测守卫-用户')`,
		userID, "guard_openid_"+userID[:8])
	exec(`INSERT INTO products (id, merchant_id, title, status)
	      VALUES ($1, $2, '并发守卫商品', 'ON_SALE')`,
		productID, merchantID)
	exec(`INSERT INTO skus (id, product_id, name, price_cents, stock)
	      VALUES ($1, $2, '守卫规格', 1234, $3)`,
		skuID, productID, stock)
	// 实物订单必须有收货地址（P0-7）：测试用户预置一条默认地址，既有用例
	// 不传 address_id 时走默认地址路径。
	exec(`INSERT INTO user_addresses (user_id, recipient_name, phone, region, detail, is_default)
	      VALUES ($1, '测试收货人', '13800138000', '上海市浦东新区', '守卫路 1 号', true)`,
		userID)

	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		// 顺序无关（外键级联已覆盖），显式删干净避免污染后续跑
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM user_addresses WHERE user_id = $1`, userID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM order_items WHERE sku_id = $1`, skuID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM orders WHERE user_id = $1`, userID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM skus WHERE id = $1`, skuID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM products WHERE id = $1`, productID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM users WHERE id = ANY($1::uuid[])`,
			[]string{merchantID, userID})
	})

	return skuID, userID
}

func seedDigitalResourceFixture(t *testing.T, pool *pgxpool.Pool, merchantID, userID string, stock int32) (skuID, resourceID string) {
	t.Helper()
	ctx := context.Background()
	productID := uuid.NewString()
	skuID = uuid.NewString()
	resourceID = uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO products (id, merchant_id, title, status, delivery_type)
		VALUES ($1, $2, '数字资源守卫', 'ON_SALE', 'DIGITAL')`, productID, merchantID); err != nil {
		t.Fatalf("准备数字资源商品失败: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO skus (id, product_id, name, price_cents, stock)
		VALUES ($1, $2, '下载包', 100, $3)`, skuID, productID, stock); err != nil {
		t.Fatalf("准备数字资源 SKU 失败: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO resources_items
		(id, merchant_id, product_id, sku_id, status, object_key, original_filename,
		 content_type, file_size_bytes, sha256, scan_status)
		VALUES ($1, $2, $3, $4, 'PUBLISHED', $5, 'package.zip',
		 'application/zip', 4, repeat('a', 64), 'CLEAN')`,
		resourceID, merchantID, productID, skuID, "test-object/"+resourceID); err != nil {
		t.Fatalf("准备已发布数字资源失败: %v", err)
	}
	// 每个用例独立清理：object_key 有唯一约束，不清理会污染后续用例与下一次运行。
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM resources_download_audit WHERE resource_id = $1`, resourceID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM resources_download_tickets WHERE resource_id = $1`, resourceID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM resources_entitlements WHERE resource_id = $1`, resourceID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM resources_items WHERE id = $1`, resourceID)
	})
	return skuID, resourceID
}

func TestCreateOrder_DigitalResourceDoesNotReservePhysicalStock(t *testing.T) {
	svc, pool := newTestService(t)
	merchantID := uuid.NewString()
	userID := uuid.NewString()
	if _, err := pool.Exec(context.Background(), `INSERT INTO users (id, role, phone, password_hash, nickname)
		VALUES ($1, 'merchant', $2, 'x', '数字资源商户')`, merchantID, "138"+merchantID[:8]); err != nil {
		t.Fatal(err)
	}
	// 已发布数字资源只有审核通过的商户才能售卖（IsPublishedResourceSKU 联查 merchant_profiles）。
	if _, err := pool.Exec(context.Background(), `INSERT INTO merchant_profiles (user_id, shop_name, status)
		VALUES ($1, '数字资源商户', 'APPROVED')`, merchantID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), `INSERT INTO users (id, role, wechat_openid, nickname)
		VALUES ($1, 'user', $2, '数字资源用户')`, userID, "digital_openid_"+userID[:8]); err != nil {
		t.Fatal(err)
	}
	skuID, _ := seedDigitalResourceFixture(t, pool, merchantID, userID, 0)
	view, err := svc.CreateOrder(context.Background(), userID, uuid.NewString(), []service.OrderLineInput{{SkuID: skuID, Qty: 1}})
	if err != nil {
		t.Fatalf("库存为 0 的已发布数字资源仍应可下单：%v", err)
	}
	var stock int32
	if err := pool.QueryRow(context.Background(), `SELECT stock FROM skus WHERE id=$1`, skuID).Scan(&stock); err != nil {
		t.Fatal(err)
	}
	if stock != 0 {
		t.Fatalf("数字资源下单改动了库存：%d", stock)
	}
	if view.Order.TotalCents != 100 {
		t.Fatalf("订单金额 = %d，want 100", view.Order.TotalCents)
	}
	// 数字资源订单不要求收货地址（这个用户没有任何地址），快照保持空串。
	if view.Order.ShippingName != "" || view.Order.ShippingPhone != "" || view.Order.ShippingAddress != "" {
		t.Fatalf("数字资源订单不应写入收货快照: %q / %q / %q",
			view.Order.ShippingName, view.Order.ShippingPhone, view.Order.ShippingAddress)
	}
}

func TestCreateOrder_RejectsMixedPhysicalAndDigitalLines(t *testing.T) {
	svc, pool := newTestService(t)
	physicalSKU, userID := seedStockFixture(t, pool, 10)
	var merchantID string
	if err := pool.QueryRow(context.Background(), `SELECT merchant_id FROM skus s JOIN products p ON p.id=s.product_id WHERE s.id=$1`, physicalSKU).Scan(&merchantID); err != nil {
		t.Fatal(err)
	}
	digitalSKU, _ := seedDigitalResourceFixture(t, pool, merchantID, userID, 0)
	_, err := svc.CreateOrder(context.Background(), userID, uuid.NewString(), []service.OrderLineInput{
		{SkuID: physicalSKU, Qty: 1}, {SkuID: digitalSKU, Qty: 1},
	})
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("混合实物/数字订单错误 = %v, want ErrConflict", err)
	}
	var stock int32
	if err := pool.QueryRow(context.Background(), `SELECT stock FROM skus WHERE id=$1`, physicalSKU).Scan(&stock); err != nil {
		t.Fatal(err)
	}
	if stock != 10 {
		t.Fatalf("混合订单失败后实物库存变化：%d", stock)
	}
}

func TestDigitalResourcePurchaseGrantAndRefundRevocation(t *testing.T) {
	svc, pool := newTestService(t)
	merchantID, userID := uuid.NewString(), uuid.NewString()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, role, phone, password_hash, nickname)
		VALUES ($1, 'merchant', $2, 'x', '下载资源店铺')`, merchantID, "136"+merchantID[:8]); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO merchant_profiles (user_id, shop_name, status)
		VALUES ($1, '下载资源店铺', 'APPROVED')`, merchantID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, role, wechat_openid, nickname)
		VALUES ($1, 'user', $2, '购买用户')`, userID, "entitlement_openid_"+userID[:8]); err != nil {
		t.Fatal(err)
	}
	_, resourceID := seedDigitalResourceFixture(t, pool, merchantID, userID, 0)

	order, err := svc.CreateResourceOrder(ctx, userID, resourceID, uuid.NewString())
	if err != nil {
		t.Fatalf("创建单资源订单失败: %v", err)
	}
	if _, _, err := svc.CreateResourceDownloadTicket(ctx, userID, resourceID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("未支付订单不应授予下载票据，实际错误=%v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE merchant_profiles SET status='SUSPENDED' WHERE user_id=$1`, merchantID); err != nil {
		t.Fatal(err)
	}
	body := []byte(fmt.Sprintf(`{"order_no":%q,"amount_cents":%d}`, order.Order.OrderNo, order.Order.TotalCents))
	if _, err := svc.HandleNotify(ctx, body, nil); err != nil {
		t.Fatalf("处理数字资源支付回调失败: %v", err)
	}
	var grants int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM resources_entitlements WHERE resource_id=$1 AND user_id=$2 AND order_id=$3 AND revoked_at IS NULL`, resourceID, userID, order.Order.ID).Scan(&grants); err != nil {
		t.Fatal(err)
	}
	if grants != 1 {
		t.Fatalf("商户暂停期间已支付订单的下载权益数=%d, want 1", grants)
	}
	if _, err := pool.Exec(ctx, `UPDATE merchant_profiles SET status='APPROVED' WHERE user_id=$1`, merchantID); err != nil {
		t.Fatal(err)
	}
	ticket, _, err := svc.CreateResourceDownloadTicket(ctx, userID, resourceID)
	if err != nil {
		t.Fatalf("已支付用户应可签发下载票据: %v", err)
	}
	pendingTicket, _, err := svc.CreateResourceDownloadTicket(ctx, userID, resourceID)
	if err != nil {
		t.Fatalf("应可签发第二张待兑换票据: %v", err)
	}
	file, err := svc.ConsumeResourceDownloadTicket(ctx, ticket)
	if err != nil || file.OriginalFilename != "package.zip" {
		t.Fatalf("兑换下载票据=(%+v,%v)", file, err)
	}
	var deniedBefore int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM resources_download_audit
		WHERE resource_id=$1 AND user_id=$2 AND action='DOWNLOAD' AND outcome='DENIED'`, resourceID, userID).Scan(&deniedBefore); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConsumeResourceDownloadTicket(ctx, ticket); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("一次性票据重复兑换错误=%v, want ErrNotFound", err)
	}
	var deniedAfterReplay int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM resources_download_audit
		WHERE resource_id=$1 AND user_id=$2 AND action='DOWNLOAD' AND outcome='DENIED'`, resourceID, userID).Scan(&deniedAfterReplay); err != nil {
		t.Fatal(err)
	}
	if deniedAfterReplay != deniedBefore+1 {
		t.Fatalf("已签发票据重放拒绝审计数=%d, want %d", deniedAfterReplay, deniedBefore+1)
	}
	if _, err := svc.ConsumeResourceDownloadTicket(ctx, ticket); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("票据再次重放错误=%v, want ErrNotFound", err)
	}
	unknownTicket := uuid.NewString()[:20] + uuid.NewString()[:20]
	if _, err := svc.ConsumeResourceDownloadTicket(ctx, unknownTicket); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("随机有效长度的未知票据错误=%v, want ErrNotFound", err)
	}
	unknownHash := sha256.Sum256([]byte(unknownTicket))
	var unknownTicketAuditCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM resources_download_audit WHERE ticket_hash=$1`, unknownHash[:]).Scan(&unknownTicketAuditCount); err != nil {
		t.Fatal(err)
	}
	if unknownTicketAuditCount != 0 {
		t.Fatalf("未知票据仍写入了拒绝审计：count=%d", unknownTicketAuditCount)
	}
	if _, err := svc.ConsumeResourceDownloadTicket(ctx, "bad-ticket"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("格式错误票据错误=%v, want ErrNotFound", err)
	}
	malformedHash := sha256.Sum256([]byte("bad-ticket"))
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM resources_download_audit WHERE ticket_hash=$1`, malformedHash[:]).Scan(&unknownTicketAuditCount); err != nil {
		t.Fatal(err)
	}
	if unknownTicketAuditCount != 0 {
		t.Fatalf("格式错误票据仍写入了拒绝审计：count=%d", unknownTicketAuditCount)
	}
	if _, err := pool.Exec(ctx, `UPDATE orders SET status='REFUNDED' WHERE id=$1`, order.Order.ID); err != nil {
		t.Fatal(err)
	}
	var revoked int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM resources_entitlements WHERE order_id=$1 AND revoked_at IS NOT NULL`, order.Order.ID).Scan(&revoked); err != nil {
		t.Fatal(err)
	}
	if revoked != 1 {
		t.Fatalf("退款后撤销权益数=%d, want 1", revoked)
	}
	if _, _, err := svc.CreateResourceDownloadTicket(ctx, userID, resourceID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("退款后仍可新签发下载票据：%v", err)
	}
	if _, err := svc.ConsumeResourceDownloadTicket(ctx, pendingTicket); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("退款前签发但尚未兑换的票据未被撤权：%v", err)
	}
	if _, err := svc.ConsumeResourceDownloadTicket(ctx, pendingTicket); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("已撤权票据重复兑换错误=%v, want ErrNotFound", err)
	}
	ticketHash := sha256.Sum256([]byte(pendingTicket))
	var deniedTicketAudits int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM resources_download_audit
		WHERE ticket_hash=$1 AND action='DOWNLOAD' AND outcome='DENIED'`, ticketHash[:]).Scan(&deniedTicketAudits); err != nil {
		t.Fatal(err)
	}
	if deniedTicketAudits != 1 {
		t.Fatalf("已签发票据的重复拒绝审计数=%d, want 1", deniedTicketAudits)
	}
}

func TestPutCartItem_RejectsDigitalResource(t *testing.T) {
	svc, pool := newTestService(t)
	merchantID := uuid.NewString()
	userID := uuid.NewString()
	if _, err := pool.Exec(context.Background(), `INSERT INTO users (id, role, phone, password_hash, nickname)
		VALUES ($1, 'merchant', $2, 'x', '资源商户')`, merchantID, "137"+merchantID[:8]); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), `INSERT INTO users (id, role, wechat_openid, nickname)
		VALUES ($1, 'user', $2, '资源用户')`, userID, "cart_digital_openid_"+userID[:8]); err != nil {
		t.Fatal(err)
	}
	skuID, _ := seedDigitalResourceFixture(t, pool, merchantID, userID, 0)
	err := svc.PutCartItem(context.Background(), userID, skuID, 1)
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("数字资源加入实物购物车错误 = %v, want ErrConflict", err)
	}
}

func currentStock(t *testing.T, pool *pgxpool.Pool, skuID string) int32 {
	t.Helper()
	var stock int32
	if err := pool.QueryRow(context.Background(),
		`SELECT stock FROM skus WHERE id = $1`, skuID).Scan(&stock); err != nil {
		t.Fatalf("读取库存失败: %v", err)
	}
	return stock
}

// ★ 本文件的核心守卫：并发下单绝不超卖。
//
// 断言三条，互相独立：
//  1. 成功数**恰好**等于初始库存（少一个说明误判库存不足，多一个说明超卖）；
//  2. 最终库存恰好为 0（不为负）；
//  3. 失败的那些必须都是 ErrInsufficientStock，不能是别的错被静默吞掉。
func TestCreateOrder_NoOversellUnderConcurrency(t *testing.T) {
	const initialStock = 100
	const attackers = 300

	svc, pool := newTestService(t)
	skuID, userID := seedStockFixture(t, pool, initialStock)

	var (
		succeeded  atomic.Int64
		insuffient atomic.Int64
		otherErr   atomic.Int64
		otherMsg   atomic.Value
	)

	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < attackers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start // 尽量让所有 goroutine 同时开跑，制造真实竞争
			_, err := svc.CreateOrder(context.Background(), userID, "", []service.OrderLineInput{
				{SkuID: skuID, Qty: 1},
			})
			switch {
			case err == nil:
				succeeded.Add(1)
			case errors.Is(err, domain.ErrInsufficientStock):
				insuffient.Add(1)
			default:
				otherErr.Add(1)
				otherMsg.Store(err.Error())
			}
		}()
	}
	close(start)
	wg.Wait()

	finalStock := currentStock(t, pool, skuID)

	if got := succeeded.Load(); got != initialStock {
		t.Errorf("成功下单数 = %d，期望恰好 %d（多了=超卖，少了=误判库存不足，两者都是 bug）",
			got, initialStock)
	}
	if finalStock != 0 {
		t.Errorf("最终库存 = %d，期望 0（负数即超卖）", finalStock)
	}
	if got := insuffient.Load(); got != attackers-initialStock {
		t.Errorf("库存不足失败数 = %d，期望 %d", got, attackers-initialStock)
	}
	if got := otherErr.Load(); got != 0 {
		t.Errorf("出现了 %d 个非库存原因的失败（消息: %v）—— 这些错被错误分类了", got, otherMsg.Load())
	}

	t.Logf("并发 %d 次抢 %d 库存 → 成功 %d，库存不足 %d，最终库存 %d",
		attackers, initialStock, succeeded.Load(), insuffient.Load(), finalStock)
}

// 库存为 0 时下单必须干净地失败，且不留下订单痕迹。
func TestCreateOrder_ZeroStockRejects(t *testing.T) {
	svc, pool := newTestService(t)
	skuID, userID := seedStockFixture(t, pool, 0)

	_, err := svc.CreateOrder(context.Background(), userID, "", []service.OrderLineInput{
		{SkuID: skuID, Qty: 1},
	})
	if !errors.Is(err, domain.ErrInsufficientStock) {
		t.Fatalf("零库存下单应返回 ErrInsufficientStock，实际: %v", err)
	}

	var orderCount int
	if qerr := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM orders WHERE user_id = $1`, userID).Scan(&orderCount); qerr != nil {
		t.Fatalf("统计订单失败: %v", qerr)
	}
	if orderCount != 0 {
		t.Errorf("下单失败却留下了 %d 条订单记录 —— 事务没回滚干净", orderCount)
	}
	if stock := currentStock(t, pool, skuID); stock != 0 {
		t.Errorf("失败的下单不该改动库存，实际 stock=%d", stock)
	}
}

// 同一 Idempotency-Key 并发重复提交，只能生成一单。
func TestCreateOrder_IdempotencyKeyUnderConcurrency(t *testing.T) {
	const concurrency = 20

	svc, pool := newTestService(t)
	skuID, userID := seedStockFixture(t, pool, 1000)
	key := "guard-idem-" + uuid.NewString()

	var wg sync.WaitGroup
	orderNos := make([]string, concurrency)
	errs := make([]error, concurrency)
	start := make(chan struct{})
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			view, err := svc.CreateOrder(context.Background(), userID, key, []service.OrderLineInput{
				{SkuID: skuID, Qty: 1},
			})
			if err != nil {
				errs[idx] = err
				return
			}
			orderNos[idx] = view.Order.OrderNo
		}(i)
	}
	close(start)
	wg.Wait()

	seen := map[string]struct{}{}
	for i, err := range errs {
		if err != nil {
			t.Errorf("第 %d 个并发请求返回错误: %v", i, err)
			continue
		}
		seen[orderNos[i]] = struct{}{}
	}
	if len(seen) != 1 {
		t.Errorf("同一幂等键并发生成了 %d 个不同订单，期望 1 个: %v", len(seen), seen)
	}

	var orderCount int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM orders WHERE user_id = $1 AND idempotency_key = $2`,
		userID, key).Scan(&orderCount); err != nil {
		t.Fatalf("统计订单失败: %v", err)
	}
	if orderCount != 1 {
		t.Errorf("库中该幂等键有 %d 单，期望 1 单", orderCount)
	}
	// 幂等生效时，库存只应被扣一次
	if stock := currentStock(t, pool, skuID); stock != 999 {
		t.Errorf("幂等命中却扣了多次库存：stock=%d，期望 999", stock)
	}
}

// 支付回调重复投递只生效一次：第二次必须 handled=false，且订单仍为 PAID。
func TestHandleNotify_DuplicateCallbackIsIdempotent(t *testing.T) {
	svc, pool := newTestService(t)
	skuID, userID := seedStockFixture(t, pool, 100)

	view, err := svc.CreateOrder(context.Background(), userID, "", []service.OrderLineInput{
		{SkuID: skuID, Qty: 1},
	})
	if err != nil {
		t.Fatalf("下单失败: %v", err)
	}
	orderNo := view.Order.OrderNo

	body := []byte(fmt.Sprintf(`{"order_no":%q,"amount_cents":1234}`, orderNo))

	first, err := svc.HandleNotify(context.Background(), body, nil)
	if err != nil {
		t.Fatalf("首次回调失败: %v", err)
	}
	if !first.Handled || first.Status != string(domain.OrderPaid) {
		t.Fatalf("首次回调应把订单改为 PAID，实际 handled=%v status=%s", first.Handled, first.Status)
	}

	second, err := svc.HandleNotify(context.Background(), body, nil)
	if err != nil {
		t.Fatalf("重复回调不应报错，实际: %v", err)
	}
	if second.Handled {
		t.Error("重复回调被当成新事件处理了 —— 幂等失效，会导致重复发货/重复记账")
	}
	if second.Status != string(domain.OrderPaid) {
		t.Errorf("重复回调后状态变成 %s，仍应为 PAID", second.Status)
	}

	var eventCount int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM payment_events WHERE out_trade_no = $1`, orderNo).Scan(&eventCount); err != nil {
		t.Fatalf("统计支付事件失败: %v", err)
	}
	if eventCount != 1 {
		t.Errorf("同一笔回调落了 %d 条支付事件，期望 1 条", eventCount)
	}
}

// ★ 资损面核心守卫：回调金额必须与订单应付金额一致。
//
// 回调报文里的金额是对端"说的"，不是事实。取信它的话，任何人发一个
// amount_cents=1 的回调就能把整单标记为已支付（实测过 total_cents=2274 → PAID）。
//
// 表驱动覆盖三种不符形态，每个子用例断言三条互相独立的后果：
// 返回 ErrPaymentAmountMismatch、订单保持待支付、payment_events 不留痕迹。
// 第三条最关键 —— 留了痕迹就会占用唯一键，把同一笔交易的真回调吞掉。
func TestHandleNotify_RejectsAmountMismatch(t *testing.T) {
	svc, pool := newTestService(t)
	skuID, userID := seedStockFixture(t, pool, 100)

	view, err := svc.CreateOrder(context.Background(), userID, "", []service.OrderLineInput{
		{SkuID: skuID, Qty: 2}, // 2 × 1234
	})
	if err != nil {
		t.Fatalf("下单失败: %v", err)
	}
	orderNo := view.Order.OrderNo
	want := view.Order.TotalCents
	if want <= 0 {
		t.Fatalf("订单金额异常: %d", want)
	}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = pool.Exec(ctx, `DELETE FROM payment_events WHERE out_trade_no = $1`, orderNo)
	})

	cases := []struct {
		name   string
		amount int64
	}{
		{"少付一分", want - 1},
		{"金额为零", 0},
		{"金额为负", -1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(fmt.Sprintf(`{"order_no":%q,"amount_cents":%d}`, orderNo, tc.amount))
			_, err := svc.HandleNotify(context.Background(), body, nil)
			if err == nil {
				t.Fatalf("金额 %d（应付 %d）的回调被接受 —— 可用 1 分钱买走整单", tc.amount, want)
			}
			if !errors.Is(err, domain.ErrPaymentAmountMismatch) {
				t.Fatalf("期望 ErrPaymentAmountMismatch，实际: %v", err)
			}

			var status string
			if qerr := pool.QueryRow(context.Background(),
				`SELECT status FROM orders WHERE order_no = $1`, orderNo).Scan(&status); qerr != nil {
				t.Fatalf("查询订单状态失败: %v", qerr)
			}
			if status != string(domain.OrderPendingPayment) {
				t.Errorf("被拒后订单状态 = %s，期望 PENDING_PAYMENT", status)
			}

			var events int
			if qerr := pool.QueryRow(context.Background(),
				`SELECT count(*) FROM payment_events WHERE out_trade_no = $1`, orderNo).Scan(&events); qerr != nil {
				t.Fatalf("统计支付事件失败: %v", qerr)
			}
			if events != 0 {
				t.Errorf("金额不符却落了 %d 条支付事件 —— 真回调会被幂等吞掉，用户付了钱订单永远待支付", events)
			}
		})
	}
}

// 金额相符必须放行 —— 上一条的对照，防止把条件写成恒假（一律拒绝）。
//
// 刻意**先发一次错误金额、再发正确金额**：mock 的 transaction_id 由 order_no 派生
// （见 payment/mock.go），两次完全相同。这样一条用例钉住两件事：
//   - 金额核对被删掉时（变异体 M39），错误金额会被接受、订单直接变成 PAID，
//     随后那条"正确金额"的回调只会命中幂等分支（handled=false）—— 两处断言都会红；
//   - 被拒的回调没在库里留下任何妨碍正确回调的东西。
//
// 诚实说明：第二点**不是**在验"插入写在核对之前会占住唯一键"。整段跑在一个事务里，
// 拒绝路径会 Rollback，占坑根本不会持久化（那种写法得先把插入挪出事务才成问题）。
// 这条测试抓的是"核对被删/被绕过"，不是"插入顺序写反"。
func TestHandleNotify_AmountEqualSucceeds(t *testing.T) {
	svc, pool := newTestService(t)
	skuID, userID := seedStockFixture(t, pool, 100)

	view, err := svc.CreateOrder(context.Background(), userID, "", []service.OrderLineInput{
		{SkuID: skuID, Qty: 1},
	})
	if err != nil {
		t.Fatalf("下单失败: %v", err)
	}
	orderNo := view.Order.OrderNo
	want := view.Order.TotalCents

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = pool.Exec(ctx, `DELETE FROM payment_events WHERE out_trade_no = $1`, orderNo)
	})

	badBody := []byte(fmt.Sprintf(`{"order_no":%q,"amount_cents":%d}`, orderNo, want-1))
	if _, err := svc.HandleNotify(context.Background(), badBody, nil); err == nil {
		t.Fatal("金额不符的回调应被拒绝")
	}

	goodBody := []byte(fmt.Sprintf(`{"order_no":%q,"amount_cents":%d}`, orderNo, want))
	res, err := svc.HandleNotify(context.Background(), goodBody, nil)
	if err != nil {
		t.Fatalf("金额相符的回调应被接受，实际报错: %v", err)
	}
	if !res.Handled || res.Status != string(domain.OrderPaid) {
		t.Fatalf("金额相符后订单应为 PAID，实际 handled=%v status=%s", res.Handled, res.Status)
	}

	var events int
	if qerr := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM payment_events WHERE out_trade_no = $1`, orderNo).Scan(&events); qerr != nil {
		t.Fatalf("统计支付事件失败: %v", qerr)
	}
	if events != 1 {
		t.Errorf("支付事件数 = %d，期望 1（错误回调不该占坑，正确回调该落 1 条）", events)
	}
}
