package com.lunarharness.mobile;

import android.content.Context;
import android.content.res.AssetManager;
import android.util.Log;

import java.io.BufferedInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.util.Locale;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * 安卓 Web 界面的专用 HTTP 容器。
 *
 * 页面、脚本与样式来自 APK 内的 web/ 资源，不依赖后端提供前端；
 * 动态接口（/chat、/file、/avatar、/ws 等）仍按本地容器的既有路径
 * 原样转给后端，因此页面与桌面端共用同一套消息协议。
 */
final class WebUiServer {

    private static final String TAG = "LunarWebUiServer";
    private static final int MAX_HEADER_BYTES = 64 * 1024;
    private static final int PREFERRED_PORT = 36792;
    private static final String ASSET_ROOT = "web/";

    private static WebUiServer instance;

    private final Context app;
    private final AssetManager assets;
    private ServerSocket socket;
    private ExecutorService workers;
    private volatile boolean running;
    private int port;

    private WebUiServer(Context context) {
        this.app = context.getApplicationContext();
        this.assets = app.getAssets();
    }

    /** 启动（或复用）安卓 Web 容器。 */
    static synchronized WebUiServer ensure(Context context) {
        if (instance == null) instance = new WebUiServer(context);
        instance.startIfNeeded();
        return instance;
    }

    private void startIfNeeded() {
        if (socket != null) return;
        try {
            InetAddress loopback = InetAddress.getByName("127.0.0.1");
            try {
                socket = new ServerSocket(PREFERRED_PORT, 32, loopback);
            } catch (IOException e) {
                Log.w(TAG, "固定端口 " + PREFERRED_PORT + " 不可用，改用随机端口", e);
                socket = new ServerSocket(0, 32, loopback);
            }
            port = socket.getLocalPort();
            running = true;
            workers = Executors.newCachedThreadPool(runnable -> {
                Thread thread = new Thread(runnable, "lunar-webui");
                thread.setDaemon(true);
                return thread;
            });
            Thread acceptor = new Thread(this::acceptLoop, "lunar-webui-accept");
            acceptor.setDaemon(true);
            acceptor.start();
            Log.i(TAG, "安卓 Web 容器已启动: http://127.0.0.1:" + port + "/");
        } catch (IOException e) {
            Log.e(TAG, "安卓 Web 容器启动失败", e);
            socket = null;
        }
    }

    /** 页面入口地址；容器未启动时返回 null。 */
    String baseUrl() {
        return socket == null ? null : "http://127.0.0.1:" + port;
    }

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
            byte[] rawHeader = Io.readHeader(clientIn, MAX_HEADER_BYTES);
            if (rawHeader == null) {
                Io.closeQuietly(client);
                return;
            }

            RequestLine request = RequestLine.parse(new String(rawHeader, StandardCharsets.ISO_8859_1));
            if (request == null) {
                writeText(client, 400, "Bad Request", "无效请求");
                return;
            }

            String path = request.target;
            int query = path.indexOf('?');
            if (query >= 0) path = path.substring(0, query);

            if (!request.webSocketUpgrade && path.equals("/native/wallpaper")) {
                serveWallpaper(client, request.method, request.target, rawHeader);
                return;
            }
            if (!request.webSocketUpgrade && path.equals("/native/cache")) {
                serveCache(client, request.method, request.target, rawHeader);
                return;
            }
            // 聊天媒体命中缓存后直接本地响应；Range 也走同一套 serveFile
            if (!request.webSocketUpgrade && path.startsWith("/file/read/")
                    && ("GET".equals(request.method) || "HEAD".equals(request.method))) {
                java.io.File cached = MediaCache.touch(app, request.target);
                if (cached == null && !path.equals(request.target)) {
                    cached = MediaCache.touch(app, path);
                }
                if (cached != null) {
                    serveFile(client, request.method, cached, mimeOf(cached.getName()), rawHeader);
                    return;
                }
            }
            if (!request.webSocketUpgrade && serveAsset(client, request.method, path)) return;

            boolean remoteEnabled = BackendConfig.remoteEnabled(app);
            String backendUrl = BackendConfig.get(app);
            if (!remoteEnabled && (backendUrl == null || backendUrl.isEmpty())) {
                writeJson(client, 503, "{\"message\":\"尚未配置后端地址\"}");
                return;
            }

            BackendProxy proxy = new BackendProxy(backendUrl, remoteEnabled);
            upstream = proxy.open();
            if (upstream == null) {
                String message = remoteEnabled
                        ? "无法连接远程桥接，请确认中转地址、身份密钥与电脑端在线"
                        : "无法连接局域网后端 " + backendUrl + "，请确认服务端已以 --allow-lan 启动";
                writeJson(client, 502, "{\"message\":\"" + message + "\"}");
                return;
            }
            BackendProxy.CacheSink cache = null;
            if (!request.webSocketUpgrade && "GET".equals(request.method)
                    && path.startsWith("/file/read/")) {
                cache = new MediaCacheSink();
            }
            if (cache == null) {
                proxy.forward(client, clientIn, upstream, request, rawHeader);
            } else {
                proxy.forwardCached(client, clientIn, upstream, request, rawHeader, cache);
            }
        } catch (IOException e) {
            Log.w(TAG, "请求处理失败", e);
        } finally {
            Io.closeQuietly(client);
            if (upstream != null) upstream.close();
        }
    }

    /** 把后端媒体响应接到 MediaCache；只接受图片、音频、视频与已知媒体扩展名。 */
    private final class MediaCacheSink implements BackendProxy.CacheSink {
        private MediaCache.Sink sink;

        @Override
        public OutputStream open(String target, String contentType, long length,
                                 String disposition) {
            String type = contentType == null ? "" : contentType.toLowerCase(Locale.ROOT);
            if (type.startsWith("text/") || type.contains("json") || type.contains("xml")) {
                return null;
            }
            if (MediaCache.Kind.of(target) == MediaCache.Kind.OTHER) return null;
            sink = MediaCache.begin(app, target, length,
                    MediaCache.nameFromDisposition(disposition));
            return sink == null ? null : sink.stream();
        }

        @Override
        public void commit(long written) {
            if (sink == null) return;
            sink.commit(app, written);
            sink = null;
        }

        @Override
        public void abort() {
            if (sink == null) return;
            sink.abort();
            sink = null;
        }
    }

    /**
     * 尝试从 APK 资源返回页面文件。
     *
     * @return true 表示已经响应（包括静态路径 404）；false 表示交给后端代理。
     */
    private boolean serveAsset(Socket client, String method, String path) throws IOException {
        if (!method.equals("GET") && !method.equals("HEAD")) return false;
        if (path.contains("..")) {
            writeText(client, 400, "Bad Request", "无效路径");
            return true;
        }

        String assetPath = assetPathOf(path);
        if (assetPath == null) return false;

        byte[] body;
        try (InputStream in = assets.open(assetPath)) {
            body = Io.readAll(in);
        } catch (IOException missing) {
            // 静态目录下的缺失文件不再转给后端，避免把页面错误伪装成接口错误
            writeText(client, 404, "Not Found", "资源不存在");
            return true;
        }

        String head = "HTTP/1.1 200 OK\r\n"
                + "Content-Type: " + mimeOf(assetPath) + "\r\n"
                + "Content-Length: " + body.length + "\r\n"
                + "Cache-Control: no-store\r\n"
                + "Connection: close\r\n\r\n";
        OutputStream out = client.getOutputStream();
        out.write(head.getBytes(StandardCharsets.ISO_8859_1));
        if (!method.equals("HEAD")) out.write(body);
        out.flush();
        return true;
    }

    /**
     * 当前壁纸或指定壁纸预览。
     *
     * 不带 key 时返回当前选中壁纸；带 key（可为空）时用于设置页缩略图，
     * 空 key 固定返回安装包内置默认图。只允许本机回环访问。
     */
    private void serveWallpaper(Socket client, String method, String target, byte[] rawHeader)
            throws IOException {
        boolean keySpecified = queryParam(target, "key") != null;
        String key = keySpecified ? queryParam(target, "key") : UserConfig.getBackgroundKey(app);
        if (key == null || key.isEmpty()) {
            byte[] body;
            try (InputStream in = assets.open(ASSET_ROOT + "assets/background/tree-water.webp")) {
                body = Io.readAll(in);
            }
            serveBytes(client, method, body, "image/webp");
            return;
        }
        java.io.File file = UserConfig.wallpaperFile(app, key);
        if (!file.isFile()) {
            writeText(client, 404, "Not Found", "壁纸不存在");
            return;
        }
        serveFile(client, method, file, mimeOf(file.getName()), rawHeader);
    }

    /** 预览一条已缓存媒体；key 来自缓存索引，不能用于读取任意文件。 */
    private void serveCache(Socket client, String method, String target, byte[] rawHeader)
            throws IOException {
        String key = queryParam(target, "key");
        MediaCache.Entry entry = MediaCache.find(app, key);
        if (entry == null) {
            writeText(client, 404, "Not Found", "缓存文件不存在");
            return;
        }
        java.io.File file = MediaCache.touch(app, entry.url);
        if (file == null || !file.isFile()) {
            writeText(client, 404, "Not Found", "缓存文件已失效");
            return;
        }
        serveFile(client, method, file, mimeOf(file.getName()), rawHeader);
    }

    /** 支持 Range 的文件响应，供音频、视频拖动进度。 */
    private static void serveFile(Socket client, String method, java.io.File file,
                                  String contentType, byte[] rawHeader) throws IOException {
        if (!method.equals("GET") && !method.equals("HEAD")) {
            writeText(client, 405, "Method Not Allowed", "不支持的请求方法");
            return;
        }
        long total = file.length();
        long start = 0;
        long end = total > 0 ? total - 1 : 0;
        boolean partial = false;
        String range = headerValue(rawHeader, "range");
        if (range != null && range.startsWith("bytes=")) {
            String spec = range.substring(6).split(",", 2)[0].trim();
            int dash = spec.indexOf('-');
            if (dash >= 0 && total > 0) {
                try {
                    if (dash == 0) {
                        long suffix = Long.parseLong(spec.substring(1));
                        start = Math.max(0, total - suffix);
                    } else {
                        start = Long.parseLong(spec.substring(0, dash));
                        if (dash + 1 < spec.length()) {
                            end = Long.parseLong(spec.substring(dash + 1));
                        }
                    }
                    end = Math.min(end, total - 1);
                    if (start < 0 || start > end) {
                        writeText(client, 416, "Range Not Satisfiable", "请求范围无效");
                        return;
                    }
                    partial = true;
                } catch (NumberFormatException ignored) {
                    start = 0;
                    end = total - 1;
                    partial = false;
                }
            }
        }
        long length = total == 0 ? 0 : end - start + 1;
        StringBuilder head = new StringBuilder(256);
        head.append(partial ? "HTTP/1.1 206 Partial Content\r\n" : "HTTP/1.1 200 OK\r\n");
        head.append("Content-Type: ").append(contentType).append("\r\n");
        head.append("Content-Length: ").append(length).append("\r\n");
        head.append("Accept-Ranges: bytes\r\n");
        if (partial) {
            head.append("Content-Range: bytes ").append(start).append('-').append(end)
                    .append('/').append(total).append("\r\n");
        }
        head.append("Cache-Control: no-store\r\nConnection: close\r\n\r\n");
        OutputStream out = client.getOutputStream();
        out.write(head.toString().getBytes(StandardCharsets.ISO_8859_1));
        if (!method.equals("HEAD") && length > 0) {
            try (java.io.RandomAccessFile raf = new java.io.RandomAccessFile(file, "r")) {
                raf.seek(start);
                byte[] buffer = new byte[64 * 1024];
                long remaining = length;
                while (remaining > 0) {
                    int count = raf.read(buffer, 0, (int) Math.min(buffer.length, remaining));
                    if (count < 0) break;
                    out.write(buffer, 0, count);
                    remaining -= count;
                }
            }
        }
        out.flush();
    }

    private static void serveBytes(Socket client, String method, byte[] body, String contentType)
            throws IOException {
        String head = "HTTP/1.1 200 OK\r\n"
                + "Content-Type: " + contentType + "\r\n"
                + "Content-Length: " + body.length + "\r\n"
                + "Cache-Control: no-store\r\n"
                + "Connection: close\r\n\r\n";
        OutputStream out = client.getOutputStream();
        out.write(head.getBytes(StandardCharsets.ISO_8859_1));
        if (!method.equals("HEAD")) out.write(body);
        out.flush();
    }

    /** 读取查询参数；参数存在但值为空时返回空字符串，不存在返回 null。 */
    private static String queryParam(String target, String name) {
        int query = target == null ? -1 : target.indexOf('?');
        if (query < 0 || query + 1 >= target.length()) return null;
        for (String pair : target.substring(query + 1).split("&")) {
            int eq = pair.indexOf('=');
            String key = eq < 0 ? pair : pair.substring(0, eq);
            if (!name.equals(key)) continue;
            String value = eq < 0 ? "" : pair.substring(eq + 1);
            try {
                return java.net.URLDecoder.decode(value, "UTF-8");
            } catch (Exception e) {
                return value;
            }
        }
        return null;
    }

    private static String headerValue(byte[] rawHeader, String name) {
        if (rawHeader == null) return null;
        String text = new String(rawHeader, StandardCharsets.ISO_8859_1);
        for (String line : text.split("\r\n")) {
            int colon = line.indexOf(':');
            if (colon <= 0) continue;
            if (!line.substring(0, colon).trim().equalsIgnoreCase(name)) continue;
            return line.substring(colon + 1).trim();
        }
        return null;
    }

    /** 请求路径到 APK 内资源路径的映射；不属于前端资源时返回 null。 */
    private static String assetPathOf(String path) {
        if (path.isEmpty() || path.equals("/") || path.equals("/index.html")) {
            return ASSET_ROOT + "app/index.html";
        }
        if (path.equals("/favicon.ico")) {
            return ASSET_ROOT + "assets/icon/icon.ico";
        }
        if (path.startsWith("/scripts/") || path.startsWith("/styles/")) {
            return ASSET_ROOT + "app" + path;
        }
        if (path.startsWith("/assets/")) {
            return ASSET_ROOT + path.substring(1);
        }
        return null;
    }

    private static String mimeOf(String path) {
        String lower = path.toLowerCase(Locale.ROOT);
        if (lower.endsWith(".html")) return "text/html; charset=utf-8";
        if (lower.endsWith(".js") || lower.endsWith(".mjs")) return "text/javascript; charset=utf-8";
        if (lower.endsWith(".css")) return "text/css; charset=utf-8";
        if (lower.endsWith(".json")) return "application/json; charset=utf-8";
        if (lower.endsWith(".ico")) return "image/x-icon";
        if (lower.endsWith(".png")) return "image/png";
        if (lower.endsWith(".jpg") || lower.endsWith(".jpeg")) return "image/jpeg";
        if (lower.endsWith(".webp")) return "image/webp";
        if (lower.endsWith(".svg")) return "image/svg+xml";
        if (lower.endsWith(".woff2")) return "font/woff2";
        if (lower.endsWith(".woff")) return "font/woff";
        if (lower.endsWith(".ttf")) return "font/ttf";
        if (lower.endsWith(".wav")) return "audio/wav";
        if (lower.endsWith(".mp3")) return "audio/mpeg";
        if (lower.endsWith(".m4a") || lower.endsWith(".aac")) return "audio/mp4";
        if (lower.endsWith(".flac")) return "audio/flac";
        if (lower.endsWith(".ogg") || lower.endsWith(".opus")) return "audio/ogg";
        if (lower.endsWith(".mp4") || lower.endsWith(".m4v")) return "video/mp4";
        if (lower.endsWith(".webm")) return "video/webm";
        if (lower.endsWith(".mov")) return "video/quicktime";
        if (lower.endsWith(".mkv")) return "video/x-matroska";
        if (lower.endsWith(".map")) return "application/json; charset=utf-8";
        return "application/octet-stream";
    }

    private static void writeJson(Socket client, int status, String json) throws IOException {
        writeResponse(client, status, "Error", "application/json; charset=utf-8", json);
    }

    private static void writeText(Socket client, int status, String reason, String text) throws IOException {
        writeResponse(client, status, reason, "text/plain; charset=utf-8", text);
    }

    private static void writeResponse(Socket client, int status, String reason,
                                      String contentType, String text) throws IOException {
        byte[] body = text.getBytes(StandardCharsets.UTF_8);
        OutputStream out = client.getOutputStream();
        String head = "HTTP/1.1 " + status + " " + reason + "\r\n"
                + "Content-Type: " + contentType + "\r\n"
                + "Content-Length: " + body.length + "\r\n"
                + "Connection: close\r\n\r\n";
        out.write(head.getBytes(StandardCharsets.ISO_8859_1));
        out.write(body);
        out.flush();
    }
}
