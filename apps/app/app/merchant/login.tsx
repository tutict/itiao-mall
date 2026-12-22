import { router } from 'expo-router';
import { useEffect, useState } from 'react';
import { TextInput } from 'react-native';
import type { MerchantProfile } from '../../src/api/client';
import { useMerchantSession } from '../../src/session';
import {
  Badge,
  Button,
  Card,
  ErrorText,
  inputStyle,
  Loading,
  Muted,
  Screen,
  Title,
} from '../../src/ui';

export default function MerchantLogin() {
  const { state, login, register, api } = useMerchantSession();
  const [phone, setPhone] = useState('');
  const [password, setPassword] = useState('');
  const [shopName, setShopName] = useState('');
  const [contactName, setContactName] = useState('');
  const [contactPhone, setContactPhone] = useState('');
  const [busy, setBusy] = useState(false);
  const [creating, setCreating] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [profileError, setProfileError] = useState<string | null>(null);
  const [profile, setProfile] = useState<MerchantProfile | null>(null);
  useEffect(() => {
    let active = true;
    if (state.status === 'authed') {
      void api
        .getMerchantProfile()
        .then((value) => {
          if (active) {
            setProfile(value);
            setProfileError(null);
          }
        })
        .catch((e) => {
          if (active) setProfileError(e instanceof Error ? e.message : '审核状态加载失败');
        });
    }
    return () => {
      active = false;
    };
  }, [api, state.status]);
  async function submit() {
    const trimmedPhone = phone.trim();
    if (!trimmedPhone || !password) {
      setError('请输入手机号和密码。');
      return;
    }
    if (trimmedPhone.length > 32 || password.length > 128) {
      setError('手机号或密码超出长度限制。');
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await login(trimmedPhone, password);
      router.replace('/merchant');
    } catch (e) {
      setError(e instanceof Error ? e.message : '商户登录失败');
    } finally {
      setBusy(false);
    }
  }
  async function submitRegistration() {
    const trimmedPhone = phone.trim();
    const trimmedShop = shopName.trim();
    if (!trimmedPhone) {
      setError('请输入手机号。');
      return;
    }
    if (trimmedPhone.length > 32) {
      setError('手机号不能超过 32 个字符。');
      return;
    }
    if (password.length < 8) {
      setError('密码至少 8 位。');
      return;
    }
    if (password.length > 128) {
      setError('密码不能超过 128 位。');
      return;
    }
    if (!trimmedShop) {
      setError('请输入店铺名称。');
      return;
    }
    if (trimmedShop.length > 100) {
      setError('店铺名称不能超过 100 个字符。');
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await register({
        phone: trimmedPhone,
        password,
        shop_name: trimmedShop,
        contact_name: contactName.trim(),
        contact_phone: contactPhone.trim(),
      });
      const current = await api.getMerchantProfile();
      setProfile(current);
      if (current.status === 'APPROVED') router.replace('/merchant');
    } catch (e) {
      setError(e instanceof Error ? e.message : '商户入驻申请失败');
    } finally {
      setBusy(false);
    }
  }
  if (state.status === 'loading') return <Loading label="恢复商户会话" />;
  if (state.status === 'authed' && !profile)
    return profileError ? (
      <Screen>
        <ErrorText>{profileError}</ErrorText>
        <Button
          label="重试"
          onPress={() => {
            setProfileError(null);
            void api
              .getMerchantProfile()
              .then(setProfile)
              .catch((e) => setProfileError(e instanceof Error ? e.message : '审核状态加载失败'));
          }}
        />
      </Screen>
    ) : (
      <Loading label="读取入驻审核状态" />
    );
  if (state.status === 'authed' && profile) {
    const labels = {
      PENDING: '审核中',
      APPROVED: '审核通过',
      REJECTED: '需要补充资料',
      SUSPENDED: '暂时停用',
    } as const;
    const approved = profile.status === 'APPROVED';
    return (
      <Screen contentStyle={{ justifyContent: 'center' }}>
        <Card>
          <Title>{profile.shop_name}</Title>
          <Badge
            text={labels[profile.status]}
            tone={approved ? 'success' : profile.status === 'REJECTED' ? 'warning' : 'neutral'}
          />
          {profile.reject_reason ? <Muted>审核意见：{profile.reject_reason}</Muted> : null}
          <Muted>
            {approved
              ? '商户身份已开通，可创建资源草稿并提交平台审核。'
              : '平台通过商户入驻审核后，即可创建资源并上传下载包。'}
          </Muted>
          <Button
            label={approved ? '进入资源工作台' : '查看审核进度'}
            onPress={() => router.replace('/merchant')}
          />
        </Card>
      </Screen>
    );
  }
  return (
    <Screen contentStyle={{ justifyContent: 'center' }}>
      <Card>
        <Title>{creating ? '申请商户入驻' : '商户资源管理'}</Title>
        <Muted>商户登录后可创建数字资源、上传下载包并跟踪审核。</Muted>
        <TextInput
          value={phone}
          onChangeText={setPhone}
          autoComplete="tel"
          placeholder="手机号"
          maxLength={32}
          style={inputStyle}
        />
        <TextInput
          value={password}
          onChangeText={setPassword}
          secureTextEntry
          autoComplete="current-password"
          placeholder="密码"
          maxLength={128}
          style={inputStyle}
        />
        {creating ? (
          <>
            <TextInput
              value={shopName}
              onChangeText={setShopName}
              placeholder="店铺名称"
              maxLength={100}
              style={inputStyle}
            />
            <TextInput
              value={contactName}
              onChangeText={setContactName}
              placeholder="联系人（可选）"
              maxLength={50}
              style={inputStyle}
            />
            <TextInput
              value={contactPhone}
              onChangeText={setContactPhone}
              placeholder="联系电话（可选）"
              maxLength={32}
              style={inputStyle}
            />
          </>
        ) : null}
        {error ? <ErrorText>{error}</ErrorText> : null}
        <Button
          label={creating ? '提交入驻申请' : '登录'}
          loading={busy}
          onPress={() => void (creating ? submitRegistration() : submit())}
        />
        <Button
          label={creating ? '已有商户账号，去登录' : '申请成为商户'}
          variant="secondary"
          disabled={busy}
          onPress={() => {
            setError(null);
            setCreating((value) => !value);
          }}
        />
      </Card>
    </Screen>
  );
}
