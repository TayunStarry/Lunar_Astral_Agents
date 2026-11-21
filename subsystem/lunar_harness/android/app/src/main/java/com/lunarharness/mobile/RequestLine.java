package com.lunarharness.mobile;

import java.net.URLDecoder;
import java.util.Locale;

/**
 * 一次 HTTP 请求的请求行与代理需要的关键头信息。
 *
 * 只解析路由相关的字段，其余请求头在代理阶段原样转发，不做语义处理。
 */
final class RequestLine {

    final String method;
    final String target;
    final String path;
    final boolean webSocketUpgrade;

    private RequestLine(String method, String target, String path, boolean webSocketUpgrade) {
        this.method = method;
        this.target = target;
        this.path = path;
        this.webSocketUpgrade = webSocketUpgrade;
    }

    static RequestLine parse(String headerText) {
        int firstLineEnd = headerText.indexOf("\r\n");
        if (firstLineEnd <= 0) return null;

        String[] parts = headerText.substring(0, firstLineEnd).split(" ");
        if (parts.length < 2) return null;

        String target = parts[1];
        String path = target;
        int query = path.indexOf('?');
        if (query >= 0) path = path.substring(0, query);
        try {
            // 路径里的 '+' 是字面量，先转义再解码，避免被当成空格
            path = URLDecoder.decode(path.replace("+", "%2B"), "UTF-8");
        } catch (Exception ignored) {
            // 非法百分号编码时按原样路由，由后续分发决定命中或转发
        }

        boolean upgrade = false;
        String[] lines = headerText.substring(firstLineEnd + 2).split("\r\n");
        for (String line : lines) {
            int colon = line.indexOf(':');
            if (colon <= 0) continue;
            String name = line.substring(0, colon).trim().toLowerCase(Locale.ROOT);
            String value = line.substring(colon + 1).trim().toLowerCase(Locale.ROOT);
            if (name.equals("upgrade") && value.contains("websocket")) upgrade = true;
        }

        return new RequestLine(parts[0], target, path, upgrade);
    }
}
