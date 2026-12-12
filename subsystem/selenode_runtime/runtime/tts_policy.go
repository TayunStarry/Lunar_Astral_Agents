package runtime

// tts_policy.go 只热刷新 models.yaml 顶层的 TTS 长文本策略。
// 模型表、用途映射与调度器仍只在 Init 时加载，配置热刷新不会被误解为模型热切换。

import (
	"os"
	"sync"
	"sync/atomic"
	"time"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
	"LunarSubsystem/SelenodeRuntime/host"
)

var (
	ttsPolicyValue atomic.Value // hconfig.TTSPolicy

	ttsPolicyFileMu sync.Mutex
	ttsPolicyStamp  ttsFileStamp
)

type ttsFileStamp struct {
	modTime time.Time
	size    int64
	valid   bool
}

func storeTTSPolicy(policy hconfig.TTSPolicy) {
	ttsPolicyValue.Store(policy)
}

// TTSConfig 返回当前 TTS 切片策略。每次调用只对 models.yaml 做一次 stat，
// 文件的修改时间或大小变化时才重新解析；解析失败保留上一份有效策略。
func TTSConfig() hconfig.TTSPolicy {
	current, ok := ttsPolicyValue.Load().(hconfig.TTSPolicy)
	if !ok {
		return hconfig.DefaultTTSPolicy()
	}

	mu.RLock()
	path := modelConfigPath
	mu.RUnlock()
	if path == "" {
		return current
	}
	info, err := os.Stat(path)
	if err != nil {
		return current
	}
	stamp := ttsFileStamp{modTime: info.ModTime(), size: info.Size(), valid: true}

	ttsPolicyFileMu.Lock()
	defer ttsPolicyFileMu.Unlock()
	if ttsPolicyStamp.valid && ttsPolicyStamp == stamp {
		current, _ = ttsPolicyValue.Load().(hconfig.TTSPolicy)
		return current
	}
	// 无论解析成功与否都记录本次文件状态，避免损坏配置在每次请求时刷日志；
	// 用户再次保存（mtime/size 改变）后会自动重试。
	ttsPolicyStamp = stamp
	policy, err := hconfig.LoadTTSPolicy(path)
	if err != nil {
		host.Warn("Selenode", "热读取 TTS 切片配置失败，继续使用上一份有效策略: %v", err)
		current, _ = ttsPolicyValue.Load().(hconfig.TTSPolicy)
		return current
	}
	ttsPolicyValue.Store(policy)
	return policy
}

func resetTTSPolicyStamp() {
	ttsPolicyFileMu.Lock()
	ttsPolicyStamp = ttsFileStamp{}
	ttsPolicyFileMu.Unlock()
}
