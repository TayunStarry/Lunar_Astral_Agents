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

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.OutputStream;
import java.util.ArrayDeque;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.RejectedExecutionException;

/**
 * 悬浮窗的原生对话通道。
 *
 * 不加载聊天页面也能收发消息：
 * - 文本 / 截图 / 语音统一 POST 到本地容器的 /write/message（由它转发到后端）；
 * - 通过同源 /ws 长连接接收智能体情景、文字回复与 TTS 音频；
 * - TTS 音频（/file/read URL 或历史 base64 WAV）串行播放，播完自动恢复语音收音。
 *
 * 这样纯悬浮窗模式只需要长连接心跳与必要消息，不会像聊天页面那样在刷新时
 * 一并加载历史里的 TTS 与图片资源。
 */
final class FloatingSession {

    interface Host {
        /** listening / capturing / waiting / sent / error / off。 */
        void onState(String state);

        /** 后端 5 秒心跳里的智能体情景状态。 */
        void onAgentState(String state);
    }

    private static final String TAG = "LunarFloatingSession";
    /** 与网页聊天端同一个接入频道：后端据该频道连接数判定语音消费方是否在线。 */
    private static final String CHANNEL = "message-terminal";
    private static final int FRAME_MAX_BYTES = 8 * 1024 * 1024;
    private static final long RECONNECT_MIN_MS = 2000;
    private static final long RECONNECT_MAX_MS = 30000;
    private static final long RESUME_AFTER_TTS_MS = 600;
    /** 回复迟迟不到时的兜底：避免语音一直停在「等待回应」。 */
    private static final long REPLY_GUARD_MS = 30000;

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
        submit(this::ensureChannel);
    }

    void stop() {
        if (stopped) return;
        stopped = true;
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

    // ==== 文本 ====

    /** 发送一条文本；返回 false 表示本地服务不可用，调用方立即提示失败。 */
    boolean sendText(String text) {
        String value = text == null ? "" : text.trim();
        if (value.isEmpty() || stopped) return false;
        submit(() -> {
            try {
                JSONObject message = new JSONObject();
                message.put("role", "user");
                message.put("content", UserConfig.prefix(context) + value);
                postMessage(new JSONArray().put(message));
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
            String encoded = Base64.encodeToString(wav, Base64.NO_WRAP);
            JSONObject audio = new JSONObject();
            audio.put("source", "client_upload");
            audio.put("url", "data:audio/wav;base64," + encoded);
            audio.put("mime", "audio/wav");
            audio.put("name", "voice.wav");
            JSONArray content = new JSONArray();
            content.put(new JSONObject().put("type", "text").put("text", UserConfig.prefix(context)));
            content.put(new JSONObject().put("type", "audio").put("audio", audio));
            postMessage(new JSONArray().put(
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
                LocalGateway gateway = LocalGateway.ensure(context);
                String relPath = "multimedia/" + Io.sha256Hex(jpeg, 16) + ".jpg";
                String uploadBody = gateway.postFile("/file/write", jpeg, relPath);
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
                postMessage(new JSONArray().put(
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
        String url = LocalGateway.ensure(context).wsUrl("/ws?channel=" + CHANNEL);
        if (url == null) {
            scheduleReconnect();
            return;
        }
        RelayWs[] holder = new RelayWs[1];
        RelayWs client = new RelayWs(url, new RelayWs.Listener() {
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
                case "error": {
                    JSONObject data = message.optJSONObject("data");
                    String detail = data == null ? "" : data.optString("content");
                    if (!detail.isEmpty()) Log.w(TAG, "后端返回错误：" + detail);
                    main.post(() -> host.onState("error"));
                    if (awaitingReply) resumeListening();
                    break;
                }
                default:
                    // image / user_message 等广播不参与悬浮窗展示：图片只是过程内容，
                    // 提前处理会恢复收音并把随后的 TTS 当成用户语音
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
     * 新链路下发的是 /file/read/multimedia/... URL：直接交给 MediaPlayer 流式读取，
     * 不落地；历史消息里的 base64 仍解码为临时文件播放。两者统一按数据源字符串排队。
     */
    private void enqueueTts(String audio) {
        submit(() -> {
            try {
                String dataSource;
                if (audio.startsWith("/")) {
                    dataSource = LocalGateway.ensure(context).url(audio);
                    if (dataSource == null) throw new IOException("本地资源服务未启动");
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

    /** 按 OpenAI 兼容消息数组写入队列（经本地容器转发）。 */
    private void postMessage(JSONArray messages) throws IOException, JSONException {
        JSONObject body = new JSONObject();
        body.put("messages", messages);
        LocalGateway.ensure(context).postJson("/write/message", body.toString());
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
