package com.lunarharness.mobile;

import android.app.Activity;
import android.app.AlertDialog;
import android.app.Dialog;
import android.content.ContentResolver;
import android.content.Context;
import android.content.Intent;
import android.database.Cursor;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.Color;
import android.graphics.drawable.ColorDrawable;
import android.graphics.drawable.GradientDrawable;
import android.media.AudioAttributes;
import android.media.MediaPlayer;
import android.media.ThumbnailUtils;
import android.net.Uri;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.provider.MediaStore;
import android.provider.OpenableColumns;
import android.text.Editable;
import android.text.InputType;
import android.text.TextWatcher;
import android.util.Log;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewGroup;
import android.view.Window;
import android.view.WindowManager;
import android.view.animation.DecelerateInterpolator;
import android.view.inputmethod.InputMethodManager;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.HorizontalScrollView;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ListView;
import android.widget.PopupWindow;
import android.widget.MediaController;
import android.widget.TextView;
import android.widget.Toast;
import android.widget.VideoView;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Set;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * 原生消息界面（纯安卓，不含 WebView）。
 *
 * 数据链路与网页端一致：
 * - 历史：GET /chat/history?since=&limit=（服务端游标增量，仅补拉新增记录）
 * - 实时：/ws?channel=message-terminal（仅页面可见时保持连接）
 * - 发送：POST /write/message（文本前缀 + 图片 / 视频 / 文件信封）
 * 所有请求经本地容器转发，因此局域网与远程桥接共用同一套实现。
 */
public final class ChatActivity extends Activity implements MessageAdapter.Listener {

    private static final String TAG = "LunarChat";
    private static final int REQUEST_PICK_IMAGE = 2001;
    private static final int REQUEST_PICK_VIDEO = 2002;
    private static final int REQUEST_PICK_FILE = 2003;
    private static final int FRAME_MAX_BYTES = 8 * 1024 * 1024;
    /** 输入框光标前最近的 @ 提及 token。 */
    private static final Pattern MENTION_TOKEN = Pattern.compile("(?:^|\\s)@([^\\s@]*)$");

    private final ExecutorService io = Executors.newSingleThreadExecutor(runnable -> {
        Thread thread = new Thread(runnable, "lunar-chat-io");
        thread.setDaemon(true);
        return thread;
    });

    private final List<PendingAttachment> pending = new ArrayList<>();
    private final Set<String> seenUserIds = new HashSet<>();

    private LocalGateway gateway;
    private MessageAdapter adapter;
    private ChatStore store;
    private ListView listView;
    private LinearLayout chipRow;
    private HorizontalScrollView chipScroller;
    private LinearLayout composerBar;
    /** @ 提及是悬浮气泡；待发送附件是叠加在聊天区上方的独立悬浮层。 */
    private LinearLayout mentionPanel;
    private PopupWindow mentionPopup;
    /** 待发送附件：真正的悬浮层，叠在聊天区上方，不参与布局、不压缩聊天记录。 */
    private FrameLayout rootView;
    private FrameLayout attachmentOverlay;
    private EditText input;
    private ImageView sendButton;
    private TextView subtitle;
    private TextView emptyView;
    private LinearLayout emptyBox;

    private RelayWs channel;
    private boolean destroyed;
    /** 页面可见时才保持实时通道，避免与悬浮会话重复订阅同一条频道。 */
    private boolean pageActive;
    private long reconnectDelay = 2000;
    /** 上次增量拉取时间：打开/回到前台时节流，避免重复请求。 */
    private long lastIncrementalAt;
    private MediaPlayer player;
    private File playingFile;
    /** 当前播放的原始媒体地址：歌词视图按它匹配自己的歌。 */
    private String playingUrl = "";
    /** 每次开播/停止递增，用于丢弃已经过期的异步播放任务，保证同一时刻只有一个播放器。 */
    private long audioSeq;
    private final Handler ticker = new Handler(Looper.getMainLooper());
    /** 播放进度回灌：每 250ms 把秒数交给可见歌词视图。 */
    private final Runnable progressTick = new Runnable() {
        @Override
        public void run() {
            MediaPlayer current = player;
            if (current == null || playingUrl.isEmpty() || adapter == null) return;
            int position = 0;
            try {
                position = current.getCurrentPosition();
            } catch (RuntimeException ignored) {
                // 播放器刚被释放
            }
            adapter.updatePlayback(playingUrl, position / 1000.0);
            ticker.postDelayed(this, 250);
        }
    };

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        gateway = LocalGateway.ensure(this);
        store = new ChatStore(this);
        MediaLoader.init(this);
        buildUi();
        adapter = new MessageAdapter(this, this);
        listView.setAdapter(adapter);
        // 头像以服务器映射为准：同步完成后重绘一组头像
        Avatars.refresh(this, changed -> {
            if (changed && !destroyed) adapter.invalidateAvatars();
        });
        loadHistory();
    }

    @Override
    protected void onStart() {
        super.onStart();
        // 只有页面可见时才占用 message-terminal 频道；进入悬浮窗后由 FloatingSession 独占
        pageActive = true;
        reconnectDelay = 2000;
        connectChannel();
    }

    @Override
    protected void onStop() {
        pageActive = false;
        closeChannel();
        super.onStop();
    }

    @Override
    protected void onPause() {
        super.onPause();
        // 页面退到后台（例如进入悬浮窗）时让出音频输出，避免与悬浮 TTS 叠音
        stopAudio();
    }

    @Override
    protected void onResume() {
        super.onResume();
        subtitle.setText(defaultSubtitle());
        // 从悬浮窗/其它页面回来时补拉一次增量，避免看到旧记录
        refreshIncremental(false);
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        if (!destroyed) refreshIncremental(false);
    }

    @Override
    protected void onDestroy() {
        destroyed = true;
        closeChannel();
        stopAudio();
        if (mentionPopup != null) mentionPopup.dismiss();
        io.shutdownNow();
        if (isFinishing()) MediaLoader.clear();
        super.onDestroy();
    }

    // ==== 界面 ====

    private void buildUi() {
        LunarTheme.applyStatusBar(getWindow(), this);

        FrameLayout root = new FrameLayout(this);
        root.setBackgroundColor(LunarTheme.appBg(this));

        ImageView wallpaper = new ImageView(this);
        wallpaper.setScaleType(ImageView.ScaleType.CENTER_CROP);
        Bitmap background = LunarTheme.background(this, getResources().getDisplayMetrics().widthPixels);
        if (background != null) wallpaper.setImageBitmap(background);
        root.addView(wallpaper, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));

        View scrim = new View(this);
        scrim.setBackground(LunarTheme.scrimDrawable(this));
        root.addView(scrim, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));

        LinearLayout column = new LinearLayout(this);
        column.setOrientation(LinearLayout.VERTICAL);
        root.addView(column, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));

        column.addView(buildHeader());
        column.addView(buildList(), new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f));
        column.addView(buildComposer());

        rootView = root;
        buildAttachmentOverlay();
        setContentView(root);
    }

    private View buildHeader() {
        LinearLayout wrap = new LinearLayout(this);
        wrap.setOrientation(LinearLayout.VERTICAL);
        wrap.setBackgroundColor(LunarTheme.glassStrong(this));

        LinearLayout header = new LinearLayout(this);
        header.setOrientation(LinearLayout.HORIZONTAL);
        header.setGravity(Gravity.CENTER_VERTICAL);
        header.setPadding(LunarTheme.dp(this, 8), LunarTheme.dp(this, 6),
                LunarTheme.dp(this, 8), LunarTheme.dp(this, 6));

        // 左：收起回人物；右：刷新、设置、悬浮窗。返回语义与手势导航一致
        header.addView(iconButton(Icons.Kind.BACK, LunarTheme.text1(this),
                v -> returnToFloating()));

        LinearLayout titles = new LinearLayout(this);
        titles.setOrientation(LinearLayout.VERTICAL);
        LinearLayout.LayoutParams titleParams = new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        titleParams.leftMargin = LunarTheme.dp(this, 8);
        header.addView(titles, titleParams);

        TextView title = new TextView(this);
        title.setText("星月智能");
        title.setTextSize(TypedValue.COMPLEX_UNIT_SP, 17);
        title.setTextColor(LunarTheme.text1(this));
        title.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        titles.addView(title);

        subtitle = new TextView(this);
        subtitle.setText(defaultSubtitle());
        subtitle.setTextSize(TypedValue.COMPLEX_UNIT_SP, 11);
        subtitle.setTextColor(LunarTheme.text3(this));
        LinearLayout.LayoutParams subParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        subParams.topMargin = LunarTheme.dp(this, 1);
        titles.addView(subtitle, subParams);

        header.addView(iconButton(Icons.Kind.REFRESH, LunarTheme.text2(this),
                v -> manualRefresh()));
        header.addView(iconButton(Icons.Kind.SETTINGS, LunarTheme.text2(this),
                v -> openSettings()));
        wrap.addView(header);

        View hairline = new View(this);
        hairline.setBackgroundColor(LunarTheme.line(this));
        wrap.addView(hairline, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, Math.max(1, LunarTheme.dp(this, 0.7f))));
        return wrap;
    }

    /** 圆形图标按钮：40dp 触达区，图标四周留白，悬停色由系统 ripple 之外的分隔线承担。 */
    private ImageView iconButton(Icons.Kind kind, int tint, View.OnClickListener listener) {
        ImageView button = new ImageView(this);
        button.setImageDrawable(Icons.get(this, kind, tint));
        button.setBackground(LunarTheme.round(this, LunarTheme.fieldBg(this), 999));
        int size = LunarTheme.dp(this, 40);
        int padding = LunarTheme.dp(this, 11);
        button.setPadding(padding, padding, padding, padding);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(size, size);
        params.leftMargin = LunarTheme.dp(this, 2);
        button.setLayoutParams(params);
        button.setOnClickListener(listener);
        return button;
    }

    private View buildList() {
        FrameLayout wrap = new FrameLayout(this);
        listView = new ListView(this);
        listView.setDivider(null);
        listView.setDividerHeight(0);
        listView.setClipToPadding(false);
        listView.setPadding(0, LunarTheme.dp(this, 8), 0, LunarTheme.dp(this, 8));
        listView.setSelector(new android.graphics.drawable.ColorDrawable(Color.TRANSPARENT));
        listView.setCacheColorHint(Color.TRANSPARENT);
        listView.setOnTouchListener((v, event) -> {
            if (event.getAction() == MotionEvent.ACTION_DOWN) {
                hideKeyboard();
                hideMentions();
            }
            return false;
        });
        wrap.addView(listView, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));

        LinearLayout empty = new LinearLayout(this);
        empty.setOrientation(LinearLayout.VERTICAL);
        empty.setGravity(Gravity.CENTER_HORIZONTAL);

        ImageView emptyAvatar = new ImageView(this);
        int avatarSize = LunarTheme.dp(this, 64);
        emptyAvatar.setImageBitmap(LunarTheme.circle(
                LunarTheme.memberAvatar(this, false), avatarSize));
        empty.addView(emptyAvatar, new LinearLayout.LayoutParams(avatarSize, avatarSize));

        emptyView = new TextView(this);
        emptyView.setText("还没有聊天记录，说点什么吧");
        emptyView.setTextSize(TypedValue.COMPLEX_UNIT_SP, 13);
        emptyView.setTextColor(LunarTheme.text3(this));
        emptyView.setGravity(Gravity.CENTER);
        LinearLayout.LayoutParams emptyParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        emptyParams.topMargin = LunarTheme.dp(this, 12);
        empty.addView(emptyView, emptyParams);

        empty.setVisibility(View.GONE);
        emptyBox = empty;
        wrap.addView(empty, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.WRAP_CONTENT, FrameLayout.LayoutParams.WRAP_CONTENT,
                Gravity.CENTER));
        return wrap;
    }

    private View buildComposer() {
        LinearLayout composer = new LinearLayout(this);
        composer.setOrientation(LinearLayout.VERTICAL);
        composer.setPadding(LunarTheme.dp(this, 10), LunarTheme.dp(this, 8),
                LunarTheme.dp(this, 10), LunarTheme.dp(this, 10));
        composer.setBackgroundColor(LunarTheme.glassStrong(this));

        LinearLayout bar = new LinearLayout(this);
        bar.setOrientation(LinearLayout.HORIZONTAL);
        bar.setGravity(Gravity.BOTTOM);
        bar.setPadding(LunarTheme.dp(this, 6), LunarTheme.dp(this, 5),
                LunarTheme.dp(this, 6), LunarTheme.dp(this, 5));
        bar.setBackground(LunarTheme.roundStroke(this, LunarTheme.panel(this), 22,
                LunarTheme.line(this)));
        bar.setElevation(LunarTheme.dp(this, 2));
        composerBar = bar;
        composer.addView(bar, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT));

        ImageView attach = iconButton(Icons.Kind.PLUS, LunarTheme.accent(this),
                v -> showAttachmentMenu());
        attach.setBackground(LunarTheme.round(this, LunarTheme.fieldBg(this), 999));
        attach.setPadding(LunarTheme.dp(this, 8), LunarTheme.dp(this, 8),
                LunarTheme.dp(this, 8), LunarTheme.dp(this, 8));
        LinearLayout.LayoutParams attachParams = new LinearLayout.LayoutParams(
                LunarTheme.dp(this, 34), LunarTheme.dp(this, 34));
        attachParams.bottomMargin = LunarTheme.dp(this, 3);
        bar.addView(attach, attachParams);

        input = new EditText(this);
        input.setHint("说点什么…  @ 可点名月华/琉璃");
        input.setHintTextColor(LunarTheme.text3(this));
        input.setTextColor(LunarTheme.text1(this));
        input.setTextSize(TypedValue.COMPLEX_UNIT_SP, 15);
        input.setBackground(null);
        input.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_CAP_SENTENCES
                | InputType.TYPE_TEXT_FLAG_MULTI_LINE);
        input.setMaxLines(5);
        input.setPadding(LunarTheme.dp(this, 10), LunarTheme.dp(this, 7),
                LunarTheme.dp(this, 6), LunarTheme.dp(this, 7));
        bar.addView(input, new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f));

        sendButton = new ImageView(this);
        sendButton.setImageDrawable(Icons.get(this, Icons.Kind.SEND, 0xFFFFFFFF));
        sendButton.setBackground(LunarTheme.accentPill(this));
        sendButton.setPadding(LunarTheme.dp(this, 10), LunarTheme.dp(this, 10),
                LunarTheme.dp(this, 10), LunarTheme.dp(this, 10));
        sendButton.setAlpha(0.45f);
        int sendSize = LunarTheme.dp(this, 37);
        LinearLayout.LayoutParams sendParams = new LinearLayout.LayoutParams(sendSize, sendSize);
        sendParams.leftMargin = LunarTheme.dp(this, 4);
        sendParams.bottomMargin = LunarTheme.dp(this, 2);
        sendButton.setLayoutParams(sendParams);
        sendButton.setOnClickListener(v -> send());
        bar.addView(sendButton);

        input.addTextChangedListener(new TextWatcher() {
            @Override
            public void beforeTextChanged(CharSequence text, int start, int count, int after) {
                // 无需处理
            }

            @Override
            public void onTextChanged(CharSequence text, int start, int before, int count) {
                // 无需处理
            }

            @Override
            public void afterTextChanged(Editable editable) {
                refreshSendState();
                syncMentions();
            }
        });
        // 输入条高度/位置变化（键盘弹起、附件悬浮层出现）时，气泡跟随锚点重新定位
        composerBar.addOnLayoutChangeListener((v, left, top, right, bottom,
                                               oldLeft, oldTop, oldRight, oldBottom) -> {
            if (top == oldTop && bottom - top == oldBottom - oldTop) return;
            if (attachmentOverlay != null
                    && attachmentOverlay.getVisibility() == View.VISIBLE) {
                positionAttachmentOverlay();
            }
            if (mentionPopup != null && mentionPopup.isShowing()) refreshMentionPopup();
        });
        return composer;
    }

    private void refreshSendState() {
        boolean hasContent = input.getText().length() > 0 || !pending.isEmpty();
        if (sendButton != null) {
            sendButton.animate().alpha(hasContent ? 1f : 0.45f).setDuration(120).start();
        }
    }

    // ==== @ 提及（悬浮气泡） ====

    private void syncMentions() {
        int caret = input.getSelectionStart();
        String text = input.getText().toString();
        if (caret < 0 || caret > text.length()) {
            hideMentions();
            return;
        }
        Matcher matcher = MENTION_TOKEN.matcher(text.substring(0, caret));
        if (!matcher.find()) {
            hideMentions();
            return;
        }
        String query = matcher.group(1);
        showMentions(query, caret);
    }

    private void showMentions(String query, int caret) {
        String[][] members = {
                {"月华", "姐姐 · 主理人"},
                {"琉璃", "妹妹 · 领航员"}
        };
        ensureMentionPopup();
        mentionPanel.removeAllViews();
        int shown = 0;
        for (String[] member : members) {
            if (!query.isEmpty() && !member[0].contains(query)) continue;
            mentionPanel.addView(mentionRow(member[0], member[1], caret, query));
            shown++;
        }
        if (shown == 0) {
            hideMentions();
            return;
        }
        refreshMentionPopup();
    }

    private void ensureMentionPopup() {
        if (mentionPopup != null) return;
        mentionPanel = new LinearLayout(this);
        mentionPanel.setOrientation(LinearLayout.VERTICAL);
        mentionPanel.setPadding(LunarTheme.dp(this, 4), LunarTheme.dp(this, 4),
                LunarTheme.dp(this, 4), LunarTheme.dp(this, 4));
        mentionPanel.setBackground(LunarTheme.roundStroke(this, LunarTheme.panel(this), 12,
                LunarTheme.line(this)));
        mentionPopup = new PopupWindow(mentionPanel, mentionWidth(),
                ViewGroup.LayoutParams.WRAP_CONTENT, false);
        mentionPopup.setBackgroundDrawable(new ColorDrawable(Color.TRANSPARENT));
        mentionPopup.setOutsideTouchable(true);
        mentionPopup.setElevation(LunarTheme.dp(this, 8));
        mentionPopup.setOnDismissListener(() -> mentionPanel.removeAllViews());
    }

    private int mentionWidth() {
        return LunarTheme.dp(this, 212);
    }

    /** 候选行数会随输入变化：重新测量后贴到输入条上沿，覆盖聊天区而不是顶起布局。 */
    private void refreshMentionPopup() {
        if (composerBar == null || !composerBar.isShown()) return;
        int width = mentionWidth();
        mentionPanel.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
        int height = mentionPanel.getMeasuredHeight();
        int xoff = LunarTheme.dp(this, 2);
        int yoff = -composerBar.getHeight() - height - LunarTheme.dp(this, 8)
                - attachmentOverlayOffset();
        if (mentionPopup.isShowing()) {
            mentionPopup.update(composerBar, xoff, yoff, width, height);
            return;
        }
        mentionPopup.showAsDropDown(composerBar, xoff, yoff);
        mentionPanel.setAlpha(0f);
        mentionPanel.setTranslationY(LunarTheme.dp(this, 8));
        mentionPanel.animate().alpha(1f).translationY(0f)
                .setDuration(150).setInterpolator(new DecelerateInterpolator()).start();
    }

    /** 附件悬浮层已占据输入条上沿时，提及气泡再向上让出高度。 */
    private int attachmentOverlayOffset() {
        if (attachmentOverlay == null
                || attachmentOverlay.getVisibility() != View.VISIBLE) {
            return 0;
        }
        int height = attachmentOverlay.getMeasuredHeight();
        return (height > 0 ? height : attachmentOverlay.getHeight()) + LunarTheme.dp(this, 8);
    }

    private View mentionRow(String name, String title, int caret, String query) {
        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setPadding(LunarTheme.dp(this, 9), LunarTheme.dp(this, 8),
                LunarTheme.dp(this, 10), LunarTheme.dp(this, 8));
        row.setLayoutParams(new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT));

        ImageView avatar = new ImageView(this);
        int size = LunarTheme.dp(this, 24);
        avatar.setImageBitmap(LunarTheme.circle(
                LunarTheme.memberAvatar(this, "琉璃".equals(name)), size));
        row.addView(avatar, new LinearLayout.LayoutParams(size, size));

        TextView label = new TextView(this);
        label.setText("@" + name);
        label.setTextSize(TypedValue.COMPLEX_UNIT_SP, 14);
        label.setTextColor(LunarTheme.text1(this));
        LinearLayout.LayoutParams labelParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        labelParams.leftMargin = LunarTheme.dp(this, 8);
        row.addView(label, labelParams);

        TextView hint = new TextView(this);
        hint.setText(title);
        hint.setTextSize(TypedValue.COMPLEX_UNIT_SP, 11);
        hint.setTextColor(LunarTheme.text3(this));
        hint.setGravity(Gravity.END);
        LinearLayout.LayoutParams hintParams = new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        hintParams.leftMargin = LunarTheme.dp(this, 8);
        row.addView(hint, hintParams);

        row.setOnClickListener(v -> insertMention(name, caret, query));
        return row;
    }

    private void insertMention(String name, int caret, String query) {
        Editable editable = input.getText();
        int start = Math.max(0, caret - query.length() - 1);
        String insert = "@" + name + " ";
        editable.replace(start, Math.min(caret, editable.length()), insert);
        input.setSelection(Math.min(editable.length(), start + insert.length()));
        hideMentions();
        input.requestFocus();
    }

    /** 点击或长按月华 / 琉璃的头像：把「@名字 」写进光标处，不打断已输入的内容。 */
    @Override
    public void onAvatarMention(String name) {
        if (name == null || name.isEmpty()) return;
        Editable editable = input.getText();
        int caret = input.getSelectionStart();
        if (caret < 0 || caret > editable.length()) caret = editable.length();
        boolean needSpace = caret > 0 && !Character.isWhitespace(editable.charAt(caret - 1));
        String insert = (needSpace ? " " : "") + "@" + name + " ";
        editable.replace(caret, caret, insert);
        input.setSelection(Math.min(editable.length(), caret + insert.length()));
        hideMentions();
        input.requestFocus();
    }

    private void hideMentions() {
        if (mentionPopup != null && mentionPopup.isShowing()) mentionPopup.dismiss();
        if (mentionPanel != null) mentionPanel.removeAllViews();
    }

    private String defaultSubtitle() {
        return "月华 / 琉璃 / " + UserConfig.getUserName(this);
    }

    private TextView body(String text) {
        TextView view = new TextView(this);
        view.setText(text);
        view.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        view.setTextColor(LunarTheme.text3(this));
        view.setLineSpacing(LunarTheme.dp(this, 2), 1f);
        return view;
    }

    private View divider() {
        View line = new View(this);
        line.setBackgroundColor(LunarTheme.line(this));
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, Math.max(1, LunarTheme.dp(this, 0.7f)));
        params.topMargin = LunarTheme.dp(this, 2);
        params.bottomMargin = LunarTheme.dp(this, 2);
        line.setLayoutParams(params);
        return line;
    }

    // ==== 历史 ====

    /**
     * 历史加载：本地缓存 → 服务端增量。
     *
     * 先渲染本地最新 48 条，再按服务端游标请求 /chat/history，
     * 只把新增记录并回列表；页面回到前台时也会再拉一次。
     */
    private void loadHistory() {
        lastIncrementalAt = System.currentTimeMillis();
        io.execute(() -> {
            List<ChatMessage> cached = store.load();
            // 缓存丢失或落后于游标（例如上次落盘失败）时清空游标，用最新 48 条重建，
            // 避免从更新的游标继续增量而跳过中间记录。
            long cursor = store.serverCursor();
            if (cursor > 0 && latestTimestamp(cached) < cursor) {
                store.resetServerCursor();
            }
            preloadHistoryImages(cached, 1200);
            if (!cached.isEmpty()) {
                final List<ChatMessage> snapshot = cached;
                runOnUiThread(() -> {
                    if (destroyed) return;
                    applyHistory(snapshot);
                });
            }
            pullIncremental();
        });
    }

    private static long latestTimestamp(List<ChatMessage> messages) {
        long latest = 0;
        for (ChatMessage message : messages) {
            if (message.timestamp > latest) latest = message.timestamp;
        }
        return latest;
    }

    /** 打开页面或回到前台时拉取一次增量；force 用于手动刷新。 */
    private void refreshIncremental(boolean force) {
        if (destroyed) return;
        long now = System.currentTimeMillis();
        if (!force && now - lastIncrementalAt < 1500) return;
        lastIncrementalAt = now;
        io.execute(this::pullIncremental);
    }

    /**
     * 带服务端游标的增量拉取。
     *
     * 游标取服务端返回的最新时间戳，而不是本地消息时间：
     * 手机与服务器时钟有偏差时，用本地时间过滤会把新消息全部漏掉。
     */
    private void pullIncremental() {
        if (destroyed) return;
        lastIncrementalAt = System.currentTimeMillis();
        List<ChatMessage> fresh = new ArrayList<>();
        String error = "";
        try {
            long since = store.serverCursor();
            JSONObject response = fetchHistory(since);
            long latest = response.optLong("latest", 0);
            List<ChatMessage> parsed = parseHistory(response);
            // 服务端记录被重置或时钟回退：清空游标补拉一次全量，避免永久空窗
            if (parsed.isEmpty() && since > 0 && latest > 0 && latest < since) {
                store.resetServerCursor();
                response = fetchHistory(0);
                latest = response.optLong("latest", 0);
                parsed = parseHistory(response);
            }
            if (latest > 0) store.setServerCursor(latest);
            fresh = parsed;
        } catch (IOException | JSONException e) {
            error = e.getMessage() == null ? "历史记录读取失败" : e.getMessage();
            Log.w(TAG, "增量历史拉取失败", e);
        }
        if (!fresh.isEmpty()) preloadHistoryImages(fresh, 0);
        final List<ChatMessage> result = fresh;
        final String failure = error;
        runOnUiThread(() -> {
            if (destroyed) return;
            if (!result.isEmpty()) applyHistory(result);
            if (!failure.isEmpty() && adapter.getCount() == 0) {
                subtitle.setText("历史记录读取失败");
            }
        });
    }

    private JSONObject fetchHistory(long since) throws IOException, JSONException {
        String body = gateway.getString("/chat/history?since=" + since
                + "&limit=" + ChatStore.MAX_MESSAGES);
        return new JSONObject(body);
    }

    private static List<ChatMessage> parseHistory(JSONObject response) {
        List<ChatMessage> messages = new ArrayList<>();
        JSONArray array = response.optJSONArray("messages");
        if (array == null) return messages;
        for (int index = 0; index < array.length(); index++) {
            JSONObject record = array.optJSONObject(index);
            if (record == null) continue;
            ChatMessage message = ChatMessage.fromRecord(record);
            if (message.id.isEmpty()) {
                message.id = "history-" + message.timestamp + "-" + index;
            }
            messages.add(message);
        }
        return messages;
    }

    /**
     * 打开聊天即预取历史图片。
     *
     * 倒序（最新消息优先）拉取缩略图并缓存尺寸；首屏与后续滚动都能直接用真实宽高占位，
     * 不会等图片解码完成后再把列表撑高。waitMs 为 0 时只后台预取，不阻塞界面更新。
     */
    private void preloadHistoryImages(List<ChatMessage> history, long waitMs) {
        if (adapter == null || history == null || history.isEmpty()) return;
        int side = adapter.imageThumbSide();
        LinkedHashSet<String> urls = new LinkedHashSet<>();
        for (int index = history.size() - 1; index >= 0; index--) {
            MessageAdapter.collectThumbUrls(history.get(index), side, urls);
        }
        if (urls.isEmpty()) return;
        int width = adapter.imageWidth();
        if (waitMs <= 0) {
            for (String url : urls) MediaLoader.preload(url, width, null);
            return;
        }
        CountDownLatch latch = new CountDownLatch(urls.size());
        for (String url : urls) MediaLoader.preload(url, width, latch::countDown);
        try {
            latch.await(waitMs, TimeUnit.MILLISECONDS);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }

    /** 把历史（本地缓存或增量）并入当前列表：去重、按时间排序、保留最新 48 条并落盘。 */
    private void applyHistory(List<ChatMessage> incoming) {
        boolean follow = nearBottom();
        List<ChatMessage> merged = mergeUnique(new ArrayList<>(adapter.items()), incoming);
        if (merged.size() > ChatStore.MAX_MESSAGES) {
            merged = new ArrayList<>(merged.subList(
                    merged.size() - ChatStore.MAX_MESSAGES, merged.size()));
        }
        adapter.submit(merged);
        updateEmpty();
        if (follow) scrollToBottom(false);
        persistHistory();
    }

    /** 合并两组消息：ID 相同或内容与时间相近视为同一条，最后按时间排序。 */
    private static List<ChatMessage> mergeUnique(List<ChatMessage> base, List<ChatMessage> extra) {
        List<ChatMessage> merged = new ArrayList<>(base);
        if (extra != null) {
            for (ChatMessage item : extra) {
                boolean exists = false;
                for (ChatMessage record : merged) {
                    if (!item.id.isEmpty() && item.id.equals(record.id)) {
                        exists = true;
                        break;
                    }
                    if (record.dedupeKey().equals(item.dedupeKey())
                            && Math.abs(record.timestamp - item.timestamp) <= 120000) {
                        exists = true;
                        break;
                    }
                }
                if (!exists) merged.add(item);
            }
        }
        merged.sort((left, right) -> Long.compare(left.timestamp, right.timestamp));
        return merged;
    }

    /** 把当前列表写回本地缓存（最新 48 条）。 */
    private void persistHistory() {
        final List<ChatMessage> snapshot = new ArrayList<>(adapter.items());
        io.execute(() -> store.save(snapshot));
    }

    private void updateEmpty() {
        if (emptyBox == null) return;
        emptyBox.setVisibility(adapter.getCount() == 0 ? View.VISIBLE : View.GONE);
    }

    // ==== 实时通道 ====

    private void connectChannel() {
        if (destroyed || !pageActive || channel != null) return;
        String url = gateway.wsUrl("/ws?channel=message-terminal");
        if (url == null) {
            scheduleReconnect();
            return;
        }
        RelayWs[] holder = new RelayWs[1];
        RelayWs client = new RelayWs(url, new RelayWs.Listener() {
            @Override
            public void onOpen(RelayWs connection) {
                runOnUiThread(() -> reconnectDelay = 2000);
            }

            @Override
            public void onText(String text) {
                // 读线程回调：消息与界面更新统一回到主线程
                runOnUiThread(() -> handleFrame(text));
            }

            @Override
            public void onClosed(String reason) {
                runOnUiThread(() -> {
                    if (channel == holder[0]) channel = null;
                    scheduleReconnect();
                });
            }
        }, FRAME_MAX_BYTES);
        holder[0] = client;
        // 握手会经过本地容器转发到后端，不能占用主线程
        channel = client;
        Thread connector = new Thread(() -> {
            try {
                client.connect();
            } catch (IOException e) {
                Log.w(TAG, "实时通道连接失败：" + e.getMessage());
                runOnUiThread(() -> {
                    if (channel == client) channel = null;
                    scheduleReconnect();
                });
            }
        }, "lunar-chat-ws");
        connector.setDaemon(true);
        connector.start();
    }

    private void closeChannel() {
        RelayWs current = channel;
        channel = null;
        if (current != null) current.close();
    }

    private void scheduleReconnect() {
        if (destroyed || !pageActive) return;
        long delay = reconnectDelay;
        reconnectDelay = Math.min(reconnectDelay * 2, 30000);
        listView.postDelayed(this::connectChannel, delay);
    }

    private void handleFrame(String text) {
        try {
            JSONObject frame = new JSONObject(text);
            String type = frame.optString("type", "");
            JSONObject data = frame.optJSONObject("data");
            switch (type) {
                case "context":
                    handleContext(data);
                    break;
                case "image":
                    handleImage(data);
                    break;
                case "user_message":
                    handleUserEcho(data);
                    break;
                case "agent_status":
                    handleAgentStatus(data);
                    break;
                case "engine":
                    // 人物状态经 engine 帧下发：{type:"engine", data:{type:"agent_status", payload:{state}}}
                    if (data != null && "agent_status".equals(data.optString("type"))) {
                        handleAgentStatus(data.optJSONObject("payload"));
                    }
                    break;
                default:
                    break;
            }
        } catch (JSONException e) {
            Log.w(TAG, "实时消息解析失败", e);
        }
    }

    private void handleContext(JSONObject data) {
        if (data == null) return;
        String subType = data.optString("type", "text");
        boolean auto = data.optBoolean("auto", false);
        if ("music".equals(subType)) {
            ChatMessage music = ChatMessage.music(data);
            appendLive(music);
            return;
        }
        String content = data.optString("content", "");
        String audio = data.optString("audio", "");
        if (content.isEmpty() && audio.isEmpty()) return;
        ChatMessage message = ChatMessage.assistantText(content, data.optString("sender", ""), audio, auto);
        appendLive(message);
        // 聊天记录页不自动朗读：TTS 自动播放只由悬浮窗负责，这里仅保留音频供手动重播
        if (!auto) {
            subtitle.setText(defaultSubtitle());
        }
    }

    private void handleImage(JSONObject data) {
        if (data == null) return;
        JSONArray images = data.optJSONArray("images");
        if (images == null) return;
        boolean sticker = data.optBoolean("sticker", false);
        for (int index = 0; index < images.length(); index++) {
            String raw = images.optString(index, "");
            if (raw.isEmpty()) continue;
            appendLive(ChatMessage.image(MessageAdapter.resolveMediaUrl(raw),
                    sticker ? "表情包" : "图片", sticker));
        }
    }

    private void handleUserEcho(JSONObject data) {
        if (data == null) return;
        ChatMessage echo = ChatMessage.userEcho(data);
        String id = data.optString("id", "");
        if (!id.isEmpty() && seenUserIds.contains(id)) return;
        if (!id.isEmpty()) seenUserIds.add(id);
        // 自己刚发出的乐观消息：用服务端记录替换，避免出现两条
        List<ChatMessage> items = adapter.items();
        for (int index = items.size() - 1; index >= 0; index--) {
            ChatMessage item = items.get(index);
            if (!"user".equals(item.role)) continue;
            if (!item.id.isEmpty()) continue;
            if (!item.content.equals(echo.content)) continue;
            if (Math.abs(item.timestamp - echo.timestamp) > 120000) continue;
            item.id = echo.id;
            item.sender = echo.sender;
            item.status = "";
            adapter.notifyDataSetChanged();
            return;
        }
        appendLive(echo);
    }

    private void handleAgentStatus(JSONObject data) {
        String state = data == null ? "" : data.optString("state", data.optString("status", ""));
        if (state.isEmpty()) return;
        switch (state) {
            case "idle":
                subtitle.setText(defaultSubtitle());
                break;
            case "thinking":
                subtitle.setText("思考中…");
                break;
            case "message":
                subtitle.setText("正在回复…");
                break;
            case "drawing":
                subtitle.setText("绘画中…");
                break;
            case "searching":
                subtitle.setText("搜索中…");
                break;
            case "coding":
                subtitle.setText("写代码…");
                break;
            case "music":
                subtitle.setText("演奏中…");
                break;
            case "watching":
                subtitle.setText("看视频…");
                break;
            case "reading":
                subtitle.setText("阅读中…");
                break;
            case "screenshot":
                subtitle.setText("截图中…");
                break;
            case "storyboard":
                subtitle.setText("分镜中…");
                break;
            default:
                subtitle.setText(defaultSubtitle());
                break;
        }
    }

    private void appendLive(ChatMessage message) {
        if (message.isEmpty()) return;
        boolean follow = nearBottom();
        adapter.append(message);
        updateEmpty();
        // 用户正在翻旧记录时不强行拉回底部；本来就在底部附近才平滑跟随
        if (follow) scrollToBottom(true);
        persistHistory();
    }

    private void scrollToBottom(boolean smooth) {
        listView.post(() -> {
            int count = adapter.getCount();
            if (count == 0) return;
            if (smooth) {
                listView.smoothScrollToPosition(count - 1);
            } else {
                listView.setSelection(count - 1);
            }
        });
    }

    /** 是否已经贴在列表底部附近：决定新消息到达时要不要跟随滚动。 */
    private boolean nearBottom() {
        if (adapter.getCount() == 0) return true;
        return listView.getLastVisiblePosition() >= adapter.getCount() - 2;
    }

    // ==== 发送 ====

    /**
     * 附件选择：与整体设计语言一致的底部卡片。
     *
     * 不使用系统 AlertDialog（方角、灰底、间距不可控），
     * 改为半透明遮罩 + 顶部圆角面板 + 图标行，和设置页卡片同一套令牌。
     */
    private void showAttachmentMenu() {
        hideMentions();
        Dialog dialog = new Dialog(this);
        dialog.requestWindowFeature(Window.FEATURE_NO_TITLE);

        LinearLayout sheet = new LinearLayout(this);
        sheet.setOrientation(LinearLayout.VERTICAL);
        sheet.setPadding(LunarTheme.dp(this, 18), LunarTheme.dp(this, 16),
                LunarTheme.dp(this, 18), LunarTheme.dp(this, 16));
        GradientDrawable background = new GradientDrawable();
        background.setColor(LunarTheme.panel(this));
        float radius = LunarTheme.dp(this, 18);
        background.setCornerRadii(new float[]{radius, radius, radius, radius, 0, 0, 0, 0});
        sheet.setBackground(background);

        TextView title = new TextView(this);
        title.setText("添加附件");
        title.setTextSize(TypedValue.COMPLEX_UNIT_SP, 16);
        title.setTextColor(LunarTheme.text1(this));
        title.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        sheet.addView(title);

        TextView subtitle = body("选择要发送的内容类型");
        LinearLayout.LayoutParams subtitleParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        subtitleParams.topMargin = LunarTheme.dp(this, 3);
        subtitleParams.bottomMargin = LunarTheme.dp(this, 10);
        sheet.addView(subtitle, subtitleParams);

        sheet.addView(attachmentOption(Icons.Kind.IMAGE, "图片", "从相册选择，可多选",
                REQUEST_PICK_IMAGE, "image/*", true, dialog));
        sheet.addView(divider());
        sheet.addView(attachmentOption(Icons.Kind.PLAY, "视频", "发送本地视频",
                REQUEST_PICK_VIDEO, "video/*", true, dialog));
        sheet.addView(divider());
        sheet.addView(attachmentOption(Icons.Kind.FILE, "文件", "任意文档、压缩包或音频",
                REQUEST_PICK_FILE, "*/*", false, dialog));

        TextView cancel = new TextView(this);
        cancel.setText("取消");
        cancel.setTextSize(TypedValue.COMPLEX_UNIT_SP, 14);
        cancel.setTextColor(LunarTheme.text2(this));
        cancel.setGravity(Gravity.CENTER);
        cancel.setBackground(LunarTheme.round(this, LunarTheme.fieldBg(this), 12));
        cancel.setOnClickListener(v -> dialog.dismiss());
        LinearLayout.LayoutParams cancelParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LunarTheme.dp(this, 44));
        cancelParams.topMargin = LunarTheme.dp(this, 8);
        sheet.addView(cancel, cancelParams);

        dialog.setContentView(sheet);
        dialog.setCanceledOnTouchOutside(true);
        dialog.show();
        Window window = dialog.getWindow();
        if (window != null) {
            window.setBackgroundDrawable(new android.graphics.drawable.ColorDrawable(Color.TRANSPARENT));
            window.addFlags(WindowManager.LayoutParams.FLAG_DIM_BEHIND);
            window.setDimAmount(0.35f);
            window.setGravity(Gravity.BOTTOM);
            window.setLayout(WindowManager.LayoutParams.MATCH_PARENT,
                    WindowManager.LayoutParams.WRAP_CONTENT);
        }
    }

    private View attachmentOption(Icons.Kind kind, String title, String hint,
                                  int requestCode, String type, boolean multiple, Dialog dialog) {
        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setMinimumHeight(LunarTheme.dp(this, 56));

        ImageView icon = new ImageView(this);
        icon.setImageDrawable(Icons.get(this, kind, LunarTheme.accent(this)));
        icon.setBackground(LunarTheme.accentSoftPill(this));
        int size = LunarTheme.dp(this, 38);
        int padding = LunarTheme.dp(this, 9);
        icon.setPadding(padding, padding, padding, padding);
        row.addView(icon, new LinearLayout.LayoutParams(size, size));

        LinearLayout text = new LinearLayout(this);
        text.setOrientation(LinearLayout.VERTICAL);
        LinearLayout.LayoutParams textParams = new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        textParams.leftMargin = LunarTheme.dp(this, 12);
        row.addView(text, textParams);

        TextView name = new TextView(this);
        name.setText(title);
        name.setTextSize(TypedValue.COMPLEX_UNIT_SP, 14);
        name.setTextColor(LunarTheme.text1(this));
        text.addView(name);

        TextView description = body(hint);
        LinearLayout.LayoutParams descriptionParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        descriptionParams.topMargin = LunarTheme.dp(this, 1);
        text.addView(description, descriptionParams);

        ImageView chevron = new ImageView(this);
        chevron.setImageDrawable(Icons.get(this, Icons.Kind.CHEVRON, LunarTheme.text3(this)));
        int chevronSize = LunarTheme.dp(this, 16);
        row.addView(chevron, new LinearLayout.LayoutParams(chevronSize, chevronSize));

        row.setOnClickListener(v -> {
            dialog.dismiss();
            Intent intent = new Intent(Intent.ACTION_GET_CONTENT);
            intent.setType(type);
            intent.addCategory(Intent.CATEGORY_OPENABLE);
            if (multiple) intent.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
            try {
                startActivityForResult(Intent.createChooser(intent, "选择附件"), requestCode);
            } catch (RuntimeException e) {
                Toast.makeText(this, "没有可用的文件选择器", Toast.LENGTH_SHORT).show();
            }
        });
        return row;
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        super.onActivityResult(requestCode, resultCode, data);
        if (requestCode != REQUEST_PICK_IMAGE && requestCode != REQUEST_PICK_VIDEO
                && requestCode != REQUEST_PICK_FILE) {
            return;
        }
        if (resultCode != RESULT_OK || data == null) return;
        List<Uri> uris = new ArrayList<>();
        if (data.getClipData() != null) {
            for (int index = 0; index < data.getClipData().getItemCount(); index++) {
                uris.add(data.getClipData().getItemAt(index).getUri());
            }
        } else if (data.getData() != null) {
            uris.add(data.getData());
        }
        for (Uri uri : uris) prepareAttachment(uri);
    }

    private void prepareAttachment(Uri uri) {
        io.execute(() -> {
            try {
                ContentResolver resolver = getContentResolver();
                String name = "附件";
                long size = 0;
                String mime = resolver.getType(uri);
                try (Cursor cursor = resolver.query(uri, null, null, null, null)) {
                    if (cursor != null && cursor.moveToFirst()) {
                        int nameIndex = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME);
                        int sizeIndex = cursor.getColumnIndex(OpenableColumns.SIZE);
                        if (nameIndex >= 0) name = cursor.getString(nameIndex);
                        if (sizeIndex >= 0) size = cursor.getLong(sizeIndex);
                    }
                }
                if (name == null || name.isEmpty()) name = "附件";
                if (mime == null || mime.isEmpty() || "application/octet-stream".equals(mime)) {
                    // 部分选择器只给通用类型，按扩展名补全，避免图片被当成普通文件
                    mime = mimeOf(name);
                }
                File cache = new File(getCacheDir(), "attach-" + System.currentTimeMillis()
                        + "-" + name.replaceAll("[^A-Za-z0-9._-]", "_"));
                try (InputStream in = resolver.openInputStream(uri);
                     FileOutputStream out = new FileOutputStream(cache)) {
                    if (in == null) throw new IOException("无法读取附件");
                    byte[] buffer = new byte[16 * 1024];
                    int count;
                    while ((count = in.read(buffer)) >= 0) out.write(buffer, 0, count);
                }
                if (size <= 0) size = cache.length();
                // 扩展名与 Content-Type 不可信：GIF 常被存成 .png / .jpg，按真实字节纠正。
                ImageHeader.Sniff sniffed = ImageHeader.sniff(cache);
                if (sniffed != null) mime = sniffed.mime;
                boolean animated = sniffed != null && sniffed.animated;
                String kind = mime.startsWith("image/") ? "image"
                        : mime.startsWith("video/") ? "video" : "file";
                Bitmap thumbnail = null;
                try {
                    if ("image".equals(kind)) {
                        thumbnail = decodeThumbnail(cache);
                    } else if ("video".equals(kind)) {
                        thumbnail = ThumbnailUtils.createVideoThumbnail(cache.getAbsolutePath(),
                                MediaStore.Images.Thumbnails.MINI_KIND);
                    }
                    thumbnail = LunarTheme.centerCropSquare(thumbnail, 160);
                } catch (Exception | OutOfMemoryError ignored) {
                    // 缩略图只是预览增强，生成失败时用类型图标代替
                }
                PendingAttachment attachment = new PendingAttachment(
                        cache, name, mime, size, kind, thumbnail, animated);
                runOnUiThread(() -> {
                    pending.add(attachment);
                    renderChips();
                });
            } catch (Exception e) {
                Log.w(TAG, "读取附件失败", e);
                runOnUiThread(() -> Toast.makeText(this, "读取附件失败", Toast.LENGTH_SHORT).show());
            }
        });
    }

    /**
     * 待发送附件预览：输入条上方的悬浮气泡（与网页版一致）。
     *
     * 气泡叠在根布局上层，不占聊天区高度；位置按输入条实时计算，
     * 键盘弹起、输入条移动时一起跟随。
     */
    private void renderChips() {
        boolean empty = pending.isEmpty();
        if (empty) {
            chipRow.removeAllViews();
            attachmentOverlay.setVisibility(View.GONE);
            refreshSendState();
            if (mentionPopup != null && mentionPopup.isShowing()) refreshMentionPopup();
            return;
        }

        boolean wasVisible = attachmentOverlay.getVisibility() == View.VISIBLE;
        chipRow.removeAllViews();
        int previewSize = LunarTheme.dp(this, 62);
        for (PendingAttachment attachment : new ArrayList<>(pending)) {
            FrameLayout preview = new FrameLayout(this);
            preview.setBackground(LunarTheme.roundStroke(this, LunarTheme.panel(this), 12,
                    LunarTheme.line(this)));
            preview.setClipToOutline(true);
            preview.setElevation(LunarTheme.dp(this, 2));

            if (attachment.thumbnail != null) {
                ImageView image = new ImageView(this);
                image.setScaleType(ImageView.ScaleType.CENTER_CROP);
                image.setImageBitmap(attachment.thumbnail);
                preview.addView(image, new FrameLayout.LayoutParams(
                        FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));
            } else {
                LinearLayout placeholder = new LinearLayout(this);
                placeholder.setOrientation(LinearLayout.VERTICAL);
                placeholder.setGravity(Gravity.CENTER);
                ImageView icon = new ImageView(this);
                Icons.Kind kind = "video".equals(attachment.kind)
                        ? Icons.Kind.PLAY
                        : "image".equals(attachment.kind) ? Icons.Kind.IMAGE : Icons.Kind.FILE;
                icon.setImageDrawable(Icons.get(this, kind, LunarTheme.accent(this)));
                int iconSize = LunarTheme.dp(this, 22);
                placeholder.addView(icon, new LinearLayout.LayoutParams(iconSize, iconSize));
                preview.addView(placeholder, new FrameLayout.LayoutParams(
                        FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));
            }

            // 文件名贴在气泡底部（网页版同一位置），不再额外占一行
            TextView label = new TextView(this);
            label.setText(attachment.name);
            label.setTextSize(TypedValue.COMPLEX_UNIT_SP, 9);
            label.setTextColor(LunarTheme.text2(this));
            label.setSingleLine(true);
            label.setEllipsize(android.text.TextUtils.TruncateAt.MIDDLE);
            label.setGravity(Gravity.CENTER);
            label.setPadding(LunarTheme.dp(this, 3), LunarTheme.dp(this, 2),
                    LunarTheme.dp(this, 3), LunarTheme.dp(this, 2));
            label.setBackgroundColor(0xD9FFFFFF);
            preview.addView(label, new FrameLayout.LayoutParams(
                    FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.WRAP_CONTENT,
                    Gravity.BOTTOM));

            TextView remove = new TextView(this);
            remove.setText("×");
            remove.setTextSize(TypedValue.COMPLEX_UNIT_SP, 11);
            remove.setTextColor(0xFFFFFFFF);
            remove.setGravity(Gravity.CENTER);
            remove.setBackground(LunarTheme.round(this, 0x8C112233, 999));
            FrameLayout.LayoutParams removeParams = new FrameLayout.LayoutParams(
                    LunarTheme.dp(this, 18), LunarTheme.dp(this, 18),
                    Gravity.TOP | Gravity.END);
            removeParams.topMargin = LunarTheme.dp(this, 3);
            removeParams.rightMargin = LunarTheme.dp(this, 3);
            preview.addView(remove, removeParams);
            remove.setOnClickListener(v -> {
                pending.remove(attachment);
                attachment.file.delete();
                attachment.thumbnail = null;
                renderChips();
            });

            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                    previewSize, previewSize);
            params.rightMargin = LunarTheme.dp(this, 8);
            chipRow.addView(preview, params);
        }
        attachmentOverlay.setVisibility(View.VISIBLE);
        positionAttachmentOverlay();
        if (!wasVisible) {
            chipRow.setTranslationY(LunarTheme.dp(this, 6));
            chipRow.animate().translationY(0f)
                    .setDuration(150).setInterpolator(new DecelerateInterpolator()).start();
        }
        refreshSendState();
        if (mentionPopup != null && mentionPopup.isShowing()) refreshMentionPopup();
    }

    /** 悬浮附件层：位于输入条上方，宽高按内容计算，叠加在聊天记录之上。 */
    private void buildAttachmentOverlay() {
        attachmentOverlay = new FrameLayout(this);
        attachmentOverlay.setVisibility(View.GONE);
        attachmentOverlay.setClipChildren(false);
        attachmentOverlay.setPadding(LunarTheme.dp(this, 4), LunarTheme.dp(this, 8),
                LunarTheme.dp(this, 4), LunarTheme.dp(this, 8));

        chipRow = new LinearLayout(this);
        chipRow.setOrientation(LinearLayout.HORIZONTAL);
        chipScroller = new HorizontalScrollView(this);
        chipScroller.setHorizontalScrollBarEnabled(false);
        chipScroller.setClipToPadding(false);
        chipScroller.setClipChildren(false);
        chipScroller.addView(chipRow, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.WRAP_CONTENT, FrameLayout.LayoutParams.WRAP_CONTENT));
        attachmentOverlay.addView(chipScroller, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.WRAP_CONTENT, FrameLayout.LayoutParams.WRAP_CONTENT));

        attachmentOverlay.addOnLayoutChangeListener((v, left, top, right, bottom,
                                                     oldLeft, oldTop, oldRight, oldBottom) ->
                positionAttachmentOverlayY());
        rootView.addView(attachmentOverlay, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.WRAP_CONTENT, FrameLayout.LayoutParams.WRAP_CONTENT));
    }

    /** 根据内容宽度确定悬浮层尺寸，再贴到输入条上沿。 */
    private void positionAttachmentOverlay() {
        if (attachmentOverlay == null || rootView == null || composerBar == null) return;
        if (attachmentOverlay.getVisibility() != View.VISIBLE || !composerBar.isShown()) return;
        chipRow.measure(View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED),
                View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
        int maxWidth = getResources().getDisplayMetrics().widthPixels - LunarTheme.dp(this, 24);
        int width = Math.min(chipRow.getMeasuredWidth() + LunarTheme.dp(this, 8), maxWidth);
        ViewGroup.LayoutParams params = attachmentOverlay.getLayoutParams();
        if (params.width != width) {
            params.width = width;
            attachmentOverlay.setLayoutParams(params);
        }
        attachmentOverlay.measure(
                View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
        positionAttachmentOverlayY();
    }

    /** 只更新纵向位置：不改布局，避免触发重新测量造成滚动跳动。 */
    private void positionAttachmentOverlayY() {
        if (attachmentOverlay == null || rootView == null || composerBar == null) return;
        if (attachmentOverlay.getVisibility() != View.VISIBLE || !composerBar.isShown()) return;
        int height = attachmentOverlay.getHeight();
        if (height <= 0) height = attachmentOverlay.getMeasuredHeight();
        int[] rootPos = new int[2];
        int[] barPos = new int[2];
        rootView.getLocationOnScreen(rootPos);
        composerBar.getLocationOnScreen(barPos);
        attachmentOverlay.setX(LunarTheme.dp(this, 6));
        attachmentOverlay.setY(barPos[1] - rootPos[1] - height - LunarTheme.dp(this, 5));
    }

    private void send() {
        String text = input.getText().toString().trim();
        if (text.isEmpty() && pending.isEmpty()) return;
        final List<PendingAttachment> batch = new ArrayList<>(pending);
        pending.clear();
        renderChips();
        input.setText("");
        hideMentions();
        refreshSendState();
        hideKeyboard();

        ChatMessage local = new ChatMessage();
        local.role = "user";
        local.content = text;
        local.timestamp = System.currentTimeMillis();
        local.status = "sending";
        local.resolveIdentity(UserConfig.getUserName(this));
        adapter.append(local);
        updateEmpty();
        scrollToBottom(true);
        persistHistory();

        io.execute(() -> {
            try {
                JSONArray content = new JSONArray();
                content.put(new JSONObject().put("type", "text")
                        .put("text", UserConfig.prefix(ChatActivity.this) + text));
                List<ChatMessage.Attachment> uploaded = new ArrayList<>();
                for (PendingAttachment attachment : batch) {
                    Uploaded result = upload(attachment);
                    content.put(result.envelope);
                    ChatMessage.Attachment shown = new ChatMessage.Attachment();
                    shown.type = result.family;
                    shown.src = result.url;
                    shown.label = result.name;
                    shown.size = result.size;
                    uploaded.add(shown);
                }
                JSONObject body = new JSONObject();
                body.put("messages", new JSONArray().put(
                        new JSONObject().put("role", "user").put("content", content)));
                gateway.postJson("/write/message", body.toString());
                runOnUiThread(() -> {
                    local.status = "";
                    local.attachments.addAll(uploaded);
                    adapter.notifyDataSetChanged();
                    scrollToBottom(true);
                    persistHistory();
                });
            } catch (Exception e) {
                Log.w(TAG, "消息发送失败", e);
                runOnUiThread(() -> {
                    local.status = "failed";
                    adapter.notifyDataSetChanged();
                    Toast.makeText(ChatActivity.this, "发送失败：" + Io.describe(e), Toast.LENGTH_SHORT).show();
                });
            } finally {
                for (PendingAttachment attachment : batch) {
                    //noinspection ResultOfMethodCallIgnored
                    attachment.file.delete();
                }
            }
        });
    }

    private Uploaded upload(PendingAttachment attachment) throws Exception {
        String hash = Io.sha256Hex(attachment.file, 16);
        String ext = extensionOf(attachment.name);
        String sniffedExt = extensionForMime(attachment.mime);
        if (sniffedExt != null) ext = sniffedExt;
        boolean image = attachment.mime.startsWith("image/");
        boolean video = attachment.mime.startsWith("video/");
        boolean animated = image && attachment.animated;
        String folder = image || video ? "multimedia/" : "documents/";
        String relPath = folder + hash + (ext.isEmpty() ? "" : "." + ext);
        String response = gateway.postFile("/file/write", attachment.file, relPath);
        String finalPath = relPath;
        try {
            finalPath = new JSONObject(response).optString("rel_path", relPath);
        } catch (JSONException ignored) {
            // 响应不是 JSON 时按约定路径读取
        }
        String url = "/file/read/" + finalPath;
        JSONObject ref = new JSONObject();
        ref.put("source", "client_upload");
        ref.put("url", url);
        ref.put("mime", attachment.mime);
        ref.put("name", attachment.name);

        Uploaded result = new Uploaded();
        result.url = url;
        result.name = attachment.name;
        result.size = attachment.size;
        if (image) {
            result.family = "image";
            String type = animated ? "image_animated" : "image_static";
            result.envelope = new JSONObject().put("type", type).put(type, ref);
        } else if (video) {
            result.family = "video";
            result.envelope = new JSONObject().put("type", "video").put("video", ref);
        } else {
            result.family = "file";
            ref.put("bytes", attachment.size);
            result.envelope = new JSONObject().put("type", "file").put("file", ref);
        }
        return result;
    }

    // ==== 播放与预览 ====

    /**
     * 播放一段语音。
     *
     * 解码 / 落盘在 io 线程完成，播放器只在主线程创建与切换；
     * audioSeq 让「暂停/进入悬浮窗」之后到场的旧任务自动作废，避免与悬浮窗 TTS 叠音。
     */
    private void playAudio(String audio) {
        playAudio(audio, 0);
    }

    /**
     * 播放一段语音或音乐。
     *
     * 网络地址先落到统一媒体缓存再播放：同一首歌第二次点开不再走网络，
     * 缓存管理页也能看到它并导出或清理。解码 / 落盘在 io 线程完成，
     * 播放器只在主线程创建与切换；audioSeq 让过期的异步任务自动作废。
     */
    private void playAudio(String audio, double startSeconds) {
        if (audio == null || audio.isEmpty()) return;
        final long token = ++audioSeq;
        final double startAt = Math.max(0, startSeconds);
        io.execute(() -> {
            try {
                String source;
                File temp = null;
                if (audio.startsWith("data:")) {
                    temp = writeBase64(audio.substring(audio.indexOf(',') + 1));
                    source = temp.getAbsolutePath();
                } else if (audio.startsWith("/") || audio.startsWith("http")) {
                    // 已缓存：直接播本地文件；未缓存：立刻直连播放，同时在后台补缓存。
                    // 不先下载整首歌再播，避免首次点开要等好几秒。
                    File cached = MediaCache.touch(this, audio);
                    if (cached != null) {
                        source = cached.getAbsolutePath();
                    } else {
                        source = gateway.url(audio);
                        if (source == null) throw new IOException("本地资源服务未启动");
                        MediaCache.prefetch(this, gateway, audio);
                    }
                } else {
                    temp = writeBase64(audio);
                    source = temp.getAbsolutePath();
                }
                File finalTemp = temp;
                String finalSource = source;
                runOnUiThread(() -> startPlayback(token, finalSource, finalTemp, startAt, audio));
            } catch (Exception e) {
                Log.w(TAG, "语音播放失败", e);
            }
        });
    }

    /** 主线程：校验仍是最新请求后停掉旧播放器，再启动这一个。 */
    private void startPlayback(long token, String source, File temp,
                               double startSeconds, String url) {
        if (token != audioSeq || destroyed) {
            deleteTemp(temp);
            return;
        }
        stopAudioInternal();
        MediaPlayer next = new MediaPlayer();
        try {
            next.setAudioAttributes(new AudioAttributes.Builder()
                    .setUsage(AudioAttributes.USAGE_MEDIA)
                    .setContentType(AudioAttributes.CONTENT_TYPE_MUSIC)
                    .build());
            next.setDataSource(source);
            player = next;
            playingFile = temp;
            playingUrl = url == null ? "" : url;
            next.setOnPreparedListener(playing -> {
                if (player != playing) return;
                if (startSeconds > 0) {
                    try {
                        playing.seekTo((int) Math.round(startSeconds * 1000));
                    } catch (RuntimeException ignored) {
                        // 个别容器不支持精确 seek，从头播放
                    }
                }
                playing.start();
                ticker.removeCallbacks(progressTick);
                ticker.post(progressTick);
            });
            next.setOnCompletionListener(completed -> stopPlayer(completed, temp));
            next.setOnErrorListener((failed, what, extra) -> {
                stopPlayer(failed, temp);
                return true;
            });
            next.prepareAsync();
        } catch (Exception e) {
            if (player == next) {
                player = null;
                playingFile = null;
                playingUrl = "";
            }
            release(next);
            deleteTemp(temp);
            Log.w(TAG, "语音播放失败", e);
        }
    }

    private void stopPlayer(MediaPlayer target, File file) {
        release(target);
        if (player == target) {
            player = null;
            playingFile = null;
            playingUrl = "";
        }
        ticker.removeCallbacks(progressTick);
        deleteTemp(file);
    }

    private void stopAudio() {
        audioSeq++;
        stopAudioInternal();
    }

    private void stopAudioInternal() {
        MediaPlayer current = player;
        player = null;
        ticker.removeCallbacks(progressTick);
        if (current != null) {
            try {
                current.stop();
            } catch (RuntimeException ignored) {
                // 未开始播放
            }
            release(current);
        }
        playingUrl = "";
        File file = playingFile;
        playingFile = null;
        deleteTemp(file);
    }

    private static void release(MediaPlayer target) {
        try {
            target.release();
        } catch (RuntimeException ignored) {
            // 已释放
        }
    }

    private static void deleteTemp(File file) {
        if (file == null) return;
        //noinspection ResultOfMethodCallIgnored
        file.delete();
    }

    private File writeBase64(String encoded) throws IOException {
        byte[] bytes = android.util.Base64.decode(encoded, android.util.Base64.DEFAULT);
        File file = File.createTempFile("tts-", ".wav", getCacheDir());
        try (FileOutputStream out = new FileOutputStream(file)) {
            out.write(bytes);
        }
        return file;
    }

    @Override
    public void onImage(String url, String label) {
        Dialog dialog = new Dialog(this, android.R.style.Theme_Black_NoTitleBar_Fullscreen);
        FrameLayout container = new FrameLayout(this);
        container.setBackgroundColor(0xEE000000);
        ImageView image = new ImageView(this);
        image.setScaleType(ImageView.ScaleType.FIT_CENTER);
        container.addView(image, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));
        MediaLoader.loadAsync(url, getResources().getDisplayMetrics().widthPixels,
                (drawable, imageWidth, imageHeight) -> runOnUiThread(() -> {
                    if (drawable != null) {
                        image.setImageDrawable(drawable);
                        MediaLoader.startIfAnimated(drawable);
                    }
                }));
        container.setOnClickListener(v -> dialog.dismiss());
        dialog.setContentView(container);
        dialog.show();
    }

    @Override
    public void onVideo(String url) {
        if (url == null || url.isEmpty()) return;
        io.execute(() -> {
            File cached = MediaCache.touch(this, url);
            if (cached != null) {
                String local = cached.getAbsolutePath();
                runOnUiThread(() -> showVideo(local));
                return;
            }
            // 先直连开播，后台补缓存；视频体积大，等下载完再播不可接受
            String stream = gateway.url(url);
            if (stream == null) return;
            MediaCache.prefetch(this, gateway, url);
            runOnUiThread(() -> showVideo(stream));
        });
    }

    private void showVideo(String target) {
        Dialog dialog = new Dialog(this, android.R.style.Theme_Black_NoTitleBar_Fullscreen);
        FrameLayout container = new FrameLayout(this);
        container.setBackgroundColor(Color.BLACK);
        VideoView video = new VideoView(this);
        MediaController controller = new MediaController(this);
        controller.setAnchorView(video);
        video.setMediaController(controller);
        video.setVideoPath(target);
        video.setOnCompletionListener(mediaPlayer -> dialog.dismiss());
        container.addView(video, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));
        container.setOnClickListener(v -> dialog.dismiss());
        dialog.setContentView(container);
        dialog.show();
        video.start();
    }

    @Override
    public void onAudio(String audio) {
        playAudio(audio);
    }

    /** 歌词行点击：正在唱这首歌时直接跳转，否则从头开播并落到该行。 */
    @Override
    public void onSeekAudio(String audio, double seconds) {
        if (audio == null || audio.isEmpty()) return;
        MediaPlayer current = player;
        if (audio.equals(playingUrl) && current != null) {
            try {
                current.seekTo((int) Math.round(Math.max(0, seconds) * 1000));
                if (adapter != null) adapter.updatePlayback(audio, seconds);
                return;
            } catch (RuntimeException ignored) {
                // seek 失败时退回重新开播
            }
        }
        playAudio(audio, seconds);
    }

    /** 音乐 MV 等后端网页：交给 WebView 查看页渲染。 */
    @Override
    public void onHtml(String url, String title) {
        try {
            HtmlViewerActivity.open(this, url, title);
        } catch (RuntimeException e) {
            Toast.makeText(this, "无法打开页面：" + Io.describe(e), Toast.LENGTH_SHORT).show();
        }
    }

    /** 哔哩哔哩视频卡片等外部站点：交给系统默认浏览器打开。 */
    @Override
    public void onExternal(String url) {
        if (url == null || url.isEmpty()) return;
        try {
            startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse(url)));
        } catch (RuntimeException e) {
            Toast.makeText(this, "没有可打开该链接的应用：" + Io.describe(e), Toast.LENGTH_SHORT).show();
        }
    }

    /**
     * 聊天记录里的文件引用。
     *
     * 「已收录」通知带的是资源句柄，先按句柄解析出文件路径；
     * 只有 HTML 文档才用查看页打开，其它类型保持原有「不可点开」的体验。
     */
    @Override
    public void onFile(String ref, String label) {
        if (ref == null || ref.isEmpty()) return;
        if (isHtmlDoc(ref)) {
            onHtml(ref, label);
            return;
        }
        if (!ref.startsWith("@")) {
            Toast.makeText(this, "该附件暂不支持在应用内打开", Toast.LENGTH_SHORT).show();
            return;
        }
        io.execute(() -> {
            String path;
            try {
                path = resolveResourcePath(ref);
            } catch (Exception e) {
                Log.w(TAG, "资源句柄解析失败: " + ref, e);
                runOnUiThread(() -> Toast.makeText(ChatActivity.this,
                        "资源解析失败：" + Io.describe(e), Toast.LENGTH_SHORT).show());
                return;
            }
            runOnUiThread(() -> {
                if (isHtmlDoc(path)) {
                    onHtml(path, label);
                } else {
                    Toast.makeText(ChatActivity.this, "该附件暂不支持在应用内打开",
                            Toast.LENGTH_SHORT).show();
                }
            });
        });
    }

    /**
     * 按句柄取回资源路径。
     *
     * 复用后端已有的 /file/resource/resolve 端点，只读资料条目里的 blob_path
     * （相对 local_data），不下载正文。
     */
    private String resolveResourcePath(String handle) throws IOException, JSONException {
        String query = java.net.URLEncoder.encode(handle, "UTF-8");
        JSONObject response = new JSONObject(
                gateway.getString("/file/resource/resolve?handle=" + query));
        JSONObject resource = response.optJSONObject("resource");
        return resource == null ? "" : resource.optString("blob_path", "");
    }

    /** 引用是否指向 HTML 文档（忽略查询串与锚点）。 */
    private static boolean isHtmlDoc(String ref) {
        if (ref == null) return false;
        String value = ref.trim().toLowerCase(Locale.ROOT);
        int cut = value.indexOf('?');
        if (cut >= 0) value = value.substring(0, cut);
        cut = value.indexOf('#');
        if (cut >= 0) value = value.substring(0, cut);
        return value.endsWith(".html") || value.endsWith(".htm");
    }

    // ==== 小工具 ====

    /** 左上角进入设置：只在这里进入设置页，不触发悬浮窗。 */
    private void openSettings() {
        hideKeyboard();
        try {
            Intent intent = new Intent(this, MainActivity.class);
            intent.putExtra(MainActivity.EXTRA_SHOW_SETTINGS, true);
            // 标记来源：设置页的返回键回到对话，而不是退回悬浮窗或退出应用
            intent.putExtra(MainActivity.EXTRA_FROM_CHAT, true);
            intent.addFlags(Intent.FLAG_ACTIVITY_REORDER_TO_FRONT);
            startActivity(intent);
            // 次级页面从右侧推入；返回时反向退出
            overridePendingTransition(R.anim.page_push_in, R.anim.page_push_out);
        } catch (RuntimeException e) {
            Toast.makeText(this, "无法打开设置", Toast.LENGTH_SHORT).show();
        }
    }

    /** 返回键 / 收起：从全屏对话收回悬浮人物，而不是直接退出应用。 */
    @Override
    public void onBackPressed() {
        returnToFloating();
    }

    private void returnToFloating() {
        hideKeyboard();
        stopAudio();
        try {
            Intent intent = new Intent(this, MainActivity.class);
            intent.putExtra(MainActivity.EXTRA_ENTER_FLOATING, true);
            intent.addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP
                    | Intent.FLAG_ACTIVITY_REORDER_TO_FRONT
                    | Intent.FLAG_ACTIVITY_SINGLE_TOP);
            startActivity(intent);
            // 全屏容器收回，视觉上是“人物把房间收起”
            overridePendingTransition(R.anim.shell_collapse_in, R.anim.shell_collapse_out);
        } catch (RuntimeException e) {
            Toast.makeText(this, "无法回到悬浮人物", Toast.LENGTH_SHORT).show();
        }
        finish();
    }

    /** 手动刷新：强制拉一次增量，跳过节流。 */
    private void manualRefresh() {
        refreshIncremental(true);
        Toast.makeText(this, "正在刷新聊天记录…", Toast.LENGTH_SHORT).show();
    }

    private void requestFloating() {
        try {
            stopAudio();
            // 设置页自带的白色加载页覆盖在设置界面之上，不会闪出设置内容
            Intent intent = new Intent(this, MainActivity.class);
            intent.putExtra(MainActivity.EXTRA_ENTER_FLOATING, true);
            intent.addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP
                    | Intent.FLAG_ACTIVITY_REORDER_TO_FRONT);
            startActivity(intent);
            overridePendingTransition(R.anim.shell_collapse_in, R.anim.shell_collapse_out);
        } catch (RuntimeException e) {
            Toast.makeText(this, "无法进入悬浮窗", Toast.LENGTH_SHORT).show();
        }
    }

    private void hideKeyboard() {
        InputMethodManager manager =
                (InputMethodManager) getSystemService(Context.INPUT_METHOD_SERVICE);
        if (manager != null) manager.hideSoftInputFromWindow(input.getWindowToken(), 0);
    }

    /** 本地图片缩略图：只按预览尺寸采样，避免把整张原图读进内存。 */
    private static Bitmap decodeThumbnail(File file) {
        BitmapFactory.Options bounds = new BitmapFactory.Options();
        bounds.inJustDecodeBounds = true;
        BitmapFactory.decodeFile(file.getAbsolutePath(), bounds);
        BitmapFactory.Options options = new BitmapFactory.Options();
        int sample = 1;
        while (bounds.outWidth / (sample * 2) >= 320) sample *= 2;
        options.inSampleSize = sample;
        return BitmapFactory.decodeFile(file.getAbsolutePath(), options);
    }

    private static String extensionOf(String name) {
        int dot = name.lastIndexOf('.');
        return dot >= 0 && dot < name.length() - 1
                ? name.substring(dot + 1).toLowerCase(Locale.ROOT) : "";
    }

    private static String mimeOf(String name) {
        String ext = extensionOf(name);
        switch (ext) {
            case "jpg":
            case "jpeg":
                return "image/jpeg";
            case "png":
                return "image/png";
            case "gif":
                return "image/gif";
            case "webp":
                return "image/webp";
            case "mp4":
                return "video/mp4";
            case "mov":
                return "video/quicktime";
            case "mp3":
                return "audio/mpeg";
            case "wav":
                return "audio/wav";
            case "md":
                return "text/markdown";
            case "txt":
                return "text/plain";
            case "json":
                return "application/json";
            case "pdf":
                return "application/pdf";
            default:
                return "application/octet-stream";
        }
    }

    /** 真实 MIME 对应的存储扩展名；未知类型返回 null，保留原扩展名。 */
    private static String extensionForMime(String mime) {
        switch (mime) {
            case "image/gif":
                return "gif";
            case "image/apng":
                return "apng";
            case "image/png":
                return "png";
            case "image/jpeg":
                return "jpg";
            case "image/webp":
                return "webp";
            case "image/bmp":
                return "bmp";
            default:
                return null;
        }
    }

    private static final class PendingAttachment {
        final File file;
        final String name;
        final String mime;
        final long size;
        final String kind;
        final boolean animated;
        Bitmap thumbnail;

        PendingAttachment(File file, String name, String mime, long size,
                          String kind, Bitmap thumbnail, boolean animated) {
            this.file = file;
            this.name = name;
            this.mime = mime;
            this.size = size;
            this.kind = kind;
            this.thumbnail = thumbnail;
            this.animated = animated;
        }
    }

    private static final class Uploaded {
        String url = "";
        String name = "";
        String family = "file";
        long size;
        JSONObject envelope;
    }
}
