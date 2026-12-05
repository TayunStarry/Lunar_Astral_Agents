package sound

// sound.go 共享提示音：警告/错误播放失败音效，资源产出完成播放完成音效。
//
// 播放实现按平台拆分（Windows 走 winmm MCI，其他平台静默跳过）。
// 失败音效按 10 秒、完成音效按 3 秒节流，避免告警风暴或短时间连续产出时反复响。

import (
	"time"

	"LunarSubsystem/LunarHarness/assets"
)

// Failure 异步播放失败提示音（警告及以上、服务启动失败、端口被占用）
func Failure() {
	trigger(KindFailure)
}

// FailureBlocking 同步播放失败提示音：用于即将退出进程的致命错误，保证声音播完再退出
func FailureBlocking() {
	playFile(fileNameOf(KindFailure), true)
}

// Notify 异步播放资源产出完成提示音（图像生成、上传）
func Notify() {
	trigger(KindNotify)
}

// trigger 按冷却与播放状态决定是否异步播放
func trigger(kind Kind) {
	now := time.Now()
	stateMu.Lock()
	if playing[kind] || now.Sub(lastPlayed[kind]) < cooldownOf(kind) {
		stateMu.Unlock()
		return
	}
	playing[kind] = true
	lastPlayed[kind] = now
	stateMu.Unlock()

	file := fileNameOf(kind)
	go func() {
		defer func() {
			stateMu.Lock()
			playing[kind] = false
			stateMu.Unlock()
		}()
		playFile(file, true)
	}()
}

// cooldownOf 返回该提示音的冷却时间
func cooldownOf(kind Kind) time.Duration {
	if kind == KindFailure {
		return failureCooldown
	}
	return notifyCooldown
}

// fileNameOf 返回该提示音的文件名
func fileNameOf(kind Kind) string {
	if kind == KindFailure {
		return failureFile
	}
	return notifyFile
}

// audioPath 取出内嵌提示音解出后的本地路径。
//
// 提示音属于程序依赖而不是用户资源：随可执行文件内嵌，运行期解出到用户缓存目录，
// 不再读取 local_data/multimedia（用户目录里不应散落程序自带音频）。
func audioPath(name string) (string, bool) {
	path, err := assets.VoicePath(name)
	if err != nil {
		return "", false
	}
	return path, true
}
