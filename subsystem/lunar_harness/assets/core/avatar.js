/**
 * 星月智能 · 三端共享头像与群聊成员模块
 *
 * 职责：
 * - 群聊成员与头像来源（月华 / 琉璃 / 用户 / QQ 外部用户）
 * - 用户自定义头像：选择图片 → 压缩为 160px 方图 → 上传到本地文件 →
 *   写回后端「用户名 → 图片地址」映射（local_data/config/user_avatars.yaml）
 * - 默认头像“让月华绘制”：调用本项目 36789 端口的扩散生成入口（/generate + /generate/wait）
 * - 统一头像选择弹窗（QQNT 风格，三端复用），用户称呼也在这里设置
 *
 * 说明：称呼与本地头像缓存都属于当前浏览器（桌面布局与移动布局共用一份），
 * 切换布局不换身份；头像地址按用户名全局映射，同名多端同一张图。
 * 绘制入口是真实后端能力，受 config.AllowDiffusion 控制，未启用或队列繁忙时明确返回错误。
 */
import { readUserName, saveUserName } from './username.js';
import { writeHashedFile } from './files.js';
import { DRAWN_AVATAR_STORAGE_PREFIX, USER_AVATAR_STORAGE_KEY } from './constants.js';

const MAX_EDGE = 160;

/** 群聊固定成员 */
export const GROUP_NAME = '星月智能';

/** 成员定义：默认头像使用后端内嵌图标（assets/icons 经 go:embed 提供，前端不再保留副本） */
export const MEMBERS = [
	{ id: 'lunar', name: '月华', title: '姐姐 · 主理人', avatar: '/assets/icon/icon_lunar.ico' },
	{ id: 'crystal', name: '琉璃', title: '妹妹 · 领航员', avatar: '/assets/icon/icon_crystal.ico' }
];

/** 助手默认头像（后端内嵌图标，离线可用） */
export const ASSISTANT_AVATAR = MEMBERS[0].avatar;

/* ===== 存储 ===== */

/** 用户自定义头像（data URL）；未设置返回空串 */
export function getUserAvatar() {
	try {
		return localStorage.getItem(USER_AVATAR_STORAGE_KEY) || '';
	} catch {
		return '';
	}
}

/** 写入自定义头像；失败（隐私模式 / 配额）返回 false */
export function setUserAvatar(dataUrl) {
	try {
		if (dataUrl) localStorage.setItem(USER_AVATAR_STORAGE_KEY, dataUrl);
		else localStorage.removeItem(USER_AVATAR_STORAGE_KEY);
		notifyChange();
		return true;
	} catch {
		return false;
	}
}

/** 恢复默认头像：同时清掉自选图与绘制图，否则展示时会回落到旧的绘制头像 */
export function clearUserAvatar() {
	return setUserAvatar('');
}

/** 清除某个键的绘制头像缓存（默认清用户自己的） */
export function clearDrawnAvatar(key = 'user') {
	try {
		localStorage.removeItem(DRAWN_AVATAR_STORAGE_PREFIX + key);
	} catch {
		// 存储不可用时忽略：仍需通知界面刷新
	}
	notifyChange();
}

function notifyChange() {
	try {
		window.dispatchEvent(new CustomEvent('lunar:avatar-change'));
	} catch {
		// 事件系统不可用时忽略：调用方会自行刷新
	}
}

/* ===== 默认头像 ===== */

function escapeXml(text) {
	return String(text || '').replace(/[&<>"']/g, ch => ({
		'&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&apos;'
	}[ch]));
}

/**
 * 按称呼生成渐变首字头像（data URL）
 * 同一称呼永远得到同一颜色，便于在群聊里快速辨认不同发言者。
 */
export function defaultInitialAvatar(name = '我', { neutral = false } = {}) {
	const label = String(name || '我').trim().slice(0, 1) || '我';
	let hash = 0;
	for (const ch of String(name || '我')) hash = (hash * 31 + ch.codePointAt(0)) % 360;
	const hue = hash;
	const from = neutral ? `hsl(${hue},18%,72%)` : `hsl(${hue},82%,68%)`;
	const to = neutral ? `hsl(${(hue + 18) % 360},16%,58%)` : `hsl(${(hue + 42) % 360},78%,56%)`;
	const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="128" height="128" viewBox="0 0 128 128">
<defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1">
<stop offset="0" stop-color="${from}"/><stop offset="1" stop-color="${to}"/>
</linearGradient></defs>
<rect width="128" height="128" rx="36" fill="url(#g)"/>
<text x="64" y="82" font-family="PingFang SC,Microsoft YaHei,sans-serif" font-size="58" font-weight="600"
 fill="#ffffff" text-anchor="middle">${escapeXml(label)}</text>
</svg>`;
	return 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg);
}

/** 兼容旧调用：用户默认头像 */
export function defaultUserAvatar(name = '我') {
	return defaultInitialAvatar(name);
}

/* ===== 绘制头像（真实后端：/generate + /generate/wait） ===== */

/** 读取已缓存的绘制头像地址 */
export function getDrawnAvatar(key) {
	try {
		return localStorage.getItem(DRAWN_AVATAR_STORAGE_PREFIX + key) || '';
	} catch {
		return '';
	}
}

function saveDrawnAvatar(key, url) {
	try {
		localStorage.setItem(DRAWN_AVATAR_STORAGE_PREFIX + key, url);
	} catch {
		// 配额不足时仅本次会话生效
	}
	notifyChange();
}

let drawChain = Promise.resolve();

let avatarDefaultsPromise = null;

/**
 * 读取头像绘制的默认正 / 负面提示词（同一页面只请求一次）
 *
 * 默认词由后端从 prompts/avatarPortrait.md 提供，前端不再保留副本；
 * 读取失败返回 null，由弹窗提示用户手动填写，而不是改用写死的兜底词。
 *
 * @returns {Promise<{positive:string, negative:string}|null>}
 */
function loadAvatarDefaults() {
	if (!avatarDefaultsPromise) {
		avatarDefaultsPromise = fetch('/avatar/defaults')
			.then(response => (response.ok ? response.json() : null))
			.catch(() => null)
			.then(data => {
				if (!data || (!data.positive && !data.negative)) {
					avatarDefaultsPromise = null;
					return null;
				}
				return data;
			});
	}
	return avatarDefaultsPromise;
}

/**
 * 请求本地扩散服务绘制一张方形头像
 * @param {string} prompt 正向提示词
 * @param {string} negativePrompt 负向提示词（来自弹窗输入框，可为空）
 * @returns {Promise<{ok:boolean, url?:string, error?:string}>}
 */
export function drawAvatar(prompt, negativePrompt = '') {
	// 串行执行：显存优先，避免并发排队把队列打满
	const job = drawChain.then(() => requestGenerate(prompt, negativePrompt));
	drawChain = job.catch(() => {});
	return job;
}

async function requestGenerate(prompt, negativePrompt) {
	const controller = new AbortController();
	const timer = setTimeout(() => controller.abort(), 240000);
	try {
		const response = await fetch('/generate', {
			method: 'POST',
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({
				prompt,
				// 负面词与正词同源：都由弹窗按后端默认词预填，用户可改
				negative_prompt: negativePrompt,
				batch_size: 1,
				width: 512,
				height: 512,
				steps: 24,
				cfg_scale: 6,
				allow_super_resolution: false
			}),
			signal: controller.signal
		});
		if (!response.ok) {
			return { ok: false, error: await readableError(response) };
		}
		const queued = await response.json();
		if (!queued || !queued.task_id) return { ok: false, error: '任务未进入队列' };
		return await waitGenerate(queued.task_id, controller.signal);
	} catch (error) {
		return { ok: false, error: error && error.name === 'AbortError' ? '绘制超时' : '绘制请求失败' };
	} finally {
		clearTimeout(timer);
	}
}

async function waitGenerate(taskId, signal) {
	const response = await fetch('/generate/wait?task_id=' + encodeURIComponent(taskId), { signal });
	if (!response.ok) {
		return { ok: false, error: await readableError(response) };
	}
	const contentType = response.headers.get('content-type') || '';
	if (contentType.includes('application/json')) {
		return parseTaskResult(await response.json());
	}
	// SSE：逐行读取，取最后一个 data 事件
	const reader = response.body.getReader();
	const decoder = new TextDecoder();
	let buffer = '';
	let last = null;
	while (true) {
		const { value, done } = await reader.read();
		if (done) break;
		buffer += decoder.decode(value, { stream: true });
		const chunks = buffer.split('\n\n');
		buffer = chunks.pop() || '';
		for (const chunk of chunks) {
			const line = chunk.split('\n').find(item => item.startsWith('data:'));
			if (!line) continue;
			try {
				last = JSON.parse(line.slice(5).trim());
			} catch {
				// 忽略心跳与非 JSON 事件
			}
		}
	}
	return last ? parseTaskResult(last) : { ok: false, error: '未收到绘制结果' };
}

function parseTaskResult(data) {
	if (!data) return { ok: false, error: '绘制结果为空' };
	if (data.status === 'failed') return { ok: false, error: data.error || '绘制失败' };
	if (!data.read_path) return { ok: false, error: '绘制结果缺少图片地址' };
	return { ok: true, url: data.read_path };
}

async function readableError(response) {
	try {
		const text = await response.text();
		if (!text) return `HTTP ${response.status}`;
		return text.trim().slice(0, 120);
	} catch {
		return `HTTP ${response.status}`;
	}
}

/* ===== 后端头像映射（local_data/config/user_avatars.yaml） ===== */

/** 映射端点：GET 读取 / PUT 写入 / DELETE 删除（见 engine/persistence/httpapi/user_avatars.go） */
const AVATAR_MAP_ENDPOINT = '/avatar/users';

/**
 * 头像图片专用目录
 *
 * 不写 multimedia/：那里的媒体会被句柄回收器按调用积分清理，而映射只存地址、
 * 不持有句柄引用，头像图会被当成无人使用的媒体删掉。avatars/ 不属于内容仓库
 * 任何存储根，不参与扫描与回收（依据见 engine/avatar/images.go）。
 */
const AVATAR_IMAGE_PREFIX = 'avatars/';

/** 用户名 → 头像地址；未定义的用户名不在表中 */
let avatarMap = Object.create(null);
let avatarMapPromise = null;

/** 用后端返回的映射表替换本地缓存，并通知已渲染的头像重绘 */
function applyAvatarMap(source) {
	const next = Object.create(null);
	if (source && typeof source === 'object') {
		for (const [name, url] of Object.entries(source)) {
			const key = String(name || '').trim();
			const value = typeof url === 'string' ? url.trim() : '';
			if (key && value) next[key] = value;
		}
	}
	avatarMap = next;
	avatarMapPromise = Promise.resolve(avatarMap);
	// 映射变化后通知已渲染的气泡与侧栏头像重绘
	notifyChange();
	return avatarMap;
}

/**
 * 读取后端「用户名 → 头像地址」映射（同一页面默认只请求一次）
 *
 * 映射由 local_data/config/user_avatars.yaml 定义，手机与电脑读到同一份，
 * 因此同一个用户名在三端展示同一张头像。没有定义的用户名不进入映射，
 * 展示时仍走原有的首字头像 / 群成员图标。
 *
 * @param {boolean} [force] 是否强制重新请求
 * @returns {Promise<Object<string,string>>}
 */
export function loadAvatarMap(force = false) {
	if (avatarMapPromise && !force) return avatarMapPromise;
	avatarMapPromise = fetch(AVATAR_MAP_ENDPOINT)
		.then(response => (response.ok ? response.json() : null))
		.catch(() => null)
		.then(payload => applyAvatarMap(payload && payload.success && payload.data && payload.data.avatars));
	return avatarMapPromise;
}

/** 查询用户名在后端映射里定义的头像地址；未定义返回空串 */
export function definedAvatar(name) {
	return avatarMap[String(name || '').trim()] || '';
}

/** 解析映射接口返回体；失败时抛出可读错误 */
async function readAvatarMapResponse(response) {
	if (!response.ok) throw new Error(await readableError(response));
	const payload = await response.json().catch(() => null);
	if (!payload || !payload.success) {
		throw new Error((payload && payload.error) || '头像映射写入失败');
	}
	return payload.data && payload.data.avatars;
}

/**
 * 写回「用户名 → 头像地址」映射（url 为空等价于删除）
 * @param {string} name
 * @param {string} url
 */
async function putAvatarMapping(name, url) {
	const response = await fetch(AVATAR_MAP_ENDPOINT, {
		method: 'PUT',
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify({ name, url })
	});
	applyAvatarMap(await readAvatarMapResponse(response));
}

/** 删除后端映射中该用户名的记录 */
async function deleteAvatarMapping(name) {
	const response = await fetch(`${AVATAR_MAP_ENDPOINT}?name=${encodeURIComponent(name)}`, {
		method: 'DELETE'
	});
	applyAvatarMap(await readAvatarMapResponse(response));
}

/**
 * 上传压缩后的头像图片，并写回映射
 *
 * 复用共享的 /file/write 能力（内容哈希命名），不另造文件接口；
 * 返回后端映射中保存的图片地址。
 *
 * @param {string} name
 * @param {string} dataUrl 压缩后的方形头像
 * @returns {Promise<string>}
 */
async function uploadAvatarMapping(name, dataUrl) {
	const blob = await (await fetch(dataUrl)).blob();
	const ext = blob.type === 'image/png' ? '.png' : '.jpg';
	const file = new File([blob], `avatar${ext}`, { type: blob.type || 'image/jpeg' });
	const uploaded = await writeHashedFile(file, { overwrite: true, prefix: AVATAR_IMAGE_PREFIX });
	await putAvatarMapping(name, uploaded.url);
	return uploaded.url;
}

// 页面加载即取一次映射：晚到的定义由 lunar:avatar-change 触发界面刷新
loadAvatarMap();

/* ===== 头像解析 ===== */

/** 是否群内固定成员（月华 / 琉璃） */
export function memberByName(name) {
	return MEMBERS.find(item => item.name === name) || null;
}

/**
 * 解析一条消息的展示身份
 *
 * 头像顺序：后端映射（user_avatars.yaml）定义优先；未定义的群成员用内嵌图标，
 * 自己用本地自选 / 绘制头像，其他用户名回落到首字头像。
 *
 * @param {{role?:string, sender?:string, content?:string}} message
 * @param {string} selfName 当前用户称呼
 * @returns {{name:string, avatar:string, sourceGroup:string, kind:'lunar'|'crystal'|'self'|'human'}}
 */
export function resolveMessageIdentity(message, selfName = '我') {
	const { sender, sourceGroup, content } = parseSenderPrefix(message);
	const name = sender || (message.role === 'assistant' ? MEMBERS[0].name : (selfName || '我'));
	const mapped = definedAvatar(name);
	if (name === MEMBERS[0].name) {
		return { name, avatar: mapped || MEMBERS[0].avatar, sourceGroup, kind: 'lunar' };
	}
	if (name === MEMBERS[1].name) {
		return { name, avatar: mapped || MEMBERS[1].avatar, sourceGroup, kind: 'crystal' };
	}
	if (name === (selfName || '我')) {
		return {
			name,
			avatar: mapped || getUserAvatar() || getDrawnAvatar('user') || defaultInitialAvatar(name),
			sourceGroup,
			kind: 'self'
		};
	}
	return {
		name,
		avatar: mapped || defaultInitialAvatar(name, { neutral: true }),
		sourceGroup,
		kind: 'human'
	};
}

/**
 * 解析一条消息的发言人名称（引用块 / 引用条等只需名称的场景）
 *
 * 助手消息的 sender 可能为空（默认人格月华），也可能由服务端显式给出（琉璃），
 * 旧数据还可能是正文里的 `[用户: 琉璃]:` 前缀。统一按消息实际发言人解析，
 * 不再一律回落到默认人格名。
 *
 * @param {{role?:string, sender?:string, content?:string}} message
 * @param {string} selfName 当前用户称呼
 * @returns {string}
 */
export function resolveSenderName(message, selfName = '我') {
	return resolveMessageIdentity(message, selfName).name;
}

/**
 * 去掉助手正文开头的自称前缀（如「琉璃：」）
 *
 * 服务端会给琉璃回复加名字前缀，用于月华的上下文区分；界面已有发言人
 * 标识，气泡正文里再出现一次名字属于冗余。用户自己打的文字不做处理。
 */
function stripSpeakerLabel(content, role) {
	if (role === 'user') return content;
	for (const member of MEMBERS) {
		const pattern = new RegExp(`^\\s*${member.name}\\s*[:：]\\s*`);
		if (pattern.test(content)) return content.replace(pattern, '');
	}
	return content;
}

/** 从内容前缀解析 QQ 来源：[群聊: X][用户: Y]: 正文 */
export function parseSenderPrefix(message) {
	const raw = String(message.content || '');
	const match = raw.match(/^\s*(?:\[群聊[:：]\s*([^\]]*)\])?\s*\[用户[:：]\s*([^\]]*)\]\s*[:：]\s*/);
	if (match) {
		return {
			sender: (message.sender || match[2] || '').trim(),
			sourceGroup: (match[1] || '').trim(),
			content: stripSpeakerLabel(raw.slice(match[0].length), message.role)
		};
	}
	return {
		sender: (message.sender || '').trim(),
		sourceGroup: '',
		content: stripSpeakerLabel(raw, message.role)
	};
}

/**
 * 展示层剥离正文前缀（桌面与移动共用）
 *
 * 服务端给两套人格的正式回复都加了 `[用户: 月华]:` / `[用户: 琉璃]:` 前缀
 * （与 QQ 适配器一致），旧数据则是「琉璃：正文」；两种都要去掉，只留正文。
 * 角色为 user 时只剥方括号前缀，用户自己打的「月华：」不处理。
 */
export function stripDisplayPrefix(content, role) {
	return parseSenderPrefix({ content, role }).content;
}

/** 按角色取头像地址（兼容旧调用）：后端映射定义优先，未定义沿用原逻辑 */
export function avatarFor(role = 'assistant', userName = '我') {
	const name = role === 'user' ? (userName || '我') : MEMBERS[0].name;
	const mapped = definedAvatar(name);
	if (mapped) return mapped;
	if (role === 'user') return getUserAvatar() || getDrawnAvatar('user') || defaultInitialAvatar(userName);
	return ASSISTANT_AVATAR;
}

/**
 * 把头像应用到图片节点
 * @param {HTMLImageElement|null} img
 * @param {'user'|'assistant'|'lunar'|'crystal'} role
 * @param {string} userName
 */
export function applyAvatarImage(img, role, userName) {
	if (!img) return;
	if (role === 'crystal') {
		img.src = definedAvatar(MEMBERS[1].name) || MEMBERS[1].avatar;
		img.alt = MEMBERS[1].name;
		return;
	}
	img.src = avatarFor(role, userName);
	img.alt = role === 'user' ? (userName || '我') : MEMBERS[0].name;
}

/* ===== 选择弹窗 ===== */

/**
 * 打开用户设置弹窗（头像来源与称呼）
 * @param {{name?:string, title?:string}} [options]
 * @returns {Promise<string>} 关闭后返回当前生效的头像地址
 */
export function openAvatarPicker(options = {}) {
	const name = options.name || '我';
	let displayName = readUserName() || name;
	return new Promise(resolve => {
		const mask = document.createElement('div');
		mask.className = 'qq-modal-mask';
		mask.innerHTML = `
			<div class="qq-modal qq-avatar-modal" role="dialog" aria-modal="true" aria-labelledby="qqAvatarTitle">
				<header class="qq-modal-head">
					<h2 id="qqAvatarTitle">${escapeXml(options.title || '用户设置')}</h2>
					<button class="qq-iconbtn qq-modal-close" type="button" title="关闭">
						<i class="fas fa-xmark"></i>
					</button>
				</header>
				<div class="qq-modal-body qq-avatar-body">
					<img class="qq-avatar-preview" alt="头像预览">
					<label class="qq-avatar-name">
						<span>我的称呼</span>
						<input class="qq-avatar-name-input" type="text" maxlength="24" placeholder="用于对话与消息气泡"
							autocomplete="nickname">
					</label>
					<section class="qq-avatar-section">
						<h3 class="qq-avatar-section-title">头像来源</h3>
						<div class="qq-avatar-choices">
							<button class="qq-avatar-choice" type="button" data-act="pick">
								<i class="fas fa-image"></i><span>选择图片</span>
							</button>
							<button class="qq-avatar-choice" type="button" data-act="draw">
								<i class="fas fa-wand-magic-sparkles"></i><span>让月华绘制</span>
							</button>
						</div>
						<button class="qq-avatar-reset" type="button" data-act="reset">
							<i class="fas fa-rotate-left"></i><span>恢复默认头像</span>
						</button>
					</section>
					<section class="qq-avatar-draw" hidden>
						<div class="qq-avatar-draw-head">
							<h3 class="qq-avatar-section-title">绘制提示词</h3>
							<p class="qq-avatar-draw-hint">默认值来自后端提示词目录，可直接修改</p>
						</div>
						<label class="qq-avatar-field" for="qqAvatarPositive">
							<span>正面提示词</span>
							<textarea id="qqAvatarPositive" class="qq-avatar-prompt" rows="3" maxlength="600"
								placeholder="默认正面提示词读取中…"></textarea>
						</label>
						<label class="qq-avatar-field" for="qqAvatarNegative">
							<span>负面提示词</span>
							<textarea id="qqAvatarNegative" class="qq-avatar-prompt" rows="2" maxlength="600"
								placeholder="默认负面提示词读取中…"></textarea>
						</label>
						<div class="qq-avatar-draw-actions">
							<button class="qq-btn" type="button" data-act="cancel">收起</button>
							<button class="qq-btn" type="button" data-act="retry" hidden>重试</button>
							<button class="qq-btn primary" type="button" data-act="start">开始绘制</button>
						</div>
					</section>
					<p class="qq-avatar-status" role="status" aria-live="polite" hidden></p>
					<input type="file" accept="image/*" hidden>
				</div>
				<footer class="qq-modal-foot">
					<button class="qq-btn primary" type="button" data-act="done">完成</button>
				</footer>
			</div>`;
		document.body.appendChild(mask);

		const preview = mask.querySelector('.qq-avatar-preview');
		const status = mask.querySelector('.qq-avatar-status');
		const drawSection = mask.querySelector('.qq-avatar-draw');
		const drawChoice = mask.querySelector('[data-act="draw"]');
		const pickChoice = mask.querySelector('[data-act="pick"]');
		const startBtn = mask.querySelector('[data-act="start"]');
		const retryBtn = mask.querySelector('[data-act="retry"]');
		const positiveInput = mask.querySelector('#qqAvatarPositive');
		const negativeInput = mask.querySelector('#qqAvatarNegative');
		const fileInput = mask.querySelector('input[type="file"]');
		const nameInput = mask.querySelector('.qq-avatar-name-input');
		nameInput.value = displayName;
		// savedName 是本浏览器已保存的称呼（localStorage）；空串表示尚未保存过
		let savedName = readUserName();
		// 后端映射优先；本地自选 / 绘制缓存只作临时回退
		let current = definedAvatar(displayName) || getUserAvatar() || getDrawnAvatar('user') || '';
		let saved = current;
		let drawing = false;

		const refresh = () => {
			preview.src = current || definedAvatar(displayName) || defaultInitialAvatar(displayName);
			preview.classList.toggle('is-default', !current);
		};
		refresh();

		const setStatus = (text, isError = false) => {
			status.textContent = text;
			status.hidden = !text;
			status.classList.toggle('is-error', isError);
		};

		/** 预先取回后端默认提示词并填进输入框；失败时不写死兜底词，让用户手动填写 */
		const fillDefaultPrompts = async () => {
			if (positiveInput.value || negativeInput.value) return;
			const defaults = await loadAvatarDefaults();
			if (!defaults) {
				setStatus('默认提示词读取失败，请手动填写后开始绘制', true);
				return;
			}
			positiveInput.value = defaults.positive || '';
			negativeInput.value = defaults.negative || '';
		};

		const showDrawPanel = () => {
			drawSection.hidden = false;
			drawChoice.classList.add('is-active');
			pickChoice.classList.remove('is-active');
			setStatus('');
			fillDefaultPrompts();
		};

		const hideDrawPanel = () => {
			drawSection.hidden = true;
			drawChoice.classList.remove('is-active');
			pickChoice.classList.remove('is-active');
			setStatus('');
		};

		/**
		 * 保存称呼：写本浏览器存储后生效
		 *
		 * 称呼按浏览器保存一份（桌面布局与移动布局共用），不影响其它浏览器。
		 * 旧实现只比较输入框与当前值，输入事件已经改过 displayName，导致永远判定
		 * 「未变化」而从不保存。这里以 savedName（已保存值）为基准。
		 */
		const commitName = async () => {
			const value = nameInput.value.trim() || displayName;
			if (!value) return displayName;
			if (value === savedName) {
				displayName = value;
				return value;
			}
			let committed;
			try {
				committed = await saveUserName(value);
			} catch (error) {
				displayName = value;
				setStatus(`称呼保存失败：${error.message}`, true);
				throw error;
			}
			const previous = savedName;
			savedName = committed;
			displayName = committed;
			nameInput.value = committed;
			// 旧称呼对应的本地头像缓存不再适用于新名字；不迁移后端映射，
			// 否则会把本浏览器头像写到别人的同名条目上。新名字已有映射时按映射展示。
			if (previous && previous !== committed) {
				clearUserAvatar();
				clearDrawnAvatar('user');
			}
			current = definedAvatar(committed) || '';
			saved = current;
			setStatus('称呼已保存');
			refresh();
			return committed;
		};

		const close = async () => {
			if (drawing) return;
			try {
				await commitName();
			} catch {
				return;
			}
			mask.classList.remove('visible');
			setTimeout(() => {
				mask.remove();
				resolve(saved || definedAvatar(displayName) || defaultInitialAvatar(displayName));
			}, 140);
		};

		nameInput.addEventListener('input', () => {
			const value = nameInput.value.trim();
			if (value) displayName = value;
			if (!current) refresh();
		});
		nameInput.addEventListener('change', () => {
			// 失焦即保存；失败已由 commitName 在弹窗内提示，这里只吞掉 Promise 拒绝
			commitName().catch(() => {});
		});
		nameInput.addEventListener('keydown', event => {
			if (event.key === 'Enter') {
				event.preventDefault();
				nameInput.blur();
			}
		});

		mask.querySelector('.qq-modal-close').addEventListener('click', close);
		mask.querySelector('[data-act="done"]').addEventListener('click', close);
		mask.addEventListener('click', event => {
			if (event.target === mask) close();
		});

		pickChoice.addEventListener('click', () => {
			hideDrawPanel();
			pickChoice.classList.add('is-active');
			fileInput.click();
		});
		drawChoice.addEventListener('click', showDrawPanel);
		mask.querySelector('[data-act="cancel"]').addEventListener('click', hideDrawPanel);
		mask.querySelector('[data-act="reset"]').addEventListener('click', async () => {
			// 恢复默认：先删后端映射，成功后再清本地缓存，避免刷新后又被映射顶回来
			hideDrawPanel();
			let name;
			try {
				name = await commitName();
			} catch {
				return;
			}
			try {
				await deleteAvatarMapping(name);
			} catch (error) {
				setStatus(`恢复默认失败：${error.message}`, true);
				return;
			}
			// 自选图与绘制图都要清掉：否则展示层会继续回落到旧的绘制头像
			clearUserAvatar();
			clearDrawnAvatar('user');
			current = '';
			saved = '';
			setStatus('已恢复默认头像');
			refresh();
		});

		/** 提交绘制：只在用户点击「开始绘制 / 重试」时触发，输入与失焦都不自动生成 */
		const runDraw = async () => {
			if (drawing) return;
			const prompt = positiveInput.value.trim();
			if (!prompt) {
				setStatus('请先填写正面提示词，再开始绘制', true);
				positiveInput.focus();
				return;
			}
			const negative = negativeInput.value.trim();
			drawing = true;
			startBtn.disabled = true;
			retryBtn.disabled = true;
			retryBtn.hidden = true;
			positiveInput.disabled = true;
			negativeInput.disabled = true;
			setStatus('正在绘制，本地扩散服务出图需要几十秒…');
			const result = await drawAvatar(prompt, negative);
			drawing = false;
			startBtn.disabled = false;
			retryBtn.disabled = false;
			positiveInput.disabled = false;
			negativeInput.disabled = false;
			if (!result.ok) {
				setStatus(`无法绘制：${result.error}`, true);
				retryBtn.hidden = false;
				return;
			}
			current = result.url;
			saved = result.url;
			refresh();
			let name;
			try {
				name = await commitName();
			} catch {
				// 称呼没写进本浏览器存储：头像仍留在本地缓存，但不写映射，避免键名错位
				saveDrawnAvatar('user', result.url);
				return;
			}
			try {
				// 绘制结果本身已是本地文件地址，直接写回映射即可
				await putAvatarMapping(name, result.url);
				saveDrawnAvatar('user', result.url);
				setUserAvatar('');
				current = result.url;
				saved = result.url;
				setStatus('绘制完成，已设为当前头像');
			} catch (error) {
				saveDrawnAvatar('user', result.url);
				setStatus(`头像已绘制，但保存到后端失败：${error.message}`, true);
			}
			refresh();
		};

		startBtn.addEventListener('click', runDraw);
		retryBtn.addEventListener('click', runDraw);

		fileInput.addEventListener('change', async event => {
			const file = event.target.files && event.target.files[0];
			event.target.value = '';
			if (!file) return;
			try {
				const dataUrl = await compressImage(file);
				// 先预览压缩结果，上传成功后再换成后端返回的地址
				current = dataUrl;
				refresh();
				setStatus('正在保存头像…');
				let name;
				try {
					name = await commitName();
				} catch {
					current = saved;
					refresh();
					return;
				}
				const remoteUrl = await uploadAvatarMapping(name, dataUrl);
				current = remoteUrl;
				saved = remoteUrl;
				// 本地只作临时缓存：刷新时仍以后端映射为准
				setUserAvatar(remoteUrl);
				setStatus('头像已保存');
			} catch (error) {
				current = saved;
				setStatus(`头像保存失败：${error.message}`, true);
			}
			refresh();
		});

		requestAnimationFrame(() => mask.classList.add('visible'));
	});
}

/** 读取图片并压缩为方形 data URL（减少 localStorage 占用） */
function compressImage(file) {
	return new Promise((resolve, reject) => {
		const url = URL.createObjectURL(file);
		const img = new Image();
		img.onload = () => {
			try {
				const edge = Math.min(img.width, img.height);
				const canvas = document.createElement('canvas');
				canvas.width = MAX_EDGE;
				canvas.height = MAX_EDGE;
				const ctx = canvas.getContext('2d');
				ctx.imageSmoothingQuality = 'high';
				ctx.drawImage(
					img,
					(img.width - edge) / 2, (img.height - edge) / 2, edge, edge,
					0, 0, MAX_EDGE, MAX_EDGE
				);
				resolve(canvas.toDataURL('image/jpeg', 0.86));
			} catch (error) {
				reject(error);
			} finally {
				URL.revokeObjectURL(url);
			}
		};
		img.onerror = () => {
			URL.revokeObjectURL(url);
			reject(new Error('image decode failed'));
		};
		img.src = url;
	});
}
