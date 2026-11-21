package websearch

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/browser"
	cdpinput "github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// AgentElement 页面可交互元素快照（供 LLM 按序号操作）
// Ref 即快照里的序号，模型用它操作；X/Y/W/H 是元素中心坐标/尺寸，用于坐标点击兜底和可视化；
// Sel 是元素在快照时生成的一段稳定定位表达式，后续点击/输入用它精确定位，
// 避免页面 DOM 变动（懒加载、弹层、重渲染）导致序号漂移、点错元素。
type AgentElement struct {
	Ref         int    `json:"ref"`
	Tag         string `json:"tag"`
	Text        string `json:"text"`
	Href        string `json:"href,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	Value       string `json:"value,omitempty"`
	X           int    `json:"x"`
	Y           int    `json:"y"`
	W           int    `json:"w"`
	H           int    `json:"h"`
	Sel         string `json:"sel,omitempty"`
}

// AgentPage 浏览器 Agent 页面原语：复用常驻浏览器新开标签页，提供细粒度操作
type AgentPage struct {
	ctx      context.Context
	cancel   context.CancelFunc
	debugLog func(format string, args ...any)

	lifeBrowser bool // 是否接入的是右面板真浏览器（关闭时需通知宿主交还）

	mu       sync.Mutex
	elements []AgentElement // 最近一次快照（供点击/输入按序号定位）
}

// NewAgentPage 在浏览器内新开一个标签页作为 Agent 页面。
// 双面板模式（webui 已把右面板真浏览器 CDP 端口注册进来）下，优先连接"用户能看到的
// 右面板真浏览器"（用其已存在的 target 直接驱动），不再另起独立常驻 Chrome；
// 非双面板或连接失败时，回退到常驻浏览器的新标签页（原逻辑）。
func (s *System) NewAgentPage() (*AgentPage, error) {
	if s == nil {
		return nil, fmt.Errorf("搜索子系统不可用")
	}

	// 优先走"右面板真浏览器"
	if port := agentLifeBrowserCDP(); port > 0 {
		if targetID, err := attachLifeBrowser(port); err == nil && targetID != "" {
			allocCtx, allocCancel := chromedp.NewRemoteAllocator(context.Background(),
				fmt.Sprintf("http://127.0.0.1:%d", port))
			pageCtx, pageCancel := chromedp.NewContext(allocCtx, chromedp.WithTargetID(target.ID(targetID)))
			// 预热：确保与目标页面的连接就绪
			if err := chromedp.Run(pageCtx, chromedp.ActionFunc(func(ctx context.Context) error {
				return nil
			})); err == nil {
				p := &AgentPage{
					ctx:         pageCtx,
					cancel:      func() { pageCancel(); allocCancel() },
					debugLog:    s.DebugLog,
					lifeBrowser: true,
				}
				p.logf("已连接右面板真浏览器（CDP 端口 %d, target %s）", port, targetID)
				return p, nil
			}
			allocCancel()
			releaseLifeBrowser() // 预热失败：交还宿主，别让它一直保持唤醒
		}
		s.DebugLog("[浏览器Agent] 连接右面板真浏览器失败，回退常驻浏览器")
	}

	s.EnsureBrowser()
	s.browserMu.Lock()
	cr, ok := s.browserRenderer.(*ChromeRenderer)
	s.browserMu.Unlock()
	if !ok || cr == nil {
		return nil, fmt.Errorf("浏览器不可用（未找到 Chromium 浏览器）")
	}

	pageCtx, pageCancel := chromedp.NewContext(cr.browserCtx)

	// 预热：先用主上下文执行一次 Run 创建标签页目标，
	// 避免后续操作（Navigate 等）使用临时超时上下文时，
	// 目标的事件循环绑定到超时上下文上，导致超时后事件循环退出。
	// 参见 chromedp.attachTarget → go c.Target.run(ctx)。
	if err := chromedp.Run(pageCtx, chromedp.ActionFunc(func(ctx context.Context) error {
		return nil
	})); err != nil {
		pageCancel()
		return nil, fmt.Errorf("浏览器标签页创建失败: %w", err)
	}

	return &AgentPage{
		ctx:      pageCtx,
		cancel:   pageCancel,
		debugLog: s.DebugLog,
	}, nil
}

func (p *AgentPage) logf(format string, args ...any) {
	if p.debugLog != nil {
		p.debugLog("[浏览器Agent] "+format, args...)
	}
}

// navigateCommon 导航前的公共动作：禁止下载 + 反检测脚本
func (p *AgentPage) navigateCommon() []chromedp.Action {
	return []chromedp.Action{
		chromedp.ActionFunc(func(ctx context.Context) error {
			return browser.SetDownloadBehavior(browser.SetDownloadBehaviorBehaviorDeny).Do(ctx)
		}),
		chromedp.ActionFunc(func(ctx context.Context) error {
			_, err := page.AddScriptToEvaluateOnNewDocument(`
				Object.defineProperty(navigator, 'webdriver', {get: () => undefined});
				Object.defineProperty(navigator, 'plugins', {get: () => [1,2,3,4,5]});
				Object.defineProperty(navigator, 'languages', {get: () => ['zh-CN', 'zh']});
				window.chrome = {runtime: {}};
			`).Do(ctx)
			return err
		}),
	}
}

// Navigate 导航到指定网址
func (p *AgentPage) Navigate(url string) error {
	if p == nil || p.ctx == nil {
		return fmt.Errorf("AgentPage 未初始化")
	}
	actions := p.navigateCommon()
	actions = append(actions,
		chromedp.Navigate(url),
		chromedp.WaitReady("body"),
	)
	ctx, cancel := context.WithTimeout(p.ctx, 30*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, actions...); err != nil {
		p.logf("导航失败 url=%s err=%v", url, err)
		return err
	}
	p.logf("已导航 url=%s", url)
	return nil
}

// URL 返回当前页面地址
func (p *AgentPage) URL() string {
	var u string
	if err := chromedp.Run(p.ctx, chromedp.Location(&u)); err != nil {
		return ""
	}
	return u
}

// Title 返回当前页面标题
func (p *AgentPage) Title() string {
	var t string
	if err := chromedp.Run(p.ctx, chromedp.Title(&t)); err != nil {
		return ""
	}
	return t
}

// agentSelJS 为一个可交互元素生成稳定定位表达式（返回 CSS selector 字符串）
// 优先 id/name，兜底用「标签 + 同级顺序」路径，页面 DOM 变动时仍能精确定位
const agentSelJS = `(function(el) {
	if (el.id) return '#' + CSS.escape(el.id);
	var named = el.getAttribute('name');
	if (named) return el.tagName.toLowerCase() + '[name="' + CSS.escape(named) + '"]';
	var parts = [];
	var node = el;
	while (node && node.nodeType === 1 && node !== document.body && node !== document.documentElement) {
		var idx = 1;
		var sib = node.previousSibling;
		while (sib) {
			if (sib.nodeType === 1 && sib.tagName === node.tagName) idx++;
			sib = sib.previousSibling;
		}
		parts.unshift(node.tagName.toLowerCase() + ':nth-of-type(' + idx + ')');
		node = node.parentElement;
	}
	return parts.join(' > ');
})`

// agentCollectJS 收集页面可交互元素（确定性顺序、祖先优先、隐藏跳过、嵌套去重），
// 并给每个元素生成稳定的 Sel 定位表达式，供点击/输入按序号精确找元素
// 除了原生交互标签，还识别带 cursor:pointer 样式的 div/span——
// 真实网页里大量可点元素（图标按钮、卡片等）其实是普通 div/span 用 JS/样式做成的，
// 只按标签判断会漏掉大半，漏了就只能退化成截图识图，慢且占次数。
const agentCollectJS = `(function() {
	function vis(el) {
		var r = el.getBoundingClientRect();
		if (r.width < 4 || r.height < 4 || el.hidden) return false;
		var st = window.getComputedStyle(el);
		return st.display !== 'none' && st.visibility !== 'hidden';
	}
	var cand = [];
	function add(list) { for (var i = 0; i < list.length; i++) cand.push(list[i]); }
	// 基础：原生交互标签 + 常用 ARIA 角色（含各状态开关、搜索框、滑块、下拉选项等）
	add(document.querySelectorAll('a, button, input, textarea, select, summary, label, [contenteditable="true"], [onclick],' +
		'[role="button"],[role="link"],[role="tab"],[role="menuitem"],[role="checkbox"],[role="radio"],[role="switch"],' +
		'[role="searchbox"],[role="combobox"],[role="option"],[role="slider"]'));
	// 补充：cursor:pointer 的 div/span（样式/Js 做成的按钮），要求带文本或标题、尺寸合理，避免把整段布局误当按钮
	var extras = document.querySelectorAll('div, span');
	for (var k = 0; k < extras.length && k < 8000; k++) {
		var el = extras[k];
		var r = el.getBoundingClientRect();
		if (r.width < 4 || r.height < 4 || r.width > 600 || r.height > 150) continue;
		if (!(el.innerText || el.getAttribute('aria-label') || el.getAttribute('title'))) continue;
		var st = window.getComputedStyle(el);
		if (st.cursor !== 'pointer' || st.display === 'none' || st.visibility === 'hidden') continue;
		cand.push(el);
	}
	// 可见性过滤 + 去重
	var visible = [];
	var seen = new Set();
	for (var i = 0; i < cand.length; i++) {
		var e = cand[i];
		if (seen.has(e)) continue;
		seen.add(e);
		if (vis(e)) visible.push(e);
	}
	// 嵌套去重：只保留最外层可交互节点，避免父子标签重复上报
	var top = [];
	var inTop = new Set();
	for (var j = 0; j < visible.length; j++) {
		var n = visible[j];
		var pa = n.parentElement;
		var nested = false;
		while (pa) {
			if (inTop.has(pa)) { nested = true; break; }
			pa = pa.parentElement;
		}
		if (nested) continue;
		inTop.add(n);
		top.push(n);
	}
	return top;
})()`

// Snapshot 提取页面可交互元素快照 + 可见文本摘要
func (p *AgentPage) Snapshot(maxLen int) ([]AgentElement, string, error) {
	if p == nil || p.ctx == nil {
		return nil, "", fmt.Errorf("AgentPage 未初始化")
	}
	js := `(function() {
		var nodes = ` + agentCollectJS + `;
		var selFn = ` + agentSelJS + `;
		var out = [];
		for (var i = 0; i < nodes.length; i++) {
			var el = nodes[i];
			var r = el.getBoundingClientRect();
			var tag = el.tagName.toLowerCase();
			var text = (el.innerText || el.value || el.getAttribute('aria-label') || el.getAttribute('placeholder') || el.getAttribute('title') || '').replace(/\s+/g, ' ').trim().slice(0, 80);
			var href = el.href || '';
			if (!text && !href) text = tag;
			out.push({
				tag: tag,
				text: text,
				href: href,
				placeholder: el.getAttribute('placeholder') || '',
				value: (el.value || '').slice(0, 80),
				x: Math.round(r.x + r.width / 2),
				y: Math.round(r.y + r.height / 2),
				w: Math.round(r.width),
				h: Math.round(r.height),
				sel: selFn(el)
			});
		}
		return out;
	})()`
	var elements []AgentElement
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.Evaluate(js, &elements)); err != nil {
		p.logf("快照失败 err=%v", err)
		return nil, "", err
	}
	for i := range elements {
		elements[i].Ref = i
	}

	var text string
	_ = chromedp.Run(p.ctx, chromedp.Evaluate(`document.body.innerText`, &text))
	text = strings.TrimSpace(text)
	if maxLen > 0 && len([]rune(text)) > maxLen {
		text = string([]rune(text)[:maxLen]) + "\n…（已截断）"
	}

	p.mu.Lock()
	p.elements = elements
	p.mu.Unlock()
	p.logf("快照完成 元素数=%d 文本长度=%d", len(elements), len([]rune(text)))
	return elements, text, nil
}

// findElementByRef 按快照序号定位元素并滚动到视野中央，返回中心坐标。
// 关键修复：直接复用快照时缓存的元素定位表达式 Sel（ref→selector 一一对应），
// 而不是重新收集再按下标取——那样页面 DOM 一变（懒加载/弹层/重渲染）序号就漂移、点错元素。
func (p *AgentPage) findElementByRef(ref int) (x, y int, err error) {
	// 先确认序号存在于缓存快照
	p.mu.Lock()
	if ref < 0 || ref >= len(p.elements) {
		p.mu.Unlock()
		return 0, 0, fmt.Errorf("元素序号 %d 超出当前快照范围（共 %d 个），页面可能已变化，请重新快照", ref, len(p.elements))
	}
	sel := p.elements[ref].Sel
	p.mu.Unlock()
	if sel == "" {
		return 0, 0, fmt.Errorf("元素序号 %d 没有可用的定位信息，请重新快照", ref)
	}

	selJSON, _ := json.Marshal(sel)
	js := fmt.Sprintf(`(function() {
		var el = document.querySelector(%s);
		if (!el) return {ok:false, err:'element not found'};
		var vw = document.documentElement.clientWidth || window.innerWidth;
		var vh = document.documentElement.clientHeight || window.innerHeight;
		var center = function(rect) {
			return {x: Math.round(rect.left + rect.width/2), y: Math.round(rect.top + rect.height/2)};
		};
		// 关键：元素太小（隐藏/未渲染）或中心不在视口内时，先滚到视野中央再取坐标。
		// 否则坐标可能在屏幕外，MouseClickXY 点出去会被浏览器忽略，造成"点了没反应"。
		var r, c;
		for (var tries = 0; tries < 3; tries++) {
			r = el.getBoundingClientRect();
			c = center(r);
			var insideX = c.x > 0 && c.x < vw;
			var insideY = c.y > 0 && c.y < vh;
			if (r.width >= 4 && r.height >= 4 && insideX && insideY) break;
			el.scrollIntoView({block:'center', inline:'center'});
		}
		r = el.getBoundingClientRect();
		c = center(r);
		if (r.width < 4 || r.height < 4) return {ok:false, err:'element hidden'};
		// 滚了多次仍没进来：把坐标钳制到视口内，至少不会点在屏幕外被忽略
		c.x = Math.max(1, Math.min(c.x, vw-1));
		c.y = Math.max(1, Math.min(c.y, vh-1));
		// 可操作性校验（browser-use 点击前必查）：点击点的最上层元素必须是目标或它的子元素。
		// 否则说明目标被弹窗/遮罩/悬浮层盖住，硬点会点到遮挡层上、看起来"点了没反应"。
		var topEl = document.elementFromPoint(c.x, c.y);
		if (!topEl || (topEl !== el && !el.contains(topEl))) {
			return {ok:false, err:'covered'};
		}
		return {ok:true, x:c.x, y:c.y};
	})()`, selJSON)
	var raw struct {
		OK  bool   `json:"ok"`
		Err string `json:"err"`
		X   int    `json:"x"`
		Y   int    `json:"y"`
	}
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.Evaluate(js, &raw)); err != nil {
		return 0, 0, err
	}
	if !raw.OK {
		if raw.Err == "element not found" {
			return 0, 0, fmt.Errorf("元素序号 %d 对应的页面元素已不存在，请重新快照", ref)
		}
		if raw.Err == "covered" {
			return 0, 0, fmt.Errorf("元素序号 %d 被其他内容遮挡（弹窗/遮罩/悬浮层），点击会落到遮挡层上无效。请先处理掉遮挡层（按 escape 关闭弹窗、点击遮罩外、或 wait 等遮罩消失）再操作", ref)
		}
		return 0, 0, fmt.Errorf("元素序号 %d 不存在，请重新快照", ref)
	}
	return raw.X, raw.Y, nil
}

// Click 按序号点击元素（真实鼠标事件，比 JS click 更可靠）
func (p *AgentPage) Click(ref int) error {
	x, y, err := p.findElementByRef(ref)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.MouseClickXY(float64(x), float64(y))); err != nil {
		p.logf("点击失败 ref=%d err=%v", ref, err)
		return err
	}
	p.logf("已点击元素 ref=%d", ref)
	return nil
}

// ClickXY 按像素坐标点击（DOM 识别不到时兜底，如 canvas/地图/验证码）。
// 坐标做视口边界钳制：识图模型返回的坐标有偏差时可能略超边界，点在屏幕外会被浏览器忽略。
func (p *AgentPage) ClickXY(x, y int) error {
	if w, h, err := p.Size(); err == nil {
		x = clampInt(x, 1, w-1)
		y = clampInt(y, 1, h-1)
	}
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.MouseClickXY(float64(x), float64(y))); err != nil {
		p.logf("坐标点击失败 x=%d y=%d err=%v", x, y, err)
		return err
	}
	p.logf("已坐标点击 x=%d y=%d", x, y)
	return nil
}

// clampInt 把 v 限制在 [lo, hi] 区间
func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// Type 在元素内输入文本：先聚焦，直接设值（优先，对应 Trae set_value 思路），设值无效再模拟按键输入
func (p *AgentPage) Type(ref int, text string) error {
	sel, err := p.selForRef(ref)
	if err != nil {
		return err
	}
	textJSON, _ := json.Marshal(text)
	selJSON, _ := json.Marshal(sel)
	js := fmt.Sprintf(`(function() {
		var el = document.querySelector(%s);
		if (!el) return {ok:false, err:'element not found'};
		el.focus();
		el.scrollIntoView({block:'center'});
		if (el.isContentEditable) return {ok:false, editable:true};
		var proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
		var setter = Object.getOwnPropertyDescriptor(proto, 'value').set;
		setter.call(el, %s);
		el.dispatchEvent(new Event('input', {bubbles:true}));
		el.dispatchEvent(new Event('change', {bubbles:true}));
		return {ok:true, value: el.value};
	})()`, selJSON, textJSON)
	var raw struct {
		OK       bool   `json:"ok"`
		Err      string `json:"err"`
		Editable bool   `json:"editable"`
		Value    string `json:"value"`
	}
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.Evaluate(js, &raw)); err != nil {
		return err
	}
	if !raw.OK {
		if raw.Err == "element not found" {
			return fmt.Errorf("输入目标元素（序号 %d）已不存在，请重新快照", ref)
		}
		return fmt.Errorf("输入失败：%s", raw.Err)
	}
	// contenteditable 或直接设值无效 → 用键盘输入兜底
	if raw.Editable || raw.Value != text {
		x, y, err := p.findElementByRef(ref)
		if err != nil {
			return err
		}
		if err := chromedp.Run(ctx,
			chromedp.MouseClickXY(float64(x), float64(y)),
			chromedp.KeyEvent("\x1b"),   // 先清空选中态
			chromedp.KeyEvent("\u0001"), // Ctrl+A 全选
			chromedp.KeyEvent(text),
		); err != nil {
			p.logf("键盘输入失败 ref=%d err=%v", ref, err)
			return err
		}
	}
	p.logf("已输入文本 ref=%d len=%d", ref, len([]rune(text)))
	return nil
}

// ElementLabel 返回序号 ref 对应元素的简短标签（文字或标签名+链接），用于日志展示，
// 让用户看清楚"在点什么"，避免只见序号 #N 不知其义。
func (p *AgentPage) ElementLabel(ref int) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ref < 0 || ref >= len(p.elements) {
		return ""
	}
	e := p.elements[ref]
	label := strings.TrimSpace(e.Text)
	if label == "" {
		label = e.Tag
	}
	if e.Href != "" {
		label += " → " + e.Href
	}
	return label
}

// selForRef 返回快照里序号 ref 对应的稳定定位表达式；序号越界则报错提示重新快照
func (p *AgentPage) selForRef(ref int) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ref < 0 || ref >= len(p.elements) {
		return "", fmt.Errorf("元素序号 %d 超出当前快照范围（共 %d 个），页面可能已变化，请重新快照", ref, len(p.elements))
	}
	if p.elements[ref].Sel == "" {
		return "", fmt.Errorf("元素序号 %d 没有可用的定位信息，请重新快照", ref)
	}
	return p.elements[ref].Sel, nil
}

// Select 下拉选择。值优先按 option 的 value 精确匹配，其次按显示文本精确匹配，
// 再不行就按"显示文本包含关键词"兜底——兼容模型传"显示文字或选项值"两种情况。
func (p *AgentPage) Select(ref int, value string) error {
	sel, err := p.selForRef(ref)
	if err != nil {
		return err
	}
	valueJSON, _ := json.Marshal(value)
	selJSON, _ := json.Marshal(sel)
	js := fmt.Sprintf(`(function() {
		var el = document.querySelector(%s);
		if (!el) return {ok:false, err:'element not found'};
		if (el.tagName !== 'SELECT') return {ok:false, err:'not a select'};
		var want = %s;
		var wantLower = want.toLowerCase();
		var matched = false;
		for (var i = 0; i < el.options.length; i++) {
			var o = el.options[i];
			var oText = (o.text || '').replace(/\s+/g, ' ').trim();
			if (o.value === want || oText === want || oText.toLowerCase().indexOf(wantLower) >= 0) {
				el.value = o.value;
				matched = true;
				break;
			}
		}
		if (!matched) return {ok:false, err:'no option matched'};
		el.dispatchEvent(new Event('change', {bubbles:true}));
		return {ok:true, value: el.value};
	})()`, selJSON, valueJSON)
	var raw struct {
		OK    bool   `json:"ok"`
		Err   string `json:"err"`
		Value string `json:"value"`
	}
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.Evaluate(js, &raw)); err != nil {
		return err
	}
	if !raw.OK {
		if raw.Err == "element not found" {
			return fmt.Errorf("下拉框元素（序号 %d）已不存在，请重新快照", ref)
		}
		if raw.Err == "no option matched" {
			return fmt.Errorf("下拉框（序号 %d）里没有匹配「%s」的选项，请先用 get_dropdown_options 查看可选值", ref, value)
		}
		return fmt.Errorf("下拉选择失败：%s", raw.Err)
	}
	p.logf("已选择 ref=%d value=%s", ref, value)
	return nil
}

// DropdownOptions 返回下拉框（SELECT）里所有可选选项（text/value），供模型选择
func (p *AgentPage) DropdownOptions(ref int) (string, error) {
	sel, err := p.selForRef(ref)
	if err != nil {
		return "", err
	}
	selJSON, _ := json.Marshal(sel)
	js := fmt.Sprintf(`(function() {
		var el = document.querySelector(%s);
		if (!el) return {ok:false, err:'element not found'};
		if (el.tagName !== 'SELECT') return {ok:false, err:'not a select'};
		var opts = [];
		for (var i = 0; i < el.options.length; i++) {
			var o = el.options[i];
			opts.push({text: o.text.replace(/\s+/g,' ').trim(), value: o.value});
		}
		return {ok:true, opts: opts};
	})()`, selJSON)
	var raw struct {
		OK   bool   `json:"ok"`
		Err  string `json:"err"`
		Opts []struct {
			Text  string `json:"text"`
			Value string `json:"value"`
		} `json:"opts"`
	}
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.Evaluate(js, &raw)); err != nil {
		return "", err
	}
	if !raw.OK {
		if raw.Err == "element not found" {
			return "", fmt.Errorf("下拉框元素（序号 %d）已不存在，请重新快照", ref)
		}
		return "", fmt.Errorf("读取下拉失败：%s", raw.Err)
	}
	var sb strings.Builder
	for _, o := range raw.Opts {
		if o.Text != "" {
			sb.WriteString("- " + o.Text)
			if o.Value != "" && o.Value != o.Text {
				sb.WriteString(" (值:" + o.Value + ")")
			}
			sb.WriteString("\n")
		}
	}
	p.logf("读取下拉选项 ref=%d count=%d", ref, len(raw.Opts))
	return strings.TrimRight(sb.String(), "\n"), nil
}

// PressKey 按键盘键（登录提交、翻页等）
func (p *AgentPage) PressKey(key string) error {
	normalized := strings.ToLower(strings.TrimSpace(key))
	// 组合键支持，如 "ctrl+a"、"alt+enter"（键盘导航兜底的核心手段，网上 best practice）。
	// "Tab Tab Enter" 这类按键序列由模型分多次 press_key 实现。
	if strings.Contains(normalized, "+") {
		return p.pressCombo(normalized)
	}
	// 控制字符类：Enter/Tab/Esc/Backspace/Space 有真实字符映射，走 KeyEvent 编码正确按键。
	if chr := controlChar(normalized); chr != "" {
		ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
		defer cancel()
		// 注意：chromedp.KeyEvent 的参数是"待输入的字符序列"，不是 CDP 键名。
		// 直接传 "Enter" 会被当 E-n-t-e-r 五个字母逐字敲进输入框。
		// 因此要先把键名转成它对应的真实字符（回车=\r、Esc=\u001b…），kb 映射才能编码对。
		if err := chromedp.Run(ctx, chromedp.KeyEvent(chr)); err != nil {
			p.logf("按键失败 key=%s err=%v", key, err)
			return err
		}
		p.logf("已按键 key=%s", key)
		return nil
	}
	// 箭头键/Page 键等无字符编码的按键：用 CDP DispatchKeyEvent 按键名注入（与组合键一致）。
	cdpKey := singleKeyCDP(normalized)
	if cdpKey == "" {
		return fmt.Errorf("不支持的按键: %s", key)
	}
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	actions := chromedp.Tasks{
		cdpinput.DispatchKeyEvent(cdpinput.KeyDown).WithKey(cdpKey).WithCode(comboCode(cdpKey)),
		cdpinput.DispatchKeyEvent(cdpinput.KeyUp).WithKey(cdpKey).WithCode(comboCode(cdpKey)),
	}
	if err := chromedp.Run(ctx, actions...); err != nil {
		p.logf("按键失败 key=%s err=%v", key, err)
		return err
	}
	p.logf("已按键 key=%s", key)
	return nil
}

// pressCombo 执行组合键（如 ctrl+a / alt+enter / shift+tab）。
// CDP 组合键：给主键的 keyDown/keyUp 事件带上修饰键掩码，浏览器/网页即识别为组合按键。
// 注：这只注入到页面事件流（网页监听器能收到 ctrlKey/altKey），不触发浏览器 OS 级快捷键。
func (p *AgentPage) pressCombo(normalized string) error {
	var mod cdpinput.Modifier
	var mainKey string // 主键归一化后的 CDP key 名
	for _, part := range strings.Split(normalized, "+") {
		part = strings.ToLower(strings.TrimSpace(part))
		if part == "" {
			continue
		}
		switch part {
		case "ctrl", "control":
			mod |= cdpinput.ModifierCtrl
		case "alt":
			mod |= cdpinput.ModifierAlt
		case "shift":
			mod |= cdpinput.ModifierShift
		case "meta", "win", "super":
			mod |= cdpinput.ModifierMeta
		default:
			if mk := singleKeyCDP(part); mk != "" {
				if mainKey != "" {
					return fmt.Errorf("组合键不能含多个主键: %s", normalized)
				}
				mainKey = mk
			} else {
				return fmt.Errorf("组合键不支持的主键: %s", part)
			}
		}
	}
	if mainKey == "" {
		return fmt.Errorf("组合键缺少主键: %s", normalized)
	}
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	actions := chromedp.Tasks{
		cdpinput.DispatchKeyEvent(cdpinput.KeyDown).WithKey(mainKey).WithCode(comboCode(mainKey)).WithModifiers(mod),
		cdpinput.DispatchKeyEvent(cdpinput.KeyUp).WithKey(mainKey).WithCode(comboCode(mainKey)).WithModifiers(mod),
	}
	if err := chromedp.Run(ctx, actions...); err != nil {
		p.logf("组合键失败 key=%s err=%v", normalized, err)
		return err
	}
	p.logf("已按组合键 key=%s", normalized)
	return nil
}

// comboCode 返回主键对应的 CDP keyboard code（用于组合键事件，字母/数字给规范 code，功能键用自身）。
func comboCode(key string) string {
	switch key {
	case "Enter", "Tab", "Escape", "Home", "End", "PageUp", "PageDown", "Backspace", "Delete", "Space",
		"ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight":
		return key
	}
	r := []rune(strings.ToUpper(key))
	if len(r) == 1 {
		c := r[0]
		switch {
		case c >= 'A' && c <= 'Z':
			return "Key" + string(c)
		case c >= '0' && c <= '9':
			return "Digit" + string(c)
		}
	}
	return ""
}

// controlChar 把用户给的控制键名转成真实的控制字符，供 chromedp.KeyEvent 编码成正确的按键事件。
// 按 chromedp kb 映射：回车=\r、Tab=\t、Esc=\u001b、Backspace=\b、Space=' '。
// 这些键有字符编码用 KeyEvent；方向键/Page 键无字符编码，走 singleKeyCDP 的 DispatchKeyEvent 分支。
func controlChar(key string) string {
	normalized := strings.ToLower(strings.TrimSpace(key))
	mapping := map[string]string{
		"enter": "\r", "return": "\r", "回车": "\r",
		"esc": "\u001b", "escape": "\u001b",
		"tab":       "\t",
		"backspace": "\b",
		"space":     " ",
	}
	return mapping[normalized]
}

// singleKeyCDP 把单键名归一化为 CDP DispatchKeyEvent 用的 key 名（方向键/页面键等无字符编码的按键）。
// 单字符（字母/数字/常见符号）直接接受，作为独立按键或组合键主键返回原字符。
func singleKeyCDP(key string) string {
	normalized := strings.ToLower(strings.TrimSpace(key))
	mapping := map[string]string{
		"pagedown": "PageDown", "pgdn": "PageDown",
		"pageup": "PageUp", "pgup": "PageUp",
		"down": "ArrowDown", "up": "ArrowUp", "left": "ArrowLeft", "right": "ArrowRight",
		"home": "Home", "end": "End",
		"delete": "Delete", "del": "Delete",
	}
	if cdpKey := mapping[normalized]; cdpKey != "" {
		return cdpKey
	}
	// 普通单字符（字母/数字/常见符号）直接接受
	if len([]rune(normalized)) == 1 {
		return normalized
	}
	return ""
}

// Scroll 滚动页面：up/down/top/bottom
// 关键修复：up/down 不再用 window.scrollBy——很多页面（全屏 canvas 背景、框架页）的
// 滚动容器不是 window，window.scrollBy 执行了也纹丝不动。
// 改用 CDP 真实滚轮事件，Chrome 会滚动鼠标指针所在位置的滚动容器，贴近真实操作，通吃所有页面。
func (p *AgentPage) Scroll(dir string) error {
	d := strings.ToLower(strings.TrimSpace(dir))
	switch d {
	case "top":
		js := `(function() {
			window.scrollTo(0, 0);
			var s = document.scrollingElement || document.documentElement;
			s.scrollTop = 0;
			var els = document.querySelectorAll('*');
			for (var i = 0; i < els.length; i++) {
				var e = els[i];
				if (e.scrollTop && e.scrollTop > 0 && e !== s && e !== document.body) e.scrollTop = 0;
			}
		})()`
		ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
		defer cancel()
		if err := chromedp.Run(ctx, chromedp.Evaluate(js, nil)); err != nil {
			p.logf("滚动失败 dir=%s err=%v", dir, err)
			return err
		}
	case "bottom":
		js := `(function() {
			var s = document.scrollingElement || document.documentElement;
			window.scrollTo(0, s.scrollHeight);
		})()`
		ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
		defer cancel()
		if err := chromedp.Run(ctx, chromedp.Evaluate(js, nil)); err != nil {
			p.logf("滚动失败 dir=%s err=%v", dir, err)
			return err
		}
	case "up", "down":
		delta := 800
		if d == "up" {
			delta = -800
		}
		ctx, cancel := context.WithTimeout(p.ctx, 20*time.Second)
		defer cancel()
		// 主方案：用 JS 找到"真正可纵向滚动"的滚动容器再 scrollBy，返回实际滚动距离。
		// 覆盖两种页面：① 滚动容器即 window；② 全屏 canvas/框架页滚动容器是内部 div。
		// Evaluate 一定同步返回结果，不会像裸 CDP 滚轮那样被挂起导致超时。
		scrollJS := `(function(delta) {
			function canScroll(e) {
				if (!e) return false;
				var st = window.getComputedStyle(e);
				var oy = st.overflowY;
				if (e.scrollHeight <= e.clientHeight + 4) return false;
				// 可滚动条件：overflow 为 auto/scroll，或 hidden 但内容超高、本身是主要滚动元素
				return oy === 'auto' || oy === 'scroll' ||
					((oy === 'visible') && (e === document.documentElement || e === document.body));
			}
			var se = document.scrollingElement || document.documentElement;
			// 优先滚 document 级滚动元素
			if (canScroll(se)) { var b = se.scrollTop; se.scrollBy(0, delta); return se.scrollTop - b; }
			// 否则找视口内最符合"看得到的滚动容器"（得分最高）
			var best = null, bestScore = -1;
			var els = document.querySelectorAll('*');
			for (var i = 0; i < els.length; i++) {
				var e = els[i];
				if (!canScroll(e)) continue;
				var r = e.getBoundingClientRect();
				if (r.top >= 0 && r.top < window.innerHeight && r.width > 100 && r.height > 100) {
					var score = (e.scrollHeight - e.clientHeight) + (r.top === 0 ? 10000 : 0);
					if (score > bestScore) { bestScore = score; best = e; }
				}
			}
			if (best) { var b2 = best.scrollTop; best.scrollBy(0, delta); return best.scrollTop - b2; }
			return 0;
		})(` + strconv.Itoa(delta) + `)`
		var scrolled int
		if err := chromedp.Run(ctx, chromedp.Evaluate(scrollJS, &scrolled)); err != nil {
			p.logf("滚动失败 dir=%s err=%v", dir, err)
			return err
		}
		if scrolled == 0 {
			// 页面没有可纵向滚动的容器（内容本来就在首屏，如官网首页全屏布局）。
			// 视为"页面已到尽头"，直接成功返回，不报错、不走 CDP 真滚轮——
			// 因为这类页面常对 wheel 做 preventDefault，CDP 滚轮事件会被吞、浏览器不滚动，
			// 导致 chromedp 一直等到超时（context deadline exceeded）。
			// 需要滚动到长页下方内容时，模型改用 scroll_to_text（其 scrollIntoView 对内部
			// 自定义滚动容器同样有效）。
			p.logf("滚动 dir=%s 页面无可滚动内容（首屏即可，已在尽头）", d)
		}
	default:
		return fmt.Errorf("不支持的滚动方向: %s（可用 up/down/top/bottom）", dir)
	}
	p.logf("已滚动 dir=%s", d)
	return nil
}

// Size 返回当前视口尺寸（CSS 像素），用于 grounding 坐标（0-1000 相对坐标）映射回屏幕像素
func (p *AgentPage) Size() (w, h int, err error) {
	js := `(function() {
		return {w: document.documentElement.clientWidth || window.innerWidth, h: document.documentElement.clientHeight || window.innerHeight};
	})()`
	var raw struct {
		W int `json:"w"`
		H int `json:"h"`
	}
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.Evaluate(js, &raw)); err != nil {
		return 0, 0, err
	}
	return raw.W, raw.H, nil
}

// Reload 重新加载当前页面（页面加载失败、空白、数据没出来时用）
func (p *AgentPage) Reload() error {
	ctx, cancel := context.WithTimeout(p.ctx, 20*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.Reload(), chromedp.WaitReady("body")); err != nil {
		p.logf("重新加载失败 err=%v", err)
		return err
	}
	p.logf("已重新加载页面")
	return nil
}

// ScrollToText 滚动到包含指定文本的元素并让其居中对齐。
// 对应 browser-use 的 scroll_to_text：让模型直接"滚到目标文字"，避免它在长页面上
// 反复 scroll up/down 整屏翻找、打转找不到内容。
func (p *AgentPage) ScrollToText(text string) error {
	textJSON, _ := json.Marshal(text)
	js := fmt.Sprintf(`(function() {
		var target = %s;
		var found = null;
		var w = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT, null);
		var n;
		while ((n = w.nextNode())) {
			if (n.nodeValue.replace(/\s+/g, ' ').indexOf(target) >= 0) {
				found = n.parentElement;
				break;
			}
		}
		if (!found) return {ok:false};
		found.scrollIntoView({block:'center', inline:'center'});
		return {ok:true};
	})()`, textJSON)
	var raw struct {
		OK bool `json:"ok"`
	}
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.Evaluate(js, &raw)); err != nil {
		p.logf("滚动到文本失败 err=%v", err)
		return err
	}
	if !raw.OK {
		return fmt.Errorf("页面上没有找到包含「%s」的文本", text)
	}
	p.logf("已滚动到包含文本的元素: %s", text)
	return nil
}

// Back 后退一页
func (p *AgentPage) Back() error {
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.NavigateBack()); err != nil {
		p.logf("后退失败 err=%v", err)
		return err
	}
	p.logf("已后退")
	return nil
}

// Wait 显式等待指定毫秒
func (p *AgentPage) Wait(ms int) error {
	if ms <= 0 {
		ms = 500
	}
	ctx, cancel := context.WithTimeout(p.ctx, time.Duration(ms+2000)*time.Millisecond)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.Sleep(time.Duration(ms)*time.Millisecond)); err != nil {
		return err
	}
	return nil
}

// ExtractText 提取当前页面可见文本
func (p *AgentPage) ExtractText(maxLen int) (string, error) {
	var text string
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.Evaluate(`document.body.innerText`, &text)); err != nil {
		return "", err
	}
	text = strings.TrimSpace(text)
	if maxLen > 0 && len([]rune(text)) > maxLen {
		text = string([]rune(text)[:maxLen]) + "\n…（已截断）"
	}
	return text, nil
}

// Screenshot 截取当前视口截图（PNG 字节）
func (p *AgentPage) Screenshot() ([]byte, error) {
	var buf []byte
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.CaptureScreenshot(&buf)); err != nil {
		p.logf("截图失败 err=%v", err)
		return nil, err
	}
	p.logf("截图完成 size=%d", len(buf))
	return buf, nil
}

// Close 关闭该标签页
func (p *AgentPage) Close() {
	if p == nil {
		return
	}
	// 接入的是右面板真浏览器时，用完要交还宿主：
	// 用户没在看的话宿主会把它重新挂起，不再在后台空转。
	if p.lifeBrowser {
		releaseLifeBrowser()
		p.lifeBrowser = false
	}
	if p.cancel != nil {
		p.cancel()
	}
}
