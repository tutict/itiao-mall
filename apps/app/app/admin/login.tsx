import { router } from 'expo-router';
import { useState } from 'react';
import { TextInput } from 'react-native';
import { useAdminSession } from '../../src/session';
import {
  Button,
  Card,
  colors,
  ErrorText,
  inputStyle,
  Loading,
  Muted,
  Screen,
  Title,
} from '../../src/ui';

/**
 * 管理端登录：手机号 + 密码。
 *
 * 与用户端的微信登录是两个入口，后端在两个路径上分别写死了角色要求
 * （`admin/login` 拒绝非 admin）。前端不要图省事复用商户登录 ——
 * 那会让"谁能从哪个入口进来"退化成口头约定。
 *
 * 种子账号见 tools/loadtest/seed/seed.sql：admin 13700000000。
 * 这个提示刻意不打在 production 构建里也能看到的位置之外 —— 它只在
 * 登录页出现，而登录页本来就是给管理员看的。
 */
export default function AdminLoginScreen() {
  const { state, login, logout } = useAdminSession();
  const [phone, setPhone] = useState('');
  const [password, setPassword] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  if (state.status === 'loading') {
    return <Loading label="恢复管理会话中" />;
  }

  if (state.status === 'authed') {
    return (
      <Screen contentStyle={{ justifyContent: 'center' }}>
        <Card>
          <Title>已登录管理端</Title>
          <Muted>
            {state.session.user.nickname}　（{state.session.user.role}）
          </Muted>
          <Muted>账号 ID：{state.session.user.id}</Muted>
          <Button label="进入模块管理" onPress={() => router.replace('/admin')} />
          <Button label="退出登录" variant="secondary" onPress={() => void logout()} />
        </Card>
      </Screen>
    );
  }

  async function handleLogin() {
    setBusy(true);
    setError(null);
    try {
      await login(phone.trim(), password);
      router.replace('/admin');
    } catch (e) {
      // 错误文案只显示后端给的标题，不拼 detail —— 4xx 的 detail 可能带
      // 内部信息，而 ApiError 已经把 problem.title 提出来了。
      setError(e instanceof Error ? e.message : '登录失败');
    } finally {
      setBusy(false);
    }
  }

  return (
    <Screen contentStyle={{ justifyContent: 'center' }}>
      <Card>
        <Title>管理员登录</Title>
        <Muted>平台运营账号。与用户端、商户端的会话相互独立。</Muted>

        <TextInput
          value={phone}
          onChangeText={setPhone}
          placeholder="手机号"
          placeholderTextColor={colors.textMuted}
          keyboardType="phone-pad"
          autoComplete="tel"
          style={inputStyle}
        />
        <TextInput
          value={password}
          onChangeText={setPassword}
          placeholder="密码"
          placeholderTextColor={colors.textMuted}
          secureTextEntry
          autoComplete="current-password"
          style={inputStyle}
        />

        {error ? <ErrorText>{error}</ErrorText> : null}

        <Button
          label="登录"
          onPress={() => void handleLogin()}
          loading={busy}
          disabled={!phone.trim() || !password}
        />
      </Card>

      {process.env.NODE_ENV !== 'production' ? (
        <Muted>本地开发种子账号：13700000000（见 tools/loadtest/seed/seed.sql）</Muted>
      ) : null}
    </Screen>
  );
}
