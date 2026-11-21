/**
 * 星月智能 · 共享背景设置
 *
 *   - random：系统内嵌背景图库（assets/background），每次打开页面随机一张
 *   - image：用户自选背景图（压缩为 data URL 后写入本地存储）
 *
 * 设置保存在 localStorage，桌面端与移动端同源，共用同一份选择。
 * 背景以固定层铺满窗口，内容面板经 background.css 半透明化，不影响消息布局。
 */

const STORAGE_KEY = 'lunar.background';
const IMAGE_MAX_EDGE = 1920;
const IMAGE_QUALITY = 0.82;
const MODES = ['random', 'image'];

const DEFAULT_SETTINGS = { mode: 'random', image: '' };

let cachedRandomUrl = '';

function loadSettings() {
	try {
		const raw = localStorage.getItem(STORAGE_KEY);
		if (!raw) return { ...DEFAULT_SETTINGS };
		const parsed = JSON.parse(raw) || {};
		return {
			mode: MODES.includes(parsed.mode) ? parsed.mode : DEFAULT_SETTINGS.mode,
			image: typeof parsed.image === 'string' ? parsed.image : ''
		};
	} catch {
		return { ...DEFAULT_SETTINGS };
	}
}

function saveSettings(patch) {
	const next = { ...loadSettings(), ...patch };
	try {
		localStorage.setItem(STORAGE_KEY, JSON.stringify(next));
	} catch {
		// 存储不可用或配额不足：仅本次会话生效
	}
	return next;
}

function backgroundImageValue(settings) {
	if (settings.mode === 'image' && settings.image) return `url("${settings.image}")`;
	if (!cachedRandomUrl) cachedRandomUrl = `/background?r=${Date.now()}`;
	return `url("${cachedRandomUrl}")`;
}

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

/** 读取当前设置（供设置面板回显） */
export function getBackgroundSettings() {
	return loadSettings();
}

/** 应用当前设置：铺设背景层并让内容面板半透明 */
export function applyBackground(doc = document) {
	if (!doc || !doc.body) return;
	const settings = loadSettings();
	const layer = ensureLayer(doc);
	layer.style.backgroundImage = backgroundImageValue(settings);
	doc.body.classList.add('has-bg');
	doc.body.dataset.bgMode = settings.mode;
}

/** 换一张随机背景（仅重新挑选一次，不改变背景来源） */
export function refreshRandomBackground() {
	cachedRandomUrl = '';
	applyBackground();
}

/** 图片文件 → 适配屏幕尺寸的 data URL（避免超大图挤爆本地存储） */
function prepareImageFile(file) {
	return new Promise((resolve, reject) => {
		const reader = new FileReader();
		reader.onload = () => {
			const dataUrl = String(reader.result || '');
			const image = new Image();
			image.onload = () => {
				const width = image.naturalWidth || image.width;
				const height = image.naturalHeight || image.height;
				const scale = Math.min(1, IMAGE_MAX_EDGE / Math.max(width, height));
				if (scale === 1 && dataUrl.length < 2.4 * 1024 * 1024) {
					resolve(dataUrl);
					return;
				}
				const canvas = document.createElement('canvas');
				canvas.width = Math.max(1, Math.round(width * scale));
				canvas.height = Math.max(1, Math.round(height * scale));
				canvas.getContext('2d').drawImage(image, 0, 0, canvas.width, canvas.height);
				resolve(canvas.toDataURL('image/jpeg', IMAGE_QUALITY));
			};
			image.onerror = () => reject(new Error('图片解析失败'));
			image.src = dataUrl;
		};
		reader.onerror = () => reject(reader.error || new Error('读取图片失败'));
		reader.readAsDataURL(file);
	});
}

/**
 * 挂载背景设置控件（桌面设置面板 / 移动端外观弹层共用）
 *
 * 三个按钮同一行均分：随机 / 自选 / 刷新。
 * 「刷新」重新从内置图库挑一张并切回随机模式。
 *
 * @param {HTMLElement} container 挂载容器
 * @param {{onChange?: (settings: object) => void}} [options]
 */
export function mountBackgroundControls(container, { onChange } = {}) {
	if (!container) return;
	container.classList.add('bg-controls');
	container.innerHTML = '';

	const row = document.createElement('div');
	row.className = 'bg-sources';
	row.setAttribute('role', 'group');
	row.setAttribute('aria-label', '背景设置');

	const fileInput = document.createElement('input');
	fileInput.type = 'file';
	fileInput.accept = 'image/*';
	fileInput.hidden = true;

	const sourceButtons = [
		{ id: 'random', label: '随机', icon: 'fa-shuffle' },
		{ id: 'image', label: '自选', icon: 'fa-image' },
		{ id: 'refresh', label: '刷新', icon: 'fa-rotate' }
	].map(item => {
		const btn = document.createElement('button');
		btn.type = 'button';
		btn.className = 'bg-source';
		btn.dataset.bgAction = item.id;
		btn.innerHTML = `<i class="fas ${item.icon}"></i><span>${item.label}</span>`;
		btn.addEventListener('click', () => {
			if (item.id === 'image') {
				fileInput.click();
				return;
			}
			if (item.id === 'refresh') {
				saveSettings({ mode: 'random' });
				refreshRandomBackground();
			} else {
				saveSettings({ mode: 'random' });
				applyBackground();
			}
			render();
			onChange?.(loadSettings());
		});
		row.appendChild(btn);
		return btn;
	});

	const hint = document.createElement('p');
	hint.className = 'bg-hint';

	function render() {
		const settings = loadSettings();
		hint.classList.remove('bg-hint--error');
		sourceButtons[0].classList.toggle('active', settings.mode === 'random');
		sourceButtons[1].classList.toggle('active', settings.mode === 'image');
		if (settings.mode === 'image') {
			hint.textContent = settings.image
				? '已使用你选择的图片，可再次点「自选」替换。'
				: '点「自选」选择一张本地图片作为聊天背景。';
		} else {
			hint.textContent = '从内置背景图库随机挑选，点「刷新」可立即换一张。';
		}
	}

	fileInput.addEventListener('change', async () => {
		const file = fileInput.files && fileInput.files[0];
		fileInput.value = '';
		if (!file) return;
		try {
			const image = await prepareImageFile(file);
			saveSettings({ mode: 'image', image });
			applyBackground();
			render();
			onChange?.(loadSettings());
		} catch (error) {
			hint.classList.add('bg-hint--error');
			hint.textContent = `图片读取失败：${(error && error.message) || '未知原因'}`;
		}
	});

	container.appendChild(row);
	container.appendChild(fileInput);
	container.appendChild(hint);

	// 桌面端与移动端窗口之间同步：另一处修改后立即生效
	if (!container.dataset.bgWatch) {
		container.dataset.bgWatch = '1';
		window.addEventListener('storage', (event) => {
			if (event.key !== STORAGE_KEY) return;
			cachedRandomUrl = '';
			applyBackground();
			render();
		});
	}

	render();
}
