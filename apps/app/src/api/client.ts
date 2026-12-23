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

const RESOURCE_TRANSFER_TIMEOUT_MS = Number(
  process.env.EXPO_PUBLIC_RESOURCE_TRANSFER_TIMEOUT_MS ?? 600_000,
);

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
export type OrderRefund = components['schemas']['OrderRefund'];
export type OrderRefundStatus = components['schemas']['OrderRefundStatus'];
export type OrderRefundPage = components['schemas']['OrderRefundPage'];
export type Address = components['schemas']['Address'];
export type AddressList = components['schemas']['AddressList'];
export type CreateAddressRequest = components['schemas']['CreateAddressRequest'];
export type UpdateAddressRequest = components['schemas']['UpdateAddressRequest'];
export type RefundDecision = components['schemas']['RefundDecision'];
export type ReviewRefundRequest = components['schemas']['ReviewRefundRequest'];
export type ShipOrderRequest = components['schemas']['ShipOrderRequest'];
// ---- 评价与收藏（P0-7）----
export type ProductReview = components['schemas']['ProductReview'];
export type ProductReviewPage = components['schemas']['ProductReviewPage'];
export type CreateReviewRequest = components['schemas']['CreateReviewRequest'];
export type FavoriteState = components['schemas']['FavoriteState'];
export type FavoriteItem = components['schemas']['FavoriteItem'];
export type FavoritePage = components['schemas']['FavoritePage'];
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
  query?: Record<string, string | number | readonly (string | number)[] | undefined>;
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
      method: 'POST',
      auth: false,
      body,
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
  // 登录态可选携带：匿名可浏览，登录时带 token 才能拿到 is_favorited 的真实值
  // （后端公开路径会解析合法 token 注入 claims）。
  listProducts(params: { q?: string; category?: string; page?: number; page_size?: number } = {}) {
    return this.request<ProductPage>('/api/v1/products', {
      auth: !!this.hooks.getSession(),
      query: params,
    });
  }

  getProduct(productId: string) {
    return this.request<ProductDetail>(`/api/v1/products/${productId}`, {
      auth: !!this.hooks.getSession(),
    });
  }

  /** 公开商品评价列表（无需登录）。 */
  listProductReviews(productId: string, params: { page?: number; page_size?: number } = {}) {
    return this.request<ProductReviewPage>(`/api/v1/products/${productId}/reviews`, {
      auth: false,
      query: params,
    });
  }

  // ---------------------------------------------------------------- 收藏
  listFavorites(params: { page?: number; page_size?: number } = {}) {
    return this.request<FavoritePage>('/api/v1/favorites', { query: params });
  }

  /** 幂等收藏；重复调用不会报错。 */
  addFavorite(productId: string) {
    return this.request<FavoriteState>(`/api/v1/favorites/${productId}`, { method: 'PUT' });
  }

  /** 幂等取消收藏；没收藏过也会成功。 */
  removeFavorite(productId: string) {
    return this.request<FavoriteState>(`/api/v1/favorites/${productId}`, { method: 'DELETE' });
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

  // ---- 收货地址簿（P0-7）----
  listAddresses() {
    return this.request<AddressList>('/api/v1/addresses');
  }

  createAddress(body: CreateAddressRequest) {
    return this.request<Address>('/api/v1/addresses', { method: 'POST', body });
  }

  /** 修改地址内容；不改变默认标记（默认地址用 setDefaultAddress 切换）。 */
  updateAddress(addressId: string, body: UpdateAddressRequest) {
    return this.request<Address>(`/api/v1/addresses/${addressId}`, { method: 'PUT', body });
  }

  deleteAddress(addressId: string) {
    return this.request<void>(`/api/v1/addresses/${addressId}`, { method: 'DELETE' });
  }

  setDefaultAddress(addressId: string) {
    return this.request<Address>(`/api/v1/addresses/${addressId}/default`, { method: 'POST' });
  }

  createOrder(
    items: { sku_id: string; qty: number }[],
    idempotencyKey?: string,
    addressId?: string,
  ) {
    return this.request<Order>('/api/v1/orders', {
      method: 'POST',
      // 实物订单必须有收货地址；不传 address_id 时后端取默认地址。
      body: addressId ? { items, address_id: addressId } : { items },
      idempotencyKey,
    });
  }

  getOrder(orderId: string) {
    return this.request<Order>(`/api/v1/orders/${orderId}`);
  }

  // ---- 履约与售后（用户端）----
  /** 取消未支付订单（后端 CAS 原状态并释放预占库存）。 */
  cancelOrder(orderId: string) {
    return this.request<Order>(`/api/v1/orders/${orderId}/cancel`, { method: 'POST' });
  }

  /** 确认收货：仅 SHIPPED 订单可用。 */
  confirmOrder(orderId: string) {
    return this.request<Order>(`/api/v1/orders/${orderId}/confirm`, { method: 'POST' });
  }

  /** 查询订单最新退款申请；没有退款申请时后端回 404。 */
  getOrderRefund(orderId: string) {
    return this.request<OrderRefund>(`/api/v1/orders/${orderId}/refund`);
  }

  /** 申请退款（仅 PAID / SHIPPED 订单）；重复提交返回既有申请。 */
  requestOrderRefund(orderId: string, reason: string) {
    return this.request<OrderRefund>(`/api/v1/orders/${orderId}/refund`, {
      method: 'POST',
      body: { reason },
    });
  }

  /** 评价已完成订单中的一条明细；一明细只能评一次（重复回 409）。 */
  createOrderReview(orderId: string, body: CreateReviewRequest) {
    return this.request<ProductReview>(`/api/v1/orders/${orderId}/reviews`, {
      method: 'POST',
      body,
    });
  }

  // ---- 履约与售后（商户端）----
  listMerchantOrders(params: { status?: OrderStatus; page?: number; page_size?: number } = {}) {
    return this.request<OrderPage>('/api/v1/merchant/orders', { query: params });
  }

  getMerchantOrder(orderId: string) {
    return this.request<Order>(`/api/v1/merchant/orders/${orderId}`);
  }

  shipMerchantOrder(orderId: string, body: ShipOrderRequest) {
    return this.request<Order>(`/api/v1/merchant/orders/${orderId}/ship`, {
      method: 'POST',
      body,
    });
  }

  listMerchantRefunds(
    params: { status?: readonly OrderRefundStatus[]; page?: number; page_size?: number } = {},
  ) {
    return this.request<OrderRefundPage>('/api/v1/merchant/refunds', { query: params });
  }

  reviewMerchantRefund(refundId: string, body: ReviewRefundRequest) {
    return this.request<OrderRefund>(`/api/v1/merchant/refunds/${refundId}/review`, {
      method: 'POST',
      body,
    });
  }

  // ---- 售后（平台端）----
  listAdminRefunds(
    params: { status?: readonly OrderRefundStatus[]; page?: number; page_size?: number } = {},
  ) {
    return this.request<OrderRefundPage>('/api/v1/admin/refunds', { query: params });
  }

  reviewAdminRefund(refundId: string, body: ReviewRefundRequest) {
    return this.request<OrderRefund>(`/api/v1/admin/refunds/${refundId}/review`, {
      method: 'POST',
      body,
    });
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
      auth: !!this.hooks.getSession(),
      query: params,
    });
  }

  getResource(id: string) {
    return this.request<ResourceDetail>(`/api/v1/resources/${id}`, {
      auth: !!this.hooks.getSession(),
    });
  }

  getManagedResource(id: string) {
    return this.request<ManagedResource>(`/api/v1/resources/${id}`);
  }

  listMerchantResources(
    params: { status?: ResourceStatus; page?: number; page_size?: number } = {},
  ) {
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
    return this.request<ManagedResource>(
      `/api/v1/resources/${id}/${onShelf ? 'on-shelf' : 'off-shelf'}`,
      { method: 'POST' },
    );
  }

  listResourcesForReview(
    params: { status?: ResourceStatus; page?: number; page_size?: number } = {},
  ) {
    return this.request<ManagedResourcePage>('/api/v1/resources/review-queue', { query: params });
  }

  reviewResource(id: string, body: ReviewResourceRequest) {
    return this.request<ManagedResource>(`/api/v1/resources/${id}/review`, {
      method: 'POST',
      body,
    });
  }

  claimFreeResource(id: string) {
    return this.request<ResourceEntitlement>(`/api/v1/resources/${id}/claim`, { method: 'POST' });
  }

  purchaseResource(id: string, idempotencyKey: string) {
    return this.request<Order>(`/api/v1/resources/${id}/purchase`, {
      method: 'POST',
      idempotencyKey,
    });
  }

  listResourceEntitlements(params: { page?: number; page_size?: number } = {}) {
    return this.request<ResourceEntitlementPage>('/api/v1/resources/entitlements', {
      query: params,
    });
  }

  createResourceDownloadTicket(id: string) {
    return this.request<ResourceDownloadTicket>(`/api/v1/resources/${id}/download-ticket`, {
      method: 'POST',
    });
  }

  /** 上传原始 File，不读取成字符串；浏览器原生 XHR 提供上传进度。 */
  async uploadResource(
    id: string,
    file: File | NativeFile,
    onProgress?: (percent: number) => void,
  ): Promise<ManagedResource> {
    const session = this.hooks.getSession();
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
            if (totalBytes > 0) onProgress?.(Math.round((bytesSent * 100) / totalBytes));
          },
        });
        const result = await task.uploadAsync();
        return new Response(result.body, { status: result.status });
      }
      const form = new FormData();
      form.append('file', file, file.name);
      const url = this.buildUrl(`/api/v1/resources/${id}/upload`);
      if (typeof XMLHttpRequest === 'undefined') {
        const response = await fetch(url, {
          method: 'POST',
          headers: { Authorization: `Bearer ${token}`, Accept: 'application/json' },
          body: form,
        });
        const text = await response.text();
        return new Response(text, { status: response.status });
      }
      return new Promise<Response>((resolve, reject) => {
        const xhr = new XMLHttpRequest();
        xhr.open('POST', url);
        xhr.timeout =
          Number.isFinite(RESOURCE_TRANSFER_TIMEOUT_MS) && RESOURCE_TRANSFER_TIMEOUT_MS > 0
            ? RESOURCE_TRANSFER_TIMEOUT_MS
            : 10 * 60 * 1000;
        xhr.setRequestHeader('Authorization', `Bearer ${token}`);
        xhr.setRequestHeader('Accept', 'application/json');
        xhr.upload.onprogress = (event) => {
          if (event.lengthComputable) onProgress?.(Math.round((event.loaded * 100) / event.total));
        };
        xhr.onload = () => resolve(new Response(xhr.responseText, { status: xhr.status }));
        xhr.onerror = () => reject(new Error('上传网络中断，请检查连接后重试'));
        xhr.ontimeout = () => reject(new Error('上传超时，请检查文件大小与网络'));
        xhr.send(form);
      });
    };
    let response = await send(session.accessToken);
    if (response.status === 401) {
      const refreshed = await this.refreshAfter401(session.accessToken);
      response = await send(refreshed.accessToken);
    }
    const payload = safeJson(await response.text());
    if (!response.ok) throw new ApiError(response.status, (payload ?? {}) as Partial<Problem>);
    onProgress?.(100);
    return payload as ManagedResource;
  }

  async downloadResourceWithTicket(
    ticket: ResourceDownloadTicket,
    filename: string,
  ): Promise<void> {
    const url = this.resourceDownloadUrl(ticket);
    const safeFilename =
      [...filename]
        .map((ch) => {
          const code = ch.charCodeAt(0);
          return ch === '\\' || ch === '/' || code <= 0x1f ? '_' : ch;
        })
        .join('')
        .slice(0, 200) || 'resource.bin';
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
      throw new ApiError(
        response.status,
        (safeJson(await response.text()) ?? {}) as Partial<Problem>,
      );
    }
    return response;
  }

  /** 只接受服务器返回的同源静态下载路径；票据保留在 header，不进入 URL。 */
  resourceDownloadUrl(ticket: ResourceDownloadTicket): string {
    const url = new URL(ticket.url, this.baseUrl);
    if (
      url.origin !== new URL(this.baseUrl).origin ||
      url.pathname !== '/api/v1/resources/download' ||
      url.search ||
      url.hash
    ) {
      throw new Error('下载地址无效');
    }
    return url.toString();
  }

  // ---------------------------------------------------------------- 内部
  private buildUrl(path: string, query?: RequestInit_['query']): string {
    const url = new URL(`${this.baseUrl}${path}`);
    for (const [key, value] of Object.entries(query ?? {})) {
      if (value === undefined || value === null || value === '') continue;
      if (Array.isArray(value)) {
        if (value.length === 0) continue;
        // 契约里数组参数是 style: form, explode: false —— 必须逗号拼接，不能重复同名 key。
        url.searchParams.set(key, value.map(String).join(','));
      } else {
        url.searchParams.set(key, String(value));
      }
    }
    return url.toString();
  }

  /**
   * 收到 401 后取得一个可用于重试的会话：
   *  - 别的请求可能已经完成刷新并更新了会话，直接用它的新 token 重试，别再轮换一次
   *    （refresh token 单次有效，重复使用会被判重放）；
   *  - 否则尝试刷新；失败则清空会话并抛 401。
   * raw GET 与上传两条链路共用，避免两处各自演化出不同的刷新语义。
   */
  private async refreshAfter401(staleAccessToken: string | null): Promise<SessionTokens> {
    const latest = this.hooks.getSession();
    if (!latest) {
      this.hooks.onSessionChanged?.(null);
      throw new ApiError(401, { title: '登录已过期' });
    }
    if (staleAccessToken !== null && latest.accessToken !== staleAccessToken) {
      return latest;
    }
    const refreshed = await this.hooks.refresh();
    if (!refreshed) {
      this.hooks.onSessionChanged?.(null);
      throw new ApiError(401, { title: '登录已过期' });
    }
    return refreshed;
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

    // access token 过期 → 刷新一次再重试。
    if (res.status === 401 && auth && retryOn401) {
      const refreshed = await this.refreshAfter401(session?.accessToken ?? null);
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
