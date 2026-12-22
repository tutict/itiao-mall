// 确保当前 VU 用户有一条收货地址（P0-7：实物订单必须有收货地址）。
//
// 结果按"VU 运行时 + token"缓存：每个 VU 只在第一次下单前多发一次
// GET（地址簿为空时再 POST 一条），之后的下单迭代直接复用 address_id。
// 同一个用户可能被多个 VU 共用（oversell 里 hot_vu${__VU % 50}）——
// 并发新增由后端按用户行锁串行化，这里只需处理"建满了 20 条返回 409"的兜底：
// 重新拉一次列表取已有地址。
import { http, jsonHeaders } from './auth.js';
import { BASE_URL } from './data.js';

let cachedToken = null;
let cachedAddressId = null;

function listAddresses(token) {
  const res = http.get(`${BASE_URL}/api/v1/addresses`, {
    headers: { Authorization: `Bearer ${token}` },
    tags: { name: 'list_addresses' },
  });
  if (res.status !== 200) {
    throw new Error(`查询收货地址失败 status=${res.status} body=${res.body}`);
  }
  return res.json('items') || [];
}

function pick(items) {
  return items.find((a) => a.is_default) || items[0] || null;
}

export function ensureAddress(token) {
  if (cachedToken === token && cachedAddressId) return cachedAddressId;

  let addr = pick(listAddresses(token));
  if (!addr) {
    const res = http.post(
      `${BASE_URL}/api/v1/addresses`,
      JSON.stringify({
        recipient_name: '压测收货人',
        phone: '13800138000',
        region: '上海市浦东新区',
        detail: '压测路 1 号',
        is_default: true,
      }),
      { ...jsonHeaders(token), tags: { name: 'create_address' } },
    );
    // 并发建默认地址在行锁下串行；建满 20 条回 409 时回退到读取已有地址。
    if (res.status === 201) {
      addr = res.json();
    } else {
      addr = pick(listAddresses(token));
    }
  }
  if (!addr) {
    throw new Error('无法准备收货地址：地址簿为空且新增失败');
  }
  cachedToken = token;
  cachedAddressId = addr.id;
  return addr.id;
}
