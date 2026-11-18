/**
 * API 客户端。
 *
 * 类型**全部来自 `@itiao/api-contract`**（由 docs/openapi/openapi.yaml 生成），
 * 不在这里手写第二份。契约改了 → 跑 `bash scripts/gen.sh` → 这里的类型自动跟着变，
 * 类型对不上时 `tsc --noEmit` 会直接报红。这就是契约优先的意义。
 *
 * 这个文件刻意不 import 任何 react-native / expo 的东西，只依赖全局 fetch，
 * 这样它也能在 Node 里被直接跑起来做联调验证（见 tools/smoke/app-client-smoke.mjs）。
 */
import type { components } from '@itiao/api-contract';
import type { File as NativeFile } from 'expo-file-system';

const RESOURCE_TRANSFER_TIMEOUT_MS = Number(process.env.EXPO_PUBLIC_RESOURCE_TRANSFER_TIMEOUT_MS ?? 600_000);

export type User = components['schemas']['User'];
export type UserRole = components['schemas']['UserRole'];
export type AuthSession = components['schemas']['AuthSession'];
export type MerchantProfile = components['schemas']['MerchantProfile'];
export type MerchantRegisterRequest = components['schemas']['MerchantRegisterRequest'];
export type ProductSummary = components['schemas']['ProductSummary'];
export type ProductDetail = components['schemas']['ProductDetail'];
export type ProductPage = components['schemas']['ProductPage'];
export type Sku = components['schemas']['Sku'];
export type Cart = components['schemas']['Cart'];
export type CartItem = components['schemas']['CartItem'];
export type Order = components['schemas']['Order'];
export type OrderStatus = components['schemas']['OrderStatus'];
export type OrderPage = components['schemas']['OrderPage'];
export type PrepayResult = components['schemas']['PrepayResult'];
export type MockNotifyResult = components['schemas']['MockNotifyResult'];
export type Problem = components['schemas']['Problem'];
export type ResourceSummary = components['schemas']['ResourceSummary'];
export type ResourceDetail = components['schemas']['ResourceDetail'];
export type ManagedResource = components['schemas']['ManagedResource'];
export type ResourceStatus = components['schemas']['ResourceStatus'];
export type ResourcePage = components['schemas']['ResourcePage'];
export type ManagedResourcePage = components['schemas']['ManagedResourcePage'];
export type ResourceEntitlementPage = components['schemas']['ResourceEntitlementPage'];
export type ResourceEntitlement = components['schemas']['ResourceEntitlement'];
export type ResourceDownloadTicket = components['schemas']['ResourceDownloadTicket'];
export type ResourceInput = components['schemas']['CreateResourceRequest'];
export type ReviewResourceRequest = components['schemas']['ReviewResourceRequest'];

// ---- 模块化 ----
export type ModuleStatus = components['schemas']['ModuleStatus'];
export type ModuleScope = components['schemas']['ModuleScope'];
export type ModuleRuleState = components['schemas']['ModuleRuleState'];
export type ModuleEntry = components['schemas']['ModuleEntry'];
export type ModuleFeatureState = components['schemas']['ModuleFeatureState'];
export type ModuleSummary = components['schemas']['ModuleSummary'];
export type ModuleList = components['schemas']['ModuleList'];
export type ModuleFeatureDetail = components['schemas']['ModuleFeatureDetail'];
export type ModuleDetail = components['schemas']['ModuleDetail'];
export type ModuleAdminList = components['schemas']['ModuleAdminList'];
export type UpdateModuleRequest = components['schemas']['UpdateModuleRequest'];
export type ModuleRuleInput = components['schemas']['ModuleRuleInput'];
export type ReplaceModuleRulesRequest = components['schemas']['ReplaceModuleRulesRequest'];
export type ModuleRule = components['schemas']['ModuleRule'];
export type ModuleRuleList = components['schemas']['ModuleRuleList'];

/** 后端错误统一是 RFC7807 风格的 Problem，这里映射成一个异常类型。 */
export class ApiError extends Error {
  readonly status: number;
  readonly title: string;
  readonly detail?: string;

  constructor(status: number, problem: Partial<Problem>) {
    super(problem.title ?? `HTTP ${status}`);
    this.name = 'ApiError';
    this.status = status;
    this.title = problem.title ?? `HTTP ${status}`;
    this.detail = problem.detail;
  }

  /** 可重试的瞬时错误：网络抖动、网关抖动。业务拒绝（4xx）不算。 */
  get isTransient(): boolean {
    return this.status >= 500 || this.status === 429;
  }
}

export type SessionTokens = {
  accessToken: string;
  refreshToken: string;
  expiresAt: string;
  user: User;
};

/**
 * 客户端只需要两件事：怎么拿到当前 token、以及 token 失效时怎么刷新。
 * 这样把「会话从哪来」和「怎么发请求」解耦，App 里用 Context，Node 里用内存变量。
 */
export type ApiHooks = {
  getSession(): SessionTokens | null;
  /** 刷新成功返回新会话；失败返回 null（调用方应登出）。 */
  refresh(): Promise<SessionTokens | null>;
  onSessionChanged?(session: SessionTokens | null): void;
};

export type ApiClientOptions = {
  baseUrl: string;
  hooks: ApiHooks;
};

type RequestInit_ = {
  method?: 'GET' | 'POST' | 'PUT' | 'DELETE';
  query?: Record<string, string | number | undefined>;
  body?: unknown;
  /** 需要登录的接口默认带 token；登录/注册类接口传 false。 */
  auth?: boolean;
  /** 下单专用：透传 Idempotency-Key。 */
  idempotencyKey?: string;
  /** 401 时是否尝试刷新后重试一次。 */
  retryOn401?: boolean;
};

export class ApiClient {
  private readonly baseUrl: string;
  private readonly hooks: ApiHooks;

  constructor({ baseUrl, hooks }: ApiClientOptions) {
    this.baseUrl = baseUrl.replace(/\/+$/, '');
    this.hooks = hooks;
  }

  // ---------------------------------------------------------------- 认证
  loginWechat(code: string, profile?: { nickname?: string; avatar_url?: string }) {
    return this.request<AuthSession>('/api/v1/auth/wechat/login', {
      method: 'POST',
      auth: false,
      body: { code, ...profile },
    });
  }

  loginMerchant(phone: string, password: string) {
    return this.request<AuthSession>('/api/v1/auth/merchant/login', {
      method: 'POST',
      auth: false,
      body: { phone, password },
    });
  }

  registerMerchant(body: MerchantRegisterRequest) {
    return this.request<AuthSession>('/api/v1/auth/merchant/register', {
      method: 'POST', auth: false, body,
    });
  }

  getMerchantProfile() {
    return this.request<MerchantProfile>('/api/v1/merchant/profile');
  }

  updateMerchantProfile(body: components['schemas']['MerchantProfileUpdateRequest']) {
    return this.request<MerchantProfile>('/api/v1/merchant/profile', { method: 'PUT', body });
  }

  /**
   * 管理端登录。与商户端登录是**两个入口**：后端各自的 service 层写死角色要求，
   * `admin/login` 拒绝非 admin 账号。前端不要图省事复用商户登录 ——
   * 那会让"从哪个入口进来"这件事退化成口头约定。
   */
  loginAdmin(phone: string, password: string) {
    return this.request<AuthSession>('/api/v1/auth/admin/login', {
      method: 'POST',
      auth: false,
      body: { phone, password },
    });
  }

  logout(refreshToken: string) {
    return this.request<void>('/api/v1/auth/logout', {
      method: 'POST',
      auth: false,
      body: { refresh_token: refreshToken },
    });
  }

  me() {
    return this.request<User>('/api/v1/me');
  }

  // ---------------------------------------------------------------- 商品
  listProducts(params: { q?: string; category?: string; page?: number; page_size?: number } = {}) {
    return this.request<ProductPage>('/api/v1/products', { auth: false, query: params });
  }

  getProduct(productId: string) {
    return this.request<ProductDetail>(`/api/v1/products/${productId}`, { auth: false });
  }

  // ---------------------------------------------------------------- 购物车
  getCart() {
    return this.request<Cart>('/api/v1/cart');
  }

  putCartItem(skuId: string, qty: number) {
    return this.request<Cart>(`/api/v1/cart/items/${skuId}`, { method: 'PUT', body: { qty } });
  }

  deleteCartItem(skuId: string) {
    return this.request<Cart>(`/api/v1/cart/items/${skuId}`, { method: 'DELETE' });
  }

  // ---------------------------------------------------------------- 订单
  listOrders(params: { status?: OrderStatus; page?: number; page_size?: number } = {}) {
    return this.request<OrderPage>('/api/v1/orders', { query: params });
  }

  createOrder(items: { sku_id: string; qty: number }[], idempotencyKey?: string) {
    return this.request<Order>('/api/v1/orders', {
      method: 'POST',
      body: { items },
      idempotencyKey,
    });
  }

  getOrder(orderId: string) {
    return this.request<Order>(`/api/v1/orders/${orderId}`);
  }

  // ---------------------------------------------------------------- 支付
  prepayOrder(orderId: string) {
    return this.request<PrepayResult>(`/api/v1/orders/${orderId}/pay`, { method: 'POST' });
  }

  /**
   * 仅 mock 网关可用：手动触发一次「支付成功」回调。
   * 真实网关下这条路由在后端根本不会注册（返回 404）。
   */
  mockNotify(orderNo: string, amountCents?: number) {
    return this.request<MockNotifyResult>('/api/v1/pay/mock/notify', {
      method: 'POST',
      auth: false,
      body: {
        order_no: orderNo,
        ...(amountCents === undefined ? {} : { amount_cents: amountCents }),
      },
    });
  }

  // ---------------------------------------------------------------- 模块化
  //
  // 公开清单不带 token：未登录浏览商品是既定行为，首页形态不能等登录后才决定。
  // 管理面三个都要求 admin 角色 —— 后端由 /api/v1/admin 前缀策略表保证，
  // 前端这里的 auth: true 只是让 401 时走一次刷新重试，不是安全边界。
  listVisibleModules() {
    return this.request<ModuleList>('/api/v1/modules', { auth: false });
  }

  listAllModules() {
    return this.request<ModuleAdminList>('/api/v1/admin/modules');
  }

  /** 只传要改的项。status 与 rollout_pct 同时传时以 status 为准。 */
  updateModule(moduleKey: string, body: UpdateModuleRequest) {
    return this.request<ModuleDetail>(`/api/v1/admin/modules/${moduleKey}`, {
      method: 'PUT',
      body,
    });
  }

  listModuleRules(moduleKey: string) {
    return this.request<ModuleRuleList>(`/api/v1/admin/modules/${moduleKey}/rules`);
  }

  /** 整体替换：传空数组 = 清空全部规则。 */
  replaceModuleRules(moduleKey: string, rules: ModuleRuleInput[]) {
    return this.request<ModuleRuleList>(`/api/v1/admin/modules/${moduleKey}/rules`, {
      method: 'PUT',
      body: { rules } satisfies ReplaceModuleRulesRequest,
    });
  }

  // ---------------------------------------------------------------- 数字资源
  // 已登录时携带身份，使模块灰度规则与实际使用者一致；匿名仍可浏览。
  listResources(params: { q?: string; category?: string; page?: number; page_size?: number } = {}) {
    return this.request<ResourcePage>('/api/v1/resources', {
      auth: !!this.hooks.getSession(), query: params,
    });
  }

  getResource(id: string) {
    return this.request<ResourceDetail>(`/api/v1/resources/${id}`, { auth: !!this.hooks.getSession() });
  }

  getManagedResource(id: string) {
    return this.request<ManagedResource>(`/api/v1/resources/${id}`);
  }

  listMerchantResources(params: { status?: ResourceStatus; page?: number; page_size?: number } = {}) {
    return this.request<ManagedResourcePage>('/api/v1/resources/mine', { query: params });
  }

  createResource(body: ResourceInput) {
    return this.request<ManagedResource>('/api/v1/resources', { method: 'POST', body });
  }

  updateResource(id: string, body: ResourceInput) {
    return this.request<ManagedResource>(`/api/v1/resources/${id}`, { method: 'PUT', body });
  }

  submitResource(id: string) {
    return this.request<ManagedResource>(`/api/v1/resources/${id}/submit`, { method: 'POST' });
  }

  withdrawResource(id: string) {
    return this.request<ManagedResource>(`/api/v1/resources/${id}/withdraw`, { method: 'POST' });
  }

  setResourceShelf(id: string, onShelf: boolean) {
    return this.request<ManagedResource>(`/api/v1/resources/${id}/${onShelf ? 'on-shelf' : 'off-shelf'}`, { method: 'POST' });
  }

  listResourcesForReview(params: { status?: ResourceStatus; page?: number; page_size?: number } = {}) {
    return this.request<ManagedResourcePage>('/api/v1/resources/review-queue', { query: params });
  }

  reviewResource(id: string, body: ReviewResourceRequest) {
    return this.request<ManagedResource>(`/api/v1/resources/${id}/review`, { method: 'POST', body });
  }

  claimFreeResource(id: string) {
    return this.request<ResourceEntitlement>(`/api/v1/resources/${id}/claim`, { method: 'POST' });
  }

  purchaseResource(id: string, idempotencyKey: string) {
    return this.request<Order>(`/api/v1/resources/${id}/purchase`, { method: 'POST', idempotencyKey });
  }

  listResourceEntitlements(params: { page?: number; page_size?: number } = {}) {
    return this.request<ResourceEntitlementPage>('/api/v1/resources/entitlements', { query: params });
  }

  createResourceDownloadTicket(id: string) {
    return this.request<ResourceDownloadTicket>(`/api/v1/resources/${id}/download-ticket`, { method: 'POST' });
  }

  /** 上传原始 File，不读取成字符串；浏览器原生 XHR 提供上传进度。 */
  async uploadResource(id: string, file: File | NativeFile, onProgress?: (percent: number) => void): Promise<ManagedResource> {
    let session = this.hooks.getSession();
    if (!session) throw new ApiError(401, { title: '未登录' });
    const send = async (token: string): Promise<Response> => {
      if ('createUploadTask' in file && typeof file.createUploadTask === 'function') {
        const fileSystem = await import('expo-file-system');
        const task = file.createUploadTask(this.buildUrl(`/api/v1/resources/${id}/upload`), {
          uploadType: fileSystem.UploadType.MULTIPART,
          fieldName: 'file',
          mimeType: file.type || 'application/octet-stream',
          headers: { Authorization: `Bearer ${token}`, Accept: 'application/json' },
          onProgress: ({ bytesSent, totalBytes }) => {
            if (totalBytes > 0) onProgress?.(Math.round(bytesSent * 100 / totalBytes));
          },
        });
        const result = await task.uploadAsync();
        return new Response(result.body, { status: result.status });
      }
      const form = new FormData();
      form.append('file', file, file.name);
      const url = this.buildUrl(`/api/v1/resources/${id}/upload`);
      if (typeof XMLHttpRequest === 'undefined') {
        const response = await fetch(url, { method: 'POST', headers: { Authorization: `Bearer ${token}`, Accept: 'application/json' }, body: form });
        const text = await response.text();
        return new Response(text, { status: response.status });
      }
      return new Promise<Response>((resolve, reject) => {
        const xhr = new XMLHttpRequest();
        xhr.open('POST', url);
        xhr.timeout = Number.isFinite(RESOURCE_TRANSFER_TIMEOUT_MS) && RESOURCE_TRANSFER_TIMEOUT_MS > 0
          ? RESOURCE_TRANSFER_TIMEOUT_MS : 10 * 60 * 1000;
        xhr.setRequestHeader('Authorization', `Bearer ${token}`);
        xhr.setRequestHeader('Accept', 'application/json');
        xhr.upload.onprogress = (event) => {
          if (event.lengthComputable) onProgress?.(Math.round(event.loaded * 100 / event.total));
        };
        xhr.onload = () => resolve(new Response(xhr.responseText, { status: xhr.status }));
        xhr.onerror = () => reject(new Error('上传网络中断，请检查连接后重试'));
        xhr.ontimeout = () => reject(new Error('上传超时，请检查文件大小与网络'));
        xhr.send(form);
      });
    };
    let response = await send(session.accessToken);
    if (response.status === 401) {
      session = await this.hooks.refresh();
      if (!session) {
        this.hooks.onSessionChanged?.(null);
        throw new ApiError(401, { title: '登录已过期' });
      }
      response = await send(session.accessToken);
    }
    const payload = safeJson(await response.text());
    if (!response.ok) throw new ApiError(response.status, (payload ?? {}) as Partial<Problem>);
    onProgress?.(100);
    return payload as ManagedResource;
  }

  async downloadResourceWithTicket(ticket: ResourceDownloadTicket, filename: string): Promise<void> {
    const url = this.resourceDownloadUrl(ticket);
    const safeFilename = filename.replace(/[\\/\u0000-\u001f]/g, '_').slice(0, 200) || 'resource.bin';
    if (typeof document !== 'undefined') {
      const response = await this.redeemResourceDownload(ticket);
      const blob = await response.blob();
      const objectUrl = URL.createObjectURL(blob);
      const anchor = document.createElement('a');
      anchor.href = objectUrl;
      anchor.download = safeFilename;
      anchor.rel = 'noopener';
      anchor.click();
      globalThis.setTimeout(() => URL.revokeObjectURL(objectUrl), 60_000);
      return;
    }

    // The one-time ticket is the download credential; native FileSystem can
    // stream it directly into a user-selected folder without loading the whole
    // package into JavaScript memory.
    const fileSystem = await import('expo-file-system');
    const directory = await fileSystem.Directory.pickDirectoryAsync();
    await fileSystem.File.downloadFileAsync(url, new fileSystem.File(directory, safeFilename), {
      headers: { 'X-Download-Ticket': ticket.ticket },
      idempotent: true,
    });
  }

  async redeemResourceDownload(ticket: ResourceDownloadTicket): Promise<Response> {
    const response = await fetch(this.resourceDownloadUrl(ticket), {
      headers: { 'X-Download-Ticket': ticket.ticket },
    });
    if (!response.ok) {
      throw new ApiError(response.status, (safeJson(await response.text()) ?? {}) as Partial<Problem>);
    }
    return response;
  }

  /** 只接受服务器返回的同源静态下载路径；票据保留在 header，不进入 URL。 */
  resourceDownloadUrl(ticket: ResourceDownloadTicket): string {
    const url = new URL(ticket.url, this.baseUrl);
    if (url.origin !== new URL(this.baseUrl).origin || url.pathname !== '/api/v1/resources/download' || url.search || url.hash) {
      throw new Error('下载地址无效');
    }
    return url.toString();
  }

  // ---------------------------------------------------------------- 内部
  private buildUrl(path: string, query?: RequestInit_['query']): string {
    const url = new URL(`${this.baseUrl}${path}`);
    for (const [key, value] of Object.entries(query ?? {})) {
      if (value !== undefined && value !== null && value !== '') {
        url.searchParams.set(key, String(value));
      }
    }
    return url.toString();
  }

  private async request<T>(path: string, options: RequestInit_ = {}): Promise<T> {
    const { auth = true, retryOn401 = true } = options;
    const session = auth ? this.hooks.getSession() : null;

    if (auth && !session) {
      throw new ApiError(401, { title: '未登录' });
    }

    const send = async (token: string | null): Promise<Response> => {
      const headers: Record<string, string> = { Accept: 'application/json' };
      if (options.body !== undefined) headers['Content-Type'] = 'application/json';
      if (token) headers.Authorization = `Bearer ${token}`;
      if (options.idempotencyKey) headers['Idempotency-Key'] = options.idempotencyKey;

      return fetch(this.buildUrl(path, options.query), {
        method: options.method ?? 'GET',
        headers,
        body: options.body === undefined ? undefined : JSON.stringify(options.body),
      });
    };

    let res = await send(session?.accessToken ?? null);

    // access token 过期 → 刷新一次再重试。刷新失败说明会话真的没了，交给调用方登出。
    if (res.status === 401 && auth && session && retryOn401) {
      const refreshed = await this.hooks.refresh();
      if (!refreshed) {
        this.hooks.onSessionChanged?.(null);
        throw new ApiError(401, { title: '登录已过期' });
      }
      res = await send(refreshed.accessToken);
    }

    if (res.status === 204) return undefined as T;

    const text = await res.text();
    const payload: unknown = text.length > 0 ? safeJson(text) : null;

    if (!res.ok) {
      const problem = (payload ?? {}) as Partial<Problem>;
      // 5xx 时后端不返回 detail（避免泄漏内部信息），所以这里也不要试图拼细节。
      throw new ApiError(res.status, problem);
    }

    return payload as T;
  }
}

function safeJson(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return null;
  }
}
