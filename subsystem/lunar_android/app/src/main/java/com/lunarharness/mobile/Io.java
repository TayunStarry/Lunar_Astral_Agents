package com.lunarharness.mobile;

import java.io.ByteArrayOutputStream;
import java.io.Closeable;
import java.io.File;
import java.io.FileInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.Locale;

/** 流、套接字与摘要的通用工具。 */
final class Io {

    private static final int COPY_BUFFER = 16 * 1024;

    private Io() {
    }

    static void closeQuietly(Closeable closeable) {
        if (closeable == null) return;
        try {
            closeable.close();
        } catch (IOException ignored) {
            // 关闭失败无需上抛
        }
    }

    static byte[] readAll(InputStream in) throws IOException {
        try {
            ByteArrayOutputStream out = new ByteArrayOutputStream(Math.max(in.available(), 8192));
            byte[] buffer = new byte[COPY_BUFFER];
            int count;
            while ((count = in.read(buffer)) >= 0) {
                out.write(buffer, 0, count);
            }
            return out.toByteArray();
        } finally {
            closeQuietly(in);
        }
    }

    /** 读到空行（CRLFCRLF）为止；流直接结束返回 null，超过上限抛 IOException。 */
    static byte[] readHeader(InputStream in, int maxBytes) throws IOException {
        ByteArrayOutputStream buffer = new ByteArrayOutputStream(1024);
        int matched = 0;
        int value;
        while ((value = in.read()) != -1) {
            buffer.write(value);
            if (value == '\r' && (matched == 0 || matched == 2)) {
                matched++;
            } else if (value == '\n' && (matched == 1 || matched == 3)) {
                matched++;
            } else {
                matched = value == '\r' ? 1 : 0;
            }
            if (matched == 4) return buffer.toByteArray();
            if (buffer.size() > maxBytes) throw new IOException("请求头过长");
        }
        return null;
    }

    /** 内容哈希的前若干位，用于后端按内容命名的文件。 */
    static String sha256Hex(byte[] data, int chars) {
        return hex(digest(data), chars);
    }

    static String sha256Hex(File file, int chars) throws IOException {
        MessageDigest digest = newDigest();
        try (InputStream in = new FileInputStream(file)) {
            byte[] buffer = new byte[64 * 1024];
            int count;
            while ((count = in.read(buffer)) >= 0) {
                digest.update(buffer, 0, count);
            }
        }
        return hex(digest.digest(), chars);
    }

    private static MessageDigest newDigest() {
        try {
            return MessageDigest.getInstance("SHA-256");
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException("SHA-256 不可用", e);
        }
    }

    private static byte[] digest(byte[] data) {
        return newDigest().digest(data);
    }

    private static String hex(byte[] bytes, int chars) {
        StringBuilder builder = new StringBuilder(bytes.length * 2);
        for (byte value : bytes) {
            builder.append(String.format(Locale.ROOT, "%02x", value));
        }
        return builder.substring(0, Math.min(chars, builder.length()));
    }

    /** 可直接展示的异常摘要：优先使用 message，缺失时回落到类名。 */
    static String describe(Throwable error) {
        String message = error.getMessage();
        return message == null || message.isEmpty()
                ? error.getClass().getSimpleName() : message;
    }
}
