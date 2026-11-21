package memory

// migrate_emoji.go 表情包判定与已迁移机器的分区纠正。
//
// 表情包的唯一判据是记录上存在图片地址：url 字段或正文里的图片链接（本地路径与
// http 链接均可），路径以图片扩展名结尾。与路径里有没有「表情包」字样无关。

import (
	"fmt"
	"sort"
	"strings"
)

// recordHasImageAddress 判断一条记录是否带图片地址。
func recordHasImageAddress(rec Record) bool {
	return imageAddressEndsWithImage(rec.URL) || contentHasImageAddress(rec.Content)
}

// correctEmojiPartitionsLocked 把带图片地址却不在表情包分区的记录移过去。
//
// 只随布局版本升级触发一次（MigrateLegacy 写新标记前调用）。移动前先核对
// 移动前后总条数一致，不一致就中止并保留原分区；落盘先写表情包分区、再写来源
// 分区，任一步失败都回滚内存并返回错误，记录不会凭空消失。
// 已在表情包分区的记录不动，也不做任何去重或合并。
func (d *Store) correctEmojiPartitionsLocked() (int, error) {
	moved := 0
	for name, records := range d.records {
		if name == EmojiPartition {
			continue
		}
		for _, rec := range records {
			if recordHasImageAddress(rec) {
				moved++
			}
		}
	}
	if moved == 0 {
		return 0, nil
	}

	before := d.totalRecordsLocked()
	next := make(map[string][]Record, len(d.records))
	for name, records := range d.records {
		copied := make([]Record, len(records))
		copy(copied, records)
		next[name] = copied
	}
	changed := make(map[string]bool)
	for name, records := range d.records {
		if name == EmojiPartition {
			continue
		}
		kept := make([]Record, 0, len(records))
		for _, rec := range records {
			if recordHasImageAddress(rec) {
				next[EmojiPartition] = append(next[EmojiPartition], rec)
				changed[name] = true
				continue
			}
			kept = append(kept, rec)
		}
		next[name] = kept
	}
	after := 0
	for _, records := range next {
		after += len(records)
	}
	if after != before {
		return 0, fmt.Errorf("表情包纠正前后条数不一致（%d → %d），已中止并保留原分区", before, after)
	}

	original := d.records
	d.records = next
	if err := d.savePartitionLocked(EmojiPartition); err != nil {
		d.records = original
		return 0, err
	}
	sources := make([]string, 0, len(changed))
	for name := range changed {
		sources = append(sources, name)
	}
	sort.Strings(sources)
	for _, name := range sources {
		if err := d.savePartitionLocked(name); err != nil {
			d.records = original
			return 0, err
		}
	}
	return moved, nil
}

// imageAddressEndsWithImage 判断一个地址的路径是否以图片扩展名结尾。
//
// 本地路径与 http/https 链接都适用；只按路径判断，忽略 ? 查询串与 # 片段。
func imageAddressEndsWithImage(address string) bool {
	token := strings.ToLower(strings.TrimSpace(strings.TrimRight(address, ".,;:!?)]}>\"'")))
	if index := strings.IndexAny(token, "?#"); index >= 0 {
		token = token[:index]
	}
	for _, ext := range imageURLExtensions {
		if strings.HasSuffix(token, ext) {
			return true
		}
	}
	return false
}

// contentHasImageAddress 判断正文里是否出现图片链接。
//
// 只认以 / 开头或以 http://、https:// 开头的链接/路径（本地绝对路径与网络链接），
// 避免把「本地来源不存在: multimedia/x.jpg」这类相对文件名误判成图片地址。
// 链接按 URL 合法字符连续读取，遇到中文或标点自然截断，再去掉句末标点。
func contentHasImageAddress(content string) bool {
	for offset := 0; offset < len(content); {
		if !isURLByte(content[offset]) {
			offset++
			continue
		}
		end := offset
		for end < len(content) && isURLByte(content[end]) {
			end++
		}
		token := strings.TrimRight(content[offset:end], ".,;:!?)]}>\"'")
		if isImageLinkToken(token) {
			return true
		}
		offset = end
	}
	return false
}

// isImageLinkToken 判断单个词元是否是以图片扩展名结尾的链接或绝对路径。
func isImageLinkToken(token string) bool {
	lower := strings.ToLower(token)
	if !strings.HasPrefix(lower, "/") && !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return false
	}
	return imageAddressEndsWithImage(token)
}

// isURLByte 判断字节是否属于 URL 的合法可见字符（RFC 3986）。
func isURLByte(b byte) bool {
	if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' {
		return true
	}
	switch b {
	case '-', '.', '_', '~', ':', '/', '?', '#', '[', ']', '@', '!', '$', '&', '\'', '(', ')', '*', '+', ',', ';', '=', '%':
		return true
	}
	return false
}
