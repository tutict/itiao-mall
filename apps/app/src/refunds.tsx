import { useFocusEffect } from 'expo-router';
import { type ReactNode, useCallback, useState } from 'react';
import { TextInput } from 'react-native';
import type {
  OrderRefund,
  OrderRefundPage,
  OrderRefundStatus,
  ReviewRefundRequest,
} from './api/client';
import {
  FINISHED_REFUND_STATUSES,
  formatCents,
  REFUND_STATUS_LABEL,
  refundStatusTone,
} from './format';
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
} from './ui';

export type RefundListQuery = {
  status?: readonly OrderRefundStatus[];
  page: number;
  page_size: number;
};

type RefundFilter = { label: string; value?: readonly OrderRefundStatus[] };

/** 退款列表筛选：「已结束」= 全部终态，不能只筛 SUCCEEDED。 */
const FILTERS: RefundFilter[] = [
  { label: '全部' },
  { label: '待处理', value: ['REQUESTED'] },
  { label: '处理中', value: ['PROCESSING'] },
  { label: '已结束', value: FINISHED_REFUND_STATUSES },
];

export type RefundBoardProps = {
  title: string;
  loadRefunds: (query: RefundListQuery) => Promise<OrderRefundPage>;
  reviewRefund: (refundId: string, body: ReviewRefundRequest) => Promise<OrderRefund>;
  /** 顶部导航（管理端用）。 */
  nav?: ReactNode;
  /** 筛选行下方的辅助按钮（商户端的「商户订单 / 返回工作台」）。 */
  actions?: ReactNode;
  /** 时间字段文案：商户看「申请时间」，平台看「下单时间」。 */
  createdAtLabel?: string;
  describeResult: (result: OrderRefund, decision: 'APPROVE' | 'REJECT') => string;
};

/**
 * 退款裁决面板：商户端「退款售后」与平台端「退款仲裁」共用同一套筛选、列表、
 * 驳回原因输入与裁决调用，差别只在 title / 导航 / 文案。改动这里两端同时生效。
 */
export function RefundBoard({
  title,
  loadRefunds,
  reviewRefund,
  nav,
  actions,
  createdAtLabel = '申请时间',
  describeResult,
}: RefundBoardProps) {
  const [data, setData] = useState<OrderRefundPage | null>(null);
  const [filterIndex, setFilterIndex] = useState(0);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState<string | null>(null);
  const [rejectDraft, setRejectDraft] = useState<Record<string, string>>({});
  const [error, setError] = useState<string | null>(null);
  const [message, setMessage] = useState('');
  const filter = FILTERS[filterIndex] ?? FILTERS[0];

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      setData(await loadRefunds({ status: filter.value, page: 1, page_size: 50 }));
    } catch (e) {
      setError(e instanceof Error ? e.message : '退款列表加载失败');
    } finally {
      setLoading(false);
    }
  }, [filter, loadRefunds]);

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
      const result = await reviewRefund(
        refund.id,
        decision === 'APPROVE' ? { decision } : { decision, reject_reason: reason },
      );
      setMessage(describeResult(result, decision));
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : '退款裁决失败');
    } finally {
      setBusy(null);
    }
  }

  return (
    <Screen>
      {nav}
      <Title>{title}</Title>
      <Row style={{ flexWrap: 'wrap' }}>
        {FILTERS.map((f, index) => (
          <Button
            key={f.label}
            label={f.label}
            variant={filterIndex === index ? 'primary' : 'secondary'}
            onPress={() => setFilterIndex(index)}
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
        {actions}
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
              tone={refundStatusTone(refund.status)}
            />
          </Row>
          <Muted>订单：{refund.order_id}</Muted>
          <Muted>
            {createdAtLabel}：{new Date(refund.created_at).toLocaleString()}
          </Muted>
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
                maxLength={500}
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
