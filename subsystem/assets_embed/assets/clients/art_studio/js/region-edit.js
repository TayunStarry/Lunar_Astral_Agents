// region-edit.js：局部框选指令修改——选区规划、局部裁切与贴回合成（纯浏览器 Canvas）。
//
// 工作方式：
//  1. 把归一化选区（0–1 坐标）换算成原图像素矩形；
//  2. 按「上下文范围」向四周扩出裁切框，并扩展到模型可用的最小分辨率、限制最大工作边长；
//  3. 裁出的局部图交给图像模型按修改意见做指令编辑 / 重绘；
//  4. 只把编辑结果贴回原图的选区内部，选区边界做平滑羽化；选区外像素保持原图不变。
// 纯函数（normalizeRegion / planRegionEdit / buildRegionEditPrompt / blendSelectionPixels）
// 不访问 DOM，可在 Node 中单测；Canvas 函数只在浏览器里调用。

import { loadImageElement } from './image-ops.js';

export const REGION_EDIT_DEFAULTS = {
  context: 40,         // 选区外上下文范围（占选区最长边的百分比，默认 40%）
  minInputEdge: 384,   // 模型局部输入的最小边长（裁切框不足时向四周扩展，始终包含选区）
  maxInputEdge: 1024,  // 模型局部输入的最大边长（超出时等比缩小，控制显存与耗时）
  // 模型输入宽高对齐粒度：Qwen Image 2.1 的潜空间对齐为 2×64=128，Z-Image 为 16；
  // 统一按 128 对齐可保证宿主的 align_image_dimension 不再改动请求尺寸，裁切图与模型输出严格同比例。
  align: 128,
  featherRatio: 0.05,  // 选区边缘羽化宽度占选区短边的比例
  minFeather: 4,
  maxFeather: 24,
};

const clamp = (v, lo, hi) => Math.max(lo, Math.min(hi, v));
const round6 = (v) => Math.round(v * 1e6) / 1e6;

// 归一化选区：{ x, y, w, h } 均为 0–1 比例（左上角为原点）；无效或过小时返回 null。
export function normalizeRegion(region) {
  if (!region || typeof region !== 'object') return null;
  const x = Number(region.x);
  const y = Number(region.y);
  const w = Number(region.w);
  const h = Number(region.h);
  if (![x, y, w, h].every(Number.isFinite)) return null;
  const nx = clamp(x, 0, 1);
  const ny = clamp(y, 0, 1);
  const nw = clamp(w, 0, 1 - nx);
  const nh = clamp(h, 0, 1 - ny);
  if (nw < 0.002 || nh < 0.002) return null;
  return { x: round6(nx), y: round6(ny), w: round6(nw), h: round6(nh) };
}

// 根据原图尺寸、归一化选区与上下文范围，规划裁切框、模型输入尺寸与贴回范围。
export function planRegionEdit({
  imgW,
  imgH,
  region,
  context = REGION_EDIT_DEFAULTS.context,
  minInputEdge = REGION_EDIT_DEFAULTS.minInputEdge,
  maxInputEdge = REGION_EDIT_DEFAULTS.maxInputEdge,
  align = REGION_EDIT_DEFAULTS.align,
  featherRatio = REGION_EDIT_DEFAULTS.featherRatio,
  minFeather = REGION_EDIT_DEFAULTS.minFeather,
  maxFeather = REGION_EDIT_DEFAULTS.maxFeather,
} = {}) {
  const W = Math.round(Number(imgW) || 0);
  const H = Math.round(Number(imgH) || 0);
  if (W < 1 || H < 1) throw new Error('原图尺寸无效，无法规划局部修改区域');
  const norm = normalizeRegion(region);
  if (!norm) throw new Error('尚未框选有效的修改区域');

  // 1) 选区像素矩形（至少 1×1，并限制在原图内）
  const sx = clamp(Math.round(norm.x * W), 0, W - 1);
  const sy = clamp(Math.round(norm.y * H), 0, H - 1);
  const sw = clamp(Math.round(norm.w * W), 1, W - sx);
  const sh = clamp(Math.round(norm.h * H), 1, H - sy);

  // 2) 按上下文范围向四周扩出裁切框（贴边时只扩可用方向）
  const pct = clamp(Number(context) || 0, 0, 200);
  const pad = Math.round((Math.max(sw, sh) * pct) / 100);
  const cx0 = clamp(sx - pad, 0, W);
  const cy0 = clamp(sy - pad, 0, H);
  const cx1 = clamp(sx + sw + pad, 0, W);
  const cy1 = clamp(sy + sh + pad, 0, H);
  let crop = { x: cx0, y: cy0, w: cx1 - cx0, h: cy1 - cy0 };

  // 3) 裁切框不足最小边长时向四周扩展（不超出原图，且始终覆盖整个选区）
  const edge = Math.max(16, Math.round(Number(minInputEdge) || REGION_EDIT_DEFAULTS.minInputEdge));
  const wantW = Math.min(W, Math.max(crop.w, edge));
  const wantH = Math.min(H, Math.max(crop.h, edge));
  if (wantW !== crop.w || wantH !== crop.h) {
    const midX = sx + sw / 2;
    const midY = sy + sh / 2;
    let nx = Math.round(midX - wantW / 2);
    let ny = Math.round(midY - wantH / 2);
    nx = clamp(nx, Math.max(0, sx + sw - wantW), Math.min(sx, W - wantW));
    ny = clamp(ny, Math.max(0, sy + sh - wantH), Math.min(sy, H - wantH));
    crop = { x: nx, y: ny, w: wantW, h: wantH };
  }

  // 4) 模型局部输入工作尺寸：在最大工作边长内枚举对齐候选，选宽高比失真最小且贴近基准缩放的一组
  const maxEdge = Math.max(128, Math.round(Number(maxInputEdge) || REGION_EDIT_DEFAULTS.maxInputEdge));
  const factor = Math.max(8, Math.round(Number(align) || REGION_EDIT_DEFAULTS.align));
  const baseScale = Math.min(1, maxEdge / Math.max(crop.w, crop.h));
  const targetRatio = crop.w / crop.h;
  const idealW = crop.w * baseScale;
  const idealH = crop.h * baseScale;
  const lowW = Math.max(factor, Math.min(maxEdge, Math.floor((idealW * 0.7) / factor) * factor));
  const highW = Math.min(maxEdge, Math.max(factor, Math.ceil((idealW * 1.4) / factor) * factor));
  const lowH = Math.max(factor, Math.min(maxEdge, Math.floor((idealH * 0.7) / factor) * factor));
  const highH = Math.min(maxEdge, Math.max(factor, Math.ceil((idealH * 1.4) / factor) * factor));
  let bestInput = null;
  for (let w = lowW; w <= highW; w += factor) {
    for (let h = lowH; h <= highH; h += factor) {
      const aspectErr = Math.abs(Math.log((w / h) / targetRatio));
      const scaleErr = Math.abs(Math.log((w / crop.w) / baseScale));
      const score = aspectErr + scaleErr * 0.35;
      if (!bestInput || score < bestInput.score) bestInput = { width: w, height: h, score };
    }
  }
  if (!bestInput) bestInput = { width: factor, height: factor, score: 0 };
  const inW = bestInput.width;
  const inH = bestInput.height;

  // 5) 贴回选区的羽化宽度（选区短边的 5%，限制在 4–24px，且不超过短边的一半）
  const minSide = Math.min(sw, sh);
  const rawFeather = Math.round(minSide * (Number(featherRatio) || 0));
  const loFeather = Math.min(Math.max(0, Number(minFeather) || 0), Math.floor(minSide / 2));
  const hiFeather = Math.max(1, Number(maxFeather) || 0);
  let feather = clamp(rawFeather, loFeather, hiFeather);
  feather = Math.max(1, Math.min(feather, Math.max(1, Math.floor(minSide / 2))));

  return {
    source: { width: W, height: H },
    selection: { x: sx, y: sy, w: sw, h: sh },
    crop,
    paste: { x: sx - crop.x, y: sy - crop.y, w: sw, h: sh },
    input: { width: inW, height: inH, scaled: inW !== crop.w || inH !== crop.h },
    feather,
    context: pct,
  };
}

// 把用户的修改意见包装成模型提示词：指令编辑模型与普通图生图模型使用不同措辞。
export function buildRegionEditPrompt(instruction, { instructionEdit = true } = {}) {
  const text = String(instruction ?? '').replace(/\s+/g, ' ').trim();
  if (!text) throw new Error('修改意见不能为空');
  const core = text.replace(/[。．.!！?？;；]+$/u, '');
  if (instructionEdit) {
    return `请按要求修改这张图片：${core}。只改动需要修改的部分，其余内容、构图、角色与画风保持原样。`;
  }
  return `${core}。保持原有构图与画风，局部衔接自然，细节清晰。`;
}

// 把编辑后的选区像素按羽化权重混合进原图选区的 RGBA 缓冲（原地修改 base）。
// 权重只作用于选区内部：选区边界处权重为 0（保持原图，与选区外像素无缝衔接），
// 向内 feather 像素平滑过渡到 1（完全采用编辑结果）。
export function blendSelectionPixels(base, edited, width, height, feather) {
  const w = Math.max(0, Math.round(Number(width) || 0));
  const h = Math.max(0, Math.round(Number(height) || 0));
  const total = w * h * 4;
  if (total <= 0 || !base || !edited || base.length < total || edited.length < total) return base;
  const f = Math.max(0, Number(feather) || 0);
  if (f <= 0) {
    for (let i = 0; i < total; i++) base[i] = edited[i];
    return base;
  }
  for (let y = 0; y < h; y++) {
    const dy = Math.min(y + 0.5, h - y - 0.5);
    for (let x = 0; x < w; x++) {
      const dx = Math.min(x + 0.5, w - x - 0.5);
      const d = Math.min(dx, dy);
      if (d >= f) {
        const i = (y * w + x) * 4;
        base[i] = edited[i];
        base[i + 1] = edited[i + 1];
        base[i + 2] = edited[i + 2];
        base[i + 3] = edited[i + 3];
        continue;
      }
      if (d <= 0) continue; // 理论上不会发生（中心采样距离恒为正），保守保留原像素
      let t = d / f;
      t = t * t * (3 - 2 * t); // smoothstep
      const i = (y * w + x) * 4;
      base[i] = Math.round(base[i] + (edited[i] - base[i]) * t);
      base[i + 1] = Math.round(base[i + 1] + (edited[i + 1] - base[i + 1]) * t);
      base[i + 2] = Math.round(base[i + 2] + (edited[i + 2] - base[i + 2]) * t);
      base[i + 3] = Math.round(base[i + 3] + (edited[i + 3] - base[i + 3]) * t);
    }
  }
  return base;
}

// 把原图的局部裁切框区域绘制为模型输入尺寸的 PNG data URL。
export async function cropRegionForModel(original, plan) {
  const img = typeof original === 'string' ? await loadImageElement(original) : original;
  const canvas = document.createElement('canvas');
  canvas.width = plan.input.width;
  canvas.height = plan.input.height;
  const g = canvas.getContext('2d');
  g.imageSmoothingEnabled = true;
  g.imageSmoothingQuality = 'high';
  g.drawImage(img, plan.crop.x, plan.crop.y, plan.crop.w, plan.crop.h, 0, 0, plan.input.width, plan.input.height);
  const dataUrl = canvas.toDataURL('image/png');
  if (!dataUrl || !dataUrl.startsWith('data:image/png')) throw new Error('局部裁切图像导出 PNG 失败');
  return { dataUrl, width: plan.input.width, height: plan.input.height };
}

// 把模型返回的局部编辑结果贴回原图选区：返回原图尺寸的完整 PNG data URL。
export async function compositeRegionEdit({ original, plan, editedSrc }) {
  if (!editedSrc) throw new Error('缺少模型返回的局部编辑图像');
  const img = typeof original === 'string' ? await loadImageElement(original) : original;
  const edited = await loadImageElement(editedSrc);
  const W = plan.source.width;
  const H = plan.source.height;

  const canvas = document.createElement('canvas');
  canvas.width = W;
  canvas.height = H;
  const g = canvas.getContext('2d', { willReadFrequently: true });
  g.imageSmoothingEnabled = true;
  g.imageSmoothingQuality = 'high';
  g.drawImage(img, 0, 0, W, H);

  // 把编辑结果等比缩放到裁切框尺寸，再取出与选区对应的像素
  const cropCanvas = document.createElement('canvas');
  cropCanvas.width = plan.crop.w;
  cropCanvas.height = plan.crop.h;
  const cg = cropCanvas.getContext('2d', { willReadFrequently: true });
  cg.imageSmoothingEnabled = true;
  cg.imageSmoothingQuality = 'high';
  const ew = edited.naturalWidth || edited.width;
  const eh = edited.naturalHeight || edited.height;
  cg.drawImage(edited, 0, 0, ew, eh, 0, 0, plan.crop.w, plan.crop.h);

  const sel = plan.selection;
  const px = sel.x - plan.crop.x;
  const py = sel.y - plan.crop.y;
  const baseData = g.getImageData(sel.x, sel.y, sel.w, sel.h);
  const editData = cg.getImageData(px, py, sel.w, sel.h);
  blendSelectionPixels(baseData.data, editData.data, sel.w, sel.h, plan.feather);
  g.putImageData(baseData, sel.x, sel.y);

  const dataUrl = canvas.toDataURL('image/png');
  if (!dataUrl || !dataUrl.startsWith('data:image/png')) throw new Error('局部修改合成结果导出 PNG 失败');
  return { dataUrl, width: W, height: H };
}
