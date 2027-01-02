// main.js：星月艺术工坊入口，负责顶栏、状态、模板、模态框、资源库联动与节点动作。
import {
  api, fetchText, formatBytes,
} from './api.js';
import {
  NODE_DEFS, decorateModelsPayload, resolveLoaderSchemeId, esc,
} from './node-defs.js';
import { GraphEditor } from './graph.js';
import { Runner } from './runner.js';
import { LibraryView } from './library.js';
import { TEMPLATES, TEMPLATE_GROUPS, templateById } from './templates.js';
import {
  probeImage, longLayoutGeometry, validateLongSegments, ratioLabel,
} from './image-ops.js';
import {
  REGION_EDIT_DEFAULTS, normalizeRegion, planRegionEdit,
} from './region-edit.js';
import { RESOURCE_META_HTML, fillResourceMeta } from './resource-meta.js';
import { formatClock } from './mv.js';
import { loadPerfCatalog, getPerfCatalog } from './performance.js';

const WORKFLOW_STORAGE_KEY = 'lunar.artstudio.workflow.v1';
const $ = (id) => document.getElementById(id);

let editor = null;
let runner = null;
let libraryView = null;
let modelsPayload = { models: [], defaults: {}, config: {}, upstream: {} };
let personasPayload = { personas: [], source: '', error: '' };
let modalOnClose = null;
let fileResolver = null;
let statusTimer = null;
let statusWasReady = null;
let chipBusy = false;

// ============ 基础 UI：Toast ============

function showToast(message, type = 'info') {
  const box = $('toasts');
  if (!box) return;
  const el = document.createElement('div');
  el.className = `toast ${type}`;
  const icon = type === 'success' ? 'i-check' : type === 'error' ? 'i-alert' : 'i-clock';
  el.innerHTML = `<svg><use href="#${icon}"/></svg><span>${esc(message)}</span>`;
  box.appendChild(el);
  setTimeout(() => el.remove(), type === 'error' ? 4600 : 3200);
}

function stamp() {
  const d = new Date();
  const p = (v) => String(v).padStart(2, '0');
  return `${d.getFullYear()}${p(d.getMonth() + 1)}${p(d.getDate())}-${p(d.getHours())}${p(d.getMinutes())}${p(d.getSeconds())}`;
}

// ============ 模态框 / 大图 / 资源选择器 ============

function openModal(html, { cls = '', onClose = null } = {}) {
  const root = $('modal-root');
  const card = $('modal-card');
  modalOnClose = onClose;
  card.className = `modal-card ${cls}`.trim();
  card.innerHTML = html;
  root.hidden = false;
  return card;
}

function closeModal(result = null) {
  const root = $('modal-root');
  if (root.hidden) return;
  root.hidden = true;
  $('modal-card').innerHTML = '';
  const cb = modalOnClose;
  modalOnClose = null;
  if (cb) cb(result);
}

function modalHead(title, sub = '') {
  return `<div class="modal-head">
    <div class="modal-title-wrap" style="flex:1;min-width:0">
      <div class="modal-title">${esc(title)}</div>
      ${sub ? `<div class="modal-sub">${esc(sub)}</div>` : ''}
    </div>
    <button class="modal-close" type="button" data-modal-close aria-label="关闭"><svg><use href="#i-close"/></svg></button>
  </div>`;
}

// hydrateLightboxMeta：灯箱预览带资源库路径时补全资源元数据 / 回收状态（与项目文件预览共用面板）。
function hydrateLightboxMeta(card, path) {
  if (!card || !path) return;
  api.projectMeta(path).then((data) => {
    if (card.isConnected) fillResourceMeta(card, data && data.ok ? data.meta : null);
  }).catch(() => {
    if (card.isConnected) fillResourceMeta(card, null);
  });
}

function openVideoModal({ url, name = '视频预览', sub = '', path = '', poster = '' }) {
  if (!url) return;
  const card = openModal(`${modalHead(name, sub)}
    <div class="modal-body lightbox-body${path ? ' has-resource' : ''}">
      <div class="lightbox-media"><video class="mv-open-video" controls autoplay playsinline preload="metadata"${poster ? ` poster="${esc(poster)}"` : ''} src="${esc(url)}"></video></div>
      ${path ? RESOURCE_META_HTML : ''}
      <div class="lightbox-foot">
        <span>视频文件${path ? ` · <code>${esc(path)}</code>` : ''}</span>
        <button class="btn sm outline" type="button" data-modal-close>关闭</button>
      </div>
    </div>`, { cls: 'lightbox-card' });
  hydrateLightboxMeta(card, path);
}

function openMvHtmlModal(url, title = '音乐 MV', sub = '') {
  if (!url) return;
  openModal(`${modalHead(title || '音乐 MV', sub)}
    <div class="modal-body">
      <iframe class="mv-open-frame" src="${esc(url)}" title="${esc(title || '音乐 MV')} · HTML 预览" allow="autoplay; fullscreen"></iframe>
    </div>`, { cls: 'mv-open-card' });
}

function openLightbox({ kind = 'image', url, name = '', sub = '', path = '', poster = '' }) {
  if (!url) return;
  if (kind === 'video') {
    openVideoModal({ url, name: name || '视频预览', sub, path, poster });
    return;
  }
  if (kind === 'html' || kind === 'mv') {
    openMvHtmlModal(url, name || '音乐 MV', sub);
    return;
  }
  if (kind === 'audio') {
    const audioCard = openModal(`${modalHead(name || '音频预览', sub)}
      <div class="modal-body lightbox-body${path ? ' has-resource' : ''}">
        <div class="lightbox-media audio"><audio controls autoplay preload="metadata" src="${esc(url)}"></audio></div>
        ${path ? RESOURCE_META_HTML : ''}
        <div class="lightbox-foot">
          <span>音频文件${path ? ` · <code>${esc(path)}</code>` : ''}</span>
          <button class="btn sm outline" type="button" data-modal-close>关闭</button>
        </div>
      </div>`);
    hydrateLightboxMeta(audioCard, path);
    return;
  }
  let zoomState = { zoom: 1, tx: 0, ty: 0, fitScale: 1 };
  let cleanup = () => {};
  const card = openModal(`${modalHead(name || '图像预览', sub)}
    <div class="modal-body lightbox-body${path ? ' has-resource' : ''}">
      <div class="lightbox-media lightbox-viewport" id="lightbox-viewport" tabindex="0" aria-label="大图预览：滚轮缩放，拖拽平移，双击复位">
        <img id="lightbox-img" src="${esc(url)}" alt="${esc(name || '图像预览')}" draggable="false">
      </div>
      <div class="lightbox-zoom-bar" role="toolbar" aria-label="图片缩放控制">
        <button class="btn tiny outline" type="button" data-lb-zoom="out" aria-label="缩小" title="缩小">−</button>
        <span class="lightbox-zoom-label" id="lightbox-zoom-label">100%</span>
        <button class="btn tiny outline" type="button" data-lb-zoom="in" aria-label="放大" title="放大">＋</button>
        <button class="btn tiny outline" type="button" data-lb-zoom="fit" title="适应窗口">适应窗口</button>
        <button class="btn tiny outline" type="button" data-lb-zoom="actual" title="按图片原始像素 1:1 显示">1:1</button>
        <span class="lightbox-zoom-tip">滚轮缩放 · 拖拽平移 · 双击复位</span>
      </div>
      ${path ? RESOURCE_META_HTML : ''}
      <div class="lightbox-foot">
        <span>图像文件${sub ? ` · ${esc(sub)}` : ''}${path ? ` · <code>${esc(path)}</code>` : ''}</span>
        <button class="btn sm outline" type="button" data-modal-close>关闭</button>
      </div>
    </div>`, {
    cls: 'lightbox-card',
    onClose: () => cleanup(),
  });
  hydrateLightboxMeta(card, path);
  const viewport = card.querySelector('#lightbox-viewport');
  const img = card.querySelector('#lightbox-img');
  const label = card.querySelector('#lightbox-zoom-label');
  if (!viewport || !img) return;
  const clampZoom = (z) => Math.max(0.1, Math.min(8, z));
  const apply = () => {
    const total = zoomState.fitScale * zoomState.zoom;
    img.style.transform = `translate(${zoomState.tx.toFixed(1)}px, ${zoomState.ty.toFixed(1)}px) scale(${total.toFixed(4)})`;
    label.textContent = `${Math.round(zoomState.zoom * 100)}%`;
  };
  const computeFit = () => {
    const vw = Math.max(80, viewport.clientWidth);
    const vh = Math.max(80, viewport.clientHeight);
    const nw = img.naturalWidth || 1;
    const nh = img.naturalHeight || 1;
    zoomState.fitScale = Math.min(vw / nw, vh / nh);
  };
  const reset = () => {
    zoomState.zoom = 1;
    zoomState.tx = 0;
    zoomState.ty = 0;
    computeFit();
    apply();
  };
  const zoomTo = (nextZoom, clientX = null, clientY = null) => {
    const oldZoom = zoomState.zoom;
    const newZoom = clampZoom(nextZoom);
    if (Math.abs(newZoom - oldZoom) < 0.0005) return;
    const rect = viewport.getBoundingClientRect();
    const cx = clientX === null ? rect.left + rect.width / 2 : clientX;
    const cy = clientY === null ? rect.top + rect.height / 2 : clientY;
    const mx = cx - (rect.left + rect.width / 2);
    const my = cy - (rect.top + rect.height / 2);
    const ratio = newZoom / oldZoom;
    zoomState.tx = mx - (mx - zoomState.tx) * ratio;
    zoomState.ty = my - (my - zoomState.ty) * ratio;
    zoomState.zoom = newZoom;
    apply();
  };
  const onWheel = (e) => {
    e.preventDefault();
    e.stopPropagation();
    const factor = Math.exp(-e.deltaY * 0.0015);
    zoomTo(zoomState.zoom * factor, e.clientX, e.clientY);
  };
  let pan = null;
  const onPointerDown = (e) => {
    if (e.button !== 0 && e.button !== 1) return;
    e.preventDefault();
    pan = { id: e.pointerId, x: e.clientX, y: e.clientY, tx: zoomState.tx, ty: zoomState.ty };
    viewport.classList.add('panning');
    viewport.setPointerCapture?.(e.pointerId);
  };
  const onPointerMove = (e) => {
    if (!pan || e.pointerId !== pan.id) return;
    zoomState.tx = pan.tx + (e.clientX - pan.x);
    zoomState.ty = pan.ty + (e.clientY - pan.y);
    apply();
  };
  const onPointerUp = (e) => {
    if (!pan || (e && e.pointerId !== pan.id)) return;
    pan = null;
    viewport.classList.remove('panning');
  };
  const onDblClick = (e) => {
    e.preventDefault();
    reset();
  };
  const onKeyDown = (e) => {
    if (e.key === '+' || e.key === '=') { e.preventDefault(); zoomTo(zoomState.zoom * 1.25); }
    else if (e.key === '-' || e.key === '_') { e.preventDefault(); zoomTo(zoomState.zoom / 1.25); }
    else if (e.key === '0') { e.preventDefault(); reset(); }
    else if (e.key === '1') { e.preventDefault(); zoomTo(1 / zoomState.fitScale); }
    else if (e.key === 'ArrowLeft') { e.preventDefault(); zoomState.tx += 40; apply(); }
    else if (e.key === 'ArrowRight') { e.preventDefault(); zoomState.tx -= 40; apply(); }
    else if (e.key === 'ArrowUp') { e.preventDefault(); zoomState.ty += 40; apply(); }
    else if (e.key === 'ArrowDown') { e.preventDefault(); zoomState.ty -= 40; apply(); }
  };
  viewport.addEventListener('wheel', onWheel, { passive: false });
  viewport.addEventListener('pointerdown', onPointerDown);
  viewport.addEventListener('pointermove', onPointerMove);
  viewport.addEventListener('pointerup', onPointerUp);
  viewport.addEventListener('pointercancel', onPointerUp);
  viewport.addEventListener('dblclick', onDblClick);
  viewport.addEventListener('keydown', onKeyDown);
  card.querySelector('.lightbox-zoom-bar')?.addEventListener('click', (e) => {
    const btn = e.target.closest('[data-lb-zoom]');
    if (!btn) return;
    const action = btn.getAttribute('data-lb-zoom');
    if (action === 'in') zoomTo(zoomState.zoom * 1.25);
    else if (action === 'out') zoomTo(zoomState.zoom / 1.25);
    else if (action === 'fit') reset();
    else if (action === 'actual') zoomTo(1 / zoomState.fitScale);
  });
  const ro = new ResizeObserver(() => {
    if (!document.body.contains(viewport)) return;
    const oldFit = zoomState.fitScale || 1;
    computeFit();
    if (zoomState.zoom === 1 && zoomState.tx === 0 && zoomState.ty === 0) apply();
    else { zoomState.fitScale = oldFit; apply(); }
  });
  ro.observe(viewport);
  cleanup = () => {
    ro.disconnect();
    viewport.removeEventListener('wheel', onWheel);
    viewport.removeEventListener('pointerdown', onPointerDown);
    viewport.removeEventListener('pointermove', onPointerMove);
    viewport.removeEventListener('pointerup', onPointerUp);
    viewport.removeEventListener('pointercancel', onPointerUp);
    viewport.removeEventListener('dblclick', onDblClick);
    viewport.removeEventListener('keydown', onKeyDown);
  };
  const onImgLoad = () => reset();
  if (img.complete && img.naturalWidth) onImgLoad();
  else img.addEventListener('load', onImgLoad, { once: true });
  zoomState.fitScale = 1;
  apply();
  setTimeout(() => viewport.focus(), 20);
}

function openTextModal(title, content, sub = '', path = '') {
  const card = openModal(`${modalHead(title || '文本预览', sub)}
    <div class="modal-body text-preview-body">
      <pre class="text-modal-pre">${esc(content || '')}</pre>
      ${path ? RESOURCE_META_HTML : ''}
      <div class="modal-actions"><button class="btn sm outline" type="button" data-modal-close>关闭</button></div>
    </div>`, { cls: 'narrow' });
  hydrateLightboxMeta(card, path);
}

function openNewTextModal() {
  const defaultTitle = `素材文本-${stamp()}`;
  const card = openModal(`${modalHead('新建文本素材', '保存为 local_data/multimedia/texts/ 下的真实 .txt 文件')}
    <div class="modal-body">
      <div class="form-stack">
        <label class="field"><div class="field-label"><span>标题 / 文件名</span></div><input id="new-text-title" class="input" type="text" value="${esc(defaultTitle)}" maxlength="60" spellcheck="false"></label>
        <label class="field"><div class="field-label"><span>文本内容</span></div><textarea id="new-text-content" class="input" placeholder="输入歌词、提示词或任意文本素材…" spellcheck="false"></textarea></label>
      </div>
      <div class="modal-actions">
        <button class="btn sm ghost" type="button" data-modal-close>取消</button>
        <button id="new-text-save" class="btn sm primary" type="button">保存到资源库</button>
      </div>
    </div>`);
  const saveBtn = card.querySelector('#new-text-save');
  saveBtn.addEventListener('click', async () => {
    const title = card.querySelector('#new-text-title').value.trim() || defaultTitle;
    const content = card.querySelector('#new-text-content').value;
    if (!content.trim()) { showToast('文本内容不能为空', 'error'); return; }
    saveBtn.disabled = true;
    try {
      const res = await api.saveText(title, content);
      closeModal();
      showToast(`已保存文本素材：${res.entry.name}`, 'success');
      await libraryView.refresh(false);
    } catch (err) {
      showToast(`保存失败：${err.message}`, 'error');
      saveBtn.disabled = false;
    }
  });
  setTimeout(() => card.querySelector('#new-text-content')?.focus(), 30);
}

function openPicker(kind) {
  const kindLabel = kind === 'image' ? '图像素材' : kind === 'audio' ? '音频素材' : '文本素材';
  return new Promise(async (resolve) => {
    const card = openModal(`${modalHead(`选择${kindLabel}`, '来自真实磁盘资源库 local_data/multimedia')}
      <div class="modal-body">
        <div class="picker-toolbar"><input id="picker-search" class="input" type="search" placeholder="搜索文件名或路径…" autocomplete="off" spellcheck="false"></div>
        <div id="picker-grid" class="picker-grid"><div class="picker-empty">正在读取资源库…</div></div>
      </div>`, { onClose: resolve });
    const grid = card.querySelector('#picker-grid');
    const search = card.querySelector('#picker-search');
    let entries = [];
    let q = '';
    const render = () => {
      const list = entries.filter((e) => e.kind === kind && (!q || e.name.toLowerCase().includes(q) || e.path.toLowerCase().includes(q)));
      if (!list.length) {
        grid.innerHTML = `<div class="picker-empty">${entries.length ? `没有匹配的${kindLabel}` : `资源库暂无${kindLabel}，可先在资源库上传或运行工作流生成`}</div>`;
        return;
      }
      grid.innerHTML = list.map((e) => {
        const tag = e.scope === 'generated' ? '生成物' : '素材';
        const thumb = kind === 'image'
          ? `<span class="pi-thumb"><img loading="lazy" src="${esc(e.url)}?t=${Number(e.mtime) || 0}" alt=""></span>`
          : `<span class="pi-thumb"><svg><use href="#${kind === 'audio' ? 'i-wave' : 'i-file'}"/></svg></span>`;
        return `<button type="button" class="picker-item" data-pick-path="${esc(e.path)}">
          ${thumb}
          <span class="pi-name" title="${esc(e.path)}">${esc(e.name)}</span>
          <span class="pi-sub">${esc(tag)} · ${formatBytes(e.size)}</span>
        </button>`;
      }).join('');
    };
    grid.addEventListener('click', (ev) => {
      const item = ev.target.closest('[data-pick-path]');
      if (!item) return;
      const entry = entries.find((x) => x.path === item.getAttribute('data-pick-path'));
      if (entry) closeModal(entry);
    });
    search.addEventListener('input', () => { q = search.value.trim().toLowerCase(); render(); });
    try {
      const data = await api.libraryTree();
      entries = Array.isArray(data.entries) ? data.entries : [];
      render();
    } catch (err) {
      grid.innerHTML = `<div class="picker-empty">读取资源库失败：${esc(err.message)}</div>`;
    }
  });
}

// ============ 本地文件选择（隐藏 #file-picker，供按钮与自动化驱动共用） ============

function openFile(accept) {
  const picker = $('file-picker');
  return new Promise((resolve) => {
    if (fileResolver) {
      const prev = fileResolver;
      fileResolver = null;
      prev(null);
    }
    picker.accept = accept || '';
    picker.value = '';
    fileResolver = resolve;
    picker.click();
  });
}

function bindFilePicker() {
  const picker = $('file-picker');
  picker.addEventListener('change', () => {
    const file = picker.files && picker.files[0] ? picker.files[0] : null;
    const cb = fileResolver;
    fileResolver = null;
    picker.value = '';
    if (cb) cb(file);
  });
  picker.addEventListener('cancel', () => {
    const cb = fileResolver;
    fileResolver = null;
    if (cb) cb(null);
  });
}

// ============ 模型配置与 Lunar_Harness 状态 ============

function decorate(payload) {
  return decorateModelsPayload(payload);
}

function applyHarnessChip(state, text, title) {
  const chip = $('harness-chip');
  chip.classList.remove('ready', 'starting', 'error');
  if (state) chip.classList.add(state);
  chip.querySelector('.status-text').textContent = text;
  chip.title = title || 'Lunar_Harness 服务状态（点击重新检测）';
  document.body.dataset.harness = state || 'starting';
}

function applyUpstreamChip(up = {}) {
  if (up.ready) {
    applyHarnessChip('ready', 'Lunar_Harness 在线',
      `Lunar_Harness 在线：${up.url || ''}（仅探测存活，不主动拉起）`);
  } else if (up.error) {
    applyHarnessChip('error', 'Lunar_Harness 未运行', up.error);
  } else {
    applyHarnessChip('starting', 'Lunar_Harness 检测中…', '正在检测 Lunar_Harness 进程是否存活…');
  }
}

async function loadPersonas(notify = false) {
  try {
    const data = await api.personas();
    personasPayload = {
      personas: Array.isArray(data.personas) ? data.personas : [],
      source: data.source || '',
      customSource: data.customSource || '',
      customCount: Number(data.customCount) || 0,
      presetCount: Number(data.presetCount) || 0,
      builtinCount: Number(data.builtinCount) || 0,
      genericCount: Number(data.genericCount) || 0,
      customError: data.customError || '',
      error: '',
    };
    editor?.setPersonasPayload(personasPayload);
    if (notify) {
      const total = personasPayload.personas.length;
      const counts = `内置 ${personasPayload.builtinCount} · 通用 ${personasPayload.genericCount} · 自定义 ${personasPayload.customCount}`;
      if (personasPayload.customError) showToast(`已刷新人设库（${counts}）：${personasPayload.customError}`, 'error');
      else showToast(`已刷新人设库：${counts}（共 ${total} 位）`, 'success');
    }
  } catch (err) {
    personasPayload = { personas: [], source: '', customSource: '', customCount: 0, presetCount: 0, builtinCount: 0, genericCount: 0, customError: '', error: `人设库读取失败：${err && err.message ? err.message : err}` };
    editor?.setPersonasPayload(personasPayload);
    if (notify) showToast(personasPayload.error, 'error');
  }
  return personasPayload;
}

async function loadModels(notify = false) {
  try {
    const data = await api.models();
    modelsPayload = data;
    const decorated = decorate(data);
    editor?.setModelsPayload(decorated);
    await loadPersonas(false);
    applyUpstreamChip(data.upstream || {});
    if (notify) {
      const rev = data.config?.revision || '-';
      const count = (data.models || []).length;
      if (data.config?.error) showToast(`已刷新模型配置（${count} 个方案，rev ${rev}）：${data.config.error}`, 'error');
      else showToast(`已刷新模型配置：${count} 个方案 · rev ${rev}`, 'success');
    }
    return decorated;
  } catch (err) {
    if (notify) showToast(`刷新模型配置失败：${err.message}`, 'error');
    await loadPersonas(false);
    return decorate(modelsPayload);
  }
}

async function pollStatus() {
  clearTimeout(statusTimer);
  let delay = 5000;
  try {
    const s = await api.status();
    const up = s.upstream || {};
    applyUpstreamChip(up);
    if (up.ready) {
      if (statusWasReady === false) await loadModels(false);
      statusWasReady = true;
      delay = 5000;
    } else {
      statusWasReady = false;
      delay = 3000;
    }
  } catch (err) {
    applyHarnessChip('error', '本地服务异常', err.message);
    delay = 3000;
  }
  statusTimer = setTimeout(pollStatus, delay);
}

async function onHarnessChipClick() {
  if (chipBusy) return;
  chipBusy = true;
  try {
    const current = modelsPayload.upstream || {};
    if (current.ready) {
      await loadModels(true);
      await pollStatus();
      return;
    }
    applyHarnessChip('starting', 'Lunar_Harness 检测中…', '正在检测 Lunar_Harness 进程是否存活…');
    try {
      await api.probeUpstream();
      await loadModels(false);
      await pollStatus();
      showToast('Lunar_Harness 在线', 'success');
    } catch (err) {
      applyHarnessChip('error', 'Lunar_Harness 未运行', err.message || '请先启动 Lunar_Harness 进程');
      showToast(`Lunar_Harness 未运行：请先手动启动 Lunar_Harness 进程`, 'error');
      await pollStatus();
    }
  } finally {
    chipBusy = false;
  }
}

// ============ 运行上下文（节点执行可用的能力集合） ============

function buildContext(base) {
  return {
    ...base,
    api,
    getModelsPayload: () => modelsPayload,
    getPersonasPayload: () => personasPayload,
    refreshModels: async () => {
      const fresh = await loadModels(false);
      return fresh;
    },
    openFile,
    openLibraryPicker: (kind) => openPicker(kind),
    urlToDataURL: api.urlToDataURL,
    urlToBase64: api.urlToBase64,
    fileToDataURL: api.fileToDataURL,
    openLightbox,
    toast: showToast,
    onArtifactCreated: () => { libraryView?.refresh(false); },
  };
}

// ============ 长图手动裁剪模态框 ============

function resolveConnectedImageUrl(node, port = 'image') {
  const live = editor.liveInput(node.id, port);
  if (live && live.value && live.value.url) return live.value.url;
  const edge = editor.incomingEdge(node.id, port);
  if (!edge) return '';
  const src = editor.getNode(edge.from.node);
  if (!src) return '';
  return (src.result && src.result.outputs && src.result.outputs[port] && src.result.outputs[port].url) || (src.data && src.data.url) || '';
}

async function openLongCropModal(node) {
  const url = resolveConnectedImageUrl(node, 'image');
  if (!url) {
    showToast('请先连接长图素材（或先运行上游图像节点），再打开手动裁剪', 'error');
    return;
  }
  let probe;
  try { probe = await probeImage(url); }
  catch (err) { showToast(`读取长图失败：${err.message}`, 'error'); return; }
  const maxEdge = Math.max(512, Math.min(1024, Number(node.data.maxEdge) || 1024));
  const srcW = probe.width;
  const srcH = probe.height;
  const autoGeo = longLayoutGeometry(srcW, srcH, maxEdge, 'auto', []);
  const clampPct = (p) => Math.max(0.5, Math.min(99.5, Math.round(Number(p) * 10) / 10));
  let cuts = Array.isArray(node.data.manualCutsPct) && node.data.manualCutsPct.length
    ? node.data.manualCutsPct.map(clampPct).filter((v) => Number.isFinite(v)).sort((a, b) => a - b)
    : autoGeo.autoCutsPct.slice();
  // 去掉过近的重复切线
  cuts = cuts.filter((v, i) => i === 0 || Math.abs(v - cuts[i - 1]) >= 0.3);

  const card = openModal(`${modalHead('手动裁剪长图', `源图 ${srcW}×${srcH} · 单图边长上限 ${maxEdge}px · 工作宽度 ${autoGeo.workWidth}px`)}
    <div class="modal-body crop-modal-body">
      <div class="crop-layout">
        <div class="crop-preview">
          <div class="crop-stage" id="crop-stage">
            <img id="crop-img" src="${esc(url)}" alt="待裁剪长图" draggable="false">
            <div class="crop-overlay" id="crop-overlay"></div>
          </div>
        </div>
        <div class="crop-side">
          <div class="crop-info">工作尺寸 <strong>${autoGeo.workWidth}×${autoGeo.workHeight}</strong>${autoGeo.scale < 1 ? `（宽图已等比缩至上限 ${maxEdge}px）` : ''} · 每块高度不得超过 <strong>${maxEdge}px</strong></div>
          <div class="crop-section-title">水平切线（拖动切线或输入位置百分比）</div>
          <div id="crop-cuts" class="crop-cuts"></div>
          <div class="btn-row">
            <button id="crop-add-cut" class="btn tiny outline" type="button"><svg><use href="#i-plus"/></svg>添加切线</button>
            <button id="crop-reset-cut" class="btn tiny outline" type="button"><svg><use href="#i-refresh"/></svg>重置为自动等距</button>
          </div>
          <div class="crop-section-title">分块预览（共 <span id="crop-seg-count">0</span> 块）</div>
          <div id="crop-segments" class="crop-segments"></div>
          <div id="crop-error" class="field-warn err" hidden></div>
        </div>
      </div>
      <div class="modal-actions crop-actions">
        <span class="field-hint">应用后切换为「手动裁剪」模式；重新运行节点即可按此切线拆分。</span>
        <button class="btn sm ghost" type="button" data-modal-close>取消</button>
        <button id="crop-apply" class="btn sm primary" type="button">应用切线</button>
      </div>
    </div>`, { cls: 'crop-card' });

  const stage = card.querySelector('#crop-stage');
  const overlay = card.querySelector('#crop-overlay');
  const cutsBox = card.querySelector('#crop-cuts');
  const segBox = card.querySelector('#crop-segments');
  const segCount = card.querySelector('#crop-seg-count');
  const errBox = card.querySelector('#crop-error');
  const applyBtn = card.querySelector('#crop-apply');
  let drag = null;

  const geometry = () => longLayoutGeometry(srcW, srcH, maxEdge, 'manual', cuts);
  const currentError = (geo) => {
    if (geo.workHeight > maxEdge && !cuts.length) {
      return `长图高度 ${geo.workHeight}px 超过单图上限 ${maxEdge}px，请至少保留一条切线或重置为自动等距`;
    }
    return validateLongSegments(geo.segments, maxEdge);
  };

  const sync = () => {
    const geo = geometry();
    overlay.innerHTML = cuts.map((p, i) => `<button type="button" class="crop-line" data-cut-index="${i}" style="top:${p}%" aria-label="切线 ${i + 1}，位置 ${p}%，可拖动或按上下方向键微调" title="拖动调整切线位置">
        <span class="crop-line-bar"></span><span class="crop-line-tag">${p.toFixed(1)}%</span>
      </button>`).join('');
    cutsBox.innerHTML = cuts.length
      ? cuts.map((p, i) => `<div class="crop-cut-row">
          <span class="crop-cut-idx">切线 ${i + 1}</span>
          <input class="input compact crop-cut-input" type="number" min="0.5" max="99.5" step="0.5" value="${p}" data-cut-input="${i}" aria-label="切线 ${i + 1} 位置百分比">
          <span class="crop-cut-unit">%</span>
          <button class="btn tiny ghost crop-cut-del" type="button" data-cut-del="${i}" title="删除这条切线" aria-label="删除切线 ${i + 1}"><svg><use href="#i-close"/></svg></button>
        </div>`).join('')
      : `<div class="field-hint">当前没有切线：整张长图会作为 1 块处理。</div>`;
    segBox.innerHTML = geo.segments.map((s) => `<div class="crop-seg-row${s.height > maxEdge ? ' over' : ''}">
        <span class="crop-seg-idx">第 ${s.index + 1} 块</span>
        <span class="crop-seg-dim">${s.width}×${s.height}px</span>
        <span class="crop-seg-range">y ${s.y}–${s.y + s.height}</span>
      </div>`).join('');
    segCount.textContent = String(geo.segments.length);
    const err = currentError(geo);
    if (err) {
      errBox.hidden = false;
      errBox.textContent = err;
    } else {
      errBox.hidden = true;
      errBox.textContent = '';
    }
    applyBtn.disabled = !!err;
  };

  const addCut = () => {
    const geo = geometry();
    if (geo.workHeight <= maxEdge && !cuts.length) {
      // 整图已经小于单图上限，仍允许在中间补一条切线用于测试分段。
    }
    let best = null;
    for (const seg of geo.segments) {
      if (!best || seg.height > best.height) best = seg;
    }
    let p = best ? ((best.y + best.height / 2) / geo.workHeight) * 100 : 50;
    p = clampPct(p);
    if (cuts.some((c) => Math.abs(c - p) < 0.5)) p = clampPct(50);
    if (cuts.some((c) => Math.abs(c - p) < 0.5)) {
      showToast('当前分段过小，无法继续添加切线', 'info');
      return;
    }
    cuts.push(p);
    cuts.sort((a, b) => a - b);
    sync();
  };

  overlay.addEventListener('pointerdown', (e) => {
    const line = e.target.closest('.crop-line');
    if (!line) return;
    e.preventDefault();
    const idx = Number(line.dataset.cutIndex);
    if (!Number.isFinite(idx) || idx < 0 || idx >= cuts.length) return;
    const rect = stage.getBoundingClientRect();
    drag = { idx, rect, pointerId: e.pointerId };
    line.classList.add('dragging');
  });
  const onMove = (e) => {
    if (!drag || (e.pointerId !== undefined && e.pointerId !== drag.pointerId)) return;
    const rect = stage.getBoundingClientRect();
    drag.rect = rect;
    const raw = ((e.clientY - rect.top) / Math.max(1, rect.height)) * 100;
    const i = drag.idx;
    const prev = i > 0 ? cuts[i - 1] + 0.5 : 0.5;
    const next = i < cuts.length - 1 ? cuts[i + 1] - 0.5 : 99.5;
    if (next < prev) return;
    cuts[i] = clampPct(Math.max(prev, Math.min(next, raw)));
    sync();
  };
  const onUp = () => { drag = null; };
  window.addEventListener('pointermove', onMove);
  window.addEventListener('pointerup', onUp);
  window.addEventListener('pointercancel', onUp);
  // 模态框被关闭时清理拖拽监听（通过覆盖 modalOnClose 链）
  const prevOnClose = modalOnClose;
  modalOnClose = () => {
    window.removeEventListener('pointermove', onMove);
    window.removeEventListener('pointerup', onUp);
    window.removeEventListener('pointercancel', onUp);
    if (typeof prevOnClose === 'function') prevOnClose();
  };

  overlay.addEventListener('keydown', (e) => {
    const line = e.target.closest('.crop-line');
    if (!line) return;
    if (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') return;
    e.preventDefault();
    const i = Number(line.dataset.cutIndex);
    if (!Number.isFinite(i) || i < 0 || i >= cuts.length) return;
    const prev = i > 0 ? cuts[i - 1] + 0.5 : 0.5;
    const next = i < cuts.length - 1 ? cuts[i + 1] - 0.5 : 99.5;
    if (next < prev) return;
    const delta = e.key === 'ArrowUp' ? -0.5 : 0.5;
    cuts[i] = clampPct(Math.max(prev, Math.min(next, cuts[i] + delta)));
    sync();
  });

  cutsBox.addEventListener('change', (e) => {
    const input = e.target.closest('[data-cut-input]');
    if (!input) return;
    const i = Number(input.dataset.cutInput);
    if (!Number.isFinite(i) || i < 0 || i >= cuts.length) return;
    const val = Number(input.value);
    if (!Number.isFinite(val)) { sync(); return; }
    let next = clampPct(val);
    const prev = i > 0 ? cuts[i - 1] + 0.5 : 0.5;
    const nxt = i < cuts.length - 1 ? cuts[i + 1] - 0.5 : 99.5;
    if (nxt >= prev) next = Math.max(prev, Math.min(nxt, next));
    cuts[i] = next;
    cuts.sort((a, b) => a - b);
    sync();
  });
  cutsBox.addEventListener('click', (e) => {
    const del = e.target.closest('[data-cut-del]');
    if (!del) return;
    const i = Number(del.dataset.cutDel);
    if (!Number.isFinite(i) || i < 0 || i >= cuts.length) return;
    cuts.splice(i, 1);
    sync();
  });
  card.querySelector('#crop-add-cut')?.addEventListener('click', addCut);
  card.querySelector('#crop-reset-cut')?.addEventListener('click', () => {
    cuts = autoGeo.autoCutsPct.slice();
    sync();
  });
  applyBtn.addEventListener('click', () => {
    const geo = geometry();
    const err = currentError(geo);
    if (err) { showToast(err, 'error'); return; }
    node.data.mode = 'manual';
    node.data.manualCutsPct = cuts.slice();
    editor.renderNode(node.id);
    editor.schedulePersist();
    closeModal();
    showToast(cuts.length ? `已应用手动裁剪切线（${cuts.length} 条 · ${geo.segments.length} 块）` : '已应用手动裁剪（整图 1 块）', 'success');
  });
  sync();
}

// ============ 框选修改（局部指令修改）模态框 ============

async function openRegionEditModal(node) {
  const url = resolveConnectedImageUrl(node, 'image');
  if (!url) {
    showToast('请先连接原图（或先运行上游图像节点），再打开框选编辑器', 'error');
    return;
  }
  let srcUrl = '';
  let probe;
  try {
    srcUrl = await api.urlToDataURL(url);
    probe = await probeImage(srcUrl);
  } catch (err) {
    showToast(`读取原图失败：${err.message}`, 'error');
    return;
  }
  const srcW = probe.width;
  const srcH = probe.height;
  const scheme = editor.connectedModelScheme(node);
  const caps = (scheme && scheme.capabilities) || {};
  const instructionFromUpstream = !!editor.incomingEdge(node.id, 'prompt');
  let region = normalizeRegion(node.data.region);
  let contextPct = (() => {
    const raw = Number(node.data.context);
    return Number.isFinite(raw) ? Math.max(0, Math.min(100, Math.round(raw))) : REGION_EDIT_DEFAULTS.context;
  })();
  const initialInstruction = String(node.data.instruction ?? '');
  let drag = null;

  let hintText = '';
  if (scheme && scheme.kind !== 'image') {
    hintText = '当前连接的模型不是图像模型，请连接图像模型后再运行。';
  } else if (scheme && (caps.instructionEdit || caps.strength === false)) {
    hintText = '当前模型支持指令编辑：会按修改意见直接重绘框选区域。';
  } else if (scheme && caps.strength === true) {
    hintText = '当前模型按重绘强度重绘选区（非指令编辑模型）；修改不够准确时建议换用支持指令编辑的图像模型。';
  } else if (!scheme) {
    hintText = '尚未连接图像模型：可先框选并保存，连接模型后再运行。';
  }
  const instructionDisabled = instructionFromUpstream ? ' disabled' : '';

  const card = openModal(`${modalHead('框选修改', `原图 ${srcW}×${srcH} · 在图片上拖拽框选要修改的区域，并填写修改意见`)}
    <div class="modal-body crop-modal-body">
      <div class="crop-layout">
        <div class="crop-preview region-preview">
          <div class="crop-stage region-stage" id="region-stage">
            <img id="region-img" src="${esc(srcUrl)}" alt="待修改原图" draggable="false">
            <div class="region-overlay" id="region-overlay" tabindex="0" aria-label="框选修改区域">
              <div class="region-box" id="region-box" hidden>
                <span class="region-tag" id="region-tag"></span>
                <span class="region-handle n" data-handle="n"></span>
                <span class="region-handle s" data-handle="s"></span>
                <span class="region-handle e" data-handle="e"></span>
                <span class="region-handle w" data-handle="w"></span>
                <span class="region-handle ne" data-handle="ne"></span>
                <span class="region-handle nw" data-handle="nw"></span>
                <span class="region-handle se" data-handle="se"></span>
                <span class="region-handle sw" data-handle="sw"></span>
              </div>
              <div class="region-empty" id="region-empty">在图片上按住拖拽，框选要修改的区域</div>
            </div>
          </div>
        </div>
        <div class="crop-side region-side">
          <div class="crop-info" id="region-sel-info"></div>
          <div class="crop-info" id="region-plan-info"></div>
          <label class="field">
            <div class="field-label"><span>修改意见</span><span class="field-tag">针对框选区域</span></div>
            <textarea id="region-instruction" class="input region-instruction" rows="4" placeholder="例如：把这里多余的脚去掉 / 把手中的杯子换成星星…" spellcheck="false"${instructionDisabled}>${esc(instructionFromUpstream ? '' : initialInstruction)}</textarea>
          </label>
          ${instructionFromUpstream ? '<div class="crop-info">修改意见由已连接的文本输入提供，节点运行时以连线文本为准。</div>' : ''}
          <div class="field">
            <div class="field-label"><span>上下文范围</span><span class="range-val" id="region-context-val">${contextPct}%</span></div>
            <div class="range-line">
              <input type="range" id="region-context" min="0" max="100" step="5" value="${contextPct}" aria-label="上下文范围百分比">
            </div>
          </div>
          <div class="crop-info">上下文范围是选区外额外提供给模型的参考画面，不会改动选区以外的像素；框选范围建议略大于要修改的对象。</div>
          <div class="crop-info">修改意见直接描述要对框选内容做的改变即可，不必描述它在整张图里的位置；选区边界会自动做边缘羽化融合。</div>
          ${hintText ? `<div class="crop-info region-model-hint">${esc(hintText)}</div>` : ''}
          <div id="region-error" class="field-warn err" hidden></div>
        </div>
      </div>
      <div class="modal-actions crop-actions">
        <span class="crop-info region-save-tip">选区外画面保持原图像素不变；应用后运行节点即可局部修改。</span>
        <button class="btn sm ghost" type="button" id="region-clear">清除选区</button>
        <button class="btn sm ghost" type="button" data-modal-close>取消</button>
        <button id="region-apply" class="btn sm primary" type="button">应用选区与意见</button>
      </div>
    </div>`, { cls: 'crop-card region-edit-card', onClose: () => endDrag() });

  const stage = card.querySelector('#region-stage');
  const overlay = card.querySelector('#region-overlay');
  const boxEl = card.querySelector('#region-box');
  const tagEl = card.querySelector('#region-tag');
  const emptyEl = card.querySelector('#region-empty');
  const selInfoEl = card.querySelector('#region-sel-info');
  const planInfoEl = card.querySelector('#region-plan-info');
  const instructionEl = card.querySelector('#region-instruction');
  const contextEl = card.querySelector('#region-context');
  const contextValEl = card.querySelector('#region-context-val');
  const errEl = card.querySelector('#region-error');
  const applyBtn = card.querySelector('#region-apply');
  const clearBtn = card.querySelector('#region-clear');

  const MIN_REGION = 0.01;
  const clamp01 = (v) => Math.max(0, Math.min(1, v));
  const pctStyle = (v) => `${(v * 100).toFixed(4)}%`;
  const setError = (msg = '') => {
    errEl.hidden = !msg;
    errEl.textContent = msg;
  };
  const pointAt = (e) => {
    const rect = stage.getBoundingClientRect();
    return {
      x: clamp01((e.clientX - rect.left) / Math.max(1, rect.width)),
      y: clamp01((e.clientY - rect.top) / Math.max(1, rect.height)),
    };
  };

  const sync = () => {
    const norm = region ? normalizeRegion(region) : null;
    if (norm) {
      region = norm;
      boxEl.hidden = false;
      boxEl.style.left = pctStyle(norm.x);
      boxEl.style.top = pctStyle(norm.y);
      boxEl.style.width = pctStyle(norm.w);
      boxEl.style.height = pctStyle(norm.h);
      const pxW = Math.max(1, Math.round(norm.w * srcW));
      const pxH = Math.max(1, Math.round(norm.h * srcH));
      tagEl.textContent = `${pxW}×${pxH}px`;
      emptyEl.hidden = true;
      selInfoEl.innerHTML = `选区 <strong>${pxW}×${pxH}px</strong> · 左上 (${Math.round(norm.x * srcW)}, ${Math.round(norm.y * srcH)}) · 占画面 ${(norm.w * 100).toFixed(1)}% × ${(norm.h * 100).toFixed(1)}%`;
      try {
        const plan = planRegionEdit({ imgW: srcW, imgH: srcH, region: norm, context: contextPct });
        const scaled = plan.input.width !== plan.crop.w || plan.input.height !== plan.crop.h ? '（等比缩放）' : '';
        planInfoEl.innerHTML = `模型局部输入 <strong>${plan.input.width}×${plan.input.height}</strong>${scaled} · 裁切 ${plan.crop.w}×${plan.crop.h} · 贴回选区并羽化 ${plan.feather}px`;
      } catch (err) {
        planInfoEl.textContent = `区域规划失败：${err.message}`;
      }
    } else {
      region = null;
      boxEl.hidden = true;
      emptyEl.hidden = false;
      selInfoEl.textContent = '尚未框选区域：在左侧图片上按住拖拽，框选要修改的位置。';
      planInfoEl.textContent = '框选后将显示局部裁切与贴回范围。';
    }
    clearBtn.disabled = !region;
  };

  const endDrag = () => {
    if (!drag) return;
    drag = null;
    window.removeEventListener('pointermove', onMove);
    window.removeEventListener('pointerup', onUp);
    window.removeEventListener('pointercancel', onUp);
    overlay.classList.remove('dragging');
  };

  function onMove(e) {
    if (!drag) return;
    e.preventDefault();
    const p = pointAt(e);
    if (drag.kind === 'draw') {
      const dxPx = (p.x - drag.anchor.x) * srcW;
      const dyPx = (p.y - drag.anchor.y) * srcH;
      if (!drag.moved && Math.hypot(dxPx, dyPx) > 3) drag.moved = true;
      if (!drag.moved) return;
      const x0 = Math.min(drag.anchor.x, p.x);
      const y0 = Math.min(drag.anchor.y, p.y);
      const w = Math.max(MIN_REGION, Math.abs(p.x - drag.anchor.x));
      const h = Math.max(MIN_REGION, Math.abs(p.y - drag.anchor.y));
      region = { x: Math.min(x0, 1 - w), y: Math.min(y0, 1 - h), w, h };
    } else if (drag.kind === 'move') {
      region = {
        ...drag.origin,
        x: clamp01(drag.origin.x + (p.x - drag.start.x)),
        y: clamp01(drag.origin.y + (p.y - drag.start.y)),
      };
    } else if (drag.kind === 'resize') {
      const o = drag.origin;
      const hnd = drag.handle;
      let left = o.x;
      let top = o.y;
      let right = o.x + o.w;
      let bottom = o.y + o.h;
      if (hnd.includes('w')) left = Math.min(clamp01(p.x), right - MIN_REGION);
      if (hnd.includes('e')) right = Math.max(clamp01(p.x), left + MIN_REGION);
      if (hnd.includes('n')) top = Math.min(clamp01(p.y), bottom - MIN_REGION);
      if (hnd.includes('s')) bottom = Math.max(clamp01(p.y), top + MIN_REGION);
      right = Math.min(1, Math.max(left + MIN_REGION, right));
      bottom = Math.min(1, Math.max(top + MIN_REGION, bottom));
      left = clamp01(Math.min(left, 1 - MIN_REGION));
      top = clamp01(Math.min(top, 1 - MIN_REGION));
      region = normalizeRegion({
        x: left, y: top,
        w: Math.min(1 - left, right - left),
        h: Math.min(1 - top, bottom - top),
      }) || region;
    }
    sync();
  }

  function onUp() {
    if (!drag) return;
    const d = drag;
    endDrag();
    if (d.kind === 'draw') {
      if (!d.moved) region = d.previous || null;
      else if (region) region = normalizeRegion(region) || d.previous || null;
      sync();
    }
  }

  overlay.addEventListener('pointerdown', (e) => {
    if (e.pointerType === 'mouse' && e.button !== 0) return;
    e.preventDefault();
    overlay.focus({ preventScroll: true });
    setError('');
    const p = pointAt(e);
    const handleEl = boxEl.contains(e.target) ? e.target.closest('.region-handle') : null;
    const inBox = region && boxEl.contains(e.target);
    if (handleEl && region) {
      drag = { kind: 'resize', handle: handleEl.dataset.handle || 'se', origin: { ...region }, start: p };
    } else if (inBox) {
      drag = { kind: 'move', origin: { ...region }, start: p };
    } else {
      drag = { kind: 'draw', anchor: p, moved: false, previous: region ? { ...region } : null };
      region = null;
      sync();
    }
    overlay.classList.add('dragging');
    window.addEventListener('pointermove', onMove, { passive: false });
    window.addEventListener('pointerup', onUp);
    window.addEventListener('pointercancel', onUp);
  });

  contextEl.addEventListener('input', () => {
    contextPct = Math.max(0, Math.min(100, Math.round(Number(contextEl.value) || 0)));
    contextValEl.textContent = `${contextPct}%`;
    setError('');
    sync();
  });
  instructionEl.addEventListener('input', () => setError(''));
  clearBtn.addEventListener('click', () => {
    endDrag();
    region = null;
    setError('');
    sync();
  });
  applyBtn.addEventListener('click', () => {
    endDrag();
    const norm = normalizeRegion(region);
    if (!norm) { setError('请先在左侧图片上拖拽框选要修改的区域'); return; }
    const text = String(instructionEl.value || '').trim();
    if (!instructionFromUpstream && !text) {
      setError('请填写修改意见，例如：把这里多余的脚去掉');
      return;
    }
    node.data.region = { ...norm };
    if (!instructionFromUpstream) node.data.instruction = text;
    node.data.context = contextPct;
    editor.renderNode(node.id);
    editor.schedulePersist();
    closeModal();
    const pxW = Math.max(1, Math.round(norm.w * srcW));
    const pxH = Math.max(1, Math.round(norm.h * srcH));
    showToast(`已保存框选区域（${pxW}×${pxH}px）与修改意见，运行节点即可局部修改`, 'success');
  });

  sync();
}

// ============ 节点内动作（文件上传 / 资源库载入 / 模型装载） ============

async function handleNodeAction(action, node, btn, e) {
  switch (action) {
    case 'refresh-personas': {
      if (btn) btn.disabled = true;
      await loadPersonas(true);
      if (btn) btn.disabled = false;
      break;
    }
    case 'refresh-models': {
      if (btn) btn.disabled = true;
      await loadModels(true);
      if (btn) btn.disabled = false;
      break;
    }
    case 'refresh-performance': {
      if (btn) btn.disabled = true;
      try {
        await loadPerfCatalog(api, { force: true, notify: showToast });
        editor?.renderAll();
      } finally {
        if (btn) btn.disabled = false;
      }
      break;
    }
    case 'load-model':
    case 'unload-model': {
      const { defaults, models } = modelsPayload;
      const id = resolveLoaderSchemeId(node.data, models || [], defaults || {});
      if (!id) { showToast('没有可用的模型方案，请检查 local_data/config/models.yaml', 'error'); break; }
      if (btn) btn.disabled = true;
      try {
        if (action === 'load-model') {
          await api.loadModel(id);
          showToast(`模型装载完成：${id}`, 'success');
        } else {
          await api.unloadModel(id);
          showToast(`模型已卸载：${id}`, 'success');
        }
        await loadModels(false);
      } catch (err) {
        showToast(`${action === 'load-model' ? '装载' : '卸载'}模型失败：${err.message}`, 'error');
      } finally {
        if (btn) btn.disabled = false;
      }
      break;
    }
    case 'upload-text': {
      const file = await openFile('.txt,.md,.lrc,text/plain');
      if (!file) break;
      const text = await file.text();
      node.data.content = text;
      node.data.name = file.name;
      editor.renderNode(node.id);
      editor.schedulePersist();
      showToast(`已载入文本文件：${file.name}`, 'success');
      break;
    }
    case 'pick-library-text': {
      const entry = await openPicker('text');
      if (!entry) break;
      try {
        const text = await fetchText(entry.url);
        node.data.content = text;
        node.data.name = entry.name;
        editor.renderNode(node.id);
        editor.schedulePersist();
        showToast(`已从资源库载入文本：${entry.name}`, 'success');
      } catch (err) { showToast(`读取文本失败：${err.message}`, 'error'); }
      break;
    }
    case 'save-text': {
      const content = String(node.data.content || '').trim();
      if (!content) { showToast('文本内容为空，无法保存', 'error'); break; }
      try {
        const res = await api.saveText(node.data.name || `文本-${stamp()}`, content);
        showToast(`已存入资源库：${res.entry.name}`, 'success');
        await libraryView.refresh(false);
      } catch (err) { showToast(`保存失败：${err.message}`, 'error'); }
      break;
    }
    case 'pick-library-image': {
      const entry = await openPicker('image');
      if (!entry) break;
      node.data = { ...node.data, path: entry.path, name: entry.name, url: entry.url };
      editor.renderNode(node.id);
      editor.schedulePersist();
      break;
    }
    case 'upload-image': {
      const file = await openFile('image/*,.png,.jpg,.jpeg,.webp,.gif,.bmp,.avif');
      if (!file) break;
      if (btn) btn.disabled = true;
      try {
        const res = await api.uploadImage(file);
        const en = res.entry;
        node.data = { ...node.data, path: en.path, name: en.name, url: en.url };
        editor.renderNode(node.id);
        editor.schedulePersist();
        await libraryView.refresh(false);
        showToast(`图片已上传到素材库：${en.name}`, 'success');
      } catch (err) { showToast(`上传图片失败：${err.message}`, 'error'); }
      finally { if (btn) btn.disabled = false; }
      break;
    }
    case 'clear-asset': {
      delete node.data.url;
      delete node.data.path;
      delete node.data.name;
      delete node.data.size;
      editor.renderNode(node.id);
      editor.schedulePersist();
      break;
    }
    case 'pick-library-audio': {
      const entry = await openPicker('audio');
      if (!entry) break;
      node.data = { ...node.data, path: entry.path, name: entry.name, url: entry.url, size: entry.size };
      editor.renderNode(node.id);
      editor.schedulePersist();
      break;
    }
    case 'upload-audio': {
      const file = await openFile('.wav,audio/wav,audio/x-wav');
      if (!file) break;
      if (btn) btn.disabled = true;
      try {
        const res = await api.uploadAudio(file);
        const en = res.entry;
        node.data = { ...node.data, path: en.path, name: en.name, url: en.url, size: en.size };
        editor.renderNode(node.id);
        editor.schedulePersist();
        await libraryView.refresh(false);
        showToast(`WAV 音频已上传到素材库：${en.name}`, 'success');
      } catch (err) { showToast(`上传音频失败：${err.message}`, 'error'); }
      finally { if (btn) btn.disabled = false; }
      break;
    }
    case 'view-image': {
      if (e && e.stopPropagation) e.stopPropagation();
      const url = btn?.dataset?.url || '';
      if (!url) break;
      openLightbox({ kind: 'image', url, name: btn.dataset.name || '图像预览', sub: btn.dataset.dims || '' });
      break;
    }
    case 'open-mv-html': {
      if (e && e.stopPropagation) e.stopPropagation();
      const url = btn?.dataset?.url || '';
      if (!url) break;
      openMvHtmlModal(url, btn?.dataset?.title || '音乐 MV');
      break;
    }
    case 'view-video': {
      if (e && e.stopPropagation) e.stopPropagation();
      const url = btn?.dataset?.url || '';
      if (!url) break;
      openVideoModal({ url, name: btn?.dataset?.title || '音乐 MV' });
      break;
    }
    case 'edit-long-crop': {
      await openLongCropModal(node);
      break;
    }
    case 'edit-region': {
      await openRegionEditModal(node);
      break;
    }
    default:
      break;
  }
}

// ============ 视图切换 / 模板 / 导入导出 ============

// 左侧导航已扁平化：节点画布 + 创作画廊 / 项目文件 / 变更记录（同属 library 视图，各自独立导航项）。
function syncRailActive(view, mode = '') {
  document.querySelectorAll('.rail-btn').forEach((btn) => {
    const bv = btn.getAttribute('data-view');
    const bm = btn.getAttribute('data-lib-mode') || '';
    const active = bv === view && (view !== 'library' || bm === mode);
    btn.classList.toggle('active', active);
    if (active) btn.setAttribute('aria-current', 'page');
    else btn.removeAttribute('aria-current');
  });
}

function switchView(view, mode = '') {
  const isLibrary = view === 'library';
  const targetMode = isLibrary ? (mode || libraryView?.mode || 'gallery') : '';
  syncRailActive(view, targetMode);
  $('graph-view').hidden = isLibrary;
  $('library-view').hidden = !isLibrary;
  document.body.dataset.view = view;
  if (isLibrary) {
    if (libraryView.visible) libraryView.setMode(targetMode);
    else libraryView.setVisible(true, targetMode);
  } else {
    libraryView.setVisible(false);
    editor.onViewShow();
  }
}

function collapseQueueIfNarrow() {
  const panel = $('queue-panel');
  const narrow = window.innerWidth < 1180;
  panel.classList.toggle('collapsed', narrow);
  $('queue-toggle')?.setAttribute('aria-expanded', String(!narrow));
}

function loadTemplate(id, { quiet = false } = {}) {
  const tpl = templateById(id);
  if (!tpl) return;
  const graph = tpl.build();
  $('workflow-name').value = graph.name;
  collapseQueueIfNarrow();
  editor.loadData(graph, { fit: true });
  if (!quiet) showToast(`已载入模板：${tpl.name}`, 'info');
}

function buildTemplateMenu() {
  const menu = $('template-menu');
  const itemHtml = (t) => `
    <button class="template-item" type="button" data-template-id="${esc(t.id)}" title="${esc(t.name + ' — ' + t.desc)}">
      <span class="tpl-icon"><svg><use href="#${t.icon}"/></svg></span>
      <span class="tpl-body">
        <span class="tpl-name-row"><span class="tpl-name">${esc(t.name)}</span>${t.badge ? `<span class="tpl-badge">${esc(t.badge)}</span>` : ''}</span>
        <span class="tpl-desc">${esc(t.desc)}</span>
      </span>
    </button>`;
  const used = new Set();
  const groups = TEMPLATE_GROUPS.map((g) => ({
    name: g.name,
    items: g.items.map((id) => templateById(id)).filter(Boolean),
  })).filter((g) => {
    g.items.forEach((t) => used.add(t.id));
    return g.items.length;
  });
  const rest = TEMPLATES.filter((t) => !used.has(t.id));
  if (rest.length) groups.push({ name: '其他', items: rest });
  menu.innerHTML = `
    <div class="template-menu-head">
      <span class="popover-title">工作流模板</span>
      <span class="template-menu-count">${TEMPLATES.length} 个模板</span>
    </div>
    <div class="template-menu-scroll">
      ${groups.map((g) => `
        <div class="template-group">
          <div class="template-group-title">${esc(g.name)}<span>${g.items.length}</span></div>
          <div class="template-grid">${g.items.map(itemHtml).join('')}</div>
        </div>`).join('')}
    </div>`;
  $('btn-templates').addEventListener('click', (e) => {
    e.stopPropagation();
    menu.hidden = !menu.hidden;
    if (!menu.hidden) menu.querySelector('.template-menu-scroll')?.scrollTo(0, 0);
  });
  menu.addEventListener('click', (e) => {
    const btn = e.target.closest('[data-template-id]');
    if (!btn) return;
    menu.hidden = true;
    loadTemplate(btn.getAttribute('data-template-id'));
  });
  document.addEventListener('click', (e) => {
    if (!e.target.closest('.menu-anchor')) menu.hidden = true;
  });
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && !menu.hidden) menu.hidden = true;
  });
}

function exportWorkflow() {
  try {
    const data = editor.serialize();
    const blob = new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    const safeName = (data.name || 'workflow').replace(/[\\/:*?"<>|\s]+/g, '-').slice(0, 40) || 'workflow';
    a.href = url;
    a.download = `${safeName}.artstudio.json`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 2000);
    showToast('已导出工作流 JSON', 'success');
  } catch (err) {
    showToast(`导出失败：${err.message}`, 'error');
  }
}

function importWorkflowFile(file) {
  if (!file) return;
  const reader = new FileReader();
  reader.onload = () => {
    try {
      const data = JSON.parse(String(reader.result || ''));
      if (!data || !Array.isArray(data.nodes) || !data.nodes.length) throw new Error('文件中没有可用的节点');
      collapseQueueIfNarrow();
      editor.loadData(data, { fit: true });
      showToast(`已导入工作流：${editor.state.name}（${editor.state.nodes.length} 个节点）`, 'success');
    } catch (err) {
      showToast(`导入失败：${err.message}`, 'error');
    }
  };
  reader.onerror = () => showToast('读取工作流文件失败', 'error');
  reader.readAsText(file);
}

// ============ 资源库视图事件接入 ============

function mvFromLibraryEntry(entry) {
  const rel = String(entry.path || '').replace(/\\/g, '/');
  const dir = rel.includes('/') ? rel.slice(0, rel.lastIndexOf('/')) : '';
  const folder = dir.split('/').filter(Boolean).pop() || String(entry.name || '音乐MV').replace(/\.[^.]+$/, '');
  const isPerfHtml = /(^|\/)performance\.html$/i.test(rel) || String(entry.name || '').toLowerCase() === 'performance.html';
  if (isPerfHtml) {
    const htmlUrl = '/api/library/file/' + rel.split('/').filter(Boolean).map(encodeURIComponent).join('/');
    return {
      title: folder, folder, dir, duration: 0, lineCount: 0, transitionCount: 0, castNames: [],
      kind: 'performance',
      html: { name: 'performance.html', path: rel, url: htmlUrl },
      video: null,
      poster: '',
    };
  }
  const htmlPath = entry.kind === 'html' ? rel : (dir ? `${dir}/mv.html` : 'mv.html');
  const htmlUrl = '/api/library/file/' + htmlPath.split('/').filter(Boolean).map(encodeURIComponent).join('/');
  return {
    title: folder,
    folder,
    dir,
    duration: 0,
    sceneCount: 0,
    kind: 'mv',
    html: { name: 'mv.html', path: htmlPath, url: htmlUrl },
    video: entry.kind === 'video'
      ? { name: entry.name, path: rel, url: entry.url, poster: entry.poster || '' }
      : null,
    poster: entry.kind === 'video' ? (entry.poster || '') : '',
  };
}

async function insertLibraryEntry(entry) {
  if (!entry) return;
  switchView('graph');
  const rect = editor.viewport.getBoundingClientRect();
  const w = editor.screenToWorld(rect.left + rect.width / 2, rect.top + rect.height / 2);
  const x = w.x - 130;
  const y = w.y - 70;
  try {
    if (entry.kind === 'image') {
      const node = editor.addNode('image.source', x, y, { path: entry.path, name: entry.name, url: entry.url });
      editor.refreshDependents(node.id);
      showToast(`已插入图像素材节点：${entry.name}`, 'success');
    } else if (entry.kind === 'audio') {
      const node = editor.addNode('audio.source', x, y, { path: entry.path, name: entry.name, url: entry.url, size: entry.size });
      editor.refreshDependents(node.id);
      showToast(`已插入音频素材节点：${entry.name}`, 'success');
    } else if (entry.kind === 'video' || entry.kind === 'html') {
      const mv = mvFromLibraryEntry(entry);
      if (mv.kind === 'performance') {
        const node = editor.addNode('perf.preview', x, y, { performance: mv });
        editor.refreshDependents(node.id);
        showToast(`已插入演出预览节点：${entry.name}`, 'success');
      } else {
        const node = editor.addNode('mv.preview', x, y, { mv });
        editor.refreshDependents(node.id);
        showToast(`已插入 MV 预览节点：${entry.name}`, 'success');
      }
    } else {
      const content = await fetchText(entry.url);
      const node = editor.addNode('text.input', x, y, { content, name: entry.name });
      editor.refreshDependents(node.id);
      showToast(`已插入文本节点：${entry.name}`, 'success');
    }
  } catch (err) {
    showToast(`插入画布失败：${err.message}`, 'error');
  }
}

async function previewLibraryEntry(entry) {
  if (!entry) return;
  if (entry.kind === 'image') {
    openLightbox({ kind: 'image', url: entry.url, name: entry.name, path: entry.path, sub: formatBytes(entry.size) });
  } else if (entry.kind === 'audio') {
    openLightbox({ kind: 'audio', url: entry.url, name: entry.name, path: entry.path, sub: formatBytes(entry.size) });
  } else if (entry.kind === 'video') {
    openVideoModal({ url: entry.url, name: entry.name, sub: `local_data/${entry.path} · ${formatBytes(entry.size)}`, path: entry.path, poster: entry.poster || '' });
  } else if (entry.kind === 'html') {
    const mv = mvFromLibraryEntry(entry);
    const title = (mv.html.name === 'mv.html' || mv.html.name === 'performance.html' || (entry.name || '') === mv.html.name) ? mv.title : entry.name;
    openMvHtmlModal(entry.url, title, `local_data/${entry.path}`);
  } else {
    try {
      const text = await fetchText(entry.url);
      openTextModal(entry.name, text, `local_data/${entry.path} · ${formatBytes(entry.size)}`, entry.path);
    } catch (err) {
      showToast(`读取文本失败：${err.message}`, 'error');
    }
  }
}

async function uploadFromLibrary(kind) {
  try {
    if (kind === 'image') {
      const file = await openFile('image/*,.png,.jpg,.jpeg,.webp,.gif,.bmp,.avif');
      if (!file) return;
      const res = await api.uploadImage(file);
      showToast(`已上传图片素材：${res.entry.name}`, 'success');
    } else {
      const file = await openFile('.wav,audio/wav,audio/x-wav');
      if (!file) return;
      const res = await api.uploadAudio(file);
      showToast(`已上传 WAV 音频素材：${res.entry.name}`, 'success');
    }
    await libraryView.refresh(false);
  } catch (err) {
    showToast(`上传失败：${err.message}`, 'error');
  }
}

// ============ 自定义音频播放器：全宽进度条、拖动定位、平滑刷新 ============

function audioDurationOf(audio) {
  const d = Number(audio.duration);
  if (Number.isFinite(d) && d > 0) return d;
  const fallback = Number(audio.dataset.duration);
  return Number.isFinite(fallback) && fallback > 0 ? fallback : 0;
}

function syncAudioPlayer(player, audio, { force = false } = {}) {
  if (!player || !audio) return;
  const seek = player.querySelector('[data-audio-seek]');
  const timeEl = player.querySelector('[data-audio-time]');
  const duration = audioDurationOf(audio);
  const current = Math.max(0, Math.min(Number(audio.currentTime) || 0, duration || Number.MAX_SAFE_INTEGER));
  if (seek && (force || player.dataset.seeking !== '1')) {
    const ratio = duration > 0 ? Math.max(0, Math.min(1, current / duration)) : 0;
    seek.value = String(Math.round(ratio * 1000));
    seek.style.setProperty('--pct', `${(ratio * 100).toFixed(1)}%`);
  }
  if (timeEl) timeEl.textContent = `${formatClock(current)}/${duration ? formatClock(duration) : '--:--'}`;
  player.classList.toggle('playing', !audio.paused && !audio.ended);
}

function bindAudioPlayers() {
  const layer = $('nodes-layer');
  if (!layer) return;
  const stopRaf = (player) => {
    if (player && player._audioRaf) {
      cancelAnimationFrame(player._audioRaf);
      player._audioRaf = 0;
    }
  };
  const tick = (player, audio) => {
    if (!player.isConnected) { stopRaf(player); return; }
    syncAudioPlayer(player, audio);
    if (!audio.paused && !audio.ended) {
      player._audioRaf = requestAnimationFrame(() => tick(player, audio));
    } else {
      player._audioRaf = 0;
    }
  };
  const startRaf = (player, audio) => {
    if (!player._audioRaf) player._audioRaf = requestAnimationFrame(() => tick(player, audio));
  };
  const applyRatio = (player, audio, seek, ratio) => {
    const clampRatio = Math.max(0, Math.min(1, ratio));
    if (seek) seek.style.setProperty('--pct', `${(clampRatio * 100).toFixed(1)}%`);
    const duration = audioDurationOf(audio);
    const timeEl = player.querySelector('[data-audio-time]');
    if (timeEl) timeEl.textContent = `${formatClock(clampRatio * duration)}/${duration ? formatClock(duration) : '--:--'}`;
    if (duration > 0 && audio.readyState >= 1) {
      try { audio.currentTime = clampRatio * duration; } catch { /* ignore */ }
    } else {
      audio.dataset.pendingRatio = String(clampRatio);
    }
  };
  const endSeek = (target) => {
    const seek = target && target.closest ? target.closest('[data-audio-seek]') : null;
    const seekPlayer = seek ? seek.closest('[data-audio-player]') : null;
    const players = seekPlayer ? [seekPlayer] : [...layer.querySelectorAll('[data-audio-player][data-seeking="1"]')];
    for (const player of players) {
      const audio = player.querySelector('audio.ap-audio-el');
      if (!audio) continue;
      player.dataset.seeking = '';
      if (audio.readyState >= 1) syncAudioPlayer(player, audio, { force: true });
    }
  };

  layer.addEventListener('click', (e) => {
    const btn = e.target.closest('[data-audio-toggle]');
    if (!btn) return;
    e.stopPropagation();
    const player = btn.closest('[data-audio-player]');
    const audio = player ? player.querySelector('audio.ap-audio-el') : null;
    if (!player || !audio) return;
    if (audio.paused) {
      const p = audio.play();
      if (p && typeof p.catch === 'function') {
        p.catch((err) => showToast(`无法播放音频：${err && err.message ? err.message : '浏览器阻止了播放'}`, 'error'));
      }
    } else {
      audio.pause();
    }
  });
  layer.addEventListener('pointerdown', (e) => {
    const seek = e.target.closest('[data-audio-seek]');
    if (!seek) return;
    const player = seek.closest('[data-audio-player]');
    if (player) player.dataset.seeking = '1';
  });
  document.addEventListener('pointerup', (e) => endSeek(e.target));
  document.addEventListener('pointercancel', (e) => endSeek(e.target));
  layer.addEventListener('input', (e) => {
    const seek = e.target.closest('[data-audio-seek]');
    if (!seek) return;
    const player = seek.closest('[data-audio-player]');
    const audio = player ? player.querySelector('audio.ap-audio-el') : null;
    if (!player || !audio) return;
    player.dataset.seeking = '1';
    applyRatio(player, audio, seek, (Number(seek.value) || 0) / 1000);
  });
  layer.addEventListener('change', (e) => {
    const seek = e.target.closest('[data-audio-seek]');
    if (!seek) return;
    const player = seek.closest('[data-audio-player]');
    const audio = player ? player.querySelector('audio.ap-audio-el') : null;
    if (!player || !audio) return;
    player.dataset.seeking = '';
    if (audio.readyState >= 1) {
      applyRatio(player, audio, seek, (Number(seek.value) || 0) / 1000);
      syncAudioPlayer(player, audio, { force: true });
    }
  });
  const onMediaEvent = (e) => {
    const audio = e.target;
    if (!audio || audio.tagName !== 'AUDIO' || !audio.classList.contains('ap-audio-el')) return;
    const player = audio.closest('[data-audio-player]');
    if (!player) return;
    if (e.type === 'play' || e.type === 'playing') {
      syncAudioPlayer(player, audio, { force: true });
      startRaf(player, audio);
    } else if (e.type === 'pause' || e.type === 'ended') {
      stopRaf(player);
      syncAudioPlayer(player, audio, { force: true });
    } else if (e.type === 'loadedmetadata' || e.type === 'durationchange') {
      const pending = audio.dataset.pendingRatio;
      if (pending && audio.readyState >= 1) {
        delete audio.dataset.pendingRatio;
        const duration = audioDurationOf(audio);
        if (duration > 0) {
          try { audio.currentTime = Math.max(0, Math.min(1, Number(pending) || 0)) * duration; } catch { /* ignore */ }
        }
      }
      syncAudioPlayer(player, audio, { force: player.dataset.seeking !== '1' });
    } else if (e.type === 'timeupdate') {
      if (player.dataset.seeking === '1') return;
      if (audio.paused) syncAudioPlayer(player, audio, { force: true });
    } else if (e.type === 'seeked') {
      if (player.dataset.seeking !== '1') syncAudioPlayer(player, audio, { force: true });
    }
  };
  for (const type of ['play', 'playing', 'pause', 'ended', 'timeupdate', 'loadedmetadata', 'durationchange', 'seeked']) {
    layer.addEventListener(type, onMediaEvent, true);
  }
}

// ============ 时间轴预览：点击歌词行定位并播放 ============

function bindTimelinePlayback() {
  const layer = $('nodes-layer');
  if (!layer) return;
  layer.addEventListener('click', (e) => {
    const line = e.target.closest('[data-timeline-seek]');
    if (!line) return;
    const box = line.closest('.tl-box');
    if (!box) return;
    const start = Math.max(0, Number(line.getAttribute('data-timeline-seek')) || 0);
    box.querySelectorAll('.tl-line').forEach((b) => b.classList.toggle('active', b === line));
    const audio = box.querySelector('audio');
    if (audio) {
      const seek = () => { try { audio.currentTime = start; } catch { /* ignore */ } };
      if (audio.readyState >= 1) seek();
      else audio.addEventListener('loadedmetadata', seek, { once: true });
      const p = audio.play();
      if (p && typeof p.catch === 'function') p.catch(() => { /* 浏览器阻止自动播放时忽略 */ });
    }
  });
  // timeupdate 不冒泡，使用捕获阶段监听，播放时同步高亮当前歌词行。
  layer.addEventListener('timeupdate', (e) => {
    const audio = e.target;
    if (!audio || audio.tagName !== 'AUDIO') return;
    const box = audio.closest('.tl-box');
    if (!box) return;
    const t = Number(audio.currentTime) || 0;
    const lines = [...box.querySelectorAll('.tl-line')];
    let active = null;
    for (const l of lines) {
      const s = Number(l.getAttribute('data-timeline-seek')) || 0;
      if (s <= t + 0.05) active = l;
    }
    if (active) lines.forEach((l) => l.classList.toggle('active', l === active));
  }, true);
}

// ============ 启动 ============

async function init() {
  bindFilePicker();
  bindAudioPlayers();
  bindTimelinePlayback();

  editor = new GraphEditor({
    viewport: $('graph-viewport'),
    world: $('graph-world'),
    svg: $('edge-layer'),
    nodesLayer: $('nodes-layer'),
    zoomLabel: $('zoom-label'),
    canvasMenu: $('canvas-menu'),
    nodeMenu: $('node-menu'),
    hooks: {
      onPersist: (data) => {
        try { localStorage.setItem(WORKFLOW_STORAGE_KEY, JSON.stringify(data)); } catch { /* ignore */ }
      },
      onGraphLoaded: (name) => { $('workflow-name').value = name; },
      onRunNode: (nodeId) => { runner?.run(nodeId); },
      onNodeAction: (action, node, btn, e) => { handleNodeAction(action, node, btn, e); },
      onToast: showToast,
    },
  });

  runner = new Runner({
    editor,
    api,
    hooks: {
      buildContext,
      onToast: showToast,
    },
  });

  libraryView = new LibraryView({
    root: $('library-view'),
    api,
    hooks: {
      toast: showToast,
      openModal,
      closeModal,
      modalHead,
      openLightbox,
      onModeChange: (mode) => syncRailActive('library', mode),
      onCounts: (counts) => {
        const total = (counts.imagesTotal || 0) + (counts.audioTotal || 0)
          + (counts.videosTotal || 0) + (counts.htmlsTotal || counts.htmls || 0) + (counts.texts || 0);
        const badge = $('library-badge');
        badge.textContent = String(total);
        badge.hidden = total === 0;
      },
      onPreview: previewLibraryEntry,
      onInsert: insertLibraryEntry,
      onUploadImage: () => uploadFromLibrary('image'),
      onUploadAudio: () => uploadFromLibrary('audio'),
      onNewText: openNewTextModal,
    },
  });

  // 顶栏绑定
  $('workflow-name').addEventListener('input', (e) => {
    editor.state.name = String(e.target.value || '').trim() || '未命名工作流';
    editor.schedulePersist();
  });
  $('workflow-name').addEventListener('blur', (e) => {
    if (!String(e.target.value || '').trim()) {
      e.target.value = '未命名工作流';
      editor.state.name = '未命名工作流';
      editor.schedulePersist();
    }
  });
  $('btn-run-all').addEventListener('click', () => runner.run(null));
  $('btn-export').addEventListener('click', exportWorkflow);
  $('btn-import').addEventListener('click', () => $('import-file-picker').click());
  $('import-file-picker').addEventListener('change', (e) => {
    const file = e.target.files && e.target.files[0];
    e.target.value = '';
    importWorkflowFile(file);
  });
  buildTemplateMenu();

  // 画布控件
  $('btn-add-node').addEventListener('click', () => editor.openAddMenuAtViewportCenter());
  $('btn-zoom-in').addEventListener('click', () => editor.zoomAtCenter(1.15));
  $('btn-zoom-out').addEventListener('click', () => editor.zoomAtCenter(1 / 1.15));
  $('zoom-label').addEventListener('click', () => editor.resetZoom());
  $('btn-fit-view').addEventListener('click', () => editor.fitView());

  // 导航栏
  document.querySelectorAll('.rail-btn').forEach((btn) => {
    btn.addEventListener('click', () => switchView(
      btn.getAttribute('data-view'),
      btn.getAttribute('data-lib-mode') || '',
    ));
  });

  // 顶栏状态与模态框全局事件
  $('harness-chip').addEventListener('click', onHarnessChipClick);
  $('modal-root').addEventListener('click', (e) => {
    if (e.target.closest('[data-modal-close]')) closeModal(null);
  });
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && !$('modal-root').hidden) closeModal(null);
  });

  window.addEventListener('resize', () => {
    // 窗口尺寸变化后仅同步网格与连线，不擅自改变用户视图
    if (!document.getElementById('graph-view').hidden) editor.updateEdges();
  });

  // 初始状态
  collapseQueueIfNarrow();
  $('workflow-name').value = '未命名工作流';
  await loadPerfCatalog(api);
  await loadModels(false);

  let restored = false;
  try {
    const saved = localStorage.getItem(WORKFLOW_STORAGE_KEY);
    if (saved) {
      const parsed = JSON.parse(saved);
      if (parsed && Array.isArray(parsed.nodes) && parsed.nodes.length) {
        editor.loadData(parsed, { fit: false });
        restored = true;
      }
    }
  } catch { restored = false; }
  if (!restored) {
    $('workflow-name').value = '文生图全流程';
    collapseQueueIfNarrow();
    editor.loadData(templateById('text2image').build(), { fit: true });
  }

  await libraryView.refresh(false);
  applyUpstreamChip(modelsPayload.upstream || {});
  pollStatus();

  window.__artStudio = {
    editor, runner, api, libraryView,
    getModelsPayload: () => modelsPayload,
    getPersonasPayload: () => personasPayload,
    getPerfCatalog: () => getPerfCatalog(),
    refreshPerformanceCatalog: () => loadPerfCatalog(api, { force: true }),
    openPicker, openLightbox, openTextModal, openLongCropModal, openRegionEditModal, showToast,
    openMvHtmlModal, openVideoModal, loadTemplate, switchView, loadModels,
  };
  window.__artStudioReady = true;
}

init().catch((err) => {
  // 启动失败时友善暴露错误，而不是白屏
  const box = $('toasts');
  if (box) {
    const el = document.createElement('div');
    el.className = 'toast error';
    el.innerHTML = `<svg><use href="#i-alert"/></svg><span>艺术工坊初始化失败：${esc(err && err.message ? err.message : String(err))}</span>`;
    box.appendChild(el);
  }
  console.error('[ArtStudio] init failed:', err);
});