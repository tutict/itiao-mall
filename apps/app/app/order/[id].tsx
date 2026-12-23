import { router, useLocalSearchParams } from 'expo-router';
import { useCallback, useEffect, useRef, useState } from 'react';
import { TextInput, View } from 'react-native';
import { ApiError, type Order, type OrderRefund } from '../../src/api/client';
import { PAYMENT_PROVIDER } from '../../src/config';
import {
  formatCents,
  formatStars,
  isCancellable,
  isOrderFinished,
  isPayable,
  isRefundable,
  isRefunding,
  isShipped,
  ORDER_STATUS_LABEL,
  REFUND_STATUS_LABEL,
  refundStatusTone,
} from '../../src/format';
import { useSession } from '../../src/session';
import {
  Badge,
  Body,
  Button,
  Card,
  ErrorText,
  inputStyle,
  Loading,
  Muted,
  Price,
  Row,
  Screen,
  Title,
} from '../../src/ui';

/** 支付链路的每一步都带一个自增 id，作为列表 key 用。
 *  刻意不用数组下标当 key：那在列表可能重排/插入时会让 React 复用错节点。 */
type TraceEntry = { id: number; text: string };

export default function OrderDetailScreen() {
  const { id } = useLocalSearchParams<{ id: string }>();
  const { api, state } = useSession();
  const [order, setOrder] = useState<Order | null>(null);
  const [refund, setRefund] = useState<OrderRefund | null>(null);
  const [reason, setReason] = useState('');
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [trace, setTrace] = useState<TraceEntry[]>([]);
  const [reviewingItem, setReviewingItem] = useState<string | null>(null);
  const [rating, setRating] = useState(5);
  const [reviewContent, setReviewContent] = useState('');
  const traceSeq = useRef(0);
  const pushTrace = useCallback((text: string) => {
    traceSeq.current += 1;
    const entry = { id: traceSeq.current, text };
    setTrace((t) => [...t, entry]);
  }, []);

  const load = useCallback(async () => {
    // 直接打开/刷新订单详情时，会话还在从 localStorage 水合（status='loading'）。
    // 此时发请求不带 token 会拿到 401「未登录」，而之后水合完成也不会自动重拉 ——
    // 页面就永久停在错误态。必须等状态明确为 authed 再拉。
    if (!id || state.status !== 'authed') {
      setLoading(false);
      return;
    }
    setLoading(true);
    setError(null);
    try {
      setOrder(await api.getOrder(id));
      try {
        setRefund(await api.getOrderRefund(id));
      } catch (e) {
        // 404 = 这笔订单还没申请过退款；其它错误照常抛出
        if (e instanceof ApiError && e.status === 404) setRefund(null);
        else throw e;
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : '加载订单失败');
    } finally {
      setLoading(false);
    }
  }, [api, id, state.status]);

  useEffect(() => {
    void load();
  }, [load]);

  /**
   * mock 支付闭环：
   *   预下单（拿 prepay 参数）→ 触发网关回调 → 重新拉订单确认状态真的变了。
   *
   * 最后一步"重新拉一次"是关键：不能假设回调成功了订单就一定变了 ——
   * 状态以后端返回的为准，而不是以我们的期望为准。
   */
  async function pay() {
    if (!order) return;
    setBusy('pay');
    setError(null);
    setTrace([]);
    try {
      const prepay = await api.prepayOrder(order.id);
      pushTrace(
        `预下单成功 provider=${prepay.provider} amount=${formatCents(prepay.amount_cents)}`,
      );

      const result = await api.mockNotify(prepay.order_no, prepay.amount_cents);
      pushTrace(
        result.handled
          ? '回调处理成功'
          : '回调被幂等拦下（这笔 transaction_id 之前已处理过，订单状态未重复变更）',
      );

      const fresh = await api.getOrder(order.id);
      setOrder(fresh);
      pushTrace(`重新拉取订单 → ${ORDER_STATUS_LABEL[fresh.status]}`);
    } catch (e) {
      setError(e instanceof Error ? e.message : '支付失败');
    } finally {
      setBusy(null);
    }
  }

  async function runAction(
    key: string,
    action: () => Promise<unknown>,
    doneText: string,
  ): Promise<boolean> {
    setBusy(key);
    setError(null);
    try {
      await action();
      pushTrace(doneText);
      await load();
      return true;
    } catch (e) {
      setError(e instanceof Error ? e.message : '操作失败');
      return false;
    } finally {
      setBusy(null);
    }
  }

  async function submitRefund() {
    if (!order) return;
    if (!reason.trim()) {
      setError('请填写退款原因');
      return;
    }
    const submitted = await runAction(
      'refund',
      () => api.requestOrderRefund(order.id, reason.trim()),
      '已提交退款申请，等待商户处理',
    );
    // 失败时保留已填写的退款原因，用户改完可直接重试。
    if (submitted) setReason('');
  }

  /** 提交已完成订单某条明细的评价；成功后重新拉取订单以拿到本单评价列表。 */
  async function submitReview(orderItemId: string) {
    if (!order) return;
    const key = `review-${orderItemId}`;
    setBusy(key);
    setError(null);
    try {
      const content = reviewContent.trim();
      await api.createOrderReview(order.id, {
        order_item_id: orderItemId,
        rating,
        ...(content ? { content } : {}),
      });
      pushTrace(`已评价：${formatStars(rating)}`);
      setReviewingItem(null);
      setReviewContent('');
      setRating(5);
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : '提交评价失败');
    } finally {
      setBusy(null);
    }
  }

  if (state.status === 'loading') return <Loading label="恢复会话" />;
  if (state.status !== 'authed') {
    return (
      <Screen>
        <Card>
          <Title>还没登录</Title>
          <Button label="去登录" onPress={() => router.push('/')} />
        </Card>
      </Screen>
    );
  }

  if (loading && !order) return <Loading />;
  if (!order) return <ErrorText>{error ?? '订单不存在'}</ErrorText>;

  const payable = isPayable(order.status);
  const cancellable = isCancellable(order.status);
  const refundable = isRefundable(order.status);
  // 收货快照（name/phone/address）下单时就有；物流字段要等商户发货。
  // 只看 carrier/tracking 会让待支付订单看不到刚选好的收货地址。
  const hasShipping = Boolean(
    order.shipping_carrier ||
      order.shipping_tracking_no ||
      order.shipping_name ||
      order.shipping_address,
  );

  return (
    <Screen>
      <Card>
        <Row style={{ justifyContent: 'space-between' }}>
          <Title>{order.order_no}</Title>
          <Badge text={ORDER_STATUS_LABEL[order.status]} tone={payable ? 'warning' : 'success'} />
        </Row>
        <Muted>创建于 {new Date(order.created_at).toLocaleString()}</Muted>
        {order.paid_at ? <Muted>支付于 {new Date(order.paid_at).toLocaleString()}</Muted> : null}
        {order.shipped_at ? (
          <Muted>发货于 {new Date(order.shipped_at).toLocaleString()}</Muted>
        ) : null}
        {order.completed_at ? (
          <Muted>完成于 {new Date(order.completed_at).toLocaleString()}</Muted>
        ) : null}
        {payable ? (
          <Muted>请在 {new Date(order.expires_at).toLocaleString()} 前完成支付</Muted>
        ) : null}
      </Card>

      <Card>
        <Title>商品</Title>
        {order.items.map((item) => {
          // 评价按 order_item_id 对应明细（后端只返回本单评价）。
          const review = (order.reviews ?? []).find((r) => r.order_item_id === item.id);
          return (
            <View key={item.id} style={{ gap: 6 }}>
              <Row style={{ justifyContent: 'space-between' }}>
                <Muted>
                  {item.title_snapshot} ×{item.qty}
                </Muted>
                <Muted>{formatCents(item.unit_price_cents * item.qty)}</Muted>
              </Row>
              {review ? (
                <View style={{ gap: 2 }}>
                  <Muted>我的评价：{formatStars(review.rating)}</Muted>
                  {review.content ? <Body>{review.content}</Body> : <Muted>未填写评价内容</Muted>}
                </View>
              ) : order.status === 'COMPLETED' ? (
                reviewingItem === item.id ? (
                  <View style={{ gap: 6 }}>
                    <Muted>评分</Muted>
                    <Row style={{ flexWrap: 'wrap' }}>
                      {[1, 2, 3, 4, 5].map((n) => (
                        <Button
                          key={n}
                          label={`${n}星`}
                          variant={rating === n ? 'primary' : 'secondary'}
                          disabled={busy !== null}
                          onPress={() => setRating(n)}
                        />
                      ))}
                    </Row>
                    <TextInput
                      accessibilityLabel="评价内容"
                      placeholder="说说这件商品怎么样（选填）"
                      value={reviewContent}
                      onChangeText={setReviewContent}
                      maxLength={1000}
                      multiline
                      style={inputStyle}
                    />
                    <Row>
                      <Button
                        label="提交评价"
                        loading={busy === `review-${item.id}`}
                        disabled={busy !== null}
                        onPress={() => void submitReview(item.id)}
                      />
                      <Button
                        label="取消"
                        variant="secondary"
                        disabled={busy !== null}
                        onPress={() => {
                          setReviewingItem(null);
                          setReviewContent('');
                          setRating(5);
                        }}
                      />
                    </Row>
                  </View>
                ) : (
                  <Button
                    label="评价该商品"
                    variant="secondary"
                    disabled={busy !== null}
                    onPress={() => {
                      setReviewingItem(item.id);
                      setRating(5);
                      setReviewContent('');
                    }}
                  />
                )
              ) : null}
            </View>
          );
        })}
        <Row style={{ justifyContent: 'space-between' }}>
          <Title>合计</Title>
          <Price size={20}>{formatCents(order.total_cents)}</Price>
        </Row>
      </Card>

      {hasShipping ? (
        <Card>
          <Title>物流信息</Title>
          <Muted>承运商：{order.shipping_carrier || '—'}</Muted>
          <Muted>物流单号：{order.shipping_tracking_no || '—'}</Muted>
          {order.shipping_name ? (
            <Muted>
              收货人：{order.shipping_name} {order.shipping_phone ?? ''}
            </Muted>
          ) : null}
          {order.shipping_address ? <Muted>收货地址：{order.shipping_address}</Muted> : null}
        </Card>
      ) : null}

      {refund ? (
        <Card>
          <Row style={{ justifyContent: 'space-between' }}>
            <Title>退款申请</Title>
            <Badge
              text={REFUND_STATUS_LABEL[refund.status]}
              tone={refundStatusTone(refund.status)}
            />
          </Row>
          <Muted>退款单号：{refund.refund_no}</Muted>
          <Muted>退款金额：{formatCents(refund.amount_cents)}</Muted>
          {refund.reason ? <Muted>申请原因：{refund.reason}</Muted> : null}
          {refund.reject_reason ? <Muted>驳回原因：{refund.reject_reason}</Muted> : null}
        </Card>
      ) : null}

      <Button
        label="我的数字资源下载"
        variant="secondary"
        onPress={() => router.push('/resource-entitlements')}
      />

      {error ? <ErrorText>{error}</ErrorText> : null}

      {payable ? (
        <Button
          label={PAYMENT_PROVIDER === 'mock' ? '模拟支付' : '去支付'}
          loading={busy === 'pay'}
          disabled={busy !== null}
          onPress={() => void pay()}
        />
      ) : null}

      {cancellable ? (
        <Button
          label="取消订单"
          variant="secondary"
          loading={busy === 'cancel'}
          disabled={busy !== null}
          onPress={() => void runAction('cancel', () => api.cancelOrder(order.id), '订单已取消')}
        />
      ) : null}

      {isShipped(order.status) ? (
        <Button
          label="确认收货"
          loading={busy === 'confirm'}
          disabled={busy !== null}
          onPress={() => void runAction('confirm', () => api.confirmOrder(order.id), '已确认收货')}
        />
      ) : null}

      {refundable ? (
        <Card>
          <Title>申请退款</Title>
          <Muted>提交后由商户处理；同意后退款原路退回，订单变为已退款。</Muted>
          <TextInput
            accessibilityLabel="退款原因"
            placeholder="请填写退款原因"
            value={reason}
            onChangeText={setReason}
            maxLength={500}
            style={inputStyle}
          />
          <Button
            label="提交退款申请"
            variant="secondary"
            loading={busy === 'refund'}
            disabled={busy !== null}
            onPress={() => void submitRefund()}
          />
        </Card>
      ) : null}

      {isRefunding(order.status) ? (
        <Card>
          <Title>退款处理中</Title>
          <Muted>
            退款申请正在等待商户或平台裁决，裁决完成后订单状态会自动更新；无需重复提交。
          </Muted>
        </Card>
      ) : null}

      {isOrderFinished(order.status) ? (
        <Card>
          <Title>订单已结束</Title>
          <Muted>
            {order.status === 'COMPLETED'
              ? '订单已完成，可以在商品卡片里为购买的商品提交评价。'
              : `当前状态：${ORDER_STATUS_LABEL[order.status]}，无需继续操作。`}
          </Muted>
        </Card>
      ) : null}

      {trace.length > 0 ? (
        <Card>
          <Title>操作记录</Title>
          {trace.map((entry, i) => (
            <Muted key={entry.id}>
              {i + 1}. {entry.text}
            </Muted>
          ))}
        </Card>
      ) : null}

      <Button label="查看全部订单" variant="secondary" onPress={() => router.push('/orders')} />
    </Screen>
  );
}
