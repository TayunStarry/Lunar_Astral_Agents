package com.lunarharness.mobile;

import android.util.Log;

import java.io.BufferedInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * 应用内置的本地接入容器。
 *
 * 只监听 127.0.0.1，把原生界面的 HTTP 请求原样转给后端：
 * 局域网模式走真实 TCP，远程模式走加密隧道，两种模式共用一条转发路径。
 * 原生界面所需的图片与头像都从 APK 资源或后端读取，不再提供网页静态资源。
 */
final class LocalServer {

    interface BackendProvider {
        String backendUrl();
    }

    interface RemoteProvider {
        /** 远程桥接地址与身份密钥都已配置时返回 true。 */
        boolean enabled();
    }

    private static final String TAG = "LunarLocalServer";
    private static final int MAX_HEADER_BYTES = 64 * 1024;
    /** 固定端口：后端同源校验的 Origin 与隧道路由都以它为基准。 */
    private static final int PREFERRED_PORT = 36791;

    private final BackendProvider backend;
    private final RemoteProvider remote;

    private ServerSocket socket;
    private ExecutorService workers;
    private volatile boolean running;
    private int port;

    LocalServer(BackendProvider backend, RemoteProvider remote) {
        this.backend = backend;
        this.remote = remote;
    }

    /** 启动服务并返回监听端口：优先固定端口，被占用时回退随机端口。 */
    int start() throws IOException {
        InetAddress loopback = InetAddress.getByName("127.0.0.1");
        try {
            socket = new ServerSocket(PREFERRED_PORT, 64, loopback);
        } catch (IOException e) {
            // 固定端口被占用时退回随机端口，功能不受影响
            Log.w(TAG, "固定端口 " + PREFERRED_PORT + " 不可用，改用随机端口", e);
            socket = new ServerSocket(0, 64, loopback);
        }
        port = socket.getLocalPort();
        running = true;
        workers = Executors.newCachedThreadPool(runnable -> {
            Thread thread = new Thread(runnable, "lunar-http");
            thread.setDaemon(true);
            return thread;
        });
        Thread acceptor = new Thread(this::acceptLoop, "lunar-accept");
        acceptor.setDaemon(true);
        acceptor.start();
        Log.i(TAG, "本地容器已启动: http://127.0.0.1:" + port + "/");
        return port;
    }

    int getPort() {
        return port;
    }

    void stop() {
        running = false;
        Io.closeQuietly(socket);
        if (workers != null) workers.shutdownNow();
        workers = null;
    }

    // ==== 连接接入 ====

    private void acceptLoop() {
        while (running) {
            try {
                Socket client = socket.accept();
                workers.execute(() -> handle(client));
            } catch (IOException e) {
                if (running) Log.w(TAG, "接受连接失败", e);
            }
        }
    }

    private void handle(Socket client) {
        BackendProxy.Upstream upstream = null;
        try {
            client.setTcpNoDelay(true);
            InputStream clientIn = new BufferedInputStream(client.getInputStream());
            byte[] rawHeader = readHeader(clientIn);
            if (rawHeader == null) {
                Io.closeQuietly(client);
                return;
            }

            RequestLine request = RequestLine.parse(new String(rawHeader, StandardCharsets.ISO_8859_1));
            if (request == null) {
                writeError(client, 400, "无效请求");
                return;
            }

            boolean remoteEnabled = remote != null && remote.enabled();
            String backendUrl = backend.backendUrl();
            if (!remoteEnabled && (backendUrl == null || backendUrl.isEmpty())) {
                writeJson(client, 503, "{\"message\":\"尚未配置局域网后端地址\"}");
                return;
            }

            BackendProxy proxy = new BackendProxy(backendUrl, remoteEnabled);
            upstream = proxy.open();
            if (upstream == null) {
                Log.w(TAG, "后端不可达: " + (remoteEnabled ? "远程桥接" : backendUrl)
                        + " " + request.method + " " + request.path);
                String message = remoteEnabled
                        ? "无法连接远程桥接，请确认中转地址、身份密钥与电脑端在线"
                        : "无法连接局域网后端 " + backendUrl + "，请确认服务端已以 --allow-lan 启动";
                writeJson(client, 502, "{\"message\":\"" + message + "\"}");
                return;
            }
            proxy.forward(client, clientIn, upstream, request, rawHeader);
        } catch (IOException e) {
            Log.w(TAG, "请求处理失败", e);
        } finally {
            Io.closeQuietly(client);
            if (upstream != null) upstream.close();
        }
    }

    private static void writeJson(Socket client, int status, String json) throws IOException {
        byte[] body = json.getBytes(StandardCharsets.UTF_8);
        OutputStream out = client.getOutputStream();
        String head = "HTTP/1.1 " + status + " Error\r\n"
                + "Content-Type: application/json; charset=utf-8\r\n"
                + "Content-Length: " + body.length + "\r\n"
                + "Connection: close\r\n\r\n";
        out.write(head.getBytes(StandardCharsets.ISO_8859_1));
        out.write(body);
        out.flush();
    }

    private static void writeError(Socket client, int status, String text) throws IOException {
        byte[] body = text.getBytes(StandardCharsets.UTF_8);
        OutputStream out = client.getOutputStream();
        String head = "HTTP/1.1 " + status + " Bad Request\r\n"
                + "Content-Type: text/plain; charset=utf-8\r\n"
                + "Content-Length: " + body.length + "\r\n"
                + "Connection: close\r\n\r\n";
        out.write(head.getBytes(StandardCharsets.ISO_8859_1));
        out.write(body);
        out.flush();
    }

    // ==== 请求头 ====

    private static byte[] readHeader(InputStream in) throws IOException {
        ByteArrayOutputStream buffer = new ByteArrayOutputStream(1024);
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
            if (matched == 4) return buffer.toByteArray();
            if (buffer.size() > MAX_HEADER_BYTES) return null;
        }
        return null;
    }
}
