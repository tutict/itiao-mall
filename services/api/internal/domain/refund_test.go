package domain

import (
	"errors"
	"testing"
)

// 1. 退款单合法流转必须全部放行。
func TestRefundStatus_ValidTransitions(t *testing.T) {
	cases := []struct{ from, to RefundStatus }{
		{RefundRequested, RefundProcessing},
		{RefundRequested, RefundRejected},
		{RefundProcessing, RefundSucceeded},
		{RefundProcessing, RefundFailed},
	}
	for _, c := range cases {
		got, err := c.from.TransitionTo(c.to)
		if err != nil {
			t.Errorf("%s → %s 应当合法，却报错: %v", c.from, c.to, err)
			continue
		}
		if got != c.to {
			t.Errorf("%s → %s 返回了错误的状态 %s", c.from, c.to, got)
		}
	}
}

// 2. 非法流转必须被拒，且返回 ErrInvalidTransition。
func TestRefundStatus_InvalidTransitions(t *testing.T) {
	cases := []struct{ from, to RefundStatus }{
		{RefundRequested, RefundSucceeded}, // 不能跳过 PROCESSING（渠道退款）
		{RefundRequested, RefundFailed},    // 不能跳过 PROCESSING
		{RefundProcessing, RefundRejected}, // 已进入渠道流程不能改判驳回
		{RefundSucceeded, RefundFailed},    // 终态无出边
		{RefundRejected, RefundProcessing}, // 终态无出边
		{RefundFailed, RefundRequested},    // 失败重新申请是新建一张单，不是复旧单
		{RefundSucceeded, RefundRequested},
	}
	for _, c := range cases {
		if _, err := c.from.TransitionTo(c.to); !errors.Is(err, ErrInvalidTransition) {
			t.Errorf("%s → %s 应当被拒且返回 ErrInvalidTransition，实际: %v", c.from, c.to, err)
		}
	}
}

// 3. 终态必须没有任何出边。
func TestRefundStatus_TerminalStatesHaveNoOutgoing(t *testing.T) {
	terminals := []RefundStatus{RefundSucceeded, RefundRejected, RefundFailed}
	all := []RefundStatus{RefundRequested, RefundProcessing, RefundSucceeded, RefundRejected, RefundFailed}
	for _, term := range terminals {
		if !term.IsTerminal() {
			t.Errorf("%s 应当是终态", term)
		}
		for _, target := range all {
			if _, err := term.TransitionTo(target); !errors.Is(err, ErrInvalidTransition) {
				t.Errorf("终态 %s 不该能流转到 %s，实际: %v", term, target, err)
			}
		}
	}
}

// 4. 未知状态必须被判非法。
func TestRefundStatus_UnknownRejected(t *testing.T) {
	bogus := RefundStatus("DONE")
	if bogus.Valid() {
		t.Fatal("DONE 不该被判为合法退款状态")
	}
	if _, err := RefundRequested.TransitionTo(bogus); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("流转到未知状态应返回 ErrInvalidTransition，实际: %v", err)
	}
	if _, err := bogus.TransitionTo(RefundSucceeded); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("从未知状态出发应返回 ErrInvalidTransition，实际: %v", err)
	}
}

// 5. 每个声明的退款状态都必须能从 REQUESTED 走到（漏边/多状态立刻报红）。
func TestRefundStatus_AllStatesReachableFromRequested(t *testing.T) {
	reached := map[RefundStatus]bool{RefundRequested: true}
	queue := []RefundStatus{RefundRequested}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, next := range allowedRefundTransitions[cur] {
			if !reached[next] {
				reached[next] = true
				queue = append(queue, next)
			}
		}
	}
	for state := range allowedRefundTransitions {
		if !reached[state] {
			t.Errorf("退款状态 %s 从 REQUESTED 不可达", state)
		}
	}
}
