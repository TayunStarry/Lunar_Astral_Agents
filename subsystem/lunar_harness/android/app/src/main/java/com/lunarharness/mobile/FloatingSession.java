package com.lunarharness.mobile;

import android.content.Context;
import android.media.AudioAttributes;
import android.media.MediaPlayer;
import android.os.Handler;
import android.os.Looper;
import android.util.Base64;
import android.util.Log;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.ArrayDeque;
import java.util.Locale;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.RejectedExecutionException;

/**
 * 悬浮窗的原生对话通道。
 *
 * 不加载聊天页面也能收发消息：
 * - 文本 / 截图 / 语音统一 POST 到本地容器的 /write/message（由它转发到后端）；
 * - 通过同源 /ws 长连接接收智能体情景、文字回复与 TTS 音频；
 * - TTS 音频（base64 WAV）解码后串行播放，播完自动恢复语音收音。
 *
 * 这样纯悬浮窗模式只需要长连接心跳与必要消息，不会像聊天页面那样在刷新时
 * 一并加载历史里的 TTS 与图片资源。
 */
final class FloatingSession {

    interface Host {
        /** 本地容器基地址；服务尚未启动或启动失败时返回 null。 */
        String localBaseUrl();

        /** listening / capturing / waiting / sent / error / off。 */
        void onState(String state);

        /** 后端 5 秒心跳里的智能体情景状态。 */
        void onAgentState(String state);
    }

    private static final String TAG = "LunarFloatingSession";
    /** 与网页聊天端同一个接入频道：后端据该频道连接数判定语音消费方是否在线。 */
    private static final String CHANNEL = "message-terminal";
    private static final int FRAME_MAX_BYTES = 8 * 1024 * 1024;
    /** 当前活跃的悬浮会话：聊天页据此让出 TTS 播放权，避免两套播放器叠音。 */
    private static volatile FloatingSession activeSession;
    private static final long RECONNECT_MIN_MS = 2000;
    private static final long RECONNECT_MAX_MS = 30000;
    private static final long RESUME_AFTER_TTS_MS = 600;
    /** 回复迟迟不到时的兜底：避免语音一直停在「等待回应」。 */
    private static final long REPLY_GUARD_MS = 30000;
    private static final int HTTP_TIMEOUT_MS = 15000;
    private static final int UPLOAD_TIMEOUT_MS = 60000;

    private final Context context;
    private final Host host;
    private final Handler main = new Handler(Looper.getMainLooper());
    private final ExecutorService io = Executors.newSingleThreadExecutor(task -> {
        Thread thread = new Thread(task, "lunar-floating-io");
        thread.setDaemon(true);
        return thread;
    });
    private final ArrayDeque<String> ttsQueue = new ArrayDeque<>();

    private volatile boolean stopped;
    private volatile boolean voiceEnabled;
    private volatile boolean ttsPlaying;
    private volatile boolean awaitingReply;

    private VoiceRecorder recorder;
    private MediaPlayer player;
    private volatile RelayWs channel;
    private Runnable replyGuardTask;
    private long reconnectDelay = RECONNECT_MIN_MS;

    FloatingSession(Context context, Host host) {
        this.context = context.getApplicationContext();
        this.host = host;
    }

    /** 进入悬浮模式后调用：建立状态长连接（语音/文本按需再启动）。 */
    void start() {
        activeSession = this;
        submit(this::ensureChannel);
    }

    void stop() {
        if (stopped) return;
        stopped = true;
        if (activeSession == this) activeSession = null;
        voiceEnabled = false;
        main.post(() -> {
            stopTts();
            clearReplyGuard();
        });
        try {
            io.execute(() -> {
                stopRecorder();
                closeChannel();
            });
        } catch (RejectedExecutionException ignored) {
            // 工作线程已结束
        }
        io.shutdown();
    }

    boolean isVoiceEnabled() {
        return voiceEnabled;
    }

    /** 悬浮会话是否正在运行：运行期间由它独占 TTS 播放，聊天页不重复播放。 */
    static boolean isActive() {
        return activeSession != null;
    }

    // ==== 文本 ====

    /** 发送一条文本；返回 false 表示本地服务不可用，调用方立即提示失败。 */
    boolean sendText(String text) {
        String value = text == null ? "" : text.trim();
        if (value.isEmpty() || stopped) return false;
        submit(() -> {
            try {
                String base = requireBase();
                JSONObject message = new JSONObject();
                message.put("role", "user");
                message.put("content", UserConfig.prefix(context) + value);
                postMessage(base, new JSONArray().put(message));
                main.post(() -> host.onState("sent"));
            } catch (Exception e) {
                Log.w(TAG, "文本发送失败", e);
                main.post(() -> host.onState("error"));
            }
        });
        return true;
    }

    // ==== 语音 ====

    /** 面板「语音通话」：开 / 关连续语音。 */
    void toggleVoice() {
        if (voiceEnabled) {
            voiceEnabled = false;
            submit(this::stopRecorder);
            main.post(() -> {
                stopTts();
                clearReplyGuard();
                host.onState("off");
            });
            return;
        }
        voiceEnabled = true;
        submit(() -> {
            ensureChannel();
            startRecorder();
        });
    }

    private void startRecorder() {
        if (stopped || !voiceEnabled || recorder != null) return;
        recorder = new VoiceRecorder(new VoiceRecorder.Listener() {
            @Override
            public void onState(String state) {
                main.post(() -> host.onState(state));
            }

            @Override
            public void onUtterance(byte[] wav) {
                awaitingReply = true;
                // 等回应的这段完全不收音：既避免录到自己的 TTS，也避免连发多段
                VoiceRecorder current = recorder;
                if (current != null) current.setPaused(true);
                main.post(() -> {
                    host.onState("waiting");
                    scheduleReplyGuard();
                });
                submit(() -> sendVoice(wav));
            }

            @Override
            public void onError(String message) {
                Log.w(TAG, "录音失败：" + message);
                voiceEnabled = false;
                submit(FloatingSession.this::stopRecorder);
                main.post(() -> {
                    host.onState("error");
                    host.onState("off");
                });
            }
        });
        recorder.start();
    }

    private void stopRecorder() {
        VoiceRecorder current = recorder;
        recorder = null;
        if (current != null) {
            current.setPaused(false);
            current.stop();
        }
    }

    /** 语音信封与网页端一致：文本前缀 + 内联 WAV 的 audio 内容项。 */
    private void sendVoice(byte[] wav) {
        try {
            String base = requireBase();
            String encoded = Base64.encodeToString(wav, Base64.NO_WRAP);
            JSONObject audio = new JSONObject();
            audio.put("source", "client_upload");
            audio.put("url", "data:audio/wav;base64," + encoded);
            audio.put("mime", "audio/wav");
            audio.put("name", "voice.wav");
            JSONArray content = new JSONArray();
            content.put(new JSONObject().put("type", "text").put("text", UserConfig.prefix(context)));
            content.put(new JSONObject().put("type", "audio").put("audio", audio));
            postMessage(base, new JSONArray().put(
                    new JSONObject().put("role", "user").put("content", content)));
            main.post(() -> host.onState("sent"));
        } catch (Exception e) {
            Log.w(TAG, "语音发送失败", e);
            awaitingReply = false;
            resumeListening();
            main.post(() -> host.onState("error"));
        }
    }

    // ==== 截图 ====

    /** 把一帧 JPEG 上传为图片信封并发送；全流程在原生侧完成。 */
    void sendScreenshot(byte[] jpeg) {
        if (jpeg == null || jpeg.length == 0 || stopped) return;
        submit(() -> {
            try {
                String base = requireBase();
                String relPath = "multimedia/" + sha256Hex(jpeg, 16) + ".jpg";
                String uploadBody = postFile(base, "/file/write", jpeg, relPath);
                String finalPath = relPath;
                try {
                    finalPath = new JSONObject(uploadBody).optString("rel_path", relPath);
                } catch (JSONException ignored) {
                    // 响应不是 JSON 时按约定路径读取
                }
                JSONObject ref = new JSONObject();
                ref.put("source", "client_upload");
                ref.put("url", "/file/read/" + finalPath);
                ref.put("mime", "image/jpeg");
                ref.put("name", "截屏_" + System.currentTimeMillis() + ".jpg");
                JSONArray content = new JSONArray();
                content.put(new JSONObject().put("type", "text")
                        .put("text", UserConfig.prefix(context) + "这是我的手机屏幕画面"));
                content.put(new JSONObject().put("type", "image_static").put("image_static", ref));
                postMessage(base, new JSONArray().put(
                        new JSONObject().put("role", "user").put("content", content)));
                main.post(() -> host.onState("sent"));
            } catch (Exception e) {
                Log.w(TAG, "截图发送失败", e);
                main.post(() -> host.onState("error"));
            }
        });
    }

    // ==== 长连接与消息分发 ====

    private void ensureChannel() {
        if (stopped) return;
        if (channel != null) return;
        String base = host.localBaseUrl();
        if (base == null) {
            scheduleReconnect();
            return;
        }
        RelayWs[] holder = new RelayWs[1];
        RelayWs client = new RelayWs(wsUrl(base), new RelayWs.Listener() {
            @Override
            public void onOpen(RelayWs connection) {
                reconnectDelay = RECONNECT_MIN_MS;
            }

            @Override
            public void onText(String text) {
                handleMessage(text);
            }

            @Override
            public void onClosed(String reason) {
                if (channel == holder[0]) channel = null;
                if (!stopped) scheduleReconnect();
            }
        }, FRAME_MAX_BYTES);
        holder[0] = client;
        try {
            client.connect();
            channel = client;
        } catch (IOException e) {
            Log.w(TAG, "悬浮窗长连接失败：" + e.getMessage());
            scheduleReconnect();
        }
    }

    private void closeChannel() {
        RelayWs current = channel;
        channel = null;
        if (current != null) current.close();
    }

    private void scheduleReconnect() {
        if (stopped) return;
        long delay = reconnectDelay;
        reconnectDelay = Math.min(reconnectDelay * 2, RECONNECT_MAX_MS);
        main.postDelayed(() -> submit(this::ensureChannel), delay);
    }

    private static String wsUrl(String base) {
        String value = base.startsWith("https://")
                ? "wss://" + base.substring("https://".length())
                : "ws://" + base.substring("http://".length());
        return value + "/ws?channel=" + CHANNEL;
    }

    private void handleMessage(String text) {
        try {
            JSONObject message = new JSONObject(text);
            switch (message.optString("type")) {
                case "context":
                    handleContext(message.optJSONObject("data"));
                    break;
                case "engine": {
                    JSONObject data = message.optJSONObject("data");
                    if (data != null && "agent_status".equals(data.optString("type"))) {
                        JSONObject payload = data.optJSONObject("payload");
                        String state = payload == null ? "" : payload.optString("state");
                        if (!state.isEmpty()) main.post(() -> host.onAgentState(state));
                    }
                    break;
                }
                case "image": {
                    // 图片只是本轮过程内容，不视为终稿：等待随后的正文与 TTS，
                    // 否则会提前恢复收音并把 TTS 当成用户语音。悬浮窗也不展示消息正文。
                    break;
                }
                case "error": {
                    JSONObject data = message.optJSONObject("data");
                    String detail = data == null ? "" : data.optString("content");
                    if (!detail.isEmpty()) Log.w(TAG, "后端返回错误：" + detail);
                    main.post(() -> host.onState("error"));
                    if (awaitingReply) resumeListening();
                    break;
                }
                default:
                    // user_message / 其它广播不参与悬浮窗展示
            }
        } catch (JSONException e) {
            Log.w(TAG, "悬浮窗消息解析失败", e);
        }
    }

    /** 与网页端 handleContextMessage 保持同样的语义：悬浮窗不显示正文，只负责播放语音。 */
    private void handleContext(JSONObject data) {
        if (data == null) return;
        String audio = data.optString("audio");
        boolean auto = data.optBoolean("auto");
        if (!audio.isEmpty()) {
            awaitingReply = false;
            clearReplyGuard();
            enqueueTts(audio);
        } else if (!auto) {
            if (awaitingReply) resumeListening();
        }
    }

    // ==== TTS ====

    /**
     * 入队一段 TTS 音频。
     *
     * 新链路下发的是 /file/read/audios/... URL：直接交给 MediaPlayer 流式读取，
     * 不落地；历史消息里的 base64 仍解码为临时文件播放。两者统一按数据源字符串排队。
     */
    private void enqueueTts(String audio) {
        submit(() -> {
            try {
                String dataSource;
                if (audio.startsWith("/")) {
                    dataSource = requireBase() + audio;
                } else if (audio.startsWith("http://") || audio.startsWith("https://")) {
                    dataSource = audio;
                } else {
                    byte[] bytes = Base64.decode(audio, Base64.DEFAULT);
                    File directory = new File(context.getCacheDir(), "tts");
                    if (!directory.exists() && !directory.mkdirs()) return;
                    File file = new File(directory, "tts-" + System.currentTimeMillis() + ".wav");
                    try (OutputStream out = new FileOutputStream(file)) {
                        out.write(bytes);
                    }
                    dataSource = file.getAbsolutePath();
                }
                main.post(() -> playTts(dataSource));
            } catch (Exception e) {
                Log.w(TAG, "TTS 音频准备失败", e);
                main.post(this::resumeListening);
            }
        });
    }

    private void playTts(String dataSource) {
        if (stopped) {
            deleteRemote(dataSource);
            return;
        }
        ttsQueue.addLast(dataSource);
        if (ttsPlaying) return;
        playNextTts();
    }

    private void playNextTts() {
        String dataSource = ttsQueue.pollFirst();
        if (dataSource == null) {
            ttsPlaying = false;
            resumeListening();
            return;
        }
        ttsPlaying = true;
        VoiceRecorder current = recorder;
        if (current != null) current.setPaused(true);
        try {
            MediaPlayer mp = new MediaPlayer();
            mp.setAudioAttributes(new AudioAttributes.Builder()
                    .setUsage(AudioAttributes.USAGE_MEDIA)
                    .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
                    .build());
            mp.setDataSource(dataSource);
            mp.setOnPreparedListener(player -> player.start());
            mp.setOnCompletionListener(player -> finishTts(player, dataSource));
            mp.setOnErrorListener((player, what, extra) -> {
                Log.w(TAG, "TTS 播放失败：" + what + "/" + extra);
                finishTts(player, dataSource);
                return true;
            });
            player = mp;
            mp.prepareAsync();
        } catch (Exception e) {
            Log.w(TAG, "TTS 播放器启动失败", e);
            deleteRemote(dataSource);
            playNextTts();
        }
    }

    private void finishTts(MediaPlayer mp, String dataSource) {
        try {
            mp.release();
        } catch (RuntimeException ignored) {
            // 已释放
        }
        if (player == mp) player = null;
        deleteRemote(dataSource);
        playNextTts();
    }

    /** 只清理本端临时文件；URL 数据源不落地，无需删除。 */
    private void deleteRemote(String dataSource) {
        if (dataSource == null || dataSource.startsWith("http://") || dataSource.startsWith("https://")) {
            return;
        }
        delete(new File(dataSource));
    }

    private void stopTts() {
        ttsPlaying = false;
        MediaPlayer current = player;
        player = null;
        if (current != null) {
            try {
                current.stop();
            } catch (RuntimeException ignored) {
                // 未开始播放
            }
            try {
                current.release();
            } catch (RuntimeException ignored) {
                // 已释放
            }
        }
        String dataSource;
        while ((dataSource = ttsQueue.pollFirst()) != null) deleteRemote(dataSource);
    }

    private void resumeListening() {
        if (!voiceEnabled) return;
        awaitingReply = false;
        clearReplyGuard();
        main.postDelayed(() -> {
            if (!voiceEnabled) return;
            VoiceRecorder current = recorder;
            if (current != null) current.setPaused(false);
            host.onState("listening");
        }, RESUME_AFTER_TTS_MS);
    }

    /** 回复迟迟未到时的兜底恢复，避免麦克风一直暂停。 */
    private void scheduleReplyGuard() {
        clearReplyGuard();
        replyGuardTask = () -> {
            replyGuardTask = null;
            if (awaitingReply) resumeListening();
        };
        main.postDelayed(replyGuardTask, REPLY_GUARD_MS);
    }

    private void clearReplyGuard() {
        if (replyGuardTask == null) return;
        main.removeCallbacks(replyGuardTask);
        replyGuardTask = null;
    }

    private static void delete(File file) {
        if (file != null && file.exists()) {
            //noinspection ResultOfMethodCallIgnored
            file.delete();
        }
    }

    // ==== HTTP ====

    private String requireBase() throws IOException {
        String base = host.localBaseUrl();
        if (base == null || base.isEmpty()) throw new IOException("本地资源服务未启动");
        return base;
    }

    /** 按 OpenAI 兼容消息数组写入队列。 */
    private void postMessage(String base, JSONArray messages) throws IOException, JSONException {
        JSONObject body = new JSONObject();
        body.put("messages", messages);
        postJson(base, "/write/message", body.toString());
    }

    private String postJson(String base, String path, String json) throws IOException {
        return request(base + path, "application/json; charset=utf-8",
                json.getBytes(StandardCharsets.UTF_8), null, HTTP_TIMEOUT_MS);
    }

    private String postFile(String base, String path, byte[] data, String fileName) throws IOException {
        // 后端 /file/write 约定 X-File-Name 为 Base64(UTF-8 路径)，与网页端 encodeFilePath 一致；
        // 明文路径会被 DecodeFileName 判为「文件名解码错误」而整条请求 400。
        String encodedName = Base64.encodeToString(
                fileName.getBytes(StandardCharsets.UTF_8), Base64.NO_WRAP);
        return request(base + path, "application/octet-stream", data, encodedName, UPLOAD_TIMEOUT_MS);
    }

    private static String request(String url, String contentType, byte[] body,
                                  String fileName, int timeoutMs) throws IOException {
        HttpURLConnection connection = null;
        try {
            connection = (HttpURLConnection) new URL(url).openConnection();
            connection.setRequestMethod("POST");
            connection.setConnectTimeout(HTTP_TIMEOUT_MS);
            connection.setReadTimeout(timeoutMs);
            connection.setDoOutput(true);
            connection.setFixedLengthStreamingMode(body.length);
            connection.setRequestProperty("Content-Type", contentType);
            if (fileName != null) connection.setRequestProperty("X-File-Name", fileName);
            try (OutputStream out = connection.getOutputStream()) {
                out.write(body);
            }
            int code = connection.getResponseCode();
            InputStream stream = code >= 200 && code < 300
                    ? connection.getInputStream()
                    : connection.getErrorStream();
            String text = readAll(stream);
            if (code < 200 || code >= 300) {
                throw new IOException("HTTP " + code + (text.isEmpty() ? "" : "：" + text));
            }
            return text;
        } finally {
            if (connection != null) connection.disconnect();
        }
    }

    private static String readAll(InputStream stream) throws IOException {
        if (stream == null) return "";
        ByteArrayOutputStream buffer = new ByteArrayOutputStream(512);
        byte[] chunk = new byte[4096];
        int count;
        while ((count = stream.read(chunk)) >= 0) {
            buffer.write(chunk, 0, count);
        }
        return new String(buffer.toByteArray(), StandardCharsets.UTF_8);
    }

    /** 内容哈希前 N 位，与网页端 writeHashedFile 的命名规则一致。 */
    private static String sha256Hex(byte[] data, int length) {
        try {
            byte[] digest = MessageDigest.getInstance("SHA-256").digest(data);
            StringBuilder builder = new StringBuilder(digest.length * 2);
            for (byte value : digest) {
                builder.append(String.format(Locale.ROOT, "%02x", value));
            }
            return builder.substring(0, Math.min(length, builder.length()));
        } catch (Exception e) {
            return Long.toHexString(System.currentTimeMillis());
        }
    }

    private void submit(Runnable task) {
        if (stopped) return;
        try {
            io.execute(task);
        } catch (RejectedExecutionException ignored) {
            // 会话已结束
        }
    }
}
