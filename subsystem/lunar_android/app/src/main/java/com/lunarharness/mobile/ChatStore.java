package com.lunarharness.mobile;

import android.content.Context;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;

/**
 * 安卓端聊天历史本地缓存。
 *
 * 只保留最新 48 条（与服务端缓存上限一致）：打开聊天先渲染本地记录，
 * 再用服务端返回的游标向 /chat/history 做增量拉取，不再每次全量下载。
 */
final class ChatStore {

    /** 本地保留的消息条数（用户指定：最新 48 条）。 */
    static final int MAX_MESSAGES = 48;
    private static final String HISTORY_FILE = "history.json";
    private static final String CURSOR_KEY = "server_cursor";

    private final File dir;
    private final File file;
    private final android.content.SharedPreferences prefs;

    ChatStore(Context context) {
        Context app = context.getApplicationContext();
        dir = new File(app.getFilesDir(), "chat");
        file = new File(dir, HISTORY_FILE);
        prefs = app.getSharedPreferences("lunar_chat", Context.MODE_PRIVATE);
    }

    /** 服务端增量游标：上次拉取到的服务端最新时间戳，避免依赖本地消息时间导致时钟差漏拉。 */
    synchronized long serverCursor() {
        return prefs.getLong(CURSOR_KEY, 0);
    }

    synchronized void setServerCursor(long timestamp) {
        if (timestamp > 0) prefs.edit().putLong(CURSOR_KEY, timestamp).apply();
    }

    synchronized void resetServerCursor() {
        prefs.edit().remove(CURSOR_KEY).apply();
    }

    /** 读取本地历史；缓存损坏时按空历史处理，下一次增量拉取会重建。 */
    synchronized List<ChatMessage> load() {
        List<ChatMessage> messages = new ArrayList<>();
        if (!file.isFile()) return messages;
        try (InputStream in = new FileInputStream(file)) {
            JSONArray array = new JSONArray(new String(Io.readAll(in), StandardCharsets.UTF_8));
            int start = Math.max(0, array.length() - MAX_MESSAGES);
            for (int index = start; index < array.length(); index++) {
                JSONObject record = array.optJSONObject(index);
                if (record == null) continue;
                ChatMessage message = ChatMessage.fromRecord(record);
                if (message.id.isEmpty()) message.id = "cached-" + index;
                messages.add(message);
            }
        } catch (Exception ignored) {
            // 缓存损坏不阻断聊天：后续增量拉取会重新写回
        }
        return messages;
    }

    /** 写回最新 48 条；发送中的临时消息不落盘，避免下次出现僵尸气泡。 */
    synchronized void save(List<ChatMessage> messages) {
        if (messages == null) return;
        try {
            if (!dir.isDirectory() && !dir.mkdirs()) return;
            JSONArray array = new JSONArray();
            int start = Math.max(0, messages.size() - MAX_MESSAGES);
            for (int index = start; index < messages.size(); index++) {
                ChatMessage message = messages.get(index);
                if ("sending".equals(message.status) || "failed".equals(message.status)) continue;
                array.put(message.toRecord());
            }
            File temp = new File(dir, HISTORY_FILE + ".tmp");
            try (FileOutputStream out = new FileOutputStream(temp)) {
                out.write(array.toString().getBytes(StandardCharsets.UTF_8));
                out.getFD().sync();
            }
            if (file.exists() && !file.delete()) return;
            if (!temp.renameTo(file)) {
                // 重命名失败时保留临时文件，下次写入会覆盖
            }
        } catch (Exception ignored) {
            // 本地缓存失败不阻断聊天：下次打开重新增量同步
        }
    }
}
