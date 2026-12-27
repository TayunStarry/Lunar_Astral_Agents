/**
 * 星月智能 · 共享背景壁纸（主控端选择，全端共用）
 *
 * 背景选择保存在服务端 local_data/config/appearance.yaml：
 *   - preset:<id>  内置预设（frontend/background 公共图库）
 *   - custom:<file> 主控端导入的本地图片（local_data/config/backgrounds/）
 *   - none          不使用背景
 *
 * 主控端在设置面板选择 / 导入，访客端、资源库、记忆库、数据库、琉璃应用
 * 通过 GET /appearance 读取同一份选择并实时同步（同源窗口经 BroadcastChannel，
 * 远端设备经定时轮询与页面可见性变化刷新）。
 */

const APPEARANCE_URL = '/appearance';
const UPLOAD_URL = '/appearance/background/upload';
const CACHE_KEY = 'lunar.background.cache.v2';
const CHANNEL_NAME = 'lunar.appearance';
const POLL_INTERVAL = 8000;
const UPLOAD_MAX_BYTES = 24 * 1024 * 1024;
const UPLOAD_TYPES = ['image/png', 'image/jpeg', 'image/webp', 'image/gif'];

let cached = readCache();
let fetchPromise = null;
let channel = null;
let pollTimer = null;
const watchedDocs = new Set();
const listeners = new Set();

function normalizeAppearance(raw) {
	if (!raw || typeof raw !== 'object') return null;
	return {
		background: typeof raw.background === 'string' ? raw.background : 'none',
		url: typeof raw.url === 'string' ? raw.url : '',
		presets: Array.isArray(raw.presets)
			? raw.presets.filter(item => item && typeof item.id === 'string' && typeof item.url === 'string')
			: [],
		custom: raw.custom && typeof raw.custom.name === 'string' && typeof raw.custom.url === 'string'
			? { name: raw.custom.name, url: raw.custom.url }
			: null
	};
}

function readCache() {
	try {
		const raw = localStorage.getItem(CACHE_KEY);
		return raw ? normalizeAppearance(JSON.parse(raw)) : null;
	} catch {
		return null;
	}
}

function writeCache(dto) {
	cached = dto;
	try {
		localStorage.setItem(CACHE_KEY, JSON.stringify(dto));
	} catch {
		// 存储不可用：仅本次会话生效
	}
}

/** 确保背景层存在：固定铺满窗口，位于内容之下 */
function ensureLayer(doc) {
	let layer = doc.querySelector('.lunar-bg');
	if (!layer) {
		layer = doc.createElement('div');
		layer.className = 'lunar-bg';
		layer.setAttribute('aria-hidden', 'true');
		doc.body.insertBefore(layer, doc.body.firstChild);
	}
	return layer;
}

/** 把外观回执铺到指定文档（背景层 + body.has-bg 半透明化开关） */
export function applyAppearanceToDocument(doc, dto) {
	if (!doc || !doc.body) return;
	const layer = ensureLayer(doc);
	if (dto && dto.url) {
		layer.style.backgroundImage = `url("${dto.url}")`;
		doc.body.classList.add('has-bg');
		doc.body.dataset.bgValue = dto.background || '';
		doc.body.dataset.bgKind = dto.background.startsWith('custom:') ? 'custom' : 'preset';
	} else {
		layer.style.backgroundImage = '';
		doc.body.classList.remove('has-bg');
		delete doc.body.dataset.bgValue;
		delete doc.body.dataset.bgKind;
	}
}

function notifyAll() {
	for (const doc of watchedDocs) applyAppearanceToDocument(doc, cached);
	for (const listener of listeners) {
		try {
			listener(cached);
		} catch {
			// 单个订阅者异常不影响其余端
		}
	}
}

function applyLocal(dto) {
	writeCache(dto);
	notifyAll();
}

/** 拉取服务端当前背景并同步到全部已挂载文档 / 订阅者 */
export function refreshBackground() {
	if (fetchPromise) return fetchPromise;
	fetchPromise = (async () => {
		try {
			const res = await fetch(APPEARANCE_URL, { headers: { Accept: 'application/json' }, cache: 'no-store' });
			if (!res.ok) throw new Error(`外观接口返回 ${res.status}`);
			const dto = normalizeAppearance(await res.json());
			if (dto) applyLocal(dto);
			return cached;
		} catch {
			return cached;
		} finally {
			fetchPromise = null;
		}
	})();
	return fetchPromise;
}

let watchersReady = false;

function ensureWatchers(doc) {
	watchedDocs.add(doc);
	if (watchersReady) return;
	watchersReady = true;
	if (typeof BroadcastChannel !== 'undefined' && !channel) {
		channel = new BroadcastChannel(CHANNEL_NAME);
		channel.addEventListener('message', (event) => {
			const message = event.data || {};
			if (message.type === 'appearance' && message.appearance) {
				applyLocal(normalizeAppearance(message.appearance));
			} else if (message.type === 'refresh') {
				refreshBackground();
			}
		});
	}
	window.addEventListener('storage', (event) => {
		if (event.key !== CACHE_KEY) return;
		cached = readCache();
		notifyAll();
	});
	if (!pollTimer) {
		pollTimer = window.setInterval(() => {
			if (document.visibilityState === 'visible') refreshBackground();
		}, POLL_INTERVAL);
		document.addEventListener('visibilitychange', () => {
			if (document.visibilityState === 'visible') refreshBackground();
		});
	}
}

/**
 * 应用当前背景（先在本地缓存上立刻铺开避免闪烁，再异步与服务端对齐）。
 * 主控端、访客端、资源库、记忆库、数据库在入口处各调用一次即可。
 */
export function applyBackground(doc = document) {
	if (!doc || !doc.body) return;
	ensureWatchers(doc);
	applyAppearanceToDocument(doc, cached);
	refreshBackground();
}

/** 当前缓存的外观回执（只读副本） */
export function currentBackground() {
	return cached;
}

/** 订阅外观变化（用于设置面板 / 访客端只读说明刷新状态） */
export function subscribeBackground(listener) {
	if (typeof listener !== 'function') return () => {};
	listeners.add(listener);
	return () => listeners.delete(listener);
}

function publishAppearance(dto) {
	applyLocal(dto);
	if (channel) channel.postMessage({ type: 'appearance', appearance: dto });
}

async function readError(res, fallback) {
	try {
		const data = await res.json();
		if (data && (data.error || data.message)) return data.error || data.message;
	} catch {
		// 非 JSON 错误体：回落到默认提示
	}
	return fallback;
}

/** 选择预设 / 自定义 / 无背景（主控端） */
export async function selectBackground(value) {
	const res = await fetch(APPEARANCE_URL, {
		method: 'POST',
		headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
		body: JSON.stringify({ background: value })
	});
	if (!res.ok) throw new Error(await readError(res, `切换背景失败（${res.status}）`));
	const dto = normalizeAppearance(await res.json());
	if (!dto) throw new Error('外观接口返回为空');
	publishAppearance(dto);
	return dto;
}

/** 导入本地图片并设为全端背景（主控端） */
export async function uploadBackground(file) {
	if (!file) throw new Error('未选择图片');
	if (file.size > UPLOAD_MAX_BYTES) throw new Error('图片大小需在 24 MB 以内');
	if (file.type && !UPLOAD_TYPES.includes(file.type)) throw new Error('仅支持 PNG / JPEG / WebP / GIF 图片');
	const form = new FormData();
	form.append('file', file, file.name || 'background');
	const res = await fetch(UPLOAD_URL, { method: 'POST', body: form, headers: { Accept: 'application/json' } });
	if (!res.ok) throw new Error(await readError(res, `导入背景失败（${res.status}）`));
	const dto = normalizeAppearance(await res.json());
	if (!dto) throw new Error('外观接口返回为空');
	publishAppearance(dto);
	return dto;
}

function appearanceLabel(dto, fallback = '默认壁纸') {
	if (!dto) return fallback;
	if (dto.background === 'none') return '不使用背景';
	if (dto.background.startsWith('custom:')) return '自定义导入图片';
	const preset = (dto.presets || []).find(item => `preset:${item.id}` === dto.background);
	return preset ? preset.name : fallback;
}

/** 给只读展示端（访客端等）提供当前壁纸名称 */
export function backgroundDisplayName(dto = cached) {
	return appearanceLabel(dto);
}

function buildOption(value, name, thumbUrl, active) {
	const btn = document.createElement('button');
	btn.type = 'button';
	btn.className = 'bg-opt' + (active ? ' active' : '');
	btn.dataset.bgValue = value;
	btn.setAttribute('role', 'radio');
	btn.setAttribute('aria-checked', active ? 'true' : 'false');
	btn.title = name;
	const thumb = document.createElement('span');
	thumb.className = 'bg-thumb';
	if (thumbUrl) {
		const img = document.createElement('img');
		img.src = thumbUrl;
		img.alt = name;
		img.loading = 'lazy';
		thumb.appendChild(img);
	} else {
		thumb.innerHTML = '<i class="fas fa-ban"></i>';
	}
	const label = document.createElement('span');
	label.className = 'bg-name';
	label.textContent = name;
	const check = document.createElement('span');
	check.className = 'bg-check';
	check.innerHTML = '<i class="fas fa-check"></i>';
	btn.append(thumb, label, check);
	return btn;
}

function renderControlError(hint, message) {
	hint.textContent = message;
	hint.classList.add('bg-hint--error');
}

/**
 * 挂载主控端背景选择控件：预设缩略图网格 + 导入本地图片 + 无背景。
 *
 * @param {HTMLElement} container 挂载容器（主控端设置面板）
 * @param {{onChange?: (dto: object) => void}} [options]
 */
export function mountBackgroundControls(container, { onChange } = {}) {
	if (!container) return;
	container.classList.add('bg-controls');
	container.innerHTML = '';

	const grid = document.createElement('div');
	grid.className = 'bg-grid';
	grid.setAttribute('role', 'radiogroup');
	grid.setAttribute('aria-label', '背景壁纸');

	const actions = document.createElement('div');
	actions.className = 'bg-actions';

	const importBtn = document.createElement('button');
	importBtn.type = 'button';
	importBtn.className = 'qq-btn sm bg-import-btn';
	importBtn.innerHTML = '<i class="fas fa-upload"></i><span>导入背景图</span>';

	const fileInput = document.createElement('input');
	fileInput.type = 'file';
	fileInput.accept = 'image/png,image/jpeg,image/webp,image/gif';
	fileInput.hidden = true;

	const hint = document.createElement('p');
	hint.className = 'bg-hint';

	actions.append(importBtn, fileInput);
	container.append(grid, actions, hint);

	let busy = false;
	let errorText = '';

	function defaultHint(dto) {
		if (dto && dto.background === 'none') return '当前不使用背景壁纸，仅保留应用底色。';
		if (dto && dto.background.startsWith('custom:')) return '已使用导入的图片，主控端、访客端、资源库、记忆库、数据库同步生效。';
		return '所选背景会同步应用到主控端、访客端、资源库、记忆库与数据库。';
	}

	function render() {
		const dto = cached || { background: '', presets: [], custom: null };
		grid.innerHTML = '';
		if (dto.custom) {
			grid.appendChild(buildOption(
				`custom:${dto.custom.name}`,
				'我的导入',
				dto.custom.url,
				dto.background === `custom:${dto.custom.name}`
			));
		}
		for (const preset of dto.presets || []) {
			grid.appendChild(buildOption(
				`preset:${preset.id}`,
				preset.name,
				preset.url,
				dto.background === `preset:${preset.id}`
			));
		}
		grid.appendChild(buildOption('none', '无背景', '', dto.background === 'none'));

		importBtn.disabled = busy;
		importBtn.classList.toggle('is-busy', busy);
		importBtn.querySelector('span').textContent = busy ? '导入中…' : (dto.custom ? '更换背景图' : '导入背景图');
		hint.classList.toggle('bg-hint--error', !!errorText);
		hint.textContent = errorText || defaultHint(dto);
	}

	grid.addEventListener('click', async (event) => {
		const btn = event.target.closest('.bg-opt');
		if (!btn || busy) return;
		const value = btn.dataset.bgValue;
		if (!value || value === (cached && cached.background)) return;
		busy = true;
		errorText = '';
		render();
		try {
			const dto = await selectBackground(value);
			onChange?.(dto);
		} catch (error) {
			errorText = (error && error.message) || '切换背景失败';
		} finally {
			busy = false;
			render();
		}
	});

	importBtn.addEventListener('click', () => fileInput.click());

	fileInput.addEventListener('change', async () => {
		const file = fileInput.files && fileInput.files[0];
		fileInput.value = '';
		if (!file || busy) return;
		busy = true;
		errorText = '';
		render();
		try {
			const dto = await uploadBackground(file);
			onChange?.(dto);
		} catch (error) {
			errorText = (error && error.message) || '导入背景失败';
		} finally {
			busy = false;
			render();
		}
	});

	subscribeBackground(render);
	ensureWatchers(document);
	render();
	refreshBackground();
}