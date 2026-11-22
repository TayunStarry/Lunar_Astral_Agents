package com.lunarharness.mobile;

import android.content.Context;
import android.content.res.Resources;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.Canvas;
import android.graphics.ColorFilter;
import android.graphics.ImageDecoder;
import android.graphics.Movie;
import android.graphics.PixelFormat;
import android.graphics.Rect;
import android.graphics.drawable.AnimatedImageDrawable;
import android.graphics.drawable.BitmapDrawable;
import android.graphics.drawable.Drawable;
import android.os.Build;
import android.os.SystemClock;
import android.util.LruCache;
import android.widget.ImageView;

import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.Arrays;
import java.util.Locale;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * 消息图片加载。
 *
 * 图片地址统一走本地容器（局域网或中继），按解码后的字节数做内存缓存，
 * 列表复用时先比对目标地址，避免慢图覆盖新位置。
 *
 * 磁盘缓存分两档：缩略图与全尺寸各自保留最新 48 张（用户指定额度），
 * 打开聊天或点开大图时优先读盘，不再重复下载。
 *
 * 部分平台会把 GIF 存成 .png / .jpg（网页与 QQ 转发时常见），因此这里不信任
 * 扩展名与响应 Content-Type，统一按文件头判断真实格式；动图走动图解码。
 */
final class MediaLoader {

    interface Callback {
        void onLoaded(Drawable drawable, int width, int height);
    }

    /** 缩略图 / 全尺寸各自的磁盘缓存额度。 */
    private static final int DISK_THUMB_LIMIT = 48;
    private static final int DISK_FULL_LIMIT = 48;
    private static final Object DISK_LOCK = new Object();

    private static volatile File thumbDir;
    private static volatile File fullDir;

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

    /** 准备磁盘缓存目录；在聊天页创建时调用一次。 */
    static void init(Context context) {
        if (thumbDir != null && fullDir != null) return;
        File base = new File(context.getApplicationContext().getCacheDir(), "chat-images");
        thumbDir = new File(base, "thumb");
        fullDir = new File(base, "full");
        //noinspection ResultOfMethodCallIgnored
        thumbDir.mkdirs();
        //noinspection ResultOfMethodCallIgnored
        fullDir.mkdirs();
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
    }

    /** 设置到 ImageView 后再次启动动图，兼容部分机型在 attach 前 start 不生效。 */
    static void startIfAnimated(Drawable drawable) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P
                && drawable instanceof AnimatedImageDrawable) {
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
            // 先读本地磁盘：缩略图与全尺寸各自独立额度，命中即直接复用
            File cached = diskFile(path);
            if (cached != null && cached.isFile()) {
                byte[] bytes = readFile(cached);
                if (bytes != null && bytes.length > 0) {
                    //noinspection ResultOfMethodCallIgnored
                    cached.setLastModified(System.currentTimeMillis());
                    return bytes;
                }
            }
            LocalGateway gateway = LocalGateway.current();
            if (gateway == null) return null;
            byte[] bytes = gateway.getBytes(path);
            if (bytes != null) storeFile(path, bytes);
            return bytes;
        } catch (Exception | OutOfMemoryError e) {
            android.util.Log.w("LunarImage", "图片读取失败: " + describe(path), e);
            return null;
        }
    }

    /** 磁盘文件：缩略图端点与全尺寸读取分别落在两个目录。 */
    private static File diskFile(String path) {
        File dir = path.contains("/file/thumb/") ? thumbDir : fullDir;
        if (dir == null) return null;
        return new File(dir, hash(path) + ".img");
    }

    private static void storeFile(String path, byte[] bytes) {
        File target = diskFile(path);
        if (target == null) return;
        try (FileOutputStream out = new FileOutputStream(target)) {
            out.write(bytes);
        } catch (Exception e) {
            android.util.Log.w("LunarImage", "图片写入磁盘失败: " + describe(path), e);
            return;
        }
        trimDisk(target.getParentFile(),
                path.contains("/file/thumb/") ? DISK_THUMB_LIMIT : DISK_FULL_LIMIT);
    }

    /** 超出额度时按最近使用时间删除最旧的文件。 */
    private static void trimDisk(File dir, int limit) {
        if (dir == null) return;
        synchronized (DISK_LOCK) {
            File[] files = dir.listFiles();
            if (files == null || files.length <= limit) return;
            Arrays.sort(files, (left, right) -> Long.compare(left.lastModified(), right.lastModified()));
            for (int index = 0; index < files.length - limit; index++) {
                //noinspection ResultOfMethodCallIgnored
                files[index].delete();
            }
        }
    }

    private static byte[] readFile(File file) {
        try (InputStream in = new FileInputStream(file)) {
            return Io.readAll(in);
        } catch (Exception e) {
            return null;
        }
    }

    private static String hash(String value) {
        try {
            MessageDigest digest = MessageDigest.getInstance("SHA-256");
            byte[] bytes = digest.digest(value.getBytes(StandardCharsets.UTF_8));
            StringBuilder builder = new StringBuilder(bytes.length * 2);
            for (byte item : bytes) builder.append(String.format(Locale.ROOT, "%02x", item));
            return builder.toString();
        } catch (Exception e) {
            return Integer.toHexString(value.hashCode());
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

    /** 动图解码：API 28+ 用 ImageDecoder（GIF / 动态 WebP），API 24-27 用 Movie 逐帧绘制 GIF。 */
    private static LoadedImage decodeAnimated(byte[] bytes, int maxWidth) {
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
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
            }
            Movie movie = Movie.decodeByteArray(bytes, 0, bytes.length);
            if (movie != null) {
                return new LoadedImage(new MovieDrawable(movie), movie.width(), movie.height());
            }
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

    /** API 24-27 的 GIF 逐帧 Drawable（Movie 解码）。 */
    private static final class MovieDrawable extends Drawable {
        private final Movie movie;
        private boolean running;
        private boolean scheduled;

        private final Runnable ticker = new Runnable() {
            @Override
            public void run() {
                scheduled = false;
                if (!running) return;
                invalidateSelf();
                scheduleNext();
            }
        };

        MovieDrawable(Movie movie) {
            this.movie = movie;
        }

        private void scheduleNext() {
            if (!running || scheduled) return;
            scheduled = true;
            scheduleSelf(ticker, 33);
        }

        @Override
        public void draw(Canvas canvas) {
            Rect bounds = getBounds();
            int width = movie.width();
            int height = movie.height();
            if (width <= 0 || height <= 0 || bounds.isEmpty()) return;

            float scale = Math.min(bounds.width() / (float) width,
                    bounds.height() / (float) height);
            int dx = bounds.left + Math.round((bounds.width() - width * scale) / 2f);
            int dy = bounds.top + Math.round((bounds.height() - height * scale) / 2f);

            int duration = movie.duration();
            if (duration <= 0) duration = 1000;
            movie.setTime((int) (SystemClock.uptimeMillis() % duration));

            int save = canvas.save();
            canvas.translate(dx, dy);
            canvas.scale(scale, scale);
            movie.draw(canvas, 0, 0);
            canvas.restoreToCount(save);
            scheduleNext();
        }

        @Override
        public boolean setVisible(boolean visible, boolean restart) {
            boolean changed = super.setVisible(visible, restart);
            running = visible;
            if (visible) {
                scheduleNext();
            } else {
                unscheduleSelf(ticker);
                scheduled = false;
            }
            return changed;
        }

        @Override
        public void setAlpha(int alpha) {
            // Movie 不支持透明度
        }

        @Override
        public void setColorFilter(ColorFilter colorFilter) {
            // Movie 不支持颜色滤镜
        }

        @Override
        public int getOpacity() {
            return PixelFormat.TRANSLUCENT;
        }

        @Override
        public int getIntrinsicWidth() {
            return movie.width();
        }

        @Override
        public int getIntrinsicHeight() {
            return movie.height();
        }
    }
}
