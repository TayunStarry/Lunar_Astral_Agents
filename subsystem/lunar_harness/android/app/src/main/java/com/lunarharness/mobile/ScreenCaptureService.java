package com.lunarharness.mobile;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.graphics.Bitmap;
import android.graphics.PixelFormat;
import android.hardware.display.DisplayManager;
import android.hardware.display.VirtualDisplay;
import android.media.Image;
import android.media.ImageReader;
import android.media.projection.MediaProjection;
import android.media.projection.MediaProjectionManager;
import android.os.Build;
import android.os.Handler;
import android.os.HandlerThread;
import android.os.IBinder;
import android.os.Looper;
import android.util.Base64;
import android.util.DisplayMetrics;
import android.util.Log;
import android.view.WindowManager;

import java.io.ByteArrayOutputStream;

/**
 * 截图会话服务。
 *
 * Android 14 起一个 MediaProjection 实例只能创建一次虚拟屏幕，而且反复 stop / 重新申请
 * 会让系统不断弹授权框。这里改为「一次授权、一个常驻会话」：
 *   - ACTION_PREPARE：用授权令牌建立 MediaProjection + VirtualDisplay，之后一直保持；
 *   - ACTION_CAPTURE：从持续输出的画面里取一帧，压缩成 JPEG 以 data URL 回调；
 *   - 退出悬浮模式时由外部 stopService，释放投屏。
 *
 * 会话期间保持 mediaProjection 类型的前台服务（系统硬性要求），通知栏常驻一条低优先级提示。
 */
public final class ScreenCaptureService extends Service {

    private static final String TAG = "LunarScreenCapture";
    private static final String CHANNEL_ID = "lunar-screen-capture";
    private static final int NOTIFICATION_ID = 2002;
    /** 长边压缩到 1280 以内：足够识别画面，又不至于让 base64 过大。 */
    private static final int MAX_WIDTH = 1280;
    private static final long CAPTURE_TIMEOUT_MS = 2500;
    private static final int MAX_BLANK_FRAMES = 8;

    public static final String ACTION_PREPARE = "com.lunarharness.mobile.action.SCREEN_CAPTURE_PREPARE";
    public static final String ACTION_CAPTURE = "com.lunarharness.mobile.action.SCREEN_CAPTURE_CAPTURE";
    public static final String EXTRA_RESULT_CODE = "result_code";
    public static final String EXTRA_RESULT_DATA = "result_data";

    /** 截屏结果回调（主线程），dataUrl 为 null 表示失败。 */
    public interface Callback {
        void onCapture(String dataUrl);
    }

    private static volatile Callback callback;
    private static volatile boolean ready;

    public static void setCallback(Callback value) {
        callback = value;
    }

    /** 会话是否已经建立（建立后截屏不需要再授权）。 */
    public static boolean isReady() {
        return ready;
    }

    public static Intent createIntent(Context context, int resultCode, Intent data) {
        Intent intent = new Intent(context, ScreenCaptureService.class);
        intent.putExtra(EXTRA_RESULT_CODE, resultCode);
        intent.putExtra(EXTRA_RESULT_DATA, data);
        return intent;
    }

    private HandlerThread thread;
    private Handler handler;
    private MediaProjection projection;
    private ImageReader reader;
    private VirtualDisplay display;
    private int captureWidth;
    private int captureHeight;
    private boolean capturing;
    private boolean requestDone;
    private boolean shuttingDown;
    private int blankFrames;

    @Override
    public void onCreate() {
        super.onCreate();
        thread = new HandlerThread("lunar-screen-capture");
        thread.start();
        handler = new Handler(thread.getLooper());
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        startForegroundSafe();
        if (shuttingDown) return START_NOT_STICKY;
        if (intent == null) {
            shutdown();
            return START_NOT_STICKY;
        }
        if (!ready) prepare(intent);
        if (!ready) {
            deliver(null);
            return START_NOT_STICKY;
        }
        if (ACTION_CAPTURE.equals(intent.getAction())) {
            requestCapture();
        }
        return START_NOT_STICKY;
    }

    /** 建立常驻的投屏会话：只做一次，之后所有截图复用。 */
    private void prepare(Intent intent) {
        int resultCode = intent.getIntExtra(EXTRA_RESULT_CODE, 0);
        Intent data = intent.getParcelableExtra(EXTRA_RESULT_DATA);
        if (resultCode != android.app.Activity.RESULT_OK || data == null) return;
        MediaProjectionManager manager =
                (MediaProjectionManager) getSystemService(MEDIA_PROJECTION_SERVICE);
        if (manager == null) return;
        try {
            projection = manager.getMediaProjection(resultCode, data);
        } catch (RuntimeException e) {
            Log.w(TAG, "获取 MediaProjection 失败", e);
            return;
        }
        if (projection == null) return;
        // Android 14 要求先注册回调再创建虚拟屏幕
        projection.registerCallback(new MediaProjection.Callback() {
            @Override
            public void onStop() {
                ready = false;
                deliver(null);
                shutdown();
            }
        }, handler);

        WindowManager windowManager = (WindowManager) getSystemService(WINDOW_SERVICE);
        DisplayMetrics metrics = new DisplayMetrics();
        if (windowManager != null) {
            windowManager.getDefaultDisplay().getRealMetrics(metrics);
        } else {
            metrics.setTo(getResources().getDisplayMetrics());
        }
        int width = metrics.widthPixels;
        int height = metrics.heightPixels;
        int density = metrics.densityDpi;
        if (width <= 0 || height <= 0) return;
        if (width > MAX_WIDTH) {
            height = Math.round(height * (MAX_WIDTH / (float) width));
            width = MAX_WIDTH;
        }
        captureWidth = width;
        captureHeight = height;
        try {
            reader = ImageReader.newInstance(width, height, PixelFormat.RGBA_8888, 2);
            display = projection.createVirtualDisplay("lunar-capture", width, height, density,
                    DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR, reader.getSurface(), null, handler);
            // 持续取帧以保持画面最新：未请求截图时直接丢弃
            reader.setOnImageAvailableListener(this::onFrame, handler);
            ready = true;
        } catch (RuntimeException e) {
            Log.w(TAG, "创建虚拟屏幕失败", e);
            ready = false;
        }
    }

    private void requestCapture() {
        if (!ready) {
            deliver(null);
            return;
        }
        capturing = true;
        requestDone = false;
        blankFrames = 0;
        handler.postDelayed(() -> {
            if (capturing) deliver(null);
        }, CAPTURE_TIMEOUT_MS);
    }

    private void onFrame(ImageReader source) {
        Image image = null;
        try {
            image = source.acquireLatestImage();
            if (image == null || !capturing) return;
            Image.Plane plane = image.getPlanes()[0];
            int width = captureWidth;
            int height = captureHeight;
            int pixelStride = plane.getPixelStride();
            int rowStride = plane.getRowStride();
            // RGBA 缓冲每行有对齐填充，需要按 rowPadding 建位图后再裁掉右侧多余像素
            int rowPadding = rowStride - pixelStride * width;
            Bitmap padded = Bitmap.createBitmap(width + rowPadding / pixelStride, height,
                    Bitmap.Config.ARGB_8888);
            padded.copyPixelsFromBuffer(plane.getBuffer());
            Bitmap frame = rowPadding == 0
                    ? padded
                    : Bitmap.createBitmap(padded, 0, 0, width, height);
            if (isBlank(frame) && blankFrames < MAX_BLANK_FRAMES) {
                blankFrames++;
                if (frame != padded) frame.recycle();
                padded.recycle();
                return;
            }
            ByteArrayOutputStream out = new ByteArrayOutputStream();
            frame.compress(Bitmap.CompressFormat.JPEG, 82, out);
            if (frame != padded) padded.recycle();
            frame.recycle();
            String dataUrl = "data:image/jpeg;base64,"
                    + Base64.encodeToString(out.toByteArray(), Base64.NO_WRAP);
            deliver(dataUrl);
        } catch (RuntimeException | OutOfMemoryError e) {
            Log.w(TAG, "截屏失败", e);
            deliver(null);
        } finally {
            if (image != null) image.close();
        }
    }

    /** 采样判断整帧是否接近全黑（窗口过渡中的空帧）。 */
    private boolean isBlank(Bitmap bitmap) {
        int width = bitmap.getWidth();
        int height = bitmap.getHeight();
        if (width <= 0 || height <= 0) return true;
        long sum = 0;
        int count = 0;
        for (int row = 1; row <= 8; row++) {
            int y = height * row / 9;
            for (int col = 1; col <= 8; col++) {
                int x = width * col / 9;
                int pixel = bitmap.getPixel(x, y);
                sum += ((pixel >> 16) & 0xFF) + ((pixel >> 8) & 0xFF) + (pixel & 0xFF);
                count++;
            }
        }
        return count > 0 && sum / (count * 3) < 4;
    }

    /** 一次请求只回调一次：成功传 data URL；失败传 null 并结束会话。 */
    private void deliver(String dataUrl) {
        if (requestDone) return;
        requestDone = true;
        capturing = false;
        Callback target = callback;
        callback = null;
        new Handler(Looper.getMainLooper()).post(() -> {
            if (target != null) target.onCapture(dataUrl);
        });
        if (dataUrl == null) {
            // 会话已不可用：释放掉，下次由调用方重新授权
            shutdown();
        }
    }

    private void shutdown() {
        if (shuttingDown) return;
        shuttingDown = true;
        ready = false;
        if (display != null) {
            display.release();
            display = null;
        }
        if (reader != null) {
            reader.setOnImageAvailableListener(null, null);
            reader.close();
            reader = null;
        }
        MediaProjection current = projection;
        projection = null;
        if (current != null) {
            try {
                current.stop();
            } catch (RuntimeException ignored) {
                // 已被系统停止
            }
        }
        if (thread != null) {
            thread.quitSafely();
            thread = null;
        }
        try {
            stopForeground(true);
        } catch (RuntimeException ignored) {
            // 前台通知可能已随服务结束
        }
        stopSelf();
    }

    private void startForegroundSafe() {
        try {
            Notification notification = buildNotification();
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                startForeground(NOTIFICATION_ID, notification,
                        ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION);
            } else {
                startForeground(NOTIFICATION_ID, notification);
            }
        } catch (RuntimeException e) {
            Log.w(TAG, "截屏前台服务启动失败", e);
            deliver(null);
        }
    }

    private Notification buildNotification() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            NotificationChannel channel = new NotificationChannel(
                    CHANNEL_ID, "屏幕截图", NotificationManager.IMPORTANCE_LOW);
            channel.setShowBadge(false);
            NotificationManager manager = getSystemService(NotificationManager.class);
            if (manager != null) manager.createNotificationChannel(channel);
        }
        Notification.Builder builder = Build.VERSION.SDK_INT >= Build.VERSION_CODES.O
                ? new Notification.Builder(this, CHANNEL_ID)
                : new Notification.Builder(this);
        return builder
                .setSmallIcon(android.R.drawable.ic_menu_camera)
                .setContentTitle("星月智能")
                .setContentText("屏幕截图已就绪")
                .setOngoing(true)
                .build();
    }

    @Override
    public void onDestroy() {
        shuttingDown = true;
        ready = false;
        if (display != null) {
            display.release();
            display = null;
        }
        if (reader != null) {
            reader.setOnImageAvailableListener(null, null);
            reader.close();
            reader = null;
        }
        if (projection != null) {
            try {
                projection.stop();
            } catch (RuntimeException ignored) {
                // 已被系统停止
            }
            projection = null;
        }
        if (thread != null) {
            thread.quitSafely();
            thread = null;
        }
        super.onDestroy();
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }
}
