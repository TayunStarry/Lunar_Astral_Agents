package bilibili

// asset.go 视频自身的辅助信息：弹幕 XML。
//
// 封面等媒体一律以原始 URL + 句柄交给原生媒体层处理，Go 侧不再下载、解码或转码。

import (
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// danmakuRe 弹幕 XML 里的单条内容：<d p="...">文本</d>
var danmakuRe = regexp.MustCompile(`(?s)<d [^>]*>(.*?)</d>`)

// FetchDanmaku 读取视频弹幕（最多 max 条）；失败只告警，不阻断调用方的侧面理解。
func FetchDanmaku(cid int64, max int) []string {
	if cid <= 0 || max <= 0 {
		return nil
	}
	target := fmt.Sprintf(danmakuURL, cid)
	req, err := newRequest(http.MethodGet, target, nil)
	if err != nil {
		return nil
	}
	resp, err := danmakuClient.Do(req)
	if err != nil {
		logger.Warn("BilibiliViewer", "读取弹幕失败（侧面理解只用其余信息）: %v", err)
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDanmakuBytes))
	if err != nil {
		return nil
	}
	out := make([]string, 0, max)
	seen := make(map[string]bool, max)
	for _, match := range danmakuRe.FindAllStringSubmatch(string(body), -1) {
		text := strings.TrimSpace(html.UnescapeString(match[1]))
		if text == "" || seen[text] {
			continue
		}
		seen[text] = true
		out = append(out, truncateRunes(text, commentMessageMaxRunes))
		if len(out) >= max {
			break
		}
	}
	return out
}
