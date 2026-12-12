package com.lunarharness.mobile;

import android.Manifest;
import android.app.Activity;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.VibrationEffect;
import android.os.Vibrator;
import android.provider.Settings;
import android.util.Log;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowManager;
import android.webkit.JavascriptInterface;
import android.webkit.PermissionRequest;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.FrameLayout;
import android.widget.Toast;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.IOException;
import java.io.InputStream;
import java.util.ArrayList;
import java.util.List;

/**
 * 安卓端 Web 聊天宿主。
 *
 * 页面与样式随 APK 打包，由 {@link WebUiServer} 在回环地址上以同源方式提供；
 * 动态接口再经同一容器转给后端。因此安卓界面不占用后端静态路由，
 * 消息渲染、资源地址与 /ws 实时通道仍与桌面端、移动端共用同一套前端代码。
 */
public final class WebUiActivity extends Activity {

    private static final String TAG = "LunarWebUi";
    private static final int REQUEST_PICK_FILES = 3001;
    private static final int REQUEST_AUDIO_PERMISSION = 3002;
    private static final int REQUEST_MIC_PERMISSION = 3003;
    private static final int REQUEST_CAMERA_PERMISSION = 3004;
    private static final int REQUEST_NOTIFICATION_PERMISSION = 3005;
    private static final int REQUEST_PICK_WALLPAPER = 3006;

    private WebView webView;
    private WebUiServer webServer;
    private ValueCallback<Uri[]> fileCallback;
    private PermissionRequest pendingWebPermission;
    private boolean destroyed;

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        LunarTheme.applyStatusBar(getWindow(), this);
        getWindow().setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE);
        MediaCache.init(this);
        new Thread(() -> MediaCache.trim(this), "lunar-cache-trim").start();
        // 进程重启后必须按持久化配置重新拉起中继工作线程，否则只有点保存才会启动
        RemoteBridge.get().refresh(this);

        webServer = WebUiServer.ensure(this);
        String base = webServer.baseUrl();
        if (base == null) {
            Toast.makeText(this, "安卓 Web 容器未启动，请重新打开应用", Toast.LENGTH_LONG).show();
            finish();
            return;
        }

        FrameLayout root = new FrameLayout(this);
        root.setBackgroundColor(LunarTheme.appBg(this));
        webView = new WebView(this);
        webView.setBackgroundColor(LunarTheme.appBg(this));
        root.addView(webView, new FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        setContentView(root);

        configure(webView);
        webView.addJavascriptInterface(new Bridge(), "LunarAndroid");
        webView.setWebViewClient(new Client());
        webView.setWebChromeClient(new Chrome());
        boolean debuggable = (getApplicationInfo().flags
                & android.content.pm.ApplicationInfo.FLAG_DEBUGGABLE) != 0;
        if (debuggable) WebView.setWebContentsDebuggingEnabled(true);
        webView.loadUrl(base + "/");
    }

    private void configure(WebView view) {
        WebSettings settings = view.getSettings();
        settings.setJavaScriptEnabled(true);
        settings.setDomStorageEnabled(true);
        settings.setDatabaseEnabled(true);
        settings.setMediaPlaybackRequiresUserGesture(false);
        settings.setMixedContentMode(WebSettings.MIXED_CONTENT_ALWAYS_ALLOW);
        settings.setAllowFileAccess(false);
        // 文件选择器返回 content:// URI，页面需要用 FileReader 读取
        settings.setAllowContentAccess(true);
        settings.setSupportZoom(false);
        settings.setBuiltInZoomControls(false);
        settings.setDisplayZoomControls(false);
        settings.setUseWideViewPort(false);
        settings.setLoadWithOverviewMode(false);
        settings.setSupportMultipleWindows(false);
        settings.setJavaScriptCanOpenWindowsAutomatically(false);
        settings.setCacheMode(WebSettings.LOAD_DEFAULT);
        // WebView 默认不跟随系统字体缩放：文字大小设置里调到 1.3 倍，聊天正文仍是原尺寸。
        // textZoom 以百分比为单位，跟随 Configuration.fontScale（上限沿用系统设置）。
        settings.setTextZoom(systemTextZoom());
    }

    /** 系统字号缩放的百分比；异常值回落 100（不放大也不缩小） */
    private int systemTextZoom() {
        float scale = getResources().getConfiguration().fontScale;
        if (!(scale > 0.5f) || scale > 2.0f) return 100;
        return Math.round(scale * 100);
    }

    // ==== 页面导航 ====

    private final class Client extends WebViewClient {
        @Override
        public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
            Uri uri = request.getUrl();
            String host = uri.getHost();
            if (host != null && (host.equals("127.0.0.1") || host.equals("localhost"))) {
                return false;
            }
            openExternal(uri.toString());
            return true;
        }

        @Override
        public void onReceivedError(WebView view, WebResourceRequest request,
                                    android.webkit.WebResourceError error) {
            if (request.isForMainFrame()) {
                Log.w(TAG, "页面加载失败: " + error.getDescription());
                Toast.makeText(WebUiActivity.this, "页面加载失败，请检查连接后重试",
                        Toast.LENGTH_SHORT).show();
            }
        }
    }

    // ==== WebView 能力 ====

    private final class Chrome extends WebChromeClient {
        @Override
        public boolean onShowFileChooser(WebView view, ValueCallback<Uri[]> callback,
                                         FileChooserParams params) {
            if (fileCallback != null) fileCallback.onReceiveValue(null);
            fileCallback = callback;

            Intent intent = new Intent(Intent.ACTION_GET_CONTENT);
            intent.addCategory(Intent.CATEGORY_OPENABLE);
            intent.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
            String[] accept = params.getAcceptTypes();
            List<String> types = new ArrayList<>();
            if (accept != null) {
                for (String type : accept) {
                    String value = type == null ? "" : type.trim();
                    if (!value.isEmpty()) types.add(value);
                }
            }
            intent.setType(types.size() == 1 ? types.get(0) : "*/*");
            if (types.size() > 1) {
                intent.putExtra(Intent.EXTRA_MIME_TYPES, types.toArray(new String[0]));
            }
            try {
                startActivityForResult(Intent.createChooser(intent, "选择文件"), REQUEST_PICK_FILES);
                return true;
            } catch (ActivityNotFoundException e) {
                fileCallback = null;
                Toast.makeText(WebUiActivity.this, "没有可用的文件选择器", Toast.LENGTH_SHORT).show();
                return false;
            }
        }

        @Override
        public void onPermissionRequest(PermissionRequest request) {
            boolean wantsAudio = false;
            for (String resource : request.getResources()) {
                if (PermissionRequest.RESOURCE_AUDIO_CAPTURE.equals(resource)) wantsAudio = true;
            }
            if (!wantsAudio) {
                request.deny();
                return;
            }
            if (checkSelfPermission(Manifest.permission.RECORD_AUDIO)
                    == PackageManager.PERMISSION_GRANTED) {
                request.grant(new String[]{PermissionRequest.RESOURCE_AUDIO_CAPTURE});
                return;
            }
            pendingWebPermission = request;
            requestPermissions(new String[]{Manifest.permission.RECORD_AUDIO},
                    REQUEST_AUDIO_PERMISSION);
        }

        @Override
        public void onPermissionRequestCanceled(PermissionRequest request) {
            if (pendingWebPermission == request) pendingWebPermission = null;
        }
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        super.onActivityResult(requestCode, resultCode, data);
        if (requestCode == REQUEST_PICK_WALLPAPER) {
            if (resultCode == RESULT_OK && data != null) importWallpaper(data.getData());
            return;
        }
        if (requestCode != REQUEST_PICK_FILES) return;
        ValueCallback<Uri[]> callback = fileCallback;
        fileCallback = null;
        if (callback == null) return;
        if (resultCode != RESULT_OK || data == null) {
            callback.onReceiveValue(null);
            return;
        }
        List<Uri> results = new ArrayList<>();
        if (data.getClipData() != null) {
            int count = data.getClipData().getItemCount();
            for (int index = 0; index < count; index++) {
                results.add(data.getClipData().getItemAt(index).getUri());
            }
        } else if (data.getData() != null) {
            results.add(data.getData());
        }
        callback.onReceiveValue(results.isEmpty() ? null : results.toArray(new Uri[0]));
    }

    @Override
    public void onRequestPermissionsResult(int requestCode, String[] permissions,
                                           int[] grantResults) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults);
        if (requestCode == REQUEST_MIC_PERMISSION
                || requestCode == REQUEST_CAMERA_PERMISSION
                || requestCode == REQUEST_NOTIFICATION_PERMISSION) {
            dispatchEvent("lunar:permissions", permissionState());
            if (grantResults.length > 0
                    && grantResults[0] != PackageManager.PERMISSION_GRANTED) {
                Toast.makeText(this, "权限未授予，可稍后在设置中重试", Toast.LENGTH_SHORT).show();
            }
            return;
        }
        if (requestCode != REQUEST_AUDIO_PERMISSION) return;
        PermissionRequest request = pendingWebPermission;
        pendingWebPermission = null;
        boolean granted = grantResults.length > 0
                && grantResults[0] == PackageManager.PERMISSION_GRANTED;
        if (request != null) {
            if (granted) {
                request.grant(new String[]{PermissionRequest.RESOURCE_AUDIO_CAPTURE});
            } else {
                request.deny();
                Toast.makeText(this, "需要麦克风权限才能使用连续语音", Toast.LENGTH_SHORT).show();
            }
        }
        dispatchEvent("lunar:permissions", permissionState());
    }

    // ==== 返回 ====

    @Override
    public void onBackPressed() {
        if (hideKeyboard()) return;
        if (webView == null) {
            super.onBackPressed();
            return;
        }
        webView.evaluateJavascript(
                "(window.__lunarBack ? window.__lunarBack() : false) === true",
                value -> {
                    if ("true".equals(value)) return;
                    if (destroyed || isFinishing()) return;
                    returnToFloating();
                });
    }

    private boolean hideKeyboard() {
        View decor = getWindow().getDecorView();
        android.graphics.Rect visible = new android.graphics.Rect();
        decor.getWindowVisibleDisplayFrame(visible);
        int gap = decor.getRootView().getHeight() - visible.bottom;
        if (gap <= LunarTheme.dp(this, 90)) return false;
        android.view.inputmethod.InputMethodManager manager =
                (android.view.inputmethod.InputMethodManager) getSystemService(INPUT_METHOD_SERVICE);
        if (manager != null && webView != null) {
            manager.hideSoftInputFromWindow(webView.getWindowToken(), 0);
        }
        return true;
    }

    private void returnToFloating() {
        try {
            Intent intent = new Intent(this, MainActivity.class);
            intent.putExtra(MainActivity.EXTRA_ENTER_FLOATING, true);
            intent.addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP
                    | Intent.FLAG_ACTIVITY_REORDER_TO_FRONT
                    | Intent.FLAG_ACTIVITY_SINGLE_TOP);
            startActivity(intent);
            overridePendingTransition(R.anim.shell_collapse_in, R.anim.shell_collapse_out);
        } catch (RuntimeException e) {
            Toast.makeText(this, "无法回到悬浮人物", Toast.LENGTH_SHORT).show();
        }
        finish();
    }

    // ==== 原生桥 ====

    private final class Bridge {
        @JavascriptInterface
        public void openAppSettings() {
            runOnUiThread(() -> {
                Intent intent = new Intent(android.provider.Settings.ACTION_APPLICATION_DETAILS_SETTINGS);
                intent.setData(Uri.parse("package:" + getPackageName()));
                try {
                    startActivity(intent);
                } catch (ActivityNotFoundException e) {
                    Toast.makeText(WebUiActivity.this, "无法打开系统设置", Toast.LENGTH_SHORT).show();
                }
            });
        }

        @JavascriptInterface
        public void enterFloating() {
            runOnUiThread(WebUiActivity.this::returnToFloating);
        }

        @JavascriptInterface
        public void reloadWebUi() {
            runOnUiThread(() -> {
                if (webView != null) webView.reload();
            });
        }

        @JavascriptInterface
        public void exitApp() {
            runOnUiThread(() -> {
                finishAffinity();
                System.exit(0);
            });
        }

        @JavascriptInterface
        public void setVoiceState(String state) {
            // 语音采集与播放都在 WebView 内完成，原生无需持有状态
        }

        @JavascriptInterface
        public void setAgentState(String state) {
            // 供后续原生状态栏/通知扩展，目前只保留调用位
        }

        @JavascriptInterface
        public void vibrate(int millis) {
            Vibrator vibrator = (Vibrator) getSystemService(VIBRATOR_SERVICE);
            if (vibrator == null || !vibrator.hasVibrator()) return;
            int duration = Math.max(1, Math.min(60, millis));
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                vibrator.vibrate(VibrationEffect.createOneShot(duration,
                        VibrationEffect.DEFAULT_AMPLITUDE));
            } else {
                vibrator.vibrate(duration);
            }
        }

        @JavascriptInterface
        public void openExternal(String url) {
            runOnUiThread(() -> WebUiActivity.this.openExternal(url));
        }

        @JavascriptInterface
        public String getServerAddress() {
            if (BackendConfig.remoteEnabled(WebUiActivity.this)) return "远程桥接";
            String value = BackendConfig.get(WebUiActivity.this);
            return value == null ? "" : value;
        }

        @JavascriptInterface
        public String getVersionName() {
            return LunarTheme.versionLabel(WebUiActivity.this);
        }

        // ==== 用户身份 ====
        // WebUI 的称呼与原生悬浮窗共用 UserConfig；网页不再各自维护一份默认值。

        @JavascriptInterface
        public boolean hasUserName() {
            return UserConfig.hasUserName(WebUiActivity.this);
        }

        @JavascriptInterface
        public String getUserName() {
            return UserConfig.getUserName(WebUiActivity.this);
        }

        @JavascriptInterface
        public void setUserName(String name) {
            UserConfig.setUserName(WebUiActivity.this, name);
        }

        @JavascriptInterface
        public String getConnectionConfig() {
            try {
                JSONObject config = new JSONObject();
                config.put("backend", BackendConfig.get(WebUiActivity.this));
                config.put("relay", BackendConfig.getRelay(WebUiActivity.this));
                config.put("key", BackendConfig.getRelayKey(WebUiActivity.this));
                config.put("remote", BackendConfig.remoteEnabled(WebUiActivity.this));
                return config.toString();
            } catch (Exception e) {
                return "{}";
            }
        }

        @JavascriptInterface
        public boolean saveConnectionConfig(String json) {
            try {
                JSONObject config = new JSONObject(json == null ? "{}" : json);
                boolean remote = config.optBoolean("remote", false);
                String backend = BackendConfig.normalize(config.optString("backend", ""));
                String relay = BackendConfig.normalizeRelay(config.optString("relay", ""));
                String key = config.optString("key", "").trim();
                if (!remote && backend.isEmpty()) return false;
                if (remote && (relay.isEmpty() || key.isEmpty())) return false;
                BackendConfig.set(WebUiActivity.this, backend);
                BackendConfig.setRelay(WebUiActivity.this, relay);
                BackendConfig.setRelayKey(WebUiActivity.this, key);
                BackendConfig.setRemote(WebUiActivity.this, remote);
                RemoteBridge.get().refresh(WebUiActivity.this);
                return true;
            } catch (Exception e) {
                return false;
            }
        }

        @JavascriptInterface
        public void probeConnection(String json) {
            JSONObject config = new JSONObject();
            try {
                config = new JSONObject(json == null ? "{}" : json);
            } catch (Exception ignored) {
                // 空/非法输入按空配置处理，下面会给出明确提示
            }
            boolean remote = config.optBoolean("remote", false);
            String target = BackendConfig.normalize(config.optString("backend", ""));
            String relay = BackendConfig.normalizeRelay(config.optString("relay", ""));
            String key = config.optString("key", "").trim();
            if (remote) {
                if (relay.isEmpty() || key.isEmpty()) {
                    dispatchProbeResult(false, "请填写中转地址与身份密钥");
                    return;
                }
                RemoteBridge.probe(relay, key,
                        (ok, detail) -> dispatchProbeResult(ok, detail));
                return;
            }
            if (target.isEmpty()) {
                dispatchProbeResult(false, "请先填写局域网地址");
                return;
            }
            BackendProbe.run(target,
                    (ok, detail) -> dispatchProbeResult(ok, detail));
        }

        @JavascriptInterface
        public String getPermissionState() {
            return permissionState().toString();
        }

        @JavascriptInterface
        public void requestPermission(String name) {
            runOnUiThread(() -> requestPermissionOnUi(name));
        }

        @JavascriptInterface
        public String getWallpaperUrl() {
            return wallpaperUrl();
        }

        @JavascriptInterface
        public String getWallpapers() {
            try {
                String selected = UserConfig.getBackgroundKey(WebUiActivity.this);
                JSONArray items = new JSONArray();
                JSONObject fallback = new JSONObject();
                fallback.put("key", "");
                fallback.put("label", "默认");
                fallback.put("selected", selected.isEmpty());
                fallback.put("previewUrl", "/native/wallpaper?key=");
                items.put(fallback);

                List<String> customs = UserConfig.wallpapers(WebUiActivity.this);
                for (int index = 0; index < customs.size(); index++) {
                    String key = customs.get(index);
                    JSONObject item = new JSONObject();
                    item.put("key", key);
                    item.put("label", "壁纸 " + (index + 1));
                    item.put("selected", key.equals(selected));
                    item.put("previewUrl", "/native/wallpaper?key=" + Uri.encode(key));
                    items.put(item);
                }
                JSONObject result = new JSONObject();
                result.put("items", items);
                return result.toString();
            } catch (Exception e) {
                return "{\"items\":[]}";
            }
        }

        @JavascriptInterface
        public void pickWallpaper() {
            runOnUiThread(WebUiActivity.this::pickWallpaperOnUi);
        }

        @JavascriptInterface
        public String selectWallpaper(String key) {
            String target = key == null ? "" : key.trim();
            if (!target.isEmpty() && !UserConfig.wallpapers(WebUiActivity.this).contains(target)) {
                return wallpaperUrl();
            }
            UserConfig.setBackgroundKey(WebUiActivity.this, target);
            return wallpaperUrl();
        }

        @JavascriptInterface
        public boolean deleteWallpaper(String key) {
            if (key == null || key.trim().isEmpty()) return false;
            UserConfig.deleteWallpaper(WebUiActivity.this, key.trim());
            return true;
        }

        @JavascriptInterface
        public String getCacheStats() {
            return cacheStats().toString();
        }

        @JavascriptInterface
        public String getCacheEntries() {
            return cacheEntries().toString();
        }

        @JavascriptInterface
        public boolean setCacheLimitMb(int limitMb) {
            long bytes = Math.max(64, Math.min(8192, limitMb)) * 1024L * 1024L;
            UserConfig.setCacheLimitBytes(WebUiActivity.this, bytes);
            MediaCache.trim(WebUiActivity.this);
            return true;
        }

        @JavascriptInterface
        public boolean clearCache(String kind) {
            MediaCache.Kind target = null;
            if (kind != null && !kind.isEmpty() && !kind.equals("all")) {
                try {
                    target = MediaCache.Kind.valueOf(kind.toUpperCase(java.util.Locale.ROOT));
                } catch (IllegalArgumentException ignored) {
                    return false;
                }
            }
            MediaCache.clear(WebUiActivity.this, target);
            return true;
        }

        @JavascriptInterface
        public boolean deleteCacheEntry(String key) {
            if (key == null || key.isEmpty()) return false;
            for (MediaCache.Entry entry : MediaCache.entries(WebUiActivity.this)) {
                if (entry.key.equals(key)) {
                    MediaCache.delete(WebUiActivity.this, entry);
                    return true;
                }
            }
            return false;
        }
    }

    private String wallpaperUrl() {
        String key = UserConfig.getBackgroundKey(this);
        return key.isEmpty() ? "/native/wallpaper?v=default"
                : "/native/wallpaper?v=" + Uri.encode(key);
    }

    private void pickWallpaperOnUi() {
        Intent intent = new Intent(Intent.ACTION_GET_CONTENT);
        intent.setType("image/*");
        intent.addCategory(Intent.CATEGORY_OPENABLE);
        try {
            startActivityForResult(Intent.createChooser(intent, "选择壁纸"), REQUEST_PICK_WALLPAPER);
        } catch (RuntimeException e) {
            Toast.makeText(this, "没有可用的图片选择器", Toast.LENGTH_SHORT).show();
        }
    }

    private void importWallpaper(Uri uri) {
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
            dispatchEvent("lunar:wallpaper", new JSONObject().put("key", key));
            Toast.makeText(this, "壁纸已添加并应用", Toast.LENGTH_SHORT).show();
        } catch (Exception e) {
            Toast.makeText(this, "壁纸导入失败：" + Io.describe(e), Toast.LENGTH_SHORT).show();
        }
    }

    private JSONObject permissionState() {
        JSONObject state = new JSONObject();
        try {
            state.put("audio", checkSelfPermission(Manifest.permission.RECORD_AUDIO)
                    == PackageManager.PERMISSION_GRANTED);
            state.put("camera", checkSelfPermission(Manifest.permission.CAMERA)
                    == PackageManager.PERMISSION_GRANTED);
            state.put("overlay", Settings.canDrawOverlays(this));
            boolean notifications = Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU
                    || checkSelfPermission("android.permission.POST_NOTIFICATIONS")
                    == PackageManager.PERMISSION_GRANTED;
            state.put("notifications", notifications);
        } catch (Exception ignored) {
        }
        return state;
    }

    private void requestPermissionOnUi(String name) {
        if ("overlay".equals(name)) {
            try {
                Intent intent = new Intent(Settings.ACTION_MANAGE_OVERLAY_PERMISSION,
                        Uri.parse("package:" + getPackageName()));
                startActivity(intent);
            } catch (ActivityNotFoundException e) {
                Toast.makeText(this, "无法打开悬浮窗权限设置", Toast.LENGTH_SHORT).show();
            }
            return;
        }
        if ("audio".equals(name)) {
            requestPermissions(new String[]{Manifest.permission.RECORD_AUDIO}, REQUEST_MIC_PERMISSION);
            return;
        }
        if ("camera".equals(name)) {
            requestPermissions(new String[]{Manifest.permission.CAMERA}, REQUEST_CAMERA_PERMISSION);
            return;
        }
        if ("notifications".equals(name)) {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                requestPermissions(new String[]{"android.permission.POST_NOTIFICATIONS"},
                        REQUEST_NOTIFICATION_PERMISSION);
            } else {
                dispatchEvent("lunar:permissions", permissionState());
            }
        }
    }

    private JSONObject cacheStats() {
        JSONObject result = new JSONObject();
        try {
            MediaCache.Stats stats = MediaCache.stats(this);
            result.put("total", stats.total);
            result.put("limit", stats.limit);
            result.put("count", stats.count);
            result.put("limitMb", stats.limit / (1024 * 1024));
            JSONArray kinds = new JSONArray();
            for (MediaCache.Kind kind : MediaCache.Kind.values()) {
                JSONObject item = new JSONObject();
                item.put("kind", kind.dir);
                item.put("label", kind.label);
                item.put("bytes", stats.bytesOf(kind));
                item.put("count", stats.countOf(kind));
                kinds.put(item);
            }
            result.put("kinds", kinds);
        } catch (Exception ignored) {
        }
        return result;
    }

    private JSONArray cacheEntries() {
        JSONArray list = new JSONArray();
        try {
            for (MediaCache.Entry entry : MediaCache.entries(this)) {
                JSONObject item = new JSONObject();
                item.put("key", entry.key);
                item.put("name", entry.name);
                item.put("url", entry.url);
                item.put("kind", entry.kind.dir);
                item.put("label", entry.kind.label);
                item.put("size", entry.size);
                item.put("lastUsed", entry.lastUsed);
                item.put("previewUrl", "/native/cache?key=" + Uri.encode(entry.key));
                list.put(item);
            }
        } catch (Exception ignored) {
        }
        return list;
    }

    /** 把探测结果统一投递到 WebView；探测回调可能在任意线程。 */
    private void dispatchProbeResult(boolean ok, String detail) {
        runOnUiThread(() -> {
            JSONObject result = new JSONObject();
            try {
                result.put("ok", ok);
                result.put("detail", detail == null ? "" : detail);
            } catch (Exception ignored) {
            }
            dispatchEvent("lunar:probe-result", result);
        });
    }

    private void dispatchEvent(String name, JSONObject detail) {
        WebView view = webView;
        if (view == null || destroyed) return;
        String script = "window.dispatchEvent(new CustomEvent(" + JSONObject.quote(name)
                + ",{detail:" + detail + "}))";
        view.evaluateJavascript(script, null);
    }

    private void openExternal(String url) {
        String target = url == null ? "" : url.trim();
        if (target.isEmpty()) return;
        Uri uri = Uri.parse(target);
        String scheme = uri.getScheme();
        if (scheme == null) return;
        if (!scheme.equals("http") && !scheme.equals("https")
                && !scheme.equals("mailto") && !scheme.equals("tel")) {
            return;
        }
        try {
            startActivity(new Intent(Intent.ACTION_VIEW, uri));
        } catch (ActivityNotFoundException e) {
            Toast.makeText(this, "没有可打开此链接的应用", Toast.LENGTH_SHORT).show();
        }
    }

    // ==== 生命周期 ====

    @Override
    protected void onResume() {
        super.onResume();
        if (webView != null) {
            webView.onResume();
            webView.resumeTimers();
            // 从系统权限页返回时让 Web 刷新权限状态
            webView.evaluateJavascript(
                    "window.dispatchEvent(new CustomEvent('lunar:permissions',{detail:{}}))", null);
        }
    }

    @Override
    protected void onPause() {
        if (webView != null) {
            webView.onPause();
            webView.pauseTimers();
        }
        super.onPause();
    }

    @Override
    protected void onDestroy() {
        destroyed = true;
        if (webView != null) {
            webView.removeJavascriptInterface("LunarAndroid");
            webView.setWebChromeClient(null);
            webView.setWebViewClient(null);
            webView.loadUrl("about:blank");
            webView.destroy();
            webView = null;
        }
        super.onDestroy();
    }
}
