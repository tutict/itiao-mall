package service

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/platform/postgres"
	"github.com/tutic/itiao-mall/services/api/internal/repo"
)

// T1（白盒）：直接调用 transitionOrderTx 钉住 CAS 输家分支。
//
// service_test 里的并发用例（TestFulfillment_ConcurrentCancelCASLoser）走的是真实 CancelOrder；
// 这里用一个**过期快照**把路径确定化：快照仍是 PENDING_PAYMENT（能过 domain 状态机），
// 但库里同一行已被别的操作改成 CANCELLED —— UPDATE 的 WHERE status=from_status 落空，
// 必须映射为 ErrInvalidTransition，而不是 pgx.ErrNoRows 或「成功」。
// 删掉 SQL 的 AND status=from_status、或删掉 ErrNoRows 的映射，这条测试都会红。
func TestTransitionOrderTx_CASLoserMapsToErrInvalidTransition(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("未设置 DATABASE_URL，跳过需要数据库的集成测试（check-all.sh 会在这种情况下直接判定失败）")
	}
	ctx := context.Background()
	pool, err := postgres.New(ctx, dsn)
	if err != nil {
		t.Fatalf("连接数据库失败: %v", err)
	}
	t.Cleanup(pool.Close)
	q := repo.New(pool)

	userID := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, role, wechat_openid, nickname)
		VALUES ($1, 'user', $2, 'CAS 白盒测试用户')`, userID, "cas_white_"+userID[:8]); err != nil {
		t.Fatalf("插入用户失败: %v", err)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, _ = pool.Exec(c, `DELETE FROM orders WHERE user_id = $1`, userID)
		_, _ = pool.Exec(c, `DELETE FROM users WHERE id = $1`, userID)
	})

	newOrder := func(status string) string {
		id := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO orders (id, order_no, user_id, status, total_cents, expires_at)
			VALUES ($1, $2, $3, $4, 0, now() + interval '15 minutes')`,
			id, "CAS-"+id[:8], userID, status); err != nil {
			t.Fatalf("插入订单失败: %v", err)
		}
		return id
	}

	// 正控制：快照与库内状态一致时，transitionOrderTx 正常返回更新后的订单。
	freshID := newOrder("PENDING_PAYMENT")
	fresh, err := q.GetOrderByID(ctx, freshID)
	if err != nil {
		t.Fatalf("读取订单失败: %v", err)
	}
	updated, err := transitionOrderTx(ctx, q, fresh, domain.OrderCancelled)
	if err != nil {
		t.Fatalf("一致快照流转失败: %v", err)
	}
	if updated.Status != string(domain.OrderCancelled) {
		t.Fatalf("流转后状态 = %s，want CANCELLED", updated.Status)
	}

	// CAS 输家：快照仍是 PENDING_PAYMENT，但库里已被改成 CANCELLED（另一个已提交的赢家）。
	staleID := newOrder("CANCELLED")
	stale, err := q.GetOrderByID(ctx, staleID)
	if err != nil {
		t.Fatalf("读取订单失败: %v", err)
	}
	stale.Status = string(domain.OrderPendingPayment) // 模拟"读的时候还是待支付"的旧快照

	got, err := transitionOrderTx(ctx, q, stale, domain.OrderCancelled)
	if !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("CAS 输家错误 = %v（updated=%+v），want ErrInvalidTransition（WHERE status=from_status 落空要映射成它）", err, got)
	}
}
