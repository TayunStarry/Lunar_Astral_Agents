package com.lunarharness.mobile;

import android.content.Context;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.os.Handler;
import android.os.Looper;
import android.util.Log;

import org.json.JSONObject;

import java.io.File;
import java.io.FileOutputStream;
import java.util.Iterator;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * 服务器头像同步。
 *
 * 后端 /avatar/users 维护「称呼 → 头像地址」映射。安卓端拉取映射后，
 * 把每个称呼的头像下载到应用私有目录；界面优先读缓存，只有映射地址变化时
 * 才重新下载，避免每次进入页面都产生流量。
 *
 * 缓存文件：
 * - 自己 → user_avatar.jpg
 * - 月华 / 琉璃 → member_lunar.jpg / member_crystal.jpg
 * - 其它称呼（群成员）→ avatar_<nameHash>.jpg
 */
final class Avatars {

    interface Callback {
        void onUpdated(boolean changed);
    }

    private static final String TAG = "LunarAvatars";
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
                JSONObject root = new JSONObject(gateway.getString("/avatar/users"));
                JSONObject data = root.optJSONObject("data");
                JSONObject avatars = data == null ? null : data.optJSONObject("avatars");
                if (avatars != null) {
                    Iterator<String> keys = avatars.keys();
                    while (keys.hasNext()) {
                        String name = keys.next();
                        String url = avatars.optString(name, "");
                        MAPPING.put(name, url);
                        if (apply(app, name, url)) changed = true;
                    }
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
}
