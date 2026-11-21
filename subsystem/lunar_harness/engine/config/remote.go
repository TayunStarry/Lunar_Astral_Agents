package config

// remote.go 远程桥接配置（独立文件 local_data/config/remote.yaml）。
//
// 远程桥接密钥是设备身份凭证：放在可提交的 general.yaml 会随仓库公开，
// 因此单独落盘并 gitignore；本机与手机端填写同一组地址与密钥。

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// RemoteConfigFile 远程桥接配置文件名（相对 config 目录）。
const RemoteConfigFile = "remote.yaml"

// remoteConfig 远程桥接的磁盘结构。
type remoteConfig struct {
	RemoteBridgeURL string `json:"remote_bridge_url"`
	RemoteBridgeKey string `json:"remote_bridge_key"`
}

// loadRemoteConfig 读取 remote.yaml 并写入全局配置；文件不存在或损坏时保持空值（不启用）。
func loadRemoteConfig(dir string) {
	raw, err := os.ReadFile(filepath.Join(dir, RemoteConfigFile))
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("[Config][WARN] -> 读取 %s 失败: %v", RemoteConfigFile, err)
		}
		return
	}
	jsonData, err := YAMLToJSON(raw)
	if err != nil {
		log.Printf("[Config][WARN] -> 解析 %s 失败: %v", RemoteConfigFile, err)
		return
	}
	var cfg remoteConfig
	if err := json.Unmarshal(jsonData, &cfg); err != nil {
		log.Printf("[Config][WARN] -> 解析 %s 失败: %v", RemoteConfigFile, err)
		return
	}
	if url := strings.TrimSpace(cfg.RemoteBridgeURL); url != "" {
		RemoteBridgeURL = url
	}
	if key := strings.TrimSpace(cfg.RemoteBridgeKey); key != "" {
		RemoteBridgeKey = key
	}
}
