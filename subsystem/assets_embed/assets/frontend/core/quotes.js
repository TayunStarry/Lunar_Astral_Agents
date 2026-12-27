/**
 * 星月智能 · 消息引用快照与预览（访客端 / 安卓端共用）
 *
 * 快照随 user 消息的 quote 内容块发给服务端，作为模型上下文与气泡引用块来源；
 * 主控端有自己的多选引用模型，不依赖本模块。
 */

import { stripDisplayPrefix } from './avatar.js';

/** 单条消息最多同时引用的条数 */
export const MAX_QUOTED_MESSAGES = 5;

/**
 * 构造一条被引用消息的快照
 *
 * @param {object} record 原始消息记录
 * @param {{name?:string}} [identity] 解析后的发送身份
 * @param {string} [fallbackSelfName] 解析不到发送者时自己消息的称呼
 */
export function quoteSnapshotOf(record, identity, fallbackSelfName = '我') {
	if (!record) return null;
	const audio = (record.attachments || []).find(
		item => item && item.type === 'audio' && (item.handle || item.text || item.src)
	);
	return {
		id: record.id || '',
		role: record.role || 'assistant',
		sender: (identity && identity.name) || (record.role === 'user' ? fallbackSelfName : '月华'),
		content: stripDisplayPrefix(record.content || '', record.role),
		categories: Array.isArray(record.categories) ? record.categories : [],
		audio_handle: (audio && audio.handle) || record.audioHandle || '',
		text: (audio && audio.text) || ''
	};
}

/** 引用预览：语音转写 → 正文 → 媒体类型 */
export function quotePreview(quote, limit = 60) {
	if (!quote) return '[消息]';
	if (quote.text) return `[语音] ${quote.text}`;
	const content = String(quote.content || '').replace(/\s+/g, ' ').trim();
	if (content) {
		const runes = Array.from(content);
		return runes.length > limit ? `${runes.slice(0, limit).join('')}…` : content;
	}
	const categories = Array.isArray(quote.categories) ? quote.categories : [];
	if (categories.includes('image')) return '[图片]';
	if (categories.includes('video')) return '[视频]';
	if (categories.includes('voice')) return '[语音]';
	if (categories.includes('music')) return '[音乐]';
	if (categories.includes('file')) return '[文件]';
	return '[消息]';
}