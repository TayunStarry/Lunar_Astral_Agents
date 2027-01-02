package main

// performance.go：演出视频 Performance video 任务体系后端。
//
// 核心职责：
//   1. 星月科普局主持团目录（内嵌资源 assets_embed:performance/hosts）
//      与三位角色的完整人设、专属 TTS 参考音色映射（语瞳使用 yara-flow-template.wav）；
//   2. 内嵌背景与站位布局（assets_embed:performance/backgrounds），
//      向节点前端与最终 HTML 提供主持团动作帧、音色参考与预生成 BGM 曲库；
//   3. 代理宿主 /web-search/ 联网检索能力；
//   4. 统一演出作品文件夹的落盘与 HTML 演出视频生成（见 performance_build.go）。
//
// 运行期静态资源全部来自 LunarSubsystem/AssetsEmbed，不读取开发期 environment/resource 目录。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	assets "LunarSubsystem/AssetsEmbed"
)

const (
	perfSourceLabel     = "assets_embed:performance"
	perfEmbedPrefix     = "assets_embed:performance/"
	perfGeneratedDir    = "multimedia/generated/performances"
	perfBackgroundRatio = "16x9"
)

// perfBackgroundDoc / perfBackgroundLayout 对应内嵌背景包 manifest.json。
type perfBackgroundDoc struct {
	Version string                                     `json:"version"`
	Scenes  []perfBackgroundScene                      `json:"scenes"`
	Styles  []perfBackgroundStyle                      `json:"styles"`
	Layout  map[string]map[string]perfBackgroundLayout `json:"layout"`
}

type perfBackgroundScene struct {
	ID   string `json:"id"`
	Tone string `json:"tone"`
	Name string `json:"name"`
	EN   string `json:"en"`
	Use  string `json:"use"`
}

type perfBackgroundStyle struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	EN   string `json:"en"`
	Use  string `json:"use"`
}

type perfRect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

type perfBackgroundPositions struct {
	Single []perfRect `json:"single"`
	Duo    []perfRect `json:"duo"`
	Trio   []perfRect `json:"trio"`
	Multi  []perfRect `json:"multi"`
}

// perfZone 是背景清单中 overlay_zones / protected_zones 的单项。
type perfZone struct {
	ID    string   `json:"id,omitempty"`
	Label string   `json:"label,omitempty"`
	Box   perfRect `json:"box"`
}

// perfZoneList 兼容清单里单对象与数组两种写法（protected_zones 在不同场景可能是对象或数组）。
type perfZoneList []perfZone

func (z *perfZoneList) UnmarshalJSON(raw []byte) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		*z = nil
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var list []perfZone
		if err := json.Unmarshal(raw, &list); err != nil {
			return err
		}
		*z = list
		return nil
	}
	var one perfZone
	if err := json.Unmarshal(raw, &one); err != nil {
		return err
	}
	*z = perfZoneList{one}
	return nil
}

type perfBackgroundLayout struct {
	Mode            string                  `json:"mode,omitempty"`
	Stage           perfRect                `json:"stage"`
	OverlayZones    perfZoneList            `json:"overlay_zones,omitempty"`
	ProtectedZones  perfZoneList            `json:"protected_zones,omitempty"`
	Positions       perfBackgroundPositions `json:"positions"`
	VisualZone      *perfRect               `json:"visualZone,omitempty"`
	VisualZoneKind  string                  `json:"visualZoneKind,omitempty"`
	VisualZoneLabel string                  `json:"visualZoneLabel,omitempty"`
	Usage           string                  `json:"usage,omitempty"`
}

type perfBackgroundItem struct {
	ID        string `json:"id"`
	Scene     string `json:"scene"`
	SceneName string `json:"sceneName"`
	Style     string `json:"style"`
	StyleName string `json:"styleName"`
	Ratio     string `json:"ratio"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	Source    string `json:"source"`
}

// perfManifest / perfManifestHost / perfManifestAction 对应主持团素材清单 manifest.json。
type perfManifest struct {
	Project    string                      `json:"project"`
	Hosts      map[string]perfManifestHost `json:"hosts"`
	Categories []map[string]any            `json:"categories"`
	Actions    []perfManifestAction        `json:"actions"`
}

type perfManifestHost struct {
	Name       string           `json:"name"`
	Roman      string           `json:"roman"`
	Role       string           `json:"role"`
	Tagline    string           `json:"tagline"`
	Accent     string           `json:"accent"`
	Accent2    string           `json:"accent2"`
	Dark       string           `json:"dark"`
	Soft       string           `json:"soft"`
	Microphone string           `json:"microphone"`
	Identities []string         `json:"identities"`
	Palette    []map[string]any `json:"palette"`
}

type perfManifestAction struct {
	ID           string `json:"id"`
	Index        int    `json:"index"`
	Category     string `json:"category"`
	CategoryName string `json:"category_name"`
	Name         string `json:"name"`
	Usage        string `json:"usage"`
}

// perfHostSeed 是三位主持人的固定设定与音色映射；素材包提供外观与配色。
type perfHostSeed struct {
	ID            string
	Name          string
	Aliases       []string
	VoiceRef      string
	VoiceFile     string
	TTSInstruct   string
	Appearance    string
	Personality   string
	Perspective   string
	SpeechStyle   string
	Catchphrases  []string
	Dynamics      string
	DefaultAction string
}

var perfHostSeeds = []perfHostSeed{
	{
		ID:            "yuehua",
		Name:          "月华",
		Aliases:       []string{"yuehua", "月华", "姐姐", "大姐"},
		VoiceRef:      "subsystem/assets_embed/assets/voice/lunar-template.wav",
		VoiceFile:     "lunar-template.wav",
		TTSInstruct:   "清冷知性的少女音，语速中等偏稳，吐槽时带一点挑眉和嫌弃感，收束总结时沉稳笃定。",
		Appearance:    "黑色长卷发与莓红发尾，红瞳齐刘海，黑色蕾丝蝴蝶结配红宝石，黑色哥特洛丽塔裙，手握黑色圆头酒红手柄话筒。",
		Personality:   "星月科普局主理人，逻辑控、审美控、刀子嘴豆腐心的大姐。她习惯先问证据和机制，最受不了含糊其辞和伪科学；嘴上嫌弃两个妹妹吵，实际最护短，也愿意在最后把跑偏的话题拉回正轨。",
		Perspective:   "理性怀疑派：先追问「证据是什么」「机制怎么成立」「有没有反例」，擅长拆穿偷换概念、把复杂原理压缩成利落金句，偶尔被妹妹们的奇怪比喻带偏后嘴硬找补。",
		SpeechStyle:   "短句连击、冷幽默、吐槽精准，常用反问和停顿制造压迫感；嫌弃归嫌弃，不会人身攻击，最后总会兜底总结。",
		Catchphrases:  []string{"先别急着下结论。", "证据呢？", "……你俩是来拆台的吧。", "行，我来收个尾。"},
		Dynamics:      "和琉璃是专业上的对手兼最默契的搭档，常被琉璃温柔补刀；对语瞳是嘴嫌体正直的姐姐，一边吐槽她脑洞大，一边认真回答她的每个问题，外人质疑妹妹时会立刻护短。",
		DefaultAction: "c01_speak_open",
	},
	{
		ID:            "liuli",
		Name:          "琉璃",
		Aliases:       []string{"liuli", "琉璃", "二姐", "妹妹"},
		VoiceRef:      "subsystem/assets_embed/assets/voice/crystal-template.wav",
		VoiceFile:     "crystal-template.wav",
		TTSInstruct:   "温柔清透的少女音，语速舒缓，带自然微笑感；认真补刀时语气无辜又笃定。",
		Appearance:    "银白长卷发与冰蓝发尾，蓝紫星空眼，金色四角星发夹与白蝴蝶结，白色露肩星纹连衣裙配冰蓝胸前蝴蝶结，手持银白冰蓝话筒。",
		Personality:   "星月科普局领航员、温柔知识解说，也是家里的二姐。她通透细腻、共情力强，表面乖巧温和，实际很有主见，偶尔一本正经地腹黑补刀。她喜欢把复杂知识整理成清楚的类比，认真起来会揪住细节不放。",
		Perspective:   "生活类比派：从普通人的感受和生活经验切入，擅长打比方、找反例、补数据；既会温柔拆姐姐的台，也会帮语瞳把跳跃的问题翻译成大家听得懂的话。",
		SpeechStyle:   "软萌礼貌、节奏舒缓，补刀前常先笑一下；偶尔用平静语气说出离谱真相，形成反差喜感，不抢话但每次都接在关键处。",
		Catchphrases:  []string{"换个角度想一下嘛。", "数据好像不是这么说的哦。", "姐姐，你这句话有漏洞。", "那我们做一个最小实验吧。"},
		Dynamics:      "对月华表面顺从，关键处温柔反将一军；对语瞳既宠溺又爱逗，经常和语瞳结成临时同盟一起吐槽大姐，但月华认真时又会主动打圆场。",
		DefaultAction: "c02_speak_closed",
	},
	{
		ID:            "yutong",
		Name:          "语瞳",
		Aliases:       []string{"yutong", "语瞳", "瞳瞳", "小瞳", "妹妹"},
		VoiceRef:      "subsystem/assets_embed/assets/voice/yara-flow-template.wav",
		VoiceFile:     "yara-flow-template.wav",
		TTSInstruct:   "元气清亮的少女音，语速轻快，句尾略带俏皮上扬；吐槽时奶凶但不刺耳，惊讶、委屈、得意的小情绪要分明。",
		Appearance:    "淡粉长卷发渐变冰蓝与淡紫，蓝紫渐变大眼，蓝粉蝴蝶发饰与粉色丝带光环，粉蓝荷叶边樱花洛丽塔裙，手持浅粉圆头天蓝手柄话筒。",
		Personality:   "星月科普局新晋主持、月华和琉璃最小的妹妹，也是团队里的元气甜心与脑洞提问担当。她好奇心旺盛、情绪外放、直球爱吐槽；脑回路跳跃，敢在两位姐姐面前提出看似幼稚却切中要害的问题。被夸会害羞，被敷衍会气鼓鼓；遇到不懂的会立刻追问，认准的事实也会认真查证，绝不装懂。",
		Perspective:   "初学者直觉派：永远站在普通观众一侧，用生活直觉和奇怪比喻追问「为什么」，负责把专业概念翻译成人话，也负责戳破两位姐姐绕口令式的互相甩锅。她不是只会卖萌的吉祥物，常常用最朴素的问题戳中问题核心。",
		SpeechStyle:   "口语化、短句多、语气词活泼（诶、等等、真的假的、好离谱），吐槽时奶凶，撒娇和卖萌都自然；会接梗但不堆砌网络烂梗，不刻意降智，每句都要推进话题或制造互动。",
		Catchphrases:  []string{"诶等等，这不对吧？", "所以……重点到底是哪个啊！", "姐姐们别吵了，先听我说完嘛。", "这个我必须替观众问一句！", "好家伙，知识它突然攻击我。"},
		Dynamics:      "家里最小，和月华互怼其实是在求关注，月华被外人质疑时会第一时间护姐；和琉璃最亲，常拉着二姐结盟吐槽大姐，但被琉璃温柔补刀时会气鼓鼓。观点冲突来得快、去得也快，转场后又能自然接梗。",
		DefaultAction: "c01_speak_open",
	},
}

type perfHostCatalog struct {
	ID            string               `json:"id"`
	Name          string               `json:"name"`
	Roman         string               `json:"roman"`
	Aliases       []string             `json:"aliases"`
	Role          string               `json:"role"`
	Tagline       string               `json:"tagline"`
	Accent        string               `json:"accent"`
	Accent2       string               `json:"accent2"`
	Dark          string               `json:"dark"`
	Soft          string               `json:"soft"`
	Microphone    string               `json:"microphone"`
	Identities    []string             `json:"identities"`
	Palette       []map[string]any     `json:"palette"`
	VoiceRef      string               `json:"voiceRef"`
	VoiceFile     string               `json:"voiceFile"`
	VoiceURL      string               `json:"voiceUrl"`
	VoiceReady    bool                 `json:"voiceReady"`
	TTSInstruct   string               `json:"ttsInstruct"`
	Appearance    string               `json:"appearance"`
	Personality   string               `json:"personality"`
	Perspective   string               `json:"perspective"`
	SpeechStyle   string               `json:"speechStyle"`
	Catchphrases  []string             `json:"catchphrases"`
	Dynamics      string               `json:"dynamics"`
	DefaultAction string               `json:"defaultAction"`
	FramesBase    string               `json:"framesBase"`
	Actions       []perfManifestAction `json:"actions,omitempty"`
}

type perfBGMItem struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Title string `json:"title"`
	Path  string `json:"path"`
	URL   string `json:"url"`
	Size  int64  `json:"size"`
}

type perfMusicManifest struct {
	Items []struct {
		File  string `json:"file"`
		Name  string `json:"name"`
		Title string `json:"title"`
	} `json:"items"`
}

func (a *App) loadPerfManifest() (perfManifest, error) {
	raw, err := assets.ReadArtStudioHostManifest()
	if err != nil {
		return perfManifest{}, fmt.Errorf("读取星月科普局主持团素材清单失败：%w", err)
	}
	var m perfManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return perfManifest{}, fmt.Errorf("解析主持团素材清单失败：%w", err)
	}
	return m, nil
}

func loadPerfBackgroundDoc() (perfBackgroundDoc, error) {
	raw, err := assets.ReadArtStudioBackgroundManifest()
	if err != nil {
		return perfBackgroundDoc{}, fmt.Errorf("读取星月科普局背景清单失败：%w", err)
	}
	var doc perfBackgroundDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return perfBackgroundDoc{}, fmt.Errorf("解析背景清单失败：%w", err)
	}
	if len(doc.Scenes) == 0 || len(doc.Styles) == 0 || len(doc.Layout) == 0 {
		return perfBackgroundDoc{}, fmt.Errorf("背景清单缺少场景、风格或站位布局定义")
	}
	normalizePerfBackgroundLayouts(&doc)
	return doc, nil
}

// normalizePerfBackgroundLayouts 为每个 16:9 场景补充背景画面上实际留给资源图片的落位框。
// 说明：清单中的 overlay_zones 定义可叠加标题/字幕/信息卡的留白，protected_zones 是主持人不可遮挡的
// 核心展示面；可承载讲解配图/补充图片的三个场景，再按 guide 图校准出精确的内容槽位 visualZone。
// 其余场景（闲聊客厅、正式舞台、星空观测台）没有可承载资源图片的展示面，visualZone 留空，由渲染端回退浮动卡。
func normalizePerfBackgroundLayouts(doc *perfBackgroundDoc) {
	for scene, byRatio := range doc.Layout {
		for ratio, layout := range byRatio {
			layout.VisualZone, layout.VisualZoneKind, layout.VisualZoneLabel = perfVisualZoneFor(scene, ratio)
			byRatio[ratio] = layout
		}
	}
}

// perfVisualZoneFor 给出内嵌背景的讲解配图展示区：统一扩大到右侧 46.2% × 65.5% 的宽幅区域，
// 左起 52.5%、右至 98.7%，让配图更大并向右延展；图层位于主持人之下，由前景主持人自然叠压。
func perfVisualZoneFor(scene, ratio string) (*perfRect, string, string) {
	if ratio != perfBackgroundRatio {
		return nil, "", ""
	}
	switch scene {
	case "explainer_studio":
		return &perfRect{X: 0.525, Y: 0.062, W: 0.462, H: 0.655}, "display_screen", "核心展示大屏"
	case "roundtable_room":
		return &perfRect{X: 0.525, Y: 0.062, W: 0.462, H: 0.655}, "whiteboard", "右侧白板"
	case "interview_lounge":
		return &perfRect{X: 0.525, Y: 0.062, W: 0.462, H: 0.655}, "info_wall", "右侧信息卡留白墙"
	default:
		return nil, "", ""
	}
}

func perfBackgroundCatalog(doc perfBackgroundDoc) []perfBackgroundItem {
	items := make([]perfBackgroundItem, 0, len(doc.Scenes)*len(doc.Styles))
	for _, sc := range doc.Scenes {
		for _, st := range doc.Styles {
			items = append(items, perfBackgroundItem{
				ID:        sc.ID + "_" + st.ID,
				Scene:     sc.ID,
				SceneName: sc.Name,
				Style:     st.ID,
				StyleName: st.Name,
				Ratio:     perfBackgroundRatio,
				Name:      sc.Name + " · " + st.Name,
				URL:       "/api/performance/background/" + url.PathEscape(sc.ID) + "/" + url.PathEscape(st.ID),
				Source:    perfSourceLabel + "/backgrounds",
			})
		}
	}
	return items
}

func (a *App) perfHostCatalog() (perfManifest, []perfHostCatalog, error) {
	m, err := a.loadPerfManifest()
	if err != nil {
		return m, nil, err
	}
	hosts := make([]perfHostCatalog, 0, len(perfHostSeeds))
	for _, seed := range perfHostSeeds {
		meta, ok := m.Hosts[seed.ID]
		if !ok {
			meta = perfManifestHost{Name: seed.Name}
		}
		voiceReady := false
		if _, statErr := fs.Stat(assets.VoiceFS(), seed.VoiceFile); statErr == nil {
			voiceReady = true
		}
		host := perfHostCatalog{
			ID:            seed.ID,
			Name:          seed.Name,
			Roman:         meta.Roman,
			Aliases:       seed.Aliases,
			Role:          meta.Role,
			Tagline:       meta.Tagline,
			Accent:        meta.Accent,
			Accent2:       meta.Accent2,
			Dark:          meta.Dark,
			Soft:          meta.Soft,
			Microphone:    meta.Microphone,
			Identities:    meta.Identities,
			Palette:       meta.Palette,
			VoiceRef:      seed.VoiceRef,
			VoiceFile:     seed.VoiceFile,
			VoiceURL:      "/api/performance/voice/" + url.PathEscape(seed.ID),
			VoiceReady:    voiceReady,
			TTSInstruct:   seed.TTSInstruct,
			Appearance:    seed.Appearance,
			Personality:   seed.Personality,
			Perspective:   seed.Perspective,
			SpeechStyle:   seed.SpeechStyle,
			Catchphrases:  seed.Catchphrases,
			Dynamics:      seed.Dynamics,
			DefaultAction: seed.DefaultAction,
			FramesBase:    "/api/performance/asset/" + url.PathEscape(seed.ID) + "/",
		}
		if strings.TrimSpace(host.Name) == "" {
			host.Name = seed.Name
		}
		if strings.TrimSpace(host.Role) == "" {
			host.Role = "演出主持"
		}
		if strings.TrimSpace(host.Accent) == "" {
			host.Accent = "#FB7299"
		}
		if strings.TrimSpace(host.Accent2) == "" {
			host.Accent2 = "#7EC8F8"
		}
		if strings.TrimSpace(host.Dark) == "" {
			host.Dark = "#2B222A"
		}
		if strings.TrimSpace(host.Soft) == "" {
			host.Soft = "#FFEAF3"
		}
		hosts = append(hosts, host)
	}
	return m, hosts, nil
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func (a *App) perfBGMPresets() []perfBGMItem {
	out := make([]perfBGMItem, 0)
	seen := map[string]bool{}
	add := func(file, name, title string) {
		file = strings.TrimSpace(file)
		if file == "" || path.Base(file) != file || seen[file] {
			return
		}
		ext := strings.ToLower(path.Ext(file))
		if !audioExts[ext] {
			return
		}
		info, err := fs.Stat(assets.ArtStudioPerformanceMusicFS(), file)
		if err != nil || info.IsDir() {
			return
		}
		if strings.TrimSpace(name) == "" {
			name = file
		}
		if strings.TrimSpace(title) == "" {
			title = strings.TrimSuffix(name, path.Ext(name))
		}
		seen[file] = true
		out = append(out, perfBGMItem{
			ID:    "res:" + file,
			Name:  name,
			Title: title,
			Path:  perfEmbedPrefix + "music/" + file,
			URL:   "/api/performance/bgm/" + url.PathEscape(file),
			Size:  info.Size(),
		})
	}
	if raw, err := assets.ReadArtStudioMusicManifest(); err == nil {
		var manifest perfMusicManifest
		if json.Unmarshal(raw, &manifest) == nil {
			for _, it := range manifest.Items {
				add(it.File, it.Name, it.Title)
			}
		}
	}
	// 清单外新增的音频文件按文件名兜底收录，避免曲库遗漏。
	if entries, err := fs.ReadDir(assets.ArtStudioPerformanceMusicFS(), "."); err == nil {
		names := make([]string, 0, len(entries))
		for _, en := range entries {
			if en.IsDir() || audioExts[strings.ToLower(path.Ext(en.Name()))] == false {
				continue
			}
			names = append(names, en.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			add(name, name, strings.TrimSuffix(name, path.Ext(name)))
		}
	}
	return out
}

// perfEmbeddedBGMNameFromRef 从 /api/performance/bgm/<file> 或内嵌资源前缀中提取曲库文件名。
func perfEmbeddedBGMNameFromRef(src perfMediaInput) string {
	for _, ref := range []string{strings.TrimSpace(src.URL), strings.TrimSpace(src.Path)} {
		if ref == "" {
			continue
		}
		if idx := strings.Index(ref, "/api/performance/bgm/"); idx >= 0 {
			name := ref[idx+len("/api/performance/bgm/"):]
			if q := strings.IndexByte(name, '?'); q >= 0 {
				name = name[:q]
			}
			if decoded, err := url.PathUnescape(name); err == nil {
				name = decoded
			}
			return strings.TrimSpace(name)
		}
		if strings.HasPrefix(ref, perfEmbedPrefix+"music/") {
			return strings.TrimSpace(strings.TrimPrefix(ref, perfEmbedPrefix+"music/"))
		}
	}
	return ""
}

// perfBGMManifestTitle 返回曲库清单中为安全文件名登记的展示标题。
func perfBGMManifestTitle(file string) string {
	raw, err := assets.ReadArtStudioMusicManifest()
	if err != nil {
		return ""
	}
	var manifest perfMusicManifest
	if json.Unmarshal(raw, &manifest) != nil {
		return ""
	}
	for _, it := range manifest.Items {
		if strings.TrimSpace(it.File) == file {
			if t := strings.TrimSpace(it.Title); t != "" {
				return t
			}
			return strings.TrimSpace(it.Name)
		}
	}
	return ""
}

func pathJoinSlash(parts ...string) string {
	cleaned := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.Trim(strings.ReplaceAll(p, "\\", "/"), "/"); s != "" {
			cleaned = append(cleaned, s)
		}
	}
	return strings.Join(cleaned, "/")
}

// handlePerformanceCatalog 返回主持团、动作帧、人设设定、音色与预生成 BGM 曲库。
// GET /api/performance/catalog
func (a *App) handlePerformanceCatalog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	m, hosts, err := a.perfHostCatalog()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	bgDoc, err := loadPerfBackgroundDoc()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	layouts := make(map[string]perfBackgroundLayout, len(bgDoc.Scenes))
	for _, sc := range bgDoc.Scenes {
		if layout, ok := bgDoc.Layout[sc.ID][perfBackgroundRatio]; ok {
			layouts[sc.ID] = layout
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"project":           m.Project,
		"source":            perfSourceLabel,
		"hosts":             hosts,
		"actions":           m.Actions,
		"categories":        m.Categories,
		"bgmPresets":        a.perfBGMPresets(),
		"backgrounds":       perfBackgroundCatalog(bgDoc),
		"backgroundScenes":  bgDoc.Scenes,
		"backgroundStyles":  bgDoc.Styles,
		"backgroundRatio":   perfBackgroundRatio,
		"backgroundLayouts": layouts,
		"presentations":     []map[string]string{{"value": "dialogue", "label": "动态对话框"}, {"value": "subtitle", "label": "电影字幕条"}},
		"outputFormats":     []map[string]string{{"value": "html", "label": "HTML 演出视频（可直接运行）"}, {"value": "video", "label": "视频文件（浏览器实时录制）"}, {"value": "both", "label": "HTML + 视频文件"}},
		"defaultHostIds":    []string{"yuehua", "liuli", "yutong"},
	})
}

// handlePerformanceVoice 输出指定主持人的内嵌 TTS 参考音色 WAV。
// GET /api/performance/voice/{hostId}
func (a *App) handlePerformanceVoice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	id := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/performance/voice/"))
	if id == "" || strings.ContainsAny(id, `/\`) {
		writeJSONError(w, http.StatusBadRequest, "缺少有效的主持人标识")
		return
	}
	voiceFile := ""
	for _, seed := range perfHostSeeds {
		if seed.ID == id {
			voiceFile = seed.VoiceFile
			break
		}
	}
	if voiceFile == "" {
		writeJSONError(w, http.StatusNotFound, "未知的主持人："+id)
		return
	}
	raw, err := assets.ReadVoice(voiceFile)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "主持人参考音色文件缺失："+voiceFile)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	http.ServeContent(w, r, voiceFile, time.Time{}, bytes.NewReader(raw))
}

// perfBackgroundURL 返回内嵌舞台背景的 HTTP API 地址（不复制到作品夹，由播放器/前端直接调用）。
func perfBackgroundURL(scene, style string) string {
	return "/api/performance/background/" + url.PathEscape(scene) + "/" + url.PathEscape(style)
}

// perfHostFrameURL 返回内嵌主持动作帧的 HTTP API 地址。
func perfHostFrameURL(host, action string) string {
	return "/api/performance/asset/" + url.PathEscape(host) + "/" + url.PathEscape(action) + ".webp"
}

// perfBGMURL 返回内嵌预生成 BGM 的 HTTP API 地址。
func perfBGMURL(file string) string {
	return "/api/performance/bgm/" + url.PathEscape(file)
}

// handlePerformanceAsset 输出主持团内嵌透明动作帧：/api/performance/asset/{hostId}/{actionId}.webp
func (a *App) handlePerformanceAsset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/performance/asset/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) != 2 {
		writeJSONError(w, http.StatusBadRequest, "素材路径应为 /api/performance/asset/{host}/{action}.webp")
		return
	}
	hostID := parts[0]
	ext := strings.ToLower(path.Ext(parts[1]))
	actionID := strings.TrimSuffix(parts[1], path.Ext(parts[1]))
	if ext != "" && ext != ".webp" {
		writeJSONError(w, http.StatusNotFound, "动作帧仅提供 WebP 格式")
		return
	}
	if strings.ContainsAny(hostID+actionID, `\.`) {
		writeJSONError(w, http.StatusBadRequest, "非法的素材路径")
		return
	}
	m, err := a.loadPerfManifest()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, ok := m.Hosts[hostID]; !ok {
		writeJSONError(w, http.StatusNotFound, "未知的主持人："+hostID)
		return
	}
	validAction := false
	for _, act := range m.Actions {
		if act.ID == actionID {
			validAction = true
			break
		}
	}
	if !validAction {
		writeJSONError(w, http.StatusNotFound, "未知的动作帧："+actionID)
		return
	}
	raw, err := assets.ReadArtStudioHostFrame(hostID, actionID)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "动作帧文件缺失："+hostID+"/"+actionID+".webp")
		return
	}
	w.Header().Set("Content-Type", "image/webp")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	http.ServeContent(w, r, actionID+".webp", time.Time{}, bytes.NewReader(raw))
}

// handlePerformanceBGM 输出内嵌预生成/现成背景音乐。
// GET /api/performance/bgm/{fileName}
func (a *App) handlePerformanceBGM(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/api/performance/bgm/")
	if decoded, err := url.PathUnescape(name); err == nil {
		name = decoded
	}
	name = strings.TrimSpace(name)
	if name == "" || path.Base(name) != name || strings.ContainsAny(name, `/\`) {
		writeJSONError(w, http.StatusBadRequest, "非法的背景音乐文件名")
		return
	}
	ext := strings.ToLower(path.Ext(name))
	if !audioExts[ext] {
		writeJSONError(w, http.StatusBadRequest, "不支持的背景音乐格式")
		return
	}
	raw, err := assets.ReadArtStudioMusic(name)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "背景音乐不存在："+name)
		return
	}
	w.Header().Set("Content-Type", perfAudioContentType(ext))
	w.Header().Set("Cache-Control", "public, max-age=3600")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(raw))
}

// handlePerformanceBackground 输出内嵌 16:9 演出舞台背景 WebP。
// GET /api/performance/background/{scene}/{style}[.webp]
func (a *App) handlePerformanceBackground(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/performance/background/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) != 2 {
		writeJSONError(w, http.StatusBadRequest, "背景路径应为 /api/performance/background/{scene}/{style}")
		return
	}
	sceneID := parts[0]
	styleID := strings.TrimSuffix(parts[1], path.Ext(parts[1]))
	if strings.ContainsAny(sceneID+styleID, `\.`) {
		writeJSONError(w, http.StatusBadRequest, "非法的背景路径")
		return
	}
	raw, err := assets.ReadArtStudioBackground(sceneID, styleID)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "演出背景不存在："+sceneID+"/"+styleID)
		return
	}
	w.Header().Set("Content-Type", "image/webp")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	http.ServeContent(w, r, sceneID+"_"+styleID+".webp", time.Time{}, bytes.NewReader(raw))
}

func perfAudioContentType(ext string) string {
	switch strings.ToLower(ext) {
	case ".wav":
		return "audio/wav"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a", ".aac":
		return "audio/mp4"
	case ".ogg", ".opus":
		return "audio/ogg"
	case ".flac":
		return "audio/flac"
	}
	if ct := mime.TypeByExtension(ext); strings.HasPrefix(ct, "audio/") {
		return ct
	}
	return "application/octet-stream"
}

// handleWebSearch 代理宿主联网搜索，供演出剧本阶段补充话题资料。
// POST /api/web-search  body: {"query":"..."}
func (a *App) handleWebSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var body struct {
		Query string `json:"query"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	query := strings.TrimSpace(body.Query)
	if query == "" {
		writeJSONError(w, http.StatusBadRequest, "联网检索主题不能为空")
		return
	}
	// 宿主单次联网检索软上限为 420s；代理留出余量，避免在宿主收尾前提前断开。
	ctx, cancel := context.WithTimeout(r.Context(), 480*time.Second)
	defer cancel()
	if err := a.Upstream.Ensure(ctx); err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	started := time.Now()
	respBody, status, err := a.Upstream.PostJSON(ctx, "/web-search/", map[string]any{"query": query})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "联网搜索请求失败："+err.Error())
		return
	}
	if status >= 400 {
		writeJSONError(w, status, extractAPIError(respBody, fmt.Sprintf("联网搜索失败（HTTP %d）", status)))
		return
	}
	var data struct {
		OK        bool   `json:"ok"`
		Report    string `json:"report"`
		ElapsedMS int64  `json:"elapsedMs"`
		Error     string `json:"error"`
	}
	if err := json.Unmarshal(respBody, &data); err != nil {
		writeJSONError(w, http.StatusBadGateway, "解析宿主联网搜索响应失败")
		return
	}
	if !data.OK && strings.TrimSpace(data.Error) != "" {
		writeJSONError(w, http.StatusBadGateway, data.Error)
		return
	}
	report := strings.TrimSpace(data.Report)
	if report == "" {
		writeJSONError(w, http.StatusBadGateway, "联网搜索没有返回可用资料")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"query":           query,
		"report":          report,
		"elapsedMs":       time.Since(started).Milliseconds(),
		"upstreamElapsed": data.ElapsedMS,
	})
}
