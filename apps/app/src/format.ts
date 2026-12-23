import type { OrderRefundStatus, OrderStatus } from './api/client';

/**
 * 金额一律以「分」为整数在网络上传输（契约里叫 *_cents），只在这里转成展示字符串。
 * 用整数分是为了避开浮点数误差 —— 0.1 + 0.2 !== 0.3 这种事不该出现在钱上。
 */
export function formatCents(cents: number): string {
  const negative = cents < 0;
  const abs = Math.abs(cents);
  const yuan = Math.floor(abs / 100);
  const fen = abs % 100;
  return `${negative ? '-' : ''}¥${yuan}.${String(fen).padStart(2, '0')}`;
}

export const ORDER_STATUS_LABEL: Record<OrderStatus, string> = {
  CREATED: '已创建',
  PENDING_PAYMENT: '待支付',
  PAID: '已支付',
  SHIPPED: '已发货',
  COMPLETED: '已完成',
  CANCELLED: '已取消',
  REFUNDING: '退款中',
  REFUNDED: '已退款',
};

/** 已支付之后的订单不该再出现"去支付"按钮 —— 状态判断集中在这里，别散到各个页面。 */
export function isPayable(status: OrderStatus): boolean {
  return status === 'CREATED' || status === 'PENDING_PAYMENT';
}

/** 可取消：未支付且未进入终态。 */
export function isCancellable(status: OrderStatus): boolean {
  return isPayable(status);
}

/** 可申请退款：已支付（含已发货），与后端状态机 PAID/SHIPPED → REFUNDING 对齐。 */
export function isRefundable(status: OrderStatus): boolean {
  return status === 'PAID' || status === 'SHIPPED';
}

/** 待发货：已支付且尚未发货，商户端可执行发货。 */
export function isAwaitingShipment(status: OrderStatus): boolean {
  return status === 'PAID';
}

/** 已发货：用户端可确认收货。 */
export function isShipped(status: OrderStatus): boolean {
  return status === 'SHIPPED';
}

/** 有进行中的退款申请：订单处于 REFUNDING，等待商户/平台裁决。 */
export function isRefunding(status: OrderStatus): boolean {
  return status === 'REFUNDING';
}

/** 订单已进入无需用户继续操作的终态（已完成 / 已取消 / 已退款）。 */
export function isOrderFinished(status: OrderStatus): boolean {
  return status === 'COMPLETED' || status === 'CANCELLED' || status === 'REFUNDED';
}

/** 地址展示：地区为空时不要留多余空格（与后端 fullAddress 的快照规则一致）。 */
export function formatAddress(region: string, detail: string): string {
  return region ? `${region} ${detail}` : detail;
}

/** 商品评分摘要：没有评价时说"暂无评价"，而不是显示容易被误解的 "0.0 分"。 */
export function formatRatingSummary(avg: number, count: number): string {
  if (count <= 0) return '暂无评价';
  return `${avg.toFixed(1)} 分 · ${count} 条评价`;
}

/** 星级展示（1–5 星，越界夹回区间）。 */
export function formatStars(rating: number): string {
  const n = Math.max(0, Math.min(5, Math.round(rating)));
  return `${'★'.repeat(n)}${'☆'.repeat(5 - n)}`;
}

/** 默认地址：列表里 is_default 的那条；后端保证有地址时一定有且只有一条。 */
export function pickDefaultAddress<T extends { is_default: boolean }>(items: T[]): T | null {
  return items.find((a) => a.is_default) ?? items[0] ?? null;
}

export const REFUND_STATUS_LABEL: Record<OrderRefundStatus, string> = {
  REQUESTED: '退款申请中',
  PROCESSING: '退款处理中',
  SUCCEEDED: '退款成功',
  REJECTED: '退款被驳回',
  FAILED: '退款失败',
};

/** 「已结束」筛选包含全部终态 —— 只筛 SUCCEEDED 会把驳回/失败的退款单漏掉。 */
export const FINISHED_REFUND_STATUSES: readonly OrderRefundStatus[] = [
  'SUCCEEDED',
  'REJECTED',
  'FAILED',
];

export type RefundBadgeTone = 'neutral' | 'warning' | 'success';

/** 退款单徽标配色：成功=成功色，驳回/失败=警告色，处理中/申请中=中性。 */
export function refundStatusTone(status: OrderRefundStatus): RefundBadgeTone {
  if (status === 'SUCCEEDED') return 'success';
  if (status === 'REJECTED' || status === 'FAILED') return 'warning';
  return 'neutral';
}

/** 后端 mock 回调需要一个 transaction_id，用它按 order_no 派生，保证重复回调可被幂等拦住。 */
export function mockTransactionId(orderNo: string): string {
  let hash = 0;
  for (let i = 0; i < orderNo.length; i += 1) {
    hash = (hash * 31 + orderNo.charCodeAt(i)) | 0;
  }
  return `mock_${orderNo}_${(hash >>> 0).toString(16)}`;
}
