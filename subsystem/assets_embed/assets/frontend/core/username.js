/**
 * 星月智能 · 主控端 / 访客端共享用户称呼
 *
 * 称呼属于浏览器身份：同一浏览器里主控端与访客端是同一个人，
 * 切换前端不换号；不同浏览器（不同设备 / 不同浏览器）各存一份，互不覆盖。
 *
 * 头像不在这里保存：头像按用户名全局映射到 local_data/config/user.yaml 的 avatars 段，
 * 同一个名字在多端显示同一张图，不同名字各自一张。
 */
import { DEFAULT_USER_NAME, USER_NAME_STORAGE_KEY } from './constants.js';

export const USER_NAME_CHANGE_EVENT = 'lunar:user-name-change';

/** 用户名最大字符数（按 Unicode 码点计，与后端 textutil.MaxUserNameRunes 一致） */
export const MAX_USER_NAME_RUNES = 32;

/** 会破坏 `[用户: 名字]: ` 前缀语法或路径的非法字符（与后端 textutil 一致） */
const INVALID_USER_NAME = /[\[\]:：\\/:*?"<>|\u0000-\u001f\u007f]/;

/** 判断去掉首尾空白后的用户名是否合法 */
export function isValidUserName(value) {
	const name = String(value ?? '').trim();
	if (!name || Array.from(name).length > MAX_USER_NAME_RUNES) return false;
	if (name === '.' || name === '..') return false;
	return !INVALID_USER_NAME.test(name);
}

/** 合法用户名原样返回；空值或不合规统一回落到默认用户名 */
export function normalizeUserName(value, fallback = DEFAULT_USER_NAME) {
	const name = String(value ?? '').trim();
	return isValidUserName(name) ? name : (fallback || DEFAULT_USER_NAME);
}

function readName(key) {
	try {
		const saved = localStorage.getItem(key);
		if (!saved) return '';
		const value = saved.trim();
		return isValidUserName(value) ? value : '';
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
	const raw = String(name || '').trim();
	if (!raw) return '';
	const value = normalizeUserName(raw);
	cachedName = value;
	writeName(USER_NAME_STORAGE_KEY, value);
	notify(value);
	return value;
}

export class UserName {
	constructor(options = {}) {
		this.fallback = normalizeUserName(options.fallback);
		this.name = normalizeUserName(cachedName || this.fallback);
		window.addEventListener(USER_NAME_CHANGE_EVENT, event => {
			const name = event && event.detail && event.detail.name;
			if (name) this.name = normalizeUserName(name, this.fallback);
		});
	}

	/** 读取本浏览器已保存称呼；缺失时回落到默认称呼 */
	init() {
		this.name = normalizeUserName(readUserName() || this.fallback);
		return Promise.resolve(this.name);
	}

	/** 当前称呼 */
	get() {
		return normalizeUserName(this.name, this.fallback);
	}

	/** 发送给月华的用户名前缀（与 QQ 适配器入站格式一致，非法称呼回落默认） */
	prefix() {
		return `[用户: ${this.get()}]: `;
	}
}
