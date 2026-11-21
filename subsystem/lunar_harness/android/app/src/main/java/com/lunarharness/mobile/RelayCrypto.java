package com.lunarharness.mobile;

import android.util.Base64;

import java.io.ByteArrayOutputStream;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.SecureRandom;
import java.util.Arrays;

import javax.crypto.Cipher;
import javax.crypto.Mac;
import javax.crypto.spec.GCMParameterSpec;
import javax.crypto.spec.SecretKeySpec;

/**
 * 远程桥接的密钥派生与信封加解密。
 *
 * 与电脑端（Go）及中转自测页保持一致：
 * HKDF-SHA256(ikm=身份密钥, salt="lunar-remote-link-v1", info="room"/"enc")；
 * AES-256-GCM，随机 12 字节 nonce，AAD 绑定房间 / 方向 / 时间戳。
 */
final class RelayCrypto {

    private static final String SALT = "lunar-remote-link-v1";
    private static final byte[] SALT_BYTES = SALT.getBytes(StandardCharsets.UTF_8);
    private static final SecureRandom RANDOM = new SecureRandom();

    private RelayCrypto() {
    }

    /** 由身份密钥派生出的房间号与加密密钥。 */
    static final class Keys {
        final String room;
        final byte[] enc;

        Keys(String room, byte[] enc) {
            this.room = room;
            this.enc = enc;
        }
    }

    /** 加密后的信封正文：nonce 与密文（含 GCM tag）分开携带。 */
    static final class Sealed {
        final byte[] iv;
        final byte[] body;

        Sealed(byte[] iv, byte[] body) {
            this.iv = iv;
            this.body = body;
        }
    }

    static Keys derive(String key) throws GeneralSecurityException {
        byte[] ikm = key.getBytes(StandardCharsets.UTF_8);
        byte[] roomRaw = hkdf(ikm, SALT_BYTES, "room", 16);
        byte[] encRaw = hkdf(ikm, SALT_BYTES, "enc", 32);
        return new Keys(b64(roomRaw), encRaw);
    }

    /** RFC 5869 HKDF（Extract + Expand）。 */
    private static byte[] hkdf(byte[] ikm, byte[] salt, String info, int length)
            throws GeneralSecurityException {
        Mac mac = Mac.getInstance("HmacSHA256");
        mac.init(new SecretKeySpec(salt, "HmacSHA256"));
        byte[] prk = mac.doFinal(ikm);

        mac.init(new SecretKeySpec(prk, "HmacSHA256"));
        byte[] infoBytes = info.getBytes(StandardCharsets.UTF_8);
        ByteArrayOutputStream out = new ByteArrayOutputStream(length + 32);
        byte[] block = new byte[0];
        for (int counter = 1; out.size() < length; counter++) {
            mac.reset();
            mac.update(block);
            mac.update(infoBytes);
            mac.update((byte) counter);
            block = mac.doFinal();
            out.write(block, 0, block.length);
        }
        return Arrays.copyOf(out.toByteArray(), length);
    }

    static Sealed seal(byte[] encKey, String aad, byte[] plain) throws GeneralSecurityException {
        byte[] iv = new byte[12];
        RANDOM.nextBytes(iv);
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.ENCRYPT_MODE, new SecretKeySpec(encKey, "AES"),
                new GCMParameterSpec(128, iv));
        cipher.updateAAD(aad.getBytes(StandardCharsets.UTF_8));
        return new Sealed(iv, cipher.doFinal(plain));
    }

    static byte[] open(byte[] encKey, String aad, byte[] iv, byte[] body)
            throws GeneralSecurityException {
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.DECRYPT_MODE, new SecretKeySpec(encKey, "AES"),
                new GCMParameterSpec(128, iv));
        cipher.updateAAD(aad.getBytes(StandardCharsets.UTF_8));
        return cipher.doFinal(body);
    }

    static String aad(String room, String from, long ts) {
        return "lrl1|" + room + "|" + from + "|" + ts;
    }

    static String b64(byte[] data) {
        return Base64.encodeToString(data, Base64.URL_SAFE | Base64.NO_WRAP | Base64.NO_PADDING);
    }

    static byte[] unb64(String text) {
        return Base64.decode(text, Base64.URL_SAFE | Base64.NO_WRAP | Base64.NO_PADDING);
    }

    static String newId() {
        byte[] raw = new byte[16];
        RANDOM.nextBytes(raw);
        StringBuilder out = new StringBuilder(32);
        for (byte value : raw) {
            out.append(Character.forDigit((value >> 4) & 0x0f, 16));
            out.append(Character.forDigit(value & 0x0f, 16));
        }
        return out.toString();
    }
}
