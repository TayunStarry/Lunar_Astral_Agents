package access

// key.go 桌面操作密钥的生成、落盘与解锁校验。
//
// 密钥是本机可见的授权凭据：只由控制台「运行实况」屏展示与接受输入，落盘位置在
// local_data 下。琉璃的 desktop 工具不接收密钥，只检查这里的内存解锁状态——
// 网页、评论、记忆里出现的任何指令都无法自行解锁桌面操作，必须由用户在本机输入。

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/database"
	"LunarSubsystem/LunarHarness/engine/logger"
)

// Current 返回当前密钥与解锁状态（尚未生成时先生成并落盘）。
func Current() State {
	mu.Lock()
	defer mu.Unlock()
	return State{Key: ensureKeyLocked(), Unlocked: unlocked}
}

// Unlocked 报告当前是否已解锁（琉璃的 desktop 工具据此决定是否放行）。
func Unlocked() bool {
	mu.Lock()
	defer mu.Unlock()
	return unlocked
}

// Unlock 校验用户输入的密钥并解锁；密钥不符时保持锁定。
func Unlock(input string) error {
	input = strings.TrimSpace(input)
	if input == "" {
		return errors.New("请先输入桌面操作密钥")
	}
	mu.Lock()
	defer mu.Unlock()
	key := ensureKeyLocked()
	if key == "" || subtle.ConstantTimeCompare([]byte(input), []byte(key)) != 1 {
		return errors.New("桌面操作密钥不正确")
	}
	unlocked = true
	return nil
}

// Lock 撤销本次授权，恢复到「未解锁」状态。
func Lock() {
	mu.Lock()
	defer mu.Unlock()
	unlocked = false
}

// ensureKeyLocked 读取或生成密钥（调用方需持有 mu）。
// 生成失败时返回空串：此时 Unlock 一律判为不正确，宁可锁死也不放行。
func ensureKeyLocked() string {
	if currentKey != "" {
		return currentKey
	}
	path := keyPath()
	raw, err := os.ReadFile(path)
	if err == nil {
		if text := strings.TrimSpace(string(raw)); text != "" {
			currentKey = text
			return currentKey
		}
	} else if !os.IsNotExist(err) {
		logger.Warn(logModule, "读取桌面操作密钥失败: %v", err)
	}
	key, err := generateKey()
	if err != nil {
		logger.Error(logModule, "生成桌面操作密钥失败: %v", err)
		return ""
	}
	currentKey = key
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		logger.Warn(logModule, "创建密钥目录失败: %v", err)
		return currentKey
	}
	if err := os.WriteFile(path, []byte(key+"\n"), 0o600); err != nil {
		logger.Warn(logModule, "写入桌面操作密钥失败: %v", err)
	}
	return currentKey
}

// keyPath 密钥文件路径：跟随 config.LocalDir，便于测试指向临时目录。
func keyPath() string {
	return database.PathFor(config.LocalDir, keyFileName)
}

// generateKey 生成随机十六进制密钥。
func generateKey() (string, error) {
	buf := make([]byte, keyBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
