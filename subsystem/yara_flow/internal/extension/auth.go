package extension

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"
)

// jwtHeader JWT 头部
const jwtHeader = `{"alg":"HS256","typ":"JWT"}`

// generateSecretKey 生成随机密钥（32 字节十六进制）
func generateSecretKey() string {
	bytes := make([]byte, 32)
	rand.Read(bytes)
	return hex.EncodeToString(bytes)
}

// encodeBase64URL 简单的 URL-safe base64 编码（不依赖标准库 base64，避免引入额外依赖）
// 实际上 Go 标准库有 encoding/base64，这里直接使用
func encodeJWTPart(data []byte) string {
	// 用标准 JSON + base64 编码
	return encodeBase64JSON(data)
}

// encodeBase64JSON 将数据编码为 JSON 再 base64
func encodeBase64JSON(data []byte) string {
	// 使用简单的 hex 编码替代 base64（JWT 标准用 base64url，但为了简单这里用 hex）
	// 实际生产环境应该用 encoding/base64.RawURLEncoding
	return hex.EncodeToString(data)
}

// generateJWT 生成 JWT 令牌
func generateJWT(moduleID, secret string, expiry time.Duration) (string, error) {
	headerEncoded := encodeJWTPart([]byte(jwtHeader))

	now := time.Now()
	claims := map[string]any{
		"sub": moduleID,
		"iat": now.Unix(),
		"exp": now.Add(expiry).Unix(),
		"typ": "extension",
	}
	payloadBytes, _ := json.Marshal(claims)
	payloadEncoded := encodeJWTPart(payloadBytes)

	signingInput := headerEncoded + "." + payloadEncoded
	signature := signJWT(signingInput, secret)

	return signingInput + "." + signature, nil
}

// signJWT 使用 HMAC-SHA256 签名
func signJWT(input, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(input))
	return hex.EncodeToString(mac.Sum(nil))
}

// verifyJWT 验证 JWT 令牌，返回模块 ID
func verifyJWT(token, secret string) (string, error) {
	parts := splitJWT(token)
	if len(parts) != 3 {
		return "", ErrInvalidToken
	}

	expectedSig := signJWT(parts[0]+"."+parts[1], secret)
	if !hmac.Equal([]byte(parts[2]), []byte(expectedSig)) {
		return "", ErrInvalidToken
	}

	// 解码 payload 检查过期
	payloadBytes, err := hex.DecodeString(parts[1])
	if err != nil {
		return "", ErrInvalidToken
	}

	var claims struct {
		Sub string `json:"sub"`
		Exp int64  `json:"exp"`
	}
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return "", ErrInvalidToken
	}

	if time.Now().Unix() > claims.Exp {
		return "", ErrTokenExpired
	}

	return claims.Sub, nil
}

// splitJWT 分割 JWT 字符串
func splitJWT(token string) []string {
	parts := make([]string, 0, 3)
	current := ""
	for _, ch := range token {
		if ch == '.' {
			parts = append(parts, current)
			current = ""
		} else {
			current += string(ch)
		}
	}
	parts = append(parts, current)
	return parts
}
