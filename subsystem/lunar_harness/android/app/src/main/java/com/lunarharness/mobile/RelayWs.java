package com.lunarharness.mobile;

import android.util.Base64;
import android.util.Log;

import java.io.ByteArrayOutputStream;
import java.io.EOFException;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.net.Socket;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;
import java.util.Locale;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.atomic.AtomicBoolean;

/**
 * 极简 WebSocket 客户端（仅支持文本帧与协议保活）。
 *
 * Android 没有可直接使用的 WebSocket 客户端（OkHttp 未引入），中继只需要
 * 「建连 → 收发 JSON 文本帧 → 回应 ping」这几件事，因此直接基于 TLS 套接字实现。
 */
final class RelayWs {

    interface Listener {
        /** 握手完成、读线程启动后回调；在这里发送 join。 */
        void onOpen(RelayWs connection);

        /** 收到一条完整文本消息。 */
        void onText(String text);

        /** 连接关闭（正常或异常），只会回调一次。 */
        void onClosed(String reason);
    }

    private static final String TAG = "LunarRelayWs";
    private static final int CONNECT_TIMEOUT_MS = 10000;
    private static final int READ_TIMEOUT_MS = 70000;
    private static final int MAX_FRAME_BYTES = 1024 * 1024;
    private static final SecureRandom RANDOM = new SecureRandom();

    private final String url;
    private final Listener listener;
    private final int maxFrameBytes;
    private final Object writeLock = new Object();
    private final CountDownLatch closedLatch = new CountDownLatch(1);
    private final AtomicBoolean notified = new AtomicBoolean();

    private Socket socket;
    private InputStream in;
    private OutputStream out;
    private volatile boolean closed;

    private ByteArrayOutputStream fragments;
    private int fragmentOpcode;

    RelayWs(String url, Listener listener) {
        this(url, listener, MAX_FRAME_BYTES);
    }

    /** 语音播报的 base64 音频可能超过中继帧上限，本地频道可单独放宽。 */
    RelayWs(String url, Listener listener, int maxFrameBytes) {
        this.url = url;
        this.listener = listener;
        this.maxFrameBytes = maxFrameBytes;
    }

    /** 建立连接并完成握手；返回时读线程已启动。 */
    void connect() throws IOException {
        URI uri = URI.create(url);
        String scheme = uri.getScheme() == null ? "wss" : uri.getScheme().toLowerCase(Locale.ROOT);
        boolean tls = scheme.equals("wss") || scheme.equals("https");
        String host = uri.getHost();
        if (host == null || host.isEmpty()) throw new IOException("远程桥接地址缺少主机名");
        int port = uri.getPort() > 0 ? uri.getPort() : (tls ? 443 : 80);

        Socket raw = new Socket();
        try {
            raw.connect(new InetSocketAddress(host, port), CONNECT_TIMEOUT_MS);
            raw.setTcpNoDelay(true);
            raw.setSoTimeout(READ_TIMEOUT_MS);
            socket = tls ? BackendTls.wrap(raw, host, port) : raw;
            in = socket.getInputStream();
            out = socket.getOutputStream();
            handshake(uri, host, port);
        } catch (IOException e) {
            Io.closeQuietly(raw);
            throw e;
        }

        Thread reader = new Thread(this::readLoop, "lunar-relay-read");
        reader.setDaemon(true);
        reader.start();
        listener.onOpen(this);
    }

    /** 阻塞直到连接关闭。 */
    void awaitClosed() {
        try {
            closedLatch.await();
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }

    void sendText(String text) throws IOException {
        sendFrame(0x1, text.getBytes(StandardCharsets.UTF_8));
    }

    void close() {
        closeInternal("已主动关闭");
    }

    // ==== 握手 ====

    private void handshake(URI uri, String host, int port) throws IOException {
        String path = uri.getRawPath();
        if (path == null || path.isEmpty()) path = "/";
        String query = uri.getRawQuery();
        if (query != null && !query.isEmpty()) path += "?" + query;

        byte[] nonce = new byte[16];
        RANDOM.nextBytes(nonce);
        // Sec-WebSocket-Key 必须是标准 Base64（含填充）编码的 16 字节随机数，
        // 后端 gorilla/websocket 会严格校验；URL-safe / 去填充的写法会被拒绝升级。
        String key = Base64.encodeToString(nonce, Base64.NO_WRAP);
        String request = "GET " + path + " HTTP/1.1\r\n"
                + "Host: " + host + ":" + port + "\r\n"
                + "Upgrade: websocket\r\n"
                + "Connection: Upgrade\r\n"
                + "Sec-WebSocket-Key: " + key + "\r\n"
                + "Sec-WebSocket-Version: 13\r\n\r\n";
        out.write(request.getBytes(StandardCharsets.ISO_8859_1));
        out.flush();

        String response = readHeader();
        if (!response.startsWith("HTTP/1.1 101") && !response.startsWith("HTTP/1.0 101")) {
            int lineEnd = response.indexOf("\r\n");
            String firstLine = lineEnd > 0 ? response.substring(0, lineEnd) : response;
            throw new IOException("远程中转拒绝握手：" + firstLine);
        }
    }

    private String readHeader() throws IOException {
        ByteArrayOutputStream buffer = new ByteArrayOutputStream(512);
        int matched = 0;
        int value;
        while ((value = in.read()) != -1) {
            buffer.write(value);
            if (value == '\r' && (matched == 0 || matched == 2)) {
                matched++;
            } else if (value == '\n' && (matched == 1 || matched == 3)) {
                matched++;
            } else {
                matched = value == '\r' ? 1 : 0;
            }
            if (matched == 4) return new String(buffer.toByteArray(), StandardCharsets.ISO_8859_1);
            if (buffer.size() > 64 * 1024) throw new IOException("远程中转握手响应过长");
        }
        throw new EOFException("远程中转在握手阶段断开");
    }

    // ==== 读 ====

    private void readLoop() {
        String reason = "连接已关闭";
        try {
            while (!closed) {
                int first = in.read();
                if (first < 0) throw new EOFException("连接被对端关闭");
                int second = in.read();
                if (second < 0) throw new EOFException("连接被对端关闭");

                boolean fin = (first & 0x80) != 0;
                int opcode = first & 0x0f;
                boolean masked = (second & 0x80) != 0;
                long length = second & 0x7f;
                if (length == 126) {
                    length = ((long) readByte() << 8) | readByte();
                } else if (length == 127) {
                    length = 0;
                    for (int i = 0; i < 8; i++) {
                        length = (length << 8) | readByte();
                    }
                }
                if (length < 0 || length > maxFrameBytes) {
                    throw new IOException("远程中转帧过大：" + length);
                }
                byte[] mask = masked ? readFully(4) : null;
                byte[] payload = readFully((int) length);
                if (mask != null) {
                    for (int i = 0; i < payload.length; i++) {
                        payload[i] ^= mask[i % 4];
                    }
                }
                handleFrame(fin, opcode, payload);
            }
        } catch (Exception e) {
            reason = e.getMessage() == null ? e.getClass().getSimpleName() : e.getMessage();
            Log.w(TAG, "远程中转连接断开：" + reason);
        } finally {
            closeInternal(reason);
        }
    }

    private void handleFrame(boolean fin, int opcode, byte[] payload) throws IOException {
        switch (opcode) {
            case 0x8:
                throw new EOFException("远程中转关闭了连接");
            case 0x9:
                sendFrame(0xa, payload);
                return;
            case 0xa:
                return;
            case 0x0:
                if (fragments == null) return;
                fragments.write(payload);
                if (!fin) return;
                byte[] full = fragments.toByteArray();
                int type = fragmentOpcode;
                fragments = null;
                fragmentOpcode = 0;
                if (type == 0x1) listener.onText(new String(full, StandardCharsets.UTF_8));
                return;
            case 0x1:
            case 0x2:
                if (!fin) {
                    fragments = new ByteArrayOutputStream();
                    fragmentOpcode = opcode;
                    fragments.write(payload);
                    return;
                }
                if (opcode == 0x1) listener.onText(new String(payload, StandardCharsets.UTF_8));
                return;
            default:
                // 不认识的帧类型直接忽略
        }
    }

    private int readByte() throws IOException {
        int value = in.read();
        if (value < 0) throw new EOFException("连接被对端关闭");
        return value;
    }

    private byte[] readFully(int length) throws IOException {
        byte[] data = new byte[length];
        int offset = 0;
        while (offset < length) {
            int count = in.read(data, offset, length - offset);
            if (count < 0) throw new EOFException("连接被对端关闭");
            offset += count;
        }
        return data;
    }

    // ==== 写 ====

    private void sendFrame(int opcode, byte[] payload) throws IOException {
        ByteArrayOutputStream frame = new ByteArrayOutputStream(payload.length + 14);
        frame.write(0x80 | opcode);
        int maskBit = 0x80;
        if (payload.length < 126) {
            frame.write(maskBit | payload.length);
        } else if (payload.length < 65536) {
            frame.write(maskBit | 126);
            frame.write((payload.length >> 8) & 0xff);
            frame.write(payload.length & 0xff);
        } else {
            frame.write(maskBit | 127);
            long length = payload.length;
            for (int shift = 56; shift >= 0; shift -= 8) {
                frame.write((int) ((length >> shift) & 0xff));
            }
        }
        byte[] mask = new byte[4];
        RANDOM.nextBytes(mask);
        frame.write(mask, 0, 4);
        for (int i = 0; i < payload.length; i++) {
            frame.write(payload[i] ^ mask[i % 4]);
        }
        synchronized (writeLock) {
            if (closed) throw new IOException("远程中转已关闭");
            out.write(frame.toByteArray());
            out.flush();
        }
    }

    // ==== 关闭 ====

    private void closeInternal(String reason) {
        closed = true;
        Io.closeQuietly(socket);
        if (notified.compareAndSet(false, true)) {
            try {
                listener.onClosed(reason);
            } catch (RuntimeException e) {
                Log.w(TAG, "关闭回调异常", e);
            }
            closedLatch.countDown();
        }
    }
}
