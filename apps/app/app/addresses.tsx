import { router, useFocusEffect } from 'expo-router';
import { useCallback, useState } from 'react';
import { TextInput } from 'react-native';
import type { Address } from '../src/api/client';
import { formatAddress } from '../src/format';
import { useSession } from '../src/session';
import {
  Badge,
  Button,
  Card,
  ErrorText,
  inputStyle,
  Loading,
  Muted,
  Row,
  Screen,
  Title,
} from '../src/ui';

type AddressForm = {
  /** 为空表示新增；非空表示编辑该地址。 */
  id: string | null;
  recipient_name: string;
  phone: string;
  region: string;
  detail: string;
  is_default: boolean;
};

const EMPTY_FORM: AddressForm = {
  id: null,
  recipient_name: '',
  phone: '',
  region: '',
  detail: '',
  is_default: false,
};

/** 收货地址簿（P0-7）：列表 + 新增/编辑/删除 + 设为默认。 */
export default function AddressesScreen() {
  const { api, state } = useSession();
  const [items, setItems] = useState<Address[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [form, setForm] = useState<AddressForm | null>(null);

  const load = useCallback(async () => {
    if (state.status !== 'authed') {
      setLoading(false);
      return;
    }
    setError(null);
    try {
      setItems((await api.listAddresses()).items);
    } catch (e) {
      setError(e instanceof Error ? e.message : '加载收货地址失败');
    } finally {
      setLoading(false);
    }
  }, [api, state.status]);

  useFocusEffect(
    useCallback(() => {
      void load();
    }, [load]),
  );

  async function save() {
    if (!form) return;
    setBusy(true);
    setError(null);
    try {
      const body = {
        recipient_name: form.recipient_name,
        phone: form.phone,
        region: form.region,
        detail: form.detail,
      };
      if (form.id) {
        await api.updateAddress(form.id, body);
      } else {
        await api.createAddress({ ...body, is_default: form.is_default });
      }
      setForm(null);
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : '保存收货地址失败');
    } finally {
      setBusy(false);
    }
  }

  async function remove(address: Address) {
    setBusy(true);
    setError(null);
    try {
      await api.deleteAddress(address.id);
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : '删除收货地址失败');
    } finally {
      setBusy(false);
    }
  }

  async function makeDefault(address: Address) {
    setBusy(true);
    setError(null);
    try {
      await api.setDefaultAddress(address.id);
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : '设置默认地址失败');
    } finally {
      setBusy(false);
    }
  }

  function startEdit(address: Address) {
    setForm({
      id: address.id,
      recipient_name: address.recipient_name,
      phone: address.phone,
      region: address.region,
      detail: address.detail,
      // 编辑不改默认标记（后端如此约定，界面上也不显示这个开关）
      is_default: address.is_default,
    });
  }

  if (state.status === 'loading') return <Loading label="恢复会话" />;
  if (state.status !== 'authed') {
    return (
      <Screen>
        <Card>
          <Title>还没登录</Title>
          <Button label="去登录" onPress={() => router.push('/')} />
        </Card>
      </Screen>
    );
  }
  if (loading) return <Loading label="读取收货地址" />;

  return (
    <Screen>
      {error ? <ErrorText>{error}</ErrorText> : null}

      {form ? (
        <Card>
          <Title>{form.id ? '编辑收货地址' : '新增收货地址'}</Title>
          <TextInput
            accessibilityLabel="收货人姓名"
            placeholder="收货人姓名"
            value={form.recipient_name}
            onChangeText={(value) => setForm({ ...form, recipient_name: value })}
            maxLength={64}
            style={inputStyle}
          />
          <TextInput
            accessibilityLabel="收货手机号"
            placeholder="收货手机号"
            value={form.phone}
            onChangeText={(value) => setForm({ ...form, phone: value })}
            keyboardType="phone-pad"
            maxLength={20}
            style={inputStyle}
          />
          <TextInput
            accessibilityLabel="所在地区"
            placeholder="所在地区（省市区，可选）"
            value={form.region}
            onChangeText={(value) => setForm({ ...form, region: value })}
            maxLength={128}
            style={inputStyle}
          />
          <TextInput
            accessibilityLabel="详细地址"
            placeholder="详细地址（街道、门牌号）"
            value={form.detail}
            onChangeText={(value) => setForm({ ...form, detail: value })}
            multiline
            maxLength={256}
            style={[inputStyle, { minHeight: 72 }]}
          />
          {!form.id ? (
            <Button
              label={form.is_default ? '✓ 设为默认地址' : '设为默认地址'}
              variant={form.is_default ? 'primary' : 'secondary'}
              disabled={busy}
              onPress={() => setForm({ ...form, is_default: !form.is_default })}
            />
          ) : null}
          <Row>
            <Button label="保存地址" loading={busy} onPress={() => void save()} />
            <Button
              label="取消"
              variant="secondary"
              disabled={busy}
              onPress={() => setForm(null)}
            />
          </Row>
        </Card>
      ) : (
        <>
          <Row style={{ justifyContent: 'space-between' }}>
            <Title>我的收货地址</Title>
            <Button
              label="新增地址"
              onPress={() => setForm({ ...EMPTY_FORM })}
              disabled={busy || items.length >= 20}
            />
          </Row>
          {items.length === 0 ? <Muted>还没有收货地址，点击「新增地址」添加。</Muted> : null}
          {items.length >= 20 ? <Muted>最多保存 20 条地址，删除不用的再添加。</Muted> : null}
        </>
      )}

      {items.map((address) => (
        <Card key={address.id}>
          <Row style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
            <Row>
              <Title>{address.recipient_name}</Title>
              <Muted>{address.phone}</Muted>
              {address.is_default ? <Badge text="默认" tone="success" /> : null}
            </Row>
          </Row>
          <Muted>{formatAddress(address.region, address.detail)}</Muted>
          <Row style={{ flexWrap: 'wrap' }}>
            {!address.is_default ? (
              <Button
                label="设为默认"
                variant="secondary"
                disabled={busy}
                onPress={() => void makeDefault(address)}
              />
            ) : null}
            <Button
              label="编辑"
              variant="secondary"
              disabled={busy}
              onPress={() => startEdit(address)}
            />
            <Button
              label="删除"
              variant="secondary"
              disabled={busy}
              onPress={() => void remove(address)}
            />
          </Row>
        </Card>
      ))}
    </Screen>
  );
}
