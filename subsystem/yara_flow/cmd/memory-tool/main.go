// memory-tool 是记忆库的维护命令：审计、清理、回填、用指定模型重跑。
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/embedding"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/memory"
	"YaraFlow/internal/storage"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	configPath := fs.String("config", "", "配置文件路径，默认 <运行时目录>/configs/config.yaml")
	dbPath := fs.String("db", "", "数据库路径，默认 <运行时目录>/data/yaraflow.db")
	task := fs.String("task", "", "抽取模型任务，默认 tool_use（记忆统一走工具池）")
	apply := fs.Bool("apply", false, "真正执行（cleanup/replay 默认只预演）")
	clear := fs.Bool("clear", false, "replay 前清空 facts/episodes/profiles（危险，需显式指定；不加则只续跑）")
	since := fs.String("since", "", "replay/requeue 起点，格式 2006-01-02")
	limit := fs.Int("limit", 0, "replay 最多重跑多少条消息，0=全部")
	dropBot := fs.Bool("drop-bot-episodes", false, "隐藏机器人自己的情景")
	maxPerKey := fs.Int("max-live-per-key", 8, "同一人多值键最多保留几条")
	shard := fs.String("shard", "", "并发分片 i/n，例如 0/5：多进程各跑队列的一部分")
	modelKey := fs.String("model", "", "指定模型键，覆盖任务池的选择策略")
	_ = fs.Parse(os.Args[2:])

	if err := run(cmd, *configPath, *dbPath, *task, *apply, *clear, *since, *limit, *dropBot, *maxPerKey, *shard, *modelKey); err != nil {
		fmt.Fprintf(os.Stderr, "✗ %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Println(`用法: memory-tool <command> [flags]

命令:
  audit       查看记忆库质量
  clear       清空全部记忆表（不含聊天记录），执行前自动备份
  cleanup     规范键/关闭重复/截断过长内容（默认预演，加 --apply 执行）
  replay      用指定模型重跑历史消息（需 --apply；--clear 先清空）
  requeue     把失败放弃的消息重新放回队列（默认预演，加 --apply 执行）
  reconcile   用模型整理存量同键多值：判断单值/多值并关掉旧值（默认预演）
  consolidate-facts 整理存量人物事实：同事件合并、一次性内容丢弃（默认预演）
  backfill    给缺失向量的事实/情景补 embedding
  model       查看指定任务解析到的模型
  probe       用指定任务模型做一次 JSON 抽取测试（不写库）
  probe-extract 用真实抽取提示词跑最近几条消息（不写库）

常用:
  memory-tool audit
  memory-tool replay --apply --limit 2000            # 续跑队列，不清空
  memory-tool replay --apply --clear --limit 2000    # 危险：先清空再重跑
  memory-tool requeue --apply --limit 500            # 分批重放失败消息
  memory-tool cleanup --apply --drop-bot-episodes

运维命令，普通用户无需使用。记忆抽取统一走 tool_use 模型池。`)
}

func run(cmd, configPath, dbPath, task string, apply, clear bool, sinceRaw string, limit int, dropBot bool, maxPerKey int, shardRaw, modelKey string) error {
	if err := config.Init(configPath); err != nil {
		return fmt.Errorf("加载配置失败: %w", err)
	}
	if err := storage.Init(dbPath); err != nil {
		return fmt.Errorf("打开数据库失败: %w", err)
	}
	defer storage.Close()
	if err := llm.LoadConfig(); err != nil {
		return fmt.Errorf("加载模型配置失败: %w", err)
	}

	ctx := context.Background()
	m, err := openMemory(ctx)
	if err != nil {
		return err
	}
	defer m.Close()

	switch cmd {
	case "audit":
		report, err := m.Audit(ctx)
		if err != nil {
			return err
		}
		return printJSON(report)
	case "clear":
		return clearMemory(ctx)
	case "model":
		return printModel(task)
	case "probe":
		return probeModel(task)
	case "probe-extract":
		return probeExtraction(ctx, m, task, limit)
	case "cleanup":
		report, err := m.CleanupLegacy(ctx, memory.CleanupOptions{
			DryRun:          !apply,
			MaxLivePerKey:   maxPerKey,
			MaxFactRunes:    60,
			MaxEpisodeRunes: 200,
			HideBotEpisodes: dropBot,
		})
		if err != nil {
			return err
		}
		if !apply {
			fmt.Println("（预演，未落库；确认后加 --apply）")
		}
		return printJSON(report)
	case "backfill":
		res, err := m.BackfillEmbeddings(ctx, 32)
		if err != nil {
			return err
		}
		return printJSON(res)
	case "replay":
		return replay(ctx, m, task, apply, clear, sinceRaw, limit, shardRaw, modelKey)
	case "requeue":
		return requeueAbandoned(ctx, apply, sinceRaw, limit, shardRaw)
	case "reconcile":
		return reconcileFacts(ctx, apply, limit, task)
	case "consolidate-facts":
		return consolidateFacts(ctx, m, task, apply, limit)
	default:
		usage()
		return fmt.Errorf("未知命令: %s", cmd)
	}
}

func openMemory(ctx context.Context) (*memory.Memory, error) {
	cfg := memory.DefaultConfig()
	if dim := config.AppConfig.Memory.EmbeddingDim; dim > 0 {
		cfg.Embedding.Dim = dim
	}
	if tk := config.AppConfig.Memory.TopK; tk > 0 {
		cfg.Recall.TopK = tk
	}
	if v := config.AppConfig.Memory.EpisodeDecayDays; v > 0 {
		cfg.Recall.EpisodeDecayDays = v
	}
	applyMemoryInjectConfig(&cfg)

	var emb memory.Embedder
	if modelCfg, provider, err := llm.GetModelConfig("embedding"); err == nil && modelCfg != nil && provider != nil {
		e, err := embedding.NewEmbedder(embedding.Config{Primary: embedding.ProviderConfig{
			Type:         "openai",
			BaseURL:      provider.BaseURL,
			Model:        modelCfg.ModelIdentifier,
			APIKey:       provider.APIKey,
			Dim:          cfg.Embedding.Dim,
			ProviderName: provider.Name,
			StatsModel:   modelCfg.Name,
		}})
		if err == nil {
			emb = e
			cfg.Embedding.Dim = e.Dim()
		}
	}
	return memory.Open(ctx, cfg, storage.GetDB(), emb)
}

// requeueAbandoned 把失败达到上限、已被放弃的消息重新放回待处理队列。
// 默认只预演；加 --apply 才写库。支持 --since / --limit / --shard。
func requeueAbandoned(ctx context.Context, apply bool, sinceRaw string, limit int, shardRaw string) error {
	db := storage.GetDB()
	if db == nil {
		return fmt.Errorf("数据库未初始化")
	}
	var sinceMS int64
	if sinceRaw != "" {
		t, err := time.ParseInLocation("2006-01-02", sinceRaw, time.Local)
		if err != nil {
			return fmt.Errorf("--since 格式应为 2006-01-02: %w", err)
		}
		sinceMS = t.UnixMilli()
	}
	shardIndex, shardTotal := 0, 1
	if shardRaw != "" {
		index, total, err := parseShard(shardRaw)
		if err != nil {
			return err
		}
		shardIndex, shardTotal = index, total
	}

	where := "abandoned_at IS NOT NULL"
	args := make([]any, 0, 2)
	if sinceMS > 0 {
		where += " AND created_at >= ?"
		args = append(args, sinceMS)
	}
	if shardTotal > 1 {
		where += fmt.Sprintf(" AND (msg_id %% %d) = %d", shardTotal, shardIndex)
	}

	var count int
	if err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM mem_ingest_pending WHERE "+where, args...).Scan(&count); err != nil {
		return fmt.Errorf("统计失败消息失败: %w", err)
	}
	if !apply {
		fmt.Printf("预演：符合条件 %d 条失败消息；确认后加 --apply\n", count)
		return nil
	}
	if count == 0 {
		fmt.Println("没有需要重排的失败消息")
		return nil
	}

	limitSQL := ""
	if limit > 0 {
		limitSQL = " LIMIT " + strconv.Itoa(limit)
	}
	q := `UPDATE mem_ingest_pending
		SET abandoned_at=NULL, abandon_reason='', attempts=0
		WHERE msg_id IN (
			SELECT msg_id FROM mem_ingest_pending
			WHERE ` + where + `
			ORDER BY created_at, msg_id` + limitSQL + `)`
	res, err := db.ExecContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("重排失败消息失败: %w", err)
	}
	n, _ := res.RowsAffected()
	fmt.Printf("已重排 %d 条失败消息，等待抽取\n", n)
	return nil
}

// parseShard 解析 "i/n" 形式的并发分片参数。
func parseShard(raw string) (int, int, error) {
	parts := strings.SplitN(strings.TrimSpace(raw), "/", 2)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("--shard 格式应为 i/n，例如 0/5")
	}
	index, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	total, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || total <= 1 || index < 0 || index >= total {
		return 0, 0, fmt.Errorf("--shard 参数无效: %s", raw)
	}
	return index, total, nil
}

// applyMemoryInjectConfig 把 config.yaml 的 memory.inject 覆盖到记忆模块配置。
// 零值沿用 internal/memory 的默认值；启发式印象召回需显式 enabled: true。
func applyMemoryInjectConfig(cfg *memory.Config) {
	in := config.AppConfig.Memory.Inject
	if in.MaxChars > 0 {
		cfg.Inject.MaxChars = in.MaxChars
	}
	if in.MaxFacts > 0 {
		cfg.Inject.MaxFacts = in.MaxFacts
	}
	if in.MaxEpisodes > 0 {
		cfg.Inject.MaxEpisodes = in.MaxEpisodes
	}
	if in.DedupeTurns > 0 {
		cfg.Inject.DedupeTurns = in.DedupeTurns
	}
	h := in.Heuristic
	cfg.Inject.Heuristic.Enabled = h.Enabled
	if h.WindowSize > 0 {
		cfg.Inject.Heuristic.WindowSize = h.WindowSize
	}
	if h.Limit > 0 {
		cfg.Inject.Heuristic.Limit = h.Limit
	}
	if h.MaxChars > 0 {
		cfg.Inject.Heuristic.MaxChars = h.MaxChars
	}
	if h.MinIntervalSeconds > 0 {
		cfg.Inject.Heuristic.MinIntervalSeconds = h.MinIntervalSeconds
	}
	if h.MinNewMessages > 0 {
		cfg.Inject.Heuristic.MinNewMessages = h.MinNewMessages
	}
	if h.CacheTTLSeconds > 0 {
		cfg.Inject.Heuristic.CacheTTLSeconds = h.CacheTTLSeconds
	}
}

func replay(ctx context.Context, m *memory.Memory, task string, apply, clear bool, sinceRaw string, limit int, shardRaw, modelKey string) error {
	if !apply {
		return fmt.Errorf("replay 会清空并重写记忆，确认后加 --apply")
	}
	if task == "" {
		task = "tool_use"
	}
	modelCfg, _, err := llm.GetModelConfig(task)
	if err != nil || modelCfg == nil {
		return fmt.Errorf("任务 %q 没有可用模型", task)
	}
	if modelKey != "" {
		m.SetChatModel(llm.NewSingleModelProvider(task, modelKey))
	} else {
		m.SetChatModel(llm.NewRandomModelProvider(task))
	}
	if shardRaw != "" {
		index, total, err := parseShard(shardRaw)
		if err != nil {
			return err
		}
		m.SetShard(index, total)
	}
	if qq := strings.TrimSpace(config.AppConfig.Bot.QQ); qq != "" {
		m.SetBotIdentity(qq)
	}

	var since time.Time
	if sinceRaw != "" {
		t, err := time.ParseInLocation("2006-01-02", sinceRaw, time.Local)
		if err != nil {
			return fmt.Errorf("--since 格式应为 2006-01-02: %w", err)
		}
		since = t
	}
	if clear {
		if err := backupDatabase(); err != nil {
			return fmt.Errorf("备份数据库失败: %w", err)
		}
	}
	report, err := m.ReplayAll(ctx, memory.ReplayOptions{Clear: clear, Since: since, Limit: limit})
	if err != nil {
		return err
	}
	fmt.Printf("抽取模型: %s\n", task)
	return printJSON(report)
}

func probeModel(task string) error {
	if task == "" {
		task = "tool_use"
	}
	p := llm.NewRandomModelProvider(task)
	out, err := p.Chat([]llm.ChatMessage{
		{Role: "system", Content: "你是记忆抽取器，只输出 JSON，不要解释。"},
		{Role: "user", Content: `消息：我叫阿红，今年25岁，特别喜欢吃火锅。
允许的 key：姓名、年龄、喜欢_食物。
输出格式：{"facts":[{"key":"","value":""}],"episodes":[]}`},
	})
	if err != nil {
		return err
	}
	fmt.Printf("task=%s\n%s\n", task, out)
	return nil
}

func probeExtraction(ctx context.Context, m *memory.Memory, task string, limit int) error {
	if task == "" {
		task = "tool_use"
	}
	m.SetChatModel(llm.NewRandomModelProvider(task))
	if limit <= 0 {
		limit = 5
	}
	rows, err := storage.GetDB().QueryContext(ctx, `
		SELECT id, group_id, sender_id, sender_name, content, timestamp
		FROM messages WHERE direction != 'out' ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return err
	}
	defer rows.Close()
	var msgs []memory.Message
	for rows.Next() {
		var (
			id         int64
			groupID    string
			senderID   string
			senderName string
			content    string
			ts         int64
		)
		if err := rows.Scan(&id, &groupID, &senderID, &senderName, &content, &ts); err != nil {
			return err
		}
		msgs = append(msgs, memory.Message{
			ID:         id,
			Scope:      memory.ScopeFor(groupID, senderID),
			SenderID:   senderID,
			SenderName: senderName,
			Content:    content,
			EventTS:    time.UnixMilli(ts),
		})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	out, err := m.DebugExtraction(ctx, msgs)
	if err != nil {
		return err
	}
	fmt.Printf("task=%s messages=%d\n%s\n", task, len(msgs), out)
	return nil
}

// memoryTables 长期记忆相关表；不包含 messages / knowledge / psyche / emotion。
var memoryTables = []string{
	"mem_facts", "mem_fact_transitions", "mem_episodes", "mem_profiles",
	"mem_members", "mem_ingest_pending", "mem_state",
}

// clearMemory 清空全部记忆表，保留聊天记录。
func clearMemory(ctx context.Context) error {
	if err := backupDatabase(); err != nil {
		return fmt.Errorf("备份数据库失败: %w", err)
	}
	before := map[string]int{}
	for _, t := range memoryTables {
		var n int
		if err := storage.GetDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM `+t).Scan(&n); err == nil {
			before[t] = n
		}
	}

	tx, err := storage.GetDB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range memoryTables {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t); err != nil {
			// 旧 FTS 表可能不存在，或当前二进制没编入 fts5，跳过。
			msg := err.Error()
			if strings.Contains(msg, "no such table") || strings.Contains(msg, "no such module") {
				continue
			}
			return fmt.Errorf("清空 %s 失败: %w", t, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sqlite_sequence WHERE name LIKE 'mem_%'`); err != nil {
		return fmt.Errorf("重置自增序列失败: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return printJSON(map[string]any{"cleared": before})
}

func printModel(task string) error {
	if task == "" {
		task = "tool_use"
	}
	modelCfg, provider, err := llm.GetModelConfig(task)
	if err != nil {
		return err
	}
	return printJSON(map[string]string{
		"task":       task,
		"identifier": modelCfg.ModelIdentifier,
		"provider":   provider.Name,
	})
}

// backupDatabase 用 VACUUM INTO 生成一致性备份。
func backupDatabase() error {
	src := storage.GetDBPath()
	backup := fmt.Sprintf("%s.bak-%s", src, time.Now().Format("20060102-150405"))
	escaped := strings.ReplaceAll(backup, "'", "''")
	if _, err := storage.GetDB().Exec(`VACUUM INTO '` + escaped + `'`); err != nil {
		return err
	}
	abs, _ := filepath.Abs(backup)
	fmt.Printf("已备份数据库: %s\n", abs)
	return nil
}

func printJSON(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}

type reconcileDecision struct {
	Cardinality string `json:"cardinality"`
	CurrentID   int64  `json:"current_id"`
	Reason      string `json:"reason"`
}

// reconcileFacts 用模型整理存量“同一人同一键多条活跃值”：
// 判断这是单值槽位的新旧值，还是可以同时成立的多值；单值时只留一条。
// 默认只预演，加 --apply 才写库。
func reconcileFacts(ctx context.Context, apply bool, limit int, task string) error {
	if limit <= 0 {
		limit = 50
	}
	if strings.TrimSpace(task) == "" {
		task = "tool_use"
	}
	db := storage.GetDB()
	if db == nil {
		return fmt.Errorf("数据库未就绪")
	}
	rows, err := db.QueryContext(ctx, `
		SELECT person_id, scope_id, fact_key, COUNT(*) AS n
		FROM mem_facts WHERE status='active'
		GROUP BY person_id, scope_id, fact_key
		HAVING COUNT(*) > 1
		ORDER BY n DESC LIMIT ?`, limit)
	if err != nil {
		return err
	}
	type group struct {
		person, scope, key string
	}
	var groups []group
	for rows.Next() {
		var g group
		var n int
		if err := rows.Scan(&g.person, &g.scope, &g.key, &n); err != nil {
			rows.Close()
			return err
		}
		groups = append(groups, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(groups) == 0 {
		fmt.Println("没有需要整理的重复事实")
		return nil
	}

	provider := llm.NewRandomModelProvider(task)
	now := time.Now().UnixMilli()
	changed := 0
	for _, g := range groups {
		frows, err := db.QueryContext(ctx, `SELECT id, value_text, confidence, last_seen_ts
			FROM mem_facts WHERE person_id=? AND scope_id=? AND fact_key=? AND status='active'
			ORDER BY last_seen_ts DESC, confidence DESC`, g.person, g.scope, g.key)
		if err != nil {
			fmt.Printf("跳过 %s/%s/%s：%v\n", g.person, g.scope, g.key, err)
			continue
		}
		type fact struct {
			id       int64
			value    string
			conf     float64
			lastSeen int64
		}
		var facts []fact
		var b strings.Builder
		for frows.Next() {
			var f fact
			if err := frows.Scan(&f.id, &f.value, &f.conf, &f.lastSeen); err != nil {
				continue
			}
			facts = append(facts, f)
			fmt.Fprintf(&b, "id=%d 值=%s 置信度=%.2f 最后出现=%s\n",
				f.id, f.value, f.conf, time.UnixMilli(f.lastSeen).Format("2006-01-02 15:04"))
		}
		frows.Close()
		if len(facts) < 2 {
			continue
		}
		b.WriteString("判断：这些是同一槽位的新旧值（single），还是可以同时成立（set）？\n")
		b.WriteString(`只输出 JSON：{"cardinality":"single|set","current_id":0,"reason":""}。`)
		b.WriteString("single 时 current_id 选最可信或最新的一条；不确定就 set。")

		resp, err := provider.Chat([]llm.ChatMessage{
			{Role: "system", Content: "你是记忆整理器。只输出 JSON，不要解释。"},
			{Role: "user", Content: b.String()},
		})
		if err != nil {
			fmt.Printf("模型调用失败 %s/%s/%s：%v\n", g.person, g.scope, g.key, err)
			continue
		}
		d, err := parseReconcileDecision(llm.StripThinking(resp))
		if err != nil {
			fmt.Printf("解析失败 %s/%s/%s：%v\n", g.person, g.scope, g.key, err)
			continue
		}
		mode := "multi"
		if strings.EqualFold(strings.TrimSpace(d.Cardinality), "single") {
			mode = "single"
		}
		fmt.Printf("%s/%s/%s：%d 条 → %s（current=%d）\n", g.person, g.scope, g.key, len(facts), mode, d.CurrentID)
		if !apply {
			continue
		}

		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if mode == "single" {
			groupHash := reconcileGroupHash(g.scope, g.key, "", true)
			if _, err := tx.Exec(`UPDATE mem_facts SET cardinality='single', conflict_group=?
				WHERE person_id=? AND scope_id=? AND fact_key=? AND status='active'`,
				groupHash, g.person, g.scope, g.key); err != nil {
				tx.Rollback()
				return err
			}
			keepID := d.CurrentID
			if keepID == 0 {
				keepID = facts[0].id // 已按最后出现/置信度排序
			}
			for _, f := range facts {
				if f.id == keepID {
					continue
				}
				status := "superseded"
				var invalidated any = now
				if d.CurrentID == 0 {
					status = "conflicted"
					invalidated = nil
				}
				if _, err := tx.Exec(`UPDATE mem_facts
					SET status=?, valid_to=?, invalidated_at=?, close_reason='reconciled'
					WHERE id=?`, status, now, invalidated, f.id); err != nil {
					tx.Rollback()
					return err
				}
			}
		} else {
			for _, f := range facts {
				groupHash := reconcileGroupHash(g.scope, g.key, f.value, false)
				if _, err := tx.Exec(`UPDATE mem_facts SET cardinality='set', conflict_group=? WHERE id=?`,
					groupHash, f.id); err != nil {
					tx.Rollback()
					return err
				}
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		changed++
	}
	if apply {
		fmt.Printf("已整理 %d 组\n", changed)
	} else {
		fmt.Printf("预演完成，共 %d 组；确认后加 --apply 执行\n", len(groups))
	}
	return nil
}

// consolidateFacts 整理存量人物事实：同事件合并、一次性内容丢弃。默认只预演。
func consolidateFacts(ctx context.Context, m *memory.Memory, task string, apply bool, limit int) error {
	if strings.TrimSpace(task) == "" {
		task = "tool_use"
	}
	m.SetChatModel(llm.NewRandomModelProvider(task))
	if limit <= 0 {
		limit = 3
	}
	report, err := m.ConsolidateFactsOnce(ctx, !apply, limit, true)
	if err != nil {
		return err
	}
	if !apply {
		fmt.Println("（预演，未落库；确认后加 --apply）")
	}
	return printJSON(report)
}

func parseReconcileDecision(raw string) (reconcileDecision, error) {
	s := strings.TrimSpace(raw)
	if i := strings.Index(s, "```"); i >= 0 {
		s = strings.TrimSpace(strings.TrimPrefix(s[i+3:], "json"))
		if j := strings.Index(s, "```"); j >= 0 {
			s = s[:j]
		}
	}
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start < 0 || end <= start {
		return reconcileDecision{}, fmt.Errorf("不是 JSON: %q", truncateText(raw, 120))
	}
	var d reconcileDecision
	if err := json.Unmarshal([]byte(s[start:end+1]), &d); err != nil {
		return reconcileDecision{}, err
	}
	return d, nil
}

func reconcileGroupHash(scope, key, value string, single bool) string {
	parts := []string{strings.TrimSpace(scope), strings.TrimSpace(key)}
	if !single {
		normalized := strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(value)), " "))
		parts = append(parts, normalized)
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:16])
}

func truncateText(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
