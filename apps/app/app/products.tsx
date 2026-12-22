import { router, useFocusEffect } from 'expo-router';
import { useCallback, useRef, useState } from 'react';
import { Pressable, TextInput } from 'react-native';
import type { ProductPage, ProductSummary } from '../src/api/client';
import { formatCents, formatRatingSummary } from '../src/format';
import { useSession } from '../src/session';
import {
  Button,
  Card,
  colors,
  ErrorText,
  Loading,
  Muted,
  Price,
  Row,
  Screen,
  Title,
} from '../src/ui';

export default function ProductsScreen() {
  const { api, state, logout } = useSession();
  const [page, setPage] = useState<ProductPage | null>(null);
  const [query, setQuery] = useState('');
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const requestSeq = useRef(0);
  const queryRef = useRef(query);
  queryRef.current = query;

  const load = useCallback(
    async (q?: string) => {
      // 会话水合完成前不发请求：否则匿名响应回来后会缺少 is_favorited，
      // 且因为 api 实例没变，水合完成后也不会自动重拉。
      if (state.status === 'loading') return;
      const seq = ++requestSeq.current;
      setLoading(true);
      setError(null);
      try {
        const next = await api.listProducts({
          q: (q ?? queryRef.current).trim() || undefined,
          page_size: 20,
        });
        if (seq === requestSeq.current) setPage(next);
      } catch (e) {
        if (seq === requestSeq.current) setError(e instanceof Error ? e.message : '加载失败');
      } finally {
        if (seq === requestSeq.current) setLoading(false);
      }
    },
    [api, state.status],
  );

  // 用 focus 而不是 mount：从详情页收藏后返回，列表的「已收藏」要立刻同步。
  useFocusEffect(
    useCallback(() => {
      void load();
      return () => {
        requestSeq.current += 1;
      };
    }, [load]),
  );

  return (
    <Screen>
      <Row>
        <TextInput
          value={query}
          onChangeText={setQuery}
          onSubmitEditing={() => void load(query)}
          placeholder="搜索商品标题"
          placeholderTextColor={colors.textMuted}
          returnKeyType="search"
          style={{
            flex: 1,
            borderWidth: 1,
            borderColor: colors.border,
            borderRadius: 8,
            paddingHorizontal: 12,
            paddingVertical: 10,
            backgroundColor: colors.surface,
            color: colors.text,
            fontSize: 15,
          }}
        />
        <Button label="搜索" onPress={() => void load(query)} />
      </Row>

      <Row style={{ flexWrap: 'wrap' }}>
        <Button label="数字资源库" variant="secondary" onPress={() => router.push('/resources')} />
        <Button label="购物车" variant="secondary" onPress={() => router.push('/cart')} />
        <Button label="我的订单" variant="secondary" onPress={() => router.push('/orders')} />
        <Button label="我的收藏" variant="secondary" onPress={() => router.push('/favorites')} />
        {state.status === 'authed' ? (
          <Button label="退出" variant="secondary" onPress={() => void logout()} />
        ) : (
          <Button label="登录" variant="secondary" onPress={() => router.push('/')} />
        )}
      </Row>

      {error ? <ErrorText>{error}</ErrorText> : null}
      {loading ? <Loading /> : null}

      {!loading && page && page.items.length === 0 ? <Muted>没有找到商品。</Muted> : null}

      {page?.items.map((p: ProductSummary) => (
        <Pressable key={p.id} onPress={() => router.push(`/product/${p.id}`)}>
          <Card>
            <Title>{p.title}</Title>
            <Row style={{ justifyContent: 'space-between' }}>
              <Price>{formatCents(p.price_cents)}</Price>
              <Muted>{p.category ?? '未分类'}</Muted>
            </Row>
            <Row style={{ justifyContent: 'space-between' }}>
              <Muted>{formatRatingSummary(p.rating_avg, p.rating_count)}</Muted>
              {p.is_favorited ? <Muted>已收藏</Muted> : null}
            </Row>
          </Card>
        </Pressable>
      ))}

      {page ? (
        <Muted>
          共 {page.total} 件，第 {page.page} 页
        </Muted>
      ) : null}
    </Screen>
  );
}
