package memory

import "testing"

func TestInjectionFusionWeights(t *testing.T) {
	recall := injectionFusionWeights("你还记得上次吃火锅吗")
	if recall[2] <= recall[0] || recall[2] <= recall[1] {
		t.Fatalf("回溯旧事应偏原话: %v", recall)
	}

	attr := injectionFusionWeights("我喜欢吃什么")
	if attr[0] <= attr[2] {
		t.Fatalf("问属性应偏事实: %v", attr)
	}

	def := injectionFusionWeights("今天天气怎么样")
	if def[0] != 0.4 || def[1] != 0.3 || def[2] != 0.3 {
		t.Fatalf("默认权重不符: %v", def)
	}
}

func TestFuseInjectionChannelsPrefersRawForRecallQuery(t *testing.T) {
	facts := []RecallItem{{Kind: KindFact, ID: 1, Rank: 0.9, EventTS: 100}}
	raws := []RecallItem{{Kind: KindRaw, ID: 2, Rank: 0.8, EventTS: 200}}
	got := fuseInjectionChannels(facts, nil, raws, injectionFusionWeights("你还记得上次吗"), 60)
	if len(got) != 2 {
		t.Fatalf("应保留两条，实际 %d", len(got))
	}
	if got[0].Kind != KindRaw {
		t.Fatalf("回溯旧事时原话应排第一，实际 %+v", got)
	}
}
