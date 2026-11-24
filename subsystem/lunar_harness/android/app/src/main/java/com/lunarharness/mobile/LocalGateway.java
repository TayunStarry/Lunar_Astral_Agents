package com.lunarharness.mobile;

import android.content.Context;
import android.util.Base64;
import android.util.Log;

import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;

/**
 * 本地接入网关。
 *
 * 原生界面不直连后端：所有请求先到 127.0.0.1 的内置容器，由它按配置选择
 * 局域网 TCP 或远程加密隧道转发。这样局域网与中继两种模式共用一条代码路径，
 * 图片、视频、文件地址也都能直接复用后端返回的相对路径。
 */
final class LocalGateway {

    private static final String TAG = "LunarGateway";
    private static final int HTTP_TIMEOUT_MS = 15000;
    private static final int UPLOAD_TIMEOUT_MS = 60000;
    private static final int MEDIA_TIMEOUT_MS = 20000;

    private static LocalGateway instance;

    private final Context app;
    private LocalServer server;

    private LocalGateway(Context context) {
        this.app = context.getApplicationContext();
    }

    /** 启动（或复用）本地容器。 */
    static synchronized LocalGateway ensure(Context context) {
        if (instance == null) instance = new LocalGateway(context);
        instance.startIfNeeded();
        return instance;
    }

    /** 已启动的网关；未初始化时返回 null。 */
    static synchronized LocalGateway current() {
        return instance;
    }

    private void startIfNeeded() {
        if (server != null) return;
        RemoteBridge.get().refresh(app);
        LocalServer created = new LocalServer(
                () -> BackendConfig.get(app),
                () -> BackendConfig.remoteEnabled(app));
        try {
            created.start();
            server = created;
        } catch (IOException e) {
            Log.e(TAG, "本地容器启动失败", e);
        }
    }

    /** 本地容器基地址；启动失败返回 null。 */
    String baseUrl() {
        LocalServer current = server;
        return current == null ? null : "http://127.0.0.1:" + current.getPort();
    }

    /** 相对路径补全为本地容器地址；已是绝对地址时原样返回。 */
    String url(String path) {
        if (path == null || path.isEmpty()) return null;
        if (path.startsWith("http://") || path.startsWith("https://") || path.startsWith("data:")) {
            return path;
        }
        String base = baseUrl();
        if (base == null) return null;
        return path.startsWith("/") ? base + path : base + "/" + path;
    }

    /** 本地容器对应的 WebSocket 地址。 */
    String wsUrl(String path) {
        String base = baseUrl();
        if (base == null) return null;
        return "ws://" + base.substring("http://".length()) + path;
    }

    String getString(String path) throws IOException {
        return new String(exchange(url(path), "GET", null, null, null, HTTP_TIMEOUT_MS),
                StandardCharsets.UTF_8);
    }

    byte[] getBytes(String path) throws IOException {
        return exchange(url(path), "GET", null, null, null, MEDIA_TIMEOUT_MS);
    }

    String postJson(String path, String json) throws IOException {
        return new String(exchange(url(path), "POST", "application/json; charset=utf-8",
                json.getBytes(StandardCharsets.UTF_8), null, HTTP_TIMEOUT_MS),
                StandardCharsets.UTF_8);
    }

    /** 指定 HTTP 方法的 JSON 请求（PUT / DELETE 等）。 */
    String requestJson(String path, String method, String json) throws IOException {
        return new String(exchange(url(path), method, "application/json; charset=utf-8",
                json == null ? null : json.getBytes(StandardCharsets.UTF_8), null, HTTP_TIMEOUT_MS),
                StandardCharsets.UTF_8);
    }

    /**
     * 文件写入。
     *
     * 后端 /file/write 的 X-File-Name 约定为 Base64(UTF-8 路径)，
     * 明文路径会被 DecodeFileName 判为「文件名解码错误」而整条请求 400。
     */
    String postFile(String path, byte[] data, String relPath) throws IOException {
        return new String(exchange(url(path), "POST", "application/octet-stream",
                data, encodeName(relPath), UPLOAD_TIMEOUT_MS), StandardCharsets.UTF_8);
    }

    /** 从本地文件流式上传，避免大视频整段读进内存。 */
    String postFile(String path, java.io.File file, String relPath) throws IOException {
        String target = url(path);
        if (target == null) throw new IOException("本地资源服务未启动");
        HttpURLConnection connection = null;
        try {
            connection = (HttpURLConnection) new URL(target).openConnection();
            connection.setRequestMethod("POST");
            connection.setConnectTimeout(HTTP_TIMEOUT_MS);
            connection.setReadTimeout(UPLOAD_TIMEOUT_MS);
            connection.setDoOutput(true);
            connection.setFixedLengthStreamingMode(file.length());
            connection.setRequestProperty("Content-Type", "application/octet-stream");
            connection.setRequestProperty("X-File-Name", encodeName(relPath));
            try (InputStream in = new java.io.FileInputStream(file);
                 OutputStream out = connection.getOutputStream()) {
                byte[] buffer = new byte[64 * 1024];
                int count;
                while ((count = in.read(buffer)) >= 0) {
                    out.write(buffer, 0, count);
                }
            }
            return new String(readResponse(connection), StandardCharsets.UTF_8);
        } finally {
            if (connection != null) connection.disconnect();
        }
    }

    private static String encodeName(String relPath) {
        return Base64.encodeToString(relPath.getBytes(StandardCharsets.UTF_8), Base64.NO_WRAP);
    }

    private static byte[] exchange(String target, String method, String contentType,
                                   byte[] body, String fileName, int timeoutMs) throws IOException {
        if (target == null) throw new IOException("本地资源服务未启动");
        HttpURLConnection connection = null;
        try {
            connection = (HttpURLConnection) new URL(target).openConnection();
            connection.setRequestMethod(method);
            connection.setConnectTimeout(HTTP_TIMEOUT_MS);
            connection.setReadTimeout(timeoutMs);
            if (body != null) {
                connection.setDoOutput(true);
                connection.setFixedLengthStreamingMode(body.length);
                if (contentType != null) connection.setRequestProperty("Content-Type", contentType);
                if (fileName != null) connection.setRequestProperty("X-File-Name", fileName);
                try (OutputStream out = connection.getOutputStream()) {
                    out.write(body);
                }
            }
            return readResponse(connection);
        } finally {
            if (connection != null) connection.disconnect();
        }
    }

    private static byte[] readResponse(HttpURLConnection connection) throws IOException {
        int code = connection.getResponseCode();
        InputStream stream = code >= 200 && code < 300
                ? connection.getInputStream()
                : connection.getErrorStream();
        byte[] data = stream == null ? new byte[0] : Io.readAll(stream);
        if (code < 200 || code >= 300) {
            String detail = data.length == 0 ? "" : "：" + new String(data, StandardCharsets.UTF_8);
            throw new IOException("HTTP " + code + detail);
        }
        return data;
    }
}
