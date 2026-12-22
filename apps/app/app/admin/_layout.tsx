import { router, Stack, usePathname } from 'expo-router';
import { useEffect } from 'react';
import { useAdminSession } from '../../src/session';
import { colors, Loading } from '../../src/ui';

/**
 * 管理端路由组。
 *
 * 三件事：
 *  1. 自己的 Stack（标题、返回行为都归这里管，不复用用户端的导航配置）；
 *  2. 未登录时重定向到 /admin/login —— 但**不**复用用户端的登录页，
 *     两端的凭证、提示文案、错误处理都不同；
 *  3. 消费 AdminSessionProvider（挂在根 _layout 上）提供的管理端会话。
 *
 * 为什么重定向放在这里而不是每个页面里：放页面里就意味着每个新页面
 * 都要记得写一遍，而漏写的那次不会报错，只会让未登录的管理员看到一个
 * 空的列表——看起来像"这个部署没有模块"。
 */
export default function AdminLayout() {
  const { state } = useAdminSession();
  // 用 usePathname 而不是 useSegments：后者返回每次渲染都新建的数组，
  // 放进 useEffect 依赖会让重定向每一帧都跑一遍（幂等，但白跑，
  // 而且 biome 的 exhaustive-deps 会报）。pathname 是字符串，同值时引用稳定。
  const pathname = usePathname();
  const needsRedirect = state.status === 'anonymous' && pathname !== '/admin/login';

  useEffect(() => {
    if (needsRedirect) router.replace('/admin/login');
  }, [needsRedirect]);

  // 会话水合完成前不渲染子页面：否则 /admin 子页会在 getSession() 仍为空时
  // 立刻发请求并永久停在「未登录」错误态（水合完成后也不会自动重拉）。
  if (state.status === 'loading') return <Loading label="恢复管理会话" />;
  if (needsRedirect) return <Loading label="正在跳转管理员登录" />;

  return (
    <Stack
      screenOptions={{
        headerStyle: { backgroundColor: colors.surface },
        headerTintColor: colors.primary,
        headerTitleStyle: { color: colors.text },
        contentStyle: { backgroundColor: colors.bg },
      }}
    >
      <Stack.Screen name="login" options={{ title: '管理员登录' }} />
      <Stack.Screen name="index" options={{ title: '模块管理' }} />
      <Stack.Screen name="modules/[key]" options={{ title: '模块配置' }} />
      <Stack.Screen name="resources" options={{ title: '数字资源审核' }} />
      <Stack.Screen name="refunds" options={{ title: '退款仲裁' }} />
    </Stack>
  );
}
