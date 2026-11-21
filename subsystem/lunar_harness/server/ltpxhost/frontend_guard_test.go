package ltpxhost

// frontend_guard_test.go LTPX 派发前的琉璃前端自动唤起。

import (
	"errors"
	"testing"
)

// 每次 LTPX 派发都应唤起/置前琉璃桌面窗口（窗口层负责同 ID 去重）。
func TestEnsureFrontendForDispatchLaunchesFrontend(t *testing.T) {
	previousLauncher, previousProbe := frontendLauncher, frontendReadyProbe
	t.Cleanup(func() {
		frontendLauncher, frontendReadyProbe = previousLauncher, previousProbe
	})

	launched := 0
	frontendLauncher = func() error {
		launched++
		return nil
	}
	frontendReadyProbe = func() bool { return true }

	if !EnsureFrontendForDispatch() {
		t.Fatal("前端在线时应返回可用")
	}
	if launched != 1 {
		t.Fatalf("派发前应唤起一次琉璃前端，实得 %d 次", launched)
	}
}

// 唤起失败只记日志，不阻断派发判定：窗口可能已打开（只是无法置前）。
func TestEnsureFrontendForDispatchIgnoresLaunchFailure(t *testing.T) {
	previousLauncher, previousProbe := frontendLauncher, frontendReadyProbe
	t.Cleanup(func() {
		frontendLauncher, frontendReadyProbe = previousLauncher, previousProbe
	})

	launched := 0
	frontendLauncher = func() error {
		launched++
		return errors.New("webview 不可用")
	}
	frontendReadyProbe = func() bool { return true }

	if !EnsureFrontendForDispatch() {
		t.Fatal("唤起失败但前端在线时仍应返回可用")
	}
	if launched != 1 {
		t.Fatalf("应尝试唤起一次，实得 %d 次", launched)
	}
}
