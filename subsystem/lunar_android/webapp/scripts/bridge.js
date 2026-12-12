/**
 * 星月智能 · 安卓端 — 原生桥
 *
 * 网页端在浏览器里也能完整运行：没有 LunarAndroid 时，所有原生能力
 * 统一降级为可解释的提示；调用点不需要各自判断运行环境。
 *
 * 原生侧只需暴露这些方法（见 WebUiActivity）：
 *   getConnectionConfig / saveConnectionConfig / probeConnection
 *   getPermissionState / requestPermission / openAppSettings
 *   getCacheStats / getCacheEntries / setCacheLimitMb / clearCache / deleteCacheEntry
 *   getWallpaperUrl / getWallpapers / pickWallpaper / selectWallpaper / deleteWallpaper
 *   enterFloating / reloadWebUi / exitApp
 *   setVoiceState / setAgentState / vibrate / openExternal
 *   getServerAddress / getVersionName
 *   hasUserName / getUserName / setUserName
 */

const native = window.LunarAndroid || null;

/** 当前是否运行在安卓 WebView 宿主内 */
export function isNative() {
	return !!native;
}

/** 原生桥对象（可能为 null） */
export function bridge() {
	return native;
}

/**
 * 调用原生方法；不存在或抛错时返回 undefined，不阻断页面逻辑。
 * @param {string} name
 * @param {...any} args
 */
export function invoke(name, ...args) {
	if (!native || typeof native[name] !== 'function') return undefined;
	try {
		return native[name](...args);
	} catch (error) {
		console.warn(`[android] 原生调用失败：${name}`, error);
		return undefined;
	}
}

/** 读取文本型原生信息（版本号 / 服务地址） */
export function readNativeText(name) {
	const value = invoke(name);
	return typeof value === 'string' ? value.trim() : '';
}

/** 轻触反馈：优先原生振动，其次 WebView 的 vibrate */
export function haptic(ms = 8) {
	if (isNative()) {
		invoke('vibrate', ms);
		return;
	}
	if (navigator.vibrate) navigator.vibrate(ms);
}

/** 打开外部链接：原生宿主走系统浏览器，浏览器里走新标签页 */
export function openExternal(url) {
	const target = String(url || '').trim();
	if (!target) return;
	if (isNative()) {
		invoke('openExternal', target);
		return;
	}
	window.open(target, '_blank', 'noopener');
}

/** 进入悬浮窗；无原生宿主时返回 false，由调用方给出提示 */
export function enterFloating() {
	if (!isNative()) return false;
	invoke('enterFloating');
	return true;
}

/** 打开系统应用设置（麦克风等权限） */
export function openAppSettings() {
	if (!isNative()) return false;
	invoke('openAppSettings');
	return true;
}

/** 重新加载 WebView */
export function reloadWebUi() {
	if (isNative()) {
		invoke('reloadWebUi');
		return;
	}
	window.location.reload();
}

/** 退出应用 */
export function exitApp() {
	if (isNative()) {
		invoke('exitApp');
		return true;
	}
	return false;
}
