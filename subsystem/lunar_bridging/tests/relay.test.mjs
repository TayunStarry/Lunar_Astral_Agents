import { test, describe, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import net from 'node:net';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import crypto from 'node:crypto';
import { fileURLToPath } from 'node:url';
import { setTimeout as delay } from 'node:timers/promises';

const ROOT = path.dirname(path.dirname(fileURLToPath(import.meta.url)));
const SERVER = path.join(ROOT, 'server.js');
const TOKEN = 'test-relay-token';

function freePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.on('error', reject);
    srv.listen(0, '127.0.0.1', () => {
      const { port } = srv.address();
      srv.close(() => resolve(port));
    });
  });
}

async function waitUntil(fn, timeout = 5000, step = 40) {
  const started = Date.now();
  for (;;) {
    try {
      const ok = await fn();
      if (ok) return ok;
    } catch {}
    if (Date.now() - started > timeout) throw new Error('waitUntil timeout');
    await delay(step);
  }
}

async function startRelay(extraEnv = {}) {
  const port = await freePort();
  const env = {
    ...process.env,
    PORT: String(port),
    HOST: '127.0.0.1',
    RELAY_ADMIN_TOKEN: TOKEN,
    RELAY_INSTANCE_NAME: 'test-relay',
    ...extraEnv,
  };
  const child = spawn(process.execPath, [SERVER], { env, stdio: ['ignore', 'pipe', 'pipe'] });
  let logs = '';
  child.stdout.on('data', (d) => (logs += d));
  child.stderr.on('data', (d) => (logs += d));
  const base = `http://127.0.0.1:${port}`;
  await waitUntil(async () => {
    const r = await fetch(`${base}/healthz`);
    return r.ok;
  }, 6000);
  const exited = new Promise((resolve) => child.once('exit', (code, signal) => resolve({ code, signal })));
  return {
    port,
    base,
    wsUrl: `ws://127.0.0.1:${port}/relay/ws`,
    child,
    logs: () => logs,
    async stop() {
      if (child.exitCode === null) child.kill();
      await Promise.race([exited, delay(2000)]);
    },
  };
}

function roomId(seed = 'a') {
  return crypto.createHash('sha256').update(seed).digest('base64url').slice(0, 22);
}

function envelope(room, from, n = 1, patch = {}) {
  return {
    v: 1,
    room,
    from,
    id: `msg_${String(n).padStart(8, '0')}`,
    ts: Date.now(),
    iv: 'iv_12345678',
    env: `ciphertext_${'x'.repeat(24)}_${n}`,
    ...patch,
  };
}

function openWs(url) {
  const ws = new WebSocket(url);
  const queue = [];
  const waiters = [];
  let closedInfo = null;
  const closeWaiters = [];
  ws.addEventListener('message', (ev) => {
    let data;
    try {
      data = JSON.parse(typeof ev.data === 'string' ? ev.data : String(ev.data));
    } catch {
      data = { raw: String(ev.data) };
    }
    const idx = waiters.findIndex((w) => w.pred(data));
    if (idx >= 0) {
      const w = waiters.splice(idx, 1)[0];
      clearTimeout(w.timer);
      w.resolve(data);
    } else {
      queue.push(data);
    }
  });
  ws.addEventListener('close', (ev) => {
    closedInfo = { code: ev.code, reason: ev.reason };
    for (const w of waiters.splice(0)) {
      clearTimeout(w.timer);
      w.reject(new Error(`ws closed (${ev.code}) while waiting`));
    }
    for (const cb of closeWaiters.splice(0)) cb(closedInfo);
  });
  ws.addEventListener('error', () => {});
  return {
    ws,
    opened: new Promise((resolve, reject) => {
      ws.addEventListener('open', () => resolve(), { once: true });
      ws.addEventListener('error', () => reject(new Error('ws open failed')), { once: true });
    }),
    send(obj) {
      ws.send(JSON.stringify(obj));
    },
    next(pred = () => true, timeout = 2500) {
      const idx = queue.findIndex(pred);
      if (idx >= 0) return Promise.resolve(queue.splice(idx, 1)[0]);
      return new Promise((resolve, reject) => {
        const w = { pred, resolve, reject, timer: 0 };
        w.timer = setTimeout(() => {
          const at = waiters.indexOf(w);
          if (at >= 0) waiters.splice(at, 1);
          reject(new Error(`ws message timeout; queue=${JSON.stringify(queue)}`));
        }, timeout);
        waiters.push(w);
      });
    },
    waitClose(timeout = 2500) {
      if (closedInfo) return Promise.resolve(closedInfo);
      return new Promise((resolve, reject) => {
        const timer = setTimeout(() => reject(new Error('ws close timeout')), timeout);
        closeWaiters.push((info) => {
          clearTimeout(timer);
          resolve(info);
        });
      });
    },
    close() {
      try {
        ws.close();
      } catch {}
    },
  };
}

async function joinPeer(url, room, role) {
  const peer = openWs(url);
  await peer.opened;
  peer.send({ t: 'join', room, role });
  const joined = await peer.next((m) => m.t === 'joined');
  return { peer, joined };
}

async function api(url, opts = {}) {
  const res = await fetch(url, opts);
  let body = null;
  try {
    body = await res.json();
  } catch {}
  return { status: res.status, body, headers: res.headers };
}

function internal(base, pathname, opts = {}) {
  return api(`${base}${pathname}`, {
    ...opts,
    headers: { 'x-relay-token': TOKEN, ...(opts.headers || {}) },
  });
}

// ============================================================================
describe('数据面协议', () => {
  let relay;
  before(async () => {
    relay = await startRelay({ RELAY_BUFFER_LIMIT: '5', RELAY_JOIN_TIMEOUT_MS: '350' });
  });
  after(async () => {
    await relay.stop();
  });

  test('ping / healthz / 状态页 / CORS', async () => {
    const ping = await api(`${relay.base}/api/ping`);
    assert.equal(ping.status, 200);
    assert.equal(ping.body.ok, true);
    assert.equal(ping.body.version, '2.0.0');
    assert.equal(ping.body.transports.websocket, true);
    assert.equal(ping.headers.get('access-control-allow-origin'), '*');

    const health = await api(`${relay.base}/healthz`);
    assert.equal(health.status, 200);
    assert.equal(health.body.ok, true);

    const preflight = await fetch(`${relay.base}/relay/send`, { method: 'OPTIONS' });
    assert.equal(preflight.status, 204);
    assert.equal(preflight.headers.get('access-control-allow-methods'), 'GET,POST,OPTIONS');

    const page = await fetch(`${relay.base}/`);
    assert.equal(page.status, 200);
    const html = await page.text();
    assert.match(html, /中继服务运行中/);
  });

  test('HTTP send 校验所有非法信封并计数', async () => {
    const room = roomId('validate');
    const bad = async (payload, error, status = 400) => {
      const r = await api(`${relay.base}/relay/send`, {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: typeof payload === 'string' ? payload : JSON.stringify(payload),
      });
      assert.equal(r.status, status, `expected ${status} for ${error}, got ${r.status} ${JSON.stringify(r.body)}`);
      assert.equal(r.body.ok, false);
      assert.equal(r.body.error, error);
    };
    await bad('{oops', 'invalid_json');
    await bad({ room: 'short', envelope: envelope(room, 'client') }, 'invalid_room');
    await bad({ room, envelope: null }, 'envelope_required');
    await bad({ room, envelope: envelope(room, 'client', 1, { v: 2 }) }, 'unsupported_version');
    await bad({ room, envelope: envelope(room, 'client', 1, { room: roomId('other') }) }, 'room_mismatch');
    await bad({ room, envelope: envelope(room, 'mobile', 1) }, 'invalid_from');
    await bad({ room, envelope: envelope(room, 'client', 1, { id: 'x' }) }, 'invalid_id');
    await bad({ room, envelope: envelope(room, 'client', 1, { ts: 'now' }) }, 'invalid_ts');
    await bad({ room, envelope: envelope(room, 'client', 1, { iv: 'x' }) }, 'invalid_iv');
    await bad({ room, envelope: envelope(room, 'client', 1, { env: 'tiny' }) }, 'invalid_env');

    const ok = await api(`${relay.base}/relay/send`, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ room, envelope: envelope(room, 'client', 1) }),
    });
    assert.equal(ok.status, 200);
    assert.equal(ok.body.ok, true);
    assert.equal(ok.body.seq, 1);

    const ov = await internal(relay.base, '/internal/overview');
    assert.equal(ov.status, 200);
    assert.equal(ov.body.reject_reasons.invalid_env, 1);
    assert.ok(ov.body.totals.envelopes_rejected >= 9);
    assert.ok(ov.body.totals.envelopes_accepted >= 1);
  });

  test('WebSocket 房间：在线态、双向转发、心跳、错误、回放与缓冲上限', async () => {
    const room = roomId('ws-flow');
    const { peer: server, joined: sj } = await joinPeer(relay.wsUrl, room, 'server');
    assert.equal(sj.online.server, true);
    assert.equal(sj.online.client, false);
    assert.equal(sj.seq, 0);

    const { peer: client, joined: cj } = await joinPeer(relay.wsUrl, room, 'client');
    assert.equal(cj.online.server, true);
    assert.equal(cj.online.client, true);

    // server 收到 client 上线的 presence；client 不应收到自己的上线通知
    const presence = await server.next((m) => m.t === 'peer');
    assert.deepEqual(presence, { t: 'peer', role: 'client', online: true });

    // client 发消息 → server 收到，client 不回显
    client.send({ t: 'msg', envelope: envelope(room, 'client', 1) });
    const got = await server.next((m) => m.t === 'msg');
    assert.equal(got.seq, 1);
    assert.equal(got.envelope.from, 'client');
    assert.equal(got.envelope.id, 'msg_00000001');

    // server 发消息 → client 收到
    server.send({ t: 'msg', envelope: envelope(room, 'server', 2) });
    const got2 = await client.next((m) => m.t === 'msg');
    assert.equal(got2.seq, 2);
    assert.equal(got2.envelope.from, 'server');

    // ping / pong
    client.send({ t: 'ping' });
    const pong = await client.next((m) => m.t === 'pong');
    assert.ok(pong.ts > 0);

    // 非法信封：错误帧，不产生新序号
    client.send({ t: 'msg', envelope: envelope(room, 'server', 3) });
    const err = await client.next((m) => m.t === 'error');
    assert.equal(err.error, 'from_mismatch');

    // 未知类型
    client.send({ t: 'dance' });
    const err2 = await client.next((m) => m.t === 'error');
    assert.equal(err2.error, 'unknown_type');

    // resume 回放
    client.send({ t: 'resume', since: 0 });
    const replay = await client.next((m) => m.t === 'replay');
    assert.equal(replay.seq, 2);
    assert.equal(replay.messages.length, 2);
    assert.deepEqual(replay.messages.map((m) => m.seq), [1, 2]);

    // 缓冲上限为 5：连续发 7 条后回放只剩最新 5 条
    for (let i = 3; i <= 9; i += 1) {
      client.send({ t: 'msg', envelope: envelope(room, 'client', i) });
    }
    for (let i = 3; i <= 9; i += 1) await server.next((m) => m.t === 'msg' && m.seq === i);
    client.send({ t: 'resume', since: 0 });
    const replay2 = await client.next((m) => m.t === 'replay' && m.seq === 9);
    assert.equal(replay2.messages.length, 5);
    assert.deepEqual(replay2.messages.map((m) => m.seq), [5, 6, 7, 8, 9]);

    // 断开：另一方收到离线 presence
    client.close();
    const offline = await server.next((m) => m.t === 'peer' && m.role === 'client' && m.online === false);
    assert.equal(offline.online, false);
    server.close();
  });

  test('长轮询与 HTTP 发送联动', async () => {
    const room = roomId('poll');
    const { peer: wsClient } = await joinPeer(relay.wsUrl, room, 'client');

    // HTTP 立即返回已有消息
    const s1 = await api(`${relay.base}/relay/send`, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ room, envelope: envelope(room, 'server', 1) }),
    });
    assert.equal(s1.body.seq, 1);
    const poll1 = await api(`${relay.base}/relay/poll?room=${room}&since=0&wait=0`);
    assert.equal(poll1.body.now, 1);
    assert.equal(poll1.body.messages.length, 1);

    // 挂起的长轮询在 WS 消息到达时被唤醒
    const pending = api(`${relay.base}/relay/poll?room=${room}&since=1&wait=5000`);
    await delay(120);
    wsClient.send({ t: 'msg', envelope: envelope(room, 'client', 2) });
    const poll2 = await pending;
    assert.equal(poll2.status, 200);
    assert.equal(poll2.body.now, 2);
    assert.equal(poll2.body.messages.length, 1);
    assert.equal(poll2.body.messages[0].seq, 2);

    // 超时返回空数组
    const timeout = await api(`${relay.base}/relay/poll?room=${room}&since=2&wait=150`);
    assert.equal(timeout.status, 200);
    assert.deepEqual(timeout.body.messages, []);
    assert.equal(timeout.body.now, 2);

    // 客户端主动中断长轮询：统计 waiters 归零
    const ac = new AbortController();
    const aborted = fetch(`${relay.base}/relay/poll?room=${room}&since=2&wait=5000`, { signal: ac.signal }).catch(() => null);
    await delay(100);
    const mid = await api(`${relay.base}/relay/status?room=${room}`);
    assert.equal(mid.body.waiters, 1);
    ac.abort();
    await aborted;
    await waitUntil(async () => {
      const st = await api(`${relay.base}/relay/status?room=${room}`);
      return st.body.waiters === 0;
    });

    // 状态接口不再创建空房间
    const ghost = roomId('ghost');
    const stGhost = await api(`${relay.base}/relay/status?room=${ghost}`);
    assert.equal(stGhost.body.now, 0);
    assert.equal(stGhost.body.online.server, false);
    const roomsList = await internal(relay.base, '/internal/rooms?limit=200');
    assert.ok(!roomsList.body.rooms.some((r) => r.id === ghost));

    // 参数校验
    assert.equal((await api(`${relay.base}/relay/status?room=bad`)).status, 400);
    assert.equal((await api(`${relay.base}/relay/poll?room=bad`)).status, 400);
    assert.equal((await api(`${relay.base}/relay/poll?room=${room}&since=-1`)).body.error, 'invalid_since');
    assert.equal((await api(`${relay.base}/relay/ws`)).status, 426);

    wsClient.close();
  });

  test('非法加入与加入超时关闭连接', async () => {
    const bad = openWs(relay.wsUrl);
    await bad.opened;
    bad.send({ t: 'join', room: 'bad-room', role: 'server' });
    const info = await bad.waitClose();
    assert.equal(info.code, 1008);

    const silent = openWs(relay.wsUrl);
    await silent.opened;
    const info2 = await silent.waitClose(2000);
    assert.equal(info2.code, 1008);

    const wrongFirst = openWs(relay.wsUrl);
    await wrongFirst.opened;
    wrongFirst.send({ t: 'ping' });
    const info3 = await wrongFirst.waitClose();
    assert.equal(info3.code, 1008);
  });

  test('内部接口鉴权、概览、房间、事件与强制清退', async () => {
    assert.equal((await api(`${relay.base}/internal/overview`)).status, 401);
    const wrong = await api(`${relay.base}/internal/overview`, { headers: { 'x-relay-token': 'nope' } });
    assert.equal(wrong.status, 401);
    const bearer = await api(`${relay.base}/internal/health`, { headers: { authorization: `Bearer ${TOKEN}` } });
    assert.equal(bearer.status, 200);

    const room = roomId('kick');
    const { peer: server } = await joinPeer(relay.wsUrl, room, 'server');
    const { peer: client } = await joinPeer(relay.wsUrl, room, 'client');

    const rooms = await internal(relay.base, '/internal/rooms?limit=10');
    const found = rooms.body.rooms.find((r) => r.id === room);
    assert.ok(found, '房间列表应包含当前房间');
    assert.equal(found.peers, 2);
    assert.equal(found.online.server, true);
    assert.equal(found.online.client, true);

    const ov = await internal(relay.base, '/internal/overview');
    assert.equal(ov.body.gauges.online_rooms >= 1, true);
    assert.equal(ov.body.recent.length, 60);
    assert.equal(ov.body.minutes.length, 60);
    assert.ok(ov.body.totals.ws_join >= 2);
    assert.equal(typeof ov.body.limits.max_rooms, 'number');
    assert.equal(ov.body.limits.buffer_limit, 5);

    const ev = await internal(relay.base, '/internal/events?since=0&limit=200');
    assert.ok(ev.body.events.some((e) => e.type === 'peer_join' && e.room === room));
    const latest = ev.body.latest_id;
    const ev2 = await internal(relay.base, `/internal/events?since=${latest}`);
    assert.equal(ev2.body.events.length, 0);

    const kicked = await internal(relay.base, '/internal/rooms/kick', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ room }),
    });
    assert.equal(kicked.status, 200);
    assert.equal(kicked.body.kicked, 2);
    const c1 = await server.waitClose();
    const c2 = await client.waitClose();
    assert.equal(c1.code, 4001);
    assert.equal(c2.code, 4001);

    const conf = await internal(relay.base, '/internal/config');
    assert.equal(conf.body.version, '2.0.0');
    assert.equal(conf.body.limits.buffer_limit, 5);
  });

  test('原始 WebSocket 帧：未掩码拒绝、分片重组、大帧 1009', async () => {
    const raw = await openRawWs(relay.port);
    assert.equal(raw.status, 101);
    // 未掩码的 join 帧 → 1002
    raw.writeFrame(Buffer.from(JSON.stringify({ t: 'join', room: roomId('raw'), role: 'server' })), { mask: false });
    const close1 = await raw.readUntilClose();
    assert.equal(close1, 1002);

    // 分片文本帧（掩码）正常重组：原始客户端发消息，同房间对端应收到
    const room = roomId('frag');
    const { peer: watcher } = await joinPeer(relay.wsUrl, room, 'client');
    const helper = await joinPeerRaw(relay.port, room, 'server');
    const text = JSON.stringify({ t: 'msg', envelope: envelope(room, 'server', 1) });
    helper.writeFrame(Buffer.from(text.slice(0, 20)), { mask: true, opcode: 0x1, fin: false });
    helper.writeFrame(Buffer.from(text.slice(20)), { mask: true, opcode: 0x0, fin: true });
    const got = await watcher.next((m) => m.t === 'msg');
    assert.equal(got.envelope.from, 'server');
    assert.equal(got.seq, 1);
    await helper.writeFrame(Buffer.from(JSON.stringify({ t: 'ping' })), { mask: true, opcode: 0x1, fin: true });
    const pong = JSON.parse(await helper.nextTextFrame());
    assert.equal(pong.t, 'pong');
    await helper.writeFrame(Buffer.from(JSON.stringify({ t: 'say' })), { mask: true, opcode: 0x2, fin: true });
    const closeBin = await helper.readUntilClose();
    assert.equal(closeBin, 1003);
    watcher.close();

    // 超过帧上限 → 1009（先把服务端帧上限调小再测，见下方独立实例）
    const small = await startRelay({ RELAY_MAX_FRAME_BYTES: '2048' });
    try {
      const raw2 = await openRawWs(small.port);
      const big = Buffer.alloc(3000, 0x61);
      raw2.writeFrame(big, { mask: true, opcode: 0x1, fin: true });
      const close2 = await raw2.readUntilClose();
      assert.equal(close2, 1009);
    } finally {
      await small.stop();
    }
  });
});

// ============================================================================
describe('限流与容量保护', () => {
  test('房间人数上限与房间总数上限', async () => {
    const relay = await startRelay({ RELAY_MAX_PEERS_PER_ROOM: '2', RELAY_MAX_ROOMS: '1' });
    try {
      const room = roomId('cap');
      const a = await joinPeer(relay.wsUrl, room, 'server');
      const b = await joinPeer(relay.wsUrl, room, 'client');
      const c = openWs(relay.wsUrl);
      await c.opened;
      c.send({ t: 'join', room, role: 'client' });
      const err = await c.next((m) => m.t === 'error');
      assert.equal(err.error, 'room_full');
      const cInfo = await c.waitClose();
      assert.equal(cInfo.code, 1013);

      // 房间已满 1 个，第二个房间被拒绝
      const d = openWs(relay.wsUrl);
      await d.opened;
      d.send({ t: 'join', room: roomId('cap-2'), role: 'server' });
      const err2 = await d.next((m) => m.t === 'error');
      assert.equal(err2.error, 'room_limit');
      const dInfo = await d.waitClose();
      assert.equal(dInfo.code, 1013);

      const http = await api(`${relay.base}/relay/send`, {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ room: roomId('cap-3'), envelope: envelope(roomId('cap-3'), 'client', 1) }),
      });
      assert.equal(http.status, 503);
      assert.equal(http.body.error, 'room_limit');

      a.peer.close();
      b.peer.close();
    } finally {
      await relay.stop();
    }
  });

  test('HTTP 限流、WS 消息限流与超大请求体', async () => {
    const relay = await startRelay({ RELAY_HTTP_RATE_LIMIT: '8', RELAY_SEND_RATE_LIMIT: '3', RELAY_WS_RATE_LIMIT: '3', RELAY_MAX_ENVELOPE_CHARS: '1024' });
    try {
      const room = roomId('limit');
      const body = JSON.stringify({ room, envelope: envelope(room, 'client', 1) });
      const statuses = [];
      for (let i = 0; i < 5; i += 1) {
        const r = await api(`${relay.base}/relay/send`, { method: 'POST', headers: { 'content-type': 'application/json' }, body });
        statuses.push(r.status);
      }
      assert.equal(statuses.filter((s) => s === 200).length, 3);
      assert.equal(statuses.filter((s) => s === 429).length, 2);

      // 超过 HTTP 全局限流（本分钟内已发 5 次）
      const limited = [];
      for (let i = 0; i < 5; i += 1) {
        limited.push((await api(`${relay.base}/api/ping`)).status);
      }
      assert.ok(limited.includes(429));

      // WS 消息限流（独立实例，避免共享窗口）
      const wsRelay = await startRelay({ RELAY_WS_RATE_LIMIT: '3' });
      try {
        const r = roomId('ws-limit');
        const { peer } = await joinPeer(wsRelay.wsUrl, r, 'server');
        for (let i = 1; i <= 3; i += 1) peer.send({ t: 'ping' });
        for (let i = 0; i < 3; i += 1) assert.equal((await peer.next((m) => m.t === 'pong')).t, 'pong');
        peer.send({ t: 'ping' });
        const err = await peer.next((m) => m.t === 'error');
        assert.equal(err.error, 'rate_limited');
        peer.close();
      } finally {
        await wsRelay.stop();
      }

      // 超大请求体 413
      const bigRelay = await startRelay({ RELAY_MAX_ENVELOPE_CHARS: '1024' });
      try {
        const bigBody = JSON.stringify({ room, envelope: envelope(room, 'client', 1, { env: 'x'.repeat(30000) }) });
        const res = await api(`${bigRelay.base}/relay/send`, { method: 'POST', headers: { 'content-type': 'application/json' }, body: bigBody });
        assert.equal(res.status, 413);
        assert.equal(res.body.error, 'packet_too_large');
      } finally {
        await bigRelay.stop();
      }
    } finally {
      await relay.stop();
    }
  });
});

// ============================================================================
describe('稳定性、并发与状态持久化', () => {
  test('指标持久化：重启后累计计数延续，在线态归零', async () => {
    const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'relay-state-'));
    const stateFile = path.join(tmp, 'state.json');
    const relay = await startRelay({ RELAY_STATE_FILE: stateFile, RELAY_STATE_SAVE_MS: '80' });
    try {
      const room = roomId('persist');
      const { peer } = await joinPeer(relay.wsUrl, room, 'server');
      const { peer: watcher } = await joinPeer(relay.wsUrl, room, 'client');
      for (let i = 1; i <= 4; i += 1) peer.send({ t: 'msg', envelope: envelope(room, 'server', i) });
      await watcher.next((m) => m.t === 'msg' && m.seq === 4);
      watcher.close();
      peer.close();
      await waitUntil(async () => {
        if (!fs.existsSync(stateFile)) return false;
        const saved = JSON.parse(fs.readFileSync(stateFile, 'utf8'));
        return saved.totals && saved.totals.envelopes_accepted >= 4;
      }, 3000);
      const before = JSON.parse(fs.readFileSync(stateFile, 'utf8'));
      assert.ok(before.totals.ws_join >= 1);
      await relay.stop();

      const relay2 = await startRelay({ RELAY_STATE_FILE: stateFile, RELAY_STATE_SAVE_MS: '80' });
      try {
        const ping = await api(`${relay2.base}/api/ping`);
        assert.ok(ping.body.totals.messages >= before.totals.envelopes_accepted);
        assert.equal(ping.body.rooms, 0);
        assert.equal(ping.body.peers, 0);
        const ov = await internal(relay2.base, '/internal/overview');
        assert.ok(ov.body.totals.ws_join >= before.totals.ws_join);
      } finally {
        await relay2.stop();
      }
    } finally {
      fs.rmSync(tmp, { recursive: true, force: true });
    }
  });

  test('稳定压测：多房间并发、WS/HTTP 混合、长轮询、重连补发、资源与在线态回落', async () => {
    const relay = await startRelay({ RELAY_BUFFER_LIMIT: '50' });
    try {
      const ROOMS = 10;
      const PAIRS = 2; // 每房间 2 组 server/client
      const PER_PEER = 12;

      const rooms = Array.from({ length: ROOMS }, (_, i) => roomId(`soak-${i}`));
      const peers = [];
      for (const room of rooms) {
        const pair = [];
        for (let p = 0; p < PAIRS; p += 1) {
          const s = await joinPeer(relay.wsUrl, room, 'server');
          const c = await joinPeer(relay.wsUrl, room, 'client');
          pair.push({ s: s.peer, c: c.peer });
        }
        peers.push(pair);
      }

      const peersPerRoom = PAIRS * 2;
      const expectedPerRoom = peersPerRoom * PER_PEER;
      // 每个对端：收到全部 HTTP 发送（PER_PEER/2 × 每发送者）+ 其余发送者的 WS 发送
      const expectedPerView = expectedPerRoom - PER_PEER / 2;
      const views = [];
      const listeners = [];
      for (let ri = 0; ri < ROOMS; ri += 1) {
        const room = rooms[ri];
        for (const pair of peers[ri]) {
          for (const side of [pair.s, pair.c]) {
            const view = { room, side, got: new Set() };
            views.push(view);
            const loop = (async () => {
              while (view.got.size < expectedPerView) {
                let m;
                try {
                  m = await side.next((x) => x.t === 'msg', 5000);
                } catch {
                  return;
                }
                view.got.add(m.seq);
              }
            })();
            listeners.push(loop);
          }
        }
      }

      // 每个 peer 发送 PER_PEER 条：偶数走 WS，奇数走 HTTP send
      const senders = [];
      let httpCounter = 0;
      for (let ri = 0; ri < ROOMS; ri += 1) {
        const room = rooms[ri];
        for (const pair of peers[ri]) {
          for (const [sideName, side] of [['server', pair.s], ['client', pair.c]]) {
            senders.push((async () => {
              for (let n = 1; n <= PER_PEER; n += 1) {
                const env = envelope(room, sideName, n + ri * 100);
                if (n % 2 === 0) {
                  side.send({ t: 'msg', envelope: env });
                } else {
                  const r = await api(`${relay.base}/relay/send`, {
                    method: 'POST',
                    headers: { 'content-type': 'application/json' },
                    body: JSON.stringify({ room, envelope: env }),
                  });
                  assert.equal(r.status, 200, `http send failed ${JSON.stringify(r.body)}`);
                  httpCounter += 1;
                }
                if (n % 4 === 0) await delay(2);
              }
            })());
          }
        }
      }

      // 同时发起一批长轮询，等待期间被消息唤醒或正常超时
      const polls = [];
      for (let i = 0; i < 12; i += 1) {
        const room = rooms[i % ROOMS];
        polls.push(api(`${relay.base}/relay/poll?room=${room}&since=0&wait=400`));
      }
      const pollResults = await Promise.all(polls);
      for (const p of pollResults) {
        assert.equal(p.status, 200);
        assert.equal(p.body.ok, true);
      }

      await Promise.all(senders);
      await Promise.all(listeners);

      for (const room of rooms) {
        const roomViews = views.filter((v) => v.room === room);
        assert.equal(roomViews.length, peersPerRoom);
        const counts = new Map();
        for (const view of roomViews) {
          assert.equal(view.got.size, expectedPerView, '每个对端都应收到全部可送达消息');
          for (const seq of view.got) counts.set(seq, (counts.get(seq) || 0) + 1);
        }
        const uniq = Array.from(counts.keys()).sort((a, b) => a - b);
        assert.equal(uniq.length, expectedPerRoom);
        assert.equal(uniq[0], 1);
        assert.equal(uniq[uniq.length - 1], expectedPerRoom);
        for (let i = 1; i < uniq.length; i += 1) {
          assert.equal(uniq[i], uniq[i - 1] + 1, '序号应连续无缺口');
        }
        for (const n of counts.values()) {
          assert.ok(n === peersPerRoom - 1 || n === peersPerRoom, `每条消息送达数应正确，实际 ${n}`);
        }
      }

      const ov = await internal(relay.base, '/internal/overview');
      assert.equal(ov.body.gauges.peers, ROOMS * PAIRS * 2);
      assert.equal(ov.body.gauges.online_rooms, ROOMS);
      assert.equal(ov.body.totals.envelopes_rejected, 0);
      assert.ok(ov.body.totals.envelopes_accepted >= ROOMS * expectedPerRoom);
      assert.ok(ov.body.totals.envelopes_from_client >= 1 && ov.body.totals.envelopes_from_server >= 1);
      assert.ok(ov.body.memory.rss < 400 * 1024 * 1024, `rss too high: ${ov.body.memory.rss}`);

      // 断开所有连接，验证在线态回落
      for (const pairs of peers) for (const pair of pairs) {
        pair.s.close();
        pair.c.close();
      }
      await waitUntil(async () => {
        const o = await internal(relay.base, '/internal/overview');
        return o.body.gauges.peers === 0 && o.body.gauges.online_rooms === 0;
      }, 3000);

      // 重连补发：缓冲上限 50，最新一房间重新加入后 resume 应拿到不超过 50 条
      const room = rooms[0];
      const resumed = await joinPeer(relay.wsUrl, room, 'client');
      resumed.peer.send({ t: 'resume', since: 0 });
      const replay = await resumed.peer.next((m) => m.t === 'replay');
      assert.equal(replay.messages.length, Math.min(50, expectedPerRoom));
      assert.equal(replay.seq, expectedPerRoom);
      resumed.peer.close();
    } finally {
      await relay.stop();
    }
  });
});

// ============================================================================
// 原始 WebSocket 客户端（用于测试帧级行为）
// ============================================================================
function openRawWs(port) {
  return new Promise((resolve, reject) => {
    const socket = net.connect(port, '127.0.0.1');
    const key = crypto.randomBytes(16).toString('base64');
    let buffer = Buffer.alloc(0);
    let upgraded = false;
    const textFrames = [];
    const frameWaiters = [];
    let closed = null;
    socket.on('error', reject);
    socket.on('connect', () => {
      socket.write(
        `GET /relay/ws HTTP/1.1\r\nHost: 127.0.0.1:${port}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: ${key}\r\nSec-WebSocket-Version: 13\r\n\r\n`
      );
    });
    const tryParse = () => {
      for (;;) {
        if (!upgraded) {
          const idx = buffer.indexOf('\r\n\r\n');
          if (idx < 0) return;
          const head = buffer.subarray(0, idx).toString('utf8');
          buffer = buffer.subarray(idx + 4);
          const status = Number((head.match(/HTTP\/1\.1 (\d+)/) || [])[1] || 0);
          upgraded = true;
          resolve({ status, writeFrame, readUntilClose, nextTextFrame, close: () => socket.destroy() });
          continue;
        }
        if (buffer.length < 2) return;
        const opcode = buffer[0] & 0x0f;
        let len = buffer[1] & 0x7f;
        let off = 2;
        if (len === 126) {
          if (buffer.length < 4) return;
          len = buffer.readUInt16BE(2);
          off = 4;
        } else if (len === 127) {
          if (buffer.length < 10) return;
          len = Number(buffer.readBigUInt64BE(2));
          off = 10;
        }
        if (buffer.length < off + len) return;
        const payload = buffer.subarray(off, off + len);
        buffer = buffer.subarray(off + len);
        if (opcode === 0x1) {
          const text = payload.toString('utf8');
          if (frameWaiters.length) frameWaiters.shift()(text);
          else textFrames.push(text);
        } else if (opcode === 0x8) {
          closed = payload.length >= 2 ? payload.readUInt16BE(0) : 1005;
        }
      }
    };
    socket.on('data', (chunk) => {
      buffer = Buffer.concat([buffer, chunk]);
      try {
        tryParse();
      } catch (e) {
        reject(e);
      }
    });
    socket.on('close', () => {
      if (!closed) closed = 1006;
    });
    function writeFrame(payload, { mask = true, opcode = 0x1, fin = true } = {}) {
      const data = Buffer.isBuffer(payload) ? payload : Buffer.from(payload);
      const first = (fin ? 0x80 : 0) | opcode;
      const maskBit = mask ? 0x80 : 0;
      let header;
      if (data.length < 126) header = Buffer.from([first, maskBit | data.length]);
      else if (data.length < 65536) {
        header = Buffer.alloc(4);
        header[0] = first;
        header[1] = maskBit | 126;
        header.writeUInt16BE(data.length, 2);
      } else {
        header = Buffer.alloc(10);
        header[0] = first;
        header[1] = maskBit | 127;
        header.writeBigUInt64BE(BigInt(data.length), 2);
      }
      if (!mask) {
        socket.write(Buffer.concat([header, data]));
        return;
      }
      const maskKey = crypto.randomBytes(4);
      const masked = Buffer.allocUnsafe(data.length);
      for (let i = 0; i < data.length; i += 1) masked[i] = data[i] ^ maskKey[i % 4];
      socket.write(Buffer.concat([header, maskKey, masked]));
    }
    function readUntilClose(timeout = 2000) {
      return new Promise((res, rej) => {
        const started = Date.now();
        const timer = setInterval(() => {
          if (closed) {
            clearInterval(timer);
            res(closed);
          } else if (Date.now() - started > timeout) {
            clearInterval(timer);
            rej(new Error('raw close timeout'));
          }
        }, 20);
      });
    }
    function nextTextFrame(timeout = 2000) {
      if (textFrames.length) return Promise.resolve(textFrames.shift());
      return new Promise((res, rej) => {
        const timer = setTimeout(() => rej(new Error('raw text frame timeout')), timeout);
        frameWaiters.push((text) => {
          clearTimeout(timer);
          res(text);
        });
      });
    }
  });
}

async function joinPeerRaw(port, room, role) {
  const raw = await openRawWs(port);
  assert.equal(raw.status, 101);
  raw.writeFrame(Buffer.from(JSON.stringify({ t: 'join', room, role })), { mask: true, opcode: 0x1, fin: true });
  const joined = JSON.parse(await raw.nextTextFrame());
  assert.equal(joined.t, 'joined');
  return raw;
}