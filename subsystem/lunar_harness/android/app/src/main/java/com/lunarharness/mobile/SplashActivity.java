package com.lunarharness.mobile;

import android.app.Activity;
import android.content.Intent;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.ColorDrawable;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.view.Window;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.TextView;

/**
 * 启动 / 悬浮加载页：白底 + 应用图标 + 加载指示。
 *
 * 它是唯一入口页，与聊天页、设置页平行独立：
 * - 冷启动默认转入悬浮窗（未配置或未授权时转入设置页）；
 * - 聊天页进入悬浮窗也经过这里，避免出现黑屏或设置页闪烁。
 */
public final class SplashActivity extends Activity {

    /** 加载页最短停留时间；悬浮窗创建本身很快，这里只保证白屏出现得完整。 */
    private static final long MIN_DISPLAY_MS = 260;

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        Window window = getWindow();
        window.setBackgroundDrawable(new ColorDrawable(Color.WHITE));
        window.setStatusBarColor(Color.WHITE);
        window.setNavigationBarColor(Color.WHITE);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
            window.getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR);
        }
        buildUi();
        new Handler(Looper.getMainLooper()).postDelayed(this::launchTarget, MIN_DISPLAY_MS);
    }

    private void buildUi() {
        FrameLayout root = new FrameLayout(this);
        root.setBackgroundColor(Color.WHITE);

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
        title.setTypeface(Typeface.DEFAULT_BOLD);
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
        hint.setText("正在加载…");
        hint.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        hint.setTextColor(0xFF8A94A3);
        hint.setGravity(Gravity.CENTER);
        LinearLayout.LayoutParams hintParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        hintParams.topMargin = LunarTheme.dp(this, 8);
        column.addView(hint, hintParams);

        FrameLayout.LayoutParams columnParams = new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.WRAP_CONTENT, FrameLayout.LayoutParams.WRAP_CONTENT,
                Gravity.CENTER);
        root.addView(column, columnParams);
        setContentView(root);
    }

    private void launchTarget() {
        if (isFinishing()) return;
        Intent source = getIntent();
        boolean requestFloating = source != null
                && source.getBooleanExtra(MainActivity.EXTRA_ENTER_FLOATING, false);
        boolean configured = !BackendConfig.get(this).isEmpty()
                || BackendConfig.remoteEnabled(this);

        Intent next = new Intent(this, MainActivity.class);
        if (requestFloating || configured) {
            // 已配置就优先进入悬浮窗；未授权时由 MainActivity 拉起授权流程
            next.putExtra(MainActivity.EXTRA_ENTER_FLOATING, true);
        } else {
            next.putExtra(MainActivity.EXTRA_SHOW_SETTINGS, true);
        }
        startActivity(next);
        finish();
        overridePendingTransition(0, 0);
    }
}
