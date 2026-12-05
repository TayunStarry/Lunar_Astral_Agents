package com.lunarharness.mobile;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.List;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * 一条聊天记录。
 *
 * 字段与后端 database/messages.json 的 CachedMessage 对齐，只保留界面会用到的部分；
 * 实时推送（user_message / context / image）也只落到同一结构上，
 * 因此历史与实时消息可以用同一套去重键对齐。
 */
final class ChatMessage {

    /** 内容前缀：[群聊: X][用户: Y]: 正文；与网页端 parseSenderPrefix 规则一致。 */
    private static final Pattern SENDER_PREFIX = Pattern.compile(
            "^\\s*(?:\\[群聊[:：]\\s*([^\\]]*)\\])?\\s*\\[用户[:：]\\s*([^\\]]*)\\]\\s*[:：]\\s*");
    private static final Pattern THINK_BLOCK = Pattern.compile("<think>[\\s\\S]*?</think>", Pattern.CASE_INSENSITIVE);

    static final class Attachment {
        String type = "";
        String src = "";
        String label = "";
        String handle = "";
        String text = "";
        long size;
    }

    /** 一行带演唱时间轴的歌词；时间单位为秒。 */
    static final class LyricLine {
        String text = "";
        double start;
        double end;
    }

    String id = "";
    String role = "assistant";
    String sender = "";
    String sourceGroup = "";
    String content = "";
    String imageSrc = "";
    String imageLabel = "";
    String audio = "";
    String musicTitle = "";
    String musicSummary = "";
    double musicDuration;
    /** 带演唱会时间轴的歌词（纯音乐为空）。 */
    final List<LyricLine> lyrics = new ArrayList<>();
    /** MV 页面打开地址（仅完整 MV 的音乐消息，同源相对路径）。 */
    String mvUrl = "";
    /** MV 页面资源句柄（供聊天记录按句柄追溯同一份页面）。 */
    String mvHandle = "";
    /** MV 页面相对 local_data 的路径。 */
    String mvPath = "";
    String fileRef = "";
    String fileLabel = "";
    long timestamp;
    String status = "";
    final List<String> categories = new ArrayList<>();
    final List<Attachment> attachments = new ArrayList<>();

    /** 展示身份：月华 / 琉璃 / 自己 / 其他用户名。 */
    String displayName = "月华";
    /** lunar / crystal / self / human。 */
    String kind = "lunar";

    static ChatMessage fromRecord(JSONObject record) {
        ChatMessage message = new ChatMessage();
        if (record == null) return message;
        message.id = record.optString("id", "");
        message.role = "user".equals(record.optString("role")) ? "user" : "assistant";
        message.sender = record.optString("sender", "");
        message.rawContent = record.optString("content", "");
        message.imageSrc = record.optString("imageSrc", "");
        message.imageLabel = record.optString("imageLabel", "");
        message.audio = record.optString("audio", "");
        message.musicTitle = record.optString("musicTitle", "");
        message.musicSummary = record.optString("musicSummary", "");
        message.musicDuration = record.optDouble("musicDuration", 0);
        readLyrics(record.optJSONArray("musicLyrics"), message.lyrics);
        message.mvUrl = record.optString("mvUrl", "");
        message.mvHandle = record.optString("mvHandle", "");
        message.mvPath = record.optString("mvPath", "");
        message.fileRef = record.optString("fileRef", "");
        message.fileLabel = record.optString("fileLabel", "");
        message.timestamp = record.optLong("timestamp", 0);
        message.status = record.optString("status", "");
        readCategories(record.optJSONArray("categories"), message.categories);
        readAttachments(record.optJSONArray("attachments"), message);
        message.applyPrefixes();
        return message;
    }

    /** 仅在未经过前缀解析时保留的原始正文。 */
    private String rawContent = "";

    static ChatMessage assistantText(String text, String sender, String audio, boolean auto) {
        ChatMessage message = new ChatMessage();
        message.role = "assistant";
        message.sender = sender == null ? "" : sender;
        message.rawContent = text == null ? "" : text;
        message.audio = audio == null ? "" : audio;
        message.timestamp = System.currentTimeMillis();
        if (!auto) message.categories.add("final");
        message.applyPrefixes();
        return message;
    }

    static ChatMessage userEcho(JSONObject data) {
        ChatMessage message = fromRecord(data);
        message.role = "user";
        return message;
    }

    static ChatMessage image(String url, String label, boolean sticker) {
        ChatMessage message = new ChatMessage();
        message.role = "assistant";
        message.imageSrc = url;
        message.imageLabel = label == null || label.isEmpty() ? (sticker ? "表情包" : "图片") : label;
        message.categories.add("image");
        message.timestamp = System.currentTimeMillis();
        message.applyPrefixes();
        return message;
    }

    static ChatMessage music(JSONObject data) {
        ChatMessage message = new ChatMessage();
        message.role = "assistant";
        message.sender = data.optString("sender", "");
        message.musicTitle = data.optString("title", "月华演奏曲");
        message.musicSummary = data.optString("summary", "");
        message.musicDuration = data.optDouble("duration", 0);
        readLyrics(data.optJSONArray("lyrics"), message.lyrics);
        message.audio = data.optString("audio", "");
        message.mvUrl = data.optString("mvUrl", "");
        message.mvHandle = data.optString("mvHandle", "");
        message.mvPath = data.optString("mvPath", "");
        message.categories.add("music");
        message.timestamp = System.currentTimeMillis();
        message.applyPrefixes();
        return message;
    }

    private static void readCategories(JSONArray array, List<String> target) {
        if (array == null) return;
        for (int index = 0; index < array.length(); index++) {
            String value = array.optString(index, "");
            if (!value.isEmpty()) target.add(value);
        }
    }

    /** 读带时间轴的歌词；缺时间戳的行直接丢弃，避免高亮位置乱跳。 */
    private static void readLyrics(JSONArray array, List<LyricLine> target) {
        if (array == null) return;
        for (int index = 0; index < array.length(); index++) {
            JSONObject item = array.optJSONObject(index);
            if (item == null) continue;
            String text = item.optString("text", "").trim();
            if (text.isEmpty() || !item.has("start")) continue;
            LyricLine line = new LyricLine();
            line.text = text;
            line.start = item.optDouble("start", 0);
            line.end = item.optDouble("end", 0);
            if (Double.isNaN(line.start) || line.start < 0) continue;
            target.add(line);
        }
    }

    /** 序列化歌词；没有歌词时不写字段，历史记录保持精简。 */
    private static JSONArray lyricsToJson(List<LyricLine> lines) {
        JSONArray array = new JSONArray();
        for (LyricLine line : lines) {
            JSONObject item = new JSONObject();
            try {
                item.put("text", line.text);
                item.put("start", line.start);
                item.put("end", line.end);
                array.put(item);
            } catch (JSONException ignored) {
                // 基本类型，正常不会失败
            }
        }
        return array;
    }

    private static void readAttachments(JSONArray array, ChatMessage message) {        if (array == null) return;
        for (int index = 0; index < array.length(); index++) {
            JSONObject item = array.optJSONObject(index);
            if (item == null) continue;
            Attachment attachment = new Attachment();
            attachment.type = item.optString("type", "");
            attachment.src = item.optString("src", "");
            attachment.label = item.optString("label", "");
            attachment.handle = item.optString("handle", "");
            attachment.text = item.optString("text", "");
            attachment.size = item.optLong("size", 0);
            if (!attachment.type.isEmpty()) message.attachments.add(attachment);
        }
    }

    /** 去掉群聊 / 用户 / 助手自称前缀与思考块，并解析发言人。 */
    private void applyPrefixes() {
        String raw = rawContent == null ? "" : rawContent;
        String senderName = sender;
        String group = "";
        Matcher matcher = SENDER_PREFIX.matcher(raw);
        if (matcher.find()) {
            if (matcher.group(1) != null) group = matcher.group(1).trim();
            String captured = matcher.group(2);
            if (senderName.isEmpty() && captured != null) senderName = captured.trim();
            raw = raw.substring(matcher.end());
        }
        if (!"user".equals(role)) {
            for (String member : new String[]{"月华", "琉璃"}) {
                String prefix = member + "：";
                if (raw.startsWith(prefix)) {
                    raw = raw.substring(prefix.length());
                    break;
                }
                String asciiPrefix = member + ":";
                if (raw.startsWith(asciiPrefix)) {
                    raw = raw.substring(asciiPrefix.length());
                    break;
                }
            }
            raw = THINK_BLOCK.matcher(raw).replaceAll("");
        }
        this.sender = senderName;
        this.sourceGroup = group;
        this.content = raw.trim();
    }

    /** 与网页端一致的去重键：角色 + 发送者 + 正文 + 媒体地址。 */
    String dedupeKey() {
        String media = !audio.isEmpty() ? audio
                : !imageSrc.isEmpty() ? imageSrc
                : !musicTitle.isEmpty() ? musicTitle
                : fileRef;
        return role + "\u0000" + sender + "\u0000" + content + "\u0000" + media;
    }

    /** 是否已经具备可渲染的内容。 */
    boolean isEmpty() {
        return content.isEmpty() && imageSrc.isEmpty()
                && attachments.isEmpty() && audio.isEmpty() && musicTitle.isEmpty()
                && fileRef.isEmpty();
    }

    /** 按当前称呼解析展示身份与头像归属。 */
    void resolveIdentity(String selfName) {
        String name = !sender.isEmpty()
                ? sender
                : ("assistant".equals(role) ? "月华" : (selfName == null || selfName.isEmpty() ? "我" : selfName));
        displayName = name;
        if ("月华".equals(name)) {
            kind = "lunar";
        } else if ("琉璃".equals(name)) {
            kind = "crystal";
        } else if (name.equals(selfName == null || selfName.isEmpty() ? "我" : selfName)) {
            kind = "self";
        } else {
            kind = "human";
        }
    }

    /**
     * 序列化为本地历史缓存记录（字段与 database/messages.json 对齐）。
     *
     * 只保留界面会用到的字段；未发送成功的临时状态不写盘，
     * 避免下次打开时出现「发送中…」的僵尸气泡。
     */
    JSONObject toRecord() {
        JSONObject record = new JSONObject();
        try {
            record.put("id", id);
            record.put("role", role);
            JSONArray categoryArray = new JSONArray();
            for (String category : categories) categoryArray.put(category);
            record.put("categories", categoryArray);
            record.put("content", content);
            if (!sender.isEmpty()) record.put("sender", sender);
            if (!attachments.isEmpty()) {
                JSONArray array = new JSONArray();
                for (Attachment attachment : attachments) {
                    JSONObject item = new JSONObject();
                    item.put("type", attachment.type);
                    item.put("src", attachment.src);
                    item.put("label", attachment.label);
                    if (!attachment.handle.isEmpty()) item.put("handle", attachment.handle);
                    if (!attachment.text.isEmpty()) item.put("text", attachment.text);
                    if (attachment.size > 0) item.put("size", attachment.size);
                    array.put(item);
                }
                record.put("attachments", array);
            }
            if (!imageSrc.isEmpty()) record.put("imageSrc", imageSrc);
            if (!imageLabel.isEmpty()) record.put("imageLabel", imageLabel);
            if (!audio.isEmpty()) record.put("audio", audio);
            if (!musicTitle.isEmpty()) record.put("musicTitle", musicTitle);
            if (!musicSummary.isEmpty()) record.put("musicSummary", musicSummary);
            if (musicDuration > 0) record.put("musicDuration", musicDuration);
            if (!lyrics.isEmpty()) record.put("musicLyrics", lyricsToJson(lyrics));
            if (!mvUrl.isEmpty()) record.put("mvUrl", mvUrl);
            if (!mvHandle.isEmpty()) record.put("mvHandle", mvHandle);
            if (!mvPath.isEmpty()) record.put("mvPath", mvPath);
            if (!fileRef.isEmpty()) record.put("fileRef", fileRef);
            if (!fileLabel.isEmpty()) record.put("fileLabel", fileLabel);
            record.put("timestamp", timestamp);
        } catch (JSONException ignored) {
            // 字段都是字符串/数字，正常不会失败；失败时返回已写入的部分
        }
        return record;
    }
}
