package network

import (
	"context"
	"fmt"
	"net"
	"time"
)

// ─── DNS 解析 ───
// 提供给 JS 插件使用的 DNS 查询能力，支持 A 记录和 SRV 记录查询

// ResolveDNS 解析域名，返回所有 IP 地址
// hostname: 要解析的域名
// timeoutSec: 超时时间（秒），0 表示默认 5 秒
func ResolveDNS(hostname string, timeoutSec int) ([]string, error) {
	if timeoutSec <= 0 {
		timeoutSec = 5
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec)*time.Second)
	defer cancel()

	addrs, err := net.DefaultResolver.LookupHost(ctx, hostname)
	if err != nil {
		return nil, fmt.Errorf("DNS lookup failed: %w", err)
	}

	return addrs, nil
}

// ResolveSRV 解析 SRV 记录（Minecraft 服务器常用 _minecraft._tcp 记录）
// service: 服务名，如 "minecraft"
// proto: 协议，如 "tcp"
// hostname: 域名
// timeoutSec: 超时时间（秒），0 表示默认 5 秒
// 返回: 目标主机名、端口、错误
func ResolveSRV(service, proto, hostname string, timeoutSec int) (string, int, error) {
	if timeoutSec <= 0 {
		timeoutSec = 5
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec)*time.Second)
	defer cancel()

	_, addrs, err := net.DefaultResolver.LookupSRV(ctx, service, proto, hostname)
	if err != nil {
		return "", 0, fmt.Errorf("SRV lookup failed: %w", err)
	}
	if len(addrs) == 0 {
		return "", 0, fmt.Errorf("no SRV records found for %s", hostname)
	}

	// 返回第一个 SRV 记录的目标地址和端口
	addr := addrs[0]
	return addr.Target, int(addr.Port), nil
}
