package com.lunarharness.mobile;

import android.content.Context;
import android.content.res.Resources;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.ImageDecoder;
import android.graphics.drawable.AnimatedImageDrawable;
import android.graphics.drawable.BitmapDrawable;
import android.graphics.drawable.Drawable;
import android.util.LruCache;
import android.widget.ImageView;

import java.io.File;
import java.io.FileInputStream;
import java.io.InputStream;
import java.nio.ByteBuffer;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * 消息图片加载。
 *
 * 图片地址统一走本地容器（局域网或中继），按解码后的字节数做内存缓存，
 * 列表复用时先比对目标地址，避免慢图覆盖新位置。
 *
 * 磁盘缓存交给 MediaCache 统一管理：图片、动图、音频、视频共用一个容量上限，
 * 用户可以在设置页查看、导出与清理，不再由这里各管一套固定张数。
 *
 * 部分平台会把 GIF 存成 .png / .jpg（网页与 QQ 转发时常见），因此这里不信任
 * 扩展名与响应 Content-Type，统一按文件头判断真实格式；动图走动图解码。
 */
final class MediaLoader {

    interface Callback {
        void onLoaded(Drawable drawable, int width, int height);
    }

    /** 只读尺寸的回调：宽高为 0 表示这张图不可用。 */
    interface SizeCallback {
        void onMeasured(int width, int height);
    }

    private static volatile Context app;

    private static final ExecutorService POOL = Executors.newFixedThreadPool(3, runnable -> {
        Thread thread = new Thread(runnable, "lunar-image");
        thread.setDaemon(true);
        return thread;
    });

    /**
     * 只读文件头的测量线程池。
     *
     * 与像素解码分开：测量每张只要几毫秒，不能被大图解码排队拖慢；
     * 打开聊天时几十张图要在首屏前全部测完。
     */
    private static final ExecutorService MEASURE_POOL = Executors.newFixedThreadPool(6, runnable -> {
        Thread thread = new Thread(runnable, "lunar-image-measure");
        thread.setDaemon(true);
        return thread;
    });

    /** 同一地址只测一次：并发请求挂到同一个等待队列，避免重复下载。 */
    private static final Map<String, List<SizeCallback>> SIZE_WAITERS = new HashMap<>();

    private static final LruCache<String, Bitmap> CACHE =
            new LruCache<String, Bitmap>((int) (Runtime.getRuntime().maxMemory() / 6)) {
                @Override
                protected int sizeOf(String key, Bitmap value) {
                    return value.getByteCount();
                }
            };

    /**
     * 已解码图片的宽高。
     *
     * 历史消息在打开时预先拉取缩略图，列表绑定阶段就能按真实比例占位；
     * 否则每张图都要先以占位高度渲染、等解码完成再撑高，滚动时整列会突然位移。
     */
    private static final LruCache<String, int[]> SIZE_CACHE = new LruCache<>(512);

    /** GIF 原始字节缓存：动图每次按视图重新解码，避免共享有状态的 Drawable。 */
    private static final LruCache<String, byte[]> ANIMATED_CACHE =
            new LruCache<String, byte[]>((int) (Runtime.getRuntime().maxMemory() / 16)) {
                @Override
                protected int sizeOf(String key, byte[] value) {
                    return value.length;
                }
            };

    private MediaLoader() {
    }

    /** 准备缓存；在聊天页创建时调用一次。 */
    static void init(Context context) {
        app = context.getApplicationContext();
        MediaCache.init(app);
    }

    static void loadAsync(String path, int maxWidth, Callback callback) {
        if (path == null || path.isEmpty()) {
            callback.onLoaded(null, 0, 0);
            return;
        }
        String key = cacheKey(path);
        Bitmap cached = CACHE.get(key);
        if (cached != null) {
            rememberSize(key, cached.getWidth(), cached.getHeight());
            callback.onLoaded(bitmapDrawable(cached), cached.getWidth(), cached.getHeight());
            return;
        }
        byte[] cachedGif = ANIMATED_CACHE.get(key);
        if (cachedGif != null) {
            POOL.execute(() -> {
                LoadedImage image = decodeAnimated(cachedGif, maxWidth);
                rememberSize(key, image.width, image.height);
                callback.onLoaded(image.drawable, image.width, image.height);
            });
            return;
        }
        POOL.execute(() -> {
            byte[] bytes = fetchBytes(path);
            if (bytes == null) {
                callback.onLoaded(null, 0, 0);
                return;
            }
            ImageHeader.Sniff sniff = ImageHeader.sniff(bytes);
            if (sniff != null && sniff.animated) {
                ANIMATED_CACHE.put(key, bytes);
                LoadedImage image = decodeAnimated(bytes, maxWidth);
                rememberSize(key, image.width, image.height);
                callback.onLoaded(image.drawable, image.width, image.height);
                return;
            }
            Bitmap bitmap = decodeBitmap(bytes, maxWidth);
            if (bitmap == null) {
                callback.onLoaded(null, 0, 0);
                return;
            }
            CACHE.put(key, bitmap);
            rememberSize(key, bitmap.getWidth(), bitmap.getHeight());
            callback.onLoaded(bitmapDrawable(bitmap), bitmap.getWidth(), bitmap.getHeight());
        });
    }

    /** 已知的图片宽高；未加载过时返回 null。 */
    static int[] knownSize(String path) {
        if (path == null || path.isEmpty()) return null;
        return SIZE_CACHE.get(cacheKey(path));
    }

    /**
     * 已经解码在内存里的图片，可直接同步上屏。
     *
     * 列表绑定阶段先问一次：命中就当场贴上，不排队、不闪占位；
     * 预解码过的前几屏因此完全同步显示。
     */
    static Drawable cachedDrawable(String path) {
        if (path == null || path.isEmpty()) return null;
        Bitmap bitmap = CACHE.get(cacheKey(path));
        return bitmap == null ? null : bitmapDrawable(bitmap);
    }

    /**
     * 只读取图片宽高，不解码像素。
     *
     * 列表真正需要的是「最终占位高度」，而宽高在文件头里就有
     * （JPEG / PNG / GIF / WebP 都支持），比完整解码快一个量级，也不占 Bitmap 内存。
     * 字节走同一套磁盘缓存，后面真正显示时就是本地读取，不再有网络等待。
     *
     * 回调在测量线程池上执行，调用方需要自己切回主线程。
     */
    static void measure(final String path, final SizeCallback callback) {
        if (path == null || path.isEmpty()) {
            callback.onMeasured(0, 0);
            return;
        }
        final String key = cacheKey(path);
        synchronized (SIZE_WAITERS) {
            int[] known = SIZE_CACHE.get(key);
            if (known != null) {
                callback.onMeasured(known[0], known[1]);
                return;
            }
            Bitmap decoded = CACHE.get(key);
            if (decoded != null) {
                rememberSize(key, decoded.getWidth(), decoded.getHeight());
                callback.onMeasured(decoded.getWidth(), decoded.getHeight());
                return;
            }
            List<SizeCallback> waiting = SIZE_WAITERS.get(key);
            if (waiting != null) {
                waiting.add(callback);
                return;
            }
            waiting = new ArrayList<>();
            waiting.add(callback);
            SIZE_WAITERS.put(key, waiting);
        }
        MEASURE_POOL.execute(() -> {
            int width = 0;
            int height = 0;
            try {
                byte[] bytes = fetchBytes(path);
                if (bytes != null && bytes.length > 0) {
                    BitmapFactory.Options bounds = new BitmapFactory.Options();
                    bounds.inJustDecodeBounds = true;
                    BitmapFactory.decodeByteArray(bytes, 0, bytes.length, bounds);
                    width = bounds.outWidth;
                    height = bounds.outHeight;
                }
            } catch (Exception | OutOfMemoryError e) {
                android.util.Log.w("LunarImage", "尺寸读取失败: " + describe(path), e);
            }
            if (width > 0 && height > 0) rememberSize(key, width, height);
            List<SizeCallback> targets;
            synchronized (SIZE_WAITERS) {
                targets = SIZE_WAITERS.remove(key);
            }
            if (targets == null) return;
            for (SizeCallback target : targets) {
                try {
                    target.onMeasured(width, height);
                } catch (RuntimeException e) {
                    // 单个等待方出错不能拖住同地址的其余等待方
                    android.util.Log.w("LunarImage", "尺寸回调失败: " + describe(path), e);
                }
            }
        });
    }

    /** 登记已知宽高：历史记录里带着上次测得的尺寸，打开即可按最终比例占位。 */
    static void remember(String path, int width, int height) {
        if (path == null || path.isEmpty()) return;
        rememberSize(cacheKey(path), width, height);
    }

    /** 预取图片（缓存命中时同步完成）；onDone 只用于统计完成数，可为 null。 */
    static void preload(String path, int maxWidth, Runnable onDone) {
        loadAsync(path, maxWidth, (drawable, width, height) -> {
            if (onDone != null) onDone.run();
        });
    }

    private static void rememberSize(String key, int width, int height) {
        if (width > 0 && height > 0) {
            SIZE_CACHE.put(key, new int[]{width, height});
        }
    }

    /** 页面或程序关闭时释放全部内存缓存。 */
    static void clear() {
        CACHE.evictAll();
        ANIMATED_CACHE.evictAll();
        SIZE_CACHE.evictAll();
        synchronized (SIZE_WAITERS) {
            SIZE_WAITERS.clear();
        }
    }

    /** 设置到 ImageView 后再次启动动图，兼容部分机型在 attach 前 start 不生效。 */
    static void startIfAnimated(Drawable drawable) {
        if (drawable instanceof AnimatedImageDrawable) {
            ((AnimatedImageDrawable) drawable).start();
        }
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

    private static Drawable bitmapDrawable(Bitmap bitmap) {
        return new BitmapDrawable(Resources.getSystem(), bitmap);
    }

    private static byte[] fetchBytes(String path) {
        try {
            if (path.startsWith("data:image/")) {
                int comma = path.indexOf(',');
                if (comma < 0) return null;
                return android.util.Base64.decode(path.substring(comma + 1),
                        android.util.Base64.DEFAULT);
            }
            // 先读统一媒体缓存：命中即复用，未命中由 MediaCache 落盘
            File cached = app == null ? null : MediaCache.touch(app, path);
            if (cached != null) {
                byte[] bytes = readFile(cached);
                if (bytes != null && bytes.length > 0) return bytes;
            }
            LocalGateway gateway = LocalGateway.current();
            if (gateway == null || app == null) return null;
            File stored = MediaCache.fetch(app, gateway, path, null);
            return stored == null ? null : readFile(stored);
        } catch (Exception | OutOfMemoryError e) {
            android.util.Log.w("LunarImage", "图片读取失败: " + describe(path), e);
            return null;
        }
    }

    private static byte[] readFile(File file) {
        try (InputStream in = new FileInputStream(file)) {
            return Io.readAll(in);
        } catch (Exception e) {
            return null;
        }
    }

    private static Bitmap decodeBitmap(byte[] bytes, int maxWidth) {
        BitmapFactory.Options bounds = new BitmapFactory.Options();
        bounds.inJustDecodeBounds = true;
        BitmapFactory.decodeByteArray(bytes, 0, bytes.length, bounds);
        BitmapFactory.Options options = new BitmapFactory.Options();
        int sample = 1;
        while (maxWidth > 0 && bounds.outWidth / (sample * 2) >= maxWidth) sample *= 2;
        options.inSampleSize = sample;
        Bitmap bitmap = BitmapFactory.decodeByteArray(bytes, 0, bytes.length, options);
        if (bitmap == null) {
            android.util.Log.w("LunarImage", "图片解码失败: bytes=" + bytes.length
                    + " mime=" + bounds.outMimeType);
        }
        return bitmap;
    }

    /** 动图解码：ImageDecoder 同时覆盖 GIF 与动态 WebP（最低支持 Android 9）。 */
    private static LoadedImage decodeAnimated(byte[] bytes, int maxWidth) {
        try {
            ImageDecoder.Source source = ImageDecoder.createSource(ByteBuffer.wrap(bytes));
            Drawable drawable = ImageDecoder.decodeDrawable(source, (decoder, info, src) -> {
                int width = info.getSize().getWidth();
                int height = info.getSize().getHeight();
                if (maxWidth > 0 && width > maxWidth && height > 0) {
                    int targetHeight = Math.max(1,
                            Math.round(height * (maxWidth / (float) width)));
                    decoder.setTargetSize(maxWidth, targetHeight);
                }
            });
            if (drawable instanceof AnimatedImageDrawable) {
                AnimatedImageDrawable animated = (AnimatedImageDrawable) drawable;
                animated.setRepeatCount(AnimatedImageDrawable.REPEAT_INFINITE);
                animated.start();
            }
            return new LoadedImage(drawable,
                    drawable.getIntrinsicWidth(), drawable.getIntrinsicHeight());
        } catch (Exception | OutOfMemoryError e) {
            android.util.Log.w("LunarImage", "GIF 解码失败", e);
        }
        // 动图解码失败时退回首帧静态图，至少保证消息可见
        Bitmap bitmap = decodeBitmap(bytes, maxWidth);
        return bitmap == null ? new LoadedImage(null, 0, 0)
                : new LoadedImage(bitmapDrawable(bitmap), bitmap.getWidth(), bitmap.getHeight());
    }

    private static final class LoadedImage {
        final Drawable drawable;
        final int width;
        final int height;

        LoadedImage(Drawable drawable, int width, int height) {
            this.drawable = drawable;
            this.width = width;
            this.height = height;
        }
    }
}
