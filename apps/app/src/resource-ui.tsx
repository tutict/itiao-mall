import { Pressable } from 'react-native';
import type { ResourceStatus, ResourceSummary } from './api/client';
import { formatCents } from './format';
import { Badge, Button, Card, Muted, Price, Row, Title } from './ui';

export const RESOURCE_STATUS_LABEL: Record<ResourceStatus, string> = {
  DRAFT: '草稿',
  SCANNING: '扫描中',
  SCAN_FAILED: '扫描未通过',
  READY_FOR_REVIEW: '可提交审核',
  PENDING_REVIEW: '待平台审核',
  REJECTED: '已驳回',
  PUBLISHED: '已发布',
  OFF_SALE: '已下架',
};
export function fileSize(bytes: number) {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}
export function ResourceStatusBadge({ status }: { status: ResourceStatus }) {
  return (
    <Badge
      text={RESOURCE_STATUS_LABEL[status]}
      tone={
        status === 'PUBLISHED'
          ? 'success'
          : status === 'SCAN_FAILED' || status === 'REJECTED'
            ? 'warning'
            : 'neutral'
      }
    />
  );
}
export function ResourceCard({
  resource,
  onPress,
}: {
  resource: ResourceSummary;
  onPress(): void;
}) {
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={`查看${resource.title}`}
      onPress={onPress}
    >
      <Card>
        <Title>{resource.title}</Title>
        {resource.description ? <Muted>{resource.description}</Muted> : null}
        <Row style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
          <Price>{resource.price_cents === 0 ? '免费' : formatCents(resource.price_cents)}</Price>
          <Muted>
            {resource.category || '未分类'} · {fileSize(resource.file_size_bytes)}
          </Muted>
        </Row>
        <Muted>{resource.shop_name}</Muted>
      </Card>
    </Pressable>
  );
}
export function Pagination({
  page,
  total,
  pageSize,
  busy,
  onPage,
}: {
  page: number;
  total: number;
  pageSize: number;
  busy: boolean;
  onPage(page: number): void;
}) {
  return (
    <Row style={{ flexWrap: 'wrap' }}>
      <Button
        label="上一页"
        variant="secondary"
        disabled={busy || page <= 1}
        onPress={() => onPage(page - 1)}
      />
      <Muted>
        第 {page} 页 · 共 {total} 条
      </Muted>
      <Button
        label="下一页"
        variant="secondary"
        disabled={busy || page * pageSize >= total}
        onPress={() => onPage(page + 1)}
      />
    </Row>
  );
}
