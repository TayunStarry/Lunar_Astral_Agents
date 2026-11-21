package remote

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// deriveKeys 由身份密钥派生房间号与 AES-256-GCM 密钥。
//
// 与中继自测页、移动端保持同一算法：
// HKDF-SHA256(ikm=密钥, salt="lunar-remote-link-v1", info="room"/"enc")。
func deriveKeys(key string) (string, cipher.AEAD, error) {
	ikm := []byte(key)
	roomRaw := hkdfSHA256(ikm, []byte(hkdfSalt), hkdfInfoRoom, roomBytes)
	encRaw := hkdfSHA256(ikm, []byte(hkdfSalt), hkdfInfoEnc, encKeyBytes)

	block, err := aes.NewCipher(encRaw)
	if err != nil {
		return "", nil, fmt.Errorf("初始化加密算法失败: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", nil, fmt.Errorf("初始化 GCM 失败: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(roomRaw), aead, nil
}

// hkdfSHA256 手工实现 RFC 5869 的 HKDF（Extract + Expand），避免额外依赖。
func hkdfSHA256(ikm, salt []byte, info string, length int) []byte {
	extract := hmac.New(sha256.New, salt)
	extract.Write(ikm)
	prk := extract.Sum(nil)

	infoBytes := []byte(info)
	out := make([]byte, 0, length+sha256.Size)
	var block []byte
	for counter := byte(1); len(out) < length; counter++ {
		expand := hmac.New(sha256.New, prk)
		expand.Write(block)
		expand.Write(infoBytes)
		expand.Write([]byte{counter})
		block = expand.Sum(nil)
		out = append(out, block...)
	}
	return out[:length]
}

// seal 把一个明文字节串封装成中继信封。
func (b *Bridge) seal(from string, plain []byte) (*envelope, error) {
	iv := make([]byte, gcmNonceSize)
	if _, err := rand.Read(iv); err != nil {
		return nil, fmt.Errorf("生成随机 nonce 失败: %w", err)
	}
	ts := time.Now().UnixMilli()
	sealed := b.aead.Seal(nil, iv, plain, envelopeAAD(b.room, from, ts))
	return &envelope{
		V:    1,
		Room: b.room,
		From: from,
		TS:   ts,
		ID:   newEnvelopeID(),
		IV:   base64.RawURLEncoding.EncodeToString(iv),
		Env:  base64.RawURLEncoding.EncodeToString(sealed),
	}, nil
}

// open 校验并解密中继信封。
func (b *Bridge) open(env *envelope) ([]byte, error) {
	if env.V != 1 {
		return nil, fmt.Errorf("不支持的信封版本: %d", env.V)
	}
	if env.Room != b.room {
		return nil, errors.New("信封房间号不匹配")
	}
	iv, err := base64.RawURLEncoding.DecodeString(env.IV)
	if err != nil || len(iv) != gcmNonceSize {
		return nil, errors.New("信封 nonce 非法")
	}
	sealed, err := base64.RawURLEncoding.DecodeString(env.Env)
	if err != nil {
		return nil, errors.New("信封正文不是合法 base64url")
	}
	plain, err := b.aead.Open(nil, iv, sealed, envelopeAAD(env.Room, env.From, env.TS))
	if err != nil {
		return nil, errors.New("信封解密或认证失败")
	}
	return plain, nil
}

// envelopeAAD 附加认证数据：绑定房间、方向与时间戳，防止跨房间/重放拼接。
func envelopeAAD(room, from string, ts int64) []byte {
	return []byte(aadPrefix + "|" + room + "|" + from + "|" + strconv.FormatInt(ts, 10))
}

// newEnvelopeID 生成 32 位十六进制信封标识（满足中继 8~64 字符要求）。
func newEnvelopeID() string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(raw)
}
