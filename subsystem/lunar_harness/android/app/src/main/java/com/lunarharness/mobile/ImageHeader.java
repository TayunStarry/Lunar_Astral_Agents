package com.lunarharness.mobile;

import java.io.File;
import java.io.FileInputStream;
import java.io.IOException;
import java.io.InputStream;

/**
 * 图片文件头嗅探。
 *
 * 网页与 QQ 转发时经常出现「GIF 内容、png/jpg 扩展名」的情况，扩展名与
 * Content-Type 都不可信；发送与接收两侧都按真实字节判断格式。
 */
final class ImageHeader {

    static final class Sniff {
        final String mime;
        final boolean animated;

        Sniff(String mime, boolean animated) {
            this.mime = mime;
            this.animated = animated;
        }
    }

    /** APNG / 动态 WebP 的动画标记通常位于文件前部，读 64KB 足够覆盖。 */
    private static final int HEAD_BYTES = 64 * 1024;

    private ImageHeader() {
    }

    static Sniff sniff(File file) {
        try (InputStream in = new FileInputStream(file)) {
            byte[] head = new byte[HEAD_BYTES];
            int read = 0;
            while (read < head.length) {
                int count = in.read(head, read, head.length - read);
                if (count < 0) break;
                read += count;
            }
            return sniff(head, read);
        } catch (IOException | OutOfMemoryError e) {
            return null;
        }
    }

    static Sniff sniff(byte[] bytes) {
        return sniff(bytes, bytes.length);
    }

    static Sniff sniff(byte[] b, int n) {
        if (n >= 3 && (b[0] & 0xFF) == 0xFF && (b[1] & 0xFF) == 0xD8
                && (b[2] & 0xFF) == 0xFF) {
            return new Sniff("image/jpeg", false);
        }
        if (n >= 8 && (b[0] & 0xFF) == 0x89 && b[1] == 'P' && b[2] == 'N' && b[3] == 'G') {
            boolean animated = pngHasChunk(b, n, "acTL");
            return new Sniff(animated ? "image/apng" : "image/png", animated);
        }
        if (isGif(b, n)) {
            return new Sniff("image/gif", true);
        }
        if (n >= 12 && ascii(b, 0, n, "RIFF") && ascii(b, 8, n, "WEBP")) {
            return new Sniff("image/webp", webpHasAnimation(b, n));
        }
        if (n >= 2 && b[0] == 'B' && b[1] == 'M') {
            return new Sniff("image/bmp", false);
        }
        return null;
    }

    static boolean isGif(byte[] b) {
        return isGif(b, b.length);
    }

    static boolean isGif(byte[] b, int n) {
        return n >= 6 && b[0] == 'G' && b[1] == 'I' && b[2] == 'F' && b[3] == '8'
                && (b[4] == '7' || b[4] == '9') && b[5] == 'a';
    }

    private static boolean ascii(byte[] b, int offset, int length, String text) {
        if (offset < 0 || offset + text.length() > length) return false;
        for (int index = 0; index < text.length(); index++) {
            if (b[offset + index] != text.charAt(index)) return false;
        }
        return true;
    }

    /** PNG 的 acTL 块出现在 IDAT 之前，命中即为 APNG。 */
    private static boolean pngHasChunk(byte[] b, int n, String type) {
        int offset = 8;
        while (offset + 12 <= n) {
            long size = readUint32BE(b, offset);
            if (size < 0 || offset + 12 + size > n) return false;
            if (ascii(b, offset + 4, n, type)) return true;
            if (ascii(b, offset + 4, n, "IDAT")) return false;
            offset += 12 + (int) size;
        }
        return false;
    }

    /** RIFF 容器内出现 ANIM / ANMF 块即为动态 WebP。 */
    private static boolean webpHasAnimation(byte[] b, int n) {
        int offset = 12;
        while (offset + 8 <= n) {
            if (ascii(b, offset, n, "ANIM") || ascii(b, offset, n, "ANMF")) return true;
            long size = readUint32LE(b, offset + 4);
            if (size < 0 || offset + 8 + size > n) return false;
            offset += 8 + (int) size + ((int) size & 1);
        }
        return false;
    }

    private static long readUint32BE(byte[] b, int offset) {
        return ((long) (b[offset] & 0xFF) << 24)
                | ((long) (b[offset + 1] & 0xFF) << 16)
                | ((long) (b[offset + 2] & 0xFF) << 8)
                | (b[offset + 3] & 0xFFL);
    }

    private static long readUint32LE(byte[] b, int offset) {
        return (b[offset] & 0xFFL)
                | ((long) (b[offset + 1] & 0xFF) << 8)
                | ((long) (b[offset + 2] & 0xFF) << 16)
                | ((long) (b[offset + 3] & 0xFF) << 24);
    }
}
