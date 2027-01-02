// image-ops.js：纯浏览器端图像测量、比例调整、长图裁剪/拼接工具。
// 不依赖外部库，全部通过 Canvas 处理；处理结果 PNG 可经 /api/library/save-image 落盘进资源库。

export const RATIO_PRESETS = [
  { value: '1:1', label: '1:1 方形', aw: 1, ah: 1 },
  { value: '4:3', label: '4:3 标准横图', aw: 4, ah: 3 },
  { value: '3:2', label: '3:2 相机横图', aw: 3, ah: 2 },
  { value: '16:9', label: '16:9 宽屏横图', aw: 16, ah: 9 },
  { value: '21:9', label: '21:9 电影宽幅', aw: 21, ah: 9 },
  { value: '3:4', label: '3:4 标准竖图', aw: 3, ah: 4 },
  { value: '2:3', label: '2:3 相机竖图', aw: 2, ah: 3 },
  { value: '9:16', label: '9:16 手机竖屏', aw: 9, ah: 16 },
];

export function findRatioPreset(value) {
  return RATIO_PRESETS.find((p) => p.value === value) || RATIO_PRESETS[0];
}

export function ratioValue(value) {
  const p = findRatioPreset(value);
  return p.aw / p.ah;
}

function gcd(a, b) {
  let x = Math.abs(Math.round(a));
  let y = Math.abs(Math.round(b));
  while (y) { const t = x % y; x = y; y = t; }
  return x || 1;
}

// 把宽/高或宽高比转成易读标签：优先匹配常用比例，否则用约分整数比 / 小数。
export function ratioLabel(width, height) {
  const w = Number(width) || 0;
  const h = Number(height) || 0;
  if (w <= 0 || h <= 0) return '';
  const r = w / h;
  for (const p of RATIO_PRESETS) {
    if (Math.abs(r - p.aw / p.ah) / (p.aw / p.ah) < 0.012) return p.value;
  }
  const g = gcd(w, h);
  const rw = Math.round(w / g);
  const rh = Math.round(h / g);
  if (rw <= 40 && rh <= 40) return `${rw}:${rh}`;
  return `${r.toFixed(2)}:1`;
}

export function ratioFromNumber(ratio) {
  const r = Number(ratio);
  if (!Number.isFinite(r) || r <= 0) return '';
  return ratioLabel(r, 1);
}

// 解析各种形式的宽高比：数字、'16:9'、'16/9'、'16:9 宽屏' 等。
export function parseRatioValue(input) {
  if (typeof input === 'number') return Number.isFinite(input) && input > 0 ? input : 0;
  const text = String(input ?? '').trim();
  if (!text) return 0;
  const m = text.match(/(\d+(?:\.\d+)?)\s*[:/：]\s*(\d+(?:\.\d+)?)/);
  if (m) {
    const a = Number(m[1]);
    const b = Number(m[2]);
    if (a > 0 && b > 0) return a / b;
  }
  const n = Number(text);
  return Number.isFinite(n) && n > 0 ? n : 0;
}

export function align8(v) {
  return Math.max(8, Math.round(v / 8) * 8);
}

// 根据宽高比与基准长边计算推荐宽高（8 像素对齐，便于直接送入图像模型）。
export function presetDimensions(value, baseEdge = 1024) {
  const p = findRatioPreset(value);
  const base = Math.max(64, Math.min(4096, Number(baseEdge) || 1024));
  const ratio = p.aw / p.ah;
  if (ratio >= 1) {
    return { width: align8(base), height: align8(base / ratio), ratio };
  }
  return { width: align8(base * ratio), height: align8(base), ratio };
}

export function loadImageElement(src) {
  return new Promise((resolve, reject) => {
    if (!src) { reject(new Error('缺少图像地址')); return; }
    const img = new Image();
    img.decoding = 'async';
    img.onload = () => {
      if (!img.naturalWidth || !img.naturalHeight) reject(new Error('图像尺寸为 0，无法读取'));
      else resolve(img);
    };
    img.onerror = () => reject(new Error('图像加载失败，无法读取画面'));
    img.src = src;
  });
}

export async function probeImage(src) {
  const img = await loadImageElement(src);
  const width = img.naturalWidth;
  const height = img.naturalHeight;
  return { width, height, ratio: width / height, label: ratioLabel(width, height) };
}

function canvasToPng(canvas, label) {
  const url = canvas.toDataURL('image/png');
  if (!url || !url.startsWith('data:image/png')) throw new Error(`${label || '图像'}导出 PNG 失败`);
  return url;
}

// 按指定宽高比调整画面尺寸：
//  cover   居中裁切填满目标画幅
//  contain 完整保留原画面，空白处透明留白
export async function resizeImageToAspect({ src, ratio, longEdge = 1024, fit = 'cover' }) {
  const r = Number(ratio);
  if (!Number.isFinite(r) || r <= 0) throw new Error('宽高比必须大于 0');
  const edge = Math.max(64, Math.min(4096, Math.round(Number(longEdge) || 1024)));
  let targetW, targetH;
  if (r >= 1) { targetW = edge; targetH = Math.max(1, Math.round(edge / r)); }
  else { targetH = edge; targetW = Math.max(1, Math.round(edge * r)); }
  const img = await loadImageElement(src);
  const sw = img.naturalWidth;
  const sh = img.naturalHeight;
  const canvas = document.createElement('canvas');
  canvas.width = targetW;
  canvas.height = targetH;
  const g = canvas.getContext('2d');
  g.imageSmoothingEnabled = true;
  g.imageSmoothingQuality = 'high';
  const mode = fit === 'contain' ? 'contain' : 'cover';
  if (mode === 'cover') {
    const scale = Math.max(targetW / sw, targetH / sh);
    const dw = sw * scale;
    const dh = sh * scale;
    g.drawImage(img, (targetW - dw) / 2, (targetH - dh) / 2, dw, dh);
  } else {
    const scale = Math.min(targetW / sw, targetH / sh);
    const dw = sw * scale;
    const dh = sh * scale;
    g.drawImage(img, (targetW - dw) / 2, (targetH - dh) / 2, dw, dh);
  }
  return { dataUrl: canvasToPng(canvas, '比例调整'), width: targetW, height: targetH };
}

function normalizeCutsPct(list) {
  if (!Array.isArray(list)) return [];
  const out = list
    .map((v) => Number(v))
    .filter((v) => Number.isFinite(v) && v > 0.05 && v < 99.95)
    .sort((a, b) => a - b);
  const dedup = [];
  for (const v of out) {
    if (!dedup.length || Math.abs(v - dedup[dedup.length - 1]) > 0.05) dedup.push(Math.round(v * 100) / 100);
  }
  return dedup;
}

// 计算长图工作尺寸（宽度超过单图上限时先等比缩到上限）与自动切线百分比。
export function longLayoutGeometry(srcWidth, srcHeight, maxEdge, mode, cutsPct) {
  const max = Math.max(512, Math.min(1024, Math.round(Number(maxEdge) || 1024)));
  const sw = Math.max(1, Math.round(Number(srcWidth) || 0));
  const sh = Math.max(1, Math.round(Number(srcHeight) || 0));
  const scale = Math.min(1, max / sw);
  const workWidth = Math.max(1, Math.round(sw * scale));
  const workHeight = Math.max(1, Math.round(sh * scale));
  const autoCuts = [];
  for (let y = max; y < workHeight - 1; y += max) autoCuts.push(Math.round((y / workHeight) * 10000) / 100);
  const manualCuts = normalizeCutsPct(cutsPct);
  const activeCuts = mode === 'manual' ? manualCuts : autoCuts;
  const bounds = [0, ...activeCuts.map((p) => Math.round((workHeight * p) / 100)), workHeight];
  // 去重并夹紧
  const clean = [];
  for (const b of bounds) {
    const v = Math.max(0, Math.min(workHeight, b));
    if (!clean.length || v > clean[clean.length - 1]) clean.push(v);
  }
  if (clean[clean.length - 1] !== workHeight) clean.push(workHeight);
  const segments = [];
  for (let i = 0; i < clean.length - 1; i++) {
    const y = clean[i];
    const h = clean[i + 1] - y;
    if (h > 0) segments.push({ index: segments.length, y, height: h, width: workWidth });
  }
  return {
    maxEdge: max,
    mode: mode === 'manual' ? 'manual' : 'auto',
    sourceWidth: sw,
    sourceHeight: sh,
    scale,
    workWidth,
    workHeight,
    cutsPct: activeCuts,
    autoCutsPct: autoCuts,
    segments,
  };
}

export function validateLongSegments(segments, maxEdge) {
  const max = Math.max(1, Number(maxEdge) || 1024);
  if (!segments.length) return '至少需要一个分块';
  for (const s of segments) {
    if (s.height > max) {
      return `第 ${s.index + 1} 块高度 ${s.height}px 超过单图上限 ${max}px，请增加裁剪线或减小单图上限`;
    }
    if (s.height < 1) return `第 ${s.index + 1} 块高度无效`;
  }
  if (segments.length > 30) return `分块数量 ${segments.length} 超过 30 块上限，请提高单图尺寸上限或先缩小长图`;
  return '';
}

// 将长图按自动/手动切线拆分为若干符合单图尺寸要求的小图。
export async function splitLongImage({ src, maxEdge = 1024, mode = 'auto', cutsPct = [] }) {
  const img = await loadImageElement(src);
  const geo = longLayoutGeometry(img.naturalWidth, img.naturalHeight, maxEdge, mode, cutsPct);
  if (geo.mode === 'manual' && geo.workHeight > geo.maxEdge && !geo.cutsPct.length) {
    throw new Error('手动裁剪模式尚未设置切线：请点击「打开手动裁剪」设置切线，或切回自动裁剪');
  }
  const err = validateLongSegments(geo.segments, geo.maxEdge);
  if (err) throw new Error(err);
  // 工作画布：只在宽度超过单图上限时等比缩小
  const work = document.createElement('canvas');
  work.width = geo.workWidth;
  work.height = geo.workHeight;
  const wg = work.getContext('2d');
  wg.imageSmoothingEnabled = true;
  wg.imageSmoothingQuality = 'high';
  wg.drawImage(img, 0, 0, geo.workWidth, geo.workHeight);

  const tileCanvas = document.createElement('canvas');
  const tiles = [];
  for (const seg of geo.segments) {
    tileCanvas.width = geo.workWidth;
    tileCanvas.height = seg.height;
    const tg = tileCanvas.getContext('2d');
    tg.clearRect(0, 0, tileCanvas.width, tileCanvas.height);
    tg.drawImage(work, 0, seg.y, geo.workWidth, seg.height, 0, 0, geo.workWidth, seg.height);
    tiles.push({
      index: seg.index,
      y: seg.y,
      width: geo.workWidth,
      height: seg.height,
      dataUrl: canvasToPng(tileCanvas, `分块 ${seg.index + 1}`),
      kind: 'image',
    });
  }
  const layout = {
    mode: geo.mode,
    sourceWidth: geo.sourceWidth,
    sourceHeight: geo.sourceHeight,
    workWidth: geo.workWidth,
    workHeight: geo.workHeight,
    scale: geo.scale,
    maxEdge: geo.maxEdge,
    cutsPct: geo.cutsPct,
    tileCount: tiles.length,
    tiles: geo.segments.map((s) => ({ index: s.index, x: 0, y: s.y, width: s.width, height: s.height })),
  };
  return { tiles, layout };
}

// 把所有处理完成的小图按裁剪布局重新绘制并拼接为完整长图。
export async function stitchLongImage({ tiles, layout }) {
  if (!Array.isArray(tiles) || !tiles.length) throw new Error('缺少处理完成的分块图像');
  const tileLayouts = layout && Array.isArray(layout.tiles) ? layout.tiles : [];
  if (!tileLayouts.length) throw new Error('缺少长图布局信息，请连接「长图裁剪」的布局输出');
  if (tiles.length !== tileLayouts.length) {
    throw new Error(`分块数量不一致：布局为 ${tileLayouts.length} 块，当前处理结果为 ${tiles.length} 块`);
  }
  const w = Math.max(1, Math.round(Number(layout.workWidth) || 0));
  const h = Math.max(1, Math.round(Number(layout.workHeight) || 0));
  if (w * h > 12000 * 12000) throw new Error('长图尺寸过大，无法拼接');
  const canvas = document.createElement('canvas');
  canvas.width = w;
  canvas.height = h;
  const g = canvas.getContext('2d');
  g.imageSmoothingEnabled = true;
  g.imageSmoothingQuality = 'high';
  for (let i = 0; i < tileLayouts.length; i++) {
    const slot = tileLayouts[i];
    const tile = tiles[i];
    const src = tile && (tile.dataUrl || tile.url);
    if (!src) throw new Error(`第 ${i + 1} 块缺少图像地址`);
    const img = await loadImageElement(src);
    g.drawImage(img, 0, 0, img.naturalWidth, img.naturalHeight, slot.x, slot.y, slot.width, slot.height);
  }
  return { dataUrl: canvasToPng(canvas, '长图拼接'), width: w, height: h, tileCount: tileLayouts.length };
}