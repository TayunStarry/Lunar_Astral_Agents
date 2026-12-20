'use strict';

/**
 * Lunar Bridging Relay · 远端中继数据面
 *
 * 职责：
 *   - WebSocket / 长轮询双通道转发加密信封（不持有密钥、不解密内容）
 *   - 房间在线态、消息序号与有限回放缓冲
 *   - 全量运行指标、时序桶、事件环形缓冲
 *   - 受控内部接口（/internal/*，需 RELAY_ADMIN_TOKEN）供控制面做监管、监控与统计
 *   - 进程级限流、背压保护、慢客户端剔除、优雅退出与指标持久化
 *
 * 零第三方依赖，仅使用 Node.js 内置模块。
 */

const http = require('node:http');
const crypto = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const VERSION = '2.0.0';
const WS_GUID = '258EAFA5-E914-47DA-95CA-C5AB0DC85B11';

function envInt(name, fallback, min, max) {
  const raw = process.env[name];
  if (raw === undefined || raw === '') return fallback;
  const n = Number(raw);
  if (!Number.isFinite(n)) return fallback;
  return Math.min(max, Math.max(min, Math.trunc(n)));
}

const cfg = {
  host: String(process.env.HOST || '0.0.0.0'),
  port: envInt('PORT', 8000, 1, 65535),
  name: String(process.env.RELAY_INSTANCE_NAME || os.hostname() || 'relay'),
  adminToken: String(process.env.RELAY_ADMIN_TOKEN || ''),
  stateFile: String(process.env.RELAY_STATE_FILE || ''),
  consoleUrl: String(process.env.RELAY_CONSOLE_URL || ''),
  publicUrl: String(process.env.RELAY_PUBLIC_URL || '').replace(/\/+$/, ''),
  maxRooms: envInt('RELAY_MAX_ROOMS', 500, 1, 100000),
  maxPeers: envInt('RELAY_MAX_PEERS', 2000, 1, 100000),
  maxPeersPerRoom: envInt('RELAY_MAX_PEERS_PER_ROOM', 8, 1, 1000),
  maxWsConnections: envInt('RELAY_MAX_WS_CONNECTIONS', 2000, 1, 100000),
  bufferLimit: envInt('RELAY_BUFFER_LIMIT', 200, 1, 5000),
  roomTtlMs: envInt('RELAY_ROOM_TTL_MS', 10 * 60 * 1000, 1000, 86400000),
  joinTimeoutMs: envInt('RELAY_JOIN_TIMEOUT_MS', 10000, 100, 120000),
  maxEnvelopeChars: envInt('RELAY_MAX_ENVELOPE_CHARS', 400 * 1024, 1024, 4 * 1024 * 1024),
  maxFrameBytes: envInt('RELAY_MAX_FRAME_BYTES', 600 * 1024, 2048, 8 * 1024 * 1024),
  httpRateLimit: envInt('RELAY_HTTP_RATE_LIMIT', 1800, 1, 1000000),
  sendRateLimit: envInt('RELAY_SEND_RATE_LIMIT', 900, 1, 1000000),
  wsRateLimit: envInt('RELAY_WS_RATE_LIMIT', 900, 1, 1000000),
  wsJoinRateLimit: envInt('RELAY_WS_JOIN_RATE_LIMIT', 180, 1, 1000000),
  rateWindowMs: envInt('RELAY_RATE_WINDOW_MS', 60000, 1000, 3600000),
  slowClientBytes: envInt('RELAY_SLOW_CLIENT_BYTES', 4 * 1024 * 1024, 65536, 256 * 1024 * 1024),
  keepaliveMs: envInt('RELAY_KEEPALIVE_MS', 25000, 1000, 600000),
  pongTimeoutMs: envInt('RELAY_PONG_TIMEOUT_MS', 75000, 2000, 3600000),
  sweepMs: envInt('RELAY_SWEEP_MS', 60000, 1000, 3600000),
  eventLimit: envInt('RELAY_EVENT_LIMIT', 240, 20, 2000),
  maxPollWaitMs: envInt('RELAY_MAX_POLL_WAIT_MS', 25000, 0, 60000),
  stateSaveMs: envInt('RELAY_STATE_SAVE_MS', 30000, 1000, 3600000),
};

const STARTED_AT = Date.now();
const INSTANCE = crypto.randomUUID();
const ROOM_ID_RE = /^[A-Za-z0-9_-]{22}$/;

// ============================================================================
// 指标与事件
// ============================================================================

const TOTALS_KEYS = [
  'http_requests', 'http_errors', 'http_rejected', 'http_ping', 'http_status', 'http_send',
  'http_poll', 'http_poll_immediate', 'http_poll_timeouts', 'http_poll_deliveries', 'http_unknown',
  'rate_limited', 'body_too_large', 'invalid_json', 'invalid_room', 'invalid_envelope', 'invalid_since',
  'ws_upgrades', 'ws_rejected', 'ws_connections', 'ws_closed', 'ws_join', 'ws_join_rejected',
  'ws_messages', 'ws_pings', 'ws_pongs', 'ws_resume', 'ws_unknown', 'ws_errors',
  'join_timeouts', 'keepalive_closes', 'slow_client_closes', 'invalid_frames',
  'envelopes_accepted', 'envelopes_rejected', 'envelopes_from_server', 'envelopes_from_client',
  'rooms_created', 'rooms_expired', 'rooms_kicked', 'presence_published', 'presence_delivered',
  'replay_served', 'replay_messages', 'peers_peak', 'rooms_peak', 'online_rooms_peak',
  'bytes_in', 'bytes_out', 'bytes_ws_in', 'bytes_ws_out', 'bytes_http_in', 'bytes_http_out',
  'envelope_bytes', 'internal_requests', 'internal_unauthorized', 'waiters_peak',
];

const totals = Object.create(null);
for (const key of TOTALS_KEYS) totals[key] = 0;
const rejectReasons = Object.create(null);
const boot = { started_at: STARTED_AT, restarts_restored: 0 };
let lastMessageAt = 0;
let lastJoinAt = 0;
let lastEventId = 0;

const events = [];

function inc(key, n = 1) {
  if (key in totals) totals[key] += n;
}

function rejectReason(key) {
  rejectReasons[key] = (rejectReasons[key] || 0) + 1;
  inc('envelopes_rejected');
}

function pushEvent(type, detail, opts = {}) {
  lastEventId += 1;
  const ev = {
    id: lastEventId,
    ts: Date.now(),
    type,
    severity: opts.severity || 'info',
    room: opts.room ? String(opts.room).slice(0, 24) : '',
    role: opts.role || '',
    detail: detail === undefined || detail === null ? '' : String(detail).slice(0, 200),
  };
  events.push(ev);
  if (events.length > cfg.eventLimit) events.splice(0, events.length - cfg.eventLimit);
  return ev;
}

const SECOND_BUCKETS = 60;
const MINUTE_BUCKETS = 60;
const recentBuckets = new Array(SECOND_BUCKETS).fill(null);
const minuteBuckets = new Array(MINUTE_BUCKETS).fill(null);

function bumpSecond(now, field, n = 1) {
  const sec = Math.floor(now / 1000);
  const idx = ((sec % SECOND_BUCKETS) + SECOND_BUCKETS) % SECOND_BUCKETS;
  let b = recentBuckets[idx];
  if (!b || b.t !== sec) {
    b = { t: sec, msgs: 0, errors: 0, joins: 0 };
    recentBuckets[idx] = b;
  }
  if (field in b) b[field] += n;
}

function bumpMinute(now, field, n = 1) {
  const minute = Math.floor(now / 60000);
  const idx = ((minute % MINUTE_BUCKETS) + MINUTE_BUCKETS) % MINUTE_BUCKETS;
  let b = minuteBuckets[idx];
  if (!b || b.t !== minute) {
    b = { t: minute, msgs: 0, errors: 0, joins: 0, bytes: 0, peers: 0, rooms: 0 };
    minuteBuckets[idx] = b;
  }
  if (field in b) b[field] += n;
}

function seriesRecent(now) {
  const nowSec = Math.floor(now / 1000);
  const out = [];
  for (let i = SECOND_BUCKETS - 1; i >= 0; i -= 1) {
    const t = nowSec - i;
    const idx = ((t % SECOND_BUCKETS) + SECOND_BUCKETS) % SECOND_BUCKETS;
    const b = recentBuckets[idx];
    if (b && b.t === t) out.push({ t: t * 1000, msgs: b.msgs, errors: b.errors, joins: b.joins });
    else out.push({ t: t * 1000, msgs: 0, errors: 0, joins: 0 });
  }
  return out;
}

function seriesMinutes(now) {
  const nowMin = Math.floor(now / 60000);
  const out = [];
  for (let i = MINUTE_BUCKETS - 1; i >= 0; i -= 1) {
    const t = nowMin - i;
    const idx = ((t % MINUTE_BUCKETS) + MINUTE_BUCKETS) % MINUTE_BUCKETS;
    const b = minuteBuckets[idx];
    if (b && b.t === t) {
      out.push({ t: t * 60000, msgs: b.msgs, errors: b.errors, joins: b.joins, bytes: b.bytes, peers: b.peers, rooms: b.rooms });
    } else {
      out.push({ t: t * 60000, msgs: 0, errors: 0, joins: 0, bytes: 0, peers: 0, rooms: 0 });
    }
  }
  return out;
}

// ============================================================================
// 限流
// ============================================================================

const rateBuckets = new Map();

function rateAllow(key, limit, now = Date.now()) {
  let b = rateBuckets.get(key);
  if (!b || now - b.start >= cfg.rateWindowMs) {
    b = { start: now, count: 0 };
    rateBuckets.set(key, b);
  }
  b.count += 1;
  if (b.count <= limit) return true;
  inc('rate_limited');
  bumpSecond(now, 'errors');
  bumpMinute(now, 'errors');
  return false;
}

function pruneRateBuckets(now) {
  for (const [key, b] of rateBuckets) {
    if (now - b.start > cfg.rateWindowMs * 2) rateBuckets.delete(key);
  }
}

// ============================================================================
// 房间与信封
// ============================================================================

/** roomId -> {id, peers:Set, buffer:Array, seq, waiters:Set, lastActive, createdAt, messages, bytes, joins, errors, lastRole} */
const rooms = new Map();
const connections = new Set();
let connSeq = 0;

function roomCount() {
  let roomsTotal = 0;
  let onlineRooms = 0;
  let peers = 0;
  let waiters = 0;
  for (const room of rooms.values()) {
    roomsTotal += 1;
    waiters += room.waiters.size;
    let online = false;
    for (const peer of room.peers) {
      if (peer.open) {
        peers += 1;
        online = true;
      }
    }
    if (online) onlineRooms += 1;
  }
  return { rooms: roomsTotal, onlineRooms, peers, waiters };
}

function bumpMinutePeak(now, field, value) {
  const minute = Math.floor(now / 60000);
  const idx = ((minute % MINUTE_BUCKETS) + MINUTE_BUCKETS) % MINUTE_BUCKETS;
  let b = minuteBuckets[idx];
  if (!b || b.t !== minute) {
    b = { t: minute, msgs: 0, errors: 0, joins: 0, bytes: 0, peers: 0, rooms: 0 };
    minuteBuckets[idx] = b;
  }
  if (value > b[field]) b[field] = value;
}

function trackGauges(now = Date.now()) {
  const g = roomCount();
  if (g.peers > totals.peers_peak) totals.peers_peak = g.peers;
  if (g.rooms > totals.rooms_peak) totals.rooms_peak = g.rooms;
  if (g.onlineRooms > totals.online_rooms_peak) totals.online_rooms_peak = g.onlineRooms;
  if (g.waiters > totals.waiters_peak) totals.waiters_peak = g.waiters;
  bumpMinutePeak(now, 'peers', g.peers);
  bumpMinutePeak(now, 'rooms', g.rooms);
  return g;
}

function getRoom(roomId, create = true) {
  let room = rooms.get(roomId);
  if (room) return room;
  if (!create) return null;
  if (rooms.size >= cfg.maxRooms) return null;
  const now = Date.now();
  room = {
    id: roomId,
    peers: new Set(),
    buffer: [],
    seq: 0,
    waiters: new Set(),
    lastActive: now,
    createdAt: now,
    messages: 0,
    bytes: 0,
    joins: 0,
    errors: 0,
    lastRole: '',
  };
  rooms.set(roomId, room);
  inc('rooms_created');
  pushEvent('room_create', 'room opened', { room: roomId });
  trackGauges(now);
  return room;
}

function roomStats(room) {
  const online = { server: false, client: false };
  for (const peer of room.peers) {
    if (peer.open && (peer.role === 'server' || peer.role === 'client')) online[peer.role] = true;
  }
  return online;
}

function notifyPresence(room, except) {
  const online = roomStats(room);
  for (const role of ['server', 'client']) {
    const other = role === 'server' ? 'client' : 'server';
    const frame = JSON.stringify({ t: 'peer', role: other, online: online[other] });
    let delivered = 0;
    for (const peer of room.peers) {
      if (peer === except || !peer.open || peer.role !== role) continue;
      if (sendText(peer, frame)) delivered += 1;
    }
    inc('presence_published');
    if (delivered > 0) inc('presence_delivered', delivered);
  }
}

function validateEnvelope(envelope, roomId, role) {
  if (!envelope || typeof envelope !== 'object') return 'envelope_required';
  if (envelope.v !== 1) return 'unsupported_version';
  if (envelope.room !== roomId) return 'room_mismatch';
  if (role && envelope.from !== role) return 'from_mismatch';
  if (envelope.from !== 'server' && envelope.from !== 'client') return 'invalid_from';
  if (typeof envelope.id !== 'string' || envelope.id.length < 8 || envelope.id.length > 64) return 'invalid_id';
  if (typeof envelope.ts !== 'number' || !Number.isFinite(envelope.ts)) return 'invalid_ts';
  if (typeof envelope.iv !== 'string' || envelope.iv.length < 8 || envelope.iv.length > 32) return 'invalid_iv';
  if (typeof envelope.env !== 'string' || envelope.env.length < 16 || envelope.env.length > cfg.maxEnvelopeChars) return 'invalid_env';
  return '';
}

function flushWaiters(room) {
  for (const waiter of Array.from(room.waiters)) {
    if (room.seq <= waiter.since) continue;
    clearTimeout(waiter.timer);
    room.waiters.delete(waiter);
    const messages = room.buffer.filter((item) => item.seq > waiter.since);
    inc('http_poll_deliveries');
    sendJson(waiter.res, 200, { ok: true, now: room.seq, messages });
  }
}

function acceptEnvelope(room, envelope, exceptConn) {
  const now = Date.now();
  const seq = room.seq + 1;
  room.seq = seq;
  room.buffer.push({ seq, envelope });
  if (room.buffer.length > cfg.bufferLimit) room.buffer.splice(0, room.buffer.length - cfg.bufferLimit);
  room.lastActive = now;
  room.messages += 1;
  room.lastRole = envelope.from;
  let size = 0;
  try {
    size = Buffer.byteLength(JSON.stringify(envelope), 'utf8');
  } catch {
    size = 0;
  }
  room.bytes += size;
  inc('envelopes_accepted');
  if (envelope.from === 'server') inc('envelopes_from_server');
  else if (envelope.from === 'client') inc('envelopes_from_client');
  inc('envelope_bytes', size);
  lastMessageAt = now;
  bumpSecond(now, 'msgs');
  bumpMinute(now, 'msgs');
  bumpMinute(now, 'bytes', size);

  const frame = JSON.stringify({ t: 'msg', seq, envelope });
  for (const peer of room.peers) {
    if (!peer.open || peer === exceptConn) continue;
    sendText(peer, frame);
  }
  flushWaiters(room);
  return seq;
}

// ============================================================================
// HTTP 基础设施
// ============================================================================

const CORS_HEADERS = {
  'Access-Control-Allow-Origin': '*',
  'Access-Control-Allow-Methods': 'GET,POST,OPTIONS',
  'Access-Control-Allow-Headers': 'Content-Type, Authorization, x-relay-token',
  'Access-Control-Max-Age': '600',
};

function sendJson(res, status, body, extraHeaders = {}) {
  if (res.writableEnded || res.destroyed) return;
  const payload = JSON.stringify(body);
  const headers = {
    'Content-Type': 'application/json; charset=utf-8',
    'Cache-Control': 'no-store',
    'X-Content-Type-Options': 'nosniff',
    ...CORS_HEADERS,
    ...extraHeaders,
  };
  res.writeHead(status, headers);
  inc('bytes_http_out', Buffer.byteLength(payload, 'utf8'));
  res.end(payload);
}

function clientIp(req) {
  return String(req.socket.remoteAddress || '0.0.0.0');
}

function readBody(req, limitBytes) {
  return new Promise((resolve) => {
    const chunks = [];
    let size = 0;
    let done = false;
    const finish = (result) => {
      if (done) return;
      done = true;
      resolve(result);
    };
    req.on('data', (chunk) => {
      if (done) return;
      size += chunk.length;
      inc('bytes_http_in', chunk.length);
      inc('bytes_in', chunk.length);
      if (size > limitBytes) {
        finish({ error: 'body_too_large' });
        return;
      }
      chunks.push(chunk);
    });
    req.on('end', () => finish({ buffer: Buffer.concat(chunks) }));
    req.on('error', () => finish({ error: 'aborted' }));
    req.on('aborted', () => finish({ error: 'aborted' }));
  });
}

function statusPage() {
  const consoleLink = cfg.consoleUrl
    ? `<a class="link" href="${escapeHtml(cfg.consoleUrl)}">打开中继控制台</a>`
    : '';
  return `<!DOCTYPE html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Lunar Bridging Relay</title>
<style>
:root{color-scheme:dark;--bg:#070b16;--fg:#eaf0ff;--muted:#8a97b8;--line:rgba(160,180,230,.16);--accent:#6ea8ff}
*{box-sizing:border-box}html,body{height:100%;margin:0;overflow:hidden}
body{display:grid;grid-template-rows:auto 1fr auto;padding:clamp(16px,4vmin,48px);background:
radial-gradient(80% 60% at 15% 0%,rgba(80,120,255,.18),transparent 60%),var(--bg);color:var(--fg);
font:500 clamp(14px,1.6vmin,17px)/1.6 "PingFang SC","Microsoft YaHei",system-ui,sans-serif}
header,footer{display:flex;justify-content:space-between;align-items:center;gap:16px;color:var(--muted);font-size:.82em;letter-spacing:.08em}
main{display:flex;flex-direction:column;justify-content:center;min-height:0}
h1{font-size:clamp(30px,7vmin,84px);line-height:.95;letter-spacing:-.03em;margin:0 0 2vmin}
p{max-width:62ch;margin:0 0 1.2em;color:var(--muted)}
.k{color:var(--fg);font-variant-numeric:tabular-nums}
.dot{display:inline-block;width:.62em;height:.62em;border-radius:50%;background:var(--accent);margin-right:.5em;box-shadow:0 0 1.2em var(--accent)}
.link{color:var(--accent);text-decoration:none;border-bottom:1px solid currentColor}
</style></head><body>
<header><span>LUNAR BRIDGING · RELAY NODE ${escapeHtml(VERSION)}</span><span>${escapeHtml(cfg.name)}</span></header>
<main>
  <h1><span class="dot" id="dot"></span>中继服务运行中</h1>
  <p>这是加密信封的转发数据面，不持有密钥、不读取正文。控制台、监管与统计由 YaraFlowServer 统一承载。</p>
  <p><span class="k" id="rooms">–</span> 个房间 · <span class="k" id="peers">–</span> 个在线连接 · 已运行 <span class="k" id="uptime">–</span></p>
  <p>${consoleLink}${consoleLink ? ' · ' : ''}<a class="link" href="/api/ping">/api/ping</a></p>
</main>
<footer><span>WebSocket /relay/ws · HTTP /relay/send /relay/poll /relay/status</span><span id="state">连接中…</span></footer>
<script>
(async function(){
  var $ = function(id){ return document.getElementById(id); };
  function fmt(ms){ var s = Math.floor(ms/1000); var d = Math.floor(s/86400); var h = Math.floor(s%86400/3600); var m = Math.floor(s%3600/60); return (d?d+' 天 ':'') + (h?h+' 小时 ':'') + m + ' 分'; }
  async function tick(){
    try {
      var r = await fetch('/api/ping', { cache: 'no-store' });
      var d = await r.json();
      $('rooms').textContent = d.rooms; $('peers').textContent = d.peers;
      $('uptime').textContent = fmt(d.uptime_ms); $('state').textContent = '正常';
    } catch (e) { $('state').textContent = '暂时无法连接'; }
  }
  tick(); setInterval(tick, 5000);
})();
</script>
</body></html>`;
}

function escapeHtml(value) {
  return String(value).replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch]));
}

// ============================================================================
// 内部监管接口
// ============================================================================

function tokenEquals(given, expected) {
  const a = crypto.createHash('sha256').update(String(given || '')).digest();
  const b = crypto.createHash('sha256').update(String(expected || '')).digest();
  return crypto.timingSafeEqual(a, b);
}

function authorizedInternal(req, url) {
  if (!cfg.adminToken) return false;
  let token = String(req.headers['x-relay-token'] || '');
  const auth = String(req.headers.authorization || '');
  if (!token && auth.toLowerCase().startsWith('bearer ')) token = auth.slice(7).trim();
  if (!token && url.searchParams.get('token')) token = String(url.searchParams.get('token'));
  if (!token) return false;
  return tokenEquals(token, cfg.adminToken);
}

function overviewBody() {
  const now = Date.now();
  const g = trackGauges(now);
  const peersByRole = { server: 0, client: 0 };
  for (const room of rooms.values()) {
    for (const peer of room.peers) {
      if (peer.open && (peer.role === 'server' || peer.role === 'client')) peersByRole[peer.role] += 1;
    }
  }
  return {
    ok: true,
    ts: now,
    version: VERSION,
    instance: INSTANCE,
    name: cfg.name,
    pid: process.pid,
    node: process.version,
    started_at: boot.started_at,
    uptime_ms: now - STARTED_AT,
    memory: memorySnapshot(),
    gauges: {
      rooms: g.rooms,
      online_rooms: g.onlineRooms,
      peers: g.peers,
      peers_by_role: peersByRole,
      waiters: g.waiters,
      ws_open: connections.size,
    },
    totals: { ...totals },
    reject_reasons: { ...rejectReasons },
    recent: seriesRecent(now),
    minutes: seriesMinutes(now),
    last_message_at: lastMessageAt,
    last_join_at: lastJoinAt,
    latest_event_id: lastEventId,
    limits: limitsSummary(),
  };
}

function memorySnapshot() {
  const m = process.memoryUsage();
  return {
    rss: m.rss,
    heap_total: m.heapTotal,
    heap_used: m.heapUsed,
    external: m.external,
  };
}

function limitsSummary() {
  return {
    max_rooms: cfg.maxRooms,
    max_peers: cfg.maxPeers,
    max_peers_per_room: cfg.maxPeersPerRoom,
    max_ws_connections: cfg.maxWsConnections,
    buffer_limit: cfg.bufferLimit,
    room_ttl_ms: cfg.roomTtlMs,
    join_timeout_ms: cfg.joinTimeoutMs,
    max_envelope_chars: cfg.maxEnvelopeChars,
    max_frame_bytes: cfg.maxFrameBytes,
    http_rate_limit: cfg.httpRateLimit,
    send_rate_limit: cfg.sendRateLimit,
    ws_rate_limit: cfg.wsRateLimit,
    ws_join_rate_limit: cfg.wsJoinRateLimit,
    rate_window_ms: cfg.rateWindowMs,
    slow_client_bytes: cfg.slowClientBytes,
    keepalive_ms: cfg.keepaliveMs,
    pong_timeout_ms: cfg.pongTimeoutMs,
    max_poll_wait_ms: cfg.maxPollWaitMs,
    state_persistence: Boolean(cfg.stateFile),
  };
}

function roomsBody(url) {
  const limit = Math.min(200, Math.max(1, Number(url.searchParams.get('limit') || 50) || 50));
  const offset = Math.max(0, Number(url.searchParams.get('offset') || 0) || 0);
  const now = Date.now();
  const list = Array.from(rooms.values()).sort((a, b) => b.lastActive - a.lastActive);
  const page = list.slice(offset, offset + limit).map((room) => ({
    id: room.id,
    short: room.id.slice(0, 8),
    seq: room.seq,
    peers: Array.from(room.peers).filter((p) => p.open).length,
    online: roomStats(room),
    messages: room.messages,
    bytes: room.bytes,
    buffer: room.buffer.length,
    waiters: room.waiters.size,
    joins: room.joins,
    errors: room.errors,
    last_role: room.lastRole,
    created_at: room.createdAt,
    last_active: room.lastActive,
    age_ms: Math.max(0, now - room.createdAt),
  }));
  return { ok: true, ts: now, total: list.length, offset, limit, rooms: page };
}

function eventsBody(url) {
  const since = Math.max(0, Number(url.searchParams.get('since') || 0) || 0);
  const limit = Math.min(cfg.eventLimit, Math.max(1, Number(url.searchParams.get('limit') || 100) || 100));
  const list = events.filter((ev) => ev.id > since).slice(0, limit);
  return { ok: true, latest_id: lastEventId, events: list };
}

function kickRoom(roomId) {
  const room = rooms.get(roomId);
  if (!room) return 0;
  let kicked = 0;
  for (const peer of room.peers) {
    if (!peer.open) continue;
    kicked += 1;
    closeConn(peer, 4001, 'kicked');
  }
  for (const waiter of Array.from(room.waiters)) {
    clearTimeout(waiter.timer);
    room.waiters.delete(waiter);
    sendJson(waiter.res, 200, { ok: true, now: room.seq, messages: [], kicked: true });
  }
  rooms.delete(roomId);
  inc('rooms_kicked');
  pushEvent('room_kick', `kicked ${kicked} peer(s)`, { room: roomId, severity: 'warn' });
  trackGauges();
  return kicked;
}

// ============================================================================
// HTTP 路由
// ============================================================================

const server = http.createServer(async (req, res) => {
  inc('http_requests');

  let url;
  try {
    url = new URL(req.url, 'http://localhost');
  } catch {
    res.writeHead(400, { 'Content-Type': 'text/plain; charset=utf-8' });
    res.end('bad request');
    return;
  }

  if (req.method === 'OPTIONS') {
    res.writeHead(204, CORS_HEADERS);
    res.end();
    return;
  }

  const pathname = url.pathname;

  if (pathname === '/internal' || pathname.startsWith('/internal/')) {
    handleInternal(req, res, url, pathname);
    return;
  }

  if (pathname === '/' || pathname === '/index.html') {
    if (req.method === 'GET') {
      if (cfg.consoleUrl) {
        res.writeHead(302, { Location: cfg.consoleUrl, 'Cache-Control': 'no-store' });
        res.end();
        return;
      }
      const html = statusPage();
      res.writeHead(200, {
        'Content-Type': 'text/html; charset=utf-8',
        'Cache-Control': 'no-store',
        'X-Content-Type-Options': 'nosniff',
        'Referrer-Policy': 'no-referrer',
        'X-Frame-Options': 'DENY',
      });
      res.end(html);
      return;
    }
    sendJson(res, 405, { ok: false, error: 'method_not_allowed' });
    return;
  }

  if (req.method === 'GET' && (pathname === '/healthz' || pathname === '/api/health')) {
    sendJson(res, 200, { ok: true, status: 'running', version: VERSION, uptime_ms: Date.now() - STARTED_AT });
    return;
  }

  // 公开数据面接口不强制限流前先判断 IP 限额（内部接口不受影响）
  const ip = clientIp(req);
  if (!rateAllow(`http:${ip}`, cfg.httpRateLimit)) {
    pushEvent('rate_limit', 'http rate limit exceeded', { severity: 'warn' });
    sendJson(res, 429, { ok: false, error: 'rate_limited', retry_after_ms: cfg.rateWindowMs }, { 'Retry-After': String(Math.ceil(cfg.rateWindowMs / 1000)) });
    return;
  }

  if (req.method === 'GET' && pathname === '/api/ping') {
    inc('http_ping');
    const g = trackGauges();
    sendJson(res, 200, {
      ok: true,
      version: VERSION,
      uptime_ms: Date.now() - STARTED_AT,
      node: process.version,
      instance: INSTANCE,
      name: cfg.name,
      rooms: g.rooms,
      online_rooms: g.onlineRooms,
      peers: g.peers,
      waiters: g.waiters,
      totals: {
        messages: totals.envelopes_accepted,
        errors: totals.envelopes_rejected + totals.ws_rejected + totals.http_rejected,
        joins: totals.ws_join,
        rooms_created: totals.rooms_created,
        connections: totals.ws_connections,
      },
      transports: { websocket: true, long_poll: true, sse: false },
    });
    return;
  }

  if (req.method === 'POST' && pathname === '/relay/send') {
    inc('http_send');
    if (!rateAllow(`send:${ip}`, cfg.sendRateLimit)) {
      sendJson(res, 429, { ok: false, error: 'rate_limited', retry_after_ms: cfg.rateWindowMs }, { 'Retry-After': String(Math.ceil(cfg.rateWindowMs / 1000)) });
      return;
    }
    const body = await readBody(req, cfg.maxEnvelopeChars * 4 + 8192);
    if (body.error === 'body_too_large') {
      inc('body_too_large');
      inc('http_rejected');
      pushEvent('envelope_reject', 'body_too_large', { severity: 'warn' });
      sendJson(res, 413, { ok: false, error: 'packet_too_large' });
      return;
    }
    if (body.error) {
      inc('http_errors');
      return;
    }
    let payload;
    try {
      payload = JSON.parse(body.buffer.toString('utf8'));
    } catch {
      inc('invalid_json');
      inc('http_rejected');
      rejectReason('invalid_json');
      sendJson(res, 400, { ok: false, error: 'invalid_json' });
      return;
    }
    const roomId = String((payload && payload.room) || '');
    if (!ROOM_ID_RE.test(roomId)) {
      inc('invalid_room');
      inc('http_rejected');
      rejectReason('invalid_room');
      sendJson(res, 400, { ok: false, error: 'invalid_room' });
      return;
    }
    const reason = validateEnvelope(payload.envelope, roomId, '');
    if (reason) {
      inc('invalid_envelope');
      inc('http_rejected');
      rejectReason(reason);
      bumpSecond(Date.now(), 'errors');
      bumpMinute(Date.now(), 'errors');
      pushEvent('envelope_reject', reason, { room: roomId, role: payload.envelope && payload.envelope.from, severity: 'warn' });
      sendJson(res, 400, { ok: false, error: reason });
      return;
    }
    const existed = rooms.has(roomId);
    const room = getRoom(roomId);
    if (!room) {
      inc('http_rejected');
      sendJson(res, 503, { ok: false, error: 'room_limit' });
      return;
    }
    const seq = acceptEnvelope(room, payload.envelope, null);
    if (!existed) trackGauges();
    sendJson(res, 200, { ok: true, seq });
    return;
  }

  if (req.method === 'GET' && pathname === '/relay/poll') {
    inc('http_poll');
    const roomId = String(url.searchParams.get('room') || '');
    if (!ROOM_ID_RE.test(roomId)) {
      inc('invalid_room');
      inc('http_rejected');
      rejectReason('invalid_room');
      sendJson(res, 400, { ok: false, error: 'invalid_room' });
      return;
    }
    const sinceRisk = url.searchParams.get('since');
    const since = Number(sinceRisk === null ? 0 : sinceRisk);
    const rawWait = Number(url.searchParams.get('wait') === null ? 8000 : url.searchParams.get('wait'));
    const waitMs = Math.min(cfg.maxPollWaitMs, Math.max(0, Number.isFinite(rawWait) ? rawWait : 8000));
    if (!Number.isFinite(since) || since < 0) {
      inc('invalid_since');
      inc('http_rejected');
      rejectReason('invalid_since');
      sendJson(res, 400, { ok: false, error: 'invalid_since' });
      return;
    }
    const existed = rooms.has(roomId);
    const room = getRoom(roomId);
    if (!room) {
      inc('http_rejected');
      sendJson(res, 503, { ok: false, error: 'room_limit' });
      return;
    }
    if (!existed) trackGauges();
    room.lastActive = Date.now();
    const pending = room.buffer.filter((item) => item.seq > since);
    if (pending.length || waitMs === 0) {
      inc('http_poll_immediate');
      sendJson(res, 200, { ok: true, now: room.seq, messages: pending });
      return;
    }
    const waiter = { res, since, timer: 0 };
    room.waiters.add(waiter);
    trackGauges();
    waiter.timer = setTimeout(() => {
      room.waiters.delete(waiter);
      inc('http_poll_timeouts');
      sendJson(res, 200, { ok: true, now: room.seq, messages: [] });
      trackGauges();
    }, waitMs);
    const drop = () => {
      if (!room.waiters.has(waiter)) return;
      clearTimeout(waiter.timer);
      room.waiters.delete(waiter);
      trackGauges();
    };
    // 只监听响应连接关闭：请求体已读完时 req 的 close 并不代表客户端断开
    res.on('close', drop);
    return;
  }

  if (req.method === 'GET' && pathname === '/relay/status') {
    inc('http_status');
    const roomId = String(url.searchParams.get('room') || '');
    if (!ROOM_ID_RE.test(roomId)) {
      inc('invalid_room');
      inc('http_rejected');
      rejectReason('invalid_room');
      sendJson(res, 400, { ok: false, error: 'invalid_room' });
      return;
    }
    const room = rooms.get(roomId);
    if (!room) {
      sendJson(res, 200, { ok: true, now: 0, online: { server: false, client: false }, buffered: 0, waiters: 0 });
      return;
    }
    room.lastActive = Date.now();
    const online = roomStats(room);
    sendJson(res, 200, {
      ok: true,
      now: room.seq,
      online,
      buffered: room.buffer.length,
      waiters: room.waiters.size,
      messages: room.messages,
    });
    return;
  }

  if (pathname === '/relay/ws') {
    sendJson(res, 426, { ok: false, error: 'upgrade_required' });
    return;
  }

  if (pathname.startsWith('/relay/')) {
    inc('http_rejected');
    rejectReason('not_found');
    sendJson(res, 404, { ok: false, error: 'not_found', path: pathname });
    return;
  }

  inc('http_unknown');
  inc('http_rejected');
  rejectReason('not_found');
  sendJson(res, 404, { ok: false, error: 'not_found', path: pathname });
});

function handleInternal(req, res, url, pathname) {
  inc('internal_requests');
  if (!cfg.adminToken) {
    sendJson(res, 503, { ok: false, error: 'admin_disabled' });
    return;
  }
  if (!authorizedInternal(req, url)) {
    inc('internal_unauthorized');
    sendJson(res, 401, { ok: false, error: 'unauthorized' });
    return;
  }
  if (req.method === 'GET' && pathname === '/internal/health') {
    const g = trackGauges();
    sendJson(res, 200, {
      ok: true,
      status: 'running',
      version: VERSION,
      instance: INSTANCE,
      name: cfg.name,
      pid: process.pid,
      node: process.version,
      started_at: boot.started_at,
      uptime_ms: Date.now() - STARTED_AT,
      memory: memorySnapshot(),
      rooms: g.rooms,
      online_rooms: g.onlineRooms,
      peers: g.peers,
      waiters: g.waiters,
    });
    return;
  }
  if (req.method === 'GET' && pathname === '/internal/overview') {
    sendJson(res, 200, overviewBody());
    return;
  }
  if (req.method === 'GET' && pathname === '/internal/rooms') {
    sendJson(res, 200, roomsBody(url));
    return;
  }
  if (req.method === 'GET' && pathname === '/internal/events') {
    sendJson(res, 200, eventsBody(url));
    return;
  }
  if (req.method === 'GET' && pathname === '/internal/config') {
    sendJson(res, 200, {
      ok: true,
      version: VERSION,
      instance: INSTANCE,
      name: cfg.name,
      limits: limitsSummary(),
      console_url_configured: Boolean(cfg.consoleUrl),
      public_url_configured: Boolean(cfg.publicUrl),
    });
    return;
  }
  if (req.method === 'POST' && pathname === '/internal/rooms/kick') {
    readBody(req, 4096).then((body) => {
      if (body.error || !body.buffer) {
        sendJson(res, 400, { ok: false, error: 'invalid_request' });
        return;
      }
      let payload;
      try {
        payload = JSON.parse(body.buffer.toString('utf8'));
      } catch {
        sendJson(res, 400, { ok: false, error: 'invalid_json' });
        return;
      }
      const roomId = String((payload && payload.room) || '');
      if (!ROOM_ID_RE.test(roomId)) {
        sendJson(res, 400, { ok: false, error: 'invalid_room' });
        return;
      }
      const kicked = kickRoom(roomId);
      sendJson(res, 200, { ok: true, kicked });
    });
    return;
  }
  sendJson(res, 404, { ok: false, error: 'not_found', path: pathname });
}

server.on('clientError', (err, socket) => {
  inc('http_errors');
  if (socket.writable) socket.end('HTTP/1.1 400 Bad Request\r\nConnection: close\r\n\r\n');
  else socket.destroy();
});

// ============================================================================
// WebSocket
// ============================================================================

server.on('upgrade', (req, socket, head) => {
  const now = Date.now();
  inc('ws_upgrades');
  socket.on('error', () => {});

  let url;
  try {
    url = new URL(req.url, 'http://localhost');
  } catch {
    rejectUpgrade(socket, 400, 'Bad Request');
    return;
  }

  const key = req.headers['sec-websocket-key'];
  const upgrade = String(req.headers.upgrade || '').toLowerCase();
  if (url.pathname !== '/relay/ws' || !key || upgrade !== 'websocket') {
    inc('ws_rejected');
    rejectUpgrade(socket, 400, 'Bad Request');
    return;
  }
  if (req.headers['sec-websocket-version'] && String(req.headers['sec-websocket-version']) !== '13') {
    inc('ws_rejected');
    rejectUpgrade(socket, 426, 'Upgrade Required');
    return;
  }
  if (connections.size >= cfg.maxWsConnections) {
    inc('ws_rejected');
    pushEvent('ws_reject', 'connection limit reached', { severity: 'warn' });
    rejectUpgrade(socket, 503, 'Service Unavailable');
    return;
  }
  if (!rateAllow(`wsjoin:${clientIp(req)}`, cfg.wsJoinRateLimit, now)) {
    inc('ws_rejected');
    pushEvent('rate_limit', 'ws join rate limited', { severity: 'warn' });
    rejectUpgrade(socket, 429, 'Too Many Requests');
    return;
  }

  const accept = crypto.createHash('sha1').update(key + WS_GUID).digest('base64');
  socket.write(
    'HTTP/1.1 101 Switching Protocols\r\n' +
      'Upgrade: websocket\r\n' +
      'Connection: Upgrade\r\n' +
      `Sec-WebSocket-Accept: ${accept}\r\n\r\n`
  );
  socket.setNoDelay(true);

  connSeq += 1;
  inc('ws_connections');
  const conn = {
    id: `c${connSeq}`,
    socket,
    open: true,
    joined: false,
    role: '',
    roomId: '',
    buffer: Buffer.alloc(0),
    fragments: [],
    fragmentOpcode: 0,
    fragmentBytes: 0,
    lastPong: now,
    lastActivity: now,
    msgWindowStart: now,
    msgWindowCount: 0,
    closedAt: 0,
    ip: clientIp(req),
  };
  connections.add(conn);

  const joinTimer = setTimeout(() => {
    if (!conn.joined) {
      inc('join_timeouts');
      closeConn(conn, 1008, 'join timeout');
    }
  }, cfg.joinTimeoutMs);
  joinTimer.unref();
  conn.joinTimer = joinTimer;

  socket.on('data', (chunk) => {
    if (!conn.open) return;
    inc('bytes_ws_in', chunk.length);
    inc('bytes_in', chunk.length);
    conn.buffer = Buffer.concat([conn.buffer, chunk]);
    drainFrames(conn);
  });
  socket.on('close', () => cleanupConn(conn));
  socket.on('error', () => cleanupConn(conn));
  socket.on('end', () => cleanupConn(conn));

  if (head && head.length) {
    inc('bytes_ws_in', head.length);
    inc('bytes_in', head.length);
    conn.buffer = Buffer.concat([conn.buffer, head]);
    drainFrames(conn);
  }
});

function rejectUpgrade(socket, status, text) {
  try {
    socket.write(`HTTP/1.1 ${status} ${text}\r\nConnection: close\r\nContent-Length: 0\r\n\r\n`);
  } catch {}
  socket.destroy();
}

function cleanupConn(conn) {
  if (conn.closedAt) return;
  conn.closedAt = Date.now();
  conn.open = false;
  clearTimeout(conn.joinTimer);
  connections.delete(conn);
  if (conn.joined) {
    const room = rooms.get(conn.roomId);
    if (room) {
      room.peers.delete(conn);
      room.lastActive = Date.now();
      notifyPresence(room);
      trackGauges();
    }
  }
  inc('ws_closed');
}

function sendFrame(conn, opcode, payload) {
  if (!conn.open || conn.socket.destroyed) return false;
  if (conn.socket.writableLength > cfg.slowClientBytes) {
    inc('slow_client_closes');
    pushEvent('slow_client', 'write buffer exceeded, closing peer', { room: conn.roomId, role: conn.role, severity: 'warn' });
    closeConn(conn, 1013, 'slow client');
    return false;
  }
  const data = Buffer.isBuffer(payload) ? payload : Buffer.from(payload);
  const length = data.length;
  let header;
  if (length < 126) {
    header = Buffer.from([0x80 | opcode, length]);
  } else if (length < 65536) {
    header = Buffer.alloc(4);
    header[0] = 0x80 | opcode;
    header[1] = 126;
    header.writeUInt16BE(length, 2);
  } else {
    header = Buffer.alloc(10);
    header[0] = 0x80 | opcode;
    header[1] = 127;
    header.writeBigUInt64BE(BigInt(length), 2);
  }
  try {
    conn.socket.write(Buffer.concat([header, data]));
    inc('bytes_ws_out', header.length + length);
    inc('bytes_out', header.length + length);
    return true;
  } catch {
    cleanupConn(conn);
    return false;
  }
}

function sendText(conn, text) {
  return sendFrame(conn, 0x1, text);
}

function closeConn(conn, code, reason) {
  if (!conn.open) {
    cleanupConn(conn);
    return;
  }
  const reasonText = reason ? Buffer.from(String(reason), 'utf8').subarray(0, 123) : Buffer.alloc(0);
  const payload = Buffer.alloc(2 + reasonText.length);
  payload.writeUInt16BE(code, 0);
  reasonText.copy(payload, 2);
  // 写入关闭帧后置为不可用，避免继续广播
  const socket = conn.socket;
  if (!socket.destroyed) {
    try {
      const length = payload.length;
      let header;
      if (length < 126) header = Buffer.from([0x88, length]);
      else {
        header = Buffer.alloc(4);
        header[0] = 0x88;
        header[1] = 126;
        header.writeUInt16BE(length, 2);
      }
      socket.write(Buffer.concat([header, payload]));
    } catch {}
  }
  conn.open = false;
  cleanupConn(conn);
  try {
    socket.end();
  } catch {}
}

function drainFrames(conn) {
  while (conn.open) {
    const buf = conn.buffer;
    if (buf.length < 2) return;

    const fin = (buf[0] & 0x80) !== 0;
    const rsv = buf[0] & 0x70;
    const opcode = buf[0] & 0x0f;
    const masked = (buf[1] & 0x80) !== 0;
    let length = buf[1] & 0x7f;
    let offset = 2;

    if (rsv !== 0) {
      inc('invalid_frames');
      closeConn(conn, 1002, 'rsv bits set');
      return;
    }
    if (length === 126) {
      if (buf.length < 4) return;
      length = buf.readUInt16BE(2);
      offset = 4;
    } else if (length === 127) {
      if (buf.length < 10) return;
      const big = buf.readBigUInt64BE(2);
      if (big > BigInt(cfg.maxFrameBytes)) {
        inc('invalid_frames');
        closeConn(conn, 1009, 'frame too large');
        return;
      }
      length = Number(big);
      offset = 10;
    }
    if (length > cfg.maxFrameBytes) {
      inc('invalid_frames');
      closeConn(conn, 1009, 'frame too large');
      return;
    }
    const isControl = opcode >= 0x8;
    if (isControl && (!fin || length > 125)) {
      inc('invalid_frames');
      closeConn(conn, 1002, 'invalid control frame');
      return;
    }
    if (!masked) {
      // RFC 6455：客户端发往服务端的帧必须掩码
      inc('invalid_frames');
      closeConn(conn, 1002, 'unmasked frame');
      return;
    }

    const maskBytes = 4;
    if (buf.length < offset + maskBytes + length) return;

    let payload = buf.subarray(offset + maskBytes, offset + maskBytes + length);
    const mask = buf.subarray(offset, offset + 4);
    const unmasked = Buffer.allocUnsafe(length);
    for (let i = 0; i < length; i += 1) unmasked[i] = payload[i] ^ mask[i % 4];
    payload = unmasked;
    conn.buffer = buf.subarray(offset + maskBytes + length);
    conn.lastActivity = Date.now();
    handleFrame(conn, fin, opcode, payload);
  }
}

function handleFrame(conn, fin, opcode, payload) {
  if (opcode === 0x8) {
    let code = 1000;
    if (payload.length >= 2) {
      const received = payload.readUInt16BE(0);
      if (received >= 1000 && received <= 4999) code = received;
    }
    closeConn(conn, code);
    return;
  }
  if (opcode === 0x9) {
    sendFrame(conn, 0xa, payload);
    return;
  }
  if (opcode === 0xa) {
    conn.lastPong = Date.now();
    inc('ws_pongs');
    return;
  }
  if (opcode === 0x0) {
    if (!conn.fragmentOpcode) {
      inc('invalid_frames');
      closeConn(conn, 1002, 'unexpected continuation');
      return;
    }
    conn.fragmentBytes += payload.length;
    if (conn.fragmentBytes > cfg.maxFrameBytes) {
      inc('invalid_frames');
      closeConn(conn, 1009, 'message too large');
      return;
    }
    conn.fragments.push(payload);
    if (!fin) return;
    const full = Buffer.concat(conn.fragments);
    const first = conn.fragmentOpcode;
    conn.fragments = [];
    conn.fragmentOpcode = 0;
    conn.fragmentBytes = 0;
    handleMessage(conn, first, full);
    return;
  }
  if (opcode === 0x1 || opcode === 0x2) {
    if (conn.fragmentOpcode) {
      inc('invalid_frames');
      closeConn(conn, 1002, 'interleaved data frame');
      return;
    }
    if (!fin) {
      if (payload.length > cfg.maxFrameBytes) {
        inc('invalid_frames');
        closeConn(conn, 1009, 'message too large');
        return;
      }
      conn.fragments = [payload];
      conn.fragmentOpcode = opcode;
      conn.fragmentBytes = payload.length;
      return;
    }
    handleMessage(conn, opcode, payload);
    return;
  }
  inc('invalid_frames');
  closeConn(conn, 1002, 'unknown opcode');
}

function wsAllowMessage(conn) {
  const now = Date.now();
  if (now - conn.msgWindowStart >= cfg.rateWindowMs) {
    conn.msgWindowStart = now;
    conn.msgWindowCount = 0;
  }
  conn.msgWindowCount += 1;
  if (conn.msgWindowCount <= cfg.wsRateLimit) return true;
  inc('rate_limited');
  bumpSecond(now, 'errors');
  bumpMinute(now, 'errors');
  sendText(conn, JSON.stringify({ t: 'error', error: 'rate_limited' }));
  if (conn.msgWindowCount > cfg.wsRateLimit * 2) closeConn(conn, 1008, 'rate limited');
  return false;
}

function handleMessage(conn, opcode, payload) {
  if (opcode !== 0x1) {
    inc('ws_errors');
    closeConn(conn, 1003, 'text only');
    return;
  }
  let message;
  try {
    message = JSON.parse(payload.toString('utf8'));
  } catch {
    inc('ws_errors');
    closeConn(conn, 1007, 'invalid json');
    return;
  }
  if (!message || typeof message.t !== 'string') {
    inc('ws_errors');
    closeConn(conn, 1008, 'invalid message');
    return;
  }
  inc('ws_messages');
  if (!wsAllowMessage(conn)) return;

  if (!conn.joined) {
    if (message.t !== 'join') {
      inc('ws_join_rejected');
      inc('ws_errors');
      closeConn(conn, 1008, 'join first');
      return;
    }
    const roomId = String(message.room || '');
    const role = message.role;
    if (!ROOM_ID_RE.test(roomId) || (role !== 'server' && role !== 'client')) {
      inc('ws_join_rejected');
      inc('ws_errors');
      rejectReason('invalid_join');
      closeConn(conn, 1008, 'invalid join');
      return;
    }
    const existing = rooms.get(roomId);
    if (!existing && rooms.size >= cfg.maxRooms) {
      inc('ws_join_rejected');
      rejectReason('room_limit');
      sendText(conn, JSON.stringify({ t: 'error', error: 'room_limit' }));
      closeConn(conn, 1013, 'room limit');
      return;
    }
    const totalPeers = roomCount().peers;
    if (totalPeers >= cfg.maxPeers) {
      inc('ws_join_rejected');
      rejectReason('peer_limit');
      sendText(conn, JSON.stringify({ t: 'error', error: 'peer_limit' }));
      closeConn(conn, 1013, 'peer limit');
      return;
    }
    const room = getRoom(roomId);
    if (!room) {
      inc('ws_join_rejected');
      rejectReason('room_limit');
      closeConn(conn, 1013, 'room limit');
      return;
    }
    let roomPeers = 0;
    for (const p of room.peers) if (p.open) roomPeers += 1;
    if (roomPeers >= cfg.maxPeersPerRoom) {
      inc('ws_join_rejected');
      rejectReason('room_full');
      sendText(conn, JSON.stringify({ t: 'error', error: 'room_full' }));
      closeConn(conn, 1013, 'room full');
      return;
    }
    conn.joined = true;
    conn.role = role;
    conn.roomId = roomId;
    // 加入握手不占用消息限流额度
    conn.msgWindowStart = Date.now();
    conn.msgWindowCount = 0;
    room.peers.add(conn);
    room.joins += 1;
    room.lastActive = Date.now();
    inc('ws_join');
    lastJoinAt = Date.now();
    bumpSecond(Date.now(), 'joins');
    bumpMinute(Date.now(), 'joins');
    trackGauges();
    const online = roomStats(room);
    sendText(conn, JSON.stringify({ t: 'joined', room: roomId, seq: room.seq, online }));
    inc('presence_published');
    notifyPresence(room, conn);
    pushEvent('peer_join', `${role} joined`, { room: roomId, role });
    return;
  }

  if (message.t === 'ping') {
    inc('ws_pings');
    sendText(conn, JSON.stringify({ t: 'pong', ts: Date.now() }));
    return;
  }

  if (message.t === 'resume') {
    inc('ws_resume');
    const since = Number(message.since || 0);
    const room = rooms.get(conn.roomId);
    if (!room) return;
    const messages = room.buffer.filter((item) => item.seq > since);
    inc('replay_served');
    inc('replay_messages', messages.length);
    sendText(conn, JSON.stringify({ t: 'replay', seq: room.seq, messages }));
    return;
  }

  if (message.t === 'msg') {
    const now = Date.now();
    const room = rooms.get(conn.roomId);
    if (!room) return;
    const reason = validateEnvelope(message.envelope, conn.roomId, conn.role);
    if (reason) {
      room.errors += 1;
      rejectReason(reason);
      bumpSecond(now, 'errors');
      bumpMinute(now, 'errors');
      pushEvent('envelope_reject', reason, { room: conn.roomId, role: conn.role, severity: 'warn' });
      sendText(conn, JSON.stringify({ t: 'error', error: reason }));
      return;
    }
    acceptEnvelope(room, message.envelope, conn);
    return;
  }

  inc('ws_unknown');
  sendText(conn, JSON.stringify({ t: 'error', error: 'unknown_type' }));
}

// ============================================================================
// 保活、回收与状态持久化
// ============================================================================

function loadState() {
  if (!cfg.stateFile) return;
  try {
    if (!fs.existsSync(cfg.stateFile)) return;
    const raw = JSON.parse(fs.readFileSync(cfg.stateFile, 'utf8'));
    if (!raw || raw.version !== 1) return;
    if (raw.totals && typeof raw.totals === 'object') {
      for (const key of TOTALS_KEYS) {
        if (Number.isFinite(raw.totals[key])) totals[key] = Math.max(0, Math.trunc(raw.totals[key]));
      }
    }
    if (raw.reject_reasons && typeof raw.reject_reasons === 'object') {
      for (const [k, v] of Object.entries(raw.reject_reasons)) {
        if (Number.isFinite(v)) rejectReasons[k] = Math.max(0, Math.trunc(v));
      }
    }
    if (Number.isFinite(raw.latest_event_id)) lastEventId = Math.max(lastEventId, Math.trunc(raw.latest_event_id));
    boot.restarts_restored = Number.isFinite(raw.boot_count) ? raw.boot_count : 1;
  } catch (err) {
    pushEvent('server_start', `state restore skipped: ${err.message}`, { severity: 'warn' });
  }
}

function saveState() {
  if (!cfg.stateFile) return;
  const now = Date.now();
  const body = JSON.stringify({
    version: 1,
    saved_at: now,
    instance: INSTANCE,
    boot_count: boot.restarts_restored + 1,
    totals: { ...totals },
    reject_reasons: { ...rejectReasons },
    latest_event_id: lastEventId,
  });
  const tmp = `${cfg.stateFile}.${process.pid}.tmp`;
  try {
    fs.mkdirSync(path.dirname(cfg.stateFile), { recursive: true });
    fs.writeFileSync(tmp, body, 'utf8');
    fs.renameSync(tmp, cfg.stateFile);
  } catch (err) {
    try {
      fs.rmSync(tmp, { force: true });
    } catch {}
    pushEvent('server_start', `state save failed: ${err.message}`, { severity: 'warn' });
  }
}

const keepalive = setInterval(() => {
  const now = Date.now();
  for (const room of rooms.values()) {
    for (const peer of Array.from(room.peers)) {
      if (!peer.open) continue;
      if (now - peer.lastPong > cfg.pongTimeoutMs) {
        inc('keepalive_closes');
        pushEvent('peer_timeout', 'heartbeat timeout', { room: peer.roomId, role: peer.role, severity: 'warn' });
        closeConn(peer, 1001, 'heartbeat timeout');
        continue;
      }
      sendFrame(peer, 0x9, Buffer.alloc(0));
    }
  }
}, cfg.keepaliveMs);
keepalive.unref();

const sweeper = setInterval(() => {
  const now = Date.now();
  for (const [roomId, room] of rooms) {
    let openPeers = 0;
    for (const p of room.peers) if (p.open) openPeers += 1;
    if (openPeers === 0 && room.waiters.size === 0 && now - room.lastActive > cfg.roomTtlMs) {
      rooms.delete(roomId);
      inc('rooms_expired');
      pushEvent('room_expire', `idle ${Math.round((now - room.lastActive) / 1000)}s`, { room: roomId });
    }
  }
  // 未完成 join 的僵死连接
  for (const conn of Array.from(connections)) {
    if (!conn.joined && now - conn.lastActivity > cfg.joinTimeoutMs) {
      inc('join_timeouts');
      closeConn(conn, 1008, 'join timeout');
    }
  }
  pruneRateBuckets(now);
  trackGauges(now);
}, cfg.sweepMs);
sweeper.unref();

let stateTimer = null;
if (cfg.stateFile) {
  stateTimer = setInterval(saveState, cfg.stateSaveMs);
  stateTimer.unref();
}

// ============================================================================
// 启动与退出
// ============================================================================

let shuttingDown = false;

function shutdown(signal) {
  if (shuttingDown) return;
  shuttingDown = true;
  pushEvent('server_stop', `signal ${signal}`);
  clearInterval(keepalive);
  clearInterval(sweeper);
  if (stateTimer) clearInterval(stateTimer);
  for (const conn of Array.from(connections)) closeConn(conn, 1001, 'server shutting down');
  for (const room of rooms.values()) {
    for (const waiter of Array.from(room.waiters)) {
      clearTimeout(waiter.timer);
      room.waiters.delete(waiter);
      sendJson(waiter.res, 503, { ok: false, error: 'shutting_down' });
    }
  }
  saveState();
  const done = () => {
    saveState();
    process.exit(0);
  };
  server.close(done);
  if (typeof server.closeIdleConnections === 'function') server.closeIdleConnections();
  setTimeout(done, 3000).unref();
}

process.on('SIGTERM', () => shutdown('SIGTERM'));
process.on('SIGINT', () => shutdown('SIGINT'));
process.on('SIGHUP', () => {
  // 支持外部监管触发状态落盘（SIGHUP 不终止进程）
  saveState();
});
process.on('uncaughtException', (err) => {
  try {
    pushEvent('server_error', err && err.message ? err.message : 'uncaught exception', { severity: 'error' });
    saveState();
  } catch {}
  console.error('[relay] uncaught exception', err);
});
process.on('unhandledRejection', (err) => {
  console.error('[relay] unhandled rejection', err);
});

loadState();
server.listen(cfg.port, cfg.host, () => {
  pushEvent('server_start', `listening on ${cfg.host}:${cfg.port}`);
  console.log(`lunar bridging relay v${VERSION} listening on ${cfg.host}:${cfg.port} (instance ${INSTANCE.slice(0, 8)})`);
  trackGauges();
});