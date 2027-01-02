// resource-meta.js：资源元数据与回收状态面板（数据全部来自宿主 /library/api/meta，前端不记账）。

// RESOURCE_META_HTML：文件预览（项目文件模态框 / 资源库灯箱）共用的资源详情结构。
export const RESOURCE_META_HTML = `<div class="pf-res" data-pf-res hidden>
  <section class="pf-res-group" aria-label="资源元数据">
    <div class="pf-res-title">资源元数据</div>
    <div class="pf-res-grid">
      <div class="pf-res-row"><span class="pf-res-k">入库时间</span><span class="pf-res-v" data-rm="created">—</span></div>
      <div class="pf-res-row"><span class="pf-res-k">句柄 ID</span><span class="pf-res-v" data-rm="handle">—</span></div>
      <div class="pf-res-row"><span class="pf-res-k">保留积分</span><span class="pf-res-v" data-rm="points">—</span></div>
      <div class="pf-res-row"><span class="pf-res-k">描述状态</span><span class="pf-res-v" data-rm="desc">—</span></div>
    </div>
  </section>
  <section class="pf-res-group pf-res-group-gc" aria-label="回收状态">
    <div class="pf-res-title">回收状态</div>
    <div class="pf-res-grid">
      <div class="pf-res-row pf-res-row-gc"><span class="pf-res-k">回收预期</span><span class="pf-res-v" data-rm="gc">—</span></div>
    </div>
  </section>
</div>`;

function metaTime(at) {
  const n = Number(at);
  if (!Number.isFinite(n) || n <= 0) return '—';
  const d = new Date(n < 1e12 ? n * 1000 : n);
  if (Number.isNaN(d.getTime())) return '—';
  const p = (v) => String(v).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

// fillResourceMeta：把宿主 meta 字段填进面板；meta 为空时展示占位「—」，不隐藏面板。
export function fillResourceMeta(root, meta, opts = {}) {
  const box = root && root.querySelector ? root.querySelector('[data-pf-res]') : null;
  if (!box) return null;
  const fallbackHandle = opts.fallbackHandle || '';
  const set = (name, text, tone = '') => {
    const el = box.querySelector(`[data-rm="${name}"]`);
    if (!el) return;
    el.textContent = text;
    el.className = `pf-res-v${tone ? ` tone-${tone}` : ''}`;
  };

  if (!meta) {
    set('created', '—');
    set('handle', fallbackHandle || '—');
    set('points', '—');
    set('desc', '—');
    set('gc', '—');
    box.hidden = false;
    return { gcText: '—', tone: '' };
  }

  set('created', metaTime(meta.created_at));
  set('handle', meta.handle || fallbackHandle || '—');
  set('points', String(meta.points ?? 0));
  set('desc', meta.has_description ? '已添加描述' : '未添加描述', meta.has_description ? 'good' : '');

  let gcText = '—';
  let tone = '';
  if (!meta.gc_tracked) {
    // 不在积分回收范围的资源不会被回收，没有销毁时点。
    gcText = '永不销毁';
  } else if (meta.state === 'lost') {
    gcText = '文件本体已回收，句柄保留';
    tone = 'bad';
  } else {
    const cycles = Math.max(0, Number(meta.gc_cycles_left) || 0);
    const cycleHours = Number(meta.gc_cycle_hours) || 12;
    gcText = `预计 ${cycles * cycleHours} 小时后销毁`;
    tone = cycles <= 3 ? 'bad' : cycles <= 8 ? 'warn' : '';
  }
  set('gc', gcText, tone);
  box.hidden = false;
  return { gcText, tone };
}