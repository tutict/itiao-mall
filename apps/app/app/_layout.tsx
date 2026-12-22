import { Stack } from 'expo-router';
import { StatusBar } from 'expo-status-bar';
import { AdminSessionProvider, MerchantSessionProvider, SessionProvider } from '../src/session';
import { colors } from '../src/ui';

// 路由用 Expo Router（文件即路由）。注意：SDK 56 起 Expo Router 已经自行 fork 了
// 导航实现，**不要再直接 import @react-navigation/***，否则会出现两份导航状态。
export default function RootLayout() {
  return (
    // 两个会话 Provider 各自独立：用户端 token 与管理端 token 不共用存储键，
    // 也不会互相覆盖。顺序无所谓（它们不读对方的状态），但刻意并列写，
    // 让人一眼看出"这个 App 里有两套身份"。
    <SessionProvider>
      <AdminSessionProvider>
        <MerchantSessionProvider>
          <StatusBar style="dark" />
          <Stack
            screenOptions={{
              headerStyle: { backgroundColor: colors.surface },
              headerTintColor: colors.primary,
              headerTitleStyle: { color: colors.text },
              contentStyle: { backgroundColor: colors.bg },
            }}
          >
            <Stack.Screen name="index" options={{ title: '登录' }} />
            <Stack.Screen name="products" options={{ title: '商品' }} />
            <Stack.Screen name="product/[id]" options={{ title: '商品详情' }} />
            <Stack.Screen name="cart" options={{ title: '购物车' }} />
            <Stack.Screen name="addresses" options={{ title: '收货地址' }} />
            <Stack.Screen name="orders" options={{ title: '我的订单' }} />
            <Stack.Screen name="order/[id]" options={{ title: '订单详情' }} />
            <Stack.Screen name="favorites" options={{ title: '我的收藏' }} />
            <Stack.Screen name="resources" options={{ title: '数字资源库' }} />
            <Stack.Screen name="resource/[id]" options={{ title: '资源详情' }} />
            <Stack.Screen name="resource-entitlements" options={{ title: '我的下载' }} />
            <Stack.Screen name="merchant" options={{ headerShown: false }} />
            {/* 管理端自己管头部，这里不重复配标题。 */}
            <Stack.Screen name="admin" options={{ headerShown: false }} />
          </Stack>
        </MerchantSessionProvider>
      </AdminSessionProvider>
    </SessionProvider>
  );
}
