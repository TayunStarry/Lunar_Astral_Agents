package com.lunarharness.mobile;

import android.content.Context;
import android.util.Log;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Comparator;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;

/**
 * 媒体缓存：图片 / 动图 / 音频 / 视频统一落盘，可按总容量上限做 LRU 淘汰。
 *
 * 为什么不用 cacheDir：系统在存储紧张时会清空 cacheDir，用户缓存好的歌曲与
 * 图片会无声消失；这里放在 filesDir，由用户在设置页显式管理。
 *
 * 索引 index.json 记录每项的展示名、类别、大小与最近使用时间，列表页直接读它，
 * 不需要为了显示容量去遍历目录。文件按 URL 摘要命名，同一地址只存一份。
 */
final class MediaCache {

    private static final String TAG = "LunarMediaCache";
    private static final String INDEX_FILE = "index.json";
    private static final int INDEX_VERSION = 1;

    /** 缓存类别：决定落盘子目录与列表分组。 */
    enum Kind {
        IMAGE("图片", "image"),
        AUDIO("音频", "audio"),
        VIDEO("视频", "video"),
        OTHER("其它", "other");

        final String label;
        final String dir;

        Kind(String label, String dir) {
            this.label = label;
            this.dir = dir;
        }

        static Kind of(String url) {
            String ext = extensionOf(url);
            switch (ext) {
                case "jpg":
                case "jpeg":
                case "png":
                case "gif":
                case "webp":
                case "bmp":
                case "heic":
                case "heif":
                case "avif":
                    return IMAGE;
                case "mp3":
                case "wav":
                case "flac":
                case "m4a":
                case "aac":
                case "ogg":
                case "opus":
                case "amr":
                case "wma":
                    return AUDIO;
                case "mp4":
                case "mov":
                case "webm":
                case "mkv":
                case "3gp":
                case "m4v":
                case "avi":
                    return VIDEO;
                default:
                    return OTHER;
            }
        }
    }

    /** 一条缓存记录。 */
    static final class Entry {
        String key = "";
        String name = "";
        String url = "";
        Kind kind = Kind.OTHER;
        long size;
        long lastUsed;
        File file;

        /** 列表排序用的时间文本由界面层格式化，这里只保留原始毫秒。 */
        long lastUsedAt() {
            return lastUsed;
        }
    }

    /** 容量统计。 */
    static final class Stats {
        long total;
        long limit;
        int count;
        final Map<Kind, Long> bytes = new LinkedHashMap<>();
        final Map<Kind, Integer> counts = new LinkedHashMap<>();

        long bytesOf(Kind kind) {
            Long value = bytes.get(kind);
            return value == null ? 0 : value;
        }

        int countOf(Kind kind) {
            Integer value = counts.get(kind);
            return value == null ? 0 : value;
        }
    }

    /**
     * 一次正在落盘的媒体写入。
     *
     * 代理层把响应字节同时写给 WebView 和这里；只有完整收完 Content-Length
     * 才提交索引，连接中断或长度不符时删除 .part，避免把半张图当成缓存。
     */
    static final class Sink {
        private final String url;
        private final Kind kind;
        private final File target;
        private final File part;
        private final String displayName;
        private final long expected;
        private final OutputStream out;

        private Sink(String url, Kind kind, File target, File part,
                     String displayName, long expected, OutputStream out) {
            this.url = url;
            this.kind = kind;
            this.target = target;
            this.part = part;
            this.displayName = displayName;
            this.expected = expected;
            this.out = out;
        }

        OutputStream stream() {
            return out;
        }

        void commit(Context context, long written) {
            boolean ok = false;
            try {
                out.flush();
                out.close();
                if (written > 0 && written == expected && part.isFile()) {
                    //noinspection ResultOfMethodCallIgnored
                    target.delete();
                    ok = part.renameTo(target);
                }
            } catch (IOException e) {
                Log.w(TAG, "媒体缓存收尾失败: " + Io.describe(e));
            }
            if (!ok) {
                //noinspection ResultOfMethodCallIgnored
                part.delete();
                return;
            }
            register(context, url, displayName, kind, target);
        }

        void abort() {
            Io.closeQuietly(out);
            //noinspection ResultOfMethodCallIgnored
            part.delete();
        }
    }

    /** 开始写入一条媒体；地址没有可识别扩展名、长度未知或超过总上限时返回 null。 */
    static Sink begin(Context context, String url, long length, String displayName) {
        if (url == null || url.isEmpty() || length <= 0) return null;
        init(context);
        Kind kind = Kind.of(url);
        if (kind == Kind.OTHER) return null;
        if (length > UserConfig.cacheLimitBytes(context)) return null;
        if (touch(context, url) != null) return null;
        File target = fileFor(url, kind);
        File parent = target.getParentFile();
        if (parent == null || (!parent.isDirectory() && !parent.mkdirs())) return null;
        // 同一地址并发请求时各自用独立的 .part，最后完整的一份提交即可
        File part = new File(parent, target.getName() + "." + System.nanoTime() + ".part");
        try {
            return new Sink(url, kind, target, part, displayName, length,
                    new FileOutputStream(part));
        } catch (IOException e) {
            Log.w(TAG, "媒体缓存创建失败: " + Io.describe(e));
            return null;
        }
    }

    /** 从 Content-Disposition 提取展示名；解析失败时返回 null，由地址兜底。 */
    static String nameFromDisposition(String disposition) {
        if (disposition == null || disposition.isEmpty()) return null;
        String lower = disposition.toLowerCase(Locale.ROOT);
        int extended = lower.indexOf("filename*=");
        if (extended >= 0) {
            String value = disposition.substring(extended + "filename*=".length()).trim();
            int end = value.indexOf(';');
            if (end >= 0) value = value.substring(0, end).trim();
            value = stripQuotes(value);
            int quote = value.indexOf("''");
            if (quote >= 0) value = value.substring(quote + 2);
            try {
                return java.net.URLDecoder.decode(value, "UTF-8");
            } catch (Exception ignored) {
                return value;
            }
        }
        int plain = lower.indexOf("filename=");
        if (plain < 0) return null;
        String value = disposition.substring(plain + "filename=".length()).trim();
        int end = value.indexOf(';');
        if (end >= 0) value = value.substring(0, end).trim();
        value = stripQuotes(value);
        try {
            return java.net.URLDecoder.decode(value, "UTF-8");
        } catch (Exception ignored) {
            return value;
        }
    }

    private static String stripQuotes(String value) {
        if (value.length() >= 2 && value.startsWith("\"") && value.endsWith("\"")) {
            return value.substring(1, value.length() - 1);
        }
        return value;
    }

    private static final Object LOCK = new Object();
    private static final Map<String, Object> DOWNLOAD_LOCKS = new HashMap<>();
    /**
     * 后台预取线程：播放仍然走直连，缓存只是顺手完成，不能挡住首次播放。
     * 两条线程避免一个大视频把后面的歌曲预取全堵住。
     */
    private static final java.util.concurrent.ExecutorService DOWNLOADS =
            java.util.concurrent.Executors.newFixedThreadPool(2, runnable -> {
                Thread thread = new Thread(runnable, "lunar-media-prefetch");
                thread.setDaemon(true);
                return thread;
            });

    private static File root;
    private static File indexFile;
    private static boolean loaded;
    private static boolean dirty;
    private static long lastSaveAt;
    private static final Map<String, Entry> ENTRIES = new HashMap<>();

    private MediaCache() {
    }

    /** 准备缓存目录并载入索引；可重复调用。 */
    static void init(Context context) {
        synchronized (LOCK) {
            if (root != null) return;
            root = new File(context.getApplicationContext().getFilesDir(), "media-cache");
            indexFile = new File(root, INDEX_FILE);
            for (Kind kind : Kind.values()) {
                //noinspection ResultOfMethodCallIgnored
                new File(root, kind.dir).mkdirs();
            }
            // 上次进程被杀时留下的未完成下载不应占着空间
            for (Kind kind : Kind.values()) {
                File[] files = new File(root, kind.dir).listFiles();
                if (files == null) continue;
                for (File file : files) {
                    if (file.getName().endsWith(".part")) {
                        //noinspection ResultOfMethodCallIgnored
                        file.delete();
                    }
                }
            }
            loadLocked();
        }
    }

    /** 按缓存键查找条目；不会改动最近使用时间。 */
    static Entry find(Context context, String key) {
        if (key == null || key.isEmpty()) return null;
        init(context);
        synchronized (LOCK) {
            Entry entry = ENTRIES.get(key);
            if (entry == null) return null;
            File file = new File(root, entry.kind.dir + "/" + entry.key + "."
                    + extensionOf(entry.url));
            if (!file.isFile() || file.length() <= 0) {
                ENTRIES.remove(key);
                markDirtyLocked();
                return null;
            }
            entry.file = file;
            entry.size = file.length();
            return entry;
        }
    }

    /** 命中缓存时返回文件并标记最近使用；未命中返回 null。 */
    static File touch(Context context, String url) {
        if (url == null || url.isEmpty()) return null;
        init(context);
        synchronized (LOCK) {
            Entry entry = ENTRIES.get(keyOf(url));
            if (entry == null) return null;
            File file = new File(root, entry.kind.dir + "/" + entry.key + "." + extensionOf(url));
            if (!file.isFile() || file.length() <= 0) {
                ENTRIES.remove(entry.key);
                markDirtyLocked();
                return null;
            }
            entry.lastUsed = System.currentTimeMillis();
            entry.size = file.length();
            markDirtyLocked();
            return file;
        }
    }

    /** 写入一段内存字节并登记。 */
    static File storeBytes(Context context, String url, String displayName, byte[] bytes) {
        if (url == null || url.isEmpty() || bytes == null || bytes.length == 0) return null;
        init(context);
        Kind kind = Kind.of(url);
        File target = fileFor(url, kind);
        try (FileOutputStream out = new FileOutputStream(target)) {
            out.write(bytes);
        } catch (IOException e) {
            Log.w(TAG, "媒体写入失败: " + Io.describe(e));
            return null;
        }
        register(context, url, displayName, kind, target);
        return target;
    }

    /** 下载到缓存目录；已有缓存直接返回。调用方应放在 io 线程。 */
    static File fetch(Context context, LocalGateway gateway, String url, String displayName)
            throws IOException {
        if (url == null || url.isEmpty()) throw new IOException("空媒体地址");
        init(context);
        File hit = touch(context, url);
        if (hit != null) return hit;
        if (gateway == null) throw new IOException("本地资源服务未启动");

        Object downloadLock;
        synchronized (DOWNLOAD_LOCKS) {
            downloadLock = DOWNLOAD_LOCKS.get(url);
            if (downloadLock == null) {
                downloadLock = new Object();
                DOWNLOAD_LOCKS.put(url, downloadLock);
            }
        }
        synchronized (downloadLock) {
            hit = touch(context, url);
            if (hit != null) return hit;
            Kind kind = Kind.of(url);
            File target = fileFor(url, kind);
            File part = new File(target.getParentFile(), target.getName() + ".part");
            try {
                download(gateway, url, part);
                if (part.length() <= 0) throw new IOException("空响应");
                //noinspection ResultOfMethodCallIgnored
                target.delete();
                if (!part.renameTo(target)) throw new IOException("缓存落盘失败");
            } finally {
                //noinspection ResultOfMethodCallIgnored
                part.delete();
            }
            register(context, url, displayName, kind, target);
            return target;
        }
    }

    /** 后台预取：未命中时下载落盘，失败静默（直连播放不受影响）。 */
    static void prefetch(Context context, LocalGateway gateway, String url) {
        if (url == null || url.isEmpty() || gateway == null) return;
        init(context);
        if (touch(context, url) != null) return;
        try {
            DOWNLOADS.execute(() -> {
                try {
                    fetch(context, gateway, url, null);
                } catch (Exception e) {
                    Log.w(TAG, "媒体预取失败: " + Io.describe(e));
                }
            });
        } catch (java.util.concurrent.RejectedExecutionException ignored) {
            // 进程正在退出
        }
    }

    /** 全部缓存项，按最近使用倒序。 */
    static List<Entry> entries(Context context) {
        init(context);
        synchronized (LOCK) {
            List<Entry> list = new ArrayList<>(ENTRIES.values());
            for (Entry entry : list) {
                entry.file = new File(root, entry.kind.dir + "/" + entry.key
                        + "." + extensionOf(entry.url));
            }
            Collections.sort(list, Comparator.comparingLong((Entry e) -> e.lastUsed).reversed());
            return list;
        }
    }

    static Stats stats(Context context) {
        init(context);
        synchronized (LOCK) {
            Stats stats = new Stats();
            stats.limit = UserConfig.cacheLimitBytes(context);
            for (Kind kind : Kind.values()) {
                stats.bytes.put(kind, 0L);
                stats.counts.put(kind, 0);
            }
            for (Entry entry : ENTRIES.values()) {
                File file = new File(root, entry.kind.dir + "/" + entry.key
                        + "." + extensionOf(entry.url));
                long size = file.isFile() ? file.length() : 0;
                entry.size = size;
                stats.total += size;
                stats.count++;
                stats.bytes.put(entry.kind, stats.bytesOf(entry.kind) + size);
                stats.counts.put(entry.kind, stats.countOf(entry.kind) + 1);
            }
            return stats;
        }
    }

    static void delete(Context context, Entry entry) {
        if (entry == null) return;
        init(context);
        synchronized (LOCK) {
            Entry current = ENTRIES.remove(entry.key);
            if (current != null) {
                File file = entry.file != null ? entry.file
                        : new File(root, current.kind.dir + "/" + current.key + "."
                        + extensionOf(current.url));
                //noinspection ResultOfMethodCallIgnored
                file.delete();
            }
            markDirtyLocked();
            saveLocked(true);
        }
    }

    /** 清空缓存；kind 为 null 时清空全部。 */
    static void clear(Context context, Kind kind) {
        init(context);
        synchronized (LOCK) {
            List<String> removed = new ArrayList<>();
            for (Entry entry : new ArrayList<>(ENTRIES.values())) {
                if (kind != null && entry.kind != kind) continue;
                removed.add(entry.key);
                File file = new File(root, entry.kind.dir + "/" + entry.key + "."
                        + extensionOf(entry.url));
                //noinspection ResultOfMethodCallIgnored
                file.delete();
            }
            for (String key : removed) ENTRIES.remove(key);
            // 目录里可能还有索引失效的残留文件（例如上次异常退出留下的 .part）
            for (Kind each : Kind.values()) {
                if (kind != null && each != kind) continue;
                File[] files = new File(root, each.dir).listFiles();
                if (files == null) continue;
                for (File file : files) {
                    //noinspection ResultOfMethodCallIgnored
                    file.delete();
                }
            }
            markDirtyLocked();
            saveLocked(true);
        }
    }

    /** 把条目复制到指定输出流（导出用）。 */
    static boolean copyTo(Entry entry, OutputStream out) {
        if (entry == null || entry.file == null || !entry.file.isFile() || out == null) return false;
        try (InputStream in = new java.io.FileInputStream(entry.file)) {
            byte[] buffer = new byte[64 * 1024];
            int count;
            while ((count = in.read(buffer)) >= 0) {
                out.write(buffer, 0, count);
            }
            return true;
        } catch (IOException e) {
            Log.w(TAG, "缓存导出失败: " + Io.describe(e));
            return false;
        }
    }

    /** 按上限淘汰最久未使用的条目。 */
    static void trim(Context context) {
        init(context);
        synchronized (LOCK) {
            long limit = UserConfig.cacheLimitBytes(context);
            long total = 0;
            List<Entry> ordered = new ArrayList<>(ENTRIES.values());
            for (Entry entry : ordered) {
                entry.file = new File(root, entry.kind.dir + "/" + entry.key + "."
                        + extensionOf(entry.url));
                entry.size = entry.file.isFile() ? entry.file.length() : 0;
                total += entry.size;
            }
            Collections.sort(ordered, Comparator.comparingLong(entry -> entry.lastUsed));
            for (Entry entry : ordered) {
                if (total <= limit) break;
                // 至少保留最新一项：单项超过上限时不允许把刚存进来的内容立刻删掉
                if (ordered.size() > 1 && entry == ordered.get(ordered.size() - 1)) break;
                if (entry.file != null && entry.file.isFile()) {
                    //noinspection ResultOfMethodCallIgnored
                    entry.file.delete();
                }
                total -= entry.size;
                ENTRIES.remove(entry.key);
                markDirtyLocked();
            }
            saveLocked(true);
        }
    }

    /** 人类可读容量：B / KB / MB / GB。 */
    static String formatBytes(long bytes) {
        if (bytes < 1024) return bytes + " B";
        double value = bytes / 1024.0;
        if (value < 1024) return String.format(Locale.CHINA, "%.0f KB", value);
        value /= 1024.0;
        if (value < 1024) return String.format(Locale.CHINA, "%.1f MB", value);
        value /= 1024.0;
        return String.format(Locale.CHINA, "%.2f GB", value);
    }

    private static void register(Context context, String url, String displayName,
                                 Kind kind, File file) {
        init(context);
        synchronized (LOCK) {
            Entry entry = new Entry();
            entry.key = keyOf(url);
            entry.url = url;
            entry.kind = kind;
            entry.name = displayName(displayName, url, kind);
            entry.size = file.length();
            entry.lastUsed = System.currentTimeMillis();
            entry.file = file;
            ENTRIES.put(entry.key, entry);
            markDirtyLocked();
            saveLocked(false);
        }
        trim(context);
    }

    private static String displayName(String displayName, String url, Kind kind) {
        String name = displayName == null ? "" : displayName.trim();
        String ext = extensionOf(url);
        if (name.isEmpty()) {
            // 没给展示名时用地址里的文件名：列表里比一串「图片.jpg」更有辨识度
            name = baseName(url);
        }
        if (name.isEmpty()) {
            name = "媒体";
        }
        // 展示名补上真实扩展名，导出到系统文件选择器时类型可识别
        if (!ext.isEmpty() && !name.toLowerCase(Locale.ROOT).endsWith("." + ext)) {
            name = name + "." + ext;
        }
        return name;
    }

    /** 地址最后一段（去掉查询串）；没有可用文件名时返回空串。 */
    private static String baseName(String url) {
        if (url == null || url.isEmpty()) return "";
        String value = url;
        int query = value.indexOf('?');
        if (query >= 0) value = value.substring(0, query);
        int slash = value.lastIndexOf('/');
        String name = slash >= 0 ? value.substring(slash + 1) : value;
        if (name.isEmpty() || name.length() > 80) return "";
        try {
            return java.net.URLDecoder.decode(name, "UTF-8");
        } catch (Exception e) {
            return name;
        }
    }

    private static File fileFor(String url, Kind kind) {
        return new File(root, kind.dir + "/" + keyOf(url) + "." + extensionOf(url));
    }

    private static String keyOf(String url) {
        return Io.sha256Hex(url.getBytes(StandardCharsets.UTF_8), 32);
    }

    private static String extensionOf(String url) {
        if (url == null || url.isEmpty()) return "bin";
        String value = url;
        int query = value.indexOf('?');
        if (query >= 0) value = value.substring(0, query);
        int slash = value.lastIndexOf('/');
        String name = slash >= 0 ? value.substring(slash + 1) : value;
        int dot = name.lastIndexOf('.');
        if (dot < 0 || dot == name.length() - 1) return "bin";
        String ext = name.substring(dot + 1).toLowerCase(Locale.ROOT);
        // 扩展名只允许字母数字，防止异常地址拼出目录穿越
        return ext.matches("[a-z0-9]{1,8}") ? ext : "bin";
    }

    private static void download(LocalGateway gateway, String url, File target)
            throws IOException {
        String address = gateway.url(url);
        if (address == null) throw new IOException("本地资源服务未启动");
        HttpURLConnection connection = null;
        try {
            connection = (HttpURLConnection) new URL(address).openConnection();
            connection.setConnectTimeout(15000);
            connection.setReadTimeout(30000);
            connection.setRequestProperty("Accept-Encoding", "identity");
            int code = connection.getResponseCode();
            if (code < 200 || code >= 300) {
                throw new IOException("HTTP " + code);
            }
            //noinspection ResultOfMethodCallIgnored
            target.getParentFile().mkdirs();
            try (InputStream in = connection.getInputStream();
                 OutputStream out = new FileOutputStream(target)) {
                byte[] buffer = new byte[64 * 1024];
                int count;
                while ((count = in.read(buffer)) >= 0) {
                    out.write(buffer, 0, count);
                }
            }
        } finally {
            if (connection != null) connection.disconnect();
        }
    }

    private static void markDirtyLocked() {
        dirty = true;
    }

    /** 索引写盘；throttle=true 时同一秒内合并写。 */
    private static void saveLocked(boolean throttle) {
        if (!dirty || root == null) return;
        long now = System.currentTimeMillis();
        if (throttle && now - lastSaveAt < 1000) return;
        lastSaveAt = now;
        dirty = false;
        try {
            JSONObject object = new JSONObject();
            JSONArray array = new JSONArray();
            for (Entry entry : ENTRIES.values()) {
                JSONObject item = new JSONObject();
                item.put("key", entry.key);
                item.put("name", entry.name);
                item.put("url", entry.url);
                item.put("kind", entry.kind.name());
                item.put("size", entry.size);
                item.put("lastUsed", entry.lastUsed);
                array.put(item);
            }
            object.put("version", INDEX_VERSION);
            object.put("entries", array);
            File temp = new File(root, INDEX_FILE + ".tmp");
            try (FileOutputStream out = new FileOutputStream(temp)) {
                out.write(object.toString().getBytes(StandardCharsets.UTF_8));
            }
            //noinspection ResultOfMethodCallIgnored
            indexFile.delete();
            //noinspection ResultOfMethodCallIgnored
            temp.renameTo(indexFile);
        } catch (Exception e) {
            Log.w(TAG, "缓存索引写入失败: " + Io.describe(e));
        }
    }

    /** 载入索引并核对文件是否仍在（外部清理、崩溃残留都会在这里收敛）。 */
    private static void loadLocked() {
        if (loaded) return;
        loaded = true;
        if (indexFile == null || !indexFile.isFile()) return;
        try {
            String raw = new String(java.nio.file.Files.readAllBytes(indexFile.toPath()),
                    StandardCharsets.UTF_8);
            JSONObject object = new JSONObject(raw);
            JSONArray array = object.optJSONArray("entries");
            if (array == null) return;
            for (int index = 0; index < array.length(); index++) {
                JSONObject item = array.optJSONObject(index);
                if (item == null) continue;
                Entry entry = new Entry();
                entry.key = item.optString("key", "");
                entry.name = item.optString("name", "媒体");
                entry.url = item.optString("url", "");
                entry.kind = parseKind(item.optString("kind", "OTHER"));
                entry.size = item.optLong("size", 0);
                entry.lastUsed = item.optLong("lastUsed", 0);
                if (entry.key.isEmpty() || entry.url.isEmpty()) continue;
                File file = new File(root, entry.kind.dir + "/" + entry.key + "."
                        + extensionOf(entry.url));
                if (!file.isFile() || file.length() <= 0) continue;
                entry.file = file;
                entry.size = file.length();
                ENTRIES.put(entry.key, entry);
            }
        } catch (Exception e) {
            Log.w(TAG, "缓存索引读取失败，按空缓存继续: " + Io.describe(e));
            ENTRIES.clear();
        }
    }

    private static Kind parseKind(String name) {
        try {
            return Kind.valueOf(name);
        } catch (IllegalArgumentException e) {
            return Kind.OTHER;
        }
    }
}
