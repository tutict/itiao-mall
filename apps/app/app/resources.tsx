import { router } from 'expo-router';
import { useCallback, useEffect, useRef, useState } from 'react';
import { TextInput } from 'react-native';
import { ApiError, type ResourcePage } from '../src/api/client';
import { Pagination, ResourceCard } from '../src/resource-ui';
import { useSession } from '../src/session';
import { Button, ErrorText, inputStyle, Loading, Muted, Row, Screen, Title } from '../src/ui';

export default function ResourcesScreen() {
  const { api, state } = useSession();
  const [data, setData] = useState<ResourcePage | null>(null);
  const [query, setQuery] = useState('');
  const [category, setCategory] = useState('');
  const [filter, setFilter] = useState({ q: '', category: '', page: 1 });
  const [loading, setLoading] = useState(true);
  const [moduleDisabled, setModuleDisabled] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const request = useRef(0);
  const sessionStatus = state.status;
  const load = useCallback(async () => {
    // 等会话水合完再拉：带不带 token 会影响模块灰度/规则命中的结果。
    if (sessionStatus === 'loading') return;
    const seq = ++request.current;
    setLoading(true);
    setError(null);
    try {
      const result = await api.listResources({ ...filter, page_size: 20 });
      if (seq === request.current) {
        setData(result);
        setModuleDisabled(false);
      }
    } catch (e) {
      if (seq === request.current) {
        // moduleGate 对已关闭模块回 404：资源库未开放是可预期状态，不当错误展示。
        if (e instanceof ApiError && e.status === 404) {
          setData(null);
          setModuleDisabled(true);
          setError(null);
        } else {
          setError(e instanceof Error ? e.message : '资源加载失败');
        }
      }
    } finally {
      if (seq === request.current) setLoading(false);
    }
  }, [api, filter, sessionStatus]);
  useEffect(() => {
    void load();
    return () => {
      request.current++;
    };
  }, [load]);
  const search = () => setFilter({ q: query.trim(), category: category.trim(), page: 1 });
  return (
    <Screen>
      <Title>资源库</Title>
      <Muted>浏览精选数字文件。领取、购买与下载需要登录。</Muted>
      <TextInput
        accessibilityLabel="搜索资源"
        placeholder="搜索资源标题"
        value={query}
        onChangeText={setQuery}
        onSubmitEditing={search}
        returnKeyType="search"
        style={inputStyle}
      />
      <Row>
        <TextInput
          accessibilityLabel="资源分类"
          placeholder="全部分类"
          value={category}
          onChangeText={setCategory}
          onSubmitEditing={search}
          style={[inputStyle, { flex: 1 }]}
        />
        <Button label="搜索" onPress={search} />
      </Row>
      <Row style={{ flexWrap: 'wrap' }}>
        {state.status === 'authed' ? (
          <Button
            label="我的下载"
            variant="secondary"
            onPress={() => router.push('/resource-entitlements')}
          />
        ) : (
          <Button label="登录" variant="secondary" onPress={() => router.push('/')} />
        )}
        <Button label="商品商城" variant="secondary" onPress={() => router.push('/products')} />
        <Button label="商户管理" variant="secondary" onPress={() => router.push('/merchant')} />
      </Row>
      {moduleDisabled ? (
        <>
          <Muted>资源库暂未开放。</Muted>
          <Muted>平台开启数字资源模块后，这里会展示已发布资源。</Muted>
        </>
      ) : null}
      {error ? (
        <>
          <ErrorText>{error}</ErrorText>
          <Button label="重试" variant="secondary" onPress={() => void load()} />
        </>
      ) : null}
      {!moduleDisabled && loading ? (
        <Loading />
      ) : !moduleDisabled && data?.items.length === 0 ? (
        <Muted>暂无匹配的已发布资源。</Muted>
      ) : null}
      {!loading
        ? data?.items.map((item) => (
            <ResourceCard
              key={item.id}
              resource={item}
              onPress={() => router.push(`/resource/${item.id}`)}
            />
          ))
        : null}
      {data ? (
        <Pagination
          page={data.page}
          total={data.total}
          pageSize={data.page_size}
          busy={loading}
          onPage={(page) => setFilter((previous) => ({ ...previous, page }))}
        />
      ) : null}
    </Screen>
  );
}
