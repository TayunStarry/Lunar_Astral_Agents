package com.lunarharness.mobile;

import android.content.Context;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.ColorFilter;
import android.graphics.Paint;
import android.graphics.Path;
import android.graphics.PixelFormat;
import android.graphics.Rect;
import android.graphics.drawable.Drawable;

/**
 * 原生界面图标。
 *
 * 用 Path 在 24×24 视口里绘制，随 View 尺寸缩放，
 * 避免依赖 FontAwesome / emoji 字体在不同机型上的渲染差异。
 */
final class Icons {

    enum Kind {CHEVRON, SEND, PLUS, WINDOW, SETTINGS, REFRESH, PLAY, IMAGE, FILE, MENU, CHAT, BACK}

    private Icons() {
    }

    static Drawable get(Context context, Kind kind, int color) {
        return new IconDrawable(kind, color);
    }

    private static final class IconDrawable extends Drawable {

        private final Kind kind;
        private final Paint stroke = new Paint(Paint.ANTI_ALIAS_FLAG);
        private final Paint fill = new Paint(Paint.ANTI_ALIAS_FLAG);
        private final Path path = new Path();

        IconDrawable(Kind kind, int color) {
            this.kind = kind;
            stroke.setStyle(Paint.Style.STROKE);
            stroke.setStrokeWidth(2f);
            stroke.setStrokeCap(Paint.Cap.ROUND);
            stroke.setStrokeJoin(Paint.Join.ROUND);
            stroke.setColor(color);
            fill.setStyle(Paint.Style.FILL);
            fill.setColor(color);
        }

        @Override
        public void draw(Canvas canvas) {
            Rect bounds = getBounds();
            if (bounds.isEmpty()) return;
            int save = canvas.save();
            canvas.clipRect(bounds);
            float scale = Math.min(bounds.width(), bounds.height()) / 24f;
            canvas.translate(bounds.exactCenterX(), bounds.exactCenterY());
            canvas.scale(scale, scale);
            canvas.translate(-12f, -12f);
            path.reset();
            switch (kind) {
                case CHEVRON:
                    path.moveTo(9f, 6f);
                    path.lineTo(15f, 12f);
                    path.lineTo(9f, 18f);
                    stroke.setStrokeWidth(1.9f);
                    canvas.drawPath(path, stroke);
                    break;
                case PLUS:
                    path.moveTo(12f, 5.5f);
                    path.lineTo(12f, 18.5f);
                    path.moveTo(5.5f, 12f);
                    path.lineTo(18.5f, 12f);
                    stroke.setStrokeWidth(2f);
                    canvas.drawPath(path, stroke);
                    break;
                case SEND:
                    path.moveTo(3.4f, 20.2f);
                    path.lineTo(21f, 12f);
                    path.lineTo(3.4f, 3.8f);
                    path.lineTo(5.4f, 10.5f);
                    path.lineTo(14.5f, 12f);
                    path.lineTo(5.4f, 13.5f);
                    path.close();
                    canvas.drawPath(path, fill);
                    break;
                case WINDOW:
                    path.addRoundRect(4f, 5.2f, 20f, 18.8f, 3f, 3f, Path.Direction.CW);
                    stroke.setStrokeWidth(1.8f);
                    canvas.drawPath(path, stroke);
                    path.reset();
                    path.moveTo(4.6f, 9.2f);
                    path.lineTo(19.4f, 9.2f);
                    canvas.drawPath(path, stroke);
                    break;
                case SETTINGS:
                    canvas.drawCircle(12f, 12f, 6.2f, stroke);
                    canvas.drawCircle(12f, 12f, 2.3f, stroke);
                    for (int index = 0; index < 8; index++) {
                        double angle = Math.PI / 4 * index;
                        float cos = (float) Math.cos(angle);
                        float sin = (float) Math.sin(angle);
                        path.moveTo(12f + cos * 7.6f, 12f + sin * 7.6f);
                        path.lineTo(12f + cos * 9.6f, 12f + sin * 9.6f);
                    }
                    stroke.setStrokeWidth(1.9f);
                    canvas.drawPath(path, stroke);
                    break;
                case REFRESH:
                    // 圆弧 + 箭头：聊天记录增量刷新
                    path.addArc(4.5f, 4.5f, 19.5f, 19.5f, -50f, 280f);
                    stroke.setStrokeWidth(1.9f);
                    canvas.drawPath(path, stroke);
                    path.reset();
                    path.moveTo(16.4f, 3.6f);
                    path.lineTo(20.2f, 5.2f);
                    path.lineTo(17.6f, 8.4f);
                    canvas.drawPath(path, stroke);
                    break;
                case PLAY:
                    path.moveTo(7.5f, 5f);
                    path.lineTo(19f, 12f);
                    path.lineTo(7.5f, 19f);
                    path.close();
                    canvas.drawPath(path, fill);
                    break;
                case IMAGE:
                    path.addRoundRect(3.5f, 4.5f, 20.5f, 19.5f, 3f, 3f, Path.Direction.CW);
                    stroke.setStrokeWidth(1.7f);
                    canvas.drawPath(path, stroke);
                    path.reset();
                    path.moveTo(6.5f, 16f);
                    path.lineTo(10.5f, 11.5f);
                    path.lineTo(13.4f, 14.6f);
                    path.lineTo(15.6f, 12.2f);
                    path.lineTo(18f, 16f);
                    canvas.drawPath(path, stroke);
                    canvas.drawCircle(15.5f, 9f, 1.5f, fill);
                    break;
                case FILE:
                    path.moveTo(6.5f, 3.5f);
                    path.lineTo(14f, 3.5f);
                    path.lineTo(19f, 8.5f);
                    path.lineTo(19f, 20.5f);
                    path.lineTo(6.5f, 20.5f);
                    path.close();
                    stroke.setStrokeWidth(1.7f);
                    canvas.drawPath(path, stroke);
                    path.reset();
                    path.moveTo(14f, 3.5f);
                    path.lineTo(14f, 8.5f);
                    path.lineTo(19f, 8.5f);
                    canvas.drawPath(path, stroke);
                    break;
                case BACK:
                    path.moveTo(15f, 5.5f);
                    path.lineTo(8.5f, 12f);
                    path.lineTo(15f, 18.5f);
                    stroke.setStrokeWidth(2f);
                    canvas.drawPath(path, stroke);
                    break;
                case MENU:
                    // 三段等长横线：抽屉入口，QQNT 风格的极简菜单
                    stroke.setStrokeWidth(2f);
                    path.moveTo(4.5f, 7f);
                    path.lineTo(19.5f, 7f);
                    path.moveTo(4.5f, 12f);
                    path.lineTo(19.5f, 12f);
                    path.moveTo(4.5f, 17f);
                    path.lineTo(19.5f, 17f);
                    canvas.drawPath(path, stroke);
                    break;
                case CHAT:
                    // 圆角气泡 + 左下尾巴
                    path.addRoundRect(3.8f, 4.6f, 20.2f, 16.4f, 4.2f, 4.2f, Path.Direction.CW);
                    stroke.setStrokeWidth(1.8f);
                    canvas.drawPath(path, stroke);
                    path.reset();
                    path.moveTo(8.2f, 16.2f);
                    path.lineTo(8.2f, 20.2f);
                    path.lineTo(12.4f, 16.2f);
                    canvas.drawPath(path, stroke);
                    break;
                default:
                    break;
            }
            canvas.restoreToCount(save);
        }

        @Override
        public void setAlpha(int alpha) {
            stroke.setAlpha(alpha);
            fill.setAlpha(alpha);
        }

        @Override
        public void setColorFilter(ColorFilter colorFilter) {
            stroke.setColorFilter(colorFilter);
            fill.setColorFilter(colorFilter);
        }

        @Override
        public int getOpacity() {
            return PixelFormat.TRANSLUCENT;
        }

        @Override
        public int getIntrinsicWidth() {
            return 48;
        }

        @Override
        public int getIntrinsicHeight() {
            return 48;
        }
    }

    /** 小圆点（状态指示）：直接返回一个圆形 Drawable。 */
    static Drawable dot(Context context, int color, int sizePx) {
        android.graphics.drawable.GradientDrawable dot = new android.graphics.drawable.GradientDrawable();
        dot.setShape(android.graphics.drawable.GradientDrawable.OVAL);
        dot.setColor(color);
        dot.setSize(sizePx, sizePx);
        return dot;
    }

    static int withAlpha(int color, int alpha) {
        return Color.argb(alpha, Color.red(color), Color.green(color), Color.blue(color));
    }
}
