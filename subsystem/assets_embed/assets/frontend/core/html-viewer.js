/**
 * 星月智能 · HTML 内嵌查看器（Web 端等价于 WebView）
 *
 * 主控端与访客端共用同一份行为：全屏浮层的 DOM 由各自 index.html 提供
 * （#lunarHtmlViewer / #lunarHtmlViewerTitle / #lunarHtmlViewerFrame），
 * 这里只负责打开、关闭、焦点与滚动还原，以及「资源句柄 → HTML 地址」解析。
 *
 * 边界：
 * - 不新开窗口，一律在本页浮层内的 iframe 中渲染（sandbox 写在 HTML 上）
 * - 关闭时把 iframe 指向 about:blank，停止页面内的音频与定时器
 * - 句柄解析只复用 /file/resource/resolve，不新增后端接口、不拼本地文件路径
 */

const OVERLAY_ID = 'lunarHtmlViewer';
const TITLE_ID = 'lunarHtmlViewerTitle';
const FRAME_ID = 'lunarHtmlViewerFrame';
const CLOSE_ID = 'lunarHtmlViewerClose';

/** 打开前的焦点元素，关闭时还原 */
let restoreFocus = null;
/** 打开前的滚动锁定快照 */
let scrollLock = null;

/** 句柄条目缓存：同一句柄只解析一次（文件名 / 扩展名 / 路径都不会变） */
const entryCache = new Map();

function getOverlay() {
	return document.getElementById(OVERLAY_ID);
}

/** 锁背景滚动：记录原值后统一改为 hidden */
function lockScroll() {
	if (scrollLock) return;
	const html = document.documentElement;
	const body = document.body;
	scrollLock = {
		htmlOverflow: html.style.overflow,
		bodyOverflow: body.style.overflow,
		bodyOverscroll: body.style.overscrollBehavior
	};
	html.style.overflow = 'hidden';
	body.style.overflow = 'hidden';
	body.style.overscrollBehavior = 'contain';
}

/** 还原背景滚动 */
function unlockScroll() {
	if (!scrollLock) return;
	const html = document.documentElement;
	const body = document.body;
	html.style.overflow = scrollLock.htmlOverflow;
	body.style.overflow = scrollLock.bodyOverflow;
	body.style.overscrollBehavior = scrollLock.bodyOverscroll;
	scrollLock = null;
}

/**
 * 打开 HTML 地址
 *
 * @param {string} url 同源地址（如 /file/read/documents/lens/x.html）
 * @param {string} [title] 标题栏文案
 */
export function open(url, title) {
	const layer = getOverlay();
	const frame = document.getElementById(FRAME_ID);
	const target = String(url || '').trim();
	if (!layer || !frame || !target) return;
	const label = document.getElementById(TITLE_ID);
	if (label) label.textContent = String(title || '').trim() || 'HTML 预览';
	// 同一浮层复用：新地址直接替换，不保留上一个页面的状态
	frame.src = target;
	// 已经打开时不再记录焦点，否则会记住浮层自己的关闭按钮
	if (!layer.classList.contains('is-open')) {
		restoreFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
	}
	lockScroll();
	layer.classList.add('is-open');
	layer.setAttribute('aria-hidden', 'false');
	const closeBtn = document.getElementById(CLOSE_ID);
	if (closeBtn instanceof HTMLElement) closeBtn.focus();
}

/** 关闭浮层：清空 iframe、还原滚动与焦点 */
export function close() {
	const layer = getOverlay();
	const frame = document.getElementById(FRAME_ID);
	if (!layer || !frame || !layer.classList.contains('is-open')) return;
	// 清空地址即卸载页面内容，iframe 内的音频随之停止
	frame.src = 'about:blank';
	layer.classList.remove('is-open');
	layer.setAttribute('aria-hidden', 'true');
	unlockScroll();
	const target = restoreFocus;
	restoreFocus = null;
	if (target && typeof target.focus === 'function') target.focus();
}

/** 句柄去掉锚点（@D.003|§4 → @D.003），与句柄解析接口口径一致 */
function baseHandle(handle) {
	return String(handle || '').trim().replace(/\|\S+$/, '');
}

/** 按句柄取资源条目：命中缓存直接返回，失败返回 null（不抛错）
 *
 * 资源目录条目只读不变，HTML 查看器与网络句柄卡片共用这一份缓存与接口。
 */
export async function resolveResource(handle, { force = false } = {}) {
	const key = baseHandle(handle);
	if (!key) return null;
	if (!force && entryCache.has(key)) return entryCache.get(key);
	try {
		const res = await fetch('/file/resource/resolve?handle=' + encodeURIComponent(key), {
			headers: { Accept: 'application/json' }
		});
		if (!res.ok) return null;
		const data = await res.json();
		const entry = data && data.resource ? data.resource : null;
		if (entry) entryCache.set(key, entry);
		return entry;
	} catch {
		return null;
	}
}

/** 内容仓库相对路径 → 读取地址（逐段编码，保留分隔符） */
function contentUrl(path) {
	const segments = String(path || '').split('/').filter(Boolean).map(encodeURIComponent);
	return '/file/read/' + segments.join('/');
}

/** 资源条目是否为 HTML 文档：扩展名优先，缺失时退回文件名后缀与 MIME */
function isHtmlEntry(entry) {
	const ext = String(entry.ext || '').toLowerCase();
	const name = String(entry.name || '');
	const suffix = ext || (name.match(/\.[A-Za-z0-9]+$/) || [''])[0].toLowerCase();
	if (suffix === '.html' || suffix === '.htm') return true;
	return String(entry.mime || '').toLowerCase() === 'text/html';
}

/**
 * 句柄 → HTML 文档地址
 *
 * @param {string} handle 资源句柄（如 @D.012）
 * @returns {Promise<{url:string,title:string}|null>} 非 HTML 文档或解析失败返回 null
 */
export async function resolveHtmlUrl(handle) {
	const entry = await resolveResource(handle);
	if (!entry || !isHtmlEntry(entry)) return null;
	const path = String(entry.blob_path || '');
	if (!path) return null;
	return { url: contentUrl(path), title: String(entry.name || entry.title || '') };
}

/**
 * 句柄若指向 HTML 文档，则用内嵌查看器打开
 *
 * @param {string} handle 资源句柄
 * @param {string} [title] 标题栏文案（缺省取资源名）
 * @returns {Promise<boolean>} 是否已打开；false 表示调用方应保留原有行为
 */
export async function openHandle(handle, title) {
	const doc = await resolveHtmlUrl(handle);
	if (!doc) return false;
	open(doc.url, title || doc.title);
	return true;
}

/** 绑定遮罩点击与 Esc 关闭（浮层 DOM 就绪后只绑一次） */
function bindLayer() {
	const layer = getOverlay();
	if (!layer) return;
	layer.addEventListener('click', (event) => {
		const node = event.target;
		if (!(node instanceof Element)) return;
		// 遮罩与关闭按钮带 data-viewer-close；面板本体与 iframe 内的点击不关闭
		if (node.closest('[data-viewer-close]')) close();
	});
	document.addEventListener('keydown', (event) => {
		if (event.key !== 'Escape' || !layer.classList.contains('is-open')) return;
		event.preventDefault();
		close();
	});
}

if (document.readyState === 'loading') {
	document.addEventListener('DOMContentLoaded', bindLayer, { once: true });
} else {
	bindLayer();
}

// 音乐卡与文件入口统一调用该全局入口
window.LunarHtmlViewer = { open, close, openHandle, resolveHtmlUrl };
