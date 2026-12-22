package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/payment"
	"github.com/tutic/itiao-mall/services/api/internal/repo"
)

// ============ 商品 ============

func (s *Service) ListProducts(ctx context.Context, q, category string, page, pageSize int32) ([]repo.ListProductsRow, int64, error) {
	lim, off := normalizePage(page, pageSize)
	params := repo.ListProductsParams{
		Q:        normalizeSearch(q),
		Category: normalizeSearch(category),
		Lim:      lim,
		Off:      off,
	}

	rows, err := s.Q.ListProducts(ctx, params)
	if err != nil {
		return nil, 0, fmt.Errorf("查询商品列表失败: %w", err)
	}
	total, err := s.Q.CountProducts(ctx, repo.CountProductsParams{Q: params.Q, Category: params.Category})
	if err != nil {
		return nil, 0, fmt.Errorf("统计商品数失败: %w", err)
	}
	return rows, total, nil
}

func (s *Service) GetProduct(ctx context.Context, productID string) (repo.GetProductByIDRow, []repo.Sku, error) {
	p, err := s.Q.GetProductByID(ctx, productID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return repo.GetProductByIDRow{}, nil, domain.ErrNotFound
		}
		return repo.GetProductByIDRow{}, nil, fmt.Errorf("查询商品失败: %w", err)
	}
	skus, err := s.Q.ListSkusByProduct(ctx, p.ID)
	if err != nil {
		return repo.GetProductByIDRow{}, nil, fmt.Errorf("查询 SKU 失败: %w", err)
	}
	return p, skus, nil
}

// ============ 购物车 ============

func (s *Service) GetCart(ctx context.Context, userID string) ([]repo.ListCartItemsRow, int64, error) {
	items, err := s.Q.ListCartItems(ctx, userID)
	if err != nil {
		return nil, 0, fmt.Errorf("查询购物车失败: %w", err)
	}
	var total int64
	for _, it := range items {
		total += it.PriceCents * int64(it.Qty)
	}
	return items, total, nil
}

// PutCartItem 加购/改数量。
//
// 刻意不在这里校验库存 —— 购物车是"想要什么"，库存是下单时才裁决的事。
// 这里放行超库存，由响应里的 stock 字段让前端决定要不要禁用按钮；
// 否则压测和真实使用中都会出现"加购失败"这种反直觉的结果。
func (s *Service) PutCartItem(ctx context.Context, userID, skuID string, qty int32) error {
	if qty <= 0 {
		return s.Q.DeleteCartItem(ctx, repo.DeleteCartItemParams{UserID: userID, SkuID: skuID})
	}
	sku, err := s.Q.GetSkuForOrder(ctx, skuID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrNotFound
		}
		return fmt.Errorf("查询 SKU 失败: %w", err)
	}
	if sku.DeliveryType != DeliveryPhysical {
		return domain.UserFacingf("数字资源请使用单独购买流程", domain.ErrConflict)
	}
	if err := s.Q.UpsertCartItem(ctx, repo.UpsertCartItemParams{
		UserID: userID, SkuID: skuID, Qty: qty,
	}); err != nil {
		return fmt.Errorf("更新购物车失败: %w", err)
	}
	return nil
}

func (s *Service) DeleteCartItem(ctx context.Context, userID, skuID string) error {
	if err := s.Q.DeleteCartItem(ctx, repo.DeleteCartItemParams{UserID: userID, SkuID: skuID}); err != nil {
		return fmt.Errorf("删除购物车条目失败: %w", err)
	}
	return nil
}

// ============ 订单 ============

// CreateOrder 是 P0 最关键的一条路径：预占库存 + 建单 + 幂等，全部在一个事务里。
//
// 防超卖靠 DecrementSkuStock 的条件更新（WHERE stock >= qty），影响行数为 0 即库存不足，
// 由 Postgres 的行锁保证原子性 —— 不需要分布式锁，也不需要分布式事务。
func (s *Service) CreateOrder(
	ctx context.Context, userID, idempotencyKey string, lines []OrderLineInput,
) (*OrderView, error) {
	// 不带 address_id：实物订单使用用户的默认收货地址。
	return s.CreateOrderWithAddress(ctx, userID, idempotencyKey, lines, "")
}

// CreateOrderWithAddress 与 CreateOrder 相同，但允许显式指定收货地址（addressID 为空表示默认地址）。
// 实物订单必须有收货地址（否则 ErrValidation）；数字资源订单不需要，addressID 被忽略。
func (s *Service) CreateOrderWithAddress(
	ctx context.Context, userID, idempotencyKey string, lines []OrderLineInput, addressID string,
) (*OrderView, error) {
	if len(lines) == 0 {
		return nil, fmt.Errorf("%w: 下单明细为空", domain.ErrCartEmpty)
	}

	// 幂等快路径：命中直接返回既有订单，不重放开事务。
	if idempotencyKey != "" {
		if existing, err := s.Q.GetOrderByIdempotencyKey(ctx, repo.GetOrderByIdempotencyKeyParams{
			UserID: userID, IdempotencyKey: idempotencyKey,
		}); err == nil {
			items, ierr := s.Q.ListOrderItems(ctx, existing.ID)
			if ierr != nil {
				return nil, fmt.Errorf("查询订单明细失败: %w", ierr)
			}
			return &OrderView{Order: existing, Items: items}, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("幂等查询失败: %w", err)
		}
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("开启事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := s.Q.WithTx(tx)

	type resolvedLine struct {
		sku        repo.Sku
		qty        int32
		delivery   string
		merchantID string
	}
	resolved := make([]resolvedLine, 0, len(lines))
	var total int64
	checkoutDelivery := ""
	orderMerchantID := ""

	for _, line := range lines {
		if line.Qty <= 0 {
			return nil, fmt.Errorf("%w: 数量必须大于 0", domain.ErrConflict)
		}

		sku, err := q.GetSkuForOrder(ctx, line.SkuID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, fmt.Errorf("%w: SKU %s", domain.ErrNotFound, line.SkuID)
			}
			return nil, fmt.Errorf("查询 SKU 失败: %w", err)
		}

		// 一张订单只归属一个商户：履约、发货、退款都按 merchant_id 隔离，
		// 混合商户订单无法落到单个商户名下（P0-2）。
		if orderMerchantID == "" {
			orderMerchantID = sku.MerchantID
		} else if orderMerchantID != sku.MerchantID {
			return nil, domain.UserFacingf("一次下单只能包含同一商户的商品", domain.ErrConflict)
		}

		delivery, err := mergeOrderDeliveryType(checkoutDelivery, sku.DeliveryType)
		if err != nil {
			return nil, err
		}
		checkoutDelivery = delivery
		if delivery == DeliveryDigital {
			if len(lines) != 1 || line.Qty != 1 {
				return nil, domain.UserFacingf("数字资源必须单独购买且数量为 1", domain.ErrConflict)
			}
			if _, err := q.IsPublishedResourceSKU(ctx, sku.ID); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return nil, domain.ErrNotFound
				}
				return nil, fmt.Errorf("校验数字资源状态失败: %w", err)
			}
		}
		total += sku.PriceCents * int64(line.Qty)
		resolved = append(resolved, resolvedLine{
			sku: repo.Sku{ID: sku.ID, ProductID: sku.ProductID, Name: sku.Name,
				PriceCents: sku.PriceCents, Stock: sku.Stock, CreatedAt: sku.CreatedAt, UpdatedAt: sku.UpdatedAt},
			qty: line.Qty, delivery: delivery, merchantID: sku.MerchantID,
		})
	}

	// 实物订单必须有收货地址：addressID 缺省取默认地址，没有地址直接拒（400）。
	// 排在扣库存之前 —— 地址不合法时不能先动库存再靠回滚补救。
	// 数字资源订单没有物流，不要求地址，快照保持空串。
	var shipping orderShipping
	if checkoutDelivery == DeliveryPhysical {
		shipping, err = resolveShippingAddressTx(ctx, q, userID, addressID)
		if err != nil {
			return nil, err
		}
	}

	// Reserve physical inventory only after every line has passed delivery-type checks.
	// Digital packages have no finite stock and never touch the physical stock counter.
	for _, r := range resolved {
		if r.delivery == DeliveryDigital {
			continue
		}
		if _, err := q.DecrementSkuStock(ctx, repo.DecrementSkuStockParams{SkuID: r.sku.ID, Qty: r.qty}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, fmt.Errorf("%w: SKU %s 当前库存 %d，需要 %d",
					domain.ErrInsufficientStock, r.sku.ID, r.sku.Stock, r.qty)
			}
			return nil, fmt.Errorf("扣减库存失败: %w", err)
		}
	}

	// 让状态机真正成为生产路径的一部分，而不是只活在测试里。
	status, err := domain.OrderCreated.TransitionTo(domain.OrderPendingPayment)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	order, err := q.CreateOrder(ctx, repo.CreateOrderParams{
		OrderNo:         newOrderNo(now),
		UserID:          userID,
		MerchantID:      pgUUID(orderMerchantID),
		TotalCents:      total,
		IdempotencyKey:  nullIfEmpty(idempotencyKey),
		ExpiresAt:       pgtypeTimestamptz(now.Add(s.PendingTTL)),
		Status:          string(status),
		ShippingName:    shipping.Name,
		ShippingPhone:   shipping.Phone,
		ShippingAddress: shipping.Address,
	})
	if err != nil {
		// 并发重复提交：唯一约束兜底。回滚后读回已经建好的那一单。
		if isUniqueViolation(err) && idempotencyKey != "" {
			_ = tx.Rollback(ctx)
			existing, gerr := s.Q.GetOrderByIdempotencyKey(ctx, repo.GetOrderByIdempotencyKeyParams{
				UserID: userID, IdempotencyKey: idempotencyKey,
			})
			if gerr != nil {
				return nil, fmt.Errorf("幂等回读失败: %w", gerr)
			}
			items, ierr := s.Q.ListOrderItems(ctx, existing.ID)
			if ierr != nil {
				return nil, fmt.Errorf("查询订单明细失败: %w", ierr)
			}
			return &OrderView{Order: existing, Items: items}, nil
		}
		return nil, fmt.Errorf("创建订单失败: %w", err)
	}

	items := make([]repo.OrderItem, 0, len(resolved))
	for _, r := range resolved {
		item, err := q.CreateOrderItem(ctx, repo.CreateOrderItemParams{
			OrderID:        order.ID,
			SkuID:          r.sku.ID,
			TitleSnapshot:  r.sku.Name,
			UnitPriceCents: r.sku.PriceCents,
			Qty:            r.qty,
		})
		if err != nil {
			return nil, fmt.Errorf("创建订单明细失败: %w", err)
		}
		items = append(items, item)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("提交事务失败: %w", err)
	}
	return &OrderView{Order: order, Items: items}, nil
}

func (s *Service) ListOrders(ctx context.Context, userID, status string, page, pageSize int32) ([]repo.Order, int64, error) {
	lim, off := normalizePage(page, pageSize)
	params := repo.ListOrdersForUserParams{
		UserID: userID,
		Status: normalizeSearch(status),
		Lim:    lim,
		Off:    off,
	}
	orders, err := s.Q.ListOrdersForUser(ctx, params)
	if err != nil {
		return nil, 0, fmt.Errorf("查询订单列表失败: %w", err)
	}
	total, err := s.Q.CountOrdersForUser(ctx, repo.CountOrdersForUserParams{
		UserID: userID, Status: params.Status,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("统计订单数失败: %w", err)
	}
	return orders, total, nil
}

// GetOrder 只返回属于该用户的订单 —— 越权访问一律当作"不存在"，不泄露订单是否存在。
func (s *Service) GetOrder(ctx context.Context, userID, orderID string) (*OrderView, error) {
	order, err := s.Q.GetOrderForUser(ctx, repo.GetOrderForUserParams{ID: orderID, UserID: userID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("查询订单失败: %w", err)
	}
	items, err := s.Q.ListOrderItems(ctx, order.ID)
	if err != nil {
		return nil, fmt.Errorf("查询订单明细失败: %w", err)
	}
	// 订单详情的评价列表：前端按 order_item_id 判断哪些明细已评，并展示已评内容。
	reviews, err := s.ListOrderReviews(ctx, order.ID)
	if err != nil {
		return nil, err
	}
	return &OrderView{Order: order, Items: items, Reviews: reviews}, nil
}

// ============ 支付 ============

func (s *Service) Prepay(ctx context.Context, userID, orderID string) (payment.PrepayOutput, repo.Order, error) {
	order, err := s.Q.GetOrderForUser(ctx, repo.GetOrderForUserParams{ID: orderID, UserID: userID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return payment.PrepayOutput{}, repo.Order{}, domain.ErrNotFound
		}
		return payment.PrepayOutput{}, repo.Order{}, fmt.Errorf("查询订单失败: %w", err)
	}
	// 只有待支付的订单能发起支付。已支付/已取消都要挡住，否则会重复下单。
	if order.Status != string(domain.OrderCreated) && order.Status != string(domain.OrderPendingPayment) {
		return payment.PrepayOutput{}, repo.Order{}, fmt.Errorf("%w: 订单当前状态为 %s",
			domain.ErrPaymentNotPending, order.Status)
	}

	out, err := s.Payment.Prepay(ctx, payment.PrepayInput{
		OrderID:     order.ID,
		OrderNo:     order.OrderNo,
		AmountCents: order.TotalCents,
		Description: "itiao-mall 订单 " + order.OrderNo,
	})
	if err != nil {
		return payment.PrepayOutput{}, repo.Order{}, fmt.Errorf("预下单失败: %w", err)
	}
	if err := s.Q.SetOrderPrepayID(ctx, repo.SetOrderPrepayIDParams{
		ID: order.ID, PrepayID: &out.PrepayID,
	}); err != nil {
		return payment.PrepayOutput{}, repo.Order{}, fmt.Errorf("记录 prepay_id 失败: %w", err)
	}
	return out, order, nil
}

// NotifyResult 是支付回调的处理结果。
type NotifyResult struct {
	Handled bool
	OrderNo string
	Status  string
}

// HandleNotify 处理支付回调。幂等靠两道闸：
//  1. payment_events 的 (provider, transaction_id) 唯一约束 —— 同一笔交易只落一次；
//  2. MarkOrderPaid 的 CAS —— 只有订单仍在待支付时才改状态。
//
// 金额核对排在**落任何数据之前**。回调报文里的金额是对端"说的"，不是事实；
// 以 out_trade_no 反查本地订单、用本地 total_cents 裁决，才是唯一可信的来源。
// 采信报文等于把定价权交给能构造请求的人 —— 实测过 total_cents=2274 的订单
// 被 amount_cents=1 的回调标记为已支付。
//
// 关键：金额不符时**连 payment_events 都不要碰**。这笔（错误的）交易号一旦占住
// (provider, transaction_id) 唯一键，同一笔交易的真回调再到达时就会被幂等判定
// 当成重复吞掉 —— 结果是用户付了钱、订单永远待支付。这是本条最容易写反的地方。
//
// （诚实说明：当前整段跑在一个事务里、拒绝路径会 defer Rollback，所以"先插入再
// 核对"并不会真的把事件持久化。把核对放在插入之前的价值在于这条唯一键连被碰到
// 的机会都没有 —— 将来若有人把插入挪出事务，这一步就是唯一防线。）
//
// 事件与状态变更在**同一个事务**里，因此同生共死：改状态失败时事件一并回滚
// （见下面两个 ErrNoRows 分支里的显式 Rollback），不会留下"有事件、无状态"的半成品。
func (s *Service) HandleNotify(ctx context.Context, body []byte, headers http.Header) (*NotifyResult, error) {
	ev, err := s.Payment.ParseNotify(ctx, body, headers)
	if err != nil {
		return nil, err
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("开启事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)

	// ★ 反查本地订单 + 核对金额。
	//
	// 订单不存在时不再走"插事件 → MarkOrderPaid 失败 → 回滚"那条路：
	// 那条路会先写一条指向未知订单的事件，且最终报 500（看起来像我们的 bug，
	// 实际是对端发了个我们不认识的交易号），应直接回 404。
	order, err := q.GetOrderByOrderNo(ctx, ev.OutTradeNo)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w: 交易号 %s 无对应订单", domain.ErrNotFound, ev.OutTradeNo)
		}
		return nil, fmt.Errorf("查询订单失败: %w", err)
	}
	if ev.AmountCents <= 0 || ev.AmountCents != order.TotalCents {
		s.Logger().Warn("支付回调金额与订单不符，已拒绝（订单保持待支付）",
			"order_no", order.OrderNo,
			"want_cents", order.TotalCents,
			"got_cents", ev.AmountCents,
			"transaction_id", ev.TransactionID,
		)
		return nil, domain.UserFacingf("支付金额与订单不符", domain.ErrPaymentAmountMismatch)
	}

	rawJSON := mustJSON(ev.Raw)
	if _, err := q.InsertPaymentEvent(ctx, repo.InsertPaymentEventParams{
		Provider:      ev.Provider,
		OutTradeNo:    ev.OutTradeNo,
		TransactionID: ev.TransactionID,
		EventType:     ev.EventType,
		AmountCents:   ev.AmountCents,
		Raw:           rawJSON,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// 唯一约束冲突：这笔交易此前已处理过。
			_ = tx.Rollback(ctx)
			order, oerr := s.Q.GetOrderByOrderNo(ctx, ev.OutTradeNo)
			if oerr != nil {
				return nil, fmt.Errorf("幂等命中后查询订单失败: %w", oerr)
			}
			return &NotifyResult{Handled: false, OrderNo: order.OrderNo, Status: order.Status}, nil
		}
		return nil, fmt.Errorf("写入支付事件失败: %w", err)
	}

	// 状态改写走唯一入口 transitionOrderTx（内部仍是 TransitionOrder 的 CAS by from_status）。
	// 先显式限定「只有待支付订单能被支付回调推进」：不能拿通用的 TransitionTo(PAID) 当守卫 ——
	// 状态机里 REFUNDING → PAID 是退款被驳回/渠道失败后的回边，若复用，一笔退款中的订单
	// 收到新的同额回调（真实渠道下 transaction_id 不同）就会被改回 PAID 并重新授数字权益，
	// 退款单随之永久卡死。订单创建即 PENDING_PAYMENT，CREATED 只是状态机起点。
	if order.Status != string(domain.OrderPendingPayment) {
		_ = tx.Rollback(ctx)
		s.Logger().Warn("支付回调到达时订单不在待支付状态",
			"order_no", order.OrderNo, "status", order.Status, "transaction_id", ev.TransactionID)
		return &NotifyResult{Handled: false, OrderNo: order.OrderNo, Status: order.Status}, nil
	}
	order, err = transitionOrderTx(ctx, q, order, domain.OrderPaid)
	if err != nil {
		if errors.Is(err, domain.ErrInvalidTransition) {
			// 并发下订单已离开待支付状态（被别的交易支付/取消/进入退款）。
			// 回滚事件插入，保持"事件与状态变更同生共死"。
			_ = tx.Rollback(ctx)
			cur, cerr := s.Q.GetOrderByOrderNo(ctx, ev.OutTradeNo)
			if cerr != nil {
				return nil, fmt.Errorf("查询订单失败: %w", cerr)
			}
			s.Logger().Warn("支付回调到达时订单不在待支付状态",
				"order_no", cur.OrderNo, "status", cur.Status, "transaction_id", ev.TransactionID)
			return &NotifyResult{Handled: false, OrderNo: cur.OrderNo, Status: cur.Status}, nil
		}
		return nil, fmt.Errorf("更新订单状态失败: %w", err)
	}
	if err := q.CreatePaidResourceEntitlementsForOrder(ctx, order.ID); err != nil {
		return nil, fmt.Errorf("授予付费数字资源权益失败: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("提交事务失败: %w", err)
	}
	return &NotifyResult{Handled: true, OrderNo: order.OrderNo, Status: order.Status}, nil
}
