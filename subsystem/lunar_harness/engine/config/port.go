package config

import "fmt"

var (
	// BasicPort 系统Web服务的监听端口，用户可通过此端口访问客户端界面
	BasicPort = 36789
	// ProxyPort 系统Web服务的代理监听口，界定了系统Web服务的端口范围
	ProxyPort = BasicPort + 5
)

// LocalBaseURL 本机 Web 服务根地址（端口随 BasicPort 配置变化）
func LocalBaseURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", BasicPort)
}
