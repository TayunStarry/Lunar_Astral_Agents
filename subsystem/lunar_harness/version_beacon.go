package main

// ==== 版本信标 ====
//
// 主程序只负责一件事：启动时把「本次构建的版本」写到 local_data/config/version.json。
// 版本管理器读取该只读信标判断当前版本；主程序不查询、不下载、不安装、不回滚。
//
// 信标放在程序根目录而不是用户目录：版本管理器与主程序同层运行，读写同一份文件，
// 不会出现版本管理器与主程序的版本判断分叉。

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// versionBeacon 与版本管理器侧 VersionBeacon 字段一致（读取方在 subsystem/lunar_version_manager）。
type versionBeacon struct {
	Version string `json:"version"`
	WriteAt string `json:"write_at"`
}

// writeVersionBeacon 原子写出版本信标；buildTag 为统一版本 tag（如 v26.1122.1230）。
func writeVersionBeacon(buildTag string) error {
	tag := strings.TrimSpace(buildTag)
	if tag == "" {
		return errors.New("构建版本号为空，跳过本次写入")
	}
	if !strings.HasPrefix(tag, "v") {
		tag = "v" + tag
	}
	root, err := programRoot()
	if err != nil {
		return err
	}
	path := filepath.Join(root, "local_data", "config", "version.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	data, err := json.MarshalIndent(versionBeacon{
		Version: tag,
		WriteAt: time.Now().Format(time.RFC3339),
	}, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// programRoot 程序根目录：优先可执行文件所在目录，回退当前工作目录。
func programRoot() (string, error) {
	if exe, err := os.Executable(); err == nil {
		return filepath.Dir(exe), nil
	}
	return os.Getwd()
}
