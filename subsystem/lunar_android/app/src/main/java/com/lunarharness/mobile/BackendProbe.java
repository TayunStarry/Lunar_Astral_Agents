package com.lunarharness.mobile;

import java.net.HttpURLConnection;
import java.net.URL;

import javax.net.ssl.HttpsURLConnection;

/**
 * 局域网后端连通性探测。
 *
 * 在应用进程内直接访问一次后端根路径，用来区分「手机连不上电脑」与「容器转发有问题」。
 * HTTPS（局域网共享入口）使用与转发一致的自签名信任策略。
 * 回调在线程池线程执行，调用方自行切回 UI 线程。
 */
final class BackendProbe {

    interface Callback {
        /**
         * @param reachable 是否收到 HTTP 响应
         * @param detail    可直接展示的说明（成功含状态码与耗时，失败含异常摘要）
         */
        void onResult(boolean reachable, String detail);
    }

    private static final int TIMEOUT_MS = 4000;

    private BackendProbe() {
    }

    static void run(String backendUrl, Callback callback) {
        Thread thread = new Thread(() -> {
            long startedAt = System.currentTimeMillis();
            HttpURLConnection connection = null;
            try {
                connection = (HttpURLConnection) new URL(backendUrl + "/").openConnection();
                if (connection instanceof HttpsURLConnection) {
                    BackendTls.trust((HttpsURLConnection) connection);
                }
                connection.setConnectTimeout(TIMEOUT_MS);
                connection.setReadTimeout(TIMEOUT_MS);
                connection.setRequestMethod("GET");
                int code = connection.getResponseCode();
                long cost = System.currentTimeMillis() - startedAt;
                if (code >= 400) {
                    callback.onResult(false, "后端返回 HTTP " + code + "（" + cost + " ms）：" + backendUrl);
                } else {
                    callback.onResult(true, "连接成功：HTTP " + code + "（" + cost + " ms）");
                }
            } catch (Exception e) {
                String reason = e.getClass().getSimpleName();
                if (e.getMessage() != null) reason += "：" + e.getMessage();
                callback.onResult(false, "连接失败：" + reason + "\n目标 " + backendUrl
                        + "\n请确认电脑端已开启局域网共享、手机与电脑在同一局域网、防火墙放行共享端口");
            } finally {
                if (connection != null) connection.disconnect();
            }
        }, "lunar-backend-probe");
        thread.setDaemon(true);
        thread.start();
    }
}
