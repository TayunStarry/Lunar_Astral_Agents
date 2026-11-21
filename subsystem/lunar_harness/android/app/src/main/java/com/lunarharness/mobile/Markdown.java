package com.lunarharness.mobile;

import android.content.Context;
import android.graphics.Color;
import android.text.SpannableStringBuilder;
import android.text.Spanned;
import android.text.style.BackgroundColorSpan;
import android.text.style.RelativeSizeSpan;
import android.text.style.StyleSpan;
import android.text.style.TypefaceSpan;

import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * 助手正文的轻量 Markdown 渲染。
 *
 * 只处理聊天里最常见、对观感影响最大的三类：
 * 围栏代码块、行内代码、加粗。其余内容按原文保留，
 * 不做 HTML / 表格 / 数学公式等重渲染，避免把消息列表拖慢。
 */
final class Markdown {

    private static final Pattern INLINE_CODE = Pattern.compile("`([^`\\n]+)`");
    private static final Pattern BOLD = Pattern.compile("\\*\\*([^*\\n]+)\\*\\*");
    private static final Pattern HEADING = Pattern.compile("(?m)^#{1,6}\\s+");

    private Markdown() {
    }

    static CharSequence format(Context context, String raw, boolean self) {
        if (raw == null || raw.isEmpty()) return "";
        int bodyColor = self ? Color.WHITE : LunarTheme.text1(context);
        int codeBackground = self ? 0x26FFFFFF : LunarTheme.fieldBg(context);
        SpannableStringBuilder out = new SpannableStringBuilder();
        int cursor = 0;
        while (true) {
            int start = raw.indexOf("```", cursor);
            if (start < 0) {
                appendInline(out, raw.substring(cursor), codeBackground);
                break;
            }
            appendInline(out, raw.substring(cursor, start), codeBackground);
            int end = raw.indexOf("```", start + 3);
            String code = end < 0 ? raw.substring(start + 3) : raw.substring(start + 3, end);
            int newline = code.indexOf('\n');
            if (newline >= 0 && newline <= 24) {
                // 去掉语言标记（```json），正文从下一行开始
                code = code.substring(newline + 1);
            }
            if (out.length() > 0 && out.charAt(out.length() - 1) != '\n') out.append('\n');
            int codeStart = out.length();
            out.append(code.trim());
            int codeEnd = out.length();
            if (codeEnd > codeStart) {
                out.setSpan(new TypefaceSpan("monospace"), codeStart, codeEnd,
                        Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
                out.setSpan(new BackgroundColorSpan(codeBackground), codeStart, codeEnd,
                        Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
                out.setSpan(new RelativeSizeSpan(0.9f), codeStart, codeEnd,
                        Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
            }
            out.append('\n');
            if (end < 0) break;
            cursor = end + 3;
        }
        // 去掉尾部多余空行，保持气泡紧凑
        while (out.length() > 0 && out.charAt(out.length() - 1) == '\n') {
            out.delete(out.length() - 1, out.length());
        }
        return out;
    }

    private static void appendInline(SpannableStringBuilder out, String text, int codeBackground) {
        if (text.isEmpty()) return;
        int base = out.length();
        String value = HEADING.matcher(text).replaceAll("");
        out.append(value);

        Matcher bold = BOLD.matcher(value);
        while (bold.find()) {
            int start = base + bold.start(1);
            int end = base + bold.end(1);
            out.setSpan(new StyleSpan(android.graphics.Typeface.BOLD), start, end,
                    Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
        }
        Matcher code = INLINE_CODE.matcher(value);
        while (code.find()) {
            int start = base + code.start(1);
            int end = base + code.end(1);
            out.setSpan(new TypefaceSpan("monospace"), start, end,
                    Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
            out.setSpan(new BackgroundColorSpan(codeBackground), start, end,
                    Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
        }
    }
}
