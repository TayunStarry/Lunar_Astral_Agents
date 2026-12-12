package com.lunarharness.mobile;

/**
 * 媒体地址换算。
 *
 * 聊天列表默认请求 /file/thumb/ 缩略图；点开大图仍使用原始 /file/read/ 地址。
 * 只改写 multimedia/ 下的后端图片，data URL / 外部图片保持原样。
 */
final class MediaUrls {

    private MediaUrls() {
    }

    static String thumbnail(String raw, int side) {        if (raw == null) return "";
        String value = raw.trim();
        if (value.isEmpty() || value.startsWith("data:")) return value;

        String rel = null;
        int read = value.indexOf("/file/read/");
        if (read >= 0) {
            rel = value.substring(read + "/file/read/".length());
        } else if (value.startsWith("multimedia/")) {
            rel = value;
        }
        if (rel == null) return value;
        int cut = rel.indexOf('?');
        if (cut >= 0) rel = rel.substring(0, cut);
        int hash = rel.indexOf('#');
        if (hash >= 0) rel = rel.substring(0, hash);
        if (!rel.startsWith("multimedia/")) return value;
        return "/file/thumb/" + rel + "?size=" + side;
    }

    /** 相对路径统一补成后端读取地址；data / http 原样保留。 */
    static String resolve(String raw) {
        if (raw == null) return "";
        String value = raw.trim();
        if (value.isEmpty()) return "";
        if (value.startsWith("data:") || value.startsWith("http://") || value.startsWith("https://")
                || value.startsWith("/")) {
            return value;
        }
        return "/file/read/" + value.replaceAll("^\\.?/", "");
    }
}
