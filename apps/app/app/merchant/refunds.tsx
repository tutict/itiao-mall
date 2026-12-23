import { router } from 'expo-router';
import { useCallback } from 'react';
import type { OrderRefund, ReviewRefundRequest } from '../../src/api/client';
import { REFUND_STATUS_LABEL } from '../../src/format';
import { RefundBoard, type RefundListQuery } from '../../src/refunds';
import { useMerchantSession } from '../../src/session';
import { Button, Loading, Muted, Screen, Title } from '../../src/ui';

/** 商户退款售后：查看自己店铺的退款申请并裁决（同意调用渠道退款，或驳回并回退订单状态）。 */
export default function MerchantRefundsScreen() {
  const { state, api } = useMerchantSession();
  const loadRefunds = useCallback(
    (query: RefundListQuery) => api.listMerchantRefunds(query),
    [api],
  );
  const reviewRefund = useCallback(
    (refundId: string, body: ReviewRefundRequest) => api.reviewMerchantRefund(refundId, body),
    [api],
  );

  function describeResult(result: OrderRefund, decision: 'APPROVE' | 'REJECT') {
    if (result.status === 'SUCCEEDED') {
      return `退款 ${result.refund_no} 已完成（渠道退款成功）`;
    }
    if (result.status === 'FAILED') {
      return `退款 ${result.refund_no} 渠道退款失败，订单已恢复原状态`;
    }
    if (decision === 'REJECT') return `已驳回退款 ${result.refund_no}`;
    return `退款 ${result.refund_no} 状态：${REFUND_STATUS_LABEL[result.status]}`;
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
    <RefundBoard
      title="退款售后"
      loadRefunds={loadRefunds}
      reviewRefund={reviewRefund}
      describeResult={describeResult}
      actions={
        <>
          <Button
            label="商户订单"
            variant="secondary"
            onPress={() => router.push('/merchant/orders')}
          />
          <Button label="返回工作台" variant="secondary" onPress={() => router.push('/merchant')} />
        </>
      }
    />
  );
}
