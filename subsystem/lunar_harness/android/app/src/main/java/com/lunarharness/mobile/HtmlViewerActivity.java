package com.lunarharness.mobile;

import android.app.Activity;
import android.content.Intent;
import android.graphics.Typeface;
import android.os.Bundle;
import android.text.TextUtils;
import android.util.Log;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.LinearLayout;
import android.widget.TextView;
import android.widget.Toast;

/**
 * HTML 查看页：渲染后端 file/read 下的网页（音乐 MV 页面、聊天记录里的 .html 附件）。
 *
 * 只接受同源相对路径或绝对 http(s) 地址：相对路径统一经本地容器补成
 * 127.0.0.1 地址，局域网与远程桥接共用同一条通路，也不把 file:// 本机路径交给 WebView。
 */
public final class HtmlViewerActivity extends Activity {

    /** 页面地址：相对路径（/file/read/... 或 documents/...）或绝对 http(s) 地址。 */
    static final String EXTRA_URL = "html-url";
    /** 标题栏文案（MV 用曲名，附件用文件名）。 */
    static final String EXTRA_TITLE = "html-title";

    private static final String TAG = "LunarHtmlViewer";

    private WebView webView;

    /** 打开一个页面：path 为后端相对地址或绝对 http(s) 地址。 */
    static void open(Activity activity, String path, String title) {
        Intent intent = new Intent(activity, HtmlViewerActivity.class);
        intent.putExtra(EXTRA_URL, path == null ? "" : path);
        intent.putExtra(EXTRA_TITLE, title == null ? "" : title);
        activity.startActivity(intent);
    }

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        String raw = getIntent() == null ? "" : getIntent().getStringExtra(EXTRA_URL);
        String title = getIntent() == null ? "" : getIntent().getStringExtra(EXTRA_TITLE);
        String target = resolveTarget(raw);
        if (target == null) {
            Toast.makeText(this, "页面地址不可用，请检查后端连接", Toast.LENGTH_SHORT).show();
            finish();
            return;
        }
        buildUi(TextUtils.isEmpty(title) ? "页面" : title, target);
    }

    // ==== 界面 ====

    private void buildUi(String title, String target) {
        LunarTheme.applyStatusBar(getWindow(), this);

        LinearLayout root = new LinearLayout(this);
        root.setOrientation(LinearLayout.VERTICAL);
        root.setBackgroundColor(LunarTheme.appBg(this));

        root.addView(buildTopBar(title), new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

        webView = new WebView(this);
        configureWebView(webView, target);
        root.addView(webView, new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, 0, 1f));

        setContentView(root);
        webView.loadUrl(target);
    }

    private View buildTopBar(String title) {
        LinearLayout bar = new LinearLayout(this);
        bar.setOrientation(LinearLayout.HORIZONTAL);
        bar.setGravity(Gravity.CENTER_VERTICAL);
        bar.setPadding(LunarTheme.dp(this, 12), LunarTheme.dp(this, 10),
                LunarTheme.dp(this, 12), LunarTheme.dp(this, 8));

        bar.addView(pill("‹ 返回", this::onBackPressed));

        TextView label = new TextView(this);
        label.setTextSize(TypedValue.COMPLEX_UNIT_SP, 15);
        label.setTextColor(LunarTheme.text1(this));
        label.setTypeface(Typeface.DEFAULT_BOLD);
        label.setSingleLine(true);
        label.setEllipsize(TextUtils.TruncateAt.END);
        label.setGravity(Gravity.CENTER);
        label.setText(title);
        LinearLayout.LayoutParams labelParams = new LinearLayout.LayoutParams(
                0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f);
        labelParams.leftMargin = LunarTheme.dp(this, 8);
        labelParams.rightMargin = LunarTheme.dp(this, 8);
        bar.addView(label, labelParams);

        bar.addView(pill("关闭", this::finish));
        return bar;
    }

    private TextView pill(String text, Runnable action) {
        TextView button = new TextView(this);
        button.setTextSize(TypedValue.COMPLEX_UNIT_SP, 13);
        button.setTextColor(LunarTheme.accent(this));
        button.setText(text);
        button.setGravity(Gravity.CENTER);
        button.setPadding(LunarTheme.dp(this, 12), LunarTheme.dp(this, 6),
                LunarTheme.dp(this, 12), LunarTheme.dp(this, 6));
        button.setBackground(LunarTheme.accentSoftPill(this));
        button.setOnClickListener(v -> action.run());
        return button;
    }

    // ==== WebView ====

    private void configureWebView(WebView view, String target) {
        WebSettings settings = view.getSettings();
        // MV 页面靠内联脚本驱动歌词与分镜，需要脚本与 localStorage
        settings.setJavaScriptEnabled(true);
        settings.setDomStorageEnabled(true);
        settings.setLoadWithOverviewMode(true);
        settings.setUseWideViewPort(true);
        // 混合内容口径跟随工程 usesCleartextTraffic：http 页面本身没有混合内容限制，
        // 只有 https 页面才放宽到兼容模式，避免阻塞后端同源资源
        settings.setMixedContentMode(target.startsWith("https://")
                ? WebSettings.MIXED_CONTENT_COMPATIBILITY_MODE
                : WebSettings.MIXED_CONTENT_ALWAYS_ALLOW);
        // 链接留在本查看页内，不弹出系统浏览器
        view.setWebViewClient(new WebViewClient());
    }

    /** 相对路径补成本机可访问的绝对地址；file:// 与无法识别的地址一律拒绝。 */
    private String resolveTarget(String raw) {
        String value = raw == null ? "" : raw.trim();
        if (value.isEmpty() || value.startsWith("file:")) return null;
        LocalGateway gateway = LocalGateway.ensure(this);
        String absolute = MessageAdapter.resolveMediaUrl(value);
        if (absolute.startsWith("http://") || absolute.startsWith("https://")) return absolute;
        String target = gateway.url(absolute);
        if (target == null) {
            Log.w(TAG, "本地容器未就绪，无法打开页面: " + value);
            return null;
        }
        if (!target.startsWith("http://") && !target.startsWith("https://")) return null;
        return target;
    }

    @Override
    protected void onResume() {
        super.onResume();
        if (webView != null) webView.onResume();
    }

    @Override
    protected void onPause() {
        if (webView != null) webView.onPause();
        super.onPause();
    }

    /** 返回键优先在页面内回退，退无可退时才关闭本页。 */
    @Override
    public void onBackPressed() {
        if (webView != null && webView.canGoBack()) {
            webView.goBack();
            return;
        }
        super.onBackPressed();
    }

    @Override
    protected void onDestroy() {
        if (webView != null) {
            // 先停掉页面与脚本，再销毁，避免音频与定时器在后台继续跑
            webView.stopLoading();
            webView.loadUrl("about:blank");
            webView.setWebViewClient(null);
            webView.removeAllViews();
            webView.destroy();
            webView = null;
        }
        super.onDestroy();
    }
}
