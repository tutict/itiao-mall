import { router, useFocusEffect } from 'expo-router';
import { useCallback, useState } from 'react';
import { TextInput } from 'react-native';
import type { OrderRefund, OrderRefundPage, OrderRefundStatus } from '../../src/api/client';
import { formatCents, REFUND_STATUS_LABEL } from '../../src/format';
import { useAdminSession } from '../../src/session';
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
  { label: '已结束', value: 'SUCCEEDED' },
];

/** 平台退款仲裁：商户未处理或存在纠纷时由平台直接裁决。 */
export default function AdminRefundsScreen() {
  const { api } = useAdminSession();
  const [data, setData] = useState<OrderRefundPage | null>(null);
  const [status, setStatus] = useState<OrderRefundStatus | undefined>(undefined);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState<string | null>(null);
  const [rejectDraft, setRejectDraft] = useState<Record<string, string>>({});
  const [error, setError] = useState<string | null>(null);
  const [message, setMessage] = useState('');

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      setData(await api.listAdminRefunds({ status, page: 1, page_size: 50 }));
    } catch (e) {
      setError(e instanceof Error ? e.message : '退款列表加载失败');
    } finally {
      setLoading(false);
    }
  }, [api, status]);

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
      const result = await api.reviewAdminRefund(
        refund.id,
        decision === 'APPROVE' ? { decision } : { decision, reject_reason: reason },
      );
      setMessage(`退款 ${result.refund_no} 已裁决：${REFUND_STATUS_LABEL[result.status]}`);
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : '退款裁决失败');
    } finally {
      setBusy(null);
    }
  }

  return (
    <Screen>
      <Row style={{ flexWrap: 'wrap' }}>
        <Button label="模块管理" variant="secondary" onPress={() => router.push('/admin')} />
        <Button
          label="资源审核队列"
          variant="secondary"
          onPress={() => router.push('/admin/resources')}
        />
        <Button label="刷新" variant="secondary" loading={loading} onPress={() => void load()} />
      </Row>
      <Title>退款仲裁</Title>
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
          <Muted>下单时间：{new Date(refund.created_at).toLocaleString()}</Muted>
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
    </Screen>
  );
}
