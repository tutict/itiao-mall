import { router, useFocusEffect } from 'expo-router';
import { useCallback, useState } from 'react';
import { Pressable } from 'react-native';
import type { ModuleAdminList } from '../../src/api/client';
import { useAdminSession } from '../../src/session';
import {
  Button,
  Card,
  ErrorText,
  Loading,
  Muted,
  Row,
  Screen,
  StatusBadge,
  Title,
} from '../../src/ui';

/**
 * 模块管理首页：列出全部模块（含未启用）。
 *
 * 用的是**管理视角**接口 `/api/v1/admin/modules`，不是用户端那个
 * `/api/v1/modules`：后者按调用方身份过滤，匿名调用看不到未启用的模块，
 * 拿它做管理列表会得到"这个部署只有两个模块"的错觉。
 */
export default function AdminModulesScreen() {
  const { api, logout } = useAdminSession();
  const [data, setData] = useState<ModuleAdminList | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      setData(await api.listAllModules());
    } catch (e) {
      setError(e instanceof Error ? e.message : '加载失败');
    } finally {
      setLoading(false);
    }
  }, [api]);

  // 从模块详情页返回时重新拉取，状态/灰度改动立刻反映在列表里。
  useFocusEffect(
    useCallback(() => {
      void load();
    }, [load]),
  );

  return (
    <Screen>
      <Row style={{ flexWrap: 'wrap' }}>
        <Button
          label="资源审核队列"
          variant="secondary"
          onPress={() => router.push('/admin/resources')}
        />
        <Button
          label="退款仲裁"
          variant="secondary"
          onPress={() => router.push('/admin/refunds')}
        />
        <Button label="刷新" variant="secondary" onPress={() => void load()} />
        <Button label="退出登录" variant="secondary" onPress={() => void logout()} />
      </Row>

      {error ? <ErrorText>{error}</ErrorText> : null}
      {loading ? <Loading /> : null}

      {!loading && data && data.items.length === 0 ? (
        <Muted>这个部署还没有任何模块。检查 db/migrations 里的种子行。</Muted>
      ) : null}

      {data?.items.map((m) => (
        <Pressable key={m.key} onPress={() => router.push(`/admin/modules/${m.key}`)}>
          <Card>
            <Row style={{ justifyContent: 'space-between' }}>
              <Title>{m.name}</Title>
              <StatusBadge status={m.status} />
            </Row>
            <Muted>
              {m.key}　·　{m.capability}　·　v{m.version}
            </Muted>
            <Muted>
              {m.status === 'ENABLED'
                ? '全量可见'
                : m.rollout_pct > 0
                  ? `灰度 ${m.rollout_pct}%`
                  : '不可见'}
              {m.rule_count > 0 ? `　·　${m.rule_count} 条分域规则` : ''}
            </Muted>
            {m.description ? <Muted>{m.description}</Muted> : null}
          </Card>
        </Pressable>
      ))}
    </Screen>
  );
}
