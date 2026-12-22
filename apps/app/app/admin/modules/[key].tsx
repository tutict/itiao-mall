import { router, useLocalSearchParams } from 'expo-router';
import { useCallback, useEffect, useState } from 'react';
import type { ModuleDetail, ModuleRuleList } from '../../../src/api/client';
import { useAdminSession } from '../../../src/session';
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
} from '../../../src/ui';

/**
 * 单个模块的配置页：开关、灰度、子特性、分域规则。
 *
 * 灰度与全量是**两个互不干扰的旋钮**，界面上必须让人看出来：
 *   - status = ENABLED → 全量可见，rollout_pct 被忽略；
 *   - status = DISABLED + rollout_pct > 0 → 灰度。
 * 所以"启用"按钮直接把 status 置 ENABLED，而灰度步进器只在非全量时有意义。
 * 把它们做成一个滑块会让人以为"拖到 100% 就是全量开了"—— 那不是真的。
 */
export default function AdminModuleDetailScreen() {
  const { key } = useLocalSearchParams<{ key: string }>();
  const { api } = useAdminSession();

  const [detail, setDetail] = useState<ModuleDetail | null>(null);
  const [rules, setRules] = useState<ModuleRuleList | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  const load = useCallback(async () => {
    if (!key) return;
    setLoading(true);
    setError(null);
    try {
      // 没有"取单个模块"的契约端点，所以从管理列表里挑。
      // 这是刻意的：模块总数是个位数，为它加一个端点不值得；
      // 而列表与管理详情页的权限完全相同（都要 admin），不存在越权面。
      const [all, r] = await Promise.all([api.listAllModules(), api.listModuleRules(key)]);
      const found = all.items.find((m) => m.key === key) ?? null;
      setDetail(found);
      setRules(r);
    } catch (e) {
      setError(e instanceof Error ? e.message : '加载失败');
    } finally {
      setLoading(false);
    }
  }, [api, key]);

  useEffect(() => {
    void load();
  }, [load]);

  async function patch(body: Parameters<typeof api.updateModule>[1]) {
    if (!key) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      setDetail(await api.updateModule(key, body));
      setNotice('已保存');
    } catch (e) {
      setError(e instanceof Error ? e.message : '保存失败');
    } finally {
      setBusy(false);
    }
  }

  if (loading) return <Loading label="加载模块配置" />;
  if (!detail) {
    return (
      <Screen>
        <ErrorText>{error ?? '模块不存在'}</ErrorText>
        <Button label="返回" variant="secondary" onPress={() => router.back()} />
      </Screen>
    );
  }

  const enabled = detail.status === 'ENABLED';

  return (
    <Screen>
      <Card>
        <Row style={{ justifyContent: 'space-between' }}>
          <Title>{detail.name}</Title>
          <StatusBadge status={detail.status} />
        </Row>
        <Muted>
          {detail.key}　·　{detail.capability}　·　v{detail.version}
        </Muted>
        {detail.description ? <Muted>{detail.description}</Muted> : null}
        {detail.depends_on && detail.depends_on.length > 0 ? (
          <Muted>依赖：{detail.depends_on.join('、')}</Muted>
        ) : null}
      </Card>

      {error ? <ErrorText>{error}</ErrorText> : null}
      {notice ? <Muted>{notice}</Muted> : null}

      {/* ---- 开关 ---- */}
      <Card>
        <Title>启用状态</Title>
        <Muted>
          {enabled
            ? '全量可见：所有调用方都能看到这个模块（灰度百分比被忽略）。'
            : '默认不可见：只有灰度分桶命中的用户或被白名单点名的人能看到。'}
        </Muted>
        <Button
          label={enabled ? '关闭模块' : '启用模块'}
          variant={enabled ? 'secondary' : 'primary'}
          disabled={busy}
          onPress={() => void patch({ status: enabled ? 'DISABLED' : 'ENABLED' })}
        />
      </Card>

      {/* ---- 灰度 ---- */}
      <Card>
        <Title>灰度放量</Title>
        <Muted>
          当前 {detail.rollout_pct}%。
          {enabled ? '模块已全量启用，这个值暂时不参与判定。' : '仅对已登录用户生效，不影响商户。'}
        </Muted>
        <Row style={{ flexWrap: 'wrap' }}>
          {[0, 10, 25, 50, 75, 100].map((pct) => (
            <Button
              key={pct}
              label={`${pct}%`}
              variant={detail.rollout_pct === pct ? 'primary' : 'secondary'}
              disabled={busy}
              onPress={() => void patch({ rollout_pct: pct })}
            />
          ))}
        </Row>
      </Card>

      {/* ---- 子特性 ---- */}
      <Card>
        <Title>子特性</Title>
        <Muted>未列出的子特性保持不变。开关只影响功能是否存在，不改变访问权限。</Muted>
        {detail.features.map((f) => (
          <Row key={f.key} style={{ justifyContent: 'space-between' }}>
            <Muted style={{ flex: 1 }}>
              {f.name}
              {f.description ? `　—　${f.description}` : ''}
            </Muted>
            <Button
              label={f.enabled ? '开' : '关'}
              variant={f.enabled ? 'primary' : 'secondary'}
              disabled={busy}
              onPress={() => void patch({ features: [{ key: f.key, enabled: !f.enabled }] })}
            />
          </Row>
        ))}
      </Card>

      {/* ---- 分域规则 ---- */}
      <Card>
        <Title>分域规则（{detail.rule_count}）</Title>
        <Muted>规则压过全局开关与灰度：命中黑名单的人即使模块全量开着也看不到。</Muted>
        {rules && rules.items.length > 0 ? (
          rules.items.map((r) => (
            <Muted key={r.id}>
              {r.scope === 'user' ? '用户' : '商户'} {r.subject}　→　
              {r.state === 'ENABLED' ? '放行' : '拦截'}
              {r.note ? `　（${r.note}）` : ''}
            </Muted>
          ))
        ) : (
          <Muted>暂无规则。</Muted>
        )}
        <Muted>
          批量导入规则请走 API（PUT /api/v1/admin/modules/{detail.key}/rules，整体替换）。
          这里只提供清空 —— 逐条手输 UUID 没有意义，而误操作一条比误清全部更难发现。
        </Muted>
        {rules && rules.items.length > 0 ? (
          <Button
            label="清空全部规则"
            variant="secondary"
            disabled={busy}
            onPress={() => {
              if (!key) return;
              setBusy(true);
              setError(null);
              void api
                .replaceModuleRules(key, [])
                .then((r) => {
                  setRules(r);
                  setNotice('规则已清空');
                })
                .catch((e: unknown) => {
                  setError(e instanceof Error ? e.message : '清空失败');
                })
                .finally(() => setBusy(false));
            }}
          />
        ) : null}
      </Card>

      <Button label="返回列表" variant="secondary" onPress={() => router.back()} />
    </Screen>
  );
}
