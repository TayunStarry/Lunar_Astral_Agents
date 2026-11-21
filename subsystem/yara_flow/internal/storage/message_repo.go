package storage

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/storage/migrate"
)

type MessageRecord struct {
	ID                int64
	MessageID         string
	PlatformMessageID string // QQ平台消息ID，用于通过平台ID查找消息
	Platform          string
	SenderID          string
	SenderName        string
	GroupID           string
	GroupName         string
	Content           string
	Snippet           string // FTS5搜索高亮片段，仅在SearchMessages时填充
	Direction         string
	IsAtMe            bool
	HasImage          bool
	ReplyToMsgID      string
	Timestamp         int64
	ImageURLs         []string // 本消息附带的图片URL（JSON 持久化），用于上下文压缩后被引用时还原图片序号
}

func SaveMessage(record MessageRecord) error {
	_, err := SaveMessageReturningID(record)
	return err
}

// SaveMessageReturningID 与 SaveMessage 等价，但返回入库行 id；
// 供「入库后异步触发抽取」的调用点把消息 id 交给记忆模块的 Ingest。
func SaveMessageReturningID(record MessageRecord) (int64, error) {
	if db == nil {
		return 0, fmt.Errorf("数据库未初始化")
	}

	imageURLsJSON := ""
	if len(record.ImageURLs) > 0 {
		if data, err := json.Marshal(record.ImageURLs); err == nil {
			imageURLsJSON = string(data)
		}
	}

	res, err := db.Exec(
		`INSERT INTO messages (message_id, platform_message_id, platform, sender_id, sender_name, group_id, group_name, content, direction, is_at_me, has_image, reply_to_msg_id, timestamp, image_urls)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		record.MessageID, record.PlatformMessageID, record.Platform, record.SenderID, record.SenderName,
		record.GroupID, record.GroupName, record.Content, record.Direction, record.IsAtMe,
		record.HasImage, record.ReplyToMsgID, record.Timestamp, imageURLsJSON,
	)
	if err != nil {
		logger.Sugar.Errorw("保存消息失败", "error", err, "message_id", record.MessageID)
		return 0, err
	}
	id, _ := res.LastInsertId()

	logger.Sugar.Debugw("消息已入库", "direction", record.Direction, "message_id", record.MessageID)
	return id, nil
}

func GetRecentMessages(platform, groupID string, limit int) ([]MessageRecord, error) {
	if db == nil {
		return nil, fmt.Errorf("数据库未初始化")
	}

	if limit <= 0 {
		limit = 50
	}

	// 当 platform 和 groupID 都为空时，返回所有平台的消息
	if platform == "" && groupID == "" {
		rows, err := db.Query(
			`SELECT id, message_id, platform, sender_id, sender_name, group_id, COALESCE(group_name,'') as group_name, content, direction, is_at_me, has_image, reply_to_msg_id, timestamp
			 FROM messages ORDER BY timestamp DESC LIMIT ?`,
			limit,
		)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		return scanMessages(rows)
	}

	// 构建动态查询条件
	var conditions []string
	var args []any

	if platform != "" {
		conditions = append(conditions, "platform = ?")
		args = append(args, platform)
	}
	if groupID != "" {
		conditions = append(conditions, "group_id = ?")
		args = append(args, groupID)
	}

	whereClause := ""
	if len(conditions) > 0 {
		whereClause = "WHERE " + strings.Join(conditions, " AND ")
	}
	args = append(args, limit)

	rows, err := db.Query(
		fmt.Sprintf(`SELECT id, message_id, platform, sender_id, sender_name, group_id, COALESCE(group_name,'') as group_name, content, direction, is_at_me, has_image, reply_to_msg_id, timestamp
		 FROM messages %s ORDER BY timestamp DESC LIMIT ?`, whereClause),
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanMessages(rows)
}

// scanMessages 扫描消息记录行
func scanMessages(rows *sql.Rows) ([]MessageRecord, error) {
	var records []MessageRecord
	for rows.Next() {
		var r MessageRecord
		err := rows.Scan(&r.ID, &r.MessageID, &r.Platform, &r.SenderID, &r.SenderName,
			&r.GroupID, &r.GroupName, &r.Content, &r.Direction, &r.IsAtMe, &r.HasImage, &r.ReplyToMsgID, &r.Timestamp)
		if err != nil {
			return nil, err
		}
		records = append(records, r)
	}
	return records, nil
}

// SearchMessages 使用FTS5全文搜索消息
// query: 搜索关键词（支持FTS5语法，如 "hello world" 精确匹配，hello OR world 或匹配）
// platform: 平台过滤（空字符串表示不过滤）
// groupID: 群组过滤（空字符串表示不过滤）
// limit: 返回条数上限
// offset: 分页偏移
// 返回: 消息列表、总匹配数、错误
func SearchMessages(platform, groupID, query string, limit, offset int) ([]MessageRecord, int, error) {
	if db == nil {
		return nil, 0, fmt.Errorf("数据库未初始化")
	}

	if query == "" {
		return nil, 0, fmt.Errorf("搜索关键词不能为空")
	}
	if limit <= 0 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}

	// 索引不可用（表或触发器缺失）或检索词短于 3 字符时降级为 LIKE：
	// trigram 分词器按 3 字符子串建索引，更短的词 MATCH 永远命中不了。
	if !migrate.MessageFTSReady(db) || !ftsQueryable(query) {
		return searchMessagesLike(platform, groupID, query, limit, offset)
	}

	// 构建FTS5查询，转义特殊字符
	ftsQuery := buildFTSQuery(query)

	// 构建过滤条件
	var conditions []string
	var args []any

	if platform != "" {
		conditions = append(conditions, "m.platform = ?")
		args = append(args, platform)
	}
	if groupID != "" {
		conditions = append(conditions, "m.group_id = ?")
		args = append(args, groupID)
	}

	whereClause := ""
	if len(conditions) > 0 {
		whereClause = " AND " + strings.Join(conditions, " AND ")
	}

	// 查询总数
	countSQL := fmt.Sprintf(
		`SELECT COUNT(*) FROM messages_fts f
		 JOIN messages m ON f.rowid = m.id
		 WHERE messages_fts MATCH ?%s`, whereClause)

	countArgs := append([]any{ftsQuery}, args...)
	var totalCount int
	err := db.QueryRow(countSQL, countArgs...).Scan(&totalCount)
	if err != nil {
		return nil, 0, fmt.Errorf("FTS搜索计数失败: %w", err)
	}

	if totalCount == 0 {
		return nil, 0, nil
	}

	// 查询结果
	querySQL := fmt.Sprintf(
		`SELECT m.id, m.message_id, m.platform, m.sender_id, m.sender_name,
		        m.group_id, COALESCE(m.group_name,'') as group_name, m.content, m.direction, m.is_at_me, m.has_image,
		        m.reply_to_msg_id, m.timestamp,
		        snippet(messages_fts, 0, '', '', '...', 32) as snippet
		 FROM messages_fts f
		 JOIN messages m ON f.rowid = m.id
		 WHERE messages_fts MATCH ?%s
		 ORDER BY m.timestamp DESC
		 LIMIT ? OFFSET ?`, whereClause)

	queryArgs := append([]any{ftsQuery}, args...)
	queryArgs = append(queryArgs, limit, offset)

	rows, err := db.Query(querySQL, queryArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("FTS搜索失败: %w", err)
	}
	defer rows.Close()

	var records []MessageRecord
	for rows.Next() {
		var r MessageRecord
		var snippet string
		err := rows.Scan(&r.ID, &r.MessageID, &r.Platform, &r.SenderID, &r.SenderName,
			&r.GroupID, &r.GroupName, &r.Content, &r.Direction, &r.IsAtMe, &r.HasImage,
			&r.ReplyToMsgID, &r.Timestamp, &snippet)
		if err != nil {
			return nil, 0, err
		}
		// 将snippet存入Snippet字段，Content保留原始完整内容
		if snippet != "" {
			r.Snippet = snippet
		}
		records = append(records, r)
	}

	return records, totalCount, nil
}

// buildFTSQuery 把用户输入拼成 FTS5 安全查询。
// 每个检索词单独用双引号包成短语（引号内的 FTS5 运算符不再生效），词之间用 OR：
// 与 LIKE 降级分支"命中任意一个即算候选"的召回口径保持一致，
// 排序交给 ORDER BY rank（bm25），不会因为多打一个词就把结果清空。
func buildFTSQuery(query string) string {
	tokens := splitSearchTokens(query)
	if len(tokens) == 0 {
		return `""`
	}
	parts := make([]string, 0, len(tokens))
	for _, t := range tokens {
		parts = append(parts, `"`+strings.ReplaceAll(t, `"`, `""`)+`"`)
	}
	return strings.Join(parts, " OR ")
}

// searchMessagesLike LIKE 降级搜索：把查询切成关键词逐个模糊匹配（命中任意一个即算候选），
// 再按"命中了几个、词有多稀有、命中的是谁"排序（同分按时间倒序），
// 避免中文短词在 FTS5 里永远搜不到，也避免"视频"这种高频词把真正稀有的"变人鱼"压下去。
func searchMessagesLike(platform, groupID, query string, limit, offset int) ([]MessageRecord, int, error) {
	return searchMessagesLikeRange(platform, groupID, query, 0, 0, limit, offset)
}

func searchMessagesLikeRange(platform, groupID, query string, fromMs, toMs int64, limit, offset int) ([]MessageRecord, int, error) {
	tokens := splitSearchTokens(query)
	if len(tokens) == 0 {
		return nil, 0, nil
	}

	// 基础过滤（平台/群/时间区间），用于统计 IDF 和最终查询。
	var baseConds []string
	var baseArgs []any
	if platform != "" {
		baseConds = append(baseConds, "platform = ?")
		baseArgs = append(baseArgs, platform)
	}
	if groupID != "" {
		baseConds = append(baseConds, "group_id = ?")
		baseArgs = append(baseArgs, groupID)
	}
	if fromMs > 0 {
		baseConds = append(baseConds, "timestamp >= ?")
		baseArgs = append(baseArgs, fromMs)
	}
	if toMs > 0 {
		baseConds = append(baseConds, "timestamp <= ?")
		baseArgs = append(baseArgs, toMs)
	}
	baseWhere := "1=1"
	if len(baseConds) > 0 {
		baseWhere = strings.Join(baseConds, " AND ")
	}

	var corpus int
	if err := db.QueryRow("SELECT COUNT(*) FROM messages WHERE "+baseWhere, baseArgs...).Scan(&corpus); err != nil {
		return nil, 0, fmt.Errorf("LIKE搜索计数失败: %w", err)
	}

	// 关键词按稀有程度加权：越少见的词，命中时得分越高。
	// 这样"变人鱼"不会被"视频"这种高频词稀释，旧消息能浮上来。
	scoreParts := make([]string, 0, len(tokens))
	whereParts := make([]string, 0, len(tokens))
	scoreArgs := make([]any, 0, len(tokens)*4)
	whereArgs := make([]any, 0, len(tokens)*2)
	for _, tok := range tokens {
		like := "%" + escapeLike(tok) + "%"
		var hit int
		_ = db.QueryRow("SELECT COUNT(*) FROM messages WHERE "+baseWhere+
			" AND (content LIKE ? ESCAPE '\\' OR sender_name LIKE ? ESCAPE '\\')",
			append(append([]any{}, baseArgs...), like, like)...).Scan(&hit)
		weight := math.Log(float64(corpus+10) / float64(hit+1))
		if weight < 0.25 {
			weight = 0.25
		}
		scoreParts = append(scoreParts,
			`(CASE WHEN content LIKE ? ESCAPE '\' THEN ? ELSE 0 END + CASE WHEN sender_name LIKE ? ESCAPE '\' THEN ? ELSE 0 END)`)
		scoreArgs = append(scoreArgs, like, weight, like, weight)
		whereParts = append(whereParts,
			`(content LIKE ? ESCAPE '\' OR sender_name LIKE ? ESCAPE '\')`)
		whereArgs = append(whereArgs, like, like)
	}

	conditions := []string{"(" + strings.Join(whereParts, " OR ") + ")"}
	args := append([]any{}, whereArgs...)
	args = append(args, baseArgs...)
	whereClause := strings.Join(append(conditions, baseConds...), " AND ")

	// 查询总数
	countSQL := fmt.Sprintf("SELECT COUNT(*) FROM messages WHERE %s", whereClause)
	var totalCount int
	if err := db.QueryRow(countSQL, args...).Scan(&totalCount); err != nil {
		return nil, 0, fmt.Errorf("LIKE搜索计数失败: %w", err)
	}
	if totalCount == 0 {
		return nil, 0, nil
	}

	querySQL := fmt.Sprintf(
		`SELECT %s, (%s) AS hit_score
		 FROM messages WHERE %s
		 ORDER BY hit_score DESC, timestamp DESC
		 LIMIT ? OFFSET ?`, messageSelectCols, strings.Join(scoreParts, " + "), whereClause)

	queryArgs := append([]any{}, scoreArgs...)
	queryArgs = append(queryArgs, args...)
	queryArgs = append(queryArgs, limit, offset)

	rows, err := db.Query(querySQL, queryArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("LIKE搜索失败: %w", err)
	}
	defer rows.Close()

	var records []MessageRecord
	for rows.Next() {
		var r MessageRecord
		var hitScore float64
		err := rows.Scan(&r.ID, &r.MessageID, &r.Platform, &r.SenderID, &r.SenderName,
			&r.GroupID, &r.GroupName, &r.Content, &r.Direction, &r.IsAtMe, &r.HasImage,
			&r.ReplyToMsgID, &r.Timestamp, &hitScore)
		if err != nil {
			return nil, 0, err
		}
		records = append(records, r)
	}

	return records, totalCount, nil
}

// splitSearchTokens 把查询切成搜索关键词：按空白和中英文标点分隔，去重，最多 10 个。
// 只有一个关键词时即使不足 2 字也保留（如"猫"），避免短查询直接搜不到。
func splitSearchTokens(query string) []string {
	parts := strings.FieldsFunc(query, func(r rune) bool {
		switch r {
		case ' ', '\t', '\n', '\r', '，', '。', '、', '？', '！', '：', '；', '（', '）', '“', '”', '《', '》',
			',', '.', '?', '!', ':', ';', '(', ')', '"', '\'', '[', ']':
			return true
		}
		return false
	})
	seen := map[string]bool{}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || len([]rune(p)) < 2 || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
		if len(out) >= 10 {
			break
		}
	}
	if len(out) == 0 {
		if q := strings.TrimSpace(query); q != "" {
			out = append(out, q)
		}
	}
	return out
}

// escapeLike 转义 LIKE 通配符，避免关键词里的 % / _ 被当成通配符。
func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "%", `\%`)
	s = strings.ReplaceAll(s, "_", `\_`)
	return s
}

// ftsQueryable 判断查询能否交给 trigram 分词器。
// trigram 按 3 字符子串建索引，任一检索词短于 3 个字符时 MATCH 必然为空，
// 这种查询直接走 LIKE 更实在，也避免空跑一次再兜底。
func ftsQueryable(query string) bool {
	tokens := splitSearchTokens(query)
	if len(tokens) == 0 {
		return false
	}
	for _, tok := range tokens {
		if len([]rune(tok)) < 3 {
			return false
		}
	}
	return true
}

func GetUserMessages(platform, userID string, limit int) ([]MessageRecord, error) {
	if db == nil {
		return nil, fmt.Errorf("数据库未初始化")
	}

	if limit <= 0 {
		limit = 50
	}

	rows, err := db.Query(
		`SELECT id, message_id, platform, sender_id, sender_name, group_id, COALESCE(group_name,'') as group_name, content, direction, is_at_me, has_image, reply_to_msg_id, timestamp
		 FROM messages WHERE platform = ? AND sender_id = ? ORDER BY timestamp DESC LIMIT ?`,
		platform, userID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var records []MessageRecord
	for rows.Next() {
		var r MessageRecord
		err := rows.Scan(&r.ID, &r.MessageID, &r.Platform, &r.SenderID, &r.SenderName,
			&r.GroupID, &r.GroupName, &r.Content, &r.Direction, &r.IsAtMe, &r.HasImage, &r.ReplyToMsgID, &r.Timestamp)
		if err != nil {
			return nil, err
		}
		records = append(records, r)
	}

	return records, nil
}

// SearchMessagesByNL 用自然语言搜索消息，返回格式化后的搜索结果字符串，供工具使用。
func SearchMessagesByNL(platform, groupID, nlQuery string, limit int, extractKeywords func(string) (string, error)) (string, error) {
	records, total, err := SearchMessagesRecords(platform, groupID, nlQuery, limit, extractKeywords)
	if err != nil {
		return "", err
	}
	return FormatSearchResults(records, total, nlQuery), nil
}

// SearchMessagesRecords 与 SearchMessagesByNL 同，但把命中记录交回调用方——
// 调用方需要在"关键词没命中"时走别的兜底（例如按语义定位到时间再拉原文）。
func SearchMessagesRecords(platform, groupID, nlQuery string, limit int, extractKeywords func(string) (string, error)) ([]MessageRecord, int, error) {
	keywords := nlQuery
	if extractKeywords != nil {
		if kw, err := extractKeywords(nlQuery); err != nil {
			logger.Sugar.Warnw("[消息搜索] LLM关键词提取失败，降级为原始查询", "error", err)
		} else {
			keywords = kw
		}
		logger.Sugar.Infow("[消息搜索] NL查询", "nl_query", nlQuery, "fts5_keywords", keywords)
	}
	return SearchMessages(platform, groupID, keywords, limit, 0)
}

const (
	// searchSegmentRadius 以命中点为中心、前后各取多少条同群消息组成"对话片段"。
	// 这个工具的设计意图是"印象模糊了去翻聊天记录"，所以返回的必须是能读懂当时发生了什么的一段，
	// 而不是一条孤立消息（孤立的一条连"在回答谁的问题"都看不出来）。
	searchSegmentRadius = 8
	// searchSegmentMaxHits 最多为几处命中各截一段，避免整体过长
	searchSegmentMaxHits = 3
	// searchSegmentBudgetChars 所有片段合计的字符预算，超出就不再展开后续命中
	searchSegmentBudgetChars = 2600
	// searchSegmentLineMax 片段内单条消息的截断长度
	searchSegmentLineMax = 150
)

// SearchMessagesRecordsRange 在时间区间内按关键词找消息；query 为空时取区间内最近的记录。
func SearchMessagesRecordsRange(platform, groupID, query string, fromMs, toMs int64, limit, offset int) ([]MessageRecord, int, error) {
	if strings.TrimSpace(query) == "" {
		records, err := MessagesInTimeRange(platform, groupID, fromMs, toMs, limit)
		return records, len(records), err
	}
	return searchMessagesLikeRange(platform, groupID, query, fromMs, toMs, limit, offset)
}

// FormatSearchResults 把命中渲染成"翻到的那一段聊天记录"。
// 设计意图是"印象模糊了去翻聊天记录、弄清当时发生了什么"，所以：
//   - 返回的是以命中为中心的**连续对话片段**（按时间正序），不是一条孤立消息；
//   - 命中行用 ">" 标出，命中若是对某条的回复则带上被引用的原话；
//   - 文字/图片消息都给出可读内容，整体按字符预算裁剪。
func FormatSearchResults(records []MessageRecord, total int, query string) string {
	if len(records) == 0 {
		return fmt.Sprintf("没有找到与 \"%s\" 相关的消息。", query)
	}

	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("在聊天记录里找到 %d 处相关的对话，下面按命中位置给出一段当时的原文（\">\" 标出命中那条）:\n", total))

	shown := 0
	for i, r := range records {
		if i >= 10 {
			builder.WriteString(fmt.Sprintf("\n... 还有 %d 处命中未显示", total-10))
			break
		}
		if shown >= searchSegmentMaxHits || builder.Len() >= searchSegmentBudgetChars {
			builder.WriteString(fmt.Sprintf("\n（另有 %d 处命中未展开；需要更早/更具体的可以再搜一次）", len(records)-i))
			break
		}
		shown++
		builder.WriteString("\n")
		builder.WriteString(buildConversationSegment(r))
	}

	return builder.String()
}

// buildConversationSegment 以命中为中心截一段同群连续对话，按时间正序铺开。
// 命中那一条用 ">" 标出，并在其后跟一行被引用的原话（如果有回复关系）。
func buildConversationSegment(hit MessageRecord) string {
	seg := querySegmentMessages(hit.GroupID, hit.ID, searchSegmentRadius)
	if len(seg) == 0 {
		seg = []MessageRecord{hit}
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "【片段】%s ~ %s（命中在 %s）\n",
		time.UnixMilli(seg[0].Timestamp).Format("01-02 15:04"),
		time.UnixMilli(seg[len(seg)-1].Timestamp).Format("01-02 15:04"),
		time.UnixMilli(hit.Timestamp).Format("01-02 15:04"))

	hitPos := -1
	for i, m := range seg {
		if m.ID == hit.ID {
			hitPos = i
			break
		}
	}
	for i, m := range seg {
		mark := " "
		if i == hitPos {
			mark = ">"
		}
		fmt.Fprintf(&sb, "  %s [%s] %s: %s\n", mark,
			time.UnixMilli(m.Timestamp).Format("15:04"), m.SenderName, renderMessageContent(m))

		// 命中是对某条的回复：把被引用的原话补上，否则"引用那条""@他"指谁无从判断
		if i == hitPos && hit.ReplyToMsgID != "" {
			if quoted, err := GetMessageByPlatformID(hit.ReplyToMsgID); err == nil && quoted != nil {
				fmt.Fprintf(&sb, "      ↳ 这是对 [%s] %s: %s 的回复\n",
					time.UnixMilli(quoted.Timestamp).Format("01-02 15:04"),
					quoted.SenderName, renderMessageContent(*quoted))
			}
		}
	}
	return sb.String()
}

// renderMessageContent 渲染一条消息的可读内容：正文按片段行长度截断。
// 注意：图片消息的描述本来就写在 content 里（形如 "[图片：这是雪初音主题的…]"），
// 所以这里不能再额外加 "[图片]" 前缀，否则会变成 "[图片] [图片：…]" 的重复。
func renderMessageContent(m MessageRecord) string {
	content := m.Content
	if m.Snippet != "" {
		content = m.Snippet
	}
	return truncateContent(content, searchSegmentLineMax)
}

// querySegmentMessages 取命中前后各 radius 条同群消息（含命中自身），按 id 正序返回。
func querySegmentMessages(groupID string, hitID int64, radius int) []MessageRecord {
	if db == nil || groupID == "" || radius <= 0 {
		return nil
	}
	before, err := queryMessageRecords(
		fmt.Sprintf(`SELECT %s FROM messages WHERE group_id = ? AND id < ? ORDER BY id DESC LIMIT ?`, messageSelectCols),
		groupID, hitID, radius)
	if err != nil {
		return nil
	}
	// 命中自身与之后：id >= hitID 正序取 radius+1 条（第一条即命中自身）
	after, err := queryMessageRecords(
		fmt.Sprintf(`SELECT %s FROM messages WHERE group_id = ? AND id >= ? ORDER BY id ASC LIMIT ?`, messageSelectCols),
		groupID, hitID, radius+1)
	if err != nil {
		return nil
	}

	out := make([]MessageRecord, 0, len(before)+len(after))
	for i := len(before) - 1; i >= 0; i-- { // before 是倒序，反转成正序
		out = append(out, before[i])
	}
	return append(out, after...)
}

// messageSelectCols messages 表的标准查询列（顺序与 MessageRecord 的 Scan 一致）
const messageSelectCols = `id, message_id, platform, sender_id, sender_name, group_id, COALESCE(group_name,'') as group_name,
	content, direction, is_at_me, has_image, COALESCE(reply_to_msg_id,''), timestamp`

// MessagesInTimeRange 取某群在指定时间区间内的聊天记录，按时间正序返回。
// fromMs / toMs 为 0 表示该侧不限；limit<=0 用默认 80，上限 200。
// 用途：① 直接"按群聊 + 时间区间翻记录"；② 语义定位到某个时间点后，拉那一段原文。
func MessagesInTimeRange(platform, groupID string, fromMs, toMs int64, limit int) ([]MessageRecord, error) {
	if db == nil {
		return nil, fmt.Errorf("数据库未初始化")
	}
	if limit <= 0 {
		limit = 80
	}
	if limit > 200 {
		limit = 200
	}

	var conds []string
	var args []any
	if platform != "" {
		conds = append(conds, "platform = ?")
		args = append(args, platform)
	}
	if groupID != "" {
		conds = append(conds, "group_id = ?")
		args = append(args, groupID)
	}
	if fromMs > 0 {
		conds = append(conds, "timestamp >= ?")
		args = append(args, fromMs)
	}
	if toMs > 0 {
		conds = append(conds, "timestamp <= ?")
		args = append(args, toMs)
	}
	if len(conds) == 0 {
		return nil, fmt.Errorf("至少需要一个过滤条件")
	}

	args = append(args, limit)
	records, err := queryMessageRecords(
		fmt.Sprintf(`SELECT %s FROM messages WHERE %s ORDER BY timestamp DESC LIMIT ?`,
			messageSelectCols, strings.Join(conds, " AND ")), args...)
	if err != nil {
		return nil, err
	}
	// 取区间内"最近的 limit 条"，再翻回时间正序：
	// 旧实现按 ASC 取前 80 条，宽区间（如 10-23 到 10-24 08:49）只会翻到最开头，
	// 永远看不到靠近 end 的那段，模型就会误以为"没有记录"。
	for i, j := 0, len(records)-1; i < j; i, j = i+1, j-1 {
		records[i], records[j] = records[j], records[i]
	}
	return records, nil
}

// FormatTranscript 把一段消息按时间正序渲染成"聊天记录"形态（供按时间区间翻记录使用）。
func FormatTranscript(records []MessageRecord) string {
	if len(records) == 0 {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "【聊天记录】%s ~ %s（共 %d 条）\n",
		time.UnixMilli(records[0].Timestamp).Format("01-02 15:04"),
		time.UnixMilli(records[len(records)-1].Timestamp).Format("01-02 15:04"),
		len(records))
	for _, m := range records {
		fmt.Fprintf(&sb, "  [%s] %s: %s\n",
			time.UnixMilli(m.Timestamp).Format("15:04"), m.SenderName, renderMessageContent(m))
	}
	return sb.String()
}

// queryMessageRecords 执行查询并按 messages 表列顺序扫描成 MessageRecord。
func queryMessageRecords(sqlText string, args ...any) ([]MessageRecord, error) {
	rows, err := db.Query(sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var records []MessageRecord
	for rows.Next() {
		var r MessageRecord
		if err := rows.Scan(&r.ID, &r.MessageID, &r.Platform, &r.SenderID, &r.SenderName,
			&r.GroupID, &r.GroupName, &r.Content, &r.Direction, &r.IsAtMe, &r.HasImage,
			&r.ReplyToMsgID, &r.Timestamp); err != nil {
			return nil, err
		}
		records = append(records, r)
	}
	return records, rows.Err()
}

// GetMessageByPlatformID 通过QQ平台消息ID查找消息
// 用于在构建聊天记录时，查找被回复的消息（可能不在当前消息窗口中）
func GetMessageByPlatformID(platformMessageID string) (*MessageRecord, error) {
	if db == nil {
		return nil, fmt.Errorf("数据库未初始化")
	}
	if platformMessageID == "" {
		return nil, fmt.Errorf("platform_message_id 不能为空")
	}

	row := db.QueryRow(
		`SELECT id, message_id, platform, sender_id, sender_name, group_id, COALESCE(group_name,'') as group_name, content, direction, is_at_me, has_image, COALESCE(reply_to_msg_id,''), timestamp, COALESCE(image_urls,'')
		 FROM messages WHERE platform_message_id = ? ORDER BY timestamp DESC LIMIT 1`,
		platformMessageID,
	)

	var r MessageRecord
	var imageURLsJSON string
	err := row.Scan(&r.ID, &r.MessageID, &r.Platform, &r.SenderID, &r.SenderName,
		&r.GroupID, &r.GroupName, &r.Content, &r.Direction, &r.IsAtMe, &r.HasImage, &r.ReplyToMsgID, &r.Timestamp, &imageURLsJSON)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if imageURLsJSON != "" {
		_ = json.Unmarshal([]byte(imageURLsJSON), &r.ImageURLs)
	}
	r.PlatformMessageID = platformMessageID
	return &r, nil
}

func truncateContent(content string, maxLen int) string {
	runes := []rune(content)
	if len(runes) <= maxLen {
		return content
	}
	return string(runes[:maxLen]) + "..."
}
