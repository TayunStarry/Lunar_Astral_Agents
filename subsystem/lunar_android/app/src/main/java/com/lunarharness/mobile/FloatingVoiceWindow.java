package com.lunarharness.mobile;

import android.content.Context;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.ImageDecoder;
import android.graphics.PixelFormat;
import android.graphics.drawable.AnimatedImageDrawable;
import android.graphics.drawable.Drawable;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import android.text.Editable;
import android.text.InputType;
import android.text.TextWatcher;
import android.util.DisplayMetrics;
import android.view.Gravity;
import android.view.MotionEvent;
import android.view.View;
import android.view.WindowManager;
import android.view.inputmethod.EditorInfo;
import android.view.inputmethod.InputMethodManager;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.SeekBar;
import android.widget.TextView;

import java.io.InputStream;
import java.util.HashMap;
import java.util.Map;

/**
 * 悬浮窗：应用启动后的默认入口。
 *
 * 长按人物打开「悬浮设置」（大小调整 / 返回界面 / 语音通话 / 文本对话），
 * 长按人物打开面板（大小 / 截屏 / 语音 / 文本），拖动移动位置。文本对话开启后显示输入条，
 * 其中发送按钮可在设置页单独隐藏。状态只通过文字与文字颜色表达，不绘制边框。
 */
final class FloatingVoiceWindow {

    interface Listener {
        /** 开始 / 结束语音通话。 */
        void onToggleVoice();

        /** 截取当前屏幕并发送给后端。 */
        void onCaptureScreen();

        /** 返回应用界面。 */
        void onReturnApp();

        /** 发送一条文本；返回 false 表示本地服务暂不可用。 */
        boolean onSendText(String text);
    }

    private static final int COLOR_IDLE = 0xFFE6EEF7;
    private static final int COLOR_LISTENING = 0xFF6FC3FF;
    private static final int COLOR_CAPTURING = 0xFFFF7A7A;
    private static final int COLOR_SENT = 0xFF6FE0A3;
    private static final int COLOR_FAILED = 0xFFFFB84D;
    private static final int COLOR_MODEL = 0xFF8FD3FF;
    private static final int COLOR_WAITING = 0xFFC9B6FF;
    private static final long STATUS_RESET_MS = 1800;
    /** 后端每 5 秒心跳一次；连续丢失约 4 次才判定为已停止。 */
    private static final long AGENT_STATE_TIMEOUT_MS = 20000;
    /** 本地截屏请求的兜底时长（授权 / 取帧期间）。 */
    private static final long SCREENSHOT_STATE_TIMEOUT_MS = 8000;
    /** 单次动作播放完整一轮的时长：内嵌动画 WebP 124 帧 × 42ms，播完即结束该状态。 */
    private static final long ONE_SHOT_ACTION_MS = 5208;
    private static final long KEYCAP_SHOW_MS = 1000;
    private static final String BASE = "web/assets/desktoppet/atlas/";
    private static final String LIFTED = "lifted.webp";
    /** 8 方向行走动画与方向向量（屏幕坐标：y 向下）。 */
    private static final String[] WALK_FILES = {
            "move-s.webp", "move-sw.webp", "move-w.webp", "move-nw.webp",
            "move-n.webp", "move-ne.webp", "move-e.webp", "move-se.webp",
    };
    private static final float[][] WALK_DIRS = {
            {0f, 1f}, {-0.7071f, 0.7071f}, {-1f, 0f}, {-0.7071f, -0.7071f},
            {0f, -1f}, {0.7071f, -0.7071f}, {1f, 0f}, {0.7071f, 0.7071f},
    };
    /** 行走方向对应的待机朝向（仅保留 3 种：idle_S / SW / SE）。 */
    private static final int[] WALK_IDLE_VIEWS = {0, 1, 1, 0, 0, 2, 2, 2};
    /** 与 manifest.json 的 idle.views 一致（正/左前/右前）。 */
    private static final String[][] IDLE_VIEWS = {
            {"idle_S.webp", "idle_S_blink.webp"},
            {"idle_SW.webp", "idle_SW_blink.webp"},
            {"idle_SE.webp", "idle_SE_blink.webp"},
    };
    private static final double[] VIEW_WEIGHTS = {0.40, 0.30, 0.30};
    /** 待机吃东西动作：六种食物动画，每次只播放一轮（播完即回到普通待机）。 */
    private static final String[] IDLE_ACTIVITIES = {
            "cake.webp", "burger.webp", "drink.webp",
            "watermelon.webp", "fruit_tea.webp", "noodles.webp",
    };
    /** 待机行为概率：自由行走 / 吃东西 / 眨眼切换朝向。 */
    private static final double WALK_CHANCE = 0.25;
    private static final double IDLE_ACTIVITY_CHANCE = 0.30;
    /** manifest.json 的 screenshot 动作贴图（截屏时展示）。 */
    private static final String[] SCREENSHOT_EVENT = {
            "camera.webp",
    };
    /** 智能体状态 → manifest.json 单一动作贴图（与网页人物引擎同一套场景）。 */
    private static final Map<String, String[]> AGENT_GROUPS = new HashMap<>();
    /** 智能体状态 → 悬浮窗文字标签。 */
    private static final Map<String, String> AGENT_LABELS = new HashMap<>();

    static {
        AGENT_GROUPS.put("thinking", new String[]{"pondering.webp"});
        AGENT_GROUPS.put("dazing", new String[]{"pondering.webp"});
        AGENT_GROUPS.put("napping", new String[]{"dozing.webp"});
        AGENT_GROUPS.put("message", new String[]{"message.webp"});
        AGENT_GROUPS.put("drawing", new String[]{"drawing.webp"});
        AGENT_GROUPS.put("searching", new String[]{"browsing.webp"});
        AGENT_GROUPS.put("sysop", new String[]{"browsing.webp"});
        AGENT_GROUPS.put("coding", new String[]{"notebook.webp"});
        AGENT_GROUPS.put("diary", new String[]{"notebook.webp"});
        AGENT_GROUPS.put("watching", new String[]{"video.webp"});
        AGENT_GROUPS.put("reading", new String[]{"read.webp"});
        AGENT_GROUPS.put("music", new String[]{"music.webp"});
        AGENT_GROUPS.put("eating", new String[]{"cake.webp"});
        AGENT_GROUPS.put("screenshot", SCREENSHOT_EVENT);

        AGENT_LABELS.put("thinking", "思考中");
        AGENT_LABELS.put("dazing", "发呆");
        AGENT_LABELS.put("napping", "小憩");
        AGENT_LABELS.put("message", "发消息");
        AGENT_LABELS.put("drawing", "绘画中");
        AGENT_LABELS.put("searching", "搜索中");
        AGENT_LABELS.put("sysop", "操作中");
        AGENT_LABELS.put("coding", "写代码");
        AGENT_LABELS.put("diary", "写日记");
        AGENT_LABELS.put("watching", "看视频");
        AGENT_LABELS.put("reading", "阅读中");
        AGENT_LABELS.put("music", "演奏中");
        AGENT_LABELS.put("eating", "吃东西");
        AGENT_LABELS.put("screenshot", "截图中");
    }

    private static final String PREFS = "lunar_android_prefs";
    private static final String KEY_SIZE = "floating_size_dp";
    private static final String KEY_X = "floating_x";
    private static final String KEY_Y = "floating_y";
    private static final int MIN_SIZE_DP = 72;
    private static final int MAX_SIZE_DP = 180;
    private static final int DEFAULT_SIZE_DP = 108;
    private static final int PANEL_WIDTH_DP = 220;
    private static final int PANEL_ESTIMATED_HEIGHT_DP = 268;
    private static final int TEXT_BAR_WIDTH_DP = 220;

    private final Context context;
    private final Listener listener;
    private final Handler main = new Handler(Looper.getMainLooper());
    private final Map<String, Bitmap> cache = new HashMap<>();
    private final Map<String, AnimatedImageDrawable> animCache = new HashMap<>();
    private AnimatedImageDrawable currentAnim;
    private final android.content.SharedPreferences prefs;

    private WindowManager windowManager;
    private WindowManager.LayoutParams params;
    private LinearLayout container;
    private FrameLayout art;
    private ImageView image;
    private TextView label;
    private LinearLayout textBar;
    private EditText input;
    private TextView sendButton;
    private Runnable resetTask;
    private Runnable idleTask;
    private Runnable agentExpireTask;
    /** 当前智能体情景状态；null 表示待机 */
    private String agentState;
    /** 当前待机小动作贴图；null 表示普通待机朝向 */
    private String idleActivity;
    private Runnable idleActivityTask;
    /** 拖拽开始时正在播放的待机小动作，松手后原样恢复 */
    private String dragIdleActivity;
    private boolean activityShowing;
    private boolean dragging;
    private boolean walking;
    private Runnable walkTick;
    private long walkStartMS;
    private long walkDurationMS;
    private float walkStartX;
    private float walkStartY;
    private float walkEndX;
    private float walkEndY;
    private int walkDirIndex;
    private KeycapRenderer keycapRenderer;
    private boolean keycapShowing;
    private Runnable keycapTask;
    private String lastInputText = "";
    private boolean suppressKeyEcho;
    private int viewIndex;
    private int sizeDp;
    private String stableState = "idle";
    private boolean voiceActive;
    private boolean textMode;
    private boolean interactive;

    private LinearLayout panel;
    private WindowManager.LayoutParams panelParams;
    private TextView voiceButton;
    private TextView textButton;
    private boolean panelOpen;

    FloatingVoiceWindow(Context context, Listener listener) {
        this.context = context;
        this.listener = listener;
        this.prefs = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE);
        this.sizeDp = clampSize(prefs.getInt(KEY_SIZE, DEFAULT_SIZE_DP));
        this.textMode = UserConfig.textModeEnabled(context);
    }

    void show() {
        if (container != null) return;
        windowManager = (WindowManager) context.getSystemService(Context.WINDOW_SERVICE);
        if (windowManager == null) return;

        container = new LinearLayout(context);
        container.setOrientation(LinearLayout.VERTICAL);
        container.setGravity(Gravity.CENTER_HORIZONTAL);

        // 状态文字固定在人物头顶上方；用 INVISIBLE 保留占位，出现/消失不会挤动人物
        label = new TextView(context);
        label.setText("");
        label.setVisibility(View.INVISIBLE);
        label.setTextColor(COLOR_IDLE);
        label.setTextSize(12);
        label.setGravity(Gravity.CENTER);
        label.setMinHeight(dp(18));
        label.setShadowLayer(dp(3), 0, dp(1), 0xCC000000);
        label.setPadding(dp(6), dp(1), dp(6), dp(1));
        container.addView(label, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT));

        viewIndex = randomViewIndex();
        image = new ImageView(context);
        image.setScaleType(ImageView.ScaleType.FIT_CENTER);
        Bitmap first = loadSprite(IDLE_VIEWS[viewIndex][0]);
        if (first == null) first = loadSprite("idle_S.webp");
        if (first != null) image.setImageBitmap(first);

        art = new FrameLayout(context);
        art.addView(image, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));
        if (image.getDrawable() == null) {
            // 精灵图缺失时退回月牙字符，保证悬浮窗仍可操作
            TextView glyph = new TextView(context);
            glyph.setText("☾");
            glyph.setTextColor(COLOR_LISTENING);
            glyph.setTextSize(34);
            glyph.setGravity(Gravity.CENTER);
            art.addView(glyph, new FrameLayout.LayoutParams(
                    FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));
        }
        container.addView(art, new LinearLayout.LayoutParams(dp(sizeDp), dp(sizeDp)));

        textBar = createTextBar();
        LinearLayout.LayoutParams textParams = new LinearLayout.LayoutParams(
                dp(TEXT_BAR_WIDTH_DP), LinearLayout.LayoutParams.WRAP_CONTENT);
        textParams.topMargin = dp(6);
        container.addView(textBar, textParams);

        interactive = textMode;
        params = new WindowManager.LayoutParams(
                WindowManager.LayoutParams.WRAP_CONTENT,
                WindowManager.LayoutParams.WRAP_CONTENT,
                overlayType(),
                windowFlags(),
                PixelFormat.TRANSLUCENT);
        params.gravity = Gravity.TOP | Gravity.START;
        params.x = prefs.getInt(KEY_X, dp(14));
        params.y = prefs.getInt(KEY_Y, dp(160));
        applySoftInputMode();

        art.setOnTouchListener(new DragTouchListener());
        windowManager.addView(container, params);
        updateTextBarVisibility();
        applyForState(stableState);
        startIdleAnimation();
    }

    void hide() {
        hidePanel();
        if (resetTask != null) {
            main.removeCallbacks(resetTask);
            resetTask = null;
        }
        if (idleTask != null) {
            main.removeCallbacks(idleTask);
            idleTask = null;
        }
        if (agentExpireTask != null) {
            main.removeCallbacks(agentExpireTask);
            agentExpireTask = null;
        }
        if (idleActivityTask != null) {
            main.removeCallbacks(idleActivityTask);
            idleActivityTask = null;
        }
        if (keycapTask != null) {
            main.removeCallbacks(keycapTask);
            keycapTask = null;
        }
        cancelWalk();
        agentState = null;
        idleActivity = null;
        dragIdleActivity = null;
        activityShowing = false;
        keycapShowing = false;
        dragging = false;
        walking = false;
        lastInputText = "";
        hideKeyboard();
        if (container == null) return;
        if (windowManager != null) {
            try {
                windowManager.removeView(container);
            } catch (IllegalArgumentException ignored) {
                // 已被系统移除
            }
        }
        container = null;
        label = null;
        image = null;
        art = null;
        textBar = null;
        input = null;
        sendButton = null;
        stopCurrentAnimation();
        if (keycapRenderer != null) keycapRenderer.clear();
        cache.clear();
        animCache.clear();
    }

    /** 截图时临时隐藏，避免把悬浮窗本身截进去。 */
    void setVisible(boolean visible) {
        if (container != null) container.setVisibility(visible ? View.VISIBLE : View.GONE);
        if (!visible) {
            cancelWalk();
            hidePanel();
            hideKeyboard();
        }
    }

    // ==== 文本对话组件 ====

    private LinearLayout createTextBar() {
        LinearLayout bar = new LinearLayout(context);
        bar.setOrientation(LinearLayout.HORIZONTAL);
        bar.setGravity(Gravity.CENTER_VERTICAL);
        bar.setPadding(dp(8), dp(6), dp(8), dp(6));
        bar.setBackground(rounded(0xF21B2733, dp(16), 0x33FFFFFF));

        input = new EditText(context);
        input.setHint("输入消息…");
        input.setHintTextColor(0xFF8FA3B8);
        input.setTextColor(0xFFE6EEF7);
        input.setTextSize(13);
        input.setSingleLine(false);
        input.setMaxLines(3);
        input.setMinWidth(dp(110));
        input.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_CAP_SENTENCES);
        input.setImeOptions(EditorInfo.IME_ACTION_SEND);
        input.setBackground(null);
        input.setPadding(dp(4), dp(4), dp(4), dp(4));
        input.setOnEditorActionListener((view, actionId, event) -> {
            if (actionId == EditorInfo.IME_ACTION_SEND) {
                showKeycap("Enter", "wide");
                sendTypedText();
                return true;
            }
            return false;
        });
        // 输入时把人物抬到屏幕中段，避免被输入法挡住；同时停止行走并把软键盘输入回显为键帽
        input.setOnFocusChangeListener((view, hasFocus) -> {
            if (hasFocus) {
                boolean wasWalking = walking;
                cancelWalk();
                if (wasWalking) showCurrentView();
                liftAboveKeyboard();
            }
        });
        input.addTextChangedListener(new TextWatcher() {
            @Override
            public void beforeTextChanged(CharSequence s, int start, int count, int after) {
            }

            @Override
            public void onTextChanged(CharSequence s, int start, int before, int count) {
            }

            @Override
            public void afterTextChanged(Editable s) {
                String now = s.toString();
                if (suppressKeyEcho) {
                    lastInputText = now;
                    return;
                }
                String old = lastInputText;
                lastInputText = now;
                handleKeyEcho(old, now);
            }
        });
        LinearLayout.LayoutParams inputParams = new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        bar.addView(input, inputParams);

        sendButton = new TextView(context);
        sendButton.setText("发送");
        sendButton.setTextColor(0xFFFFFFFF);
        sendButton.setTextSize(13);
        sendButton.setTypeface(Typeface.DEFAULT_BOLD);
        sendButton.setGravity(Gravity.CENTER);
        sendButton.setPadding(dp(16), dp(8), dp(16), dp(8));
        sendButton.setBackground(LunarTheme.accentPill(context));
        sendButton.setOnClickListener(v -> sendTypedText());
        LinearLayout.LayoutParams sendParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        sendParams.leftMargin = dp(8);
        bar.addView(sendButton, sendParams);
        return bar;
    }

    private void sendTypedText() {
        if (input == null) return;
        String text = input.getText().toString().trim();
        if (text.isEmpty()) return;
        if (listener.onSendText(text)) {
            suppressKeyEcho = true;
            input.setText("");
            suppressKeyEcho = false;
            lastInputText = "";
            hideKeyboard();
        } else {
            apply(COLOR_FAILED, "未连接");
            scheduleReset();
        }
    }

    private void updateTextBarVisibility() {
        if (textBar == null) return;
        textBar.setVisibility(textMode ? View.VISIBLE : View.GONE);
        if (sendButton != null) {
            sendButton.setVisibility(UserConfig.floatSendVisible(context) ? View.VISIBLE : View.GONE);
        }
        if (!textMode) hideKeyboard();
        applyWindowFlags();
    }

    /** 设置页改动开关后立即生效；开启文本对话时同步刷新窗口焦点能力。 */
    void refreshComponents() {
        updateTextBarVisibility();
        updateTextButtons();
    }

    /** 面板「文本对话」：开 / 关文本输入条。 */
    void toggleTextMode() {
        textMode = !textMode;
        UserConfig.setTextMode(context, textMode);
        updateTextBarVisibility();
        updateTextButtons();
        if (textMode && input != null) {
            // 窗口刚从「不可聚焦」切到「可聚焦」，等布局参数生效后再取得焦点
            main.postDelayed(() -> {
                if (input == null) return;
                input.requestFocus();
                showKeyboard();
            }, 60);
        }
    }

    private void updateTextButtons() {
        if (textButton != null) {
            textButton.setText(textMode ? "文本对话 · 已开启" : "文本对话");
            textButton.setTextColor(textMode ? 0xFF0B1B2A : 0xFFE6EEF7);
            textButton.setBackground(rounded(textMode ? 0xFF6FC3FF : 0x33FFFFFF, dp(10), 0));
        }
    }

    /** 语音是否处于开启状态：决定面板按钮文案与颜色。 */
    void setVoiceActive(boolean active) {
        voiceActive = active;
        updateVoiceButton();
    }

    private void updateVoiceButton() {
        if (voiceButton == null) return;
        voiceButton.setText(voiceActive ? "挂断语音通话" : "语音通话");
        voiceButton.setTextColor(voiceActive ? 0xFF0B1B2A : 0xFFE6EEF7);
        voiceButton.setBackground(rounded(voiceActive ? 0xFF6FC3FF : 0x33FFFFFF, dp(10), 0));
    }

    // ==== 页面侧状态 ====

    /** listening / capturing / waiting / sent / error / off / idle。 */
    void updateState(String state) {
        main.post(() -> {
            if (container == null) return;
            // 用户主动关闭后必须回到待机，否则一次性提示结束后会错误地显示「已关闭」
            if ("off".equals(state)) {
                stableState = "idle";
                apply(COLOR_IDLE, "已关闭");
                scheduleReset();
                return;
            }
            if ("sent".equals(state)) {
                apply(COLOR_SENT, "已发送");
                scheduleReset();
                return;
            }
            if ("error".equals(state)) {
                apply(COLOR_FAILED, "失败");
                scheduleReset();
                return;
            }
            stableState = state;
            applyForState(state);
        });
    }

    private void scheduleReset() {
        if (resetTask != null) main.removeCallbacks(resetTask);
        resetTask = () -> {
            resetTask = null;
            applyForState(stableState);
        };
        main.postDelayed(resetTask, STATUS_RESET_MS);
    }

    private void applyForState(String state) {
        switch (state) {
            case "capturing":
                apply(COLOR_CAPTURING, "录音中");
                break;
            case "listening":
                apply(COLOR_LISTENING, "聆听中");
                break;
            case "waiting":
                // 语音已送出或正在播放 TTS：暂停收音，只显示等待
                apply(COLOR_WAITING, "等待回应");
                break;
            default:
                // 智能体情景优先于空白待机；语音状态由上面的分支覆盖
                if (agentState != null) {
                    String text = AGENT_LABELS.get(agentState);
                    if (text != null) {
                        apply(COLOR_MODEL, text);
                        break;
                    }
                }
                // 待机不显示任何文字，只在录音 / 发送 / 失败时给出状态
                apply(COLOR_IDLE, "");
                break;
        }
        updateVoiceButton();
    }

    /** 截屏开始与回传时展示 screenshot 动作（本地兜底，不依赖后端心跳）。 */
    void showScreenshot() {
        showAgentState("screenshot", SCREENSHOT_STATE_TIMEOUT_MS);
    }

    /**
     * 智能体情景状态：悬浮窗长连接把后端 5 秒心跳转发进来。
     * 每次收到同一状态都顺延存活时间；超时未收到心跳则回到待机。
     */
    void showAgentState(String state) {
        showAgentState(state, AGENT_STATE_TIMEOUT_MS);
    }

    private void showAgentState(String state, long timeoutMs) {
        main.post(() -> {
            if (image == null) return;
            String value = state == null ? "" : state.trim();
            if (value.isEmpty() || "idle".equals(value)) {
                clearAgentState();
                return;
            }
            boolean changed = !value.equals(agentState);
            agentState = value;
            if (agentExpireTask != null) main.removeCallbacks(agentExpireTask);
            agentExpireTask = () -> {
                agentExpireTask = null;
                clearAgentState();
            };
            long effectiveTimeout = "eating".equals(value) ? ONE_SHOT_ACTION_MS : timeoutMs;
            main.postDelayed(agentExpireTask, effectiveTimeout);
            // 心跳重播同一状态只续期，不换图，避免每 5 秒跳一次贴图
            if (changed) {
                cancelWalk();
                renderAgentSprite();
            }
            if (!isVoiceActiveState()) {
                String text = AGENT_LABELS.get(value);
                if (text != null) apply(COLOR_MODEL, text);
            }
        });
    }

    /** 心跳丢失或状态结束：恢复拖拽前 / 待机画面。 */
    private void clearAgentState() {
        agentState = null;
        if (agentExpireTask != null) {
            main.removeCallbacks(agentExpireTask);
            agentExpireTask = null;
        }
        if (dragging) return;
        activityShowing = false;
        showCurrentView();
        if (!isVoiceActiveState()) applyForState(stableState);
    }

    /** 按当前情景状态随机取一个分组动作，播放动画 WebP。 */
    private void renderAgentSprite() {
        if (image == null || agentState == null) return;
        String[] group = AGENT_GROUPS.get(agentState);
        if (group == null || group.length == 0) return;
        String path = group[(int) (Math.random() * group.length)];
        if (!showAnimatedSprite(path, !isOneShotAnimation(path))) return;
        activityShowing = true;
    }

    /** 语音状态是否占用文字标签：监听 / 录音 / 等待回应 */
    private boolean isVoiceActiveState() {
        return "listening".equals(stableState)
                || "capturing".equals(stableState)
                || "waiting".equals(stableState);
    }

    /** 纯文本状态：不画边框，仅改文字与颜色；无文字时隐藏标签行。 */
    private void apply(int color, String text) {
        if (label != null) {
            label.setText(text);
            label.setTextColor(color);
            label.setVisibility(text == null || text.isEmpty() ? View.INVISIBLE : View.VISIBLE);
        }
    }

    // ==== 悬浮设置面板 ====

    private void togglePanel() {
        if (panelOpen) {
            hidePanel();
            return;
        }
        buildPanel();
        panelOpen = true;
        updateVoiceButton();
        updateTextButtons();
        positionPanel();
        try {
            windowManager.addView(panel, panelParams);
        } catch (RuntimeException e) {
            panelOpen = false;
        }
    }

    /** 面板只保留四项：大小调整 / 返回界面 / 语音通话 / 文本对话。 */
    private void buildPanel() {
        if (panel != null) return;
        panel = new LinearLayout(context);
        panel.setOrientation(LinearLayout.VERTICAL);
        panel.setPadding(dp(12), dp(10), dp(12), dp(12));
        panel.setBackground(rounded(0xF21B2733, dp(16), 0x33FFFFFF));

        LinearLayout header = new LinearLayout(context);
        header.setOrientation(LinearLayout.HORIZONTAL);
        header.setGravity(Gravity.CENTER_VERTICAL);
        TextView title = new TextView(context);
        title.setText("悬浮设置");
        title.setTextColor(0xFFE6EEF7);
        title.setTextSize(13);
        title.setTypeface(Typeface.DEFAULT_BOLD);
        header.addView(title, new LinearLayout.LayoutParams(0,
                LinearLayout.LayoutParams.WRAP_CONTENT, 1f));
        TextView close = new TextView(context);
        close.setText("✕");
        close.setTextColor(0xFF9FB3C8);
        close.setTextSize(14);
        close.setGravity(Gravity.CENTER);
        close.setPadding(dp(8), dp(2), dp(2), dp(2));
        close.setOnClickListener(v -> hidePanel());
        header.addView(close);
        panel.addView(header);

        LinearLayout sizeRow = new LinearLayout(context);
        sizeRow.setOrientation(LinearLayout.HORIZONTAL);
        sizeRow.setGravity(Gravity.CENTER_VERTICAL);
        sizeRow.setPadding(0, dp(8), 0, 0);
        TextView sizeLabel = new TextView(context);
        sizeLabel.setText("大小调整");
        sizeLabel.setTextColor(0xFFB9C6D3);
        sizeLabel.setTextSize(12);
        sizeRow.addView(sizeLabel);
        SeekBar seekBar = new SeekBar(context);
        seekBar.setMax(MAX_SIZE_DP - MIN_SIZE_DP);
        seekBar.setProgress(sizeDp - MIN_SIZE_DP);
        seekBar.setOnSeekBarChangeListener(new SeekBar.OnSeekBarChangeListener() {
            @Override
            public void onProgressChanged(SeekBar bar, int progress, boolean fromUser) {
                applySize(MIN_SIZE_DP + progress);
            }

            @Override
            public void onStartTrackingTouch(SeekBar bar) {
            }

            @Override
            public void onStopTrackingTouch(SeekBar bar) {
                prefs.edit().putInt(KEY_SIZE, sizeDp).apply();
            }
        });
        LinearLayout.LayoutParams seekParams = new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        seekParams.leftMargin = dp(8);
        sizeRow.addView(seekBar, seekParams);
        panel.addView(sizeRow);

        TextView back = createPanelButton("返回界面", false);
        back.setOnClickListener(v -> {
            hidePanel();
            listener.onReturnApp();
        });
        panel.addView(back);

        TextView capture = createPanelButton("截取屏幕", false);
        capture.setOnClickListener(v -> {
            hidePanel();
            listener.onCaptureScreen();
        });
        panel.addView(capture);

        voiceButton = createPanelButton("语音通话", false);
        voiceButton.setOnClickListener(v -> {
            hidePanel();
            listener.onToggleVoice();
        });
        panel.addView(voiceButton);

        textButton = createPanelButton("文本对话", false);
        textButton.setOnClickListener(v -> {
            hidePanel();
            toggleTextMode();
        });
        panel.addView(textButton);

        panelParams = new WindowManager.LayoutParams(
                dp(PANEL_WIDTH_DP),
                WindowManager.LayoutParams.WRAP_CONTENT,
                overlayType(),
                WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE
                        | WindowManager.LayoutParams.FLAG_LAYOUT_NO_LIMITS,
                PixelFormat.TRANSLUCENT);
        panelParams.gravity = Gravity.TOP | Gravity.START;
    }

    private TextView createPanelButton(String text, boolean primary) {
        TextView button = new TextView(context);
        button.setText(text);
        button.setTextSize(13);
        button.setGravity(Gravity.CENTER);
        button.setTextColor(primary ? 0xFF0B1B2A : 0xFFE6EEF7);
        button.setBackground(rounded(primary ? 0xFF6FC3FF : 0x33FFFFFF, dp(10), 0));
        button.setPadding(0, dp(8), 0, dp(8));
        LinearLayout.LayoutParams layoutParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        layoutParams.topMargin = dp(8);
        button.setLayoutParams(layoutParams);
        return button;
    }

    private void hidePanel() {
        if (panel == null || !panelOpen) {
            panelOpen = false;
            return;
        }
        panelOpen = false;
        if (windowManager != null) {
            try {
                windowManager.removeView(panel);
            } catch (IllegalArgumentException ignored) {
                // 已被系统移除
            }
        }
    }

    /** 人物偏左则面板在右，偏右则面板在左。 */
    private void positionPanel() {
        if (panel == null || panelParams == null) return;
        DisplayMetrics metrics = context.getResources().getDisplayMetrics();
        int screenWidth = metrics.widthPixels;
        int screenHeight = metrics.heightPixels;
        int gap = dp(10);
        int panelWidth = dp(PANEL_WIDTH_DP);
        int avatarSize = dp(sizeDp);
        int center = params.x + avatarSize / 2;
        int x = center < screenWidth / 2
                ? params.x + avatarSize + gap
                : params.x - panelWidth - gap;
        x = Math.max(0, Math.min(x, screenWidth - panelWidth));
        int y = Math.max(0, Math.min(params.y, screenHeight - dp(PANEL_ESTIMATED_HEIGHT_DP)));
        panelParams.x = x;
        panelParams.y = y;
    }

    private void applySize(int value) {
        sizeDp = clampSize(value);
        if (art != null) {
            art.getLayoutParams().width = dp(sizeDp);
            art.getLayoutParams().height = dp(sizeDp);
            art.requestLayout();
        }
        if (panelOpen) positionPanel();
    }

    private static int clampSize(int value) {
        return Math.max(MIN_SIZE_DP, Math.min(MAX_SIZE_DP, value));
    }

    // ==== 窗口参数 ====

    /** 文本输入条可见时窗口必须可获取焦点，才能弹出输入法；其余时候不拦截焦点。 */
    private int windowFlags() {
        int flags = WindowManager.LayoutParams.FLAG_LAYOUT_NO_LIMITS
                | WindowManager.LayoutParams.FLAG_NOT_TOUCH_MODAL;
        if (!interactive) flags |= WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE;
        return flags;
    }

    private void applyWindowFlags() {
        if (container == null || params == null || windowManager == null) return;
        if (textMode == interactive && params.flags == windowFlags()) return;
        interactive = textMode;
        params.flags = windowFlags();
        applySoftInputMode();
        try {
            windowManager.updateViewLayout(container, params);
        } catch (IllegalArgumentException ignored) {
            // 窗口已移除
        }
    }

    private void applySoftInputMode() {
        if (params == null) return;
        params.softInputMode = interactive
                ? WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE
                | WindowManager.LayoutParams.SOFT_INPUT_STATE_ALWAYS_HIDDEN
                : WindowManager.LayoutParams.SOFT_INPUT_STATE_ALWAYS_HIDDEN;
    }

    private void showKeyboard() {
        if (input == null) return;
        InputMethodManager manager =
                (InputMethodManager) context.getSystemService(Context.INPUT_METHOD_SERVICE);
        if (manager != null) manager.showSoftInput(input, InputMethodManager.SHOW_IMPLICIT);
    }

    /** 输入框获得焦点后，把窗口抬到屏幕中段偏上，给输入法留出空间。 */
    private void liftAboveKeyboard() {
        if (params == null || windowManager == null || container == null) return;
        int limit = context.getResources().getDisplayMetrics().heightPixels * 2 / 5;
        if (params.y <= limit) return;
        params.y = Math.max(0, limit);
        try {
            windowManager.updateViewLayout(container, params);
        } catch (IllegalArgumentException ignored) {
            // 窗口已移除
        }
    }

    private void hideKeyboard() {
        if (input == null) return;
        InputMethodManager manager =
                (InputMethodManager) context.getSystemService(Context.INPUT_METHOD_SERVICE);
        if (manager != null) manager.hideSoftInputFromWindow(input.getWindowToken(), 0);
        input.clearFocus();
    }

    // ==== 待机动画 ====

    private void startIdleAnimation() {
        if (image == null) return;
        idleTask = new Runnable() {
            @Override
            public void run() {
                if (image == null) return;
                if (!activityShowing && !dragging && agentState == null
                        && !walking && !keycapShowing && !isTextInputFocused()) {
                    double roll = Math.random();
                    if (roll < WALK_CHANCE) {
                        startWalk();
                    } else if (roll < WALK_CHANCE + IDLE_ACTIVITY_CHANCE) {
                        playActivity();
                    } else {
                        playBlink();
                    }
                    if (!activityShowing && !walking && !keycapShowing && Math.random() < 0.15) {
                        viewIndex = randomViewIndex();
                        showCurrentView();
                    }
                }
                main.postDelayed(this, 3200 + (long) (Math.random() * 2200));
            }
        };
        main.postDelayed(idleTask, 3200);
    }

    /** 恢复画面：智能体情景 > 待机小动作 > 当前待机朝向。 */
    private void showCurrentView() {
        if (dragging || walking || keycapShowing) return;
        if (agentState != null) {
            activityShowing = true;
            renderAgentSprite();
            return;
        }
        if (idleActivity != null && showAnimatedSprite(idleActivity, false)) {
            activityShowing = true;
            return;
        }
        activityShowing = false;
        showStaticSprite(loadSprite(IDLE_VIEWS[viewIndex][0]));
    }

    private void playBlink() {
        Bitmap blink = loadSprite(IDLE_VIEWS[viewIndex][1]);
        if (blink == null || image == null) return;
        showStaticSprite(blink);
        main.postDelayed(() -> {
            if (image != null && !activityShowing && !dragging && !walking && !keycapShowing) showCurrentView();
        }, 160);
    }

    private void playActivity() {
        String path = IDLE_ACTIVITIES[(int) (Math.random() * IDLE_ACTIVITIES.length)];
        playActivityPath(path);
    }

    /** 播放一次吃东西动作（仅一轮）；播完即结束该状态并回到普通待机。 */
    private void playActivityPath(String path) {
        if (image == null) return;
        cancelWalk();
        if (!showAnimatedSprite(path, false)) return;
        idleActivity = path;
        activityShowing = true;
        if (idleActivityTask != null) main.removeCallbacks(idleActivityTask);
        idleActivityTask = () -> {
            idleActivityTask = null;
            idleActivity = null;
            activityShowing = false;
            showCurrentView();
        };
        main.postDelayed(idleActivityTask, ONE_SHOT_ACTION_MS);
    }

    private void playDragging() {
        // 记住拖拽前正在播放的待机小动作，松手后继续，而不是退回普通朝向
        dragIdleActivity = idleActivity;
        showAnimatedSprite(LIFTED, true);
    }

    /** 松手恢复：智能体情景优先，其次恢复拖拽前的待机小动作，最后回普通朝向。 */
    private void resumeAfterDrag() {
        String activity = dragIdleActivity;
        dragIdleActivity = null;
        if (agentState != null) {
            showCurrentView();
            return;
        }
        if (activity != null) {
            playActivityPath(activity);
            return;
        }
        showCurrentView();
    }

    // ==== 自由行走 ====

    private boolean isTextInputFocused() {
        if (input == null || !input.hasFocus()) return false;
        InputMethodManager manager =
                (InputMethodManager) context.getSystemService(Context.INPUT_METHOD_SERVICE);
        return manager != null && manager.isAcceptingText();
    }

    /** 待机时随机走向屏幕内一个目标位置，使用 8 方向行走动画并实时更新悬浮窗坐标。 */
    private void startWalk() {
        if (walking || dragging || keycapShowing || activityShowing || agentState != null
                || container == null || params == null || windowManager == null
                || isTextInputFocused()) {
            return;
        }
        DisplayMetrics metrics = context.getResources().getDisplayMetrics();
        int viewW = container.getWidth() > 0 ? container.getWidth() : dp(sizeDp);
        int viewH = container.getHeight() > 0 ? container.getHeight() : dp(sizeDp);
        int maxX = Math.max(0, metrics.widthPixels - viewW);
        int maxY = Math.max(0, metrics.heightPixels - viewH);
        float sx = params.x;
        float sy = params.y;
        float ex = sx;
        float ey = sy;
        double best = -1;
        for (int i = 0; i < 12; i++) {
            float tx = (float) (Math.random() * maxX);
            float ty = (float) (Math.random() * maxY);
            double dist = Math.hypot(tx - sx, ty - sy);
            if (dist > dp(90)) {
                ex = tx;
                ey = ty;
                best = dist;
                break;
            }
            if (dist > best) {
                best = dist;
                ex = tx;
                ey = ty;
            }
        }
        if (best < dp(50)) return;
        float dx = ex - sx;
        float dy = ey - sy;
        double len = Math.max(1e-3, Math.hypot(dx, dy));
        double nx = dx / len;
        double ny = dy / len;
        int dir = 0;
        double bestDot = -2;
        for (int i = 0; i < WALK_DIRS.length; i++) {
            double dot = nx * WALK_DIRS[i][0] + ny * WALK_DIRS[i][1];
            if (dot > bestDot) {
                bestDot = dot;
                dir = i;
            }
        }
        walkDirIndex = dir;
        if (!showAnimatedSprite(WALK_FILES[dir], true)) return;
        walking = true;
        walkStartMS = SystemClock.uptimeMillis();
        walkStartX = sx;
        walkStartY = sy;
        walkEndX = ex;
        walkEndY = ey;
        float speed = Math.max(1f, dp(70)); // 70dp/s
        walkDurationMS = Math.max(900L, Math.round(len / speed * 1000f));
        walkTick = new Runnable() {
            @Override
            public void run() {
                if (!walking || container == null || params == null || windowManager == null) {
                    walkTick = null;
                    return;
                }
                float t = (SystemClock.uptimeMillis() - walkStartMS) / (float) walkDurationMS;
                if (t < 0f) t = 0f;
                if (t > 1f) t = 1f;
                params.x = Math.round(walkStartX + (walkEndX - walkStartX) * t);
                params.y = Math.round(walkStartY + (walkEndY - walkStartY) * t);
                try {
                    windowManager.updateViewLayout(container, params);
                } catch (IllegalArgumentException ignored) {
                    cancelWalk();
                    return;
                }
                if (t >= 1f) {
                    finishWalk();
                } else {
                    main.postDelayed(this, 33);
                }
            }
        };
        main.postDelayed(walkTick, 33);
    }

    private void finishWalk() {
        walkTick = null;
        walking = false;
        if (params != null) {
            prefs.edit().putInt(KEY_X, params.x).putInt(KEY_Y, params.y).apply();
        }
        viewIndex = WALK_IDLE_VIEWS[walkDirIndex % WALK_IDLE_VIEWS.length];
        if (image != null) showCurrentView();
    }

    /** 取消当前行走并停在当前位置；不切换贴图，由调用方决定接下来显示什么。 */
    private void cancelWalk() {
        if (walkTick != null) {
            main.removeCallbacks(walkTick);
            walkTick = null;
        }
        if (walking) {
            walking = false;
            if (params != null) {
                prefs.edit().putInt(KEY_X, params.x).putInt(KEY_Y, params.y).apply();
            }
        }
    }

    // ==== 软键盘按键回显 ====

    /** 比较输入框前后文本，把软键盘的输入/删除映射为键帽标签并短暂覆盖桌宠本体。 */
    private void handleKeyEcho(String oldText, String newText) {
        if (image == null || oldText.equals(newText)) return;
        int prefix = 0;
        int minLen = Math.min(oldText.length(), newText.length());
        while (prefix < minLen && oldText.charAt(prefix) == newText.charAt(prefix)) prefix++;
        int suffix = 0;
        while (suffix < oldText.length() - prefix && suffix < newText.length() - prefix
                && oldText.charAt(oldText.length() - 1 - suffix) == newText.charAt(newText.length() - 1 - suffix)) {
            suffix++;
        }
        int insertedEnd = newText.length() - suffix;
        if (insertedEnd > prefix) {
            showKeycapForKey(newText.codePointBefore(insertedEnd));
        } else if (oldText.length() > newText.length()) {
            showKeycap("Bksp", "wide");
        }
    }

    private void showKeycapForKey(int codePoint) {
        String label;
        String plate;
        if (codePoint == '\n' || codePoint == '\r') {
            label = "Enter";
            plate = "wide";
        } else if (codePoint == ' ') {
            label = "Space";
            plate = "wide";
        } else if (codePoint == '\t') {
            label = "Tab";
            plate = "wide";
        } else {
            label = new String(Character.toChars(Character.toUpperCase(codePoint)));
            plate = label.codePointCount(0, label.length()) <= 2 ? "narrow" : "wide";
        }
        showKeycap(label, plate);
    }

    private void showKeycap(String label, String plate) {
        if (image == null) return;
        if (keycapRenderer == null) keycapRenderer = new KeycapRenderer(context);
        Bitmap cap = keycapRenderer.render(label, plate);
        if (cap == null) return;
        cancelWalk();
        showStaticSprite(cap);
        keycapShowing = true;
        if (keycapTask != null) main.removeCallbacks(keycapTask);
        keycapTask = () -> {
            keycapTask = null;
            keycapShowing = false;
            if (image != null) showCurrentView();
        };
        main.postDelayed(keycapTask, KEYCAP_SHOW_MS);
    }

    private void cancelKeycap() {
        if (keycapTask != null) {
            main.removeCallbacks(keycapTask);
            keycapTask = null;
        }
        keycapShowing = false;
    }

    private int randomViewIndex() {
        double total = 0;
        for (double weight : VIEW_WEIGHTS) total += weight;
        double roll = Math.random() * total;
        for (int i = 0; i < VIEW_WEIGHTS.length; i++) {
            roll -= VIEW_WEIGHTS[i];
            if (roll <= 0) return i;
        }
        return 0;
    }

    /** 有限展示动作：只播放一遍并停在末帧（与桌面端 manifest 的 loop=false 对应）。 */
    private static boolean isOneShotAnimation(String path) {
        switch (path) {
            case "touched.webp":
            case "camera.webp":
            case "cake.webp":
            case "burger.webp":
            case "watermelon.webp":
            case "noodles.webp":
            case "drink.webp":
            case "fruit_tea.webp":
                return true;
            default:
                return false;
        }
    }

    /** 停止当前动画，避免切到静态帧后仍在后台解码消耗资源。 */
    private void stopCurrentAnimation() {
        if (currentAnim != null) {
            currentAnim.stop();
            currentAnim = null;
        }
    }

    /** 显示静态精灵（待机朝向 / 眨眼）。 */
    private void showStaticSprite(Bitmap bitmap) {
        if (image == null || bitmap == null) return;
        stopCurrentAnimation();
        image.setImageBitmap(bitmap);
    }

    /** 显示动画精灵：loop=true 持续循环，false 播放一遍后停在末帧。 */
    private boolean showAnimatedSprite(String path, boolean loop) {
        if (image == null) return false;
        AnimatedImageDrawable anim = loadAnimatedSprite(path);
        if (anim == null) return false;
        if (currentAnim != anim) {
            stopCurrentAnimation();
            currentAnim = anim;
            image.setImageDrawable(anim);
        }
        // stop 后再次 start 会从第一帧重新播放（AnimatedImageDrawable 无独立 reset）。
        anim.stop();
        anim.setRepeatCount(loop ? AnimatedImageDrawable.REPEAT_INFINITE : 0);
        anim.start();
        return true;
    }

    /** 解码并缓存动作动画 WebP（按 2 倍降采样，保留帧时长与循环信息）。 */
    private AnimatedImageDrawable loadAnimatedSprite(String path) {
        AnimatedImageDrawable cached = animCache.get(path);
        if (cached != null) return cached;
        try {
            ImageDecoder.Source source = ImageDecoder.createSource(context.getAssets(), BASE + path);
            Drawable drawable = ImageDecoder.decodeDrawable(source, (decoder, info, src) ->
                    decoder.setTargetSampleSize(2));
            if (!(drawable instanceof AnimatedImageDrawable)) return null;
            AnimatedImageDrawable anim = (AnimatedImageDrawable) drawable;
            animCache.put(path, anim);
            return anim;
        } catch (Exception e) {
            return null;
        }
    }

    /** 精灵图按 2 倍降采样加载，悬浮窗尺寸下足够清晰且节省内存。 */
    private Bitmap loadSprite(String path) {
        Bitmap cached = cache.get(path);
        if (cached != null) return cached;
        BitmapFactory.Options options = new BitmapFactory.Options();
        options.inSampleSize = 2;
        try (InputStream in = context.getAssets().open(BASE + path)) {
            Bitmap bitmap = BitmapFactory.decodeStream(in, null, options);
            if (bitmap != null) cache.put(path, bitmap);
            return bitmap;
        } catch (Exception e) {
            return null;
        }
    }

    private int overlayType() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            return WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY;
        }
        return WindowManager.LayoutParams.TYPE_PHONE;
    }

    private GradientDrawable rounded(int color, int radius, int strokeColor) {
        GradientDrawable drawable = new GradientDrawable();
        drawable.setCornerRadius(radius);
        drawable.setColor(color);
        if (strokeColor != 0) drawable.setStroke(dp(1), strokeColor);
        return drawable;
    }

    private int dp(int value) {
        return Math.round(value * context.getResources().getDisplayMetrics().density);
    }

    /** 拖动移动位置并切换搬运动作；长按打开悬浮设置；单击展开对话。 */
    private final class DragTouchListener implements View.OnTouchListener {
        private float downRawX;
        private float downRawY;
        private int startX;
        private int startY;
        private boolean moved;
        private boolean longPressTriggered;
        private final Runnable longPress = () -> {
            if (!moved) {
                longPressTriggered = true;
                togglePanel();
            }
        };

        @Override
        public boolean onTouch(View view, MotionEvent event) {
            switch (event.getActionMasked()) {
                case MotionEvent.ACTION_DOWN:
                    downRawX = event.getRawX();
                    downRawY = event.getRawY();
                    boolean wasWalking = walking;
                    cancelWalk();
                    if (wasWalking || keycapShowing) {
                        if (keycapShowing) cancelKeycap();
                        showCurrentView();
                    }
                    startX = params.x;
                    startY = params.y;
                    moved = false;
                    longPressTriggered = false;
                    main.postDelayed(longPress, 550);
                    return true;
                case MotionEvent.ACTION_MOVE:
                    float dx = event.getRawX() - downRawX;
                    float dy = event.getRawY() - downRawY;
                    if (Math.abs(dx) > dp(6) || Math.abs(dy) > dp(6)) {
                        moved = true;
                        main.removeCallbacks(longPress);
                    }
                    if (moved) {
                        if (!dragging) {
                            dragging = true;
                            hidePanel();
                            playDragging();
                        }
                        params.x = startX + Math.round(dx);
                        params.y = startY + Math.round(dy);
                        windowManager.updateViewLayout(container, params);
                    }
                    return true;
                case MotionEvent.ACTION_UP:
                    main.removeCallbacks(longPress);
                    if (dragging) {
                        dragging = false;
                        resumeAfterDrag();
                        prefs.edit().putInt(KEY_X, params.x).putInt(KEY_Y, params.y).apply();
                    } else if (!longPressTriggered && !moved) {
                        // 单击立即展开对话，面板开着时先收起；截屏在长按面板里。
                        if (panelOpen) {
                            hidePanel();
                        } else {
                            hideKeyboard();
                            listener.onReturnApp();
                        }
                    }
                    return true;
                case MotionEvent.ACTION_CANCEL:
                    main.removeCallbacks(longPress);
                    if (dragging) {
                        dragging = false;
                        resumeAfterDrag();
                    }
                    return true;
                default:
                    return false;
            }
        }
    }
}
