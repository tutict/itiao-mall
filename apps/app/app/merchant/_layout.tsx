import { router, Stack, usePathname } from 'expo-router';
import { useEffect } from 'react';
import { useMerchantSession } from '../../src/session';
import { colors, Loading } from '../../src/ui';

export default function MerchantLayout() {
  const { state } = useMerchantSession();
  const pathname = usePathname();
  const needsRedirect = state.status === 'anonymous' && pathname !== '/merchant/login';
  useEffect(() => {
    if (needsRedirect) router.replace('/merchant/login');
  }, [needsRedirect]);
  if (state.status === 'loading') return <Loading label="恢复商户会话" />;
  if (needsRedirect) return <Loading label="正在跳转商户登录" />;
  return (
    <Stack
      screenOptions={{
        headerStyle: { backgroundColor: colors.surface },
        headerTintColor: colors.primary,
        headerTitleStyle: { color: colors.text },
        contentStyle: { backgroundColor: colors.bg },
      }}
    >
      <Stack.Screen name="login" options={{ title: '商户登录' }} />
      <Stack.Screen name="index" options={{ title: '数字资源管理' }} />
      <Stack.Screen name="orders" options={{ title: '商户订单' }} />
      <Stack.Screen name="order/[id]" options={{ title: '订单详情' }} />
      <Stack.Screen name="refunds" options={{ title: '退款售后' }} />
    </Stack>
  );
}
