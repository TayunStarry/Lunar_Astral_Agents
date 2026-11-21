package com.lunarharness.mobile;

import android.content.Context;
import android.util.Log;

import org.json.JSONException;
import org.json.JSONObject;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * 远程桥接客户端。
 *
 * 进程内单例：配置了「远程桥接地址 + 身份密钥」后，以 client 角色加入中继房间，
 * 并在中继与电脑端之间建立端到端加密的 TCP 隧道。所有局域网请求经隧道转发到
 * 电脑端的 HTTP 服务，因此 WebSocket、Range 请求、二进制资源都保持原样。
 */
final class RemoteBridge {

    interface ProbeCallback {
        void onResult(boolean ok, String detail);
    }

    private static final String TAG = "LunarRemoteBridge";
    private static final RemoteBridge INSTANCE = new RemoteBridge();

    private final Object lock = new Object();
    private Worker worker;
    private String relayUrl = "";
    private String key = "";

    private volatile boolean connected;
    private volatile boolean serverOnline;
    private volatile String lastError = "";

    private RemoteBridge() {
    }

    static RemoteBridge get() {
        return INSTANCE;
    }

    /** 读取当前配置并按需启停工作线程；配置未变时不做任何事。 */
    void refresh(Context context) {
        String relay = BackendConfig.getRelay(context);
        String secret = BackendConfig.getRelayKey(context);
        synchronized (lock) {
            if (worker != null && relay.equals(relayUrl) && secret.equals(key)) return;
            stopWorkerLocked();
            relayUrl = relay;
            key = secret;
            if (relay.isEmpty() || secret.isEmpty()) return;
            worker = new Worker(relay, secret);
            worker.start();
        }
    }

    void shutdown() {
        synchronized (lock) {
            stopWorkerLocked();
            relayUrl = "";
            key = "";
        }
    }

    private void stopWorkerLocked() {
        if (worker != null) {
            worker.shutdown();
            worker = null;
        }
        connected = false;
        serverOnline = false;
    }

    /** 连接状态说明，供顶部提示条展示。 */
    String statusText(Context context) {
        if (!BackendConfig.remoteEnabled(context)) return "未配置远程桥接";
        if (connected) {
            return serverOnline ? "远程中转已连接，电脑端在线" : "远程中转已连接，等待电脑端上线…";
        }
        String error = lastError;
        return error.isEmpty() ? "正在连接远程中转…" : "远程中转未连接：" + error;
    }

    /** 打开一条隧道流；未连接时最多等待 8 秒。 */
    BackendProxy.Upstream openStream() throws IOException {
        Worker current;
        synchronized (lock) {
            current = worker;
        }
        if (current == null) throw new IOException("远程桥接未配置");
        return current.openStream();
    }

    /**
     * 用给定地址与密钥做一次真实握手（不影响当前连接），供设置页「测试连接」。
     */
    static void probe(final String relay, final String secret, final ProbeCallback callback) {
        Thread thread = new Thread(() -> {
            RelayWs ws = null;
            try {
                final RelayCrypto.Keys keys = RelayCrypto.derive(secret);
                final CountDownLatch latch = new CountDownLatch(1);
                final AtomicBoolean joined = new AtomicBoolean();
                final AtomicBoolean online = new AtomicBoolean();
                final String[] note = {""};

                ws = new RelayWs(relay, new RelayWs.Listener() {
                    @Override
                    public void onOpen(RelayWs connection) {
                        try {
                            connection.sendText("{\"t\":\"join\",\"room\":\"" + keys.room
                                    + "\",\"role\":\"client\"}");
                        } catch (IOException e) {
                            note[0] = describe(e);
                            latch.countDown();
                        }
                    }

                    @Override
                    public void onText(String text) {
                        try {
                            JSONObject frame = new JSONObject(text);
                            String type = frame.optString("t");
                            if ("joined".equals(type)) {
                                joined.set(true);
                                JSONObject state = frame.optJSONObject("online");
                                online.set(state != null && state.optBoolean("server"));
                                latch.countDown();
                            } else if ("error".equals(type)) {
                                note[0] = frame.optString("error");
                                latch.countDown();
                            }
                        } catch (JSONException ignored) {
                            // 非 JSON 帧直接忽略
                        }
                    }

                    @Override
                    public void onClosed(String reason) {
                        note[0] = reason;
                        latch.countDown();
                    }
                });
                ws.connect();

                if (!latch.await(8, TimeUnit.SECONDS)) {
                    callback.onResult(false, "远程中转握手超时（8 秒），请检查地址与网络");
                } else if (!joined.get()) {
                    callback.onResult(false, "远程中转握手失败：" + note[0]);
                } else if (online.get()) {
                    callback.onResult(true, "远程中转握手成功（房间 " + keys.room + "），电脑端在线");
                } else {
                    callback.onResult(true, "远程中转握手成功（房间 " + keys.room + "），电脑端暂未上线");
                }
            } catch (Exception e) {
                callback.onResult(false, "远程中转握手失败：" + describe(e));
            } finally {
                if (ws != null) ws.close();
            }
        }, "lunar-relay-probe");
        thread.setDaemon(true);
        thread.start();
    }

    private static String describe(Exception e) {
        String message = e.getMessage();
        return message == null || message.isEmpty() ? e.getClass().getSimpleName() : message;
    }

    // ==== 工作线程：连接、重连、隧道分发 ====

    final class Worker implements RelayWs.Listener, TunnelStream.Sender {
        private final String workerRelay;
        private final String workerKey;
        /** 本机连接标识：同一房间允许多台设备，服务端据此只把响应发给对应设备。 */
        private final String clientId = RelayCrypto.newId();
        private final Object stateLock = new Object();
        private final Map<Integer, TunnelStream> streams = new ConcurrentHashMap<>();
        private final AtomicInteger nextStreamId = new AtomicInteger(1);
        private final AtomicBoolean running = new AtomicBoolean(true);

        private RelayWs connection;
        private RelayCrypto.Keys keys;
        private String room;
        private Thread thread;

        Worker(String relay, String secret) {
            this.workerRelay = relay;
            this.workerKey = secret;
        }

        void start() {
            thread = new Thread(this::run, "lunar-relay");
            thread.setDaemon(true);
            thread.start();
        }

        void shutdown() {
            running.set(false);
            closeConnection();
            failAll("远程桥接已停止");
            Thread current = thread;
            if (current != null) current.interrupt();
        }

        BackendProxy.Upstream openStream() throws IOException {
            waitConnected(8000);
            int id = nextStreamId.getAndIncrement();
            TunnelStream stream = new TunnelStream(this, id, () -> streams.remove(id));
            streams.put(id, stream);
            if (!sendTunnel("open", id, null, 0)) {
                streams.remove(id);
                stream.reset("远程中转发送失败");
                throw new IOException("远程中转发送失败");
            }
            return stream;
        }

        private void waitConnected(long timeoutMs) throws IOException {
            long deadline = System.currentTimeMillis() + timeoutMs;
            while (System.currentTimeMillis() < deadline) {
                if (connected) return;
                try {
                    Thread.sleep(50);
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                    throw new IOException("等待远程中转被中断", e);
                }
            }
            String error = lastError;
            throw new IOException(error.isEmpty() ? "远程中转尚未连接" : error);
        }

        private void run() {
            long backoff = 1000;
            while (running.get()) {
                try {
                    keys = RelayCrypto.derive(workerKey);
                    room = keys.room;
                    RelayWs ws = new RelayWs(workerRelay, this);
                    synchronized (stateLock) {
                        connection = ws;
                    }
                    ws.connect();
                    backoff = 1000;
                    ws.awaitClosed();
                } catch (Exception e) {
                    lastError = describe(e);
                    Log.w(TAG, "远程桥接连接失败：" + lastError);
                }

                connected = false;
                serverOnline = false;
                closeConnection();
                failAll("远程中转连接已断开");
                if (!running.get()) return;
                try {
                    Thread.sleep(backoff);
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                    return;
                }
                backoff = Math.min(backoff * 2, 30000);
            }
        }

        private void closeConnection() {
            RelayWs ws;
            synchronized (stateLock) {
                ws = connection;
                connection = null;
            }
            if (ws != null) ws.close();
        }

        private void failAll(String reason) {
            for (Map.Entry<Integer, TunnelStream> entry : streams.entrySet()) {
                entry.getValue().reset(reason);
            }
            streams.clear();
        }

        // ==== RelayWs.Listener ====

        @Override
        public void onOpen(RelayWs ws) {
            try {
                ws.sendText("{\"t\":\"join\",\"room\":\"" + room + "\",\"role\":\"client\"}");
            } catch (IOException e) {
                lastError = describe(e);
                ws.close();
            }
        }

        @Override
        public void onText(String text) {
            try {
                JSONObject frame = new JSONObject(text);
                String type = frame.optString("t");
                switch (type) {
                    case "joined":
                        connected = true;
                        lastError = "";
                        JSONObject state = frame.optJSONObject("online");
                        serverOnline = state != null && state.optBoolean("server");
                        // 声明本机连接标识：电脑端会清理该标识下的旧流，响应也只发给本机
                        sendTunnel("hello", 0, null, 0);
                        break;
                    case "peer":
                        if ("server".equals(frame.optString("role"))) {
                            serverOnline = frame.optBoolean("online");
                        }
                        break;
                    case "msg":
                        JSONObject envelope = frame.optJSONObject("envelope");
                        if (envelope != null) handleEnvelope(envelope);
                        break;
                    case "error":
                        lastError = frame.optString("error");
                        break;
                    default:
                        // pong / replay 等无需处理
                }
            } catch (JSONException e) {
                Log.w(TAG, "远程中转帧解析失败", e);
            }
        }

        @Override
        public void onClosed(String reason) {
            if (reason != null && !reason.isEmpty()) lastError = reason;
        }

        // ==== 信封与隧道帧 ====

        private void handleEnvelope(JSONObject envelope) {
            try {
                if (envelope.optInt("v") != 1) return;
                if (!room.equals(envelope.optString("room"))) return;
                String from = envelope.optString("from");
                if (!"server".equals(from)) return;

                long ts = envelope.optLong("ts");
                byte[] iv = RelayCrypto.unb64(envelope.optString("iv"));
                byte[] body = RelayCrypto.unb64(envelope.optString("env"));
                byte[] plain = RelayCrypto.open(keys.enc, RelayCrypto.aad(room, from, ts), iv, body);
                JSONObject frame = new JSONObject(new String(plain, StandardCharsets.UTF_8));
                handleTunnel(frame);
            } catch (GeneralSecurityException e) {
                lastError = "远程消息解密失败";
                Log.w(TAG, "远程消息解密失败", e);
            } catch (JSONException | IllegalArgumentException e) {
                lastError = "远程消息格式非法";
                Log.w(TAG, "远程消息格式非法", e);
            }
        }

        private void handleTunnel(JSONObject frame) {
            String kind = frame.optString("k");
            // 同一房间的其他设备会收到同样的广播，非本机流直接忽略
            if (!clientId.equals(frame.optString("cid"))) return;
            int sid = frame.optInt("sid", -1);
            if (sid < 0) return;
            TunnelStream stream = streams.get(sid);
            switch (kind) {
                case "data":
                    if (stream == null) {
                        sendTunnel("rst", sid, null, 0);
                        return;
                    }
                    try {
                        stream.enqueue(RelayCrypto.unb64(frame.optString("b")));
                    } catch (IllegalArgumentException e) {
                        sendTunnel("rst", sid, null, 0);
                    }
                    break;
                case "fin":
                    if (stream != null) stream.remoteFin();
                    break;
                case "ack":
                    if (stream != null) stream.addCredit(frame.optLong("n"));
                    break;
                case "rst":
                    if (stream != null) stream.reset("电脑端已关闭该连接");
                    break;
                default:
                    // 未知帧类型忽略
            }
        }

        // ==== TunnelStream.Sender ====

        @Override
        public boolean sendTunnel(String kind, int sid, byte[] body, long credit) {
            RelayCrypto.Keys currentKeys = keys;
            String currentRoom = room;
            RelayWs ws;
            synchronized (stateLock) {
                ws = connection;
            }
            if (currentKeys == null || currentRoom == null || ws == null) return false;
            try {
                JSONObject frame = new JSONObject();
                frame.put("k", kind);
                frame.put("cid", clientId);
                frame.put("sid", sid);
                if (body != null) frame.put("b", RelayCrypto.b64(body));
                if (credit > 0) frame.put("n", credit);

                long ts = System.currentTimeMillis();
                String from = "client";
                RelayCrypto.Sealed sealed = RelayCrypto.seal(
                        currentKeys.enc, RelayCrypto.aad(currentRoom, from, ts),
                        frame.toString().getBytes(StandardCharsets.UTF_8));

                JSONObject envelope = new JSONObject();
                envelope.put("v", 1);
                envelope.put("room", currentRoom);
                envelope.put("from", from);
                envelope.put("ts", ts);
                envelope.put("id", RelayCrypto.newId());
                envelope.put("iv", RelayCrypto.b64(sealed.iv));
                envelope.put("env", RelayCrypto.b64(sealed.body));

                JSONObject message = new JSONObject();
                message.put("t", "msg");
                message.put("envelope", envelope);
                ws.sendText(message.toString());
                return true;
            } catch (IOException | GeneralSecurityException | JSONException e) {
                lastError = describe(e);
                closeConnection();
                return false;
            }
        }
    }
}
