package com.lunarharness.mobile;

import android.content.Context;
import android.content.res.AssetManager;
import android.content.res.Configuration;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.LinearGradient;
import android.graphics.Paint;
import android.graphics.RectF;
import android.graphics.Shader;
import android.graphics.Typeface;
import android.graphics.drawable.Drawable;
import android.graphics.drawable.GradientDrawable;
import android.util.Log;

import java.io.File;
import java.io.IOException;
import java.io.InputStream;

/**
 * 安卓端 QQNT 设计令牌。
 *
 * 取值与 assets/styles/tokens.css 的 --qq-* 一一对应，深浅色两套：
 * 页面层次由外到内逐级变亮，靠 1px 分隔线与留白建立结构，不用重玻璃与大面积模糊。
 * 原生界面只消费这里的方法，禁止在 Activity 里另写颜色常量。
 */
final class LunarTheme {

    private static final String TAG = "LunarTheme";

    /** 唯一内置壁纸；其余壁纸由用户从相册导入并保存在本机。 */
    static final String DEFAULT_BACKGROUND_ASSET = "web/assets/background/tree-water.webp";

    /** 当前 APK 的 versionName（由 Gradle 从统一版本源写入）。 */
    static String versionLabel(Context context) {
        try {
            String version = context.getPackageManager()
                    .getPackageInfo(context.getPackageName(), 0).versionName;
            return version == null || version.trim().isEmpty() ? "未知版本" : version.trim();
        } catch (Exception e) {
            return "未知版本";
        }
    }

    private LunarTheme() {
    }

    // ==== 主题判定 ====

    static boolean dark(Context context) {
        int mode = context.getResources().getConfiguration().uiMode
                & Configuration.UI_MODE_NIGHT_MASK;
        return mode == Configuration.UI_MODE_NIGHT_YES;
    }

    // ==== 颜色（对应 --qq-*） ====

    static int accent(Context context) {
        return dark(context) ? 0xFF33AAFF : 0xFF0099FF;
    }

    static int appBg(Context context) {
        return dark(context) ? 0xFF101A24 : 0xFFE9F2FA;
    }

    static int panel(Context context) {
        return dark(context) ? 0xFF1C2733 : 0xFFFFFFFF;
    }

    /** 覆盖在壁纸上的内容面：半透明，保留壁纸质感。 */
    static int panelTranslucent(Context context) {
        return dark(context) ? 0xE61C2733 : 0xF2FFFFFF;
    }

    /**
     * 玻璃面板：比 panelTranslucent 再透一点，卡片叠在壁纸上能看见底图。
     * 只用于大面积容器；正文仍用不透的墨色，保证可读性。
     */
    static int glass(Context context) {
        return dark(context) ? 0xDA1B2530 : 0xE8FFFFFF;
    }

    /** 抽屉/浮层：比卡片更实，避免目录文字被壁纸干扰。 */
    static int glassStrong(Context context) {
        return dark(context) ? 0xF21B2530 : 0xF7FFFFFF;
    }

    static int fieldBg(Context context) {
        return dark(context) ? 0xFF24313F : 0xFFF2F6FA;
    }

    static int bubbleOther(Context context) {
        return dark(context) ? 0xFF24313F : 0xFFFFFFFF;
    }

    static int bubbleOtherText(Context context) {
        return text1(context);
    }

    static int text1(Context context) {
        return dark(context) ? 0xFFE8F1F8 : 0xFF17212B;
    }

    static int text2(Context context) {
        return dark(context) ? 0xFF9DAEBD : 0xFF5B6B7B;
    }

    static int text3(Context context) {
        return dark(context) ? 0xFF6E8091 : 0xFF93A1AF;
    }

    static int line(Context context) {
        return dark(context) ? 0x1AFFFFFF : 0x12112233;
    }

    // ==== 人格气泡（对应 --qq-bubble-lunar / --qq-bubble-crystal） ====
    // 自己 = 品牌蓝渐变，其他用户与两条人格 = 同一块中性面；
    // 人格只靠描边的主题色区分：月华红黑 → 红，琉璃蓝白 → 蓝，不做整块染色。

    static int bubbleLunarLine(Context context) {
        return dark(context) ? 0x6BFF7A8E : 0x57C83A4E;
    }

    static int bubbleCrystalLine(Context context) {
        return dark(context) ? 0x6B6CBAFF : 0x573084D2;
    }

    static int nameLunar(Context context) {
        return dark(context) ? 0xFFFF8D9E : 0xFFC53A4D;
    }

    static int nameCrystal(Context context) {
        return dark(context) ? 0xFF7CC4FF : 0xFF2D7CC9;
    }

    /** 别人的气泡：人格只换描边色，填充与其他用户一致。 */
    static Drawable otherBubble(Context context, String kind) {
        if ("lunar".equals(kind)) {
            return roundStroke(context, bubbleOther(context), 12, bubbleLunarLine(context));
        }
        if ("crystal".equals(kind)) {
            return roundStroke(context, bubbleOther(context), 12, bubbleCrystalLine(context));
        }
        return roundStroke(context, bubbleOther(context), 12, line(context));
    }

    /** 名称行颜色：人格用自己的主色，其他用户保持中性灰。 */
    static int senderColor(Context context, String kind) {
        if ("lunar".equals(kind)) return nameLunar(context);
        if ("crystal".equals(kind)) return nameCrystal(context);
        return text2(context);
    }

    static int danger(Context context) {
        return dark(context) ? 0xFFFF6B6D : 0xFFFF4D4F;
    }

    static int success(Context context) {
        return dark(context) ? 0xFF3ADB76 : 0xFF21C25E;
    }

    /** 柔和的上下渐变蒙层：比纯色更接近 QQNT 的浅淡通透感。 */
    static Drawable scrimDrawable(Context context) {
        GradientDrawable drawable = new GradientDrawable(
                GradientDrawable.Orientation.TOP_BOTTOM,
                dark(context)
                        ? new int[]{0xB3101A24, 0x99101A24, 0xB3101A24}
                        : new int[]{0xBFFFFFFF, 0x8CFFFFFF, 0xB8FFFFFF});
        return drawable;
    }

    // ==== 尺寸 ====

    static int dp(Context context, float value) {
        return Math.round(value * context.getResources().getDisplayMetrics().density);
    }

    static void applyStatusBar(android.view.Window window, Context context) {
        window.setStatusBarColor(dark(context) ? 0xFF101A24 : 0xFFF7FBFF);
        window.setNavigationBarColor(dark(context) ? 0xFF101A24 : 0xFFF7FBFF);
        int flags = window.getDecorView().getSystemUiVisibility();
        if (!dark(context)) {
            flags |= android.view.View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR;
        } else {
            flags &= ~android.view.View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR;
        }
        window.getDecorView().setSystemUiVisibility(flags);
    }

    // ==== 形状 ====

    static Drawable round(Context context, int color, float radiusDp) {
        GradientDrawable drawable = new GradientDrawable();
        drawable.setColor(color);
        drawable.setCornerRadius(dp(context, radiusDp));
        return drawable;
    }

    static Drawable roundStroke(Context context, int fill, float radiusDp, int strokeColor) {
        GradientDrawable drawable = new GradientDrawable();
        drawable.setColor(fill);
        drawable.setCornerRadius(dp(context, radiusDp));
        drawable.setStroke(Math.max(1, dp(context, 1)), strokeColor);
        return drawable;
    }

    /** 自己发出的气泡：水平渐变的品牌色。 */
    static Drawable selfBubble(Context context) {
        GradientDrawable drawable = new GradientDrawable(
                GradientDrawable.Orientation.LEFT_RIGHT,
                new int[]{0xFF22B8FF, 0xFF0090FF});
        drawable.setCornerRadius(dp(context, 10));
        return drawable;
    }

    /** 主按钮：品牌渐变胶囊。 */
    static Drawable accentPill(Context context) {
        GradientDrawable drawable = new GradientDrawable(
                GradientDrawable.Orientation.LEFT_RIGHT,
                new int[]{0xFF22B8FF, 0xFF0090FF});
        drawable.setCornerRadius(dp(context, 999));
        return drawable;
    }

    static Drawable accentSoftPill(Context context) {
        GradientDrawable drawable = new GradientDrawable();
        drawable.setColor(dark(context) ? 0x3322AAFF : 0x1A0099FF);
        drawable.setCornerRadius(dp(context, 999));
        return drawable;
    }

    // ==== 本地资源 ====

    /** 读取 APK 内置资源为位图；失败返回 null。 */
    static Bitmap assetBitmap(Context context, String path, int maxWidth) {
        AssetManager assets = context.getAssets();
        BitmapFactory.Options bounds = new BitmapFactory.Options();
        bounds.inJustDecodeBounds = true;
        try (InputStream in = assets.open(path)) {
            BitmapFactory.decodeStream(in, null, bounds);
        } catch (IOException e) {
            Log.w(TAG, "读取内置图片失败: " + path, e);
            return null;
        }
        BitmapFactory.Options options = new BitmapFactory.Options();
        options.inSampleSize = sampleSize(bounds.outWidth, maxWidth);
        try (InputStream in = assets.open(path)) {
            return BitmapFactory.decodeStream(in, null, options);
        } catch (IOException | OutOfMemoryError e) {
            Log.w(TAG, "解码内置图片失败: " + path, e);
            return null;
        }
    }

    private static int sampleSize(int width, int maxWidth) {
        if (maxWidth <= 0 || width <= maxWidth) return 1;
        int sample = 1;
        while (width / (sample * 2) >= maxWidth) sample *= 2;
        return sample;
    }

    /** 当前选择的壁纸；未设置时使用默认图。 */
    static Bitmap background(Context context, int maxWidth) {
        return wallpaper(context, UserConfig.getBackgroundKey(context), maxWidth);
    }

    /** 按壁纸键读取画面：空键为内置默认图，其余为用户导入的本机文件。 */
    static Bitmap wallpaper(Context context, String key, int maxWidth) {
        Bitmap custom = UserConfig.loadWallpaper(context, key, maxWidth);
        if (custom != null) return custom;
        return assetBitmap(context, DEFAULT_BACKGROUND_ASSET, maxWidth);
    }

    /**
     * 群成员头像。
     *
     * 优先使用服务器同步下来的缓存图；没有时从 APK 内置图标取 PNG 负载：
     * 仓库里的图标是 .ico 容器，内部为单张 PNG（偏移 22 字节起），
     * Android 没有 ICO 解码器，这里取出 PNG 再做圆形裁剪。
     */
    static Bitmap memberAvatar(Context context, boolean crystal) {
        File cached = UserConfig.memberAvatarFile(context, crystal);
        if (cached.isFile()) {
            try {
                Bitmap stored = BitmapFactory.decodeFile(cached.getAbsolutePath());
                if (stored != null) return circle(stored, 192);
            } catch (OutOfMemoryError ignored) {
                // 缓存损坏时回落到内置图标
            }
        }
        String path = crystal
                ? "web/assets/icon/icon_crystal.ico"
                : "web/assets/icon/icon.ico";
        Bitmap png = decodeIcoPng(context, path);
        return png != null ? png : initialAvatar(crystal ? "琉" : "月", 96);
    }

    private static Bitmap decodeIcoPng(Context context, String path) {
        try (InputStream in = context.getAssets().open(path)) {
            byte[] header = new byte[22];
            int read = 0;
            while (read < header.length) {
                int count = in.read(header, read, header.length - read);
                if (count < 0) return null;
                read += count;
            }
            if (header[0] != 0 || header[1] != 0 || header[2] != 1 || header[3] != 0) return null;
            byte[] payload = Io.readAll(in);
            // PNG 签名必须完整落在负载开头，否则说明该 ico 不是 PNG 编码
            if (payload.length < 8 || (payload[0] & 0xFF) != 0x89 || payload[1] != 'P') return null;
            return BitmapFactory.decodeByteArray(payload, 0, payload.length);
        } catch (IOException | OutOfMemoryError e) {
            Log.w(TAG, "解析内置头像失败: " + path, e);
            return null;
        }
    }

    /** 按称呼生成渐变色首字头像，颜色由称呼哈希决定（与网页端规则一致）。 */
    static Bitmap initialAvatar(String name, int size) {
        String label = name == null || name.trim().isEmpty() ? "我" : name.trim();
        int first = label.codePointAt(0);
        String text = new String(Character.toChars(first));
        int hue = 0;
        for (int index = 0; index < label.length(); index++) {
            hue = (hue * 31 + label.charAt(index)) % 360;
        }
        int from = Color.HSVToColor(new float[]{hue, 0.82f, 0.80f});
        int to = Color.HSVToColor(new float[]{(hue + 42) % 360, 0.78f, 0.66f});
        Bitmap bitmap = Bitmap.createBitmap(size, size, Bitmap.Config.ARGB_8888);
        Canvas canvas = new Canvas(bitmap);
        Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
        RectF rect = new RectF(0, 0, size, size);
        paint.setShader(new LinearGradient(0, 0, size, size, from, to, Shader.TileMode.CLAMP));
        canvas.drawRoundRect(rect, size * 0.28f, size * 0.28f, paint);
        paint.setShader(null);
        paint.setColor(Color.WHITE);
        paint.setTextAlign(Paint.Align.CENTER);
        paint.setTypeface(Typeface.create(Typeface.DEFAULT, Typeface.BOLD));
        paint.setTextSize(size * 0.46f);
        Paint.FontMetrics metrics = paint.getFontMetrics();
        float baseline = size / 2f - (metrics.ascent + metrics.descent) / 2f;
        canvas.drawText(text, size / 2f, baseline, paint);
        return bitmap;
    }

    /** 裁剪为圆形头像。 */
    static Bitmap circle(Bitmap source, int size) {
        if (source == null) return null;
        Bitmap output = Bitmap.createBitmap(size, size, Bitmap.Config.ARGB_8888);
        Canvas canvas = new Canvas(output);
        android.graphics.Path clip = new android.graphics.Path();
        clip.addCircle(size / 2f, size / 2f, size / 2f, android.graphics.Path.Direction.CW);
        canvas.clipPath(clip);
        float scale = Math.max(size / (float) source.getWidth(), size / (float) source.getHeight());
        canvas.translate((size - source.getWidth() * scale) / 2f,
                (size - source.getHeight() * scale) / 2f);
        canvas.scale(scale, scale);
        Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
        paint.setFilterBitmap(true);
        canvas.drawBitmap(source, 0, 0, paint);
        return output;
    }

    /** 用户头像：优先使用当前称呼对应的服务器/本地头像，没有则用品牌色首字头像。 */
    static Bitmap userAvatar(Context context, String name, int size) {
        Bitmap stored = UserConfig.loadAvatar(context, name);
        if (stored != null) {
            Bitmap squared = centerCropSquare(stored, size);
            if (squared != null) return circle(squared, size);
        }
        return circle(accentAvatar(name, size), size);
    }

    /** 品牌色首字头像：自己使用，与全局强调色保持一致。 */
    static Bitmap accentAvatar(String name, int size) {
        String label = name == null || name.trim().isEmpty() ? "我" : name.trim();
        String text = new String(Character.toChars(label.codePointAt(0)));
        Bitmap bitmap = Bitmap.createBitmap(size, size, Bitmap.Config.ARGB_8888);
        Canvas canvas = new Canvas(bitmap);
        Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
        paint.setShader(new LinearGradient(0, 0, size, size,
                0xFF22B8FF, 0xFF0090FF, Shader.TileMode.CLAMP));
        canvas.drawRoundRect(new RectF(0, 0, size, size), size * 0.28f, size * 0.28f, paint);
        paint.setShader(null);
        paint.setColor(Color.WHITE);
        paint.setTextAlign(Paint.Align.CENTER);
        paint.setTypeface(Typeface.create(Typeface.DEFAULT, Typeface.BOLD));
        paint.setTextSize(size * 0.46f);
        Paint.FontMetrics metrics = paint.getFontMetrics();
        float baseline = size / 2f - (metrics.ascent + metrics.descent) / 2f;
        canvas.drawText(text, size / 2f, baseline, paint);
        return bitmap;
    }

    /** 居中裁成正方形并缩放到目标边长。 */
    static Bitmap centerCropSquare(Bitmap source, int size) {
        if (source == null) return null;
        int edge = Math.min(source.getWidth(), source.getHeight());
        if (edge <= 0) return null;
        Bitmap cropped = Bitmap.createBitmap(source,
                (source.getWidth() - edge) / 2, (source.getHeight() - edge) / 2, edge, edge);
        if (cropped.getWidth() != size) {
            Bitmap scaled = Bitmap.createScaledBitmap(cropped, size, size, true);
            if (scaled != cropped) cropped.recycle();
            cropped = scaled;
        }
        return cropped;
    }
}
