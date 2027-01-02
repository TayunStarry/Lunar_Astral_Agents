// graph.js：ComfyUI 风格节点画布（DOM 节点 + SVG 连线 + 平移缩放 + 端口拖线）。
import {
  NODE_DEFS, NODE_ORDER, CATEGORIES, TYPE_COLORS, TYPE_LABELS,
  typesCompatible, resolveLoaderSchemeId, esc,
} from './node-defs.js';
import { getPerfCatalog } from './performance.js';

const cssEsc = (s) => (window.CSS && CSS.escape ? CSS.escape(String(s)) : String(s));

// 连线起止端做同色系高光渐变：起点类型色 → 终点提亮色，让画布连线更有层次。
function tintHex(hex, ratio) {
  const m = /^#?([0-9a-f]{6})$/i.exec(String(hex || ''));
  if (!m) return hex;
  const n = parseInt(m[1], 16);
  const mix = (c) => Math.round(c + (255 - c) * ratio);
  return '#' + [mix((n >> 16) & 255), mix((n >> 8) & 255), mix(n & 255)].map((v) => v.toString(16).padStart(2, '0')).join('');
}

function cubicPath(p0, p3) {
  const dx = Math.max(48, Math.abs(p3.x - p0.x) * 0.45);
  const c1 = { x: p0.x + dx, y: p0.y };
  const c2 = { x: p3.x - dx, y: p3.y };
  return `M ${p0.x.toFixed(1)} ${p0.y.toFixed(1)} C ${c1.x.toFixed(1)} ${c1.y.toFixed(1)}, ${c2.x.toFixed(1)} ${c2.y.toFixed(1)}, ${p3.x.toFixed(1)} ${p3.y.toFixed(1)}`;
}

function cubicMid(p0, p3) {
  const dx = Math.max(48, Math.abs(p3.x - p0.x) * 0.45);
  const c1 = { x: p0.x + dx, y: p0.y };
  const c2 = { x: p3.x - dx, y: p3.y };
  return {
    x: (p0.x + 3 * c1.x + 3 * c2.x + p3.x) / 8,
    y: (p0.y + 3 * c1.y + 3 * c2.y + p3.y) / 8,
  };
}

function clamp(v, min, max) { return Math.max(min, Math.min(max, v)); }

export class GraphEditor {
  constructor(opts) {
    this.viewport = opts.viewport;
    this.world = opts.world;
    this.svg = opts.svg;
    this.nodesLayer = opts.nodesLayer;
    this.zoomLabel = opts.zoomLabel;
    this.canvasMenu = opts.canvasMenu;
    this.nodeMenu = opts.nodeMenu;
    this.hooks = opts.hooks || {};

    this.state = { name: '未命名工作流', nodes: [], edges: [], view: { x: 40, y: 40, scale: 1 }, selection: null };
    this.modelsPayload = { models: [], defaults: {}, config: {}, upstream: {} };
    this.personasPayload = [];
    this.personasError = '';
    this.personasCustomError = '';
    this.drag = null;
    this.pendingOut = null;
    this.zTop = 10;
    this.uidSeq = 0;
    this.persistTimer = null;
    this.menuWorld = { x: 120, y: 120 };
    this.nodeMenuTarget = null;
    this.previewZoom = new Map(); // 节点内预览缩放比例（nodeId → scale），不写入工作流数据

    this.bindEvents();
  }

  uid(prefix) {
    this.uidSeq += 1;
    return `${prefix}-${Date.now().toString(36)}-${this.uidSeq.toString(36)}${Math.random().toString(36).slice(2, 5)}`;
  }

  setModelsPayload(payload) {
    this.modelsPayload = payload || { models: [], defaults: {}, config: {}, upstream: {} };
    // 重新渲染依赖模型方案信息的节点，保持画布其它状态不变。
    this.renderAll();
  }

  setPersonasPayload(payload) {
    this.personasPayload = Array.isArray(payload?.personas) ? payload.personas : [];
    this.personasError = String(payload?.error || '');
    this.personasCustomError = String(payload?.customError || '');
    this.renderAll();
  }

  // ============ 图数据 ============

  sanitizeGraph(raw) {
    const nodes = [];
    const ids = new Set();
    for (const item of Array.isArray(raw?.nodes) ? raw.nodes : []) {
      if (!item || typeof item !== 'object') continue;
      const def = NODE_DEFS[item.type];
      if (!def) continue;
      const id = String(item.id || this.uid(item.type.replace('.', '-')));
      if (ids.has(id)) continue;
      ids.add(id);
      nodes.push({
        id,
        type: item.type,
        x: Number.isFinite(Number(item.x)) ? Number(item.x) : 80,
        y: Number.isFinite(Number(item.y)) ? Number(item.y) : 80,
        collapsed: !!item.collapsed,
        data: item.data && typeof item.data === 'object' ? { ...item.data } : {},
        state: 'idle', error: '', result: null, z: nodes.length + 1,
      });
    }
    const nodeMap = new Map(nodes.map((n) => [n.id, n]));
    const edges = [];
    const usedInputs = new Set();
    const edgeIds = new Set();
    for (const item of Array.isArray(raw?.edges) ? raw.edges : []) {
      if (!item || !item.from || !item.to) continue;
      const fromNode = nodeMap.get(item.from.node);
      const toNode = nodeMap.get(item.to.node);
      if (!fromNode || !toNode || fromNode.id === toNode.id) continue;
      const outPort = (NODE_DEFS[fromNode.type].outputs || []).find((p) => p.id === item.from.port);
      const inPort = (NODE_DEFS[toNode.type].inputs || []).find((p) => p.id === item.to.port);
      if (!outPort || !inPort) continue;
      if (!typesCompatible(outPort.type, inPort.type)) continue;
      const inputKey = `${toNode.id}:${inPort.id}`;
      if (usedInputs.has(inputKey)) continue;
      usedInputs.add(inputKey);
      let id = String(item.id || this.uid('edge'));
      if (edgeIds.has(id)) id = this.uid('edge');
      edgeIds.add(id);
      edges.push({ id, from: { node: fromNode.id, port: outPort.id }, to: { node: toNode.id, port: inPort.id } });
    }
    const view = raw?.view && Number.isFinite(Number(raw.view.scale))
      ? { x: Number(raw.view.x) || 0, y: Number(raw.view.y) || 0, scale: clamp(Number(raw.view.scale) || 1, 0.25, 2) }
      : { x: 40, y: 40, scale: 1 };
    return { name: String(raw?.name || '未命名工作流'), nodes, edges, view, selection: null };
  }

  loadData(raw, { fit = true } = {}) {
    const clean = this.sanitizeGraph(raw);
    this.state = {
      name: clean.name,
      nodes: clean.nodes,
      edges: clean.edges,
      view: clean.view,
      selection: null,
    };
    this.pendingOut = null;
    this.zTop = clean.nodes.length + 10;
    this.closeMenus();
    this.renderAll();
    if (fit) requestAnimationFrame(() => this.fitView());
    else this.applyView();
    if (this.hooks.onGraphLoaded) this.hooks.onGraphLoaded(this.state.name);
  }

  serialize() {
    return {
      version: 1,
      name: this.state.name,
      nodes: this.state.nodes.map((n) => ({
        id: n.id, type: n.type,
        x: Math.round(n.x), y: Math.round(n.y),
        collapsed: !!n.collapsed,
        data: n.data && typeof n.data === 'object' ? { ...n.data } : {},
      })),
      edges: this.state.edges.map((e) => ({ id: e.id, from: { ...e.from }, to: { ...e.to } })),
      view: { ...this.state.view },
    };
  }

  setName(name) {
    this.state.name = String(name || '').trim() || '未命名工作流';
    if (this.hooks.onGraphLoaded) this.hooks.onGraphLoaded(this.state.name);
    this.schedulePersist();
  }

  schedulePersist() {
    clearTimeout(this.persistTimer);
    this.persistTimer = setTimeout(() => {
      if (this.hooks.onPersist) this.hooks.onPersist(this.serialize());
    }, 180);
  }

  getNode(id) { return this.state.nodes.find((n) => n.id === id) || null; }
  getEdge(id) { return this.state.edges.find((e) => e.id === id) || null; }
  getNodeElement(id) { return this.nodesLayer.querySelector(`.node[data-node-id="${cssEsc(id)}"]`); }

  getOutputs(node, portId) {
    return (NODE_DEFS[node.type].outputs || []).find((p) => p.id === portId) || null;
  }

  getInputs(node, portId) {
    return (NODE_DEFS[node.type].inputs || []).find((p) => p.id === portId) || null;
  }

  incomingEdge(nodeId, portId) {
    return this.state.edges.find((e) => e.to.node === nodeId && e.to.port === portId) || null;
  }

  liveInput(node, portId) {
    const edge = this.incomingEdge(node.id, portId);
    if (!edge) return { connected: false, value: null };
    const src = this.getNode(edge.from.node);
    const value = src && src.result && src.result.outputs ? src.result.outputs[edge.from.port] : null;
    return { connected: true, value: value === undefined ? null : value, source: src };
  }

  connectedModelScheme(node) {
    const edge = this.incomingEdge(node.id, 'model');
    if (!edge) return null;
    const src = this.getNode(edge.from.node);
    if (!src || src.type !== 'model.loader') return null;
    const models = this.modelsPayload.models || [];
    const id = resolveLoaderSchemeId(src.data, models, this.modelsPayload.defaults || {});
    return models.find((m) => m.id === id) || null;
  }

  // ============ 渲染 ============

  ioHtml(node, leadingHtml = '') {
    const def = NODE_DEFS[node.type];
    const col = (ports, dir) => {
      if (!ports || !ports.length) return '';
      const rows = ports.map((p) => {
        const color = TYPE_COLORS[p.type] || '#b79bff';
        const typeText = TYPE_LABELS[p.type] || p.type;
        return `<div class="port-row ${dir}" title="${esc(p.label)} · ${esc(typeText)}">
          <span class="port ${dir}" data-port="${esc(p.id)}" data-port-dir="${dir}" data-port-type="${esc(p.type)}" style="--port-color:${color}"></span>
          <span class="port-label">${esc(p.label)}</span>
          <span class="port-type">${esc(typeText)}</span>
        </div>`;
      }).join('');
      return `<div class="io-col ${dir}">${rows}</div>`;
    };
    const inHtml = col(def.inputs, 'in');
    const outHtml = col(def.outputs, 'out');
    // 媒体素材节点：把预览画面放在端口区左侧，与输出端口并排，不再单独占一行。
    if (leadingHtml && !inHtml && outHtml) {
      return `<div class="node-io with-leading"><div class="io-leading">${leadingHtml}</div>${outHtml}</div>`;
    }
    if (!inHtml && !outHtml) return '';
    // 输入列与输出列并排（左进右出），不再上下分块堆叠。
    const cls = inHtml && outHtml ? ' both' : (inHtml ? ' only-in' : ' only-out');
    return `<div class="node-io${cls}">${inHtml}${outHtml}</div>`;
  }

  // 节点只保留输入输出端口、可操作控件、预览、告警与错误；静态说明与结果摘要提示一律不渲染。
  cleanFieldsHtml(html) {
    if (!html || !/[<(]/.test(html)) return html || '';
    const tpl = document.createElement('template');
    tpl.innerHTML = html;
    tpl.content.querySelectorAll('.field-hint, .field-note, .preview-meta').forEach((el) => el.remove());
    return tpl.innerHTML;
  }

  nodeHtml(node) {
    const def = NODE_DEFS[node.type];
    if (!def) return '';
    const catId = def.category;
    const cat = CATEGORIES[catId] || CATEGORIES.text;
    const state = node.state || 'idle';
    const statusText = state === 'running' ? '运行中' : state === 'done' ? '完成' : state === 'error' ? '失败' : '待运行';
    const selected = this.state.selection && this.state.selection.kind === 'node' && this.state.selection.id === node.id;
    const connected = new Set(this.state.edges.filter((e) => e.to.node === node.id).map((e) => e.to.port));
    const opts = {
      connected,
      models: this.modelsPayload.models || [],
      defaults: this.modelsPayload.defaults || {},
      config: this.modelsPayload.config || {},
      upstream: this.modelsPayload.upstream || {},
      connectedModelScheme: this.connectedModelScheme(node),
      personas: this.personasPayload || [],
      personasError: this.personasError || '',
      personasCustomError: this.personasCustomError || '',
      liveInput: (port) => this.liveInput(node, port),
    };
    let fieldsHtml = '';
    try {
      fieldsHtml = this.cleanFieldsHtml(def.fields(node, opts) || '');
    } catch (err) {
      fieldsHtml = `<div class="node-error">字段渲染失败：${esc(err && err.message ? err.message : err)}</div>`;
    }
    let leadingHtml = '';
    if (typeof def.leading === 'function') {
      try {
        leadingHtml = def.leading(node, opts) || '';
      } catch (err) {
        leadingHtml = `<div class="node-error">预览渲染失败：${esc(err && err.message ? err.message : err)}</div>`;
      }
    }
    const errorHtml = state === 'error' && node.error
      ? `<div class="node-error">${esc(node.error)}</div>` : '';
    const width = def.width || 276;
    return `<div class="node cat-${catId} state-${state}${node.collapsed ? ' collapsed' : ''}${selected ? ' selected' : ''}" data-node-id="${esc(node.id)}" data-node-type="${esc(node.type)}" style="left:${node.x}px;top:${node.y}px;width:${width}px;z-index:${node.z || 1}">
      <div class="node-head" data-drag-handle="1">
        <span class="node-cat-icon"><svg><use href="#${def.icon || cat.icon}"/></svg></span>
        <div class="node-title-wrap">
          <span class="node-title">${esc(def.title)}</span>
          <span class="node-cat-label">${esc(cat.label)}节点</span>
        </div>
        <span class="node-status">${statusText}</span>
        <span class="node-head-actions">
          <button class="node-icon-btn run" type="button" data-action="run-node" title="运行此节点（含上游依赖）" aria-label="运行此节点"><svg><use href="#i-play"/></svg></button>
          <button class="node-icon-btn" type="button" data-action="dup-node" title="复制节点" aria-label="复制节点"><svg><use href="#i-copy"/></svg></button>
          <button class="node-icon-btn" type="button" data-action="toggle-collapse" title="折叠 / 展开节点" aria-label="折叠或展开节点"><svg class="chev"><use href="#i-chevron"/></svg></button>
          <button class="node-icon-btn danger" type="button" data-action="del-node" title="删除节点" aria-label="删除节点"><svg><use href="#i-close"/></svg></button>
        </span>
      </div>
      <div class="node-body">
        ${this.ioHtml(node, leadingHtml)}
        <div class="node-fields">${fieldsHtml}</div>
        ${errorHtml}
      </div>
    </div>`;
  }

  renderAll() {
    this.nodesLayer.innerHTML = this.state.nodes.map((n) => this.nodeHtml(n)).join('');
    this.applyPreviewZooms();
    this.updateEdges();
    this.applySelection();
    this.applyView();
    this.refreshPendingHighlights();
  }

  renderNode(id) {
    const node = this.getNode(id);
    if (!node) return;
    const el = this.getNodeElement(id);
    if (!el) { this.renderAll(); return; }
    const tmp = document.createElement('div');
    tmp.innerHTML = this.nodeHtml(node);
    const fresh = tmp.firstElementChild;
    if (fresh) el.replaceWith(fresh);
    this.applyPreviewZoom(id);
    this.updateEdges();
    this.refreshPendingHighlights();
  }

  applyPreviewZooms() {
    for (const n of this.state.nodes) {
      if (NODE_DEFS[n.type]?.previewZoom) this.applyPreviewZoom(n.id);
    }
  }

  applyPreviewZoom(nodeId) {
    const el = this.getNodeElement(nodeId);
    if (!el) return;
    const scale = this.previewZoom.get(nodeId) || 1;
    const frame = el.querySelector(`.preview-frame[data-preview-node="${cssEsc(nodeId)}"]`);
    if (!frame) return;
    const img = frame.querySelector('.preview-img');
    const badge = frame.querySelector('[data-zoom-badge]');
    if (img) img.style.transform = scale === 1 ? '' : `scale(${scale.toFixed(3)})`;
    frame.classList.toggle('is-zoomed', scale !== 1);
    if (badge) badge.textContent = `${Math.round(scale * 100)}%`;
  }

  setPreviewZoom(nodeId, scale) {
    const next = clamp(scale, 0.5, 4);
    this.previewZoom.set(nodeId, next);
    this.applyPreviewZoom(nodeId);
  }

  // 上游节点完成后，刷新其下游依赖节点（尤其独立预览节点与模型连接提示）。
  refreshDependents(nodeId) {
    const affected = new Set();
    const queue = [nodeId];
    const seen = new Set([nodeId]);
    while (queue.length) {
      const cur = queue.shift();
      for (const e of this.state.edges) {
        if (e.from.node !== cur || seen.has(e.to.node)) continue;
        seen.add(e.to.node);
        const target = this.getNode(e.to.node);
        if (!target) continue;
        if (['text.preview', 'image.preview', 'video.preview', 'audio.preview', 'timeline.preview', 'mv.preview', 'perf.preview'].includes(target.type)) affected.add(target.id);
        queue.push(e.to.node);
      }
    }
    // 直接下游的生成/处理节点也需要更新模型方案提示与参数显隐
    for (const e of this.state.edges) {
      if (e.from.node !== nodeId) continue;
      const target = this.getNode(e.to.node);
      if (target && [
        'image.generate', 'image.region_edit', 'image.upscale', 'image.resize', 'image.long_split', 'image.tile_process', 'image.long_stitch',
        'video.generate', 'video.preview', 'video.compose',
        'story.plan', 'story.keyframes', 'story.fl2va', 'story.voice',
        'music.generate', 'tts.generate', 'audio.align', 'text.lyrics', 'persona.library',
        'mv.storyboard', 'mv.shots', 'mv.generate', 'mv.preview',
        'perf.hosts', 'perf.brief', 'perf.search', 'perf.script', 'perf.voice', 'perf.visuals', 'perf.bgm', 'perf.generate', 'perf.preview',
      ].includes(target.type)) affected.add(target.id);
    }
    for (const id of affected) this.renderNode(id);
    if (affected.size) this.updateEdges();
  }

  nodeStateUpdate(id, fn) {
    const node = this.getNode(id);
    if (!node) return;
    fn(node);
    this.renderNode(id);
  }

  setNodeRunning(id) {
    this.nodeStateUpdate(id, (n) => { n.state = 'running'; n.error = ''; n.result = null; });
  }

  setNodeResult(id, result) {
    const node = this.getNode(id);
    if (node && NODE_DEFS[node.type]?.previewZoom) this.previewZoom.delete(id);
    this.nodeStateUpdate(id, (n) => { n.state = 'done'; n.error = ''; n.result = result; });
    this.refreshDependents(id);
    this.updateEdges();
  }

  setNodeError(id, message) {
    this.nodeStateUpdate(id, (n) => { n.state = 'error'; n.error = String(message || '运行失败'); n.result = null; });
    this.refreshDependents(id);
    this.updateEdges();
  }

  setNodeIdle(id) {
    this.nodeStateUpdate(id, (n) => { n.state = 'idle'; n.error = ''; n.result = null; });
  }

  // ============ 视图变换 ============

  applyView() {
    const view = this.state.view;
    this.world.style.transform = `translate(${view.x}px, ${view.y}px) scale(${view.scale})`;
    this.viewport.style.setProperty('--grid-size', `${24 * view.scale}px`);
    this.viewport.style.setProperty('--grid-x', `${view.x}px`);
    this.viewport.style.setProperty('--grid-y', `${view.y}px`);
    if (this.zoomLabel) this.zoomLabel.textContent = `${Math.round(view.scale * 100)}%`;
    this.updateEdges();
  }

  onViewShow() {
    this.applyView();
    if (this.hooks.onGraphLoaded) this.hooks.onGraphLoaded(this.state.name);
  }

  screenToWorld(clientX, clientY) {
    const rect = this.viewport.getBoundingClientRect();
    const view = this.state.view;
    return {
      x: (clientX - rect.left - view.x) / view.scale,
      y: (clientY - rect.top - view.y) / view.scale,
    };
  }

  zoomAt(clientX, clientY, factor) {
    const rect = this.viewport.getBoundingClientRect();
    const view = this.state.view;
    const newScale = clamp(view.scale * factor, 0.25, 2);
    if (Math.abs(newScale - view.scale) < 0.0001) return;
    const wx = (clientX - rect.left - view.x) / view.scale;
    const wy = (clientY - rect.top - view.y) / view.scale;
    view.x = clientX - rect.left - wx * newScale;
    view.y = clientY - rect.top - wy * newScale;
    view.scale = newScale;
    this.applyView();
    this.schedulePersist();
  }

  zoomAtCenter(factor) {
    const rect = this.viewport.getBoundingClientRect();
    this.zoomAt(rect.left + rect.width / 2, rect.top + rect.height / 2, factor);
  }

  resetZoom() {
    const rect = this.viewport.getBoundingClientRect();
    const cx = rect.left + rect.width / 2;
    const cy = rect.top + rect.height / 2;
    const view = this.state.view;
    const wx = (cx - rect.left - view.x) / view.scale;
    const wy = (cy - rect.top - view.y) / view.scale;
    view.scale = 1;
    view.x = cx - rect.left - wx;
    view.y = cy - rect.top - wy;
    this.applyView();
    this.schedulePersist();
  }

  fitView() {
    const rect = this.viewport.getBoundingClientRect();
    const W = rect.width;
    const H = rect.height;
    if (W < 20 || H < 20) return;
    const nodes = this.state.nodes;
    if (!nodes.length) {
      this.state.view = { x: 60, y: 60, scale: 1 };
      this.applyView();
      return;
    }
    let minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity;
    for (const n of nodes) {
      const el = this.getNodeElement(n.id);
      const w = el ? el.offsetWidth : (NODE_DEFS[n.type]?.width || 276);
      const h = el ? el.offsetHeight : 160;
      minX = Math.min(minX, n.x);
      minY = Math.min(minY, n.y);
      maxX = Math.max(maxX, n.x + w);
      maxY = Math.max(maxY, n.y + h);
    }
    const bw = Math.max(80, maxX - minX);
    const bh = Math.max(80, maxY - minY);
    const pad = W < 560 ? 26 : 46;
    const queuePanel = document.getElementById('queue-panel');
    const queueOpen = queuePanel && !queuePanel.classList.contains('collapsed');
    const compute = (availW, availH, maxScale) => {
      const sc = clamp(Math.min((availW - pad * 2) / bw, (availH - pad * 2) / bh), 0.3, maxScale);
      return {
        scale: sc,
        x: pad + (availW - pad * 2 - bw * sc) / 2 - minX * sc,
        y: pad + (availH - pad * 2 - bh * sc) / 2 - minY * sc,
      };
    };
    // 先按整个视口适配，允许适度放大（默认观感更接近节点编辑视图）；
    // 若放大后任一节点与运行队列面板相交，再为队列预留右侧/下方空间重算。
    let availW = W;
    let availH = H;
    if (W <= 760 && queueOpen) {
      availH = Math.max(260, H - queuePanel.offsetHeight - 18);
    }
    let view = compute(availW, availH, 1.35);
    if (W > 760 && queueOpen) {
      const vr = this.viewport.getBoundingClientRect();
      const qr = queuePanel.getBoundingClientRect();
      const q = { left: qr.left - vr.left, top: qr.top - vr.top, right: qr.right - vr.left, bottom: qr.bottom - vr.top };
      const vpEl = this.getNodeElement(nodes[0]?.id);
      const hitQueue = nodes.some((n) => {
        const el = this.getNodeElement(n.id);
        const w = el ? el.offsetWidth : (NODE_DEFS[n.type]?.width || 276);
        const h = el ? el.offsetHeight : (vpEl ? vpEl.offsetHeight : 160);
        const left = view.x + n.x * view.scale;
        const top = view.y + n.y * view.scale;
        const right = left + w * view.scale;
        const bottom = top + h * view.scale;
        return Math.min(right, q.right) - Math.max(left, q.left) > 1 && Math.min(bottom, q.bottom) - Math.max(top, q.top) > 1;
      });
      if (hitQueue) {
        availW = Math.max(320, W - queuePanel.offsetWidth - 24);
        view = compute(availW, availH, 1.35);
      }
    }
    this.state.view = view;
    this.applyView();
    this.schedulePersist();
  }

  // ============ 端口坐标与连线 ============

  portWorldPos(nodeId, portId, dir) {
    const nodeEl = this.getNodeElement(nodeId);
    if (!nodeEl) return null;
    const portEl = nodeEl.querySelector(`.port.${dir}[data-port="${cssEsc(portId)}"]`);
    if (!portEl) return null;
    const pr = portEl.getBoundingClientRect();
    const vr = this.viewport.getBoundingClientRect();
    const view = this.state.view;
    return {
      x: (pr.left + pr.width / 2 - vr.left - view.x) / view.scale,
      y: (pr.top + pr.height / 2 - vr.top - view.y) / view.scale,
    };
  }

  updateEdges() {
    const parts = [];
    const defs = [];
    for (const edge of this.state.edges) {
      const fromNode = this.getNode(edge.from.node);
      const toNode = this.getNode(edge.to.node);
      if (!fromNode || !toNode) continue;
      const outPort = this.getOutputs(fromNode, edge.from.port);
      if (!outPort) continue;
      const p0 = this.portWorldPos(edge.from.node, edge.from.port, 'out');
      const p3 = this.portWorldPos(edge.to.node, edge.to.port, 'in');
      if (!p0 || !p3) continue;
      const d = cubicPath(p0, p3);
      const mid = cubicMid(p0, p3);
      const color = TYPE_COLORS[outPort.type] || '#b79bff';
      const inPort = this.getInputs(toNode, edge.to.port);
      const inColor = inPort ? (TYPE_COLORS[inPort.type] || color) : color;
      const endColor = inColor === color ? tintHex(color, 0.36) : inColor;
      const gid = 'eg-' + String(edge.id).replace(/[^a-zA-Z0-9_-]/g, '') + '-' + defs.length;
      defs.push(`<linearGradient id="${gid}" gradientUnits="userSpaceOnUse" x1="${p0.x.toFixed(1)}" y1="${p0.y.toFixed(1)}" x2="${p3.x.toFixed(1)}" y2="${p3.y.toFixed(1)}"><stop offset="0" stop-color="${color}"/><stop offset="1" stop-color="${endColor}"/></linearGradient>`);
      const stroke = `url(#${gid})`;
      const selected = this.state.selection && this.state.selection.kind === 'edge' && this.state.selection.id === edge.id;
      parts.push(`<g class="edge-group${selected ? ' selected' : ''}" data-edge-id="${esc(edge.id)}">
        <path class="edge-hit" d="${d}"><title>点击选中连线；悬停或选中后点击 × 断开</title></path>
        <path class="edge-glow" d="${d}" stroke="${stroke}"/>
        <path class="edge-line" d="${d}" stroke="${stroke}"/>
        <g class="edge-del" data-edge-del="${esc(edge.id)}" transform="translate(${mid.x.toFixed(1)},${mid.y.toFixed(1)})" role="button" aria-label="断开连线">
          <circle class="del-hit" r="17"></circle>
          <circle class="del-bg" r="11"></circle>
          <path class="del-x" d="M-4 -4L4 4M4 -4L-4 4"></path>
        </g>
      </g>`);
    }
    const temp = this.drag && this.drag.kind === 'link' ? this.drag.tempPath : '';
    if (temp) parts.push(`<path id="temp-link" class="temp-link" d="${temp}"></path>`);
    this.svg.innerHTML = (defs.length ? `<defs>${defs.join('')}</defs>` : '') + parts.join('');
    // 端口连接态
    this.nodesLayer.querySelectorAll('.port.connected').forEach((el) => el.classList.remove('connected'));
    for (const edge of this.state.edges) {
      const src = this.nodesLayer.querySelector(`.node[data-node-id="${cssEsc(edge.from.node)}"] .port.out[data-port="${cssEsc(edge.from.port)}"]`);
      const dst = this.nodesLayer.querySelector(`.node[data-node-id="${cssEsc(edge.to.node)}"] .port.in[data-port="${cssEsc(edge.to.port)}"]`);
      if (src) src.classList.add('connected');
      if (dst) dst.classList.add('connected');
    }
  }

  // ============ 选择 / 增删 ============

  select(selection) {
    this.state.selection = selection;
    this.applySelection();
    if (selection && selection.kind === 'node') {
      const node = this.getNode(selection.id);
      const el = this.getNodeElement(selection.id);
      if (node && el) {
        node.z = ++this.zTop;
        el.style.zIndex = String(node.z);
      }
    }
  }

  applySelection() {
    const sel = this.state.selection;
    this.nodesLayer.querySelectorAll('.node').forEach((el) => {
      const on = !!(sel && sel.kind === 'node' && sel.id === el.dataset.nodeId);
      el.classList.toggle('selected', on);
    });
    this.svg.querySelectorAll('.edge-group').forEach((g) => {
      const on = !!(sel && sel.kind === 'edge' && sel.id === g.getAttribute('data-edge-id'));
      g.classList.toggle('selected', on);
    });
  }

  addNode(type, x, y, data = {}, { select = true } = {}) {
    const def = NODE_DEFS[type];
    if (!def) return null;
    const nodeData = { ...(data || {}) };
    if (type === 'model.loader') {
      if (!nodeData.kindHint && !nodeData.schemeId) nodeData.kindHint = '';
    }
    const node = {
      id: this.uid(type.replace('.', '-')),
      type,
      x: Math.round(x), y: Math.round(y),
      collapsed: false,
      data: nodeData,
      state: 'idle', error: '', result: null,
      z: ++this.zTop,
    };
    this.state.nodes.push(node);
    const html = this.nodeHtml(node);
    this.nodesLayer.insertAdjacentHTML('beforeend', html);
    if (select) this.select({ kind: 'node', id: node.id });
    this.updateEdges();
    this.schedulePersist();
    return node;
  }

  removeNode(id) {
    const node = this.getNode(id);
    if (!node) return;
    this.state.nodes = this.state.nodes.filter((n) => n.id !== id);
    const touched = new Set();
    const removedEdgeIds = new Set();
    for (const e of this.state.edges) {
      if (e.from.node === id || e.to.node === id) {
        removedEdgeIds.add(e.id);
        touched.add(e.from.node === id ? e.to.node : e.from.node);
      }
    }
    touched.delete(id);
    this.state.edges = this.state.edges.filter((e) => e.from.node !== id && e.to.node !== id);
    const sel = this.state.selection;
    if (sel && ((sel.kind === 'node' && sel.id === id) || (sel.kind === 'edge' && removedEdgeIds.has(sel.id)))) {
      this.state.selection = null;
    }
    const el = this.getNodeElement(id);
    if (el) el.remove();
    // 删除节点后，重新渲染原来相连的上下游节点，避免连接提示、预览内容残留旧状态。
    for (const tid of touched) {
      const target = this.getNode(tid);
      if (target) this.renderNode(tid);
    }
    this.updateEdges();
    this.applySelection();
    this.schedulePersist();
  }

  duplicateNode(id) {
    const src = this.getNode(id);
    if (!src) return;
    const clone = JSON.parse(JSON.stringify(src.data || {}));
    const node = this.addNode(src.type, src.x + 34, src.y + 34, clone);
    if (node) this.refreshDependents(node.id);
  }

  toggleCollapse(id) {
    const node = this.getNode(id);
    if (!node) return;
    node.collapsed = !node.collapsed;
    this.renderNode(id);
    this.updateEdges();
    this.schedulePersist();
  }

  connect(rawFrom, rawTo) {
    let from = rawFrom, to = rawTo;
    if (from.dir === 'in' && to.dir === 'out') [from, to] = [to, from];
    if (from.dir !== 'out' || to.dir !== 'in') return false;
    if (from.node === to.node) { this.hooks.onToast?.('不能把节点连接到自己', 'error'); return false; }
    const fromNode = this.getNode(from.node);
    const toNode = this.getNode(to.node);
    if (!fromNode || !toNode) return false;
    const outPort = this.getOutputs(fromNode, from.port);
    const inPort = this.getInputs(toNode, to.port);
    if (!outPort || !inPort) return false;
    if (!typesCompatible(outPort.type, inPort.type)) {
      this.hooks.onToast?.(`端口类型不兼容：${TYPE_LABELS[outPort.type] || outPort.type} → ${TYPE_LABELS[inPort.type] || inPort.type}`, 'error');
      return false;
    }
    // 输入端口单连接：新连线替换旧连线
    const existingSame = this.state.edges.find((e) => e.from.node === from.node && e.from.port === from.port && e.to.node === to.node && e.to.port === to.port);
    if (existingSame) return false;
    this.state.edges = this.state.edges.filter((e) => !(e.to.node === to.node && e.to.port === to.port));
    const edge = {
      id: this.uid('edge'),
      from: { node: from.node, port: from.port },
      to: { node: to.node, port: to.port },
    };
    this.state.edges.push(edge);
    this.state.selection = null;
    this.updateEdges();
    this.refreshDependents(from.node);
    this.schedulePersist();
    return true;
  }

  disconnect(edgeId) {
    const edge = this.getEdge(edgeId);
    if (!edge) return;
    this.state.edges = this.state.edges.filter((e) => e.id !== edgeId);
    if (this.state.selection && this.state.selection.kind === 'edge' && this.state.selection.id === edgeId) {
      this.state.selection = null;
    }
    this.updateEdges();
    // 连线已移除，先直接重绘接收端节点（更新「未连接 / 已连接」提示与预览占位），
    // 再刷新发送端可能影响到的下游节点。
    const target = this.getNode(edge.to.node);
    const source = this.getNode(edge.from.node);
    if (target) this.renderNode(target.id);
    if (source) this.refreshDependents(source.id);
    if (target) this.refreshDependents(target.id);
    this.applySelection();
    this.schedulePersist();
  }

  // ============ 交互：拖拽 / 平移 / 拖线 ============

  bindEvents() {
    this.viewport.addEventListener('pointerdown', (e) => this.onPointerDown(e));
    document.addEventListener('pointermove', (e) => this.onPointerMove(e));
    document.addEventListener('pointerup', (e) => this.onPointerUp(e));
    document.addEventListener('pointercancel', (e) => this.onPointerUp(e));

    this.viewport.addEventListener('wheel', (e) => {
      // 节点内输入控件保留原生滚动，不缩放画布。
      if (e.target.closest('textarea, input, select, .menu')) return;
      // 图片预览节点：滚轮缩放预览图本身（0.5x–4x），不缩放画布。
      const frame = e.target.closest('.preview-frame');
      if (frame) {
        const nodeEl = frame.closest('.node');
        const nodeId = nodeEl?.dataset.nodeId;
        if (nodeId) {
          e.preventDefault();
          e.stopPropagation();
          const cur = this.previewZoom.get(nodeId) || 1;
          this.setPreviewZoom(nodeId, cur * Math.exp(-e.deltaY * 0.0015));
        }
        return;
      }
      e.preventDefault();
      const factor = Math.exp(-e.deltaY * 0.0012);
      this.zoomAt(e.clientX, e.clientY, factor);
    }, { passive: false });

    this.viewport.addEventListener('contextmenu', (e) => {
      e.preventDefault();
      const nodeEl = e.target.closest('.node');
      if (nodeEl) {
        this.openNodeMenu(nodeEl.dataset.nodeId, e.clientX, e.clientY);
      } else if (!e.target.closest('.edge-group')) {
        const w = this.screenToWorld(e.clientX, e.clientY);
        this.openAddMenu(e.clientX, e.clientY, w.x, w.y);
      }
    });

    this.viewport.addEventListener('dblclick', (e) => {
      if (e.target.closest('.node, .edge-group')) return;
      const w = this.screenToWorld(e.clientX, e.clientY);
      this.openAddMenu(e.clientX, e.clientY, w.x, w.y);
    });

    this.nodesLayer.addEventListener('input', (e) => this.onFieldInput(e));
    this.nodesLayer.addEventListener('change', (e) => this.onFieldChange(e));
    this.nodesLayer.addEventListener('click', (e) => this.onNodesClick(e));

    this.svg.addEventListener('click', (e) => {
      const del = e.target.closest('.edge-del');
      if (del) {
        e.stopPropagation();
        const id = del.getAttribute('data-edge-del') || del.closest('.edge-group')?.getAttribute('data-edge-id');
        if (id) this.disconnect(id);
        return;
      }
      const group = e.target.closest('.edge-group');
      if (group) {
        e.stopPropagation();
        this.select({ kind: 'edge', id: group.getAttribute('data-edge-id') });
      }
    });

    document.addEventListener('pointerdown', (e) => {
      if (e.target.closest('#canvas-menu, #node-menu')) return;
      this.closeMenus();
    }, true);

    document.addEventListener('keydown', (e) => {
      const t = e.target;
      const typing = t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.tagName === 'SELECT' || t.isContentEditable);
      if (e.key === 'Escape') {
        if (this.drag) { this.endDrag(); return; }
        if (!this.canvasMenu.hidden || !this.nodeMenu.hidden) { this.closeMenus(); return; }
        if (this.pendingOut) { this.clearPendingOut(); return; }
        if (this.state.selection) { this.select(null); return; }
        return;
      }
      if (typing) return;
      if (e.key === 'Delete' || e.key === 'Backspace') {
        const sel = this.state.selection;
        if (!sel) return;
        e.preventDefault();
        if (sel.kind === 'edge') this.disconnect(sel.id);
        else if (sel.kind === 'node') this.removeNode(sel.id);
      }
    });

    // 菜单点击
    this.canvasMenu.addEventListener('click', (e) => {
      const btn = e.target.closest('[data-add-type]');
      if (!btn) return;
      const type = btn.getAttribute('data-add-type');
      this.closeMenus();
      const offsetX = 132, offsetY = 44;
      const node = this.addNode(type, this.menuWorld.x - offsetX, this.menuWorld.y - offsetY, {});
      if (node) this.refreshDependents(node.id);
    });
    this.nodeMenu.addEventListener('click', (e) => {
      const btn = e.target.closest('[data-node-menu-action]');
      if (!btn) return;
      const action = btn.getAttribute('data-node-menu-action');
      const id = this.nodeMenuTarget;
      this.closeMenus();
      if (!id) return;
      if (action === 'run') this.hooks.onRunNode?.(id);
      else if (action === 'duplicate') this.duplicateNode(id);
      else if (action === 'collapse') this.toggleCollapse(id);
      else if (action === 'delete') this.removeNode(id);
    });

    const ro = new ResizeObserver(() => {
      if (!document.getElementById('graph-view')?.hidden) this.updateEdges();
    });
    ro.observe(this.viewport);
  }

  onPointerDown(e) {
    if (e.button === 2) return;
    this.closeMenus();
    const portEl = e.target.closest('.port');
    if (portEl) {
      e.preventDefault();
      e.stopPropagation();
      this.startLinkDrag(portEl, e);
      return;
    }
    const nodeEl = e.target.closest('.node');
    if (nodeEl) {
      const nodeId = nodeEl.dataset.nodeId;
      if (e.target.closest('.node-head') && !e.target.closest('button, input, select, textarea')) {
        e.preventDefault();
        this.startNodeDrag(nodeEl, nodeId, e);
        return;
      }
      if (!e.target.closest('button, input, select, textarea, audio, a')) {
        this.select({ kind: 'node', id: nodeId });
      } else if (!e.target.closest('button')) {
        this.select({ kind: 'node', id: nodeId });
      }
      return;
    }
    if (e.target.closest('.edge-group')) return;
    if (e.button !== 0 && e.button !== 1) return;
    e.preventDefault();
    this.select(null);
    this.startPan(e);
  }

  startPan(e) {
    this.clearPendingOut();
    const view = this.state.view;
    this.drag = { kind: 'pan', startX: e.clientX, startY: e.clientY, viewX: view.x, viewY: view.y };
    this.viewport.classList.add('panning');
  }

  startNodeDrag(nodeEl, nodeId, e) {
    const node = this.getNode(nodeId);
    if (!node) return;
    this.select({ kind: 'node', id: nodeId });
    this.clearPendingOut();
    this.drag = {
      kind: 'node', nodeId, nodeEl,
      startX: e.clientX, startY: e.clientY,
      origX: node.x, origY: node.y,
      moved: false,
    };
  }

  startLinkDrag(portEl, e) {
    const nodeEl = portEl.closest('.node');
    if (!nodeEl) return;
    const nodeId = nodeEl.dataset.nodeId;
    const portId = portEl.dataset.port;
    const dir = portEl.dataset.portDir;
    const portType = portEl.dataset.portType;

    // 已有 pending 输出时，点击兼容的输入端口直接连接。
    if (this.pendingOut && dir === 'in') {
      const ok = this.connect(
        { node: this.pendingOut.nodeId, port: this.pendingOut.portId, dir: 'out', type: this.pendingOut.type },
        { node: nodeId, port: portId, dir: 'in', type: portType },
      );
      if (ok) this.clearPendingOut();
      return;
    }
    if (this.pendingOut && dir === 'out') {
      if (this.pendingOut.nodeId === nodeId && this.pendingOut.portId === portId) {
        this.clearPendingOut();
        return;
      }
      this.clearPendingOut();
    }
    const startPos = this.portWorldPos(nodeId, portId, dir);
    this.drag = {
      kind: 'link', startNode: nodeId, startPort: portId, startDir: dir, startType: portType,
      startX: e.clientX, startY: e.clientY, moved: false, tempPath: '', startPos,
    };
    this.viewport.setPointerCapture?.(e.pointerId);
  }

  onPointerMove(e) {
    const drag = this.drag;
    if (!drag) return;
    if (drag.kind === 'pan') {
      const view = this.state.view;
      view.x = drag.viewX + (e.clientX - drag.startX);
      view.y = drag.viewY + (e.clientY - drag.startY);
      this.applyView();
      return;
    }
    if (drag.kind === 'node') {
      const dx = (e.clientX - drag.startX) / this.state.view.scale;
      const dy = (e.clientY - drag.startY) / this.state.view.scale;
      if (Math.abs(dx) + Math.abs(dy) > 1) drag.moved = true;
      const node = this.getNode(drag.nodeId);
      if (!node) return;
      node.x = clamp(drag.origX + dx, -400, 5600);
      node.y = clamp(drag.origY + dy, -400, 3600);
      drag.nodeEl.style.left = `${node.x}px`;
      drag.nodeEl.style.top = `${node.y}px`;
      this.updateEdges();
      return;
    }
    if (drag.kind === 'link') {
      const dist = Math.hypot(e.clientX - drag.startX, e.clientY - drag.startY);
      if (dist > 4) drag.moved = true;
      if (!drag.moved) return;
      const w = this.screenToWorld(e.clientX, e.clientY);
      drag.tempPath = drag.startDir === 'out'
        ? cubicPath(drag.startPos, w)
        : cubicPath(w, drag.startPos);
      this.updateEdges();
      this.highlightLinkTargets(drag, e.clientX, e.clientY);
    }
  }

  onPointerUp(e) {
    const drag = this.drag;
    if (!drag) return;
    if (drag.kind === 'pan') {
      this.drag = null;
      this.viewport.classList.remove('panning');
      this.schedulePersist();
      return;
    }
    if (drag.kind === 'node') {
      this.drag = null;
      if (drag.moved) {
        this.refreshDependents(drag.nodeId);
        this.schedulePersist();
      }
      return;
    }
    if (drag.kind === 'link') {
      const moved = drag.moved;
      this.drag = null;
      this.clearLinkHighlights();
      if (!moved) {
        this.updateEdges();
        this.handlePortClick(drag);
        return;
      }
      const targetEl = document.elementFromPoint(e.clientX, e.clientY);
      const portEl = targetEl ? targetEl.closest('.port') : null;
      if (portEl) {
        const pNode = portEl.closest('.node')?.dataset.nodeId;
        const pId = portEl.dataset.port;
        const pDir = portEl.dataset.portDir;
        const pType = portEl.dataset.portType;
        if (pNode && pDir !== drag.startDir) {
          this.connect(
            { node: drag.startNode, port: drag.startPort, dir: drag.startDir, type: drag.startType },
            { node: pNode, port: pId, dir: pDir, type: pType },
          );
        }
      }
      this.updateEdges();
      this.refreshPendingHighlights();
    }
  }

  endDrag() {
    if (!this.drag) return;
    if (this.drag.kind === 'pan') this.viewport.classList.remove('panning');
    this.drag = null;
    this.clearLinkHighlights();
    this.updateEdges();
  }

  handlePortClick(drag) {
    if (drag.startDir === 'out') {
      if (this.pendingOut && this.pendingOut.nodeId === drag.startNode && this.pendingOut.portId === drag.startPort) {
        this.clearPendingOut();
        return;
      }
      this.pendingOut = { nodeId: drag.startNode, portId: drag.startPort, type: drag.startType };
      this.refreshPendingHighlights();
      this.hooks.onToast?.('已选中输出端口，点击任意兼容的输入端口完成连线', 'info');
      return;
    }
    // 点击输入端口：若已有连线则选中它（显示 × 按钮）
    const existing = this.incomingEdge(drag.startNode, drag.startPort);
    if (existing) this.select({ kind: 'edge', id: existing.id });
  }

  clearPendingOut() {
    if (!this.pendingOut) return;
    this.pendingOut = null;
    this.refreshPendingHighlights();
  }

  refreshPendingHighlights() {
    this.nodesLayer.querySelectorAll('.port.pending-src, .port.compatible, .port.drop-ok').forEach((el) => {
      el.classList.remove('pending-src', 'compatible', 'drop-ok');
    });
    if (!this.pendingOut) return;
    const srcEl = this.nodesLayer.querySelector(`.node[data-node-id="${cssEsc(this.pendingOut.nodeId)}"] .port.out[data-port="${cssEsc(this.pendingOut.portId)}"]`);
    if (srcEl) srcEl.classList.add('pending-src');
    this.nodesLayer.querySelectorAll('.port.in').forEach((el) => {
      const nodeEl = el.closest('.node');
      if (!nodeEl || nodeEl.dataset.nodeId === this.pendingOut.nodeId) return;
      if (typesCompatible(this.pendingOut.type, el.dataset.portType)) el.classList.add('compatible');
    });
  }

  highlightLinkTargets(drag, clientX, clientY) {
    const wantDir = drag.startDir === 'out' ? 'in' : 'out';
    let hovered = null;
    const hit = document.elementFromPoint(clientX, clientY);
    if (hit) hovered = hit.closest('.port');
    this.nodesLayer.querySelectorAll('.port').forEach((el) => {
      const nodeEl = el.closest('.node');
      const sameNode = nodeEl && nodeEl.dataset.nodeId === drag.startNode;
      const dirOk = el.dataset.portDir === wantDir;
      const typeOk = drag.startDir === 'out'
        ? typesCompatible(drag.startType, el.dataset.portType)
        : typesCompatible(el.dataset.portType, drag.startType);
      const ok = !sameNode && dirOk && typeOk;
      el.classList.toggle('compatible', ok);
      el.classList.toggle('drop-ok', ok && el === hovered);
    });
  }

  clearLinkHighlights() {
    this.nodesLayer.querySelectorAll('.port.compatible, .port.drop-ok').forEach((el) => {
      el.classList.remove('compatible', 'drop-ok');
    });
  }

  // ============ 字段输入与节点按钮 ============

  onFieldInput(e) {
    const field = e.target.closest('[data-field]');
    if (!field) return;
    if (field.tagName === 'SELECT') return; // select 在 change 中处理
    const nodeEl = field.closest('.node');
    const node = nodeEl && this.getNode(nodeEl.dataset.nodeId);
    if (!node) return;
    const key = field.dataset.field;
    let value = field.value;
    if (field.type === 'number') {
      value = value === '' ? '' : (Number.isFinite(Number(value)) ? Number(value) : '');
    } else if (field.type === 'range') {
      value = Number(value);
      const rv = nodeEl.querySelector(`[data-range-for="${cssEsc(key)}"]`);
      if (rv) {
        const digits = field.dataset.rangeDigits === undefined
          ? 2
          : Math.max(0, Math.min(4, Number(field.dataset.rangeDigits) || 0));
        const suffix = field.dataset.rangeSuffix || '';
        rv.textContent = `${digits === 2 ? value.toFixed(2) : value.toFixed(digits)}${suffix}`;
      }
    }
    node.data[key] = value;
    this.schedulePersist();
  }

  onFieldChange(e) {
    if (e.target && e.target.type === 'checkbox' && e.target.dataset && e.target.dataset.multiField) {
      // 多选字段（演出主持 hostIds）：维护 node.data[multiField] 数组并刷新依赖。
      const nodeEl = e.target.closest('.node');
      const node = nodeEl && this.getNode(nodeEl.dataset.nodeId);
      if (!node) return;
      const multiKey = e.target.dataset.multiField;
      const defaultForKind = multiKey === 'hostIds'
        ? (getPerfCatalog().defaultHostIds || []).map(String)
        : [];
      const current = Array.isArray(node.data[multiKey])
        ? node.data[multiKey].map(String)
        : defaultForKind.slice();
      const set = new Set(current);
      if (e.target.checked) set.add(String(e.target.value)); else set.delete(String(e.target.value));
      node.data[multiKey] = Array.from(set);
      this.renderNode(node.id);
      this.refreshDependents(node.id);
      this.schedulePersist();
      return;
    }
    const field = e.target.closest('[data-field]');
    if (!field) return;
    const nodeEl = field.closest('.node');
    const node = nodeEl && this.getNode(nodeEl.dataset.nodeId);
    if (!node) return;
    const key = field.dataset.field;
    if (key === 'schemeSelect') {
      if (!field.value) return;
      node.data.schemeId = field.value;
      this.renderNode(node.id);
      this.refreshDependents(node.id);
      this.schedulePersist();
      return;
    }
    if (field.tagName === 'SELECT') {
      node.data[key] = field.value;
      if (field.dataset.rerender === '1') {
        this.renderNode(node.id);
        this.refreshDependents(node.id);
      }
      this.schedulePersist();
      return;
    }
    if (field.type === 'number') {
      const raw = field.value;
      node.data[key] = raw === '' ? '' : (Number.isFinite(Number(raw)) ? Number(raw) : '');
    }
    this.schedulePersist();
  }

  onNodesClick(e) {
    const btn = e.target.closest('[data-action]');
    if (!btn) return;
    const nodeEl = btn.closest('.node');
    const node = nodeEl && this.getNode(nodeEl.dataset.nodeId);
    if (!node) return;
    const action = btn.dataset.action;
    if (action === 'run-node') { e.stopPropagation(); this.hooks.onRunNode?.(node.id); return; }
    if (action === 'dup-node') { e.stopPropagation(); this.duplicateNode(node.id); return; }
    if (action === 'del-node') { e.stopPropagation(); this.removeNode(node.id); return; }
    if (action === 'toggle-collapse') { e.stopPropagation(); this.toggleCollapse(node.id); return; }
    if (this.hooks.onNodeAction) this.hooks.onNodeAction(action, node, btn, e);
  }

  // ============ 添加节点菜单 / 节点菜单 ============

  openAddMenu(clientX, clientY, worldX, worldY) {
    this.closeMenus();
    this.menuWorld = { x: worldX, y: worldY };
    const parts = [`<div class="menu-head"><div><div class="mh-title">添加节点</div><div class="mh-sub">单一职责 · 通用可组合</div></div><span class="menu-count">${NODE_ORDER.length} 个节点</span></div>`];
    for (const catId of ['model', 'persona', 'text', 'image', 'audio', 'video', 'performance']) {
      const cat = CATEGORIES[catId];
      const types = NODE_ORDER.filter((t) => NODE_DEFS[t].category === catId);
      if (!types.length) continue;
      parts.push(`<div class="menu-cat" style="--cat-color:${cat.color}">
        <div class="menu-cat-title"><i></i>${esc(cat.label)}节点</div>
        <div class="menu-grid">${types.map((t) => {
          const def = NODE_DEFS[t];
          return `<button class="add-item" type="button" data-add-type="${esc(t)}" style="--item-color:${cat.color}" title="${esc(def.menuDesc || def.title)}">
            <span class="ai-icon"><svg><use href="#${def.icon || cat.icon}"/></svg></span>
            <span class="ai-text"><span class="ai-name">${esc(def.title)}</span><span class="ai-desc">${esc(def.menuDesc || '')}</span></span>
          </button>`;
        }).join('')}</div>
      </div>`);
    }
    this.canvasMenu.innerHTML = parts.join('');
    this.canvasMenu.hidden = false;
    this.positionMenu(this.canvasMenu, clientX, clientY);
  }

  openNodeMenu(nodeId, clientX, clientY) {
    this.closeMenus();
    const node = this.getNode(nodeId);
    if (!node) return;
    this.nodeMenuTarget = nodeId;
    this.select({ kind: 'node', id: nodeId });
    this.nodeMenu.innerHTML = `
      <button type="button" data-node-menu-action="run"><svg><use href="#i-play"/></svg>运行此节点（含上游）</button>
      <button type="button" data-node-menu-action="duplicate"><svg><use href="#i-copy"/></svg>复制节点</button>
      <button type="button" data-node-menu-action="collapse"><svg><use href="#i-chevron"/></svg>${node.collapsed ? '展开节点' : '折叠节点'}</button>
      <div class="mn-sep"></div>
      <button type="button" class="danger" data-node-menu-action="delete"><svg><use href="#i-trash"/></svg>删除节点</button>`;
    this.nodeMenu.hidden = false;
    this.positionMenu(this.nodeMenu, clientX, clientY);
  }

  positionMenu(menu, x, y) {
    const margin = 8;
    const rect = menu.getBoundingClientRect();
    const vw = window.innerWidth;
    const vh = window.innerHeight;
    let left = x;
    let top = y;
    if (left + rect.width > vw - margin) left = vw - rect.width - margin;
    if (top + rect.height > vh - margin) top = vh - rect.height - margin;
    left = Math.max(margin, left);
    top = Math.max(margin, top);
    menu.style.left = `${left}px`;
    menu.style.top = `${top}px`;
  }

  openAddMenuAtViewportCenter() {
    const rect = this.viewport.getBoundingClientRect();
    const cx = rect.left + rect.width / 2;
    const cy = rect.top + rect.height / 2;
    const w = this.screenToWorld(cx, cy);
    this.openAddMenu(cx, cy, w.x, w.y);
  }

  closeMenus() {
    if (this.canvasMenu) this.canvasMenu.hidden = true;
    if (this.nodeMenu) this.nodeMenu.hidden = true;
    this.nodeMenuTarget = null;
  }
}