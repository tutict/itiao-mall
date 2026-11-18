import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ApiClient, ApiError } from './client.ts';

const session = { accessToken: 'access', refreshToken: 'refresh', expiresAt: '2030-01-01', user: { id: 'user', role: 'USER' } };

test('public resource browse carries a logged-in identity for module rollout', async (t) => {
  const calls = [];
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    calls.push({ url, options });
    return Response.json({ items: [], total: 0, page: 1, page_size: 20 });
  });
  const api = new ApiClient({ baseUrl: 'http://localhost:8080', hooks: { getSession: () => session, refresh: async () => null } });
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
  const api = new ApiClient({ baseUrl: 'http://localhost:8080', hooks: { getSession: () => session, refresh: async () => null } });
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
  const api = new ApiClient({ baseUrl: 'http://localhost:8080', hooks: { getSession: () => session, refresh: async () => null } });
  assert.equal((await api.uploadResource('resource', new File(['pdf'], 'guide.pdf'))).status, 'SCANNING');
});

test('anonymous download ticket fails before making a request', async (t) => {
  const fetch = t.mock.method(globalThis, 'fetch', () => { throw new Error('must not send'); });
  const api = new ApiClient({ baseUrl: 'http://localhost:8080', hooks: { getSession: () => null, refresh: async () => null } });
  await assert.rejects(() => api.createResourceDownloadTicket('resource'), (e) => e instanceof ApiError && e.status === 401);
  assert.equal(fetch.mock.callCount(), 0);
});

test('redeems one-time download tickets through a static URL and request header', async (t) => {
  let actual;
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    actual = { url, options };
    return new Response('package bytes', { status: 200 });
  });
  const api = new ApiClient({ baseUrl: 'http://localhost:8080', hooks: { getSession: () => null, refresh: async () => null } });
  const response = await api.redeemResourceDownload({ ticket: 'one-time-secret', url: '/api/v1/resources/download', expires_at: '2030-01-01' });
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
  const anchor = { href: '', download: '', rel: '', click() { this.clicked = true; } };
  globalThis.document = { createElement: () => anchor };
  URL.createObjectURL = () => 'blob:test';
  URL.revokeObjectURL = () => {};
  globalThis.setTimeout = (callback) => { callback(); return 0; };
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
  const api = new ApiClient({ baseUrl: 'http://localhost:8080', hooks: { getSession: () => session, refresh: async () => null } });
  await api.downloadResourceWithTicket({ ticket: 'one-time-secret', url: '/api/v1/resources/download', expires_at: '2030-01-01' }, 'guide.zip');
  assert.equal(new URL(actual.url).pathname, '/api/v1/resources/download');
  assert.equal(String(actual.url).includes('one-time-secret'), false);
  assert.equal(actual.options.headers['X-Download-Ticket'], 'one-time-secret');
  assert.equal(anchor.download, 'guide.zip');
  assert.equal(anchor.clicked, true);
});
