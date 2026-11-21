package tool

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"YaraFlow/internal/agentcore"
	"YaraFlow/internal/config"
)

// 内置工具定义是代码里写死的，必须过注册期校验。
// 这条测试就是"启动时炸出来"的兜底：空描述、坏参数类型、拼错可见性都会在这里失败。
func TestBuiltinToolSpecsValid(t *testing.T) {
	r := NewBuiltinToolRegistry()
	if errs := r.Validate(); len(errs) > 0 {
		for _, err := range errs {
			t.Error(err)
		}
	}
}

// 默认测试配置下很多工具不注册（记忆/联网/浏览器/自画像都关着），
// 这里把开关全打开再校验一遍，避免"只在生产配置下才出现的坏定义"漏网。
func TestBuiltinToolSpecsValidWithAllFeatures(t *testing.T) {
	old := config.AppConfig
	t.Cleanup(func() {
		config.AppConfig = old
		SetBrowserAgentEnabled(old.BrowserAgent.Enabled)
	})

	config.AppConfig.Memory.Enabled = true
	config.AppConfig.WebSearch.Enabled = true
	config.AppConfig.Download.AllowFileDownload = true
	config.AppConfig.BrowserAgent.Enabled = true
	config.AppConfig.TongShadow.Enabled = true

	r := NewBuiltinToolRegistry()
	r.registerSearchMessages() // SetSearchLLMProvider 才会注册，这里直接补上
	if errs := r.Validate(); len(errs) > 0 {
		for _, err := range errs {
			t.Error(err)
		}
	}
}

// TestBuiltinToolInventory 打印一份当前工具面清单，便于对着日志核对
// "模型到底看得到什么、每个工具属于哪一组"。
func TestBuiltinToolInventory(t *testing.T) {
	r := NewBuiltinToolRegistry()
	specs := r.Specs()
	byGroup := map[string][]string{}
	byVisibility := map[string]int{}
	for _, spec := range specs {
		d := spec.Definition
		group := d.Group
		if group == "" {
			group = "(未分组)"
		}
		byGroup[group] = append(byGroup[group], fmt.Sprintf("%s[%s]", d.Name, agentcore.VisibilityOf(d)))
		byVisibility[agentcore.VisibilityOf(d)]++
	}

	groups := make([]string, 0, len(byGroup))
	for g := range byGroup {
		groups = append(groups, g)
	}
	sort.Strings(groups)
	t.Logf("内置工具共 %d 个；可见性分布：常驻=%d 按需=%d 隐藏=%d",
		len(specs), byVisibility[agentcore.VisibilityResident],
		byVisibility[agentcore.VisibilityOnDemand], byVisibility[agentcore.VisibilityHidden])
	for _, g := range groups {
		names := byGroup[g]
		sort.Strings(names)
		t.Logf("%s(%d)：%s", g, len(names), strings.Join(names, " "))
	}
}
