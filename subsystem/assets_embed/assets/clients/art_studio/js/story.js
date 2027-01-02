// story.js：分镜故事视频（FL2VA 首尾帧 + TTS 配音 + BGM）的纯逻辑工具。
// 不依赖 DOM，可在浏览器节点与 Node 单测中直接复用。

export const STORY_MAX_SHOTS = 4;
export const STORY_MAX_KEYFRAMES = STORY_MAX_SHOTS + 1;

function asText(value) {
  if (value === null || value === undefined) return '';
  return String(value).trim();
}

export function clampShotCount(raw) {
  const n = Math.round(Number(raw));
  if (!Number.isFinite(n)) return 4;
  return Math.max(1, Math.min(STORY_MAX_SHOTS, n));
}

export function storyBoardText(board) {
  if (!board || typeof board !== 'object') return '';
  const lines = [];
  lines.push(`《${asText(board.title) || '未命名分镜故事'}》`);
  if (asText(board.style)) lines.push(`风格：${asText(board.style)}`);
  if (asText(board.bgmStyle)) lines.push(`配乐：${asText(board.bgmStyle)}`);
  const keyframes = Array.isArray(board.keyframes) ? board.keyframes : [];
  const shots = Array.isArray(board.shots) ? board.shots : [];
  keyframes.forEach((kf, i) => {
    lines.push(`${asText(kf?.label) || `关键帧${i + 1}`}：${asText(kf?.prompt)}`);
  });
  shots.forEach((shot, i) => {
    lines.push(`镜头${i + 1}${asText(shot?.title) ? `（${asText(shot.title)}）` : ''}：${asText(shot?.videoPrompt)}`);
    lines.push(`台词${i + 1}：${asText(shot?.dialogue) || '（无台词）'}`);
  });
  return lines.join('\n').trim();
}

export function storyKeyframePrompt(board, index) {
  const keyframes = Array.isArray(board?.keyframes) ? board.keyframes : [];
  const item = keyframes[index];
  const raw = typeof item === 'string' ? asText(item) : asText(item?.prompt);
  if (!raw) throw new Error(`缺少关键帧 ${index + 1} 的画面描述`);
  const style = asText(board?.style);
  if (!style) return raw;
  const probe = style.slice(0, Math.min(10, style.length));
  if (probe && raw.includes(probe)) return raw;
  return `统一风格：${style}。${raw}`;
}

export function buildStoryVideoPrompt(board, index) {
  const shots = Array.isArray(board?.shots) ? board.shots : [];
  const shot = shots[index] || {};
  const base = asText(shot.videoPrompt) || '人物动作自然，表情生动，镜头平稳移动';
  return `${base}。严格以首帧开始并自然过渡到尾帧，角色外观、服装与场景保持一致，动作连贯，镜头稳定，不要出现字幕、文字和水印。`;
}

export function storyVoiceCues(board) {
  const shots = Array.isArray(board?.shots) ? board.shots : [];
  const cues = [];
  shots.forEach((shot, i) => {
    const text = asText(shot?.dialogue);
    if (text) cues.push({ shotIndex: i, text });
  });
  return cues;
}

export function extractStoryJson(content) {
  let text = String(content || '').trim();
  text = text.replace(/^```(?:json)?\s*/i, '').replace(/\s*```$/i, '').trim();
  const start = text.indexOf('{');
  const end = text.lastIndexOf('}');
  if (start < 0 || end <= start) {
    throw new Error('文本模型返回的内容不是有效 JSON 对象');
  }
  const raw = text.slice(start, end + 1);
  try {
    return JSON.parse(raw);
  } catch (firstErr) {
    try {
      return JSON.parse(raw.replace(/,\s*([}\]])/g, '$1'));
    } catch {
      throw new Error(`文本模型返回的分镜 JSON 解析失败：${firstErr.message}`);
    }
  }
}

export function normalizeStoryBoard(raw, opts = {}) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
    throw new Error('分镜表必须是 JSON 对象');
  }
  const shotRaw = Array.isArray(raw.shots) ? raw.shots : null;
  if (!shotRaw || !shotRaw.length) throw new Error('分镜表缺少 shots（镜头列表）');
  if (shotRaw.length > STORY_MAX_SHOTS) {
    throw new Error(`分镜数量 ${shotRaw.length} 超过当前上限 ${STORY_MAX_SHOTS} 镜`);
  }
  const keyRaw = Array.isArray(raw.keyframes) ? raw.keyframes : [];
  if (keyRaw.length !== shotRaw.length + 1) {
    throw new Error(`分镜表需要 ${shotRaw.length + 1} 个关键帧（当前 ${keyRaw.length} 个）`);
  }
  const keyframes = keyRaw.map((item, i) => {
    const obj = typeof item === 'string' ? { prompt: item } : (item || {});
    const prompt = asText(obj.prompt || obj.description || obj.imagePrompt || obj.text);
    if (!prompt) throw new Error(`关键帧 ${i + 1} 缺少画面描述`);
    return { index: i, label: asText(obj.label) || `关键帧${i + 1}`, prompt };
  });
  const shots = shotRaw.map((item, i) => {
    const obj = typeof item === 'string' ? { videoPrompt: item } : (item || {});
    const videoPrompt = asText(obj.videoPrompt || obj.prompt || obj.action || obj.motion);
    const dialogue = asText(obj.dialogue || obj.line || obj.text || obj.tts);
    return {
      index: i,
      title: asText(obj.title) || `镜头${i + 1}`,
      videoPrompt: videoPrompt || '人物动作自然，表情生动，镜头平稳移动',
      dialogue,
    };
  });
  return {
    title: asText(raw.title) || asText(opts.titleFallback) || '未命名分镜故事',
    style: asText(raw.style || opts.style),
    bgmStyle: asText(raw.bgmStyle || raw.bgm),
    keyframes,
    shots,
    source: asText(opts.source) || 'structured',
  };
}

export function parseStoryChatResponse(content, opts = {}) {
  const raw = extractStoryJson(content);
  return normalizeStoryBoard(raw, { ...opts, source: 'model' });
}

// 未连接文本模型时的本地解析：要求“关键帧N：… / 台词N：… / 动作N：…”分行书写。
export function parseStoryScript(script, shotCountRaw, extraStyle = '') {
  const shotCount = clampShotCount(shotCountRaw);
  const text = String(script || '').replace(/\r/g, '').trim();
  if (!text) throw new Error('剧本内容不能为空');
  const lines = text.split('\n').map((line) => line.trim()).filter(Boolean);
  let title = '';
  let style = '';
  let bgmStyle = '';
  const keyframes = {};
  const dialogues = {};
  const motions = {};

  for (const line of lines) {
    const quote = line.match(/^《([^》]+)》/);
    if (quote && !title) title = quote[1].trim();
    const labeled = line.match(/^([^:：]{1,16})\s*[:：]\s*(.+)$/);
    if (!labeled) continue;
    const key = labeled[1].replace(/\s+/g, '');
    const value = labeled[2].trim();
    if (!value) continue;
    const numMatch = key.match(/(\d+)$/);
    const n = numMatch ? parseInt(numMatch[1], 10) : 0;
    if (/^(主题|标题|作品|题目|片名)$/.test(key)) { title = value; continue; }
    if (/^(风格|画风|style)$/i.test(key)) { style = value; continue; }
    if (/^(配乐|背景音乐|音乐|bgm)$/i.test(key)) { bgmStyle = value; continue; }
    if (n >= 1 && /^(关键帧|分镜帧|场景帧)/.test(key)) { keyframes[n] = value; continue; }
    if (n >= 1 && /^(台词|对白|配音)/.test(key)) { dialogues[n] = value; continue; }
    if (n >= 1 && /^(动作|运镜|镜头动作|视频动作|运动)/.test(key)) { motions[n] = value; continue; }
  }

  const missing = [];
  for (let i = 1; i <= shotCount + 1; i++) {
    if (!keyframes[i]) missing.push(`关键帧${i}`);
  }
  if (missing.length) {
    throw new Error(`未连接文本模型时需按“关键帧1：… 关键帧${shotCount + 1}：… 台词1：… 动作1：…”分行书写剧本，当前缺少：${missing.join('、')}`);
  }
  const extra = asText(extraStyle);
  if (extra) style = style ? `${style}；${extra}` : extra;

  const kfList = [];
  for (let i = 1; i <= shotCount + 1; i++) {
    kfList.push({ index: i - 1, label: `关键帧${i}`, prompt: keyframes[i] });
  }
  const shots = [];
  for (let i = 1; i <= shotCount; i++) {
    shots.push({
      index: i - 1,
      title: `镜头${i}`,
      videoPrompt: motions[i] || '人物动作自然，表情生动，镜头平稳移动',
      dialogue: dialogues[i] || '',
    });
  }
  return normalizeStoryBoard({
    title: title || '未命名分镜故事',
    style,
    bgmStyle,
    keyframes: kfList,
    shots,
  }, { source: 'script', style });
}

export const STORY_PLAN_SYSTEM_PROMPT = [
  '你是分镜导演与动画编剧。请把用户剧本改编为连续的关键帧首尾帧视频分镜，并只输出一个严格 JSON 对象，不要输出 Markdown 代码块或额外说明。',
  'JSON 结构：',
  '{',
  '  "title": "作品名",',
  '  "style": "全片统一画面风格、角色外观、服装与场景描述",',
  '  "bgmStyle": "背景音乐风格关键词",',
  '  "keyframes": [{"label": "关键帧1", "prompt": "完整独立画面描述"}, ... 共 镜头数+1 个],',
  '  "shots": [{"title": "镜头1", "videoPrompt": "只描述人物动作、表情与镜头运动", "dialogue": "这一镜的配音台词"}, ... 共 镜头数 个]',
  '}',
  '硬性约束：',
  '1. keyframes 数量必须等于 shots 数量 + 1；keyframes[i] 是第 i 镜首帧，keyframes[i+1] 是第 i 镜尾帧；相邻镜头共享同一关键帧。',
  '2. 所有 keyframes 与 shots 必须保持同一批角色的外观、服装、配色与场景一致；每个 keyframes.prompt 要写成可直接用于文生图的完整画面描述，包含 style 中的关键角色特征与画风。',
  '3. videoPrompt 只写首帧到尾帧之间自然发生的动作与运镜，不要写台词、字幕、文字或口型同步要求。',
  '4. dialogue 每句适合 4–6 秒语音朗读，建议不超过 24 个汉字；没有台词的镜头可以为空字符串。',
  '5. 内容健康、积极，避免模糊、畸形、水印等画面问题。',
].join('\n');

export function buildStoryPlanPrompt(script, shotCountRaw, extraStyle = '') {
  const shotCount = clampShotCount(shotCountRaw);
  const extra = asText(extraStyle);
  return [
    `请把下面剧本拆成 ${shotCount} 个连续镜头，输出 ${shotCount + 1} 个关键帧与 ${shotCount} 句台词。`,
    extra ? `额外画面风格要求：${extra}` : '',
    '剧本：',
    String(script || '').trim(),
  ].filter(Boolean).join('\n');
}
