package com.lunarharness.mobile;

import android.content.Context;
import android.graphics.Bitmap;
import android.graphics.Typeface;
import android.graphics.drawable.Drawable;
import android.media.MediaMetadataRetriever;
import android.text.TextUtils;
import android.util.Log;
import android.util.LruCache;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.widget.BaseAdapter;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.TextView;

import java.io.File;
import java.text.SimpleDateFormat;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Date;
import java.util.HashMap;
import java.util.IdentityHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * 消息列表渲染（QQNT 视觉）。
 *
 * 结构：头像 + 发言人（群聊标签）+ 时间 + 气泡；自己靠右用品牌渐变，
 * 月华 / 琉璃靠左用面板色气泡。图片固定占位尺寸，加载完成后再按比例展开，
 * 避免图片未解码时气泡塌成一条线。
 */
final class MessageAdapter extends BaseAdapter {

    private static final String TAG = "LunarMessageAdapter";
    /** 视频首帧解码线程：与图片加载池分开，避免短视频解码阻塞缩略图。 */
    private static final ExecutorService VIDEO_IO = Executors.newFixedThreadPool(2, runnable -> {
        Thread thread = new Thread(runnable, "lunar-video-thumb");
        thread.setDaemon(true);
        return thread;
    });

    interface Listener {
        void onImage(String url, String label);

        void onVideo(String url);

        void onAudio(String audio);
    }

    private static final SimpleDateFormat TIME_FORMAT =
            new SimpleDateFormat("HH:mm", Locale.CHINA);

    private final Context context;
    private final Listener listener;
    private final List<ChatMessage> items = new ArrayList<>();
    private final int avatarSize;
    private final int maxBubbleWidth;
    private final int maxImageHeight;

    private Bitmap lunarAvatar;
    private Bitmap crystalAvatar;
    private Bitmap userAvatar;
    private String userAvatarName = "";
    private long userAvatarStamp = -1;
    private final Map<String, Bitmap> humanAvatars = new HashMap<>();
    /** 视频首帧缩略图（按地址缓存，最多约 6MB）。 */
    private final LruCache<String, Bitmap> videoFrames =
            new LruCache<String, Bitmap>(6 * 1024 * 1024) {
                @Override
                protected int sizeOf(String key, Bitmap value) {
                    return value.getByteCount();
                }
            };
    private final Map<String, List<ImageView>> videoWaiters = new HashMap<>();
    /** Markdown 渲染结果按消息实例缓存：滚动复用时不重复解析 span。 */
    private final Map<ChatMessage, CharSequence> markdownCache = new IdentityHashMap<>();
    /** 新到达的消息首次绑定时做一次淡入上浮，之后复用不再重播。 */
    private final Set<ChatMessage> entrance = Collections.newSetFromMap(new IdentityHashMap<>());

    MessageAdapter(Context context, Listener listener) {
        this.context = context;
        this.listener = listener;
        this.avatarSize = LunarTheme.dp(context, 38);
        int screen = context.getResources().getDisplayMetrics().widthPixels;
        this.maxBubbleWidth = Math.min((int) (screen * 0.70f), LunarTheme.dp(context, 320));
        this.maxImageHeight = LunarTheme.dp(context, 280);
    }

    /** 整体替换列表；历史图片由调用方先行预取，这里不再重复发起。 */
    void submit(List<ChatMessage> messages) {
        items.clear();
        markdownCache.clear();
        entrance.clear();
        if (messages != null) items.addAll(messages);
        notifyDataSetChanged();
    }

    void append(ChatMessage message) {
        items.add(message);
        entrance.add(message);
        notifyDataSetChanged();
        prefetch(Collections.singletonList(message));
    }

    List<ChatMessage> items() {
        return items;
    }

    /** 称呼或头像变更后强制重取用户头像。 */
    void invalidateAvatars() {
        lunarAvatar = null;
        crystalAvatar = null;
        humanAvatars.clear();
        userAvatar = null;
        userAvatarName = "";
        userAvatarStamp = -1;
        notifyDataSetChanged();
    }

    @Override
    public int getCount() {
        return items.size();
    }

    @Override
    public ChatMessage getItem(int position) {
        return items.get(position);
    }

    @Override
    public long getItemId(int position) {
        return position;
    }

    @Override
    public View getView(int position, View convertView, ViewGroup parent) {
        ChatMessage message = items.get(position);
        String selfName = UserConfig.getUserName(context);
        message.resolveIdentity(selfName);
        boolean self = "self".equals(message.kind);

        LinearLayout row;
        if (convertView instanceof LinearLayout
                && ((LinearLayout) convertView).getChildCount() > 0) {
            row = (LinearLayout) convertView;
            row.removeAllViews();
        } else {
            row = new LinearLayout(context);
            row.setOrientation(LinearLayout.HORIZONTAL);
            row.setPadding(LunarTheme.dp(context, 12), LunarTheme.dp(context, 7),
                    LunarTheme.dp(context, 12), LunarTheme.dp(context, 7));
        }
        row.setGravity(Gravity.TOP | (self ? Gravity.END : Gravity.START));
        // 复用的行可能还挂着上一条消息的入场动画：先复位，避免带着半透明状态重新绑定
        row.animate().cancel();
        row.setAlpha(1f);
        row.setTranslationY(0f);

        ImageView avatar = new ImageView(context);
        LinearLayout.LayoutParams avatarParams =
                new LinearLayout.LayoutParams(avatarSize, avatarSize);
        avatarParams.topMargin = LunarTheme.dp(context, 2);
        avatar.setLayoutParams(avatarParams);
        avatar.setImageBitmap(avatarFor(message));
        avatar.setScaleType(ImageView.ScaleType.CENTER_CROP);
        avatar.setContentDescription(message.displayName);

        LinearLayout body = new LinearLayout(context);
        body.setOrientation(LinearLayout.VERTICAL);
        body.setGravity(self ? Gravity.END : Gravity.START);
        body.setLayoutParams(new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f));

        body.addView(buildMeta(message, self));

        LinearLayout bubble = new LinearLayout(context);
        bubble.setOrientation(LinearLayout.VERTICAL);
        bubble.setPadding(LunarTheme.dp(context, 13), LunarTheme.dp(context, 9),
                LunarTheme.dp(context, 13), LunarTheme.dp(context, 9));
        bubble.setBackground(self
                ? LunarTheme.selfBubble(context)
                : LunarTheme.roundStroke(context, LunarTheme.bubbleOther(context), 12,
                LunarTheme.line(context)));
        bubble.setElevation(LunarTheme.dp(context, 1));
        bubble.setLayoutParams(new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT));

        if (!message.content.isEmpty()) {
            TextView text = new TextView(context);
            text.setTextSize(TypedValue.COMPLEX_UNIT_SP, 15);
            text.setTextColor(self ? 0xFFFFFFFF : LunarTheme.bubbleOtherText(context));
            text.setText(self ? message.content : formattedBody(message));
            text.setLineSpacing(LunarTheme.dp(context, 4), 1f);
            text.setTextIsSelectable(true);
            text.setMaxWidth(maxBubbleWidth - LunarTheme.dp(context, 26));
            bubble.addView(text);
        }

        if (!message.imageSrc.isEmpty()) {
            addImage(bubble, message.imageSrc, message.imageLabel, self);
        }
        for (ChatMessage.Attachment attachment : message.attachments) {
            addAttachment(bubble, attachment, self);
        }
        if (bubble.getChildCount() > 0) {
            body.addView(bubble);
        }

        if (!message.audio.isEmpty() && !message.categories.contains("music")) {
            body.addView(buildAudioReplay(message.audio));
        }

        if (message.categories.contains("music") || !message.musicTitle.isEmpty()) {
            body.addView(buildMusicCard(message));
        }

        if (!message.fileRef.isEmpty()) {
            body.addView(buildFileChip(message.fileLabel.isEmpty() ? message.fileRef : message.fileLabel));
        }

        if ("sending".equals(message.status) || "failed".equals(message.status)) {
            TextView status = new TextView(context);
            status.setTextSize(TypedValue.COMPLEX_UNIT_SP, 11);
            status.setTextColor("failed".equals(message.status)
                    ? LunarTheme.danger(context) : LunarTheme.text3(context));
            status.setText("failed".equals(message.status) ? "发送失败" : "发送中…");
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                    LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
            params.topMargin = LunarTheme.dp(context, 3);
            params.rightMargin = LunarTheme.dp(context, 2);
            body.addView(status, params);
        }

        if (self) {
            row.addView(body);
            row.addView(avatar);
        } else {
            row.addView(avatar);
            row.addView(body);
        }
        if (entrance.remove(message)) {
            row.setAlpha(0f);
            row.setTranslationY(LunarTheme.dp(context, 8));
            row.animate().alpha(1f).translationY(0f).setDuration(180).start();
        }
        return row;
    }

    // ==== 元信息 ====

    private View buildMeta(ChatMessage message, boolean self) {
        LinearLayout meta = new LinearLayout(context);
        meta.setOrientation(LinearLayout.HORIZONTAL);
        meta.setGravity(Gravity.CENTER_VERTICAL | (self ? Gravity.END : Gravity.START));
        meta.setPadding(LunarTheme.dp(context, 2), 0, LunarTheme.dp(context, 2),
                LunarTheme.dp(context, 5));

        TextView name = new TextView(context);
        name.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        name.setTextColor(LunarTheme.text2(context));
        name.setText(message.displayName);
        meta.addView(name);

        if (!message.sourceGroup.isEmpty()) {
            TextView group = new TextView(context);
            group.setText("群 · " + message.sourceGroup);
            group.setTextSize(TypedValue.COMPLEX_UNIT_SP, 10);
            group.setTextColor(LunarTheme.accent(context));
            group.setPadding(LunarTheme.dp(context, 7), LunarTheme.dp(context, 2),
                    LunarTheme.dp(context, 7), LunarTheme.dp(context, 2));
            group.setBackground(LunarTheme.accentSoftPill(context));
            LinearLayout.LayoutParams groupParams = new LinearLayout.LayoutParams(
                    LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
            groupParams.leftMargin = LunarTheme.dp(context, 6);
            meta.addView(group, groupParams);
        }

        TextView time = new TextView(context);
        time.setTextSize(TypedValue.COMPLEX_UNIT_SP, 11);
        time.setTextColor(LunarTheme.text3(context));
        time.setText(formatTime(message.timestamp));
        LinearLayout.LayoutParams timeParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        timeParams.leftMargin = LunarTheme.dp(context, 6);
        meta.addView(time, timeParams);
        return meta;
    }

    private static String formatTime(long timestamp) {
        if (timestamp <= 0) return "";
        synchronized (TIME_FORMAT) {
            return TIME_FORMAT.format(new Date(timestamp));
        }
    }

    // ==== 预取与缓存 ====

    private CharSequence formattedBody(ChatMessage message) {
        CharSequence cached = markdownCache.get(message);
        if (cached == null) {
            cached = Markdown.format(context, message.content);
            markdownCache.put(message, cached);
        }
        return cached;
    }

    /** 提前拉取图片缩略图：列表绑定阶段即可拿到真实尺寸，滚动时不再临时撑高。 */
    private void prefetch(List<ChatMessage> messages) {
        if (messages == null || messages.isEmpty()) return;
        Set<String> urls = new LinkedHashSet<>();
        int side = imageThumbSide();
        for (ChatMessage message : messages) collectThumbUrls(message, side, urls);
        if (urls.isEmpty()) return;
        int width = imageWidth();
        for (String url : urls) MediaLoader.preload(url, width, null);
    }

    /** 收集一条消息里需要展示的图片缩略图地址（正文图与附件图）。 */
    static void collectThumbUrls(ChatMessage message, int side, Set<String> out) {
        if (message == null) return;
        if (!message.imageSrc.isEmpty()) {
            out.add(MediaUrls.thumbnail(resolveMediaUrl(message.imageSrc), side));
        }
        for (ChatMessage.Attachment attachment : message.attachments) {
            if ("image".equals(attachment.type) && !attachment.src.isEmpty()) {
                out.add(MediaUrls.thumbnail(resolveMediaUrl(attachment.src), side));
            }
        }
    }

    // ==== 媒体 ====

    private void addImage(LinearLayout bubble, String rawUrl, String label, boolean self) {
        final String url = resolveMediaUrl(rawUrl);
        int width = imageWidth();
        final String thumbUrl = MediaUrls.thumbnail(url, imageThumbSide());
        // 预取或上次绑定已经知道真实宽高：直接按最终比例占位，图片到达时不再撑高列表
        int[] known = MediaLoader.knownSize(thumbUrl);
        final boolean instant = known != null;
        int height = known != null ? imageHeight(width, known[0], known[1])
                : Math.round(width * 0.62f);

        FrameLayout frame = new FrameLayout(context);
        frame.setBackground(LunarTheme.round(context, LunarTheme.fieldBg(context), 12));
        frame.setClipToOutline(true);
        frame.setTag(thumbUrl);

        ImageView image = new ImageView(context);
        image.setScaleType(ImageView.ScaleType.FIT_CENTER);
        frame.addView(image, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));

        TextView placeholder = new TextView(context);
        placeholder.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        placeholder.setTextColor(LunarTheme.text3(context));
        placeholder.setText("图片");
        placeholder.setGravity(Gravity.CENTER);
        frame.addView(placeholder, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));

        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(width, height);
        params.topMargin = LunarTheme.dp(context, 4);
        bubble.addView(frame, params);

        final String caption = label == null || label.isEmpty() ? "图片" : label;
        // 列表只拉缩略图；点开后才按原图地址加载全尺寸
        frame.setOnClickListener(v -> listener.onImage(url, caption));

        MediaLoader.loadAsync(thumbUrl, width, (drawable, decodedWidth, decodedHeight) -> frame.post(() -> {
            if (!thumbUrl.equals(frame.getTag())) return;
            if (drawable == null && !thumbUrl.equals(url)) {
                // 缩略图端点不可用时回退原图，避免旧服务端上图片直接空白
                frame.setTag(url);
                MediaLoader.loadAsync(url, width, (full, fullWidth, fullHeight) -> frame.post(() -> {
                    if (!url.equals(frame.getTag())) return;
                    applyImage(frame, image, placeholder, width, full, fullWidth, fullHeight, false);
                }));
                return;
            }
            applyImage(frame, image, placeholder, width, drawable,
                    decodedWidth, decodedHeight, instant);
        }));
    }

    /** 图片加载完成后按比例展开气泡，并启动 GIF / 动态 WebP。 */
    private void applyImage(FrameLayout frame, ImageView image, TextView placeholder,
                            int width, Drawable drawable, int decodedWidth, int decodedHeight,
                            boolean instant) {
        if (drawable == null) {
            placeholder.setText("图片加载失败");
            return;
        }
        int height = imageHeight(width, decodedWidth, decodedHeight);
        ViewGroup.LayoutParams current = frame.getLayoutParams();
        if (current.height != height) {
            current.height = height;
            frame.setLayoutParams(current);
        }
        image.setImageDrawable(drawable);
        if (instant) {
            image.setAlpha(1f);
        } else {
            // 首次解码完成时淡入，避免硬切；已预热的图片直接显示，不重复闪烁
            image.setAlpha(0f);
            image.animate().alpha(1f).setDuration(160).start();
        }
        MediaLoader.startIfAnimated(drawable);
        placeholder.setVisibility(View.GONE);
    }

    /** 列表内图片的展示宽度（气泡减去内边距）。 */
    int imageWidth() {
        return maxBubbleWidth - LunarTheme.dp(context, 26);
    }

    /** 缩略图请求长边：与展示宽度一致，避免下载后再大幅缩放。 */
    int imageThumbSide() {
        int width = imageWidth();
        return Math.max(120, Math.min(width, 720));
    }

    private int imageHeight(int width, int sourceWidth, int sourceHeight) {
        int safeWidth = Math.max(1, sourceWidth);
        return Math.min(maxImageHeight,
                Math.max(LunarTheme.dp(context, 72),
                        Math.round(width * sourceHeight / (float) safeWidth)));
    }

    private void addVideo(LinearLayout bubble, String rawUrl) {
        final String url = resolveMediaUrl(rawUrl);
        int width = maxBubbleWidth - LunarTheme.dp(context, 26);
        FrameLayout frame = new FrameLayout(context);
        frame.setBackground(LunarTheme.round(context, LunarTheme.fieldBg(context), 12));
        frame.setClipToOutline(true);

        // 首帧缩略图：解码完成后替换占位；点击仍由整套视频预览承载
        ImageView thumb = new ImageView(context);
        thumb.setScaleType(ImageView.ScaleType.CENTER_CROP);
        frame.addView(thumb, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));
        Bitmap cached = videoFrames.get(url);
        if (cached != null) thumb.setImageBitmap(cached);
        else loadVideoFrame(url, thumb, width);

        ImageView icon = new ImageView(context);
        icon.setImageDrawable(Icons.get(context, Icons.Kind.PLAY, 0xFFFFFFFF));
        icon.setBackground(LunarTheme.accentPill(context));
        int iconSize = LunarTheme.dp(context, 34);
        FrameLayout.LayoutParams iconParams = new FrameLayout.LayoutParams(iconSize, iconSize,
                Gravity.CENTER);
        int inner = LunarTheme.dp(context, 9);
        icon.setPadding(inner, inner, inner, inner);
        frame.addView(icon, iconParams);

        TextView hint = new TextView(context);
        hint.setText("视频 · 点击播放");
        hint.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        hint.setTextColor(0xFFFFFFFF);
        hint.setShadowLayer(LunarTheme.dp(context, 2), 0, 1, 0xCC000000);
        hint.setGravity(Gravity.CENTER);
        FrameLayout.LayoutParams hintParams = new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.WRAP_CONTENT, FrameLayout.LayoutParams.WRAP_CONTENT,
                Gravity.BOTTOM | Gravity.CENTER_HORIZONTAL);
        hintParams.bottomMargin = LunarTheme.dp(context, 10);
        frame.addView(hint, hintParams);

        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                width, Math.round(width * 0.56f));
        params.topMargin = LunarTheme.dp(context, 6);
        bubble.addView(frame, params);
        frame.setOnClickListener(v -> listener.onVideo(url));
    }

    /** 异步读取视频首帧；失败时保留图标占位，不影响点击播放。 */
    private void loadVideoFrame(String url, ImageView target, int maxWidth) {
        synchronized (videoWaiters) {
            List<ImageView> waiting = videoWaiters.get(url);
            if (waiting != null) {
                waiting.add(target);
                return;
            }
            waiting = new ArrayList<>();
            waiting.add(target);
            videoWaiters.put(url, waiting);
        }
        LocalGateway gateway = LocalGateway.current();
        String source = gateway == null ? null : gateway.url(url);
        if (source == null) {
            synchronized (videoWaiters) {
                videoWaiters.remove(url);
            }
            return;
        }
        VIDEO_IO.execute(() -> {
            Bitmap frame = null;
            MediaMetadataRetriever retriever = new MediaMetadataRetriever();
            try {
                retriever.setDataSource(source, new HashMap<>());
                frame = retriever.getFrameAtTime(0, MediaMetadataRetriever.OPTION_CLOSEST_SYNC);
            } catch (Exception e) {
                Log.w(TAG, "视频首帧读取失败: " + url, e);
            } finally {
                try {
                    retriever.release();
                } catch (Exception ignored) {
                    // 已释放
                }
            }
            if (frame != null) {
                Bitmap scaled = scaleDown(frame, maxWidth);
                if (scaled != frame) frame.recycle();
                frame = scaled;
                videoFrames.put(url, frame);
            }
            List<ImageView> targets;
            synchronized (videoWaiters) {
                targets = videoWaiters.remove(url);
            }
            if (frame != null && targets != null) {
                final Bitmap result = frame;
                for (ImageView view : targets) {
                    view.post(() -> view.setImageBitmap(result));
                }
            }
        });
    }

    private static Bitmap scaleDown(Bitmap source, int maxWidth) {
        if (source == null || maxWidth <= 0) return source;
        int width = source.getWidth();
        if (width <= maxWidth) return source;
        int height = Math.max(1, Math.round(source.getHeight() * maxWidth / (float) width));
        return Bitmap.createScaledBitmap(source, maxWidth, height, true);
    }

    private void addAttachment(LinearLayout bubble, ChatMessage.Attachment attachment, boolean self) {
        switch (attachment.type) {
            case "image":
                if (!attachment.src.isEmpty()) {
                    addImage(bubble, attachment.src,
                            attachment.label.isEmpty() ? "图片" : attachment.label, self);
                }
                break;
            case "video":
                if (!attachment.src.isEmpty()) addVideo(bubble, attachment.src);
                break;
            case "audio":
                if (!attachment.src.isEmpty()) {
                    bubble.addView(buildAudioReplay(attachment.src));
                } else {
                    bubble.addView(buildVoiceTranscript(attachment));
                }
                break;
            case "file":
                bubble.addView(buildFileChip(attachment.label.isEmpty() ? "文件" : attachment.label));
                break;
            default:
                break;
        }
    }

    private View buildVoiceTranscript(ChatMessage.Attachment attachment) {
        LinearLayout wrap = new LinearLayout(context);
        wrap.setOrientation(LinearLayout.VERTICAL);
        wrap.setPadding(LunarTheme.dp(context, 10), LunarTheme.dp(context, 8),
                LunarTheme.dp(context, 10), LunarTheme.dp(context, 8));
        wrap.setBackground(LunarTheme.round(context, LunarTheme.fieldBg(context), 8));
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        params.topMargin = LunarTheme.dp(context, 6);
        wrap.setLayoutParams(params);

        TextView head = new TextView(context);
        head.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        head.setTextColor(LunarTheme.text2(context));
        head.setText("语音 · " + (attachment.label.isEmpty() ? "转写" : attachment.label));
        wrap.addView(head);

        TextView text = new TextView(context);
        text.setTextSize(TypedValue.COMPLEX_UNIT_SP, 14);
        text.setTextColor(LunarTheme.text1(context));
        text.setText(attachment.text.isEmpty() ? "（这段语音没有可用的转写文本）" : attachment.text);
        text.setTextIsSelectable(true);
        text.setMaxWidth(maxBubbleWidth - LunarTheme.dp(context, 46));
        LinearLayout.LayoutParams textParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        textParams.topMargin = LunarTheme.dp(context, 2);
        wrap.addView(text, textParams);
        return wrap;
    }

    private View buildFileChip(String label) {
        LinearLayout chip = new LinearLayout(context);
        chip.setOrientation(LinearLayout.HORIZONTAL);
        chip.setGravity(Gravity.CENTER_VERTICAL);
        chip.setPadding(LunarTheme.dp(context, 10), LunarTheme.dp(context, 8),
                LunarTheme.dp(context, 10), LunarTheme.dp(context, 8));
        chip.setBackground(LunarTheme.round(context, LunarTheme.fieldBg(context), 8));

        ImageView icon = new ImageView(context);
        icon.setImageDrawable(Icons.get(context, Icons.Kind.IMAGE, LunarTheme.accent(context)));
        chip.addView(icon, new LinearLayout.LayoutParams(
                LunarTheme.dp(context, 18), LunarTheme.dp(context, 18)));

        TextView name = new TextView(context);
        name.setTextSize(TypedValue.COMPLEX_UNIT_SP, 13);
        name.setTextColor(LunarTheme.text1(context));
        name.setText(TextUtils.isEmpty(label) ? "附件" : label);
        name.setMaxWidth(maxBubbleWidth - LunarTheme.dp(context, 60));
        name.setSingleLine(true);
        name.setEllipsize(TextUtils.TruncateAt.MIDDLE);
        LinearLayout.LayoutParams nameParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        nameParams.leftMargin = LunarTheme.dp(context, 8);
        chip.addView(name, nameParams);
        return chip;
    }

    private View buildAudioReplay(String audio) {
        LinearLayout button = new LinearLayout(context);
        button.setOrientation(LinearLayout.HORIZONTAL);
        button.setGravity(Gravity.CENTER_VERTICAL);
        button.setPadding(LunarTheme.dp(context, 11), LunarTheme.dp(context, 7),
                LunarTheme.dp(context, 13), LunarTheme.dp(context, 7));
        button.setBackground(LunarTheme.accentSoftPill(context));

        ImageView icon = new ImageView(context);
        icon.setImageDrawable(Icons.get(context, Icons.Kind.PLAY, LunarTheme.accent(context)));
        button.addView(icon, new LinearLayout.LayoutParams(
                LunarTheme.dp(context, 13), LunarTheme.dp(context, 13)));

        TextView label = new TextView(context);
        label.setTextSize(TypedValue.COMPLEX_UNIT_SP, 13);
        label.setTextColor(LunarTheme.accent(context));
        label.setText("重播语音");
        LinearLayout.LayoutParams labelParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        labelParams.leftMargin = LunarTheme.dp(context, 6);
        button.addView(label, labelParams);

        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        params.topMargin = LunarTheme.dp(context, 6);
        button.setLayoutParams(params);
        button.setOnClickListener(v -> listener.onAudio(audio));
        return button;
    }

    private View buildMusicCard(ChatMessage message) {
        LinearLayout card = new LinearLayout(context);
        card.setOrientation(LinearLayout.HORIZONTAL);
        card.setGravity(Gravity.CENTER_VERTICAL);
        card.setPadding(LunarTheme.dp(context, 12), LunarTheme.dp(context, 12),
                LunarTheme.dp(context, 12), LunarTheme.dp(context, 12));
        card.setBackground(LunarTheme.roundStroke(context, LunarTheme.panel(context), 12,
                LunarTheme.line(context)));
        card.setElevation(LunarTheme.dp(context, 1));
        int cardWidth = Math.min(maxBubbleWidth, LunarTheme.dp(context, 270));
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
                cardWidth, LinearLayout.LayoutParams.WRAP_CONTENT);
        params.topMargin = LunarTheme.dp(context, 7);
        card.setLayoutParams(params);

        ImageView play = new ImageView(context);
        play.setImageDrawable(Icons.get(context, Icons.Kind.PLAY, 0xFFFFFFFF));
        play.setBackground(LunarTheme.accentPill(context));
        int size = LunarTheme.dp(context, 36);
        play.setPadding(LunarTheme.dp(context, 10), LunarTheme.dp(context, 10),
                LunarTheme.dp(context, 10), LunarTheme.dp(context, 10));
        card.addView(play, new LinearLayout.LayoutParams(size, size));

        LinearLayout text = new LinearLayout(context);
        text.setOrientation(LinearLayout.VERTICAL);
        LinearLayout.LayoutParams textParams = new LinearLayout.LayoutParams(
                0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        textParams.leftMargin = LunarTheme.dp(context, 10);
        card.addView(text, textParams);

        TextView title = new TextView(context);
        title.setTextSize(TypedValue.COMPLEX_UNIT_SP, 14);
        title.setTextColor(LunarTheme.text1(context));
        title.setTypeface(Typeface.DEFAULT_BOLD);
        title.setSingleLine(true);
        title.setEllipsize(TextUtils.TruncateAt.END);
        title.setText("《" + (message.musicTitle.isEmpty() ? "月华演奏曲" : message.musicTitle) + "》");
        text.addView(title);

        TextView meta = new TextView(context);
        meta.setTextSize(TypedValue.COMPLEX_UNIT_SP, 11);
        meta.setTextColor(LunarTheme.text3(context));
        meta.setSingleLine(true);
        StringBuilder line = new StringBuilder();
        if (message.musicDuration > 0) line.append(formatDuration(message.musicDuration));
        if (!message.musicSummary.isEmpty()) {
            if (line.length() > 0) line.append(" · ");
            line.append(message.musicSummary);
        }
        if (line.length() == 0) line.append("月华演奏曲");
        meta.setText(line.toString());
        LinearLayout.LayoutParams metaParams = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        metaParams.topMargin = LunarTheme.dp(context, 3);
        text.addView(meta, metaParams);

        card.setOnClickListener(v -> listener.onAudio(message.audio));
        return card;
    }

    private static String formatDuration(double seconds) {
        int total = (int) Math.round(seconds);
        return String.format(Locale.CHINA, "%d:%02d", total / 60, total % 60);
    }

    /** 相对路径统一补成后端读取地址；data / http 原样保留。 */
    static String resolveMediaUrl(String raw) {
        if (raw == null) return "";
        String value = raw.trim();
        if (value.isEmpty()) return "";
        if (value.startsWith("data:") || value.startsWith("http://") || value.startsWith("https://")
                || value.startsWith("/")) {
            return value;
        }
        return "/file/read/" + value.replaceAll("^\\.?/", "");
    }

    // ==== 头像 ====

    private Bitmap avatarFor(ChatMessage message) {
        int size = LunarTheme.dp(context, 38) * 2;
        switch (message.kind) {
            case "crystal":
                if (crystalAvatar == null) {
                    crystalAvatar = LunarTheme.circle(
                            LunarTheme.memberAvatar(context, true), size);
                }
                return crystalAvatar;
            case "self":
                return currentUserAvatar();
            case "human":
                Bitmap cached = humanAvatars.get(message.displayName);
                if (cached == null) {
                    Bitmap remote = Avatars.bitmap(context, message.displayName);
                    cached = LunarTheme.circle(remote != null
                                    ? remote
                                    : LunarTheme.initialAvatar(message.displayName, size),
                            size);
                    if (humanAvatars.size() > 40) humanAvatars.clear();
                    humanAvatars.put(message.displayName, cached);
                }
                return cached;
            default:
                if (lunarAvatar == null) {
                    lunarAvatar = LunarTheme.circle(
                            LunarTheme.memberAvatar(context, false), size);
                }
                return lunarAvatar;
        }
    }

    private Bitmap currentUserAvatar() {
        String name = UserConfig.getUserName(context);
        File file = UserConfig.userAvatarFile(context, name);
        long stamp = file.isFile() ? file.lastModified() : 0;
        if (userAvatar == null || !name.equals(userAvatarName) || stamp != userAvatarStamp) {
            userAvatarName = name;
            userAvatarStamp = stamp;
            userAvatar = LunarTheme.userAvatar(context, name, LunarTheme.dp(context, 38) * 2);
        }
        return userAvatar;
    }
}
