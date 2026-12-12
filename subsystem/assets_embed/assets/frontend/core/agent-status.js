/**
 * 星月智能 · 智能体运行状态（桌面端 / 移动端 / 安卓端共用）
 *
 * 消费状态点广播：
 *   {"type":"engine","data":{"type":"agent_status","payload":{"state":"thinking"}}}
 * 状态由智能体自己上报（engine/agentstatus），这里只做状态 → 文案的映射与一处轻量视图，
 * 不根据聊天消息、代码块或活动记录反推。
 *
 * 文案与 lunar.atlas_engine 的 actions 标签保持一致：人物引擎和聊天界面说的是同一件事，
 * 不能一边叫「思考中」另一边叫「正在想」。
 */

/** 状态名 → 界面文案；idle 不在表内，表示没有需要展示的运行状态 */
export const AGENT_STATE_LABELS = {
	thinking: '思考中',
	message: '发消息',
	drawing: '绘画中',
	storyboard: '分镜中',
	searching: '搜索中',
	screenshot: '截图中',
	sysop: '操作中',
	coding: '写代码',
	diary: '写日记',
	watching: '看视频',
	reading: '阅读中',
	music: '演奏中',
	dazing: '发呆',
	napping: '小憩',
	eating: '吃东西',
	forum: '逛论坛',
	lifted: '移动中'
};

/**
 * 状态名 → 展示文案
 * @param {string} state
 * @returns {string} 待机或未知状态返回空串
 */
export function agentStateLabel(state) {
	if (!state || state === 'idle') return '';
	return AGENT_STATE_LABELS[state] || '';
}

/**
 * 从 WS 帧里取出智能体状态
 * @param {{type?:string, data?:object}} frame
 * @returns {string} 非 agent_status 帧返回空串
 */
export function parseAgentStatus(frame) {
	const data = frame && (frame.data || frame);
	if (!data || data.type !== 'agent_status') return '';
	const state = data.payload && data.payload.state;
	return typeof state === 'string' ? state : '';
}

/**
 * 状态视图：把当前状态写进一个已有的状态栏元素。
 *
 * 两种落位方式，取决于宿主那一行的排版约束：
 *   - replace：整行由状态独占（桌面端 / 移动端的「N 人 · 成员」行），待机时还原原文
 *   - append：宿主行里已有连接状态，只在其后追加一段（安卓端顶栏）
 */
export class AgentStatusView {
	/**
	 * @param {Element|string} host 状态栏元素或选择器
	 * @param {{mode?:'replace'|'append'}} [options]
	 */
	constructor(host, options = {}) {
		this.host = typeof host === 'string' ? document.querySelector(host) : host;
		this.mode = options.mode === 'append' ? 'append' : 'replace';
		this.state = 'idle';
		this.idleHTML = '';
		this.node = null;
		if (!this.host) return;
		this.host.setAttribute('aria-live', 'polite');
		if (this.mode === 'append') {
			this.node = document.createElement('span');
			this.node.className = 'agent-status-label is-inline';
			this.node.hidden = true;
			this.host.appendChild(this.node);
		} else {
			this.idleHTML = this.host.innerHTML;
		}
	}

	/**
	 * 写入一次状态；重复状态不重复改 DOM
	 * @param {string} state
	 */
	set(state) {
		const label = agentStateLabel(state);
		const next = label ? state : 'idle';
		if (next === this.state && this.host) return;
		this.state = next;
		if (!this.host) return;

		if (!label) {
			this.host.removeAttribute('data-agent-state');
			this.host.classList.remove('is-agent-busy');
			if (this.mode === 'append') {
				this.node.hidden = true;
				this.node.textContent = '';
			} else {
				this.host.innerHTML = this.idleHTML;
			}
			return;
		}

		this.host.setAttribute('data-agent-state', state);
		this.host.classList.add('is-agent-busy');
		if (this.mode === 'append') {
			this.node.textContent = label;
			this.node.hidden = false;
		} else {
			const dot = document.createElement('i');
			dot.className = 'agent-status-dot';
			dot.setAttribute('aria-hidden', 'true');
			const text = document.createElement('span');
			text.className = 'agent-status-label';
			text.textContent = label;
			// 不用 replaceChildren：老 WebView（Chrome < 86）没有这个方法
			this.host.textContent = '';
			this.host.appendChild(dot);
			this.host.appendChild(text);
		}
	}

	/** 收尾：回到待机外观（连接断开、视图重建时用） */
	reset() {
		this.state = '';
		this.set('idle');
	}

	dispose() {
		if (this.node && this.node.parentNode) this.node.parentNode.removeChild(this.node);
		this.node = null;
		this.host = null;
	}
}
