import { router, useFocusEffect } from 'expo-router';
import { useCallback, useState } from 'react';
import { TextInput } from 'react-native';
import { ApiError, type ManagedResourcePage } from '../../src/api/client';
import { fileSize, ResourceStatusBadge } from '../../src/resource-ui';
import { useAdminSession } from '../../src/session';
import {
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

export default function AdminResourcesScreen() {
  const { api } = useAdminSession();
  const [data, setData] = useState<ManagedResourcePage | null>(null);
  const [rejectReasons, setRejectReasons] = useState<Record<string, string>>({});
  const [loading, setLoading] = useState(true);
  const [moduleDisabled, setModuleDisabled] = useState(false);
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [message, setMessage] = useState('');
  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      setData(
        await api.listResourcesForReview({ status: 'PENDING_REVIEW', page: 1, page_size: 50 }),
      );
      setModuleDisabled(false);
    } catch (e) {
      // moduleGate 对已关闭模块回 404；这不是加载失败，别展示成红色「资源不存在」。
      if (e instanceof ApiError && e.status === 404) {
        setData(null);
        setModuleDisabled(true);
        return;
      }
      setError(e instanceof Error ? e.message : '审核队列加载失败');
    } finally {
      setLoading(false);
    }
  }, [api]);
  useFocusEffect(
    useCallback(() => {
      void load();
    }, [load]),
  );

  async function review(id: string, decision: 'PUBLISHED' | 'REJECTED', version: number) {
    const reason = rejectReasons[id]?.trim() ?? '';
    if (decision === 'REJECTED' && !reason) {
      setError('驳回时请填写具体原因，方便商户修正。');
      return;
    }
    setBusy(id);
    setError(null);
    setMessage('');
    try {
      await api.reviewResource(id, {
        decision,
        version,
        ...(decision === 'REJECTED' ? { reject_reason: reason } : {}),
      });
      setMessage(
        decision === 'PUBLISHED' ? '资源已通过审核并上架。' : '资源已驳回，原因已通知商户。',
      );
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : '审核操作失败，请刷新后重试');
    } finally {
      setBusy(null);
    }
  }

  return (
    <Screen>
      <Title>数字资源审核</Title>
      <Muted>仅审核病毒扫描通过的下载包。裁决使用版本号 CAS，遇到并发冲突请刷新核对。</Muted>
      <Row style={{ flexWrap: 'wrap' }}>
        {!moduleDisabled ? (
          <Button
            label="刷新队列"
            variant="secondary"
            loading={loading}
            onPress={() => void load()}
          />
        ) : null}
        <Button label="模块开关" variant="secondary" onPress={() => router.push('/admin')} />
      </Row>
      {moduleDisabled ? (
        <>
          <Muted>数字资源模块未开启。</Muted>
          <Muted>平台开启该模块后，商户提交的资源会出现在这里等待审核。</Muted>
        </>
      ) : null}
      {error ? <ErrorText>{error}</ErrorText> : null}
      {message ? <Muted>{message}</Muted> : null}
      {!moduleDisabled && loading ? <Loading label="读取审核队列" /> : null}
      {!moduleDisabled && !loading && data?.items.length === 0 ? (
        <Muted>当前没有待审数字资源。</Muted>
      ) : null}
      {!moduleDisabled &&
        data?.items.map((item) => (
          <Card key={`${item.id}:${item.version}`}>
            <Row style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
              <Title>{item.title}</Title>
              <ResourceStatusBadge status={item.status} />
            </Row>
            <Muted>
              {item.shop_name} · {item.category || '未分类'} · {item.original_filename} ·{' '}
              {fileSize(item.file_size_bytes)}
            </Muted>
            <Muted>{item.description || '没有补充说明'}</Muted>
            <Row style={{ justifyContent: 'space-between' }}>
              <Price>
                {item.price_cents === 0 ? '免费' : `${(item.price_cents / 100).toFixed(2)} 元`}
              </Price>
              <Muted>
                版本 {item.version} · 扫描：{item.scan_status}
              </Muted>
            </Row>
            {item.status === 'PENDING_REVIEW' && item.scan_status === 'CLEAN' ? (
              <>
                <TextInput
                  accessibilityLabel={`${item.title}驳回原因`}
                  placeholder="驳回原因（驳回时必填）"
                  value={rejectReasons[item.id] ?? ''}
                  onChangeText={(value) =>
                    setRejectReasons((previous) => ({ ...previous, [item.id]: value }))
                  }
                  maxLength={500}
                  multiline
                  style={[inputStyle, { minHeight: 72 }]}
                />
                <Row style={{ flexWrap: 'wrap' }}>
                  <Button
                    label="通过并上架"
                    loading={busy === item.id}
                    disabled={busy !== null}
                    onPress={() => void review(item.id, 'PUBLISHED', item.version)}
                  />
                  <Button
                    label="驳回"
                    variant="secondary"
                    loading={busy === item.id}
                    disabled={busy !== null}
                    onPress={() => void review(item.id, 'REJECTED', item.version)}
                  />
                </Row>
              </>
            ) : null}
          </Card>
        ))}
    </Screen>
  );
}
