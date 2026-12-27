// node-defs.js：单一职责通用节点定义（ComfyUI 式）。
// 每个节点只做一件事；模型选择完全来自外部 /api/models，不硬编码任何模型配置。
// 节点分类只按内容类型：模型 / 文本 / 图像 / 音频（不设「歌词节点」分类）。

import {
  RATIO_PRESETS, ratioLabel, presetDimensions, ratioValue, parseRatioValue, probeImage,
  resizeImageToAspect, splitLongImage, stitchLongImage,
} from './image-ops.js';
import {
  parseLyricSections, planMvScenes, attachMvImages, normalizeImageItems, imageSrcOf,
  mvTagLabel, renderMvVideo, formatClock,
} from './mv.js';

export const CATEGORIES = {
  model: { label: '模型', color: '#ffb86b', icon: 'i-cpu' },
  persona: { label: '人设', color: '#c7a7ff', icon: 'i-user' },
  text: { label: '文本', color: '#6cc7ff', icon: 'i-text' },
  image: { label: '图像', color: '#ff8f6b', icon: 'i-image' },
  audio: { label: '音频', color: '#4fd1c5', icon: 'i-audio' },
  video: { label: '视频', color: '#ff7ac8', icon: 'i-video' },
};

export const TYPE_COLORS = {
  MODEL: '#ffb86b',
  PERSONAS: '#c7a7ff',
  TEXT: '#6cc7ff',
  STYLE: '#ff8fc7',
  LYRICS: '#b79bff',
  LYRIC_SPEC: '#5fd3a0',
  IMAGE: '#ff8f6b',
  IMAGE_LIST: '#ffb199',
  LONG_LAYOUT: '#d7a86e',
  NUMBER: '#8fb8ff',
  RATIO: '#c4a6ff',
  AUDIO: '#4fd1c5',
  TIMELINE: '#b5e36b',
  MV: '#ff7ac8',
  MV_SCENES: '#ffa6dc',
};

export const TYPE_LABELS = {
  MODEL: 'MODEL', PERSONAS: 'PERSONAS', TEXT: 'TEXT', STYLE: 'STYLE', LYRICS: 'LYRICS', LYRIC_SPEC: 'SPEC',
  IMAGE: 'IMAGE', IMAGE_LIST: 'IMAGE[]', LONG_LAYOUT: 'LAYOUT',
  NUMBER: 'NUMBER', RATIO: 'RATIO', AUDIO: 'AUDIO', TIMELINE: 'TIMELINE',
  MV: 'MV', MV_SCENES: 'MV_SCENES',
};

export const KIND_LABELS = {
  image: '图像模型', music: '音乐模型', tts: '语音模型', align: '对齐模型', chat: '文本模型',
};

export function kindLabel(kind) {
  return KIND_LABELS[kind] || (kind ? `${kind} 模型` : '未知模型');
}

// 类型兼容：TEXT 是文本族基类；STYLE/LYRICS/SPEC 可输入到 TEXT，TEXT 可输入到文本族端口。
export function typesCompatible(outType, inType) {
  if (outType === inType) return true;
  const textFamily = ['TEXT', 'STYLE', 'LYRICS', 'LYRIC_SPEC'];
  if (inType === 'TEXT' && textFamily.includes(outType)) return true;
  if (['STYLE', 'LYRICS', 'LYRIC_SPEC'].includes(inType) && outType === 'TEXT') return true;
  return false;
}

export function esc(v) {
  return String(v ?? '')
    .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
}

function val(node, key, fallback = '') {
  const x = node && node.data ? node.data[key] : undefined;
  return x === undefined || x === null ? fallback : x;
}

function fmtSec(sec) {
  const s = Math.max(0, Number(sec) || 0);
  const m = Math.floor(s / 60);
  const rest = s - m * 60;
  return `${String(m).padStart(2, '0')}:${rest.toFixed(1).padStart(4, '0')}`;
}

// 解析外部配置中的模型加载器当前方案 id（不硬编码任何模型 id）。
export function resolveLoaderSchemeId(nodeData, models, defaults) {
  const list = Array.isArray(models) ? models : [];
  const ids = new Set(list.map((m) => m.id));
  const explicit = nodeData && nodeData.schemeId ? String(nodeData.schemeId) : '';
  if (explicit) return explicit; // 显式选择即使失效也要报错，不静默替换
  const hint = nodeData && nodeData.kindHint ? String(nodeData.kindHint) : '';
  if (hint) {
    if (defaults && defaults[hint] && ids.has(defaults[hint])) return defaults[hint];
    const found = list.find((m) => m.kind === hint);
    if (found) return found.id;
    return '';
  }
  if (defaults && defaults.image && ids.has(defaults.image)) return defaults.image;
  return list[0] ? list[0].id : '';
}

function schemeById(models, id) {
  if (!id) return null;
  return (models || []).find((m) => m.id === id) || null;
}

// ============ 歌词排版 / 风格推导 / 模型输出清洗 ============

const LYRICS_TAG_MAP = {
  verse: 'verse', verse1: 'verse', verse2: 'verse', verse3: 'verse', 主歌: 'verse',
  chorus: 'chorus', chorus1: 'chorus', chorus2: 'chorus', 副歌: 'chorus', hook: 'chorus',
  bridge: 'bridge', 桥段: 'bridge', 过渡: 'bridge',
  outro: 'outro', 尾声: 'outro',
  intro: 'intro', 前奏: 'intro',
  interlude: 'interlude', 间奏: 'interlude',
  prechorus: 'prechorus', pre: 'prechorus', 预副歌: 'prechorus', 导歌: 'prechorus',
};

function normTagKey(raw) {
  let key = String(raw || '').toLowerCase().trim()
    .replace(/[\s_\-\/·]+/g, '')
    .replace(/[0-9]+$/g, '');
  if (key === 'pre') key = 'prechorus';
  return LYRICS_TAG_MAP[key] || null;
}

export function formatLyrics(raw) {
  let text = String(raw || '').replace(/\r\n?/g, '\n').replace(/```[a-zA-Z]*\n?/g, '').trim();
  if (!text) return { text: '', sections: [], lineCount: 0, charCount: 0 };
  const metaRe = /^\[(ti|ar|al|au|by|offset|re|ve|length)\s*:.*\]$/i;
  const timePrefix = /^(?:\[\d{1,3}:\d{2}(?:[.:]\d{1,3})?\])+\s*/;
  const tagLineRe = /^[\[【]([^\[\]【】]{1,26})[\]】]$/;

  let lines = text.split('\n').map((l) => l.replace(/^\uFEFF/, '').trim());
  lines = lines.filter((l) => !metaRe.test(l));
  lines = lines.map((l) => l.replace(timePrefix, '').trim());

  const hadTags = lines.some((l) => {
    const m = l.match(tagLineRe);
    return !!(m && normTagKey(m[1]));
  });

  const sections = [];
  if (hadTags) {
    let cur = null;
    for (const line of lines) {
      const m = line.match(tagLineRe);
      if (m) {
        const tag = normTagKey(m[1]);
        if (!tag) continue; // 丢弃未知括号元信息
        cur = { tag, lines: [] };
        sections.push(cur);
        continue;
      }
      if (!line) continue;
      if (!cur) continue; // 第一个结构标签前的标题等丢弃
      cur.lines.push(line);
    }
  } else {
    const blocks = [];
    let block = [];
    for (const line of lines) {
      if (!line) {
        if (block.length) { blocks.push(block); block = []; }
        continue;
      }
      const m = line.match(tagLineRe);
      if (m && !normTagKey(m[1])) continue;
      block.push(line);
    }
    if (block.length) blocks.push(block);
    if (blocks.length === 1) {
      const single = blocks.shift();
      const per = single.length <= 4 ? Math.max(1, single.length) : 4;
      for (let i = 0; i < single.length; i += per) blocks.push(single.slice(i, i + per));
    }
    const cycle = ['verse', 'chorus', 'verse', 'chorus', 'bridge', 'chorus'];
    blocks.forEach((b, i) => {
      const tag = cycle[i] || (i % 2 === 0 ? 'verse' : 'chorus');
      sections.push({ tag, lines: b });
    });
  }

  const kept = sections.filter((s) => s.lines.length > 0);
  if (!kept.length) {
    return { text: String(raw || '').trim(), sections: [], lineCount: 0, charCount: 0 };
  }
  const out = kept.map((s) => `[${s.tag}]\n${s.lines.join('\n')}`).join('\n\n');
  const allLines = kept.flatMap((s) => s.lines);
  return {
    text: out,
    sections: kept.map((s) => ({ tag: s.tag, lineCount: s.lines.length })),
    lineCount: allLines.length,
    charCount: allLines.join('').replace(/\s/g, '').length,
  };
}

export function cleanModelLyrics(raw) {
  let text = String(raw || '').replace(/\r\n?/g, '\n').replace(/```[a-zA-Z]*\n?/g, '').replace(/```/g, '').trim();
  let lines = text.split('\n').map((l) => l.trim());
  while (lines.length) {
    const first = lines[0];
    if (!first) { lines.shift(); continue; }
    const looksPreface = /^(好的|以下是|这是|当然|下面|歌词如下|为您|可以|希望|—|--)/.test(first)
      || /^[《【].*[》】]$/.test(first)
      || /^#/.test(first)
      || (/[：:]$/.test(first) && first.length < 32)
      || /^\[?(verse|chorus|主歌|副歌)/i.test(first) === false && /^(风格|主题|标题|歌名)[：:]/.test(first);
    if (looksPreface) { lines.shift(); continue; }
    break;
  }
  return lines.join('\n').trim();
}

const STYLE_PRESETS = [
  [/古风|国风|江湖|长安|水墨|仙侠|古筝/, '古风抒情，古筝与笛子编曲，温柔女声，清晰中文演唱, Chinese traditional pop ballad, guzheng and bamboo flute, warm female vocal, clear Mandarin singing'],
  [/摇滚|rock|乐队|电吉他/i, '流行摇滚，电吉他与鼓组，有力量的人声，清晰中文演唱, energetic Mandarin pop rock, electric guitar and drums, powerful vocal, clear Mandarin singing'],
  [/电子|舞曲|edm|disco|蹦迪/i, '电子舞曲，合成器律动，清亮女声，清晰中文演唱, upbeat electronic dance pop, synth groove, bright vocal, clear Mandarin singing'],
  [/说唱|rap|嘻哈/i, '中文说唱，律动鼓点，说唱与旋律人声结合, Mandarin hip-hop, rhythmic beats, rap and melodic vocal'],
  [/民谣|木吉他|吉他弹唱/, '民谣，木吉他编曲，自然温暖人声，清晰中文演唱, acoustic folk, warm natural vocal, clear Mandarin singing'],
  [/爵士|jazz|慵懒/i, '爵士流行，钢琴与贝斯，慵懒温柔人声，清晰中文演唱, jazzy pop, piano and bass, soft warm vocal, clear Mandarin singing'],
  [/治愈|温暖|温柔|晚安|摇篮|舒缓/, '温暖治愈流行，钢琴与弦乐，轻柔女声，清晰中文演唱, warm healing Mandarin pop, piano and strings, gentle female vocal, clear Mandarin singing'],
  [/悲伤|失恋|离别|孤独|泪/, '伤感流行抒情，钢琴与弦乐，细腻女声，清晰中文演唱, emotional Mandarin ballad, piano and strings, tender female vocal, clear Mandarin singing'],
  [/欢快|甜蜜|恋爱|夏日|阳光/, '明亮甜蜜流行，轻快节奏，元气女声，清晰中文演唱, bright sweet Mandarin pop, upbeat, cheerful female vocal, clear Mandarin singing'],
];

export function deriveStyle(styleInput, contextText, mode) {
  const manual = String(styleInput || '').trim();
  if (manual) return manual;
  const text = String(contextText || '');
  for (const [re, style] of STYLE_PRESETS) {
    if (re.test(text)) return style;
  }
  return mode === 'format'
    ? '流行抒情，人声演唱，清晰中文演唱，温暖钢琴与弦乐编曲, warm Mandarin pop vocal, clear singing, piano and strings'
    : '温暖流行抒情，钢琴与弦乐编曲，清晰女声演唱，副歌有记忆点, warm Mandarin pop ballad, piano and strings, clear female vocal, memorable chorus';
}

const LYRICS_SYSTEM_PROMPT = [
  '你是专业中文作词人。请只输出歌词正文，不要输出解释、标题、说明或 markdown 代码块。',
  '必须使用结构标签分段：[verse]、[chorus]、[bridge]、[outro] 各占一行。',
  '歌词必须适合人声演唱：有清晰押韵、有画面感、副歌有记忆点，通常包含主歌与副歌。',
  '如果用户在创作需求中明确指定了行数、段落数或篇幅，必须严格遵守该要求（例如只要求 4 行时，就只写 4 行正文，可只保留一段主歌和一段副歌）。',
  '不要写纯音乐或无人声器乐描述。',
].join('\n');

function buildLyricsPrompt(requirement, existing) {
  const parts = [];
  if (requirement) parts.push(`【创作需求】\n${requirement}`);
  if (existing) parts.push(`【已有歌词（可参考其主题、意象或句式进行改写与续写）】\n${existing}`);
  return `${parts.join('\n\n')}\n\n请据此创作一首完整的中文歌词：优先严格遵循【创作需求】中的行数、段落与篇幅要求；若需求未指定，默认 8 到 16 行，包含主歌和副歌。按 [verse] / [chorus] / [bridge] / [outro] 结构输出，只输出歌词正文。`;
}

// ============ 通用字段工厂 ============

function labelRow(label, tag = '') {
  return `<div class="field-label"><span>${esc(label)}</span>${tag ? `<span class="field-tag">${esc(tag)}</span>` : ''}</div>`;
}

function textField(node, key, label, { placeholder = '', hint = '', tag = '' } = {}) {
  return `<label class="field">${labelRow(label, tag)}<input class="input" type="text" data-field="${key}" value="${esc(val(node, key, ''))}" placeholder="${esc(placeholder)}" spellcheck="false">${hint ? `<span class="field-hint">${hint}</span>` : ''}</label>`;
}

function textareaField(node, key, label, { placeholder = '', rows = 3, hint = '', tag = '', minHeight = '' } = {}) {
  const style = minHeight ? ` style="min-height:${minHeight}px"` : '';
  return `<label class="field">${labelRow(label, tag)}<textarea class="input" data-field="${key}" rows="${rows}" placeholder="${esc(placeholder)}" spellcheck="false"${style}>${esc(val(node, key, ''))}</textarea>${hint ? `<span class="field-hint">${hint}</span>` : ''}</label>`;
}

function numberField(node, key, label, { placeholder = '', min = '', max = '', step = '', tag = '' } = {}) {
  const raw = val(node, key, '');
  return `<label class="field">${labelRow(label, tag)}<input class="input compact" type="number" data-field="${key}" value="${esc(raw)}" placeholder="${esc(placeholder)}" ${min !== '' ? `min="${min}"` : ''} ${max !== '' ? `max="${max}"` : ''} ${step !== '' ? `step="${step}"` : ''}></label>`;
}

function selectField(node, key, label, options, { rerender = false, tag = '' } = {}) {
  const cur = String(val(node, key, ''));
  const opts = options.map((o) => `<option value="${esc(o.value)}"${String(o.value) === cur ? ' selected' : ''}>${esc(o.label)}</option>`).join('');
  return `<label class="field">${labelRow(label, tag)}<select class="input" data-field="${key}"${rerender ? ' data-rerender="1"' : ''}>${opts}</select></label>`;
}

// ============ 统一人设库（预设外观人设 + Lunar_Harness 自定义角色） ============
// 独立「人设库」节点负责从统一库中勾选本次工作流参演角色，输出 PERSONAS 人设表；
// 图像生成 / MV 分镜规划 / MV 分镜画面通过连线自动使用对应人设，支持同一工作流多角色演绎。

function personaListFrom(value) {
  if (!value) return [];
  const list = Array.isArray(value) ? value : (Array.isArray(value.personas) ? value.personas : []);
  return list.filter((p) => p && typeof p === 'object' && p.id != null && String(p.id) !== '');
}

function personaAliases(persona) {
  const out = [];
  const seen = new Set();
  const add = (raw) => {
    const s = String(raw ?? '').trim().toLowerCase();
    if (!s || seen.has(s)) return;
    seen.add(s);
    out.push(s);
  };
  add(persona.name);
  add(persona.fullName);
  const m = String(persona.fullName || '').match(/^(.*?)[（(](.*?)[）)]/);
  if (m) { add(m[1]); add(m[2]); }
  return out;
}

function personaMentionedIn(persona, text) {
  const hay = String(text || '').toLowerCase();
  if (!hay) return false;
  return personaAliases(persona).some((alias) => alias && hay.includes(alias));
}

// 为一幕/一张画面选择人设：
// - 文本中出现角色名（含正式名/别名）时，使用被点名的角色（可同时命中多位，组成同框群像）；
// - 未点名且只选了一位：自动用于全部画面；
// - 未点名且选了多位：cycle=true 时按分镜序号轮换演绎，否则全部入画。
function pickPersonasForText(cast, text, { index = 0, cycle = false } = {}) {
  const list = Array.isArray(cast) ? cast : [];
  if (!list.length) return [];
  const matched = list.filter((p) => personaMentionedIn(p, text));
  if (matched.length) return matched;
  if (list.length === 1) return [list[0]];
  if (cycle) {
    const i = ((Math.trunc(Number(index) || 0) % list.length) + list.length) % list.length;
    return [list[i]];
  }
  return list;
}

function personaPromptText(persona) {
  if (!persona) return '';
  const parts = [`【人设库 · ${persona.name}】保持角色外观与服装一致`];
  const appearance = String(persona.appearance || '').trim();
  const outfit = String(persona.outfit || '').trim();
  if (appearance) parts.push(`基础外观：${appearance}`);
  if (outfit) parts.push(`默认服装：${outfit}`);
  return parts.join('；');
}

function personaPromptTexts(personas) {
  return (Array.isArray(personas) ? personas : []).map(personaPromptText).filter(Boolean).join('；');
}

function selectedPersonaIds(node, personas) {
  if (Array.isArray(node?.data?.personaIds)) return node.data.personaIds.map(String);
  const first = Array.isArray(personas) ? personas.find((p) => p && p.id != null) : null;
  return first ? [String(first.id)] : [];
}

function personaLibraryField(node, opts) {
  const personas = Array.isArray(opts?.personas) ? opts.personas : [];
  const selected = new Set(selectedPersonaIds(node, personas));
  const presets = personas.filter((p) => p.source !== 'custom' && p.preset !== false);
  const customs = personas.filter((p) => p.source === 'custom' || p.preset === false);
  const optionHtml = (p) => {
    const id = String(p.id);
    const isCustom = p.source === 'custom' || p.preset === false;
    const meta = String(p.summary || '').replace(/^(自定义角色|预设外观)\s*·?\s*/, '');
    return `<label class="persona-option${selected.has(id) ? ' checked' : ''}" title="${esc([p.name, p.fullName, p.summary].filter(Boolean).join(' · '))}">
      <input type="checkbox" data-multi-field="personaIds" value="${esc(id)}"${selected.has(id) ? ' checked' : ''}>
      <span class="po-main"><span class="po-name">${esc(p.name)}</span><span class="po-meta">${esc(meta)}</span></span>
      <span class="po-badge${isCustom ? ' custom' : ''}">${isCustom ? '自定义' : '预设'}</span>
    </label>`;
  };
  const parts = [];
  if (opts?.personasError) parts.push(`<div class="field-warn err">${esc(opts.personasError)}</div>`);
  if (opts?.personasCustomError) parts.push(`<div class="field-warn">${esc(opts.personasCustomError)}</div>`);
  if (!personas.length) {
    if (!opts?.personasError) parts.push('<div class="field-warn">人设库为空：请检查角色外观提示词库与 Lunar_Harness 角色库。</div>');
  } else {
    parts.push(`<div class="field-label"><span>参演人设</span><span class="field-tag">已选 ${selected.size} / ${personas.length}</span></div>`);
    parts.push(`<div class="persona-picker" data-persona-picker>
      <div class="persona-group"><div class="persona-group-title"><span>预设外观人设</span><em>${presets.length}</em></div>${presets.map(optionHtml).join('') || '<div class="persona-empty">暂无预设人设</div>'}</div>
      <div class="persona-group"><div class="persona-group-title"><span>自定义人设</span><em>${customs.length}</em></div>${customs.map(optionHtml).join('') || '<div class="persona-empty">在 Lunar_Harness 中创建自定义角色后会显示在这里</div>'}</div>
    </div>`);
  }
  parts.push(`<div class="btn-row"><button class="btn tiny ghost" type="button" data-action="refresh-personas"><svg><use href="#i-refresh"/></svg>刷新角色库</button></div>`);
  return parts.join('');
}

// 旧版节点内置 personaId 的兼容兜底：仅在没有接入独立「人设库」节点时生效。
async function resolveLegacyNodePersona(ctx, node) {
  const id = String(val(node, 'personaId', '')).trim();
  if (!id) return null;
  let data;
  try {
    data = await ctx.api.personas();
  } catch (err) {
    throw new Error(`读取统一人设库失败：${err && err.message ? err.message : err}`);
  }
  const personas = Array.isArray(data?.personas) ? data.personas : [];
  const persona = personas.find((p) => String(p.id) === id);
  if (!persona) throw new Error(`统一人设库中未找到人设「${id}」，请在「人设库」节点中重新选择`);
  return persona;
}

// 解析绘制节点可用的人设表：优先使用连入的 PERSONAS 输入，其次使用分镜自带的 cast，最后兼容旧版节点字段。
async function resolveNodeCast(ctx, node, inputs) {
  if (inputs && inputs.personas !== undefined && inputs.personas !== null) {
    const cast = personaListFrom(inputs.personas);
    if (!cast.length) throw new Error('「人设库」节点输出为空：请至少勾选一个人设并重新运行「人设库」节点');
    return cast;
  }
  const sceneCast = personaListFrom(inputs?.scenes && inputs.scenes.cast);
  if (sceneCast.length) return sceneCast;
  const legacy = await resolveLegacyNodePersona(ctx, node);
  return legacy ? [legacy] : [];
}

function scenePersonaText(scene) {
  const lines = Array.isArray(scene?.lines) ? scene.lines.map((l) => (typeof l === 'string' ? l : (l?.text || ''))).join('\n') : '';
  return [scene?.prompt, scene?.shot, scene?.motion, scene?.tagLabel, lines].filter(Boolean).join('\n');
}

function previewInput(node, opts, port) {
  const live = opts && typeof opts.liveInput === 'function' ? opts.liveInput(port) : { connected: false, value: null };
  if (live && live.connected && live.value !== null && live.value !== undefined) return live.value;
  return node.result && node.result.outputs ? (node.result.outputs[port] ?? null) : null;
}

function modelConnectionNote(opts, wantKind) {
  const connected = opts.connected && opts.connected.has('model');
  const scheme = opts.connectedModelScheme || null;
  if (!connected) {
    return `<div class="field-warn">未连接「模型加载器」节点。请把模型加载器的 MODEL 输出连到本节点的模型输入。</div>`;
  }
  if (!scheme) {
    return `<div class="field-note">已连接模型端口；运行上游「模型加载器」后生效。</div>`;
  }
  if (wantKind && scheme.kind !== wantKind) {
    return `<div class="field-warn">当前连接的是「${esc(scheme.name)}」（${esc(kindLabel(scheme.kind))}），此节点需要${esc(kindLabel(wantKind))}。</div>`;
  }
  // 能力标签只在「模型加载器」展示一次；下游节点仅显示所选模型名，不重复拼接能力说明。
  return `<div class="field-note">模型：<strong>${esc(scheme.name)}</strong></div>`;
}

function emptyPreview(icon, text) {
  return `<div class="preview-empty"><svg><use href="#${icon}"/></svg><span>${esc(text)}</span></div>`;
}

// 自定义全宽音频播放器：原生 <audio> 隐藏保留（兼容 duration/readyState 探测与时间轴联动），
// 可见控件由 main.js 事件委托驱动，进度条随容器宽度自适应，不截断、不溢出。
function audioPlayerHtml({ url, name = '', path = '', duration = 0, withFileRow = false } = {}) {
  const dur = Number(duration) || 0;
  const meta = [name || '音频', dur ? `${Math.round(dur)}s` : ''].filter(Boolean).join(' · ');
  return `<div class="audio-preview" data-audio-player>
    ${withFileRow ? `<div class="audio-file-row"><svg><use href="#i-wave"/></svg><span class="af-name" title="${esc(path || url)}">${esc(meta)}</span></div>` : ''}
    <audio class="ap-audio-el" preload="metadata" src="${esc(url)}" data-duration="${dur || ''}"></audio>
    <div class="ap-controls">
      <button class="ap-btn" type="button" data-audio-toggle aria-label="播放 / 暂停" title="播放 / 暂停">
        <svg class="ap-icon i-play"><use href="#i-play"/></svg>
        <svg class="ap-icon i-pause"><use href="#i-pause"/></svg>
      </button>
      <input class="ap-seek" type="range" data-audio-seek min="0" max="1000" step="1" value="0" aria-label="播放进度">
      <span class="ap-time" data-audio-time>00:00/${dur ? formatClock(dur) : '--:--'}</span>
    </div>
  </div>`;
}

// ============ 各节点定义 ============

const defs = {};

// —— 模型节点 ——
// 模型方案选择器单独产出，由 leading() 放进输出端口左侧槽位；字段区只负责告警、装载/卸载操作与能力标签。
function modelLoaderParts(node, opts) {
  const models = opts.models || [];
  const defaults = opts.defaults || {};
  const config = opts.config || {};
  const explicit = node.data && node.data.schemeId ? String(node.data.schemeId) : '';
  const id = resolveLoaderSchemeId(node.data, models, defaults);
  const scheme = schemeById(models, id);
  let warnsHtml = '';
  if (!models.length) {
    warnsHtml += `<div class="field-warn err">模型配置中没有可用模型。请检查 <code>${esc(config.path || 'local_data/config/models.yaml')}</code> 后点击「刷新配置」。</div>`;
  }
  if (explicit && !scheme) {
    warnsHtml += `<div class="field-warn err">已选方案「${esc(explicit)}」已从外部配置中移除，请重新选择一个可用模型。</div>`;
  }
  // 分组下拉：完全由外部配置动态生成
  const groups = [
    ['image', '图像模型'], ['music', '音乐模型'], ['tts', '语音模型'], ['align', '对齐模型'], ['chat', '文本模型'],
  ];
  const used = new Set();
  let optionsHtml = '';
  if (!models.length) optionsHtml += `<option value="">暂无可用模型</option>`;
  if (explicit && !scheme) optionsHtml += `<option value="${esc(explicit)}" selected>${esc(explicit)}（已从外部配置移除）</option>`;
  for (const [kind, label] of groups) {
    const items = models.filter((m) => m.kind === kind);
    if (!items.length) continue;
    items.forEach((m) => used.add(m.id));
    optionsHtml += `<optgroup label="${esc(label)}">` + items.map((m) =>
      `<option value="${esc(m.id)}"${m.id === id ? ' selected' : ''}>${esc(m.name)}</option>`).join('') + `</optgroup>`;
  }
  const others = models.filter((m) => !used.has(m.id));
  if (others.length) {
    optionsHtml += `<optgroup label="其它模型">` + others.map((m) =>
      `<option value="${esc(m.id)}"${m.id === id ? ' selected' : ''}>${esc(m.name)}（${esc(kindLabel(m.kind))}）</option>`).join('') + `</optgroup>`;
  }
  const schemeTitle = scheme ? scheme.name : (explicit || '模型方案');
  // 只放选择器本体，直接占据 MODEL 输出端口左侧的空槽位；标题作为无障碍标签与悬停提示。
  const controlHtml = `<select class="input model-scheme-select" data-field="schemeSelect" data-rerender="1" aria-label="模型方案" title="模型方案 · ${esc(schemeTitle)}"${models.length ? '' : ' disabled'}>${optionsHtml}</select>`;
  return { models, config, scheme, warnsHtml, controlHtml };
}

defs['model.loader'] = {
  category: 'model',
  title: '模型加载器',
  menuDesc: '从外部配置选择方案并装载模型',
  icon: 'i-cpu',
  width: 292,
  usesTask: false,
  inputs: [],
  outputs: [{ id: 'model', label: '模型', type: 'MODEL' }],
  leading(node, opts) {
    return modelLoaderParts(node, opts).controlHtml;
  },
  fields(node, opts) {
    const { models, config, scheme, warnsHtml } = modelLoaderParts(node, opts);
    const upstream = opts.upstream || {};
    let html = warnsHtml;
    if (scheme) {
      const live = scheme.live || {};
      const caps = scheme.capabilities || {};
      const capTags = [];
      if (caps.textToImage) capTags.push('文生图');
      if (caps.instructionEdit || caps.strength === false) capTags.push('指令编辑');
      else if (caps.imageToImage) capTags.push('图生图');
      if (caps.upscale) capTags.push('超分放大');
      if (caps.stream) capTags.push('流式生成');
      if (caps.vocal) capTags.push('人声演唱');
      if (scheme.kind === 'tts') capTags.push('语音合成');
      if (caps.voiceClone) capTags.push('声音克隆');
      if (caps.instruct && scheme.kind === 'tts') capTags.push('音色设计');
      if (caps.longText) capTags.push('长文本');
      if (caps.wavOnly) capTags.push('WAV 对齐');
      // 仅展示当前真实可执行的操作：已装载只给「卸载」，可装载只给「装载」。
      const canAct = !!(upstream.ready && live.available);
      let liveBtns = `<button class="btn tiny outline" type="button" data-action="refresh-models" title="重新读取 local_data/config/models.yaml 与 Lunar_Harness 清单"><svg><use href="#i-refresh"/></svg>刷新配置</button>`;
      if (canAct && live.loaded) {
        liveBtns += `<button class="btn tiny outline" type="button" data-action="unload-model" title="卸载此模型占用的槽位"><svg><use href="#i-close"/></svg>卸载</button>`;
      } else if (canAct) {
        liveBtns += `<button class="btn tiny outline" type="button" data-action="load-model" title="调用 Lunar_Harness 装载此模型"><svg><use href="#i-upload"/></svg>装载</button>`;
      }
      html += `<div class="model-actions">
        <div class="btn-row">${liveBtns}</div>
        ${capTags.length ? `<div class="cap-tags">${capTags.map((t) => `<span class="field-tag">${esc(t)}</span>`).join('')}</div>` : ''}
      </div>`;
    }
    if (config.error && models.length) {
      html += `<div class="field-warn">${esc(config.error)}</div>`;
    }
    return html;
  },
  async execute(ctx, node) {
    const payload = ctx.getModelsPayload();
    const id = resolveLoaderSchemeId(node.data, payload.models, payload.defaults);
    const scheme = schemeById(payload.models, id);
    if (!scheme) {
      throw new Error(id ? `模型方案「${id}」已不在模型配置中，请重新选择` : '模型配置中没有可用模型');
    }
    await ctx.api.loadModel(id);
    let refreshed = await ctx.refreshModels();
    let latest = schemeById(refreshed.models, id) || scheme;
    // 引擎槽位状态可能比 load 响应晚数毫秒更新，短暂轮询确保按钮与实时状态一致。
    for (let attempt = 0; attempt < 4 && !(latest.live && latest.live.loaded); attempt++) {
      await new Promise((resolve) => setTimeout(resolve, 180));
      refreshed = await ctx.refreshModels();
      latest = schemeById(refreshed.models, id) || scheme;
    }
    return {
      outputs: {
        model: {
          schemeId: latest.id,
          modelId: latest.loadId || latest.id,
          runtimeId: latest.loadId || latest.id,
          name: latest.name,
          kind: latest.kind,
          capabilities: latest.capabilities || {},
          params: latest.params || {},
        },
      },
      summary: `已装载 ${latest.name} · ${kindLabel(latest.kind)}`,
    };
  },
};

// —— 人设节点 ——
// 独立人设库节点：统一从「预设外观人设 + Lunar_Harness 自定义角色库」勾选本次工作流参演人设，
// 输出 PERSONAS 人设表给图像生成 / MV 分镜规划 / MV 分镜画面自动使用，支持多角色同台演绎。
defs['persona.library'] = {
  category: 'persona',
  title: '人设库',
  menuDesc: '勾选参演人设（预设 + 自定义），向下游绘制节点输出角色表',
  icon: 'i-user',
  width: 306,
  usesTask: false,
  inputs: [],
  outputs: [{ id: 'personas', label: '人设表', type: 'PERSONAS' }],
  fields(node, opts) {
    return personaLibraryField(node, opts);
  },
  async execute(ctx, node) {
    let data;
    try {
      data = await ctx.api.personas();
    } catch (err) {
      throw new Error(`读取统一人设库失败：${err && err.message ? err.message : err}`);
    }
    const all = Array.isArray(data?.personas) ? data.personas.filter((p) => p && p.id != null) : [];
    if (!all.length) throw new Error('人设库为空：未读取到预设外观人设或自定义角色');
    const selectedIds = selectedPersonaIds(node, all);
    if (!selectedIds.length) throw new Error('请至少勾选一位参演人设');
    const ordered = [];
    const missing = [];
    for (const id of selectedIds) {
      const found = all.find((p) => String(p.id) === id);
      if (found) {
        if (!ordered.some((p) => String(p.id) === String(found.id))) ordered.push(found);
      } else {
        missing.push(id);
      }
    }
    if (missing.length) {
      throw new Error(`人设库中未找到人设「${missing.join('、')}」：请刷新角色库，或确认 Lunar_Harness 自定义角色库可用`);
    }
    if (!ordered.length) throw new Error('请至少勾选一位参演人设');
    const presetCount = ordered.filter((p) => p.source !== 'custom' && p.preset !== false).length;
    const customCount = ordered.length - presetCount;
    return {
      outputs: {
        personas: {
          kind: 'persona_cast',
          personas: ordered,
          all,
          source: data.source || '',
          customSource: data.customSource || '',
        },
      },
      summary: `已选 ${ordered.length} 人：${ordered.map((p) => p.name).join('、')}${customCount ? `（含自定义 ${customCount}）` : presetCount ? `（预设 ${presetCount}）` : ''}`,
      meta: {
        personaIds: ordered.map((p) => String(p.id)),
        personaNames: ordered.map((p) => String(p.name)),
        presetCount,
        customCount,
      },
    };
  },
};

// —— 文本节点 ——
defs['text.input'] = {
  category: 'text',
  title: '文本输入',
  menuDesc: '输入 / 上传 / 读取文本素材',
  icon: 'i-text',
  width: 272,
  usesTask: false,
  inputs: [],
  outputs: [{ id: 'text', label: '文本', type: 'TEXT' }],
  fields(node) {
    return [
      textareaField(node, 'content', '文本内容', { placeholder: '输入提示词、歌词、创作需求或任意文本…', rows: 4, minHeight: 76 }),
      `<div class="btn-row">
        <button class="btn tiny outline" type="button" data-action="upload-text" title="上传 .txt / .md / .lrc 文本文件"><svg><use href="#i-upload"/></svg>上传文件</button>
        <button class="btn tiny outline" type="button" data-action="pick-library-text" title="从资源库文本素材载入"><svg><use href="#i-folder"/></svg>库中载入</button>
        <button class="btn tiny outline" type="button" data-action="save-text" title="把当前文本保存为资源库文件"><svg><use href="#i-export"/></svg>存入库</button>
      </div>`,
    ].join('');
  },
  async execute(ctx, node) {
    const text = String(node.data.content ?? '').trim();
    if (!text) throw new Error('文本内容不能为空，请填写文本或上传文本文件');
    return { outputs: { text }, summary: `${text.length} 字符 · ${text.split('\n').length} 行` };
  },
};

defs['text.merge'] = {
  category: 'text',
  title: '文本拼接',
  menuDesc: '把两路文本合并为一路',
  icon: 'i-text',
  width: 250,
  usesTask: false,
  inputs: [
    { id: 'a', label: '文本 A', type: 'TEXT' },
    { id: 'b', label: '文本 B', type: 'TEXT' },
  ],
  outputs: [{ id: 'text', label: '文本', type: 'TEXT' }],
  fields(node) {
    return `<label class="field">${labelRow('分隔符')}<input class="input compact" type="text" data-field="separator" value="${esc(val(node, 'separator', '\\n'))}" placeholder="\\n 表示换行"><span class="field-hint">支持字面量 \\n（换行）、\\t（制表符）或普通分隔文本。</span></label>`;
  },
  async execute(ctx, node, inputs) {
    const a = inputs.a !== undefined && inputs.a !== null ? String(inputs.a) : '';
    const b = inputs.b !== undefined && inputs.b !== null ? String(inputs.b) : '';
    if (!a.trim() && !b.trim()) throw new Error('请连接至少一路文本输入');
    const sep = String(node.data.separator ?? '\\n').replace(/\\n/g, '\n').replace(/\\t/g, '\t');
    const text = [a, b].filter((s) => s !== '').join(sep);
    return { outputs: { text }, summary: `${text.length} 字符` };
  },
};

defs['text.lyrics'] = {
  category: 'text',
  title: 'AI 作词',
  menuDesc: '连接文本模型 AI 写词，或连接已有歌词本地排版',
  icon: 'i-text',
  width: 288,
  usesTask: true,
  taskKind: 'lyrics',
  inputs: [
    { id: 'requirement', label: '需求描述', type: 'TEXT', optional: true },
    { id: 'lyrics', label: '已有歌词', type: 'TEXT', optional: true },
    { id: 'style', label: '风格氛围', type: 'STYLE', optional: true },
    { id: 'model', label: '文本模型', type: 'MODEL', optional: true },
  ],
  outputs: [
    { id: 'style', label: '风格氛围', type: 'STYLE' },
    { id: 'lyrics', label: '歌词文本', type: 'LYRICS' },
    { id: 'spec', label: '歌词设定', type: 'LYRIC_SPEC' },
  ],
  // 本节点只保留核心作词配置：需求/已有歌词/风格均由上游文本节点或连线输入；
  // 有文本模型即 AI 写词，无文本模型但有已有歌词则走本地排版。正常状态不渲染任何冗余控件。
  fields(node, opts) {
    const connected = opts.connected || new Set();
    const scheme = opts.connectedModelScheme || null;
    const warns = [];
    const modelConnected = connected.has('model');
    if (modelConnected && scheme && scheme.kind !== 'chat') {
      warns.push(`<div class="field-warn">已连接「${esc(scheme.name)}」是${esc(kindLabel(scheme.kind))}，AI 作词需要文本模型。</div>`);
    } else if (!modelConnected) {
      if (!connected.has('lyrics')) {
        warns.push('<div class="field-warn">连接文本模型可 AI 写词；未连接模型时请连接「已有歌词」进行本地排版。</div>');
      }
    } else if (scheme && scheme.kind === 'chat' && !connected.has('requirement') && !connected.has('lyrics')) {
      warns.push('<div class="field-warn">请连接创作需求描述或已有歌词文本。</div>');
    }
    return warns.join('');
  },
  async execute(ctx, node, inputs) {
    const requirement = String(inputs.requirement ?? '').trim();
    const existing = String(inputs.lyrics ?? '').trim();
    const styleInput = String(inputs.style ?? '').trim();
    const rawModel = inputs.model;
    const hasModel = !!(rawModel && typeof rawModel === 'object');
    if (!hasModel) {
      if (!existing) throw new Error('未连接文本模型时，请连接「已有歌词」文本进行本地排版');
      const formatted = formatLyrics(existing);
      if (!formatted.text) throw new Error('无法从所给已有歌词中解析出歌词');
      const style = deriveStyle(styleInput, existing, 'format');
      const spec = {
        mode: 'format', style,
        sections: formatted.sections,
        lineCount: formatted.lineCount,
        charCount: formatted.charCount,
        source: 'upstream',
      };
      return {
        outputs: { style, lyrics: formatted.text, spec: JSON.stringify(spec, null, 2) },
        summary: `已排版 ${formatted.sections.length} 段 · ${formatted.lineCount} 行 · 本地排版未调用模型`,
        meta: spec,
      };
    }
    const model = rawModel;
    if (model.kind !== 'chat') throw new Error(`当前连接的模型「${model.name || model.schemeId}」不是文本模型`);
    if (!requirement && !existing) throw new Error('请连接创作需求描述或已有歌词文本');
    const response = await ctx.api.runChat({
      taskId: ctx.taskId,
      modelId: model.schemeId,
      system: LYRICS_SYSTEM_PROMPT,
      prompt: buildLyricsPrompt(requirement, existing),
      label: 'AI 作词',
    });
    const cleaned = cleanModelLyrics(response.content);
    if (!cleaned) throw new Error('模型没有返回可用歌词，请稍后重试');
    const formatted = formatLyrics(cleaned);
    const lyrics = formatted.text || cleaned;
    const style = deriveStyle(styleInput, requirement || existing, 'ai');
    const spec = {
      mode: 'ai', style,
      sections: formatted.sections,
      lineCount: formatted.lineCount,
      charCount: formatted.charCount,
      modelId: model.schemeId,
      modelName: model.name,
      source: 'model',
    };
    return {
      outputs: { style, lyrics, spec: JSON.stringify(spec, null, 2) },
      summary: `已生成 ${formatted.lineCount} 行歌词 · ${formatted.sections.length} 段 · ${(response.meta?.elapsedMs / 1000 || 0).toFixed(1)}s`,
      meta: { ...spec, elapsedMs: response.meta?.elapsedMs },
    };
  },
};

defs['text.preview'] = {
  category: 'text',
  title: '文本预览',
  menuDesc: '以只读方式预览文本输出',
  icon: 'i-text',
  width: 272,
  usesTask: false,
  inputs: [{ id: 'text', label: '文本', type: 'TEXT' }],
  outputs: [],
  fields(node, opts) {
    const text = previewInput(node, opts, 'text');
    const content = text === null || text === undefined ? '' : String(text);
    if (!content) return emptyPreview('i-text', '连接文本输出并运行后，在这里预览歌词 / 设定 / 提示词。');
    return `<div class="text-preview">${esc(content)}</div><div class="preview-meta"><span>${content.length} 字符 · ${content.split('\n').length} 行</span></div>`;
  },
  async execute(ctx, node, inputs) {
    const text = inputs.text !== undefined && inputs.text !== null ? String(inputs.text) : '';
    if (!text.trim()) throw new Error('请连接文本输出，且上游节点已生成文本');
    return { outputs: { text }, summary: `${text.length} 字符 · ${text.split('\n').length} 行` };
  },
};

// —— 图像节点 ——
defs['image.source'] = {
  category: 'image',
  title: '图像素材',
  menuDesc: '从资源库选择或上传图像，输出画面、尺寸与宽高比',
  icon: 'i-image',
  width: 276,
  usesTask: false,
  previewZoom: true,
  inputs: [],
  outputs: [
    { id: 'image', label: '图像', type: 'IMAGE' },
    { id: 'width', label: '宽度', type: 'NUMBER' },
    { id: 'height', label: '高度', type: 'NUMBER' },
    { id: 'ratio', label: '宽高比', type: 'RATIO' },
  ],
  // 素材画面直接放在端口区左侧，与右侧输出端口并排，不再额外占一行缩略图。
  leading(node) {
    const url = String(val(node, 'url', ''));
    const name = String(val(node, 'name', ''));
    const path = String(val(node, 'path', ''));
    if (!url) {
      return `<div class="source-empty"><svg><use href="#i-image"/></svg><span>选择或上传图像</span></div>`;
    }
    return `<div class="preview-frame source-preview" data-preview-node="${esc(node.id)}" title="${esc(name || path || '图像素材')}">
      <img class="preview-img" src="${esc(url)}" alt="${esc(name || '图像素材')}" draggable="false" data-action="view-image" data-url="${esc(url)}" data-name="${esc(name || '图像素材')}" data-dims="">
      <span class="preview-zoom-ready preview-zoom-hint">滚轮缩放</span>
      <span class="preview-zoom-badge" data-zoom-badge>100%</span>
    </div>`;
  },
  fields(node) {
    const url = String(val(node, 'url', ''));
    return [`<div class="btn-row">
      <button class="btn tiny outline" type="button" data-action="pick-library-image"><svg><use href="#i-folder"/></svg>从资源库选择</button>
      <button class="btn tiny outline" type="button" data-action="upload-image"><svg><use href="#i-upload"/></svg>上传图片</button>
      ${url ? '<button class="btn tiny ghost" type="button" data-action="clear-asset">清除</button>' : ''}
    </div>`].join('');
  },
  async execute(ctx, node) {
    const url = String(node.data.url || '').trim();
    if (!url) throw new Error('请从资源库选择或上传一张图像素材');
    let probe;
    try { probe = await probeImage(url); }
    catch (e) { throw new Error(`读取图像尺寸失败：${e.message || e}`); }
    const ratio = probe.width / probe.height;
    return {
      outputs: {
        image: {
          url, path: String(node.data.path || ''), name: String(node.data.name || ''), kind: 'image', source: 'library',
          width: probe.width, height: probe.height, ratio,
        },
        width: probe.width,
        height: probe.height,
        ratio,
      },
      summary: `图像素材 · ${node.data.name || '已选择'} · ${probe.width}×${probe.height} · ${ratioLabel(probe.width, probe.height)}`,
    };
  },
};

defs['image.generate'] = {
  category: 'image',
  title: '图像生成',
  menuDesc: '通用采样：无参考图文生图，有参考图图生图/编辑',
  icon: 'i-image',
  width: 288,
  usesTask: true,
  taskKind: 'image',
  inputs: [
    { id: 'model', label: '模型', type: 'MODEL' },
    { id: 'prompt', label: '画面描述', type: 'TEXT' },
    { id: 'personas', label: '人设库', type: 'PERSONAS', optional: true },
    { id: 'image', label: '参考图', type: 'IMAGE', optional: true },
    { id: 'width', label: '宽度', type: 'NUMBER', optional: true },
    { id: 'height', label: '高度', type: 'NUMBER', optional: true },
  ],
  outputs: [
    { id: 'image', label: '图像', type: 'IMAGE' },
    { id: 'width', label: '宽度', type: 'NUMBER' },
    { id: 'height', label: '高度', type: 'NUMBER' },
    { id: 'ratio', label: '宽高比', type: 'RATIO' },
  ],
  fields(node, opts) {
    const connected = opts.connected || new Set();
    const scheme = opts.connectedModelScheme || null;
    const note = modelConnectionNote(opts, 'image');
    // 未连接有效图像模型时不渲染任何无法生效的参数控件。
    if (!scheme || scheme.kind !== 'image') return note;
    const caps = scheme.capabilities || {};
    const parts = [note];
    if (!connected.has('prompt')) parts.push(`<div class="field-warn">请连接画面描述（文本）输入。</div>`);
    const hasRef = connected.has('image');
    const allowStrength = hasRef && caps.strength === true;
    const allowNegative = caps.negativePrompt !== false;
    const allowSize = caps.widthHeight !== false;
    const allowSteps = caps.steps !== false;
    const allowSeed = caps.seed !== false;
    const widthConnected = connected.has('width');
    const heightConnected = connected.has('height');

    if (allowNegative) {
      parts.push(textareaField(node, 'negativePrompt', '负面提示词（可选）', {
        placeholder: '不希望出现的元素，如：模糊、畸形、多余手指、文字水印…',
        rows: 4, minHeight: 88,
        hint: '标准多行输入：支持换行书写多条排除项；模型支持时才会随请求发送。',
      }));
    }
    if (allowSize) {
      if (widthConnected && heightConnected) {
        parts.push(`<div class="field-note">宽度与高度由上游连线提供。</div>`);
      } else if (widthConnected) {
        parts.push(numberField(node, 'height', '高度', { placeholder: '模型默认', min: 64, max: 4096, step: 64 }));
        parts.push(`<div class="field-note">宽度由上游连线提供。</div>`);
      } else if (heightConnected) {
        parts.push(numberField(node, 'width', '宽度', { placeholder: '模型默认', min: 64, max: 4096, step: 64 }));
        parts.push(`<div class="field-note">高度由上游连线提供。</div>`);
      } else {
        parts.push(`<div class="field-row">
          ${numberField(node, 'width', '宽度', { placeholder: '模型默认', min: 64, max: 4096, step: 64 })}
          ${numberField(node, 'height', '高度', { placeholder: '模型默认', min: 64, max: 4096, step: 64 })}
        </div>`);
      }
    }
    if (allowSteps || allowSeed) {
      const bits = [];
      if (allowSteps) bits.push(numberField(node, 'steps', '采样步数', { placeholder: '模型默认', min: 1, max: 200, step: 1 }));
      if (allowSeed) bits.push(numberField(node, 'seed', '随机种子', { placeholder: '-1 随机', step: 1 }));
      parts.push(bits.length === 1 ? bits[0] : `<div class="field-row">${bits.join('')}</div>`);
    }
    if (allowStrength) {
      const strengthVal = Number(val(node, 'strength', 0.55));
      const safeStrength = Number.isFinite(strengthVal) ? strengthVal : 0.55;
      parts.push(`<div class="field">
        <div class="field-label"><span>重绘强度</span><span class="field-tag">参考图已连接</span></div>
        <div class="range-line">
          <input type="range" data-field="strength" min="0.1" max="0.95" step="0.05" value="${safeStrength}">
          <span class="range-val" data-range-for="strength">${safeStrength.toFixed(2)}</span>
        </div>
        <span class="field-hint">连接参考图后生效；数值越高变化越大（0.3–0.7 常用）。</span>
      </div>`);
    } else if (hasRef && (caps.instructionEdit || caps.strength === false)) {
      parts.push(`<div class="field-note">指令编辑：连接参考图后按画面描述直接修改参考图。</div>`);
    }
    parts.push(`<div class="field-note">只输出 IMAGE，请连接到独立「图像预览」节点查看图片。</div>`);
    return parts.join('');
  },
  async execute(ctx, node, inputs) {
    const model = inputs.model;
    if (!model) throw new Error('缺少模型输入：请连接「模型加载器」并先运行');
    if (model.kind !== 'image') throw new Error(`当前连接的模型「${model.name || model.schemeId}」不是图像模型`);
    const caps = model.capabilities || {};
    const rawPrompt = String(inputs.prompt ?? '').trim();
    if (!rawPrompt) throw new Error('画面描述不能为空：请连接文本节点并填写描述');
    const cast = await resolveNodeCast(ctx, node, inputs);
    const chosen = cast.length ? pickPersonasForText(cast, rawPrompt, { cycle: false }) : [];
    const personaText = personaPromptTexts(chosen);
    const prompt = personaText ? `${personaText}；画面描述：${rawPrompt}` : rawPrompt;
    const initVal = inputs.image;
    let initImage = '';
    if (initVal && initVal.url) {
      initImage = await ctx.api.urlToDataURL(initVal.url);
    }
    const payload = {
      taskId: ctx.taskId,
      modelId: model.schemeId,
      prompt,
      label: '图像生成',
    };
    if (caps.negativePrompt !== false) payload.negativePrompt = String(node.data.negativePrompt || '').trim();
    if (caps.widthHeight !== false) {
      payload.width = Number(inputs.width ?? node.data.width) || 0;
      payload.height = Number(inputs.height ?? node.data.height) || 0;
    }
    if (caps.steps !== false) payload.steps = Number(node.data.steps) || 0;
    if (caps.seed !== false) {
      payload.seed = node.data.seed === '' || node.data.seed === undefined || node.data.seed === null ? 0 : Number(node.data.seed);
    }
    payload.initImage = initImage;
    // 重绘强度：仅当确实传入参考图且模型方案显式声明 capabilities.strength=true 时才发送。
    if (initImage && caps.strength === true) payload.strength = Number(node.data.strength) || 0.55;
    const response = await ctx.api.runImage(payload);
    const img = response.image;
    if (!img || !img.url) throw new Error('图像生成接口没有返回图片');
    if (ctx.onArtifactCreated) ctx.onArtifactCreated();
    const elapsed = response.meta?.elapsedMs ? `${(response.meta.elapsedMs / 1000).toFixed(1)}s` : '';
    const ratio = img.width && img.height ? img.width / img.height : 0;
    return {
      outputs: {
        image: {
          url: img.url, path: img.path, name: img.name,
          width: img.width, height: img.height, mtime: img.mtime, kind: 'image',
        },
        width: img.width,
        height: img.height,
        ratio,
      },
      summary: `${img.width}×${img.height} · ${img.name}${chosen.length ? ` · 人设：${chosen.map((p) => p.name).join('、')}` : ''}${elapsed ? ` · ${elapsed}` : ''}`,
      meta: {
        ...response.meta,
        hasInit: !!initImage,
        personaId: chosen[0]?.id || '',
        personaName: chosen[0]?.name || '',
        personaIds: chosen.map((p) => String(p.id)),
        personaNames: chosen.map((p) => String(p.name)),
      },
    };
  },
};

// —— 画面比例预设（纯参数节点，无输入） ——
defs['size.preset'] = {
  category: 'image',
  title: '画面比例预设',
  menuDesc: '快捷输出常用宽高比与推荐宽高',
  icon: 'i-image',
  width: 252,
  usesTask: false,
  inputs: [],
  outputs: [
    { id: 'ratio', label: '宽高比', type: 'RATIO' },
    { id: 'width', label: '宽度', type: 'NUMBER' },
    { id: 'height', label: '高度', type: 'NUMBER' },
  ],
  fields(node) {
    const dims = presetDimensions(val(node, 'ratio', '1:1'), val(node, 'longEdge', 1024));
    return [
      selectField(node, 'ratio', '常用画面比例', RATIO_PRESETS.map((p) => ({ value: p.value, label: p.label })), { rerender: true }),
      selectField(node, 'longEdge', '基准长边', [
        { value: '512', label: '512 像素 · 快速草稿' },
        { value: '768', label: '768 像素 · 标准方图' },
        { value: '1024', label: '1024 像素 · 高清默认' },
        { value: '1536', label: '1536 像素 · 超清' },
      ], { rerender: true }),
      `<div class="field-note">当前推荐尺寸：<strong>${dims.width}×${dims.height}</strong>（${esc(val(node, 'ratio', '1:1'))}，8 像素对齐）</div>`,
      `<div class="field-hint">宽高比可接「按比例调整尺寸」；宽度 / 高度可接「图像生成」对应输入端口。</div>`,
    ].join('');
  },
  async execute(ctx, node) {
    const ratioKey = val(node, 'ratio', '1:1');
    const dims = presetDimensions(ratioKey, val(node, 'longEdge', 1024));
    return {
      outputs: { ratio: dims.ratio, width: dims.width, height: dims.height },
      summary: `${ratioKey} · ${dims.width}×${dims.height}`,
    };
  },
};

// —— 按指定比例调整画面尺寸（本地 Canvas 处理并存入资源库） ——
defs['image.resize'] = {
  category: 'image',
  title: '按比例调整尺寸',
  menuDesc: '按指定宽高比裁切/留白并缩放到目标长边',
  icon: 'i-image',
  width: 272,
  usesTask: false,
  previewZoom: true,
  inputs: [
    { id: 'image', label: '图像', type: 'IMAGE' },
    { id: 'ratio', label: '宽高比', type: 'RATIO', optional: true },
  ],
  outputs: [
    { id: 'image', label: '图像', type: 'IMAGE' },
    { id: 'width', label: '宽度', type: 'NUMBER' },
    { id: 'height', label: '高度', type: 'NUMBER' },
    { id: 'ratio', label: '宽高比', type: 'RATIO' },
  ],
  fields(node, opts) {
    const connected = opts.connected || new Set();
    const ratioConnected = connected.has('ratio');
    const parts = [];
    if (ratioConnected) {
      parts.push(`<div class="field-note">宽高比由上游连线提供。</div>`);
    } else {
      parts.push(selectField(node, 'ratio', '目标宽高比', RATIO_PRESETS.map((p) => ({ value: p.value, label: p.label })), { rerender: true }));
    }
    parts.push(numberField(node, 'longEdge', '基准长边（像素）', { placeholder: '1024', min: 64, max: 4096, step: 64 }));
    parts.push(selectField(node, 'fit', '画面适配方式', [
      { value: 'cover', label: 'cover · 居中裁切填满目标画幅' },
      { value: 'contain', label: 'contain · 完整保留画面并透明留白' },
    ], { rerender: true }));
    const out = node.result && node.result.outputs && node.result.outputs.image;
    if (out && out.url) {
      parts.push(`<div class="preview-frame" data-preview-node="${esc(node.id)}">
        <img class="preview-img" src="${esc(out.url)}" alt="${esc(out.name || '调整结果')}" draggable="false" data-action="view-image" data-url="${esc(out.url)}" data-name="${esc(out.name || '调整结果')}" data-dims="${esc(`${out.width}×${out.height}`)}">
        <span class="preview-zoom-ready preview-zoom-hint">滚轮缩放 · 点击看大图</span>
        <span class="preview-zoom-badge" data-zoom-badge>100%</span>
      </div>
      <div class="preview-meta"><span>${out.width}×${out.height} · ${esc(ratioLabel(out.width, out.height))}</span></div>`);
    } else {
      parts.push(emptyPreview('i-image', '连接图像输入并运行后，在这里预览调整尺寸后的画面。'));
    }
    return parts.join('');
  },
  async execute(ctx, node, inputs) {
    const img = inputs.image;
    if (!img || !img.url) throw new Error('请连接图像输入，且上游节点已生成图像');
    let ratio = 0;
    if (inputs.ratio !== undefined && inputs.ratio !== null && inputs.ratio !== '') ratio = parseRatioValue(inputs.ratio);
    if (!ratio) ratio = ratioValue(val(node, 'ratio', '1:1'));
    if (!ratio) throw new Error('宽高比无效：请连接宽高比输入或选择目标比例');
    const longEdgeRaw = Number(node.data.longEdge);
    const longEdge = Number.isFinite(longEdgeRaw) && longEdgeRaw > 0 ? longEdgeRaw : 1024;
    const fit = node.data.fit === 'contain' ? 'contain' : 'cover';
    const src = await ctx.api.urlToDataURL(img.url);
    const res = await resizeImageToAspect({ src, ratio, longEdge, fit });
    const saved = await ctx.api.saveImage(res.dataUrl, `比例调整-${ratioLabel(res.width, res.height)}`);
    if (!saved || !saved.entry || !saved.entry.url) throw new Error('保存调整后的图像到资源库失败');
    if (ctx.onArtifactCreated) ctx.onArtifactCreated();
    const outRatio = res.width / res.height;
    return {
      outputs: {
        image: {
          url: saved.entry.url, path: saved.entry.path, name: saved.entry.name,
          width: res.width, height: res.height, ratio: outRatio, kind: 'image',
        },
        width: res.width, height: res.height, ratio: outRatio,
      },
      summary: `${res.width}×${res.height} · ${ratioLabel(res.width, res.height)} · ${fit} · 已存资源库`,
      meta: { longEdge, fit, ratio, width: res.width, height: res.height },
    };
  },
};

// —— 超分放大（调用图像模型方案内置 ESRGAN 放大链） ——
defs['image.upscale'] = {
  category: 'image',
  title: '超分放大',
  menuDesc: '调用所选图像模型的内置超分链放大画面',
  icon: 'i-image',
  width: 268,
  usesTask: true,
  taskKind: 'image',
  inputs: [
    { id: 'model', label: '模型', type: 'MODEL' },
    { id: 'image', label: '图像', type: 'IMAGE' },
  ],
  outputs: [
    { id: 'image', label: '图像', type: 'IMAGE' },
    { id: 'width', label: '宽度', type: 'NUMBER' },
    { id: 'height', label: '高度', type: 'NUMBER' },
    { id: 'ratio', label: '宽高比', type: 'RATIO' },
  ],
  fields(node, opts) {
    const connected = opts.connected || new Set();
    const scheme = opts.connectedModelScheme || null;
    const note = modelConnectionNote(opts, 'image');
    const parts = [note];
    if (!scheme || scheme.kind !== 'image') return note;
    const caps = scheme.capabilities || {};
    if (caps.upscale === true) {
      const factor = Number(scheme.params?.upscaleFactor);
      parts.push(`<div class="field-note">放大倍率：<strong>${Number.isFinite(factor) && factor > 0 ? `×${factor}` : '模型内置'}</strong> · 由所选方案的外部配置声明，运行后结果自动存入资源库。</div>`);
    } else {
      parts.push(`<div class="field-warn">当前方案「${esc(scheme.name)}」未声明超分放大能力（capabilities.upscale）。请在 local_data/config/models.yaml 中为该模型开启后再使用。</div>`);
    }
    if (!connected.has('image')) {
      parts.push(`<div class="field-warn">请连接需要放大的图像输入。</div>`);
    }
    return parts.join('');
  },
  async execute(ctx, node, inputs) {
    const model = inputs.model;
    if (!model) throw new Error('缺少模型输入：请连接「模型加载器」并先运行');
    if (model.kind !== 'image') throw new Error(`当前连接的模型「${model.name || model.schemeId}」不是图像模型`);
    const caps = model.capabilities || {};
    if (caps.upscale !== true) throw new Error(`模型方案「${model.name || model.schemeId}」未声明超分放大能力（capabilities.upscale）`);
    const img = inputs.image;
    if (!img || !img.url) throw new Error('请连接图像输入，且上游节点已生成图像');
    const initImage = await ctx.api.urlToDataURL(img.url);
    const response = await ctx.api.runUpscale({
      taskId: ctx.taskId,
      modelId: model.schemeId,
      initImage,
      label: '超分放大',
    });
    const out = response.image;
    if (!out || !out.url) throw new Error('超分放大接口没有返回图片');
    if (ctx.onArtifactCreated) ctx.onArtifactCreated();
    const factor = Number(response.meta?.scale) || 4;
    const ratio = out.width && out.height ? out.width / out.height : 0;
    const elapsed = response.meta?.elapsedMs ? `${(response.meta.elapsedMs / 1000).toFixed(1)}s` : '';
    return {
      outputs: {
        image: {
          url: out.url, path: out.path, name: out.name,
          width: out.width, height: out.height, mtime: out.mtime, kind: 'image',
        },
        width: out.width, height: out.height, ratio,
      },
      summary: `${out.width}×${out.height} · ×${factor} 超分 · ${out.name}${elapsed ? ` · ${elapsed}` : ''}`,
      meta: response.meta,
    };
  },
};

// —— 长图裁剪：自动/手动拆分为符合单图尺寸的分块 ——
defs['image.long_split'] = {
  category: 'image',
  title: '长图裁剪',
  menuDesc: '自动等距或手动裁线，把长图拆成单图尺寸分块',
  icon: 'i-image',
  width: 296,
  usesTask: false,
  inputs: [{ id: 'image', label: '长图', type: 'IMAGE' }],
  outputs: [
    { id: 'tiles', label: '分块列表', type: 'IMAGE_LIST' },
    { id: 'layout', label: '裁剪布局', type: 'LONG_LAYOUT' },
  ],
  fields(node, opts) {
    const mode = val(node, 'mode', 'auto') === 'manual' ? 'manual' : 'auto';
    const cuts = Array.isArray(node.data.manualCutsPct)
      ? node.data.manualCutsPct.map((v) => Number(v)).filter((v) => Number.isFinite(v) && v > 0 && v < 100).sort((a, b) => a - b)
      : [];
    const parts = [
      selectField(node, 'mode', '裁剪方式', [
        { value: 'auto', label: '自动裁剪 · 按单图边长上限等距切片' },
        { value: 'manual', label: '手动裁剪 · 自定义水平切线' },
      ], { rerender: true }),
      selectField(node, 'maxEdge', '单图边长上限', [
        { value: '512', label: '512 像素 · 低显存 / 快速' },
        { value: '768', label: '768 像素 · 均衡' },
        { value: '1024', label: '1024 像素 · 高清' },
      ], { rerender: true }),
    ];
    if (mode === 'manual') {
      const cutsText = cuts.length ? `已设置 ${cuts.length} 条切线：${cuts.map((p) => `${p}%`).join(' / ')}` : '尚未设置切线（点击下方按钮打开裁剪编辑器）';
      parts.push(`<div class="field-note">${esc(cutsText)}</div>`);
      parts.push(`<div class="btn-row"><button class="btn tiny outline" type="button" data-action="edit-long-crop"><svg><use href="#i-crop"/></svg>打开手动裁剪</button></div>`);
      parts.push(`<div class="field-hint">在裁剪编辑器中拖动水平切线，把长图拆成每块高度不超过上限的小图。</div>`);
    } else {
      parts.push(`<div class="field-hint">宽度超过单图上限时自动等比缩小到上限宽度，再按高度等距切片；末块可略矮。</div>`);
    }
    const out = node.result && node.result.outputs;
    if (out && Array.isArray(out.tiles) && out.tiles.length) {
      parts.push(`<div class="tile-grid">${out.tiles.map((t) => `<div class="tile-card" title="第 ${Number(t.index) + 1} 块 · ${t.width}×${t.height}">
        <img src="${esc(t.dataUrl || t.url || '')}" alt="分块 ${Number(t.index) + 1}" draggable="false">
        <span>#${Number(t.index) + 1} · ${t.width}×${t.height}</span>
      </div>`).join('')}</div>`);
    } else {
      parts.push(emptyPreview('i-image', '连接长图并运行后，按所选方式拆分为符合单图尺寸的分块。'));
    }
    return parts.join('');
  },
  async execute(ctx, node, inputs) {
    const img = inputs.image;
    if (!img || !img.url) throw new Error('请连接长图输入，且上游节点已生成图像');
    const mode = node.data.mode === 'manual' ? 'manual' : 'auto';
    const maxEdge = Number(node.data.maxEdge) || 1024;
    const cutsPct = Array.isArray(node.data.manualCutsPct) ? node.data.manualCutsPct : [];
    const src = await ctx.api.urlToDataURL(img.url);
    const res = await splitLongImage({ src, maxEdge, mode, cutsPct });
    const scaled = res.layout.scale < 1 ? ` · 宽度已等比缩至 ${res.layout.workWidth}` : '';
    return {
      outputs: { tiles: res.tiles, layout: res.layout },
      summary: `已拆分为 ${res.tiles.length} 块 · 工作尺寸 ${res.layout.workWidth}×${res.layout.workHeight}${scaled}`,
      meta: { tileCount: res.tiles.length, maxEdge: res.layout.maxEdge, mode: res.layout.mode, scale: res.layout.scale },
    };
  },
};

// —— 分块生成：对每一块依次执行图像生成/编辑，并把真实进度映射到运行队列 ——
defs['image.tile_process'] = {
  category: 'image',
  title: '分块生成',
  menuDesc: '按顺序对每个分块调用图像模型生成/编辑',
  icon: 'i-image',
  width: 288,
  usesTask: true,
  taskKind: 'image',
  inputs: [
    { id: 'model', label: '模型', type: 'MODEL' },
    { id: 'tiles', label: '分块列表', type: 'IMAGE_LIST' },
    { id: 'prompt', label: '画面描述', type: 'TEXT' },
  ],
  outputs: [{ id: 'tiles', label: '分块列表', type: 'IMAGE_LIST' }],
  fields(node, opts) {
    const connected = opts.connected || new Set();
    const scheme = opts.connectedModelScheme || null;
    const note = modelConnectionNote(opts, 'image');
    const parts = [note];
    if (!scheme || scheme.kind !== 'image') return note;
    const caps = scheme.capabilities || {};
    if (!connected.has('prompt')) parts.push(`<div class="field-warn">请连接画面描述（文本）输入。</div>`);
    if (caps.negativePrompt !== false) {
      parts.push(textareaField(node, 'negativePrompt', '负面提示词（可选）', {
        placeholder: '不希望出现的元素，如：模糊、畸形、多余手指、文字水印…',
        rows: 4, minHeight: 88,
        hint: '标准多行输入：每块生成时都会随请求发送。',
      }));
    }
    const allowSteps = caps.steps !== false;
    const allowSeed = caps.seed !== false;
    if (allowSteps || allowSeed) {
      const bits = [];
      if (allowSteps) bits.push(numberField(node, 'steps', '采样步数', { placeholder: '模型默认', min: 1, max: 200, step: 1 }));
      if (allowSeed) bits.push(numberField(node, 'seed', '随机种子', { placeholder: '-1 随机', step: 1 }));
      parts.push(bits.length === 1 ? bits[0] : `<div class="field-row">${bits.join('')}</div>`);
    }
    if (caps.strength === true) {
      const strengthVal = Number(val(node, 'strength', 0.55));
      const safeStrength = Number.isFinite(strengthVal) ? strengthVal : 0.55;
      parts.push(`<div class="field">
        <div class="field-label"><span>重绘强度</span><span class="field-tag">每块作为参考图</span></div>
        <div class="range-line">
          <input type="range" data-field="strength" min="0.1" max="0.95" step="0.05" value="${safeStrength}">
          <span class="range-val" data-range-for="strength">${safeStrength.toFixed(2)}</span>
        </div>
        <span class="field-hint">每块分图作为参考图送入模型；数值越高变化越大（0.3–0.7 常用）。</span>
      </div>`);
    } else if (caps.instructionEdit || caps.strength === false) {
      parts.push(`<div class="field-note">指令编辑：对每个分块按画面描述直接修改。</div>`);
    }
    parts.push(`<div class="field-note">按顺序处理全部分块；每块的引擎阶段与总进度都会实时显示在底部运行队列。</div>`);
    return parts.join('');
  },
  async execute(ctx, node, inputs) {
    const model = inputs.model;
    if (!model) throw new Error('缺少模型输入：请连接「模型加载器」并先运行');
    if (model.kind !== 'image') throw new Error(`当前连接的模型「${model.name || model.schemeId}」不是图像模型`);
    const tiles = inputs.tiles;
    if (!Array.isArray(tiles) || !tiles.length) throw new Error('缺少分块列表：请连接「长图裁剪」的分块列表输出');
    const prompt = String(inputs.prompt ?? '').trim();
    if (!prompt) throw new Error('画面描述不能为空：请连接文本节点并填写描述');
    const caps = model.capabilities || {};
    const n = tiles.length;
    const job = ctx.job || null;
    const setProgress = (pct, stage) => {
      if (!job) return;
      job.progress = Math.max(1, Math.min(98, pct));
      job.stage = stage;
      job.source = 'engine';
      ctx.runner?.renderQueue?.();
    };
    const outputTiles = [];
    for (let i = 0; i < n; i++) {
      const tile = tiles[i] || {};
      const src = tile.dataUrl || tile.url;
      if (!src) throw new Error(`第 ${i + 1} 块缺少图像数据`);
      const tileWidth = Number(tile.width) || 0;
      const tileHeight = Number(tile.height) || 0;
      const subTaskId = `${ctx.taskId}-t${i + 1}`;
      const basePct = (i / n) * 100;
      const spanPct = 100 / n;
      const tileLabel = `分块 ${i + 1}/${n}`;
      setProgress(basePct + 1, `${tileLabel} · 提交任务…`);
      let stopped = false;
      let timer = null;
      const pollSubTask = async () => {
        if (stopped) return;
        try {
          const data = await ctx.api.tasks([subTaskId]);
          const task = Array.isArray(data.tasks) ? data.tasks[0] : null;
          if (task && !stopped) {
            const local = Math.max(1, Math.min(99, Number(task.percent) || 0));
            setProgress(basePct + (local / 100) * spanPct, `${tileLabel} · ${task.stage || '生成中…'}`);
          }
        } catch {
          // 轮询失败不影响主请求；下一次继续尝试。
        } finally {
          if (!stopped) timer = setTimeout(pollSubTask, 240);
        }
      };
      pollSubTask();
      let response;
      try {
        const initImage = tile.dataUrl || await ctx.api.urlToDataURL(src);
        const payload = {
          taskId: subTaskId,
          modelId: model.schemeId,
          prompt,
          initImage,
          width: tileWidth,
          height: tileHeight,
          label: `${model.name || '图像模型'} · ${tileLabel}`,
        };
        if (caps.negativePrompt !== false) payload.negativePrompt = String(node.data.negativePrompt || '').trim();
        if (caps.steps !== false) payload.steps = Number(node.data.steps) || 0;
        if (caps.seed !== false) {
          const rawSeed = node.data.seed;
          let seed = rawSeed === '' || rawSeed === undefined || rawSeed === null ? -1 : Number(rawSeed);
          // 指定了固定种子时每块递增 1，避免全图重复；随机种子保持 -1。
          if (Number.isFinite(seed) && seed >= 0) seed += i;
          payload.seed = seed;
        }
        if (caps.strength === true) payload.strength = Number(node.data.strength) || 0.55;
        response = await ctx.api.runImage(payload);
      } finally {
        stopped = true;
        if (timer) clearTimeout(timer);
      }
      const img = response && response.image;
      if (!img || !img.url) throw new Error(`第 ${i + 1} 块图像生成没有返回图片`);
      const dataUrl = await ctx.api.urlToDataURL(img.url);
      outputTiles.push({
        index: tile.index !== undefined ? tile.index : i,
        dataUrl,
        url: img.url,
        path: img.path || '',
        name: img.name || `分块-${i + 1}`,
        width: img.width || tileWidth,
        height: img.height || tileHeight,
        kind: 'image',
      });
      setProgress(((i + 1) / n) * 98, `${tileLabel} · 已完成`);
    }
    if (ctx.onArtifactCreated) ctx.onArtifactCreated();
    return {
      outputs: { tiles: outputTiles },
      summary: `已处理 ${n} 块分块 · ${model.name || '图像模型'}`,
      meta: { tileCount: n, modelId: model.schemeId },
    };
  },
};

// —— 长图拼接：把处理完成的分块按裁剪布局还原为完整长图 ——
defs['image.long_stitch'] = {
  category: 'image',
  title: '长图拼接',
  menuDesc: '按裁剪布局把处理后的分块拼回完整长图',
  icon: 'i-image',
  width: 272,
  usesTask: false,
  previewZoom: true,
  inputs: [
    { id: 'tiles', label: '分块列表', type: 'IMAGE_LIST' },
    { id: 'layout', label: '裁剪布局', type: 'LONG_LAYOUT' },
  ],
  outputs: [
    { id: 'image', label: '图像', type: 'IMAGE' },
    { id: 'width', label: '宽度', type: 'NUMBER' },
    { id: 'height', label: '高度', type: 'NUMBER' },
    { id: 'ratio', label: '宽高比', type: 'RATIO' },
  ],
  fields(node, opts) {
    const connected = opts.connected || new Set();
    const parts = [];
    if (!connected.has('tiles')) parts.push(`<div class="field-warn">请连接处理后的分块列表。</div>`);
    if (!connected.has('layout')) parts.push(`<div class="field-warn">请连接「长图裁剪」的裁剪布局输出。</div>`);
    const out = node.result && node.result.outputs && node.result.outputs.image;
    if (out && out.url) {
      parts.push(`<div class="preview-frame" data-preview-node="${esc(node.id)}">
        <img class="preview-img" src="${esc(out.url)}" alt="${esc(out.name || '长图拼接结果')}" draggable="false" data-action="view-image" data-url="${esc(out.url)}" data-name="${esc(out.name || '长图拼接结果')}" data-dims="${esc(`${out.width}×${out.height}`)}">
        <span class="preview-zoom-ready preview-zoom-hint">滚轮缩放 · 点击看大图</span>
        <span class="preview-zoom-badge" data-zoom-badge>100%</span>
      </div>
      <div class="preview-meta"><span>${out.width}×${out.height} · ${esc(ratioLabel(out.width, out.height))}</span></div>`);
    } else {
      parts.push(emptyPreview('i-image', '连接处理后的分块与裁剪布局并运行后，在这里预览还原后的完整长图。'));
    }
    return parts.join('');
  },
  async execute(ctx, node, inputs) {
    const tiles = inputs.tiles;
    if (!Array.isArray(tiles) || !tiles.length) throw new Error('请连接处理后的分块列表，且上游节点已生成图像');
    const layout = inputs.layout;
    if (!layout || !Array.isArray(layout.tiles) || !layout.tiles.length) throw new Error('请连接「长图裁剪」的裁剪布局输出');
    const res = await stitchLongImage({ tiles, layout });
    const saved = await ctx.api.saveImage(res.dataUrl, '长图拼接');
    if (!saved || !saved.entry || !saved.entry.url) throw new Error('保存拼接后的长图到资源库失败');
    if (ctx.onArtifactCreated) ctx.onArtifactCreated();
    const ratio = res.width / res.height;
    return {
      outputs: {
        image: {
          url: saved.entry.url, path: saved.entry.path, name: saved.entry.name,
          width: res.width, height: res.height, ratio, kind: 'image',
        },
        width: res.width, height: res.height, ratio,
      },
      summary: `${res.width}×${res.height} · ${res.tileCount} 块拼接还原 · 已存资源库`,
      meta: { tileCount: res.tileCount, width: res.width, height: res.height },
    };
  },
};

defs['image.preview'] = {
  category: 'image',
  title: '图像预览',
  menuDesc: '独立预览节点：滚轮缩放、查看大图与尺寸信息',
  icon: 'i-image',
  width: 272,
  usesTask: false,
  previewZoom: true,
  inputs: [{ id: 'image', label: '图像', type: 'IMAGE' }],
  outputs: [],
  fields(node, opts) {
    const img = previewInput(node, opts, 'image');
    if (!img || !img.url) return emptyPreview('i-image', '连接图像输出并运行后，在这里预览图片。');
    const name = img.name || '图像';
    const dims = img.width && img.height ? `${img.width}×${img.height}` : '尺寸未知';
    return `<div class="preview-frame" data-preview-node="${esc(node.id)}">
        <img class="preview-img" src="${esc(img.url)}" alt="${esc(name)}" draggable="false" data-action="view-image" data-url="${esc(img.url)}" data-name="${esc(name)}" data-dims="${esc(dims)}">
        <span class="preview-zoom-ready preview-zoom-hint">滚轮缩放 · 点击看大图</span>
        <span class="preview-zoom-badge" data-zoom-badge>100%</span>
      </div>
      <div class="preview-meta"><span class="pm-name" title="${esc(img.path || img.url)}">${esc(name)} · ${esc(dims)}</span></div>
      <div class="btn-row"><button class="btn tiny outline" type="button" data-action="view-image" data-url="${esc(img.url)}" data-name="${esc(name)}" data-dims="${esc(dims)}">查看大图</button></div>`;
  },
  async execute(ctx, node, inputs) {
    const img = inputs.image;
    if (!img || !img.url) throw new Error('请连接图像输出，且上游节点已生成图像');
    return {
      outputs: { image: img },
      summary: `${img.width || '?'}×${img.height || '?'} · ${img.name || '图像'}`,
    };
  },
};

// —— 音频节点 ——
defs['audio.source'] = {
  category: 'audio',
  title: '音频素材',
  menuDesc: '从资源库选择或上传 WAV 音频',
  icon: 'i-audio',
  width: 258,
  usesTask: false,
  inputs: [],
  outputs: [{ id: 'audio', label: '音频', type: 'AUDIO' }],
  fields(node) {
    const url = String(val(node, 'url', ''));
    const name = String(val(node, 'name', ''));
    const size = Number(val(node, 'size', 0)) || 0;
    const sizeText = size ? (size < 1024 * 1024 ? `${(size / 1024).toFixed(0)} KB` : `${(size / 1024 / 1024).toFixed(1)} MB`) : '';
    const box = url
      ? `<div class="asset-box"><span class="asset-icon"><svg><use href="#i-wave"/></svg></span><div class="asset-meta"><span class="am-name">${esc(name || '已选音频')}</span><span class="am-sub">${esc([sizeText, String(val(node, 'path', ''))].filter(Boolean).join(' · '))}</span></div></div>`
      : `<div class="asset-empty"><svg style="width:16px;height:16px"><use href="#i-wave"/></svg><span>尚未选择音频素材（WAV）</span></div>`;
    return [box, `<div class="btn-row">
      <button class="btn tiny outline" type="button" data-action="pick-library-audio"><svg><use href="#i-folder"/></svg>从资源库选择</button>
      <button class="btn tiny outline" type="button" data-action="upload-audio"><svg><use href="#i-upload"/></svg>上传 WAV</button>
      ${url ? '<button class="btn tiny ghost" type="button" data-action="clear-asset">清除</button>' : ''}
    </div>`].join('');
  },
  async execute(ctx, node) {
    const url = String(node.data.url || '').trim();
    if (!url) throw new Error('请从资源库选择或上传 WAV 音频素材');
    return {
      outputs: { audio: { url, path: String(node.data.path || ''), name: String(node.data.name || ''), size: Number(node.data.size) || 0, kind: 'audio' } },
      summary: `音频素材 · ${node.data.name || '已选择'}`,
    };
  },
};

defs['music.generate'] = {
  category: 'audio',
  title: '歌曲生成',
  menuDesc: '按风格氛围与歌词进行人声演唱生成',
  icon: 'i-audio',
  width: 282,
  usesTask: true,
  taskKind: 'music',
  inputs: [
    { id: 'model', label: '模型', type: 'MODEL' },
    { id: 'lyrics', label: '歌词文本', type: 'LYRICS' },
    { id: 'style', label: '风格氛围', type: 'STYLE' },
  ],
  outputs: [{ id: 'audio', label: '音频', type: 'AUDIO' }],
  fields(node, opts) {
    return [
      modelConnectionNote(opts, 'music'),
      `<div class="field-row">
        ${numberField(node, 'duration', '时长（秒）', { placeholder: '模型默认', min: 5, max: 300, step: 1 })}
        ${numberField(node, 'steps', '采样步数', { placeholder: '模型默认', min: 1, max: 200, step: 1 })}
      </div>
      <div class="field-row">
        ${numberField(node, 'seed', '随机种子', { placeholder: '-1 随机', step: 1 })}
        <label class="field"><div class="field-label"><span>输出名称</span></div><input class="input compact" type="text" data-field="name" value="${esc(val(node, 'name', ''))}" placeholder="留空自动命名" spellcheck="false"></label>
      </div>`,
      `<div class="field-note">只输出 AUDIO，不内嵌播放器；请连接到独立「音频预览」节点试听。</div>`,
    ].join('');
  },
  async execute(ctx, node, inputs) {
    const model = inputs.model;
    if (!model) throw new Error('缺少模型输入：请连接「模型加载器」（音乐模型）并先运行');
    if (model.kind !== 'music') throw new Error(`当前连接的模型「${model.name || model.schemeId}」不是音乐模型`);
    const lyrics = String(inputs.lyrics ?? '').trim();
    if (!lyrics) throw new Error('歌词文本不能为空：请连接 AI 作词 / 文本节点的歌词输出');
    const style = String(inputs.style ?? '').trim();
    if (!style) throw new Error('风格氛围不能为空：请连接 AI 作词的「风格氛围」输出或文本节点');
    const seed = node.data.seed === '' || node.data.seed === undefined || node.data.seed === null ? -1 : Number(node.data.seed);
    const response = await ctx.api.runMusic({
      taskId: ctx.taskId,
      modelId: model.schemeId,
      lyrics,
      style,
      duration: Number(node.data.duration) || 0,
      steps: Number(node.data.steps) || 0,
      seed,
      name: String(node.data.name || '').trim(),
      label: '歌曲生成',
    });
    const audio = response.audio;
    if (!audio || !audio.url) throw new Error('歌曲生成接口没有返回音频文件');
    if (ctx.onArtifactCreated) ctx.onArtifactCreated();
    const dur = Number(audio.duration || response.meta?.duration || 0);
    return {
      outputs: {
        audio: {
          url: audio.url, path: audio.path, name: audio.name, baseName: audio.baseName,
          duration: dur, seed: audio.seed, kind: 'audio',
        },
      },
      summary: `歌曲已生成 · ${dur ? `${Math.round(dur)}s` : '时长未知'} · ${audio.name}`,
      meta: response.meta,
    };
  },
};

defs['tts.generate'] = {
  category: 'audio',
  title: '语音合成',
  menuDesc: '文本 + 语音模型 → 语音合成；支持克隆与音色设计',
  icon: 'i-mic',
  width: 286,
  usesTask: true,
  taskKind: 'tts',
  inputs: [
    { id: 'model', label: '模型', type: 'MODEL' },
    { id: 'text', label: '朗读文本', type: 'TEXT' },
    { id: 'refAudio', label: '参考音频', type: 'AUDIO', optional: true },
  ],
  outputs: [{ id: 'audio', label: '语音音频', type: 'AUDIO' }],
  fields(node, opts) {
    const scheme = opts.connectedModelScheme || null;
    const caps = scheme && scheme.kind === 'tts' ? (scheme.capabilities || {}) : {};
    const parts = [modelConnectionNote(opts, 'tts')];
    if (opts.connected && opts.connected.has('refAudio') && scheme && scheme.kind === 'tts' && !caps.voiceClone) {
      parts.push('<div class="field-warn">当前语音模型不支持参考音频声音克隆，请切换支持克隆的语音模型或断开参考音频。</div>');
    }
    if (scheme && scheme.kind === 'tts') {
      if (caps.instruct) {
        parts.push(textField(node, 'instruct', '音色描述', {
          placeholder: '例如：温柔女声，语速稍慢，带一点微笑感',
        }));
      }
      if (caps.lang) {
        parts.push(selectField(node, 'lang', '语言', [
          { value: '', label: '模型默认' },
          { value: 'zh', label: '中文' },
          { value: 'en', label: 'English' },
        ]));
      }
      if (caps.refText) {
        parts.push(textField(node, 'refText', '参考音频文本', {
          placeholder: '留空由模型自动转写参考音频',
        }));
      }
      if (caps.seed) {
        parts.push(numberField(node, 'seed', '随机种子', { placeholder: '留空随机', min: 0, step: 1 }));
      }
      if (caps.sampling) {
        parts.push(numberField(node, 'temperature', '采样温度', { placeholder: '模型默认', min: 0, max: 2, step: 0.05 }));
      }
      parts.push(textField(node, 'name', '输出名称', { placeholder: '留空自动按时间命名' }));
    }
    return parts.join('');
  },
  async execute(ctx, node, inputs) {
    const model = inputs.model;
    if (!model) throw new Error('缺少模型输入：请连接「模型加载器」（语音模型）并先运行');
    if (model.kind !== 'tts') throw new Error(`当前连接的模型「${model.name || model.schemeId}」不是语音模型`);
    const text = String(inputs.text ?? '').trim();
    if (!text) throw new Error('朗读文本不能为空：请连接「文本输入」或「AI 作词」节点并先运行');
    const caps = model.capabilities || {};
    const ref = inputs.refAudio;
    if (ref && ref.url && !caps.voiceClone) {
      throw new Error(`模型「${model.name}」不支持参考音频声音克隆，请断开参考音频或切换支持克隆的语音模型`);
    }
    let refAudioData = '';
    if (ref && ref.url) {
      const isWav = /\.wav(?:$|[?#])/i.test(ref.url || '') || /\.wav$/i.test(ref.path || '') || /\.wav$/i.test(ref.name || '');
      if (!isWav) throw new Error('参考音频仅支持 WAV 格式，请改用 WAV 音频素材');
      refAudioData = await ctx.api.urlToBase64(ref.url);
    }
    const payload = {
      taskId: ctx.taskId,
      modelId: model.schemeId,
      text,
      label: '语音合成',
    };
    if (refAudioData) {
      payload.refAudioData = refAudioData;
      if (caps.refText) payload.refText = String(node.data.refText || '').trim();
    }
    if (caps.instruct) payload.instruct = String(node.data.instruct || '').trim();
    if (caps.lang) payload.lang = String(node.data.lang || '').trim();
    if (caps.seed && node.data.seed !== '' && node.data.seed != null) {
      const seed = Number(node.data.seed);
      if (Number.isFinite(seed) && seed >= 0) payload.seed = Math.floor(seed);
    }
    if (caps.sampling && node.data.temperature !== '' && node.data.temperature != null) {
      const temp = Number(node.data.temperature);
      if (Number.isFinite(temp) && temp > 0) payload.temperature = temp;
    }
    const outName = String(node.data.name || '').trim();
    if (outName) payload.name = outName;
    const response = await ctx.api.runTts(payload);
    const audio = response && response.audio;
    if (!audio || !audio.url) throw new Error('语音合成完成，但未返回音频产物');
    if (ctx.onArtifactCreated) ctx.onArtifactCreated();
    const dur = Number(audio.duration || 0);
    return {
      outputs: {
        audio: {
          url: audio.url, path: audio.path, name: audio.name, baseName: audio.baseName,
          duration: dur, sampleRate: audio.sampleRate, engine: audio.engine, voice: audio.voice, kind: 'audio',
        },
      },
      summary: `语音已合成 · ${dur ? `${dur.toFixed(1)}s` : '时长未知'} · ${audio.name}`,
      meta: response.meta,
    };
  },
};

defs['audio.align'] = {
  category: 'audio',
  title: '歌词对齐',
  menuDesc: '把 WAV 音频与歌词强制对齐为时间轴',
  icon: 'i-audio',
  width: 262,
  usesTask: true,
  taskKind: 'align',
  inputs: [
    { id: 'model', label: '模型', type: 'MODEL' },
    { id: 'audio', label: '音频（WAV）', type: 'AUDIO' },
    { id: 'lyrics', label: '歌词文本', type: 'LYRICS' },
  ],
  outputs: [{ id: 'timeline', label: '时间轴', type: 'TIMELINE' }],
  fields(node, opts) {
    const connected = opts.connected || new Set();
    const scheme = opts.connectedModelScheme || null;
    const hints = [];
    if (scheme && scheme.capabilities && scheme.capabilities.wavOnly) hints.push('仅支持 WAV 音频');
    return [
      modelConnectionNote(opts, 'align'),
      `<div class="field-note">音频输入${connected.has('audio') ? '已连接' : '未连接'} · 歌词输入${connected.has('lyrics') ? '已连接' : '未连接'}${hints.length ? ` · ${hints.join(' / ')}` : ''}</div>`,
      `<div class="field-note">只输出 TIMELINE，请连接到独立「时间轴预览」节点查看逐行时间并试听定位。</div>`,
    ].join('');
  },
  async execute(ctx, node, inputs) {
    const model = inputs.model;
    if (!model) throw new Error('缺少模型输入：请连接「模型加载器」（对齐模型）并先运行');
    if (model.kind !== 'align') throw new Error(`当前连接的模型「${model.name || model.schemeId}」不是对齐模型`);
    const audio = inputs.audio;
    if (!audio || !audio.url) throw new Error('请连接音频（WAV）输入并先运行上游音频节点');
    const wavLike = /\.wav(\?|$)/i.test(audio.url || '') || /\.wav$/i.test(audio.path || '') || /\.wav$/i.test(audio.name || '');
    const lyrics = String(inputs.lyrics ?? '').trim();
    if (!lyrics) throw new Error('歌词文本不能为空：请连接歌词输出');
    if (!wavLike) throw new Error('歌词对齐仅支持 WAV 音频，请换用 .wav 音频素材或歌曲生成输出');
    const audioB64 = await ctx.api.urlToBase64(audio.url);
    const response = await ctx.api.runAlign({
      taskId: ctx.taskId,
      modelId: model.schemeId,
      audioB64,
      lyrics,
      label: '歌词对齐',
    });
    const lines = (response.lines || []).map((l) => ({
      text: String(l.text ?? ''),
      start: Number(l.start) || 0,
      end: Number(l.end) || 0,
      chars: Number(l.chars) || 0,
    }));
    if (!lines.length) throw new Error('对齐接口没有返回有效歌词时间轴');
    const audioRef = { url: audio.url, path: audio.path || '', name: audio.name || '', kind: 'audio' };
    const duration = Number(response.duration || 0);
    return {
      outputs: { timeline: { lines, totalMs: Number(response.totalMs) || 0, duration, audio: audioRef, kind: 'timeline' } },
      summary: `已对齐 ${lines.length} 行歌词 · ${duration ? `${duration.toFixed(1)}s` : ''}`,
      meta: response.meta,
    };
  },
};

defs['audio.preview'] = {
  category: 'audio',
  title: '音频预览',
  menuDesc: '独立试听节点：播放音频素材',
  icon: 'i-audio',
  width: 266,
  usesTask: false,
  inputs: [{ id: 'audio', label: '音频', type: 'AUDIO' }],
  outputs: [],
  fields(node, opts) {
    const audio = previewInput(node, opts, 'audio');
    if (!audio || !audio.url) return emptyPreview('i-audio', '连接音频输出并运行后，在这里试听。');
    const dur = Number(audio.duration || 0);
    return audioPlayerHtml({
      url: audio.url,
      name: audio.name || '音频',
      path: audio.path || audio.url,
      duration: dur,
      withFileRow: true,
    });
  },
  async execute(ctx, node, inputs) {
    const audio = inputs.audio;
    if (!audio || !audio.url) throw new Error('请连接音频输出，且上游节点已生成音频');
    return { outputs: { audio }, summary: `音频 · ${audio.name || '已生成'}` };
  },
};

defs['timeline.preview'] = {
  category: 'audio',
  title: '时间轴预览',
  menuDesc: '展示逐行歌词时间轴，点击歌词行定位音频',
  icon: 'i-audio',
  width: 306,
  usesTask: false,
  inputs: [{ id: 'timeline', label: '时间轴', type: 'TIMELINE' }],
  outputs: [],
  fields(node, opts) {
    const tl = previewInput(node, opts, 'timeline');
    if (!tl || !Array.isArray(tl.lines) || !tl.lines.length) {
      return emptyPreview('i-audio', '连接「歌词对齐」的时间轴输出后，在这里查看逐行歌词时间并点击定位试听。');
    }
    const audioUrl = tl.audio && tl.audio.url ? tl.audio.url : '';
    const duration = Number(tl.duration || 0) || (tl.lines.length ? Number(tl.lines[tl.lines.length - 1].end) || 0 : 0);
    const linesHtml = tl.lines.map((l, i) => {
      const start = Number(l.start) || 0;
      return `<button type="button" class="tl-line" data-timeline-seek="${start}" data-line-index="${i}" title="点击定位到 ${fmtSec(start)}">
        <span class="tl-time">${fmtSec(start)}</span><span class="tl-text">${esc(l.text || '')}</span>
      </button>`;
    }).join('');
    return `<div class="tl-box" data-timeline-audio="${esc(audioUrl)}">
      ${audioUrl ? audioPlayerHtml({ url: audioUrl, duration }) : ''}
      <div class="preview-meta"><span>${tl.lines.length} 行有效歌词</span><span>${duration ? `${duration.toFixed(1)}s` : `${((Number(tl.totalMs) || 0) / 1000).toFixed(1)}s`}</span></div>
      <div class="tl-list">${linesHtml}</div>
      <div class="field-hint">点击任意歌词行可定位并播放对应片段。</div>
    </div>`;
  },
  async execute(ctx, node, inputs) {
    const tl = inputs.timeline;
    if (!tl || !Array.isArray(tl.lines) || !tl.lines.length) throw new Error('请连接「歌词对齐」的时间轴输出并先运行');
    return { outputs: { timeline: tl }, summary: `${tl.lines.length} 行歌词时间轴` };
  },
};

// —— 音乐 MV 系列节点 ——
// 设计语言：与全站一致的深色节点卡片；每节点单一职责（分镜规划 / 分镜画面 / MV 生成 / MV 预览）。
// 存储规范：一次 MV 创作的音乐、歌词、时间轴、MV 页面/视频、配图全部落在同一个作品文件夹
// local_data/multimedia/generated/<作品名>/，由 /api/mv/build 统一收口。

defs['mv.storyboard'] = {
  category: 'video',
  title: 'MV 分镜规划',
  menuDesc: '按歌词段落标记自动拆分并规划逐段分镜',
  icon: 'i-video',
  width: 292,
  usesTask: false,
  inputs: [
    { id: 'lyrics', label: '歌词内容', type: 'LYRICS' },
    { id: 'timeline', label: '时间轴', type: 'TIMELINE', optional: true },
    { id: 'style', label: '风格氛围', type: 'TEXT', optional: true },
    { id: 'personas', label: '人设库', type: 'PERSONAS', optional: true },
  ],
  outputs: [
    { id: 'scenes', label: 'MV 分镜', type: 'MV_SCENES' },
    { id: 'summary', label: '分镜摘要', type: 'TEXT' },
  ],
  fields(node, opts) {
    const connected = opts.connected || new Set();
    const warns = [];
    if (!connected.has('lyrics')) warns.push('<div class="field-warn">请连接歌词内容（带 [verse] / [chorus] / [outro] 等段落标记）。</div>');
    if (!connected.has('timeline')) warns.push('<div class="field-warn">未连接时间轴：将先按歌词字量估算各段时长；连接「歌词对齐」时间轴后可按真实起唱点精确切镜。</div>');
    return warns.join('');
  },
  async execute(ctx, node, inputs) {
    const lyricsRaw = inputs.lyrics;
    const lyrics = lyricsRaw && typeof lyricsRaw === 'object' ? (lyricsRaw.text || lyricsRaw.lyrics || '') : String(lyricsRaw ?? '');
    if (!String(lyrics).trim()) throw new Error('歌词内容不能为空：请连接「AI 作词」或「文本输入」节点并先运行');
    const timeline = inputs.timeline && typeof inputs.timeline === 'object' ? inputs.timeline : null;
    if (timeline && (!Array.isArray(timeline.lines) || !timeline.lines.length)) {
      throw new Error('时间轴输入为空：请先运行「歌词对齐」节点，或断开时间轴改用预估分段');
    }
    const title = String(node.data.title || '').trim() || '音乐MV';
    const plan = planMvScenes({ lyrics, timeline, title });
    const style = String(inputs.style ?? '').trim();
    const cast = personaListFrom(inputs.personas);
    const scenes = plan.scenes.map((s, i) => {
      const tagLabel = mvTagLabel(s.tag);
      const base = {
        ...s,
        tagLabel,
        prompt: style ? `${s.prompt.replace(/。$/, '')}，整体风格：${style}。` : s.prompt,
      };
      const chosen = cast.length ? pickPersonasForText(cast, scenePersonaText(base), { index: i, cycle: true }) : [];
      return {
        ...base,
        personaIds: chosen.map((p) => String(p.id)),
        personaNames: chosen.map((p) => String(p.name)),
      };
    });
    const summaryLines = scenes.map((s) => {
      const who = s.personaNames && s.personaNames.length ? ` · 角色：${s.personaNames.join('、')}` : '';
      return `#${s.number} [${s.tag}] ${s.tagLabel} · ${s.lines.length} 行 · ${formatClock(s.start)}–${formatClock(s.end)} · ${s.shot}${who}`;
    });
    const summary = `共 ${scenes.length} 幕 · ${plan.lineCount} 行歌词\n${summaryLines.join('\n')}`;
    return {
      outputs: {
        scenes: {
          scenes, cast, duration: plan.duration, lineCount: plan.lineCount, sectionCount: plan.sectionCount, kind: 'mv_scenes',
        },
        summary,
      },
      summary: `已规划 ${scenes.length} 幕分镜 · ${plan.lineCount} 行歌词${timeline ? ' · 已按时间轴锚定' : ' · 按字量估算时长'}${cast.length ? ` · 人设 ${cast.length} 位` : ''}`,
    };
  },
};

defs['mv.shots'] = {
  category: 'video',
  title: 'MV 分镜画面',
  menuDesc: '按分镜顺序调用图像模型生成每幕画面',
  icon: 'i-video',
  width: 292,
  usesTask: true,
  taskKind: 'image',
  inputs: [
    { id: 'model', label: '图像模型', type: 'MODEL' },
    { id: 'scenes', label: 'MV 分镜', type: 'MV_SCENES' },
    { id: 'style', label: '风格氛围', type: 'TEXT', optional: true },
    { id: 'personas', label: '人设库', type: 'PERSONAS', optional: true },
  ],
  outputs: [
    { id: 'images', label: '分镜配图', type: 'IMAGE_LIST' },
    { id: 'scenes', label: '带配图分镜', type: 'MV_SCENES' },
  ],
  fields(node, opts) {
    const connected = opts.connected || new Set();
    const scheme = opts.connectedModelScheme || null;
    const note = modelConnectionNote(opts, 'image');
    const parts = [note];
    if (!connected.has('scenes')) parts.push('<div class="field-warn">请连接「MV 分镜规划」的 MV 分镜输出。</div>');
    if (!scheme || scheme.kind !== 'image') return parts.join('');
    const caps = scheme.capabilities || {};
    if (caps.negativePrompt !== false) {
      parts.push(textareaField(node, 'negativePrompt', '负面提示词（可选）', {
        placeholder: '不希望出现的元素，如：模糊、畸形、文字水印…',
        rows: 3, minHeight: 68,
        hint: '标准多行输入：每幕生成时都会随请求发送。',
      }));
    }
    const allowSteps = caps.steps !== false;
    const allowSeed = caps.seed !== false;
    if (allowSteps || allowSeed) {
      const bits = [];
      if (allowSteps) bits.push(numberField(node, 'steps', '采样步数', { placeholder: '模型默认', min: 1, max: 200, step: 1 }));
      if (allowSeed) bits.push(numberField(node, 'seed', '随机种子', { placeholder: '-1 随机', step: 1 }));
      parts.push(bits.length === 1 ? bits[0] : `<div class="field-row">${bits.join('')}</div>`);
    }
    return parts.join('');
  },
  async execute(ctx, node, inputs) {
    const model = inputs.model;
    if (!model) throw new Error('缺少模型输入：请连接「模型加载器」（图像模型）并先运行');
    if (model.kind !== 'image') throw new Error(`当前连接的模型「${model.name || model.schemeId}」不是图像模型`);
    const scenesIn = inputs.scenes;
    const scenes = Array.isArray(scenesIn) ? scenesIn : (scenesIn && Array.isArray(scenesIn.scenes) ? scenesIn.scenes : null);
    if (!scenes || !scenes.length) throw new Error('缺少 MV 分镜：请连接「MV 分镜规划」并先运行');
    const caps = model.capabilities || {};
    const style = String(inputs.style ?? '').trim();
    const cast = await resolveNodeCast(ctx, node, inputs);
    const castById = new Map(cast.map((p) => [String(p.id), p]));
    const n = scenes.length;
    const job = ctx.job || null;
    const setProgress = (pct, stage) => {
      if (!job) return;
      job.progress = Math.max(1, Math.min(98, pct));
      job.stage = stage;
      job.source = 'engine';
      ctx.runner?.renderQueue?.();
    };
    const images = [];
    const resolvedCast = [];
    for (let i = 0; i < n; i++) {
      const scene = scenes[i] || {};
      const basePct = (i / n) * 100;
      const spanPct = 100 / n;
      const label = `分镜 ${i + 1}/${n} · ${scene.tagLabel || scene.tag || '段落'}`;
      setProgress(basePct + 1, `${label} · 提交任务…`);
      const subTaskId = `${ctx.taskId}-mv${i + 1}`;
      let stopped = false;
      let timer = null;
      const poll = async () => {
        if (stopped) return;
        try {
          const data = await ctx.api.tasks([subTaskId]);
          const task = Array.isArray(data.tasks) ? data.tasks[0] : null;
          if (task && !stopped) {
            const local = Math.max(1, Math.min(99, Number(task.percent) || 0));
            setProgress(basePct + (local / 100) * spanPct, `${label} · ${task.stage || '生成中…'}`);
          }
        } catch { /* 轮询失败不阻塞主请求 */ }
        finally { if (!stopped) timer = setTimeout(poll, 260); }
      };
      const scenePrompt = String(scene.prompt || '').trim();
      if (!scenePrompt) throw new Error(`第 ${i + 1} 幕缺少分镜提示词`);
      // 分镜规划已经分配的 personaIds 优先；没有时按本幕文本匹配角色名，未点名则按幕序轮换多角色。
      let sceneCast = [];
      const explicitIds = Array.isArray(scene.personaIds) ? scene.personaIds.map(String) : (scene.personaId ? [String(scene.personaId)] : []);
      if (explicitIds.length && cast.length) {
        const missing = [];
        for (const id of explicitIds) {
          const p = castById.get(String(id));
          if (p) sceneCast.push(p);
          else missing.push(id);
        }
        if (missing.length) throw new Error(`第 ${i + 1} 幕引用了人设库中不存在的人设「${missing.join('、')}」，请刷新「人设库」节点`);
      } else if (cast.length) {
        sceneCast = pickPersonasForText(cast, scenePersonaText(scene), { index: i, cycle: true });
      }
      const personaText = personaPromptTexts(sceneCast);
      const prompt = [personaText, scenePrompt, style ? `整体风格：${style}` : ''].filter(Boolean).join('，');
      const payload = {
        taskId: subTaskId,
        modelId: model.schemeId,
        prompt,
        label: `${model.name || '图像模型'} · ${label}`,
        // MV 分镜画面只作为「音乐 MV 生成」的中间输入，不单独写入资源库；
        // 最终由 mvBuild 统一保存到作品目录 shot-XX，避免资源库出现两份相同分镜图。
        ephemeral: true,
      };
      if (caps.negativePrompt !== false) payload.negativePrompt = String(node.data.negativePrompt || '').trim();
      if (caps.widthHeight !== false) {
        payload.width = 1280;
        payload.height = 720;
      }
      if (caps.steps !== false) payload.steps = Number(node.data.steps) || 0;
      if (caps.seed !== false) {
        const rawSeed = node.data.seed;
        let seed = rawSeed === '' || rawSeed === undefined || rawSeed === null ? -1 : Number(rawSeed);
        if (Number.isFinite(seed) && seed >= 0) seed += i;
        payload.seed = seed;
      }
      let response;
      poll();
      try {
        response = await ctx.api.runImage(payload);
      } finally {
        stopped = true;
        if (timer) clearTimeout(timer);
      }
      const img = response && response.image;
      if (!img || !img.url) throw new Error(`第 ${i + 1} 幕图像生成没有返回图片`);
      images.push({
        index: i, url: img.url, path: img.path || '', name: img.name || `分镜-${i + 1}`,
        width: img.width || 1280, height: img.height || 720, kind: 'image',
        personaIds: sceneCast.map((p) => String(p.id)), personaNames: sceneCast.map((p) => String(p.name)),
      });
      resolvedCast.push(sceneCast);
      setProgress(((i + 1) / n) * 98, `${label} · 已完成`);
    }
    if (ctx.onArtifactCreated) ctx.onArtifactCreated();
    const shotScenes = scenes.map((s, i) => ({
      ...s,
      imageIndex: i,
      personaIds: (resolvedCast[i] || []).map((p) => String(p.id)),
      personaNames: (resolvedCast[i] || []).map((p) => String(p.name)),
    }));
    const usedNames = Array.from(new Set(resolvedCast.flat().map((p) => p.name)));
    return {
      outputs: {
        images,
        scenes: { scenes: shotScenes, cast, kind: 'mv_scenes' },
      },
      summary: `已生成 ${n} 幕分镜画面 · ${model.name || '图像模型'}${usedNames.length ? ` · 人设：${usedNames.join('、')}` : ''}`,
      meta: {
        sceneCount: n,
        modelId: model.schemeId,
        personaId: usedNames.length ? resolvedCast.flat()[0]?.id || '' : '',
        personaName: usedNames.length ? usedNames[0] : '',
        personaIds: Array.from(new Set(resolvedCast.flat().map((p) => String(p.id)))),
        personaNames: usedNames,
      },
    };
  },
};

defs['mv.generate'] = {
  category: 'video',
  title: '音乐 MV 生成',
  menuDesc: '歌曲 + 歌词 + 时间轴自动分镜，输出视频或 HTML MV',
  icon: 'i-video',
  width: 306,
  usesTask: true,
  taskKind: 'mv',
  inputs: [
    { id: 'audio', label: '歌曲文件', type: 'AUDIO' },
    { id: 'lyrics', label: '歌词内容', type: 'LYRICS' },
    { id: 'timeline', label: '时间轴', type: 'TIMELINE' },
    { id: 'images', label: '分镜配图', type: 'IMAGE_LIST', optional: true },
    { id: 'scenes', label: 'MV 分镜', type: 'MV_SCENES', optional: true },
  ],
  outputs: [{ id: 'mv', label: '音乐 MV', type: 'MV' }],
  fields(node, opts) {
    const connected = opts.connected || new Set();
    const warns = [];
    if (!connected.has('audio')) warns.push('<div class="field-warn">请连接歌曲文件（AUDIO）。</div>');
    if (!connected.has('lyrics')) warns.push('<div class="field-warn">请连接歌词内容（LYRICS）。</div>');
    if (!connected.has('timeline')) warns.push('<div class="field-warn">请连接时间轴（TIMELINE，来自歌词对齐）以保证音画同步。</div>');
    const format = val(node, 'outputFormat', 'html') === 'video'
      ? 'video'
      : (val(node, 'outputFormat', 'html') === 'both' ? 'both' : 'html');
    return [
      warns.join(''),
      selectField(node, 'outputFormat', '输出形式', [
        { value: 'html', label: 'HTML MV 预览（可直接运行，生成快）' },
        { value: 'video', label: '视频文件（浏览器实时录制 WebM/MP4）' },
        { value: 'both', label: 'HTML + 视频文件' },
      ], { rerender: true }),
      textField(node, 'title', '作品名称', { placeholder: '留空按歌曲名自动命名' }),
      format !== 'html' ? '<div class="field-warn">视频输出会按整曲时长实时播放并录制（期间请保持页面在前台、允许自动播放）。</div>' : '',
    ].join('');
  },
  async execute(ctx, node, inputs) {
    const audio = inputs.audio;
    if (!audio || !audio.url) throw new Error('请连接歌曲文件（AUDIO）并先运行上游音频节点');
    const lyricsRaw = inputs.lyrics;
    const lyrics = String(lyricsRaw && typeof lyricsRaw === 'object' ? (lyricsRaw.text || lyricsRaw.lyrics || '') : (lyricsRaw ?? '')).trim();
    if (!lyrics) throw new Error('歌词内容不能为空：请连接「AI 作词」或「文本输入」的歌词输出');
    const tl = inputs.timeline;
    if (!tl || typeof tl !== 'object' || !Array.isArray(tl.lines) || !tl.lines.length) {
      throw new Error('时间轴不能为空：请连接「歌词对齐」的 TIMELINE 输出并先运行');
    }
    const timelineLines = tl.lines.map((l) => ({
      text: String(l.text ?? ''), start: Number(l.start) || 0, end: Number(l.end) || 0,
    }));
    const duration = Number(tl.duration) || (Number(tl.totalMs) || 0) / 1000 || Number(audio.duration) || 0;
    const title = String(node.data.title || '').trim() || String(audio.name || '').replace(/\.[^.]+$/, '') || '音乐MV';

    const plan = planMvScenes({ lyrics, timeline: { ...tl, lines: timelineLines }, title, duration });
    let scenes = plan.scenes;
    const customScenes = Array.isArray(inputs.scenes) ? inputs.scenes : (inputs.scenes && Array.isArray(inputs.scenes.scenes) ? inputs.scenes.scenes : null);
    if (customScenes && customScenes.length) {
      scenes = scenes.map((s, i) => {
        const c = customScenes[i % customScenes.length] || {};
        return {
          ...s,
          shot: c.shot || s.shot,
          motion: c.motion || s.motion,
          prompt: c.prompt || s.prompt,
        };
      });
    }
    const imageItems = normalizeImageItems(inputs.images);
    const imagesPayload = [];
    for (let i = 0; i < imageItems.length; i++) {
      const item = imageItems[i];
      let dataUrl = item.dataUrl || '';
      if (!item.path && item.url) {
        if (/^data:/i.test(item.url)) dataUrl = item.url;
        else {
          try { dataUrl = await ctx.api.urlToDataURL(item.url); } catch { dataUrl = ''; }
        }
      }
      imagesPayload.push({
        index: i,
        path: item.path || '',
        dataUrl,
        name: item.name || `shot-${String(i + 1).padStart(2, '0')}`,
      });
    }
    scenes = attachMvImages(scenes, imageItems);

    const outputFormat = node.data.outputFormat === 'video'
      ? 'video'
      : (node.data.outputFormat === 'both' ? 'both' : 'html');
    const job = ctx.job || null;
    const setProgress = (pct, stage) => {
      if (!job) return;
      job.progress = Math.max(1, Math.min(98, pct));
      job.stage = stage;
      job.source = 'engine';
      ctx.runner?.renderQueue?.();
    };

    let videoDataUrl = '';
    if (outputFormat === 'video' || outputFormat === 'both') {
      setProgress(4, '准备同步录制 MV 视频…');
      try {
        const rendered = await renderMvVideo({
          scenes,
          images: imageItems,
          audioUrl: audio.url,
          title,
          width: 1280,
          height: 720,
          onProgress: (p, label) => setProgress(6 + p * 82, `录制 MV 视频 · ${label || ''}`),
        });
        videoDataUrl = rendered.dataUrl;
      } catch (err) {
        // 视频录制失败时，HTML MV 仍可独立完成，向用户明确报错但不隐藏已具备的交付能力。
        throw new Error(err && err.message ? err.message : String(err));
      }
    }

    setProgress(92, '整理作品文件夹并生成 HTML MV…');
    let audioPayload;
    if (audio.path) {
      audioPayload = { path: audio.path, name: audio.name || '', dataUrl: '' };
    } else {
      audioPayload = { path: '', name: audio.name || '', dataUrl: await ctx.api.urlToDataURL(audio.url) };
    }
    const res = await ctx.api.mvBuild({
      title,
      duration,
      audio: audioPayload,
      lyrics,
      timeline: { duration, totalMs: Number(tl.totalMs) || Math.round(duration * 1000), lines: timelineLines },
      scenes: scenes.map((s) => ({
        index: s.index, tag: s.tag, tagLabel: s.tagLabel, text: s.text, lines: s.lines,
        timedLines: s.timedLines, start: s.start, end: s.end, shot: s.shot, motion: s.motion,
        prompt: s.prompt, imageIndex: s.imageIndex,
      })),
      images: imagesPayload,
      videoDataUrl,
    });
    const mv = res && res.mv;
    if (!mv || !mv.html || !mv.html.url) throw new Error('MV 生成接口没有返回作品目录');
    if (ctx.onArtifactCreated) ctx.onArtifactCreated();
    const formats = [mv.html ? 'HTML' : '', mv.video ? '视频' : ''].filter(Boolean).join(' + ');
    return {
      outputs: { mv },
      summary: `音乐 MV 已生成 · ${mv.sceneCount} 幕 · ${formats} · 统一作品夹 ${mv.folder}`,
      meta: { folder: mv.folder, dir: mv.dir, duration: mv.duration, sceneCount: mv.sceneCount, hasVideo: !!mv.video },
    };
  },
};

defs['mv.preview'] = {
  category: 'video',
  title: 'MV 预览',
  menuDesc: '预览音乐 MV 视频或内嵌 HTML MV 页面',
  icon: 'i-video',
  width: 372,
  usesTask: false,
  inputs: [{ id: 'mv', label: '音乐 MV', type: 'MV' }],
  outputs: [],
  fields(node, opts) {
    const mv = previewInput(node, opts, 'mv') || (node.data && node.data.mv) || null;
    if (!mv || !mv.html || !mv.html.url) {
      return emptyPreview('i-video', '连接「音乐 MV 生成」的输出并运行后，在这里预览视频或 HTML MV。');
    }
    const title = mv.title || '音乐 MV';
    const metaBits = [
      mv.duration ? `${Math.round(mv.duration)}s` : '',
      `${Number(mv.sceneCount) || 0} 幕`,
      mv.folder ? `作品夹 ${mv.folder}` : '',
    ].filter(Boolean);
    const htmlUrl = mv.html.url;
    const videoUrl = mv.video && mv.video.url ? mv.video.url : '';
    const body = videoUrl
      ? `<video class="mv-video" controls preload="metadata" playsinline${mv.poster ? ` poster="${esc(mv.poster)}"` : ''} src="${esc(videoUrl)}"></video>`
      : `<iframe class="mv-html-frame" src="${esc(htmlUrl)}" title="${esc(title)} · HTML MV 预览" loading="lazy" allow="autoplay; fullscreen"></iframe>`;
    return `<div class="mv-preview" data-mv-preview>
      ${body}
      <div class="mv-preview-meta"><span class="pm-name" title="${esc(mv.dir || '')}">${esc(title)}</span><span>${esc(metaBits.join(' · '))}</span></div>
      <div class="btn-row">
        <button class="btn tiny outline" type="button" data-action="open-mv-html" data-url="${esc(htmlUrl)}" data-title="${esc(title)}"><svg><use href="#i-video"/></svg>打开 HTML MV</button>
        ${videoUrl ? `<button class="btn tiny outline" type="button" data-action="view-video" data-url="${esc(videoUrl)}" data-title="${esc(title)}"><svg><use href="#i-play"/></svg>放大播放</button>` : ''}
      </div>
    </div>`;
  },
  async execute(ctx, node, inputs) {
    const mv = inputs.mv || (node.data && node.data.mv);
    if (!mv || !mv.html || !mv.html.url) throw new Error('请连接「音乐 MV 生成」的 MV 输出，且上游节点已生成作品');
    return { outputs: { mv }, summary: `音乐 MV · ${mv.title || '未命名'} · ${Number(mv.sceneCount) || 0} 幕` };
  },
};

export const NODE_DEFS = defs;

export const NODE_ORDER = [
  'model.loader', 'persona.library',
  'text.input', 'text.merge', 'text.lyrics', 'text.preview',
  'image.source', 'size.preset', 'image.resize', 'image.upscale', 'image.generate',
  'image.long_split', 'image.tile_process', 'image.long_stitch', 'image.preview',
  'audio.source', 'tts.generate', 'music.generate', 'audio.align', 'audio.preview', 'timeline.preview',
  'mv.storyboard', 'mv.shots', 'mv.generate', 'mv.preview',
];

// 把 models.yaml 推导出的模型方案补上运行时字段，供节点渲染读取。
export function decorateModelsPayload(payload) {
  const models = Array.isArray(payload?.models) ? payload.models : [];
  return {
    models,
    defaults: payload?.defaults || {},
    config: payload?.config || {},
    upstream: payload?.upstream || {},
  };
}