import { router } from 'expo-router';
import type { Address } from './api/client';
import { formatAddress } from './format';
import { Badge, Button, Card, Muted, Row, Title } from './ui';

/**
 * 结算页/商品详情页共用的收货地址卡。
 *
 * 下单固定使用"默认收货地址"：切换地址统一去地址簿页设为默认。
 * 这样结算页不需要维护一份可能过期的选择状态，也和后端"不传 address_id 取默认地址"一致。
 */
export function ShippingAddressCard({ address }: { address: Address | null }) {
  return (
    <Card>
      <Row style={{ justifyContent: 'space-between' }}>
        <Title>收货地址</Title>
        <Button
          label="管理收货地址"
          variant="secondary"
          onPress={() => router.push('/addresses')}
        />
      </Row>
      {address ? (
        <>
          <Row>
            <Muted>
              {address.recipient_name} {address.phone}
            </Muted>
            {address.is_default ? <Badge text="默认" tone="success" /> : null}
          </Row>
          <Muted>{formatAddress(address.region, address.detail)}</Muted>
        </>
      ) : (
        <Muted>还没有收货地址，请先添加一条（第一条会自动成为默认地址）。</Muted>
      )}
    </Card>
  );
}
