package com.lunarharness.mobile;

import android.content.Context;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.Paint;
import android.graphics.Typeface;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.BufferedReader;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.util.LinkedHashMap;
import java.util.Map;

/**
 * 键帽渲染器：复用桌宠同一套 keymap.json 与 atlas 下的两张静态 WebP 键帽底图，按牌面几何叠字。
 */
final class KeycapRenderer {

    private static final String DESKTOP_DIR = "web/assets/desktoppet/";

    private static final class Plate {
        float cx;
        float cy;
        float angle;
        float wRot;
        float hRot;
        float inset;
    }

    private final Context context;
    private final Map<String, Bitmap> cache = new LinkedHashMap<String, Bitmap>(16, 0.75f, true) {
        @Override
        protected boolean removeEldestEntry(Map.Entry<String, Bitmap> eldest) {
            return size() > 24;
        }
    };
    private boolean loaded;
    private Bitmap baseWide;
    private Bitmap baseNarrow;
    private Plate widePlate;
    private Plate narrowPlate;
    private float fillRatio = 0.8f;
    private int textColor = 0xFF201E26;

    KeycapRenderer(Context context) {
        this.context = context;
    }

    /** 按标签渲染键帽位图；plateName 为空时按字符数自动选择 wide / narrow。 */
    Bitmap render(String label, String plateName) {
        if (label == null || label.isEmpty()) return null;
        if (plateName == null || plateName.isEmpty()) {
            plateName = label.codePointCount(0, label.length()) <= 2 ? "narrow" : "wide";
        }
        String key = plateName + "|" + label;
        Bitmap cached = cache.get(key);
        if (cached != null) return cached;
        if (!ensureLoaded()) return null;

        boolean narrow = "narrow".equals(plateName);
        Plate plate = narrow ? narrowPlate : widePlate;
        Bitmap base = narrow ? baseNarrow : baseWide;
        if (plate == null || base == null) return null;

        Bitmap out = base.copy(Bitmap.Config.ARGB_8888, true);
        if (out == null) return null;
        Canvas canvas = new Canvas(out);
        Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG | Paint.SUBPIXEL_TEXT_FLAG);
        paint.setColor(textColor);
        paint.setTypeface(Typeface.create("monospace", Typeface.BOLD));
        paint.setTextAlign(Paint.Align.CENTER);

        float targetW = plate.wRot * (1f - 2f * plate.inset) * (fillRatio - 0.04f);
        float targetH = plate.hRot * 0.74f;
        float cap = label.codePointCount(0, label.length()) == 1 ? 78f : (narrow ? 64f : 50f);
        paint.setTextSize(cap);
        float measuredW = Math.max(1f, paint.measureText(label));
        Paint.FontMetrics metrics = paint.getFontMetrics();
        float measuredH = Math.max(1f, metrics.descent - metrics.ascent);
        float scale = Math.min(1f, Math.min(targetW / measuredW, targetH / measuredH));
        paint.setTextSize(Math.max(11f, cap * scale));

        metrics = paint.getFontMetrics();
        canvas.save();
        canvas.rotate(plate.angle, plate.cx, plate.cy);
        float baseline = plate.cy - (metrics.ascent + metrics.descent) / 2f;
        canvas.drawText(label, plate.cx, baseline, paint);
        canvas.restore();

        cache.put(key, out);
        return out;
    }

    private boolean ensureLoaded() {
        if (loaded) return true;
        try {
            JSONObject keymap = new JSONObject(readAsset("keymap.json"));
            fillRatio = (float) keymap.optDouble("fill_ratio", 0.8);
            String color = keymap.optString("text_color", "#201E26");
            try {
                textColor = Color.parseColor(color);
            } catch (IllegalArgumentException ignored) {
                textColor = 0xFF201E26;
            }
            JSONObject plates = keymap.getJSONObject("plates");
            JSONObject insets = keymap.optJSONObject("text_inset");
            widePlate = parsePlate(plates.getJSONObject("wide"), insets == null ? null : insets.optJSONArray("wide"));
            narrowPlate = parsePlate(plates.getJSONObject("narrow"), insets == null ? null : insets.optJSONArray("narrow"));
            JSONObject bases = keymap.optJSONObject("bases");
            String wideBase = bases == null ? "atlas/keycap_wide.webp" : bases.optString("wide", "atlas/keycap_wide.webp");
            String narrowBase = bases == null ? "atlas/keycap_narrow.webp" : bases.optString("narrow", "atlas/keycap_narrow.webp");
            baseWide = decodeAsset(wideBase);
            baseNarrow = decodeAsset(narrowBase);
            if (baseWide == null || baseNarrow == null || widePlate == null || narrowPlate == null) {
                return false;
            }
            loaded = true;
            return true;
        } catch (Exception e) {
            return false;
        }
    }

    private Plate parsePlate(JSONObject raw, JSONArray insetArray) {
        Plate plate = new Plate();
        plate.cx = (float) raw.optDouble("cx", 256);
        plate.cy = (float) raw.optDouble("cy", 256);
        plate.angle = (float) raw.optDouble("angle", 0);
        plate.wRot = (float) raw.optDouble("w_rot", raw.optDouble("w", 200));
        plate.hRot = (float) raw.optDouble("h_rot", raw.optDouble("h", 100));
        plate.inset = insetArray != null && insetArray.length() > 0 ? (float) insetArray.optDouble(0, 0) : 0f;
        return plate;
    }

    private String readAsset(String name) throws Exception {
        try (InputStream in = context.getAssets().open(DESKTOP_DIR + name);
             BufferedReader reader = new BufferedReader(new InputStreamReader(in, StandardCharsets.UTF_8))) {
            StringBuilder sb = new StringBuilder();
            String line;
            while ((line = reader.readLine()) != null) sb.append(line).append('\n');
            return sb.toString();
        }
    }

    private Bitmap decodeAsset(String path) {
        try (InputStream in = context.getAssets().open(DESKTOP_DIR + path)) {
            return BitmapFactory.decodeStream(in);
        } catch (Exception e) {
            return null;
        }
    }

    void clear() {
        cache.clear();
    }
}
