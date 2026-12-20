package taskprogress

import "testing"

func TestReportMonotonicAndEnd(t *testing.T) {
	Begin("t1", "测试任务")
	defer End("t1")
	Report("t1", "ar", 10, 100)
	if got := List()[0].Percent; got != 10 {
		t.Fatalf("首次上报应为 10%%，实际 %d", got)
	}
	Report("t1", "ar", 5, 100) // 回退不应生效
	if got := List()[0].Percent; got != 10 {
		t.Fatalf("进度不应回退，实际 %d", got)
	}
	Report("t1", "dit", 90, 100)
	if got := List()[0]; got.Percent != 90 || got.Stage != "dit" {
		t.Fatalf("阶段/进度未更新：%+v", got)
	}
	End("t1")
	list := List()
	if len(list) != 1 || !list[0].Finished || list[0].Percent != 100 {
		t.Fatalf("结束后应为完成态 100%%：%+v", list)
	}
}

func TestFailKeepsReasonAndStarted(t *testing.T) {
	Begin("t3", "失败任务")
	SetPercent("t3", "生成", 30)
	if e := List()[0]; e.Started.IsZero() || e.Finished || e.Error != "" {
		t.Fatalf("开始后应记录 Started 且未失败：%+v", e)
	}
	Fail("t3", "超时")
	list := List()
	for _, e := range list {
		if e.Key != "t3" {
			continue
		}
		if !e.Finished || e.Error != "超时" || e.Percent != 30 {
			t.Fatalf("Fail 应保留失败原因且不伪造 100%%：%+v", e)
		}
		if e.Started.IsZero() {
			t.Fatalf("Started 不应丢失：%+v", e)
		}
		return
	}
	t.Fatalf("未找到失败任务：%+v", list)
}

func TestReportCreatesMissingTask(t *testing.T) {
	Report("t2", "vae", 1, 2)
	defer End("t2")
	list := List()
	found := false
	for _, e := range list {
		if e.Key == "t2" {
			found = true
			if e.Percent != 50 {
				t.Fatalf("未 Begin 的任务也应按上报建表：%+v", e)
			}
		}
	}
	if !found {
		t.Fatalf("未 Begin 的任务也应按上报建表：%+v", list)
	}
}
