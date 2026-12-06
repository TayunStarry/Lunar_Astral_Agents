/**
 * 星月智能 · 桌面端 / 移动端共享角色渲染器
 *
 * 读取 /config/read/general 的 system.character_renderer，
 * 按 atlas / bedrock / live2d / gif 选择 iframe 地址；非法或缺省回退 atlas。
 */
import { readGeneralConfig } from './api.js';

export const RENDERERS = ['atlas', 'bedrock', 'live2d', 'gif'];

/** 读取配置中的渲染器；失败或缺省返回 atlas */
export async function loadRendererChoice() {
	try {
		const config = await readGeneralConfig();
		const value = config && config.system ? config.system.character_renderer : null;
		return RENDERERS.includes(value) ? value : 'atlas';
	} catch {
		return 'atlas';
	}
}

/** 按渲染器选择 iframe 地址（WsBridge 未传 ws 参数时自动走同源代理） */
export function applyRendererFrame(frame, renderer = 'atlas') {
	if (!frame) return;
	const sources = {
		atlas: frame.dataset.srcAtlas,
		live2d: frame.dataset.srcLive2d,
		gif: frame.dataset.srcGif
	};
	const src = sources[renderer] || frame.dataset.src;
	if (!src) return;
	frame.src = `${src}&ws=${window.location.host}`;
}

/** 一次性完成「读配置 + 应用 iframe」，返回最终渲染器 */
export async function setupRendererFrame(frameOrId, renderer) {
	const frame = typeof frameOrId === 'string' ? document.getElementById(frameOrId) : frameOrId;
	const choice = renderer || await loadRendererChoice();
	applyRendererFrame(frame, choice);
	return choice;
}

/** 把人物引擎选择写回配置（YAML 由后端转换，前端只提交 JSON） */
export async function saveRendererChoice(renderer) {
	if (!RENDERERS.includes(renderer)) throw new Error(`未知的人物引擎：${renderer}`);
	const config = await readGeneralConfig();
	config.system = config.system || {};
	config.system.character_renderer = renderer;
	const response = await fetch('/config/write/general', {
		method: 'POST',
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify(config, null, 2)
	});
	if (!response.ok) {
		const message = await response.text();
		throw new Error(message || `保存失败（${response.status}）`);
	}
}
