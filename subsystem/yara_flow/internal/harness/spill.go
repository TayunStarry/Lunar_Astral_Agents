package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SpillRef 是落盘后给模型的定位信息：Locator 用 read_file 读，Hint 说明怎么读。
type SpillRef struct {
	Locator string `json:"locator"`
	Bytes   int    `json:"bytes"`
	Hint    string `json:"retrieval_hint"`
}

// SpillStore 只负责保存长文本，不负责取回/清理。
type SpillStore interface {
	SaveText(owner, source, suggestedName, content string) (SpillRef, error)
}

// LocalSpillStore 把长文本落到一个本地目录。
// Root 是绝对目录；LocatorPrefix 是给人/模型看的相对前缀（例如 tmp/obs）。
type LocalSpillStore struct {
	Root          string
	LocatorPrefix string
}

// SaveText 写一个安全文件名的文本，返回可读路径与字节数。
func (s LocalSpillStore) SaveText(owner, source, suggestedName, content string) (SpillRef, error) {
	if strings.TrimSpace(s.Root) == "" {
		return SpillRef{}, fmt.Errorf("没有配置落盘目录")
	}
	if err := os.MkdirAll(s.Root, 0o755); err != nil {
		return SpillRef{}, err
	}
	name := SafeName(suggestedName)
	if name == "" {
		name = "spill"
	}
	if owner != "" || source != "" {
		name = SafeName(owner+"-"+source) + "-" + name
	}
	if !strings.HasSuffix(strings.ToLower(name), ".txt") {
		name += ".txt"
	}
	abs := filepath.Join(s.Root, name)
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		return SpillRef{}, err
	}
	locator := name
	if prefix := strings.Trim(strings.TrimSpace(s.LocatorPrefix), "/"); prefix != "" {
		locator = prefix + "/" + name
	}
	return SpillRef{
		Locator: locator,
		Bytes:   len(content),
		Hint:    "用 read_file 分页读（start_line/end_line）；大文件先看开头再定位",
	}, nil
}

// SafeName 把任意字符串压成文件名安全片段。
func SafeName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_' || r == '-' || r == '.':
			b.WriteRune(r)
		case r == '/' || r == '\\' || r == ' ':
			b.WriteByte('_')
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "._-")
	return out
}
