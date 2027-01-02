// project.js：Lunar Art Studio 项目资源库（项目文件树 + 文件预览/操作 + 沙箱运行 + 仿 Git 变更视图）。
// 数据全部来自 Lunar_Harness 资源库接口（经 ArtStudio 同源代理）；磁盘是唯一事实来源，不维护任何前端台账。
import { esc } from './node-defs.js';
import {
  formatBytes, projectFileUrl, fetchProjectText, libraryThumbUrl,
} from './api.js';
import { RESOURCE_META_HTML, fillResourceMeta } from './resource-meta.js';

const MAX_SOURCE_CHARS = 300000;
const TEXT_PREVIEW_LIMIT = 1500000;
const SEARCH_LIST_LIMIT = 300;

const IMAGE_EXTS = new Set(['.png', '.jpg', '.jpeg', '.webp', '.gif', '.bmp', '.avif', '.svg']);
const AUDIO_EXTS = new Set(['.wav', '.mp3', '.ogg', '.m4a', '.flac', '.aac']);
const VIDEO_EXTS = new Set(['.mp4', '.webm', '.mov', '.mkv']);
const ARCHIVE_EXTS = new Set(['.zip', '.tar', '.tar.gz', '.tgz', '.gz']);
const TEXT_EXTS = new Set(['.txt', '.md', '.markdown', '.lrc', '.log', '.csv', '.tsv', '.srt', '.ass', '.vtt']);
const CODE_EXTS = new Set([
  '.js', '.mjs', '.cjs', '.ts', '.tsx', '.jsx', '.css', '.html', '.htm', '.json', '.jsonl',
  '.xml', '.yaml', '.yml', '.toml', '.ini', '.cfg', '.conf', '.sh', '.ps1', '.bat', '.cmd',
  '.go', '.c', '.cc', '.cpp', '.h', '.hpp', '.java', '.kt', '.rs', '.rb', '.sql', '.vue', '.svelte',
]);

const OP_LABELS = {
  create: '新建', write: '修改', delete: '删除', rename: '重命名', move: '移动',
  run: '运行', read: '读取', copy: '复制', edit: '编辑', mkdir: '新建目录', chmod: '修改权限',
  append: '追加写入', insert: '插入内容', replace: '替换内容', overwrite: '覆盖写入',
  patch: '局部修改', update: '更新', execute: '执行', open: '打开', view: '查看',
};

function extOf(name) {
  const lower = String(name || '').toLowerCase();
  if (lower.endsWith('.tar.gz')) return '.tar.gz';
  const idx = lower.lastIndexOf('.');
  return idx > 0 ? lower.slice(idx) : '';
}

function parentDir(path) {
  const idx = String(path || '').lastIndexOf('/');
  return idx >= 0 ? path.slice(0, idx) : '';
}

function baseName(path) {
  const idx = String(path || '').lastIndexOf('/');
  return idx >= 0 ? path.slice(idx + 1) : String(path || '');
}

function isRunnable(name) {
  const ext = extOf(name);
  return ext === '.html' || ext === '.htm' || ext === '.js' || ext === '.mjs';
}

function isTextLike(ext) {
  return TEXT_EXTS.has(ext) || CODE_EXTS.has(ext);
}

function kindInfo(entry) {
  if (entry.dir) return { kind: 'folder', label: '文件夹', icon: 'i-folder' };
  const ext = extOf(entry.name);
  if (IMAGE_EXTS.has(ext)) return { kind: 'image', label: '图片', icon: 'i-image' };
  if (AUDIO_EXTS.has(ext)) return { kind: 'audio', label: '音频', icon: 'i-audio' };
  if (VIDEO_EXTS.has(ext)) return { kind: 'video', label: '视频', icon: 'i-video' };
  if (ARCHIVE_EXTS.has(ext)) return { kind: 'archive', label: '压缩包', icon: 'i-archive' };
  if (CODE_EXTS.has(ext)) return { kind: 'code', label: '代码', icon: 'i-code' };
  if (TEXT_EXTS.has(ext)) return { kind: 'text', label: '文本', icon: 'i-text' };
  return { kind: 'other', label: '文件', icon: 'i-file' };
}

function insertKindOf(entry) {
  if (entry.dir || entry.size > TEXT_PREVIEW_LIMIT) return '';
  const ext = extOf(entry.name);
  if (IMAGE_EXTS.has(ext)) return 'image';
  if (ext === '.wav') return 'audio';
  if (isTextLike(ext)) return 'text';
  return '';
}

function opLabel(op) {
  return OP_LABELS[op] || op || '变更';
}

function opClass(op) {
  switch (op) {
    case 'create': return 'op-create';
    case 'delete': return 'op-delete';
    case 'rename':
    case 'move': return 'op-move';
    case 'run': return 'op-run';
    case 'write':
    case 'edit': return 'op-write';
    default: return 'op-other';
  }
}

function stateInfo(state) {
  if (!state) return null;
  if (state.failed) return { cls: 'error', label: '操作失败', op: state.op || '' };
  if (state.status === 'ok') return { cls: 'ok', label: '运行通过', op: state.op || '' };
  if (state.status === 'error') return { cls: 'error', label: '运行异常', op: state.op || '' };
  if (state.status === 'active') return { cls: 'active', label: '已变更', op: state.op || '' };
  return null;
}

function stateOfStatus(raw) {
  if (raw === 'error' || raw === 'failed') return { cls: 'error', label: '异常' };
  if (raw === 'ok') return { cls: 'ok', label: '通过' };
  return { cls: 'active', label: '已变更' };
}

function stamp(at) {
  const n = Number(at);
  if (!Number.isFinite(n) || n <= 0) return '—';
  const ms = n < 1e12 ? n * 1000 : n;
  const d = new Date(ms);
  if (Number.isNaN(d.getTime())) return '—';
  const p = (v) => String(v).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

function shortStamp(at) {
  const n = Number(at);
  if (!Number.isFinite(n) || n <= 0) return '';
  const ms = n < 1e12 ? n * 1000 : n;
  const d = new Date(ms);
  if (Number.isNaN(d.getTime())) return '';
  const p = (v) => String(v).padStart(2, '0');
  const now = new Date();
  const time = `${p(d.getHours())}:${p(d.getMinutes())}`;
  if (d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate()) return time;
  if (d.getFullYear() === now.getFullYear()) return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${time}`;
  return `${String(d.getFullYear()).slice(2)}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${time}`;
}

function splitDiffLines(text) {
  if (!text) return [];
  const normalized = String(text).replace(/\r\n/g, '\n').replace(/\n$/, '');
  if (!normalized) return [];
  return normalized.split('\n');
}

function wrapScript(source, title) {
  const safe = String(source || '').replace(/<\/script/gi, '<\\/script');
  const safeTitle = String(title || 'script').replace(/[<>]/g, '');
  return `<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8">
<title>${safeTitle}</title>
<style>
  html,body{margin:0;padding:0;background:#0d1117;color:#d7dce6;font:13px/1.55 ui-monospace,SFMono-Regular,Consolas,"Liberation Mono",monospace}
  #__console_out__{padding:10px 12px}
  .__line{padding:3px 8px;border-left:2px solid #3a4252;margin:2px 0;white-space:pre-wrap;word-break:break-word;background:rgba(255,255,255,.03)}
  .__line.err{border-left-color:#f07178;color:#ffb4b4}
  .__line.sys{border-left-color:#7aa2f7;color:#a9c4ff}
  #__app__{padding:12px}
</style></head><body>
<div id="__app__"></div>
<div id="__console_out__"></div>
<script>
(function(){
  const out = document.getElementById('__console_out__');
  function write(kind, args) {
    const line = document.createElement('div');
    line.className = '__line' + (kind === 'error' ? ' err' : '') + (kind === 'sys' ? ' sys' : '');
    const parts = [];
    for (let i = 0; i < args.length; i++) {
      const a = args[i];
      if (typeof a === 'string') parts.push(a);
      else { try { parts.push(JSON.stringify(a)); } catch (e) { parts.push(String(a)); } }
    }
    const text = parts.join(' ');
    const clipped = text.length > ${MAX_SOURCE_CHARS} ? text.slice(0, ${MAX_SOURCE_CHARS}) + ' …（输出已截断）' : text;
    line.textContent = clipped;
    out.appendChild(line);
  }
  console.log = function(){ write('log', arguments); };
  console.info = function(){ write('sys', arguments); };
  console.warn = function(){ write('error', arguments); };
  console.error = function(){ write('error', arguments); };
  window.onerror = function(msg, src, line, col){
    const where = src ? (src.split('/').pop() + ':' + line + ':' + col) : '';
    write('error', ['Uncaught ' + msg + (where ? ' (' + where + ')' : '')]);
  };
  window.addEventListener('unhandledrejection', function(ev){
    write('error', ['Unhandled rejection: ' + (ev.reason && ev.reason.message ? ev.reason.message : ev.reason)]);
  });
})();
</script>
<script>
try {
${safe}
} catch (err) {
  console.error(err && err.stack ? err.stack : err);
}
<\/script>
</body></html>`;
}

export class ProjectLibrary {
  constructor({ root, api, hooks = {} }) {
    this.root = root;
    this.api = api;
    this.hooks = hooks;
    this.modalRoot = document.getElementById('modal-root');

    this.tree = { roots: [], entries: [], truncated: false };
    this.treeLoaded = false;
    this.treeLoading = false;
    this.treeError = '';
    this.treeVersion = 0;
    this._folderCache = null;
    this._folderVersion = -1;

    this.dir = '';
    this.query = '';
    this.expanded = new Set();

    this.edits = { map: new Map(), version: 0, total: 0, loaded: false, loading: false, error: '' };

    this.git = { selectedPath: '', fileQuery: '', filter: '' };
    this.history = { path: '', records: [], total: 0, hasMore: false, nextBefore: 0, loading: false, error: '' };
    this.changes = { records: [], total: 0, hasMore: false, loading: false, error: '', loaded: false };

    this.modalMode = '';
    this.modalToken = 0;
    this.activeFileEntry = null;
    this.dialogEntry = null;
    this.archiveDir = '';
    this._filterTimer = null;

    this.modalRoot?.addEventListener('click', (e) => this.onModalClick(e));
    this.modalRoot?.addEventListener('keydown', (e) => this.onModalKeydown(e));
  }

  // ============ 数据加载 ============

  ensureTree({ force = false, silent = false } = {}) {
    if (this.treeLoading) {
      const pending = this._treePromise || Promise.resolve();
      if (force) return pending.then(() => this.ensureTree({ force: true, silent }));
      return pending;
    }
    if (this.treeLoaded && !force) return Promise.resolve();
    this.treeLoading = true;
    this.treeError = '';
    if (!silent) this.hooks.rerender?.();
    this._treePromise = (async () => {
      try {
        const data = await this.api.projectTree();
        this.tree = {
          roots: Array.isArray(data.roots) ? data.roots : [],
          entries: Array.isArray(data.entries) ? data.entries : [],
          truncated: !!data.truncated,
        };
        this.treeLoaded = true;
        this.treeVersion += 1;
        this._folderCache = null;
        this._folderVersion = -1;
        if (this.dir && !this.dirExists(this.dir)) this.dir = '';
        if (this.dir) this.expandAncestors(this.dir);
      } catch (err) {
        this.treeError = err && err.message ? err.message : String(err);
      } finally {
        this.treeLoading = false;
        this.hooks.rerender?.();
      }
    })();
    return this._treePromise;
  }

  ensureEdits({ force = false } = {}) {
    if (this.edits.loading) {
      const pending = this._editsPromise || Promise.resolve();
      if (force) return pending.then(() => this.ensureEdits({ force: true }));
      return pending;
    }
    if (this.edits.loaded && !force) return Promise.resolve();
    this.edits.loading = true;
    this.edits.error = '';
    this._editsPromise = (async () => {
      try {
        const data = await this.api.projectEdits(1000);
        const map = new Map();
        for (const file of (Array.isArray(data.files) ? data.files : [])) {
          if (file && file.path) map.set(file.path, file);
        }
        this.edits = {
          map,
          version: Number(data.version) || 0,
          total: Number(data.total) || map.size,
          loaded: true,
          loading: false,
          error: '',
        };
      } catch (err) {
        this.edits.loading = false;
        this.edits.error = err && err.message ? err.message : String(err);
      } finally {
        this.hooks.rerender?.();
      }
    })();
    return this._editsPromise;
  }

  ensureProjectData(force = false) {
    return Promise.all([this.ensureTree({ force, silent: false }), this.ensureEdits({ force })]);
  }

  async refreshAll(showToast = false) {
    try {
      await Promise.all([
        this.ensureTree({ force: true, silent: true }),
        this.ensureEdits({ force: true }),
      ]);
      if (this.git.selectedPath) {
        await this.loadHistory(this.git.selectedPath, true);
      } else if (this.changes.loaded) {
        await this.loadGlobalChanges(true);
      }
      if (showToast) this.hooks.toast?.('项目资源库已刷新', 'success');
    } catch (err) {
      this.hooks.toast?.(`刷新失败：${err && err.message ? err.message : err}`, 'error');
    }
    this.hooks.rerender?.();
  }

  invalidate() {
    this.treeLoaded = false;
  }

  activate() {
    this.ensureEdits();
    if (!this.treeLoaded) {
      this.ensureTree();
    } else if (this.dir) {
      this.expandAncestors(this.dir);
    }
  }

  editState(path) {
    return this.edits.map.get(path) || null;
  }

  findEntry(path) {
    return this.tree.entries.find((e) => e.path === path) || null;
  }

  dirExists(path) {
    if (!path) return true;
    if (this.tree.roots.includes(path)) return true;
    return this.tree.entries.some((e) => e.dir && e.path === path);
  }

  folderIndex() {
    if (this._folderVersion === this.treeVersion && this._folderCache) return this._folderCache;
    const byParent = new Map();
    const rootCounts = new Map();
    const dirStats = new Map();
    const add = (parent, item) => {
      if (!byParent.has(parent)) byParent.set(parent, []);
      byParent.get(parent).push(item);
    };
    for (const root of this.tree.roots) {
      add('', { root, path: root, name: root, dir: true, synthetic: true, size: 0, mtime: 0 });
      rootCounts.set(root, 0);
      dirStats.set(root, 0);
    }
    for (const e of this.tree.entries) {
      add(parentDir(e.path), e);
      if (!e.dir) {
        const root = String(e.path || '').split('/')[0];
        rootCounts.set(root, (rootCounts.get(root) || 0) + 1);
        // 统计每个目录子树下的文件数
        let p = parentDir(e.path);
        while (p) {
          dirStats.set(p, (dirStats.get(p) || 0) + 1);
          if (this.tree.roots.includes(p)) break;
          p = parentDir(p);
        }
      }
    }
    const cmp = (a, b) => {
      if (a.dir !== b.dir) return a.dir ? -1 : 1;
      return String(a.name || '').localeCompare(String(b.name || ''), 'zh-CN', { numeric: true, sensitivity: 'base' });
    };
    for (const list of byParent.values()) list.sort(cmp);
    this._folderCache = { byParent, rootCounts, dirStats };
    this._folderVersion = this.treeVersion;
    return this._folderCache;
  }

  childrenOf(path) {
    return this.folderIndex().byParent.get(path) || [];
  }

  fileCount() {
    return this.tree.entries.reduce((n, e) => n + (e.dir ? 0 : 1), 0);
  }

  dirCount() {
    return this.tree.entries.reduce((n, e) => n + (e.dir ? 1 : 0), 0);
  }

  expandAncestors(path) {
    if (!path) return;
    const parts = String(path).split('/').filter(Boolean);
    let cur = '';
    for (let i = 0; i < parts.length; i++) {
      cur = cur ? `${cur}/${parts[i]}` : parts[i];
      this.expanded.add(cur);
    }
  }

  allFolderPaths() {
    const folders = [];
    for (const root of this.tree.roots) folders.push(root);
    for (const e of this.tree.entries) if (e.dir) folders.push(e.path);
    folders.sort((a, b) => a.localeCompare(b, 'zh-CN'));
    return folders;
  }

  // ============ 渲染：项目文件 ============

  renderProject() {
    if (!this.treeLoaded) {
      if (this.treeError) {
        return `<div class="lib-empty proj-state"><svg><use href="#i-alert"/></svg><strong>无法读取项目文件树</strong><span>${esc(this.treeError)}</span><button class="btn sm outline" type="button" data-proj-action="retry">重新加载</button></div>`;
      }
      return `<div class="lib-empty proj-state"><span class="lib-loading">正在扫描项目资源目录…</span></div>`;
    }
    const files = this.fileCount();
    const dirs = this.dirCount();
    return `<div class="proj-layout">
      <aside class="proj-side" aria-label="项目目录树">
        <div class="proj-side-head"><span>项目目录</span><span class="proj-side-count">${files} 文件 · ${dirs} 目录</span></div>
        <div class="proj-tree" role="tree" aria-label="项目目录树">${this.treeHtml()}</div>
      </aside>
      <section class="proj-main">
        <div class="proj-bar">
          <nav class="proj-crumbs" id="proj-crumbs" aria-label="当前路径">${this.crumbsHtml()}</nav>
          <div class="proj-search">
            <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="11" cy="11" r="6.5"/><path d="M16 16l4.5 4.5"/></svg>
            <input id="proj-search-input" class="input" type="search" placeholder="搜索全部项目文件…" value="${esc(this.query)}" autocomplete="off" spellcheck="false" aria-label="搜索全部项目文件">
          </div>
        </div>
        <div class="proj-summary" id="proj-summary">${this.summaryHtml()}</div>
        <div class="proj-list" id="proj-list" role="list">${this.listHtml()}</div>
      </section>
    </div>`;
  }

  treeHtml() {
    const { rootCounts } = this.folderIndex();
    const total = this.fileCount();
    const rows = [];
    rows.push(`<div class="ptree-row" style="--depth:0" role="treeitem" aria-selected="${this.dir === ''}">
      <span class="ptree-toggle placeholder"></span>
      <button class="ptree-label${this.dir === '' ? ' active' : ''}" type="button" data-proj-action="open-dir" data-dir="" title="项目根目录">
        <svg><use href="#i-library"/></svg><span>全部项目</span><em>${total}</em>
      </button>
    </div>`);
    const walk = (parent, depth) => {
      const dirs = this.childrenOf(parent).filter((e) => e.dir);
      for (const dir of dirs) {
        const kids = this.childrenOf(dir.path);
        const hasDirs = kids.some((k) => k.dir);
        const open = this.expanded.has(dir.path);
        const active = this.dir === dir.path;
        const count = dir.synthetic ? (rootCounts.get(dir.path) || 0) : (this.folderIndex().dirStats.get(dir.path) || 0);
        rows.push(`<div class="ptree-row" style="--depth:${depth + 1}" role="treeitem" aria-expanded="${hasDirs ? String(open) : 'false'}" aria-selected="${active}">
          ${hasDirs
    ? `<button class="ptree-toggle" type="button" data-proj-action="toggle" data-dir="${esc(dir.path)}" aria-label="${open ? '收起' : '展开'} ${esc(dir.name)}"><svg class="${open ? 'open' : ''}"><use href="#i-chevron"/></svg></button>`
    : '<span class="ptree-toggle placeholder"></span>'}
          <button class="ptree-label${active ? ' active' : ''}" type="button" data-proj-action="open-dir" data-dir="${esc(dir.path)}" title="${esc(dir.path)}">
            <svg><use href="#i-folder"/></svg><span>${esc(dir.name)}</span><em>${count}</em>
          </button>
        </div>`);
        if (hasDirs && open) walk(dir.path, depth + 1);
      }
    };
    walk('', 0);
    return rows.join('');
  }

  crumbsHtml() {
    const q = this.query.trim();
    if (q) {
      return `<span class="proj-crumb muted">搜索</span><span class="proj-crumb-sep">/</span><span class="proj-crumb current">「${esc(q)}」</span>`;
    }
    const parts = this.dir ? this.dir.split('/') : [];
    const crumbs = [`<button class="proj-crumb${parts.length ? '' : ' current'}" type="button" data-proj-action="open-dir" data-dir="">项目根目录</button>`];
    let acc = '';
    parts.forEach((part, i) => {
      acc = acc ? `${acc}/${part}` : part;
      crumbs.push('<span class="proj-crumb-sep">/</span>');
      const last = i === parts.length - 1;
      crumbs.push(last
        ? `<span class="proj-crumb current">${esc(part)}</span>`
        : `<button class="proj-crumb" type="button" data-proj-action="open-dir" data-dir="${esc(acc)}">${esc(part)}</button>`);
    });
    return crumbs.join('');
  }

  summaryHtml() {
    const q = this.query.trim();
    if (q) {
      const matched = this.searchEntries();
      const shown = Math.min(matched.length, SEARCH_LIST_LIMIT);
      return `找到 <strong>${matched.length}</strong> 个文件${matched.length > shown ? ` · 仅显示前 ${shown} 项，请缩小搜索范围` : ''}`;
    }
    const kids = this.childrenOf(this.dir);
    const fileN = kids.filter((e) => !e.dir).length;
    const dirN = kids.filter((e) => e.dir).length;
    const trunc = this.tree.truncated ? ' · 目录条目超过上限，已截断显示' : '';
    return `当前目录 <strong>${kids.length}</strong> 项${kids.length ? `（${dirN} 个文件夹 · ${fileN} 个文件）` : ''}${trunc}`;
  }

  searchEntries() {
    const q = this.query.trim().toLowerCase();
    if (!q) return [];
    return this.tree.entries
      .filter((e) => !e.dir && (String(e.name || '').toLowerCase().includes(q) || String(e.path || '').toLowerCase().includes(q)))
      .sort((a, b) => String(a.path).localeCompare(String(b.path), 'zh-CN', { numeric: true }));
  }

  listHtml() {
    const q = this.query.trim();
    if (q) {
      const matched = this.searchEntries();
      if (!matched.length) {
        return `<div class="lib-empty proj-empty"><svg><use href="#i-folder"/></svg><strong>没有匹配的文件</strong><span>没有路径包含「${esc(q)}」的文件。</span></div>`;
      }
      return matched.slice(0, SEARCH_LIST_LIMIT).map((e) => this.fileRowHtml(e, true)).join('');
    }
    const kids = this.childrenOf(this.dir);
    if (!kids.length) {
      return `<div class="lib-empty proj-empty"><svg><use href="#i-folder"/></svg><strong>空目录</strong><span>此目录下没有文件或子目录。</span></div>`;
    }
    return kids.map((e) => (e.dir ? this.folderRowHtml(e) : this.fileRowHtml(e, false))).join('');
  }

  folderRowHtml(entry) {
    const { dirStats } = this.folderIndex();
    const count = entry.synthetic ? (this.folderIndex().rootCounts.get(entry.path) || 0) : (dirStats.get(entry.path) || 0);
    return `<button class="proj-row is-folder" type="button" role="listitem" data-proj-action="open-dir" data-dir="${esc(entry.path)}" title="${esc(entry.path)}">
      <span class="proj-icon kind-folder"><svg><use href="#i-folder"/></svg></span>
      <span class="proj-main-col">
        <span class="proj-name-line"><span class="proj-name">${esc(entry.name)}</span>${entry.synthetic ? '<span class="proj-tag">存储根</span>' : ''}</span>
        <span class="proj-sub">${count} 个文件${entry.mtime ? ` · ${stamp(entry.mtime)}` : ''}</span>
      </span>
      <span class="proj-chevron"><svg><use href="#i-chevron"/></svg></span>
    </button>`;
  }

  statusBadgeHtml(state) {
    const info = stateInfo(state);
    if (!info) return '';
    const tip = `${opLabel(info.op)}${state.at ? ` · ${stamp(state.at)}` : ''}`;
    return `<span class="proj-badge ${info.cls}" title="${esc(tip)}"><i></i>${esc(info.label)}</span>`;
  }

  fileRowHtml(entry, showPath) {
    const info = kindInfo(entry);
    const state = this.editState(entry.path);
    const runnable = isRunnable(entry.name);
    const sub = showPath
      ? `${esc(entry.path)} · ${formatBytes(entry.size)}`
      : `${formatBytes(entry.size)} · ${stamp(entry.mtime)}`;
    return `<div class="proj-row is-file" role="listitem" tabindex="0" data-proj-action="open-file" data-path="${esc(entry.path)}" title="${esc(entry.path)}">
      <span class="proj-icon kind-${info.kind}"><svg><use href="#${info.icon}"/></svg></span>
      <span class="proj-main-col">
        <span class="proj-name-line"><span class="proj-name">${esc(entry.name)}</span>${this.statusBadgeHtml(state)}</span>
        <span class="proj-sub">${sub}</span>
      </span>
      ${runnable ? `<button class="proj-run-btn" type="button" data-proj-action="run" data-path="${esc(entry.path)}" title="在沙箱中运行" aria-label="在沙箱中运行 ${esc(entry.name)}"><svg><use href="#i-play"/></svg></button>` : ''}
    </div>`;
  }

  updateProjectMain() {
    const crumbs = this.root.querySelector('#proj-crumbs');
    const summary = this.root.querySelector('#proj-summary');
    const list = this.root.querySelector('#proj-list');
    if (crumbs) crumbs.innerHTML = this.crumbsHtml();
    if (summary) summary.innerHTML = this.summaryHtml();
    if (list) list.innerHTML = this.listHtml();
  }

  // ============ 渲染：仿 Git 变更记录 ============

  renderChanges() {
    return `<div class="git-layout">
      <aside class="git-side" aria-label="有状态文件">
        <div class="git-side-head">
          <div class="git-side-title"><span>有状态文件</span><span class="tab-count">${this.edits.loaded ? this.edits.total : '—'}</span></div>
          <input id="git-file-search" class="input git-side-search" type="search" placeholder="筛选文件…" value="${esc(this.git.fileQuery)}" autocomplete="off" spellcheck="false" aria-label="筛选有状态文件">
        </div>
        <div class="git-files" id="git-files">${this.gitFilesHtml()}</div>
      </aside>
      <section class="git-main" id="git-main-pane">${this.gitMainHtml()}</section>
    </div>`;
  }

  gitFilesHtml() {
    if (!this.edits.loaded) {
      if (this.edits.error) return `<div class="lib-empty small"><span>${esc(this.edits.error)}</span></div>`;
      return `<div class="lib-empty small"><span class="lib-loading">正在读取文件状态…</span></div>`;
    }
    const q = this.git.fileQuery.trim().toLowerCase();
    const list = Array.from(this.edits.map.values())
      .filter((st) => !q || String(st.path).toLowerCase().includes(q))
      .sort((a, b) => (Number(b.at) || 0) - (Number(a.at) || 0) || String(a.path).localeCompare(String(b.path)));
    if (!list.length) {
      return `<div class="lib-empty small"><span>${q ? '没有匹配的有状态文件。' : '暂无有状态文件。'}</span></div>`;
    }
    return list.map((st) => {
      const info = stateInfo(st);
      const cls = info ? info.cls : 'active';
      const label = info ? info.label : '已变更';
      const selected = this.git.selectedPath === st.path;
      const failed = st.failed ? ' · 失败' : '';
      return `<button class="git-file-row${selected ? ' active' : ''}" type="button" data-git-action="select-file" data-path="${esc(st.path)}" title="${esc(st.path)}" aria-pressed="${selected}">
        <span class="git-dot ${cls}" aria-hidden="true"></span>
        <span class="git-file-main">
          <span class="git-file-name">${esc(baseName(st.path))}</span>
          <span class="git-file-dir">${esc(parentDir(st.path) || '项目根')} · ${esc(opLabel(st.op))}${failed} · ${esc(label)}</span>
        </span>
        <span class="git-file-time">${esc(shortStamp(st.at))}</span>
      </button>`;
    }).join('');
  }

  gitMainHtml() {
    const selected = this.git.selectedPath;
    if (selected) return this.historyMainHtml(selected);
    return this.changesMainHtml();
  }

  changesMainHtml() {
    const title = '全部变更';
    const sub = this.changes.loaded
      ? `共 ${this.changes.total} 条操作记录${this.edits.loaded ? ` · ${this.edits.total} 个文件有状态 · 当前版本 v${this.edits.version}` : ''}`
      : (this.edits.loaded ? `${this.edits.total} 个文件有状态 · 当前版本 v${this.edits.version}` : '正在读取变更记录…');
    let body = '';
    if (this.changes.loading && !this.changes.records.length) {
      body = '<div class="lib-empty small"><span class="lib-loading">正在读取变更记录…</span></div>';
    } else if (this.changes.error && !this.changes.records.length) {
      body = `<div class="lib-empty small"><svg><use href="#i-alert"/></svg><strong>无法读取变更记录</strong><span>${esc(this.changes.error)}</span></div>`;
    } else if (!this.changes.records.length) {
      body = '<div class="lib-empty small"><svg><use href="#i-branch"/></svg><strong>暂无变更记录</strong><span>资源库尚未记录任何文件操作。</span></div>';
    } else {
      body = this.changes.records.map((rec) => this.recordHtml(rec, true)).join('');
      if (this.changes.hasMore) {
        body += `<div class="git-more"><button class="btn sm outline" type="button" data-git-action="more">加载更多（已显示 ${this.changes.records.length} / ${this.changes.total}）</button></div>`;
      }
      if (this.changes.error) {
        body += `<div class="lib-error">加载更多失败：${esc(this.changes.error)}</div>`;
      }
    }
    return `<div class="git-head">
        <div class="git-head-main">
          <div class="git-title">${title}</div>
          <div class="git-sub">${esc(sub)}</div>
        </div>
        <div class="git-tools">
          <input id="git-path-filter" class="input git-filter-input" type="search" placeholder="按路径筛选…" value="${esc(this.git.filter)}" autocomplete="off" spellcheck="false" aria-label="按路径筛选变更记录">
          <button class="btn sm outline" type="button" data-git-action="refresh"><svg><use href="#i-refresh"/></svg>刷新</button>
        </div>
      </div>
      <div class="git-records" id="git-records">${body}</div>`;
  }

  historyMainHtml(path) {
    const state = this.editState(path);
    const info = stateInfo(state);
    const headSub = `${path}${state ? ` · ${opLabel(state.op)}${info ? ` · ${info.label}` : ''}` : ''}`;
    let body = '';
    if (this.history.loading && !this.history.records.length) {
      body = '<div class="lib-empty small"><span class="lib-loading">正在读取文件历史…</span></div>';
    } else if (this.history.error && !this.history.records.length) {
      body = `<div class="lib-empty small"><svg><use href="#i-alert"/></svg><strong>无法读取文件历史</strong><span>${esc(this.history.error)}</span></div>`;
    } else if (!this.history.records.length) {
      body = '<div class="lib-empty small"><svg><use href="#i-branch"/></svg><strong>暂无历史记录</strong><span>该文件在变更日志中没有操作记录。</span></div>';
    } else {
      body = `<div class="git-history-meta">共 ${this.history.total} 条历史记录</div>`;
      body += this.history.records.map((rec) => this.recordHtml(rec, false, path)).join('');
      if (this.history.hasMore) {
        body += `<div class="git-more"><button class="btn sm outline" type="button" data-git-action="history-more">加载更早记录（已显示 ${this.history.records.length} / ${this.history.total}）</button></div>`;
      }
      if (this.history.error) {
        body += `<div class="lib-error">加载更早记录失败：${esc(this.history.error)}</div>`;
      }
    }
    return `<div class="git-head">
        <div class="git-head-main">
          <div class="git-title">${esc(baseName(path))}</div>
          <div class="git-sub">${esc(headSub)}</div>
        </div>
        <div class="git-tools">
          <button class="btn sm outline" type="button" data-git-action="all"><svg><use href="#i-branch"/></svg>全部变更</button>
          <button class="btn sm outline" type="button" data-git-action="refresh"><svg><use href="#i-refresh"/></svg>刷新</button>
        </div>
      </div>
      <div class="git-records" id="git-records">${body}</div>`;
  }

  recordHtml(rec, showPath, fallbackPath = '') {
    const path = rec.path || fallbackPath || '';
    const addedLines = splitDiffLines(rec.added);
    const removedLines = splitDiffLines(rec.removed);
    let diffHtml = '';
    if (addedLines.length || removedLines.length) {
      const blocks = [];
      if (removedLines.length) {
        blocks.push(`<div class="gdiff-block rem"><div class="gdiff-block-head">删除 ${removedLines.length} 行</div><pre>${removedLines.map((l) => `- ${esc(l)}`).join('\n')}</pre></div>`);
      }
      if (addedLines.length) {
        blocks.push(`<div class="gdiff-block add"><div class="gdiff-block-head">新增 ${addedLines.length} 行</div><pre>${addedLines.map((l) => `+ ${esc(l)}`).join('\n')}</pre></div>`);
      }
      const total = addedLines.length + removedLines.length;
      const summary = `${removedLines.length ? `删除 ${removedLines.length} 行` : ''}${removedLines.length && addedLines.length ? ' / ' : ''}${addedLines.length ? `新增 ${addedLines.length} 行` : ''}`;
      if (total > 12) {
        diffHtml = `<details class="gdiff-wrap collapsible"><summary>差异：${summary}（点击展开）</summary>${blocks.join('')}</details>`;
      } else {
        diffHtml = `<div class="gdiff-wrap">${blocks.join('')}</div>`;
      }
    }
    const bits = [];
    if (rec.seq) bits.push(`#${rec.seq}`);
    if (rec.start_line) bits.push(`第 ${rec.start_line} 行${rec.lines ? ` · ${rec.lines} 行` : ''}`);
    else if (rec.lines) bits.push(`${rec.lines} 行`);
    if (rec.handle) bits.push(`来源 ${rec.handle}`);
    bits.push(stamp(rec.at));
    const pathHtml = showPath && path
      ? `<button class="git-path-link" type="button" data-git-action="open-path" data-path="${esc(path)}" title="打开 ${esc(path)}">${esc(path)}</button>`
      : '';
    return `<article class="git-record${rec.failed ? ' failed' : ''}">
      <header class="git-record-head">
        <span class="git-op ${opClass(rec.op)}">${esc(opLabel(rec.op))}</span>
        ${pathHtml}
        ${rec.failed ? '<span class="git-fail-tag">失败</span>' : ''}
        <span class="git-record-meta">${esc(bits.join(' · '))}</span>
      </header>
      ${diffHtml}
    </article>`;
  }

  updateGitFiles() {
    const el = this.root.querySelector('#git-files');
    if (el) el.innerHTML = this.gitFilesHtml();
  }

  updateGitMain() {
    const el = this.root.querySelector('#git-main-pane');
    if (el) el.innerHTML = this.gitMainHtml();
  }

  setGitFileQuery(q) {
    this.git.fileQuery = q;
    this.updateGitFiles();
  }

  selectGitFile(path) {
    this.git.selectedPath = path;
    this.history = { path, records: [], total: 0, hasMore: false, nextBefore: 0, loading: true, error: '' };
    this.root.querySelectorAll('.git-file-row').forEach((row) => {
      const on = row.getAttribute('data-path') === path;
      row.classList.toggle('active', on);
      row.setAttribute('aria-pressed', String(on));
    });
    this.updateGitMain();
    this.loadHistory(path, true);
  }

  clearGitFile() {
    this.git.selectedPath = '';
    this.git.filter = '';
    this.history = { path: '', records: [], total: 0, hasMore: false, nextBefore: 0, loading: false, error: '' };
    this.changes.loaded = false;
    this.hooks.rerender?.();
    this.loadGlobalChanges(true);
  }

  async loadHistory(path, reset = true) {
    if (!path) return;
    const token = (this._historyToken || 0) + 1;
    this._historyToken = token;
    if (reset) {
      this.history = { path, records: [], total: 0, hasMore: false, nextBefore: 0, loading: true, error: '' };
    } else {
      this.history.loading = true;
      this.history.error = '';
    }
    this.updateGitMain();
    try {
      const before = reset ? 0 : (Number(this.history.nextBefore) || 0);
      const data = await this.api.projectHistory(path, before, 40);
      if (this._historyToken !== token) return;
      const records = Array.isArray(data.records) ? data.records : [];
      this.history = {
        path,
        records: reset ? records : this.history.records.concat(records),
        total: Number(data.total) || (reset ? records.length : this.history.total),
        hasMore: !!data.has_more,
        nextBefore: Number(data.next_before) || 0,
        loading: false,
        error: '',
      };
      if (this.git.selectedPath === path) this.updateGitMain();
    } catch (err) {
      if (this._historyToken !== token) return;
      this.history.loading = false;
      this.history.error = err && err.message ? err.message : String(err);
      if (this.git.selectedPath === path) this.updateGitMain();
    }
  }

  async loadGlobalChanges(reset = true) {
    const token = (this._changesToken || 0) + 1;
    this._changesToken = token;
    if (reset) {
      this.changes.records = [];
      this.changes.total = 0;
      this.changes.hasMore = false;
      this.changes.loaded = false;
    }
    this.changes.loading = true;
    this.changes.error = '';
    if (!this.changes.records.length) this.updateGitMain();
    try {
      const offset = reset ? 0 : this.changes.records.length;
      const data = await this.api.projectChanges({ offset, limit: 30, path: this.git.filter.trim() });
      if (this._changesToken !== token) return;
      const records = Array.isArray(data.records) ? data.records : [];
      this.changes.records = reset ? records : this.changes.records.concat(records);
      this.changes.total = Number(data.total) || 0;
      this.changes.hasMore = !!data.has_more;
      this.changes.loaded = true;
      this.changes.loading = false;
      this.changes.error = '';
      if (reset) this.hooks.rerender?.();
      else this.updateGitMain();
    } catch (err) {
      if (this._changesToken !== token) return;
      this.changes.loading = false;
      this.changes.error = err && err.message ? err.message : String(err);
      if (reset) this.hooks.rerender?.();
      else this.updateGitMain();
    }
  }

  activateChanges({ resetGlobal = false } = {}) {
    this.ensureEdits();
    if (this.git.selectedPath) {
      if (!this.history.loading && (resetGlobal || !this.history.records.length)) {
        this.loadHistory(this.git.selectedPath, true);
      }
    } else if (!this.changes.loading && (resetGlobal || !this.changes.loaded)) {
      this.loadGlobalChanges(true);
    }
  }

  openChangesForPath(path) {
    if (!path) return;
    this.git.selectedPath = path;
    this.git.filter = '';
    this.history = { path, records: [], total: 0, hasMore: false, nextBefore: 0, loading: false, error: '' };
    this.ensureEdits();
    if (this.hooks.onOpenChanges) {
      this.hooks.onOpenChanges(path);
    } else {
      this.loadHistory(path, true);
    }
  }

  onChangesFilterInput(value) {
    this.git.filter = value;
    if (this._filterTimer) clearTimeout(this._filterTimer);
    this._filterTimer = setTimeout(() => {
      this._filterTimer = null;
      this.loadGlobalChanges(true);
    }, 260);
  }

  // ============ 事件：项目与变更视图 ============

  onClick(e) {
    const modalHandled = false;
    const projEl = e.target.closest('[data-proj-action]');
    if (projEl) {
      const action = projEl.getAttribute('data-proj-action');
      if (action === 'open-dir') {
        this.openDir(projEl.getAttribute('data-dir') || '');
      } else if (action === 'toggle') {
        const dir = projEl.getAttribute('data-dir') || '';
        if (this.expanded.has(dir)) this.expanded.delete(dir);
        else this.expanded.add(dir);
        this.hooks.rerender?.();
      } else if (action === 'open-file') {
        this.openFile(projEl.getAttribute('data-path') || '');
      } else if (action === 'run') {
        e.stopPropagation();
        const entry = this.findEntry(projEl.getAttribute('data-path') || '');
        if (!entry) { this.hooks.toast?.('文件不存在或已被移动/删除', 'error'); return modalHandled; }
        this.runSandbox(entry);
      } else if (action === 'retry') {
        this.hooks.rerender?.();
        this.ensureTree({ force: true });
      }
      return true;
    }
    const gitEl = e.target.closest('[data-git-action]');
    if (gitEl) {
      const action = gitEl.getAttribute('data-git-action');
      if (action === 'select-file') {
        this.selectGitFile(gitEl.getAttribute('data-path') || '');
      } else if (action === 'all') {
        this.clearGitFile();
      } else if (action === 'refresh') {
        this.refreshAll(true);
      } else if (action === 'more') {
        this.loadGlobalChanges(false);
      } else if (action === 'history-more') {
        if (this.git.selectedPath) this.loadHistory(this.git.selectedPath, false);
      } else if (action === 'open-path') {
        const entry = this.findEntry(gitEl.getAttribute('data-path') || '');
        if (!entry) { this.hooks.toast?.('文件不存在或已被移动/删除', 'error'); return true; }
        this.openFile(entry.path);
      }
      return true;
    }
    return false;
  }

  onInput(e) {
    const t = e.target;
    if (!t || !t.id) return false;
    if (t.id === 'proj-search-input') {
      this.query = t.value;
      this.updateProjectMain();
      return true;
    }
    if (t.id === 'git-file-search') {
      this.setGitFileQuery(t.value);
      return true;
    }
    if (t.id === 'git-path-filter') {
      this.onChangesFilterInput(t.value);
      return true;
    }
    return false;
  }

  onKeydown(e) {
    if (e.key === 'Enter' && e.target && e.target.matches && e.target.matches('.proj-row.is-file[data-proj-action="open-file"]')) {
      e.preventDefault();
      this.openFile(e.target.getAttribute('data-path') || '');
      return true;
    }
    if (e.key === 'Escape' && e.target && e.target.id === 'proj-search-input' && this.query) {
      e.preventDefault();
      e.target.value = '';
      this.query = '';
      this.updateProjectMain();
      return true;
    }
    if (e.key === 'Escape' && e.target && e.target.id === 'git-file-search' && this.git.fileQuery) {
      e.preventDefault();
      e.target.value = '';
      this.setGitFileQuery('');
      return true;
    }
    return false;
  }

  openDir(path) {
    if (path && !this.dirExists(path)) {
      this.hooks.toast?.('目录不存在或已被移除', 'error');
      return;
    }
    this.dir = path;
    this.query = '';
    this.expandAncestors(path);
    this.hooks.rerender?.();
  }

  // ============ 文件预览模态框 ============

  openFile(path, entry = null) {
    const target = entry || this.findEntry(path);
    if (!target) {
      this.hooks.toast?.('文件不存在或已被移动/删除', 'error');
      return;
    }
    if (target.dir) {
      this.openDir(target.path);
      return;
    }
    const token = ++this.modalToken;
    this.modalMode = 'file';
    this.activeFileEntry = target;
    this.archiveDir = '';
    const info = kindInfo(target);
    const state = this.editState(target.path);
    const url = projectFileUrl(target.path);
    const runnable = isRunnable(target.name);
    const insKind = insertKindOf(target);
    const canInsert = !!insKind;
    const bodyHtml = this.previewBodyHtml(target, info, url);
    const b = stateInfo(state);
    const stateTag = state
      ? `<span class="proj-badge ${b ? b.cls : 'active'}"><i></i>${esc(b ? b.label : '已变更')}</span>`
      : '';
    const card = this.hooks.openModal(`${this.hooks.modalHead(target.name, target.path)}
      <div class="modal-body pf-body">
        <div class="pf-preview" id="pf-preview">${bodyHtml}</div>
        <div class="pf-meta" id="pf-meta">
          <span>${esc(info.label)}</span>
          <span>${formatBytes(target.size)}</span>
          <span>${stamp(target.mtime)}</span>
          ${stateTag}
        </div>
        ${RESOURCE_META_HTML}
      </div>
      <div class="modal-foot pf-foot">
        ${runnable ? '<button class="btn sm primary" type="button" data-pf-action="run"><svg><use href="#i-play"/></svg>运行</button>' : ''}
        ${canInsert ? '<button class="btn sm outline" type="button" data-pf-action="insert"><svg><use href="#i-plus"/></svg>插入画布</button>' : ''}
        <button class="btn sm outline" type="button" data-pf-action="history"><svg><use href="#i-branch"/></svg>变更记录</button>
        <button class="btn sm outline" type="button" data-pf-action="rename"><svg><use href="#i-edit"/></svg>重命名</button>
        <button class="btn sm outline" type="button" data-pf-action="move"><svg><use href="#i-move"/></svg>移动</button>
        <button class="btn sm ghost pf-danger" type="button" data-pf-action="delete"><svg><use href="#i-trash"/></svg>删除</button>
        <span class="pf-foot-spacer"></span>
        <button class="btn sm outline" type="button" data-modal-close>关闭</button>
      </div>`, { cls: 'proj-file-card' });

    if (info.kind === 'image') {
      const img = card.querySelector('#pf-image');
      img?.addEventListener('click', () => {
        if (!this.isCurrentFileModal(token, target.path)) return;
        this.modalMode = '';
        this.hooks.openLightbox({
          kind: 'image',
          url,
          name: target.name,
          sub: `${formatBytes(target.size)} · ${info.label}`,
          path: target.path,
        });
      });
    }
    if (info.kind === 'code' || info.kind === 'text') {
      this.loadTextPreview(target, token);
    } else if (info.kind === 'archive') {
      this.loadArchivePreview(target.path, '', token);
    }
    // 资源元数据 / 回收状态由宿主 /library/api/meta 实时返回；失败时仍展示占位「—」，不影响预览与操作
    this.api.projectMeta(target.path).then((data) => {
      if (!this.isCurrentFileModal(token, target.path)) return;
      fillResourceMeta(card, data && data.ok ? data.meta : null, { fallbackHandle: state?.handle || '' });
    }).catch(() => {
      if (!this.isCurrentFileModal(token, target.path)) return;
      fillResourceMeta(card, null, { fallbackHandle: state?.handle || '' });
    });
  }

  isCurrentFileModal(token, path) {
    const card = document.getElementById('modal-card');
    return token === this.modalToken
      && this.modalMode === 'file'
      && this.activeFileEntry && this.activeFileEntry.path === path
      && card && card.classList.contains('proj-file-card')
      && !document.getElementById('modal-root')?.hidden;
  }

  previewBodyHtml(entry, info, url) {
    if (info.kind === 'image') {
      return `<img class="pf-image" id="pf-image" src="${esc(url)}" alt="${esc(entry.name)}" draggable="false" title="点击查看大图">`;
    }
    if (info.kind === 'audio') {
      return `<div class="pf-audio"><svg><use href="#i-wave"/></svg><audio controls preload="metadata" src="${esc(url)}"></audio></div>`;
    }
    if (info.kind === 'video') {
      const poster = libraryThumbUrl(entry.path, entry.mtime);
      return `<video class="pf-video" controls preload="metadata"${poster ? ` poster="${esc(poster)}"` : ''} src="${esc(url)}"></video>`;
    }
    if (info.kind === 'archive') {
      return '<div class="pf-archive" id="pf-archive"><div class="lib-loading">正在读取压缩包目录…</div></div>';
    }
    if (info.kind === 'code' || info.kind === 'text') {
      if (entry.size > TEXT_PREVIEW_LIMIT) {
        return `<div class="pf-unsupported"><svg><use href="#i-file"/></svg><span>文件较大（${formatBytes(entry.size)}），不在页面内展开文本预览${isRunnable(entry.name) ? '，可直接使用「运行」' : ''}。</span></div>`;
      }
      return '<div class="pf-text-wrap" id="pf-text-wrap"><div class="lib-loading">正在读取文件…</div></div>';
    }
    return `<div class="pf-unsupported"><svg><use href="#${info.icon}"/></svg><span>${esc(info.label)} · 暂不支持直接预览</span></div>`;
  }

  async loadTextPreview(entry, token) {
    const box = document.getElementById('pf-text-wrap');
    if (!box) return;
    try {
      const content = await fetchProjectText(entry.path);
      if (!this.isCurrentFileModal(token, entry.path)) return;
      const wrap = document.getElementById('pf-text-wrap');
      if (!wrap) return;
      const ext = extOf(entry.name);
      const isCode = CODE_EXTS.has(ext);
      if (isCode) {
        const lines = content.replace(/\r\n/g, '\n').split('\n');
        if (lines.length && lines[lines.length - 1] === '') lines.pop();
        wrap.innerHTML = `<pre class="pf-code" tabindex="0" aria-label="文件内容"><code>${lines.map((line, i) => `<span class="cl"><span class="ln">${i + 1}</span><span class="lt">${esc(line) || ' '}</span></span>`).join('')}</code></pre>`;
      } else {
        wrap.innerHTML = `<pre class="pf-text" tabindex="0" aria-label="文件内容">${esc(content)}</pre>`;
      }
    } catch (err) {
      if (!this.isCurrentFileModal(token, entry.path)) return;
      const wrap = document.getElementById('pf-text-wrap');
      if (wrap) wrap.innerHTML = `<div class="lib-error">读取文件内容失败：${esc(err && err.message ? err.message : err)}</div>`;
    }
  }

  async loadArchivePreview(path, dir, token) {
    const box = document.getElementById('pf-archive');
    if (!box) return;
    box.innerHTML = '<div class="lib-loading">正在读取压缩包目录…</div>';
    try {
      const res = await this.api.projectArchive({ path, dir, offset: 0, limit: 400 });
      if (!this.isCurrentFileModal(token, path)) return;
      const cur = document.getElementById('pf-archive');
      if (!cur) return;
      this.archiveDir = res.dir || dir || '';
      cur.innerHTML = this.archiveHtml(res);
    } catch (err) {
      if (!this.isCurrentFileModal(token, path)) return;
      const cur = document.getElementById('pf-archive');
      if (cur) cur.innerHTML = `<div class="lib-error">读取压缩包失败：${esc(err && err.message ? err.message : err)}</div>`;
    }
  }

  archiveHtml(res) {
    const dir = res.dir || '';
    const crumbs = [`<button class="arch-crumb" type="button" data-pf-archive-dir="">全部</button>`];
    let acc = '';
    for (const seg of String(dir).split('/').filter(Boolean)) {
      acc = acc ? `${acc}/${seg}` : seg;
      crumbs.push('<span class="proj-crumb-sep">/</span>');
      crumbs.push(`<button class="arch-crumb" type="button" data-pf-archive-dir="${esc(acc)}">${esc(seg)}</button>`);
    }
    const entries = Array.isArray(res.entries) ? res.entries : [];
    const rows = entries.length
      ? entries.map((e) => {
        const isDir = e.type === 'dir';
        if (isDir) {
          return `<button class="arch-row dir" type="button" data-pf-archive-dir="${esc(e.path || e.name || '')}">
            <span class="arch-name"><svg><use href="#i-folder"/></svg>${esc(e.name || e.path)}</span>
            <span class="arch-meta">目录</span>
          </button>`;
        }
        return `<div class="arch-row">
          <span class="arch-name"><svg><use href="#i-file"/></svg>${esc(e.name || e.path)}</span>
          <span class="arch-meta">${formatBytes(e.size)} · ${stamp(e.modified)}</span>
        </div>`;
      }).join('')
      : '<div class="lib-empty small"><span>当前目录为空。</span></div>';
    const more = res.has_more ? `<div class="git-more"><span>当前目录共 ${res.total} 项，已显示前 ${entries.length} 项。</span></div>` : '';
    return `<div class="arch-head">
        <div class="arch-breadcrumb">${crumbs.join('')}</div>
        <div class="arch-info"><span>${esc(String(res.format || '').toUpperCase() || '归档')}</span><span>当前目录 ${entries.length} 项</span>${res.truncated ? '<span>压缩包条目超过上限，已截断</span>' : ''}</div>
      </div>
      <div class="arch-list">${rows}</div>${more}`;
  }

  // ============ 重命名 / 移动 / 删除 ============

  openRenameDialog(entry) {
    this.modalMode = 'rename';
    this.dialogEntry = entry;
    this.archiveDir = '';
    this.hooks.openModal(`${this.hooks.modalHead('重命名文件', entry.path)}
      <div class="modal-body">
        <label class="field" for="pf-rename-input">
          <div class="field-label"><span>新文件名</span></div>
          <input id="pf-rename-input" class="input" type="text" value="${esc(entry.name)}" maxlength="120" autocomplete="off" spellcheck="false">
        </label>
        <div id="pf-dialog-error" class="field-error" hidden></div>
        <div class="modal-actions">
          <button class="btn sm ghost" type="button" data-modal-close>取消</button>
          <button class="btn sm primary" type="button" data-pf-dialog-submit="rename">重命名</button>
        </div>
      </div>`, { cls: 'narrow' });
    setTimeout(() => {
      const input = document.getElementById('pf-rename-input');
      if (input) { input.focus(); input.select(); }
    }, 0);
  }

  openMoveDialog(entry) {
    this.modalMode = 'move';
    this.dialogEntry = entry;
    this.archiveDir = '';
    const sourceParent = parentDir(entry.path);
    const folders = this.allFolderPaths();
    const opts = folders.map((dir) => `<option value="${esc(dir)}"${dir === sourceParent ? ' disabled' : ''}>${esc(dir)}${dir === sourceParent ? '（当前所在目录）' : ''}</option>`).join('');
    const first = folders.find((dir) => dir !== sourceParent) || '';
    this.hooks.openModal(`${this.hooks.modalHead('移动文件', entry.path)}
      <div class="modal-body">
        <label class="field" for="pf-move-target">
          <div class="field-label"><span>目标目录</span></div>
          <div class="pf-select-wrap">
            <select id="pf-move-target" class="input">${opts}</select>
            <svg><use href="#i-chevron"/></svg>
          </div>
        </label>
        <div id="pf-dialog-error" class="field-error" hidden></div>
        <div class="modal-actions">
          <button class="btn sm ghost" type="button" data-modal-close>取消</button>
          <button class="btn sm primary" type="button" data-pf-dialog-submit="move">移动</button>
        </div>
      </div>`, { cls: 'narrow' });
    setTimeout(() => {
      const sel = document.getElementById('pf-move-target');
      if (sel && first) sel.value = first;
      sel?.focus();
    }, 0);
  }

  openDeleteDialog(entry) {
    this.modalMode = 'delete';
    this.dialogEntry = entry;
    this.archiveDir = '';
    this.hooks.openModal(`${this.hooks.modalHead('删除文件', entry.path)}
      <div class="modal-body">
        <p class="pf-confirm-text">确定删除「${esc(entry.name)}」吗？</p>
        <p class="pf-confirm-sub">将从磁盘直接删除，无法撤销。</p>
        <div id="pf-dialog-error" class="field-error" hidden></div>
        <div class="modal-actions">
          <button class="btn sm ghost" type="button" data-modal-close>取消</button>
          <button class="btn sm danger" type="button" data-pf-dialog-submit="delete"><svg><use href="#i-trash"/></svg>删除</button>
        </div>
      </div>`, { cls: 'narrow' });
  }

  dialogError(message) {
    const el = document.getElementById('pf-dialog-error');
    if (!el) return;
    if (!message) { el.hidden = true; el.textContent = ''; return; }
    el.hidden = false;
    el.textContent = message;
  }

  setDialogBusy(busy) {
    const btn = this.modalRoot?.querySelector('[data-pf-dialog-submit]');
    if (btn) btn.disabled = !!busy;
    this.modalRoot?.querySelectorAll('[data-modal-close]').forEach((b) => { b.disabled = !!busy; });
  }

  async submitRename() {
    const entry = this.dialogEntry;
    if (!entry) return;
    const input = document.getElementById('pf-rename-input');
    const name = String(input ? input.value : '').trim();
    if (!name) { this.dialogError('请输入文件名'); return; }
    if (name === '.' || name === '..' || /[\\/]/.test(name)) { this.dialogError('文件名不能包含 / 或 \\'); return; }
    if (name === entry.name) { this.dialogError('新文件名与当前名称相同'); return; }
    this.dialogError('');
    this.setDialogBusy(true);
    try {
      this.modalMode = '';
      this.dialogEntry = null;
      await this.api.projectRename(entry.path, name);
      const newPath = parentDir(entry.path) ? `${parentDir(entry.path)}/${name}` : name;
      this.hooks.closeModal();
      this.hooks.toast?.('已重命名', 'success');
      this.treeLoaded = false;
      this.edits.loaded = false;
      await this.ensureProjectData(true);
      this.hooks.onLibraryChanged?.();
      this.openFile(newPath);
    } catch (err) {
      this.setDialogBusy(false);
      this.dialogError(err && err.message ? err.message : String(err));
    }
  }

  async submitMove() {
    const entry = this.dialogEntry;
    if (!entry) return;
    const sel = document.getElementById('pf-move-target');
    const target = sel ? sel.value : '';
    if (!target) { this.dialogError('请选择目标目录'); return; }
    if (target === parentDir(entry.path)) { this.dialogError('目标目录与当前所在目录相同'); return; }
    this.dialogError('');
    this.setDialogBusy(true);
    try {
      this.modalMode = '';
      this.dialogEntry = null;
      const res = await this.api.projectMove(entry.path, target);
      const movedPath = (res && res.path) || `${target}/${entry.name}`;
      const destDir = parentDir(movedPath) || target;
      this.hooks.closeModal();
      this.hooks.toast?.(`已移动到 ${destDir}`, 'success');
      this.treeLoaded = false;
      this.edits.loaded = false;
      this.dir = destDir;
      this.query = '';
      this.expandAncestors(destDir);
      await this.ensureProjectData(true);
      this.hooks.onLibraryChanged?.();
    } catch (err) {
      this.setDialogBusy(false);
      this.dialogError(err && err.message ? err.message : String(err));
    }
  }

  async submitDelete() {
    const entry = this.dialogEntry;
    if (!entry) return;
    this.dialogError('');
    this.setDialogBusy(true);
    try {
      this.modalMode = '';
      this.dialogEntry = null;
      await this.api.projectDelete(entry.path);
      this.hooks.closeModal();
      this.hooks.toast?.('已删除文件', 'success');
      this.treeLoaded = false;
      this.edits.loaded = false;
      await this.ensureProjectData(true);
      this.hooks.onLibraryChanged?.();
    } catch (err) {
      this.setDialogBusy(false);
      this.dialogError(err && err.message ? err.message : String(err));
    }
  }

  // ============ 沙箱运行（HTML / JS） ============

  runSandbox(entry) {
    if (!entry) return;
    if (!isRunnable(entry.name)) {
      this.hooks.toast?.('仅支持在沙箱中运行 .html / .htm / .js / .mjs 文件', 'error');
      return;
    }
    const ext = extOf(entry.name);
    const isHtml = ext === '.html' || ext === '.htm';
    this.modalMode = 'sandbox';
    this.dialogEntry = entry;
    this.activeSandboxEntry = entry;
    this.archiveDir = '';
    this.modalToken += 1;
    const token = this.modalToken;
    this.hooks.openModal(`${this.hooks.modalHead(entry.name, entry.path)}
      <div class="modal-body sandbox-body">
        <div class="sandbox-status" id="sandbox-status" hidden></div>
        <iframe id="sandbox-frame" class="sandbox-frame" title="沙箱运行：${esc(entry.name)}" sandbox="allow-scripts allow-forms allow-modals allow-popups"></iframe>
      </div>
      <div class="modal-foot">
        <span class="sandbox-path">${esc(entry.path)}</span>
        <span class="pf-foot-spacer"></span>
        ${!isHtml ? '<button class="btn sm outline" type="button" data-sb-action="rerun"><svg><use href="#i-refresh"/></svg>重新运行</button>' : ''}
        <button class="btn sm outline" type="button" data-modal-close>关闭</button>
      </div>`, { cls: 'sandbox-card' });

    const setMessage = (html) => {
      const box = document.getElementById('sandbox-status');
      if (!box) return;
      if (!html) { box.hidden = true; box.innerHTML = ''; return; }
      box.hidden = false;
      box.innerHTML = html;
    };

    if (isHtml) {
      const frame = document.getElementById('sandbox-frame');
      if (frame) frame.src = projectFileUrl(entry.path);
      setMessage('');
      return;
    }
    setMessage('<span class="lib-loading">正在准备沙箱…</span>');
    fetchProjectText(entry.path).then((source) => {
      if (token !== this.modalToken || this.modalMode !== 'sandbox') return;
      if (source.length > MAX_SOURCE_CHARS) {
        setMessage(`<div class="lib-error">脚本超过沙箱源码上限（${MAX_SOURCE_CHARS} 字符），未运行。</div>`);
        return;
      }
      setMessage('');
      const frame = document.getElementById('sandbox-frame');
      if (frame) frame.srcdoc = wrapScript(source, entry.name);
    }).catch((err) => {
      if (token !== this.modalToken || this.modalMode !== 'sandbox') return;
      setMessage(`<div class="lib-error">读取脚本失败：${esc(err && err.message ? err.message : err)}</div>`);
    });
  }

  rerunSandbox() {
    if (this.activeSandboxEntry) this.runSandbox(this.activeSandboxEntry);
  }

  // ============ 模态框事件 ============

  onModalClick(e) {
    const submit = e.target.closest('[data-pf-dialog-submit]');
    if (submit) {
      const mode = submit.getAttribute('data-pf-dialog-submit');
      if (mode === 'rename') this.submitRename();
      else if (mode === 'move') this.submitMove();
      else if (mode === 'delete') this.submitDelete();
      return;
    }
    const archDirBtn = e.target.closest('[data-pf-archive-dir]');
    if (archDirBtn && this.modalMode === 'file' && this.activeFileEntry) {
      const dir = archDirBtn.getAttribute('data-pf-archive-dir') || '';
      this.loadArchivePreview(this.activeFileEntry.path, dir, this.modalToken);
      return;
    }
    const sbBtn = e.target.closest('[data-sb-action]');
    if (sbBtn && this.modalMode === 'sandbox') {
      if (sbBtn.getAttribute('data-sb-action') === 'rerun') this.rerunSandbox();
      return;
    }
    const pfBtn = e.target.closest('[data-pf-action]');
    if (!pfBtn || this.modalMode !== 'file' || !this.activeFileEntry) return;
    const action = pfBtn.getAttribute('data-pf-action');
    const entry = this.activeFileEntry;
    if (action === 'run') {
      this.runSandbox(entry);
    } else if (action === 'insert') {
      const kind = insertKindOf(entry);
      if (!kind) return;
      const payload = {
        kind,
        path: entry.path,
        name: entry.name,
        url: projectFileUrl(entry.path),
        size: entry.size,
        mtime: entry.mtime,
        category: '',
      };
      this.modalMode = '';
      this.modalToken += 1;
      this.hooks.closeModal();
      this.hooks.onInsert?.(payload);
    } else if (action === 'history') {
      const path = entry.path;
      this.modalMode = '';
      this.modalToken += 1;
      this.activeFileEntry = null;
      this.hooks.closeModal();
      this.openChangesForPath(path);
      this.hooks.onOpenChanges?.(path);
    } else if (action === 'rename') {
      this.openRenameDialog(entry);
    } else if (action === 'move') {
      this.openMoveDialog(entry);
    } else if (action === 'delete') {
      this.openDeleteDialog(entry);
    }
  }

  onModalKeydown(e) {
    if (e.key === 'Enter' && e.target && e.target.id === 'pf-rename-input') {
      e.preventDefault();
      this.submitRename();
    }
  }
}