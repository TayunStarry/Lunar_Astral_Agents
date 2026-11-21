package storage

import (
	"fmt"
	"sort"
	"strings"

	"YaraFlow/internal/logger"
)

// GroupInfo 群基本信息（群号 + 群名）。
type GroupInfo struct {
	GroupID   string
	Name      string
	Timestamp int64 // 该群最近一条消息的时间（用于排序，非必须字段）
}

// ListGroups 返回机器人有过消息记录的群列表（按最近消息时间倒序）。
// 数据源：messages 表对 group_id/group_name 去重聚合。
// 群名取"出现次数最多的 group_name"（众数），避免脏数据（空串/群号当群名）随机落在最近一条。
func ListGroups(platform string) ([]GroupInfo, error) {
	if db == nil {
		return nil, fmt.Errorf("数据库未初始化")
	}

	// 每群按 group_name 分组计数，取计数最高者为群名（众数）；优先真实群名（非空、非群号）。
	rows, err := db.Query(
		`SELECT sub.group_id, sub.group_name, sub.max_ts FROM (
			SELECT m.group_id,
			       CASE WHEN m.group_name = '' OR m.group_name = m.group_id
			            THEN '' ELSE m.group_name END AS group_name,
			       COUNT(*) AS cnt,
			       MAX(m.timestamp) AS max_ts
			FROM messages m
			WHERE m.platform = ? AND m.group_id != ''
			  AND m.direction IN ('in','out')
			GROUP BY m.group_id, group_name
		) sub
		ORDER BY sub.group_id, sub.cnt DESC, sub.max_ts DESC`, platform)
	if err != nil {
		logger.Sugar.Errorw("查询群列表失败", "error", err)
		return nil, err
	}
	defer rows.Close()

	// 每群取第一行（cnt 最高的 group_name），并按最近活跃倒序排列。
	seen := make(map[string]bool)
	var groups []GroupInfo
	for rows.Next() {
		var g GroupInfo
		var maxTs int64
		if err := rows.Scan(&g.GroupID, &g.Name, &maxTs); err != nil {
			logger.Sugar.Errorw("扫描群记录失败", "error", err)
			continue
		}
		if seen[g.GroupID] {
			continue
		}
		seen[g.GroupID] = true
		if g.Name == "" {
			g.Name = g.GroupID
		}
		g.Timestamp = maxTs
		groups = append(groups, g)
	}
	// 按最近活跃时间倒序（群名取众数，排序用最近消息时间）。
	sort.Slice(groups, func(i, j int) bool { return groups[i].Timestamp > groups[j].Timestamp })
	return groups, rows.Err()
}

// FindGroupByID 按群号精确查找群信息。查不到返回 nil。
func FindGroupByID(platform, groupID string) (*GroupInfo, error) {
	if db == nil {
		return nil, fmt.Errorf("数据库未初始化")
	}
	var g GroupInfo
	err := db.QueryRow(
		`SELECT group_id, group_name FROM messages
		 WHERE platform = ? AND group_id = ?
		 ORDER BY timestamp DESC LIMIT 1`, platform, groupID).Scan(&g.GroupID, &g.Name)
	if err != nil {
		return nil, err
	}
	if g.Name == "" {
		g.Name = g.GroupID
	}
	return &g, nil
}

// FindGroupByName 按群名或群号查找群（精确匹配优先，模糊匹配兜底）。
// 用于"去彼岸群…"这类按群名定位、或直接输入群号的需求。返回匹配列表（可能多个同名群）。
func FindGroupByName(platform, name string) ([]GroupInfo, error) {
	if db == nil {
		return nil, fmt.Errorf("数据库未初始化")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, nil
	}

	// 直接输入群号（纯数字）：按 group_id 精确匹配。
	if isNumeric(name) {
		g, err := FindGroupByID(platform, name)
		if err == nil && g != nil {
			return []GroupInfo{*g}, nil
		}
	}

	// 精确匹配 group_name。
	rows, err := db.Query(
		`SELECT group_id, group_name FROM (
			SELECT group_id, group_name, MAX(timestamp) AS mt
			FROM messages
			WHERE platform = ? AND group_id != '' AND group_name = ?
			GROUP BY group_id
		)`, platform, name)
	if err == nil {
		defer rows.Close()
		var groups []GroupInfo
		for rows.Next() {
			var g GroupInfo
			if err := rows.Scan(&g.GroupID, &g.Name); err == nil {
				groups = append(groups, g)
			}
		}
		if len(groups) > 0 {
			return groups, nil
		}
	}

	// 模糊匹配兜底（群名包含关键词）。
	like := "%" + name + "%"
	rows, err = db.Query(
		`SELECT group_id, group_name FROM (
			SELECT group_id, group_name, MAX(timestamp) AS mt
			FROM messages
			WHERE platform = ? AND group_id != '' AND group_name LIKE ?
			GROUP BY group_id
		)`, platform, like)
	if err != nil {
		logger.Sugar.Errorw("按群名查询群失败", "error", err, "name", name)
		return nil, err
	}
	defer rows.Close()

	var groups []GroupInfo
	for rows.Next() {
		var g GroupInfo
		if err := rows.Scan(&g.GroupID, &g.Name); err != nil {
			continue
		}
		if g.Name == "" {
			g.Name = g.GroupID
		}
		groups = append(groups, g)
	}
	return groups, rows.Err()
}

// isNumeric 判断字符串是否为纯数字（群号）。
func isNumeric(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
