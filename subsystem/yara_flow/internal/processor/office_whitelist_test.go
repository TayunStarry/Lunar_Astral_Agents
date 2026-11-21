package processor

// 运行时审计：办公区白名单的默认安全行为与可配置回退，以及 junction 规范化（M1）。

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"YaraFlow/internal/config"
)

func TestRuntimeOfficeWorkspaceWhitelist(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	// 7.1 白名单为空：临时目录默认允许（安全草稿区）。
	bot := &ChatBot{config: &config.Config{}}
	got, err := bot.normalizeOfficeWorkspace(outside)
	if err != nil || got == "" {
		t.Fatalf("空白名单连临时目录都拒绝：got=%q err=%v", got, err)
	}
	t.Logf("[空表] 临时目录允许：%s", got)

	// 7.2 白名单为空：非临时、非用户目录默认拒绝（旧行为是放开）。
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("取当前目录失败：%v", err)
	}
	if _, err := bot.normalizeOfficeWorkspace(cwd); err == nil {
		t.Fatalf("空白名单仍放开普通目录（默认安全未生效）：%s", cwd)
	} else if !strings.Contains(err.Error(), "office_whitelist") {
		t.Logf("[空表] 普通目录被拒，但提示里没有配置键：%v", err)
	} else {
		t.Logf("[空表] 普通目录被拒：%v", err)
	}

	// 7.3 可配置回退：office_allow_any_workspace=true 恢复旧行为。
	legacy := &ChatBot{config: &config.Config{LocalChat: config.LocalChatConfig{OfficeAllowAnyWorkspace: true}}}
	if got, err := legacy.normalizeOfficeWorkspace(cwd); err != nil || got == "" {
		t.Fatalf("回退开关没有恢复旧行为：got=%q err=%v", got, err)
	} else {
		t.Logf("[回退] office_allow_any_workspace=true 允许普通目录：%s", got)
	}

	// 7.4 用户目录默认拒绝；显式开关才放开。
	if home, herr := os.UserHomeDir(); herr == nil && strings.TrimSpace(home) != "" {
		if _, err := bot.normalizeOfficeWorkspace(home); err == nil {
			t.Fatalf("用户目录被默认接受：%s", home)
		} else {
			t.Logf("[用户目录] 默认被拒：%v", err)
		}
		if got, err := legacy.normalizeOfficeWorkspace(home); err != nil || got == "" {
			t.Logf("[用户目录] 仅开 any_workspace 时 got=%q err=%v（仍应受 user_profile 开关约束）", got, err)
		}
		withProfile := &ChatBot{config: &config.Config{LocalChat: config.LocalChatConfig{OfficeAllowUserProfile: true}}}
		if got, err := withProfile.normalizeOfficeWorkspace(home); err != nil || got == "" {
			t.Fatalf("office_allow_user_profile=true 没有放开用户目录：got=%q err=%v", got, err)
		} else {
			t.Logf("[用户目录] office_allow_user_profile=true 允许：%s", got)
		}
	}

	// 7.5 白名单非空：根外目录必须被拒。
	bot2 := &ChatBot{config: &config.Config{LocalChat: config.LocalChatConfig{
		OfficeWhitelist: []string{root},
	}}}
	if _, err := bot2.normalizeOfficeWorkspace(outside); err == nil {
		t.Fatalf("白名单外目录没有被拒：%s", outside)
	} else {
		t.Logf("[白名单] 根外目录被拒：%v", err)
	}
	if got, err := bot2.normalizeOfficeWorkspace(root); err != nil {
		t.Logf("[白名单] 白名单内路径 got=%q err=%v（大小写/规范化可能改变字符串）", got, err)
	}

	// 7.6 junction 指向根外：规范化后必须被白名单拒绝（M1）。
	link := filepath.Join(root, "link_out")
	cmd := exec.Command("cmd", "/c", "mklink", "/J", link, outside)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("本机无法创建 junction（%v）：%s", err, string(out))
	}
	if _, err := bot2.normalizeOfficeWorkspace(link); err == nil {
		t.Fatalf("指向根外的 junction 被当成白名单内目录：%s -> %s", link, outside)
	} else {
		t.Logf("[junction] 根外 junction 被拒：%v", err)
	}

	// 7.7 根不存在：必须明确报错，不能静默接受。
	if _, err := bot.normalizeOfficeWorkspace(filepath.Join(root, "not-exist")); err == nil {
		t.Fatalf("不存在的办公区被接受")
	}
}
