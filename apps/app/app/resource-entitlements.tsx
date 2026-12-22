import { router, useFocusEffect } from 'expo-router';
import { useCallback, useState } from 'react';
import type { ResourceEntitlementPage } from '../src/api/client';
import { Pagination } from '../src/resource-ui';
import { useSession } from '../src/session';
import { Badge, Button, Card, ErrorText, Loading, Muted, Screen, Title } from '../src/ui';

export default function ResourceEntitlementsScreen() {
  const { api, state } = useSession();
  const [data, setData] = useState<ResourceEntitlementPage | null>(null);
  const [page, setPage] = useState(1);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  useFocusEffect(
    useCallback(() => {
      let active = true;
      if (state.status === 'loading')
        return () => {
          active = false;
        };
      if (state.status !== 'authed') {
        setData(null);
        setError(null);
        setLoading(false);
        return () => {
          active = false;
        };
      }
      setLoading(true);
      setError(null);
      void api
        .listResourceEntitlements({ page, page_size: 20 })
        .then((r) => {
          if (active) setData(r);
        })
        .catch((e) => {
          if (active) setError(e instanceof Error ? e.message : '权益加载失败');
        })
        .finally(() => {
          if (active) setLoading(false);
        });
      return () => {
        active = false;
      };
    }, [api, page, state.status]),
  );
  async function download(id: string) {
    setBusy(id);
    setError(null);
    try {
      const resource = await api.getResource(id);
      const ticket = await api.createResourceDownloadTicket(id);
      await api.downloadResourceWithTicket(ticket, resource.original_filename);
    } catch (e) {
      setError(e instanceof Error ? e.message : '下载失败');
    } finally {
      setBusy(null);
    }
  }
  if (state.status === 'loading') return <Loading label="恢复会话" />;
  return (
    <Screen>
      <Title>我的下载</Title>
      <Muted>已领取和已付款的资源。资源下架或退款后可能无法继续下载。</Muted>
      {state.status !== 'authed' ? (
        <Button
          label="登录"
          onPress={() =>
            router.push({ pathname: '/', params: { returnTo: '/resource-entitlements' } })
          }
        />
      ) : null}
      {error ? <ErrorText>{error}</ErrorText> : null}
      {loading ? (
        <Loading />
      ) : data?.items.length === 0 ? (
        <Muted>暂无下载权益，先去资源库看看。</Muted>
      ) : null}
      {data?.items.map((item) => (
        <Card key={item.id}>
          <Title>{item.resource?.title || '资源'}</Title>
          <Badge
            text={item.active ? '可用权益' : '已撤销'}
            tone={item.active ? 'success' : 'warning'}
          />
          <Muted>获得于 {new Date(item.granted_at).toLocaleString()}</Muted>
          {item.revoked_at ? (
            <Muted>撤销于 {new Date(item.revoked_at).toLocaleString()}</Muted>
          ) : null}
          {item.active && item.resource?.status !== 'PUBLISHED' ? (
            <Muted>资源已下架，暂时无法下载；现有权益会保留。</Muted>
          ) : null}
          <Button
            label="下载"
            loading={busy === item.resource_id}
            disabled={!item.active || item.resource?.status !== 'PUBLISHED' || busy !== null}
            onPress={() => void download(item.resource_id)}
          />
          <Button
            label="查看资源"
            variant="secondary"
            onPress={() => router.push(`/resource/${item.resource_id}`)}
          />
        </Card>
      ))}
      {data ? (
        <Pagination
          page={data.page}
          total={data.total}
          pageSize={data.page_size}
          busy={loading}
          onPage={setPage}
        />
      ) : null}
      <Button label="返回资源库" variant="secondary" onPress={() => router.push('/resources')} />
    </Screen>
  );
}
