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

// 与 docs/openapi/openapi.yaml 的字段上限对齐（ShipOrderRequest 50/64、RequestRefundRequest 500、
// ReviewRefundRequest 500）。按字符数而非字节数计（中文一个字 3 字节）。
// 迁移 0010 给对应列补了同口径的 CHECK：应用层给 400 文案，数据库层兜底防绕过。
const (
	maxShipCarrierRunes  = 50
	maxTrackingNoRunes   = 64
	maxRefundReasonRunes = 500
	maxRejectReasonRunes = 500
)

// transitionOrderTx 是订单状态流转的唯一执行点（P0-1）。
//
// 两个不变量都在这里落地：
//  1. 先过 domain 状态机（非法流转在碰数据库之前就被拒，错误是 ErrInvalidTransition）；
//  2. 再按旧状态做 CAS（WHERE id=? AND status=from_status）。并发时只有一个赢家，
//     输家拿到 pgx.ErrNoRows —— 转成 ErrInvalidTransition（对外 409「状态不允许该操作」）。
//
// 状态补偿动作（释放库存 / 授权益 / 撤权触发器）由调用方在同一事务里紧随其后执行：
// 这样「状态改了但补偿没做」不会留到事务外，CAS 失败时补偿也随事务一起回滚。
func transitionOrderTx(ctx context.Context, q *repo.Queries, order repo.Order, to domain.OrderStatus) (repo.Order, error) {
	if _, err := domain.OrderStatus(order.Status).TransitionTo(to); err != nil {
		return repo.Order{}, err
	}
	updated, err := q.TransitionOrder(ctx, repo.TransitionOrderParams{
		ID:         order.ID,
		FromStatus: order.Status,
		ToStatus:   string(to),
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return repo.Order{}, fmt.Errorf("%w: 订单状态已被其他操作改变", domain.ErrInvalidTransition)
		}
		return repo.Order{}, fmt.Errorf("更新订单状态失败: %w", err)
	}
	return updated, nil
}

// releaseOrderStockTx 把取消订单预占的实物库存还回去。
// 只释放 PHYSICAL 明细（数字资源下单时本就不扣库存，还回去会凭空造库存）。
func releaseOrderStockTx(ctx context.Context, q *repo.Queries, orderID string) error {
	items, err := q.ListOrderItemsForStockRelease(ctx, orderID)
	if err != nil {
		return fmt.Errorf("查询待释放库存明细失败: %w", err)
	}
	for _, it := range items {
		if err := q.IncrementSkuStock(ctx, repo.IncrementSkuStockParams{SkuID: it.SkuID, Qty: it.Qty}); err != nil {
			return fmt.Errorf("释放库存失败: %w", err)
		}
	}
	return nil
}

func loadOrderView(ctx context.Context, q *repo.Queries, order repo.Order) (*OrderView, error) {
	items, err := q.ListOrderItems(ctx, order.ID)
	if err != nil {
		return nil, fmt.Errorf("查询订单明细失败: %w", err)
	}
	return &OrderView{Order: order, Items: items}, nil
}

// CancelOrder 用户取消自己的未支付订单并释放预占库存。
// 已支付订单不能走取消（要走退款），由状态机拒绝。
func (s *Service) CancelOrder(ctx context.Context, userID, orderID string) (*OrderView, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("开启事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)

	order, err := q.GetOrderForUser(ctx, repo.GetOrderForUserParams{ID: orderID, UserID: userID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("查询订单失败: %w", err)
	}
	if !domain.OrderStatus(order.Status).CanTransitionTo(domain.OrderCancelled) {
		return nil, domain.UserFacingf("当前订单状态不可取消（已支付订单请申请退款）", domain.ErrInvalidTransition)
	}
	updated, err := transitionOrderTx(ctx, q, order, domain.OrderCancelled)
	if err != nil {
		return nil, err
	}
	if err := releaseOrderStockTx(ctx, q, updated.ID); err != nil {
		return nil, err
	}
	view, err := loadOrderView(ctx, q, updated)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("提交事务失败: %w", err)
	}
	return view, nil
}

// ConfirmOrder 用户确认收货：SHIPPED → COMPLETED。只有已发货的实物订单可用。
func (s *Service) ConfirmOrder(ctx context.Context, userID, orderID string) (*OrderView, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("开启事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)

	order, err := q.GetOrderForUser(ctx, repo.GetOrderForUserParams{ID: orderID, UserID: userID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("查询订单失败: %w", err)
	}
	if !domain.OrderStatus(order.Status).CanTransitionTo(domain.OrderCompleted) {
		return nil, domain.UserFacingf("订单尚未发货或已结束，不能确认收货", domain.ErrInvalidTransition)
	}
	updated, err := transitionOrderTx(ctx, q, order, domain.OrderCompleted)
	if err != nil {
		return nil, err
	}
	view, err := loadOrderView(ctx, q, updated)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("提交事务失败: %w", err)
	}
	return view, nil
}

// ShipOrder 商户发货：PAID → SHIPPED，并在同一事务里写入承运商与物流单号。
// 跨商户订单一律 404（GetOrderForMerchant 查不到），不泄露订单是否存在。
func (s *Service) ShipOrder(ctx context.Context, merchantID, orderID, carrier, trackingNo string) (*OrderView, error) {
	carrier = strings.TrimSpace(carrier)
	trackingNo = strings.TrimSpace(trackingNo)
	if carrier == "" || trackingNo == "" {
		return nil, domain.UserFacingf("请填写承运商与物流单号", domain.ErrValidation)
	}
	if utf8.RuneCountInString(carrier) > maxShipCarrierRunes {
		return nil, domain.UserFacingf("承运商名称不能超过 50 个字", domain.ErrValidation)
	}
	if utf8.RuneCountInString(trackingNo) > maxTrackingNoRunes {
		return nil, domain.UserFacingf("物流单号不能超过 64 个字", domain.ErrValidation)
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("开启事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)

	order, err := q.GetOrderForMerchant(ctx, repo.GetOrderForMerchantParams{ID: orderID, MerchantID: merchantID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("查询订单失败: %w", err)
	}
	// 只允许 PAID 发货。不能用通用的 CanTransitionTo(SHIPPED)：
	// 状态机里 REFUNDING → SHIPPED 是「退款被驳回/渠道失败后恢复原状态」的回边，
	// 不是「退款中还能发货」的许可。若放行，订单会带着进行中的退款单变成 SHIPPED，
	// 之后退款单既无法同意（要求订单仍为 REFUNDING）也无法驳回（resume CAS 失败），
	// 永久卡在 REQUESTED。
	if domain.OrderStatus(order.Status) != domain.OrderPaid {
		return nil, domain.UserFacingf("只有已支付且未发货的订单可以发货", domain.ErrInvalidTransition)
	}
	// 先写物流（保留已有收货快照），再 CAS 状态；CAS 失败时物流信息随事务回滚，
	// 不会留下「已填单号但状态仍是待发货」的半成品。
	if err := q.SetOrderShipping(ctx, repo.SetOrderShippingParams{
		ShippingName:       order.ShippingName,
		ShippingPhone:      order.ShippingPhone,
		ShippingAddress:    order.ShippingAddress,
		ShippingCarrier:    carrier,
		ShippingTrackingNo: trackingNo,
		ID:                 order.ID,
		MerchantID:         merchantID,
	}); err != nil {
		return nil, fmt.Errorf("写入物流信息失败: %w", err)
	}
	updated, err := transitionOrderTx(ctx, q, order, domain.OrderShipped)
	if err != nil {
		return nil, err
	}
	view, err := loadOrderView(ctx, q, updated)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("提交事务失败: %w", err)
	}
	return view, nil
}

// ListMerchantOrders 商户查看自己的订单（按 merchant_id 隔离）。
func (s *Service) ListMerchantOrders(ctx context.Context, merchantID, status string, page, pageSize int32) ([]OrderView, int64, error) {
	lim, off := normalizePage(page, pageSize)
	params := repo.ListOrdersForMerchantParams{
		MerchantID: merchantID,
		Status:     normalizeSearch(status),
		Lim:        lim,
		Off:        off,
	}
	orders, err := s.Q.ListOrdersForMerchant(ctx, params)
	if err != nil {
		return nil, 0, fmt.Errorf("查询商户订单失败: %w", err)
	}
	total, err := s.Q.CountOrdersForMerchant(ctx, repo.CountOrdersForMerchantParams{
		MerchantID: merchantID, Status: params.Status,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("统计商户订单数失败: %w", err)
	}
	views := make([]OrderView, 0, len(orders))
	for _, o := range orders {
		items, err := s.Q.ListOrderItems(ctx, o.ID)
		if err != nil {
			return nil, 0, fmt.Errorf("查询订单明细失败: %w", err)
		}
		views = append(views, OrderView{Order: o, Items: items})
	}
	return views, total, nil
}

// GetMerchantOrder 商户读单：跨商户返回 ErrNotFound（404）。
func (s *Service) GetMerchantOrder(ctx context.Context, merchantID, orderID string) (*OrderView, error) {
	order, err := s.Q.GetOrderForMerchant(ctx, repo.GetOrderForMerchantParams{ID: orderID, MerchantID: merchantID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("查询订单失败: %w", err)
	}
	return loadOrderView(ctx, s.Q, order)
}

// CancelExpiredOrders 由后台 worker 周期调用：把超过 expires_at 仍待支付的订单取消并释放库存。
// 返回成功取消的笔数。单笔失败只记日志不阻断其余；并发下 CAS 输家直接跳过。
func (s *Service) CancelExpiredOrders(ctx context.Context, limit int32) (int, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	orders, err := s.Q.ListExpiredPendingOrders(ctx, limit)
	if err != nil {
		return 0, fmt.Errorf("查询超时未支付订单失败: %w", err)
	}
	cancelled := 0
	for _, o := range orders {
		ok, cerr := s.cancelExpiredOne(ctx, o.ID)
		if cerr != nil {
			if errors.Is(cerr, context.Canceled) {
				return cancelled, cerr
			}
			s.Logger().Error("超时关单失败", "order_id", o.ID, "err", cerr)
			continue
		}
		if ok {
			cancelled++
		}
	}
	return cancelled, nil
}

func (s *Service) cancelExpiredOne(ctx context.Context, orderID string) (bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("开启事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)

	// 事务内重读，不信任列表那一刻的快照：
	// 列表之后用户可能已支付或已取消，也可能已被别的并发 worker 处理。
	cur, err := q.GetOrderByID(ctx, orderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("重读订单失败: %w", err)
	}
	if !domain.OrderStatus(cur.Status).CanTransitionTo(domain.OrderCancelled) {
		return false, nil
	}
	if !cur.ExpiresAt.Valid || !cur.ExpiresAt.Time.Before(s.clock()) {
		return false, nil
	}
	updated, err := transitionOrderTx(ctx, q, cur, domain.OrderCancelled)
	if err != nil {
		if errors.Is(err, domain.ErrInvalidTransition) {
			return false, nil // 被支付回调或用户取消抢先了
		}
		return false, err
	}
	if err := releaseOrderStockTx(ctx, q, updated.ID); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("提交事务失败: %w", err)
	}
	return true, nil
}

// RunOrderExpiryLoop 是超时关单的后台循环，由 cmd 层用服务级 ctx 启动。
func (s *Service) RunOrderExpiryLoop(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n, err := s.CancelExpiredOrders(ctx, 100)
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					s.Logger().Error("超时关单扫描失败", "err", err)
				}
				continue
			}
			if n > 0 {
				s.Logger().Info("超时关单完成", "cancelled", n)
			}
		}
	}
}
