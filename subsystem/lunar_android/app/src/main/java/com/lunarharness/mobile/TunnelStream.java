package com.lunarharness.mobile;

import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.util.concurrent.BlockingQueue;
import java.util.concurrent.LinkedBlockingQueue;
import java.util.concurrent.atomic.AtomicBoolean;

/**
 * 远程桥接里的一条虚拟 TCP 连接。
 *
 * 输入流取远端分片队列，输出流按 16 KB 切片交给中继发送；
 * 发送遵循 1 MB 信用窗口，接收方把字节写入本机服务后回 ack 释放窗口。
 */
final class TunnelStream implements BackendProxy.Upstream {

    interface Sender {
        /** 发送一帧隧道消息；连接不可用时返回 false。 */
        boolean sendTunnel(String kind, int sid, byte[] body, long credit);
    }

    private static final byte[] EOF = new byte[0];
    private static final int WINDOW = 1 << 20;
    private static final int CHUNK = 16 * 1024;

    private final Sender sender;
    private final int id;
    private final Runnable onClose;
    private final BlockingQueue<byte[]> incoming = new LinkedBlockingQueue<>();
    private final Object creditLock = new Object();
    private final AtomicBoolean closed = new AtomicBoolean();
    private final AtomicBoolean sentFin = new AtomicBoolean();
    private final AtomicBoolean closeNotified = new AtomicBoolean();

    private long credit = WINDOW;
    private volatile IOException failure;
    private byte[] current;
    private int offset;

    TunnelStream(Sender sender, int id, Runnable onClose) {
        this.sender = sender;
        this.id = id;
        this.onClose = onClose;
    }

    @Override
    public InputStream in() {
        return new InputStream() {
            @Override
            public int read() throws IOException {
                byte[] single = new byte[1];
                int count = read(single, 0, 1);
                return count < 0 ? -1 : single[0] & 0xff;
            }

            @Override
            public int read(byte[] buffer, int start, int length) throws IOException {
                if (buffer == null) throw new NullPointerException();
                if (start < 0 || length < 0 || length > buffer.length - start) {
                    throw new IndexOutOfBoundsException();
                }
                if (length == 0) return 0;
                while (true) {
                    if (current != null && offset < current.length) {
                        int count = Math.min(length, current.length - offset);
                        System.arraycopy(current, offset, buffer, start, count);
                        offset += count;
                        if (offset >= current.length) {
                            current = null;
                            offset = 0;
                        }
                        // 消费即回 ack，释放电脑端发送方向的信用窗口
                        if (!sender.sendTunnel("ack", id, null, count)) {
                            throw new IOException("远程中转发送失败");
                        }
                        return count;
                    }
                    IOException error = failure;
                    if (error != null) throw error;
                    byte[] chunk;
                    try {
                        chunk = incoming.take();
                    } catch (InterruptedException e) {
                        Thread.currentThread().interrupt();
                        throw new IOException("远程读取被中断", e);
                    }
                    if (chunk == EOF) {
                        IOException late = failure;
                        if (late != null) throw late;
                        return -1;
                    }
                    current = chunk;
                    offset = 0;
                }
            }
        };
    }

    @Override
    public OutputStream out() {
        return new OutputStream() {
            @Override
            public void write(int value) throws IOException {
                write(new byte[]{(byte) value}, 0, 1);
            }

            @Override
            public void write(byte[] buffer, int start, int length) throws IOException {
                int position = start;
                int end = start + length;
                while (position < end) {
                    int count = Math.min(CHUNK, end - position);
                    awaitCredit(count);
                    byte[] chunk = new byte[count];
                    System.arraycopy(buffer, position, chunk, 0, count);
                    if (!sender.sendTunnel("data", id, chunk, 0)) {
                        throw new IOException("远程中转发送失败");
                    }
                    position += count;
                }
            }
        };
    }

    @Override
    public void close() {
        if (sentFin.compareAndSet(false, true)) {
            sender.sendTunnel("fin", id, null, 0);
        }
        closed.set(true);
        synchronized (creditLock) {
            creditLock.notifyAll();
        }
        notifyClosed();
    }

    private void notifyClosed() {
        if (closeNotified.compareAndSet(false, true)) onClose.run();
    }

    // ==== 远端事件 ====

    void enqueue(byte[] chunk) {
        incoming.offer(chunk);
    }

    void remoteFin() {
        incoming.offer(EOF);
    }

    void addCredit(long count) {
        if (count <= 0) return;
        synchronized (creditLock) {
            credit += count;
            creditLock.notifyAll();
        }
    }

    void reset(String reason) {
        failure = new IOException(reason);
        closed.set(true);
        incoming.offer(EOF);
        synchronized (creditLock) {
            creditLock.notifyAll();
        }
        notifyClosed();
    }

    private void awaitCredit(int count) throws IOException {
        synchronized (creditLock) {
            while (credit < count && !closed.get() && failure == null) {
                try {
                    creditLock.wait();
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                    throw new IOException("远程写入被中断", e);
                }
            }
            if (failure != null) throw failure;
            if (closed.get()) throw new IOException("远程流已关闭");
            credit -= count;
        }
    }
}
