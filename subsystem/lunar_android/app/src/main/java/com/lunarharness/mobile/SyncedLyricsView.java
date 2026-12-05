package com.lunarharness.mobile;

import android.content.Context;
import android.graphics.Typeface;
import android.os.Handler;
import android.os.Looper;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.MotionEvent;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;

import java.util.ArrayList;
import java.util.List;

/**
 * 同步歌词视图：按播放位置高亮当前行并居中滚动。
 *
 * 时间轴来自后端强制对齐结果（每行的起唱与结束秒），这里不做任何估算；
 * 用户手动滚动后 4 秒内不抢滚动位置，点击某一行直接跳到该行起唱点。
 */
final class SyncedLyricsView extends ScrollView {

    interface SeekListener {
        void onSeek(double seconds);
    }

    private static final long HOLD_AFTER_TOUCH_MS = 4000;

    private final LinearLayout column;
    private final Handler handler = new Handler(Looper.getMainLooper());
    private final List<TextView> lines = new ArrayList<>();
    private final List<double[]> times = new ArrayList<>();
    private final Runnable clearHold = this::hideHold;

    private String audioUrl = "";
    private SeekListener seekListener;
    private int activeIndex = -1;
    private boolean hold;
    private boolean userTouched;

    SyncedLyricsView(Context context) {
        super(context);
        setVerticalScrollBarEnabled(false);
        setFillViewport(false);
        setOverScrollMode(OVER_SCROLL_NEVER);
        setClipToPadding(false);
        int vertical = LunarTheme.dp(context, 10);
        setPadding(0, vertical, 0, vertical);

        column = new LinearLayout(context);
        column.setOrientation(LinearLayout.VERTICAL);
        addView(column, new LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.WRAP_CONTENT));

        setOnTouchListener((view, event) -> {
            if (event.getActionMasked() == MotionEvent.ACTION_DOWN) {
                userTouched = true;
                hold = true;
                handler.removeCallbacks(clearHold);
                handler.postDelayed(clearHold, HOLD_AFTER_TOUCH_MS);
            } else if (event.getActionMasked() == MotionEvent.ACTION_UP
                    || event.getActionMasked() == MotionEvent.ACTION_CANCEL) {
                userTouched = false;
            }
            return false;
        });
    }

    private void hideHold() {
        if (!userTouched) hold = false;
    }

    String getAudioUrl() {
        return audioUrl;
    }

    /** 绑定一首歌的歌词；同一地址且行数一致时直接复用现有视图。 */
    void bind(String url, List<ChatMessage.LyricLine> lyricLines, SeekListener listener) {
        this.seekListener = listener;
        String next = url == null ? "" : url;
        int count = lyricLines == null ? 0 : lyricLines.size();
        if (next.equals(audioUrl) && count == times.size() && !lines.isEmpty()) return;
        audioUrl = next;
        activeIndex = -1;
        lines.clear();
        times.clear();
        column.removeAllViews();
        if (lyricLines == null || lyricLines.isEmpty()) {
            setVisibility(GONE);
            return;
        }
        setVisibility(VISIBLE);

        for (int index = 0; index < lyricLines.size(); index++) {
            ChatMessage.LyricLine line = lyricLines.get(index);
            TextView item = new TextView(getContext());
            item.setText(line.text);
            item.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12.5f);
            item.setTextColor(LunarTheme.text3(getContext()));
            item.setLineSpacing(LunarTheme.dp(getContext(), 2), 1f);
            item.setPadding(LunarTheme.dp(getContext(), 8), LunarTheme.dp(getContext(), 3),
                    LunarTheme.dp(getContext(), 8), LunarTheme.dp(getContext(), 3));
            final double start = line.start;
            item.setOnClickListener(v -> {
                if (seekListener != null) seekListener.onSeek(start);
            });
            column.addView(item, new LinearLayout.LayoutParams(
                    LinearLayout.LayoutParams.MATCH_PARENT,
                    LinearLayout.LayoutParams.WRAP_CONTENT));
            lines.add(item);
            times.add(new double[]{line.start, line.end});
        }
    }

    /** 更新播放头；只在行变化时改样式与滚动。 */
    void setPlayhead(double seconds) {
        if (lines.isEmpty() || seconds < 0) return;
        int index = indexAt(seconds);
        if (index == activeIndex) return;
        int previous = activeIndex;
        activeIndex = index;
        for (int cursor = 0; cursor < lines.size(); cursor++) {
            TextView item = lines.get(cursor);
            boolean active = cursor == index;
            // 只改字重、颜色与底色：改字号会让行高跳动，滚动跟着抖
            item.setTextColor(active ? LunarTheme.text1(getContext())
                    : LunarTheme.text3(getContext()));
            item.setTypeface(Typeface.DEFAULT, active ? Typeface.BOLD : Typeface.NORMAL);
            item.setAlpha(active ? 1f : (cursor < index ? 0.5f : 0.75f));
            item.setBackground(active ? LunarTheme.accentSoftPill(getContext()) : null);
        }
        if (index >= 0 && !hold) {
            centerOn(index);
        } else if (previous == -1 && index == 0 && !hold) {
            centerOn(0);
        }
    }

    private void centerOn(int index) {
        if (index < 0 || index >= lines.size()) return;
        TextView item = lines.get(index);
        int target = item.getTop() - (getHeight() - item.getHeight()) / 2;
        smoothScrollTo(0, Math.max(0, target));
    }

    private int indexAt(double seconds) {
        if (times.isEmpty() || seconds < times.get(0)[0]) return -1;
        int low = 0;
        int high = times.size() - 1;
        int found = 0;
        while (low <= high) {
            int middle = (low + high) >>> 1;
            if (times.get(middle)[0] <= seconds) {
                found = middle;
                low = middle + 1;
            } else {
                high = middle - 1;
            }
        }
        return found;
    }

    @Override
    protected void onDetachedFromWindow() {
        handler.removeCallbacks(clearHold);
        super.onDetachedFromWindow();
    }

    /** 供外层判断是否需要重建：歌词行数与当前绑定一致时直接复用。 */
    boolean matches(String url, int lineCount) {
        return url != null && url.equals(audioUrl) && lineCount == times.size();
    }

    /** 浮在卡片里的滚动高度上限；超出后内部滚动，不把整条消息撑得过长。 */
    static int preferredHeight(Context context) {
        return LunarTheme.dp(context, 132);
    }
}
