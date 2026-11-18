import { router, Stack, usePathname } from 'expo-router';
import { useEffect } from 'react';
import { useMerchantSession } from '../../src/session';
import { colors } from '../../src/ui';

export default function MerchantLayout() {
  const { state } = useMerchantSession();
  const pathname = usePathname();
  useEffect(() => {
    if (state.status === 'loading') return;
    if (state.status === 'anonymous' && pathname !== '/merchant/login') router.replace('/merchant/login');
  }, [state.status, pathname]);
  return <Stack screenOptions={{ headerStyle: { backgroundColor: colors.surface }, headerTintColor: colors.primary,
    headerTitleStyle: { color: colors.text }, contentStyle: { backgroundColor: colors.bg } }}>
    <Stack.Screen name="login" options={{ title: '商户登录' }} />
    <Stack.Screen name="index" options={{ title: '数字资源管理' }} />
  </Stack>;
}
