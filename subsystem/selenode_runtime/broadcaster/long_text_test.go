package broadcaster

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
)

func stubChunkAudio(t *testing.T, marker byte) string {
	t.Helper()
	pcm := []byte{marker, 0, marker + 1, 0}
	return base64.StdEncoding.EncodeToString(encodePCM16WAV(pcm, 24000))
}

func withChunkSynthesizer(t *testing.T, fn func(context.Context, TTSRequest) (map[string]any, int)) {
	t.Helper()
	original := synthesizeSingleFunc
	synthesizeSingleFunc = fn
	t.Cleanup(func() { synthesizeSingleFunc = original })
}

func TestSynthesizeLongTextSequencesAndJoinsAudio(t *testing.T) {
	var mu sync.Mutex
	var texts []string
	withChunkSynthesizer(t, func(_ context.Context, req TTSRequest) (map[string]any, int) {
		mu.Lock()
		texts = append(texts, req.Text)
		index := len(texts)
		mu.Unlock()
		return synthPayload("Qwen", stubChunkAudio(t, byte(index)), 1, index > 1), http.StatusOK
	})

	chunks := []string{"第一段。", "第二段！", "第三段？"}
	payload, status := synthesizeLongText(context.Background(), TTSRequest{Text: strings.Join(chunks, "")},
		chunks, time.Second)
	if status != http.StatusOK {
		t.Fatalf("合成长文本失败: status=%d payload=%v", status, payload)
	}
	if got := strings.Join(texts, "|"); got != strings.Join(chunks, "|") {
		t.Fatalf("合成顺序或文本错误: %q", got)
	}
	audio, _ := payload["audio"].(string)
	pcm, rate, err := decodeWAVPCM16(audio)
	if err != nil {
		t.Fatal(err)
	}
	expectedPCM := []byte{1, 0, 2, 0, 2, 0, 3, 0, 3, 0, 4, 0}
	if rate != 24000 || string(pcm) != string(expectedPCM) {
		t.Fatalf("合并音频采样率或段顺序错误: rate=%d pcm=%v", rate, pcm)
	}
	if payload["chunks"] != 3 || payload["cached"] != false {
		t.Fatalf("长文本元数据错误: %+v", payload)
	}
}

func TestSynthesizeLongTextStopsAfterFailure(t *testing.T) {
	calls := 0
	withChunkSynthesizer(t, func(_ context.Context, req TTSRequest) (map[string]any, int) {
		calls++
		if calls == 2 {
			return errPayload("模拟引擎失败"), http.StatusInternalServerError
		}
		return synthPayload("Qwen", stubChunkAudio(t, byte(calls)), 1, false), http.StatusOK
	})

	chunks := []string{"一", "二", "三"}
	payload, status := synthesizeLongText(context.Background(), TTSRequest{}, chunks, time.Second)
	if status != http.StatusInternalServerError {
		t.Fatalf("第二段失败应返回 500，实得 %d", status)
	}
	if calls != 2 {
		t.Fatalf("失败后不应继续第三段，实际调用 %d 次", calls)
	}
	if msg, _ := payload["error"].(string); !strings.Contains(msg, "第 2/3 段") {
		t.Fatalf("错误应标明段号: %q", msg)
	}
	if _, exists := payload["audio"]; exists {
		t.Fatal("缺段结果不能携带音频")
	}
}

func TestSynthesizeLongTextTimeoutReturnsAndStopsScheduling(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	finished := make(chan struct{})
	withChunkSynthesizer(t, func(ctx context.Context, req TTSRequest) (map[string]any, int) {
		if calls.Add(1) == 1 {
			<-release
			close(finished)
		}
		return synthPayload("Qwen", stubChunkAudio(t, 1), 1, false), http.StatusOK
	})
	t.Cleanup(func() {
		close(release)
		select {
		case <-finished:
		case <-time.After(time.Second):
			t.Error("超时后的后台合成协程未结束")
		}
	})

	chunks := []string{"慢片段", "不应开始"}
	start := time.Now()
	payload, status := synthesizeLongText(context.Background(), TTSRequest{}, chunks, 20*time.Millisecond)
	if status != http.StatusGatewayTimeout {
		t.Fatalf("超时应返回 504，实得 %d", status)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("调用方没有在超时后及时返回: %s", elapsed)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("超时后不能调度下一段，实际调用 %d 次", got)
	}
	if msg, _ := payload["error"].(string); !strings.Contains(msg, "第 1/2 段合成超时") {
		t.Fatalf("超时错误不明确: %q", msg)
	}
}

func TestSynthesizeLongTextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	withChunkSynthesizer(t, func(_ context.Context, req TTSRequest) (map[string]any, int) {
		calls++
		return nil, http.StatusOK
	})
	payload, status := synthesizeLongText(ctx, TTSRequest{}, []string{"一", "二"}, time.Second)
	if status != http.StatusRequestTimeout || calls != 0 {
		t.Fatalf("已取消请求不应开始合成: status=%d calls=%d", status, calls)
	}
	if msg, _ := payload["error"].(string); !strings.Contains(msg, "取消") {
		t.Fatalf("应返回取消说明: %q", msg)
	}
}

func TestWaitForChunkRecoversPanic(t *testing.T) {
	withChunkSynthesizer(t, func(_ context.Context, req TTSRequest) (map[string]any, int) {
		panic("模拟原生边界 panic")
	})
	out := waitForChunk(context.Background(), time.Second, TTSRequest{})
	if out.err == nil || !strings.Contains(fmt.Sprint(out.err), "panic") {
		t.Fatalf("panic 应转成错误结果，实得 %+v", out)
	}
}

func TestResolveSplitPolicyUsesConfiguredDefaults(t *testing.T) {
	original := ttsConfigFunc
	ttsConfigFunc = hconfig.DefaultTTSPolicy
	t.Cleanup(func() { ttsConfigFunc = original })
	threshold, maxChunk, timeout := resolveSplitPolicy()
	if threshold <= 0 || maxChunk <= 0 || timeout <= 0 {
		t.Fatalf("切片策略应有正值默认值: %d %d %s", threshold, maxChunk, timeout)
	}
}

func TestLockSlotContextCancellationDoesNotLeakLock(t *testing.T) {
	for len(slotLockCh) > 0 {
		unlockSlot()
	}
	lockSlot()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := lockSlotContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消等待应返回 context.Canceled，实得 %v", err)
	}
	unlockSlot()

	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	if err := lockSlotContext(ctx2); err != nil {
		t.Fatalf("取消的排队请求泄漏了槽位: %v", err)
	}
	unlockSlot()
}

func TestSynthesizeContextShortTextKeepsOriginalRequest(t *testing.T) {
	originalConfig := ttsConfigFunc
	ttsConfigFunc = func() hconfig.TTSPolicy {
		return hconfig.TTSPolicy{SplitThresholdRunes: 200, MaxChunkRunes: 200, ChunkTimeoutSeconds: 5}
	}
	t.Cleanup(func() { ttsConfigFunc = originalConfig })

	var got TTSRequest
	withChunkSynthesizer(t, func(_ context.Context, req TTSRequest) (map[string]any, int) {
		got = req
		return synthPayload("Qwen", stubChunkAudio(t, 7), 1, false), http.StatusOK
	})
	text := "[happy]短文本原样传递。"
	payload, status := SynthesizeContext(context.Background(), TTSRequest{Text: text, Engine: EngineQwen})
	if status != http.StatusOK || payload["success"] != true {
		t.Fatalf("短文本合成失败: status=%d payload=%v", status, payload)
	}
	if got.Text != text || got.emotionTagsPrepared {
		t.Fatalf("短文本不应预处理或切片: %+v", got)
	}
	if _, exists := payload["chunks"]; exists {
		t.Fatal("短文本响应不应变成长文本合并响应")
	}
}
