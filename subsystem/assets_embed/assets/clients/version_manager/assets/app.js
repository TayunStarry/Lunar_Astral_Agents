/* ============================================================
 *  星月智能 · 版本管理器 — 界面逻辑（无框架 · 多分页）
 * ============================================================ */

'use strict';

const TOKEN = document.querySelector('meta[name="lunar-token"]').content;
const RUNTIME_HOMEPAGE = 'https://www.modelscope.cn/models/TayunStarry/Priori-Routing-1-0.8b-tool';

const state = {
  bootstrap: null,
  appearance: null,
  page: 'home',
  update: { data: null, loading: false, error: '', selected: '' },
  build: {
    meta: null, loading: false, preset: 'install', items: [],
    mode: 'full', version: '',
    preview: null, previewTimer: null, result: null, diff: null,
    tree: {}, expanded: {}, error: '', loadingTree: {}
  },
  models: { data: null, loading: false, query: '', pageIndex: 0, pollTimer: null },
  licenses: { files: null, loading: false, error: '', active: '', docs: {}, loadingDoc: '' },
  settings: { data: null, loading: false, saving: false, verifying: false, verify: '' },
  job: null,
  jobTimer: null,
  jobHandled: '',
  confirmOpen: null,
  treeDialogOpen: false
};

const icons = {
  home: 'i-home', cloud: 'i-cloud', package: 'i-package', cube: 'i-cube', gear: 'i-gear',
  refresh: 'i-refresh', check: 'i-check', alert: 'i-alert', info: 'i-info', folder: 'i-folder',
  chevron: 'i-chevron', chevronLeft: 'i-chevron-left', chevronRight: 'i-chevron-right', close: 'i-close',
  image: 'i-image', download: 'i-download', upload: 'i-upload', moon: 'i-moon', sun: 'i-sun',
  monitor: 'i-monitor', external: 'i-external', play: 'i-play', search: 'i-search', spark: 'i-spark',
  back: 'i-arrow-left', arrowRight: 'i-arrow-right', trash: 'i-trash', cpu: 'i-cpu', layers: 'i-layers',
  wave: 'i-wave', music: 'i-music', sliders: 'i-sliders', video: 'i-video',
  scroll: 'i-scroll', copy: 'i-copy'
};

function icon(name, cls = 'ico') {
  return `<svg class="${cls}"><use href="#${icons[name] || name}"></use></svg>`;
}

function esc(value) {
  return String(value == null ? '' : value).replace(/[&<>"']/g, (c) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
  }[c]));
}

function fmtBytes(n) {
  n = Number(n) || 0;
  if (n < 1024) return n + ' B';
  const units = ['KB', 'MB', 'GB', 'TB'];
  let v = n / 1024;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  return (v >= 100 ? v.toFixed(0) : v >= 10 ? v.toFixed(1) : v.toFixed(2)) + ' ' + units[i];
}

function fmtDate(iso) {
  if (!iso) return '—';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return iso;
  const pad = (x) => String(x).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function toast(message, type = '') {
  const layer = document.getElementById('toastLayer');
  const node = document.createElement('div');
  node.className = 'toast' + (type ? ' ' + type : '');
  node.innerHTML = `${icon(type === 'error' ? 'alert' : 'check')}<span>${esc(message)}</span>`;
  layer.appendChild(node);
  setTimeout(() => {
    node.style.opacity = '0';
    node.style.transform = 'translateY(-6px)';
    node.style.transition = 'opacity .18s, transform .18s';
    setTimeout(() => node.remove(), 200);
  }, 3400);
}

async function api(path, options = {}) {
  const opts = { method: options.method || 'GET', headers: { 'X-Lunar-Token': TOKEN } };
  if (options.body !== undefined) {
    opts.headers['Content-Type'] = 'application/json';
    opts.body = JSON.stringify(options.body);
  }
  if (options.form) {
    opts.body = options.form;
    delete opts.headers['Content-Type'];
  }
  const res = await fetch(path, opts);
  let data = null;
  try { data = await res.json(); } catch (_) { /* empty */ }
  if (!res.ok) {
    throw new Error((data && data.error) || `请求失败（${res.status}）`);
  }
  return data;
}

function effectiveTheme(theme) {
  if (theme === 'system') {
    return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  }
  return theme;
}

function applyAppearance(a) {
  state.appearance = a;
  if (state.bootstrap) state.bootstrap.appearance = a;
  const mode = effectiveTheme(a.theme);
  document.documentElement.dataset.theme = mode;
  const bg = document.getElementById('bgLayer');
  if (a.backgroundUrl) {
    document.body.classList.remove('no-bg');
    bg.style.backgroundImage = `url("${a.backgroundUrl}")`;
    bg.style.opacity = mode === 'dark' ? '0.96' : '0.9';
  } else {
    document.body.classList.add('no-bg');
    bg.style.backgroundImage = 'none';
  }
  const quick = document.getElementById('quickTheme');
  if (quick) {
    quick.innerHTML = icon(mode === 'dark' ? 'sun' : 'moon');
    quick.title = mode === 'dark' ? '切换到浅色主题' : '切换到深色主题';
  }
}

function refreshSettings() {
  if (state.page !== 'settings') return;
  const view = document.getElementById('view');
  if (view) renderSettings(view);
}

async function saveAppearance(patch) {
  try {
    const next = await api('/api/appearance', { method: 'POST', body: patch });
    applyAppearance(next);
    refreshSettings();
    return next;
  } catch (err) {
    toast(err.message, 'error');
    throw err;
  }
}

async function boot() {
  const view = document.getElementById('view');
  view.innerHTML = `<div class="empty">${icon('spark')}<b>正在准备版本管理器…</b><p>第一次启动会在程序目录生成配置与工作区。</p></div>`;
  try {
    state.bootstrap = await api('/api/bootstrap');
  } catch (err) {
    view.innerHTML = `<div class="empty">${icon('alert')}<b>界面加载失败</b><p>${esc(err.message)}</p><button class="btn primary" data-act="reload">重新加载</button></div>`;
    return;
  }
  applyAppearance(state.bootstrap.appearance);
  state.build.version = state.build.version || '';
  setupNavigation();
  const initial = (location.hash.replace(/^#\/?/, '') || 'home').split('?')[0];
  state.page = ['home', 'updates', 'build', 'models', 'licenses', 'settings'].includes(initial) ? initial : 'home';
  renderPage();
  if (state.bootstrap.job) setJob(state.bootstrap.job);
  window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => {
    if (state.appearance && state.appearance.theme === 'system') applyAppearance(state.appearance);
  });
}

function setupNavigation() {
  document.querySelectorAll('.nav-item').forEach((btn) => {
    btn.addEventListener('click', () => navigate(btn.dataset.page));
  });
  window.addEventListener('hashchange', () => {
    const next = (location.hash.replace(/^#\/?/, '') || 'home').split('?')[0];
    if (['home', 'updates', 'build', 'models', 'licenses', 'settings'].includes(next) && next !== state.page) {
      state.page = next;
      renderPage();
    }
  });
}

function navigate(page) {
  if (state.page === page) return;
  state.page = page;
  location.hash = '#/' + page;
  renderPage();
}

function renderPage() {
  if (!state.bootstrap) return;
  document.querySelectorAll('.nav-item').forEach((btn) => {
    btn.classList.toggle('active', btn.dataset.page === state.page);
  });
  const view = document.getElementById('view');
  if (!view) return;
  if (state.page === 'home') renderHome(view);
  else if (state.page === 'updates') renderUpdates(view);
  else if (state.page === 'build') renderBuild(view);
  else if (state.page === 'models') renderModels(view);
  else if (state.page === 'licenses') renderLicenses(view);
  else if (state.page === 'settings') renderSettings(view);
}

/* ---------------- 首页 ---------------- */

function renderHome(view) {
  const app = state.bootstrap.app;
  const onboarding = state.appearance && !state.appearance.onboardingDone;
  view.innerHTML = `
    <div class="page home-page">
      <section class="panel panel-strong home-hero">
        <div class="hero-copy">
          <span class="hero-eyebrow"><span class="dot"></span>星月智能 · 版本管理器</span>
          <h1 class="hero-title">让每一次更新，<br><span>都从容优雅</span></h1>
          <div class="hero-version">
            <div class="version-pill"><span>当前版本</span><b>${esc(app.display)}</b></div>
          </div>
          <p class="hero-note">主程序与版本管理器独立运行，可随时检查更新、安装模型或生成安装包。</p>
          <div class="hero-actions">
            <button class="btn primary" data-act="goto" data-page="updates">${icon('cloud')}查看更新${icon('arrowRight')}</button>
            <button class="btn" data-act="goto" data-page="models">${icon('cube')}模型库</button>
            <button class="btn" data-act="goto" data-page="build">${icon('package')}打包发布</button>
          </div>
        </div>
        <div class="hero-foot">${icon('spark')}<span>月泉之树 · 星夜随行</span></div>
      </section>

      <div class="home-side">
        <section class="panel status-panel">
          <span class="panel-kicker">运行状态</span>
          <h2>桌面工具箱已就绪</h2>
          <ul class="status-list">
            <li><span class="dot ok"></span><div><b>主程序</b><em>独立运行，更新不会关闭或拉起主程序，重启后生效</em></div></li>
            <li><span class="dot ok"></span><div><b>完整性校验</b><em>所有下载逐卷校验，安装失败自动回滚</em></div></li>
            <li><span class="dot ok"></span><div><b>运行库与模型</b><em>由 ModelScope 统一分发，按需下载到正确位置</em></div></li>
            <li><span class="dot ok"></span><div><b>仓库自动清理</b><em>发布前移除旧版本与不兼容更新序列，容量不超限</em></div></li>
          </ul>
          ${onboarding ? `<div class="tip-line">${icon('spark')}<span>三步开始：检查更新 → 下载安装 → 重启对应程序后生效</span><button data-act="dismiss-onboarding">知道了</button></div>` : ''}
        </section>
        <section class="panel quick-panel">
          <button class="quick-item" data-act="goto" data-page="updates"><span class="quick-ico">${icon('cloud')}</span><span class="quick-text"><b>版本更新</b><em>获取官方安装包，自动校验并安全回滚</em></span>${icon('arrowRight', 'ico quick-arrow')}</button>
          <button class="quick-item" data-act="goto" data-page="build"><span class="quick-ico">${icon('package')}</span><span class="quick-text"><b>打包发布</b><em>生成安装包、备份包与自定义包</em></span>${icon('arrowRight', 'ico quick-arrow')}</button>
          <button class="quick-item" data-act="goto" data-page="models"><span class="quick-ico">${icon('cube')}</span><span class="quick-text"><b>模型库</b><em>管理全部模型与推理引擎组件</em></span>${icon('arrowRight', 'ico quick-arrow')}</button>
        </section>
      </div>
    </div>`;
}

/* ---------------- 版本更新 ---------------- */

function kindLabel(kind) {
  const map = { install: '安装包', backup: '备份包', custom: '自定义' };
  return map[kind] || kind;
}

function kindIcon(kind) {
  return ({ install: 'download', update: 'refresh', diff: 'layers', patch: 'spark', full: 'package', custom: 'sliders' })[kind] || 'package';
}

function releaseGroups(rows) {
  const map = new Map();
  rows.forEach((p) => {
    if (!map.has(p.version)) map.set(p.version, { version: p.version, packages: [], publishedAt: p.publishedAt || '', relation: p.relation || '' });
    const g = map.get(p.version);
    g.packages.push(p);
    if (!g.publishedAt && p.publishedAt) g.publishedAt = p.publishedAt;
  });
  return [...map.values()];
}

function renderUpdates(view) {
  if (!state.update.data && !state.update.loading) checkUpdates(false);
  const data = state.update.data;
  const loading = state.update.loading;
  const rows = data && Array.isArray(data.packages) ? data.packages : [];
  const groups = releaseGroups(rows);
  if (groups.length && !groups.some((g) => g.version === state.update.selected)) {
    state.update.selected = groups[0].version;
  }
  const active = groups.find((g) => g.version === state.update.selected) || null;
  const newer = rows.filter((p) => p.relation === 'newer').length;

  let rail = `<div class="release-rail-label">版本列表</div>`;
  if (loading && !data) {
    rail += `<div class="history-empty">正在读取…</div>`;
  } else if (!groups.length) {
    rail += `<div class="history-empty">暂无版本</div>`;
  } else {
    rail += groups.slice(0, 6).map((g) => `
      <button class="release-item ${active && g.version === active.version ? 'active' : ''}" data-act="release-select" data-version="${esc(g.version)}">
        <span class="dot ${g.relation === 'newer' ? 'ok' : g.relation === 'older' ? 'warn' : ''}"></span>
        <div><b>${esc(g.version)}</b><em>${g.packages.length} 个包 · ${esc(fmtDate(g.publishedAt))}</em></div>
      </button>`).join('');
  }

  let body = '';
  if (!data && loading) {
    body = `<div class="empty">${icon('refresh')}<b>正在读取仓库</b><p>第一次检查需要一点时间。</p></div>`;
  } else if (data && data.problem && !rows.length) {
    body = `<div class="empty">${icon('alert')}<b>暂时无法获取更新</b><p>${esc(data.problem)}</p><button class="btn primary sm" data-act="check-updates">重新检查</button></div>`;
  } else if (!active) {
    body = `<div class="empty">${icon('cloud')}<b>当前通道没有可用更新</b><p>可以切换更新通道，或稍后再试。</p></div>`;
  } else {
    body = `
      <div class="release-head">
        <b>${esc(active.version)}</b>
        ${active.packages[0] ? `<span class="chip ${active.packages[0].relation === 'newer' ? 'ok' : active.packages[0].relation === 'older' ? 'warn' : ''}">${esc(active.packages[0].relationLabel || '')}</span>` : ''}
        <span class="release-meta">${esc(fmtDate(active.publishedAt))}${data ? ' · 当前版本 ' + esc(data.current) : ''}</span>
      </div>
      ${data && data.problem ? `<div class="policy-note warn">${icon('alert')}<span>${esc(data.problem)}</span></div>` : ''}
      <div class="pkg-list">${renderPackageRows(active.packages, data)}</div>`;
  }

  view.innerHTML = `
    <div class="page updates-page">
      <section class="panel updates-shell">
        <div class="updates-head">
          <div>
            <span class="panel-kicker">官方仓库</span>
            <h2>版本更新</h2>
          </div>
          <div class="updates-tools">
            ${data ? `<span class="chip">${rows.length} 个可用包${newer ? ' · ' + newer + ' 个可更新' : ''}</span>` : ''}
            <button class="btn primary sm" data-act="check-updates" ${loading ? 'disabled' : ''}>${icon('refresh')}${loading ? '正在检查…' : '检查更新'}</button>
          </div>
        </div>
        <div class="release-rail">${rail}</div>
        <div class="release-body">${body}</div>
        <div class="updates-foot">${icon('info')}<span>下载完成后逐卷校验，安装失败自动回滚；安装包需与当前环境匹配。</span></div>
      </section>
    </div>`;
}

function renderPackageRows(rows, data) {
  const current = data ? data.current : '';
  return rows.map((p) => {
    const requires = p.requiresAppVersion && current && p.requiresAppVersion !== current;
    const actionLabel = p.relation === 'older' ? '降级' : p.relation === 'same' ? '重装' : '安装';
    const noteParts = [];
    if (p.requiresAppVersion) noteParts.push(`基准 ${p.requiresAppVersion}`);
    if (p.downloaded) noteParts.push('已下载');
    if (requires) noteParts.push(`需先安装 ${p.requiresAppVersion}`);
    return `
      <div class="pkg-row">
        <div class="pkg-ico">${icon(kindIcon(p.kind))}</div>
        <div class="pkg-info">
          <b>${esc(kindLabel(p.kind))} ${esc(p.version)}
            ${p.downloaded ? '<span class="chip accent">已下载</span>' : ''}
            ${p.localOnly ? '<span class="chip">仅本地</span>' : ''}
            ${requires ? `<span class="chip warn">需先安装 ${esc(p.requiresAppVersion)}</span>` : ''}
          </b>
          <span>${p.files} 个文件 · ${fmtBytes(p.bytes)} · ${p.volumes} 个分卷${p.publishedAt ? ' · ' + esc(fmtDate(p.publishedAt)) : ''}</span>
        </div>
        <div class="pkg-actions">
          <button class="btn ghost sm" data-act="download-pkg" data-version="${esc(p.version)}" data-kind="${esc(p.kind)}" ${requires ? 'disabled' : ''}>仅下载</button>
          <button class="btn primary sm" data-act="install-pkg" data-version="${esc(p.version)}" data-kind="${esc(p.kind)}" data-label="${esc(actionLabel)}" ${requires ? 'disabled' : ''}>${actionLabel}</button>
        </div>
      </div>`;
  }).join('');
}

async function checkUpdates(manual) {
  if (state.update.loading) return;
  state.update.loading = true;
  state.update.error = '';
  if (state.page === 'updates') renderPage();
  try {
    const data = await api('/api/update/check', { method: 'POST', body: { refresh: true } });
    state.update.data = data;
    const rows = Array.isArray(data.packages) ? data.packages : [];
    const groups = releaseGroups(rows);
    if (!groups.some((g) => g.version === state.update.selected)) state.update.selected = groups.length ? groups[0].version : '';
    const newer = rows.filter((p) => p.relation === 'newer').length;
    const badge = document.getElementById('updateBadge');
    if (badge) {
      badge.hidden = newer === 0;
      badge.textContent = newer > 9 ? '9+' : String(newer);
    }
    if (manual) toast(newer ? `发现 ${newer} 个可更新版本` : '当前已是最新版本');
  } catch (err) {
    state.update.error = err.message;
    if (manual) toast(err.message, 'error');
  } finally {
    state.update.loading = false;
    if (state.page === 'updates') renderPage();
  }
}

async function installPackage(version, kind, downloadOnly, label) {
  if (state.job && state.job.state === 'running') {
    toast('已有任务正在进行，请等待完成', 'error');
    return;
  }
  if (!downloadOnly) {
    const ok = await confirmDialog({
      title: `${label} ${version}`,
      body: `将下载并安装「${kindLabel(kind)} ${version}」，安装过程中不会关闭主程序；重启对应程序后生效。下载完成后会逐卷校验，失败自动回滚。`,
      okText: label
    });
    if (!ok) return;
  }
  try {
    const res = await api('/api/update/install', { method: 'POST', body: { version, kind, downloadOnly: !!downloadOnly } });
    setJob(res.job);
    toast(downloadOnly ? '已开始下载' : '已开始安装');
  } catch (err) {
    toast(err.message, 'error');
  }
}

/* ---------------- 打包发布 ---------------- */

function currentPreset() {
  const meta = state.build.meta;
  if (!meta) return null;
  return meta.presets.find((p) => p.id === state.build.preset) || meta.presets[0] || null;
}

function publishPolicyInfo(preset) {
  const policy = preset && preset.publish ? preset.publish : 'local';
  if (policy === 'gitee') return { policy, text: '可发布到 Gitee', cls: 'gitee', note: '发布前会自动清理旧版本，确保仓库占用不超过容量上限。' };
  if (policy === 'conditional') return { policy, text: '按内容判定', cls: '', note: '只有全部内容属于可执行层（不含引擎与扩展）且体积不超过阈值时才可发布到 Gitee。' };
  return { policy: 'local', text: '仅本地交付', cls: 'local', note: '备份包包含引擎、CUDA 与扩展，只在本地保存，用于离线完整交付与本地备份，不占用 Gitee 仓库容量。' };
}

function presetShort(p) {
  return ({
    install: '首次安装 · 可修复',
    backup: '全部组件 · 本地备份',
    custom: '自由勾选 · 灵活组合'
  })[p.id] || '';
}

function renderBuild(view) {
  const b = state.build;
  if (!Array.isArray(b.items)) b.items = [];
  if (!b.meta && !b.loading) loadBuildMeta();
  if (!b.meta) {
    view.innerHTML = `<div class="page build-page"><section class="panel build-shell"><div class="empty" style="grid-column:1/-1">${icon('refresh')}<b>正在读取打包配置…</b></div></section></div>`;
    return;
  }
  if (!b.version) b.version = b.meta.suggestedVersion;
  const preset = currentPreset();
  if (!preset) {
    view.innerHTML = `<div class="page build-page"><section class="panel build-shell"><div class="empty" style="grid-column:1/-1">${icon('alert')}<b>没有可用的打包预设</b></div></section></div>`;
    return;
  }
  if (b.preset !== preset.id) b.preset = preset.id;
  b.mode = 'full';
  const pol = publishPolicyInfo(preset);

  view.innerHTML = `
    <div class="page build-page">
      <section class="panel build-shell">
        <div class="build-left">
          <span class="panel-kicker">包类型</span>
          <div class="type-list">
            ${b.meta.presets.map((p) => {
              const pi = publishPolicyInfo(p);
              return `
                <button class="type-btn ${b.preset === p.id ? 'active' : ''}" data-act="preset" data-preset="${esc(p.id)}">
                  <span class="type-ico">${icon(presetIcon(p.id))}</span>
                  <div class="type-body">
                    <div class="type-head">
                      <b>${esc(p.label)}</b>
                      <span class="type-tag ${pi.cls}">${pi.cls === 'gitee' ? '可发布' : pi.cls === 'local' ? '仅本地' : '按需'}</span>
                    </div>
                    <em>${esc(presetShort(p))}</em>
                  </div>
                </button>`;
            }).join('')}
          </div>
        </div>

        <div class="build-mid">
          <div class="mid-head">
            <h2>${esc(preset.label)}<span class="chip ${pol.cls === 'local' ? 'warn' : pol.cls === 'gitee' ? 'ok' : 'accent'}">${esc(pol.text)}</span></h2>
            <p>${esc(preset.description || '')}</p>
          </div>
          <div class="recipe-block">
            <div class="block-head">
              <span>打包内容 · ${b.items.length} 项</span>
              <button class="btn ghost sm" data-act="open-tree">${icon('sliders')}调整内容</button>
            </div>
            <div class="recipe-list" id="recipeList">${renderRecipeItems()}</div>
          </div>
          <div class="preview-strip" id="previewBox">${renderPreviewSummary()}</div>
          <div class="history-block">
            <div class="block-head"><span>最近构建</span></div>
            <div class="history-list" id="buildHistory">${renderBuildHistory()}</div>
          </div>
        </div>

        <div class="build-right">
          <div class="field">
            <label>版本号</label>
            <input class="input" id="versionInput" value="${esc(b.version)}" placeholder="${esc(b.meta.suggestedVersion)}" data-act="version-input">
          </div>
          <div class="policy-note ${pol.policy === 'local' ? 'warn' : ''}">${icon(pol.policy === 'local' ? 'alert' : 'info')}<span>${esc(pol.note)}</span></div>
          ${b.error ? `<div class="policy-note warn">${icon('alert')}<span>${esc(b.error)}</span></div>` : ''}
          <button class="btn primary big" data-act="generate" ${canGenerate() ? '' : 'disabled'}>${icon('package')}生成${esc(preset.label)}</button>
          <div class="result-zone" id="resultZone">${renderBuildResult()}</div>
        </div>
      </section>
    </div>`;
}

function presetIcon(id) {
  return ({ install: 'download', backup: 'package', custom: 'sliders' })[id] || 'package';
}

function canGenerate() {
  const b = state.build;
  if (state.job && state.job.state === 'running') return false;
  if (!b.items.length) return false;
  return true;
}

function itemCoveredBy(items, path) {
  return items.find((i) => i.kind === 'dir' && path !== i.path && path.startsWith(i.path + '/'));
}

function itemExact(items, path, kind) {
  return items.find((i) => i.path === path && i.kind === kind);
}

function renderTree() {
  const b = state.build;
  if (!b.tree['.']) return `<div class="tree-loading">正在读取目录…</div>`;
  return renderTreeLevel('.', 0);
}

function renderTreeLevel(path, depth) {
  const b = state.build;
  const node = b.tree[path];
  if (!node) {
    if (!b.loadingTree[path]) loadTree(path);
    return `<div class="tree-loading">读取中…</div>`;
  }
  const entries = Array.isArray(node.entries) ? node.entries : [];
  if (node.error) {
    return `<div class="tree-loading">无法读取：${esc(node.error)}</div>`;
  }
  if (!entries.length) {
    return `<div class="tree-loading">空目录</div>`;
  }
  return entries.map((e) => {
    const exact = itemExact(b.items, e.path, e.kind);
    const covered = itemCoveredBy(b.items, e.path);
    const checked = !!(exact || covered);
    const open = !!b.expanded[e.path];
    const groupLabel = (b.meta.groups.find((g) => g.id === e.group) || {}).label || '';
    return `
      <div class="tree-node ${covered ? 'covered' : ''}">
        ${e.kind === 'dir'
          ? `<button class="tree-ico ${open ? 'open' : ''}" data-act="tree-toggle" data-path="${esc(e.path)}" title="展开">${icon('chevron')}</button>`
          : `<span class="tree-ico"></span>`}
        <input type="checkbox" class="tree-check" data-act="tree-check" data-path="${esc(e.path)}" data-kind="${e.kind}" data-group="${esc(e.group)}" ${checked ? 'checked' : ''} ${covered && !exact ? 'disabled' : ''}>
        <span class="tree-name">${esc(e.name)}</span>
        <span class="tree-meta">${e.kind === 'file' ? fmtBytes(e.size) : esc(groupLabel)}</span>
      </div>
      ${e.kind === 'dir' && open ? `<div class="tree-children">${renderTreeLevel(e.path, depth + 1)}</div>` : ''}`;
  }).join('');
}

function refreshTreeBox() {
  const box = document.getElementById('treeBox');
  if (box) box.innerHTML = renderTree();
  const count = document.getElementById('treeDialogCount');
  if (count) count.textContent = `已选 ${state.build.items.length} 项`;
}

async function loadTree(path) {
  if (state.build.loadingTree[path]) return;
  state.build.loadingTree[path] = true;
  try {
    const data = await api('/api/tree?path=' + encodeURIComponent(path));
    state.build.tree[path] = { entries: Array.isArray(data.entries) ? data.entries : [], parent: data.parent };
  } catch (err) {
    state.build.tree[path] = { entries: [], error: err.message };
  } finally {
    state.build.loadingTree[path] = false;
    refreshTreeBox();
  }
}

function ensureTreeLoaded(path) {
  if (!state.build.tree[path]) return loadTree(path);
  return Promise.resolve();
}

function renderRecipeItems() {
  const b = state.build;
  if (!b.items.length) {
    return `<div class="recipe-empty">还没有选择内容，点击右上角「调整内容」勾选文件或文件夹。</div>`;
  }
  const shown = b.items.slice(0, 8);
  return shown.map((it, idx) => `
    <div class="recipe-item" title="${esc(it.path)}">
      ${icon(it.kind === 'dir' ? 'folder' : 'package')}
      <span class="recipe-path">${esc(it.path)}</span>
      <select data-act="item-group" data-index="${idx}">
        ${b.meta.groups.map((g) => `<option value="${esc(g.id)}" ${g.id === it.group ? 'selected' : ''}>${esc(g.label)}</option>`).join('')}
      </select>
      <button class="rm" data-act="remove-item" data-index="${idx}" title="移除">${icon('close')}</button>
    </div>`).join('') + (b.items.length > 8 ? `<div class="recipe-more">另有 ${b.items.length - 8} 项，点击「调整内容」查看全部</div>` : '');
}

function renderPreviewSummary() {
  const p = state.build.preview;
  const warn = [];
  if (state.build.error) warn.push(state.build.error);
  if (p && Array.isArray(p.warnings)) warn.push(...p.warnings);
  if (!p) {
    return `<span>文件 <b>—</b></span><span class="sep"></span><span>大小 <b>—</b></span><span class="sep"></span><span>分类 <b>—</b></span>`
      + (warn.length ? `<span class="sep"></span><span class="warn-text">${esc(warn.join('；'))}</span>` : '');
  }
  const groups = Array.isArray(p.groups) ? p.groups : [];
  return `<span>文件 <b>${p.files}</b></span><span class="sep"></span><span>大小 <b>${fmtBytes(p.bytes)}</b></span><span class="sep"></span><span>分类 <b>${groups.length}</b></span>`
    + (warn.length ? `<span class="sep"></span><span class="warn-text">${esc(warn.join('；'))}</span>` : '');
}

function schedulePreview() {
  clearTimeout(state.build.previewTimer);
  state.build.previewTimer = setTimeout(refreshPreview, 220);
}

async function refreshPreview() {
  const b = state.build;
  if (!b.items.length) {
    b.preview = null;
    b.error = '';
    updatePreviewBox();
    return;
  }
  try {
    b.preview = await api('/api/build/preview', { method: 'POST', body: { items: b.items } });
    b.error = '';
  } catch (err) {
    b.preview = null;
    b.error = err.message;
  }
  updatePreviewBox();
}

function updatePreviewBox() {
  const box = document.getElementById('previewBox');
  if (box) box.innerHTML = renderPreviewSummary();
  const btn = document.querySelector('[data-act="generate"]');
  if (btn) btn.disabled = !canGenerate();
}

function renderBuildResult() {
  const b = state.build;
  if (!b.result) {
    return `<div class="result-empty">${icon('package')}<span>生成结果会显示在这里<br>可继续发布到仓库</span></div>`;
  }
  const r = b.result;
  const running = state.job && state.job.state === 'running';
  return `
    <div class="result-card">
      <div class="result-head">
        <div class="ok-ico">${icon('check')}</div>
        <div><b>${esc(kindLabel(r.kind))} ${esc(r.version)} 已生成</b><span title="${esc(r.outputDir)}">${esc(fmtDate(r.builtAt))} · ${esc(r.buildId)}</span></div>
      </div>
      <div class="result-stats">
        <div><b>${r.files}</b><span>文件</span></div>
        <div><b>${fmtBytes(r.bytes)}</b><span>大小</span></div>
        <div><b>${r.volumes}</b><span>分卷</span></div>
      </div>
      ${b.diff ? `<div class="result-diff">基准 ${esc(b.diff.baseVersion || '—')} · 新增 ${b.diff.added} / 变更 ${b.diff.changed} · 未变 ${b.diff.unchanged} / 移除 ${b.diff.removed}</div>` : ''}
      ${r.uploadable ? '' : `<div class="result-block-msg">${icon('alert')}<span>${esc(r.uploadBlock || '该产物仅本地保存，不发布到仓库')}</span></div>`}
      <div class="result-actions">
        <button class="btn sm" data-act="reveal" data-target="output">${icon('folder')}打开目录</button>
        <button class="btn primary sm" data-act="publish" data-build="${esc(r.buildId)}" ${r.uploadable && !running ? '' : 'disabled'}>${icon('upload')}发布到仓库</button>
      </div>
    </div>`;
}

function renderBuildHistory() {
  const list = state.build.meta ? state.build.meta.history : [];
  if (!list || !list.length) return `<div class="history-empty">还没有构建记录</div>`;
  return list.slice(0, 3).map((x) => `
    <div class="history-row">
      <b>${esc(x.kindLabel || kindLabel(x.kind))} ${esc(x.version)}</b>
      <span>${x.files} 文件 · ${fmtBytes(x.bytes)} · ${x.storage === 'gitee' ? '已发布' : '仅本地'}</span>
      <time>${esc(fmtDate(x.builtAt))}</time>
    </div>`).join('');
}

function clone(value) {
  return JSON.parse(JSON.stringify(value));
}

async function loadBuildMeta() {
  state.build.loading = true;
  try {
    const meta = await api('/api/build/meta');
    meta.presets = Array.isArray(meta.presets) ? meta.presets : [];
    meta.groups = Array.isArray(meta.groups) ? meta.groups : [];
    meta.bases = Array.isArray(meta.bases) ? meta.bases : [];
    meta.updateBases = Array.isArray(meta.updateBases) ? meta.updateBases : [];
    meta.history = Array.isArray(meta.history) ? meta.history : [];
    meta.presets.forEach((p) => { p.items = Array.isArray(p.items) ? p.items : []; });
    state.build.meta = meta;
    if (!state.build.version) state.build.version = meta.suggestedVersion;
    if (!meta.presets.some((p) => p.id === state.build.preset) && meta.presets.length) state.build.preset = meta.presets[0].id;
    const preset = currentPreset();
    if (preset && !state.build.items.length) state.build.items = clone(preset.items);
    if (!Array.isArray(state.build.items)) state.build.items = [];
    if (state.page === 'build') renderPage();
    if (state.build.items.length) schedulePreview();
  } catch (err) {
    state.build.error = err.message;
    if (state.page === 'build') renderPage();
  } finally {
    state.build.loading = false;
  }
}

function applyPreset(id) {
  const meta = state.build.meta;
  const preset = meta && meta.presets.find((p) => p.id === id);
  if (!preset) return;
  const b = state.build;
  b.preset = id;
  b.mode = preset.mode || 'full';
  b.items = clone(Array.isArray(preset.items) ? preset.items : []);
  b.result = null;
  b.diff = null;
  b.preview = null;
  b.error = '';
  schedulePreview();
  if (state.page === 'build') renderPage();
}

function toggleItem(path, kind, group) {
  const b = state.build;
  const exact = itemExact(b.items, path, kind);
  if (exact) {
    b.items = b.items.filter((i) => !(i.path === path && i.kind === kind));
  } else {
    if (itemCoveredBy(b.items, path)) return;
    b.items = b.items.concat({ path, kind, group: group || 'custom' });
  }
  b.preset = 'custom';
  b.mode = 'full';
  b.preview = null;
  b.result = null;
  b.diff = null;
  schedulePreview();
  refreshTreeBox();
  if (state.page === 'build' && !state.treeDialogOpen) renderPage();
}

function clearItems() {
  const b = state.build;
  b.items = [];
  b.preset = 'custom';
  b.mode = 'full';
  b.preview = null;
  b.result = null;
  b.diff = null;
  b.error = '';
  refreshTreeBox();
  schedulePreview();
  if (state.page === 'build' && !state.treeDialogOpen) renderPage();
}

function removeItem(index) {
  const b = state.build;
  b.items = b.items.filter((_, i) => i !== index);
  b.preset = 'custom';
  b.mode = 'full';
  b.preview = null;
  b.result = null;
  b.diff = null;
  schedulePreview();
  if (state.page === 'build') renderPage();
}

async function openTreeDialog() {
  const b = state.build;
  if (!b.meta) return;
  state.treeDialogOpen = true;
  const root = document.getElementById('modalRoot');
  const card = document.getElementById('modalCard');
  card.classList.add('wide');
  card.innerHTML = `
    <div class="modal-head">
      <h3>调整打包内容</h3>
      <button class="btn ghost icon-only" data-act="close-tree" title="关闭">${icon('close')}</button>
    </div>
    <div class="tree-dialog-body">
      <div class="hint">勾选文件或文件夹；修改后包类型会变为「自定义」。模型与配置不会出现在这里。</div>
      <div class="tree-box qq-scroll" id="treeBox">${renderTree()}</div>
    </div>
    <div class="modal-foot">
      <span class="hint" id="treeDialogCount">已选 ${b.items.length} 项</span>
      <button class="btn ghost" data-act="clear-items">清空</button>
      <button class="btn primary" data-act="close-tree">完成</button>
    </div>`;
  root.hidden = false;
  await ensureTreeLoaded('.');
}

function closeTreeDialog() {
  if (!state.treeDialogOpen) return;
  state.treeDialogOpen = false;
  const root = document.getElementById('modalRoot');
  const card = document.getElementById('modalCard');
  root.hidden = true;
  card.classList.remove('wide');
  card.innerHTML = '';
  if (state.page === 'build') renderPage();
}

async function generateBuild() {
  const b = state.build;
  if (!canGenerate()) return;
  const preset = currentPreset();
  const label = preset ? preset.label : '安装包';
  try {
    const res = await api('/api/build', {
      method: 'POST',
      body: {
        kind: b.preset,
        version: b.version,
        items: b.items
      }
    });
    setJob(res.job);
    toast(`正在生成${label}`);
  } catch (err) {
    toast(err.message, 'error');
  }
}

async function publishBuild(buildId) {
  const r = state.build.result;
  if (!r) return;
  const ok = await confirmDialog({
    title: '发布到仓库',
    body: `将把「${kindLabel(r.kind)} ${r.version}」上传到仓库。发布前会自动清理旧版本与不兼容的更新序列，确保仓库容量不超限；发布过程中请不要关闭窗口。`,
    okText: '开始发布'
  });
  if (!ok) return;
  try {
    const res = await api('/api/publish', { method: 'POST', body: { buildId } });
    setJob(res.job);
    toast('已开始发布');
  } catch (err) {
    toast(err.message, 'error');
  }
}

/* ---------------- 模型库 ---------------- */

const modelKindIcons = {
  default_reasoning: 'cpu', default_lite: 'cpu', default_render: 'image', default_video: 'video', vision: 'spark', default_voice: 'wave',
  default_perform: 'music', default_aligner: 'layers', separate: 'layers', default_tool: 'sliders', runtime: 'layers', external: 'external', other: 'cube'
};

function modelMetaLine(m) {
  return [m.vendor, m.params, m.quant].filter(Boolean).join(' · ') || '本地模型';
}

function modelPageSize() {
  return 3;
}

function renderModels(view) {
  if (!state.models.data && !state.models.loading) loadModels();
  const data = state.models.data;
  const all = data ? data.models : [];
  const total = all.length;
  const ready = all.filter((m) => m.installed).length;
  view.innerHTML = `
    <div class="page models-page">
      <section class="panel models-shell">
        <div class="models-toolbar">
          <div class="models-title">
            <span class="panel-kicker">模型与运行库</span>
            <b><span id="modelReadyCount">${ready}</span> / ${total || '…'} 已就绪</b>
          </div>
          <div class="search-box">${icon('search')}<input class="input" id="modelSearch" placeholder="搜索模型、能力或文件名" value="${esc(state.models.query)}"></div>
        </div>
        <div class="model-grid" id="modelGrid" style="--cols:3">${renderModelPage()}</div>
        <div class="models-pager" id="modelPager">${renderModelPager()}</div>
      </section>
    </div>`;

  const search = document.getElementById('modelSearch');
  if (search) {
    search.addEventListener('input', () => {
      state.models.query = search.value;
      state.models.pageIndex = 0;
      updateModelGrid();
    });
  }
  scheduleModelPoll();
}

function modelHasVerifying(data) {
  if (!data || !Array.isArray(data.models)) return false;
  return data.models.some((m) => m.verifying || (m.files || []).some((f) => f.verifying));
}

function scheduleModelPoll() {
  if (state.models.pollTimer) {
    clearTimeout(state.models.pollTimer);
    state.models.pollTimer = null;
  }
  if (!modelHasVerifying(state.models.data)) return;
  state.models.pollTimer = setTimeout(pollModelsVerification, 1200);
}

async function pollModelsVerification() {
  state.models.pollTimer = null;
  if (state.page !== 'models') return;
  const jobRunning = state.job && state.job.state === 'running';
  if (jobRunning) {
    scheduleModelPoll();
    return;
  }
  try {
    const data = await api('/api/models');
    state.models.data = data;
    state.models.error = '';
    if (state.page === 'models') {
      updateModelGrid();
      const readyEl = document.getElementById('modelReadyCount');
      if (readyEl) readyEl.textContent = String(data.models.filter((m) => m.installed).length);
    }
  } catch (_) {
    // 暂时读取失败时下个周期继续尝试，不打断当前界面。
  }
  if (state.page === 'models') scheduleModelPoll();
}

function filteredModels() {
  const data = state.models.data;
  if (!data) return [];
  const query = state.models.query.trim().toLowerCase();
  let list = data.models;
  if (query) {
    list = list.filter((m) => {
      const files = (m.files || []).map((f) => `${f.name} ${f.target || ''} ${f.role || ''} ${f.source || ''}`).join(' ');
      return `${m.name} ${m.vendor} ${m.params} ${m.quant} ${m.slotLabel} ${m.id} ${m.note || ''} ${files}`.toLowerCase().includes(query);
    });
  }
  return list;
}

function renderModelPage() {
  const list = filteredModels();
  if (state.models.loading && !state.models.data) {
    return `<div class="empty models-empty">${icon('refresh')}<b>正在读取模型库…</b></div>`;
  }
  if (!state.models.data && state.models.error) {
    return `<div class="empty models-empty">${icon('alert')}<b>模型库读取失败</b><p>${esc(state.models.error)}</p></div>`;
  }
  if (!list.length) {
    return `<div class="empty models-empty">${icon('cube')}<b>没有匹配的模型</b><p>换个关键词重新搜索。</p></div>`;
  }
  const size = modelPageSize();
  const pages = Math.max(1, Math.ceil(list.length / size));
  state.models.pageIndex = Math.max(0, Math.min(state.models.pageIndex, pages - 1));
  const start = state.models.pageIndex * size;
  return renderModelCards(list.slice(start, start + size));
}

function renderModelPager() {
  const data = state.models.data;
  const list = filteredModels();
  const size = modelPageSize();
  const pages = Math.max(1, Math.ceil(list.length / size));
  state.models.pageIndex = Math.max(0, Math.min(state.models.pageIndex, pages - 1));
  const idx = state.models.pageIndex;
  return `
    <div class="pager-info">${icon('info')}<span>来源 ${esc(data ? data.source : '读取中…')} · 共 ${list.length} 个模型 · 每页 3 个 · 下载自动按云端哈希校验</span></div>
    <div class="pager-controls">
      <button class="btn sm" data-act="model-page" data-dir="-1" ${idx <= 0 ? 'disabled' : ''} title="上一页">${icon('chevronLeft')}</button>
      <span>${idx + 1} / ${pages}</span>
      <button class="btn sm" data-act="model-page" data-dir="1" ${idx >= pages - 1 ? 'disabled' : ''} title="下一页">${icon('chevronRight')}</button>
    </div>`;
}

function updateModelGrid() {
  const grid = document.getElementById('modelGrid');
  if (grid) {
    grid.style.setProperty('--cols', '3');
    grid.innerHTML = renderModelPage();
  }
  const pager = document.getElementById('modelPager');
  if (pager) pager.innerHTML = renderModelPager();
}

function renderModelCards(list) {
  const running = state.job && state.job.state === 'running';
  return list.map((m) => {
    const job = running && state.job.kind === 'model' && state.job.detail === m.id ? state.job : null;
    const pct = m.bytes ? Math.min(100, Math.round((m.presentBytes / m.bytes) * 100)) : 0;
    const shownPct = job ? (job.percent || 0) : pct;
    const kindI = modelKindIcons[m.slot] || 'cube';
    const status = m.installed
      ? '<span class="chip ok">已就绪</span>'
      : m.external
        ? '<span class="chip">外部只读</span>'
        : m.updatable
          ? '<span class="chip warn">可升级</span>'
          : m.verifying
            ? '<span class="chip">校验中</span>'
            : m.downloadable
              ? `<span class="chip warn">${pct > 0 ? '下载未完成' : '待下载'}</span>`
              : '<span class="chip danger">缺少本地文件</span>';
    const origin = m.slot === 'runtime'
      ? '<span class="chip accent">运行库必需</span>'
      : m.active
        ? '<span class="chip accent">配置使用中</span>'
        : '<span class="chip">可选扩展</span>';
    const files = Array.isArray(m.files) ? m.files : [];
    const filesHtml = files.map((f) => {
      const cls = f.ready ? 'ok' : (f.outdated || f.downloadable) ? 'warn' : f.verifying ? '' : (f.optional ? '' : 'bad');
      const st = f.ready ? '已就绪' : f.outdated ? '可升级' : f.verifying ? '校验中' : f.downloadable ? '待下载' : (f.optional ? '可选' : '缺失');
      const hashMeta = f.localSha256 && f.cloudSha256
        ? (f.ready ? `哈希一致 ${f.localSha256.slice(0, 12)}…` : `本地 ${f.localSha256.slice(0, 10)}… / 云端 ${f.cloudSha256.slice(0, 10)}…`)
        : '';
      const meta = [f.role || '模型文件', st, f.external ? '外部路径' : '', f.localOnly && !f.downloadable ? '本地提供' : '', hashMeta, f.source || '', f.target || ''].filter(Boolean).join(' · ');
      return `<li title="${esc(meta)}">
        <span class="dot ${cls}"></span>
        <b>${esc(f.name)}</b>
        <em>${f.size ? fmtBytes(f.size) : ''}</em>
      </li>`;
    }).join('');

    let action = '';
    if (m.installed) {
      action = `<button class="btn ghost sm" data-act="model-reveal" data-id="${esc(m.id)}">${icon('folder')}打开位置</button>`;
    } else if (m.downloadable) {
      const label = m.verifying ? '下载' : m.updatable ? '升级' : (pct > 0 ? '继续下载' : '下载');
      const iconName = m.updatable ? 'refresh' : 'download';
      action = `<button class="btn primary sm" data-act="model-download" data-id="${esc(m.id)}" ${job || running ? 'disabled' : ''}>${icon(iconName)}${label}</button>`;
    } else {
      action = `<button class="btn ghost sm" data-act="model-reveal" data-id="${esc(m.id)}">${icon('folder')}打开位置</button>`;
    }
    let footHint = '';
    if (m.updatable) {
      footHint = '本地文件与云端哈希不同，可升级到最新版本';
    } else if (m.verifying && !m.installed) {
      footHint = '正在比对本地与云端哈希…';
    } else if (!m.installed && !m.downloadable) {
      footHint = m.external ? '外部只读，请按配置路径放置文件' : '暂无在线来源，请放置本地文件';
    }
    const showBar = job || (!m.installed && pct > 0 && !m.updatable);
    const line = job ? (job.message || '下载中…') : (footHint || (pct > 0 && !m.installed ? `已完成 ${pct}% · 可继续下载` : ''));

    return `
      <article class="model-card slot-${esc(m.slot)} ${m.slot === 'runtime' ? 'engine-card' : ''} ${m.installed ? 'ready' : ''}" data-model-id="${esc(m.id)}" data-slot="${esc(m.slot)}">
        <div class="model-card-inner">
          <div class="model-head">
          <div class="model-kind-ico">${icon(kindI)}</div>
          <div class="model-head-main">
            <b title="${esc(m.name)}">${esc(m.name)}</b>
            <span>${esc(modelMetaLine(m))}</span>
          </div>
          <div class="model-status">${status}</div>
        </div>
        <div class="model-meta">
          <span class="chip accent">${esc(m.slotLabel)}</span>
          ${origin}
          <span class="chip">${fmtBytes(m.bytes)}</span>
          <span class="chip">${files.length} 个文件</span>
          ${m.license ? `<span class="chip">${esc(m.license)}</span>` : ''}
        </div>
        <p class="model-note" title="${esc(m.note || '')}">${esc(m.note || '')}</p>
        <div class="model-files">
          <div class="model-files-head"><span>全部文件</span><em>${files.length} 个</em></div>
          <ul>${filesHtml}</ul>
        </div>
        ${showBar ? `<div class="model-progress"><span style="width:${Math.max(0, Math.min(100, shownPct))}%"></span></div>` : ''}
        <div class="model-foot">
          <span class="job-line" title="${esc(line)}">${esc(line)}</span>
          ${action}
        </div>
        </div>
      </article>`;
  }).join('');
}

async function loadModels() {
  state.models.loading = true;
  if (state.page === 'models') renderPage();
  try {
    state.models.data = await api('/api/models');
    state.models.error = '';
  } catch (err) {
    state.models.error = err.message;
    toast(err.message, 'error');
  } finally {
    state.models.loading = false;
    if (state.page === 'models') renderPage();
    else scheduleModelPoll();
  }
}

async function downloadModel(id) {
  if (state.job && state.job.state === 'running') {
    toast('已有任务正在进行，请等待完成', 'error');
    return;
  }
  try {
    const res = await api('/api/models/download', { method: 'POST', body: { id } });
    setJob(res.job);
    toast('已开始下载模型');
    if (state.page === 'models') renderPage();
  } catch (err) {
    toast(err.message, 'error');
  }
}

let modelResizeTimer = null;
window.addEventListener('resize', () => {
  if (state.page !== 'models') return;
  clearTimeout(modelResizeTimer);
  modelResizeTimer = setTimeout(() => {
    if (state.page === 'models') updateModelGrid();
  }, 140);
});

/* ---------------- 开源许可 ---------------- */

const LICENSE_GROUPS = [
  ['project', '项目许可'],
  ['provenance', '归属登记'],
  ['third_party', '第三方许可证']
];

function renderLicenses(view) {
  const l = state.licenses;
  if (!l.files && !l.loading && !l.error) loadLicenses();
  if (!l.files) {
    view.innerHTML = `
      <div class="page licenses-page">
        <section class="panel licenses-shell">
          <div class="licenses-head">
            <div>
              <span class="panel-kicker">开源合规</span>
              <h2>开源许可</h2>
            </div>
          </div>
          <div class="license-rail"></div>
          <div class="license-body">
            <div class="empty">
              ${icon(l.error ? 'alert' : 'refresh')}
              <b>${l.error ? '读取许可证失败' : '正在读取内嵌许可证…'}</b>
              <p>${esc(l.error || '许可证全文随版本管理器内嵌提供。')}</p>
              ${l.error ? `<button class="btn primary sm" data-act="licenses-reload">重新加载</button>` : ''}
            </div>
          </div>
        </section>
      </div>`;
    return;
  }
  if (!l.files.length) {
    view.innerHTML = `
      <div class="page licenses-page">
        <section class="panel licenses-shell">
          <div class="licenses-head">
            <div>
              <span class="panel-kicker">开源合规</span>
              <h2>开源许可</h2>
            </div>
          </div>
          <div class="license-rail"></div>
          <div class="license-body"><div class="empty">${icon('scroll')}<b>没有可查看的许可证文件</b></div></div>
        </section>
      </div>`;
    return;
  }
  if (!l.files.some((it) => it.name === l.active)) l.active = l.files[0].name;

  const rail = LICENSE_GROUPS.map(([group, label]) => {
    const items = l.files.filter((it) => it.group === group);
    if (!items.length) return '';
    return `<div class="release-rail-label">${esc(label)}</div>` + items.map((it) => {
      const title = it.title || it.name;
      const sub = `${it.title ? it.name + ' · ' : ''}${fmtBytes(it.size)}`;
      return `
        <button class="license-item ${l.active === it.name ? 'active' : ''}" data-act="license-select" data-name="${esc(it.name)}" title="${esc(it.name)}">
          ${icon('scroll')}
          <div><b>${esc(title)}</b><em>${esc(sub)}</em></div>
        </button>`;
    }).join('');
  }).join('');

  const activeItem = l.files.find((it) => it.name === l.active) || l.files[0];
  const doc = l.docs[activeItem.name];
  let body = '';
  if (!doc) {
    if (l.loadingDoc !== activeItem.name) loadLicenseDoc(activeItem.name);
    body = `<div class="empty">${icon('refresh')}<b>正在读取 ${esc(activeItem.name)}…</b></div>`;
  } else if (doc.error) {
    body = `<div class="empty">${icon('alert')}<b>读取许可证失败</b><p>${esc(doc.error)}</p><button class="btn primary sm" data-act="license-retry" data-name="${esc(activeItem.name)}">重试</button></div>`;
  } else {
    const docHTML = doc.markdown
      ? `<article class="license-doc">${renderLicenseMarkdown(doc.content)}</article>`
      : `<article class="license-doc"><pre class="license-plain">${esc(doc.content)}</pre></article>`;
    body = `
      <div class="license-doc-head">
        <div>
          <b>${esc(doc.title || doc.name)}</b>
          <span>${esc(doc.name)} · ${fmtBytes(doc.size)} · ${doc.markdown ? 'Markdown 渲染' : '纯文本'}</span>
        </div>
        <div class="license-doc-actions">
          <button class="btn ghost sm" data-act="license-copy" data-name="${esc(doc.name)}">${icon('copy')}复制全文</button>
          <a class="btn sm" href="/licenses/${encodeURIComponent(doc.name)}" target="_blank" rel="noopener">${icon('external')}查看原文</a>
        </div>
      </div>
      ${docHTML}`;
  }

  view.innerHTML = `
    <div class="page licenses-page">
      <section class="panel licenses-shell">
        <div class="licenses-head">
          <div>
            <span class="panel-kicker">开源合规</span>
            <h2>开源许可</h2>
          </div>
          <div class="licenses-tools">
            <span class="chip">${l.files.length} 份文件</span>
            <button class="btn sm" data-act="licenses-reload" ${l.loading ? 'disabled' : ''}>${icon('refresh')}${l.loading ? '刷新中…' : '刷新'}</button>
          </div>
        </div>
        <div class="license-rail">${rail}</div>
        <div class="license-body">${body}</div>
        <div class="licenses-foot">${icon('info')}<span>许可证全文内嵌于版本管理器，点击左侧文件可渲染查看；「查看原文」可打开未渲染的原始文本。</span></div>
      </section>
    </div>`;
}

async function loadLicenses() {
  const l = state.licenses;
  if (l.loading) return;
  l.loading = true;
  l.error = '';
  if (state.page === 'licenses') renderPage();
  try {
    const data = await api('/api/licenses');
    l.files = Array.isArray(data.files) ? data.files : [];
    if (!l.files.some((it) => it.name === l.active)) l.active = l.files.length ? l.files[0].name : '';
  } catch (err) {
    l.files = null;
    l.error = err.message;
  } finally {
    l.loading = false;
  }
  if (state.page !== 'licenses') return;
  renderPage();
  if (l.files && l.active) loadLicenseDoc(l.active);
}

async function loadLicenseDoc(name) {
  const l = state.licenses;
  if (!name || l.docs[name] || l.loadingDoc === name) return;
  l.loadingDoc = name;
  if (state.page === 'licenses') renderPage();
  try {
    l.docs[name] = await api('/api/licenses/' + encodeURIComponent(name));
  } catch (err) {
    l.docs[name] = { error: err.message };
  } finally {
    if (l.loadingDoc === name) l.loadingDoc = '';
    if (state.page === 'licenses') renderPage();
  }
}

function selectLicense(name) {
  if (!name) return;
  state.licenses.active = name;
  renderPage();
  loadLicenseDoc(name);
}

async function copyLicenseText(name) {
  const doc = state.licenses.docs[name];
  if (!doc || !doc.content) return;
  try {
    await navigator.clipboard.writeText(doc.content);
    toast('许可证全文已复制');
  } catch (err) {
    toast('复制失败，请点击「查看原文」查看', 'error');
  }
}

function renderLicenseInline(text) {
  let s = esc(text);
  const stash = [];
  const keep = (html) => {
    stash.push(html);
    return `\u0000${stash.length - 1}\u0000`;
  };
  s = s.replace(/`([^`\n]+)`/g, (_, code) => keep(`<code>${code}</code>`));
  s = s.replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, (whole, label, url) => {
    if (!/^(https?:\/\/|mailto:)/i.test(url)) return whole;
    return keep(`<a href="${url}" target="_blank" rel="noopener noreferrer">${label}</a>`);
  });
  s = s.replace(/(^|[\s(（])((?:https?:\/\/)[^\s<)）]+)/g, (_, pre, url) => `${pre}${keep(`<a href="${url}" target="_blank" rel="noopener noreferrer">${url}</a>`)}`);
  s = s.replace(/\*\*([^*\n]+)\*\*/g, '<strong>$1</strong>');
  s = s.replace(/(^|[^*])\*([^*\n]+)\*(?!\*)/g, '$1<em>$2</em>');
  return s.replace(/\u0000(\d+)\u0000/g, (_, idx) => stash[Number(idx)]);
}

function joinLicenseLines(lines) {
  const cjk = /[\u3000-\u9fff\uff00-\uffef]/;
  return lines.map((line) => line.trim()).filter(Boolean).reduce((acc, line) => {
    if (!acc) return line;
    return acc + (cjk.test(acc.slice(-1)) || cjk.test(line[0]) ? '' : ' ') + line;
  }, '');
}

function renderLicenseMarkdown(source) {
  const lines = String(source || '').replace(/\r\n?/g, '\n').split('\n');
  const out = [];
  let i = 0;
  const blank = (s) => !s || !s.trim();
  const tableSep = (s) => /^\s*\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)+\|?\s*$/.test(s);
  const splitRow = (s) => {
    let t = s.trim();
    if (t.startsWith('|')) t = t.slice(1);
    if (t.endsWith('|')) t = t.slice(0, -1);
    return t.split('|').map((cell) => cell.trim());
  };
  const isHeading = (s) => /^\s{0,3}#{1,6}\s+/.test(s);
  const isList = (s) => /^\s{0,3}([-*+]|\d+\.)\s+/.test(s);
  const isQuote = (s) => /^\s{0,3}>\s?/.test(s);
  const isRule = (s) => /^\s{0,3}([-*_])(\s*\1){2,}\s*$/.test(s);
  const isFence = (s) => /^\s*```/.test(s);

  while (i < lines.length) {
    const line = lines[i];
    if (blank(line)) { i++; continue; }

    if (isFence(line)) {
      i++;
      const code = [];
      while (i < lines.length && !/^\s*```\s*$/.test(lines[i])) { code.push(lines[i]); i++; }
      if (i < lines.length) i++;
      out.push(`<pre><code>${esc(code.join('\n'))}</code></pre>`);
      continue;
    }

    const heading = line.match(/^\s{0,3}(#{1,6})\s+(.*?)\s*#*\s*$/);
    if (heading) {
      const level = heading[1].length;
      out.push(`<h${level}>${renderLicenseInline(heading[2])}</h${level}>`);
      i++;
      continue;
    }

    if (isRule(line)) { out.push('<hr>'); i++; continue; }

    if (line.includes('|') && i + 1 < lines.length && tableSep(lines[i + 1])) {
      const head = splitRow(line);
      i += 2;
      const rows = [];
      while (i < lines.length && !blank(lines[i]) && lines[i].includes('|')) {
        rows.push(splitRow(lines[i]));
        i++;
      }
      out.push(`<div class="license-table-wrap"><table><thead><tr>${head.map((cell) => `<th>${renderLicenseInline(cell)}</th>`).join('')}</tr></thead><tbody>${rows.map((row) => `<tr>${head.map((_, idx) => `<td>${renderLicenseInline(row[idx] || '')}</td>`).join('')}</tr>`).join('')}</tbody></table></div>`);
      continue;
    }

    if (isQuote(line)) {
      const quote = [];
      while (i < lines.length && isQuote(lines[i])) {
        quote.push(lines[i].replace(/^\s{0,3}>\s?/, ''));
        i++;
      }
      out.push(`<blockquote>${renderLicenseMarkdown(quote.join('\n'))}</blockquote>`);
      continue;
    }

    if (/^\s{0,3}[-*+]\s+/.test(line)) {
      const items = [];
      while (i < lines.length && /^\s{0,3}[-*+]\s+/.test(lines[i])) {
        let text = lines[i].replace(/^\s{0,3}[-*+]\s+/, '');
        i++;
        while (i < lines.length && !blank(lines[i]) && !isList(lines[i]) && !isHeading(lines[i]) && !isQuote(lines[i]) && !isFence(lines[i]) && !isRule(lines[i])) {
          text += ' ' + lines[i].trim();
          i++;
        }
        items.push(`<li>${renderLicenseInline(text)}</li>`);
      }
      out.push(`<ul>${items.join('')}</ul>`);
      continue;
    }

    if (/^\s{0,3}\d+\.\s+/.test(line)) {
      const items = [];
      while (i < lines.length && /^\s{0,3}\d+\.\s+/.test(lines[i])) {
        let text = lines[i].replace(/^\s{0,3}\d+\.\s+/, '');
        i++;
        while (i < lines.length && !blank(lines[i]) && !isList(lines[i]) && !isHeading(lines[i]) && !isQuote(lines[i]) && !isFence(lines[i]) && !isRule(lines[i])) {
          text += ' ' + lines[i].trim();
          i++;
        }
        items.push(`<li>${renderLicenseInline(text)}</li>`);
      }
      out.push(`<ol>${items.join('')}</ol>`);
      continue;
    }

    const para = [];
    while (i < lines.length && !blank(lines[i]) && !isHeading(lines[i]) && !isList(lines[i]) && !isQuote(lines[i]) && !isFence(lines[i]) && !isRule(lines[i]) && !(lines[i].includes('|') && i + 1 < lines.length && tableSep(lines[i + 1]))) {
      para.push(lines[i]);
      i++;
    }
    if (para.length) out.push(`<p>${renderLicenseInline(joinLicenseLines(para))}</p>`);
  }
  return out.join('\n');
}

/* ---------------- 设置 ---------------- */

function renderSettings(view) {
  if (!state.settings.data && !state.settings.loading) loadSettings();
  const s = state.settings.data;
  const a = state.appearance || (state.bootstrap && state.bootstrap.appearance);
  if (!s || !a) {
    view.innerHTML = `<div class="page settings-page"><section class="panel" style="grid-column:1/-1"><div class="empty">${icon('refresh')}<b>正在读取设置…</b></div></section></div>`;
    return;
  }
  const themeNames = { system: '跟随系统', light: '浅色', dark: '深色' };
  view.innerHTML = `
    <div class="page settings-page">
      <div class="settings-col">
        <section class="panel appearance-panel">
          <div class="appearance-head">
            <div>
              <span class="panel-kicker">外观</span>
              <h2>主题与背景</h2>
            </div>
            <span class="chip accent">${themeNames[a.theme] || '跟随系统'}</span>
          </div>
          <div class="theme-seg">
            <button class="${a.theme === 'system' ? 'active' : ''}" data-act="theme" data-theme-choice="system">${icon('monitor')}跟随系统</button>
            <button class="${a.theme === 'light' ? 'active' : ''}" data-act="theme" data-theme-choice="light">${icon('sun')}浅色</button>
            <button class="${a.theme === 'dark' ? 'active' : ''}" data-act="theme" data-theme-choice="dark">${icon('moon')}深色</button>
          </div>
          <div class="bg-section">
            <div class="field-label">背景图</div>
            <div class="bg-grid">
              ${a.presets.map((p) => `
                <button class="bg-opt ${p.featured ? 'featured' : ''} ${a.background === 'preset:' + p.id ? 'active' : ''}" data-act="bg" data-value="preset:${p.id}" title="${esc(p.name)}">
                  <img src="/backgrounds/preset/${esc(p.file)}" alt="${esc(p.name)}" loading="lazy">
                  ${p.featured ? '<em>主推</em>' : ''}
                  <span>${esc(p.name)}</span>
                </button>`).join('')}
              <button class="bg-opt none ${a.background === 'none' ? 'active' : ''}" data-act="bg" data-value="none"><span>无背景</span></button>
            </div>
          </div>
          <div class="bg-actions">
            <button class="btn sm" data-act="bg-import">${icon('image')}导入图片</button>
            <button class="btn ghost sm" data-act="bg" data-value="preset:tree-water">恢复默认</button>
            <input type="file" id="bgFile" accept="image/png,image/jpeg,image/webp,image/gif" hidden>
            <span class="hint">PNG / JPEG / WebP / GIF · 最大 24 MB</span>
          </div>
        </section>
      </div>

      <div class="settings-col">
        <section class="panel settings-form">
          <div>
            <span class="panel-kicker">设置</span>
            <h2>更新、仓库与存储</h2>
          </div>
          <div class="field">
            <label>更新通道</label>
            <select class="select" id="setChannel">
              ${s.channels.map((c) => `<option value="${esc(c.id)}" ${s.channel === c.id ? 'selected' : ''}>${esc(c.name)}</option>`).join('')}
            </select>
          </div>
          <div class="form-row owner">
            <div class="field"><label>仓库所有者</label><input class="input" id="setOwner" value="${esc(s.repo.owner)}" placeholder="TayunStarry"></div>
            <div class="field"><label>仓库名</label><input class="input" id="setRepo" value="${esc(s.repo.repo)}" placeholder="LunarHarnessFlash"></div>
            <div class="field"><label>分支</label><input class="input" id="setBranch" value="${esc(s.repo.branch)}" placeholder="main"></div>
          </div>
          <div class="form-row">
            <div class="field">
              <label>Gitee 发布令牌</label>
              <input class="input" id="setToken" type="password" autocomplete="off" placeholder="${s.tokenConfigured ? '已配置，留空保持不变' : '粘贴 Gitee 令牌'}">
              <span class="hint">${s.tokenConfigured ? '只保存在本机配置文件，不会出现在界面或日志里。' : '上传可执行文件包到 Gitee 需要令牌；只读更新不需要。'}</span>
            </div>
            <div class="field">
              <label>ModelScope 令牌</label>
              <input class="input" id="setMSToken" type="password" autocomplete="off" placeholder="${s.modelscopeTokenConfigured ? '已配置，留空保持不变' : '粘贴 ModelScope 访问令牌'}">
              <span class="hint">${s.modelscopeTokenConfigured ? '只保存在本机配置文件；发布安装包时上传推理引擎运行库。' : '在 modelscope.cn 账号设置 → 访问令牌 获取；发布安装包时上传引擎运行库。'}</span>
            </div>
          </div>
          <div class="settings-section-label">存储与自动清理</div>
          <div class="form-row three">
            <div class="field"><label>分卷大小（MB）</label><input class="input" id="setVolume" type="number" min="8" max="95" value="${s.storage.volumeMB}"></div>
            <div class="field"><label>仓库容量（MB）</label><input class="input" id="setQuota" type="number" min="0" max="102400" value="${s.storage.quotaMB}"></div>
            <div class="field"><label>保留版本数</label><input class="input" id="setKeep" type="number" min="1" max="100" value="${s.storage.keepVersions}"></div>
          </div>
          <span class="hint">发布前自动清理旧版本与不兼容的更新序列，严格保持仓库占用不超过容量上限。</span>
          <div class="runtime-line">${icon('layers')}<span>运行库与先验路由模型由 <b>ModelScope</b> 分发；发布安装包时自动上传引擎运行库</span><a href="${RUNTIME_HOMEPAGE}" target="_blank" rel="noreferrer" title="${RUNTIME_HOMEPAGE}">查看模型仓库 ${icon('external')}</a></div>
          <div class="settings-actions">
            <button class="btn primary" data-act="save-settings" ${state.settings.saving ? 'disabled' : ''}>${icon('check')}${state.settings.saving ? '保存中…' : '保存设置'}</button>
            <button class="btn" data-act="verify-settings" ${state.settings.verifying ? 'disabled' : ''}>${icon('cloud')}${state.settings.verifying ? '验证中…' : '验证连接'}</button>
            ${s.tokenConfigured ? `<button class="btn ghost sm" data-act="clear-token">清除 Gitee 令牌</button>` : ''}
            ${s.modelscopeTokenConfigured ? `<button class="btn ghost sm" data-act="clear-ms-token">清除 ModelScope 令牌</button>` : ''}
            <span class="verify-result" title="${esc(state.settings.verify || '')}">${state.settings.verify ? esc(state.settings.verify) : ''}</span>
          </div>
          <div class="settings-facts">
            <div class="fact-row">${icon('refresh')}<div><b>发布前自动清理</b><span>移除旧版本与不兼容更新序列，保留最近 ${s.storage.keepVersions} 个版本。</span></div></div>
            <div class="fact-row">${icon('layers')}<div><b>容量保护</b><span>上限 ${s.storage.quotaMB} MB；超出按最旧优先收缩，放不下则取消发布。</span></div></div>
            <div class="fact-row">${icon('package')}<div><b>可执行文件走 Gitee，引擎走 ModelScope</b><span>发布安装包时：可执行文件打包上传 Gitee，推理引擎运行库同步上传 ModelScope 的 engine/ 目录。</span></div></div>
          </div>
          <div class="settings-bottom">
            <div class="path-line"><span>程序目录</span><code title="${esc(s.paths.root)}">${esc(s.paths.root)}</code></div>
            <button class="btn sm" data-act="reveal" data-target="root">${icon('folder')}打开目录</button>
            <button class="btn danger sm" data-act="quit">退出</button>
          </div>
        </section>
      </div>
    </div>`;

  const file = document.getElementById('bgFile');
  if (file) {
    file.addEventListener('change', async () => {
      if (!file.files || !file.files[0]) return;
      const form = new FormData();
      form.append('file', file.files[0]);
      try {
        const next = await api('/api/appearance/background', { method: 'POST', form });
        applyAppearance(next);
        refreshSettings();
        toast('背景已更新');
      } catch (err) {
        toast(err.message, 'error');
      }
    });
  }
}

async function loadSettings() {
  state.settings.loading = true;
  try {
    state.settings.data = await api('/api/settings');
  } catch (err) {
    toast(err.message, 'error');
  } finally {
    state.settings.loading = false;
    if (state.page === 'settings') refreshSettings();
  }
}

async function saveSettings() {
  if (state.settings.saving) return;
  const tokenInput = document.getElementById('setToken');
  const payload = {
    channel: document.getElementById('setChannel').value,
    repo: {
      owner: document.getElementById('setOwner').value.trim(),
      repo: document.getElementById('setRepo').value.trim(),
      branch: document.getElementById('setBranch').value.trim()
    },
    storage: {
      volumeMB: Number(document.getElementById('setVolume').value),
      quotaMB: Number(document.getElementById('setQuota').value),
      keepVersions: Number(document.getElementById('setKeep').value)
    }
  };
  if (tokenInput && tokenInput.value.trim()) payload.token = tokenInput.value.trim();
  const msTokenInput = document.getElementById('setMSToken');
  if (msTokenInput && msTokenInput.value.trim()) payload.modelscopeToken = msTokenInput.value.trim();
  state.settings.saving = true;
  refreshSettings();
  try {
    state.settings.data = await api('/api/settings', { method: 'POST', body: payload });
    state.settings.saving = false;
    if (state.bootstrap) state.bootstrap.app.channel = state.settings.data.channel;
    const ch = state.settings.data.channels.find((c) => c.id === state.settings.data.channel);
    if (ch && state.bootstrap) state.bootstrap.app.channelName = ch.name;
    state.update.data = null;
    state.update.selected = '';
    toast('设置已保存');
    refreshSettings();
  } catch (err) {
    toast(err.message, 'error');
    state.settings.saving = false;
    refreshSettings();
  }
}

async function verifySettings() {
  if (state.settings.verifying) return;
  state.settings.verifying = true;
  state.settings.verify = '';
  refreshSettings();
  try {
    const res = await api('/api/settings/verify', { method: 'POST', body: {} });
    state.settings.verify = res.ok ? `连接正常 · 已用 ${fmtBytes(res.usedBytes)}` : res.message;
    if (!res.ok) toast(res.message, 'error');
  } catch (err) {
    state.settings.verify = err.message;
    toast(err.message, 'error');
  } finally {
    state.settings.verifying = false;
    refreshSettings();
  }
}

async function clearToken() {
  const ok = await confirmDialog({ title: '清除发布令牌', body: '清除后只能读取公开更新，不能上传发布。', okText: '清除', danger: true });
  if (!ok) return;
  try {
    state.settings.data = await api('/api/settings', { method: 'POST', body: { token: '' } });
    toast('令牌已清除');
    refreshSettings();
  } catch (err) {
    toast(err.message, 'error');
  }
}

async function clearModelScopeToken() {
  const ok = await confirmDialog({ title: '清除 ModelScope 令牌', body: '清除后发布安装包时无法同步上传推理引擎运行库。', okText: '清除', danger: true });
  if (!ok) return;
  try {
    state.settings.data = await api('/api/settings', { method: 'POST', body: { modelscopeToken: '' } });
    toast('ModelScope 令牌已清除');
    refreshSettings();
  } catch (err) {
    toast(err.message, 'error');
  }
}

/* ---------------- 任务 ---------------- */

function setJob(job) {
  state.job = job;
  renderJobDock();
  if (job && job.state === 'running') {
    startJobPolling();
  } else {
    stopJobPolling();
  }
  if (state.page === 'models' || state.page === 'build' || state.page === 'updates') renderPage();
}

function startJobPolling() {
  if (state.jobTimer) return;
  state.jobTimer = setInterval(async () => {
    try {
      const res = await api('/api/job');
      const job = res.job;
      if (!job) return;
      const changed = !state.job || JSON.stringify(job) !== JSON.stringify(state.job);
      if (changed) {
        state.job = job;
        renderJobDock();
        if (state.page === 'models' && job.kind === 'model') updateModelProgress(job);
      }
      if (job.state !== 'running') {
        stopJobPolling();
        if (state.jobHandled !== job.id) {
          state.jobHandled = job.id;
          onJobDone(job);
        }
      }
    } catch (_) { /* keep polling */ }
  }, 600);
}

function stopJobPolling() {
  if (state.jobTimer) {
    clearInterval(state.jobTimer);
    state.jobTimer = null;
  }
}

function renderJobDock() {
  const dock = document.getElementById('jobDock');
  const job = state.job;
  if (!job) {
    dock.hidden = true;
    return;
  }
  dock.hidden = false;
  dock.classList.toggle('failed', job.state === 'failed');
  document.getElementById('jobTitle').textContent = job.title || '任务';
  document.getElementById('jobMsg').textContent = job.state === 'failed' ? (job.error || '任务失败') : (job.message || '处理中…');
  document.getElementById('jobBar').style.width = Math.max(0, Math.min(100, job.percent || 0)) + '%';
  document.getElementById('jobPercent').textContent = (job.percent || 0) + '%';
  document.getElementById('jobState').textContent = job.state === 'running' ? '进行中' : job.state === 'failed' ? '失败' : '已完成';
  const close = document.getElementById('jobClose');
  close.hidden = job.state === 'running';
  close.onclick = () => {
    state.job = null;
    renderJobDock();
    if (state.page === 'models' || state.page === 'build' || state.page === 'updates') renderPage();
  };
}

function updateModelProgress(job) {
  const btn = document.querySelector(`.model-card [data-act="model-download"][data-id="${CSS.escape(job.detail || '')}"]`);
  if (!btn) return;
  const card = btn.closest('.model-card');
  if (!card) return;
  let bar = card.querySelector('.model-progress span');
  if (!bar) {
    const track = document.createElement('div');
    track.className = 'model-progress';
    track.innerHTML = '<span style="width:0%"></span>';
    const foot = card.querySelector('.model-foot');
    if (foot) foot.before(track);
    bar = track.querySelector('span');
  }
  if (bar) bar.style.width = Math.max(0, Math.min(100, job.percent || 0)) + '%';
  const msg = card.querySelector('.job-line');
  if (msg && job.message) msg.textContent = job.message;
}

function cleanupSummary(cleanup) {
  if (!cleanup) return '';
  const removed = Array.isArray(cleanup.removedReleases) ? cleanup.removedReleases.length : 0;
  const pkgs = cleanup.removedPackages || 0;
  const freed = cleanup.freedBytes || 0;
  if (!removed && !pkgs && !freed) return ' · 无需清理';
  const parts = [];
  if (removed) parts.push(`清理 ${removed} 个旧版本`);
  if (pkgs) parts.push(`移除 ${pkgs} 个过期包`);
  if (freed) parts.push(`释放 ${fmtBytes(freed)}`);
  return parts.length ? ' · ' + parts.join('，') : '';
}

async function onJobDone(job) {
  if (job.state === 'failed') {
    toast(job.error || '任务失败', 'error');
    if (job.kind === 'build') state.build.loading = false;
    if (state.page === 'build' || state.page === 'models') renderPage();
    return;
  }
  const result = job.result || {};
  if (job.kind === 'build') {
    state.build.result = result.result || null;
    state.build.diff = result.diff || null;
    if (!result.result) toast('与基准一致，没有需要打包的变化');
    else toast(`${kindLabel(result.result.kind)} ${result.result.version} 已生成`);
    await loadBuildMeta();
    if (state.page === 'build') renderPage();
  } else if (job.kind === 'publish') {
    const runtimeNote = result.runtimeUploaded
      ? ` · 引擎运行库更新 ${result.runtimeUploaded} 个文件`
      : (result.runtimeSkipped ? ' · 引擎运行库已是最新' : '');
    toast('已发布到仓库' + runtimeNote + cleanupSummary(result.cleanup));
    await loadBuildMeta();
    state.update.data = null;
    if (state.page === 'build') renderPage();
  } else if (job.kind === 'update') {
    toast(result.version ? `已完成：${kindLabel(result.kind)} ${result.version}（重启对应程序后生效）` : '下载完成');
    await refreshBootstrap();
    state.update.data = null;
    state.update.selected = '';
    if (state.page === 'updates') checkUpdates(false);
    if (state.page === 'home') renderPage();
  } else if (job.kind === 'model') {
    toast('模型已下载并校验完成');
    await refreshBootstrap();
    state.models.data = null;
    if (state.page === 'models') loadModels();
  }
  if (state.job && state.job.id === job.id) {
    setTimeout(() => {
      if (state.job && state.job.id === job.id) {
        state.job = null;
        renderJobDock();
        if (state.page === 'models' || state.page === 'build') renderPage();
      }
    }, 2600);
  }
}

async function refreshBootstrap() {
  try {
    state.bootstrap = await api('/api/bootstrap');
  } catch (_) { /* ignore */ }
}

/* ---------------- 弹窗 ---------------- */

function closeConfirm(value) {
  const root = document.getElementById('modalRoot');
  const card = document.getElementById('modalCard');
  if (state.treeDialogOpen) return;
  root.hidden = true;
  card.innerHTML = '';
  const resolve = state.confirmOpen;
  state.confirmOpen = null;
  if (resolve) resolve(!!value);
}

function confirmDialog({ title, body, okText = '确定', danger = false }) {
  if (state.treeDialogOpen) closeTreeDialog();
  return new Promise((resolve) => {
    state.confirmOpen = resolve;
    const root = document.getElementById('modalRoot');
    const card = document.getElementById('modalCard');
    card.classList.remove('wide');
    card.innerHTML = `
      <div class="modal-head"><h3>${esc(title)}</h3></div>
      <div class="modal-body"><p>${esc(body)}</p></div>
      <div class="modal-foot">
        <button class="btn" data-modal="cancel">取消</button>
        <button class="btn ${danger ? 'danger' : 'primary'}" data-modal="ok">${esc(okText)}</button>
      </div>`;
    root.hidden = false;
    card.querySelector('[data-modal="cancel"]').onclick = () => closeConfirm(false);
    card.querySelector('[data-modal="ok"]').onclick = () => closeConfirm(true);
    document.getElementById('modalMask').onclick = () => closeConfirm(false);
  });
}

function quitDialog() {
  const root = document.getElementById('modalRoot');
  const card = document.getElementById('modalCard');
  card.classList.remove('wide');
  card.innerHTML = `
    <div class="modal-head"><h3>退出版本管理器</h3></div>
    <div class="modal-body">
      <p>退出后会结束本地界面服务，不会关闭或启动主程序。安装、下载或上传任务尚未完成时请先等待。</p>
    </div>
    <div class="modal-foot">
      <button class="btn" data-modal="cancel">取消</button>
      <button class="btn primary" data-modal="ok">退出</button>
    </div>`;
  root.hidden = false;
  const close = () => { root.hidden = true; card.innerHTML = ''; };
  card.querySelector('[data-modal="cancel"]').onclick = close;
  card.querySelector('[data-modal="ok"]').onclick = async () => {
    close();
    try {
      await api('/api/app/quit', { method: 'POST' });
      document.body.innerHTML = `<div class="empty" style="height:100vh">${icon('moon')}<b>正在退出…</b></div>`;
    } catch (err) {
      toast(err.message, 'error');
    }
  };
}

/* ---------------- 事件 ---------------- */

document.addEventListener('click', async (e) => {
  const modalBtn = e.target.closest('[data-modal]');
  if (modalBtn) {
    closeConfirm(modalBtn.dataset.modal === 'ok');
    return;
  }
  const target = e.target.closest('[data-act]');
  if (!target) return;
  const act = target.dataset.act;
  switch (act) {
    case 'goto':
      navigate(target.dataset.page);
      break;
    case 'reload':
      location.reload();
      break;
    case 'quick-theme': {
      const cur = effectiveTheme(state.appearance ? state.appearance.theme : 'light');
      saveAppearance({ theme: cur === 'dark' ? 'light' : 'dark' });
      break;
    }
    case 'dismiss-onboarding':
      saveAppearance({ onboardingDone: true });
      renderPage();
      break;
    case 'check-updates':
      checkUpdates(true);
      break;
    case 'release-select':
      state.update.selected = target.dataset.version;
      renderPage();
      break;
    case 'install-pkg':
      installPackage(target.dataset.version, target.dataset.kind, false, target.dataset.label || '安装');
      break;
    case 'download-pkg':
      installPackage(target.dataset.version, target.dataset.kind, true, '下载');
      break;
    case 'preset':
      applyPreset(target.dataset.preset);
      break;
    case 'open-tree':
      openTreeDialog();
      break;
    case 'close-tree':
      closeTreeDialog();
      break;
    case 'tree-toggle': {
      const path = target.dataset.path;
      state.build.expanded[path] = !state.build.expanded[path];
      if (state.build.expanded[path]) await loadTree(path);
      refreshTreeBox();
      break;
    }
    case 'remove-item':
      removeItem(Number(target.dataset.index));
      break;
    case 'clear-items':
      clearItems();
      break;
    case 'generate':
      generateBuild();
      break;
    case 'publish':
      publishBuild(target.dataset.build);
      break;
    case 'reveal':
      try { await api('/api/app/reveal', { method: 'POST', body: { target: target.dataset.target } }); }
      catch (err) { toast(err.message, 'error'); }
      break;
    case 'model-page':
      state.models.pageIndex += Number(target.dataset.dir || 0);
      updateModelGrid();
      break;
    case 'model-download':
      downloadModel(target.dataset.id);
      break;
    case 'model-reveal':
      try { await api('/api/models/reveal', { method: 'POST', body: { id: target.dataset.id } }); }
      catch (err) { toast(err.message, 'error'); }
      break;
    case 'license-select':
      selectLicense(target.dataset.name);
      break;
    case 'license-copy':
      copyLicenseText(target.dataset.name);
      break;
    case 'license-retry': {
      const name = target.dataset.name;
      if (name && state.licenses.docs[name]) delete state.licenses.docs[name];
      renderPage();
      if (name) loadLicenseDoc(name);
      break;
    }
    case 'licenses-reload': {
      const l = state.licenses;
      l.error = '';
      if (l.files) {
        l.loading = true;
        renderPage();
        try {
          const data = await api('/api/licenses');
          l.files = Array.isArray(data.files) ? data.files : [];
        } catch (err) {
          toast(err.message, 'error');
        } finally {
          l.loading = false;
        }
        if (state.page === 'licenses') renderPage();
      } else {
        loadLicenses();
      }
      break;
    }
    case 'theme':
      saveAppearance({ theme: target.dataset.themeChoice });
      break;
    case 'bg':
      saveAppearance({ background: target.dataset.value });
      break;
    case 'bg-import':
      document.getElementById('bgFile').click();
      break;
    case 'save-settings':
      saveSettings();
      break;
    case 'verify-settings':
      verifySettings();
      break;
    case 'clear-token':
      clearToken();
      break;
    case 'clear-ms-token':
      clearModelScopeToken();
      break;
    case 'quit':
      quitDialog();
      break;
  }
});

document.addEventListener('change', (e) => {
  const el = e.target.closest('[data-act]');
  if (!el) return;
  const act = el.dataset.act;
  if (act === 'tree-check') {
    toggleItem(el.dataset.path, el.dataset.kind, el.dataset.group);
  } else if (act === 'item-group') {
    const idx = Number(el.dataset.index);
    if (state.build.items[idx]) {
      state.build.items[idx].group = el.value;
      state.build.preset = 'custom';
      state.build.mode = 'full';
      state.build.result = null;
      state.build.diff = null;
      state.build.preview = null;
      schedulePreview();
      if (state.page === 'build') renderPage();
    }
  }
});

document.addEventListener('input', (e) => {
  const el = e.target.closest('[data-act]');
  if (!el) return;
  if (el.dataset.act === 'version-input') state.build.version = el.value;
});

document.addEventListener('keydown', (e) => {
  if (e.key !== 'Escape') return;
  if (state.treeDialogOpen) { closeTreeDialog(); return; }
  if (state.confirmOpen) closeConfirm(false);
});

window.addEventListener('beforeunload', () => {
  if (state.jobTimer) clearInterval(state.jobTimer);
});

boot();