package remote

import (
	"bytes"
	"testing"
)

// TestDeriveKeysMatchesRelay 钉住与中继自测页 / 移动端一致的 HKDF 结果。
// 参考值由 Node（crypto.hkdfSync）用同一参数计算，跨端不一致时这里会先失败。
func TestDeriveKeysMatchesRelay(t *testing.T) {
	room, aead, err := deriveKeys("lunar-test-key")
	if err != nil {
		t.Fatalf("派生密钥失败: %v", err)
	}
	if room != "psMbydEGmx9Gm1UVr0sTOA" {
		t.Fatalf("房间号与中继参考值不一致: %q", room)
	}
	if len(room) != 22 {
		t.Fatalf("房间号长度应为 22，实际 %d", len(room))
	}
	if aead.NonceSize() != gcmNonceSize {
		t.Fatalf("GCM nonce 长度应为 %d，实际 %d", gcmNonceSize, aead.NonceSize())
	}
}

// TestEnvelopeRoundTrip 校验信封加解密与认证失败路径。
func TestEnvelopeRoundTrip(t *testing.T) {
	room, aead, err := deriveKeys("lunar-test-key")
	if err != nil {
		t.Fatalf("派生密钥失败: %v", err)
	}
	bridge := &Bridge{room: room, aead: aead}
	plain := []byte(`{"k":"open","sid":1}`)

	env, err := bridge.seal("server", plain)
	if err != nil {
		t.Fatalf("封装信封失败: %v", err)
	}
	decoded, err := bridge.open(env)
	if err != nil {
		t.Fatalf("解密信封失败: %v", err)
	}
	if !bytes.Equal(decoded, plain) {
		t.Fatalf("解密结果不一致: %s", decoded)
	}

	tampered := *env
	tampered.Env = "A" + tampered.Env[1:]
	if _, err := bridge.open(&tampered); err == nil {
		t.Fatal("被篡改的信封应当解密失败")
	}
}
