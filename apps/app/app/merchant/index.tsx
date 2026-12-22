import type { File as NativeFile } from 'expo-file-system';
import { router, useFocusEffect } from 'expo-router';
import { useCallback, useState } from 'react';
import { Platform, TextInput, View } from 'react-native';
import { ApiError, type ManagedResourcePage } from '../../src/api/client';
import { fileSize, ResourceStatusBadge } from '../../src/resource-ui';
import { useMerchantSession } from '../../src/session';
import {
  Badge,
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

type UploadFile = File | NativeFile;

async function chooseResourceFile(): Promise<UploadFile | null> {
  if (Platform.OS === 'web') {
    return new Promise((resolve) => {
      const input = document.createElement('input');
      input.type = 'file';
      input.onchange = () => resolve(input.files?.item(0) ?? null);
      // 用户点「取消」时 Chrome 只派发 cancel，不触发 onchange；不处理会让 Promise 永久悬空。
      input.addEventListener('cancel', () => resolve(null), { once: true });
      input.click();
    });
  }
  const fs = await import('expo-file-system');
  const picked = await fs.File.pickFileAsync();
  return picked.canceled ? null : picked.result;
}

/** 价格输入（元）→ 分；拒绝空串、负数与超过两位小数，避免空串被 Number('') 静默当成 0。 */
function parsePriceCents(raw: string): number | null {
  const trimmed = raw.trim();
  if (!/^\d+(\.\d{1,2})?$/.test(trimmed)) return null;
  const cents = Math.round(Number(trimmed) * 100);
  return Number.isFinite(cents) ? cents : null;
}

export default function MerchantResourcesScreen() {
  const { state, merchant, api, logout } = useMerchantSession();
  const [data, setData] = useState<ManagedResourcePage | null>(null);
  const [approvalStatus, setApprovalStatus] = useState<string | null>(null);
  const [moduleDisabled, setModuleDisabled] = useState(false);
  const [title, setTitle] = useState('');
  const [description, setDescription] = useState('');
  const [category, setCategory] = useState('');
  const [price, setPrice] = useState('0');
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editDraft, setEditDraft] = useState({
    title: '',
    description: '',
    category: '',
    price: '0',
  });
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState<string | null>(null);
  const [uploadProgress, setUploadProgress] = useState<number | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [message, setMessage] = useState('');

  const load = useCallback(async () => {
    if (state.status !== 'authed') {
      setLoading(false);
      return;
    }
    setLoading(true);
    setError(null);
    try {
      const profile = await api.getMerchantProfile();
      setApprovalStatus(profile.status);
      if (profile.status !== 'APPROVED') {
        setData(null);
        setModuleDisabled(false);
        return;
      }
      try {
        setData(await api.listMerchantResources({ page: 1, page_size: 50 }));
        setModuleDisabled(false);
      } catch (e) {
        // 该列表接口唯一会回 404 的情形是「数字资源」模块被平台关闭（moduleGate 按契约回 404）。
        // 这不是商户操作失败，给明确说明而不是红色「资源不存在」。
        if (e instanceof ApiError && e.status === 404) {
          setData(null);
          setModuleDisabled(true);
          return;
        }
        throw e;
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : '资源列表加载失败');
    } finally {
      setLoading(false);
    }
  }, [api, state.status]);
  useFocusEffect(
    useCallback(() => {
      void load();
    }, [load]),
  );

  async function createDraft() {
    const cents = parsePriceCents(price);
    if (!title.trim() || cents === null) {
      setError('请填写资源标题和有效价格。');
      return;
    }
    setBusy('new');
    setError(null);
    setMessage('');
    try {
      const draft = await api.createResource({
        title: title.trim(),
        description: description.trim(),
        category: category.trim(),
        price_cents: cents,
      });
      setTitle('');
      setDescription('');
      setCategory('');
      setPrice('0');
      setMessage(`已创建“${draft.title}”草稿。现在上传一个资源包。`);
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : '草稿创建失败');
    } finally {
      setBusy(null);
    }
  }

  async function upload(resourceId: string) {
    setError(null);
    setMessage('');
    try {
      const file = await chooseResourceFile();
      if (!file) return;
      setBusy(resourceId);
      setUploadProgress(0);
      await api.uploadResource(resourceId, file, setUploadProgress);
      setMessage('上传完成，已进入隔离扫描。扫描通过后才可提交平台审核。');
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : '资源上传失败');
    } finally {
      setBusy(null);
      setUploadProgress(null);
    }
  }

  function edit(resource: ManagedResourcePage['items'][number]) {
    setEditingId(resource.id);
    setEditDraft({
      title: resource.title,
      description: resource.description ?? '',
      category: resource.category,
      price: (resource.price_cents / 100).toFixed(2),
    });
  }

  async function saveEdit(id: string) {
    const cents = parsePriceCents(editDraft.price);
    if (!editDraft.title.trim() || cents === null) {
      setError('请填写有效的标题和价格。');
      return;
    }
    const saved = await mutate(
      id,
      () =>
        api.updateResource(id, {
          title: editDraft.title.trim(),
          description: editDraft.description.trim(),
          category: editDraft.category.trim(),
          price_cents: cents,
        }),
      '资源资料已保存。',
    );
    // 保存失败时保留编辑态与已输入内容，别把用户的修改直接丢掉。
    if (saved) setEditingId(null);
  }

  async function mutate(
    id: string,
    action: () => Promise<unknown>,
    success: string,
  ): Promise<boolean> {
    setBusy(id);
    setError(null);
    setMessage('');
    try {
      await action();
      setMessage(success);
      await load();
      return true;
    } catch (e) {
      setError(e instanceof Error ? e.message : '操作失败');
      return false;
    } finally {
      setBusy(null);
    }
  }

  if (state.status === 'loading') return <Loading label="恢复商户会话" />;
  if (state.status !== 'authed')
    return (
      <Screen>
        <Title>商户资源工作台</Title>
        <Muted>登录后管理上传、扫描与审核进度。</Muted>
        <Button label="商户登录" onPress={() => router.push('/merchant/login')} />
      </Screen>
    );

  return (
    <Screen>
      <Title>商户资源工作台</Title>
      <Muted>
        {merchant?.nickname || '商户'} · 每个资源对应一个下载包。发布前需扫描通过并经平台审核。
      </Muted>
      <Row style={{ flexWrap: 'wrap' }}>
        <Button
          label="刷新资源"
          variant="secondary"
          loading={loading}
          onPress={() => void load()}
        />
        <Button
          label="商户订单"
          variant="secondary"
          onPress={() => router.push('/merchant/orders')}
        />
        <Button
          label="退款售后"
          variant="secondary"
          onPress={() => router.push('/merchant/refunds')}
        />
        <Button label="浏览资源库" variant="secondary" onPress={() => router.push('/resources')} />
        <Button label="退出商户登录" variant="secondary" onPress={() => void logout()} />
      </Row>
      {!moduleDisabled ? (
        <Card>
          <Title>新建资源草稿</Title>
          <TextInput
            accessibilityLabel="资源标题"
            placeholder="资源标题"
            value={title}
            onChangeText={setTitle}
            maxLength={100}
            style={inputStyle}
          />
          <TextInput
            accessibilityLabel="资源说明"
            placeholder="资源说明"
            value={description}
            onChangeText={setDescription}
            multiline
            maxLength={2000}
            style={[inputStyle, { minHeight: 90 }]}
          />
          <Row style={{ flexWrap: 'wrap' }}>
            <TextInput
              accessibilityLabel="资源分类"
              placeholder="分类"
              value={category}
              onChangeText={setCategory}
              maxLength={50}
              style={[inputStyle, { flex: 1 }]}
            />
            <TextInput
              accessibilityLabel="资源价格"
              placeholder="价格（元，0 表示免费）"
              keyboardType="decimal-pad"
              value={price}
              onChangeText={setPrice}
              style={[inputStyle, { flex: 1 }]}
            />
          </Row>
          <Button label="创建草稿" loading={busy === 'new'} onPress={() => void createDraft()} />
        </Card>
      ) : null}
      {approvalStatus && approvalStatus !== 'APPROVED' ? (
        <Card>
          <Title>商户入驻审核中</Title>
          <Muted>当前状态：{approvalStatus}。平台通过入驻审核后，资源创建与上传会自动开放。</Muted>
          <Button
            label="查看入驻状态"
            variant="secondary"
            onPress={() => router.push('/merchant/login')}
          />
        </Card>
      ) : null}
      {moduleDisabled ? (
        <Card>
          <Title>数字资源模块未开启</Title>
          <Muted>
            平台当前关闭了「数字资源」模块，暂时无法查看、创建或上传资源；模块开启后点「刷新资源」即可恢复。订单与退款售后仍可正常使用。
          </Muted>
        </Card>
      ) : null}
      {error ? <ErrorText>{error}</ErrorText> : null}
      {message ? <Muted>{message}</Muted> : null}
      {loading ? <Loading label="读取资源列表" /> : null}
      {!moduleDisabled && !loading && data?.items.length === 0 ? (
        <Muted>还没有资源。创建草稿后即可上传第一个下载包。</Muted>
      ) : null}
      {!moduleDisabled
        ? data?.items.map((item) => (
            <Card key={item.id}>
              <Row style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
                <Title>{item.title}</Title>
                <ResourceStatusBadge status={item.status} />
              </Row>
              <Muted>
                {item.category || '未分类'} · {item.original_filename || '尚未上传文件'}
                {item.file_size_bytes ? ` · ${fileSize(item.file_size_bytes)}` : ''}
              </Muted>
              <Row style={{ justifyContent: 'space-between' }}>
                <Price>
                  {item.price_cents === 0 ? '免费' : `${(item.price_cents / 100).toFixed(2)} 元`}
                </Price>
                <Badge
                  text={
                    item.scan_status === 'CLEAN'
                      ? '扫描通过'
                      : item.scan_status === 'INFECTED'
                        ? '检测到风险'
                        : item.scan_status === 'ERROR'
                          ? '扫描异常'
                          : '等待扫描'
                  }
                  tone={
                    item.scan_status === 'CLEAN'
                      ? 'success'
                      : item.scan_status === 'INFECTED' || item.scan_status === 'ERROR'
                        ? 'warning'
                        : 'neutral'
                  }
                />
              </Row>
              {item.scan_error ? <ErrorText>{item.scan_error}</ErrorText> : null}
              {item.reject_reason ? <Muted>驳回原因：{item.reject_reason}</Muted> : null}
              {editingId === item.id ? (
                <>
                  <TextInput
                    accessibilityLabel="修改资源标题"
                    value={editDraft.title}
                    onChangeText={(value) =>
                      setEditDraft((previous) => ({ ...previous, title: value }))
                    }
                    maxLength={100}
                    style={inputStyle}
                  />
                  <TextInput
                    accessibilityLabel="修改资源说明"
                    value={editDraft.description}
                    onChangeText={(value) =>
                      setEditDraft((previous) => ({ ...previous, description: value }))
                    }
                    multiline
                    maxLength={2000}
                    style={[inputStyle, { minHeight: 72 }]}
                  />
                  <Row style={{ flexWrap: 'wrap' }}>
                    <TextInput
                      accessibilityLabel="修改资源分类"
                      value={editDraft.category}
                      onChangeText={(value) =>
                        setEditDraft((previous) => ({ ...previous, category: value }))
                      }
                      maxLength={50}
                      style={[inputStyle, { flex: 1 }]}
                    />
                    <TextInput
                      accessibilityLabel="修改资源价格"
                      value={editDraft.price}
                      onChangeText={(value) =>
                        setEditDraft((previous) => ({ ...previous, price: value }))
                      }
                      keyboardType="decimal-pad"
                      style={[inputStyle, { flex: 1 }]}
                    />
                  </Row>
                  <Button
                    label="保存资料"
                    loading={busy === item.id}
                    disabled={busy !== null}
                    onPress={() => void saveEdit(item.id)}
                  />
                  <Button
                    label="取消编辑"
                    variant="secondary"
                    disabled={busy !== null}
                    onPress={() => setEditingId(null)}
                  />
                </>
              ) : null}
              {busy === item.id && uploadProgress !== null ? (
                <Muted>上传进度：{uploadProgress}%</Muted>
              ) : null}
              <View style={{ gap: 8 }}>
                {editingId !== item.id &&
                ['DRAFT', 'SCAN_FAILED', 'REJECTED', 'READY_FOR_REVIEW'].includes(item.status) ? (
                  <Button
                    label="编辑资料"
                    variant="secondary"
                    disabled={busy !== null}
                    onPress={() => edit(item)}
                  />
                ) : null}
                {['DRAFT', 'SCAN_FAILED', 'REJECTED', 'READY_FOR_REVIEW'].includes(item.status) ? (
                  <Button
                    label={item.original_filename ? '重新上传下载包' : '上传下载包'}
                    loading={busy === item.id}
                    disabled={busy !== null}
                    onPress={() => void upload(item.id)}
                  />
                ) : null}
                {item.status === 'READY_FOR_REVIEW' ? (
                  <Button
                    label="提交平台审核"
                    loading={busy === item.id}
                    disabled={busy !== null}
                    onPress={() =>
                      void mutate(
                        item.id,
                        () => api.submitResource(item.id),
                        '已提交，等待平台审核。',
                      )
                    }
                  />
                ) : null}
                {item.status === 'PENDING_REVIEW' ? (
                  <Button
                    label="撤回审核"
                    variant="secondary"
                    loading={busy === item.id}
                    disabled={busy !== null}
                    onPress={() =>
                      void mutate(
                        item.id,
                        () => api.withdrawResource(item.id),
                        '已撤回，可更新后重新提交。',
                      )
                    }
                  />
                ) : null}
                {item.status === 'PUBLISHED' ? (
                  <Button
                    label="下架资源"
                    variant="secondary"
                    loading={busy === item.id}
                    disabled={busy !== null}
                    onPress={() =>
                      void mutate(
                        item.id,
                        () => api.setResourceShelf(item.id, false),
                        '资源已下架。',
                      )
                    }
                  />
                ) : null}
                {item.status === 'OFF_SALE' ? (
                  <Button
                    label="重新上架"
                    variant="secondary"
                    loading={busy === item.id}
                    disabled={busy !== null}
                    onPress={() =>
                      void mutate(
                        item.id,
                        () => api.setResourceShelf(item.id, true),
                        '资源已重新上架。',
                      )
                    }
                  />
                ) : null}
              </View>
            </Card>
          ))
        : null}
    </Screen>
  );
}
