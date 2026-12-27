package bilibili

// type.go B 站接口客户端的对外类型。
//
// 本包只负责接口协议：请求组装、参数与签名、响应解包与字段映射；
// 何时观看、如何描述、评论什么内容等业务判断留在 agents/Watch。

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// FlexibleID 兼容 B 站部分接口把数字 ID 序列化为字符串（如 member.mid）。
type FlexibleID int64

// UnmarshalJSON 同时接受 JSON 数字与字符串形式的 ID。
func (id *FlexibleID) UnmarshalJSON(data []byte) error {
	text := strings.Trim(strings.TrimSpace(string(data)), `"`)
	if text == "" || text == "null" {
		*id = 0
		return nil
	}
	parsed, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return fmt.Errorf("解析 ID 失败: %w", err)
	}
	*id = FlexibleID(parsed)
	return nil
}

// Fetcher 是 B 站页面上下文里的请求通道。
//
// 页面请求必须走浏览器 fetch 才能自动携带 HttpOnly 登录 cookie，
// 生产实现是 engine/bilibili 的浏览器会话，测试可替换为假实现。
type Fetcher interface {
	FetchText(method, target, contentType, body string, timeout time.Duration) (string, error)
}

// Page 在 Fetcher 之上增加表单签名所需的 CSRF。
type Page interface {
	Fetcher
	// CSRFToken 返回 bili_jct（B 站表单接口的 csrf 参数）。
	CSRFToken() string
}

// Video 视频的基础信息（x/web-interface/view 的字段映射）。
type Video struct {
	Bvid     string
	Aid      int64
	Cid      int64
	Title    string
	Owner    string
	Duration int
	URL      string
	Desc     string
	Pic      string
}

// VideoBrief 检索结果的简要信息。
type VideoBrief struct {
	Bvid     string
	Title    string
	Owner    string
	Duration int
	Desc     string
}

// MentionTarget 评论时 @ 的目标。
type MentionTarget struct {
	Name string `json:"name"`
	UID  int64  `json:"uid,omitempty"`
}

// ReplyRequest 发布一条视频评论所需的参数。
//
// Targets 非空时写入 at_name/at_mid 产生真实 @。
type ReplyRequest struct {
	Type    int
	Oid     string
	Message string
	Targets []MentionTarget
}
