import * as SecureStore from 'expo-secure-store';
import { Platform } from 'react-native';

/**
 * 会话持久化。
 *
 * 为什么要有这层：`expo-secure-store` **在 web 上不可用**（它的实现基于
 * iOS Keychain / Android Keystore）。而我们是多端应用，Web 端也得跑得起来 ——
 * 官方对 web 的建议就是退回 localStorage。所以这里按平台分流。
 *
 * 安全边界说明：native 端 token 进 Keychain/Keystore；web 端进 localStorage，
 * 这只是"能跑"，不是"更安全"。Web 端要防 XSS 窃取 token，正规做法是
 * HttpOnly Cookie + CSRF 防护，那属于服务端会话方案，不在当前 mock 范围内。
 */

/**
 * 会话的两种身份，各自一个存储键。
 *
 * 为什么必须是两个键而不是一个：用户端和管理端复用同一个 App，但它们是
 * **两套独立会话**。共用一个键会出一个很难查的问题 —— 管理员登录后，
 * 用户端的会话被静默覆盖（或反过来），而两个界面看起来都"已登录"，
 * 于是用户端的请求带着 admin token 打出去，回一堆 403，
 * 而排查方向会指向权限表而不是存储键。
 *
 * 这份映射同时是"身份隔离"这条不变式的唯一实现处。加第三种身份时
 * 在这里加一项，别在别处再抄一套。
 */
export const SESSION_KEYS = {
  user: 'itiao.session.v1',
  admin: 'itiao.admin.session.v1',
  merchant: 'itiao.merchant.session.v1',
} as const;

export type SessionKind = keyof typeof SESSION_KEYS;

/**
 * 编译期断言：两个会话键必须不同。
 *
 * 为什么用类型系统而不是运行时检查：共用一个键的后果（两端 token 互相覆盖、
 * 两个界面看起来都已登录）在运行时**没有任何症状**，只有请求开始回 403 时才暴露，
 * 而那时的排查方向会指向权限表。运行时检查也救不了它 —— 伤害在写入时就已造成。
 *
 * 放在类型层面，改键名改到撞车的那一次编译就会红。
 * 判据是标准的不相等判别式；`false` 赋不上 `true` 即是报错。
 */
type StringsDiffer<A extends string, B extends string> = A extends B
  ? B extends A
    ? false
    : true
  : true;

const _sessionKeysAreDistinct: StringsDiffer<
  (typeof SESSION_KEYS)['user'],
  (typeof SESSION_KEYS)['admin']
> = true;
// 上面这个常量只服务于类型检查，不能被树摇掉之后又被人当成死代码删掉 ——
// 所以显式引用一次，让 lint 的未使用告警有处可去。
void _sessionKeysAreDistinct;
const _merchantKeyDiffersFromUser: StringsDiffer<
  (typeof SESSION_KEYS)['merchant'],
  (typeof SESSION_KEYS)['user']
> = true;
const _merchantKeyDiffersFromAdmin: StringsDiffer<
  (typeof SESSION_KEYS)['merchant'],
  (typeof SESSION_KEYS)['admin']
> = true;
void _merchantKeyDiffersFromUser;
void _merchantKeyDiffersFromAdmin;

const isWeb = Platform.OS === 'web';

/** 取出某个身份的会话原文；读不到或读失败都回 null。 */
export async function loadRaw(kind: SessionKind): Promise<string | null> {
  const key = SESSION_KEYS[kind];
  if (isWeb) {
    try {
      return globalThis.localStorage?.getItem(key) ?? null;
    } catch {
      return null;
    }
  }
  return SecureStore.getItemAsync(key);
}

export async function saveRaw(kind: SessionKind, value: string): Promise<void> {
  const key = SESSION_KEYS[kind];
  if (isWeb) {
    globalThis.localStorage?.setItem(key, value);
    return;
  }
  await SecureStore.setItemAsync(key, value);
}

export async function clearRaw(kind: SessionKind): Promise<void> {
  const key = SESSION_KEYS[kind];
  if (isWeb) {
    globalThis.localStorage?.removeItem(key);
    return;
  }
  await SecureStore.deleteItemAsync(key);
}
