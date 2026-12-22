import { router, useFocusEffect } from 'expo-router';
import { useCallback, useState } from 'react';
import { TextInput } from 'react-native';
import type { OrderRefund, OrderRefundPage, OrderRefundStatus } from '../../src/api/client';
import { formatCents, REFUND_STATUS_LABEL } from '../../src/format';
import { useMerchantSession } from '../../src/session';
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
} from '../../src/ui';

const FILTERS: { label: string; value?: OrderRefundStatus }[] = [
  { label: '全部' },
  { label: '待处理', value: 'REQUESTED' },
  { label: '处理中', value: 'PROCESSING' },
];

/** 商户退款售后：查看自己店铺的退款申请并裁决（同意调用渠道退款，或驳回并回退订单状态）。 */
export default function MerchantRefundsScreen() {
  const { state, api } = useMerchantSession();
  const [data, setData] = useState<OrderRefundPage | null>(null);
  const [status, setStatus] = useState<OrderRefundStatus | undefined>(undefined);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState<string | null>(null);
  const [rejectDraft, setRejectDraft] = useState<Record<string, string>>({});
  const [error, setError] = useState<string | null>(null);
  const [message, setMessage] = useState('');

  const load = useCallback(async () => {
    if (state.status !== 'authed') {
      setLoading(false);
      return;
    }
    setLoading(true);
    setError(null);
    try {
      setData(await api.listMerchantRefunds({ status, page: 1, page_size: 50 }));
    } catch (e) {
      setError(e instanceof Error ? e.message : '退款列表加载失败');
    } finally {
      setLoading(false);
    }
  }, [api, state.status, status]);

  useFocusEffect(
    useCallback(() => {
      void load();
    }, [load]),
  );

  async function review(refund: OrderRefund, decision: 'APPROVE' | 'REJECT') {
    const reason = (rejectDraft[refund.id] ?? '').trim();
    if (decision === 'REJECT' && !reason) {
      setError('驳回退款申请必须填写理由');
      return;
    }
    setBusy(refund.id);
    setError(null);
    setMessage('');
    try {
      const result = await api.reviewMerchantRefund(
        refund.id,
        decision === 'APPROVE' ? { decision } : { decision, reject_reason: reason },
      );
      setMessage(
        result.status === 'SUCCEEDED'
          ? `退款 ${result.refund_no} 已完成（渠道退款成功）`
          : result.status === 'FAILED'
            ? `退款 ${result.refund_no} 渠道退款失败，订单已恢复原状态`
            : decision === 'REJECT'
              ? `已驳回退款 ${result.refund_no}`
              : `退款 ${result.refund_no} 状态：${REFUND_STATUS_LABEL[result.status]}`,
      );
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : '退款裁决失败');
    } finally {
      setBusy(null);
    }
  }

  if (state.status === 'loading') return <Loading label="恢复商户会话" />;
  if (state.status !== 'authed') {
    return (
      <Screen>
        <Title>退款售后</Title>
        <Muted>登录后处理自己店铺的退款申请。</Muted>
        <Button label="商户登录" onPress={() => router.push('/merchant/login')} />
      </Screen>
    );
  }

  return (
    <Screen>
      <Title>退款售后</Title>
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
          label="刷新退款单"
          variant="secondary"
          loading={loading}
          onPress={() => void load()}
        />
        <Button
          label="商户订单"
          variant="secondary"
          onPress={() => router.push('/merchant/orders')}
        />
        <Button label="返回工作台" variant="secondary" onPress={() => router.push('/merchant')} />
      </Row>
      {error ? <ErrorText>{error}</ErrorText> : null}
      {message ? <Muted>{message}</Muted> : null}
      {loading && !data ? <Loading label="读取退款单" /> : null}
      {!loading && data && data.items.length === 0 ? <Muted>暂无退款申请。</Muted> : null}
      {data?.items.map((refund) => (
        <Card key={refund.id}>
          <Row style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
            <Title>{refund.refund_no}</Title>
            <Badge
              text={REFUND_STATUS_LABEL[refund.status]}
              tone={
                refund.status === 'SUCCEEDED'
                  ? 'success'
                  : refund.status === 'REJECTED' || refund.status === 'FAILED'
                    ? 'warning'
                    : 'neutral'
              }
            />
          </Row>
          <Muted>订单：{refund.order_id}</Muted>
          <Muted>申请时间：{new Date(refund.created_at).toLocaleString()}</Muted>
          <Muted>申请原因：{refund.reason || '（未填写）'}</Muted>
          {refund.reject_reason ? <Muted>驳回原因：{refund.reject_reason}</Muted> : null}
          <Row style={{ justifyContent: 'space-between' }}>
            <Muted>退款金额</Muted>
            <Price>{formatCents(refund.amount_cents)}</Price>
          </Row>
          {refund.status === 'REQUESTED' ? (
            <>
              <TextInput
                accessibilityLabel="驳回原因"
                placeholder="驳回原因（驳回时必填）"
                value={rejectDraft[refund.id] ?? ''}
                onChangeText={(v) => setRejectDraft((prev) => ({ ...prev, [refund.id]: v }))}
                maxLength={300}
                style={inputStyle}
              />
              <Row style={{ flexWrap: 'wrap' }}>
                <Button
                  label="同意并退款"
                  loading={busy === refund.id}
                  disabled={busy !== null}
                  onPress={() => void review(refund, 'APPROVE')}
                />
                <Button
                  label="驳回"
                  variant="secondary"
                  loading={busy === refund.id}
                  disabled={busy !== null}
                  onPress={() => void review(refund, 'REJECT')}
                />
              </Row>
            </>
          ) : null}
        </Card>
      ))}
      {data && data.total > data.items.length ? (
        <Muted>
          共 {data.total} 张，仅显示前 {data.items.length} 张。
        </Muted>
      ) : null}
    </Screen>
  );
}
