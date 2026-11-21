// Package bridge 是 QQ 适配器的进程内实现：连接 NapCat，与主程序的 Lunar WebSocket 服务收发消息。
package bridge

import (
	"strings"

	"YaraFlow/internal/bridge/config"
	"YaraFlow/internal/bridge/lunar"
	"YaraFlow/internal/bridge/message"
	"YaraFlow/internal/bridge/napcat"
	applog "YaraFlow/internal/logger"
)

// Start 启动进程内 QQ 适配器。
// 配置文件缺失、无法解析或未填写 NapCat/Lunar 地址时只跳过适配器，不影响主程序其余功能。
func Start() {
	if err := config.LoadConfig(); err != nil {
		applog.Sugar.Warnw("[Adapter] QQ 适配器未启动", "error", err)
		return
	}
	cfg := config.AppConfig.QQAdapter
	if strings.TrimSpace(cfg.NapcatWsServer) == "" || strings.TrimSpace(cfg.LunarWsServer) == "" {
		applog.Sugar.Info("[Adapter] qq_adapter 未配置 NapCat/Lunar 地址，跳过 QQ 适配器")
		return
	}

	applog.Sugar.Infow("[Adapter] QQ 适配器启动",
		"napcat", cfg.NapcatWsServer,
		"lunar", cfg.LunarWsServer)

	// 获取群名和成员列表，缓存到本地
	napcat.FetchGroupMembers()

	go napcat.ConnectToNapcatWebSocket(message.HandleNapcatMessage)
	go lunar.ConnectToLunarWebSocket(lunar.HandleLunarMessage)

	config.WatchConfig()

	// 配置变更后断开旧连接，连接循环会用新配置自动重连
	go func() {
		for range config.ConfigChanged {
			applog.Sugar.Info("[热重载] 配置已变更，断开旧连接等待自动重连...")
			napcat.DisconnectNapcat()
			lunar.DisconnectLunar()
			applog.Sugar.Info("[热重载] 重新获取群信息...")
			napcat.FetchGroupMembers()
		}
	}()
}
