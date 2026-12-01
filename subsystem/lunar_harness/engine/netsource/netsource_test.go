package netsource

// netsource_test.go 本机服务识别：局域网地址与经桥接到达过本服务的公网入口
// 都必须直接读本地文件，不能回源自签 HTTPS。

import (
	"os"
	"path/filepath"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/proxy"
)

// TestAddressCacheRoundTrip 查询成功的位置必须落盘，重启后直接复用。
func TestAddressCacheRoundTrip(t *testing.T) {
	oldDir := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() { config.LocalDir = oldDir })

	if got := loadAddressCache(); got != nil {
		t.Fatalf("缓存缺失时应返回 nil，实得 %v", got)
	}

	saveAddressCache([]string{"示例省", "示例市"})
	got := loadAddressCache()
	if len(got) != 2 || got[0] != "示例省" || got[1] != "示例市" {
		t.Fatalf("缓存读取不正确: %v", got)
	}
}

// TestAddressCacheRejectsIncomplete 字段不全的缓存按缺失处理，不能把脏值写进提示词。
func TestAddressCacheRejectsIncomplete(t *testing.T) {
	oldDir := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() { config.LocalDir = oldDir })

	abs := filepath.Join(config.LocalDir, filepath.FromSlash(addressCacheFile))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	if err := os.WriteFile(abs, []byte(`["示例省"]`), 0o644); err != nil {
		t.Fatalf("写入缓存失败: %v", err)
	}
	if got := loadAddressCache(); got != nil {
		t.Fatalf("不完整的缓存应返回 nil，实得 %v", got)
	}
}

// TestDefaultAddressIsUnknown 兜底地址必须是明确的「未知」，不得臆造具体城市。
func TestDefaultAddressIsUnknown(t *testing.T) {
	if len(defaultAddress) != 1 || defaultAddress[0] != "未知" {
		t.Fatalf("兜底地址应为 [未知]，实得 %v", defaultAddress)
	}
}

// TestRegisteredOriginResolvesLocalFile 公网入口登记后，其 /file/read/... 地址直接落到本地文件。
//
// 这正是「图片与文件经 HTTPS 代理远程发送时被拦截」的成因：未识别的公网 origin
// 会被当成远程地址回源，自签证书校验失败后资源被丢弃。
func TestRegisteredOriginResolvesLocalFile(t *testing.T) {
	oldDir := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() { config.LocalDir = oldDir })

	const publicHost = "203.0.113.9:36794"
	proxy.RegisterServiceOrigin(publicHost)

	rel := filepath.Join("multimedia", "sample.jpg")
	abs := filepath.Join(config.LocalDir, rel)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	if err := os.WriteFile(abs, []byte("jpeg"), 0o644); err != nil {
		t.Fatalf("写入文件失败: %v", err)
	}

	source := "https://" + publicHost + LocalFileReadPrefix + "multimedia/sample.jpg"
	if !IsLocalServiceHost("203.0.113.9") {
		t.Fatal("已登记的公网入口应被识别为本机服务")
	}
	local, ok := LocalPath(source)
	if !ok {
		t.Fatal("公网入口下的读取地址应直接解析为本地文件")
	}
	if local != abs {
		t.Fatalf("本地路径不正确: 期望 %s，实得 %s", abs, local)
	}
	if !ShouldSkipVerify(source) {
		t.Fatal("本机服务入口回源时应豁免自签证书校验")
	}
}

// TestUnregisteredOriginStaysRemote 未登记过的远程地址保持远程语义：
// 不映射本地文件，也不豁免证书校验。
func TestUnregisteredOriginStaysRemote(t *testing.T) {
	oldInsecure := config.InsecureTLS
	config.InsecureTLS = false
	t.Cleanup(func() { config.InsecureTLS = oldInsecure })

	const remote = "https://example.com/file/read/multimedia/sample.jpg"
	if IsLocalServiceHost("example.com") {
		t.Fatal("未登记的远程主机不应被识别为本机服务")
	}
	if _, ok := LocalPath(remote); ok {
		t.Fatal("未登记的远程地址不应被解析为本地文件")
	}
	if ShouldSkipVerify(remote) {
		t.Fatal("默认配置下远程地址不得跳过证书校验")
	}
}
