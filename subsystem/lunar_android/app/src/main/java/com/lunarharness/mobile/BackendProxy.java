package com.lunarharness.mobile;

import android.util.Log;

import java.io.Closeable;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.net.Socket;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.util.Locale;

/**
 * 后端转发器。
 *
 * 把本地容器的请求原样交给后端：改写 Host / Origin（后端 /ws 按同源校验 Origin），
 * 其余头与正文逐字节转发；WebSocket 升级后转为双向字节隧道，帧不再解析。
 *
 * 局域网直连与远程桥接共用同一套转发逻辑：前者是真实 TCP 套接字，
 * 后者是经中继的加密隧道（{@link TunnelStream}）。
 */
final class BackendProxy {

    interface Upstream extends Closeable {
        InputStream in() throws IOException;

        OutputStream out() throws IOException;

        @Override
        void close();
    }

    private static final String TAG = "LunarBackendProxy";
    private static final int CONNECT_TIMEOUT_MS = 8000;
    private static final int COPY_BUFFER = 16 * 1024;
    /** 远程桥接模式下用于构造 Host / Origin 的本机默认地址（与后端 BasicPort 一致）。 */
    private static final int DEFAULT_PORT = 36789;

    private final String backendUrl;
    private final boolean remote;

    BackendProxy(String backendUrl, boolean remote) {
        this.backendUrl = backendUrl;
        this.remote = remote;
    }

    /** 打开上游连接；远程桥接不可用或地址为空时返回 null。 */
    Upstream open() {
        if (remote) {
            try {
                return RemoteBridge.get().openStream();
            } catch (IOException e) {
                Log.w(TAG, "远程桥接不可用: " + e.getMessage());
                return null;
            }
        }
        if (backendUrl == null || backendUrl.isEmpty()) return null;
        try {
            URI uri = URI.create(backendUrl);
            String host = uri.getHost();
            if (host == null || host.isEmpty()) return null;
            int port = uri.getPort() > 0 ? uri.getPort() : defaultPort(uri.getScheme());

            Socket socket = new Socket();
            socket.connect(new InetSocketAddress(host, port), CONNECT_TIMEOUT_MS);
            socket.setTcpNoDelay(true);
            socket.setSoTimeout(0);
            // 局域网共享入口是自签名 HTTPS，握手用应用内的信任策略完成
            if ("https".equalsIgnoreCase(uri.getScheme())) {
                try {
                    return new TcpUpstream(BackendTls.wrap(socket, host, port));
                } catch (IOException e) {
                    Io.closeQuietly(socket);
                    throw e;
                }
            }
            return new TcpUpstream(socket);
        } catch (Exception e) {
            Log.w(TAG, "连接局域网后端失败: " + backendUrl, e);
            return null;
        }
    }

    /** 转发一次请求，直到任一方向关闭（普通 HTTP 与 WebSocket 同一条路径）。 */
    void forward(Socket client, InputStream clientIn, Upstream upstream,
                 RequestLine request, byte[] rawHeader) throws IOException {
        OutputStream upstreamOut = upstream.out();
        upstreamOut.write(buildHead(request, rawHeader));
        upstreamOut.flush();

        Thread uplink = new Thread(
                () -> pump(clientIn, upstreamOut, client, upstream), "lunar-uplink");
        uplink.setDaemon(true);
        uplink.start();

        pump(upstream.in(), client.getOutputStream(), upstream, client);
    }

    private byte[] buildHead(RequestLine request, byte[] rawHeader) {
        String headerText = new String(rawHeader, StandardCharsets.ISO_8859_1);
        int firstLineEnd = headerText.indexOf("\r\n");
        // 远程桥接且未填写局域网地址时，用本机服务自身的 origin 通过后端同源校验
        String origin = backendUrl == null || backendUrl.isEmpty()
                ? "http://127.0.0.1:" + DEFAULT_PORT
                : backendUrl;
        URI uri = URI.create(origin);
        int port = uri.getPort() > 0 ? uri.getPort() : defaultPort(uri.getScheme());

        StringBuilder head = new StringBuilder(512);
        head.append(request.method).append(' ').append(request.target).append(" HTTP/1.1\r\n");
        head.append("Host: ").append(uri.getHost()).append(':').append(port).append("\r\n");

        String[] lines = headerText.substring(firstLineEnd + 2).split("\r\n");
        for (String line : lines) {
            if (line.isEmpty()) continue;
            int colon = line.indexOf(':');
            if (colon <= 0) continue;
            String name = line.substring(0, colon).trim().toLowerCase(Locale.ROOT);
            // Host / Origin 由代理重写，连接语义也由代理决定
            if (name.equals("host") || name.equals("origin")
                    || name.equals("connection") || name.equals("proxy-connection")) {
                continue;
            }
            head.append(line).append("\r\n");
        }
        head.append("Origin: ").append(origin).append("\r\n");
        head.append("Connection: ").append(request.webSocketUpgrade ? "Upgrade" : "close").append("\r\n");
        head.append("\r\n");
        return head.toString().getBytes(StandardCharsets.ISO_8859_1);
    }

    private static void pump(InputStream in, OutputStream out, Closeable from, Closeable to) {
        byte[] buffer = new byte[COPY_BUFFER];
        try {
            int count;
            while ((count = in.read(buffer)) >= 0) {
                out.write(buffer, 0, count);
                out.flush();
            }
        } catch (IOException ignored) {
            // 任意一端断开即结束这条隧道
        } finally {
            Io.closeQuietly(from);
            Io.closeQuietly(to);
        }
    }

    private static int defaultPort(String scheme) {
        return "https".equalsIgnoreCase(scheme) ? 443 : 80;
    }

    /** 局域网直连的 TCP 上游。 */
    private static final class TcpUpstream implements Upstream {
        private final Socket socket;

        TcpUpstream(Socket socket) {
            this.socket = socket;
        }

        @Override
        public InputStream in() throws IOException {
            return socket.getInputStream();
        }

        @Override
        public OutputStream out() throws IOException {
            return socket.getOutputStream();
        }

        @Override
        public void close() {
            Io.closeQuietly(socket);
        }
    }
}
