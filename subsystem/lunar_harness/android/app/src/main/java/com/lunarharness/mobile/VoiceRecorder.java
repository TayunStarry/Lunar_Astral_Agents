package com.lunarharness.mobile;

import android.media.AudioFormat;
import android.media.AudioRecord;
import android.media.MediaRecorder;
import android.media.audiofx.AcousticEchoCanceler;
import android.media.audiofx.NoiseSuppressor;
import android.util.Log;

import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.List;

/**
 * 悬浮窗连续语音的原生录音器。
 *
 * 与网页端 assets/core/voice-chat.js 使用同一套参数（16kHz 单声道、1024 帧、
 * 3 帧起说、800ms 静音收尾、最短 250ms、最长 30s），录音结束后输出 WAV 字节，
 * 交给 {@link FloatingSession} 按既有 /write/message 信封格式发送。
 * 不依赖 WebView，因此纯悬浮窗模式也能独立完成语音对话。
 */
final class VoiceRecorder {

    interface Listener {
        /** listening：持续收音；capturing：检测到用户说话。 */
        void onState(String state);

        /** 一段话结束，参数为完整 WAV 文件字节。 */
        void onUtterance(byte[] wav);

        /** 麦克风不可用等硬失败。 */
        void onError(String message);
    }

    private static final String TAG = "LunarVoiceRecorder";
    private static final int SAMPLE_RATE = 16000;
    private static final int FRAME_SIZE = 1024;
    private static final long FRAME_MS = FRAME_SIZE * 1000L / SAMPLE_RATE;
    private static final int START_FRAMES = 3;
    private static final long END_SILENCE_MS = 800;
    private static final long TAIL_KEEP_MS = 200;
    private static final long MIN_SPEECH_MS = 250;
    private static final long MAX_SPEECH_MS = 30000;
    private static final int PREROLL_FRAMES = 5;
    private static final double ABS_THRESHOLD = 0.012;
    private static final double NOISE_FACTOR = 2.2;
    private static final double MIN_NOISE_FLOOR = 0.002;

    private final Listener listener;
    private final Object pauseLock = new Object();

    private volatile boolean running;
    private volatile boolean paused;
    private Thread thread;
    private AudioRecord record;
    private AcousticEchoCanceler echoCanceler;
    private NoiseSuppressor noiseSuppressor;

    VoiceRecorder(Listener listener) {
        this.listener = listener;
    }

    boolean isRunning() {
        return running;
    }

    void start() {
        if (running) return;
        running = true;
        thread = new Thread(this::loop, "lunar-voice-record");
        thread.setDaemon(true);
        thread.start();
    }

    void stop() {
        running = false;
        Thread current = thread;
        thread = null;
        if (current != null) {
            try {
                current.join(500);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        }
    }

    /** TTS 播放期间暂停收音，避免把自己的声音录进去。 */
    void setPaused(boolean value) {
        paused = value;
    }

    // ==== 录音循环 ====

    private void loop() {
        int minBuffer = AudioRecord.getMinBufferSize(SAMPLE_RATE,
                AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT);
        if (minBuffer <= 0) minBuffer = FRAME_SIZE * 2 * 8;
        int bufferBytes = Math.max(minBuffer, FRAME_SIZE * 2 * 4);
        AudioRecord current = null;
        try {
            current = new AudioRecord(MediaRecorder.AudioSource.VOICE_COMMUNICATION,
                    SAMPLE_RATE, AudioFormat.CHANNEL_IN_MONO,
                    AudioFormat.ENCODING_PCM_16BIT, bufferBytes);
            if (current.getState() != AudioRecord.STATE_INITIALIZED) {
                throw new IllegalStateException("麦克风初始化失败");
            }
            record = current;
            enableAudioEffects(current.getAudioSessionId());
            current.startRecording();
            readLoop(current);
        } catch (SecurityException e) {
            Log.w(TAG, "缺少麦克风权限", e);
            listener.onError("麦克风权限未开启");
        } catch (RuntimeException e) {
            Log.w(TAG, "录音启动失败", e);
            listener.onError(e.getMessage() == null ? "录音启动失败" : e.getMessage());
        } finally {
            running = false;
            if (current != null) {
                try {
                    current.stop();
                } catch (RuntimeException ignored) {
                    // 未真正开始录音
                }
                current.release();
            }
            record = null;
            releaseAudioEffects();
        }
    }

    /** 系统支持时开启回声消除与降噪；不支持就按原始采集继续。 */
    private void enableAudioEffects(int sessionId) {
        try {
            if (AcousticEchoCanceler.isAvailable()) {
                echoCanceler = AcousticEchoCanceler.create(sessionId);
                if (echoCanceler != null) echoCanceler.setEnabled(true);
            }
            if (NoiseSuppressor.isAvailable()) {
                noiseSuppressor = NoiseSuppressor.create(sessionId);
                if (noiseSuppressor != null) noiseSuppressor.setEnabled(true);
            }
        } catch (RuntimeException e) {
            Log.w(TAG, "音频效果器启用失败，按原始采集继续", e);
        }
    }

    private void releaseAudioEffects() {
        if (echoCanceler != null) {
            try {
                echoCanceler.release();
            } catch (RuntimeException ignored) {
                // 已随会话释放
            }
            echoCanceler = null;
        }
        if (noiseSuppressor != null) {
            try {
                noiseSuppressor.release();
            } catch (RuntimeException ignored) {
                // 已随会话释放
            }
            noiseSuppressor = null;
        }
    }

    private void readLoop(AudioRecord source) {
        short[] frame = new short[FRAME_SIZE];
        ArrayDeque<short[]> preroll = new ArrayDeque<>();
        List<short[]> utterance = new ArrayList<>();
        double noiseFloor = 0.004;
        int aboveCount = 0;
        long speechMs = 0;
        long voicedMs = 0;
        long silenceMs = 0;
        boolean speaking = false;

        listener.onState("listening");
        while (running) {
            int count = source.read(frame, 0, FRAME_SIZE);
            if (count <= 0) {
                if (!running) break;
                continue;
            }
            short[] chunk = new short[count];
            System.arraycopy(frame, 0, chunk, 0, count);
            if (paused) {
                // 暂停期间丢弃全部采样，恢复后重新从预卷开始
                preroll.clear();
                utterance.clear();
                speaking = false;
                aboveCount = 0;
                continue;
            }

            double rms = normalizedRms(chunk);
            double threshold = Math.max(ABS_THRESHOLD, noiseFloor * NOISE_FACTOR);

            if (!speaking) {
                if (rms < threshold) {
                    noiseFloor = Math.max(MIN_NOISE_FLOOR, noiseFloor * 0.95 + rms * 0.05);
                }
                preroll.addLast(chunk);
                while (preroll.size() > PREROLL_FRAMES) preroll.removeFirst();
                aboveCount = rms > threshold ? aboveCount + 1 : 0;
                if (aboveCount >= START_FRAMES) {
                    speaking = true;
                    utterance.addAll(preroll);
                    preroll.clear();
                    speechMs = utterance.size() * FRAME_MS;
                    voicedMs = speechMs;
                    silenceMs = 0;
                    listener.onState("capturing");
                }
                continue;
            }

            utterance.add(chunk);
            speechMs += FRAME_MS;
            if (rms > threshold) {
                voicedMs += FRAME_MS;
                silenceMs = 0;
            } else {
                silenceMs += FRAME_MS;
            }
            boolean enoughSilence = silenceMs >= END_SILENCE_MS + TAIL_KEEP_MS;
            boolean longEnough = speechMs >= MAX_SPEECH_MS;
            if ((enoughSilence && voicedMs >= MIN_SPEECH_MS) || longEnough) {
                byte[] wav = encodeWav(utterance);
                utterance.clear();
                speaking = false;
                aboveCount = 0;
                listener.onState("listening");
                if (wav.length > 44) listener.onUtterance(wav);
            }
        }
    }

    /** 归一化 RMS（0~1），与网页端的阈值口径一致。 */
    private static double normalizedRms(short[] samples) {
        if (samples.length == 0) return 0;
        double sum = 0;
        for (short sample : samples) {
            double value = sample / 32768.0;
            sum += value * value;
        }
        return Math.sqrt(sum / samples.length);
    }

    /** 16bit 单声道 PCM 套 44 字节 RIFF 头。 */
    private static byte[] encodeWav(List<short[]> frames) {
        int sampleCount = 0;
        for (short[] frame : frames) sampleCount += frame.length;
        int dataBytes = sampleCount * 2;
        ByteBuffer buffer = ByteBuffer.allocate(44 + dataBytes).order(ByteOrder.LITTLE_ENDIAN);
        buffer.put(new byte[]{'R', 'I', 'F', 'F'});
        buffer.putInt(36 + dataBytes);
        buffer.put(new byte[]{'W', 'A', 'V', 'E'});
        buffer.put(new byte[]{'f', 'm', 't', ' '});
        buffer.putInt(16);
        buffer.putShort((short) 1);
        buffer.putShort((short) 1);
        buffer.putInt(SAMPLE_RATE);
        buffer.putInt(SAMPLE_RATE * 2);
        buffer.putShort((short) 2);
        buffer.putShort((short) 16);
        buffer.put(new byte[]{'d', 'a', 't', 'a'});
        buffer.putInt(dataBytes);
        for (short[] frame : frames) {
            for (short sample : frame) buffer.putShort(sample);
        }
        return buffer.array();
    }
}
