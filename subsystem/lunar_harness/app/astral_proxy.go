package app

// astral_proxy.go 宿主 HTTPS 共享代理的生命周期、状态投影与默认参数解析。
//
// 代理由 HostDeckBackend 统一管理：system.auto_https_proxy 开启时随后端启动，
// 退出时停止；用户也可在 Astral Deck「网络」页手动启停与调整端口 / 绑定 IP。

import (
	"fmt"
	"strings"

	"LunarSubsystem/AstralDeck/embedded"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/proxy"
)

func (b *HostDeckBackend) defaultProxyConfig() (backendPort, proxyPort int, ip string) {
	backendPort = config.BasicPort
	if backendPort <= 0 {
		backendPort = 36789
	}
	proxyPort = config.ProxyPort
	if proxyPort <= 0 {
		proxyPort = backendPort + 5
	}
	if proxyPort == backendPort || proxy.ReservedPortOwner(proxyPort) != "" {
		for p := proxyPort + 1; p < proxyPort+100 && p <= 65535; p++ {
			if p != backendPort && proxy.ReservedPortOwner(p) == "" {
				proxyPort = p
				break
			}
		}
	}
	ips := proxy.LocalIPs()
	if len(ips) > 0 {
		ip = ips[0]
	} else {
		ip = "127.0.0.1"
	}
	return backendPort, proxyPort, ip
}

func (b *HostDeckBackend) startProxy(backendPort, proxyPort int, ip string, auto bool) error {
	defBackend, defProxy, defIP := b.defaultProxyConfig()
	if backendPort <= 0 {
		backendPort = defBackend
	}
	if proxyPort <= 0 {
		proxyPort = defProxy
	}
	if strings.TrimSpace(ip) == "" {
		ip = defIP
	}
	if backendPort < 1 || backendPort > 65535 {
		return fmt.Errorf("后端端口无效：%d", backendPort)
	}
	if proxyPort < 1 || proxyPort > 65535 {
		return fmt.Errorf("代理端口无效：%d", proxyPort)
	}
	if proxyPort == backendPort {
		return fmt.Errorf("代理端口与后端端口不能相同（都是 %d）", proxyPort)
	}
	if owner := proxy.ReservedPortOwner(proxyPort); owner != "" {
		return fmt.Errorf("代理端口 %d 已被本程序「%s」占用，请改用其它端口", proxyPort, owner)
	}
	handle, info, err := proxy.Start(backendPort, proxyPort, ip)
	if err != nil {
		b.mu.Lock()
		b.proxyErr = err.Error()
		b.mu.Unlock()
		return err
	}
	b.mu.Lock()
	b.proxyOwned = handle != nil
	b.proxyErr = ""
	b.mu.Unlock()
	how := "已启动"
	if auto {
		how = "已自动启动"
	}
	msg := fmt.Sprintf("HTTPS 共享代理%s：%s → localhost:%d", how, info.QRText, info.BackendPort)
	b.appendHostEvent(embedded.LevelInfo, "state", "PROXY_STARTED", "deck/proxy", msg,
		map[string]any{"backend_port": info.BackendPort, "proxy_port": info.ProxyPort, "ip": info.IP},
		false, "")
	b.recordChange("network", "https-proxy", msg, "ok")
	return nil
}

func (b *HostDeckBackend) stopProxy() error {
	if !proxy.IsRunning() {
		return nil
	}
	if err := proxy.StopActive(); err != nil {
		b.mu.Lock()
		b.proxyErr = err.Error()
		b.mu.Unlock()
		return err
	}
	b.mu.Lock()
	b.proxyOwned = false
	b.proxyErr = ""
	b.mu.Unlock()
	b.appendHostEvent(embedded.LevelInfo, "state", "PROXY_STOPPED", "deck/proxy",
		"HTTPS 共享代理已停止", nil, false, "")
	b.recordChange("network", "https-proxy", "HTTPS 共享代理已停止", "info")
	return nil
}

func (b *HostDeckBackend) buildNetwork() embedded.NetworkStatus {
	defBackend, defProxy, defIP := b.defaultProxyConfig()
	ips := proxy.LocalIPs()
	st := embedded.ProxyStatus{
		DefaultBackendPort: defBackend,
		DefaultProxyPort:   defProxy,
		DefaultIP:          defIP,
		LocalIPs:           ips,
		AllowLAN:           config.AllowLAN,
		AutoStart:          config.AutoHTTPSProxy,
	}
	b.mu.Lock()
	st.Error = b.proxyErr
	b.mu.Unlock()
	if info, ok := proxy.ActiveInfo(); ok {
		st.Running = true
		st.BackendPort = info.BackendPort
		st.ProxyPort = info.ProxyPort
		st.IP = info.IP
		st.URL = info.QRText
		st.ActiveConnections = proxy.ActiveConnections()
	}
	return embedded.NetworkStatus{Proxy: st}
}
