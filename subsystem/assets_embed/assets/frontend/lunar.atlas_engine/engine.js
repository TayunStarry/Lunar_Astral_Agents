// ==== engine.js — 月华精灵图引擎 · 引擎入口 ====
//
// 与月岩（lunar.rendering_engine）/ Live2D（lunar.live2d_engine）/ GIF（lunar.gif_engine）同构：
//   - 通信：同一条 /ws 连接，频道名由 ?channel= 指定；入站解包 {type:"engine", data:{...}}
//   - 握手：panel_ready 回 engine_ready + animation_list + 当前状态
//   - 指令：action / status / agent_status 可直接指定状态；3D 语义指令安全忽略
//   - 状态来源：只认后端智能体自己上报的 agent_status。
//     状态点在智能体实现里（回合开始 → 思考中；正文发送 → 发消息；绘制 / 搜索 /
//     创作 / 演绎 / 观影的子智能体启动 → 对应动作），前端不根据聊天消息、
//     代码块或活动记录反推状态。
//   - 资源：所有图片引用集中在同目录 manifest.json，随可执行文件一起分发；
//     动作贴图按 groups 分组，多个场景可共用一个分组，触发时从组内随机取一张。
//   - 表现：待机静态帧 + 随机转向（正 / 左前 / 右前 / 左 / 右）；
//     眨眼用同姿势的闭眼整帧替换，不做图层叠加；待机时按概率触发
//     idle_event 小动作或 8 方向行走。
//     宿主浮层被手动拖动时显示 lifted 贴图，松手回到待机。
//   - 视图：显示区内支持拖拽平移、滚轮 / 双指缩放、双击或中键复位，
//     与 Live2D / GIF 引擎同一套交互约定（0.4 – 4 倍，平移保留 40px 可见）。
//   - 行走：一次只走一个方向，取序列前 4 帧、每秒 4 帧；位移由宿主浮层（月华模态框）
//     平滑完成，每次位移不小于浮层短边的一半，且不会移出可视范围；
//     走完立即回到默认待机，不停留在行走帧上。
//   - 节流：任意两张状态图之间至少间隔 1 秒，冲突请求排队等冷却结束后切到最新状态
//   - 存活：后端每 5 秒重播一次当前状态作为心跳；同一状态只刷新存活时间，
//     新状态立即覆盖；约 3 次心跳未达才回到待机
//   - 拖拽：搬运贴图只覆盖画面，不改变逻辑状态；松手恢复拖拽前的动作或朝向

// ==== URL 参数 ====
const urlParams = new URLSearchParams(window.location.search);
const CHANNEL_NAME = urlParams.get('channel') || 'message-terminal-renderer';
const SOURCE_ENGINE = 'engine';

// ==== 资源清单 ====
// 图片引用全部由 manifest.json 定义，引擎里不写死任何文件名。
const MANIFEST_URL = './manifest.json';
let ASSET_BASE = 'atlas/';
let ACTIONS = {};
let GROUPS = {};
let IDLE_VIEWS = [];
let IDLE_ACTIVITIES = { chance: 0, images: [] };
let WALK = null;

// ==== 节奏 ====
const SWITCH_COOLDOWN_MS = 1000;
// 状态存活由后端 5 秒心跳维持；连续丢失约 3 次心跳才判定为已停止。
const STATUS_STALE_MS = 15000;
const BLINK_DURATION_MS = 110;
const BLINK_MIN_MS = 3000;
const BLINK_MAX_MS = 7000;
const IDLE_VIEW_MIN_MS = 8000;
const IDLE_VIEW_MAX_MS = 16000;
// 待机小动作（吃蛋糕 / 喝可乐等）比普通待机朝向停留更久
const IDLE_ACTIVITY_MIN_MS = 20000;
const IDLE_ACTIVITY_MAX_MS = 34000;
const WALK_FRAME_MS = 250;

// 行走位移由宿主浮层（.renderer-float）完成：引擎只负责选方向、播行走帧，
// 并通过 postMessage 把位移量交给父页面，人物本身不再在画布里移动。
const HOST_SOURCE = 'lunar-atlas-host';
const ENGINE_SOURCE = 'lunar-atlas-engine';
const GEOMETRY_TIMEOUT_MS = 400;
// 目标步长 / 最小步长，都是相对浮层短边（模态框大小）的比例
const WALK_DISTANCE_RATIO = 0.65;
const WALK_MIN_DISTANCE_RATIO = 0.5;

// 状态别名：指令、中文文案、旧引擎动作名都能落到同一状态
const ALIASES = {
    think: 'thinking',
    thinking: 'thinking',
    '思考': 'thinking',
    '思考中': 'thinking',
    message: 'message',
    '发消息': 'message',
    '回复': 'message',
    '说话': 'message',
    typing: 'message',
    speaking: 'message',
    draw: 'drawing',
    drawing: 'drawing',
    paint: 'drawing',
    '绘画': 'drawing',
    '绘画中': 'drawing',
    search: 'searching',
    searching: 'searching',
    web: 'searching',
    '搜索': 'searching',
    '搜索中': 'searching',
    screenshot: 'screenshot',
    capture: 'screenshot',
    '截图': 'screenshot',
    '截屏': 'screenshot',
    '截图中': 'screenshot',
    code: 'coding',
    coding: 'coding',
    '写代码': 'coding',
    storyboard: 'storyboard',
    '分镜': 'storyboard',
    '分镜中': 'storyboard',
    '演绎': 'storyboard',
    video: 'watching',
    watching: 'watching',
    '看视频': 'watching',
    read: 'reading',
    reading: 'reading',
    '阅读': 'reading',
    '阅读中': 'reading',
    eat: 'eating',
    eating: 'eating',
    '吃': 'eating',
    '吃东西': 'eating',
    nap: 'napping',
    napping: 'napping',
    '小憩': 'napping',
    '睡觉': 'napping',
    daze: 'dazing',
    dazing: 'dazing',
    '发呆': 'dazing',
    diary: 'diary',
    '日记': 'diary',
    '写日记': 'diary',
    sysop: 'sysop',
    '操作': 'sysop',
    '操作中': 'sysop',
    music: 'music',
    '演奏': 'music',
    '演奏中': 'music',
    forum: 'forum',
    '论坛': 'forum',
    '逛论坛': 'forum',
    '待机': 'idle',
    idle: 'idle',
};

// ==== DOM ====
const stage = document.getElementById('atlas-stage');
const viewLayer = document.getElementById('atlas-layer');
const frame = document.getElementById('atlas-frame');
const statusPill = document.getElementById('statusPill');
const statusText = document.getElementById('statusText');
const loadingMask = document.getElementById('loading-mask');

// ==== 运行时状态 ====
let ready = false;
let currentState = 'idle';
let lastSwitchAt = 0;
let pendingState = null;
let pendingTimer = null;
let staleTimer = null;
let blinkTimer = null;
let blinkRestoreTimer = null;
let viewTimer = null;
let idleView = null;
/** 拖拽前的待机朝向：松手后原样恢复，而不是固定回正面 */
let savedIdleView = null;
/** 是否处于宿主浮层拖拽中（显示 lifted 贴图，松手恢复拖拽前状态） */
let lifted = false;

// ==== 行走状态 ====
let walking = false;
let walkingRequest = false;
let walkFrames = [];
let walkFrameIndex = 0;
let walkFrameTimer = null;
let walkEndTimer = null;

// ==== 视图（显示区内拖拽 / 缩放） ====
/** 与 Live2D / GIF 引擎一致的缩放上下限 */
const MIN_ZOOM = 0.4;
const MAX_ZOOM = 4;
/** 平移后至少保留的画面像素 */
const KEEP_VISIBLE = 40;

const view = { zoom: 1, panX: 0, panY: 0 };
/** 按下中的指针（pointerId → 坐标） */
const viewPointers = new Map();
let viewDragOrigin = null;
let viewPinch = null;
let viewBound = false;

// ==== 与宿主的几何查询 ====
let geometrySeq = 0;
const geometryWaiters = new Map();

// ==== 通信 ====
const channel = new WsBridge(CHANNEL_NAME);

// ============================================================
//  状态机
// ============================================================

/** 把任意来源的状态名归一化；无法识别返回 null */
function normalizeState(raw) {
    if (raw === null || raw === undefined) return null;
    const key = String(raw).trim();
    if (!key) return null;
    const lower = key.toLowerCase();
    if (lower === 'idle') return 'idle';
    if (ACTIONS[lower]) return lower;
    if (ALIASES[key]) return ALIASES[key];
    if (ALIASES[lower]) return ALIASES[lower];
    const stripped = key.replace(/中$/, '');
    if (ALIASES[stripped]) return ALIASES[stripped];
    return null;
}

/**
 * 请求切换状态。
 * 后端每 5 秒重播一次当前状态作为心跳：同一状态重复上报只刷新存活时间；
 * 新状态立即覆盖旧状态；1 秒内已经切过图时只记录最新目标，冷却结束后再切。
 */
function setStatus(rawState) {
    if (!ready) return false;
    const state = normalizeState(rawState);
    if (!state) return false;

    if (state === 'idle') {
        clearStaleTimer();
    } else {
        touchStaleTimer();
    }

    if (state === currentState) {
        return true;
    }

    const now = Date.now();
    const wait = SWITCH_COOLDOWN_MS - (now - lastSwitchAt);
    if (wait > 0) {
        pendingState = state;
        if (pendingTimer) clearTimeout(pendingTimer);
        pendingTimer = setTimeout(() => {
            pendingTimer = null;
            const next = pendingState;
            pendingState = null;
            if (next) applyStatus(next, { silent: lifted });
        }, wait);
        return true;
    }

    applyStatus(state, { silent: lifted });
    return true;
}

/** 刷新失联计时：后端心跳持续到达时保持当前状态 */
function touchStaleTimer() {
    if (staleTimer) clearTimeout(staleTimer);
    staleTimer = setTimeout(() => {
        staleTimer = null;
        // 约 3 次心跳未达：视为模型已停止 / 连接中断，回到待机
        if (currentState !== 'idle') applyStatus('idle', { silent: lifted });
    }, STATUS_STALE_MS);
}

function clearStaleTimer() {
    if (staleTimer) {
        clearTimeout(staleTimer);
        staleTimer = null;
    }
}

/**
 * 真正应用状态：换图、显示文案、刷新失联计时。
 * silent 用于拖拽期间：只更新逻辑状态，画面保持搬运动作，松手后再恢复。
 */
function applyStatus(state, { silent = false } = {}) {
    currentState = state;
    lastSwitchAt = Date.now();
    pendingState = null;
    if (pendingTimer) {
        clearTimeout(pendingTimer);
        pendingTimer = null;
    }
    cancelBlink();

    if (state === 'idle') {
        if (walking) stopWalk();
        clearStaleTimer();
        if (!silent) {
            // 动作结束回到待机：先面向正面，随后由随机转向计时器改变朝向。
            idleView = findIdleView('front') || IDLE_VIEWS[0] || null;
            renderIdle(true);
            updateStatusLabel(null);
        }
    } else {
        // 动作优先：中断正在进行的行走（保留当前站位，避免瞬移）。
        if (walking) stopWalk();
        if (!silent) {
            renderAction(state);
            updateStatusLabel(ACTIONS[state].label);
        }
    }

    if (!silent) {
        broadcast('status_changed', {
            state,
            label: state === 'idle' ? null : ACTIONS[state].label,
        });
        // 宿主浮层（桌面悬浮窗）只显示人物，需要引擎把状态文案一并回传
        postToHost({
            source: ENGINE_SOURCE,
            type: 'status',
            state,
            label: state === 'idle' ? null : ACTIONS[state].label,
        });
    }
}

// ============================================================
//  拖动抬升：宿主浮层被手动拖动时显示 lifted，松手恢复拖拽前状态
// ============================================================
//  手动拖动只覆盖画面，不改变逻辑状态：拖动期间后端心跳仍然生效，
//  松手后动作继续原动作，待机回到拖拽前的朝向，不会被重置为正面。

function setLifted(active) {
    if (!ready) return;

    if (active) {
        if (lifted) return;
        lifted = true;
        savedIdleView = idleView;
        if (walking) stopWalk();
        cancelBlink();
        if (pendingTimer) {
            clearTimeout(pendingTimer);
            pendingTimer = null;
        }
        pendingState = null;
        renderAction('lifted');
        updateStatusLabel(ACTIONS.lifted.label);
        broadcast('status_changed', { state: 'lifted', label: ACTIONS.lifted.label });
        return;
    }

    if (!lifted) return;
    lifted = false;

    // 回到拖拽前的状态 / 朝向，而不是统一回待机正面。
    if (currentState === 'idle') {
        idleView = savedIdleView || findIdleView('front') || IDLE_VIEWS[0] || null;
        renderIdle(true);
        updateStatusLabel(null);
    } else {
        renderAction(currentState);
        updateStatusLabel((ACTIONS[currentState] || {}).label || null);
    }
    savedIdleView = null;
    broadcast('status_changed', {
        state: currentState,
        label: currentState === 'idle' ? null : (ACTIONS[currentState] || {}).label || null,
    });
}

// ============================================================
//  绘制
// ============================================================

function assetUrl(file) {
    return ASSET_BASE + file;
}

/** 动作 / 待机小动作统一通过 group 引用 groups 里的贴图集 */
function resolveGroupImages(def) {
    if (!def || !def.group) return [];
    const images = GROUPS[def.group];
    return Array.isArray(images) ? images : [];
}

/** 从组内随机取一张：同一组被多个场景共用时，各场景都有机会取到组内任意贴图 */
function pickGroupImage(images) {
    return images[Math.floor(Math.random() * images.length)];
}

function findIdleView(id) {
    return IDLE_VIEWS.find(view => view.id === id) || null;
}

/** 切图：所有图片按同一比例铺满，不做按图独立的缩放补偿 */
function setFrame(file, force) {
    const src = assetUrl(file);
    if (force || frame.getAttribute('src') !== src) {
        frame.src = src;
    }
}

function renderIdle(force) {
    if (!idleView) return;
    setFrame(idleView.frame, force);
}

function renderAction(state) {
    const images = resolveGroupImages(ACTIONS[state]);
    if (!images.length) return;
    setFrame(pickGroupImage(images));
}

function updateStatusLabel(text) {
    if (!statusPill || !statusText) return;
    if (!text) {
        statusPill.classList.remove('show');
        statusText.textContent = '';
        return;
    }
    statusText.textContent = text;
    statusPill.classList.add('show');
}

// ============================================================
//  视图：显示区内拖拽 / 缩放
// ============================================================
//  与 Live2D / GIF 引擎保持同一套交互约定：
//   - 平移：Pointer Events + setPointerCapture，鼠标左键 / 触摸单指拖动
//   - 缩放：滚轮（按 deltaMode 换算）+ 双指捏合，围绕指针 / 双指中点
//   - 上下限：0.4 – 4 倍；平移至少保留 40px 画面在视口内
//   - 复位：双击 / 鼠标中键
//  变换只写 #atlas-layer，舞台、状态提示与加载遮罩保持不动。

function viewSize() {
    return {
        w: stage ? stage.clientWidth : 0,
        h: stage ? stage.clientHeight : 0,
    };
}

/** 画面实际渲染尺寸：画布取短边正方形、底边对齐，返回中心与边长 */
function viewContentSize(w, h) {
    const side = Math.min(w, h);
    return { cy: h - side / 2, side };
}

/** 把平移限制在「至少保留 40px 画面可见」的范围，并写入 transform */
function applyView() {
    const { w, h } = viewSize();
    if (!w || !h || !viewLayer) return;
    const { cy, side } = viewContentSize(w, h);
    const half = (side * view.zoom) / 2;
    // 画布底边对齐，垂直方向的可视范围并不对称，按实际中心换算上下限
    const offsetY = (cy - h / 2) * view.zoom;
    const limitX = Math.max(0, w / 2 + half - KEEP_VISIBLE);
    const minY = KEEP_VISIBLE - half - h / 2 - offsetY;
    const maxY = h - KEEP_VISIBLE + half - h / 2 - offsetY;
    view.panX = clampValue(view.panX, -limitX, limitX);
    view.panY = clampValue(view.panY, minY, Math.max(minY, maxY));
    viewLayer.style.transform =
        `translate(${view.panX}px, ${view.panY}px) scale(${view.zoom})`;
}

/** 以舞台内某点为锚点缩放（factor > 1 放大，< 1 缩小） */
function zoomViewAt(factor, px, py) {
    const { w, h } = viewSize();
    if (!w || !h) return;
    const next = clampValue(view.zoom * factor, MIN_ZOOM, MAX_ZOOM);
    if (next === view.zoom) return;
    const k = next / view.zoom;
    // 让锚点在缩放前后保持不动：p' = a + (p - a) * k
    const ax = px - w / 2;
    const ay = py - h / 2;
    view.panX = ax + (view.panX - ax) * k;
    view.panY = ay + (view.panY - ay) * k;
    view.zoom = next;
    applyView();
}

/** 按舞台像素平移 */
function panViewBy(dx, dy) {
    if (!dx && !dy) return;
    view.panX += dx;
    view.panY += dy;
    applyView();
}

/** 复位：回到居中、1 倍 */
function resetView() {
    view.zoom = 1;
    view.panX = 0;
    view.panY = 0;
    applyView();
}

function viewStagePoint(event) {
    const rect = stage.getBoundingClientRect();
    return { x: event.clientX - rect.left, y: event.clientY - rect.top };
}

function onViewWheel(event) {
    event.preventDefault();
    const point = viewStagePoint(event);
    const unit = event.deltaMode === 1 ? 0.05 : event.deltaMode === 2 ? 1 : 0.0012;
    zoomViewAt(Math.exp(-event.deltaY * unit), point.x, point.y);
}

function onViewPointerDown(event) {
    if (!stage) return;
    if (event.pointerType === 'mouse' && event.button === 1) {
        // 中键：复位，同时屏蔽浏览器自动滚动
        event.preventDefault();
        resetView();
        return;
    }
    if (event.pointerType === 'mouse' && event.button !== 0) return;
    event.preventDefault(); // 拖动期间不选中文字
    try { stage.setPointerCapture(event.pointerId); } catch (e) { /* 不支持时忽略 */ }
    viewPointers.set(event.pointerId, { x: event.clientX, y: event.clientY });
    if (viewPointers.size === 1) {
        viewDragOrigin = { x: event.clientX, y: event.clientY };
        stage.classList.add('dragging');
    } else if (viewPointers.size === 2) {
        const [a, b] = [...viewPointers.values()];
        viewPinch = { dist: distance(a, b), mid: midpoint(a, b) };
        viewDragOrigin = null;
        stage.classList.add('dragging');
    }
}

function onViewPointerMove(event) {
    if (!viewPointers.has(event.pointerId)) return;
    viewPointers.set(event.pointerId, { x: event.clientX, y: event.clientY });
    if (viewPointers.size >= 2 && viewPinch) {
        const [a, b] = [...viewPointers.values()];
        const dist = distance(a, b);
        const mid = midpoint(a, b);
        // 先跟随双指中点平移，再以新中点为锚缩放，指尖下画面不漂移
        if (viewPinch.dist > 0 && dist > 0) {
            panViewBy(mid.x - viewPinch.mid.x, mid.y - viewPinch.mid.y);
            const point = viewStagePoint({ clientX: mid.x, clientY: mid.y });
            zoomViewAt(dist / viewPinch.dist, point.x, point.y);
        }
        viewPinch = { dist, mid };
        return;
    }
    if (!viewDragOrigin) return;
    panViewBy(event.clientX - viewDragOrigin.x, event.clientY - viewDragOrigin.y);
    viewDragOrigin = { x: event.clientX, y: event.clientY };
}

function onViewPointerUp(event) {
    viewPointers.delete(event.pointerId);
    if (!viewPointers.size) {
        viewDragOrigin = null;
        viewPinch = null;
        if (stage) stage.classList.remove('dragging');
        return;
    }
    const [rest] = [...viewPointers.values()];
    viewDragOrigin = { x: rest.x, y: rest.y };
    viewPinch = null;
}

function onViewDblClick(event) {
    event.preventDefault();
    resetView();
}

function onViewMouseDown(event) {
    if (event.button === 1) event.preventDefault(); // 屏蔽中键自动滚动
}

function setupViewControl() {
    if (viewBound || !stage) return;
    viewBound = true;
    stage.addEventListener('wheel', onViewWheel, { passive: false });
    stage.addEventListener('pointerdown', onViewPointerDown);
    stage.addEventListener('pointermove', onViewPointerMove);
    stage.addEventListener('pointerup', onViewPointerUp);
    stage.addEventListener('pointercancel', onViewPointerUp);
    stage.addEventListener('dblclick', onViewDblClick);
    stage.addEventListener('mousedown', onViewMouseDown);
    resetView();
}

function teardownViewControl() {
    if (stage && viewBound) {
        stage.removeEventListener('wheel', onViewWheel);
        stage.removeEventListener('pointerdown', onViewPointerDown);
        stage.removeEventListener('pointermove', onViewPointerMove);
        stage.removeEventListener('pointerup', onViewPointerUp);
        stage.removeEventListener('pointercancel', onViewPointerUp);
        stage.removeEventListener('dblclick', onViewDblClick);
        stage.removeEventListener('mousedown', onViewMouseDown);
        stage.classList.remove('dragging');
    }
    viewBound = false;
    viewPointers.clear();
    viewDragOrigin = null;
    viewPinch = null;
}

function clampValue(value, min, max) {
    return Math.min(max, Math.max(min, value));
}

function distance(a, b) {
    return Math.hypot(a.x - b.x, a.y - b.y);
}

function midpoint(a, b) {
    return { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 };
}

// ============================================================
//  待机随机转向 / 眨眼
// ============================================================

/** 按权重抽取下一个待机朝向 */
function pickIdleView() {
    const total = IDLE_VIEWS.reduce((sum, item) => sum + (item.weight || 0), 0);
    let r = Math.random() * total;
    for (const item of IDLE_VIEWS) {
        r -= item.weight || 0;
        if (r < 0) return item;
    }
    return IDLE_VIEWS[0];
}

/** 切换朝向，并中断正在进行的眨眼 */
function setIdleView(view) {
    if (lifted || !view || view === idleView) return;
    idleView = view;
    cancelBlink();
    renderIdle(true);
}

/** 下一次待机切换的间隔：正在播放小动作时停留更久。 */
function nextIdleDelay() {
    if (idleView && idleView.id === 'activity') {
        return IDLE_ACTIVITY_MIN_MS + Math.random() * (IDLE_ACTIVITY_MAX_MS - IDLE_ACTIVITY_MIN_MS);
    }
    return IDLE_VIEW_MIN_MS + Math.random() * (IDLE_VIEW_MAX_MS - IDLE_VIEW_MIN_MS);
}

function scheduleIdleView() {
    if (viewTimer) clearTimeout(viewTimer);
    const delay = nextIdleDelay();
    viewTimer = setTimeout(() => {
        viewTimer = null;
        if (ready && currentState === 'idle' && !walking && !lifted) {
            const activityChance = IDLE_ACTIVITIES.chance || 0;
            const walkChance = WALK ? WALK.chance || 0 : 0;
            if (IDLE_ACTIVITIES.images.length && Math.random() < activityChance) {
                // 待机小动作：从 idle_event 组内随机取一张
                setIdleView({ id: 'activity', frame: pickGroupImage(IDLE_ACTIVITIES.images) });
            } else if (Math.random() < walkChance) {
                // 行走需要向宿主浮层问几何；拿不到或没有可走方位时退回转向
                startWalk().then(started => {
                    if (!started && ready && currentState === 'idle' && !walking && !lifted) {
                        setIdleView(pickIdleView());
                    }
                });
            } else {
                setIdleView(pickIdleView());
            }
        }
        scheduleIdleView();
    }, delay);
}

function cancelBlink() {
    if (blinkRestoreTimer) {
        clearTimeout(blinkRestoreTimer);
        blinkRestoreTimer = null;
    }
}

/** 眨眼：直接把睁眼帧换成同姿势的闭眼整帧，110ms 后换回 */
function blinkOnce() {
    if (!idleView || !idleView.blink) return;
    setFrame(idleView.blink);
    blinkRestoreTimer = setTimeout(() => {
        blinkRestoreTimer = null;
        renderIdle(true);
    }, BLINK_DURATION_MS);
}

function scheduleBlink() {
    if (blinkTimer) clearTimeout(blinkTimer);
    const delay = BLINK_MIN_MS + Math.random() * (BLINK_MAX_MS - BLINK_MIN_MS);
    blinkTimer = setTimeout(() => {
        blinkTimer = null;
        // 行走帧与 idle_event 小动作都没有闭眼版本，跳过
        if (ready && currentState === 'idle' && !walking && !lifted && idleView && idleView.blink) {
            blinkOnce();
        }
        scheduleBlink();
    }, delay);
}

// ============================================================
//  行走：单一方向 + 宿主浮层平滑位移
// ============================================================

/** 给父页面（月华浮层）发消息；独立打开时什么也不做 */
function postToHost(message) {
    if (window.parent === window) return false;
    const origin = window.location.origin && window.location.origin !== 'null'
        ? window.location.origin
        : '*';
    window.parent.postMessage(message, origin);
    return true;
}

/** 向宿主查询浮层当前几何；拿不到返回 null */
function requestGeometry() {
    if (window.parent === window) return Promise.resolve(null);
    return new Promise(resolve => {
        const id = ++geometrySeq;
        const timer = setTimeout(() => {
            geometryWaiters.delete(id);
            resolve(null);
        }, GEOMETRY_TIMEOUT_MS);
        geometryWaiters.set(id, { resolve, timer });
        const sent = postToHost({ source: ENGINE_SOURCE, type: 'geometry_request', id });
        if (!sent) {
            clearTimeout(timer);
            geometryWaiters.delete(id);
            resolve(null);
        }
    });
}

// 宿主消息：浮层几何回传 + 手动拖拽抬升
window.addEventListener('message', event => {
    if (event.source !== window.parent) return;
    const data = event.data;
    if (!data || data.source !== HOST_SOURCE) return;

    if (data.type === 'drag') {
        setLifted(Boolean(data.active));
        return;
    }

    if (data.type !== 'geometry') return;
    const waiter = geometryWaiters.get(data.id);
    if (!waiter) return;
    clearTimeout(waiter.timer);
    geometryWaiters.delete(data.id);
    waiter.resolve(data);
});

/** 按方向算位移量：步长取浮层短边的 0.65，并夹在可视范围内 */
function walkDeltaFor(dir, geometry, step, margin) {
    const rect = geometry.rect;
    const viewport = geometry.viewport || {};
    const maxLeft = Math.max(margin, (viewport.width || 0) - rect.width - margin);
    const maxTop = Math.max(margin, (viewport.height || 0) - rect.height - margin);
    const length = Math.hypot(dir.dx, dir.dy) || 1;
    const left = Math.min(maxLeft, Math.max(margin, rect.left + (dir.dx / length) * step));
    const top = Math.min(maxTop, Math.max(margin, rect.top + (dir.dy / length) * step));
    return { dx: left - rect.left, dy: top - rect.top };
}

async function startWalk() {
    if (!ready || lifted || walking || walkingRequest || currentState !== 'idle' || !WALK) return false;
    const directions = WALK.directions || [];
    if (!directions.length) return false;

    walkingRequest = true;
    try {
        const geometry = await requestGeometry();
        if (!geometry || !geometry.rect) return false;
        if (!geometry.rect.width || !geometry.rect.height) return false;
        if (!ready || walking || currentState !== 'idle') return false;

        const rect = geometry.rect;
        const margin = Number.isFinite(geometry.margin) ? geometry.margin : 8;
        const shortSide = Math.min(rect.width, rect.height);
        const step = shortSide * (WALK.distanceRatio || WALK_DISTANCE_RATIO);
        const minDistance = shortSide * (WALK.minDistanceRatio || WALK_MIN_DISTANCE_RATIO);

        // 位移不小于浮层短边的一半；被窗口边缘夹掉的方位不参与抽取
        const candidates = directions
            .map(dir => ({ dir, ...walkDeltaFor(dir, geometry, step, margin) }))
            .filter(item => Math.hypot(item.dx, item.dy) >= minDistance);
        if (!candidates.length) return false;

        const chosen = candidates[Math.floor(Math.random() * candidates.length)];
        const frameMs = WALK.frameMs || WALK_FRAME_MS;
        const frames = (chosen.dir.frames || []).slice(0, Math.max(1, WALK.frames || 4));
        if (!frames.length) return false;

        cancelBlink();
        walking = true;
        walkFrames = frames;
        walkFrameIndex = 0;

        setFrame(frames[0]);
        walkFrameTimer = setInterval(() => {
            walkFrameIndex += 1;
            if (walkFrameIndex >= walkFrames.length) return;
            setFrame(walkFrames[walkFrameIndex]);
        }, frameMs);
        const duration = frames.length * frameMs;
        walkEndTimer = setTimeout(finishWalk, duration);

        postToHost({
            source: ENGINE_SOURCE,
            type: 'walk',
            dx: chosen.dx,
            dy: chosen.dy,
            durationMs: duration,
        });
        return true;
    } finally {
        walkingRequest = false;
    }
}

function stopWalkTimers() {
    if (walkFrameTimer) clearInterval(walkFrameTimer);
    if (walkEndTimer) clearTimeout(walkEndTimer);
    walkFrameTimer = null;
    walkEndTimer = null;
}

/** 走完 4 帧：直接回到默认待机（正面），不在行走帧上停留 */
function finishWalk() {
    stopWalkTimers();
    walking = false;
    if (currentState !== 'idle') return;
    idleView = findIdleView('front') || IDLE_VIEWS[0];
    renderIdle(true);
}

/** 外部状态打断行走：动画立即停下，浮层停在当前位置 */
function stopWalk() {
    const wasWalking = walking;
    stopWalkTimers();
    walking = false;
    if (wasWalking) postToHost({ source: ENGINE_SOURCE, type: 'walk_cancel' });
}

// ============================================================
//  总线：入站 / 出站
// ============================================================

// 只消费后端智能体上报的状态指令。
// 聊天消息（context / image / music / user_message）只用于展示，
// 不再反推人物状态：状态点由后端在智能体实现里上报。
channel.onmessage = (event) => {
    const raw = event.data;
    if (!raw || raw.source === SOURCE_ENGINE) return;

    if (raw.type === 'engine' && raw.data && raw.data.type) {
        handleCommand({
            type: raw.data.type,
            source: raw.data.source,
            payload: raw.data.payload,
        });
        return;
    }

    handleCommand(raw);
};

function handleCommand(msg) {
    const { type, payload } = msg || {};
    switch (type) {
        case 'panel_ready':
            broadcast('engine_ready', { mode: 'embedded' });
            broadcastAnimationList();
            broadcast('status_changed', {
                state: currentState,
                label: currentState === 'idle' ? null : ACTIONS[currentState].label,
            });
            break;

        case 'action': {
            const name = payload?.action || payload?.emotion || payload?.state || payload?.label;
            if (name) setStatus(name);
            break;
        }

        case 'status':
        case 'agent_status': {
            const name = payload?.state || payload?.status || payload?.action || payload?.label;
            if (name) setStatus(name);
            break;
        }

        case 'query_molang':
            broadcast('molang_value', { expression: null, value: null });
            break;

        default:
            // movement/rotation/quick_track/physics_*/primitive_* 等 3D 指令：无对应表现
            break;
    }
}

function broadcastAnimationList() {
    const names = Object.keys(ACTIONS);
    broadcast('animation_list', {
        groups: [],
        allAnimations: names.slice(),
        bones: [],
        actionDefinitions: names.map(name => ({ name, mouseTracking: false })),
    });
}

function broadcast(type, payload) {
    channel.postMessage({
        type,
        source: SOURCE_ENGINE,
        payload,
        timestamp: Date.now(),
    });
}

// ============================================================
//  加载 / 清理
// ============================================================

function loadImage(src) {
    return new Promise((resolve, reject) => {
        const image = new Image();
        image.onload = () => resolve(image);
        image.onerror = () => reject(new Error(src));
        image.src = src;
    });
}

async function loadManifest() {
    const response = await fetch(MANIFEST_URL, { cache: 'no-cache' });
    if (!response.ok) {
        throw new Error(`manifest.json 读取失败（${response.status}）`);
    }
    const data = await response.json();
    if (!data || !data.idle || !Array.isArray(data.idle.views) || !data.actions) {
        throw new Error('manifest.json 结构不完整');
    }
    return data;
}

function setMask(text) {
    if (!loadingMask) return;
    if (text === null) {
        loadingMask.classList.add('hidden');
        return;
    }
    loadingMask.classList.remove('hidden');
    const label = loadingMask.querySelector('.mask-text');
    if (label) label.textContent = text;
}

async function init() {
    // 显示区内的拖拽 / 缩放先就位，资源加载期间也能操作
    setupViewControl();

    try {
        const manifest = await loadManifest();
        ASSET_BASE = manifest.assetBase || 'atlas/';
        ACTIONS = manifest.actions || {};
        GROUPS = manifest.groups || {};
        IDLE_VIEWS = (manifest.idle.views || []).filter(view => view && view.frame);
        WALK = manifest.walk || null;
        const activities = manifest.idle.activities || {};
        const activityImages = resolveGroupImages(activities);
        IDLE_ACTIVITIES = {
            chance: Number(activities.chance) || 0,
            images: activityImages,
        };
        if (!IDLE_VIEWS.length) {
            throw new Error('manifest.json 没有待机视图');
        }
        // 状态 → 分组必须全部可解析，配置写错时启动即报错，避免运行中静默不出图
        for (const [state, def] of Object.entries(ACTIONS)) {
            if (!resolveGroupImages(def).length) {
                throw new Error(`manifest.json 动作 ${state} 的分组 ${(def && def.group) || '(空)'} 不存在或为空`);
            }
        }
        if (!activityImages.length) {
            throw new Error(`manifest.json 待机小动作的分组 ${activities.group || '(空)'} 不存在或为空`);
        }

        const urls = new Set();
        IDLE_VIEWS.forEach(view => {
            urls.add(assetUrl(view.frame));
            if (view.blink) urls.add(assetUrl(view.blink));
        });
        IDLE_ACTIVITIES.images.forEach(file => urls.add(assetUrl(file)));
        ((WALK && WALK.directions) || []).forEach(dir => {
            (dir.frames || []).forEach(file => urls.add(assetUrl(file)));
        });
        await Promise.all([...urls].map(loadImage));

        idleView = findIdleView('front') || IDLE_VIEWS[0];
        ready = true;
        renderIdle(true);
        setMask(null);
        scheduleIdleView();
        scheduleBlink();
        broadcast('engine_ready', { mode: 'embedded' });
        broadcastAnimationList();
        broadcast('status_changed', { state: currentState, label: null });
        console.log('[Atlas] 精灵图引擎已就绪');
    } catch (err) {
        console.error('[Atlas] 初始化失败:', err);
        setMask(`精灵图加载失败：${(err && err.message) || err}`);
        broadcast('engine_error', { message: String((err && err.message) || err) });
    }
}

function teardown() {
    teardownViewControl();
    lifted = false;
    if (viewTimer) clearTimeout(viewTimer);
    viewTimer = null;
    if (walking) postToHost({ source: ENGINE_SOURCE, type: 'walk_cancel' });
    stopWalkTimers();
    walking = false;
    geometryWaiters.forEach(waiter => {
        clearTimeout(waiter.timer);
        waiter.resolve(null);
    });
    geometryWaiters.clear();
    [blinkTimer, blinkRestoreTimer, pendingTimer, staleTimer].forEach(timer => {
        if (timer) clearTimeout(timer);
    });
    blinkTimer = null;
    blinkRestoreTimer = null;
    pendingTimer = null;
    staleTimer = null;
    frame.removeAttribute('src');
    channel.close();
}

// ==== 对外暴露（调试 / 宿主可选调用） ====
window.AtlasEngine = {
    setStatus: (state) => setStatus(state),
    getStatus: () => ({
        state: currentState,
        label: currentState === 'idle' ? null : (ACTIONS[currentState] || {}).label || null,
    }),
    getActions: () => Object.keys(ACTIONS).map(name => ({ name, ...ACTIONS[name] })),
    isReady: () => ready,
    reset: () => applyStatus('idle'),
    stop: teardown,
};

window.addEventListener('pagehide', teardown);

init();
