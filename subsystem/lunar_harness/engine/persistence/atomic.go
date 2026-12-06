package persistence

// atomic.go 状态文件的原子写：临时文件 → rename。
//
// 运行时状态（Tick 计数、生活额度、心情向量、记忆整理日志）与统一推理运行时的
// 状态缓存（TTS 参考音色缓存、音频产物索引）都落在同一个数据根目录下，落盘方式
// 必须只有一份实现：这里直接复用运行时模块 host 包的原子写，不再各写一遍
// 「临时文件 + rename」的细节，也就不会出现两边校验规则逐渐分叉的情况。
//
// 这里只负责字节落盘，不做句柄登记与内容哈希，因此不能被 SaveFileEx 替代
// （后者会触发资源仓库观察者）。

import "LunarSubsystem/SelenodeRuntime/host"

// WriteFileAtomic 把 data 原子写入 LocalDir 下的 relPath。
func WriteFileAtomic(relPath string, data []byte) error {
	return host.WriteFileAtomic(relPath, data)
}

// ReadFileBytes 读取 LocalDir 下的状态文件；不存在时返回 (nil, false)。
func ReadFileBytes(relPath string) ([]byte, bool) {
	return host.ReadFileBytes(relPath)
}
