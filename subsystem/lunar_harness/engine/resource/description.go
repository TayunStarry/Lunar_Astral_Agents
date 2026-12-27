package resource

// description.go 资源描述的唯一写入、读取与失效口径
//
// 约定：
//   - url_master.parse_text 仍是唯一存储字段；
//   - 所有生产者都必须通过 SetDescription（按资源 ID 写入），显式声明来源；
//   - 空文本不写入、失败状态不污染描述；
//   - 所有读取方必须通过 DescriptionOf 判断有效期与状态，不得自行拼 TTL 条件。

import (
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/internal/textutil"
)

// DescriptionMaxRunes 统一描述长度上限（超出时由写入层统一截断）
const DescriptionMaxRunes = 1000

// 描述生产者标识（parse_source 列取值）
const (
	// DescriptionSourceManual 手工 / 测试 / 未声明来源的显式写入
	DescriptionSourceManual = "manual"
	// DescriptionSourceVisionImage 静态图片视觉描述
	DescriptionSourceVisionImage = "vision-image"
	// DescriptionSourceVisionAnimated 动图观看描述
	DescriptionSourceVisionAnimated = "vision-animated"
	// DescriptionSourceVisionVideo 本地 / 落盘视频完整观看描述
	DescriptionSourceVisionVideo = "vision-video"
	// DescriptionSourceBilibiliWatch B 站视频随机一分钟切片描述
	DescriptionSourceBilibiliWatch = "bilibili-watch"
	// DescriptionSourceWeb 网页现场读取摘要
	DescriptionSourceWeb = "web"
	// DescriptionSourceSearch 搜索链页面摘要
	DescriptionSourceSearch = "search"
	// DescriptionSourceAudio 音频转写文本
	DescriptionSourceAudio = "audio"
)

// DescriptionOf 返回资源当前可用的描述文本；未解析、失败、过期或空文本一律返回空串。
func DescriptionOf(res Resource) string {
	if !ParseTextFresh(res, ParseCategoryOf(res)) {
		return ""
	}
	return strings.TrimSpace(res.ParseText)
}

// SetDescription 按资源 ID 写入一条完整描述（统一写入入口）。
//
// 空文本拒绝写入，绝不把占位文案或定向回答写成资源描述；
// 超长文本统一截断到 DescriptionMaxRunes；来源标识为空的按 manual 记录。
func SetDescription(id int64, text, source string) error {
	if err := EnsureReady(); err != nil {
		return err
	}
	if id <= 0 {
		return fmt.Errorf("资源 ID 无效: %d", id)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return fmt.Errorf("描述文本不能为空")
	}
	text = textutil.CutRunes(text, DescriptionMaxRunes)
	source = strings.TrimSpace(source)
	if source == "" {
		source = DescriptionSourceManual
	}
	return archiveDB.UpdateResourceDescription(id, text, source)
}

// MarkDescriptionFailed 标记资源描述生成失败（不写入伪描述，仍由下次访问重试）。
func MarkDescriptionFailed(id int64) error {
	if err := EnsureReady(); err != nil {
		return err
	}
	if id <= 0 {
		return fmt.Errorf("资源 ID 无效: %d", id)
	}
	return archiveDB.MarkResourceDescriptionFailed(id)
}
