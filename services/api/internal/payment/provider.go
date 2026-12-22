// Package payment 定义支付端口。
//
// 之所以先定接口再写实现：用户目前没有微信支付商户号，真实支付无法联调。
// 把 mock 与微信做成同一个接口的两个实现，配置切换即可 —— 资质到位后
// 只需要让 wechat 实现通过单测，不需要动业务代码。
package payment

import (
	"context"
	"errors"
	"net/http"
)

var (
	ErrNotImplemented = errors.New("该支付方式尚未实现")
	ErrInvalidNotify  = errors.New("支付回调格式非法")
)

// PrepayInput 是预下单的入参。
type PrepayInput struct {
	OrderID     string
	OrderNo     string
	AmountCents int64
	Description string
}

// PrepayOutput 是客户端调起支付所需的参数。
type PrepayOutput struct {
	Provider string
	PrepayID string
	Params   map[string]string
}

// NotifyEvent 是归一化后的支付回调事件。
// 真实微信有复杂的验签与解密，但吐出来必须是这个统一形状。
type NotifyEvent struct {
	Provider      string
	OutTradeNo    string
	TransactionID string
	EventType     string
	AmountCents   int64
	Success       bool
	Raw           map[string]any
}

// RefundInput 是渠道退款的入参。金额一律取本地退款单（不信任调用方传来的数字）。
type RefundInput struct {
	OrderID     string
	OrderNo     string
	RefundNo    string
	AmountCents int64
	Reason      string
}

// RefundOutput 是渠道退款结果。Success=false 表示渠道明确拒绝/失败（不是网络错误）。
type RefundOutput struct {
	Provider         string
	ProviderRefundID string
	Success          bool
}

// Provider 是支付端口。
type Provider interface {
	// Name 返回 provider 标识，与配置值一致（mock / wechat）。
	Name() string
	// Prepay 预下单，返回客户端调起支付所需参数。
	Prepay(ctx context.Context, in PrepayInput) (PrepayOutput, error)
	// ParseNotify 解析并校验回调，返回归一化事件。
	// 真实实现要在这里完成验签与解密 —— 验签失败必须返回错误，绝不能放行。
	ParseNotify(ctx context.Context, body []byte, headers http.Header) (NotifyEvent, error)
	// Refund 发起渠道退款。真实渠道必须用 RefundNo 作为商户退款单号（渠道侧幂等键），
	// 这样同一张退款单重试不会退两次钱。
	Refund(ctx context.Context, in RefundInput) (RefundOutput, error)
}
