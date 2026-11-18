#!/usr/bin/env node
// 模块化冒烟：对**活服务器**跑一遍模块开关的完整生命周期。
//
// 与 go test 的分工：那些测试跑在进程内，用的是假 loader 与假模块；
// 本脚本验的是"真实 HTTP 栈 + 真实数据库 + 真实中间件链"下，
// 运营点一下开关，前端看到的东西是否真的跟着变。
//
// 具体验七件事，每一件都对应一个只有端到端才暴露得出来的失败：
//   1. 公开清单匿名可读（前端决定渲染哪些入口，不能等登录）
//   2. 管理面三种角色各自的结果（403/403/200）
//   3. moduleGate 真的挂在链上：模块关闭时打它的前缀，拿到的是
//      **problem+json** 的 404；模块开启后同一个 URL 变成 chi 的裸 404。
//      两种 404 的 body 形状不同 —— 这是"门禁生效"与"门禁没生效"的判别信号。
//   4. 开启模块后，公开清单立刻多出它（pub/sub + reload 的落点）
//   5. 分域规则真的能压过全局：给某个用户单独放行/拦截
//   6. 灰度百分比只作用于 user scope，不波及商户
//   7. 子特性开关能改能读
//
// ★ 这个脚本会**写**目标环境的模块状态。跑完会自动还原（见 finally），
//   但中途 kill -9 会留下"community 处于启用态"。所以只对本地环境跑。
//
// 零依赖：只用 Node 22 自带的 fetch。
//
// 用法：
//   node scripts/module-smoke.mjs
//   SMOKE_BASE=http://localhost:8080 node scripts/module-smoke.mjs
//
// 退出码：0 = 全部通过；1 = 有 FAIL；2 = 环境/防呆拦截，未跑。

const BASE = (process.env.SMOKE_BASE || 'http://localhost:8080').replace(/\/+$/, '');
const ADMIN = {
  phone: process.env.SMOKE_ADMIN_PHONE || '13700000000',
  password: process.env.SMOKE_ADMIN_PASSWORD || 'admin123',
};
const MERCHANT = {
  phone: process.env.SMOKE_MERCHANT_PHONE || '13800000000',
  password: process.env.SMOKE_MERCHANT_PASSWORD || 'merchant123',
};

// ---------------------------------------------------------------- 生产防呆
//
// 与 security-probe.mjs 同一套理由：这个脚本会改模块开关。指向生产就是一次
// 真实的运营变更。默认只允许本机。
{
  const host = new URL(BASE).hostname;
  const isLoopback =
    host === 'localhost' || host === '127.0.0.1' || host === '::1' || host === '[::1]';
  if (!isLoopback && process.env.SMOKE_ALLOW_REMOTE !== '1') {
    console.error(`拒绝把冒烟指向非本机目标 ${BASE}。确认要对远程环境跑：SMOKE_ALLOW_REMOTE=1`);
    process.exit(2);
  }
}

const results = [];
function record(name, ok, detail) {
  results.push({ name, ok, detail });
  console.log(`  [${ok ? 'PASS' : 'FAIL'}] ${name}${detail ? ` — ${detail}` : ''}`);
}

async function api(path, { method = 'GET', token, body } = {}) {
  const headers = { Accept: 'application/json' };
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (token) headers.Authorization = `Bearer ${token}`;
  const res = await fetch(`${BASE}${path}`, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await res.text();
  let json = null;
  try {
    json = text ? JSON.parse(text) : null;
  } catch {
    // 非 JSON 响应（chi 的裸 404 就是纯文本）—— 保留原文供断言形状
  }
  return { status: res.status, json, text, contentType: res.headers.get('content-type') ?? '' };
}

async function login(phone, password, kind) {
  const res = await api(`/api/v1/auth/${kind}/login`, {
    method: 'POST',
    body: { phone, password },
  });
  if (res.status !== 200) {
    throw new Error(`${kind} 登录失败：${res.status} ${res.text.slice(0, 200)}`);
  }
  return res.json.access_token;
}

// ---------------------------------------------------------------- 主体

async function main() {
  console.log(`模块化冒烟 → ${BASE}\n`);

  const adminToken = await login(ADMIN.phone, ADMIN.password, 'admin');
  const merchantToken = await login(MERCHANT.phone, MERCHANT.password, 'merchant');
  // 用户走 mock 微信：任意 code 都会派生一个稳定的测试用户。
  const userRes = await api('/api/v1/auth/wechat/login', {
    method: 'POST',
    body: { code: `smoke-${Date.now()}` },
  });
  if (userRes.status !== 200) throw new Error(`用户登录失败：${userRes.status}`);
  const userToken = userRes.json.access_token;
  const userId = userRes.json.user.id;

  // 记录初始状态，finally 里还原
  const before = await api('/api/v1/admin/modules', { token: adminToken });
  const initial = new Map(before.json.items.map((m) => [m.key, m]));

  try {
    // ---- 1. 公开清单匿名可读 ----
    {
      const res = await api('/api/v1/modules');
      const ok = res.status === 200 && Array.isArray(res.json?.items);
      record('公开模块清单匿名可读', ok, `status=${res.status} items=${res.json?.items?.length ?? 'n/a'}`);
    }

    // ---- 2. 管理面的角色隔离 ----
    {
      const asAdmin = await api('/api/v1/admin/modules', { token: adminToken });
      const asUser = await api('/api/v1/admin/modules', { token: userToken });
      const asMerchant = await api('/api/v1/admin/modules', { token: merchantToken });
      const anon = await api('/api/v1/admin/modules');
      record(
        '管理面只放行 admin',
        asAdmin.status === 200 && asUser.status === 403 && asMerchant.status === 403 && anon.status === 401,
        `admin=${asAdmin.status} user=${asUser.status} merchant=${asMerchant.status} anon=${anon.status}`,
      );
    }

    // ---- 3. moduleGate 真的在链上（关闭态）----
    //
    // 判别信号是 body 形状而不是状态码：关闭时是 WriteProblem 出的
    // problem+json（带 type/title/status）；开启后同一 URL 落到 chi，
    // 而社区模块还没有注册任何路由，于是是纯文本 "404 page not found"。
    // 只看状态码的话两种情形都是 404，这条断言会恒真。
    //
    // ★ 必须带 token：模块前缀在策略表里登记的是 levelAnyRole 而非 levelPublic
    //   （可见性判定要主体），匿名请求会被 authGate 先回 401 —— 那样 moduleGate
    //   根本轮不到执行，这条断言就变成在验 authGate 了。
    //   2026-10-18 实测踩到：这里原本用匿名，两条断言都报 401。
    {
      const closed = await api('/api/v1/community/posts', { token: userToken });
      const isProblemJson =
        closed.status === 404 && closed.contentType.includes('application/json') && closed.json?.status === 404;
      record(
        '模块关闭时打它的前缀得到 problem+json 404',
        isProblemJson,
        `status=${closed.status} ct=${closed.contentType} body=${closed.text.slice(0, 80)}`,
      );
    }

    // ---- 4. 开启模块 ----
    {
      const res = await api('/api/v1/admin/modules/community', {
        method: 'PUT',
        token: adminToken,
        body: { status: 'ENABLED' },
      });
      record('启用 community', res.status === 200 && res.json?.status === 'ENABLED', `status=${res.status}`);

      // 公开清单必须立刻多出它。这一条同时验了 service 层的 Reload ——
      // 只写库不重载的话，本次进程内的请求读到的还是旧快照。
      const list = await api('/api/v1/modules');
      const found = list.json?.items?.find((m) => m.key === 'community');
      record(
        '启用后公开清单立刻包含 community',
        !!found && found.status === 'ENABLED',
        found ? `status=${found.status}` : '清单里没有它',
      );

      // 同一个 URL，现在应该变成 chi 的裸 404（路由不存在），
      // 形状与上面的 problem+json 不同。带 token，原因同上。
      const opened = await api('/api/v1/community/posts', { token: userToken });
      const isChi404 = opened.status === 404 && !opened.contentType.includes('application/json');
      record(
        '模块开启后同一 URL 的形状变成 chi 裸 404',
        isChi404,
        `ct=${opened.contentType} body=${opened.text.slice(0, 60)}`,
      );
    }

    // ---- 5. 分域规则压过全局 ----
    {
      // 先给这个用户单独放行一个**未启用**的模块（video）。
      const allow = await api('/api/v1/admin/modules/video/rules', {
        method: 'PUT',
        token: adminToken,
        body: { rules: [{ scope: 'user', subject: userId, state: 'ENABLED', note: '冒烟放行' }] },
      });
      record('给用户单独放行 video', allow.status === 200, `status=${allow.status}`);

      const asUser = await api('/api/v1/modules', { token: userToken });
      const video = asUser.json?.items?.find((m) => m.key === 'video');
      record('白名单用户看到 video', !!video, video ? `status=${video.status}` : '没看到');

      const asAnon = await api('/api/v1/modules');
      const anonVideo = asAnon.json?.items?.find((m) => m.key === 'video');
      record('匿名看不到 video（规则只作用于那一个用户）', !anonVideo, anonVideo ? '匿名也看到了' : '符合预期');

      // 反方向：把已全量启用的 community 对这个用户关掉。
      const deny = await api('/api/v1/admin/modules/community/rules', {
        method: 'PUT',
        token: adminToken,
        body: { rules: [{ scope: 'user', subject: userId, state: 'DISABLED', note: '冒烟拦截' }] },
      });
      const afterDeny = await api('/api/v1/modules', { token: userToken });
      const community = afterDeny.json?.items?.find((m) => m.key === 'community');
      record(
        '黑名单压过全局启用',
        deny.status === 200 && !community,
        community ? '用户仍看到 community' : '已被拦截',
      );
    }

    // ---- 6. 灰度不波及商户 ----
    {
      await api('/api/v1/admin/modules/video', {
        method: 'PUT',
        token: adminToken,
        body: { status: 'DISABLED', rollout_pct: 100 },
      });
      const asMerchant = await api('/api/v1/modules', { token: merchantToken });
      const video = asMerchant.json?.items?.find((m) => m.key === 'video');
      record('rollout=100% 不放行商户', !video, video ? '商户看到了' : '符合预期');
    }

    // ---- 7. 子特性开关 ----
    {
      const res = await api('/api/v1/admin/modules/community', {
        method: 'PUT',
        token: adminToken,
        body: { features: [{ key: 'comment', enabled: false }] },
      });
      const comment = res.json?.features?.find((f) => f.key === 'comment');
      record('关掉 community 的 comment 子特性', res.status === 200 && comment?.enabled === false,
        `enabled=${comment?.enabled}`);
    }
  } finally {
    // ---- 还原 ----
    // 不管中途有没有失败，都把模块状态放回初始值。留着启用态会让下一个
    // 跑测试的人看到一个"社区模块居然开着"的环境，而那种污染极难定位。
    console.log('\n还原初始状态…');
    for (const [key, m] of initial) {
      await api(`/api/v1/admin/modules/${key}`, {
        method: 'PUT',
        token: adminToken,
        body: { status: m.status, rollout_pct: m.rollout_pct },
      });
      await api(`/api/v1/admin/modules/${key}/rules`, {
        method: 'PUT',
        token: adminToken,
        body: { rules: [] },
      });
    }
    // 子特性也放回种子值：comment/like/review_required 默认全开。
    await api('/api/v1/admin/modules/community', {
      method: 'PUT',
      token: adminToken,
      body: {
        features: [
          { key: 'review_required', enabled: true },
          { key: 'comment', enabled: true },
          { key: 'like', enabled: true },
        ],
      },
    });
    await api('/api/v1/admin/modules/video', {
      method: 'PUT',
      token: adminToken,
      body: {
        features: [
          { key: 'autoplay', enabled: true },
          { key: 'danmaku', enabled: false },
          { key: 'comment', enabled: true },
        ],
      },
    });
    const after = await api('/api/v1/admin/modules', { token: adminToken });
    const drifted = after.json.items.filter((m) => {
      const init = initial.get(m.key);
      return !init || m.status !== init.status || m.rollout_pct !== init.rollout_pct;
    });
    record('还原后模块状态与初始一致', drifted.length === 0,
      drifted.length ? `未还原：${drifted.map((m) => m.key).join(', ')}` : '已还原');
  }

  const failed = results.filter((r) => !r.ok);
  const passed = results.length - failed.length;
  console.log(`\n=== ${passed}/${results.length} 通过 ===`);
  if (failed.length > 0) {
    console.log('失败项：');
    for (const f of failed) console.log(`  - ${f.name}${f.detail ? `（${f.detail}）` : ''}`);
    process.exit(1);
  }
}

main().catch((e) => {
  console.error(`冒烟异常终止：${e instanceof Error ? e.message : e}`);
  process.exit(1);
});
