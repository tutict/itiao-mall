package domain

import "fmt"

// RefundStatus 是退款单状态机的状态集合。
type RefundStatus string

const (
	RefundRequested  RefundStatus = "REQUESTED"
	RefundProcessing RefundStatus = "PROCESSING"
	RefundSucceeded  RefundStatus = "SUCCEEDED"
	RefundRejected   RefundStatus = "REJECTED"
	RefundFailed     RefundStatus = "FAILED"
)

// allowedRefundTransitions 是退款单状态机唯一的真源。
//
//	REQUESTED ──同意──> PROCESSING ──渠道成功──> SUCCEEDED
//	    │                    └──渠道失败──> FAILED
//	    └──驳回──> REJECTED
//
// 终态（SUCCEEDED / REJECTED / FAILED）没有再出去的边；
// FAILED 之后重新申请是新建一张退款单（旧单留档），不是把旧单改回 REQUESTED ——
// 后者会把「曾经失败过」这个事实抹掉。
var allowedRefundTransitions = map[RefundStatus][]RefundStatus{
	RefundRequested:  {RefundProcessing, RefundRejected},
	RefundProcessing: {RefundSucceeded, RefundFailed},
	RefundSucceeded:  {},
	RefundRejected:   {},
	RefundFailed:     {},
}

// IsTerminal 判断是否终态。
func (s RefundStatus) IsTerminal() bool {
	return len(allowedRefundTransitions[s]) == 0
}

// Valid 判断是否是已知状态。
func (s RefundStatus) Valid() bool {
	_, ok := allowedRefundTransitions[s]
	return ok
}

// CanTransitionTo 判断能否从当前状态流转到 next。
func (s RefundStatus) CanTransitionTo(next RefundStatus) bool {
	for _, allowed := range allowedRefundTransitions[s] {
		if allowed == next {
			return true
		}
	}
	return false
}

// TransitionTo 校验并返回下一个状态；非法流转返回 ErrInvalidTransition。
func (s RefundStatus) TransitionTo(next RefundStatus) (RefundStatus, error) {
	if !s.Valid() {
		return s, fmt.Errorf("%w: 未知退款状态 %q", ErrInvalidTransition, s)
	}
	if !next.Valid() {
		return s, fmt.Errorf("%w: 未知退款目标状态 %q", ErrInvalidTransition, next)
	}
	if !s.CanTransitionTo(next) {
		return s, fmt.Errorf("%w: 退款 %s → %s", ErrInvalidTransition, s, next)
	}
	return next, nil
}
