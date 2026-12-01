package com.lunarharness.mobile;

import java.io.IOException;
import java.net.Socket;
import java.security.KeyManagementException;
import java.security.NoSuchAlgorithmException;
import java.security.cert.X509Certificate;

import javax.net.ssl.HttpsURLConnection;
import javax.net.ssl.SSLContext;
import javax.net.ssl.SSLSocket;
import javax.net.ssl.SSLSocketFactory;
import javax.net.ssl.TrustManager;
import javax.net.ssl.X509TrustManager;

/**
 * 局域网共享入口（HTTPS 反向代理）的 TLS 支持。
 *
 * 后端「局域网共享」用自签名证书启动 TLS 反代（CN=localhost，SAN 覆盖本机 IP），
 * 系统信任库不可能包含它，直接握手必然报 CertPathValidatorException。
 * 该地址由用户本人在应用内填写、指向自己电脑上的服务，因此这里信任该入口的证书；
 * 严格校验只对公网域名有意义，在这里无法成立。
 */
final class BackendTls {

    private static SSLSocketFactory factory;

    private BackendTls() {
    }

    /** 信任任意服务端证书的 TLS 套接字工厂（应用级单例）。 */
    static synchronized SSLSocketFactory socketFactory() {
        if (factory != null) return factory;
        try {
            SSLContext context = SSLContext.getInstance("TLS");
            context.init(null, new TrustManager[]{TRUST_ALL}, null);
            factory = context.getSocketFactory();
            return factory;
        } catch (NoSuchAlgorithmException | KeyManagementException e) {
            throw new IllegalStateException("初始化 TLS 上下文失败", e);
        }
    }

    /** 在已建立的 TCP 连接上做 TLS 握手；host 只用于 SNI，不做主机名校验。 */
    static Socket wrap(Socket raw, String host, int port) throws IOException {
        SSLSocket ssl = (SSLSocket) socketFactory().createSocket(raw, host, port, true);
        ssl.setUseClientMode(true);
        ssl.startHandshake();
        return ssl;
    }

    /** 让一次 HttpsURLConnection 探测使用同一套信任策略。 */
    static void trust(HttpsURLConnection connection) {
        connection.setSSLSocketFactory(socketFactory());
        connection.setHostnameVerifier((hostname, session) -> true);
    }

    private static final X509TrustManager TRUST_ALL = new X509TrustManager() {
        @Override
        public void checkClientTrusted(X509Certificate[] chain, String authType) {
        }

        @Override
        public void checkServerTrusted(X509Certificate[] chain, String authType) {
        }

        @Override
        public X509Certificate[] getAcceptedIssuers() {
            return new X509Certificate[0];
        }
    };
}
