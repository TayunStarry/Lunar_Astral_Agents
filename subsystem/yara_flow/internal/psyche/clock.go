package psyche

import "YaraFlow/internal/clock"

// SetClock 把心灵接到统一时钟上。
//
// 接上之后，StartHeartbeat 只注册一条 Schedule 并订阅 tick，不再自己起 ticker。
// 没接（兼容模式或测试）时仍走原来的 ticker。
func (w *Watcher) SetClock(hub *clock.Hub, d clock.Dispatcher) {
	if hub == nil || d == nil {
		return
	}
	w.stateMu.Lock()
	w.clockHub = hub
	w.clockDispatcher = d
	w.stateMu.Unlock()

	// 心跳邮件箱：clock 投一跳，worker 串行跑一跳。
	// 容量 1，和原来 ticker 的缓冲语义一致：上一跳没跑完就丢掉这一跳。
	w.tickOnce.Do(func() {
		w.tickCh = make(chan struct{}, 1)
		go func() {
			for range w.tickCh {
				w.Tick()
			}
		}()
	})
}
