import { router } from 'expo-router';
import { useCallback } from 'react';
import type { OrderRefund, ReviewRefundRequest } from '../../src/api/client';
import { REFUND_STATUS_LABEL } from '../../src/format';
import { RefundBoard, type RefundListQuery } from '../../src/refunds';
import { useAdminSession } from '../../src/session';
import { Button, Row } from '../../src/ui';

/** 平台退款仲裁：商户未处理或存在纠纷时由平台直接裁决。 */
export default function AdminRefundsScreen() {
  const { api } = useAdminSession();
  const loadRefunds = useCallback((query: RefundListQuery) => api.listAdminRefunds(query), [api]);
  const reviewRefund = useCallback(
    (refundId: string, body: ReviewRefundRequest) => api.reviewAdminRefund(refundId, body),
    [api],
  );

  return (
    <RefundBoard
      title="退款仲裁"
      loadRefunds={loadRefunds}
      reviewRefund={reviewRefund}
      createdAtLabel="下单时间"
      describeResult={(result: OrderRefund) =>
        `退款 ${result.refund_no} 已裁决：${REFUND_STATUS_LABEL[result.status]}`
      }
      nav={
        <Row style={{ flexWrap: 'wrap' }}>
          <Button label="模块管理" variant="secondary" onPress={() => router.push('/admin')} />
          <Button
            label="资源审核队列"
            variant="secondary"
            onPress={() => router.push('/admin/resources')}
          />
        </Row>
      }
    />
  );
}
