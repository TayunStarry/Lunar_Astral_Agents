package persona

// runtime_partner_test.go 对话者索引的两条边界：原始时间回填与人格间不显示态度。

import "testing"

func TestStampArchivedTimesUsesCachedMilliseconds(t *testing.T) {
	cacheMu.Lock()
	previous := cachedMessages
	cachedMessages = []CachedMessage{{ID: "m-1", Timestamp: 1700000000123}}
	cacheMu.Unlock()
	t.Cleanup(func() {
		cacheMu.Lock()
		cachedMessages = previous
		cacheMu.Unlock()
	})

	messages := []PostMessage{{ID: "m-1"}}
	stampArchivedTimes(messages)
	if messages[0].Timestamp != 1700000000 {
		t.Fatalf("应按秒回填原始发言时间，实际 %d", messages[0].Timestamp)
	}

	missing := []PostMessage{{ID: "missing"}}
	stampArchivedTimes(missing)
	if missing[0].Timestamp != 0 {
		t.Fatalf("缓存缺失时应保持 0，实际 %d", missing[0].Timestamp)
	}
}

func TestPartnerAttitudeSkipsPersona(t *testing.T) {
	if got := partnerAttitude("琉璃"); got != "" {
		t.Fatalf("人格之间不渲染态度，实际 %q", got)
	}
}
