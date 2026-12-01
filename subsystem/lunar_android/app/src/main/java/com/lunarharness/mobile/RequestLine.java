package com.lunarharness.mobile;

import java.util.Locale;

/**
 * 一次 HTTP 请求的请求行与代理需要的关键头信息。
 *
 * 只解析路由相关的字段，其余请求头在代理阶段原样转发，不做语义处理。
 */
final class RequestLine {

    final String method;
    final String target;
    final boolean webSocketUpgrade;

    private RequestLine(String method, String target, boolean webSocketUpgrade) {
        this.method = method;
        this.target = target;
        this.webSocketUpgrade = webSocketUpgrade;
    }

    static RequestLine parse(String headerText) {
        int firstLineEnd = headerText.indexOf("\r\n");
        if (firstLineEnd <= 0) return null;

        String[] parts = headerText.substring(0, firstLineEnd).split(" ");
        if (parts.length < 2) return null;

        boolean upgrade = false;
        String[] lines = headerText.substring(firstLineEnd + 2).split("\r\n");
        for (String line : lines) {
            int colon = line.indexOf(':');
            if (colon <= 0) continue;
            String name = line.substring(0, colon).trim().toLowerCase(Locale.ROOT);
            String value = line.substring(colon + 1).trim().toLowerCase(Locale.ROOT);
            if (name.equals("upgrade") && value.contains("websocket")) upgrade = true;
        }

        return new RequestLine(parts[0], parts[1], upgrade);
    }
}
