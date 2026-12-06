'use strict';

const http = require('node:http');
const crypto = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');

const HOST = '0.0.0.0';
const PORT = Number(process.env.PORT || 8000);
const WS_GUID = '258EAFA5-E914-47DA-95CA-C5AB0DC85B11';
const STARTED_AT = Date.now();
const INSTANCE = crypto.randomUUID();

// 房间只按密钥派生出的 room 标识路由，中转不持有密钥、不看明文
const ROOM_ID_RE = /^[A-Za-z0-9_-]{22}$/;
const MAX_ENVELOPE_CHARS = 400 * 1024;
const MAX_FRAME_BYTES = 600 * 1024;
const BUFFER_LIMIT = 200;
const ROOM_TTL_MS = 10 * 60 * 1000;
const JOIN_TIMEOUT_MS = 10000;

const page = fs.readFileSync(path.join(__dirname, 'public', 'index.html'));

/** room -> { peers:Set<conn>, buffer:[{seq,envelope}], seq, waiters:Set, lastActive } */
const rooms = new Map();
let connSeq = 0;

function getRoom(roomId) {
  let room = rooms.get(roomId);
  if (!room) {
    room = { id: roomId, peers: new Set(), buffer: [], seq: 0, waiters: new Set(), lastActive: Date.now() };
    rooms.set(roomId, room);
  }
  return room;
}

function sendJson(res, status, body) {
  if (res.writableEnded) return;
  res.writeHead(status, {
    'Content-Type': 'application/json; charset=utf-8',
    'Cache-Control': 'no-store',
    'Access-Control-Allow-Origin': '*'
  });
  res.end(JSON.stringify(body));
}

function roomStats(room) {
  const online = { server: false, client: false };
  for (const peer of room.peers) {
    if (peer.open) online[peer.role] = true;
  }
  return online;
}

function notifyPresence(room, except) {
  const online = roomStats(room);
  for (const role of ['server', 'client']) {
    const other = role === 'server' ? 'client' : 'server';
    const frame = JSON.stringify({ t: 'peer', role: other, online: online[other] });
    for (const peer of room.peers) {
      if (peer === except || !peer.open || peer.role !== role) continue;
      sendText(peer, frame);
    }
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
  if (typeof envelope.env !== 'string' || envelope.env.length < 16 || envelope.env.length > MAX_ENVELOPE_CHARS) return 'invalid_env';
  return '';
}

function flushWaiters(room) {
  for (const waiter of Array.from(room.waiters)) {
    if (room.seq <= waiter.since) continue;
    clearTimeout(waiter.timer);
    room.waiters.delete(waiter);
    sendJson(waiter.res, 200, {
      ok: true,
      now: room.seq,
      messages: room.buffer.filter((item) => item.seq > waiter.since)
    });
  }
}

function acceptEnvelope(room, envelope, exceptConn) {
  const seq = room.seq + 1;
  room.seq = seq;
  room.buffer.push({ seq, envelope });
  if (room.buffer.length > BUFFER_LIMIT) room.buffer.shift();
  room.lastActive = Date.now();

  const frame = JSON.stringify({ t: 'msg', seq, envelope });
  for (const peer of room.peers) {
    if (!peer.open || peer === exceptConn) continue;
    sendText(peer, frame);
  }
  flushWaiters(room);
  return seq;
}

// ===== HTTP =====
const server = http.createServer((req, res) => {
  let url;
  try {
    url = new URL(req.url, 'http://localhost');
  } catch {
    res.writeHead(400);
    res.end('bad request');
    return;
  }

  if (req.method === 'OPTIONS') {
    res.writeHead(204, {
      'Access-Control-Allow-Origin': '*',
      'Access-Control-Allow-Methods': 'GET,POST,OPTIONS',
      'Access-Control-Allow-Headers': 'Content-Type'
    });
    res.end();
    return;
  }

  if (req.method === 'GET' && (url.pathname === '/' || url.pathname === '/index.html')) {
    res.writeHead(200, {
      'Content-Type': 'text/html; charset=utf-8',
      'Cache-Control': 'no-store'
    });
    res.end(page);
    return;
  }

  if (req.method === 'GET' && url.pathname === '/api/ping') {
    let peers = 0;
    for (const room of rooms.values()) {
      for (const peer of room.peers) if (peer.open) peers += 1;
    }
    sendJson(res, 200, {
      ok: true,
      uptime_ms: Date.now() - STARTED_AT,
      node: process.version,
      instance: INSTANCE,
      rooms: rooms.size,
      peers,
      transports: { websocket: true, long_poll: true, sse: false }
    });
    return;
  }

  if (req.method === 'POST' && url.pathname === '/relay/send') {
    const chunks = [];
    let size = 0;
    let rejected = false;
    req.on('data', (chunk) => {
      if (rejected) return;
      size += chunk.length;
      if (size > MAX_ENVELOPE_CHARS + 8192) {
        rejected = true;
        sendJson(res, 413, { ok: false, error: 'packet_too_large' });
        req.destroy();
        return;
      }
      chunks.push(chunk);
    });
    req.on('end', () => {
      if (rejected) return;
      let payload;
      try {
        payload = JSON.parse(Buffer.concat(chunks).toString('utf8'));
      } catch {
        sendJson(res, 400, { ok: false, error: 'invalid_json' });
        return;
      }
      if (!payload || !ROOM_ID_RE.test(String(payload.room || ''))) {
        sendJson(res, 400, { ok: false, error: 'invalid_room' });
        return;
      }
      const reason = validateEnvelope(payload.envelope, payload.room, '');
      if (reason) {
        sendJson(res, 400, { ok: false, error: reason });
        return;
      }
      const room = getRoom(payload.room);
      const seq = acceptEnvelope(room, payload.envelope, null);
      sendJson(res, 200, { ok: true, seq });
    });
    return;
  }

  if (req.method === 'GET' && url.pathname === '/relay/poll') {
    const roomId = String(url.searchParams.get('room') || '');
    if (!ROOM_ID_RE.test(roomId)) {
      sendJson(res, 400, { ok: false, error: 'invalid_room' });
      return;
    }
    const since = Number(url.searchParams.get('since') || 0);
    const waitMs = Math.min(25000, Math.max(0, Number(url.searchParams.get('wait') || 8000)));
    if (!Number.isFinite(since) || since < 0) {
      sendJson(res, 400, { ok: false, error: 'invalid_since' });
      return;
    }
    const room = getRoom(roomId);
    room.lastActive = Date.now();
    const pending = room.buffer.filter((item) => item.seq > since);
    if (pending.length || waitMs === 0) {
      sendJson(res, 200, { ok: true, now: room.seq, messages: pending });
      return;
    }
    const waiter = { res, since, timer: 0 };
    room.waiters.add(waiter);
    waiter.timer = setTimeout(() => {
      room.waiters.delete(waiter);
      sendJson(res, 200, { ok: true, now: room.seq, messages: [] });
    }, waitMs);
    req.on('close', () => {
      clearTimeout(waiter.timer);
      room.waiters.delete(waiter);
    });
    return;
  }

  if (req.method === 'GET' && url.pathname === '/relay/status') {
    const roomId = String(url.searchParams.get('room') || '');
    if (!ROOM_ID_RE.test(roomId)) {
      sendJson(res, 400, { ok: false, error: 'invalid_room' });
      return;
    }
    const room = getRoom(roomId);
    const online = roomStats(room);
    sendJson(res, 200, { ok: true, now: room.seq, online });
    return;
  }

  sendJson(res, 404, { ok: false, error: 'not_found', path: url.pathname });
});

// ===== WebSocket =====
server.on('upgrade', (req, socket, head) => {
  let url;
  try {
    url = new URL(req.url, 'http://localhost');
  } catch {
    socket.destroy();
    return;
  }
  const key = req.headers['sec-websocket-key'];
  const upgrade = String(req.headers.upgrade || '').toLowerCase();
  if (url.pathname !== '/relay/ws' || !key || upgrade !== 'websocket') {
    socket.write('HTTP/1.1 400 Bad Request\r\nConnection: close\r\n\r\n');
    socket.destroy();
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
  const conn = {
    id: 'c' + connSeq,
    socket,
    open: true,
    joined: false,
    role: '',
    roomId: '',
    buffer: Buffer.alloc(0),
    fragments: [],
    fragmentOpcode: 0,
    lastPong: Date.now()
  };

  const joinTimer = setTimeout(() => {
    if (!conn.joined) closeConn(conn, 1008);
  }, JOIN_TIMEOUT_MS);
  joinTimer.unref();

  const cleanup = () => {
    if (!conn.open) return;
    conn.open = false;
    clearTimeout(joinTimer);
    if (conn.joined) {
      const room = rooms.get(conn.roomId);
      if (room) {
        room.peers.delete(conn);
        room.lastActive = Date.now();
        notifyPresence(room);
      }
    }
  };

  socket.on('data', (chunk) => {
    conn.buffer = Buffer.concat([conn.buffer, chunk]);
    drainFrames(conn);
  });
  socket.on('close', cleanup);
  socket.on('error', cleanup);
  socket.on('end', cleanup);

  if (head && head.length) {
    conn.buffer = Buffer.concat([conn.buffer, head]);
    drainFrames(conn);
  }
});

function sendFrame(conn, opcode, payload) {
  if (!conn.open) return;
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
  } catch {
    conn.open = false;
  }
}

function sendText(conn, text) {
  sendFrame(conn, 0x1, text);
}

function closeConn(conn, code) {
  if (!conn.open) return;
  const payload = Buffer.alloc(2);
  payload.writeUInt16BE(code, 0);
  sendFrame(conn, 0x8, payload);
  conn.open = false;
  if (conn.joined) {
    const room = rooms.get(conn.roomId);
    if (room) {
      room.peers.delete(conn);
      notifyPresence(room);
    }
  }
  try {
    conn.socket.end();
  } catch {}
}

function drainFrames(conn) {
  while (conn.open) {
    const buf = conn.buffer;
    if (buf.length < 2) return;

    const fin = (buf[0] & 0x80) !== 0;
    const opcode = buf[0] & 0x0f;
    const masked = (buf[1] & 0x80) !== 0;
    let length = buf[1] & 0x7f;
    let offset = 2;

    if (length === 126) {
      if (buf.length < 4) return;
      length = buf.readUInt16BE(2);
      offset = 4;
    } else if (length === 127) {
      if (buf.length < 10) return;
      const big = buf.readBigUInt64BE(2);
      if (big > BigInt(MAX_FRAME_BYTES)) {
        closeConn(conn, 1009);
        return;
      }
      length = Number(big);
      offset = 10;
    }
    if (length > MAX_FRAME_BYTES) {
      closeConn(conn, 1009);
      return;
    }

    const maskBytes = masked ? 4 : 0;
    if (buf.length < offset + maskBytes + length) return;

    let payload = buf.subarray(offset + maskBytes, offset + maskBytes + length);
    if (masked) {
      const mask = buf.subarray(offset, offset + 4);
      const unmasked = Buffer.allocUnsafe(length);
      for (let i = 0; i < length; i += 1) unmasked[i] = payload[i] ^ mask[i % 4];
      payload = unmasked;
    }
    conn.buffer = buf.subarray(offset + maskBytes + length);
    handleFrame(conn, fin, opcode, payload);
  }
}

function handleFrame(conn, fin, opcode, payload) {
  if (opcode === 0x8) {
    closeConn(conn, 1000);
    return;
  }
  if (opcode === 0x9) {
    sendFrame(conn, 0xa, payload);
    return;
  }
  if (opcode === 0xa) {
    conn.lastPong = Date.now();
    return;
  }
  if (opcode === 0x0) {
    conn.fragments.push(payload);
    if (!fin) return;
    const full = Buffer.concat(conn.fragments);
    const first = conn.fragmentOpcode;
    conn.fragments = [];
    conn.fragmentOpcode = 0;
    handleMessage(conn, first, full);
    return;
  }
  if (opcode === 0x1 || opcode === 0x2) {
    if (!fin) {
      conn.fragments = [payload];
      conn.fragmentOpcode = opcode;
      return;
    }
    handleMessage(conn, opcode, payload);
  }
}

function handleMessage(conn, opcode, payload) {
  if (opcode !== 0x1) {
    closeConn(conn, 1003);
    return;
  }
  let message;
  try {
    message = JSON.parse(payload.toString('utf8'));
  } catch {
    closeConn(conn, 1007);
    return;
  }
  if (!message || typeof message.t !== 'string') {
    closeConn(conn, 1008);
    return;
  }

  if (!conn.joined) {
    if (message.t !== 'join') {
      closeConn(conn, 1008);
      return;
    }
    const roomId = String(message.room || '');
    const role = message.role;
    if (!ROOM_ID_RE.test(roomId) || (role !== 'server' && role !== 'client')) {
      closeConn(conn, 1008);
      return;
    }
    conn.joined = true;
    conn.role = role;
    conn.roomId = roomId;
    const room = getRoom(roomId);
    room.peers.add(conn);
    room.lastActive = Date.now();
    const online = roomStats(room);
    sendText(conn, JSON.stringify({ t: 'joined', room: roomId, seq: room.seq, online }));
    notifyPresence(room, conn);
    return;
  }

  if (message.t === 'ping') {
    sendText(conn, JSON.stringify({ t: 'pong', ts: Date.now() }));
    return;
  }

  if (message.t === 'resume') {
    const since = Number(message.since || 0);
    const room = rooms.get(conn.roomId);
    if (!room) return;
    sendText(conn, JSON.stringify({
      t: 'replay',
      seq: room.seq,
      messages: room.buffer.filter((item) => item.seq > since)
    }));
    return;
  }

  if (message.t === 'msg') {
    const room = rooms.get(conn.roomId);
    if (!room) return;
    const reason = validateEnvelope(message.envelope, conn.roomId, conn.role);
    if (reason) {
      sendText(conn, JSON.stringify({ t: 'error', error: reason }));
      return;
    }
    acceptEnvelope(room, message.envelope, conn);
    return;
  }

  sendText(conn, JSON.stringify({ t: 'error', error: 'unknown_type' }));
}

// ===== 保活与房间回收 =====
const keepalive = setInterval(() => {
  const now = Date.now();
  for (const room of rooms.values()) {
    for (const peer of room.peers) {
      if (!peer.open) continue;
      if (now - peer.lastPong > 75000) {
        closeConn(peer, 1001);
        continue;
      }
      sendFrame(peer, 0x9, Buffer.alloc(0));
    }
  }
}, 25000);
keepalive.unref();

const sweeper = setInterval(() => {
  const now = Date.now();
  for (const [roomId, room] of rooms) {
    if (room.peers.size === 0 && now - room.lastActive > ROOM_TTL_MS) {
      rooms.delete(roomId);
    }
  }
}, 60000);
sweeper.unref();

server.listen(PORT, HOST, () => {
  console.log(`lunar bridging relay listening on ${HOST}:${PORT}`);
});

process.on('SIGTERM', () => {
  clearInterval(keepalive);
  clearInterval(sweeper);
  for (const room of rooms.values()) {
    for (const peer of room.peers) closeConn(peer, 1001);
  }
  server.close(() => process.exit(0));
});
