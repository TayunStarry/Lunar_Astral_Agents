package netsource

// address.go 公网出口位置解析
//
// 人格层需要把「当前位置」写进系统提示词，但外网查询本身属于底层网络能力：
// 请求、超时、失败退避与进程级 / 落盘缓存都收在这里，链只调用一次入口。

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/persistence"
)

// ResolveAddress 取本机公网出口位置（省份、城市）。
//
// 永远返回非空结果：查询失败时用兜底地址（明确为「未知」）而不是空串。空串会让
// 系统提示词里的「当前位置：」整行为空，模型就只能反问或编造。
//
// 查询成功的结果同时写进进程缓存 config.ServerAddress 与落盘缓存 addressCacheFile，
// 重启后直接复用，不必第一回合重查；查询失败记录时刻，退避间隔内不再重试。
func ResolveAddress() []string {
	addressMu.Lock()
	defer addressMu.Unlock()
	if len(config.ServerAddress) >= 2 {
		return config.ServerAddress
	}
	if !addressCacheLoaded {
		addressCacheLoaded = true
		if location := loadAddressCache(); len(location) >= 2 {
			config.ServerAddress = location
			return location
		}
	}
	// 失败结果保留重试能力：间隔内直接复用兜底，之后重新查询
	if !addressAttemptAt.IsZero() && time.Since(addressAttemptAt) < addressRetryInterval {
		return defaultAddress
	}
	addressAttemptAt = time.Now()
	location, err := queryAddress()
	if err == nil && len(location) >= 2 {
		config.ServerAddress = location
		saveAddressCache(location)
		return location
	}
	if err == nil {
		err = fmt.Errorf("位置结果不完整")
	}
	logger.Warn(addressModule, "位置查询失败，暂用兜底地址：%s（原因：%v）", strings.Join(defaultAddress, " "), err)
	return defaultAddress
}

// queryAddress 查询公网出口位置（省份、城市）
func queryAddress() ([]string, error) {
	type endpoint struct {
		url   string
		parse func([]byte) ([]string, error)
	}
	endpoints := []endpoint{
		{"http://ip-api.com/json/?lang=zh-CN&fields=status,message,regionName,city", parseIPApi},
		{"https://ipapi.co/json/", parseIPApiCo},
	}
	// 位置查询走系统代理：国内直连 IP 接口（ip-api 免费版仅 HTTP）经常超时或被拦截
	client := NewHTTPClientOnTransport(NewHTTPTransport(false, true), addressTimeout)
	var lastErr error
	for _, item := range endpoints {
		response, err := client.Get(item.url)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := readAllAndClose(response)
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if response.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("HTTP状态异常: %s", response.Status)
			continue
		}
		location, parseErr := item.parse(body)
		if parseErr != nil {
			lastErr = parseErr
			continue
		}
		return location, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("没有可用的位置查询端点")
	}
	return nil, lastErr
}

// parseIPApi 解析 ip-api.com 响应
func parseIPApi(body []byte) ([]string, error) {
	var data struct {
		Status     string `json:"status"`
		Message    string `json:"message"`
		RegionName string `json:"regionName"`
		City       string `json:"city"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	if data.Status != "success" {
		return nil, fmt.Errorf("IP位置接口返回失败: %s", data.Message)
	}
	return splitRegionCity(data.RegionName, data.City)
}

// parseIPApiCo 解析 ipapi.co 响应
func parseIPApiCo(body []byte) ([]string, error) {
	var data struct {
		Region string `json:"region"`
		City   string `json:"city"`
		Error  bool   `json:"error"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	if data.Error {
		return nil, fmt.Errorf("IP位置接口返回失败")
	}
	return splitRegionCity(data.Region, data.City)
}

// splitRegionCity 规整省份与城市（两者都必须非空）
func splitRegionCity(region, city string) ([]string, error) {
	region = strings.TrimSpace(region)
	city = strings.TrimSpace(city)
	if region == "" || city == "" {
		return nil, fmt.Errorf("省份或城市信息缺失")
	}
	return []string{region, city}, nil
}

// readAllAndClose 读取并关闭响应体
func readAllAndClose(response *http.Response) ([]byte, error) {
	defer response.Body.Close()
	return io.ReadAll(response.Body)
}

// loadAddressCache 读取落盘的位置缓存；缺失或内容不完整时返回 nil。
func loadAddressCache() []string {
	raw, ok := persistence.ReadFileBytes(addressCacheFile)
	if !ok || len(raw) == 0 {
		return nil
	}
	var location []string
	if err := json.Unmarshal(raw, &location); err != nil {
		logger.Warn(addressModule, "位置缓存损坏，忽略: %v", err)
		return nil
	}
	if len(location) != 2 || strings.TrimSpace(location[0]) == "" || strings.TrimSpace(location[1]) == "" {
		return nil
	}
	return location
}

// saveAddressCache 把查询成功的位置写入落盘缓存；失败只记日志，不影响主流程。
func saveAddressCache(location []string) {
	raw, err := json.MarshalIndent(location, "", "  ")
	if err != nil {
		logger.Warn(addressModule, "位置缓存序列化失败: %v", err)
		return
	}
	if err := persistence.WriteFileAtomic(addressCacheFile, raw); err != nil {
		logger.Warn(addressModule, "位置缓存写入失败: %v", err)
	}
}
