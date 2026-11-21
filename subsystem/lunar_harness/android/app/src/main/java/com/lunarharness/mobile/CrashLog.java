package com.lunarharness.mobile;

import android.content.Context;
import android.util.Log;

import java.io.File;
import java.io.FileWriter;
import java.io.PrintWriter;
import java.io.StringWriter;
import java.text.SimpleDateFormat;
import java.util.Date;
import java.util.Locale;

/**
 * 未捕获异常落盘。
 *
 * 安卓端不走 WebView 控制台，崩溃现场只能写进应用私有目录，
 * 便于用户复现后直接读取 crash.log 定位，而不是只看到“已停止运行”。
 */
final class CrashLog {

    private static final String TAG = "LunarCrash";
    private static final String FILE_NAME = "crash.log";

    private CrashLog() {
    }

    static void install(Context context) {
        final Context app = context.getApplicationContext();
        final Thread.UncaughtExceptionHandler previous = Thread.getDefaultUncaughtExceptionHandler();
        Thread.setDefaultUncaughtExceptionHandler((thread, error) -> {
            write(app, thread, error);
            if (previous != null) previous.uncaughtException(thread, error);
        });
    }

    private static void write(Context context, Thread thread, Throwable error) {
        StringWriter buffer = new StringWriter();
        error.printStackTrace(new PrintWriter(buffer));
        String time = new SimpleDateFormat("yyyy-MM-dd HH:mm:ss", Locale.CHINA).format(new Date());
        File file = new File(context.getFilesDir(), FILE_NAME);
        try (FileWriter writer = new FileWriter(file, true)) {
            writer.write("==== " + time + " · " + thread.getName() + " ====\n");
            writer.write(buffer.toString());
            writer.write("\n");
        } catch (Exception e) {
            Log.w(TAG, "崩溃日志写入失败", e);
        }
    }
}
