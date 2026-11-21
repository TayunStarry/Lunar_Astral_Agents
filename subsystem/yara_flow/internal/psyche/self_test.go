package psyche

import (
	"context"
	"testing"
)

func TestParseSelfJSON(t *testing.T) {
	raw := "```json\n{\"tastes\":[\"原神PV\"],\"doing\":[\"看原神PV\"],\"caring\":[\"群里的朋友\"],\"narrative\":\"最近一直在刷原神的PV。\"}\n```"
	got, ok := parseSelfJSON(raw)
	if !ok {
		t.Fatal("parseSelfJSON returned false")
	}
	if len(got.Tastes) != 1 || got.Narrative == "" {
		t.Fatalf("unexpected self card: %+v", got)
	}
	if _, ok := parseSelfJSON(`{"tastes":[],"doing":[],"caring":[],"narrative":""}`); ok {
		t.Fatal("empty self card should fail")
	}
}

func TestSelfFilterDropsUnsupportedItems(t *testing.T) {
	corpus := "[2026-10-24] 今天看了原神7.2的PV，觉得剧情有点担心。"
	next, ok := parseSelfJSON(`{"tastes":["原神PV","草莓蛋糕"],"doing":["看原神PV"],"caring":[],"narrative":"今天看了原神的PV，有点担心剧情。"}`)
	if !ok {
		t.Fatal("parse failed")
	}

	tastes := filterSupported(next.Tastes, corpus, 5, nil)
	if len(tastes) != 1 || tastes[0] != "原神PV" {
		t.Fatalf("unsupported taste should be dropped, got %+v", tastes)
	}

	if !narrativeSupported(next.Narrative, corpus) {
		t.Fatal("narrative with enough diary overlap should pass")
	}
	if narrativeSupported("昨天去火星种土豆了。", corpus) {
		t.Fatal("unrelated narrative should be rejected")
	}

	prev := []string{"旧的喜欢"}
	if got := filterSupported([]string{"完全无关的内容"}, corpus, 5, prev); len(got) != 1 || got[0] != "旧的喜欢" {
		t.Fatalf("should fall back to previous items, got %+v", got)
	}
}

func TestRefreshSelfStoresCard(t *testing.T) {
	st := newTestStore(t, true)
	if _, err := st.InsertDiary(Diary{
		Day:         "2026-10-24",
		Content:     "今天看了原神7.2的PV，觉得剧情有点担心。",
		MoodSummary: "有点担心",
	}); err != nil {
		t.Fatal(err)
	}

	f := &thinkLLM{reply: `{"tastes":["原神PV"],"doing":["看原神PV"],"caring":[],"narrative":"今天看了原神的PV，有点担心剧情。"}`}
	w := &Watcher{store: st, selfWriter: NewSelfWriter(f)}

	card, err := w.RefreshSelf(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if card == nil || len(card.Tastes) != 1 || card.UpdatedAt <= 0 {
		t.Fatalf("unexpected self card: %+v", card)
	}

	saved, err := st.Self()
	if err != nil {
		t.Fatal(err)
	}
	if saved.Narrative == "" || len(saved.Doing) != 1 {
		t.Fatalf("self card not persisted: %+v", saved)
	}
}
