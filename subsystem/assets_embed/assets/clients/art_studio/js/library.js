// library.js：资源库视图（创作画廊 + 项目文件 + 仿 Git 变更记录）。
// 数据全部来自真实磁盘 / Lunar_Harness 资源库接口；前端不维护任何作品台账或 localStorage 记录。
import { esc } from './node-defs.js';
import {
  formatBytes as formatBytesCompat, formatDateTime as formatDateTimeCompat,
} from './api.js';
import { ProjectLibrary } from './project.js';

const TABS = [
  { id: 'all', label: '全部' },
  { id: 'generated-image', label: '生成图片' },
  { id: 'asset-image', label: '素材图片' },
  { id: 'generated-audio', label: '生成音频' },
  { id: 'asset-audio', label: '音频素材' },
  { id: 'generated-video', label: '生成视频' },
  { id: 'html', label: 'MV 页面' },
  { id: 'text', label: '文本素材' },
];

const MODES = [
  { id: 'gallery', label: '创作画廊', icon: 'i-image' },
  { id: 'project', label: '项目文件', icon: 'i-folder' },
  { id: 'changes', label: '变更记录', icon: 'i-branch' },
];

function emptyCounts() {
  return {
    imagesGenerated: 0, imagesAsset: 0, audioGenerated: 0, audioAsset: 0,
    videosGenerated: 0, videosAsset: 0, htmls: 0, texts: 0,
    imagesTotal: 0, audioTotal: 0, videosTotal: 0, htmlsTotal: 0,
  };
}

export class LibraryView {
  constructor({ root, api, hooks = {} }) {
    this.root = root;
    this.api = api;
    this.hooks = hooks;
    this.entries = [];
    this.counts = emptyCounts();
    this.filter = 'all';
    this.query = '';
    this.loading = false;
    this.error = '';
    this.scannedAt = 0;
    this.visible = false;
    this.refreshedOnce = false;
    this.mode = 'gallery';
    this.project = new ProjectLibrary({
      root,
      api,
      hooks: {
        openModal: hooks.openModal,
        closeModal: hooks.closeModal,
        modalHead: hooks.modalHead,
        openLightbox: hooks.openLightbox,
        toast: hooks.toast,
        onInsert: hooks.onInsert,
        onOpenChanges: (path) => this.openChangesPath(path),
        onLibraryChanged: () => this.refresh(false, { fromProject: true }),
        rerender: () => this.render(),
      },
    });
    this.bindEvents();
  }

  bindEvents() {
    this.root.addEventListener('click', (e) => {
      if (this.mode !== 'gallery' && this.project.onClick(e)) return;
      const tab = e.target.closest('[data-lib-tab]');
      if (tab) {
        this.filter = tab.getAttribute('data-lib-tab');
        this.render();
        return;
      }
      const btn = e.target.closest('[data-lib-action]');
      if (!btn) return;
      const action = btn.getAttribute('data-lib-action');
      if (action === 'refresh') { this.refresh(true); return; }
      if (action === 'refresh-project' || action === 'refresh-changes') { this.project.refreshAll(true); return; }
      if (action === 'upload-image') { this.hooks.onUploadImage?.(); return; }
      if (action === 'upload-audio') { this.hooks.onUploadAudio?.(); return; }
      if (action === 'new-text') { this.hooks.onNewText?.(); return; }
      const path = btn.getAttribute('data-path');
      const entry = this.entries.find((x) => x.path === path);
      if (!entry) return;
      if (action === 'preview') this.hooks.onPreview?.(entry);
      else if (action === 'insert') this.hooks.onInsert?.(entry);
      else if (action === 'delete') this.deleteEntry(entry);
    });
    this.root.addEventListener('input', (e) => {
      if (this.mode !== 'gallery' && this.project.onInput(e)) return;
      const input = e.target.closest('#lib-search-input');
      if (!input) return;
      this.query = input.value;
      this.renderGrid();
      this.renderMeta();
    });
    this.root.addEventListener('keydown', (e) => {
      if (this.mode !== 'gallery' && this.project.onKeydown(e)) {
        e.stopPropagation();
      }
    });
  }

  setMode(mode) {
    if (!MODES.some((m) => m.id === mode) || mode === this.mode) return;
    this.mode = mode;
    this.hooks.onModeChange?.(mode);
    this.render();
    this.activateMode();
  }

  activateMode() {
    if (this.mode === 'project') this.project.activate();
    else if (this.mode === 'changes') this.project.activateChanges();
  }

  openChangesPath(path) {
    this.mode = 'changes';
    this.hooks.onModeChange?.('changes');
    this.render();
    this.activateMode();
  }

  tabCount(id) {
    const c = this.counts;
    switch (id) {
      case 'all': return (c.imagesTotal || 0) + (c.audioTotal || 0) + (c.videosTotal || 0) + (c.htmlsTotal || c.htmls || 0) + (c.texts || 0);
      case 'generated-image': return c.imagesGenerated || 0;
      case 'asset-image': return c.imagesAsset || 0;
      case 'generated-audio': return c.audioGenerated || 0;
      case 'asset-audio': return c.audioAsset || 0;
      case 'generated-video': return c.videosGenerated || 0;
      case 'html': return c.htmlsTotal || c.htmls || 0;
      case 'text': return c.texts || 0;
      default: return 0;
    }
  }

  filtered() {
    const q = this.query.trim().toLowerCase();
    return this.entries.filter((e) => {
      if (this.filter === 'html') {
        if (!String(e.category || '').endsWith('-html')) return false;
      } else if (this.filter !== 'all' && e.category !== this.filter) {
        return false;
      }
      if (!q) return true;
      return String(e.name || '').toLowerCase().includes(q) || String(e.path || '').toLowerCase().includes(q);
    });
  }

  setVisible(visible, mode = '') {
    if (visible && MODES.some((m) => m.id === mode)) this.mode = mode;
    this.visible = visible;
    this.root.hidden = !visible;
    if (visible) {
      this.render();
      this.refresh(false);
      this.activateMode();
      if (this.mode === 'gallery') {
        // 进入创作画廊后台预取项目树与文件状态，切换左侧导航时无需等待
        this.project.ensureEdits();
        if (!this.project.treeLoaded) this.project.ensureTree({ silent: true });
      }
    }
  }

  async refresh(showToast = false, { fromProject = false } = {}) {
    this.loading = true;
    this.error = '';
    if (this.visible && this.mode === 'gallery') this.render();
    try {
      const data = await this.api.libraryTree();
      this.entries = Array.isArray(data.entries) ? data.entries : [];
      this.counts = { ...emptyCounts(), ...(data.counts || {}) };
      this.scannedAt = Number(data.scannedAt) || Date.now();
      this.loading = false;
      this.error = '';
      this.refreshedOnce = true;
      if (!fromProject) this.project.invalidate();
      this.hooks.onCounts?.(this.counts);
      if (this.visible && this.mode === 'gallery') this.render();
      if (showToast) {
        this.hooks.toast?.(`资源库已重新扫描：${this.entries.length} 个真实磁盘文件`, 'success');
      }
    } catch (err) {
      this.loading = false;
      this.error = err && err.message ? err.message : String(err);
      if (this.visible && this.mode === 'gallery') this.render();
      if (showToast) this.hooks.toast?.(`资源库扫描失败：${this.error}`, 'error');
    }
  }

  async deleteEntry(entry) {
    const ok = window.confirm(`确定从磁盘删除这个文件吗？\n\n${entry.name}\n\n删除后无法恢复，资源库将不再显示它。`);
    if (!ok) return;
    try {
      await this.api.deleteLibraryFile(entry.path);
      this.hooks.toast?.(`已从磁盘删除：${entry.name}`, 'success');
      await this.refresh(false);
    } catch (err) {
      this.hooks.toast?.(`删除失败：${err.message}`, 'error');
    }
  }

  actionsHtml() {
    if (this.mode === 'gallery') {
      return `
        <button class="btn sm outline" type="button" data-lib-action="refresh" title="重新扫描 local_data/multimedia 磁盘目录"><svg><use href="#i-refresh"/></svg>重新扫描</button>
        <button class="btn sm outline" type="button" data-lib-action="upload-image" title="上传图片到素材库"><svg><use href="#i-upload"/></svg>上传图片</button>
        <button class="btn sm outline" type="button" data-lib-action="upload-audio" title="上传 WAV 音频到素材库"><svg><use href="#i-wave"/></svg>上传 WAV</button>
        <button class="btn sm outline" type="button" data-lib-action="new-text" title="新建文本素材"><svg><use href="#i-plus"/></svg>新建文本</button>`;
    }
    if (this.mode === 'project') {
      return '<button class="btn sm outline" type="button" data-lib-action="refresh-project" title="重新扫描项目资源目录"><svg><use href="#i-refresh"/></svg>刷新</button>';
    }
    // 变更记录模式在面板头部自带刷新按钮，避免重复
    return '';
  }

  galleryHtml() {
    const tabsHtml = TABS.map((t) => {
      const n = this.tabCount(t.id);
      return `<button class="lib-tab${this.filter === t.id ? ' active' : ''}" type="button" data-lib-tab="${t.id}">${esc(t.label)}<span class="tab-count">${n}</span></button>`;
    }).join('');
    return `
      <div class="lib-tabs" role="tablist" aria-label="资源分类">${tabsHtml}</div>
      <div class="lib-toolbar">
        <div class="lib-search">
          <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="11" cy="11" r="6.5"/><path d="M16 16l4.5 4.5"/></svg>
          <input id="lib-search-input" class="input" type="search" placeholder="按文件名或路径搜索…" value="${esc(this.query)}" autocomplete="off" spellcheck="false">
        </div>
        <div id="lib-meta" class="lib-meta"></div>
      </div>
      ${this.error ? `<div class="lib-error">扫描资源库失败：${esc(this.error)}（请点击右上角「重新扫描」重试）</div>` : ''}
      <div id="lib-grid" class="lib-grid"></div>`;
  }

  render() {
    if (!this.visible) return;
    const active = document.activeElement;
    const activeId = active && this.root.contains(active) && active.id ? active.id : '';
    const selStart = activeId && typeof active.selectionStart === 'number' ? active.selectionStart : null;
    const selEnd = activeId && typeof active.selectionEnd === 'number' ? active.selectionEnd : null;
    const scrollIds = ['lib-grid', 'proj-list', 'proj-tree', 'git-files', 'git-records'];
    const scrolls = {};
    for (const id of scrollIds) {
      const el = this.root.querySelector(`#${id}`);
      if (el) scrolls[id] = el.scrollTop;
    }

    const activeMode = MODES.find((m) => m.id === this.mode) || MODES[0];
    this.root.innerHTML = `<div class="lib-shell">
      <header class="lib-head">
        <div class="lib-head-title"><h2>${esc(activeMode.label)}</h2></div>
        <div class="lib-actions">${this.actionsHtml()}</div>
      </header>
      ${this.mode === 'gallery' ? this.galleryHtml() : (this.mode === 'project' ? this.project.renderProject() : this.project.renderChanges())}
    </div>`;

    for (const id of scrollIds) {
      if (scrolls[id] == null) continue;
      const el = this.root.querySelector(`#${id}`);
      if (el) el.scrollTop = scrolls[id];
    }
    if (activeId) {
      const inp = this.root.querySelector(`#${activeId}`);
      if (inp && typeof inp.focus === 'function') {
        inp.focus();
        try {
          if (selStart != null && typeof inp.setSelectionRange === 'function') {
            inp.setSelectionRange(selStart, selEnd != null ? selEnd : selStart);
          }
        } catch { /* ignore */ }
      }
    }
    if (this.mode === 'gallery') {
      this.renderGrid();
      this.renderMeta();
    }
  }

  renderMeta() {
    const el = this.root.querySelector('#lib-meta');
    if (!el) return;
    const list = this.filtered();
    const scanTime = this.scannedAt ? formatDateTimeCompat(this.scannedAt) : '—';
    el.innerHTML = this.loading
      ? '<span>正在扫描磁盘…</span>'
      : `<span>当前显示 <strong>${list.length}</strong> / ${this.entries.length} 个文件</span><span>· 磁盘扫描 ${esc(scanTime)}</span>`;
  }

  renderGrid() {
    const grid = this.root.querySelector('#lib-grid');
    if (!grid) return;
    if (this.loading && !this.refreshedOnce && !this.entries.length) {
      grid.innerHTML = '<div class="lib-empty"><span class="lib-loading">正在扫描真实磁盘资源库…</span></div>';
      return;
    }
    if (this.error && !this.entries.length) {
      grid.innerHTML = `<div class="lib-empty"><svg><use href="#i-alert"/></svg><strong>无法读取资源库</strong><span>请确认本地艺术工坊服务正在运行，然后点击「重新扫描」。</span></div>`;
      return;
    }
    const list = this.filtered();
    if (!list.length) {
      const hint = this.query.trim()
        ? `没有匹配「${esc(this.query.trim())}」的资源文件。`
        : (this.entries.length ? '该分类下暂无资源文件。' : '资源库还是空的。运行带「图像预览 / 音频预览 / 时间轴预览」的工作流，或上传图片 / WAV / 新建文本后，文件会直接出现在这里。');
      grid.innerHTML = `<div class="lib-empty"><svg><use href="#i-folder"/></svg><strong>暂无资源文件</strong><span>${hint}</span></div>`;
      return;
    }
    grid.innerHTML = list.map((entry) => this.cardHtml(entry)).join('');
  }

  cardHtml(entry) {
    const path = esc(entry.path);
    const name = esc(entry.name);
    const scopeCls = entry.scope === 'generated' ? 'generated' : 'asset';
    const scopeText = entry.category === 'text' ? '文本素材'
      : entry.category === 'generated-image' ? '生成图片'
        : entry.category === 'asset-image' ? '素材图片'
          : entry.category === 'generated-audio' ? '生成音频'
            : entry.category === 'asset-audio' ? '音频素材'
              : entry.category === 'generated-video' ? '生成视频'
                : entry.category === 'asset-video' ? '素材视频'
                  : String(entry.category || '').endsWith('-html') ? 'MV 页面' : '资源';
    let thumb = '';
    if (entry.kind === 'image') {
      thumb = `<div class="lib-thumb" data-lib-action="preview" data-path="${path}" title="点击预览大图">
        <span class="lib-scope ${scopeCls}">${esc(scopeText)}</span>
        <img loading="lazy" decoding="async" src="${esc(entry.url)}?t=${Number(entry.mtime) || 0}" alt="${name}">
      </div>`;
    } else if (entry.kind === 'audio') {
      const seed = Array.from(entry.name || 'w').reduce((a, c) => a + c.charCodeAt(0), 0);
      const base = [11, 20, 30, 17, 38, 25, 44, 32, 19, 36, 24, 42, 22, 34, 15, 28, 18, 10];
      const bars = base.map((h, i) => `<i style="height:${Math.max(7, base[(i + seed) % base.length])}px"></i>`).join('');
      thumb = `<div class="lib-thumb audio" data-lib-action="preview" data-path="${path}" title="点击试听">
        <span class="lib-scope ${scopeCls}">${esc(scopeText)}</span>
        <div class="wave-bars">${bars}</div>
        <span class="audio-big-icon"><svg><use href="#i-wave"/></svg></span>
      </div>`;
    } else if (entry.kind === 'video') {
      const poster = entry.poster ? `<img class="video-poster" loading="lazy" decoding="async" src="${esc(entry.poster)}" alt="" onerror="this.remove()">` : '';
      thumb = `<div class="lib-thumb video" data-lib-action="preview" data-path="${path}" title="点击播放视频">
        <span class="lib-scope ${scopeCls}">${esc(scopeText)}</span>
        ${poster}
        <span class="video-big-icon"><svg><use href="#i-play"/></svg></span>
        <span class="text-badge">${esc((entry.ext || '.webm').replace('.', '').toUpperCase())} · VIDEO</span>
      </div>`;
    } else if (entry.kind === 'html') {
      const isMv = /(^|\/)mv\.html?$/i.test(entry.path || '');
      thumb = `<div class="lib-thumb html" data-lib-action="preview" data-path="${path}" title="点击打开 MV 页面">
        <span class="lib-scope ${scopeCls}">${esc(scopeText)}</span>
        <span class="video-big-icon"><svg><use href="#i-video"/></svg></span>
        <span class="text-badge">${isMv ? 'MV · HTML' : 'HTML 页面'}</span>
      </div>`;
    } else {
      thumb = `<div class="lib-thumb text" data-lib-action="preview" data-path="${path}" title="点击查看文本内容">
        <span class="lib-scope textscope">文本素材</span>
        <span class="text-badge">${esc((entry.ext || '.txt').replace('.', '').toUpperCase())} · TEXT</span>
        <div class="text-lines"><i></i><i></i><i></i><i></i></div>
      </div>`;
    }
    return `<article class="lib-card" data-path="${path}" data-kind="${esc(entry.kind)}" data-category="${esc(entry.category)}">
      ${thumb}
      <div class="lib-card-body">
        <div class="lib-name" title="${path}">${name}</div>
        <div class="lib-sub"><span>${formatBytesCompat(entry.size)}</span><span>${esc(formatDateTimeCompat(entry.mtime))}</span></div>
        <div class="lib-card-actions">
          <button class="btn tiny outline" type="button" data-lib-action="preview" data-path="${path}">预览</button>
          <button class="btn tiny outline" type="button" data-lib-action="insert" data-path="${path}">插入画布</button>
          <button class="btn tiny ghost" type="button" data-lib-action="delete" data-path="${path}" title="从磁盘删除该文件">删除</button>
        </div>
      </div>
    </article>`;
  }
}

// 小工具兼容导出（避免循环依赖 api.js）
export function formatBytesText(n) {
  const size = Number(n) || 0;
  if (size < 1024) return `${size} B`;
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(size < 10240 ? 1 : 0)} KB`;
  return `${(size / 1024 / 1024).toFixed(1)} MB`;
}