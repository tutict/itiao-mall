import { router, useFocusEffect, useLocalSearchParams } from 'expo-router';
import { useCallback, useEffect, useState } from 'react';
import { Pressable, View } from 'react-native';
import type { Address, ProductDetail, ProductReviewPage, Sku } from '../../src/api/client';
import {
  formatCents,
  formatRatingSummary,
  formatStars,
  pickDefaultAddress,
} from '../../src/format';
import { useSession } from '../../src/session';
import { ShippingAddressCard } from '../../src/shipping';
import {
  Badge,
  Body,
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
} from '../../src/ui';

export default function ProductDetailScreen() {
  const { id } = useLocalSearchParams<{ id: string }>();
  const { api, state } = useSession();
  const [product, setProduct] = useState<ProductDetail | null>(null);
  const [reviews, setReviews] = useState<ProductReviewPage | null>(null);
  const [selected, setSelected] = useState<Sku | null>(null);
  const [qty, setQty] = useState(1);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [favBusy, setFavBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [address, setAddress] = useState<Address | null>(null);

  const load = useCallback(async () => {
    if (!id) return;
    // 等会话恢复完成再取商品：请求是否带 token 决定 is_favorited 是否为真。
    if (state.status === 'loading') return;
    setLoading(true);
    setError(null);
    try {
      const detail = await api.getProduct(id);
      setProduct(detail);
      setSelected(detail.skus[0] ?? null);
      try {
        setReviews(await api.listProductReviews(id, { page_size: 20 }));
      } catch {
        // 评价列表加载失败不阻塞商品浏览与下单；商品摘要里的评分仍如实展示。
        setReviews(null);
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : '加载失败');
    } finally {
      setLoading(false);
    }
  }, [api, id, state.status]);

  useEffect(() => {
    void load();
  }, [load]);

  const authed = state.status === 'authed';

  async function toggleFavorite() {
    if (!product || !authed) return;
    setFavBusy(true);
    setError(null);
    setNotice(null);
    try {
      const res = product.is_favorited
        ? await api.removeFavorite(product.id)
        : await api.addFavorite(product.id);
      setProduct({ ...product, is_favorited: res.favorited });
      setNotice(res.favorited ? '已收藏' : '已取消收藏');
    } catch (e) {
      setError(e instanceof Error ? e.message : '收藏操作失败');
    } finally {
      setFavBusy(false);
    }
  }

  // 立即购买是实物订单，必须有默认收货地址；从地址簿页返回时要重新取一次。
  const loadAddress = useCallback(async () => {
    if (!authed) {
      setAddress(null);
      return;
    }
    try {
      const list = await api.listAddresses();
      setAddress(pickDefaultAddress(list.items));
    } catch {
      // 地址加载失败不阻塞商品详情浏览；下单时后端仍会校验地址。
      setAddress(null);
    }
  }, [api, authed]);

  useFocusEffect(
    useCallback(() => {
      void loadAddress();
    }, [loadAddress]),
  );

  async function addToCart() {
    if (!selected) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      await api.putCartItem(selected.id, qty);
      setNotice('已加入购物车');
      router.push('/cart');
    } catch (e) {
      setError(e instanceof Error ? e.message : '加入购物车失败');
    } finally {
      setBusy(false);
    }
  }

  async function buyNow() {
    if (!selected) return;
    if (!address) {
      setError('请先添加收货地址');
      return;
    }
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      // 传 Idempotency-Key：网络重试或用户连点都不会变成两单。
      const key = `buy-${selected.id}-${Date.now()}`;
      const order = await api.createOrder([{ sku_id: selected.id, qty }], key, address.id);
      router.push(`/order/${order.id}`);
    } catch (e) {
      setError(e instanceof Error ? e.message : '下单失败');
    } finally {
      setBusy(false);
    }
  }

  if (loading) return <Loading />;
  if (error && !product) return <ErrorText>{error}</ErrorText>;
  if (!product) return <Muted>商品不存在。</Muted>;

  return (
    <Screen>
      <Card>
        <Title>{product.title}</Title>
        <Row style={{ justifyContent: 'space-between' }}>
          <Price size={22}>{formatCents(product.price_cents)}</Price>
          <Badge
            text={product.status}
            tone={product.status === 'ON_SALE' ? 'success' : 'neutral'}
          />
        </Row>
        <Muted>{product.category ?? '未分类'}</Muted>
        <Muted>{product.description}</Muted>
        <Row style={{ justifyContent: 'space-between' }}>
          <Muted>{formatRatingSummary(product.rating_avg, product.rating_count)}</Muted>
          <Button
            label={product.is_favorited ? '已收藏' : '收藏'}
            variant={product.is_favorited ? 'primary' : 'secondary'}
            disabled={!authed || favBusy}
            loading={favBusy}
            onPress={() => void toggleFavorite()}
          />
        </Row>
        {!authed ? <Muted>登录后可收藏商品与评价已完成订单。</Muted> : null}
      </Card>

      <Card>
        <Title>选择规格</Title>
        {product.skus.map((sku) => {
          const active = selected?.id === sku.id;
          const soldOut = sku.stock <= 0;
          return (
            <Pressable
              key={sku.id}
              disabled={soldOut}
              onPress={() => {
                setSelected(sku);
                setQty(1);
              }}
            >
              <Row
                style={{
                  justifyContent: 'space-between',
                  padding: 10,
                  borderRadius: 8,
                  borderWidth: 1,
                  borderColor: active ? colors.primary : colors.border,
                  backgroundColor: active ? colors.primarySoft : colors.surface,
                  opacity: soldOut ? 0.5 : 1,
                }}
              >
                <Muted>{sku.name}</Muted>
                <Row>
                  <Price size={15}>{formatCents(sku.price_cents)}</Price>
                  <Muted>{soldOut ? '已售罄' : `库存 ${sku.stock}`}</Muted>
                </Row>
              </Row>
            </Pressable>
          );
        })}
      </Card>

      <Card>
        <Row style={{ justifyContent: 'space-between' }}>
          <Title>数量</Title>
          <Row>
            <Button
              label="－"
              variant="secondary"
              onPress={() => setQty((n) => Math.max(1, n - 1))}
            />
            <View style={{ minWidth: 40, alignItems: 'center' }}>
              <Title>{qty}</Title>
            </View>
            <Button
              label="＋"
              variant="secondary"
              onPress={() => setQty((n) => Math.min(selected?.stock ?? 1, n + 1))}
            />
          </Row>
        </Row>
        <Muted>小计 {selected ? formatCents(selected.price_cents * qty) : '—'}</Muted>
      </Card>

      {authed ? <ShippingAddressCard address={address} /> : null}

      {!authed ? <Muted>加购与下单需要先登录。</Muted> : null}
      {authed && !address ? <Muted>添加收货地址后才能立即购买。</Muted> : null}
      {notice ? <Muted>{notice}</Muted> : null}
      {error ? <ErrorText>{error}</ErrorText> : null}

      <Button
        label="加入购物车"
        variant="secondary"
        disabled={!authed || !selected || selected.stock <= 0}
        loading={busy}
        onPress={() => void addToCart()}
      />
      <Button
        label="立即购买"
        disabled={!authed || !selected || selected.stock <= 0 || !address}
        loading={busy}
        onPress={() => void buyNow()}
      />

      <Card>
        <Row style={{ justifyContent: 'space-between' }}>
          <Title>商品评价</Title>
          <Muted>{formatRatingSummary(product.rating_avg, product.rating_count)}</Muted>
        </Row>
        {reviews && reviews.items.length > 0 ? (
          reviews.items.map((r) => (
            <View key={r.id} style={{ gap: 2 }}>
              <Row style={{ justifyContent: 'space-between' }}>
                <Muted>
                  {formatStars(r.rating)}
                  {r.sku_name ? ` · ${r.sku_name}` : ''}
                </Muted>
                <Muted>{new Date(r.created_at).toLocaleDateString()}</Muted>
              </Row>
              {r.content ? <Body>{r.content}</Body> : <Muted>用户未填写评价内容</Muted>}
            </View>
          ))
        ) : (
          <Muted>还没有评价，完成订单后可以来评价。</Muted>
        )}
      </Card>
    </Screen>
  );
}
