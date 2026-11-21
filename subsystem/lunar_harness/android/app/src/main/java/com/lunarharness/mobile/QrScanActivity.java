package com.lunarharness.mobile;

import android.Manifest;
import android.app.Activity;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.ImageFormat;
import android.graphics.Matrix;
import android.graphics.Paint;
import android.graphics.Path;
import android.graphics.RectF;
import android.graphics.SurfaceTexture;
import android.hardware.camera2.CameraCaptureSession;
import android.hardware.camera2.CameraCharacteristics;
import android.hardware.camera2.CameraDevice;
import android.hardware.camera2.CameraManager;
import android.hardware.camera2.CaptureRequest;
import android.hardware.camera2.params.StreamConfigurationMap;
import android.media.Image;
import android.media.ImageReader;
import android.os.Bundle;
import android.os.Handler;
import android.os.HandlerThread;
import android.util.Log;
import android.util.Size;
import android.view.Gravity;
import android.view.Surface;
import android.view.TextureView;
import android.view.View;
import android.view.ViewGroup;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.TextView;
import android.widget.Toast;

import com.google.zxing.BarcodeFormat;
import com.google.zxing.BinaryBitmap;
import com.google.zxing.DecodeHintType;
import com.google.zxing.MultiFormatReader;
import com.google.zxing.PlanarYUVLuminanceSource;
import com.google.zxing.Result;
import com.google.zxing.common.HybridBinarizer;

import java.nio.ByteBuffer;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.atomic.AtomicBoolean;

/**
 * 扫码连接页：Camera2 预览 + ZXing 逐帧解码。
 *
 * 电脑端控制台「局域网共享」展示的二维码内容就是接入地址（https://ip:port），
 * 扫到后原样回传，由设置页规范化后填入。
 *
 * 解码放在独立线程并做 2 倍下采样：相机回调只负责拷贝亮度平面，
 * 不会因为解码卡住而丢帧，抬手即可识别，无需刻意对准。
 */
public final class QrScanActivity extends Activity implements TextureView.SurfaceTextureListener {

    static final String EXTRA_RESULT = "qr-result";

    private static final String TAG = "LunarQrScan";
    private static final int REQUEST_CAMERA_PERMISSION = 41;
    /** 解码节流：约 12 帧/秒，既保证灵敏又不会把 CPU 打满。 */
    private static final long DECODE_INTERVAL_MS = 80;
    private static final int ACCENT_COLOR = 0xFF0099FF;

    private TextureView textureView;
    private ScanOverlay overlay;
    private CameraDevice camera;
    private CameraCaptureSession session;
    private ImageReader reader;
    private Size previewSize;
    private HandlerThread cameraThread;
    private Handler cameraHandler;
    /** 解码线程与相机线程分离，避免解码阻塞取帧。 */
    private final ExecutorService decoder = Executors.newSingleThreadExecutor(runnable -> {
        Thread thread = new Thread(runnable, "lunar-qr-decode");
        thread.setDaemon(true);
        return thread;
    });
    private final AtomicBoolean decoding = new AtomicBoolean(false);
    private final MultiFormatReader zxing = new MultiFormatReader();
    private final Map<DecodeHintType, Object> hints = new EnumMap<>(DecodeHintType.class);

    private volatile byte[] latestLuminance;
    private volatile int latestWidth;
    private volatile int latestHeight;
    private long lastDecodeAt;
    private volatile boolean delivered;

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        hints.put(DecodeHintType.TRY_HARDER, Boolean.TRUE);
        hints.put(DecodeHintType.POSSIBLE_FORMATS, new ArrayList<>(Arrays.asList(BarcodeFormat.QR_CODE)));
        buildUi();
        cameraThread = new HandlerThread("lunar-qr");
        cameraThread.start();
        cameraHandler = new Handler(cameraThread.getLooper());
    }

    // ==== 界面（与网页端同一套蓝色系视觉） ====

    private void buildUi() {
        FrameLayout root = new FrameLayout(this);
        root.setBackgroundColor(Color.BLACK);

        textureView = new TextureView(this);
        textureView.setSurfaceTextureListener(this);
        root.addView(textureView, new FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));

        overlay = new ScanOverlay(this);
        root.addView(overlay, new FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));

        root.addView(buildTopBar(), new FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT, Gravity.TOP));

        TextView hint = new TextView(this);
        hint.setText("无需对准，镜头内出现二维码即自动识别");
        hint.setTextColor(0xFFFFFFFF);
        hint.setTextSize(13);
        hint.setGravity(Gravity.CENTER);
        hint.setPadding(dp(16), dp(9), dp(16), dp(9));
        android.graphics.drawable.GradientDrawable pill = new android.graphics.drawable.GradientDrawable();
        pill.setCornerRadius(dp(18));
        pill.setColor(0xB3000000);
        hint.setBackground(pill);
        FrameLayout.LayoutParams hintParams = new FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT, Gravity.BOTTOM | Gravity.CENTER_HORIZONTAL);
        hintParams.bottomMargin = dp(64);
        root.addView(hint, hintParams);

        setContentView(root);
    }

    private View buildTopBar() {
        LinearLayout bar = new LinearLayout(this);
        bar.setOrientation(LinearLayout.HORIZONTAL);
        bar.setGravity(Gravity.CENTER_VERTICAL);
        bar.setPadding(dp(14), dp(14), dp(14), dp(10));

        TextView back = new TextView(this);
        back.setText("‹ 返回");
        back.setTextColor(0xFFFFFFFF);
        back.setTextSize(15);
        back.setPadding(dp(12), dp(7), dp(12), dp(7));
        android.graphics.drawable.GradientDrawable backBg = new android.graphics.drawable.GradientDrawable();
        backBg.setCornerRadius(dp(16));
        backBg.setColor(0xB3000000);
        back.setBackground(backBg);
        back.setOnClickListener(v -> finish());
        bar.addView(back);

        TextView title = new TextView(this);
        title.setText("扫码连接");
        title.setTextColor(0xFFFFFFFF);
        title.setTextSize(16);
        title.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        title.setGravity(Gravity.CENTER);
        LinearLayout.LayoutParams titleParams = new LinearLayout.LayoutParams(
                0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f);
        bar.addView(title, titleParams);

        // 与左侧返回按钮等宽的占位，保证标题居中
        View spacer = new View(this);
        spacer.setVisibility(View.INVISIBLE);
        bar.addView(spacer, new LinearLayout.LayoutParams(dp(64), dp(1)));
        return bar;
    }

    private int dp(int value) {
        return Math.round(value * getResources().getDisplayMetrics().density);
    }

    @Override
    protected void onResume() {
        super.onResume();
        if (checkSelfPermission(Manifest.permission.CAMERA) != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{Manifest.permission.CAMERA}, REQUEST_CAMERA_PERMISSION);
            return;
        }
        if (textureView.isAvailable()) {
            openCamera();
        } else {
            textureView.setSurfaceTextureListener(this);
        }
    }

    @Override
    protected void onPause() {
        closeCamera();
        super.onPause();
    }

    @Override
    protected void onDestroy() {
        if (cameraThread != null) cameraThread.quitSafely();
        cameraThread = null;
        cameraHandler = null;
        decoder.shutdownNow();
        super.onDestroy();
    }

    @Override
    public void onRequestPermissionsResult(int requestCode, String[] permissions, int[] results) {
        super.onRequestPermissionsResult(requestCode, permissions, results);
        if (requestCode != REQUEST_CAMERA_PERMISSION) return;
        if (results.length > 0 && results[0] == PackageManager.PERMISSION_GRANTED) {
            if (textureView.isAvailable()) openCamera();
        } else {
            Toast.makeText(this, "需要相机权限才能扫码", Toast.LENGTH_LONG).show();
            finish();
        }
    }

    // ==== 相机 ====

    private void openCamera() {
        // 权限未授予或已有一路相机在跑时不再重复打开
        if (checkSelfPermission(Manifest.permission.CAMERA) != PackageManager.PERMISSION_GRANTED) return;
        if (camera != null || reader != null) return;
        CameraManager manager = (CameraManager) getSystemService(CAMERA_SERVICE);
        if (manager == null) {
            Toast.makeText(this, "设备不支持相机", Toast.LENGTH_LONG).show();
            finish();
            return;
        }
        try {
            String cameraId = chooseCamera(manager);
            if (cameraId == null) {
                Toast.makeText(this, "未找到可用摄像头", Toast.LENGTH_LONG).show();
                finish();
                return;
            }
            CameraCharacteristics characteristics = manager.getCameraCharacteristics(cameraId);
            StreamConfigurationMap map = characteristics.get(CameraCharacteristics.SCALER_STREAM_CONFIGURATION_MAP);
            if (map == null || map.getOutputSizes(ImageFormat.YUV_420_888) == null) {
                Toast.makeText(this, "摄像头不支持预览", Toast.LENGTH_LONG).show();
                finish();
                return;
            }
            previewSize = chooseSize(map.getOutputSizes(ImageFormat.YUV_420_888));

            reader = ImageReader.newInstance(previewSize.getWidth(), previewSize.getHeight(),
                    ImageFormat.YUV_420_888, 3);
            reader.setOnImageAvailableListener(this::onFrameAvailable, cameraHandler);

            manager.openCamera(cameraId, new CameraDevice.StateCallback() {
                @Override
                public void onOpened(CameraDevice device) {
                    camera = device;
                    startPreview();
                }

                @Override
                public void onDisconnected(CameraDevice device) {
                    device.close();
                    camera = null;
                }

                @Override
                public void onError(CameraDevice device, int error) {
                    Log.w(TAG, "相机错误: " + error);
                    device.close();
                    camera = null;
                }
            }, cameraHandler);
        } catch (Exception e) {
            Log.w(TAG, "打开摄像头失败", e);
            Toast.makeText(this, "打开摄像头失败：" + e.getMessage(), Toast.LENGTH_LONG).show();
            finish();
        }
    }

    private String chooseCamera(CameraManager manager) throws Exception {
        String fallback = null;
        for (String id : manager.getCameraIdList()) {
            Integer facing = manager.getCameraCharacteristics(id).get(CameraCharacteristics.LENS_FACING);
            if (facing != null && facing == CameraCharacteristics.LENS_FACING_BACK) return id;
            if (fallback == null) fallback = id;
        }
        return fallback;
    }

    /** 选一个 ≤1280 宽、接近 16:9 的预览尺寸：解码负担小、取帧更连续。 */
    private static Size chooseSize(Size[] sizes) {
        Size best = sizes[0];
        double bestScore = Double.MAX_VALUE;
        for (Size size : sizes) {
            double ratio = (double) size.getWidth() / size.getHeight();
            double score = Math.abs(ratio - 16.0 / 9.0) * 2000 + Math.abs(size.getWidth() - 1280);
            if (score < bestScore) {
                bestScore = score;
                best = size;
            }
        }
        return best;
    }

    private void startPreview() {
        SurfaceTexture texture = textureView.getSurfaceTexture();
        if (texture == null || camera == null || reader == null) return;
        try {
            texture.setDefaultBufferSize(previewSize.getWidth(), previewSize.getHeight());
            Surface previewSurface = new Surface(texture);
            CaptureRequest.Builder builder = camera.createCaptureRequest(CameraDevice.TEMPLATE_PREVIEW);
            builder.addTarget(previewSurface);
            builder.addTarget(reader.getSurface());
            try {
                builder.set(CaptureRequest.CONTROL_AF_MODE, CaptureRequest.CONTROL_AF_MODE_CONTINUOUS_PICTURE);
            } catch (IllegalArgumentException ignored) {
                // 少数设备不支持该项，忽略后仍可预览
            }
            List<Surface> surfaces = new ArrayList<>(Arrays.asList(previewSurface, reader.getSurface()));
            camera.createCaptureSession(surfaces, new CameraCaptureSession.StateCallback() {
                @Override
                public void onConfigured(CameraCaptureSession configured) {
                    session = configured;
                    try {
                        session.setRepeatingRequest(builder.build(), null, cameraHandler);
                    } catch (Exception e) {
                        Log.w(TAG, "启动预览失败", e);
                    }
                    configureTransform();
                }

                @Override
                public void onConfigureFailed(CameraCaptureSession failed) {
                    Log.w(TAG, "预览会话配置失败");
                }
            }, cameraHandler);
        } catch (Exception e) {
            Log.w(TAG, "创建预览会话失败", e);
        }
    }

    /** 竖屏使用后置相机时把预览旋转到正向（解码本身与方向无关）。 */
    private void configureTransform() {
        int viewWidth = textureView.getWidth();
        int viewHeight = textureView.getHeight();
        if (viewWidth == 0 || viewHeight == 0 || previewSize == null) return;
        int rotation = getWindowManager().getDefaultDisplay().getRotation();
        Matrix matrix = new Matrix();
        RectF viewRect = new RectF(0, 0, viewWidth, viewHeight);
        RectF bufferRect = new RectF(0, 0, previewSize.getHeight(), previewSize.getWidth());
        float centerX = viewRect.centerX();
        float centerY = viewRect.centerY();
        if (rotation == Surface.ROTATION_90 || rotation == Surface.ROTATION_270) {
            bufferRect.offset(centerX - bufferRect.centerX(), centerY - bufferRect.centerY());
            matrix.setRectToRect(viewRect, bufferRect, Matrix.ScaleToFit.FILL);
            float scale = Math.max((float) viewHeight / previewSize.getHeight(),
                    (float) viewWidth / previewSize.getWidth());
            matrix.postScale(scale, scale, centerX, centerY);
            matrix.postRotate(90 * (rotation - 2), centerX, centerY);
        } else if (rotation == Surface.ROTATION_180) {
            matrix.postRotate(180, centerX, centerY);
        }
        textureView.setTransform(matrix);
    }

    private void closeCamera() {
        if (session != null) {
            session.close();
            session = null;
        }
        if (camera != null) {
            camera.close();
            camera = null;
        }
        if (reader != null) {
            reader.close();
            reader = null;
        }
    }

    // ==== 解码 ====

    private void onFrameAvailable(ImageReader source) {
        Image image = source.acquireLatestImage();
        if (image == null) return;
        try {
            if (delivered) return;
            long now = System.currentTimeMillis();
            if (now - lastDecodeAt < DECODE_INTERVAL_MS) return;
            lastDecodeAt = now;
            // 上一帧还在解码时直接丢弃本帧，保证相机回调始终轻量
            if (decoding.get()) return;
            copyLuminance(image);
            decoding.set(true);
            decoder.execute(() -> {
                try {
                    decodeLatest();
                } finally {
                    decoding.set(false);
                }
            });
        } finally {
            image.close();
        }
    }

    /** 只取 Y 平面并按 2 倍下采样拷贝，640×360 左右足够识别二维码。 */
    private void copyLuminance(Image image) {
        Image.Plane plane = image.getPlanes()[0];
        ByteBuffer buffer = plane.getBuffer();
        int width = image.getWidth();
        int height = image.getHeight();
        int rowStride = plane.getRowStride();
        int pixelStride = Math.max(1, plane.getPixelStride());
        int limit = buffer.limit();
        int outWidth = width / 2;
        int outHeight = height / 2;
        if (outWidth <= 0 || outHeight <= 0) return;

        byte[] luminance = new byte[outWidth * outHeight];
        int step = pixelStride * 2;
        for (int y = 0; y < outHeight; y++) {
            int position = y * 2 * rowStride;
            int rowStart = y * outWidth;
            for (int x = 0; x < outWidth; x++) {
                if (position >= limit) break;
                luminance[rowStart + x] = buffer.get(position);
                position += step;
            }
        }
        latestLuminance = luminance;
        latestWidth = outWidth;
        latestHeight = outHeight;
    }

    private void decodeLatest() {
        byte[] luminance = latestLuminance;
        int width = latestWidth;
        int height = latestHeight;
        if (luminance == null || width <= 0 || height <= 0 || delivered) return;
        PlanarYUVLuminanceSource source =
                new PlanarYUVLuminanceSource(luminance, width, height, 0, 0, width, height, false);
        try {
            Result result = zxing.decode(new BinaryBitmap(new HybridBinarizer(source)), hints);
            String text = result == null ? null : result.getText();
            if (text != null && !text.isEmpty()) deliver(text);
        } catch (Exception ignored) {
            // 当前帧没有识别到二维码，继续下一帧
        }
    }

    private void deliver(String text) {
        if (delivered) return;
        delivered = true;
        runOnUiThread(() -> {
            Intent data = new Intent();
            data.putExtra(EXTRA_RESULT, text);
            setResult(RESULT_OK, data);
            finish();
        });
    }

    // ==== TextureView 回调 ====

    @Override
    public void onSurfaceTextureAvailable(SurfaceTexture surface, int width, int height) {
        // 权限可能还在申请中，交给 onRequestPermissionsResult 打开
        if (checkSelfPermission(Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED) {
            openCamera();
        }
    }

    @Override
    public void onSurfaceTextureSizeChanged(SurfaceTexture surface, int width, int height) {
        configureTransform();
    }

    @Override
    public boolean onSurfaceTextureDestroyed(SurfaceTexture surface) {
        closeCamera();
        return true;
    }

    @Override
    public void onSurfaceTextureUpdated(SurfaceTexture surface) {
        // 预览帧无需处理
    }

    /** 取景遮罩：四周压暗 + 中央蓝色取景角，风格与网页端一致。 */
    private static final class ScanOverlay extends View {

        private final Paint dim = new Paint();
        private final Paint frame = new Paint();
        private final Path corners = new Path();

        ScanOverlay(Activity activity) {
            super(activity);
            dim.setColor(0x8C000000);
            frame.setColor(ACCENT_COLOR);
            frame.setStyle(Paint.Style.STROKE);
            frame.setStrokeWidth(dp(3));
            frame.setStrokeCap(Paint.Cap.ROUND);
            frame.setAntiAlias(true);
        }

        private float dp(int value) {
            return value * getResources().getDisplayMetrics().density;
        }

        @Override
        protected void onDraw(Canvas canvas) {
            super.onDraw(canvas);
            int width = getWidth();
            int height = getHeight();
            float size = Math.min(width, height) * 0.66f;
            float left = (width - size) / 2f;
            float top = (height - size) / 2f;
            float right = left + size;
            float bottom = top + size;

            // 取景框外压暗
            canvas.drawRect(0, 0, width, top, dim);
            canvas.drawRect(0, bottom, width, height, dim);
            canvas.drawRect(0, top, left, bottom, dim);
            canvas.drawRect(right, top, width, bottom, dim);

            // 四角括号
            float arm = dp(24);
            corners.reset();
            corners.moveTo(left, top + arm);
            corners.lineTo(left, top);
            corners.lineTo(left + arm, top);
            corners.moveTo(right - arm, top);
            corners.lineTo(right, top);
            corners.lineTo(right, top + arm);
            corners.moveTo(right, bottom - arm);
            corners.lineTo(right, bottom);
            corners.lineTo(right - arm, bottom);
            corners.moveTo(left + arm, bottom);
            corners.lineTo(left, bottom);
            corners.lineTo(left, bottom - arm);
            canvas.drawPath(corners, frame);
        }
    }
}
