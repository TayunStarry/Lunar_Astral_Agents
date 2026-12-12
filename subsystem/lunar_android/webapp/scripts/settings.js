/**
 * 星月智能 · 安卓端 — 设置、连接、缓存与权限
 *
 * 全部页面都在 Web 内完成；原生只提供配置读写、探测、缓存统计与权限入口，
 * 不再跳回任何原生设置页或缓存页。
 */

import {
	isNative,
	enterFloating,
	reloadWebUi,
	exitApp,
	readNativeText,
	invoke
} from './bridge.js';

const STATUS_LABELS = {
	connecting: '正在连接…',
	open: '已连接',
	reconnecting: '连接断开，正在重连…',
	closed: '连接已关闭',
	failed: '连接失败',
	'ws-error': '连接异常'
};

const CACHE_LIMITS = [128, 256, 512, 1024, 2048];

function parseJson(text, fallback) {
	if (typeof text !== 'string' || !text) return fallback;
	try {
		return JSON.parse(text);
	} catch {
		return fallback;
	}
}

function formatBytes(bytes) {
	const value = Number(bytes) || 0;
	if (value < 1024) return `${value} B`;
	if (value < 1024 * 1024) return `${(value / 1024).toFixed(0)} KB`;
	if (value < 1024 * 1024 * 1024) return `${(value / 1024 / 1024).toFixed(1)} MB`;
	return `${(value / 1024 / 1024 / 1024).toFixed(2)} GB`;
}

export class SettingsPage {
	constructor({ dot, statusText, origin, version, onToast }) {
		this.dot = dot;
		this.statusText = statusText;
		this.origin = origin;
		this.version = version;
		this.onToast = onToast || (() => {});
		this.cache = null;
	}

	init() {
		const address = readNativeText('getServerAddress');
		if (this.origin) this.origin.textContent = address || window.location.origin;
		const version = readNativeText('getVersionName') || '网页预览';
		if (this.version) this.version.textContent = version;

		document.querySelectorAll('#settingsPage [data-action]').forEach(button => {
			button.addEventListener('click', () => this.run(button.dataset.action));
		});

		this.buildCacheLimits();
		document.getElementById('connSave')?.addEventListener('click', () => this.saveConnection());
		document.getElementById('connTest')?.addEventListener('click', () => this.testConnection());
		document.getElementById('cacheClearAll')?.addEventListener('click', () => this.clearCache('all'));
		document.getElementById('permSystem')?.addEventListener('click', () => {
			if (!isNative()) {
				this.onToast('网页预览下请在浏览器站点设置中管理权限');
				return;
			}
			invoke('openAppSettings');
		});
		document.querySelectorAll('#permissionPage [data-request]').forEach(button => {
			button.addEventListener('click', () => this.requestPermission(button.dataset.request));
		});

		window.addEventListener('lunar:probe-result', event => this.showProbe(event.detail || {}));
		window.addEventListener('lunar:permissions', () => this.loadPermissions());
		document.addEventListener('visibilitychange', () => {
			if (document.visibilityState !== 'visible') return;
			this.loadPermissions();
			if (this.cache) this.loadCache();
		});
		window.addEventListener('focus', () => this.loadPermissions());

		this.loadPermissions();
		this.loadCache();
		this.loadWallpapers();
		this.applyWallpaper();
		window.addEventListener('lunar:wallpaper', () => {
			this.applyWallpaper();
			this.loadWallpapers();
		});
	}

	/** @param {string} status WebSocketClient 状态 */
	updateConnection(status) {
		const label = STATUS_LABELS[status] || STATUS_LABELS.closed;
		const online = status === 'open';
		const busy = status === 'connecting' || status === 'reconnecting';
		const tone = online ? 'is-online' : busy ? 'is-busy' : 'is-offline';
		if (this.dot) {
			this.dot.classList.remove('is-online', 'is-busy', 'is-offline');
			this.dot.classList.add(tone);
		}
		if (this.statusText) this.statusText.textContent = label;
		const peer = document.getElementById('peerStatus');
		if (peer) {
			const text = peer.querySelector('.peer-status-text') || peer;
			text.textContent = online ? '3 人 · 在线' : label;
			peer.classList.remove('is-online', 'is-busy', 'is-offline');
			peer.classList.add(tone);
		}
	}

	run(action) {
		switch (action) {
			case 'floating':
				if (!enterFloating()) this.onToast('悬浮窗只在安卓宿主内可用');
				else this.onToast('正在进入悬浮窗…');
				break;
			case 'reload':
				if (!isNative() && !window.confirm('重新加载页面？')) return;
				reloadWebUi();
				break;
			case 'exit':
				if (!exitApp()) this.onToast('网页预览下请直接关闭标签页');
				break;
			default:
				break;
		}
	}

	// ==== 壁纸 ====

	applyWallpaper(url) {
		const element = document.getElementById('appWallpaper');
		if (!element) return;
		const source = url || readNativeText('getWallpaperUrl');
		if (source) element.style.backgroundImage = `url("${source}")`;
	}

	loadWallpapers() {
		const strip = document.getElementById('wallpaperStrip');
		if (!strip) return;
		const payload = parseJson(invoke('getWallpapers'), null);
		if (!payload || !Array.isArray(payload.items)) {
			strip.replaceChildren();
			this.appendWallpaperPicker(strip);
			return;
		}
		strip.replaceChildren();
		payload.items.forEach(item => {
			const cell = document.createElement('div');
			cell.className = 'wallpaper-cell';

			const button = document.createElement('button');
			button.type = 'button';
			button.className = 'wallpaper-item';
			button.classList.toggle('is-active', !!item.selected);
			button.dataset.key = item.key || '';

			const thumb = document.createElement('img');
			thumb.className = 'wallpaper-thumb';
			thumb.alt = item.label || '壁纸';
			thumb.src = item.previewUrl || (item.key
				? `/native/wallpaper?key=${encodeURIComponent(item.key)}`
				: '/native/wallpaper?key=');
			const label = document.createElement('span');
			label.className = 'wallpaper-label';
			label.textContent = item.label || '壁纸';
			button.append(thumb, label);
			button.addEventListener('click', () => this.selectWallpaper(item.key || ''));
			cell.appendChild(button);

			if (item.key) {
				const remove = document.createElement('button');
				remove.type = 'button';
				remove.className = 'wallpaper-remove';
				remove.setAttribute('aria-label', '删除这张壁纸');
				remove.innerHTML = '<i class="fas fa-xmark"></i>';
				remove.addEventListener('click', event => {
					event.stopPropagation();
					this.removeWallpaper(item.key);
				});
				cell.appendChild(remove);
			}
			strip.appendChild(cell);
		});
		this.appendWallpaperPicker(strip);
	}

	appendWallpaperPicker(strip) {
		const button = document.createElement('button');
		button.type = 'button';
		button.className = 'wallpaper-add';
		button.setAttribute('aria-label', '从相册添加壁纸');
		button.innerHTML = '<i class="fas fa-plus"></i>';
		button.addEventListener('click', () => {
			if (!isNative()) {
				this.onToast('网页预览下请在安卓应用内更换壁纸');
				return;
			}
			invoke('pickWallpaper');
		});
		strip.appendChild(button);
	}

	selectWallpaper(key) {
		if (!isNative()) return;
		const url = invoke('selectWallpaper', key);
		this.applyWallpaper(typeof url === 'string' ? url : '');
		this.loadWallpapers();
	}

	removeWallpaper(key) {
		if (!key || !isNative()) return;
		if (!window.confirm('删除这张壁纸？如果正在使用会回到默认壁纸。')) return;
		if (!invoke('deleteWallpaper', key)) return;
		this.applyWallpaper();
		this.loadWallpapers();
		this.onToast('壁纸已删除');
	}

	// ==== 连接 ====

	openConnection() {
		const config = parseJson(invoke('getConnectionConfig'), {});
		const backend = document.getElementById('connBackend');
		const relay = document.getElementById('connRelay');
		const key = document.getElementById('connKey');
		const remote = document.getElementById('connRemote');
		if (backend) backend.value = config.backend || '';
		if (relay) relay.value = config.relay || '';
		if (key) key.value = config.key || '';
		if (remote) remote.checked = !!config.remote;
		const probe = document.getElementById('connProbe');
		if (probe) {
			probe.hidden = true;
			probe.classList.remove('is-ok', 'is-error');
		}
	}

	saveConnection() {
		const backend = document.getElementById('connBackend')?.value.trim() || '';
		const relay = document.getElementById('connRelay')?.value.trim() || '';
		const key = document.getElementById('connKey')?.value || '';
		const remote = !!document.getElementById('connRemote')?.checked;
		if (!remote && !backend) {
			this.onToast('请填写局域网地址，或启用远程桥接');
			return;
		}
		if (remote && (!relay || !key)) {
			this.onToast('远程桥接需要同时填写中转地址与身份密钥');
			return;
		}
		if (!isNative()) {
			this.onToast('网页预览不会写入原生连接配置');
			return;
		}
		const saved = invoke('saveConnectionConfig', JSON.stringify({ backend, relay, key, remote }));
		if (!saved) {
			this.onToast('保存失败，请检查填写内容');
			return;
		}
		this.onToast('已保存，正在重连…');
		setTimeout(() => reloadWebUi(), 650);
	}

	testConnection() {
		const probe = document.getElementById('connProbe');
		if (probe) {
			probe.hidden = false;
			probe.classList.remove('is-ok', 'is-error');
			probe.textContent = '正在测试连接…';
		}
		if (!isNative()) {
			this.showProbe({ ok: false, detail: '网页预览无法探测安卓后端，请在应用内测试' });
			return;
		}
		const backend = document.getElementById('connBackend')?.value.trim() || '';
		const relay = document.getElementById('connRelay')?.value.trim() || '';
		const key = document.getElementById('connKey')?.value || '';
		const remote = !!document.getElementById('connRemote')?.checked;
		invoke('probeConnection', JSON.stringify({ backend, relay, key, remote }));
	}

	showProbe(result) {
		const probe = document.getElementById('connProbe');
		if (!probe) return;
		probe.hidden = false;
		probe.classList.toggle('is-ok', !!result.ok);
		probe.classList.toggle('is-error', !result.ok);
		probe.textContent = result.detail || (result.ok ? '连接成功' : '连接失败');
	}

	// ==== 缓存 ====

	openCache() {
		this.cache = true;
		this.loadCache();
	}

	buildCacheLimits() {
		const wrap = document.getElementById('cacheLimits');
		if (!wrap) return;
		wrap.textContent = '';
		CACHE_LIMITS.forEach(mb => {
			const button = document.createElement('button');
			button.type = 'button';
			button.dataset.limit = String(mb);
			button.textContent = mb >= 1024 ? `${mb / 1024} GB` : `${mb} MB`;
			button.addEventListener('click', () => this.setCacheLimit(mb));
			wrap.appendChild(button);
		});
	}

	loadCache() {
		const stats = parseJson(invoke('getCacheStats'), null);
		const entries = parseJson(invoke('getCacheEntries'), []);
		if (!stats) {
			this.renderCacheEmpty('仅安卓宿主可读取缓存');
			return;
		}
		const total = formatBytes(stats.total);
		const limit = formatBytes(stats.limit);
		document.getElementById('cacheTotal')?.replaceChildren(document.createTextNode(total));
		document.getElementById('cacheCount')?.replaceChildren(
			document.createTextNode(`${stats.count || 0} 项`));
		document.getElementById('cacheLimit')?.replaceChildren(
			document.createTextNode(`上限 ${limit}`));

		const percent = stats.limit ? Math.min(100, (stats.total / stats.limit) * 100) : 0;
		const meter = document.getElementById('cacheMeterFill');
		if (meter) {
			meter.style.width = `${percent.toFixed(1)}%`;
			meter.classList.toggle('is-over', percent >= 99);
		}

		const hint = document.getElementById('cacheHint');
		if (hint) hint.textContent = `已用 ${total} / ${limit}，超过上限后按最近使用时间淘汰。`;
		const settingsHint = document.getElementById('settingsCacheHint');
		if (settingsHint) settingsHint.textContent = `已用 ${total} / ${limit}`;

		this.renderCacheKinds(Array.isArray(stats.kinds) ? stats.kinds : []);
		this.renderCacheEntries(Array.isArray(entries) ? entries : []);

		document.querySelectorAll('#cacheLimits [data-limit]').forEach(button => {
			const mb = Number(button.dataset.limit);
			button.classList.toggle('is-active', Math.abs(mb - (stats.limitMb || 0)) < 1);
		});
	}

	renderCacheKinds(kinds) {
		const wrap = document.getElementById('cacheKinds');
		if (!wrap) return;
		wrap.textContent = '';
		kinds.forEach(kind => {
			const row = document.createElement('div');
			row.className = 'cache-kind';
			const icon = document.createElement('span');
			icon.className = 'cache-kind-icon';
			icon.innerHTML = `<i class="fas ${kind.kind === 'audio' ? 'fa-music'
				: kind.kind === 'video' ? 'fa-video' : kind.kind === 'image' ? 'fa-image'
					: 'fa-file'}"></i>`;
			const text = document.createElement('span');
			text.className = 'cache-kind-text';
			text.innerHTML = `<b>${kind.label}</b><small>${kind.count || 0} 项 · ${formatBytes(kind.bytes)}</small>`;
			const button = document.createElement('button');
			button.type = 'button';
			button.className = 'cache-kind-clear';
			button.textContent = '清理';
			button.disabled = !kind.count;
			button.addEventListener('click', () => this.clearCache(kind.kind));
			row.append(icon, text, button);
			wrap.appendChild(row);
		});
	}

	renderCacheEntries(entries) {
		const wrap = document.getElementById('cacheEntries');
		const empty = document.getElementById('cacheEmpty');
		if (!wrap) return;
		wrap.textContent = '';
		if (!entries.length) {
			if (empty) empty.hidden = false;
			return;
		}
		if (empty) empty.hidden = true;
		entries.forEach(entry => {
			const row = document.createElement('div');
			row.className = 'cache-entry';
			const previewable = entry.kind === 'image' || entry.kind === 'audio' || entry.kind === 'video';
			const previewUrl = entry.previewUrl
				|| `/native/cache?key=${encodeURIComponent(entry.key || '')}`;

			if (entry.kind === 'image') {
				const thumb = document.createElement('img');
				thumb.className = 'cache-entry-thumb';
				thumb.alt = entry.name || '缓存图片';
				thumb.loading = 'lazy';
				thumb.src = previewUrl;
				row.append(thumb);
			} else {
				const icon = document.createElement('span');
				icon.className = 'cache-entry-icon';
				icon.innerHTML = `<i class="fas ${entry.kind === 'audio' ? 'fa-music'
					: entry.kind === 'video' ? 'fa-video' : 'fa-file'}"></i>`;
				row.append(icon);
			}

			const text = document.createElement('span');
			text.className = 'cache-entry-text';
			const name = document.createElement('b');
			name.textContent = entry.name || entry.url || '缓存文件';
			const meta = document.createElement('small');
			meta.textContent = `${entry.label || entry.kind} · ${formatBytes(entry.size)}`;
			text.append(name, meta);
			row.append(text);

			if (previewable) {
				const preview = document.createElement('button');
				preview.type = 'button';
				preview.className = 'cache-entry-preview';
				preview.setAttribute('aria-label', '预览这条缓存');
				preview.innerHTML = '<i class="fas fa-eye"></i>';
				preview.addEventListener('click', event => {
					event.stopPropagation();
					this.previewCacheEntry(entry, previewUrl);
				});
				row.append(preview);
				row.addEventListener('click', () => this.previewCacheEntry(entry, previewUrl));
			}

			const remove = document.createElement('button');
			remove.type = 'button';
			remove.className = 'cache-entry-remove';
			remove.setAttribute('aria-label', '删除这条缓存');
			remove.innerHTML = '<i class="fas fa-xmark"></i>';
			remove.addEventListener('click', event => {
				event.stopPropagation();
				this.deleteCacheEntry(entry.key);
			});
			row.append(remove);
			wrap.appendChild(row);
		});
	}

	previewCacheEntry(entry, url) {
		const title = document.getElementById('cachePreviewTitle');
		const body = document.getElementById('cachePreviewBody');
		if (!body || !title) {
			this.onToast('当前环境无法打开预览');
			return;
		}
		title.textContent = entry.name || entry.url || '缓存预览';
		body.replaceChildren();
		if (entry.kind === 'image') {
			const image = document.createElement('img');
			image.alt = entry.name || '缓存图片';
			image.src = url;
			body.appendChild(image);
		} else if (entry.kind === 'audio') {
			const audio = document.createElement('audio');
			audio.controls = true;
			audio.preload = 'metadata';
			audio.src = url;
			body.appendChild(audio);
		} else if (entry.kind === 'video') {
			const video = document.createElement('video');
			video.controls = true;
			video.playsInline = true;
			video.preload = 'metadata';
			video.src = url;
			body.appendChild(video);
		} else {
			const empty = document.createElement('p');
			empty.className = 'cache-preview-empty';
			empty.textContent = '这条缓存没有可预览的媒体类型。';
			body.appendChild(empty);
		}
		window.lunarAndroidApp?.layers.open('cachePreview');
	}

	renderCacheEmpty(message) {
		document.getElementById('cacheTotal')?.replaceChildren(document.createTextNode('—'));
		document.getElementById('cacheCount')?.replaceChildren(document.createTextNode(message));
		document.getElementById('cacheKinds')?.replaceChildren();
		document.getElementById('cacheEntries')?.replaceChildren();
		document.getElementById('cacheEmpty')?.setAttribute('hidden', '');
	}

	setCacheLimit(mb) {
		if (!isNative()) return;
		if (!invoke('setCacheLimitMb', mb)) return;
		this.loadCache();
		this.onToast(`缓存上限已设为 ${mb >= 1024 ? `${mb / 1024} GB` : `${mb} MB`}`);
	}

	clearCache(kind) {
		if (!isNative()) return;
		const label = kind === 'all' ? '全部缓存' : '该类缓存';
		if (!window.confirm(`清空${label}？已缓存的文件需要重新下载。`)) return;
		if (invoke('clearCache', kind)) {
			this.loadCache();
			this.onToast(`已清空${label}`);
		}
	}

	deleteCacheEntry(key) {
		if (!key || !isNative()) return;
		if (!invoke('deleteCacheEntry', key)) return;
		this.loadCache();
	}

	// ==== 权限 ====

	openPermissions() {
		this.loadPermissions();
	}

	loadPermissions() {
		const state = parseJson(invoke('getPermissionState'), null);
		document.querySelectorAll('#permissionPage [data-state]').forEach(node => {
			const key = node.dataset.state;
			const granted = !!state?.[key];
			node.textContent = granted ? '已授权' : (state ? '未授权' : '仅安卓');
			node.classList.toggle('is-granted', granted);
			const row = node.closest('.permission-row');
			row?.classList.toggle('is-granted', granted);
			const button = row?.querySelector('[data-request]');
			if (button) button.disabled = granted || !state;
		});
	}

	requestPermission(name) {
		if (!isNative()) {
			this.onToast('网页预览下请在浏览器站点设置中授权');
			return;
		}
		invoke('requestPermission', name);
	}
}
