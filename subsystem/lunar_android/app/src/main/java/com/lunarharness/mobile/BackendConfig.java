package com.lunarharness.mobile;

import android.content.Context;
import android.content.SharedPreferences;

import java.net.URI;
import java.net.URISyntaxException;
import java.util.Locale;

/**
 * 连接配置的读写与规范化。
 *
 * 两种接入方式：
 * - 局域网后端：只保留 scheme + host + port，协议默认 http、端口默认 36789（与后端 BasicPort 一致）；
 * - 远程桥接：填写公网中转地址与身份密钥，手机与电脑端用同一组值加入同一房间，
 *   请求经端到端加密隧道转发到电脑端。两者都填写时才启用远程桥接。
 */
final class BackendConfig {

    private static final String PREFS_NAME = "lunar_android_prefs";
    private static final String KEY_BACKEND = "backend_url";
    private static final String KEY_RELAY = "relay_url";
    private static final String KEY_RELAY_KEY = "relay_key";
    private static final String KEY_REMOTE = "remote_enabled";
    private static final int DEFAULT_PORT = 36789;
    private static final String RELAY_PATH = "/relay/ws";

    private BackendConfig() {
    }

    /** 读取已保存的后端地址；未配置或格式非法时返回空串。 */
    static String get(Context context) {
        SharedPreferences prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
        return normalize(prefs.getString(KEY_BACKEND, ""));
    }

    /** 保存规范化后的后端地址。 */
    static void set(Context context, String raw) {
        SharedPreferences prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
        prefs.edit().putString(KEY_BACKEND, normalize(raw)).apply();
    }

    /** 读取已保存的远程桥接地址（未配置返回空串）。 */
    static String getRelay(Context context) {
        SharedPreferences prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
        return normalizeRelay(prefs.getString(KEY_RELAY, ""));
    }

    /** 保存规范化后的远程桥接地址。 */
    static void setRelay(Context context, String raw) {
        SharedPreferences prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
        prefs.edit().putString(KEY_RELAY, normalizeRelay(raw)).apply();
    }

    /** 读取身份密钥（原样保存，不做格式加工）。 */
    static String getRelayKey(Context context) {
        SharedPreferences prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
        return prefs.getString(KEY_RELAY_KEY, "");
    }

    static void setRelayKey(Context context, String raw) {
        SharedPreferences prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
        prefs.edit().putString(KEY_RELAY_KEY, raw == null ? "" : raw.trim()).apply();
    }

    /** 用户是否勾选了远程桥接；旧配置没有这个键时按已配置处理。 */
    static boolean getRemote(Context context) {
        SharedPreferences prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
        return prefs.getBoolean(KEY_REMOTE, true);
    }

    static void setRemote(Context context, boolean enabled) {
        SharedPreferences prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
        prefs.edit().putBoolean(KEY_REMOTE, enabled).apply();
    }

    /** 远程桥接开关打开，且地址与身份密钥都已配置时启用。 */
    static boolean remoteEnabled(Context context) {
        return getRemote(context)
                && !getRelay(context).isEmpty()
                && !getRelayKey(context).isEmpty();
    }

    /** 规范化用户输入；无法解析出主机时返回空串。 */
    static String normalize(String raw) {
        String value = raw == null ? "" : raw.trim();
        if (value.isEmpty()) return "";
        if (value.contains("://")) {
            if (!value.matches("(?i)^https?://.*")) return "";
        } else {
            value = "http://" + value;
        }
        try {
            URI uri = new URI(value);
            String host = uri.getHost();
            if (host == null || host.isEmpty()) return "";
            String scheme = uri.getScheme() == null ? "http" : uri.getScheme().toLowerCase(Locale.ROOT);
            int port = uri.getPort() > 0 ? uri.getPort() : DEFAULT_PORT;
            if (host.indexOf(':') >= 0 && !host.startsWith("[")) host = "[" + host + "]";
            return scheme + "://" + host + ":" + port;
        } catch (URISyntaxException e) {
            return "";
        }
    }

    /**
     * 规范化远程桥接地址：
     * https→wss / http→ws，缺少协议时补 wss，路径为空时补 /relay/ws。
     */
    static String normalizeRelay(String raw) {
        String value = raw == null ? "" : raw.trim();
        if (value.isEmpty()) return "";
        if (value.contains("://")) {
            if (!value.matches("(?i)^(wss?|https?)://.*")) return "";
        } else {
            value = "wss://" + value;
        }
        try {
            URI uri = new URI(value);
            String host = uri.getHost();
            if (host == null || host.isEmpty()) return "";
            String scheme = uri.getScheme() == null ? "wss" : uri.getScheme().toLowerCase(Locale.ROOT);
            if (scheme.equals("https")) scheme = "wss";
            if (scheme.equals("http")) scheme = "ws";
            if (!scheme.equals("wss") && !scheme.equals("ws")) return "";
            String path = uri.getPath();
            if (path == null || path.isEmpty() || path.equals("/")) {
                path = RELAY_PATH;
            } else if (path.endsWith("/")) {
                // 中继按精确路径匹配 /relay/ws，容忍用户多写一个尾斜杠
                path = path.substring(0, path.length() - 1);
            }
            String portPart = uri.getPort() > 0 ? ":" + uri.getPort() : "";
            String query = uri.getQuery();
            return scheme + "://" + host + portPart + path + (query == null || query.isEmpty() ? "" : "?" + query);
        } catch (URISyntaxException e) {
            return "";
        }
    }
}
