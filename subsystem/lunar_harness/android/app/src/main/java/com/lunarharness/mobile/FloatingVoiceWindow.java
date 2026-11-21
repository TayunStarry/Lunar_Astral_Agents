package com.lunarharness.mobile;

import android.content.Context;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.PixelFormat;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import android.text.InputType;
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
 * 双击人物截取当前屏幕，拖动移动位置；文本对话打开后可显示输入框与发送按钮，
 * 两个组件各自受设置页开关控制。状态只通过文字与文字颜色表达，不绘制边框。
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
    /** 待机小动作（吃蛋糕 / 喝可乐等）的显示时长：比普通待机朝向更久。 */
    private static final long IDLE_ACTIVITY_MIN_MS = 12000;
    private static final long IDLE_ACTIVITY_MAX_MS = 20000;
    private static final String BASE = "web/assets/lunar.atlas_engine/atlas/";
    private static final String LIFTED = "lifted.webp";
    /** 与 manifest.json 的 idle.views 一致（正/左前/右前/左/右）。 */
    private static final String[][] IDLE_VIEWS = {
            {"idle_S/default.webp", "idle_S/blink.webp"},
            {"idle_SW/default.webp", "idle_SW/blink.webp"},
            {"idle_SE/default.webp", "idle_SE/blink.webp"},
            {"idle_W/default.webp", "idle_W/blink.webp"},
            {"idle_E/default.webp", "idle_E/blink.webp"},
    };
    private static final double[] VIEW_WEIGHTS = {0.30, 0.18, 0.18, 0.13, 0.13};
    /** manifest.json 的 idle 随机待机动作。 */
    private static final String[] IDLE_ACTIVITIES = {
            "idle_event/music.webp", "idle_event/cake.webp", "idle_event/burger.webp",
            "idle_event/drink.webp", "idle_event/sing.webp", "idle_event/watermelon.webp",
            "idle_event/chess.webp", "idle_event/fruit_tea.webp", "idle_event/hopscotch.webp",
            "idle_event/mahjong.webp", "idle_event/noodles.webp", "idle_event/playing_cards.webp",
            "idle_event/string_figure.webp", "idle_event/swing.webp",
    };
    /** 安卓悬浮窗待机小动作触发概率（比网页端略高，让这些情节图更常出现）。 */
    private static final double IDLE_ACTIVITY_CHANCE = 0.35;
    /** manifest.json 的 screenshot 动作贴图（截屏时展示）。 */
    private static final String[] SCREENSHOT_EVENT = {
            "screenshot_event/camera.webp", "screenshot_event/framing.webp",
    };
    /** 智能体状态 → manifest.json 分组贴图（与网页人物引擎同一套场景）。 */
    private static final Map<String, String[]> AGENT_GROUPS = new HashMap<>();
    /** 智能体状态 → 悬浮窗文字标签。 */
    private static final Map<String, String> AGENT_LABELS = new HashMap<>();

    static {
        AGENT_GROUPS.put("thinking", new String[]{
                "think_event/pondering.webp", "think_event/daydream.webp", "think_event/inspiration.webp"});
        AGENT_GROUPS.put("dazing", new String[]{
                "think_event/daydream.webp", "think_event/pondering.webp"});
        AGENT_GROUPS.put("message", new String[]{
                "reply_event/phone.webp", "reply_event/sitting.webp", "reply_event/tablet.webp"});
        AGENT_GROUPS.put("drawing", new String[]{
                "draw_event/drawing.webp", "draw_event/storyboard.webp", "draw_event/comic.webp"});
        AGENT_GROUPS.put("storyboard", new String[]{
                "draw_event/storyboard.webp", "draw_event/comic.webp", "draw_event/drawing.webp"});
        AGENT_GROUPS.put("searching", new String[]{
                "network_event/browsing.webp", "network_event/laptop.webp",
                "network_event/tablet.webp", "network_event/hologram.webp"});
        AGENT_GROUPS.put("sysop", new String[]{
                "network_event/laptop.webp", "network_event/hologram.webp"});
        AGENT_GROUPS.put("coding", new String[]{
                "write_event/writing.webp", "write_event/notebook.webp", "write_event/diary.webp"});
        AGENT_GROUPS.put("diary", new String[]{
                "write_event/diary.webp", "write_event/notebook.webp", "write_event/writing.webp"});
        AGENT_GROUPS.put("watching", new String[]{
                "watch_event/movie.webp", "watch_event/photo.webp", "watch_event/video.webp"});
        AGENT_GROUPS.put("napping", new String[]{
                "nap_event/dozing.webp", "nap_event/sleeping.webp", "nap_event/yawn.webp"});
        AGENT_GROUPS.put("reading", new String[]{"read.webp"});
        AGENT_GROUPS.put("music", new String[]{"music.webp"});
        AGENT_GROUPS.put("forum", new String[]{"forum.webp"});
        AGENT_GROUPS.put("eating", new String[]{
                "idle_event/cake.webp", "idle_event/burger.webp",
                "idle_event/drink.webp", "idle_event/watermelon.webp"});
        AGENT_GROUPS.put("screenshot", SCREENSHOT_EVENT);

        AGENT_LABELS.put("thinking", "思考中");
        AGENT_LABELS.put("dazing", "发呆");
        AGENT_LABELS.put("message", "发消息");
        AGENT_LABELS.put("drawing", "绘画中");
        AGENT_LABELS.put("storyboard", "分镜中");
        AGENT_LABELS.put("searching", "搜索中");
        AGENT_LABELS.put("sysop", "操作中");
        AGENT_LABELS.put("coding", "写代码");
        AGENT_LABELS.put("diary", "写日记");
        AGENT_LABELS.put("watching", "看视频");
        AGENT_LABELS.put("napping", "小憩");
        AGENT_LABELS.put("reading", "阅读中");
        AGENT_LABELS.put("music", "演奏中");
        AGENT_LABELS.put("forum", "逛论坛");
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
        if (first == null) first = loadSprite("idle_S/default.webp");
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

        interactive = textMode && hasTextComponents();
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
        agentState = null;
        idleActivity = null;
        dragIdleActivity = null;
        activityShowing = false;
        dragging = false;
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
        cache.clear();
    }

    /** 截图时临时隐藏，避免把悬浮窗本身截进去。 */
    void setVisible(boolean visible) {
        if (container != null) container.setVisibility(visible ? View.VISIBLE : View.GONE);
        if (!visible) {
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
                sendTypedText();
                return true;
            }
            return false;
        });
        // 输入时把人物抬到屏幕中段，避免被输入法挡住
        input.setOnFocusChangeListener((view, hasFocus) -> {
            if (hasFocus) liftAboveKeyboard();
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
            input.setText("");
            hideKeyboard();
        } else {
            apply(COLOR_FAILED, "未连接");
            scheduleReset();
        }
    }

    private void updateTextBarVisibility() {
        if (textBar == null) return;
        boolean visible = textMode && hasTextComponents();
        textBar.setVisibility(visible ? View.VISIBLE : View.GONE);
        if (input != null) {
            // 输入框常驻：关闭它会让面板里的「文本对话」直接不可用
            input.setVisibility(View.VISIBLE);
        }
        if (sendButton != null) {
            sendButton.setVisibility(UserConfig.floatSendVisible(context) ? View.VISIBLE : View.GONE);
        }
        if (!visible) hideKeyboard();
        applyWindowFlags();
    }

    private boolean hasTextComponents() {
        // 输入框始终存在，文本对话始终可用；发送按钮可以单独隐藏
        return true;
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
            // 用户主动关闭后必须回到待机，否则一次性提示结束后会错误地显示「双击关闭」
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
            main.postDelayed(agentExpireTask, timeoutMs);
            // 心跳重播同一状态只续期，不换图，避免每 5 秒跳一次贴图
            if (changed) renderAgentSprite();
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

    /** 按当前情景状态随机取一张分组贴图。 */
    private void renderAgentSprite() {
        if (image == null || agentState == null) return;
        String[] group = AGENT_GROUPS.get(agentState);
        if (group == null || group.length == 0) return;
        Bitmap sprite = loadSprite(group[(int) (Math.random() * group.length)]);
        if (sprite == null) return;
        activityShowing = true;
        image.setImageBitmap(sprite);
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
        boolean next = textMode && hasTextComponents();
        if (next == interactive && params.flags == windowFlags()) return;
        interactive = next;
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
    }

    // ==== 待机动画 ====

    private void startIdleAnimation() {
        if (image == null) return;
        idleTask = new Runnable() {
            @Override
            public void run() {
                if (image == null) return;
                if (!activityShowing && !dragging && agentState == null) {
                    if (Math.random() < IDLE_ACTIVITY_CHANCE) {
                        playActivity();
                    } else {
                        playBlink();
                    }
                    if (Math.random() < 0.15) {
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
        if (dragging) return;
        if (agentState != null) {
            activityShowing = true;
            renderAgentSprite();
            return;
        }
        if (idleActivity != null) {
            Bitmap activity = loadSprite(idleActivity);
            if (activity != null && image != null) {
                activityShowing = true;
                image.setImageBitmap(activity);
                return;
            }
        }
        activityShowing = false;
        Bitmap frame = loadSprite(IDLE_VIEWS[viewIndex][0]);
        if (frame != null && image != null) image.setImageBitmap(frame);
    }

    private void playBlink() {
        Bitmap blink = loadSprite(IDLE_VIEWS[viewIndex][1]);
        if (blink == null || image == null) return;
        image.setImageBitmap(blink);
        main.postDelayed(() -> {
            if (image != null && !activityShowing && !dragging) showCurrentView();
        }, 160);
    }

    private void playActivity() {
        String path = IDLE_ACTIVITIES[(int) (Math.random() * IDLE_ACTIVITIES.length)];
        playActivityPath(path);
    }

    /** 播放指定待机小动作；同一张图在拖拽松手后会原样恢复并重新计时。 */
    private void playActivityPath(String path) {
        Bitmap activity = loadSprite(path);
        if (activity == null || image == null) return;
        idleActivity = path;
        activityShowing = true;
        image.setImageBitmap(activity);
        if (idleActivityTask != null) main.removeCallbacks(idleActivityTask);
        idleActivityTask = () -> {
            idleActivityTask = null;
            idleActivity = null;
            activityShowing = false;
            showCurrentView();
        };
        long duration = IDLE_ACTIVITY_MIN_MS
                + (long) (Math.random() * (IDLE_ACTIVITY_MAX_MS - IDLE_ACTIVITY_MIN_MS));
        main.postDelayed(idleActivityTask, duration);
    }

    private void playDragging() {
        // 记住拖拽前正在播放的待机小动作，松手后继续，而不是退回普通朝向
        dragIdleActivity = idleActivity;
        Bitmap lifted = loadSprite(LIFTED);
        if (lifted != null && image != null) image.setImageBitmap(lifted);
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

    /** 拖动移动位置并切换搬运动作；长按打开悬浮设置；双击截屏；单击收起面板。 */
    private final class DragTouchListener implements View.OnTouchListener {
        private float downRawX;
        private float downRawY;
        private int startX;
        private int startY;
        private boolean moved;
        private boolean longPressTriggered;
        private long lastTapAt;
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
                        // 双击：截取当前手机屏幕画面；单击：收起已打开的面板
                        long lastTap = lastTapAt;
                        lastTapAt = SystemClock.uptimeMillis();
                        if (lastTap > 0 && lastTapAt - lastTap < 400) {
                            lastTapAt = 0;
                            hidePanel();
                            listener.onCaptureScreen();
                        } else if (panelOpen) {
                            hidePanel();
                        } else if (interactive) {
                            hideKeyboard();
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
