import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ApiClient, ApiError } from './client.ts';

const session = {
  accessToken: 'access',
  refreshToken: 'refresh',
  expiresAt: '2030-01-01',
  user: { id: 'user', role: 'USER' },
};

test('public resource browse carries a logged-in identity for module rollout', async (t) => {
  const calls = [];
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    calls.push({ url, options });
    return Response.json({ items: [], total: 0, page: 1, page_size: 20 });
  });
  const api = new ApiClient({
    baseUrl: 'http://localhost:8080',
    hooks: { getSession: () => session, refresh: async () => null },
  });
  await api.listResources({ q: 'a b' });
  assert.equal(new URL(calls[0].url).searchParams.get('q'), 'a b');
  assert.equal(calls[0].options.headers.Authorization, 'Bearer access');
});

test('resource purchase uses its own route and stable idempotency key', async (t) => {
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    assert.equal(new URL(url).pathname, '/api/v1/resources/resource/purchase');
    assert.equal(options.headers['Idempotency-Key'], 'retry-key');
    assert.equal(options.method, 'POST');
    return Response.json({ id: 'order' });
  });
  const api = new ApiClient({
    baseUrl: 'http://localhost:8080',
    hooks: { getSession: () => session, refresh: async () => null },
  });
  assert.equal((await api.purchaseResource('resource', 'retry-key')).id, 'order');
});

test('resource upload sends multipart without setting a JSON content type', async (t) => {
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    assert.equal(new URL(url).pathname, '/api/v1/resources/resource/upload');
    assert.ok(options.body instanceof FormData);
    assert.equal(options.body.get('file').name, 'guide.pdf');
    assert.equal(options.headers['Content-Type'], undefined);
    assert.equal(options.headers.Authorization, 'Bearer access');
    return Response.json({ status: 'SCANNING' }, { status: 202 });
  });
  const api = new ApiClient({
    baseUrl: 'http://localhost:8080',
    hooks: { getSession: () => session, refresh: async () => null },
  });
  assert.equal(
    (await api.uploadResource('resource', new File(['pdf'], 'guide.pdf'))).status,
    'SCANNING',
  );
});

test('anonymous download ticket fails before making a request', async (t) => {
  const fetch = t.mock.method(globalThis, 'fetch', () => {
    throw new Error('must not send');
  });
  const api = new ApiClient({
    baseUrl: 'http://localhost:8080',
    hooks: { getSession: () => null, refresh: async () => null },
  });
  await assert.rejects(
    () => api.createResourceDownloadTicket('resource'),
    (e) => e instanceof ApiError && e.status === 401,
  );
  assert.equal(fetch.mock.callCount(), 0);
});

test('redeems one-time download tickets through a static URL and request header', async (t) => {
  let actual;
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    actual = { url, options };
    return new Response('package bytes', { status: 200 });
  });
  const api = new ApiClient({
    baseUrl: 'http://localhost:8080',
    hooks: { getSession: () => null, refresh: async () => null },
  });
  const response = await api.redeemResourceDownload({
    ticket: 'one-time-secret',
    url: '/api/v1/resources/download',
    expires_at: '2030-01-01',
  });
  assert.equal(response.status, 200);
  assert.equal(new URL(actual.url).pathname, '/api/v1/resources/download');
  assert.equal(new URL(actual.url).search, '');
  assert.equal(actual.options.headers['X-Download-Ticket'], 'one-time-secret');
  assert.equal(String(actual.url).includes('one-time-secret'), false);
});

test('browser download saves the response without putting the one-time ticket in the URL', async (t) => {
  let actual;
  const originalDocument = globalThis.document;
  const originalCreateObjectURL = URL.createObjectURL;
  const originalRevokeObjectURL = URL.revokeObjectURL;
  const originalSetTimeout = globalThis.setTimeout;
  const anchor = {
    href: '',
    download: '',
    rel: '',
    click() {
      this.clicked = true;
    },
  };
  globalThis.document = { createElement: () => anchor };
  URL.createObjectURL = () => 'blob:test';
  URL.revokeObjectURL = () => {};
  globalThis.setTimeout = (callback) => {
    callback();
    return 0;
  };
  t.after(() => {
    globalThis.document = originalDocument;
    URL.createObjectURL = originalCreateObjectURL;
    URL.revokeObjectURL = originalRevokeObjectURL;
    globalThis.setTimeout = originalSetTimeout;
  });
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    actual = { url, options };
    return new Response('package bytes', { status: 200 });
  });
  const api = new ApiClient({
    baseUrl: 'http://localhost:8080',
    hooks: { getSession: () => session, refresh: async () => null },
  });
  await api.downloadResourceWithTicket(
    { ticket: 'one-time-secret', url: '/api/v1/resources/download', expires_at: '2030-01-01' },
    'guide.zip',
  );
  assert.equal(new URL(actual.url).pathname, '/api/v1/resources/download');
  assert.equal(String(actual.url).includes('one-time-secret'), false);
  assert.equal(actual.options.headers['X-Download-Ticket'], 'one-time-secret');
  assert.equal(anchor.download, 'guide.zip');
  assert.equal(anchor.clicked, true);
});

test('address book calls and checkout pass address_id', async (t) => {
  const calls = [];
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    calls.push({
      path: new URL(url).pathname,
      method: options.method,
      body: options.body ? JSON.parse(options.body) : undefined,
      idem: options.headers['Idempotency-Key'],
    });
    if (options.method === 'DELETE') return new Response(null, { status: 204 });
    if (options.method === 'GET')
      return Response.json({ items: [{ id: 'addr-1', is_default: true }] });
    return Response.json({ id: 'addr-1' }, { status: 201 });
  });
  const api = new ApiClient({
    baseUrl: 'http://localhost:8080',
    hooks: { getSession: () => session, refresh: async () => null },
  });
  await api.listAddresses();
  await api.createAddress({
    recipient_name: '张三',
    phone: '13800138000',
    region: '上海市',
    detail: '某路 1 号',
    is_default: true,
  });
  await api.updateAddress('addr-1', {
    recipient_name: '李四',
    phone: '13900139000',
    detail: '某路 2 号',
  });
  await api.setDefaultAddress('addr-1');
  await api.deleteAddress('addr-1');
  await api.createOrder([{ sku_id: 'sku-1', qty: 1 }], 'idem-1', 'addr-1');
  assert.deepEqual(
    calls.map((c) => `${c.method} ${c.path}`),
    [
      'GET /api/v1/addresses',
      'POST /api/v1/addresses',
      'PUT /api/v1/addresses/addr-1',
      'POST /api/v1/addresses/addr-1/default',
      'DELETE /api/v1/addresses/addr-1',
      'POST /api/v1/orders',
    ],
  );
  assert.equal(calls[1].body.is_default, true);
  assert.equal(calls[2].body.region, undefined);
  assert.equal(calls.at(-1).body.address_id, 'addr-1');
  assert.equal(calls.at(-1).idem, 'idem-1');
});

test('product browse carries a logged-in token for is_favorited, reviews stay public', async (t) => {
  const calls = [];
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    calls.push({
      path: new URL(url).pathname,
      query: new URL(url).search,
      headers: options.headers,
    });
    return Response.json({ items: [], total: 0, page: 1, page_size: 20 });
  });
  const authed = new ApiClient({
    baseUrl: 'http://localhost:8080',
    hooks: { getSession: () => session, refresh: async () => null },
  });
  await authed.listProducts({ page: 2 });
  await authed.getProduct('p-1');
  await authed.listProductReviews('p-1', { page_size: 5 });

  const anon = new ApiClient({
    baseUrl: 'http://localhost:8080',
    hooks: { getSession: () => null, refresh: async () => null },
  });
  await anon.listProducts();

  assert.deepEqual(
    calls.map((c) => `${c.path}${c.query}`),
    [
      '/api/v1/products?page=2',
      '/api/v1/products/p-1',
      '/api/v1/products/p-1/reviews?page_size=5',
      '/api/v1/products',
    ],
  );
  assert.equal(calls[0].headers.Authorization, 'Bearer access');
  assert.equal(calls[1].headers.Authorization, 'Bearer access');
  // 公开评价列表刻意不带 token（匿名可读，输不输出身份都一样）。
  assert.equal(calls[2].headers.Authorization, undefined);
  assert.equal(calls[3].headers.Authorization, undefined);
});

test('reviews and favorites call the P0-7 endpoints with the right methods', async (t) => {
  const calls = [];
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    calls.push({
      path: new URL(url).pathname,
      method: options.method ?? 'GET',
      body: options.body ? JSON.parse(options.body) : undefined,
      auth: options.headers.Authorization,
    });
    return Response.json({ ok: true });
  });
  const api = new ApiClient({
    baseUrl: 'http://localhost:8080',
    hooks: { getSession: () => session, refresh: async () => null },
  });
  await api.createOrderReview('o-1', { order_item_id: 'oi-1', rating: 5, content: '很好' });
  await api.listFavorites({ page_size: 10 });
  await api.addFavorite('p-1');
  await api.removeFavorite('p-1');

  assert.deepEqual(
    calls.map((c) => `${c.method} ${c.path}`),
    [
      'POST /api/v1/orders/o-1/reviews',
      'GET /api/v1/favorites',
      'PUT /api/v1/favorites/p-1',
      'DELETE /api/v1/favorites/p-1',
    ],
  );
  assert.deepEqual(calls[0].body, { order_item_id: 'oi-1', rating: 5, content: '很好' });
  assert.ok(calls.every((c) => c.auth === 'Bearer access'));
});

test('401 refreshes once and retries with the new access token', async (t) => {
  let current = { ...session, accessToken: 'expired' };
  let refreshCalls = 0;
  const sent = [];
  t.mock.method(globalThis, 'fetch', async (_url, options) => {
    sent.push(options.headers.Authorization);
    if (sent.length === 1) return Response.json({ title: '登录已过期' }, { status: 401 });
    return Response.json({ ok: true });
  });
  const api = new ApiClient({
    baseUrl: 'http://localhost:8080',
    hooks: {
      getSession: () => current,
      refresh: async () => {
        refreshCalls += 1;
        current = { ...current, accessToken: 'fresh' };
        return current;
      },
    },
  });
  assert.deepEqual(await api.me(), { ok: true });
  assert.equal(refreshCalls, 1);
  assert.deepEqual(sent, ['Bearer expired', 'Bearer fresh']);
});

// 另一个并行请求已经刷新完成并写入新会话时，本请求不应再轮换一次 refresh token
// （它是一次性凭证，再刷会被后端当成重放）。
test('401 reuses a token refreshed by another request instead of rotating again', async (t) => {
  let current = { ...session, accessToken: 'expired' };
  let refreshCalls = 0;
  const sent = [];
  t.mock.method(globalThis, 'fetch', async (_url, options) => {
    sent.push(options.headers.Authorization);
    if (sent.length === 1) {
      current = { ...current, accessToken: 'fresh-by-other-request' };
      return Response.json({ title: '登录已过期' }, { status: 401 });
    }
    return Response.json({ ok: true });
  });
  const api = new ApiClient({
    baseUrl: 'http://localhost:8080',
    hooks: {
      getSession: () => current,
      refresh: async () => {
        refreshCalls += 1;
        throw new Error('must not refresh again');
      },
    },
  });
  assert.deepEqual(await api.me(), { ok: true });
  assert.equal(refreshCalls, 0);
  assert.deepEqual(sent, ['Bearer expired', 'Bearer fresh-by-other-request']);
});

test('401 clears the session when refresh fails', async (t) => {
  let cleared = false;
  t.mock.method(globalThis, 'fetch', async () =>
    Response.json({ title: '登录已过期' }, { status: 401 }),
  );
  const api = new ApiClient({
    baseUrl: 'http://localhost:8080',
    hooks: {
      getSession: () => session,
      refresh: async () => null,
      onSessionChanged: (value) => {
        if (value === null) cleared = true;
      },
    },
  });
  await assert.rejects(
    () => api.me(),
    (e) => e instanceof ApiError && e.status === 401 && e.title === '登录已过期',
  );
  assert.equal(cleared, true);
});

test('upload 401 retries with a token refreshed by another request without rotating twice', async (t) => {
  let current = { ...session, accessToken: 'expired' };
  let refreshCalls = 0;
  const sent = [];
  t.mock.method(globalThis, 'fetch', async (_url, options) => {
    sent.push(options.headers.Authorization);
    if (sent.length === 1) {
      current = { ...current, accessToken: 'fresh-by-other-request' };
      return Response.json({ title: '登录已过期' }, { status: 401 });
    }
    return Response.json({ id: 'resource', status: 'SCANNING' }, { status: 202 });
  });
  const api = new ApiClient({
    baseUrl: 'http://localhost:8080',
    hooks: {
      getSession: () => current,
      refresh: async () => {
        refreshCalls += 1;
        throw new Error('must not refresh again');
      },
    },
  });
  const result = await api.uploadResource('resource', new File(['pdf'], 'guide.pdf'));
  assert.equal(result.status, 'SCANNING');
  assert.equal(refreshCalls, 0);
  assert.deepEqual(sent, ['Bearer expired', 'Bearer fresh-by-other-request']);
});

test('refund lists send multiple statuses as one comma-separated query value', async (t) => {
  const urls = [];
  t.mock.method(globalThis, 'fetch', async (url) => {
    urls.push(new URL(url));
    return Response.json({ items: [], total: 0, page: 1, page_size: 50 });
  });
  const api = new ApiClient({
    baseUrl: 'http://localhost:8080',
    hooks: { getSession: () => session, refresh: async () => null },
  });
  await api.listMerchantRefunds({
    status: ['SUCCEEDED', 'REJECTED', 'FAILED'],
    page: 1,
    page_size: 50,
  });
  await api.listAdminRefunds({ status: ['PROCESSING'], page: 1, page_size: 50 });
  await api.listAdminRefunds({ status: undefined, page: 1, page_size: 50 });

  assert.equal(urls[0].pathname, '/api/v1/merchant/refunds');
  // 契约是 form + explode: false：只能出现一个 status key，值用逗号拼接。
  assert.deepEqual(urls[0].searchParams.getAll('status'), ['SUCCEEDED,REJECTED,FAILED']);
  assert.equal(urls[1].searchParams.get('status'), 'PROCESSING');
  assert.equal(urls[2].searchParams.has('status'), false);
});
