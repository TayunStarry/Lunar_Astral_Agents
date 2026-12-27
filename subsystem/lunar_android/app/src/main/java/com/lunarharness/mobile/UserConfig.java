package com.lunarharness.mobile;

import android.content.Context;
import android.content.SharedPreferences;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;

/**
 * 用户身份、壁纸与悬浮窗组件开关的读写。
 *
 * 原生界面与悬浮窗共用这一份配置：称呼、头像、壁纸都只在这里保存，
 * 不再与网页 localStorage 各存一份，避免两端用户名不一致。
 */
final class UserConfig {

    /** 与前端 assets/core/constants.js 的 DEFAULT_USER_NAME 保持一致。 */
    static final String DEFAULT_NAME = "子幽";

    /** 用户名最大字符数（按 Unicode 码点计，与后端 textutil.MaxUserNameRunes 一致）。 */
    private static final int MAX_NAME_RUNES = 32;

    /** 会破坏 `[用户: 名字]: ` 前缀语法或路径的非法字符（与后端 textutil 一致）。 */
    private static final String INVALID_NAME_CHARS = "[]:：\\/:*?\"<>|";

    private static final String PREFS = "lunar_android_prefs";
    private static final String KEY_NAME = "user_name";
    private static final String KEY_SHOW_SEND = "float_show_send";
    private static final String KEY_TEXT_MODE = "float_text_mode";
    private static final String KEY_BACKGROUND = "app_background";
    private static final String KEY_AVATAR_REMOTE = "avatar_remote_url";
    private static final String KEY_CACHE_LIMIT = "media_cache_limit";
    /** 媒体缓存默认上限 2 GB：够存一批歌曲与短视频，又不会无声吃掉整块存储。 */
    static final long DEFAULT_CACHE_LIMIT = 2L * 1024 * 1024 * 1024;
    private static final String AVATAR_PREFIX = "user_avatar_";

    private UserConfig() {
    }

    static SharedPreferences prefs(Context context) {
        return context.getSharedPreferences(PREFS, Context.MODE_PRIVATE);
    }

    /** 去掉首尾空白后是否为合法用户名（非空、不过长、不含非法字符）。 */
    static boolean isValidName(String name) {
        if (name == null) return false;
        String value = name.trim();
        if (value.isEmpty() || value.equals(".") || value.equals("..")) return false;
        if (value.codePointCount(0, value.length()) > MAX_NAME_RUNES) return false;
        for (int i = 0; i < value.length(); i++) {
            char c = value.charAt(i);
            if (Character.isISOControl(c) || INVALID_NAME_CHARS.indexOf(c) >= 0) return false;
        }
        return true;
    }

    /** 合法称呼原样返回；空值或不合规统一回落到「子幽」。 */
    static String normalizeName(String name) {
        String value = name == null ? "" : name.trim();
        return isValidName(value) ? value : DEFAULT_NAME;
    }

    /** 是否显式保存过合法称呼；用于区分「用户设过」与「回落到默认子幽」。 */
    static boolean hasUserName(Context context) {
        String value = prefs(context).getString(KEY_NAME, "");
        return isValidName(value);
    }

    /** 当前称呼；未设置或不合规时回落到「子幽」。 */
    static String getUserName(Context context) {
        return normalizeName(prefs(context).getString(KEY_NAME, ""));
    }

    /** 保存称呼；空串或不合规称呼表示恢复默认称呼。 */
    static void setUserName(Context context, String name) {
        String value = name == null ? "" : name.trim();
        if (!isValidName(value)) value = "";
        prefs(context).edit().putString(KEY_NAME, value).apply();
    }

    /** 发送消息时使用的称呼前缀（与 QQ 适配器入站格式一致，非法称呼回落默认）。 */
    static String prefix(Context context) {
        return "[用户: " + getUserName(context) + "]: ";
    }

    /** 悬浮窗文本条：输入框常驻，仅发送按钮可单独隐藏。 */
    static boolean floatSendVisible(Context context) {
        return prefs(context).getBoolean(KEY_SHOW_SEND, true);
    }

    static void setFloatSendVisible(Context context, boolean send) {
        prefs(context).edit().putBoolean(KEY_SHOW_SEND, send).apply();
    }

    /** 悬浮窗「文本对话」开关（面板里的临时入口，状态同样持久化）。 */
    static boolean textModeEnabled(Context context) {
        return prefs(context).getBoolean(KEY_TEXT_MODE, false);
    }

    static void setTextMode(Context context, boolean enabled) {
        prefs(context).edit().putBoolean(KEY_TEXT_MODE, enabled).apply();
    }

    // ==== 媒体缓存 ====

    /** 媒体缓存总容量上限（字节）。 */
    static long cacheLimitBytes(Context context) {
        long value = prefs(context).getLong(KEY_CACHE_LIMIT, DEFAULT_CACHE_LIMIT);
        return value < 64L * 1024 * 1024 ? DEFAULT_CACHE_LIMIT : value;
    }

    static void setCacheLimitBytes(Context context, long bytes) {
        prefs(context).edit().putLong(KEY_CACHE_LIMIT, bytes).apply();
    }

    // ==== 壁纸 ====

    /** 壁纸键：空字符串表示内置默认图，其余为用户导入的本机文件名。 */
    static String getBackgroundKey(Context context) {
        String value = prefs(context).getString(KEY_BACKGROUND, "");
        if (value == null || value.isEmpty()) return "";
        return wallpaperFile(context, value).isFile() ? value : "";
    }

    static void setBackgroundKey(Context context, String key) {
        prefs(context).edit().putString(KEY_BACKGROUND, key == null ? "" : key).apply();
    }

    private static File wallpaperDir(Context context) {
        File dir = new File(context.getFilesDir(), "wallpapers");
        if (!dir.isDirectory() && !dir.mkdirs()) {
            return dir;
        }
        return dir;
    }

    static File wallpaperFile(Context context, String key) {
        String name = key == null ? "" : key.trim();
        if (name.isEmpty() || name.contains("/") || name.contains("\\") || name.startsWith(".")) {
            return new File(wallpaperDir(context), "invalid");
        }
        return new File(wallpaperDir(context), name);
    }

    /** 用户导入过的全部壁纸，按文件名（导入时间）排序。 */
    static java.util.List<String> wallpapers(Context context) {
        java.util.List<String> result = new java.util.ArrayList<>();
        File[] files = wallpaperDir(context).listFiles();
        if (files == null) return result;
        java.util.Arrays.sort(files, (left, right) -> left.getName().compareTo(right.getName()));
        for (File file : files) {
            String name = file.getName();
            if (file.isFile() && (name.endsWith(".jpg") || name.endsWith(".jpeg"))) {
                result.add(name);
            }
        }
        return result;
    }

    /** 读取壁纸位图；键为空或文件不存在时返回 null。 */
    static Bitmap loadWallpaper(Context context, String key, int maxWidth) {
        if (key == null || key.isEmpty()) return null;
        File file = wallpaperFile(context, key);
        if (!file.isFile()) return null;
        BitmapFactory.Options bounds = new BitmapFactory.Options();
        bounds.inJustDecodeBounds = true;
        BitmapFactory.decodeFile(file.getAbsolutePath(), bounds);
        BitmapFactory.Options options = new BitmapFactory.Options();
        int sample = 1;
        while (maxWidth > 0 && bounds.outWidth / (sample * 2) >= maxWidth) sample *= 2;
        options.inSampleSize = sample;
        try {
            return BitmapFactory.decodeFile(file.getAbsolutePath(), options);
        } catch (OutOfMemoryError e) {
            return null;
        }
    }

    /** 保存用户导入的壁纸并返回壁纸键。 */
    static String importWallpaper(Context context, Bitmap bitmap) {
        String key = "wall_" + System.currentTimeMillis() + ".jpg";
        try (FileOutputStream out = new FileOutputStream(wallpaperFile(context, key))) {
            if (bitmap.compress(Bitmap.CompressFormat.JPEG, 88, out)) return key;
        } catch (IOException ignored) {
            // 写入失败由调用方提示
        }
        return "";
    }

    static void deleteWallpaper(Context context, String key) {
        if (key == null || key.isEmpty()) return;
        boolean selected = key.equals(getBackgroundKey(context));
        //noinspection ResultOfMethodCallIgnored
        wallpaperFile(context, key).delete();
        if (selected) setBackgroundKey(context, "");
    }

    // ==== 头像 ====

    /**
     * 用户头像按称呼独立存放。
     *
     * 同一个文件供所有用户名使用会把上一个称呼的头像带到新称呼上，
     * 因此文件名带上称呼摘要，切换用户名后自然落到各自缓存。
     */
    static File userAvatarFile(Context context, String name) {
        String value = name == null ? "" : name.trim();
        String key = Integer.toHexString(value.hashCode()) + "_" + value.length();
        return new File(context.getFilesDir(), AVATAR_PREFIX + key + ".jpg");
    }

    /** 读取当前称呼的本地头像；未设置或损坏时返回 null。 */
    static Bitmap loadAvatar(Context context, String name) {
        File file = userAvatarFile(context, name);
        if (!file.isFile()) return null;
        try {
            Bitmap bitmap = BitmapFactory.decodeFile(file.getAbsolutePath());
            if (bitmap != null) return bitmap;
        } catch (OutOfMemoryError ignored) {
            // 文件损坏或内存不足：回落到首字头像
        }
        return null;
    }

    /** 保存当前称呼的头像（调用方已压缩为方形 JPEG）。 */
    static boolean saveAvatar(Context context, String name, Bitmap bitmap) {
        File file = userAvatarFile(context, name);
        try (FileOutputStream out = new FileOutputStream(file)) {
            return bitmap.compress(Bitmap.CompressFormat.JPEG, 90, out);
        } catch (IOException e) {
            return false;
        }
    }

    // ==== 服务器头像缓存 ====

    /** 记录某个称呼当前使用的服务器头像地址，地址变化时才重新下载。 */
    static String avatarRemote(Context context, String name) {
        return prefs(context).getString(KEY_AVATAR_REMOTE + ":" + name, "");
    }

    static void setAvatarRemote(Context context, String name, String url) {
        prefs(context).edit().putString(KEY_AVATAR_REMOTE + ":" + name,
                url == null ? "" : url).apply();
    }

    /** 月华 / 琉璃的服务器头像缓存文件。 */
    static File memberAvatarFile(Context context, boolean crystal) {
        return new File(context.getFilesDir(),
                crystal ? "member_crystal.jpg" : "member_lunar.jpg");
    }
}
