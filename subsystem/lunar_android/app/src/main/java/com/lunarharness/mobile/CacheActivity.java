package com.lunarharness.mobile;

import android.app.Activity;
import android.app.AlertDialog;
import android.app.Dialog;
import android.content.Intent;
import android.graphics.BitmapFactory;
import android.graphics.Color;
import android.media.MediaPlayer;
import android.net.Uri;
import android.os.Bundle;
import android.text.TextUtils;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.MediaController;
import android.widget.ProgressBar;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;
import android.widget.VideoView;

import java.io.File;
import java.io.OutputStream;
import java.text.SimpleDateFormat;
import java.util.ArrayList;
import java.util.Date;
import java.util.List;
import java.util.Locale;

/**
 * 缓存管理页：看占用、调上限、逐项导出 / 删除、整体清空。
 *
 * 列表只读统一媒体缓存（图片 / 动图 / 音频 / 视频），与聊天页、悬浮窗共用同一份
 * 落盘数据，因此在这里清掉的内容不会在别处“又冒出来”。
 */
public final class CacheActivity extends Activity {

    private static final int REQUEST_EXPORT = 3001;
    private static final long[] LIMITS = {
            512L * 1024 * 1024,
            1024L * 1024 * 1024,
            2048L * 1024 * 1024,
            5120L * 1024 * 1024,
    };
    private static final String[] LIMIT_LABELS = {"512 MB", "1 GB", "2 GB", "5 GB"};

    private FrameLayout root;
    private ScrollView scroll;
    private LinearLayout content;
    private LinearLayout limitRow;
    private LinearLayout filterRow;
    private LinearLayout listColumn;
    private TextView summary;
    private TextView breakdown;
    private TextView emptyView;
    private ProgressBar bar;

    /** 当前筛选：null 表示全部。 */
    private MediaCache.Kind filter;
    private MediaCache.Entry pendingExport;
    private MediaPlayer player;
    private final SimpleDateFormat stamp =
            new SimpleDateFormat("MM-dd HH:mm", Locale.CHINA);

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        MediaCache.init(this);
        buildUi();
        render();
        overridePendingTransition(R.anim.page_push_in, R.anim.page_push_out);
    }

    @Override
    protected void onResume() {
        super.onResume();
        render();
    }

    @Override
    protected void onPause() {
        stopPlayer();
        super.onPause();
    }

    @Override
    protected void onDestroy() {
        stopPlayer();
        super.onDestroy();
    }

    @Override
    public void onBackPressed() {
        finish();
        overridePendingTransition(R.anim.page_pop_in, R.anim.page_pop_out);
    }

    // ==== 界面 ====

    private void buildUi() {
        LunarTheme.applyStatusBar(getWindow(), this);

        root = new FrameLayout(this);
        root.setBackgroundColor(LunarTheme.appBg(this));
        setContentView(root);

        // 缓存页与设置页共用同一张壁纸与蒙层，切换时背景不跳
        ImageView wallpaper = new ImageView(this);
        wallpaper.setScaleType(ImageView.ScaleType.CENTER_CROP);
        android.graphics.Bitmap background =
                LunarTheme.background(this, getResources().getDisplayMetrics().widthPixels);
        if (background != null) wallpaper.setImageBitmap(background);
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
        shell.addView(buildBar());

        scroll = new ScrollView(this);
        scroll.setFillViewport(true);
        scroll.setClipToPadding(false);
        scroll.setVerticalScrollBarEnabled(false);
        shell.addView(scroll, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f));

        content = new LinearLayout(this);
        content.setOrientation(LinearLayout.VERTICAL);
        content.setPadding(LunarTheme.dp(this, 16), LunarTheme.dp(this, 12),
                LunarTheme.dp(this, 16), LunarTheme.dp(this, 28));
        scroll.addView(content, new ScrollView.LayoutParams(
                ScrollView.LayoutParams.MATCH_PARENT, ScrollView.LayoutParams.WRAP_CONTENT));

        content.addView(buildSummaryCard(),
                params(LunarTheme.dp(this, 0), LunarTheme.dp(this, 12)));
        content.addView(buildLimitCard(),
                params(LunarTheme.dp(this, 0), LunarTheme.dp(this, 0)));
        content.addView(buildFilterRow(),
                params(LunarTheme.dp(this, 14), LunarTheme.dp(this, 0)));
        listColumn = new LinearLayout(this);
        listColumn.setOrientation(LinearLayout.VERTICAL);
        content.addView(listColumn);

        emptyView = new TextView(this);
        emptyView.setText("还没有缓存内容。播放音乐、查看图片或视频后会自动出现在这里。");
        emptyView.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        emptyView.setTextColor(LunarTheme.text3(this));
        emptyView.setGravity(Gravity.CENTER);
        emptyView.setPadding(LunarTheme.dp(this, 20), LunarTheme.dp(this, 36),
                LunarTheme.dp(this, 20), LunarTheme.dp(this, 36));
        content.addView(emptyView);
    }

    private View buildBar() {
        LinearLayout wrap = new LinearLayout(this);
        wrap.setOrientation(LinearLayout.VERTICAL);
        wrap.setBackgroundColor(LunarTheme.glassStrong(this));

        LinearLayout bar = new LinearLayout(this);
        bar.setOrientation(LinearLayout.HORIZONTAL);
        bar.setGravity(Gravity.CENTER_VERTICAL);
        bar.setPadding(LunarTheme.dp(this, 8), LunarTheme.dp(this, 6),
                LunarTheme.dp(this, 12), LunarTheme.dp(this, 6));

        ImageView back = new ImageView(this);
        back.setImageDrawable(Icons.get(this, Icons.Kind.BACK, LunarTheme.text1(this)));
        back.setBackground(LunarTheme.round(this, LunarTheme.fieldBg(this), 999));
        back.setPadding(LunarTheme.dp(this, 10), LunarTheme.dp(this, 10),
                LunarTheme.dp(this, 10), LunarTheme.dp(this, 10));
        int button = LunarTheme.dp(this, 40);
        back.setOnClickListener(v -> {
            finish();
            overridePendingTransition(R.anim.page_pop_in, R.anim.page_pop_out);
        });
        bar.addView(back, new LinearLayout.LayoutParams(button, button));

        TextView title = new TextView(this);
        title.setText("缓存管理");
        title.setTextSize(TypedValue.COMPLEX_UNIT_SP, 19);
        title.setTextColor(LunarTheme.text1(this));
        title.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        LinearLayout.LayoutParams titleParams = new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        titleParams.leftMargin = LunarTheme.dp(this, 12);
        bar.addView(title, titleParams);

        TextView clear = pill("清空", false);
        clear.setTextColor(LunarTheme.danger(this));
        clear.setOnClickListener(v -> confirmClear(null));
        bar.addView(clear);

        wrap.addView(bar);
        View hairline = new View(this);
        hairline.setBackgroundColor(LunarTheme.line(this));
        wrap.addView(hairline, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, Math.max(1, LunarTheme.dp(this, 0.7f))));
        return wrap;
    }

    private View buildSummaryCard() {
        LinearLayout card = card();

        summary = new TextView(this);
        summary.setTextSize(TypedValue.COMPLEX_UNIT_SP, 16);
        summary.setTextColor(LunarTheme.text1(this));
        summary.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        card.addView(summary);

        bar = new ProgressBar(this, null, android.R.attr.progressBarStyleHorizontal);
        bar.setMax(1000);
        bar.setProgressTintList(android.content.res.ColorStateList.valueOf(LunarTheme.accent(this)));
        LinearLayout.LayoutParams barParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LunarTheme.dp(this, 6));
        barParams.topMargin = LunarTheme.dp(this, 8);
        card.addView(bar, barParams);

        breakdown = new TextView(this);
        breakdown.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        breakdown.setTextColor(LunarTheme.text3(this));
        breakdown.setLineSpacing(LunarTheme.dp(this, 3), 1f);
        LinearLayout.LayoutParams breakdownParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        breakdownParams.topMargin = LunarTheme.dp(this, 6);
        card.addView(breakdown, breakdownParams);
        return card;
    }

    private View buildLimitCard() {
        LinearLayout card = card();

        TextView label = new TextView(this);
        label.setText("容量上限");
        label.setTextSize(TypedValue.COMPLEX_UNIT_SP, 13);
        label.setTextColor(LunarTheme.text1(this));
        label.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        card.addView(label);

        limitRow = new LinearLayout(this);
        limitRow.setOrientation(LinearLayout.HORIZONTAL);
        LinearLayout.LayoutParams rowParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        rowParams.topMargin = LunarTheme.dp(this, 8);
        card.addView(limitRow, rowParams);

        TextView hint = new TextView(this);
        hint.setText("超出上限时按最近使用时间淘汰最旧的内容；聊天记录不占这里。");
        hint.setTextSize(TypedValue.COMPLEX_UNIT_SP, 11);
        hint.setTextColor(LunarTheme.text3(this));
        LinearLayout.LayoutParams hintParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        hintParams.topMargin = LunarTheme.dp(this, 8);
        card.addView(hint, hintParams);
        return card;
    }

    private View buildFilterRow() {
        filterRow = new LinearLayout(this);
        filterRow.setOrientation(LinearLayout.HORIZONTAL);
        return filterRow;
    }

    // ==== 渲染 ====

    private void render() {
        MediaCache.Stats stats = MediaCache.stats(this);
        summary.setText("已用 " + MediaCache.formatBytes(stats.total)
                + " / " + MediaCache.formatBytes(stats.limit));
        bar.setProgress(stats.limit <= 0 ? 0
                : (int) Math.min(1000, stats.total * 1000 / stats.limit));
        breakdown.setText("图片 " + MediaCache.formatBytes(stats.bytesOf(MediaCache.Kind.IMAGE))
                + "（" + stats.countOf(MediaCache.Kind.IMAGE) + "）\n"
                + "音频 " + MediaCache.formatBytes(stats.bytesOf(MediaCache.Kind.AUDIO))
                + "（" + stats.countOf(MediaCache.Kind.AUDIO) + "）\n"
                + "视频 " + MediaCache.formatBytes(stats.bytesOf(MediaCache.Kind.VIDEO))
                + "（" + stats.countOf(MediaCache.Kind.VIDEO) + "）"
                + (stats.bytesOf(MediaCache.Kind.OTHER) > 0
                ? "\n其它 " + MediaCache.formatBytes(stats.bytesOf(MediaCache.Kind.OTHER))
                + "（" + stats.countOf(MediaCache.Kind.OTHER) + "）" : ""));

        renderLimits();
        renderFilters(stats);
        renderList();
    }

    private void renderLimits() {
        limitRow.removeAllViews();
        long current = UserConfig.cacheLimitBytes(this);
        for (int index = 0; index < LIMITS.length; index++) {
            boolean selected = LIMITS[index] == current;
            TextView pill = pill(LIMIT_LABELS[index], selected);
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                    0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
            if (index > 0) params.leftMargin = LunarTheme.dp(this, 6);
            final long value = LIMITS[index];
            pill.setOnClickListener(v -> {
                UserConfig.setCacheLimitBytes(this, value);
                new Thread(() -> {
                    MediaCache.trim(this);
                    runOnUiThread(this::render);
                }, "lunar-cache-trim").start();
            });
            limitRow.addView(pill, params);
        }
    }

    private void renderFilters(MediaCache.Stats stats) {
        filterRow.removeAllViews();
        addFilter("全部", null, stats.total > 0);
        addFilter("图片", MediaCache.Kind.IMAGE, stats.countOf(MediaCache.Kind.IMAGE) > 0);
        addFilter("音频", MediaCache.Kind.AUDIO, stats.countOf(MediaCache.Kind.AUDIO) > 0);
        addFilter("视频", MediaCache.Kind.VIDEO, stats.countOf(MediaCache.Kind.VIDEO) > 0);
        addFilter("其它", MediaCache.Kind.OTHER, stats.countOf(MediaCache.Kind.OTHER) > 0);
    }

    private void addFilter(String label, MediaCache.Kind kind, boolean visible) {
        if (!visible) return;
        boolean selected = filter == kind;
        TextView chip = pill(label, selected);
        chip.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        params.rightMargin = LunarTheme.dp(this, 8);
        chip.setOnClickListener(v -> {
            filter = kind;
            render();
        });
        filterRow.addView(chip, params);
    }

    private void renderList() {
        listColumn.removeAllViews();
        List<MediaCache.Entry> entries = new ArrayList<>();
        for (MediaCache.Entry entry : MediaCache.entries(this)) {
            if (filter == null || entry.kind == filter) entries.add(entry);
        }
        emptyView.setVisibility(entries.isEmpty() ? View.VISIBLE : View.GONE);
        if (entries.isEmpty()) return;
        for (MediaCache.Entry entry : entries) {
            listColumn.addView(buildRow(entry),
                    params(LunarTheme.dp(this, 8), LunarTheme.dp(this, 0)));
        }
    }

    private View buildRow(MediaCache.Entry entry) {
        LinearLayout card = card();
        card.setOrientation(LinearLayout.HORIZONTAL);

        TextView badge = new TextView(this);
        badge.setText(kindLetter(entry.kind));
        badge.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        badge.setTextColor(LunarTheme.accent(this));
        badge.setGravity(Gravity.CENTER);
        badge.setBackground(LunarTheme.accentSoftPill(this));
        int box = LunarTheme.dp(this, 34);
        card.addView(badge, new LinearLayout.LayoutParams(box, box));

        LinearLayout text = new LinearLayout(this);
        text.setOrientation(LinearLayout.VERTICAL);
        LinearLayout.LayoutParams textParams = new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        textParams.leftMargin = LunarTheme.dp(this, 10);
        textParams.rightMargin = LunarTheme.dp(this, 8);
        card.addView(text, textParams);

        TextView name = new TextView(this);
        name.setText(entry.name);
        name.setTextSize(TypedValue.COMPLEX_UNIT_SP, 13);
        name.setTextColor(LunarTheme.text1(this));
        name.setSingleLine(true);
        name.setEllipsize(TextUtils.TruncateAt.MIDDLE);
        text.addView(name);

        TextView meta = new TextView(this);
        meta.setText(MediaCache.formatBytes(entry.size) + " · "
                + stamp.format(new Date(entry.lastUsed)));
        meta.setTextSize(TypedValue.COMPLEX_UNIT_SP, 11);
        meta.setTextColor(LunarTheme.text3(this));
        LinearLayout.LayoutParams metaParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        metaParams.topMargin = LunarTheme.dp(this, 3);
        text.addView(meta, metaParams);

        TextView export = pill("导出", false);
        export.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        export.setOnClickListener(v -> export(entry));
        card.addView(export);

        TextView delete = pill("删", false);
        delete.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        delete.setTextColor(LunarTheme.danger(this));
        LinearLayout.LayoutParams deleteParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        deleteParams.leftMargin = LunarTheme.dp(this, 6);
        delete.setOnClickListener(v -> confirmDelete(entry));
        card.addView(delete, deleteParams);

        card.setOnClickListener(v -> open(entry));
        return card;
    }

    // ==== 操作 ====

    private void confirmDelete(MediaCache.Entry entry) {
        new AlertDialog.Builder(this)
                .setTitle("删除这一项缓存？")
                .setMessage(entry.name + "\n" + MediaCache.formatBytes(entry.size))
                .setNegativeButton("取消", null)
                .setPositiveButton("删除", (dialog, which) -> {
                    MediaCache.delete(this, entry);
                    render();
                })
                .show();
    }

    private void confirmClear(MediaCache.Kind kind) {
        String what = kind == null ? "全部缓存" : kind.label + "缓存";
        new AlertDialog.Builder(this)
                .setTitle("清空" + what + "？")
                .setMessage("删除后需要重新下载，聊天记录不受影响。")
                .setNegativeButton("取消", null)
                .setPositiveButton("清空", (dialog, which) -> new Thread(() -> {
                    MediaCache.clear(this, kind);
                    runOnUiThread(this::render);
                }, "lunar-cache-clear").start())
                .show();
    }

    /** 通过系统「保存到」选择器导出：Android 9+ 无需存储权限，也不碰公共目录。 */
    private void export(MediaCache.Entry entry) {
        pendingExport = entry;
        Intent intent = new Intent(Intent.ACTION_CREATE_DOCUMENT);
        intent.addCategory(Intent.CATEGORY_OPENABLE);
        intent.setType(mimeOf(entry.kind));
        intent.putExtra(Intent.EXTRA_TITLE, entry.name);
        try {
            startActivityForResult(intent, REQUEST_EXPORT);
        } catch (RuntimeException e) {
            pendingExport = null;
            Toast.makeText(this, "系统没有可用的文件保存器", Toast.LENGTH_SHORT).show();
        }
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        super.onActivityResult(requestCode, resultCode, data);
        if (requestCode != REQUEST_EXPORT) return;
        MediaCache.Entry entry = pendingExport;
        pendingExport = null;
        if (resultCode != RESULT_OK || data == null || data.getData() == null || entry == null) {
            return;
        }
        Uri target = data.getData();
        new Thread(() -> {
            boolean ok;
            try (OutputStream out = getContentResolver().openOutputStream(target, "w")) {
                ok = MediaCache.copyTo(entry, out);
            } catch (Exception e) {
                ok = false;
            }
            final boolean success = ok;
            runOnUiThread(() -> Toast.makeText(this,
                    success ? "已导出到所选位置" : "导出失败",
                    Toast.LENGTH_SHORT).show());
        }, "lunar-cache-export").start();
    }

    /** 打开：图片看大图、音频就地播放、视频全屏播放。 */
    private void open(MediaCache.Entry entry) {
        File file = entry.file;
        if (file == null || !file.isFile()) {
            Toast.makeText(this, "文件已不存在，列表将刷新", Toast.LENGTH_SHORT).show();
            render();
            return;
        }
        switch (entry.kind) {
            case IMAGE:
                showImage(file);
                break;
            case AUDIO:
                togglePlayer(file);
                break;
            case VIDEO:
                showVideo(file);
                break;
            default:
                Toast.makeText(this, "该类型暂不支持预览，可导出后用其它应用打开",
                        Toast.LENGTH_SHORT).show();
                break;
        }
    }

    private void showImage(File file) {
        Dialog dialog = new Dialog(this, android.R.style.Theme_Black_NoTitleBar_Fullscreen);
        FrameLayout container = new FrameLayout(this);
        container.setBackgroundColor(Color.BLACK);
        ImageView image = new ImageView(this);
        image.setAdjustViewBounds(true);
        image.setScaleType(ImageView.ScaleType.FIT_CENTER);
        BitmapFactory.Options options = new BitmapFactory.Options();
        options.inSampleSize = 2;
        image.setImageBitmap(BitmapFactory.decodeFile(file.getAbsolutePath(), options));
        container.addView(image, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));
        container.setOnClickListener(v -> dialog.dismiss());
        dialog.setContentView(container);
        dialog.show();
    }

    private void togglePlayer(File file) {
        if (player != null) {
            stopPlayer();
            return;
        }
        MediaPlayer next = new MediaPlayer();
        try {
            next.setDataSource(file.getAbsolutePath());
            next.setOnCompletionListener(completed -> stopPlayer());
            next.setOnErrorListener((failed, what, extra) -> {
                stopPlayer();
                return true;
            });
            next.prepare();
            next.start();
            player = next;
            Toast.makeText(this, "正在播放：" + file.getName(), Toast.LENGTH_SHORT).show();
        } catch (Exception e) {
            stopPlayer();
            Toast.makeText(this, "播放失败：" + Io.describe(e), Toast.LENGTH_SHORT).show();
        }
    }

    private void stopPlayer() {
        MediaPlayer current = player;
        player = null;
        if (current == null) return;
        try {
            current.stop();
        } catch (RuntimeException ignored) {
            // 尚未开始
        }
        current.release();
    }

    private void showVideo(File file) {
        Dialog dialog = new Dialog(this, android.R.style.Theme_Black_NoTitleBar_Fullscreen);
        FrameLayout container = new FrameLayout(this);
        container.setBackgroundColor(Color.BLACK);
        VideoView video = new VideoView(this);
        MediaController controller = new MediaController(this);
        controller.setAnchorView(video);
        video.setMediaController(controller);
        video.setVideoPath(file.getAbsolutePath());
        video.setOnCompletionListener(completed -> dialog.dismiss());
        container.addView(video, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));
        container.setOnClickListener(v -> dialog.dismiss());
        dialog.setContentView(container);
        dialog.show();
        video.start();
    }

    // ==== 小工具 ====

    private LinearLayout card() {
        LinearLayout card = new LinearLayout(this);
        card.setOrientation(LinearLayout.VERTICAL);
        card.setPadding(LunarTheme.dp(this, 14), LunarTheme.dp(this, 12),
                LunarTheme.dp(this, 12), LunarTheme.dp(this, 12));
        card.setBackground(LunarTheme.roundStroke(this, LunarTheme.glass(this), 16,
                LunarTheme.line(this)));
        return card;
    }

    private TextView pill(String label, boolean primary) {
        TextView view = new TextView(this);
        view.setText(label);
        view.setTextSize(TypedValue.COMPLEX_UNIT_SP, 13);
        view.setGravity(Gravity.CENTER);
        view.setPadding(LunarTheme.dp(this, 12), LunarTheme.dp(this, 6),
                LunarTheme.dp(this, 12), LunarTheme.dp(this, 6));
        view.setTextColor(primary ? Color.WHITE : LunarTheme.text2(this));
        view.setBackground(primary
                ? LunarTheme.round(this, LunarTheme.accent(this), 12)
                : LunarTheme.round(this, LunarTheme.fieldBg(this), 12));
        return view;
    }

    private LinearLayout.LayoutParams params(int top, int bottom) {
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        params.topMargin = top;
        params.bottomMargin = bottom;
        return params;
    }

    private static String kindLetter(MediaCache.Kind kind) {
        switch (kind) {
            case IMAGE:
                return "图";
            case AUDIO:
                return "音";
            case VIDEO:
                return "视";
            default:
                return "件";
        }
    }

    private static String mimeOf(MediaCache.Kind kind) {
        switch (kind) {
            case IMAGE:
                return "image/*";
            case AUDIO:
                return "audio/*";
            case VIDEO:
                return "video/*";
            default:
                return "application/octet-stream";
        }
    }
}
