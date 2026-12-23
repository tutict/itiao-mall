import { router, useLocalSearchParams } from 'expo-router';
import { useCallback, useEffect, useState } from 'react';
import { TextInput } from 'react-native';
import type { Order } from '../../../src/api/client';
import {
  formatCents,
  isAwaitingShipment,
  isRefunding,
  ORDER_STATUS_LABEL,
  REFUND_STATUS_LABEL,
} from '../../../src/format';
import { useMerchantSession } from '../../../src/session';
import {
  Badge,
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
} from '../../../src/ui';

/** 商户单笔订单详情：查看收货信息与明细，PAID 状态可发货。 */
export default function MerchantOrderDetailScreen() {
  const { id } = useLocalSearchParams<{ id: string }>();
  const { state, api } = useMerchantSession();
  const [order, setOrder] = useState<Order | null>(null);
  const [carrier, setCarrier] = useState('');
  const [trackingNo, setTrackingNo] = useState('');
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [message, setMessage] = useState('');

  const load = useCallback(async () => {
    if (!id || state.status !== 'authed') {
      setLoading(false);
      return;
    }
    setLoading(true);
    setError(null);
    try {
      setOrder(await api.getMerchantOrder(id));
    } catch (e) {
      setError(e instanceof Error ? e.message : '订单加载失败');
    } finally {
      setLoading(false);
    }
  }, [api, id, state.status]);

  useEffect(() => {
    void load();
  }, [load]);

  async function ship() {
    if (!order) return;
    if (!carrier.trim() || !trackingNo.trim()) {
      setError('请填写承运商与物流单号');
      return;
    }
    setBusy(true);
    setError(null);
    setMessage('');
    try {
      const updated = await api.shipMerchantOrder(order.id, {
        carrier: carrier.trim(),
        tracking_no: trackingNo.trim(),
      });
      setOrder(updated);
      setMessage('已发货，物流信息已写入订单。');
      setCarrier('');
      setTrackingNo('');
    } catch (e) {
      setError(e instanceof Error ? e.message : '发货失败');
    } finally {
      setBusy(false);
    }
  }

  if (state.status === 'loading') return <Loading label="恢复商户会话" />;
  if (state.status !== 'authed') {
    return (
      <Screen>
        <Title>商户订单</Title>
        <Muted>登录后查看订单与发货。</Muted>
        <Button label="商户登录" onPress={() => router.push('/merchant/login')} />
      </Screen>
    );
  }
  if (loading && !order) return <Loading label="读取订单" />;
  if (!order) {
    return (
      <Screen>
        <ErrorText>{error ?? '订单不存在'}</ErrorText>
        <Button
          label="返回商户订单"
          variant="secondary"
          onPress={() => router.push('/merchant/orders')}
        />
      </Screen>
    );
  }

  return (
    <Screen>
      <Card>
        <Row style={{ justifyContent: 'space-between' }}>
          <Title>{order.order_no}</Title>
          <Badge
            text={ORDER_STATUS_LABEL[order.status]}
            tone={isAwaitingShipment(order.status) ? 'warning' : 'success'}
          />
        </Row>
        <Muted>下单于 {new Date(order.created_at).toLocaleString()}</Muted>
        {order.paid_at ? <Muted>支付于 {new Date(order.paid_at).toLocaleString()}</Muted> : null}
        {order.shipped_at ? (
          <Muted>发货于 {new Date(order.shipped_at).toLocaleString()}</Muted>
        ) : null}
        {order.completed_at ? (
          <Muted>完成于 {new Date(order.completed_at).toLocaleString()}</Muted>
        ) : null}
      </Card>

      <Card>
        <Title>商品明细</Title>
        {order.items.map((item) => (
          <Row key={`${item.sku_id}`} style={{ justifyContent: 'space-between' }}>
            <Muted>
              {item.title_snapshot} ×{item.qty}
            </Muted>
            <Muted>{formatCents(item.unit_price_cents * item.qty)}</Muted>
          </Row>
        ))}
        <Row style={{ justifyContent: 'space-between' }}>
          <Title>合计</Title>
          <Price>{formatCents(order.total_cents)}</Price>
        </Row>
      </Card>

      <Card>
        <Title>收货与物流</Title>
        <Muted>
          收货人：{order.shipping_name || '（未填写）'} {order.shipping_phone ?? ''}
        </Muted>
        <Muted>收货地址：{order.shipping_address || '（未填写）'}</Muted>
        <Muted>承运商：{order.shipping_carrier || '（未发货）'}</Muted>
        <Muted>物流单号：{order.shipping_tracking_no || '（未发货）'}</Muted>
      </Card>

      {isRefunding(order.status) ? (
        <Card>
          <Title>售后提示</Title>
          <Muted>
            该订单有进行中的退款申请（{REFUND_STATUS_LABEL.REQUESTED} /{' '}
            {REFUND_STATUS_LABEL.PROCESSING}），请到退款售后页处理。
          </Muted>
        </Card>
      ) : null}

      {error ? <ErrorText>{error}</ErrorText> : null}
      {message ? <Muted>{message}</Muted> : null}

      {isAwaitingShipment(order.status) ? (
        <Card>
          <Title>发货</Title>
          <TextInput
            accessibilityLabel="承运商"
            placeholder="承运商（如 顺丰、中通）"
            value={carrier}
            onChangeText={setCarrier}
            maxLength={50}
            style={inputStyle}
          />
          <TextInput
            accessibilityLabel="物流单号"
            placeholder="物流单号"
            value={trackingNo}
            onChangeText={setTrackingNo}
            maxLength={64}
            style={inputStyle}
          />
          <Button label="确认发货" loading={busy} disabled={busy} onPress={() => void ship()} />
        </Card>
      ) : null}

      <Button label="刷新订单" variant="secondary" loading={loading} onPress={() => void load()} />
    </Screen>
  );
}
