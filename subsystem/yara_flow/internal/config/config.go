package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"

	"YaraFlow/internal/paths"
)

// mergeItem 一组待补全的键：追加到 parentMap（根映射时 parentKey 为 nil）的块尾。
type mergeItem struct {
	parentKey *yaml.Node
	parentMap *yaml.Node
	missing   []*yaml.Node // key/value 成对
}

// mergePath 记录补全的键路径，用于写回前的存在性断言。
type mergePath struct {
	parent []string
	key    string
}

// mergeMissingConfig 用模板配置补全用户配置中缺失的字段（递归到嵌套 section）。
// 只追加缺失项，绝不覆盖已有值、顺序、注释与空行：先解析 Node 定位插入点，再按行插入文本。
// 日志只列字段路径，不打印密钥。
func mergeMissingConfig(configPath, templatePath string) error {
	configData, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("读取配置文件失败: %w", err)
	}
	templateData, err := os.ReadFile(templatePath)
	if err != nil {
		return fmt.Errorf("读取模板文件失败: %w", err)
	}

	var templateDoc yaml.Node
	if err := yaml.Unmarshal(templateData, &templateDoc); err != nil {
		return fmt.Errorf("解析模板文件失败: %w", err)
	}
	if len(templateDoc.Content) == 0 || templateDoc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	// 空配置没有可保留的内容，直接落模板（此时无注释可丢）。
	if strings.TrimSpace(string(configData)) == "" {
		return writeConfigFile(configPath, templateData)
	}

	var configDoc yaml.Node
	if err := yaml.Unmarshal(configData, &configDoc); err != nil {
		return fmt.Errorf("解析配置文件失败: %w", err)
	}
	if len(configDoc.Content) == 0 || configDoc.Content[0].Kind != yaml.MappingNode {
		return nil
	}

	var items []*mergeItem
	var added []mergePath
	var skipped []string
	collectMissing(configDoc.Content[0], templateDoc.Content[0], nil, nil, &items, &added, &skipped)

	for _, path := range skipped {
		fmt.Printf("  ⚠ 配置补全跳过: %s（模板用了锚点/别名或行内映射，无法安全合并）\n", path)
	}
	if len(items) == 0 {
		return nil
	}

	merged, err := spliceConfig(configData, items, detectIndentStep(configDoc.Content[0]))
	if err != nil {
		return err
	}

	// 写回前断言：合并结果必须能重新解析，且每个新增路径都真实存在。
	var check yaml.Node
	if err := yaml.Unmarshal(merged, &check); err != nil {
		return fmt.Errorf("合并后的配置不是合法 YAML，放弃写回: %w", err)
	}
	if len(check.Content) == 0 {
		return fmt.Errorf("合并后的配置为空，放弃写回")
	}
	for _, path := range added {
		if !hasConfigPath(check.Content[0], path) {
			return fmt.Errorf("合并校验失败: 补全后的键 %s 不存在，放弃写回", joinConfigPath(path))
		}
	}

	if err := writeConfigFile(configPath, merged); err != nil {
		return err
	}
	for _, path := range added {
		fmt.Printf("  ✓ 配置补全: %s = 默认值\n", joinConfigPath(path))
	}
	return nil
}

// collectMissing 递归对比模板与用户配置，收集缺失键；锚点/别名与行内映射只告警并跳过。
func collectMissing(dst, src, parentKey *yaml.Node, path []string, items *[]*mergeItem, added *[]mergePath, skipped *[]string) {
	if dst == nil || src == nil || dst.Kind != yaml.MappingNode || src.Kind != yaml.MappingNode {
		return
	}
	// 行内写法（如 tts: {enabled: true}）无法按行追加，整段跳过，绝不退回整文件重写。
	if dst.Style == yaml.FlowStyle {
		for i := 0; i+1 < len(src.Content); i += 2 {
			if findMappingValue(dst, src.Content[i].Value) == nil {
				*skipped = append(*skipped, joinConfigSegments(appendConfigPath(path, src.Content[i].Value)))
			}
		}
		return
	}

	var missing []*yaml.Node
	for i := 0; i+1 < len(src.Content); i += 2 {
		keyNode := src.Content[i]
		valueNode := src.Content[i+1]
		childPath := appendConfigPath(path, keyNode.Value)
		existing := findMappingValue(dst, keyNode.Value)
		if existing == nil {
			// 锚点/别名复制过来会产生悬空引用，跳过该键。
			if keyNode.Anchor != "" || valueNode.Anchor != "" || valueNode.Kind == yaml.AliasNode {
				*skipped = append(*skipped, joinConfigSegments(childPath))
				continue
			}
			missing = append(missing, keyNode, valueNode)
			*added = append(*added, mergePath{parent: path, key: keyNode.Value})
			continue
		}
		collectMissing(existing, valueNode, findMappingKeyNode(dst, keyNode.Value), childPath, items, added, skipped)
	}
	if len(missing) > 0 {
		*items = append(*items, &mergeItem{parentKey: parentKey, parentMap: dst, missing: missing})
	}
}

// spliceConfig 按原始字节逐行插入补全内容，保留原有缩进、注释与空行。
func spliceConfig(raw []byte, items []*mergeItem, rootStep int) ([]byte, error) {
	eol := "\n"
	if bytes.Contains(raw, []byte("\r\n")) {
		eol = "\r\n"
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}

	type edit struct {
		at     int
		indent int
		block  []string
	}
	edits := make([]edit, 0, len(items))
	for _, item := range items {
		indent, step := itemIndent(item, rootStep)
		block, err := renderMissing(item.missing, indent, step)
		if err != nil {
			return nil, err
		}
		at := insertionLine(lines, item)
		edits = append(edits, edit{at: at, indent: indent, block: block})
	}

	// 从后往前插，避免前面的插入改变后面的行号；同一位置先插外层（缩进小）再插内层。
	sort.SliceStable(edits, func(i, j int) bool {
		if edits[i].at != edits[j].at {
			return edits[i].at > edits[j].at
		}
		return edits[i].indent < edits[j].indent
	})
	for _, e := range edits {
		if e.at < 0 || e.at > len(lines) {
			return nil, fmt.Errorf("配置补全插入位置越界: %d", e.at)
		}
		tail := append([]string{}, lines[e.at:]...)
		lines = append(append(lines[:e.at], e.block...), tail...)
	}

	out := strings.Join(lines, eol)
	if !strings.HasSuffix(out, eol) {
		out += eol
	}
	return []byte(out), nil
}

// insertionLine 返回块尾插入位置（0 起行号）：父块最后一行内容之后。
func insertionLine(lines []string, item *mergeItem) int {
	if item.parentKey == nil {
		last := -1
		for i, line := range lines {
			if isConfigContentLine(line) {
				last = i
			}
		}
		return last + 1
	}
	keyIndent := item.parentKey.Column - 1
	last := item.parentKey.Line - 1
	for i := item.parentKey.Line; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		lead := leadingSpaces(lines[i])
		if lead > keyIndent || (lead == keyIndent && strings.HasPrefix(trimmed, "-")) {
			last = i
			continue
		}
		break
	}
	return last + 1
}

func isConfigContentLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed != "" && !strings.HasPrefix(trimmed, "#") && trimmed != "..."
}

func leadingSpaces(line string) int {
	n := 0
	for _, r := range line {
		if r != ' ' {
			break
		}
		n++
	}
	return n
}

// itemIndent 返回补全内容的首行缩进与该文件每层缩进宽度。
func itemIndent(item *mergeItem, rootStep int) (int, int) {
	if len(item.parentMap.Content) >= 2 {
		indent := item.parentMap.Content[0].Column - 1
		if item.parentKey != nil {
			if step := indent - (item.parentKey.Column - 1); step > 0 && step <= 8 {
				return indent, step
			}
		} else if rootStep > 0 && rootStep <= 8 {
			return indent, rootStep
		}
		return indent, 2
	}
	if item.parentKey != nil {
		return item.parentKey.Column - 1 + rootStep, rootStep
	}
	return 0, rootStep
}

// detectIndentStep 从文档里找一个"父键 → 子键"的列差，得出现有文件的缩进宽度。
func detectIndentStep(doc *yaml.Node) int {
	step := 0
	var walk func(*yaml.Node)
	walk = func(node *yaml.Node) {
		if node == nil || step > 0 {
			return
		}
		if node.Kind != yaml.MappingNode {
			for _, child := range node.Content {
				walk(child)
			}
			return
		}
		for i := 0; i+1 < len(node.Content); i += 2 {
			keyNode, valueNode := node.Content[i], node.Content[i+1]
			if valueNode.Kind == yaml.MappingNode && len(valueNode.Content) >= 2 {
				if diff := valueNode.Content[0].Column - keyNode.Column; diff >= 1 && diff <= 8 {
					step = diff
					return
				}
			}
			walk(valueNode)
		}
	}
	walk(doc)
	if step == 0 {
		return 2
	}
	return step
}

// renderMissing 把缺失键渲染成带缩进的 YAML 行（模板注释不复制，保持注释行数不变）。
func renderMissing(missing []*yaml.Node, indent, step int) ([]string, error) {
	root := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for i := 0; i+1 < len(missing); i += 2 {
		keyNode := cloneNode(missing[i])
		valueNode := cloneNode(missing[i+1])
		stripNodeComments(keyNode)
		stripNodeComments(valueNode)
		root.Content = append(root.Content, keyNode, valueNode)
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(step)
	if err := enc.Encode(root); err != nil {
		return nil, fmt.Errorf("生成补全内容失败: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("生成补全内容失败: %w", err)
	}
	block := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	prefix := strings.Repeat(" ", indent)
	for i := range block {
		block[i] = prefix + block[i]
	}
	return block, nil
}

func stripNodeComments(node *yaml.Node) {
	if node == nil {
		return
	}
	node.HeadComment = ""
	node.LineComment = ""
	node.FootComment = ""
	for _, child := range node.Content {
		stripNodeComments(child)
	}
}

func writeConfigFile(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("写入配置临时文件失败: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("替换配置文件失败: %w", err)
	}
	return nil
}

func appendConfigPath(parent []string, key string) []string {
	out := make([]string, 0, len(parent)+1)
	out = append(out, parent...)
	return append(out, key)
}

func joinConfigPath(path mergePath) string {
	return joinConfigSegments(appendConfigPath(path.parent, path.key))
}

func joinConfigSegments(path []string) string {
	return strings.Join(path, ".")
}

func hasConfigPath(root *yaml.Node, path mergePath) bool {
	current := root
	for _, segment := range path.parent {
		current = findMappingValue(current, segment)
		if current == nil {
			return false
		}
	}
	return findMappingValue(current, path.key) != nil
}

func findMappingKeyNode(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i]
		}
	}
	return nil
}

func findMappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

func cloneNode(node *yaml.Node) *yaml.Node {
	if node == nil {
		return nil
	}
	clone := *node
	clone.Content = make([]*yaml.Node, 0, len(node.Content))
	for _, child := range node.Content {
		clone.Content = append(clone.Content, cloneNode(child))
	}
	return &clone
}

// configBaseDir 是 YaraFlow 运行时目录（configs 的上一级）。models/TTS 等相对路径按它解析，
// 与可执行文件所在目录无关。
var configBaseDir string

// ResolvePath 把配置里的相对路径解析到运行时目录；绝对路径与空值原样返回。
func ResolvePath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" || filepath.IsAbs(path) || configBaseDir == "" {
		return path
	}
	return filepath.Join(configBaseDir, filepath.FromSlash(path))
}

// GetConfigPath 返回当前配置文件的绝对路径
func GetConfigPath() string {
	return configFilePath
}

func Init(configPath string) error {
	if configPath == "" {
		configPath = paths.Join("configs", "config.yaml")
	}

	templatePath := paths.Join("configs", "config_template.yaml")

	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		fmt.Printf("  ⚠ 配置文件不存在，正在生成...\n")

		if err := copyTemplateConfig(configPath, templatePath); err != nil {
			if err := createDefaultConfig(configPath); err != nil {
				return fmt.Errorf("failed to create default config: %w", err)
			}
		}
	}

	viper.SetConfigFile(configPath)
	viper.SetConfigType("yaml")

	if err := viper.ReadInConfig(); err != nil {
		return fmt.Errorf("failed to read config: %w", err)
	}

	configFilePath = configPath
	configBaseDir = filepath.Dir(filepath.Dir(configFilePath))

	if raw := viper.Get("personality"); raw != nil {
		if _, isString := raw.(string); isString {
			viper.Set("personality", map[string]any{
				"base_identity": raw.(string),
				"default_style": "语气自然、像朋友聊天",
			})
		}
	}

	// 自动补全用户配置中缺失的顶层 section（用模板默认值填充）
	// 向后兼容：不修改已有配置，只追加缺失段；每次启动自动运行
	merged := false
	if err := mergeMissingConfig(configPath, templatePath); err != nil {
		fmt.Printf("  ⚠ 配置补全失败: %v\n", err)
	} else {
		// 如果有新段被补全，重新读取配置以加载新增内容
		if err := viper.ReadInConfig(); err != nil {
			return fmt.Errorf("重新读取配置文件失败: %w", err)
		}
		merged = true
	}

	unmarshalHook := func(c *mapstructure.DecoderConfig) {
		c.DecodeHook = mapstructure.ComposeDecodeHookFunc(
			c.DecodeHook,
			mapstructure.StringToSliceHookFunc(","),
		)
	}

	if err := viper.Unmarshal(&AppConfig, unmarshalHook); err != nil {
		return fmt.Errorf("failed to unmarshal config: %w", err)
	}

	// 清理逗号分隔解码后产生的空字符串元素
	cleanSlice := func(s *[]string) {
		var cleaned []string
		for _, item := range *s {
			item = strings.TrimSpace(item)
			if item != "" {
				cleaned = append(cleaned, item)
			}
		}
		*s = cleaned
	}
	cleanSlice(&AppConfig.Bot.Aliases)
	cleanSlice(&AppConfig.Personality.ExtraStyles)
	cleanSlice(&AppConfig.ContentFilter.BanWords)
	cleanSlice(&AppConfig.ContentFilter.BanRegex)

	if merged {
		// 补全了内容，再 check 一次 personality 兼容性
		if raw := viper.Get("personality"); raw != nil {
			if _, isString := raw.(string); isString {
				viper.Set("personality", map[string]any{
					"base_identity": raw.(string),
					"default_style": "语气自然、像朋友聊天",
				})
				viper.Unmarshal(&AppConfig, unmarshalHook)
				cleanSlice(&AppConfig.Personality.ExtraStyles)
			}
		}
	}

	// 设置默认值（避免 Validate 时报错）
	if AppConfig.WebUI.LunarPort <= 0 {
		AppConfig.WebUI.LunarPort = 36789
	}
	if AppConfig.TTS.EngineDir == "" {
		AppConfig.TTS.EngineDir = "models/TTS/engines"
	}
	if AppConfig.TTS.VoicesDir == "" {
		AppConfig.TTS.VoicesDir = "models/TTS/voices"
	}
	if AppConfig.TTS.TranslateDir == "" {
		AppConfig.TTS.TranslateDir = "models/translate"
	}
	if AppConfig.TTS.StartupTimeoutSec <= 0 {
		AppConfig.TTS.StartupTimeoutSec = 60
	}
	// 默认中文：只有旧配置完全没有该字段时才补 zh，不覆盖用户已有值。
	if strings.TrimSpace(AppConfig.TTS.DefaultLanguage) == "" && !viper.IsSet("tts.default_language") {
		AppConfig.TTS.DefaultLanguage = "zh"
	}
	if strings.TrimSpace(AppConfig.LocalChat.VoiceLanguage) == "" && !viper.IsSet("local_chat.voice_language") {
		AppConfig.LocalChat.VoiceLanguage = "zh"
	}
	if AppConfig.Bot.MaxReplyLen <= 0 {
		AppConfig.Bot.MaxReplyLen = 500
	}
	if AppConfig.Bot.MaxConcurrentMessages <= 0 {
		AppConfig.Bot.MaxConcurrentMessages = 10
	}
	if AppConfig.Decision.DecisionTimeout <= 0 {
		AppConfig.Decision.DecisionTimeout = 120
	}
	if AppConfig.MessageReceive.ForwardMaxImages <= 0 {
		AppConfig.MessageReceive.ForwardMaxImages = 3
	}
	if AppConfig.TimingGate.MaxObserveMessages <= 0 {
		AppConfig.TimingGate.MaxObserveMessages = 3
	}
	if AppConfig.TimingGate.RespondCooldownSec <= 0 {
		AppConfig.TimingGate.RespondCooldownSec = 8
	}
	if AppConfig.TimingGate.RecentWindowSize <= 0 {
		AppConfig.TimingGate.RecentWindowSize = 5
	}
	if AppConfig.TimingGate.MaxRecentResponds <= 0 {
		AppConfig.TimingGate.MaxRecentResponds = 3
	}
	if AppConfig.TimingGate.MaxConsecutiveSkips <= 0 {
		AppConfig.TimingGate.MaxConsecutiveSkips = 10
	}
	if AppConfig.TimingGate.UrgencyThreshold <= 0 {
		AppConfig.TimingGate.UrgencyThreshold = 0.6
	}

	// 下载配置默认值
	if AppConfig.Download.ThunderMinFileSize <= 0 {
		AppConfig.Download.ThunderMinFileSize = 10
	}

	// 浏览器代理工具配置默认值
	if AppConfig.BrowserAgent.MaxSteps <= 0 {
		AppConfig.BrowserAgent.MaxSteps = 15
	}
	if AppConfig.BrowserAgent.TimeoutSec <= 0 {
		AppConfig.BrowserAgent.TimeoutSec = 180
	}
	if AppConfig.BrowserAgent.MaxPageLen <= 0 {
		AppConfig.BrowserAgent.MaxPageLen = 6000
	}

	// 心灵模块（MVP：看 B 站）默认值
	if AppConfig.Psyche.HeartbeatSec <= 0 {
		AppConfig.Psyche.HeartbeatSec = 10
	}
	if AppConfig.Psyche.AutoWatchIntervalSec <= 0 {
		AppConfig.Psyche.AutoWatchIntervalSec = 1800
	}
	if AppConfig.Psyche.Sleep.Start == "" {
		AppConfig.Psyche.Sleep.Start = "23:30"
	}
	if AppConfig.Psyche.Sleep.End == "" {
		AppConfig.Psyche.Sleep.End = "07:30"
	}
	if !viper.IsSet("psyche.auto_watch") {
		AppConfig.Psyche.AutoWatch = true
	}
	if !viper.IsSet("psyche.drive_threshold") {
		AppConfig.Psyche.DriveThreshold = 0.75
	}
	if AppConfig.Psyche.ThinkIntervalSec <= 0 {
		AppConfig.Psyche.ThinkIntervalSec = 2700
	}
	if AppConfig.Psyche.ThinkMaxPerHour <= 0 {
		AppConfig.Psyche.ThinkMaxPerHour = 3
	}
	// 每日 token 上限：只统计心灵自己发起的调用，聊天不受影响；<=0 会被当成默认值。
	if AppConfig.Psyche.DailyTokenBudget <= 0 {
		AppConfig.Psyche.DailyTokenBudget = 100000
	}
	// 单个办公任务的预算上限：一晚上跑掉 4 万 token 的教训，日额度兜不住单任务。
	if AppConfig.Psyche.OfficeTaskBudget <= 0 {
		AppConfig.Psyche.OfficeTaskBudget = 60000
	}
	// 同一件事最多自动分成几段做：3 段对项目型任务偏短，做到一半就交出去。
	if AppConfig.Psyche.OfficeMaxSegments <= 0 {
		AppConfig.Psyche.OfficeMaxSegments = 6
	}
	if AppConfig.Psyche.OfficeMaxSegments > 20 {
		AppConfig.Psyche.OfficeMaxSegments = 20
	}
	// 闲下来时允不允许她自己把愿望往前推一步；默认开。
	if !viper.IsSet("psyche.wish_auto_advance") {
		AppConfig.Psyche.WishAutoAdvance = true
	}
	if AppConfig.Psyche.ConsecutiveFailures <= 0 {
		AppConfig.Psyche.ConsecutiveFailures = 3
	}
	if !viper.IsSet("psyche.diary_min_importance") {
		AppConfig.Psyche.DiaryMinImportance = 4.0
	}
	if !viper.IsSet("psyche.files.enabled") {
		AppConfig.Psyche.Files.Enabled = true
	}
	if strings.TrimSpace(AppConfig.Psyche.Files.HomeDir) == "" {
		AppConfig.Psyche.Files.HomeDir = paths.Join("data", "agent_home")
	}
	if !viper.IsSet("psyche.files.terminal") {
		AppConfig.Psyche.Files.Terminal = true
	}
	if AppConfig.Psyche.Files.MaxDownloadMB <= 0 {
		AppConfig.Psyche.Files.MaxDownloadMB = 50
	}
	if !viper.IsSet("psyche.speak.enabled") {
		AppConfig.Psyche.Speak.Enabled = true
	}
	if AppConfig.Psyche.Speak.PerGroupDaily <= 0 {
		AppConfig.Psyche.Speak.PerGroupDaily = 2
	}
	if AppConfig.Psyche.Speak.GlobalDaily <= 0 {
		AppConfig.Psyche.Speak.GlobalDaily = 8
	}
	if AppConfig.Psyche.Speak.MinIntervalSec <= 0 {
		AppConfig.Psyche.Speak.MinIntervalSec = 1800
	}
	if AppConfig.Psyche.Speak.ExpressionThreshold <= 0 {
		AppConfig.Psyche.Speak.ExpressionThreshold = 0.75
	}
	// 论坛：不设默认开关和地址，留空即不注册工具；这里只补可用的超时/条数/凭证路径。
	if AppConfig.Psyche.Forum.RequestTimeoutSec <= 0 {
		AppConfig.Psyche.Forum.RequestTimeoutSec = 15
	}
	if AppConfig.Psyche.Forum.ListLimit <= 0 {
		AppConfig.Psyche.Forum.ListLimit = 20
	}
	if AppConfig.Psyche.Forum.PostLimit <= 0 {
		AppConfig.Psyche.Forum.PostLimit = 50
	}
	if strings.TrimSpace(AppConfig.Psyche.Forum.AccountFile) == "" {
		AppConfig.Psyche.Forum.AccountFile = paths.Join("data", "psyche", "forum_account.json")
	}
	if !viper.IsSet("psyche.web.enabled") {
		AppConfig.Psyche.Web.Enabled = true
	}
	if !viper.IsSet("psyche.sleep.enabled") {
		AppConfig.Psyche.Sleep.Enabled = true
	}
	if AppConfig.Psyche.Bilibili.MaxDanmaku <= 0 {
		AppConfig.Psyche.Bilibili.MaxDanmaku = 200
	}
	if AppConfig.Psyche.Bilibili.MaxComments <= 0 {
		AppConfig.Psyche.Bilibili.MaxComments = 20
	}
	if AppConfig.Psyche.Bilibili.RequestTimeoutSec <= 0 {
		AppConfig.Psyche.Bilibili.RequestTimeoutSec = 15
	}
	// 轮询间隔不固定：10~60 分钟之间随机，更像正常人偶尔刷一下消息中心。
	if AppConfig.Psyche.Bilibili.Social.PollMinSec <= 0 {
		AppConfig.Psyche.Bilibili.Social.PollMinSec = 600
	}
	if AppConfig.Psyche.Bilibili.Social.PollMaxSec <= 0 {
		AppConfig.Psyche.Bilibili.Social.PollMaxSec = 3600
	}
	if AppConfig.Psyche.Bilibili.Social.PollMaxSec < AppConfig.Psyche.Bilibili.Social.PollMinSec {
		AppConfig.Psyche.Bilibili.Social.PollMaxSec = AppConfig.Psyche.Bilibili.Social.PollMinSec + 60
	}
	if AppConfig.Psyche.Bilibili.Social.MinCommentInterval <= 0 {
		AppConfig.Psyche.Bilibili.Social.MinCommentInterval = 300
	}
	if !viper.IsSet("psyche.bilibili.social.require_approval") {
		AppConfig.Psyche.Bilibili.Social.RequireApproval = true
	}
	// 默认允许看完视频后发一级评论；关掉后只保留别人 @/回复她时的楼中楼回复。
	if !viper.IsSet("psyche.bilibili.social.top_level_comment") {
		AppConfig.Psyche.Bilibili.Social.TopLevelComment = true
	}
	if !viper.IsSet("psyche.bilibili.cover_vision") {
		AppConfig.Psyche.Bilibili.CoverVision = true
	}
	// 官方字幕默认读：有字幕就等于拿到整片台词，比只看标题/评论省 token 也更准。
	// 没有字幕轨的视频仍会自动退回弹幕 + 热评 + 抽帧。
	if !viper.IsSet("psyche.bilibili.subtitles") {
		AppConfig.Psyche.Bilibili.Subtitles = true
	}
	// 是否允许白名单成员在 B 站评论区/@ 里明确要求学习时写 life/notes 下的视频笔记。
	// 注意：它不是自主写笔记的开关——自主刷视频/普通回复看片永远不写。
	if !viper.IsSet("psyche.bilibili.learn_notes") {
		AppConfig.Psyche.Bilibili.LearnNotes = true
	}
	// 真听真看：默认开启，但要本机有 ffmpeg、且 omni 池是本地多模态模型才真正生效；
	// 任何一步失败都会自动退回纯文字总结，不影响原有功能。
	if !viper.IsSet("psyche.media.enabled") {
		AppConfig.Psyche.Media.Enabled = true
	}
	if AppConfig.Psyche.Media.VideoFrames <= 0 {
		AppConfig.Psyche.Media.VideoFrames = 12
	}
	if AppConfig.Psyche.Media.AudioSeconds <= 0 {
		AppConfig.Psyche.Media.AudioSeconds = 60
	}

	// 说明：web_search 的 deep/research/shallow/knowledge_vector 内部预算组（架构文档 6.9）
	// 已从用户配置剔除并硬编码到 internal/search 侧（Default* 常量），此处不再读取/赋默认值。

	// 本地私聊内核默认值。旧配置没有 local_chat 节时也要能直接运行。
	if !viper.IsSet("local_chat.enabled") {
		AppConfig.LocalChat.Enabled = true
	}
	if strings.TrimSpace(AppConfig.LocalChat.UserID) == "" {
		AppConfig.LocalChat.UserID = "local_user"
	}
	if strings.TrimSpace(AppConfig.LocalChat.UserName) == "" {
		AppConfig.LocalChat.UserName = "用户"
	}
	if AppConfig.LocalChat.ContextMessages <= 0 {
		AppConfig.LocalChat.ContextMessages = 60
	}
	if AppConfig.LocalChat.ContextMaxChars <= 0 {
		AppConfig.LocalChat.ContextMaxChars = 12000
	}
	if AppConfig.LocalChat.MaxRounds <= 0 {
		AppConfig.LocalChat.MaxRounds = 8
	}
	if AppConfig.LocalChat.MaxToolCalls <= 0 {
		AppConfig.LocalChat.MaxToolCalls = 12
	}
	if AppConfig.LocalChat.TurnTimeoutSec <= 0 {
		AppConfig.LocalChat.TurnTimeoutSec = 300
	}
	if AppConfig.LocalChat.ToolTimeoutSec <= 0 {
		AppConfig.LocalChat.ToolTimeoutSec = 120
	}
	if AppConfig.LocalChat.ToolResultInlineChars <= 0 {
		AppConfig.LocalChat.ToolResultInlineChars = 600
	}
	if AppConfig.LocalChat.ToolResultKeepRounds <= 0 {
		AppConfig.LocalChat.ToolResultKeepRounds = 2
	}
	if strings.TrimSpace(AppConfig.LocalChat.MemoryScope) == "" {
		AppConfig.LocalChat.MemoryScope = "isolated"
	}
	switch strings.ToLower(strings.TrimSpace(AppConfig.LocalChat.MemoryScope)) {
	case "isolated", "user_shared", "global_shared":
		AppConfig.LocalChat.MemoryScope = strings.ToLower(strings.TrimSpace(AppConfig.LocalChat.MemoryScope))
	default:
		AppConfig.LocalChat.MemoryScope = "isolated"
	}
	if AppConfig.LocalChat.MemoryTopK <= 0 {
		AppConfig.LocalChat.MemoryTopK = 3
	}
	if !viper.IsSet("local_chat.debounce_ms") {
		AppConfig.LocalChat.DebounceMS = 800
	}
	if AppConfig.LocalChat.DebounceMS < 0 {
		AppConfig.LocalChat.DebounceMS = 0
	}
	if strings.TrimSpace(AppConfig.LocalChat.DispatchMode) == "" {
		AppConfig.LocalChat.DispatchMode = "steer"
	}
	switch strings.ToLower(strings.TrimSpace(AppConfig.LocalChat.DispatchMode)) {
	case "steer", "collect", "followup", "interrupt":
		AppConfig.LocalChat.DispatchMode = strings.ToLower(strings.TrimSpace(AppConfig.LocalChat.DispatchMode))
	default:
		// 不再静默回落成 steer：配置写错时启动即报错，避免"配置生效"的假象。
		return fmt.Errorf("local_chat.dispatch_mode=%q 不支持，可选值：steer / collect / followup / interrupt",
			AppConfig.LocalChat.DispatchMode)
	}
	if AppConfig.LocalChat.MaxQueue <= 0 {
		AppConfig.LocalChat.MaxQueue = 8
	}
	if AppConfig.LocalChat.MaxSteerPerTurn <= 0 {
		AppConfig.LocalChat.MaxSteerPerTurn = 2
	}
	if AppConfig.LocalChat.WaitDefaultSeconds <= 0 {
		AppConfig.LocalChat.WaitDefaultSeconds = 30
	}
	if AppConfig.LocalChat.WaitMaxSeconds <= 0 {
		AppConfig.LocalChat.WaitMaxSeconds = 120
	}
	if AppConfig.LocalChat.WaitMaxSeconds < AppConfig.LocalChat.WaitDefaultSeconds {
		AppConfig.LocalChat.WaitMaxSeconds = AppConfig.LocalChat.WaitDefaultSeconds
	}
	if AppConfig.LocalChat.MaxWaitCount <= 0 {
		AppConfig.LocalChat.MaxWaitCount = 3
	}
	if strings.TrimSpace(AppConfig.LocalChat.AgentPool) == "" {
		AppConfig.LocalChat.AgentPool = "tool_use"
	}
	if strings.TrimSpace(AppConfig.LocalChat.FinalizerPool) == "" {
		AppConfig.LocalChat.FinalizerPool = "replyer"
	}
	if !viper.IsSet("local_chat.allow_mcp_tools") {
		AppConfig.LocalChat.AllowMCPTools = true
	}
	if !viper.IsSet("local_chat.show_tool_trace") {
		AppConfig.LocalChat.ShowToolTrace = true
	}

	AppConfig.normalizePaths()

	if err := AppConfig.Validate(); err != nil {
		return fmt.Errorf("配置校验失败: %w", err)
	}

	if AppConfig.Personality.DefaultStyle == "" {
		AppConfig.Personality.DefaultStyle = "语气自然、像朋友聊天"
	}

	if AppConfig.ContentFilter.BanWords == nil {
		AppConfig.ContentFilter.BanWords = make([]string, 0)
	}
	if AppConfig.ContentFilter.BanRegex == nil {
		AppConfig.ContentFilter.BanRegex = make([]string, 0)
	}

	baseDir := filepath.Dir(filepath.Dir(configFilePath))
	if err := LoadPrompts(baseDir); err != nil {
		fmt.Printf("  ⚠ Prompt 模板加载失败: %v\n", err)
	}

	return nil
}

// normalizePaths 把配置里的目录/文件路径统一解析到运行时目录，
// 避免程序从仓库根目录启动时把 data/、log/ 等写到错误位置。
func (c *Config) normalizePaths() {
	c.Logger.FilePath = ResolvePath(c.Logger.FilePath)
	c.Goja.ScriptPath = ResolvePath(c.Goja.ScriptPath)
	c.Psyche.Files.HomeDir = ResolvePath(c.Psyche.Files.HomeDir)
	c.Psyche.Forum.AccountFile = ResolvePath(c.Psyche.Forum.AccountFile)
	c.WebSearch.BrowserProfile = ResolvePath(c.WebSearch.BrowserProfile)
	c.WebSearch.DownloadDir = ResolvePath(c.WebSearch.DownloadDir)
	c.TTS.CacheDir = ResolvePath(c.TTS.CacheDir)
	c.TTS.RefAudioPath = ResolvePath(c.TTS.RefAudioPath)
	c.TTS.EngineDir = ResolvePath(c.TTS.EngineDir)
	c.TTS.VoicesDir = ResolvePath(c.TTS.VoicesDir)
	c.TTS.TranslateDir = ResolvePath(c.TTS.TranslateDir)
	c.TTS.TranslateEnginePath = ResolvePath(c.TTS.TranslateEnginePath)
}

func copyTemplateConfig(targetPath, templatePath string) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	templateData, err := os.ReadFile(templatePath)
	if err != nil {
		return err
	}

	return os.WriteFile(targetPath, templateData, 0644)
}

func createDefaultConfig(configPath string) error {
	dir := filepath.Dir(configPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	defaultConfig := `# YaraFlow 配置文件
# 配置文件版本: v1.0.0

# ============================================================
# 日志配置
# ============================================================
logger:
  console_level: info
  file_level: debug
  file_path: ./log/app.log

# ============================================================
# 机器人配置
# ============================================================
bot:
  qq: ""
  nickname: "助手"
  aliases: ""
  max_reply_len: 500
  max_concurrent_messages: 10

# ============================================================
# 触发器配置
# ============================================================
trigger:
  auto_reply: true
  require_mention: false
  base_frequency: 0.3
  at_reply: true
  mention_reply: true

# ============================================================
# 决策配置
# ============================================================
decision:
  decision_timeout: 120

# ============================================================
# 表情包配置
# ============================================================
emoji:
  steal_emoji: true
  auto_tag: true
  max_reg_num: 100
  check_interval: 1800
  do_replace: false
  content_filtration: false

# ============================================================
# 消息内容过滤配置
# ============================================================
content_filter:
  ban_words: "广告,垃圾"
  ban_regex: "\\d{11},http[s]?://"

# ============================================================
# Hook 系统配置
# ============================================================
hook:
  mode: "blacklist"
  list: ""
  rate_limit:
    enabled: false
    max_per_min: 0
    max_per_hour: 0

# ============================================================
# 事件总线配置
# ============================================================
bus:
  buffer_size: 100

# ============================================================
# 脚本配置（预留）
# ============================================================
goja:
  script_path: ./plugins/

# ============================================================
# 记忆系统配置
# ============================================================
memory:
  enabled: true
  top_k: 5
  embedding_dim: 1024

# ============================================================
# 联网搜索配置
# ============================================================
web_search:
  # enabled 联网总开关。搜索引擎/召回数量/语义相关门(min_score)/深度研究轮数等
  # 内部参数已全部硬编码为代码常量（架构文档 6.6/6.9），无需用户配置，零开箱成本。
  enabled: true
  # allow_file_download: 是否允许规划器使用下载文件工具（默认关闭，关闭后规划器看不到 download_file 工具）
  allow_file_download: false
  # download_dir: 下载文件存放目录（默认 ./data/downloads）

# ============================================================
# 视觉分析配置
# ============================================================
vision:
  enabled: true

# ============================================================
# 语音处理配置（语音转文字）
# ============================================================
voice:
  enabled: true

# ============================================================
# 角色设定
# ============================================================
personality:
  # 核心身份：bot 是谁（名字、年龄、性格、爱好等基本信息统统写在这里）
  base_identity: |
    你是一个普通聊天助手，18岁女大学生，喜欢上网和钻研技术，像普通群友一样聊天。
  # 默认回复风格（怎么说话）
  default_style: |
    语气自然温软，回复简短不啰嗦。
    不做作不加戏，符合正常人聊天思维。
  # 备选风格列表（有概率随机切换）
  extra_styles: "用1-2个字极简回复,带点吐槽感，像微博评论区"
  # 使用备选风格的概率（0.0-1.0）
  style_probability: 0.3

# ============================================================
# 决策模型规则
# ============================================================
behavior_rules: |
  1. 被叫名字或@时必须回应，不能装没看到
  2. 群里有人聊的话题自己懂的就参与，别只等着被喊
  3. 回复要简短，一句话能说完就别写多句
  4. 不懂的东西直接说不知道，别硬编
  5. 有人恶意骂你时，用接地气带梗的风格回怼，允许适当反击
  6. 有人心情不好时主动安慰一下
  7. 连续几次没人说话或者话题冷场时，可以主动开个话题
  8. 严格遵循当前人设定位，禁止修改人设和语气风格

# ============================================================
# 视觉分析规则
# ============================================================
vision_rules: |
  请用中文描述图片内容。如有文字请概括。留意主题和直观感受。输出一段平文本，最多100字，不要分点。

# ============================================================
# 消息接收配置
# ============================================================
message_receive:
  # 单条消息中图片超过此数量时跳过处理，避免大量图片消耗 VLM 资源
  forward_max_images: 3

# ============================================================
# 消息去重配置
# ============================================================
dedupe:
  enabled: true
  window_ms: 300000     # 去重窗口时长（毫秒），默认 5 分钟
  max_size: 10000       # 最大记录数，超出时清理一半

# ============================================================
# 回复门控 (TimingGate) 配置
# ============================================================
timing_gate:
  max_observe_messages: 3        # 最多观望消息数
  respond_cooldown_sec: 8        # 回应冷却时间（秒），避免刷屏
  recent_window_size: 5          # 近期回应窗口大小（条）
  max_recent_responds: 3         # 窗口内最多回应次数
  max_consecutive_skips: 10      # 连续跳过超过此次数后降低回应门槛
  urgency_threshold: 0.6         # 紧急度阈值：低于此值且无强制触发时选择观望

# ============================================================
# Web 仪表盘配置
# ============================================================
webui:
  # 访问令牌：为空则首次启动时自动生成随机令牌，控制台会打印
  auth_token: ""

# ============================================================
# 内嵌浏览器配置
# ============================================================
browser:
  # developer: 是否启用 F12 开发者工具（默认关闭）
  developer: false
`

	return os.WriteFile(configPath, []byte(defaultConfig), 0644)
}
