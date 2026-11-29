package access

// key_test.go 密钥生成、落盘与解锁状态：密钥必须稳定、错误密钥不得解锁。

import (
	"os"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

// resetAccess 清空内存状态并把 LocalDir 指到临时目录。
func resetAccess(t *testing.T) {
	t.Helper()
	old := config.LocalDir
	config.LocalDir = t.TempDir()
	clearMemory(t)
	t.Cleanup(func() {
		config.LocalDir = old
		clearMemory(t)
	})
}

// clearMemory 清空密钥缓存与解锁状态（模拟进程重启）。
func clearMemory(t *testing.T) {
	t.Helper()
	mu.Lock()
	currentKey = ""
	unlocked = false
	mu.Unlock()
}

func TestKeyGeneratedAndPersisted(t *testing.T) {
	resetAccess(t)

	first := Current()
	if len(first.Key) != keyBytes*2 {
		t.Fatalf("密钥应为 %d 位十六进制，实得 %q", keyBytes*2, first.Key)
	}
	if first.Unlocked {
		t.Fatal("未输入密钥前应保持锁定")
	}
	raw, err := os.ReadFile(keyPath())
	if err != nil {
		t.Fatalf("密钥应落盘: %v", err)
	}
	if strings.TrimSpace(string(raw)) != first.Key {
		t.Fatalf("落盘密钥与内存不一致: %q != %q", strings.TrimSpace(string(raw)), first.Key)
	}

	// 模拟重启：内存清空后应读回同一密钥，而不是重新生成。
	clearMemory(t)
	if got := Current().Key; got != first.Key {
		t.Fatalf("重启后密钥应保持不变: %q != %q", got, first.Key)
	}
}

func TestUnlockRequiresCorrectKey(t *testing.T) {
	resetAccess(t)
	key := Current().Key

	if err := Unlock(""); err == nil {
		t.Fatal("空密钥不应解锁")
	}
	if err := Unlock("wrong"); err == nil {
		t.Fatal("错误密钥不应解锁")
	}
	if Unlocked() {
		t.Fatal("校验失败后必须保持锁定")
	}

	if err := Unlock(" " + key + " "); err != nil {
		t.Fatalf("首尾空白应被忽略: %v", err)
	}
	if !Unlocked() {
		t.Fatal("正确密钥应解锁")
	}
	if state := Current(); !state.Unlocked {
		t.Fatal("状态应反映已解锁")
	}

	Lock()
	if Unlocked() {
		t.Fatal("上锁后应回到未解锁")
	}
}

func TestUnlockStaysLockedWhenKeyUnavailable(t *testing.T) {
	resetAccess(t)
	// 生成失败（LocalDir 指向不可写路径）时必须锁死，任何输入都不放行。
	config.LocalDir = string([]byte{0})
	clearMemory(t)
	if err := Unlock(""); err == nil {
		t.Fatal("没有可用密钥时不应解锁")
	}
	if Unlocked() {
		t.Fatal("没有可用密钥时必须保持锁定")
	}
}
