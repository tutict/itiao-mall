import { router, useLocalSearchParams } from 'expo-router';
import { useState } from 'react';
import { TextInput } from 'react-native';
import { PAYMENT_PROVIDER } from '../src/config';
import { useSession } from '../src/session';
import { Button, Card, colors, ErrorText, Loading, Muted, Screen, Title } from '../src/ui';

type ReturnPath = '/resources' | '/resource-entitlements' | `/resource/${string}`;

/** 只接受站内既有页面作为登录回跳目标，避免把 returnTo 当开放重定向用。 */
function safeReturnPath(returnTo: string | undefined): ReturnPath | null {
  if (typeof returnTo !== 'string') return null;
  if (returnTo === '/resources' || returnTo === '/resource-entitlements') return returnTo;
  if (/^\/resource\/[0-9a-f-]+$/i.test(returnTo)) return returnTo as ReturnPath;
  return null;
}

export default function LoginScreen() {
  const { returnTo } = useLocalSearchParams<{ returnTo?: string }>();
  const returnPath = safeReturnPath(returnTo);
  const { state, loginWechat, logout } = useSession();
  const [nickname, setNickname] = useState('测试用户');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  if (state.status === 'loading') {
    return <Loading label="恢复会话中" />;
  }

  if (state.status === 'authed') {
    return (
      <Screen contentStyle={{ justifyContent: 'center' }}>
        <Card>
          <Title>已登录</Title>
          <Muted>
            {state.session.user.nickname}　（{state.session.user.role}）
          </Muted>
          <Muted>用户 ID：{state.session.user.id}</Muted>
          <Button label="去逛商品" onPress={() => router.replace('/products')} />
          <Button
            label="浏览数字资源"
            variant="secondary"
            onPress={() => router.push('/resources')}
          />
          {returnPath ? (
            <Button label="继续刚才的操作" onPress={() => router.replace(returnPath)} />
          ) : null}
          {state.session.user.role === 'merchant' ? (
            <Button
              label="商户资源工作台"
              variant="secondary"
              onPress={() => router.push('/merchant')}
            />
          ) : null}
          <Button label="退出登录" variant="secondary" onPress={() => void logout()} />
        </Card>
      </Screen>
    );
  }

  async function handleLogin() {
    setBusy(true);
    setError(null);
    try {
      // 真机上这里应该用 expo-auth-session 拉起微信授权、拿一次性 code。
      // 在 AUTH_PROVIDER=mock 下后端会对任意 code 派生一个**稳定**的测试用户
      // （mock exchanger 对 code 取 sha256 当 openid），所以反复登录拿到的是同一个人。
      await loginWechat(`dev-${Date.now()}`, nickname.trim() || '测试用户');
      router.replace(returnPath ?? '/products');
    } catch (e) {
      setError(e instanceof Error ? e.message : '登录失败');
    } finally {
      setBusy(false);
    }
  }

  return (
    <Screen contentStyle={{ justifyContent: 'center' }}>
      <Card>
        <Title>一条商城</Title>
        <Muted>用户端 App。当前为本地开发配置，登录走 mock 微信。</Muted>

        <TextInput
          value={nickname}
          onChangeText={setNickname}
          placeholder="昵称"
          placeholderTextColor={colors.textMuted}
          style={{
            borderWidth: 1,
            borderColor: colors.border,
            borderRadius: 8,
            paddingHorizontal: 12,
            paddingVertical: 10,
            color: colors.text,
            fontSize: 15,
          }}
        />

        {error ? <ErrorText>{error}</ErrorText> : null}

        <Button label="微信一键登录" onPress={() => void handleLogin()} loading={busy} />
        <Button
          label="管理员入口"
          variant="secondary"
          onPress={() => router.push('/admin/login')}
        />
        <Button label="公开资源库" variant="secondary" onPress={() => router.push('/resources')} />
        <Button
          label="商户入口"
          variant="secondary"
          onPress={() => router.push('/merchant/login')}
        />
      </Card>

      <Muted>
        支付网关：{PAYMENT_PROVIDER}　
        {PAYMENT_PROVIDER === 'mock' ? '（下单后可在订单页手动触发支付成功回调）' : ''}
      </Muted>
    </Screen>
  );
}
