//go:build windows

package desktoppet

// window_asset_windows.go 外观资源的后台预解码：窗口线程只取缓存，不在交互时整段解码。

import "sync"

// assetPrefetchTask 一次动画资源解码请求。
type assetPrefetchTask struct {
	assetPath string
	size      int
}

var (
	// assetPrefetchOnce 保证唯一的后台解码协程只启动一次。
	assetPrefetchOnce sync.Once
	// assetPrefetchMu / assetPrefetchCond 保护带优先级的解码队列（正在展示的帧可插队）。
	assetPrefetchMu   sync.Mutex
	assetPrefetchCond = sync.NewCond(&assetPrefetchMu)
	// assetPrefetchTasks 待解码队列：下标 0 为下一个要解码的任务。
	assetPrefetchTasks []assetPrefetchTask
)

// ensureAssetPrefetchWorker 延迟启动后台解码协程。
func ensureAssetPrefetchWorker() {
	assetPrefetchOnce.Do(func() {
		go assetPrefetchLoop()
	})
}

// assetPrefetchLoop 串行解码动画资源，完成后通知窗口线程重新同步外观。
func assetPrefetchLoop() {
	for {
		task := nextAssetPrefetchTask()
		_, err := loadAnimatedAsset(task.assetPath, task.size)
		key := assetCacheKey(task.assetPath, task.size)
		petMu.Lock()
		delete(animatedPrefetching, key)
		petMu.Unlock()
		if err != nil {
			continue
		}
		if pet := lookupPet(); pet != nil && pet.hwnd != 0 {
			procPostMessageW.Call(pet.hwnd, wmPetAssetReady, 0, 0)
		}
	}
}

// nextAssetPrefetchTask 取队首任务；队列为空时等待新任务。
func nextAssetPrefetchTask() assetPrefetchTask {
	assetPrefetchMu.Lock()
	defer assetPrefetchMu.Unlock()
	for len(assetPrefetchTasks) == 0 {
		assetPrefetchCond.Wait()
	}
	task := assetPrefetchTasks[0]
	assetPrefetchTasks = assetPrefetchTasks[1:]
	return task
}

// enqueueAssetPrefetch 入队解码任务；urgent=true 时插到队首（当前帧优先）。
func enqueueAssetPrefetch(assetPath string, sizeValue int, urgent bool) {
	task := assetPrefetchTask{assetPath: assetPath, size: sizeValue}
	assetPrefetchMu.Lock()
	if urgent {
		assetPrefetchTasks = append([]assetPrefetchTask{task}, assetPrefetchTasks...)
	} else {
		assetPrefetchTasks = append(assetPrefetchTasks, task)
	}
	assetPrefetchMu.Unlock()
	assetPrefetchCond.Signal()
}

// promoteAssetPrefetch 把已在队列中的任务提到队首，避免正在行走 / 互动时排在预热任务后面等待。
func promoteAssetPrefetch(assetPath string, sizeValue int) {
	assetPrefetchMu.Lock()
	defer assetPrefetchMu.Unlock()
	for index, task := range assetPrefetchTasks {
		if task.assetPath != assetPath || task.size != sizeValue {
			continue
		}
		if index == 0 {
			return
		}
		copy(assetPrefetchTasks[1:index+1], assetPrefetchTasks[0:index])
		assetPrefetchTasks[0] = task
		return
	}
}

// requestAnimatedAsset 获取已缓存的动画；未命中时排队后台解码并返回 nil（窗口线程不等待）。
// urgent=true 用于正在展示的帧：插队优先解码，已在队列里也会被提到队首。
func requestAnimatedAsset(assetPath string, sizeValue int, urgent bool) *animatedClip {
	if clip := cachedAnimatedAsset(assetPath, sizeValue); clip != nil {
		return clip
	}
	key := assetCacheKey(assetPath, sizeValue)
	petMu.Lock()
	if animatedPrefetching[key] {
		petMu.Unlock()
		if urgent {
			promoteAssetPrefetch(assetPath, sizeValue)
		}
		return nil
	}
	animatedPrefetching[key] = true
	petMu.Unlock()

	ensureAssetPrefetchWorker()
	enqueueAssetPrefetch(assetPath, sizeValue, urgent)
	return nil
}

// warmDesktopPetUI 后台预热：GDI+ 字体、静态待机帧、点击动画与全部行走方向动画。
// 行走 / 追踪鼠标变向时需要立刻切到对应方向帧，必须在启动阶段就解码进常驻缓存。
func warmDesktopPetUI(sizeValue int) {
	if err := ensureGdiplus(); err == nil {
		sharedFontFamily(statusFontCandidates...)
	}
	// 待机各视角与眨眼静态帧轻量，预解码避免转向 / 眨眼时窗口线程解码。
	for _, view := range idleViews {
		_, _ = loadPetFrame(view.frame, sizeValue)
		if view.blink != "" {
			_, _ = loadPetFrame(view.blink, sizeValue)
		}
	}
	requestAnimatedAsset(touchedFrame, sizeValue, false)
	for _, dir := range walkDirections {
		if dir.file != "" {
			requestAnimatedAsset(dir.file, sizeValue, false)
		}
	}
}
