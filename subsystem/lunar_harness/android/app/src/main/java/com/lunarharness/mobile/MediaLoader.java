package com.lunarharness.mobile;

import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.util.LruCache;
import android.widget.ImageView;

import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * 消息图片加载。
 *
 * 图片地址统一走本地容器（局域网或中继），按解码后的字节数做内存缓存，
 * 列表复用时先比对目标地址，避免慢图覆盖新位置。
 */
final class MediaLoader {

    interface Callback {
        void onLoaded(Bitmap bitmap);
    }

    private static final ExecutorService POOL = Executors.newFixedThreadPool(3, runnable -> {
        Thread thread = new Thread(runnable, "lunar-image");
        thread.setDaemon(true);
        return thread;
    });

    private static final LruCache<String, Bitmap> CACHE =
            new LruCache<String, Bitmap>((int) (Runtime.getRuntime().maxMemory() / 8)) {
                @Override
                protected int sizeOf(String key, Bitmap value) {
                    return value.getByteCount();
                }
            };

    private MediaLoader() {
    }

    static void load(ImageView view, String path, int maxWidth) {
        if (view == null) return;
        if (path == null || path.isEmpty()) {
            view.setImageDrawable(null);
            return;
        }
        view.setTag(path);
        String key = cacheKey(path);
        Bitmap cached = CACHE.get(key);
        if (cached != null) {
            view.setImageBitmap(cached);
            return;
        }
        view.setImageDrawable(null);
        loadAsync(path, maxWidth, bitmap -> {
            if (bitmap == null) return;
            // 解码在工作线程完成，视图赋值必须回主线程
            view.post(() -> {
                if (path.equals(view.getTag())) view.setImageBitmap(bitmap);
            });
        });
    }

    static void loadAsync(String path, int maxWidth, Callback callback) {
        String key = cacheKey(path);
        Bitmap cached = CACHE.get(key);
        if (cached != null) {
            callback.onLoaded(cached);
            return;
        }
        POOL.execute(() -> {
            Bitmap bitmap = fetch(path, maxWidth);
            if (bitmap != null) CACHE.put(key, bitmap);
            callback.onLoaded(bitmap);
        });
    }

    /**
     * 缓存键：data URL 长度可达数 MB，不能把整串当作缓存键常驻内存；
     * 普通路径原样使用，data URL 用长度 + 哈希做稳定且定长的标识。
     */
    private static String cacheKey(String path) {
        if (!path.startsWith("data:")) return path;
        return "data-" + path.length() + "-" + Integer.toHexString(path.hashCode());
    }

    /** 日志里只显示路径类型与长度，避免把整段 base64 打进 logcat。 */
    private static String describe(String path) {
        return path.startsWith("data:") ? "data-url(" + path.length() + ")" : path;
    }

    private static Bitmap fetch(String path, int maxWidth) {
        try {
            byte[] bytes;
            if (path.startsWith("data:image/")) {
                int comma = path.indexOf(',');
                if (comma < 0) return null;
                bytes = android.util.Base64.decode(path.substring(comma + 1),
                        android.util.Base64.DEFAULT);
            } else {
                LocalGateway gateway = LocalGateway.current();
                if (gateway == null) return null;
                bytes = gateway.getBytes(path);
            }
            BitmapFactory.Options bounds = new BitmapFactory.Options();
            bounds.inJustDecodeBounds = true;
            BitmapFactory.decodeByteArray(bytes, 0, bytes.length, bounds);
            BitmapFactory.Options options = new BitmapFactory.Options();
            int sample = 1;
            while (maxWidth > 0 && bounds.outWidth / (sample * 2) >= maxWidth) sample *= 2;
            options.inSampleSize = sample;
            Bitmap bitmap = BitmapFactory.decodeByteArray(bytes, 0, bytes.length, options);
            if (bitmap == null) {
                android.util.Log.w("LunarImage", "图片解码失败: " + describe(path)
                        + " bytes=" + bytes.length + " mime=" + bounds.outMimeType);
            }
            return bitmap;
        } catch (Exception | OutOfMemoryError e) {
            android.util.Log.w("LunarImage", "图片加载失败: " + describe(path), e);
            return null;
        }
    }
}
