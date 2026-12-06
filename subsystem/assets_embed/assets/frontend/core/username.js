/**
 * 星月智能 · 桌面端 / 移动端共享用户称呼
 *
 * 称呼属于浏览器身份：同一浏览器里桌面布局与移动布局是同一个人，
 * 切换布局不换号；不同浏览器（不同设备 / 不同浏览器）各存一份，互不覆盖。
 *
 * 头像不在这里保存：头像按用户名全局映射到 local_data/config/user.yaml 的 avatars 段，
 * 同一个名字在多端显示同一张图，不同名字各自一张。
 */
import { DEFAULT_USER_NAME, USER_NAME_STORAGE_KEY } from './constants.js';

export const USER_NAME_CHANGE_EVENT = 'lunar:user-name-change';

function readName(key) {
	try {
		const saved = localStorage.getItem(key);
		return saved && saved.trim() ? saved.trim() : '';
	} catch {
		return '';
	}
}

function writeName(key, value) {
	try {
		localStorage.setItem(key, value);
	} catch {
		// 存储不可用（隐私模式 / 配额）时仍让本次会话生效
	}
}

let cachedName = readName(USER_NAME_STORAGE_KEY);

function notify(name) {
	try {
		window.dispatchEvent(new CustomEvent(USER_NAME_CHANGE_EVENT, { detail: { name } }));
	} catch {
		// 事件系统不可用时忽略：调用方会自行刷新
	}
}

/** 读取本浏览器称呼；未设置返回空串 */
export function readUserName() {
	return cachedName;
}

/**
 * 保存本浏览器称呼（不影响其它浏览器）
 * @param {string} name
 * @returns {string} 生效称呼
 */
export function saveUserName(name) {
	const value = String(name || '').trim();
	if (!value) return '';
	cachedName = value;
	writeName(USER_NAME_STORAGE_KEY, value);
	notify(value);
	return value;
}

export class UserName {
	constructor(options = {}) {
		this.fallback = options.fallback || DEFAULT_USER_NAME;
		this.name = cachedName || this.fallback;
		window.addEventListener(USER_NAME_CHANGE_EVENT, event => {
			const name = event && event.detail && event.detail.name;
			if (name) this.name = name;
		});
	}

	/** 读取本浏览器已保存称呼；缺失时回落到默认称呼 */
	init() {
		this.name = readUserName() || this.fallback;
		return Promise.resolve(this.name);
	}

	/** 当前称呼 */
	get() {
		return this.name;
	}

	/** 发送给月华的用户名前缀（与 QQ 适配器入站格式一致） */
	prefix() {
		return `[用户: ${this.name}]: `;
	}
}
