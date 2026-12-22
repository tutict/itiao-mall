import { router, useFocusEffect } from 'expo-router';
import { useCallback, useState } from 'react';
import { Pressable } from 'react-native';
import type { FavoriteItem, FavoritePage } from '../src/api/client';
import { formatCents, formatRatingSummary } from '../src/format';
import { useSession } from '../src/session';
import { Button, Card, ErrorText, Loading, Muted, Price, Row, Screen, Title } from '../src/ui';

export default function FavoritesScreen() {
  const { api, state } = useSession();
  const [page, setPage] = useState<FavoritePage | null>(null);
  const [loading, setLoading] = useState(true);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const authed = state.status === 'authed';

  const load = useCallback(async () => {
    if (state.status === 'loading') return;
    if (!authed) {
      setLoading(false);
      return;
    }
    setLoading(true);
    setError(null);
    try {
      setPage(await api.listFavorites({ page_size: 50 }));
    } catch (e) {
      setError(e instanceof Error ? e.message : '加载收藏失败');
    } finally {
      setLoading(false);
    }
  }, [api, authed, state.status]);

  // 从商品详情取消收藏后返回，列表要同步（不能停在旧的收藏项上）。
  useFocusEffect(
    useCallback(() => {
      void load();
    }, [load]),
  );

  async function remove(item: FavoriteItem) {
    setBusyId(item.product.id);
    setError(null);
    try {
      await api.removeFavorite(item.product.id);
      // 本地移除并同步计数；下次 load() 仍以后端为准。
      setPage((prev) =>
        prev
          ? {
              ...prev,
              total: Math.max(0, prev.total - 1),
              items: prev.items.filter((x) => x.product.id !== item.product.id),
            }
          : prev,
      );
    } catch (e) {
      setError(e instanceof Error ? e.message : '取消收藏失败');
    } finally {
      setBusyId(null);
    }
  }

  if (state.status === 'loading') return <Loading label="恢复会话" />;
  if (!authed) {
    return (
      <Screen>
        <Card>
          <Title>还没登录</Title>
          <Button label="去登录" onPress={() => router.push('/')} />
        </Card>
      </Screen>
    );
  }

  if (loading && !page) return <Loading />;

  return (
    <Screen>
      <Row style={{ justifyContent: 'space-between' }}>
        <Title>我的收藏</Title>
        <Button label="刷新" variant="secondary" onPress={() => void load()} />
      </Row>
      {error ? <ErrorText>{error}</ErrorText> : null}
      {page && page.items.length === 0 ? <Muted>还没有收藏商品。</Muted> : null}

      {page?.items.map((item) => (
        <Card key={item.product.id}>
          <Pressable onPress={() => router.push(`/product/${item.product.id}`)}>
            <Title>{item.product.title}</Title>
            <Row style={{ justifyContent: 'space-between' }}>
              <Price>{formatCents(item.product.price_cents)}</Price>
              <Muted>
                {formatRatingSummary(item.product.rating_avg, item.product.rating_count)}
              </Muted>
            </Row>
            <Row style={{ justifyContent: 'space-between' }}>
              <Muted>{item.product.category ?? '未分类'}</Muted>
              <Muted>收藏于 {new Date(item.favorited_at).toLocaleString()}</Muted>
            </Row>
          </Pressable>
          <Button
            label="取消收藏"
            variant="secondary"
            loading={busyId === item.product.id}
            disabled={busyId !== null}
            onPress={() => void remove(item)}
          />
        </Card>
      ))}
      {page && page.total > 0 ? <Muted>共 {page.total} 件收藏</Muted> : null}
    </Screen>
  );
}
