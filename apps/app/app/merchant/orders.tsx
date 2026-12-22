import { router, useFocusEffect } from 'expo-router';
import { useCallback, useState } from 'react';
import type { Order, OrderPage, OrderStatus } from '../../src/api/client';
import { formatCents, ORDER_STATUS_LABEL } from '../../src/format';
import { useMerchantSession } from '../../src/session';
import {
  Badge,
  Button,
  Card,
  ErrorText,
  Loading,
  Muted,
  Price,
  Row,
  Screen,
  Title,
} from '../../src/ui';

const FILTERS: { label: string; value?: OrderStatus }[] = [
  { label: '全部' },
  { label: '待发货', value: 'PAID' },
  { label: '已发货', value: 'SHIPPED' },
  { label: '退款中', value: 'REFUNDING' },
];

/** 商户订单工作台：列表 + 进入详情发货。沿用 /merchant 路由组，复用商户会话。 */
export default function MerchantOrdersScreen() {
  const { state, api } = useMerchantSession();
  const [data, setData] = useState<OrderPage | null>(null);
  const [status, setStatus] = useState<OrderStatus | undefined>(undefined);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async () => {
    if (state.status !== 'authed') {
      setLoading(false);
      return;
    }
    setLoading(true);
    setError(null);
    try {
      setData(await api.listMerchantOrders({ status, page: 1, page_size: 50 }));
    } catch (e) {
      setError(e instanceof Error ? e.message : '订单列表加载失败');
    } finally {
      setLoading(false);
    }
  }, [api, state.status, status]);

  useFocusEffect(
    useCallback(() => {
      void load();
    }, [load]),
  );

  if (state.status === 'loading') return <Loading label="恢复商户会话" />;
  if (state.status !== 'authed') {
    return (
      <Screen>
        <Title>商户订单</Title>
        <Muted>登录后查看订单并发货。</Muted>
        <Button label="商户登录" onPress={() => router.push('/merchant/login')} />
      </Screen>
    );
  }

  return (
    <Screen>
      <Title>商户订单</Title>
      <Row style={{ flexWrap: 'wrap' }}>
        {FILTERS.map((f) => (
          <Button
            key={f.label}
            label={f.label}
            variant={status === f.value ? 'primary' : 'secondary'}
            onPress={() => setStatus(f.value)}
          />
        ))}
      </Row>
      <Row style={{ flexWrap: 'wrap' }}>
        <Button
          label="刷新订单"
          variant="secondary"
          loading={loading}
          onPress={() => void load()}
        />
        <Button
          label="退款售后"
          variant="secondary"
          onPress={() => router.push('/merchant/refunds')}
        />
        <Button label="返回工作台" variant="secondary" onPress={() => router.push('/merchant')} />
      </Row>
      {error ? <ErrorText>{error}</ErrorText> : null}
      {loading && !data ? <Loading label="读取订单列表" /> : null}
      {!loading && data && data.items.length === 0 ? <Muted>暂无符合条件的订单。</Muted> : null}
      {data?.items.map((order) => (
        <MerchantOrderCard key={order.id} order={order} />
      ))}
      {data && data.total > data.items.length ? (
        <Muted>
          共 {data.total} 笔，仅显示前 {data.items.length} 笔。
        </Muted>
      ) : null}
    </Screen>
  );
}

function MerchantOrderCard({ order }: { order: Order }) {
  return (
    <Card>
      <Row style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
        <Title>{order.order_no}</Title>
        <Badge
          text={ORDER_STATUS_LABEL[order.status]}
          tone={
            order.status === 'PAID'
              ? 'warning'
              : order.status === 'COMPLETED'
                ? 'success'
                : 'neutral'
          }
        />
      </Row>
      <Muted>下单时间：{new Date(order.created_at).toLocaleString()}</Muted>
      {order.items.map((item) => (
        <Muted key={`${item.sku_id}`}>
          {item.title_snapshot} ×{item.qty}（{formatCents(item.unit_price_cents)}）
        </Muted>
      ))}
      <Row style={{ justifyContent: 'space-between' }}>
        <Muted>实付</Muted>
        <Price>{formatCents(order.total_cents)}</Price>
      </Row>
      {order.shipping_carrier ? (
        <Muted>
          物流：{order.shipping_carrier} {order.shipping_tracking_no}
        </Muted>
      ) : null}
      <Button
        label="查看 / 发货"
        variant="secondary"
        onPress={() => router.push(`/merchant/order/${order.id}`)}
      />
    </Card>
  );
}
