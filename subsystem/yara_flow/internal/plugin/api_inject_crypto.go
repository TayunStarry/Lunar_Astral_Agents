package plugin

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"hash"
	"strings"

	"github.com/dop251/goja"
)

// ─── CryptoInjector ───
// 向 JS 插件注入 yara.crypto 对象，提供哈希和 HMAC 签名能力
// 纯计算，无副作用，无需网络或文件权限

type CryptoInjector struct {
	ctx *InjectorContext
}

func NewCryptoInjector(ctx *InjectorContext) *CryptoInjector {
	return &CryptoInjector{ctx: ctx}
}

func (ci *CryptoInjector) APIName() string { return "crypto" }

func (ci *CryptoInjector) Inject() error {
	if !ci.ctx.manifest.HasPermission("crypto.use") {
		return nil
	}

	cryptoAPI := map[string]any{
		"md5":         ci.createHash(md5.New, "MD5"),
		"sha1":        ci.createHash(sha1.New, "SHA1"),
		"sha256":      ci.createHash(sha256.New, "SHA256"),
		"hmacSha1":    ci.createHMAC(sha1.New, "HMAC-SHA1"),
		"hmacSha256":  ci.createHMAC(sha256.New, "HMAC-SHA256"),
		"ed25519Sign": ci.ed25519Sign,
		"generateJWT": ci.generateJWT,
	}

	ci.ctx.mergeIntoYara("crypto", cryptoAPI)
	return nil
}

// createHash 创建哈希函数（MD5/SHA1/SHA256）
func (ci *CryptoInjector) createHash(newHash func() hash.Hash, name string) func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(ci.ctx.sandbox.Runtime().NewTypeError(
				fmt.Sprintf("crypto.%s(data) requires 1 argument", name)))
		}
		data := argToBytes(call.Arguments[0])
		h := newHash()
		h.Write(data)
		sum := h.Sum(nil)
		return ci.ctx.sandbox.Runtime().ToValue(hex.EncodeToString(sum))
	}
}

// createHMAC 创建 HMAC 函数（HMAC-SHA1/HMAC-SHA256）
func (ci *CryptoInjector) createHMAC(newHash func() hash.Hash, name string) func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(ci.ctx.sandbox.Runtime().NewTypeError(
				fmt.Sprintf("crypto.%s(key, data) requires 2 arguments", name)))
		}
		key := argToBytes(call.Arguments[0])
		data := argToBytes(call.Arguments[1])
		h := hmac.New(newHash, key)
		h.Write(data)
		sum := h.Sum(nil)
		return ci.ctx.sandbox.Runtime().ToValue(hex.EncodeToString(sum))
	}
}

// ed25519Sign 使用 Ed25519 私钥签名数据
// 参数: privateKey (PEM格式或原始字节), data (字符串)
// 返回: 签名的 base64url 编码字符串
func (ci *CryptoInjector) ed25519Sign(call goja.FunctionCall) goja.Value {
	if len(call.Arguments) < 2 {
		panic(ci.ctx.sandbox.Runtime().NewTypeError(
			"crypto.ed25519Sign(privateKey, data) requires 2 arguments"))
	}
	privateKeyBytes := argToBytes(call.Arguments[0])
	data := argToBytes(call.Arguments[1])

	var privateKey ed25519.PrivateKey
	keyStr := strings.TrimSpace(string(privateKeyBytes))
	if strings.Contains(keyStr, "-----BEGIN") {
		normalizedKey := keyStr
		if !strings.Contains(keyStr, "\n") {
			beginIdx := strings.Index(keyStr, "-----BEGIN ")
			endIdx := strings.Index(keyStr, "-----END ")
			if beginIdx >= 0 && endIdx > beginIdx {
				headerEnd := strings.Index(keyStr[beginIdx:], "-----") + beginIdx + 5
				content := strings.ReplaceAll(strings.TrimSpace(keyStr[headerEnd:endIdx]), " ", "")
				footer := strings.TrimSpace(keyStr[endIdx:])
				normalizedKey = keyStr[:headerEnd] + "\n" + content + "\n" + footer
			}
		}
		block, _ := pem.Decode([]byte(normalizedKey))
		if block == nil {
			panic(ci.ctx.sandbox.Runtime().NewTypeError(
				"crypto.ed25519Sign: failed to decode PEM"))
		}
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			panic(ci.ctx.sandbox.Runtime().NewTypeError(
				"crypto.ed25519Sign: failed to parse PKCS8 private key: " + err.Error()))
		}
		var ok bool
		privateKey, ok = key.(ed25519.PrivateKey)
		if !ok {
			panic(ci.ctx.sandbox.Runtime().NewTypeError(
				"crypto.ed25519Sign: private key is not Ed25519"))
		}
	} else {
		privateKey = privateKeyBytes
	}

	if len(privateKey) != ed25519.PrivateKeySize {
		panic(ci.ctx.sandbox.Runtime().NewTypeError(
			"crypto.ed25519Sign: private key must be 64 bytes"))
	}

	sig := ed25519.Sign(privateKey, data)
	return ci.ctx.sandbox.Runtime().ToValue(base64.RawURLEncoding.EncodeToString(sig))
}

// generateJWT 生成 JWT 令牌（Ed25519 签名）
// 参数: claims (对象), privateKey (PEM格式或原始字节), keyID (字符串), projectID (字符串)
// 返回: JWT 字符串
func (ci *CryptoInjector) generateJWT(call goja.FunctionCall) goja.Value {
	if len(call.Arguments) < 3 {
		panic(ci.ctx.sandbox.Runtime().NewTypeError(
			"crypto.generateJWT(claims, privateKey, keyID) requires 3 arguments"))
	}

	claims := call.Arguments[0]
	privateKeyBytes := argToBytes(call.Arguments[1])
	keyID := call.Arguments[2].String()

	var privateKey ed25519.PrivateKey
	keyStr := strings.TrimSpace(string(privateKeyBytes))
	if strings.Contains(keyStr, "-----BEGIN") {
		normalizedKey := keyStr
		if !strings.Contains(keyStr, "\n") {
			beginIdx := strings.Index(keyStr, "-----BEGIN ")
			endIdx := strings.Index(keyStr, "-----END ")
			if beginIdx >= 0 && endIdx > beginIdx {
				headerEnd := strings.Index(keyStr[beginIdx:], "-----") + beginIdx + 5
				content := strings.ReplaceAll(strings.TrimSpace(keyStr[headerEnd:endIdx]), " ", "")
				footer := strings.TrimSpace(keyStr[endIdx:])
				normalizedKey = keyStr[:headerEnd] + "\n" + content + "\n" + footer
			}
		}
		block, _ := pem.Decode([]byte(normalizedKey))
		if block == nil {
			panic(ci.ctx.sandbox.Runtime().NewTypeError(
				"crypto.generateJWT: failed to decode PEM"))
		}
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			panic(ci.ctx.sandbox.Runtime().NewTypeError(
				"crypto.generateJWT: failed to parse PKCS8 private key: " + err.Error()))
		}
		var ok bool
		privateKey, ok = key.(ed25519.PrivateKey)
		if !ok {
			panic(ci.ctx.sandbox.Runtime().NewTypeError(
				"crypto.generateJWT: private key is not Ed25519, got type: " + fmt.Sprintf("%T", key)))
		}
	} else {
		privateKey = privateKeyBytes
	}

	if len(privateKey) != ed25519.PrivateKeySize {
		panic(ci.ctx.sandbox.Runtime().NewTypeError(
			"crypto.generateJWT: private key must be 64 bytes, got " + fmt.Sprintf("%d", len(privateKey))))
	}

	header := map[string]any{
		"alg": "EdDSA",
		"kid": keyID,
	}

	claimsMap := make(map[string]any)
	if err := ci.ctx.sandbox.Runtime().ExportTo(claims, &claimsMap); err != nil {
		panic(ci.ctx.sandbox.Runtime().NewTypeError(
			"crypto.generateJWT: failed to export claims: " + err.Error()))
	}

	headerJSON, _ := json.Marshal(header)
	claimsJSON, _ := json.Marshal(claimsMap)

	headerB64 := base64.RawURLEncoding.EncodeToString(headerJSON)
	claimsB64 := base64.RawURLEncoding.EncodeToString(claimsJSON)

	payload := headerB64 + "." + claimsB64
	sig := ed25519.Sign(privateKey, []byte(payload))
	sigB64 := base64.RawURLEncoding.EncodeToString(sig)

	return ci.ctx.sandbox.Runtime().ToValue(payload + "." + sigB64)
}

// decodePEM 已移除，使用标准库 encoding/pem + crypto/x509.ParsePKCS8PrivateKey
