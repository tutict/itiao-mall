import { router, useFocusEffect, useLocalSearchParams } from 'expo-router';
import { useCallback, useRef, useState } from 'react';
import type { ResourceDetail } from '../../src/api/client';
import { formatCents } from '../../src/format';
import { fileSize } from '../../src/resource-ui';
import { useSession } from '../../src/session';
import { Body, Button, Card, ErrorText, Loading, Muted, Price, Screen, Title } from '../../src/ui';

export default function ResourceDetailScreen() {
  const { id } = useLocalSearchParams<{ id: string }>();
  const { api, state } = useSession();
  const [resource, setResource] = useState<ResourceDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [message, setMessage] = useState('');
  const purchaseKey = useRef<string | null>(null);
  const sessionStatus = state.status;
  useFocusEffect(
    useCallback(() => {
      let active = true;
      if (sessionStatus === 'loading')
        return () => {
          active = false;
        };
      setLoading(true);
      setError(null);
      void api
        .getResource(id)
        .then((r) => {
          if (active) setResource(r);
        })
        .catch((e) => {
          if (active) setError(e instanceof Error ? e.message : '资源加载失败');
        })
        .finally(() => {
          if (active) setLoading(false);
        });
      return () => {
        active = false;
      };
    }, [api, id, sessionStatus]),
  );
  async function act(action: 'claim' | 'purchase' | 'download') {
    setBusy(true);
    setError(null);
    setMessage('');
    try {
      if (action === 'claim') {
        await api.claimFreeResource(id);
        setMessage('领取成功，现在可以下载。');
      } else if (action === 'purchase') {
        // 网络失败重试沿用同一个 key；购买成功后清空，下次再买（例如上一单取消后）是新的一单。
        purchaseKey.current ??= `resource-${id}-${Date.now()}-${Math.random().toString(36).slice(2)}`;
        const order = await api.purchaseResource(id, purchaseKey.current);
        purchaseKey.current = null;
        router.push(`/order/${order.id}`);
      } else {
        const ticket = await api.createResourceDownloadTicket(id);
        await api.downloadResourceWithTicket(ticket, resource?.original_filename ?? 'resource.bin');
        setMessage('下载已开始。票据短时有效且只能使用一次。');
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : '操作失败');
    } finally {
      setBusy(false);
    }
  }
  if (loading) return <Loading />;
  if (!resource)
    return (
      <Screen>
        <ErrorText>{error ?? '资源不存在或已下架'}</ErrorText>
        <Button label="返回资源库" onPress={() => router.replace('/resources')} />
      </Screen>
    );
  return (
    <Screen>
      <Card>
        <Title>{resource.title}</Title>
        <Muted>
          {resource.shop_name} · {resource.category || '未分类'}
        </Muted>
        <Price>{resource.price_cents === 0 ? '免费' : formatCents(resource.price_cents)}</Price>
        <Body>{resource.description || '暂无描述'}</Body>
        <Muted>
          文件：{resource.original_filename} · {fileSize(resource.file_size_bytes)}
        </Muted>
      </Card>
      {error ? <ErrorText>{error}</ErrorText> : null}
      {message ? <Muted>{message}</Muted> : null}
      {state.status === 'authed' ? (
        <>
          <Button
            label={resource.price_cents === 0 ? '免费领取' : '单独购买'}
            loading={busy}
            onPress={() => void act(resource.price_cents === 0 ? 'claim' : 'purchase')}
          />
          <Button
            label="下载已领取或已购买资源"
            variant="secondary"
            disabled={busy}
            onPress={() => void act('download')}
          />
          <Button
            label="我的下载权益"
            variant="secondary"
            onPress={() => router.push('/resource-entitlements')}
          />
        </>
      ) : (
        <Button
          label="登录后领取或购买"
          onPress={() => router.push({ pathname: '/', params: { returnTo: `/resource/${id}` } })}
        />
      )}
      <Muted>数字资源单独结算。付费订单支付确认后开放下载；退款完成后撤销后续下载。</Muted>
    </Screen>
  );
}
