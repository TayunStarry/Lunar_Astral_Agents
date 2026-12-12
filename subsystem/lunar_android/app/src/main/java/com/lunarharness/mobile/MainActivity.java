package com.lunarharness.mobile;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.Color;
import android.media.projection.MediaProjectionManager;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.provider.Settings;
import android.text.InputType;
import android.util.Log;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.MotionEvent;
import android.view.View;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.HorizontalScrollView;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.ScrollView;
import android.widget.Switch;
import android.widget.TextView;
import android.widget.Toast;

import java.io.IOException;
import java.io.InputStream;

/**
 * 星月智能 Android 主界面。
 *
 * 原生只保留设置与悬浮人物，聊天界面交给 Web：
 * - 启动默认直接进入悬浮窗（人物渲染只由悬浮窗负责）；
 * - 主页面是原生参数设置页，视觉与聊天页共用 QQNT 令牌与本地壁纸；
 * - 聊天窗口是独立的 WebView 宿主（{@link WebUiActivity}），加载后端内嵌的 /android/。
 */
public final class MainActivity extends Activity {

    /** 聊天页「悬浮」入口：回到本页并直接进入悬浮窗。 */
    static final String EXTRA_ENTER_FLOATING = "enter_floating";
    /** 聊天页齿轮入口：只显示设置页，不自动拉起悬浮窗。 */
    static final String EXTRA_SHOW_SETTINGS = "show_settings";

    private static final String TAG = "LunarMobile";
    private static final int REQUEST_AUDIO_PERMISSION = 1002;
    private static final int REQUEST_QR_SCAN = 1003;
    private static final int REQUEST_SCREEN_CAPTURE = 1005;
    private static final int REQUEST_SETTINGS_CAMERA = 1007;
    private static final int REQUEST_NOTIFICATIONS = 1008;
    private static final int REQUEST_AVATAR = 1009;
    private static final int REQUEST_WALLPAPER = 1010;

    /** 目录页（抽屉）里的页面标识。 */
    static final String PAGE_HOME = "home";
    static final String PAGE_IDENTITY = "identity";
    static final String PAGE_CONNECTION = "connection";
    static final String PAGE_SYSTEM = "system";
    static final String PAGE_FLOATING = "floating";
    static final String PAGE_APPEARANCE = "appearance";
    static final String PAGE_CACHE = "cache";
    static final String PAGE_GUIDE = "guide";

    private FrameLayout root;
    private ImageView wallpaper;
    private LocalGateway gateway;
    /** 壳层：固定顶栏 + 单页内容区；一页一个 ScrollView，切换只换内容不重建 Activity。 */
    private FrameLayout pageHost;
    private final java.util.Map<String, View> pages = new java.util.LinkedHashMap<>();
    private final java.util.Map<String, String[]> pageMeta = new java.util.LinkedHashMap<>();
    private final java.util.Map<String, TextView> drawerItems = new java.util.LinkedHashMap<>();
    private TextView pageTitle;
    private TextView pageSubtitle;
    private ImageView headerAction;
    private View drawerScrim;
    private LinearLayout drawer;
    private boolean drawerOpen;
    private String currentPage = PAGE_HOME;
    private int drawerWidth;
    private float touchDownX;
    private float touchDownY;
    private boolean edgeTracking;

    private TextView homeName;
    private TextView homeConnectionHint;
    private TextView homePermissionHint;
    private TextView homeCacheHint;
    private TextView drawerName;
    private TextView drawerStatus;
    private ImageView drawerAvatar;

    /** 从聊天页进入：返回键 / 完成回到对话，而不是直接退出应用。 */
    private boolean fromChat;
    private TextView cacheUsage;
    private ProgressBar cacheBar;
    private TextView cacheBreakdown;

    private EditText nameInput;
    private ImageView avatarView;
    private ImageView heroAvatar;
    private TextView identityStatus;
    private EditText backendInput;
    private EditText relayInput;
    private EditText relayKeyInput;
    private TextView connectionStatus;
    private TextView micStatus;
    private TextView overlayStatus;
    private TextView cameraStatus;
    private TextView notificationStatus;
    private LinearLayout backgroundRow;

    private FloatingVoiceWindow floatingWindow;
    private FloatingSession session;
    private boolean floatingMode;
    /** 仅悬浮宿主：不构建任何原生设置/页面视图。 */
    private boolean headless;
    /** 进入悬浮窗时的白色加载页（白底 + 应用图标），盖住设置页避免闪烁。 */
    private FrameLayout floatingSplash;
    /** 等待用户授予悬浮窗权限后自动进入悬浮模式。 */
    private boolean pendingFloatingRequest;
    /** 刚进入悬浮窗、尚未真正退到后台：避免 onResume 立刻把悬浮模式关掉。 */
    private boolean floatingLaunchPending;
    /** 等待麦克风授权后开始原生语音通话。 */
    private boolean pendingVoiceStart;
    /** 屏幕截图授权期间临时阻止 onResume 退出悬浮模式。 */
    private boolean suppressFloatingExit;
    private int projectionResultCode;
    private Intent projectionData;

    /** 从聊天页进入设置页的标记：返回时回到对话。 */
    static final String EXTRA_FROM_CHAT = "from_chat";

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        CrashLog.install(this);
        LunarTheme.applyStatusBar(getWindow(), this);

        Intent intent = getIntent();
        boolean showSettings = intent != null
                && intent.getBooleanExtra(EXTRA_SHOW_SETTINGS, false);
        fromChat = intent != null && intent.getBooleanExtra(EXTRA_FROM_CHAT, false);
        if (intent != null) intent.removeExtra(EXTRA_SHOW_SETTINGS);
        if (intent != null) intent.removeExtra(EXTRA_FROM_CHAT);

        boolean enterFloating = intent != null && intent.getBooleanExtra(EXTRA_ENTER_FLOATING, false);
        if (enterFloating) intent.removeExtra(EXTRA_ENTER_FLOATING);

        // 正常启动直接交给 Web，不要在原生壳里做初始化和页面构建
        if (!enterFloating) {
            headless = true;
            startActivity(new Intent(this, WebUiActivity.class));
            finish();
            if (showSettings) return;
            return;
        }

        gateway = LocalGateway.ensure(this);
        MediaCache.init(this);
        // 启动时按当前上限收敛一次：用户可能刚在系统设置里换过存储或改过上限
        new Thread(() -> MediaCache.trim(this), "lunar-cache-trim").start();
        RemoteBridge.get().refresh(this);

        buildHeadlessHost();
        showFloatingSplash();
        root.post(this::startFloating);
    }

    /** 无原生界面的悬浮宿主：只保留壁纸层、加载页与悬浮窗所需上下文。 */
    private void buildHeadlessHost() {
        headless = true;
        root = new FrameLayout(this);
        root.setBackgroundColor(LunarTheme.appBg(this));
        setContentView(root);
        buildFloatingSplash();
    }

    private boolean isConfigured() {
        return !BackendConfig.get(this).isEmpty() || BackendConfig.remoteEnabled(this);
    }

    // ==== 界面 ====

    private void buildUi() {
        root = new FrameLayout(this);
        root.setBackgroundColor(LunarTheme.appBg(this));
        setContentView(root);

        // 背景图贯穿全部页面：壁纸 + 蒙层常驻，页面与抽屉都叠在它上面
        wallpaper = new ImageView(this);
        wallpaper.setScaleType(ImageView.ScaleType.CENTER_CROP);
        root.addView(wallpaper, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));

        View scrim = new View(this);
        scrim.setBackground(LunarTheme.scrimDrawable(this));
        root.addView(scrim, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));

        LinearLayout shell = new LinearLayout(this);
        shell.setOrientation(LinearLayout.VERTICAL);
        root.addView(shell, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));

        shell.addView(buildHeader());
        pageHost = new FrameLayout(this);
        shell.addView(pageHost, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f));

        buildPages();
        buildDrawer();

        applyWallpaper();
        refreshIdentity();
        refreshConnection();
        refreshPermissions();
        refreshCacheSummary();
        refreshHome();
        buildFloatingSplash();
        showPage(PAGE_HOME, false);
    }

    // ==== 壳层：顶栏 / 目录 / 页面 ====

    private View buildHeader() {
        LinearLayout wrap = new LinearLayout(this);
        wrap.setOrientation(LinearLayout.VERTICAL);
        wrap.setBackgroundColor(LunarTheme.glassStrong(this));

        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setPadding(LunarTheme.dp(this, 8), LunarTheme.dp(this, 6),
                LunarTheme.dp(this, 10), LunarTheme.dp(this, 6));

        ImageView menu = new ImageView(this);
        menu.setImageDrawable(Icons.get(this, Icons.Kind.MENU, LunarTheme.text1(this)));
        menu.setBackground(LunarTheme.round(this, LunarTheme.fieldBg(this), 999));
        menu.setPadding(LunarTheme.dp(this, 10), LunarTheme.dp(this, 10),
                LunarTheme.dp(this, 10), LunarTheme.dp(this, 10));
        menu.setContentDescription("打开目录");
        menu.setOnClickListener(v -> toggleDrawer());
        int button = LunarTheme.dp(this, 40);
        row.addView(menu, new LinearLayout.LayoutParams(button, button));

        LinearLayout titles = new LinearLayout(this);
        titles.setOrientation(LinearLayout.VERTICAL);
        LinearLayout.LayoutParams titleParams = new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        titleParams.leftMargin = LunarTheme.dp(this, 12);
        row.addView(titles, titleParams);

        pageTitle = new TextView(this);
        pageTitle.setTextSize(TypedValue.COMPLEX_UNIT_SP, 20);
        pageTitle.setTextColor(LunarTheme.text1(this));
        pageTitle.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        titles.addView(pageTitle);

        pageSubtitle = new TextView(this);
        pageSubtitle.setTextSize(TypedValue.COMPLEX_UNIT_SP, 11);
        pageSubtitle.setTextColor(LunarTheme.text3(this));
        LinearLayout.LayoutParams subParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        subParams.topMargin = LunarTheme.dp(this, 1);
        titles.addView(pageSubtitle, subParams);

        headerAction = new ImageView(this);
        headerAction.setBackground(LunarTheme.round(this, LunarTheme.fieldBg(this), 999));
        headerAction.setPadding(LunarTheme.dp(this, 10), LunarTheme.dp(this, 10),
                LunarTheme.dp(this, 10), LunarTheme.dp(this, 10));
        headerAction.setVisibility(View.INVISIBLE);
        row.addView(headerAction, new LinearLayout.LayoutParams(button, button));

        wrap.addView(row);
        View hairline = new View(this);
        hairline.setBackgroundColor(LunarTheme.line(this));
        wrap.addView(hairline, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, Math.max(1, LunarTheme.dp(this, 0.7f))));
        return wrap;
    }

    private void buildPages() {
        addPage(PAGE_HOME, "概览", "星月智能 · 人物在悬浮窗", buildHomePage());
        addPage(PAGE_IDENTITY, "身份", "称呼、头像与聊天入口", buildIdentityCard());
        addPage(PAGE_CONNECTION, "连接", "局域网地址与远程桥接", buildConnectionCard());
        addPage(PAGE_SYSTEM, "权限", "麦克风、悬浮窗、相机与通知", buildSystemCard());
        addPage(PAGE_FLOATING, "悬浮窗", "人物在桌面上的呈现方式", buildFloatingCard());
        addPage(PAGE_APPEARANCE, "外观", "壁纸与背景", buildAppearanceCard());
        addPage(PAGE_CACHE, "缓存", "媒体占用、导出与清理", buildCacheCard());
        addPage(PAGE_GUIDE, "指引", "第一次使用先看这里", buildGuideCard());
    }

    /** 一页一个可滚动容器：切换页面只换 pageHost 的子视图，不重建 Activity。 */
    private void addPage(String key, String title, String subtitle, View body) {
        ScrollView page = new ScrollView(this);
        page.setFillViewport(true);
        page.setClipToPadding(false);
        page.setVerticalScrollBarEnabled(false);
        page.setOverScrollMode(View.OVER_SCROLL_NEVER);

        LinearLayout column = new LinearLayout(this);
        column.setOrientation(LinearLayout.VERTICAL);
        column.setPadding(LunarTheme.dp(this, 16), LunarTheme.dp(this, 12),
                LunarTheme.dp(this, 16), LunarTheme.dp(this, 28));
        page.addView(column, new ScrollView.LayoutParams(
                ScrollView.LayoutParams.MATCH_PARENT, ScrollView.LayoutParams.WRAP_CONTENT));
        column.addView(body, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT));

        pages.put(key, page);
        pageMeta.put(key, new String[]{title, subtitle});
    }

    private void showPage(String key, boolean animate) {
        View page = pages.get(key);
        if (page == null) return;
        currentPage = key;
        pageHost.removeAllViews();
        pageHost.addView(page, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));
        String[] meta = pageMeta.get(key);
        if (meta != null) {
            pageTitle.setText(meta[0]);
            pageSubtitle.setText(meta[1]);
        }
        updateHeaderAction(key);
        applyDrawerSelection();
        if (animate) {
            page.setAlpha(0f);
            page.setTranslationY(LunarTheme.dp(this, 10));
            page.animate().alpha(1f).translationY(0f).setDuration(190)
                    .setInterpolator(new android.view.animation.DecelerateInterpolator()).start();
        }
    }

    /** 顶栏右侧动作：概览给「打开对话」，其余页面留空，避免为凑动作而加图标。 */
    private void updateHeaderAction(String key) {
        headerAction.animate().cancel();
        if (PAGE_HOME.equals(key)) {
            headerAction.setImageDrawable(Icons.get(this, Icons.Kind.CHAT, LunarTheme.text1(this)));
            headerAction.setContentDescription("打开对话");
            headerAction.setOnClickListener(v -> openChatWindow());
            headerAction.setVisibility(View.VISIBLE);
            headerAction.setAlpha(0f);
            headerAction.animate().alpha(1f).setDuration(160).start();
        } else {
            headerAction.setVisibility(View.INVISIBLE);
            headerAction.setOnClickListener(null);
        }
    }

    // ==== 目录（抽屉） ====

    private void buildDrawer() {
        drawerScrim = new View(this);
        drawerScrim.setBackgroundColor(0x59000000);
        drawerScrim.setVisibility(View.GONE);
        drawerScrim.setOnClickListener(v -> closeDrawer());
        root.addView(drawerScrim, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));

        drawer = new LinearLayout(this);
        drawer.setOrientation(LinearLayout.VERTICAL);
        drawer.setBackgroundColor(LunarTheme.glassStrong(this));
        drawerWidth = Math.min(LunarTheme.dp(this, 300),
                Math.round(getResources().getDisplayMetrics().widthPixels * 0.82f));
        drawer.setPadding(LunarTheme.dp(this, 18), LunarTheme.dp(this, 22),
                LunarTheme.dp(this, 18), LunarTheme.dp(this, 18));
        drawer.setTranslationX(-drawerWidth);

        LinearLayout head = new LinearLayout(this);
        head.setOrientation(LinearLayout.HORIZONTAL);
        head.setGravity(Gravity.CENTER_VERTICAL);

        drawerAvatar = new ImageView(this);
        int avatarSize = LunarTheme.dp(this, 48);
        drawerAvatar.setImageBitmap(LunarTheme.circle(
                LunarTheme.memberAvatar(this, false), avatarSize));
        head.addView(drawerAvatar, new LinearLayout.LayoutParams(avatarSize, avatarSize));

        LinearLayout who = new LinearLayout(this);
        who.setOrientation(LinearLayout.VERTICAL);
        LinearLayout.LayoutParams whoParams = new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        whoParams.leftMargin = LunarTheme.dp(this, 12);
        head.addView(who, whoParams);

        drawerName = new TextView(this);
        drawerName.setTextSize(TypedValue.COMPLEX_UNIT_SP, 16);
        drawerName.setTextColor(LunarTheme.text1(this));
        drawerName.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        who.addView(drawerName);

        drawerStatus = new TextView(this);
        drawerStatus.setTextSize(TypedValue.COMPLEX_UNIT_SP, 11);
        drawerStatus.setTextColor(LunarTheme.text3(this));
        LinearLayout.LayoutParams statusParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        statusParams.topMargin = LunarTheme.dp(this, 2);
        who.addView(drawerStatus, statusParams);

        drawer.addView(head);
        drawer.addView(drawerDivider());

        addDrawerItem(PAGE_HOME, "概览");
        addDrawerItem(PAGE_IDENTITY, "身份");
        addDrawerItem(PAGE_CONNECTION, "连接");
        addDrawerItem(PAGE_SYSTEM, "权限");
        addDrawerItem(PAGE_FLOATING, "悬浮窗");
        addDrawerItem(PAGE_APPEARANCE, "外观");
        addDrawerItem(PAGE_CACHE, "缓存");
        addDrawerItem(PAGE_GUIDE, "指引");

        View spacer = new View(this);
        drawer.addView(spacer, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f));

        TextView version = new TextView(this);
        version.setText("星月智能 " + LunarTheme.versionLabel(this));
        version.setTextSize(TypedValue.COMPLEX_UNIT_SP, 10);
        version.setTextColor(LunarTheme.text3(this));
        version.setPadding(LunarTheme.dp(this, 6), LunarTheme.dp(this, 8), 0, 0);
        drawer.addView(version);

        root.addView(drawer, new FrameLayout.LayoutParams(
                drawerWidth, FrameLayout.LayoutParams.MATCH_PARENT, Gravity.START));
    }

    private void addDrawerItem(String key, String label) {
        TextView item = new TextView(this);
        item.setText(label);
        item.setTextSize(TypedValue.COMPLEX_UNIT_SP, 15);
        item.setPadding(LunarTheme.dp(this, 14), LunarTheme.dp(this, 11),
                LunarTheme.dp(this, 14), LunarTheme.dp(this, 11));
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        params.topMargin = LunarTheme.dp(this, 2);
        item.setOnClickListener(v -> {
            showPage(key, true);
            closeDrawer();
        });
        drawerItems.put(key, item);
        drawer.addView(item, params);
    }

    private View drawerDivider() {
        View line = new View(this);
        line.setBackgroundColor(LunarTheme.line(this));
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, Math.max(1, LunarTheme.dp(this, 0.7f)));
        params.topMargin = LunarTheme.dp(this, 16);
        params.bottomMargin = LunarTheme.dp(this, 8);
        line.setLayoutParams(params);
        return line;
    }

    private void applyDrawerSelection() {
        for (java.util.Map.Entry<String, TextView> entry : drawerItems.entrySet()) {
            boolean selected = entry.getKey().equals(currentPage);
            TextView item = entry.getValue();
            item.setTextColor(selected ? LunarTheme.accent(this) : LunarTheme.text1(this));
            item.setTypeface(android.graphics.Typeface.DEFAULT,
                    selected ? android.graphics.Typeface.BOLD : android.graphics.Typeface.NORMAL);
            item.setBackground(selected
                    ? LunarTheme.accentSoftPill(this)
                    : null);
        }
    }

    private void toggleDrawer() {
        if (drawerOpen) closeDrawer();
        else openDrawer();
    }

    private void openDrawer() {
        if (drawerOpen || drawer == null) return;
        drawerOpen = true;
        drawerScrim.setVisibility(View.VISIBLE);
        drawerScrim.setAlpha(0f);
        drawerScrim.animate().alpha(1f).setDuration(200).start();
        drawer.animate().translationX(0f).setDuration(240)
                .setInterpolator(new android.view.animation.DecelerateInterpolator()).start();
    }

    private void closeDrawer() {
        if (!drawerOpen || drawer == null) return;
        drawerOpen = false;
        drawerScrim.animate().alpha(0f).setDuration(180)
                .withEndAction(() -> drawerScrim.setVisibility(View.GONE)).start();
        drawer.animate().translationX(-drawerWidth).setDuration(220)
                .setInterpolator(new android.view.animation.DecelerateInterpolator()).start();
    }

    /**
     * 左缘内滑打开目录：只认屏幕最左侧 26dp 的横向滑动，
     * 不与列表的纵向滚动、页面级返回手势抢事件。
     */
    @Override
    public boolean dispatchTouchEvent(MotionEvent event) {
        switch (event.getActionMasked()) {
            case MotionEvent.ACTION_DOWN:
                touchDownX = event.getRawX();
                touchDownY = event.getRawY();
                edgeTracking = !drawerOpen && touchDownX <= LunarTheme.dp(this, 26);
                break;
            case MotionEvent.ACTION_MOVE:
                if (edgeTracking) {
                    float dx = event.getRawX() - touchDownX;
                    float dy = Math.abs(event.getRawY() - touchDownY);
                    if (dx > LunarTheme.dp(this, 22) && dx > dy) {
                        edgeTracking = false;
                        openDrawer();
                    }
                }
                break;
            case MotionEvent.ACTION_UP:
            case MotionEvent.ACTION_CANCEL:
                edgeTracking = false;
                break;
            default:
                break;
        }
        return super.dispatchTouchEvent(event);
    }

    // ==== 概览页 ====

    private View buildHomePage() {
        LinearLayout column = new LinearLayout(this);
        column.setOrientation(LinearLayout.VERTICAL);

        LinearLayout hero = card("");

        LinearLayout profile = new LinearLayout(this);
        profile.setOrientation(LinearLayout.HORIZONTAL);
        profile.setGravity(Gravity.CENTER_VERTICAL);
        hero.addView(profile);

        heroAvatar = new ImageView(this);
        int avatarSize = LunarTheme.dp(this, 64);
        heroAvatar.setImageBitmap(LunarTheme.circle(
                LunarTheme.memberAvatar(this, false), avatarSize));
        profile.addView(heroAvatar, new LinearLayout.LayoutParams(avatarSize, avatarSize));

        LinearLayout who = new LinearLayout(this);
        who.setOrientation(LinearLayout.VERTICAL);
        LinearLayout.LayoutParams whoParams = new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        whoParams.leftMargin = LunarTheme.dp(this, 14);
        profile.addView(who, whoParams);

        homeName = new TextView(this);
        homeName.setTextSize(TypedValue.COMPLEX_UNIT_SP, 19);
        homeName.setTextColor(LunarTheme.text1(this));
        homeName.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        who.addView(homeName);

        TextView state = new TextView(this);
        state.setText("人物在悬浮窗等你，点一下就能说话");
        state.setTextSize(TypedValue.COMPLEX_UNIT_SP, 11.5f);
        state.setTextColor(LunarTheme.text3(this));
        LinearLayout.LayoutParams stateParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        stateParams.topMargin = LunarTheme.dp(this, 4);
        who.addView(state, stateParams);

        hero.addView(divider());

        LinearLayout actions = new LinearLayout(this);
        actions.setOrientation(LinearLayout.HORIZONTAL);
        TextView enterFloat = pill("进入悬浮窗", true);
        enterFloat.setLayoutParams(new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f));
        enterFloat.setOnClickListener(v -> startFloating());
        actions.addView(enterFloat);
        TextView openChat = pill("打开对话", false);
        LinearLayout.LayoutParams chatParams = new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        chatParams.leftMargin = LunarTheme.dp(this, 8);
        openChat.setLayoutParams(chatParams);
        openChat.setOnClickListener(v -> openChatWindow());
        actions.addView(openChat);
        hero.addView(actions);

        column.addView(hero, cardParams());

        LinearLayout overview = card("概览");
        homeConnectionHint = body("");
        overview.addView(overviewRow("连接", homeConnectionHint, PAGE_CONNECTION));
        overview.addView(divider());
        homePermissionHint = body("");
        overview.addView(overviewRow("权限", homePermissionHint, PAGE_SYSTEM));
        overview.addView(divider());
        homeCacheHint = body("");
        overview.addView(overviewRow("缓存", homeCacheHint, PAGE_CACHE));
        overview.addView(divider());
        TextView version = body(LunarTheme.versionLabel(this));
        overview.addView(overviewRow("版本", version, PAGE_GUIDE));
        column.addView(overview, cardParams());

        column.addView(buildFooter());
        return column;
    }

    private View overviewRow(String title, TextView hint, String target) {
        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setMinimumHeight(LunarTheme.dp(this, 52));
        row.setOnClickListener(v -> showPage(target, true));

        LinearLayout text = new LinearLayout(this);
        text.setOrientation(LinearLayout.VERTICAL);
        row.addView(text, new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f));

        TextView name = new TextView(this);
        name.setText(title);
        name.setTextSize(TypedValue.COMPLEX_UNIT_SP, 15);
        name.setTextColor(LunarTheme.text1(this));
        text.addView(name);

        LinearLayout.LayoutParams hintParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        hintParams.topMargin = LunarTheme.dp(this, 2);
        text.addView(hint, hintParams);

        ImageView chevron = new ImageView(this);
        chevron.setImageDrawable(Icons.get(this, Icons.Kind.CHEVRON, LunarTheme.text3(this)));
        int size = LunarTheme.dp(this, 18);
        row.addView(chevron, new LinearLayout.LayoutParams(size, size));
        return row;
    }

    /** 概览页的实时摘要：称呼、连接、权限、缓存，数据都来自各自页面的同一份状态。 */
    private void refreshHome() {
        if (homeName != null) {
            int hour = java.util.Calendar.getInstance().get(java.util.Calendar.HOUR_OF_DAY);
            String greeting = hour < 6 ? "夜深了" : hour < 11 ? "早上好"
                    : hour < 14 ? "中午好" : hour < 18 ? "下午好" : "晚上好";
            String name = UserConfig.getUserName(this);
            homeName.setText((name.isEmpty() ? "你好" : name) + "，" + greeting);
        }
        if (homeConnectionHint != null && connectionStatus != null) {
            homeConnectionHint.setText(connectionStatus.getText());
        }
        if (homePermissionHint != null) {
            int granted = 0;
            if (checkSelfPermission(Manifest.permission.RECORD_AUDIO)
                    == PackageManager.PERMISSION_GRANTED) granted++;
            if (Settings.canDrawOverlays(this)) granted++;
            if (checkSelfPermission(Manifest.permission.CAMERA)
                    == PackageManager.PERMISSION_GRANTED) granted++;
            if (checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS)
                    == PackageManager.PERMISSION_GRANTED) granted++;
            homePermissionHint.setText(granted + " / 4 已授权");
        }
        if (homeCacheHint != null) {
            MediaCache.Stats stats = MediaCache.stats(this);
            homeCacheHint.setText(MediaCache.formatBytes(stats.total) + " · " + stats.count + " 项");
        }
        if (drawerStatus != null && connectionStatus != null) {
            drawerStatus.setText(connectionStatus.getText());
        }
    }

    private LinearLayout.LayoutParams cardParams() {
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        params.bottomMargin = LunarTheme.dp(this, 12);
        return params;
    }

    // ==== 设置页导航 ====

    /**
     * 离开设置：从对话进来的回对话；其余情况把人物叫回前台。
     * 这样「人物 → 对话 → 设置」是一条可逆的路径，返回键不再直接退出应用。
     */
    private void closeSettings() {
        if (floatingMode || floatingWindow != null) {
            exitFloatingMode(true);
            return;
        }
        if (fromChat) {
            Intent intent = new Intent(this, WebUiActivity.class);
            // 复用已存在的对话页：保留滚动位置与输入内容，不重建整页
            intent.addFlags(Intent.FLAG_ACTIVITY_REORDER_TO_FRONT
                    | Intent.FLAG_ACTIVITY_SINGLE_TOP);
            startActivity(intent);
            overridePendingTransition(R.anim.page_pop_in, R.anim.page_pop_out);
            finish();
            return;
        }
        if (isConfigured()) {
            showFloatingSplash();
            root.post(this::startFloating);
        } else {
            finish();
        }
    }

    // ==== 缓存 ====

    private View buildCacheCard() {
        LinearLayout card = card("");

        cacheUsage = body("正在统计…");
        cacheUsage.setTextColor(LunarTheme.text1(this));
        cacheUsage.setTextSize(TypedValue.COMPLEX_UNIT_SP, 14);
        card.addView(cacheUsage);

        cacheBar = new ProgressBar(this, null, android.R.attr.progressBarStyleHorizontal);
        cacheBar.setMax(1000);
        cacheBar.setProgressTintList(
                android.content.res.ColorStateList.valueOf(LunarTheme.accent(this)));
        LinearLayout.LayoutParams barParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LunarTheme.dp(this, 6));
        barParams.topMargin = LunarTheme.dp(this, 8);
        card.addView(cacheBar, barParams);

        cacheBreakdown = body("");
        LinearLayout.LayoutParams breakdownParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        breakdownParams.topMargin = LunarTheme.dp(this, 6);
        card.addView(cacheBreakdown, breakdownParams);

        LinearLayout actions = new LinearLayout(this);
        actions.setOrientation(LinearLayout.HORIZONTAL);
        LinearLayout.LayoutParams actionsParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        actionsParams.topMargin = LunarTheme.dp(this, 12);
        TextView manage = pill("管理缓存", true);
        manage.setOnClickListener(v -> {
            Intent web = new Intent(this, WebUiActivity.class);
            web.addFlags(Intent.FLAG_ACTIVITY_REORDER_TO_FRONT);
            startActivity(web);
            finish();
        });
        actions.addView(manage);
        TextView clear = pill("清空", false);
        clear.setTextColor(LunarTheme.danger(this));
        LinearLayout.LayoutParams clearParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        clearParams.leftMargin = LunarTheme.dp(this, 8);
        clear.setOnClickListener(v -> confirmClearCache());
        actions.addView(clear, clearParams);
        card.addView(actions, actionsParams);

        TextView hint = body("图片、动图、音频与视频共用一个容量上限，超出后按最近使用淘汰。"
                + "缓存放在应用私有目录，卸载或清空才会消失。");
        LinearLayout.LayoutParams hintParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        hintParams.topMargin = LunarTheme.dp(this, 10);
        card.addView(hint, hintParams);
        return card;
    }

    private void confirmClearCache() {
        new AlertDialog.Builder(this)
                .setTitle("清空媒体缓存")
                .setMessage("将删除已缓存的图片、动图、音频与视频，聊天记录不受影响。")
                .setNegativeButton("取消", null)
                .setPositiveButton("清空", (dialog, which) -> new Thread(() -> {
                    MediaCache.clear(this, null);
                    runOnUiThread(() -> {
                        refreshCacheSummary();
                        Toast.makeText(this, "缓存已清空", Toast.LENGTH_SHORT).show();
                    });
                }, "lunar-cache-clear").start())
                .show();
    }

    /** 刷新缓存容量与分类占用；设置页与缓存页共用同一份统计。 */
    private void refreshCacheSummary() {
        if (cacheUsage == null || cacheBar == null || cacheBreakdown == null) return;
        MediaCache.init(this);
        MediaCache.Stats stats = MediaCache.stats(this);
        cacheUsage.setText("已用 " + MediaCache.formatBytes(stats.total)
                + " / " + MediaCache.formatBytes(stats.limit)
                + " · " + stats.count + " 项");
        cacheBar.setProgress(stats.limit <= 0 ? 0
                : (int) Math.min(1000, stats.total * 1000 / stats.limit));
        StringBuilder breakdown = new StringBuilder();
        breakdown.append("图片 ").append(MediaCache.formatBytes(stats.bytesOf(MediaCache.Kind.IMAGE)));
        breakdown.append(" · 音频 ").append(MediaCache.formatBytes(stats.bytesOf(MediaCache.Kind.AUDIO)));
        breakdown.append(" · 视频 ").append(MediaCache.formatBytes(stats.bytesOf(MediaCache.Kind.VIDEO)));
        if (stats.bytesOf(MediaCache.Kind.OTHER) > 0) {
            breakdown.append(" · 其它 ")
                    .append(MediaCache.formatBytes(stats.bytesOf(MediaCache.Kind.OTHER)));
        }
        cacheBreakdown.setText(breakdown.toString());
        refreshHome();
    }

    /** 进入悬浮窗时的加载页：白底 + 应用图标，盖住设置页避免闪烁。 */
    private void buildFloatingSplash() {
        floatingSplash = new FrameLayout(this);
        floatingSplash.setBackgroundColor(Color.WHITE);
        floatingSplash.setClickable(true);
        floatingSplash.setVisibility(View.GONE);

        LinearLayout column = new LinearLayout(this);
        column.setOrientation(LinearLayout.VERTICAL);
        column.setGravity(Gravity.CENTER_HORIZONTAL);

        ImageView icon = new ImageView(this);
        icon.setImageResource(R.mipmap.ic_launcher);
        int iconSize = LunarTheme.dp(this, 84);
        column.addView(icon, new LinearLayout.LayoutParams(iconSize, iconSize));

        TextView title = new TextView(this);
        title.setText("星月智能");
        title.setTextSize(TypedValue.COMPLEX_UNIT_SP, 20);
        title.setTextColor(0xFF112233);
        title.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        title.setGravity(Gravity.CENTER);
        LinearLayout.LayoutParams titleParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        titleParams.topMargin = LunarTheme.dp(this, 16);
        column.addView(title, titleParams);

        ProgressBar progress = new ProgressBar(this);
        LinearLayout.LayoutParams progressParams = new LinearLayout.LayoutParams(
                LunarTheme.dp(this, 22), LunarTheme.dp(this, 22));
        progressParams.topMargin = LunarTheme.dp(this, 18);
        column.addView(progress, progressParams);

        TextView hint = new TextView(this);
        hint.setText("正在进入悬浮窗…");
        hint.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        hint.setTextColor(0xFF8A94A3);
        hint.setGravity(Gravity.CENTER);
        LinearLayout.LayoutParams hintParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        hintParams.topMargin = LunarTheme.dp(this, 8);
        column.addView(hint, hintParams);

        floatingSplash.addView(column, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.WRAP_CONTENT, FrameLayout.LayoutParams.WRAP_CONTENT,
                Gravity.CENTER));
        root.addView(floatingSplash, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));
    }

    private void showFloatingSplash() {
        if (floatingSplash != null) floatingSplash.setVisibility(View.VISIBLE);
        getWindow().setStatusBarColor(Color.WHITE);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
            getWindow().getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR);
        }
    }

    private void hideFloatingSplash() {
        if (floatingSplash != null) floatingSplash.setVisibility(View.GONE);
        LunarTheme.applyStatusBar(getWindow(), this);
    }

    /**
     * 页面主卡片：玻璃面板 + 18dp 圆角 + 极细描边，叠在壁纸上。
     * 标题为空时不画小节头，正文直接从内容开始（用于概览页的人物卡）。
     */
    private LinearLayout card(String title) {
        LinearLayout card = new LinearLayout(this);
        card.setOrientation(LinearLayout.VERTICAL);
        card.setPadding(LunarTheme.dp(this, 16), LunarTheme.dp(this, 16),
                LunarTheme.dp(this, 16), LunarTheme.dp(this, 16));
        card.setBackground(LunarTheme.roundStroke(this, LunarTheme.glass(this), 18,
                LunarTheme.line(this)));

        if (title == null || title.isEmpty()) return card;

        LinearLayout head = new LinearLayout(this);
        head.setOrientation(LinearLayout.HORIZONTAL);
        head.setGravity(Gravity.CENTER_VERTICAL);
        LinearLayout.LayoutParams headParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        headParams.bottomMargin = LunarTheme.dp(this, 12);
        card.addView(head, headParams);

        View dot = new View(this);
        dot.setBackground(Icons.dot(this, LunarTheme.accent(this), LunarTheme.dp(this, 5)));
        LinearLayout.LayoutParams dotParams = new LinearLayout.LayoutParams(
                LunarTheme.dp(this, 5), LunarTheme.dp(this, 5));
        dotParams.rightMargin = LunarTheme.dp(this, 7);
        head.addView(dot, dotParams);

        TextView heading = new TextView(this);
        heading.setText(title);
        heading.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        heading.setTextColor(LunarTheme.text2(this));
        heading.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        heading.setLetterSpacing(0.06f);
        head.addView(heading);
        return card;
    }

    private TextView body(String text) {
        TextView view = new TextView(this);
        view.setText(text);
        view.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        view.setTextColor(LunarTheme.text3(this));
        view.setLineSpacing(LunarTheme.dp(this, 3), 1f);
        return view;
    }

    private TextView label(String text) {
        TextView view = new TextView(this);
        view.setText(text);
        view.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        view.setTextColor(LunarTheme.text2(this));
        view.setPadding(LunarTheme.dp(this, 1), 0, 0, LunarTheme.dp(this, 5));
        return view;
    }

    private TextView pill(String label, boolean primary) {
        TextView button = new TextView(this);
        button.setText(label);
        button.setTextSize(TypedValue.COMPLEX_UNIT_SP, 13.5f);
        button.setGravity(Gravity.CENTER);
        button.setPadding(LunarTheme.dp(this, 16), LunarTheme.dp(this, 9),
                LunarTheme.dp(this, 16), LunarTheme.dp(this, 9));
        if (primary) {
            button.setTextColor(Color.WHITE);
            button.setBackground(LunarTheme.round(this, LunarTheme.accent(this), 12));
        } else {
            button.setTextColor(LunarTheme.text1(this));
            button.setBackground(LunarTheme.roundStroke(this, LunarTheme.glass(this), 12,
                    LunarTheme.line(this)));
        }
        return button;
    }

    private EditText field(String hint, String value) {
        EditText input = new EditText(this);
        input.setHint(hint);
        input.setHintTextColor(LunarTheme.text3(this));
        input.setTextColor(LunarTheme.text1(this));
        input.setTextSize(TypedValue.COMPLEX_UNIT_SP, 14);
        input.setSingleLine(true);
        input.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        input.setBackground(LunarTheme.roundStroke(this, LunarTheme.fieldBg(this), 12,
                LunarTheme.line(this)));
        input.setPadding(LunarTheme.dp(this, 13), LunarTheme.dp(this, 11),
                LunarTheme.dp(this, 13), LunarTheme.dp(this, 11));
        input.setText(value == null ? "" : value);
        return input;
    }

    /** 带标题的输入项，统一间距与层级。 */
    private void addLabeledField(LinearLayout card, String title, EditText field, boolean first) {
        LinearLayout block = new LinearLayout(this);
        block.setOrientation(LinearLayout.VERTICAL);
        if (!first) block.setPadding(0, LunarTheme.dp(this, 12), 0, 0);
        block.addView(label(title));
        block.addView(field, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT));
        card.addView(block);
    }

    /** 标题 + 说明 + 右侧开关，保证所有开关停在同一列。 */
    private void addSwitchRow(LinearLayout card, String title, String hint,
                              boolean checked, android.widget.CompoundButton.OnCheckedChangeListener listener) {
        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setMinimumHeight(LunarTheme.dp(this, 48));
        LinearLayout.LayoutParams rowParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        card.addView(row, rowParams);

        LinearLayout text = new LinearLayout(this);
        text.setOrientation(LinearLayout.VERTICAL);
        row.addView(text, new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f));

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

        Switch toggle = new Switch(this);
        toggle.setChecked(checked);
        toggle.setOnCheckedChangeListener(listener);
        int accent = LunarTheme.accent(this);
        int trackOn = Icons.withAlpha(accent, 0x66);
        int trackOff = Icons.withAlpha(LunarTheme.text3(this), 0x44);
        android.content.res.ColorStateList thumbColors =
                new android.content.res.ColorStateList(
                        new int[][]{new int[]{android.R.attr.state_checked}, new int[]{}},
                        new int[]{accent, 0xFFFFFFFF});
        android.content.res.ColorStateList trackColors =
                new android.content.res.ColorStateList(
                        new int[][]{new int[]{android.R.attr.state_checked}, new int[]{}},
                        new int[]{trackOn, trackOff});
        toggle.setThumbTintList(thumbColors);
        toggle.setTrackTintList(trackColors);
        row.addView(toggle, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT));
    }

    /** 分隔线：卡片内部行之间使用，避免整页都是大块留白。 */
    private View divider() {
        View line = new View(this);
        line.setBackgroundColor(LunarTheme.line(this));
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, Math.max(1, LunarTheme.dp(this, 0.7f)));
        params.topMargin = LunarTheme.dp(this, 12);
        params.bottomMargin = LunarTheme.dp(this, 12);
        line.setLayoutParams(params);
        return line;
    }

    /** 可点击行：标题 + 说明 + 右侧箭头，用于入口与危险操作。 */
    private View actionRow(String title, String hint, boolean danger, View.OnClickListener listener) {
        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setMinimumHeight(LunarTheme.dp(this, 50));
        row.setOnClickListener(listener);

        LinearLayout text = new LinearLayout(this);
        text.setOrientation(LinearLayout.VERTICAL);
        row.addView(text, new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f));

        TextView name = new TextView(this);
        name.setText(title);
        name.setTextSize(TypedValue.COMPLEX_UNIT_SP, 14);
        name.setTextColor(danger ? LunarTheme.danger(this) : LunarTheme.text1(this));
        text.addView(name);

        TextView description = body(hint);
        LinearLayout.LayoutParams descriptionParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        descriptionParams.topMargin = LunarTheme.dp(this, 1);
        text.addView(description, descriptionParams);

        ImageView chevron = new ImageView(this);
        chevron.setImageDrawable(Icons.get(this, Icons.Kind.CHEVRON,
                danger ? LunarTheme.danger(this) : LunarTheme.text3(this)));
        int size = LunarTheme.dp(this, 18);
        row.addView(chevron, new LinearLayout.LayoutParams(size, size));
        return row;
    }

    // ==== 身份 ====

    private View buildIdentityCard() {
        LinearLayout card = card("");

        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.CENTER_VERTICAL);
        card.addView(row);

        avatarView = new ImageView(this);
        avatarView.setScaleType(ImageView.ScaleType.CENTER_CROP);
        avatarView.setContentDescription("我的头像");
        avatarView.setBackground(LunarTheme.roundStroke(this, LunarTheme.panel(this), 999,
                LunarTheme.line(this)));
        int inset = LunarTheme.dp(this, 3);
        avatarView.setPadding(inset, inset, inset, inset);
        avatarView.setOnClickListener(v -> pickAvatar());
        LinearLayout.LayoutParams avatarParams = new LinearLayout.LayoutParams(
                LunarTheme.dp(this, 64), LunarTheme.dp(this, 64));
        avatarParams.rightMargin = LunarTheme.dp(this, 14);
        row.addView(avatarView, avatarParams);

        LinearLayout nameColumn = new LinearLayout(this);
        nameColumn.setOrientation(LinearLayout.VERTICAL);
        row.addView(nameColumn, new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f));

        nameColumn.addView(label("我的称呼"));
        nameInput = field("称呼", UserConfig.getUserName(this));
        nameInput.setInputType(InputType.TYPE_CLASS_TEXT);
        nameInput.setHint("用于对话与消息气泡");
        nameColumn.addView(nameInput);

        card.addView(divider());

        LinearLayout actions = new LinearLayout(this);
        actions.setOrientation(LinearLayout.HORIZONTAL);
        actions.setGravity(Gravity.CENTER_VERTICAL);
        card.addView(actions, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT));

        addActionButton(actions, "保存称呼", true, v -> saveUserName());
        addActionButton(actions, "更换头像", false, v -> pickAvatar());
        addActionButton(actions, "聊天窗口", false, v -> openChatWindow());

        identityStatus = body("");
        LinearLayout.LayoutParams statusParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        statusParams.topMargin = LunarTheme.dp(this, 10);
        card.addView(identityStatus, statusParams);
        return card;
    }

    /** 身份卡片里三个等宽按钮，保证与「保存称呼 / 更换头像」平齐。 */
    private void addActionButton(LinearLayout row, String label, boolean primary,
                                 View.OnClickListener listener) {
        TextView button = pill(label, primary);
        button.setSingleLine(true);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        if (row.getChildCount() > 0) params.leftMargin = LunarTheme.dp(this, 8);
        button.setLayoutParams(params);
        button.setOnClickListener(listener);
        row.addView(button);
    }

    private void refreshIdentity() {
        String name = UserConfig.getUserName(this);
        if (avatarView != null) {
            avatarView.setImageBitmap(LunarTheme.userAvatar(this, name, LunarTheme.dp(this, 64) * 2));
        }
        if (heroAvatar != null) {
            int size = LunarTheme.dp(this, 64);
            heroAvatar.setImageBitmap(LunarTheme.circle(
                    LunarTheme.memberAvatar(this, false), size));
        }
        if (nameInput != null && !nameInput.hasFocus()) nameInput.setText(name);
        if (drawerName != null) drawerName.setText(name.isEmpty() ? "未设置称呼" : name);
        if (drawerAvatar != null) {
            drawerAvatar.setImageBitmap(LunarTheme.userAvatar(this, name, LunarTheme.dp(this, 48) * 2));
        }
        refreshHome();
    }

    private void saveUserName() {
        String value = nameInput.getText().toString().trim();
        UserConfig.setUserName(this, value);
        refreshIdentity();
        identityStatus.setText("称呼已保存，聊天与悬浮窗同步生效");
        Toast.makeText(this, "称呼已保存", Toast.LENGTH_SHORT).show();
        // 称呼换了就立即按新名字拉一次头像映射，避免继续显示上一个称呼的头像
        Avatars.resetThrottle();
        Avatars.refresh(this, changed -> {
            if (changed && !isFinishing()) refreshIdentity();
        });
    }

    private void pickAvatar() {
        Intent intent = new Intent(Intent.ACTION_GET_CONTENT);
        intent.setType("image/*");
        intent.addCategory(Intent.CATEGORY_OPENABLE);
        try {
            startActivityForResult(Intent.createChooser(intent, "选择头像"), REQUEST_AVATAR);
        } catch (RuntimeException e) {
            Toast.makeText(this, "没有可用的图片选择器", Toast.LENGTH_SHORT).show();
        }
    }

    private void handleAvatarResult(Intent data) {
        Uri uri = data == null ? null : data.getData();
        if (uri == null) return;
        try (InputStream in = getContentResolver().openInputStream(uri)) {
            if (in == null) throw new IOException("无法读取图片");
            Bitmap bitmap = BitmapFactory.decodeStream(in);
            Bitmap squared = LunarTheme.centerCropSquare(bitmap, 160);
            if (squared == null) throw new IOException("图片解码失败");
            String name = UserConfig.getUserName(this);
            if (!UserConfig.saveAvatar(this, name, squared)) throw new IOException("头像保存失败");
            refreshIdentity();
            identityStatus.setText("头像已保存，正在同步到其它端…");
            uploadAvatar();
        } catch (Exception e) {
            identityStatus.setText("头像保存失败：" + Io.describe(e));
        }
    }

    /** 头像写入后端「用户名 → 地址」映射，让其它端显示同一张图。 */
    private void uploadAvatar() {
        final String name = UserConfig.getUserName(this);
        final Bitmap bitmap = UserConfig.loadAvatar(this, name);
        if (bitmap == null) return;
        new Thread(() -> {
            try {
                java.io.ByteArrayOutputStream out = new java.io.ByteArrayOutputStream();
                bitmap.compress(Bitmap.CompressFormat.JPEG, 90, out);
                byte[] bytes = out.toByteArray();
                String hash = Io.sha256Hex(bytes, 16);
                String response = gateway.postFile("/file/write", bytes,
                        "avatars/" + hash + ".jpg");
                String relPath = "avatars/" + hash + ".jpg";
                try {
                    relPath = new org.json.JSONObject(response).optString("rel_path", relPath);
                } catch (org.json.JSONException ignored) {
                    // 响应不是 JSON 时按约定路径读取
                }
                String url = "/file/read/" + relPath;
                org.json.JSONObject body = new org.json.JSONObject();
                body.put("name", name);
                body.put("url", url);
                gateway.requestJson("/avatar/users", "PUT", body.toString());
                UserConfig.setAvatarRemote(MainActivity.this, name, url);
                runOnUiThread(() -> identityStatus.setText("头像已同步，其它端会显示同一张图"));
            } catch (Exception e) {
                runOnUiThread(() -> identityStatus.setText("头像已保存到本机，同步失败：" + Io.describe(e)));
            }
        }, "lunar-avatar").start();
    }

    // ==== 连接 ====

    private View buildConnectionCard() {
        LinearLayout card = card("");

        backendInput = field("例如 192.168.1.8:36794", BackendConfig.get(this));
        addLabeledField(card, "局域网地址", backendInput, true);

        relayInput = field("例如 wss://example.com/relay/ws", BackendConfig.getRelay(this));
        addLabeledField(card, "远程桥接地址", relayInput, false);

        relayKeyInput = field("与电脑端一致的身份密钥", BackendConfig.getRelayKey(this));
        addLabeledField(card, "身份密钥", relayKeyInput, false);

        card.addView(divider());

        LinearLayout actions = new LinearLayout(this);
        actions.setOrientation(LinearLayout.HORIZONTAL);
        actions.setGravity(Gravity.START);
        card.addView(actions);

        TextView save = pill("保存", true);
        save.setOnClickListener(v -> saveConnection());
        actions.addView(save);

        TextView test = pill("测试连接", false);
        LinearLayout.LayoutParams testParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        testParams.leftMargin = LunarTheme.dp(this, 8);
        test.setLayoutParams(testParams);
        test.setOnClickListener(v -> testConnection());
        actions.addView(test);

        TextView scan = pill("扫码", false);
        LinearLayout.LayoutParams scanParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        scanParams.leftMargin = LunarTheme.dp(this, 8);
        scan.setLayoutParams(scanParams);
        scan.setOnClickListener(v -> {
            try {
                startActivityForResult(new Intent(this, QrScanActivity.class), REQUEST_QR_SCAN);
            } catch (RuntimeException e) {
                Toast.makeText(this, "无法启动相机", Toast.LENGTH_SHORT).show();
            }
        });
        actions.addView(scan);

        connectionStatus = body("");
        LinearLayout.LayoutParams statusParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        statusParams.topMargin = LunarTheme.dp(this, 12);
        card.addView(connectionStatus, statusParams);
        return card;
    }

    private void refreshConnection() {
        if (connectionStatus == null) return;
        if (BackendConfig.remoteEnabled(this)) {
            String text = RemoteBridge.get().statusText(this);
            connectionStatus.setText("● " + text);
            connectionStatus.setTextColor(text.contains("在线")
                    ? LunarTheme.success(this) : LunarTheme.text3(this));
            refreshHome();
            return;
        }
        String backend = BackendConfig.get(this);
        if (!backend.isEmpty()) {
            connectionStatus.setText("● 局域网模式：" + backend);
            connectionStatus.setTextColor(LunarTheme.text3(this));
            refreshHome();
            return;
        }
        connectionStatus.setText("● 尚未配置连接");
        connectionStatus.setTextColor(LunarTheme.text3(this));
        refreshHome();
    }

    private void saveConnection() {
        try {
            String target = BackendConfig.normalize(backendInput.getText().toString());
            String relay = BackendConfig.normalizeRelay(relayInput.getText().toString());
            String key = relayKeyInput.getText().toString().trim();
            String error = validate(target, relay, key);
            if (error != null) {
                connectionStatus.setText("● " + error);
                connectionStatus.setTextColor(LunarTheme.danger(this));
                return;
            }
            BackendConfig.set(this, target);
            BackendConfig.setRelay(this, relay);
            BackendConfig.setRelayKey(this, key);
            connectionStatus.setText("● 已保存，正在应用连接…");
            connectionStatus.setTextColor(LunarTheme.text3(this));
            refreshConnection();
            // 重连只做网络切换，放到后台线程，避免任何阻塞落到主线程
            new Thread(() -> {
                try {
                    RemoteBridge.get().refresh(MainActivity.this);
                } catch (Throwable e) {
                    Log.e(TAG, "远程桥接重连失败", e);
                }
            }, "lunar-relay-save").start();
            Toast.makeText(this, "连接设置已保存", Toast.LENGTH_SHORT).show();
        } catch (Throwable e) {
            // 保存失败必须留在设置页可见，不能让整页闪退
            Log.e(TAG, "保存连接设置失败", e);
            connectionStatus.setText("● 保存失败：" + Io.describe(e));
            connectionStatus.setTextColor(LunarTheme.danger(this));
        }
    }

    private void testConnection() {
        String target = BackendConfig.normalize(backendInput.getText().toString());
        String relay = BackendConfig.normalizeRelay(relayInput.getText().toString());
        String key = relayKeyInput.getText().toString().trim();
        String error = validate(target, relay, key);
        if (error != null) {
            connectionStatus.setText(error);
            return;
        }
        connectionStatus.setText("正在测试…");
        if (!relay.isEmpty() && !key.isEmpty()) {
            RemoteBridge.probe(relay, key, (ok, detail) -> runOnUiThread(() -> {
                connectionStatus.setText(detail);
                connectionStatus.setTextColor(ok ? LunarTheme.success(this) : LunarTheme.danger(this));
            }));
            return;
        }
        BackendProbe.run(target, (reachable, detail) -> runOnUiThread(() -> {
            connectionStatus.setText(detail);
            connectionStatus.setTextColor(reachable ? LunarTheme.success(this) : LunarTheme.danger(this));
        }));
    }

    private static String validate(String backend, String relay, String key) {
        if (backend.isEmpty() && (relay.isEmpty() || key.isEmpty())) {
            return "请填写局域网地址，或同时填写远程桥接地址与身份密钥";
        }
        if (relay.isEmpty() != key.isEmpty()) {
            return "远程桥接地址与身份密钥需要同时填写";
        }
        if (!relay.isEmpty() && !relay.startsWith("ws://") && !relay.startsWith("wss://")) {
            return "远程桥接地址格式不正确，例如 wss://example.com/relay/ws";
        }
        return null;
    }

    // ==== 权限 ====

    private View buildSystemCard() {
        LinearLayout card = card("");
        micStatus = permissionRow(card, "麦克风", "语音通话使用", "mic");
        card.addView(divider());
        overlayStatus = permissionRow(card, "悬浮窗", "显示人物与语音面板", "overlay");
        card.addView(divider());
        cameraStatus = permissionRow(card, "相机", "扫码连接使用", "camera");
        card.addView(divider());
        notificationStatus = permissionRow(card, "通知", "语音与截屏前台服务", "notification");
        card.addView(divider());
        card.addView(actionRow("系统应用设置", "权限、通知与电池优化",
                false, v -> openAppSettings()));
        card.addView(divider());
        card.addView(actionRow("退出应用", "保留本地配置，结束当前进程",
                true, v -> finishAffinity()));
        return card;
    }

    private TextView permissionRow(LinearLayout card, String title, String hint, String kind) {
        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setMinimumHeight(LunarTheme.dp(this, 46));
        LinearLayout.LayoutParams rowParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        card.addView(row, rowParams);

        LinearLayout text = new LinearLayout(this);
        text.setOrientation(LinearLayout.VERTICAL);
        row.addView(text, new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f));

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

        TextView status = new TextView(this);
        status.setTextSize(TypedValue.COMPLEX_UNIT_SP, 11);
        status.setGravity(Gravity.CENTER_VERTICAL);
        LinearLayout.LayoutParams statusParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        statusParams.rightMargin = LunarTheme.dp(this, 10);
        row.addView(status, statusParams);

        TextView action = new TextView(this);
        action.setText("去允许");
        action.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        action.setTextColor(LunarTheme.accent(this));
        action.setGravity(Gravity.CENTER);
        action.setPadding(LunarTheme.dp(this, 4), LunarTheme.dp(this, 6),
                LunarTheme.dp(this, 4), LunarTheme.dp(this, 6));
        action.setOnClickListener(v -> {
            if (isPermissionGranted(kind)) openAppSettings();
            else requestPermission(kind);
        });
        row.addView(action);
        return status;
    }

    private boolean isPermissionGranted(String kind) {
        switch (kind) {
            case "mic":
                return hasPermission(Manifest.permission.RECORD_AUDIO);
            case "overlay":
                return Settings.canDrawOverlays(this);
            case "camera":
                return hasPermission(Manifest.permission.CAMERA);
            case "notification":
                return notificationsGranted();
            default:
                return false;
        }
    }

    private void refreshPermissions() {
        if (micStatus == null) return;
        boolean mic = hasPermission(Manifest.permission.RECORD_AUDIO);
        boolean overlay = Settings.canDrawOverlays(this);
        boolean camera = hasPermission(Manifest.permission.CAMERA);
        boolean notifications = notificationsGranted();
        updatePermissionLabel(micStatus, mic);
        updatePermissionLabel(overlayStatus, overlay);
        updatePermissionLabel(cameraStatus, camera);
        updatePermissionLabel(notificationStatus, notifications);
        refreshHome();
    }

    private void updatePermissionLabel(TextView view, boolean granted) {
        view.setText(granted ? "● 已允许" : "● 未允许");
        view.setTextColor(granted ? LunarTheme.success(this) : LunarTheme.danger(this));
    }

    private void requestPermission(String kind) {
        switch (kind) {
            case "mic":
                if (!hasPermission(Manifest.permission.RECORD_AUDIO)) {
                    requestPermissions(new String[]{Manifest.permission.RECORD_AUDIO},
                            REQUEST_AUDIO_PERMISSION);
                }
                break;
            case "overlay":
                requestOverlayPermission();
                break;
            case "camera":
                if (!hasPermission(Manifest.permission.CAMERA)) {
                    requestPermissions(new String[]{Manifest.permission.CAMERA},
                            REQUEST_SETTINGS_CAMERA);
                }
                break;
            case "notification":
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU
                        && !hasPermission(Manifest.permission.POST_NOTIFICATIONS)) {
                    requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS},
                            REQUEST_NOTIFICATIONS);
                }
                break;
            default:
                break;
        }
    }

    private void requestOverlayPermission() {
        try {
            startActivity(new Intent(Settings.ACTION_MANAGE_OVERLAY_PERMISSION,
                    Uri.parse("package:" + getPackageName())));
        } catch (RuntimeException e) {
            Toast.makeText(this, "当前系统不支持悬浮窗", Toast.LENGTH_SHORT).show();
        }
    }

    private void openAppSettings() {
        try {
            startActivity(new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
                    Uri.parse("package:" + getPackageName())));
        } catch (RuntimeException e) {
            Toast.makeText(this, "无法打开应用设置页", Toast.LENGTH_SHORT).show();
        }
    }

    private boolean hasPermission(String permission) {
        return checkSelfPermission(permission) == PackageManager.PERMISSION_GRANTED;
    }

    private boolean notificationsGranted() {
        return Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU
                || hasPermission(Manifest.permission.POST_NOTIFICATIONS);
    }

    // ==== 悬浮窗设置 ====

    private View buildFloatingCard() {
        LinearLayout card = card("");

        // 输入框不再提供开关：关掉它会让面板里的「文本对话」失去意义，因此输入框常驻
        addSwitchRow(card, "显示发送按钮", "关闭后仍可输入，按键盘回车发送",
                UserConfig.floatSendVisible(this), (button, checked) -> {
                    UserConfig.setFloatSendVisible(this, checked);
                    if (floatingWindow != null) floatingWindow.refreshComponents();
                });

        card.addView(divider());

        TextView enter = pill("进入悬浮窗", true);
        enter.setOnClickListener(v -> startFloating());
        card.addView(enter, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT));

        TextView hint = body("单击人物展开对话，长按打开面板（大小、截屏、语音、文本、返回界面），拖动可移动位置。"
                + "悬浮窗只负责人物与语音，消息记录在聊天窗口。");
        LinearLayout.LayoutParams hintParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        hintParams.topMargin = LunarTheme.dp(this, 10);
        card.addView(hint, hintParams);
        return card;
    }

    // ==== 外观 ====

    private View buildAppearanceCard() {
        LinearLayout card = card("");

        HorizontalScrollView scroller = new HorizontalScrollView(this);
        scroller.setHorizontalScrollBarEnabled(false);
        backgroundRow = new LinearLayout(this);
        backgroundRow.setOrientation(LinearLayout.HORIZONTAL);
        scroller.addView(backgroundRow, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.WRAP_CONTENT, FrameLayout.LayoutParams.WRAP_CONTENT));
        card.addView(scroller, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT));
        renderWallpapers();

        TextView hint = body("安装包只内置默认壁纸；点「添加」可从相册导入自己的壁纸，"
                + "图片保存在本机，离线可用且不消耗桥接流量。");
        LinearLayout.LayoutParams hintParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        hintParams.topMargin = LunarTheme.dp(this, 10);
        card.addView(hint, hintParams);
        return card;
    }

    private void renderWallpapers() {
        backgroundRow.removeAllViews();
        backgroundRow.addView(wallpaperItem("", "默认", false));
        java.util.List<String> customs = UserConfig.wallpapers(this);
        for (int index = 0; index < customs.size(); index++) {
            backgroundRow.addView(wallpaperItem(customs.get(index), "壁纸 " + (index + 1), true));
        }
        backgroundRow.addView(wallpaperAddTile());
    }

    private View wallpaperItem(String key, String labelText, boolean deletable) {
        boolean selected = key.equals(UserConfig.getBackgroundKey(this));
        int width = LunarTheme.dp(this, 62);
        int height = LunarTheme.dp(this, 88);

        LinearLayout item = new LinearLayout(this);
        item.setOrientation(LinearLayout.VERTICAL);
        item.setGravity(Gravity.CENTER_HORIZONTAL);

        FrameLayout frame = new FrameLayout(this);
        int border = Math.max(1, LunarTheme.dp(this, 1));
        frame.setPadding(border, border, border, border);
        frame.setBackground(selected
                ? LunarTheme.roundStroke(this, LunarTheme.panel(this), 11, LunarTheme.accent(this))
                : LunarTheme.round(this, LunarTheme.fieldBg(this), 11));
        frame.setClipToOutline(true);

        ImageView preview = new ImageView(this);
        preview.setScaleType(ImageView.ScaleType.CENTER_CROP);
        Bitmap thumb = key.isEmpty()
                ? LunarTheme.assetBitmap(this, LunarTheme.DEFAULT_BACKGROUND_ASSET, LunarTheme.dp(this, 180))
                : UserConfig.loadWallpaper(this, key, LunarTheme.dp(this, 180));
        if (thumb != null) preview.setImageBitmap(thumb);
        frame.addView(preview, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));

        if (deletable) {
            TextView remove = new TextView(this);
            remove.setText("×");
            remove.setTextSize(TypedValue.COMPLEX_UNIT_SP, 11);
            remove.setTextColor(0xFFFFFFFF);
            remove.setGravity(Gravity.CENTER);
            remove.setBackground(LunarTheme.round(this, 0xB3000000, 999));
            FrameLayout.LayoutParams removeParams = new FrameLayout.LayoutParams(
                    LunarTheme.dp(this, 17), LunarTheme.dp(this, 17),
                    Gravity.TOP | Gravity.END);
            removeParams.topMargin = LunarTheme.dp(this, 3);
            removeParams.rightMargin = LunarTheme.dp(this, 3);
            remove.setOnClickListener(v -> {
                UserConfig.deleteWallpaper(this, key);
                renderWallpapers();
                applyWallpaper();
            });
            frame.addView(remove, removeParams);
        }

        item.addView(frame, new LinearLayout.LayoutParams(width, height));

        TextView label = new TextView(this);
        label.setText(labelText);
        label.setTextSize(TypedValue.COMPLEX_UNIT_SP, 11);
        label.setTextColor(selected ? LunarTheme.accent(this) : LunarTheme.text3(this));
        LinearLayout.LayoutParams labelParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        labelParams.topMargin = LunarTheme.dp(this, 5);
        item.addView(label, labelParams);

        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        params.rightMargin = LunarTheme.dp(this, 10);
        item.setLayoutParams(params);
        item.setOnClickListener(v -> {
            UserConfig.setBackgroundKey(this, key);
            renderWallpapers();
            applyWallpaper();
        });
        return item;
    }

    private View wallpaperAddTile() {
        int width = LunarTheme.dp(this, 62);
        int height = LunarTheme.dp(this, 88);

        LinearLayout item = new LinearLayout(this);
        item.setOrientation(LinearLayout.VERTICAL);
        item.setGravity(Gravity.CENTER_HORIZONTAL);

        FrameLayout frame = new FrameLayout(this);
        frame.setBackground(LunarTheme.roundStroke(this, LunarTheme.fieldBg(this), 11,
                LunarTheme.line(this)));
        ImageView icon = new ImageView(this);
        icon.setImageDrawable(Icons.get(this, Icons.Kind.PLUS, LunarTheme.accent(this)));
        int iconSize = LunarTheme.dp(this, 22);
        frame.addView(icon, new FrameLayout.LayoutParams(iconSize, iconSize, Gravity.CENTER));
        item.addView(frame, new LinearLayout.LayoutParams(width, height));

        TextView label = new TextView(this);
        label.setText("添加");
        label.setTextSize(TypedValue.COMPLEX_UNIT_SP, 11);
        label.setTextColor(LunarTheme.accent(this));
        LinearLayout.LayoutParams labelParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        labelParams.topMargin = LunarTheme.dp(this, 5);
        item.addView(label, labelParams);

        item.setOnClickListener(v -> pickWallpaper());
        return item;
    }

    private void pickWallpaper() {
        Intent intent = new Intent(Intent.ACTION_GET_CONTENT);
        intent.setType("image/*");
        intent.addCategory(Intent.CATEGORY_OPENABLE);
        try {
            startActivityForResult(Intent.createChooser(intent, "选择壁纸"), REQUEST_WALLPAPER);
        } catch (RuntimeException e) {
            Toast.makeText(this, "没有可用的图片选择器", Toast.LENGTH_SHORT).show();
        }
    }

    private void importWallpaper(Intent data) {
        Uri uri = data == null ? null : data.getData();
        if (uri == null) return;
        try {
            BitmapFactory.Options bounds = new BitmapFactory.Options();
            bounds.inJustDecodeBounds = true;
            try (InputStream in = getContentResolver().openInputStream(uri)) {
                if (in == null) throw new IOException("无法读取图片");
                BitmapFactory.decodeStream(in, null, bounds);
            }
            BitmapFactory.Options options = new BitmapFactory.Options();
            int sample = 1;
            while (bounds.outWidth / (sample * 2) >= 1600) sample *= 2;
            options.inSampleSize = sample;
            Bitmap bitmap;
            try (InputStream in = getContentResolver().openInputStream(uri)) {
                if (in == null) throw new IOException("无法读取图片");
                bitmap = BitmapFactory.decodeStream(in, null, options);
            }
            if (bitmap == null) throw new IOException("图片解码失败");
            String key = UserConfig.importWallpaper(this, bitmap);
            bitmap.recycle();
            if (key.isEmpty()) throw new IOException("壁纸保存失败");
            UserConfig.setBackgroundKey(this, key);
            renderWallpapers();
            applyWallpaper();
            Toast.makeText(this, "壁纸已添加并应用", Toast.LENGTH_SHORT).show();
        } catch (Exception e) {
            Toast.makeText(this, "壁纸导入失败：" + Io.describe(e), Toast.LENGTH_SHORT).show();
        }
    }

    private void applyWallpaper() {
        if (wallpaper == null) return;
        Bitmap bitmap = LunarTheme.background(this, getResources().getDisplayMetrics().widthPixels);
        if (bitmap != null) wallpaper.setImageBitmap(bitmap);
    }

    // ==== 聊天入口 ====

    private void openChatWindow() {
        if (!isConfigured()) {
            Toast.makeText(this, "请先填写远程服务地址", Toast.LENGTH_SHORT).show();
            return;
        }
        try {
            Intent intent = new Intent(this, WebUiActivity.class);
            intent.addFlags(Intent.FLAG_ACTIVITY_REORDER_TO_FRONT
                    | Intent.FLAG_ACTIVITY_CLEAR_TOP);
            startActivity(intent);
            finish();
        } catch (RuntimeException e) {
            Toast.makeText(this, "无法打开聊天窗口", Toast.LENGTH_SHORT).show();
        }
    }

    // ==== 使用指南 ====

    private View buildGuideCard() {
        LinearLayout card = card("");
        String[] steps = {
                "在「连接」填写局域网地址，或填写远程桥接地址与身份密钥，保存后测试连接。",
                "在「权限」中允许麦克风、悬浮窗与通知；相机仅扫码时需要。",
                "点「进入悬浮窗」：人物只在这里渲染，单击展开对话，长按打开面板。",
                "面板里可以调整大小、截取屏幕、返回聊天界面、开启语音通话与文本对话。",
                "悬浮设置的「返回界面」打开聊天，聊天页右上角齿轮回到设置。",
                "称呼保存在本机；头像从服务器映射拉取并缓存；壁纸默认来自安装包，也可从相册导入。"
        };
        for (int index = 0; index < steps.length; index++) {
            LinearLayout row = new LinearLayout(this);
            row.setOrientation(LinearLayout.HORIZONTAL);
            row.setGravity(Gravity.TOP);

            TextView badge = new TextView(this);
            badge.setText(String.valueOf(index + 1));
            badge.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
            badge.setTextColor(LunarTheme.accent(this));
            badge.setGravity(Gravity.CENTER);
            badge.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
            badge.setBackground(LunarTheme.accentSoftPill(this));
            LinearLayout.LayoutParams badgeParams = new LinearLayout.LayoutParams(
                    LunarTheme.dp(this, 22), LunarTheme.dp(this, 22));
            badgeParams.topMargin = LunarTheme.dp(this, 1);
            badgeParams.rightMargin = LunarTheme.dp(this, 10);
            row.addView(badge, badgeParams);

            TextView step = body(steps[index]);
            row.addView(step, new LinearLayout.LayoutParams(
                    0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f));

            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                    LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
            if (index > 0) params.topMargin = LunarTheme.dp(this, 8);
            card.addView(row, params);
        }
        return card;
    }

    private View buildFooter() {
        TextView version = body("星月智能 Android " + LunarTheme.versionLabel(this) + " · Web 聊天");
        version.setGravity(Gravity.CENTER);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        params.topMargin = LunarTheme.dp(this, 8);
        version.setLayoutParams(params);
        return version;
    }

    // ==== 悬浮窗 ====

    private void startFloating() {
        if (floatingMode || isFinishing()) return;
        if (!isConfigured()) {
            hideFloatingSplash();
            Toast.makeText(this, "请先在连接设置中填写地址", Toast.LENGTH_SHORT).show();
            returnToWeb();
            return;
        }
        if (!Settings.canDrawOverlays(this)) {
            hideFloatingSplash();
            pendingFloatingRequest = true;
            requestOverlayPermission();
            Toast.makeText(this, "请允许「显示在其他应用上层」，返回后自动进入悬浮模式",
                    Toast.LENGTH_LONG).show();
            return;
        }
        pendingFloatingRequest = false;
        floatingMode = true;
        floatingLaunchPending = true;
        // 先用白底图标加载页盖住设置页，再创建悬浮窗，避免闪现设置或黑屏
        showFloatingSplash();

        session = new FloatingSession(this, new SessionHost());
        floatingWindow = new FloatingVoiceWindow(this, new WindowListener());
        try {
            floatingWindow.show();
        } catch (RuntimeException e) {
            Toast.makeText(this, "悬浮窗启动失败，请检查悬浮窗权限", Toast.LENGTH_LONG).show();
            exitFloatingMode(false);
            return;
        }
        floatingWindow.setVoiceActive(false);
        session.start();
        Toast.makeText(this, "单击人物展开对话，长按打开设置面板，拖动可移动位置",
                Toast.LENGTH_LONG).show();
        root.post(() -> moveTaskToBack(true));
    }

    /** 悬浮窗条件不满足时回到 Web 页面，避免留在没有界面的宿主里。 */
    private void returnToWeb() {
        Intent web = new Intent(this, WebUiActivity.class);
        web.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_REORDER_TO_FRONT);
        startActivity(web);
        overridePendingTransition(R.anim.shell_collapse_in, R.anim.shell_collapse_out);
        finish();
    }

    private void exitFloatingMode(boolean bringToFront) {
        if (!floatingMode) return;
        releaseFloating();
        if (bringToFront) {
            Intent intent = new Intent(this, WebUiActivity.class);
            intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_REORDER_TO_FRONT);
            startActivity(intent);
        }
    }

    private void releaseFloating() {
        hideFloatingSplash();
        floatingMode = false;
        floatingLaunchPending = false;
        suppressFloatingExit = false;
        if (session != null) {
            session.stop();
            session = null;
        }
        if (floatingWindow != null) {
            floatingWindow.hide();
            floatingWindow = null;
        }
        stopService(new Intent(this, VoiceForegroundService.class));
        stopService(new Intent(this, ScreenCaptureService.class));
    }

    private final class WindowListener implements FloatingVoiceWindow.Listener {
        @Override
        public void onToggleVoice() {
            toggleVoiceCall();
        }

        @Override
        public void onCaptureScreen() {
            captureScreen();
        }

        @Override
        public void onReturnApp() {
            // 悬浮设置的「返回界面」进入聊天页；设置页从聊天页齿轮或应用入口进入
            releaseFloating();
            try {
                Intent chat = new Intent(MainActivity.this, WebUiActivity.class);
                chat.addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP
                        | Intent.FLAG_ACTIVITY_REORDER_TO_FRONT);
                startActivity(chat);
                // 人物“展开”成全屏对话：容器从略小放大并淡入
                overridePendingTransition(R.anim.shell_expand_in, R.anim.shell_expand_out);
            } catch (RuntimeException e) {
                Toast.makeText(MainActivity.this, "无法打开聊天窗口", Toast.LENGTH_SHORT).show();
            }
            finish();
        }

        @Override
        public boolean onSendText(String text) {
            FloatingSession current = session;
            return current != null && current.sendText(text);
        }
    }

    private final class SessionHost implements FloatingSession.Host {
        @Override
        public void onState(String state) {
            FloatingVoiceWindow window = floatingWindow;
            if (window == null) return;
            window.updateState(state);
            FloatingSession current = session;
            window.setVoiceActive(current != null && current.isVoiceEnabled());
            if ("off".equals(state) || "error".equals(state)) {
                stopService(new Intent(MainActivity.this, VoiceForegroundService.class));
            }
        }

        @Override
        public void onAgentState(String state) {
            FloatingVoiceWindow window = floatingWindow;
            if (window != null) window.showAgentState(state);
        }
    }

    private void toggleVoiceCall() {
        FloatingSession current = session;
        FloatingVoiceWindow window = floatingWindow;
        if (current == null || window == null) return;
        if (current.isVoiceEnabled()) {
            current.toggleVoice();
            window.setVoiceActive(false);
            return;
        }
        if (!hasPermission(Manifest.permission.RECORD_AUDIO)) {
            pendingVoiceStart = true;
            requestPermissions(new String[]{Manifest.permission.RECORD_AUDIO},
                    REQUEST_AUDIO_PERMISSION);
            return;
        }
        startVoiceCall();
    }

    private void startVoiceCall() {
        FloatingSession current = session;
        FloatingVoiceWindow window = floatingWindow;
        if (current == null || current.isVoiceEnabled()) return;
        startVoiceService();
        current.toggleVoice();
        if (window != null) window.setVoiceActive(true);
    }

    private void startVoiceService() {
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                startForegroundService(new Intent(this, VoiceForegroundService.class));
            } else {
                startService(new Intent(this, VoiceForegroundService.class));
            }
        } catch (RuntimeException e) {
            Toast.makeText(this, "麦克风前台服务启动失败", Toast.LENGTH_SHORT).show();
        }
    }

    // ==== 截屏 ====

    private void captureScreen() {
        FloatingVoiceWindow window = floatingWindow;
        if (window != null) window.showScreenshot();
        if (projectionData != null) {
            beginCapture(projectionResultCode, projectionData);
            return;
        }
        MediaProjectionManager manager =
                (MediaProjectionManager) getSystemService(Context.MEDIA_PROJECTION_SERVICE);
        if (manager == null) {
            Toast.makeText(this, "当前系统不支持屏幕截图", Toast.LENGTH_SHORT).show();
            return;
        }
        suppressFloatingExit = true;
        try {
            startActivityForResult(manager.createScreenCaptureIntent(), REQUEST_SCREEN_CAPTURE);
        } catch (RuntimeException e) {
            suppressFloatingExit = false;
            Toast.makeText(this, "无法发起截屏授权", Toast.LENGTH_SHORT).show();
        }
    }

    private void beginCapture(int resultCode, Intent data) {
        ScreenCaptureService.setCallback(this::handleCaptureResult);
        FloatingVoiceWindow window = floatingWindow;
        if (window != null) window.setVisible(false);
        final Intent capture = ScreenCaptureService.createIntent(this, resultCode, data)
                .setAction(ScreenCaptureService.ACTION_CAPTURE);
        root.postDelayed(() -> {
            try {
                if (ScreenCaptureService.isReady()) {
                    startService(new Intent(this, ScreenCaptureService.class)
                            .setAction(ScreenCaptureService.ACTION_CAPTURE));
                } else {
                    startForegroundService(capture);
                }
            } catch (RuntimeException e) {
                ScreenCaptureService.setCallback(null);
                FloatingVoiceWindow current = floatingWindow;
                if (current != null) current.setVisible(true);
                Toast.makeText(this, "截屏服务启动失败", Toast.LENGTH_SHORT).show();
            }
        }, 220);
    }

    private void handleCaptureResult(String dataUrl) {
        FloatingVoiceWindow current = floatingWindow;
        if (current != null) {
            current.setVisible(true);
            current.showScreenshot();
        }
        if (dataUrl == null) {
            projectionData = null;
            Toast.makeText(this, "截屏失败，请从人物长按面板再试一次", Toast.LENGTH_SHORT).show();
            return;
        }
        byte[] jpeg;
        try {
            int comma = dataUrl.indexOf(',');
            jpeg = android.util.Base64.decode(comma >= 0 ? dataUrl.substring(comma + 1) : dataUrl,
                    android.util.Base64.DEFAULT);
        } catch (IllegalArgumentException e) {
            Toast.makeText(this, "截屏数据异常", Toast.LENGTH_SHORT).show();
            return;
        }
        FloatingSession active = session;
        if (active == null) {
            Toast.makeText(this, "悬浮窗已退出，无法发送截图", Toast.LENGTH_SHORT).show();
            return;
        }
        active.sendScreenshot(jpeg);
    }

    private void prepareScreenCapture() {
        final Intent prepare = ScreenCaptureService.createIntent(
                        this, projectionResultCode, projectionData)
                .setAction(ScreenCaptureService.ACTION_PREPARE);
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                startForegroundService(prepare);
            } else {
                startService(prepare);
            }
        } catch (RuntimeException e) {
            projectionData = null;
        }
    }

    private void returnToBackground() {
        root.postDelayed(() -> moveTaskToBack(true), 260);
        root.postDelayed(() -> suppressFloatingExit = false, 1000);
    }

    // ==== 生命周期 ====

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        if (intent == null) return;
        if (intent.getBooleanExtra(EXTRA_ENTER_FLOATING, false)) {
            intent.removeExtra(EXTRA_ENTER_FLOATING);
            intent.removeExtra(EXTRA_SHOW_SETTINGS);
            if (floatingMode) {
                // 已经在悬浮中：保持悬浮，把任务送回后台，不再显示加载页
                floatingLaunchPending = true;
                root.post(() -> moveTaskToBack(true));
                return;
            }
            showFloatingSplash();
            root.post(this::startFloating);
            return;
        }
        // 设置与桌面图标都回到 Web 界面；悬浮模式先收起，避免原生页闪现
        if (intent.getBooleanExtra(EXTRA_SHOW_SETTINGS, false)
                || Intent.ACTION_MAIN.equals(intent.getAction())) {
            intent.removeExtra(EXTRA_SHOW_SETTINGS);
            if (floatingMode) releaseFloating();
            Intent web = new Intent(this, WebUiActivity.class);
            web.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_REORDER_TO_FRONT);
            startActivity(web);
            finish();
        }
    }

    @Override
    public void onBackPressed() {
        if (headless) {
            if (floatingMode) releaseFloating();
            finish();
            return;
        }
        // 返回沿层级退：目录 → 概览 → 人物/上一级
        if (drawerOpen) {
            closeDrawer();
            return;
        }
        if (!PAGE_HOME.equals(currentPage)) {
            showPage(PAGE_HOME, true);
            return;
        }
        closeSettings();
    }

    @Override
    protected void onPause() {
        floatingLaunchPending = false;
        super.onPause();
    }

    @Override
    protected void onResume() {
        super.onResume();
        if (pendingFloatingRequest) {
            pendingFloatingRequest = false;
            if (Settings.canDrawOverlays(this) && isConfigured()) {
                root.post(this::startFloating);
            } else if (isConfigured()) {
                Toast.makeText(this, "悬浮窗权限尚未授予，可在设置页重新进入", Toast.LENGTH_SHORT).show();
                if (headless) returnToWeb();
            }
        }
        if (headless) return;
        if (floatingMode && !suppressFloatingExit && !floatingLaunchPending) {
            exitFloatingMode(false);
        }
        refreshPermissions();
        refreshConnection();
        refreshIdentity();
        refreshCacheSummary();
        // 头像以服务器映射为准：后台拉取一次，命中变化后再刷新界面
        Avatars.refresh(this, changed -> {
            if (changed && !isFinishing() && !isDestroyed()) refreshIdentity();
        });
    }

    @Override
    protected void onDestroy() {
        releaseFloating();
        if (isFinishing()) {
            MediaLoader.clear();
            Avatars.clear();
        }
        super.onDestroy();
    }

    @Override
    public void onRequestPermissionsResult(int requestCode, String[] permissions, int[] results) {
        super.onRequestPermissionsResult(requestCode, permissions, results);
        boolean granted = results.length > 0 && results[0] == PackageManager.PERMISSION_GRANTED;
        if (requestCode == REQUEST_AUDIO_PERMISSION) {
            boolean startVoice = pendingVoiceStart;
            pendingVoiceStart = false;
            if (!granted) {
                new AlertDialog.Builder(this)
                        .setTitle("麦克风权限未开启")
                        .setMessage("语音对话需要麦克风权限，请在「权限 → 麦克风」中允许后重试。")
                        .setPositiveButton("去设置", (dialog, which) -> openAppSettings())
                        .setNegativeButton("取消", null)
                        .show();
            } else if (startVoice) {
                startVoiceCall();
            }
        }
        refreshPermissions();
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        if (requestCode == REQUEST_AVATAR) {
            if (resultCode == RESULT_OK && data != null) handleAvatarResult(data);
            return;
        }
        if (requestCode == REQUEST_WALLPAPER) {
            if (resultCode == RESULT_OK && data != null) importWallpaper(data);
            return;
        }
        if (requestCode == REQUEST_SCREEN_CAPTURE) {
            if (resultCode != RESULT_OK || data == null) {
                Toast.makeText(this, "已取消截屏", Toast.LENGTH_SHORT).show();
                returnToBackground();
                return;
            }
            projectionResultCode = resultCode;
            projectionData = data;
            prepareScreenCapture();
            returnToBackground();
            Toast.makeText(this, "截屏授权完成，正在截取当前屏幕", Toast.LENGTH_SHORT).show();
            // 授权后直接补一次截图：面板里的「截取屏幕」只按一次就应拿到结果
            root.postDelayed(this::captureScreen, 1200);
            return;
        }
        if (requestCode == REQUEST_QR_SCAN) {
            if (resultCode == RESULT_OK && data != null) {
                String scanned = data.getStringExtra(QrScanActivity.EXTRA_RESULT);
                if (scanned != null && !scanned.trim().isEmpty()) {
                    String normalized = BackendConfig.normalize(scanned);
                    backendInput.setText(normalized.isEmpty() ? scanned : normalized);
                    connectionStatus.setText("已扫码填入局域网地址，记得保存");
                }
            }
            return;
        }
        super.onActivityResult(requestCode, resultCode, data);
    }
}
