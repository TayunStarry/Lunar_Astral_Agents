// mv.js：音乐 MV 规范——段落识别、分镜规划、配图归一化与浏览器实时视频渲染。
// 与后端 mv.go 的 timeline.json 字段保持一致；所有分镜边界按歌词段落标记切分。

export const MV_TAG_LABELS = {
  verse: '主歌',
  chorus: '副歌',
  bridge: '桥段',
  outro: '尾声',
  intro: '前奏',
  interlude: '间奏',
  prechorus: '预副歌',
  hook: '副歌',
};

const SHOT_MAP = {
  intro: ['远景建立镜头', '缓慢推进'],
  verse: ['叙事中景', '缓慢推近'],
  chorus: ['动感广角镜头', '横向摇移'],
  bridge: ['情绪特写', '轻微拉远'],
  prechorus: ['上升构图', '向前推进'],
  interlude: ['空镜意象', '缓慢上移'],
  outro: ['远景收束镜头', '缓慢拉远'],
  hook: ['动感广角镜头', '横向摇移'],
};

const MOTIONS = ['zoom-in', 'pan-left', 'pan-right', 'zoom-out', 'drift-up', 'drift-down'];
const MOTION_LABELS = {
  'zoom-in': '镜头缓慢推近',
  'pan-left': '镜头向左横移',
  'pan-right': '镜头向右横移',
  'zoom-out': '镜头缓慢拉远',
  'drift-up': '镜头上移',
  'drift-down': '镜头下移',
};

export function normalizeTag(raw) {
  const key = String(raw || '')
    .trim()
    .toLowerCase()
    .replace(/[\s_]+/g, '')
    .replace(/[（(].*?[)）]/g, '')
    .replace(/[0-9]+$/g, '');
  if (key === 'pre') return 'prechorus';
  if (key === 'prechorus' || key === 'pre-chorus') return 'prechorus';
  if (MV_TAG_LABELS[key]) return key;
  const zh = {
    主歌: 'verse', 副歌: 'chorus', 桥段: 'bridge', 尾声: 'outro', 尾奏: 'outro',
    前奏: 'intro', 间奏: 'interlude', 预副歌: 'prechorus',
  };
  return zh[key] || key;
}

export function mvTagLabel(tag) {
  const norm = normalizeTag(tag);
  return MV_TAG_LABELS[norm] || String(tag || '段落');
}

export function formatClock(sec) {
  const total = Math.max(0, Math.floor(Number(sec) || 0));
  return `${String(Math.floor(total / 60)).padStart(2, '0')}:${String(total % 60).padStart(2, '0')}`;
}

// parseLyricSections 严格以 [outro]/[verse]/[chorus] 等段落标记为分隔依据：
// 每个标记下的整段歌词识别为一个独立段落；不合并、不跨段。无标记时才按空行/4 行兜底分段。
export function parseLyricSections(raw) {
  let text = String(raw || '')
    .replace(/\r\n?/g, '\n')
    .replace(/```[a-zA-Z]*\n?/g, '')
    .replace(/```/g, '')
    .trim();
  if (!text) return [];
  const metaRe = /^\[(ti|ar|al|au|by|offset|re|ve|length)\s*:.*\]$/i;
  const timePrefix = /^(?:\[\d{1,3}:\d{2}(?:[.:]\d{1,3})?\])+\s*/;

  const rawLines = text.split('\n').map((l) => l.replace(/^\uFEFF/, '').trim());
  const lines = [];
  for (const line of rawLines) {
    if (!line || metaRe.test(line)) continue;
    lines.push(line.replace(timePrefix, '').trim());
  }

  // 标记行：[verse] / 【副歌】 / [Chorus 1]；也兼容标记后同一行直接跟歌词。
  const markerRe = /^[\[【]\s*([^\[\]【】]{1,32}?)\s*[\]】]\s*(.*)$/;
  const sections = [];
  let current = null;
  let hadMarker = false;
  for (const line of lines) {
    const m = line.match(markerRe);
    if (m && !m[1].includes(':')) {
      const norm = normalizeTag(m[1]);
      // 任意括号段落标记都作为独立分镜段落；元信息标签忽略。
      const tag = norm || m[1].trim().toLowerCase();
      current = { tag, tagLabel: mvTagLabel(tag), lines: [] };
      sections.push(current);
      hadMarker = true;
      const rest = (m[2] || '').trim();
      if (rest) current.lines.push(rest);
      continue;
    }
    if (!line) continue;
    if (!current) {
      // 仅当文件存在标记时，标记前的标题/说明行丢弃；无标记时稍后按正文处理。
      if (lines.some((l) => {
        const mm = l.match(markerRe);
        return mm && !mm[1].includes(':');
      })) continue;
      current = { tag: 'verse', tagLabel: mvTagLabel('verse'), lines: [] };
      sections.push(current);
    }
    current.lines.push(line);
  }

  let kept = sections.filter((s) => s.lines.length > 0);
  if (!hadMarker) {
    // 无段落标记：按空行分段；若只有一块则每 4 行切一段，套用主歌/副歌循环。
    const blocks = [];
    let block = [];
    for (const line of lines) {
      if (!line) {
        if (block.length) { blocks.push(block); block = []; }
      } else {
        block.push(line);
      }
    }
    if (block.length) blocks.push(block);
    if (blocks.length === 1 && blocks[0].length > 4) {
      const single = blocks.shift();
      for (let i = 0; i < single.length; i += 4) blocks.push(single.slice(i, i + 4));
    }
    const cycle = ['verse', 'chorus', 'verse', 'chorus', 'bridge', 'chorus'];
    kept = blocks.map((b, i) => {
      const tag = cycle[i] || (i % 2 === 0 ? 'verse' : 'chorus');
      return { tag, tagLabel: mvTagLabel(tag), lines: b };
    });
  }
  return kept.map((s, index) => ({
    index,
    number: index + 1,
    tag: s.tag,
    tagLabel: s.tagLabel || mvTagLabel(s.tag),
    lines: s.lines,
    text: s.lines.join('\n'),
  }));
}

function normalizeForMatch(text) {
  return String(text || '').toLowerCase().replace(/[\s，。！？、,.!?;；:："'“”‘’（）()【】\[\]-]/g, '');
}

// planMvScenes 按歌词段落自动分配分镜，并结合时间轴把每段起止时间锚定到真实演唱位置：
// 第一幕从 0 秒开始，下一幕从该段首句起唱时间切换，最后一幕延续到整曲结束。
export function planMvScenes({ lyrics, timeline, title = '音乐MV', duration = 0 } = {}) {
  let rawLyrics = lyrics;
  if (rawLyrics && typeof rawLyrics === 'object') rawLyrics = rawLyrics.text || rawLyrics.lyrics || '';
  const sections = parseLyricSections(rawLyrics);
  if (!sections.length) throw new Error('歌词内容为空：请连接带段落标记的歌词文本');

  const tlLines = Array.isArray(timeline?.lines)
    ? timeline.lines
      .map((l) => ({
        text: String(l?.text ?? '').trim(),
        start: Number(l?.start) || 0,
        end: Number(l?.end) || 0,
      }))
      .filter((l) => l.text && l.end >= l.start)
    : [];
  let total = Number(duration) || Number(timeline?.duration) || 0;
  if (!total && Number(timeline?.totalMs) > 0) total = Number(timeline.totalMs) / 1000;
  if (tlLines.length) total = Math.max(total, tlLines[tlLines.length - 1].end);

  let cursor = 0;
  let globalLine = 0;
  let estimatedCursor = 0;
  const scenes = sections.map((section, i) => {
    const timedLines = [];
    let firstStart = null;
    let lastEnd = null;
    for (const line of section.lines) {
      const norm = normalizeForMatch(line);
      let picked = -1;
      for (let j = cursor; j < Math.min(tlLines.length, cursor + 12); j++) {
        const cand = normalizeForMatch(tlLines[j].text);
        if (!cand) continue;
        if (cand === norm || cand.includes(norm) || norm.includes(cand)) { picked = j; break; }
      }
      if (picked < 0 && cursor < tlLines.length) {
        // 对齐文本可能有轻微改写：按顺序顺延消费时间轴行。
        picked = cursor;
      }
      let start;
      let end;
      if (picked >= 0 && tlLines[picked]) {
        start = tlLines[picked].start;
        end = tlLines[picked].end > start ? tlLines[picked].end : start + 0.8;
        cursor = Math.max(cursor, picked + 1);
      } else {
        const est = Math.max(1.1, String(line).replace(/\s/g, '').length * 0.36);
        start = estimatedCursor;
        end = start + est;
        estimatedCursor = end;
      }
      if (firstStart == null) firstStart = start;
      lastEnd = Math.max(lastEnd ?? end, end);
      timedLines.push({ text: line, start: round2(start), end: round2(end) });
      globalLine++;
    }
    const isLast = i === sections.length - 1;
    const tag = normalizeTag(section.tag);
    const shotPair = SHOT_MAP[tag] || SHOT_MAP.verse;
    const motion = MOTIONS[i % MOTIONS.length];
    const shot = shotPair[0];
    const motionLabel = MOTION_LABELS[motion] || motion;
    const prompt = `${title}，${section.tagLabel}段落分镜：${section.lines.join('，')}。${shot}，${motionLabel}，电影感构图，柔和光影，高级质感，高细节，画面中不要出现任何文字、字幕、水印或 logo。`;
    return {
      index: i,
      number: i + 1,
      tag: section.tag,
      tagLabel: section.tagLabel,
      text: section.lines.join('\n'),
      lines: [...section.lines],
      timedLines,
      start: round2(firstStart ?? estimatedCursor),
      end: round2(lastEnd ?? ((firstStart ?? estimatedCursor) + 1.2)),
      shot,
      shotType: shot,
      motion,
      prompt,
    };
  });

  // 若完全没有时间轴（storyboard 单独运行时），按字量估算每段时长，保证预览有顺序节奏。
  if (!tlLines.length) {
    let cursorSec = 0;
    scenes.forEach((scene) => {
      const weight = Math.max(1, scene.lines.join('').replace(/\s/g, '').length);
      const span = Math.max(1.6, weight * 0.26);
      scene.timedLines = scene.lines.map((line, j) => {
        const ls = cursorSec + (span * j) / scene.lines.length;
        const le = cursorSec + (span * (j + 1)) / scene.lines.length;
        return { text: line, start: round2(ls), end: round2(le) };
      });
      scene.start = round2(cursorSec);
      cursorSec += span;
      scene.end = round2(cursorSec);
    });
    total = total || cursorSec;
  }

  if (!total || total < 0.5) {
    total = Math.max(0.5, scenes[scenes.length - 1].end || 1);
  }

  // 连续区间：首幕 0 起，后续每幕从该段第一句起唱点切换；末幕到整曲结尾。
  for (let i = 0; i < scenes.length; i++) {
    if (i === 0) {
      scenes[i].start = 0;
    } else if (scenes[i].start <= scenes[i - 1].start) {
      scenes[i].start = round2(scenes[i - 1].start + 0.05);
    }
    if (i < scenes.length - 1) {
      scenes[i].end = scenes[i + 1].start;
    } else {
      scenes[i].end = round2(Math.max(total, scenes[i].start + 0.2));
    }
  }
  scenes.forEach((scene) => {
    const maxEnd = Math.max(total, scene.end);
    scene.start = round2(Math.max(0, Math.min(scene.start, maxEnd)));
    scene.end = round2(Math.max(scene.start + 0.05, Math.min(scene.end, maxEnd)));
    scene.start = round2(Math.min(scene.start, Math.max(0, total - 0.05)));
    scene.end = iLastClamp(scene, total);
    scene.imageIndex = -1;
  });

  return {
    scenes,
    duration: round2(total),
    lineCount: globalLine,
    sectionCount: scenes.length,
  };
}

function iLastClamp(scene, total) {
  if (scene.end > total && scene.start < total) return round2(total);
  return scene.end;
}

function round2(v) {
  return Math.round(v * 100) / 100;
}

// normalizeImageItems 把 IMAGE_LIST / long_split / 单图结果展平为有序图片数组。
export function normalizeImageItems(input) {
  const raw = Array.isArray(input)
    ? input
    : (input && Array.isArray(input.images)
      ? input.images
      : (input && Array.isArray(input.tiles) ? input.tiles : (input ? [input] : [])));
  const items = raw
    .filter((x) => x && (x.url || x.dataUrl || x.src || x.path))
    .map((x, i) => ({ ...x, index: Number.isFinite(Number(x.index)) ? Number(x.index) : i }));
  items.sort((a, b) => a.index - b.index);
  return items;
}

export function imageSrcOf(item) {
  if (!item) return '';
  if (item.url) return item.url;
  if (item.dataUrl) return item.dataUrl;
  if (item.src) return item.src;
  if (item.path) {
    const parts = String(item.path).replace(/\\/g, '/').split('/').filter(Boolean).map(encodeURIComponent);
    return '/api/library/file/' + parts.join('/');
  }
  return '';
}

export function attachMvImages(scenes, images) {
  const list = normalizeImageItems(images);
  return scenes.map((scene, i) => ({
    ...scene,
    imageIndex: list.length ? (i % list.length) : -1,
  }));
}

// ============ 浏览器实时视频渲染（Canvas + MediaRecorder） ============

function pickVideoMime() {
  const candidates = [
    'video/mp4;codecs=avc1.42E01E,mp4a.40.2',
    'video/webm;codecs=vp9,opus',
    'video/webm;codecs=vp8,opus',
    'video/webm',
  ];
  if (typeof MediaRecorder === 'undefined') return '';
  for (const mime of candidates) {
    try {
      if (MediaRecorder.isTypeSupported(mime)) return mime;
    } catch { /* ignore */ }
  }
  return '';
}

function loadImageSafe(src) {
  return new Promise((resolve) => {
    if (!src) { resolve(null); return; }
    const img = new Image();
    img.decoding = 'async';
    img.onload = () => resolve(img);
    img.onerror = () => resolve(null);
    img.src = src;
  });
}

function roundRectPath(ctx, x, y, w, h, r) {
  const rad = Math.min(r, w / 2, h / 2);
  ctx.beginPath();
  ctx.moveTo(x + rad, y);
  ctx.arcTo(x + w, y, x + w, y + h, rad);
  ctx.arcTo(x + w, y + h, x, y + h, rad);
  ctx.arcTo(x, y + h, x, y, rad);
  ctx.arcTo(x, y, x + w, y, rad);
  ctx.closePath();
}

function wrapCanvasText(ctx, text, x, y, maxWidth, lineHeight, maxLines = 3) {
  const chars = Array.from(String(text || ''));
  const lines = [];
  let cur = '';
  for (const ch of chars) {
    const test = cur + ch;
    if (ctx.measureText(test).width > maxWidth && cur) {
      lines.push(cur);
      cur = ch;
      if (lines.length >= maxLines) break;
    } else {
      cur = test;
    }
  }
  if (lines.length < maxLines && cur) lines.push(cur);
  if (!lines.length) return;
  const totalH = lines.length * lineHeight;
  let yy = y - totalH / 2 + lineHeight / 2;
  for (const line of lines) {
    ctx.fillText(line, x, yy);
    yy += lineHeight;
  }
}

function sceneAtTime(scenes, t) {
  for (let i = 0; i < scenes.length; i++) {
    const s = scenes[i];
    if (i === scenes.length - 1) return i;
    if (t >= s.start && t < scenes[i + 1].start) return i;
  }
  return 0;
}

function activeLineAt(scene, t) {
  const timed = scene.timedLines || [];
  if (!timed.length) return -1;
  let idx = 0;
  for (let i = 0; i < timed.length; i++) {
    if (t + 0.04 >= timed[i].start) idx = i;
  }
  return idx;
}

function drawMvFrame(ctx, { width, height, title, scenes, images, t, duration, currentSceneIdx, transitions }) {
  const sceneIdx = sceneAtTime(scenes, t);
  const scene = scenes[sceneIdx] || scenes[0];
  const localStart = scene.start || 0;
  const localEnd = Math.max(localStart + 0.1, scene.end || duration);
  const progress = Math.max(0, Math.min(1, (t - localStart) / (localEnd - localStart)));

  // 背景：有配图则封面裁切 + 镜头运动；无配图则段落主题渐变 + 光斑。
  const hue = (sceneIdx * 53 + 248) % 360;
  const bg = ctx.createLinearGradient(0, 0, width, height);
  bg.addColorStop(0, `hsl(${hue}, 42%, 15%)`);
  bg.addColorStop(0.55, `hsl(${(hue + 32) % 360}, 46%, 9%)`);
  bg.addColorStop(1, '#06050b');
  ctx.fillStyle = bg;
  ctx.fillRect(0, 0, width, height);
  const img = scene.imageIndex >= 0 ? images[scene.imageIndex % images.length] : null;
  if (img && img.naturalWidth > 0) {
    const scaleBase = 1.06 + 0.07 * progress;
    const iw = width * scaleBase;
    const ih = height * scaleBase;
    let dx = (width - iw) / 2;
    let dy = (height - ih) / 2;
    const motion = scene.motion || 'zoom-in';
    if (motion === 'pan-left') dx = (width - iw) * progress;
    else if (motion === 'pan-right') dx = (width - iw) * (1 - progress);
    else if (motion === 'drift-up') dy = (height - ih) * (1 - progress);
    else if (motion === 'drift-down') dy = (height - ih) * progress;
    else if (motion === 'zoom-out') {
      const s = 1.13 - 0.07 * progress;
      const w2 = width * s;
      const h2 = height * s;
      drawImageCover(ctx, img, (width - w2) / 2, (height - h2) / 2, w2, h2);
    }
    if (motion !== 'zoom-out') drawImageCover(ctx, img, dx, dy, iw, ih);
    // 暗角与上下压暗，保证歌词可读。
    const shade = ctx.createLinearGradient(0, 0, 0, height);
    shade.addColorStop(0, 'rgba(5,4,10,.56)');
    shade.addColorStop(0.38, 'rgba(5,4,10,.16)');
    shade.addColorStop(0.72, 'rgba(5,4,10,.42)');
    shade.addColorStop(1, 'rgba(5,4,10,.86)');
    ctx.fillStyle = shade;
    ctx.fillRect(0, 0, width, height);
  } else {
    // 无配图：抽象极光光斑，保持每幕不同主色。
    const gx = width * (0.28 + 0.12 * Math.sin(progress * Math.PI));
    const gy = height * 0.34;
    const glow = ctx.createRadialGradient(gx, gy, 10, gx, gy, width * 0.62);
    glow.addColorStop(0, `hsla(${hue}, 75%, 62%, .36)`);
    glow.addColorStop(0.55, `hsla(${(hue + 42) % 360}, 70%, 54%, .12)`);
    glow.addColorStop(1, 'transparent');
    ctx.fillStyle = glow;
    ctx.fillRect(0, 0, width, height);
    const vignette = ctx.createRadialGradient(width * 0.5, height * 0.45, height * 0.2, width * 0.5, height * 0.45, width * 0.7);
    vignette.addColorStop(0, 'rgba(0,0,0,0)');
    vignette.addColorStop(1, 'rgba(0,0,0,.62)');
    ctx.fillStyle = vignette;
    ctx.fillRect(0, 0, width, height);
  }

  const pad = Math.round(width * 0.045);
  // 顶部标题与段落标签。
  ctx.save();
  ctx.textBaseline = 'middle';
  ctx.textAlign = 'left';
  ctx.fillStyle = 'rgba(255,255,255,.92)';
  ctx.font = `700 ${Math.round(width * 0.024)}px "Microsoft YaHei", "PingFang SC", sans-serif`;
  ctx.shadowColor = 'rgba(0,0,0,.7)';
  ctx.shadowBlur = 12;
  ctx.fillText(title || '音乐 MV', pad, pad + 10);
  const tagText = `${scene.tagLabel || scene.tag || ''} · ${sceneIdx + 1}/${scenes.length}${scene.shot ? ' · ' + scene.shot : ''}`;
  ctx.font = `600 ${Math.round(width * 0.014)}px "Microsoft YaHei", "PingFang SC", sans-serif`;
  const tw = ctx.measureText(tagText).width + 26;
  roundRectPath(ctx, width - pad - tw, pad - 6, tw, 32, 16);
  ctx.fillStyle = 'rgba(16,13,26,.62)';
  ctx.fill();
  ctx.strokeStyle = 'rgba(255,255,255,.22)';
  ctx.lineWidth = 1;
  ctx.stroke();
  ctx.fillStyle = 'rgba(235,228,255,.92)';
  ctx.textAlign = 'center';
  ctx.fillText(tagText, width - pad - tw / 2, pad + 10);
  ctx.restore();

  // 歌词：当前句高亮放大，上/下句弱化。
  if (scene.lines && scene.lines.length) {
    const activeIdx = activeLineAt(scene, t);
    const timed = scene.timedLines || [];
    const lineGap = Math.round(height * 0.105);
    const baseY = height * 0.53;
    const centerX = width / 2;
    const maxW = width * 0.82;
    ctx.save();
    ctx.textAlign = 'center';
    ctx.textBaseline = 'middle';
    ctx.shadowColor = 'rgba(0,0,0,.9)';
    ctx.shadowBlur = 20;
    for (let offset = -1; offset <= 1; offset += 1) {
      const idx = activeIdx + offset;
      if (idx < 0 || idx >= scene.lines.length) continue;
      const isActive = offset === 0;
      ctx.font = `${isActive ? 800 : 600} ${Math.round(width * (isActive ? 0.052 : 0.032))}px "Microsoft YaHei", "PingFang SC", sans-serif`;
      ctx.fillStyle = isActive ? '#ffffff' : 'rgba(240,235,255,.46)';
      if (isActive) {
        ctx.shadowColor = 'rgba(183,155,255,.72)';
        ctx.shadowBlur = 26;
      } else {
        ctx.shadowColor = 'rgba(0,0,0,.9)';
        ctx.shadowBlur = 14;
      }
      const linesForWrap = wrapTextLines(ctx, scene.lines[idx], maxW, 3);
      const lineH = Math.round(width * 0.062);
      const cy = baseY + offset * lineGap;
      let yy = cy - ((linesForWrap.length - 1) * lineH) / 2;
      for (const l of linesForWrap) {
        ctx.fillText(l, centerX, yy);
        yy += lineH;
      }
    }
    ctx.restore();
    // 句级进度细条，辅助确认当前句时长。
    const activeLine = timed[activeIdx];
    if (activeLine && activeLine.end > activeLine.start) {
      const p = Math.max(0, Math.min(1, (t - activeLine.start) / (activeLine.end - activeLine.start)));
      const barW = width * 0.28;
      const bx = (width - barW) / 2;
      const by = height - Math.round(height * 0.125);
      ctx.fillStyle = 'rgba(255,255,255,.16)';
      roundRectPath(ctx, bx, by, barW, 3, 2);
      ctx.fill();
      ctx.fillStyle = '#b79bff';
      roundRectPath(ctx, bx, by, Math.max(3, barW * p), 3, 2);
      ctx.fill();
    }
  }

  // 底部总进度条。
  ctx.fillStyle = 'rgba(255,255,255,.14)';
  ctx.fillRect(pad, height - Math.round(height * 0.045), width - pad * 2, 4);
  ctx.fillStyle = '#ff8fc7';
  const totalP = Math.max(0, Math.min(1, t / Math.max(0.1, duration)));
  ctx.fillRect(pad, height - Math.round(height * 0.045), (width - pad * 2) * totalP, 4);

  // 段落切换首帧轻微暗场过渡。
  const sinceStart = t - (scene.start || 0);
  if (transitions && sinceStart >= 0 && sinceStart < 0.28) {
    ctx.fillStyle = `rgba(0,0,0,${(1 - sinceStart / 0.28) * 0.32})`;
    ctx.fillRect(0, 0, width, height);
  }
}

function wrapTextLines(ctx, text, maxWidth, maxLines) {
  const chars = Array.from(String(text || ''));
  const lines = [];
  let cur = '';
  for (const ch of chars) {
    const test = cur + ch;
    if (ctx.measureText(test).width > maxWidth && cur) {
      lines.push(cur);
      cur = ch;
      if (lines.length >= maxLines) break;
    } else {
      cur = test;
    }
  }
  if (cur && lines.length < maxLines) lines.push(cur);
  return lines.length ? lines : [''];
}

function drawImageCover(ctx, img, dx, dy, dw, dh) {
  // 按 cover 语义裁切，避免图片变形。
  const boxRatio = dw / dh;
  const imgRatio = img.naturalWidth / img.naturalHeight;
  let sw = img.naturalWidth;
  let sh = img.naturalHeight;
  let sx = 0;
  let sy = 0;
  if (imgRatio > boxRatio) {
    sw = img.naturalHeight * boxRatio;
    sx = (img.naturalWidth - sw) / 2;
  } else {
    sh = img.naturalWidth / boxRatio;
    sy = (img.naturalHeight - sh) / 2;
  }
  ctx.drawImage(img, sx, sy, sw, sh, dx, dy, dw, dh);
}

function blobToDataURL(blob) {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result || ''));
    reader.onerror = () => reject(new Error('无法读取录制的视频数据'));
    reader.readAsDataURL(blob);
  });
}

// renderMvVideo 在浏览器内按真实音频播放节奏逐帧绘制并录制为可直接播放的视频文件。
// 返回 { dataUrl, mime, ext, duration, size }。
export async function renderMvVideo({
  scenes,
  images = [],
  audioUrl,
  title = '音乐MV',
  width = 1280,
  height = 720,
  fps = 30,
  onProgress = () => {},
} = {}) {
  if (!scenes || !scenes.length) throw new Error('没有可渲染的 MV 分镜');
  if (!audioUrl) throw new Error('缺少歌曲音频地址');
  if (typeof MediaRecorder === 'undefined') throw new Error('当前浏览器不支持视频录制');
  const mime = pickVideoMime();
  if (!mime) throw new Error('当前浏览器不支持可用的视频编码');

  const imgItems = normalizeImageItems(images);
  const loaded = await Promise.all(imgItems.map((item) => loadImageSafe(imageSrcOf(item))));

  const audio = new Audio();
  audio.preload = 'auto';
  audio.src = audioUrl;
  audio.crossOrigin = 'anonymous';
  await new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('音频加载超时，无法渲染视频')), 15000);
    audio.onloadedmetadata = () => { clearTimeout(timer); resolve(); };
    audio.onerror = () => { clearTimeout(timer); reject(new Error('音频加载失败，无法渲染视频')); };
    audio.load();
  });
  let duration = Number(audio.duration);
  if (!Number.isFinite(duration) || duration <= 0) duration = Number(scenes[scenes.length - 1].end) || 0;
  if (!duration || duration <= 0) throw new Error('无法确定音频时长，不能渲染视频');

  // 音频实际时长可能与时间轴略有差异：末幕延展到真实结尾，越界时间夹紧。
  const workScenes = scenes.map((s, i) => ({
    ...s,
    lines: [...(s.lines || [])],
    timedLines: (s.timedLines || []).map((l) => ({ ...l })),
    start: Math.max(0, Math.min(Number(s.start) || 0, duration)),
    end: Math.max(0, Math.min(Number(s.end) || duration, duration)),
    imageIndex: s.imageIndex != null ? s.imageIndex : (imgItems.length ? i % imgItems.length : -1),
  }));
  for (let i = 0; i < workScenes.length; i++) {
    if (i === 0) workScenes[i].start = 0;
    if (i < workScenes.length - 1) {
      workScenes[i].end = Math.max(workScenes[i].start + 0.05, workScenes[i + 1].start);
    } else {
      workScenes[i].end = Math.max(workScenes[i].start + 0.05, duration);
    }
  }

  const canvas = document.createElement('canvas');
  canvas.width = width;
  canvas.height = height;
  const ctx = canvas.getContext('2d', { alpha: false });
  ctx.fillStyle = '#07060c';
  ctx.fillRect(0, 0, width, height);

  const AudioCtx = window.AudioContext || window.webkitAudioContext;
  const audioCtx = new AudioCtx();
  const source = audioCtx.createMediaElementSource(audio);
  const dest = audioCtx.createMediaStreamDestination();
  source.connect(dest);
  source.connect(audioCtx.destination);
  try { await audioCtx.resume(); } catch { /* 由 play() 失败统一提示 */ }

  const stream = canvas.captureStream(fps);
  for (const track of dest.stream.getAudioTracks()) stream.addTrack(track);
  const recorder = new MediaRecorder(stream, {
    mimeType: mime,
    videoBitsPerSecond: 1_500_000,
    audioBitsPerSecond: 128_000,
  });
  const chunks = [];
  recorder.ondataavailable = (e) => { if (e.data && e.data.size) chunks.push(e.data); };
  const stopped = new Promise((resolve) => { recorder.onstop = resolve; });

  let raf = 0;
  let finished = false;
  let finishPromise = null;
  const draw = () => {
    const t = Math.max(0, Math.min(duration, Number(audio.currentTime) || 0));
    drawMvFrame(ctx, {
      width, height, title, scenes: workScenes, images: loaded,
      t, duration, transitions: true,
    });
    onProgress(Math.min(0.98, t / duration), `${formatClock(t)} / ${formatClock(duration)}`);
    if (!finished) raf = requestAnimationFrame(draw);
  };

  const finish = (reason) => {
    if (finishPromise) return finishPromise;
    finished = true;
    finishPromise = (async () => {
      cancelAnimationFrame(raf);
      drawMvFrame(ctx, {
        width, height, title, scenes: workScenes, images: loaded,
        t: duration, duration, transitions: false,
      });
      try { if (recorder.state !== 'inactive') recorder.stop(); } catch { /* ignore */ }
      await stopped;
      try { audio.pause(); } catch { /* ignore */ }
      for (const track of stream.getTracks()) track.stop();
      try { await audioCtx.close(); } catch { /* ignore */ }
      if (reason === 'error') throw new Error('音频播放中断，视频录制失败');
    })();
    return finishPromise;
  };
  audio.onended = () => { finish('ended').catch(() => {}); };
  audio.onerror = () => { finish('error').catch(() => {}); };

  recorder.start(1000);
  draw();
  const startedAt = Date.now();
  try {
    await audio.play();
  } catch (err) {
    await finish('error').catch(() => {});
    throw new Error('浏览器阻止了音频播放，无法同步录制视频：请允许本页自动播放后重试');
  }

  // 等录制自然收尾；同时兜底防止 ended 事件缺失。
  await new Promise((resolve, reject) => {
    const timer = setInterval(async () => {
      if (finishPromise) {
        clearInterval(timer);
        try { await finishPromise; resolve(); } catch (e) { reject(e); }
        return;
      }
      if (audio.ended || Date.now() - startedAt > (duration + 30) * 1000) {
        clearInterval(timer);
        try { await finish(audio.ended ? 'ended' : 'timeout'); resolve(); } catch (e) { reject(e); }
      }
    }, 200);
  });

  const blob = new Blob(chunks, { type: mime.split(';')[0] || 'video/webm' });
  if (!blob.size) throw new Error('录制的视频为空，请重试');
  const dataUrl = await blobToDataURL(blob);
  const ext = mime.includes('mp4') ? '.mp4' : '.webm';
  onProgress(1, '视频已生成');
  return { dataUrl, mime, ext, duration, size: blob.size };
}