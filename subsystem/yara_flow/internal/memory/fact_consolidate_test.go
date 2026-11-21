package memory

import (
	"context"
	"testing"
	"time"
)

// 再次合并不能越合越短、丢掉数字。
func TestMergeLosesDetail(t *testing.T) {
	if !mergeLosesDetail("模型量化为Q4，显存8G开到256K上下文", "模型量化") {
		t.Fatal("明显变短应判定为丢细节")
	}
	if !mergeLosesDetail("显存8G开到256K上下文", "显存够用，上下文很长") {
		t.Fatal("数字丢失应判定为丢细节")
	}
	if mergeLosesDetail("在排查下载文件损坏", "在排查下载文件损坏，怀疑杀软拦截") {
		t.Fatal("信息变多不应判定为丢细节")
	}
}
func TestConsolidateFactsMergesFragmentsAcrossScopes(t *testing.T) {
	m := openTestMemory(t, nil)
	now := time.Now().UnixMilli()
	mustExec(t, m, `INSERT INTO mem_facts(id,person_id,scope_id,fact_key,value_text,confidence,valid_from,last_seen_ts,source_msg_ids,cardinality,conflict_group,status) VALUES
		(1,'p1','group:1','陈述','内存满了',0.8,?,?,'[1]','set','g1','active'),
		(2,'p1','group:1','陈述','把你杀软关了',0.9,?,?,'[2]','set','g2','active'),
		(3,'p1','group:2','陈述','怀疑下载的文件损坏了',0.7,?,?,'[3]','set','g3','active')`,
		now, now, now, now, now, now)

	m.SetChatModel(&fakeChat{consolidateReply: `{"groups":[{"ids":[1,2,3],"value":"在排查下载文件损坏，怀疑杀软拦截","section":"近期互动","stability":"recent"}],"drop":[]}`})
	report, err := m.ConsolidateFactsOnce(context.Background(), false, 1, true)
	if err != nil {
		t.Fatalf("整理失败: %v", err)
	}
	if report.Merged != 1 {
		t.Fatalf("3 条跨 2 个群，应合并掉 1 条，实际 %d", report.Merged)
	}

	var active, superseded int
	_ = m.db.QueryRow(`SELECT COUNT(*) FROM mem_facts WHERE status='active'`).Scan(&active)
	_ = m.db.QueryRow(`SELECT COUNT(*) FROM mem_facts WHERE status='superseded'`).Scan(&superseded)
	if active != 2 || superseded != 1 {
		t.Fatalf("每个群应留 1 条活跃，实际 active=%d superseded=%d", active, superseded)
	}

	rows, err := m.db.Query(`SELECT scope_id, value_text FROM mem_facts WHERE status='active' ORDER BY scope_id`)
	if err != nil {
		t.Fatalf("读取结果失败: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var scope, value string
		if err := rows.Scan(&scope, &value); err != nil {
			t.Fatalf("扫描失败: %v", err)
		}
		if value != "在排查下载文件损坏，怀疑杀软拦截" {
			t.Fatalf("%s 未写入合并结果: %q", scope, value)
		}
	}

	var watermarks int
	_ = m.db.QueryRow(`SELECT COUNT(*) FROM mem_state WHERE key LIKE 'fact_consolidated:%'`).Scan(&watermarks)
	if watermarks != 1 {
		t.Fatalf("应记录 1 条整理水位，实际 %d", watermarks)
	}
}

// 预演不写库、不动水位。
func TestConsolidateFactsDryRunKeepsData(t *testing.T) {
	m := openTestMemory(t, nil)
	now := time.Now().UnixMilli()
	mustExec(t, m, `INSERT INTO mem_facts(id,person_id,scope_id,fact_key,value_text,confidence,valid_from,last_seen_ts,source_msg_ids,cardinality,conflict_group,status) VALUES
		(1,'p1','group:1','陈述','内存满了',0.8,?,?,'[1]','set','g1','active'),
		(2,'p1','group:1','陈述','把你杀软关了',0.9,?,?,'[2]','set','g2','active')`,
		now, now, now, now)

	m.SetChatModel(&fakeChat{consolidateReply: `{"groups":[{"ids":[1,2],"value":"在排查下载文件损坏","section":"近期互动","stability":"recent"}],"drop":[]}`})
	if _, err := m.ConsolidateFactsOnce(context.Background(), true, 1, true); err != nil {
		t.Fatalf("预演失败: %v", err)
	}

	var active, watermarks int
	_ = m.db.QueryRow(`SELECT COUNT(*) FROM mem_facts WHERE status='active'`).Scan(&active)
	_ = m.db.QueryRow(`SELECT COUNT(*) FROM mem_state WHERE key LIKE 'fact_consolidated:%'`).Scan(&watermarks)
	if active != 2 || watermarks != 0 {
		t.Fatalf("预演不应改数据，实际 active=%d watermarks=%d", active, watermarks)
	}
}
