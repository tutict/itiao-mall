import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import {
  ApiClient,
  type AuthSession,
  type MerchantRegisterRequest,
  type SessionTokens,
  type User,
} from './api/client';
import { clearRaw, loadRaw, type SessionKind, saveRaw } from './api/storage';
import { API_BASE_URL } from './config';

type SessionState =
  | { status: 'loading' }
  | { status: 'anonymous' }
  | { status: 'authed'; session: SessionTokens };

/**
 * 两端会话共用的机械部分。
 *
 * 刻意抽成一个 hook 而不是把整套 Provider 复制两份：冷启动恢复、401 刷新、
 * 登出清理这几件事**最容易写错且错了看不出来**（症状是"偶尔要重新登录"）。
 * 复制一份就意味着将来修 bug 只修一边，而另一边继续错。
 *
 * 两端真正不同的只有一件事：登录动作（用户端是微信 code，管理端是手机号+密码）。
 * 那个留在各自的 Provider 里，保持类型完整。
 */
type SessionCore = {
  state: SessionState;
  user: User | null;
  api: ApiClient;
  /** 供各自的 login 复用：落库 + 切状态。 */
  applySession(next: SessionTokens | null): Promise<void>;
  logout(): Promise<void>;
};

function useSessionCore(kind: SessionKind): SessionCore {
  const [state, setState] = useState<SessionState>({ status: 'loading' });

  // 用 ref 让 api 的 hooks 能**同步**读到当前会话。
  // 不能用 state：闭包会捕获旧值，401 重试时就会拿到过期 token。
  const sessionRef = useRef<SessionTokens | null>(null);

  const applySession = useCallback(
    async (next: SessionTokens | null) => {
      sessionRef.current = next;
      setState(next ? { status: 'authed', session: next } : { status: 'anonymous' });
      // 只写自己那个键。两端各写各的，互不覆盖 —— 这就是身份隔离的落点。
      if (next) await saveRaw(kind, JSON.stringify(next));
      else await clearRaw(kind);
    },
    [kind],
  );

  // 冷启动恢复会话
  useEffect(() => {
    let cancelled = false;
    (async () => {
      const raw = await loadRaw(kind);
      if (cancelled) return;
      if (!raw) {
        setState({ status: 'anonymous' });
        return;
      }
      try {
        const parsed = JSON.parse(raw) as SessionTokens;
        if (!parsed?.accessToken || !parsed?.refreshToken) throw new Error('会话结构不对');
        sessionRef.current = parsed;
        setState({ status: 'authed', session: parsed });
      } catch {
        // 存储里的东西坏了就当没登录，别让 App 卡在 loading
        await clearRaw(kind);
        if (!cancelled) setState({ status: 'anonymous' });
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [kind]);

  /**
   * 刷新走裸 fetch 而不是走 ApiClient —— 否则 refresh 失败会再触发一次 refresh，
   * 变成无限递归。
   */
  // 单飞刷新：refresh token 是一次性轮换凭证，两个并发 401 若各刷一次，
  // 后到的那次会被后端判为重放并吊销整个 family（用户被登出）。
  // 这里让同一会话的刷新共享同一个 Promise，只向服务端发一次 POST。
  const refreshInFlight = useRef<Promise<SessionTokens | null> | null>(null);
  const refresh = useCallback((): Promise<SessionTokens | null> => {
    if (refreshInFlight.current) return refreshInFlight.current;
    const current = sessionRef.current;
    if (!current) return Promise.resolve(null);

    let run: Promise<SessionTokens | null>;
    run = (async () => {
      try {
        const res = await fetch(`${API_BASE_URL}/api/v1/auth/refresh`, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
          body: JSON.stringify({ refresh_token: current.refreshToken }),
        });
        if (!res.ok) return null;
        const next = toSessionTokens((await res.json()) as AuthSession);
        const latest = sessionRef.current;
        if (!latest) return null;
        // 刷新期间发生登出或重新登录：绝不能把旧会话的结果写回去覆盖新状态。
        // 新登录已就绪时直接返回它，调用方用新的 access token 重试即可。
        if (latest.refreshToken !== current.refreshToken) return latest;
        await applySession(next);
        return next;
      } catch {
        return null;
      }
    })().finally(() => {
      if (refreshInFlight.current === run) refreshInFlight.current = null;
    });
    refreshInFlight.current = run;
    return run;
  }, [applySession]);

  const api = useMemo(
    () =>
      new ApiClient({
        baseUrl: API_BASE_URL,
        hooks: {
          getSession: () => sessionRef.current,
          refresh,
          onSessionChanged: (s) => {
            if (!s) void applySession(null);
          },
        },
      }),
    [refresh, applySession],
  );

  const logout = useCallback(async () => {
    const current = sessionRef.current;
    if (current) {
      try {
        await api.logout(current.refreshToken);
      } catch {
        // 服务端登出失败不该把用户卡在已登录状态，本地照常清理
      }
    }
    await applySession(null);
  }, [api, applySession]);

  return {
    state,
    user: state.status === 'authed' ? state.session.user : null,
    api,
    applySession,
    logout,
  };
}

/** 契约里是 snake_case，客户端内部统一 camelCase，只在这一个地方转换。 */
function toSessionTokens(a: AuthSession): SessionTokens {
  return {
    accessToken: a.access_token,
    refreshToken: a.refresh_token,
    expiresAt: a.expires_at,
    user: a.user,
  };
}

// ============================ 用户端 ============================

type UserSessionContextValue = {
  state: SessionState;
  user: User | null;
  api: ApiClient;
  loginWechat(code: string, nickname?: string): Promise<SessionTokens>;
  logout(): Promise<void>;
};

const UserSessionContext = createContext<UserSessionContextValue | null>(null);

export function SessionProvider({ children }: { children: ReactNode }) {
  const core = useSessionCore('user');

  const loginWechat = useCallback(
    async (code: string, nickname?: string) => {
      const auth = await core.api.loginWechat(code, nickname ? { nickname } : undefined);
      const session = toSessionTokens(auth);
      await core.applySession(session);
      return session;
    },
    [core],
  );

  const value = useMemo<UserSessionContextValue>(
    () => ({
      state: core.state,
      user: core.user,
      api: core.api,
      loginWechat,
      logout: core.logout,
    }),
    [core, loginWechat],
  );

  return <UserSessionContext.Provider value={value}>{children}</UserSessionContext.Provider>;
}

export function useSession(): UserSessionContextValue {
  const ctx = useContext(UserSessionContext);
  if (!ctx) throw new Error('useSession 必须放在 <SessionProvider> 里');
  return ctx;
}

// ============================ 管理端 ============================

type AdminSessionContextValue = {
  state: SessionState;
  admin: User | null;
  api: ApiClient;
  /** 管理端登录：手机号 + 密码。与用户端的微信登录是两个入口，见契约 auth 段。 */
  login(phone: string, password: string): Promise<SessionTokens>;
  logout(): Promise<void>;
};

const AdminSessionContext = createContext<AdminSessionContextValue | null>(null);

/**
 * 管理端会话。与用户端会话**完全独立**：各自的存储键、各自的状态树、
 * 各自的 ApiClient 实例。
 *
 * 共用一个 Provider 会让两边的 token 互相覆盖，而两个界面看起来都正常 ——
 * 这是本条注释存在的原因，也是 SESSION_KEYS 有两个键的原因。
 */
export function AdminSessionProvider({ children }: { children: ReactNode }) {
  const core = useSessionCore('admin');

  const login = useCallback(
    async (phone: string, password: string) => {
      const auth = await core.api.loginAdmin(phone, password);
      const session = toSessionTokens(auth);
      await core.applySession(session);
      return session;
    },
    [core],
  );

  const value = useMemo<AdminSessionContextValue>(
    () => ({
      state: core.state,
      admin: core.user,
      api: core.api,
      login,
      logout: core.logout,
    }),
    [core, login],
  );

  return <AdminSessionContext.Provider value={value}>{children}</AdminSessionContext.Provider>;
}

export function useAdminSession(): AdminSessionContextValue {
  const ctx = useContext(AdminSessionContext);
  if (!ctx) throw new Error('useAdminSession 必须放在 <AdminSessionProvider> 里');
  return ctx;
}

// 商户登录复用会话机制，凭证使用独立键，避免覆盖用户或管理员身份。
type MerchantSessionContextValue = {
  state: SessionState;
  merchant: User | null;
  api: ApiClient;
  login(phone: string, password: string): Promise<SessionTokens>;
  register(body: MerchantRegisterRequest): Promise<SessionTokens>;
  logout(): Promise<void>;
};
const MerchantSessionContext = createContext<MerchantSessionContextValue | null>(null);

export function MerchantSessionProvider({ children }: { children: ReactNode }) {
  const core = useSessionCore('merchant');
  const login = useCallback(
    async (phone: string, password: string) => {
      const auth = await core.api.loginMerchant(phone, password);
      const session = toSessionTokens(auth);
      await core.applySession(session);
      return session;
    },
    [core],
  );
  const register = useCallback(
    async (body: MerchantRegisterRequest) => {
      const auth = await core.api.registerMerchant(body);
      const session = toSessionTokens(auth);
      await core.applySession(session);
      return session;
    },
    [core],
  );
  const value = useMemo<MerchantSessionContextValue>(
    () => ({
      state: core.state,
      merchant: core.user,
      api: core.api,
      login,
      register,
      logout: core.logout,
    }),
    [core, login, register],
  );
  return (
    <MerchantSessionContext.Provider value={value}>{children}</MerchantSessionContext.Provider>
  );
}

export function useMerchantSession(): MerchantSessionContextValue {
  const ctx = useContext(MerchantSessionContext);
  if (!ctx) throw new Error('useMerchantSession 必须放在 <MerchantSessionProvider> 里');
  return ctx;
}
