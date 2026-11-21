package psyche

import (
	"strings"
	"testing"
)

func TestPendingOpLifecycle(t *testing.T) {
	st := newTestStore(t, true)
	id, err := st.AddPendingOp("send_file", "想把《笔记.md》发到群 123", `{"group_id":"123"}`)
	if err != nil || id <= 0 {
		t.Fatalf("AddPendingOp = %d, %v", id, err)
	}

	list, err := st.PendingOps("pending", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Detail == "" || list[0].Status != "pending" {
		t.Fatalf("待办列表不对: %+v", list)
	}

	if err := st.ResolvePendingOp(id, "rejected"); err != nil {
		t.Fatal(err)
	}
	pending, _ := st.PendingOps("pending", 10)
	if len(pending) != 0 {
		t.Fatalf("处理过的待办不该还在 pending 里: %+v", pending)
	}
	rejected, _ := st.PendingOps("rejected", 10)
	if len(rejected) != 1 || rejected[0].ResolvedAt == 0 {
		t.Fatalf("拒绝记录不对: %+v", rejected)
	}
}

func TestExpirePendingOps(t *testing.T) {
	st := newTestStore(t, true)
	if _, err := st.db.Exec(`
		INSERT INTO psyche_pending_ops (ts, op, detail, payload, status)
		VALUES (?, 'send_file', '旧待办', '', 'pending')`, nowUnix()-48*3600); err != nil {
		t.Fatal(err)
	}
	fresh, err := st.AddPendingOp("send_file", "新待办", "")
	if err != nil {
		t.Fatal(err)
	}

	n, err := st.ExpirePendingOps(24 * 3600)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("应过期 1 条, got %d", n)
	}
	pending, _ := st.PendingOps("pending", 10)
	if len(pending) != 1 || pending[0].ID != fresh {
		t.Fatalf("过期后只该剩下新待办: %+v", pending)
	}
}

func TestRequestApprovalWritesThought(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	id, err := w.RequestApproval("send_file", "想把《分析.md》发到群 999", `{"group_id":"999"}`)
	if err != nil {
		t.Fatal(err)
	}
	if id <= 0 {
		t.Fatal("应返回待办 id")
	}
	thoughts, err := st.Thoughts(5)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, th := range thoughts {
		if th.Kind == "intent" && strings.Contains(th.Content, "先问问你") {
			found = true
		}
	}
	if !found {
		t.Fatalf("应在念头里记一笔: %+v", thoughts)
	}
}

func TestRejectPendingOpWritesReflection(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	id, err := w.RequestApproval("permanent_delete", "想永久删掉《旧文件.txt》", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.ApprovePendingOp(id, false); err != nil {
		t.Fatal(err)
	}

	op, err := st.PendingOpByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if op.Status != "rejected" {
		t.Fatalf("拒绝后状态 = %q", op.Status)
	}
	thoughts, _ := st.Thoughts(5)
	found := false
	for _, th := range thoughts {
		if th.Kind == "reflection" && strings.Contains(th.Content, "那就算了") {
			found = true
		}
	}
	if !found {
		t.Fatalf("拒绝后应写一条反思念头: %+v", thoughts)
	}
}

func TestApproveSendFileWithoutSenderKeepsPending(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	id, err := w.RequestApproval("send_file", "想把《x.md》发到群 1", `{"group_id":"1","file_path":"x.md","file_name":"x.md"}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.ApprovePendingOp(id, true); err == nil {
		t.Fatal("没有发文件能力时应该报错")
	}
	op, err := st.PendingOpByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if op.Status != "pending" {
		t.Fatalf("执行失败时不应标记已批准，got %q", op.Status)
	}
}

func TestApproveAlreadyResolvedFails(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	id, _ := w.RequestApproval("send_file", "测试", "")
	if err := w.ApprovePendingOp(id, false); err != nil {
		t.Fatal(err)
	}
	if err := w.ApprovePendingOp(id, true); err == nil {
		t.Fatal("重复处理应该报错")
	}
}
