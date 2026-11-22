package com.lunarharness.mobile;

import android.content.Context;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.os.Handler;
import android.os.Looper;
import android.util.Log;

import org.json.JSONObject;

import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.Iterator;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * 服务器头像同步。
 *
 * 后端 /avatar/users 维护「称呼 → 头像地址」映射。安卓端把整份映射与头像文件都缓存到
 * 应用私有目录：启动时先用本地库存渲染，再拉取服务端映射做逐项比对，
 * 只有地址变化或本地文件缺失的头像才重新下载，避免每次进入页面都产生流量。
 *
 * 缓存文件：
 * - 映射库存 → avatar_map.json
 * - 自己 → user_avatar.jpg
 * - 月华 / 琉璃 → member_lunar.jpg / member_crystal.jpg
 * - 其它称呼（群成员）→ avatar_<nameHash>.jpg
 */
final class Avatars {

    interface Callback {
        void onUpdated(boolean changed);
    }

    private static final String TAG = "LunarAvatars";
    /** 头像映射库存文件：与头像图片一起构成完整的本地头像库。 */
    private static final String MAP_FILE = "avatar_map.json";
    private static final ExecutorService IO = Executors.newSingleThreadExecutor(runnable -> {
        Thread thread = new Thread(runnable, "lunar-avatar-sync");
        thread.setDaemon(true);
        return thread;
    });
    private static final Map<String, String> MAPPING = new ConcurrentHashMap<>();
    private static final Map<String, Bitmap> CACHE = new ConcurrentHashMap<>();
    /** 同步进行中到达的回调：完成后统一通知，避免页面错过刷新。 */
    private static final java.util.List<Callback> WAITING =
            new java.util.concurrent.CopyOnWriteArrayList<>();

    private static volatile boolean refreshing;
    private static volatile long lastRefreshAt;

    private Avatars() {
    }

    /** 程序关闭时释放头像位图缓存。 */
    static void clear() {
        CACHE.clear();
    }

    /** 称呼变化时立即允许重新拉取映射，不受 15 秒节流限制。 */
    static void resetThrottle() {
        lastRefreshAt = 0;
    }

    /** 拉取映射并下载变化的头像；回调在主线程，changed 表示有头像更新。 */
    static void refresh(Context context, Callback callback) {
        if (refreshing) {
            if (callback != null) WAITING.add(callback);
            return;
        }
        long now = System.currentTimeMillis();
        if (now - lastRefreshAt < 15000) return;
        refreshing = true;
        lastRefreshAt = now;
        if (callback != null) WAITING.add(callback);
        final Context app = context.getApplicationContext();
        IO.execute(() -> {
            boolean changed = false;
            try {
                LocalGateway gateway = LocalGateway.ensure(app);
                // 先用磁盘库存兜底：网络失败时界面仍能按上次的头像映射工作
                loadMapping(app);
                JSONObject root = new JSONObject(gateway.getString("/avatar/users"));
                JSONObject data = root.optJSONObject("data");
                JSONObject avatars = data == null ? null : data.optJSONObject("avatars");
                if (avatars != null) {
                    JSONObject next = new JSONObject();
                    Iterator<String> keys = avatars.keys();
                    while (keys.hasNext()) {
                        String name = keys.next();
                        String url = avatars.optString(name, "");
                        next.put(name, url);
                        File target = cacheFile(app, name);
                        // 库存里地址一致且图片仍存在：无需下载，只做比对
                        if (url.equals(MAPPING.get(name)) && target.isFile()) continue;
                        if (apply(app, name, url)) changed = true;
                    }
                    // 服务端映射是唯一事实来源：整体替换本地库存并落盘
                    MAPPING.clear();
                    Iterator<String> nextKeys = next.keys();
                    while (nextKeys.hasNext()) {
                        String name = nextKeys.next();
                        MAPPING.put(name, next.optString(name, ""));
                    }
                    saveMapping(app, next);
                }
                if (changed) {
                    CACHE.clear();
                    Log.i(TAG, "服务器头像已更新");
                }
            } catch (Exception e) {
                // 头像同步是旁路能力：失败只记录，界面继续用本地缓存 / 默认头像
                Log.w(TAG, "服务器头像拉取失败", e);
            } finally {
                refreshing = false;
            }
            final boolean result = changed;
            java.util.List<Callback> callbacks = new java.util.ArrayList<>(WAITING);
            WAITING.clear();
            if (!callbacks.isEmpty()) {
                new Handler(Looper.getMainLooper()).post(() -> {
                    for (Callback item : callbacks) item.onUpdated(result);
                });
            }
        });
    }

    /** 某个称呼的服务器头像位图；没有缓存返回 null。 */
    static Bitmap bitmap(Context context, String name) {
        if (name == null || name.isEmpty()) return null;
        Bitmap cached = CACHE.get(name);
        if (cached != null) return cached;
        File file = cacheFile(context, name);
        if (!file.isFile()) return null;
        try {
            Bitmap bitmap = BitmapFactory.decodeFile(file.getAbsolutePath());
            if (bitmap != null) CACHE.put(name, bitmap);
            return bitmap;
        } catch (OutOfMemoryError e) {
            return null;
        }
    }

    /** 下载单个称呼的头像；地址未变化且文件存在时直接返回 false。 */
    private static boolean apply(Context app, String name, String url) {
        if (name == null || name.trim().isEmpty() || url == null || url.isEmpty()) return false;
        File target = cacheFile(app, name);
        if (url.equals(UserConfig.avatarRemote(app, name)) && target.isFile()) return false;
        try {
            byte[] bytes = LocalGateway.ensure(app).getBytes(url);
            Bitmap decoded = BitmapFactory.decodeByteArray(bytes, 0, bytes.length);
            Bitmap square = LunarTheme.centerCropSquare(decoded, 192);
            if (square == null) return false;
            try (FileOutputStream out = new FileOutputStream(target)) {
                if (!square.compress(Bitmap.CompressFormat.JPEG, 90, out)) return false;
            }
            UserConfig.setAvatarRemote(app, name, url);
            return true;
        } catch (Exception e) {
            Log.w(TAG, "头像下载失败：" + name, e);
            return false;
        }
    }

    private static File cacheFile(Context context, String name) {
        if (name.equals(UserConfig.getUserName(context))) {
            return UserConfig.userAvatarFile(context, name);
        }
        if ("月华".equals(name)) return UserConfig.memberAvatarFile(context, false);
        if ("琉璃".equals(name)) return UserConfig.memberAvatarFile(context, true);
        return new File(context.getFilesDir(),
                "avatar_" + Integer.toHexString(name.hashCode()) + ".jpg");
    }

    /** 读取本地头像映射库存；文件不存在或损坏时保持空库存。 */
    private static void loadMapping(Context context) {
        File file = new File(context.getFilesDir(), MAP_FILE);
        if (!file.isFile()) return;
        try (InputStream in = new FileInputStream(file)) {
            JSONObject avatars = new JSONObject(
                    new String(Io.readAll(in), StandardCharsets.UTF_8));
            Iterator<String> keys = avatars.keys();
            while (keys.hasNext()) {
                String name = keys.next();
                MAPPING.put(name, avatars.optString(name, ""));
            }
        } catch (Exception e) {
            Log.w(TAG, "本地头像库存读取失败", e);
        }
    }

    /** 把服务端映射整体写回本地库存。 */
    private static void saveMapping(Context context, JSONObject avatars) {
        try (FileOutputStream out = new FileOutputStream(new File(context.getFilesDir(), MAP_FILE))) {
            out.write(avatars.toString().getBytes(StandardCharsets.UTF_8));
        } catch (Exception e) {
            Log.w(TAG, "本地头像库存写入失败", e);
        }
    }
}
