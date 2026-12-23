package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/payment"
	"github.com/tutic/itiao-mall/services/api/internal/repo"
)

func uuidString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	return uuid.UUID(u.Bytes).String()
}

const (
	refundDecisionApprove = "APPROVE"
	refundDecisionReject  = "REJECT"
)

// newRefundNo 生成退款单号：RF + 时间戳 + 随机，作为渠道侧商户退款单号（幂等键）。
func newRefundNo(now time.Time) string {
	b := make([]byte, 5)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand 不可用: %v", err))
	}
	return "RF" + now.Format("20060102150405") + orderNoEncoding.EncodeToString(b)
}

// RequestOrderRefund 用户对已支付/已发货订单发起退款申请。
//
// 幂等：同一订单已有进行中（REQUESTED/PROCESSING）的退款单时直接返回既有申请，
// 不新建第二张 —— 唯一部分索引 order_refunds_active_order_uniq 兜住并发重复提交。
// 申请成功时订单进入 REFUNDING（resume_status 记下原状态，驳回/失败时恢复）。
func (s *Service) RequestOrderRefund(ctx context.Context, userID, orderID, reason string) (*repo.OrderRefund, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, domain.UserFacingf("请填写退款原因", domain.ErrValidation)
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("开启事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)

	// 只允许操作自己的订单；不是自己的订单一律 404。
	order, err := q.GetOrderForUser(ctx, repo.GetOrderForUserParams{ID: orderID, UserID: userID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("查询订单失败: %w", err)
	}

	if active, aerr := q.GetActiveRefundForOrder(ctx, order.ID); aerr == nil {
		return &active, nil
	} else if !errors.Is(aerr, pgx.ErrNoRows) {
		return nil, fmt.Errorf("查询进行中的退款失败: %w", aerr)
	}

	if !domain.OrderStatus(order.Status).CanTransitionTo(domain.OrderRefunding) {
		return nil, domain.UserFacingf("当前订单状态不支持申请退款", domain.ErrInvalidTransition)
	}
	if !order.MerchantID.Valid {
		// 历史混合商户订单没有 merchant_id，退款单必须归属一个商户，无法线上受理。
		return nil, domain.UserFacingf("该订单未归属商户，暂不支持在线退款", domain.ErrConflict)
	}

	// 先把订单钉在 REFUNDING（按原状态 CAS）：并发重复申请只有一个能成功。
	if _, err := transitionOrderTx(ctx, q, order, domain.OrderRefunding); err != nil {
		if errors.Is(err, domain.ErrInvalidTransition) {
			// 另一个并发请求已把订单改成 REFUNDING：回滚后回读它的退款单，按幂等返回。
			_ = tx.Rollback(ctx)
			if active, gerr := s.Q.GetActiveRefundForOrder(ctx, order.ID); gerr == nil {
				return &active, nil
			}
		}
		return nil, err
	}

	refund, err := q.CreateOrderRefund(ctx, repo.CreateOrderRefundParams{
		RefundNo:     newRefundNo(s.clock()),
		OrderID:      order.ID,
		MerchantID:   uuidString(order.MerchantID),
		UserID:       userID,
		AmountCents:  order.TotalCents,
		Reason:       reason,
		Status:       string(domain.RefundRequested),
		ResumeStatus: order.Status,
	})
	if err != nil {
		if isUniqueViolation(err) {
			_ = tx.Rollback(ctx)
			if active, gerr := s.Q.GetActiveRefundForOrder(ctx, order.ID); gerr == nil {
				return &active, nil
			}
		}
		return nil, fmt.Errorf("创建退款申请失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("提交事务失败: %w", err)
	}
	return &refund, nil
}

// GetOrderRefund 用户查看自己某笔订单的最新退款单；没有则 404。
func (s *Service) GetOrderRefund(ctx context.Context, userID, orderID string) (*repo.OrderRefund, error) {
	refund, err := s.Q.GetLatestRefundForUserOrder(ctx, repo.GetLatestRefundForUserOrderParams{
		OrderID: orderID, UserID: userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("查询退款申请失败: %w", err)
	}
	return &refund, nil
}

// ListMerchantRefunds 商户查看自己店铺的退款单。
func (s *Service) ListMerchantRefunds(ctx context.Context, merchantID, status string, page, pageSize int32) ([]repo.OrderRefund, int64, error) {
	lim, off := normalizePage(page, pageSize)
	params := repo.ListRefundsForMerchantParams{
		MerchantID: merchantID,
		Status:     normalizeSearch(status),
		Lim:        lim,
		Off:        off,
	}
	refunds, err := s.Q.ListRefundsForMerchant(ctx, params)
	if err != nil {
		return nil, 0, fmt.Errorf("查询商户退款单失败: %w", err)
	}
	total, err := s.Q.CountRefundsForMerchant(ctx, repo.CountRefundsForMerchantParams{
		MerchantID: merchantID, Status: params.Status,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("统计商户退款单数失败: %w", err)
	}
	return refunds, total, nil
}

// ListAdminRefunds 平台查看全部退款单（可裁决）。
func (s *Service) ListAdminRefunds(ctx context.Context, status string, page, pageSize int32) ([]repo.OrderRefund, int64, error) {
	lim, off := normalizePage(page, pageSize)
	statusFilter := normalizeSearch(status)
	refunds, err := s.Q.ListAllRefunds(ctx, repo.ListAllRefundsParams{
		Status: statusFilter, Lim: lim, Off: off,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("查询退款单列表失败: %w", err)
	}
	total, err := s.Q.CountAllRefunds(ctx, statusFilter)
	if err != nil {
		return nil, 0, fmt.Errorf("统计退款单数失败: %w", err)
	}
	return refunds, total, nil
}

// ReviewMerchantRefund 商户裁决自己订单的退款申请。
// 跨商户越权一律 ErrNotFound（404），不泄露退款单是否存在。
func (s *Service) ReviewMerchantRefund(ctx context.Context, merchantID, refundID, decision, rejectReason string) (*repo.OrderRefund, error) {
	refund, err := s.Q.GetRefundByID(ctx, refundID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("查询退款单失败: %w", err)
	}
	if refund.MerchantID != merchantID {
		return nil, domain.ErrNotFound
	}
	return s.reviewRefund(ctx, merchantID, refund, decision, rejectReason)
}

// ReviewAdminRefund 平台裁决任意退款申请（商户不处理或存在纠纷时兜底）。
func (s *Service) ReviewAdminRefund(ctx context.Context, adminID, refundID, decision, rejectReason string) (*repo.OrderRefund, error) {
	refund, err := s.Q.GetRefundByID(ctx, refundID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("查询退款单失败: %w", err)
	}
	return s.reviewRefund(ctx, adminID, refund, decision, rejectReason)
}

func (s *Service) reviewRefund(ctx context.Context, actorID string, refund repo.OrderRefund, decision, rejectReason string) (*repo.OrderRefund, error) {
	decision = strings.ToUpper(strings.TrimSpace(decision))
	rejectReason = strings.TrimSpace(rejectReason)
	cur := domain.RefundStatus(refund.Status)

	switch decision {
	case refundDecisionReject:
		if rejectReason == "" {
			return nil, domain.UserFacingf("驳回退款申请必须填写理由", domain.ErrValidation)
		}
		if _, err := cur.TransitionTo(domain.RefundRejected); err != nil {
			return nil, domain.UserFacingf("退款申请当前状态不可驳回", domain.ErrInvalidTransition)
		}
		return s.rejectRefund(ctx, actorID, refund, rejectReason)

	case refundDecisionApprove:
		if _, err := cur.TransitionTo(domain.RefundProcessing); err != nil {
			return nil, domain.UserFacingf("退款申请当前状态不可同意", domain.ErrInvalidTransition)
		}
		return s.approveRefund(ctx, actorID, refund)

	default:
		return nil, domain.UserFacingf("decision 只能是 APPROVE 或 REJECT", domain.ErrValidation)
	}
}

// rejectRefund 驳回：退款单 REQUESTED → REJECTED，并把订单从 REFUNDING 放回申请前状态（同一事务）。
func (s *Service) rejectRefund(ctx context.Context, actorID string, refund repo.OrderRefund, rejectReason string) (*repo.OrderRefund, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("开启事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)

	updated, err := q.RejectRefund(ctx, repo.RejectRefundParams{
		RejectReason: rejectReason,
		ReviewedBy:   actorID,
		ID:           refund.ID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.UserFacingf("退款申请已被处理", domain.ErrInvalidTransition)
		}
		return nil, fmt.Errorf("驳回退款失败: %w", err)
	}
	if err := s.resumeOrderAfterRefund(ctx, q, updated); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("提交事务失败: %w", err)
	}
	return &updated, nil
}

// resumeOrderAfterRefund 在退款被驳回/渠道退款失败后，把订单从 REFUNDING 恢复为申请前状态。
// 与退款单终态写入同事务：否则会留下「退款单已驳回、订单仍卡在退款中」的半成品。
func (s *Service) resumeOrderAfterRefund(ctx context.Context, q *repo.Queries, refund repo.OrderRefund) error {
	order, err := q.GetOrderByID(ctx, refund.OrderID)
	if err != nil {
		return fmt.Errorf("查询退款关联订单失败: %w", err)
	}
	resume := domain.OrderStatus(refund.ResumeStatus)
	if !resume.Valid() {
		return fmt.Errorf("退款单 resume_status 非法: %s", refund.ResumeStatus)
	}
	if _, err := transitionOrderTx(ctx, q, order, resume); err != nil {
		return err
	}
	return nil
}

// approveRefund 同意退款，三段式：
//
//	① 事务：退款单 REQUESTED → PROCESSING（裁决落盘，记 reviewed_by）
//	② 事务外：调用渠道退款（外部 IO 不能拿着数据库事务做）
//	③ 事务：成功 → 退款单 SUCCEEDED + 订单 REFUNDING → REFUNDED（触发器同事务撤销数字资源权益）；
//	        渠道明确失败（Success=false 且无 error）→ 退款单 FAILED + 订单恢复到申请前状态；
//	        渠道调用出错（超时/5xx/断连，结果未知）→ 不落终态、不恢复订单，退款单保持 PROCESSING、
//	        订单保持 REFUNDING，并向上返回错误（绝不能当失败处理，否则用户再申请会拿到新的
//	        refund_no，渠道可能二次退款）。
//
// 注：②成功后或出错后若没有后续重试，退款单会停在 PROCESSING。渠道侧以 refund_no 作幂等键，
// 重试同一张退款单不会重复退款；自动补偿扫描（PROCESSING 超时重查）尚未实现。
func (s *Service) approveRefund(ctx context.Context, actorID string, refund repo.OrderRefund) (*repo.OrderRefund, error) {
	// ---- ① 裁决落盘 ----
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("开启事务失败: %w", err)
	}
	q := s.Q.WithTx(tx)

	order, err := q.GetOrderByID(ctx, refund.OrderID)
	if err != nil {
		_ = tx.Rollback(ctx)
		return nil, fmt.Errorf("查询退款关联订单失败: %w", err)
	}
	if domain.OrderStatus(order.Status) != domain.OrderRefunding {
		_ = tx.Rollback(ctx)
		return nil, fmt.Errorf("%w: 退款关联订单不在退款中状态（%s）", domain.ErrInvalidTransition, order.Status)
	}
	processing, err := q.BeginRefundProcessing(ctx, repo.BeginRefundProcessingParams{
		ReviewedBy: actorID,
		ID:         refund.ID,
	})
	if err != nil {
		_ = tx.Rollback(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.UserFacingf("退款申请已被处理", domain.ErrInvalidTransition)
		}
		return nil, fmt.Errorf("进入退款处理中失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("提交事务失败: %w", err)
	}

	// ---- ② 渠道退款 ----
	out, refundErr := s.Payment.Refund(ctx, payment.RefundInput{
		OrderID:     order.ID,
		OrderNo:     order.OrderNo,
		RefundNo:    processing.RefundNo,
		AmountCents: processing.AmountCents,
		Reason:      processing.Reason,
	})
	provider := out.Provider
	if provider == "" {
		provider = s.Payment.Name()
	}
	// 渠道调用本身出错 ≠ 渠道明确失败。provider.go 的契约写明：
	// Success=false 才是"渠道明确拒绝/失败（不是网络错误）"，error 表示结果未知
	// （超时/5xx/断连，钱可能已经退了）。结果未知时若标 FAILED 并恢复订单，
	// 用户可重新申请拿到新的 refund_no，渠道侧可能二次退款 —— 所以保持 PROCESSING。
	if refundErr != nil {
		s.Logger().Warn("渠道退款调用出错，结果未知；退款单保持 PROCESSING，待同 refund_no 重试",
			"refund_no", processing.RefundNo, "order_no", order.OrderNo, "err", refundErr)
		return nil, fmt.Errorf("渠道退款调用失败，结果未知，退款单保持处理中: %w", refundErr)
	}
	succeeded := out.Success

	// ---- ③ 结果落盘（与订单状态同一事务）----
	finalTx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("开启事务失败: %w", err)
	}
	defer func() { _ = finalTx.Rollback(ctx) }()
	fq := s.Q.WithTx(finalTx)

	if succeeded {
		done, err := fq.FinishRefundSuccess(ctx, repo.FinishRefundSuccessParams{
			Provider:         provider,
			ProviderRefundID: out.ProviderRefundID,
			ID:               processing.ID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, domain.UserFacingf("退款单已不在处理中状态", domain.ErrInvalidTransition)
			}
			return nil, fmt.Errorf("记录退款成功失败: %w", err)
		}
		// REFUNDING → REFUNDED：数字资源权益撤销由同事务触发器完成。
		if _, err := transitionOrderTx(ctx, fq, order, domain.OrderRefunded); err != nil {
			return nil, err
		}
		if err := finalTx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("提交事务失败: %w", err)
		}
		return &done, nil
	}

	// 渠道明确失败（Success=false）：退款单记 FAILED，订单恢复申请前状态。
	failed, err := fq.FinishRefundFailed(ctx, repo.FinishRefundFailedParams{
		Provider:         provider,
		ProviderRefundID: out.ProviderRefundID,
		ID:               processing.ID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.UserFacingf("退款单已不在处理中状态", domain.ErrInvalidTransition)
		}
		return nil, fmt.Errorf("记录退款失败失败: %w", err)
	}
	if err := s.resumeOrderAfterRefund(ctx, fq, failed); err != nil {
		return nil, err
	}
	if err := finalTx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("提交事务失败: %w", err)
	}
	return &failed, nil
}
