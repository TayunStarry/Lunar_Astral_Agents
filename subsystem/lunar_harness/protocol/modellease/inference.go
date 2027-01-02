package modellease

// inference.go 推理独占会话门闸。
//
// 普通模型调用共享进入（AcquireSharedInference）；记忆整理这类需要「整段连续完成」的
// 后台任务通过 BeginExclusiveInference 申请独占会话：
//   - 申请时等待正在进行的普通调用自然结束（先完成当前思维链 / 回合）；
//   - 独占生效后，新的普通调用一律在门闸处等待，直到整段会话结束（先整理完再推理）；
//   - 会话内部使用会话上下文发起的调用（InExclusiveInference）不再重复取门闸与调用租约。
//
// 这样记忆整理与对话、生活、工具等推理不会并发执行，实况流也不会相互穿插。

import (
	"context"
	"sync"
)

type exclusiveSessionKey struct{}

type exclusiveSessionToken struct{}

type inferenceGate struct {
	mu        sync.Mutex
	active    int
	exclusive *exclusiveSessionToken
	waiters   int
	changed   chan struct{}
}

var exclusiveGate = newInferenceGate()

func newInferenceGate() *inferenceGate {
	return &inferenceGate{changed: make(chan struct{})}
}

// broadcastLocked 唤醒所有等待者（需持有 mu）。
func (g *inferenceGate) broadcastLocked() {
	close(g.changed)
	g.changed = make(chan struct{})
}

// AcquireSharedInference 获取一次普通模型调用的共享推理许可。
// 独占会话进行中或已有独占会话在等待时阻塞；ctx 取消时返回错误。
func AcquireSharedInference(ctx context.Context) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		g := exclusiveGate
		g.mu.Lock()
		if g.exclusive == nil && g.waiters == 0 {
			g.active++
			g.mu.Unlock()
			return func() { g.releaseShared() }, nil
		}
		changed := g.changed
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-changed:
		}
	}
}

func (g *inferenceGate) releaseShared() {
	g.mu.Lock()
	if g.active > 0 {
		g.active--
	}
	if g.active == 0 {
		g.broadcastLocked()
	}
	g.mu.Unlock()
}

// BeginExclusiveInference 进入一段独占推理会话。
//
// 返回的会话上下文供会话内部模型调用使用（跳过一次性的共享门闸与模型调用租约）；
// 会话本身持有模型调用共享租约，避免整理期间主模型被卸载。
// 返回的释放函数必须调用，且重复调用安全。
func BeginExclusiveInference(ctx context.Context) (context.Context, func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if InExclusiveInference(ctx) {
		return ctx, func() {}, nil
	}
	// 先拿模型调用共享租约（阻止切换方在整理期间卸载模型），再抢推理独占门闸。
	// 顺序与普通调用一致：调用租约 → 推理门闸，避免与切换写锁互相等待。
	releaseLease := AcquireCall()
	token, err := exclusiveGate.acquireExclusive(ctx)
	if err != nil {
		releaseLease()
		return ctx, nil, err
	}
	sessionCtx := context.WithValue(ctx, exclusiveSessionKey{}, token)
	var once sync.Once
	release := func() {
		once.Do(func() {
			exclusiveGate.releaseExclusive(token)
			releaseLease()
		})
	}
	return sessionCtx, release, nil
}

// acquireExclusive 排他地占用推理门闸：等待普通调用清空，并阻止新的普通调用进入。
func (g *inferenceGate) acquireExclusive(ctx context.Context) (*exclusiveSessionToken, error) {
	g.mu.Lock()
	g.waiters++
	for {
		if g.exclusive == nil && g.active == 0 {
			token := &exclusiveSessionToken{}
			g.exclusive = token
			g.waiters--
			g.broadcastLocked()
			g.mu.Unlock()
			return token, nil
		}
		changed := g.changed
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			g.mu.Lock()
			g.waiters--
			if g.waiters < 0 {
				g.waiters = 0
			}
			g.broadcastLocked()
			g.mu.Unlock()
			return nil, ctx.Err()
		case <-changed:
			g.mu.Lock()
		}
	}
}

func (g *inferenceGate) releaseExclusive(token *exclusiveSessionToken) {
	g.mu.Lock()
	if g.exclusive == token {
		g.exclusive = nil
		g.broadcastLocked()
	}
	g.mu.Unlock()
}

// InExclusiveInference 报告上下文是否处于当前生效的独占推理会话中。
func InExclusiveInference(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	token, _ := ctx.Value(exclusiveSessionKey{}).(*exclusiveSessionToken)
	if token == nil {
		return false
	}
	g := exclusiveGate
	g.mu.Lock()
	ok := g.exclusive == token
	g.mu.Unlock()
	return ok
}
