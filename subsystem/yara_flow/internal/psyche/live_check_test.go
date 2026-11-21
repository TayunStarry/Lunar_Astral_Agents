//go:build live

package psyche

import (
	"context"
	"testing"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
)

type fakeLLM struct{}

func (fakeLLM) Chat(_ []llm.ChatMessage) (string, error) {
	return `{"summary":"我看了这个视频，觉得挺有意思。","feeling":"有点想再看一遍。","tags":["测试"]}`, nil
}

func (fakeLLM) ChatEx(_ []llm.ChatMessage) (*llm.ChatResponse, error) {
	s, _ := fakeLLM{}.Chat(nil)
	return &llm.ChatResponse{Content: s, PromptTokens: 10, CompletionTokens: 20}, nil
}

// 只在显式 -tags live 时运行，验证真实 B 站接口与解析。
func TestLiveBili(t *testing.T) {
	c := NewBiliClient(15)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	v, err := c.View(ctx, "BV1Qpa86DErX")
	if err != nil {
		t.Fatal(err)
	}
	if v.Title == "" || v.CID == 0 {
		t.Fatalf("bad video: %+v", v)
	}
	t.Logf("title=%s owner=%s duration=%d cid=%d", v.Title, v.OwnerName, v.Duration, v.CID)

	dm, err := c.Danmaku(ctx, v.CID, 200)
	if err != nil {
		t.Logf("danmaku error: %v", err)
	} else {
		t.Logf("danmaku=%d", len(dm))
	}

	cm, err := c.Comments(ctx, v.AID, 20)
	if err != nil {
		t.Logf("comments error: %v", err)
	} else {
		t.Logf("comments=%d", len(cm))
	}

	pick, err := c.RankingPick(ctx, nil)
	if err != nil {
		t.Logf("ranking error: %v", err)
	} else {
		t.Logf("pick=%s / %s / %ds", pick.BVID, pick.Title, pick.Duration)
	}

	bvs, err := c.SearchBVIDs(ctx, "生活")
	if err != nil {
		t.Logf("search error: %v", err)
	} else {
		t.Logf("search=%d first=%s", len(bvs), bvs[0])
	}
}

func TestLiveWatch(t *testing.T) {
	config.AppConfig.Bot.Nickname = "语瞳"
	st := newTestStore(t, true)
	w := NewWatcher(st, config.PsycheBilibiliConfig{
		MaxDanmaku: 50, MaxComments: 5, CoverVision: false, RequestTimeoutSec: 15,
	}, fakeLLM{}, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	res, err := w.Watch(ctx, "BV1Qpa86DErX", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Video.Title == "" || res.Summary.Summary == "" || res.Tokens != 30 {
		t.Fatalf("unexpected result: %+v", res)
	}
	cur := st.Current()
	if cur.IsActive() || cur.RecentTitle == "" || cur.RecentNote == "" {
		t.Fatalf("unexpected state: %+v", cur)
	}
	acts, _ := st.Acts(5)
	if len(acts) != 1 || !acts[0].OK {
		t.Fatalf("unexpected acts: %+v", acts)
	}
	t.Logf("watched %s, summary=%s", res.Video.Title, res.Summary.Summary)
}
