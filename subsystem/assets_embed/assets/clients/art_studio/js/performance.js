// performance.js：演出视频 Performance video 前端核心。
// 负责星月科普局主持团目录、演出剧本提示词与解析归一化、时间轴编排，
// 以及浏览器 Canvas + WebAudio + MediaRecorder 实时合成演出视频。

export const PERF_ACTIONS = [
  { id: 'c01_speak_open', index: 1, category: 'host', categoryName: '基础主持', name: '说话·张嘴', usage: '与 c02 交替循环，形成 2 帧说话口型' },
  { id: 'c02_speak_closed', index: 2, category: 'host', categoryName: '基础主持', name: '说话·闭嘴', usage: '与 c01 交替循环，形成 2 帧说话口型' },
  { id: 'c03_puffed', index: 3, category: 'emotion', categoryName: '情绪表达', name: '气呼呼', usage: '闹别扭、鼓脸抗议、轻量吐槽' },
  { id: 'c04_shy', index: 4, category: 'emotion', categoryName: '情绪表达', name: '害羞', usage: '被夸奖、被看懂时的含羞反应' },
  { id: 'c05_angry', index: 5, category: 'emotion', categoryName: '情绪表达', name: '生气', usage: '强调错误结论、辟谣、吐槽伪科学' },
  { id: 'c06_laugh', index: 6, category: 'emotion', categoryName: '情绪表达', name: '开心大笑', usage: '包袱抖响、实验成功、反转时刻' },
  { id: 'c07_cry', index: 7, category: 'emotion', categoryName: '情绪表达', name: '哭泣', usage: '夸张卖惨、翻车、失败案例演绎' },
  { id: 'c08_dizzy', index: 8, category: 'state', categoryName: '状态表现', name: '晕乎乎', usage: '信息量过载、烧脑原理、绕晕了' },
  { id: 'c09_shock_oo', index: 9, category: 'state', categoryName: '状态表现', name: '吃惊 O_O', usage: '反常识结论、惊讶数据、突发反转' },
  { id: 'c10_sweat_speechless', index: 10, category: 'state', categoryName: '状态表现', name: '流汗无语', usage: '冷知识、离谱操作、无力吐槽' },
  { id: 'c11_blank', index: 11, category: 'state', categoryName: '状态表现', name: '发呆', usage: '停顿、思考、留白转场' },
  { id: 'c12_cross_no', index: 12, category: 'interact', categoryName: '互动表达', name: '双手交叉否定', usage: '辟谣、否定错误选项、强调“不是”' },
  { id: 'c13_heart', index: 13, category: 'interact', categoryName: '互动表达', name: '比爱心', usage: '点赞、求三连、感谢观众' },
  { id: 'c14_praise', index: 14, category: 'interact', categoryName: '互动表达', name: '求夸夸', usage: '答对题、完成实验、向观众邀功' },
  { id: 'c15_sit', index: 15, category: 'interact', categoryName: '互动表达', name: '乖巧坐下', usage: '听讲、片尾谢幕、安静转场' },
  { id: 'c16_magnifier', index: 16, category: 'content', categoryName: '内容辅助', name: '放大镜探索', usage: '观察细节、文献考据、实验探究' },
  { id: 'c17_drink', index: 17, category: 'content', categoryName: '内容辅助', name: '喝饮料', usage: '吃瓜、休息、插入生活化场景' },
  { id: 'c18_jump', index: 18, category: 'content', categoryName: '内容辅助', name: '跳起来', usage: '揭晓答案、高能时刻、成功庆祝' },
  { id: 'c19_carry', index: 19, category: 'content', categoryName: '内容辅助', name: '搬东西', usage: '搬运知识、道具展示、章节转场' },
  { id: 'c20_gt_lt_open', index: 20, category: 'symbol', categoryName: '符号表情', name: '(>_<)', usage: '崩溃、尴尬、用力到皱成一团' },
  { id: 'c21_wink_tongue', index: 21, category: 'symbol', categoryName: '符号表情', name: '(>.<)', usage: '调皮、眨眼、开玩笑' },
  { id: 'c22_gt_lt_closed', index: 22, category: 'symbol', categoryName: '符号表情', name: '(><)', usage: '憋笑、使劲、害羞到闭眼' },
  { id: 'c23_uwu', index: 23, category: 'symbol', categoryName: '符号表情', name: '(UwU)', usage: '卖萌、满足、软化气氛' },
  { id: 'c24_eq_eq', index: 24, category: 'symbol', categoryName: '符号表情', name: '(=_=)', usage: '无语、冷眼、平静吐槽' },
];

export const PERF_HOST_FALLBACK = [
  {
    id: 'yuehua', name: '月华', role: '犀利吐槽担当', aliases: ['yuehua', '月华', '姐姐', '大姐'],
    accent: '#D84463', accent2: '#2C2229', dark: '#2B222A', soft: '#FFECEF',
    voiceFile: 'lunar-template.wav', voiceUrl: '/api/performance/voice/yuehua', framesBase: '/api/performance/asset/yuehua/',
    defaultAction: 'c01_speak_open', voiceReady: true,
    tagline: '黑红哥特 · 一眼戳破伪科学',
    personality: '星月科普局主理人，逻辑控、审美控、刀子嘴豆腐心的大姐。先问证据和机制，最受不了含糊其辞和伪科学；嘴上嫌弃两个妹妹吵，实际最护短。',
    perspective: '理性怀疑派：先追问证据是什么、机制怎么成立、有没有反例，擅长拆穿偷换概念。',
    speechStyle: '短句连击、冷幽默、吐槽精准，常用反问和停顿制造压迫感，最后兜底总结。',
    catchphrases: ['先别急着下结论。', '证据呢？', '……你俩是来拆台的吧。', '行，我来收个尾。'],
    ttsInstruct: '清冷知性的少女音，语速中等偏稳，吐槽时带一点挑眉和嫌弃感，收束总结时沉稳笃定。',
  },
  {
    id: 'liuli', name: '琉璃', role: '温柔知识解说', aliases: ['liuli', '琉璃', '二姐', '妹妹'],
    accent: '#6E7BE8', accent2: '#8FD0FA', dark: '#3E4867', soft: '#ECF3FF',
    voiceFile: 'crystal-template.wav', voiceUrl: '/api/performance/voice/liuli', framesBase: '/api/performance/asset/liuli/',
    defaultAction: 'c02_speak_closed', voiceReady: true,
    tagline: '星辉银蓝 · 把复杂原理讲得清透',
    personality: '星月科普局领航员、温柔知识解说，也是家里的二姐。通透细腻、共情力强，表面乖巧温和，实际很有主见，偶尔一本正经地腹黑补刀。',
    perspective: '生活类比派：从普通人的感受和生活经验切入，擅长打比方、找反例、补数据。',
    speechStyle: '软萌礼貌、节奏舒缓，补刀前常先笑一下，偶尔用平静语气说出离谱真相。',
    catchphrases: ['换个角度想一下嘛。', '数据好像不是这么说的哦。', '姐姐，你这句话有漏洞。', '那我们做一个最小实验吧。'],
    ttsInstruct: '温柔清透的少女音，语速舒缓，带自然微笑感；认真补刀时语气无辜又笃定。',
  },
  {
    id: 'yutong', name: '语瞳', role: '元气甜心主持', aliases: ['yutong', '语瞳', '瞳瞳', '小瞳', '妹妹'],
    accent: '#FB7299', accent2: '#7EC8F8', dark: '#5A3B4A', soft: '#FFEAF3',
    voiceFile: 'yara-flow-template.wav', voiceUrl: '/api/performance/voice/yutong', framesBase: '/api/performance/asset/yutong/',
    defaultAction: 'c01_speak_open', voiceReady: true,
    tagline: '粉蓝星环 · 把知识点讲成糖果色',
    personality: '星月科普局新晋主持、月华和琉璃最小的妹妹，团队里的元气甜心与脑洞提问担当。好奇心旺盛、情绪外放、直球爱吐槽，脑回路跳跃，常提出看似幼稚却切中要害的问题；被夸会害羞，被敷衍会气鼓鼓，认准的事会认真查证，绝不装懂。',
    perspective: '初学者直觉派：永远站在普通观众一侧，用生活直觉和奇怪比喻追问为什么，负责把专业概念翻译成人话。',
    speechStyle: '口语化、短句多、语气词活泼，吐槽时奶凶，会接梗但不堆砌烂梗，每句都推进话题或制造互动。',
    catchphrases: ['诶等等，这不对吧？', '所以……重点到底是哪个啊！', '姐姐们别吵了，先听我说完嘛。', '这个我必须替观众问一句！', '好家伙，知识它突然攻击我。'],
    ttsInstruct: '元气清亮的少女音，语速轻快，句尾略带俏皮上扬；吐槽时奶凶但不刺耳，惊讶、委屈、得意的小情绪要分明。',
  },
];

const catalogState = {
  loaded: false,
  loading: null,
  data: {
    project: '星月科普局 · 演出视频',
    source: 'fallback',
    hosts: PERF_HOST_FALLBACK,
    actions: PERF_ACTIONS,
    bgmPresets: [],
    backgrounds: [],
    backgroundScenes: [],
    backgroundStyles: [],
    backgroundRatio: '16x9',
    backgroundLayouts: {},
    defaultHostIds: ['yuehua', 'liuli', 'yutong'],
  },
};

export function getPerfCatalog() {
  return catalogState.data;
}

export function getPerfHosts() {
  const hosts = catalogState.data.hosts || [];
  return hosts.length ? hosts : PERF_HOST_FALLBACK;
}

export function getPerfActions() {
  const list = catalogState.data.actions || [];
  return list.length ? list : PERF_ACTIONS;
}

export async function loadPerfCatalog(api, { force = false, notify = null } = {}) {
  if (catalogState.loaded && !force) return catalogState.data;
  if (catalogState.loading) return catalogState.loading;
  catalogState.loading = (async () => {
    try {
      const res = await api.performanceCatalog();
      const hosts = Array.isArray(res.hosts) && res.hosts.length ? res.hosts : PERF_HOST_FALLBACK;
      const actions = Array.isArray(res.actions) && res.actions.length ? res.actions : PERF_ACTIONS;
      catalogState.data = {
        project: res.project || '星月科普局 · 演出视频',
        source: res.source || '',
        hosts,
        actions,
        bgmPresets: Array.isArray(res.bgmPresets) ? res.bgmPresets : [],
        backgrounds: Array.isArray(res.backgrounds) ? res.backgrounds : [],
        backgroundScenes: Array.isArray(res.backgroundScenes) ? res.backgroundScenes : [],
        backgroundStyles: Array.isArray(res.backgroundStyles) ? res.backgroundStyles : [],
        backgroundRatio: res.backgroundRatio || '16x9',
        backgroundLayouts: res.backgroundLayouts && typeof res.backgroundLayouts === 'object' ? res.backgroundLayouts : {},
        defaultHostIds: Array.isArray(res.defaultHostIds) && res.defaultHostIds.length ? res.defaultHostIds : hosts.map((h) => h.id),
      };
      catalogState.loaded = true;
      if (notify) notify(`主持团已刷新：${hosts.map((h) => h.name).join('、')} · 预生成 BGM ${catalogState.data.bgmPresets.length} 首 · 背景 ${catalogState.data.backgrounds.length} 套`, 'success');
    } catch (err) {
      if (notify) notify(`主持团目录读取失败，已使用内置设定：${err && err.message ? err.message : err}`, 'error');
      catalogState.loaded = false;
    } finally {
      catalogState.loading = null;
    }
    return catalogState.data;
  })();
  return catalogState.loading;
}

export function perfAssetUrl(hostId, actionId) {
  return `/api/performance/asset/${encodeURIComponent(hostId)}/${encodeURIComponent(actionId)}.webp`;
}

export function perfHostById(raw) {
  const key = String(raw || '').trim().toLowerCase();
  if (!key) return null;
  const hosts = getPerfHosts();
  return hosts.find((h) => String(h.id).toLowerCase() === key)
    || hosts.find((h) => String(h.name).toLowerCase() === key)
    || hosts.find((h) => (h.aliases || []).some((a) => String(a).toLowerCase() === key))
    || null;
}

export function perfActionById(id) {
  return getPerfActions().find((a) => a.id === id) || null;
}

// 按情绪关键词为动作库做合理兜底（剧本模型给出非法动作时的恢复路径）。
export function perfMoodAction(mood) {
  const m = String(mood || '').toLowerCase();
  if (/气|怒|生气|吐槽|反对|辟谣|angry|puff/.test(m)) return 'c03_puffed';
  if (/笑|开心|得意|庆祝|laugh|happy/.test(m)) return 'c06_laugh';
  if (/惊|震惊|意想|shock|surprise/.test(m)) return 'c09_shock_oo';
  if (/无语|尴尬|汗|sweat|awkward/.test(m)) return 'c10_sweat_speechless';
  if (/羞|腼腆|shy/.test(m)) return 'c04_shy';
  if (/晕|烧脑|dizzy/.test(m)) return 'c08_dizzy';
  if (/哭|惨|cry/.test(m)) return 'c07_cry';
  if (/否定|不对|no/.test(m)) return 'c12_cross_no';
  if (/卖萌|撒娇|可爱|uwu/.test(m)) return 'c23_uwu';
  if (/调皮|眨眼|玩笑|wink/.test(m)) return 'c21_wink_tongue';
  if (/探|查|观察|放大镜/.test(m)) return 'c16_magnifier';
  if (/停顿|思考|blank/.test(m)) return 'c11_blank';
  return 'c01_speak_open';
}

export function perfCastIdsFromInput(input) {
  return input || getPerfCatalog().defaultHostIds || ['yuehua', 'liuli', 'yutong'];
}

export function buildPerfScriptPrompts({ topic, research = '', castIds = [], castMode = 'all', tone = '轻松爆笑但有知识含量', targetDuration = 90, transitions = 2, title = '', supplementalNotes = '' } = {}) {
  const hosts = getPerfHosts();
  const chosen = (castIds.length ? castIds : perfCastIdsFromInput()).map((id) => perfHostById(id)).filter(Boolean);
  const cast = chosen.length ? chosen : hosts;
  const autoCast = castMode === 'auto' && cast.length > 1;
  const actions = getPerfActions();
  const lineTarget = Math.max(12, Math.min(48, Math.round((Number(targetDuration) || 90) / 4.2)));
  const trCount = Math.max(0, Math.min(10, Math.round(Number(transitions) || 0)));
  const hostRoster = cast.map((h) => [
    `【${h.name}（${h.id}）· ${h.role}】`,
    `人设：${h.personality || ''}`,
    `观点：${h.perspective || ''}`,
    `说话风格：${h.speechStyle || ''}`,
    `口头禅参考：${(h.catchphrases || []).join(' / ')}`,
    `互动关系：${h.dynamics || ''}`,
  ].join('\n')).join('\n\n');
  const actionList = actions.map((a) => `${a.id} = ${a.name}（${a.usage || ''}）`).join('\n');

  const system = `你是星月科普局的演出总导演与编剧，负责把任意话题素材编排成「三人科普对话演出视频」的完整剧本。

【主持团人设】
${hostRoster}

【动作库（action 必须严格从以下 ID 中选择）】
${actionList}

【硬性要求】
1. 只输出一个严格合法的 JSON 对象，不要输出 Markdown、解释或注释。
2. 这是真实姐妹相处式的群聊演出：轻松、有趣、互动流畅；必须有观点冲突、互相调侃、互怼和温柔补刀，严禁三个人轮流做生硬单向科普。每人说话要符合各自人设、立场和口头禅，不串味。
3. 话题推进要有完整起承转合，建议 3–5 幕：
   - 开场钩子：用反常识问题或生活场景抓住观众，语瞳替观众问出第一反应；
   - 冲突展开：月华质疑证据/机制，琉璃给生活类比或补数据，语瞳脑洞追问或吐槽；
   - 递进反转：补关键事实、案例或最小实验，出现至少一次互怼/补刀和一次反转；
   - 收束谢幕：最后 2–3 句必须专门承担收尾职责，不能停在知识点上突然结束——月华用一句利落金句总结全场，琉璃温柔补一句祝福或余味，语瞳向观众提问/求互动并用自然的告别语收尾（如“记得点赞关注，我们下期见”）。最后一句必须是明确的谢幕/道别或下期预告，动作优先选用 c13_heart、c14_praise、c15_sit 等谢幕动作，不要喊生硬口号，也不要再开启新知识点。
4. ${autoCast
    ? `本次可出场角色池：${cast.map((h) => `${h.id}(${h.name})`).join('、')}。请根据话题适配性动态决定出场人数（1–3 位）与对应角色，并在 JSON 顶层增加 "cast": [所选角色 ID 数组]；lines 的 speaker 只能使用被选中的角色，确保被选中的每位角色都有足够发言，未被选中的角色不出现。`
    : `本次出演角色只能使用这些 speaker：${cast.map((h) => `${h.id}(${h.name})`).join('、')}。这是全员/指定阵容，每位角色都要有足够发言，不能有人全程沉默；JSON 顶层可省略 cast 字段。`}
5. 台词数量约 ${lineTarget} 句（可上下浮动 15%），每句 18–65 个汉字，口语化、短句为主，不要出现“旁白”或舞台说明。
6. 剧本必须包含恰好 ${trCount} 个转场（transitions 数组长度 = ${trCount}）；afterLine 表示在第几句台词之后切入转场，必须是 1 到 lines.length-1 之间严格递增且不重复的整数，转场之间要留足剧情段落。每个转场给出 title、caption 和适合生成转场 CG 的 cgPrompt${trCount === 0 ? '；本次不设转场，transitions 必须为空数组 []' : ''}。
7. 每个场景给出 title、purpose、backgroundPrompt（可直接用于文生图的背景画面描述，不要出现具体角色）与 bgmMood。
8. 每句台词给出：speaker、text、mood（情绪）、action（动作 ID）、sceneId（对应 scenes.id）、visualPrompt（这一句讲解配图/道具特写/示意图的画面描述）、pauseAfter（句后停顿秒数，0.2–0.8）。
9. bgm 字段给出适合本次话题的轻快科普演出背景音乐设定：title、style（音乐风格，需适合纯音乐/BGM，可附简短歌词或哼唱提示）、lyrics（若风格为纯器乐可留空或写简短主题哼唱词）、volume（0.15–0.4）。
10. 如果提供了联网检索资料，必须吸收其中的关键事实与数据，但不能照搬大段原文。
11. 必须给出 outro 片尾谢幕卡文案：message（一句收束本期看点的金句/余味，26–44 字）、signoff（一句对观众的互动与道别，如“记得点赞关注，我们下期接着聊！”，12–26 字）、teaser（可选的下期预告短句，可留空字符串）。outro 要自然承接最后一句台词，不能重复台词原文。

【JSON 结构】
{
  "title": "演出标题",
  "subtitle": "一句副标题",
  "logline": "一句话看点",
  ${autoCast ? '"cast": ["从角色池选中的角色 ID"],\n  ' : ''}"scenes": [
    { "id": "s1", "title": "幕标题", "purpose": "这一幕的剧情任务", "backgroundPrompt": "背景画面描述", "bgmMood": "情绪" }
  ],
  "transitions": [
    { "afterLine": 6, "title": "转场标题", "caption": "转场短句", "cgPrompt": "转场 CG 画面描述" }
  ],
  "lines": [
    { "speaker": "${cast[0].id}", "text": "台词内容", "mood": "惊讶", "action": "c09_shock_oo", "sceneId": "s1", "visualPrompt": "配图画面描述", "pauseAfter": 0.32 }
  ],
  "outro": { "message": "一句收束金句", "signoff": "记得点赞关注，我们下期见！", "teaser": "下期预告（可留空）" },
  "bgm": { "title": "BGM 名称", "style": "音乐风格描述", "lyrics": "可选简短哼唱词", "volume": 0.26 }
}`;

  const parts = [
    `【本次演出话题素材】\n${String(topic || '').trim() || '（未提供话题，请围绕日常生活中的一个有趣冷知识自行策划一期科普演出）'}`,
    `【出演阵容】\n${autoCast ? `角色池（按话题动态调整出场人数）：${cast.map((h) => `${h.name}（${h.id}，${h.role}）`).join('、')}` : cast.map((h) => `${h.name}（${h.id}，${h.role}）`).join('、')}`,
    `【风格基调】${tone || '轻松有趣、姐妹互怼、有知识含量'}`,
    `【目标时长】约 ${Number(targetDuration) || 90} 秒`,
    `【转场数量】恰好 ${trCount} 个`,
    `【台词数量】约 ${lineTarget} 句`,
  ];
  if (String(title || '').trim()) parts.push(`【指定标题】${String(title).trim()}`);
  if (String(research || '').trim()) parts.push(`【联网检索资料（请提炼事实，不要逐段照抄）】\n${String(research).trim()}`);
  if (String(supplementalNotes || '').trim()) parts.push(`【补充要求】\n${String(supplementalNotes).trim()}`);
  parts.push('请严格按 system 中的 JSON 结构输出。');
  return { system, prompt: parts.join('\n\n') };
}

function stripJsonFence(raw) {
  let text = String(raw || '').trim();
  text = text.replace(/^```(?:json)?\s*/i, '').replace(/\s*```$/i, '').trim();
  const start = text.indexOf('{');
  if (start < 0) return text;
  // 按括号配对截取根 JSON 对象；若对象未闭合（模型截断）则保留到结尾供补齐修复。
  let inStr = false;
  let escaped = false;
  let depth = 0;
  for (let i = start; i < text.length; i++) {
    const ch = text[i];
    if (inStr) {
      if (escaped) { escaped = false; continue; }
      if (ch === '\\') { escaped = true; continue; }
      if (ch === '"') inStr = false;
      continue;
    }
    if (ch === '"') { inStr = true; continue; }
    if (ch === '{') depth++;
    else if (ch === '}') {
      depth--;
      if (depth === 0) return text.slice(start, i + 1);
    }
  }
  return text.slice(start);
}

// 修复 LLM 常见 JSON 语法问题：字符串内未转义的英文双引号、直接换行、尾随逗号。
function repairPerfJsonText(text) {
  let out = '';
  let inStr = false;
  let escaped = false;
  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (!inStr) {
      if (ch === '"') inStr = true;
      out += ch;
      continue;
    }
    if (escaped) { out += ch; escaped = false; continue; }
    if (ch === '\\') { out += ch; escaped = true; continue; }
    if (ch === '\n') { out += '\\n'; continue; }
    if (ch === '\r') { out += '\\r'; continue; }
    if (ch === '\t') { out += '\\t'; continue; }
    if (ch === '"') {
      // 只有后面紧跟合法分隔符时才视为字符串结束，否则按正文引号转义。
      let j = i + 1;
      while (j < text.length && /\s/.test(text[j])) j++;
      const next = text[j] || '';
      if (next === '' || next === ',' || next === ':' || next === '}' || next === ']') {
        inStr = false;
        out += '"';
      } else {
        out += '\\"';
      }
      continue;
    }
    out += ch;
  }
  return out.replace(/,\s*([}\]])/g, '$1');
}

// 模型输出被截断时补齐未闭合的字符串/数组/对象，尽量保住已生成的台词。
function closeTruncatedPerfJson(text) {
  let inStr = false;
  let escaped = false;
  const stack = [];
  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (inStr) {
      if (escaped) { escaped = false; continue; }
      if (ch === '\\') { escaped = true; continue; }
      if (ch === '"') inStr = false;
      continue;
    }
    if (ch === '"') { inStr = true; continue; }
    if (ch === '{') stack.push('}');
    else if (ch === '[') stack.push(']');
    else if ((ch === '}' || ch === ']') && stack.length && stack[stack.length - 1] === ch) stack.pop();
  }
  let tail = inStr ? '"' : '';
  while (stack.length) tail += stack.pop();
  return text + tail;
}

export function parsePerfScriptJson(raw) {
  const cleaned = stripJsonFence(raw);
  try { return JSON.parse(cleaned); } catch (firstErr) {
    const repaired = repairPerfJsonText(cleaned);
    try { return JSON.parse(repaired); } catch { /* 尝试截断补齐 */ }
    try { return JSON.parse(closeTruncatedPerfJson(repaired)); } catch { /* 保留原始错误 */ }
    throw firstErr;
  }
}

function normalizeSpeakerId(raw, castIds) {
  const host = perfHostById(raw);
  if (host && castIds.includes(host.id)) return host.id;
  if (host && !castIds.length) return host.id;
  if (castIds.includes(String(raw || '').trim())) return String(raw).trim();
  return castIds[0] || (host ? host.id : 'yuehua');
}

function estimateLineSeconds(text) {
  const n = Array.from(String(text || '')).length;
  return Math.max(1.2, Math.min(9.5, n / 4.6 + 0.55));
}

// 解析并归一化 AI 演出剧本：保证台词、角色、动作、场景、转场数量与时间轴结构合法。
export function normalizePerfScript(raw, { castIds = [], castMode = 'all', transitionCount = 2, targetDuration = 90, titleFallback = '', topic = '' } = {}) {
  let parsed = raw;
  if (typeof raw === 'string') parsed = parsePerfScriptJson(raw);
  if (!parsed || typeof parsed !== 'object') throw new Error('演出剧本不是合法的 JSON 对象');

  const hosts = getPerfHosts();
  let castPool = (Array.isArray(castIds) && castIds.length ? castIds : [])
    .map((x) => perfHostById(x)?.id || String(x || '').trim())
    .filter(Boolean);
  castPool = Array.from(new Set(castPool));
  if (!castPool.length) castPool = perfCastIdsFromInput();
  castPool = castPool.filter((id) => hosts.some((h) => h.id === id));
  if (!castPool.length) castPool = hosts.map((h) => h.id);
  let castIdsClean = castPool;
  if (castMode === 'auto') {
    const picked = (Array.isArray(parsed.cast) ? parsed.cast : [])
      .map((x) => perfHostById(x)?.id || String(x || '').trim())
      .filter((id) => castPool.includes(id));
    const uniquePicked = Array.from(new Set(picked)).slice(0, 3);
    if (uniquePicked.length) castIdsClean = uniquePicked;
  }

  // 场景
  let rawScenes = Array.isArray(parsed.scenes) ? parsed.scenes : [];
  const scenes = [];
  const sceneIds = new Set();
  for (let i = 0; i < Math.min(rawScenes.length, 8); i++) {
    const s = rawScenes[i] || {};
    let id = String(s.id || `s${i + 1}`).trim() || `s${i + 1}`;
    if (sceneIds.has(id)) id = `s${i + 1}`;
    sceneIds.add(id);
    scenes.push({
      id,
      title: String(s.title || `第 ${i + 1} 幕`).trim(),
      purpose: String(s.purpose || '').trim(),
      backgroundPrompt: String(s.backgroundPrompt || '').trim(),
      bgmMood: String(s.bgmMood || '').trim(),
    });
  }
  if (!scenes.length) {
    scenes.push(
      { id: 's1', title: '开场钩子', purpose: '抛出反常识问题', backgroundPrompt: '星月科普局直播间，星夜窗景与柔和舞台灯，明亮粉蓝配色，无人物', bgmMood: '轻快好奇' },
      { id: 's2', title: '观点交锋', purpose: '展开冲突与解释', backgroundPrompt: '星月实验室桌面，显微镜、星图与发光资料卡，蓝紫赛博科普风，无人物', bgmMood: '灵动推进' },
      { id: 's3', title: '收束互动', purpose: '反转总结与互动', backgroundPrompt: '星月演播厅全景，暖金色聚光灯与星屑，氛围热闹，无人物', bgmMood: '明亮收束' },
    );
  }

  const rawLines = Array.isArray(parsed.lines) ? parsed.lines : (Array.isArray(parsed.dialogues) ? parsed.dialogues : []);
  if (!rawLines.length) throw new Error('演出剧本缺少 lines 台词数组');
  const validActions = new Set(getPerfActions().map((a) => a.id));
  const sceneOrder = scenes.map((s) => s.id);
  let lastSpeaker = '';
  const lines = [];
  for (let i = 0; i < rawLines.length; i++) {
    const l = rawLines[i] || {};
    const text = String(l.text || l.content || '').replace(/\s+/g, ' ').trim();
    if (!text) continue;
    let speaker = normalizeSpeakerId(l.speaker || l.role || l.name, castIdsClean);
    // 避免模型连续让同一人长篇独白：两个以上角色时连续同人超过 2 句则轮换。
    if (castIdsClean.length > 1 && speaker === lastSpeaker) {
      const sameStreak = lines.slice(-2).every((x) => x.speaker === lastSpeaker);
      if (sameStreak) {
        const idx = castIdsClean.indexOf(speaker);
        speaker = castIdsClean[(idx + 1) % castIdsClean.length];
      }
    }
    lastSpeaker = speaker;
    const host = perfHostById(speaker);
    const mood = String(l.mood || '').trim() || '自然';
    let action = String(l.action || '').trim();
    if (!validActions.has(action)) action = perfMoodAction(mood);
    if (action === 'c01_speak_open' || action === 'c02_speak_closed') action = host?.defaultAction || action;
    let sceneId = String(l.sceneId || '').trim();
    if (!sceneIds.has(sceneId)) {
      const sceneIdx = Math.min(scenes.length - 1, Math.floor((i * scenes.length) / rawLines.length));
      sceneId = sceneOrder[sceneIdx] || scenes[0].id;
    }
    const pauseRaw = Number(l.pauseAfter);
    const pauseAfter = Number.isFinite(pauseRaw) && pauseRaw > 0 ? Math.max(0.18, Math.min(0.9, pauseRaw)) : 0.32;
    lines.push({
      speaker,
      speakerName: host?.name || String(l.speakerName || speaker),
      text,
      mood,
      action,
      sceneId,
      visualPrompt: String(l.visualPrompt || '').trim(),
      pauseAfter,
    });
  }
  if (!lines.length) throw new Error('演出剧本没有有效台词');
  // 如果出演阵容有 2–3 人但某一角色完全没说话，把少量台词自然改派给缺席角色（保持文本与场景）。
  const spoken = new Set(lines.map((l) => l.speaker));
  const silent = castIdsClean.filter((id) => !spoken.has(id));
  if (silent.length && lines.length >= castIdsClean.length * 2) {
    let si = 0;
    for (let i = 0; i < lines.length && si < silent.length; i++) {
      if (i > 0 && i < lines.length - 1 && i % 3 === 1) {
        const id = silent[si];
        const host = perfHostById(id);
        lines[i].speaker = id;
        lines[i].speakerName = host?.name || id;
        lines[i].action = host?.defaultAction || lines[i].action;
        si++;
      }
    }
  }

  // 转场数量严格对齐本次配置。
  const wantCount = Math.max(0, Math.min(10, Math.round(Number(transitionCount) || 0), Math.max(0, lines.length - 1)));
  let rawTrs = Array.isArray(parsed.transitions) ? parsed.transitions.slice() : [];
  const trs = [];
  const usedAfter = new Set();
  const evenlyAfter = (idx) => Math.max(1, Math.min(lines.length - 1, Math.round(((idx + 1) * lines.length) / (wantCount + 1))));
  for (let i = 0; i < wantCount; i++) {
    const t = rawTrs[i] || {};
    let after = Number(t.afterLine);
    if (!Number.isFinite(after)) after = evenlyAfter(i);
    after = Math.round(after);
    after = Math.max(1, Math.min(lines.length - 1, after));
    let guard = 0;
    while (usedAfter.has(after) && guard < lines.length) {
      after = after < lines.length - 1 ? after + 1 : 1;
      guard++;
    }
    usedAfter.add(after);
    trs.push({
      index: i + 1,
      afterLine: after,
      title: String(t.title || '幕间').trim(),
      caption: String(t.caption || '').trim(),
      cgPrompt: String(t.cgPrompt || t.prompt || '').trim(),
    });
  }
  // 严格递增按 afterLine 排序并重排 index；如果平均分布更合理（模型位置全部挤在一起），保持模型有效位置即可。
  trs.sort((a, b) => a.afterLine - b.afterLine);
  trs.forEach((t, i) => { t.index = i + 1; });

  const rawBgm = parsed.bgm && typeof parsed.bgm === 'object' ? parsed.bgm : {};
  const vol = Number(rawBgm.volume);
  const bgm = {
    title: String(rawBgm.title || '').trim() || '星月科普轻快主题',
    style: String(rawBgm.style || '').trim() || '轻快俏皮的弦乐与电子拨弦，科普演出背景音乐，节奏明亮不抢人声',
    lyrics: String(rawBgm.lyrics || '').trim(),
    volume: Number.isFinite(vol) && vol > 0 ? Math.max(0.08, Math.min(0.6, vol)) : 0.26,
  };

  const rawOutro = parsed.outro && typeof parsed.outro === 'object' ? parsed.outro : {};
  // 片尾卡自带「下期预告」标签；去掉模型可能重复写在前面的同义前缀，避免出现两条标签。
  let teaserRaw = String(rawOutro.teaser || rawOutro.next || '').trim();
  for (let i = 0; i < 3; i++) {
    const before = teaserRaw;
    teaserRaw = teaserRaw.replace(/^(?:下期预告|下期看点|下期聊(?!聊)|下期见|下期(?!预告|看点|聊|见)|预告)\s*[:：·\-—]?\s*/, '').trim();
    if (teaserRaw === before) break;
  }
  const outro = {
    message: String(rawOutro.message || rawOutro.summary || '').trim() || String(parsed.logline || '').trim() || '本期就聊到这里，感谢你的陪伴。',
    signoff: String(rawOutro.signoff || rawOutro.bye || '').trim() || '感谢观看 · 记得点赞关注，我们下期见！',
    teaser: teaserRaw,
  };

  // 估算时长（供展示与进度参考；最终时间轴由真实 TTS 音频时长决定）。
  let est = 0.65;
  for (let i = 0; i < lines.length; i++) {
    est += estimateLineSeconds(lines[i].text) + lines[i].pauseAfter;
    if (trs.some((t) => t.afterLine === i + 1)) est += 1.6;
  }
  est += 0.25 + 3.6;

  return {
    title: String(parsed.title || titleFallback || '星月科普局演出').trim(),
    subtitle: String(parsed.subtitle || '').trim(),
    logline: String(parsed.logline || '').trim(),
    topic: String(topic || '').trim(),
    cast: castIdsClean,
    scenes,
    transitions: trs,
    lines,
    outro,
    bgm,
    estimatedDuration: Math.round(est * 10) / 10,
    targetDuration: Number(targetDuration) || 90,
  };
}

const roundSecond = (v) => Math.round((Number(v) || 0) * 100) / 100;
function formatClock(sec) {
  const total = Math.max(0, Math.floor(Number(sec) || 0));
  return `${String(Math.floor(total / 60)).padStart(2, '0')}:${String(total % 60).padStart(2, '0')}`;
}
const PERF_LEAD_IN = 0.65;
const PERF_DEFAULT_GAP = 0.32;
const PERF_TRANSITION_GAP = 1.78;
const PERF_OUTRO_DELAY = 0.25;
const PERF_OUTRO_DURATION = 3.6;

// 动作帧切换的 Q 弹缩放：每次切换触发一次独立阻尼震荡，约 0.56s 回弹收束。
export const PERF_ELASTIC_DURATION = 0.56;
export const PERF_ELASTIC_AMPLITUDE = 0.30;
export function perfElasticPop(elapsed) {
  const t = Number(elapsed);
  if (!Number.isFinite(t) || t <= 0 || t >= PERF_ELASTIC_DURATION) return 0;
  const p = t / PERF_ELASTIC_DURATION;
  return PERF_ELASTIC_AMPLITUDE * Math.exp(-3.2 * p) * Math.sin(Math.PI * 2 * 1.35 * p);
}

// 背景包场景/风格选择规则，与后端 performance_build.go 的 choosePerfSceneVisual 保持一致。
const PERF_BG_SCENE_RULES = [
  { scene: 'starlit_observatory', keywords: ['星', '夜', '月亮', '宇宙', '天文', '银河', '深夜', '梦', '观测'] },
  { scene: 'explainer_studio', keywords: ['讲解', '原理', '实验', '图表', '数据', '机制', '科普', '拆解', '步骤', '解释', '为什么', '大屏', '图文', '示意图'] },
  { scene: 'roundtable_room', keywords: ['圆桌', '讨论', '辩论', '观点', '争议', '话题', '互怼', '碰撞', '会诊', '白板', '围桌'] },
  { scene: 'chat_room', keywords: ['闲聊', '聊天', '开场', '日常', '生活', '吐槽', '寒暄', '分享', '心情'] },
  { scene: 'interview_lounge', keywords: ['访谈', '采访', '对谈', '问答', '连麦', '人物', '故事'] },
  { scene: 'formal_stage', keywords: ['演讲', '发布', '报告', '总结', '正式', '陈述', '仪式'] },
];
const PERF_BG_SCENE_ROTATION = ['explainer_studio', 'roundtable_room', 'starlit_observatory', 'chat_room', 'interview_lounge', 'formal_stage'];
const PERF_BG_ASTRO_HINTS = ['宇宙', '天文', '物理', '科技', '星空', '银河'];

function countPerfKeyword(text, kw) {
  if (!kw) return 0;
  return String(text || '').split(kw).length - 1;
}

// 为剧本场景选择内嵌背景包中的场景类型、风格与 16:9 站位布局。
export function perfChooseSceneVisual(scene = {}, index = 0, catalog = catalogState.data) {
  const cat = catalog && typeof catalog === 'object' ? catalog : {};
  const items = Array.isArray(cat.backgrounds) ? cat.backgrounds : [];
  const scenes = Array.isArray(cat.backgroundScenes) ? cat.backgroundScenes : [];
  const styles = Array.isArray(cat.backgroundStyles) ? cat.backgroundStyles : [];
  if (!items.length) return { sceneType: '', style: '', layout: null, background: '' };
  const knownScene = (id) => scenes.some((s) => s.id === id) || items.some((b) => b.scene === id);
  const knownStyle = (id) => styles.some((s) => s.id === id) || items.some((b) => b.style === id);
  const raw = scene && typeof scene === 'object' ? scene : {};
  const text = [raw.title, raw.purpose, raw.backgroundPrompt, raw.bgmMood].map((v) => String(v || '')).join(' ');
  let sceneType = String(raw.sceneType || '').trim();
  if (!knownScene(sceneType)) {
    let bestScore = 0;
    sceneType = '';
    for (const rule of PERF_BG_SCENE_RULES) {
      if (!knownScene(rule.scene)) continue;
      let score = 0;
      for (const kw of rule.keywords) score += countPerfKeyword(text, kw);
      if (score > bestScore) { bestScore = score; sceneType = rule.scene; }
    }
    if (!sceneType) {
      for (let k = 0; k < PERF_BG_SCENE_ROTATION.length; k++) {
        const candidate = PERF_BG_SCENE_ROTATION[(index + k) % PERF_BG_SCENE_ROTATION.length];
        if (knownScene(candidate)) { sceneType = candidate; break; }
      }
    }
    if (!sceneType) sceneType = items[0].scene || '';
  }
  let styleId = String(raw.style || '').trim();
  if (!knownStyle(styleId)) {
    if (sceneType === 'starlit_observatory') styleId = 'starry';
    else if (sceneType === 'chat_room' || sceneType === 'interview_lounge') styleId = 'cozy';
    else {
      styleId = 'clean';
      if (PERF_BG_ASTRO_HINTS.some((kw) => text.includes(kw))) styleId = 'starry';
    }
    if (!knownStyle(styleId)) styleId = (styles[0] && styles[0].id) || items[0].style || '';
  }
  const bgItem = items.find((b) => b.scene === sceneType && b.style === styleId)
    || items.find((b) => b.scene === sceneType)
    || null;
  const layout = (cat.backgroundLayouts && cat.backgroundLayouts[sceneType]) || null;
  return { sceneType, style: styleId, layout, background: bgItem ? bgItem.url || '' : '' };
}

// 将背景包场景选择写回剧本副本，保证前端录制视频与后端 HTML 归档使用同一套舞台。
export function enrichPerfScriptScenes(script = {}) {
  const list = Array.isArray(script.scenes) ? script.scenes : [];
  const cat = catalogState.data;
  if (!list.length || !Array.isArray(cat.backgrounds) || !cat.backgrounds.length) return script;
  const scenes = list.map((sc, i) => {
    const picked = perfChooseSceneVisual(sc, i, cat);
    if (!picked.sceneType) return sc;
    return { ...sc, sceneType: picked.sceneType, style: picked.style };
  });
  return { ...script, scenes };
}

function normalizeTransitionList(script, lineCount) {
  const list = Array.isArray(script.transitions) ? script.transitions.slice() : [];
  if (lineCount < 2) return [];
  const used = new Set();
  const out = [];
  for (const t of list) {
    let after = Number(t.afterLine);
    if (!Number.isFinite(after)) continue;
    after = Math.max(1, Math.min(lineCount - 1, Math.round(after)));
    let guard = 0;
    while (used.has(after) && guard < lineCount) {
      after = after < lineCount - 1 ? after + 1 : 1;
      guard++;
    }
    if (used.has(after)) continue;
    used.add(after);
    out.push({ ...t, afterLine: after });
  }
  out.sort((a, b) => a.afterLine - b.afterLine);
  out.forEach((t, i) => { t.index = i + 1; });
  return out;
}

// 构建与后端 performance_build.go 结构一致的时间数据（供浏览器录制与预览节点使用）。
export function buildPerfShow({
  title = '', presentation = 'dialogue', script = {}, voiceLines = [], visuals = {}, bgm = null,
} = {}) {
  const hosts = getPerfHosts();
  const hostById = new Map(hosts.map((h) => [h.id, h]));
  const aliasToId = new Map();
  hosts.forEach((h) => {
    [h.id, h.name, ...(h.aliases || [])].forEach((a) => {
      const k = String(a || '').trim().toLowerCase();
      if (k && !aliasToId.has(k)) aliasToId.set(k, h.id);
    });
  });
  const resolveHost = (raw) => {
    const k = String(raw || '').trim().toLowerCase();
    if (!k) return '';
    if (hostById.has(k)) return k;
    return aliasToId.get(k) || '';
  };
  const wantCast = Array.isArray(script.cast) && script.cast.length ? script.cast : hosts.map((h) => h.id);
  const castIds = [];
  for (const raw of wantCast) {
    const id = resolveHost(raw);
    if (id && !castIds.includes(id)) castIds.push(id);
  }
  if (!castIds.length) hosts.forEach((h) => castIds.push(h.id));
  if (!Array.isArray(voiceLines) || !voiceLines.length) throw new Error('没有逐句配音数据：请先运行「演出配音」节点');

  const lines = [];
  for (let i = 0; i < voiceLines.length; i++) {
    const raw = voiceLines[i] || {};
    const text = String(raw.text || '').trim();
    if (!text) continue;
    const speaker = resolveHost(raw.speaker) || castIds[i % castIds.length];
    const host = hostById.get(speaker) || { id: speaker, name: raw.speakerName || speaker, defaultAction: 'c01_speak_open', accent: '#f6c177' };
    const actionRaw = String(raw.action || '').trim();
    const action = perfActionById(actionRaw) ? actionRaw : (host.defaultAction && perfActionById(host.defaultAction) ? host.defaultAction : 'c01_speak_open');
    const audio = raw.audio || {};
    const audioSrc = audio.dataUrl || audio.url || '';
    const dur = Number(audio.duration) || Number(raw.duration) || 0;
    if (!audioSrc) throw new Error(`第 ${i + 1} 句配音缺少音频地址，请重新运行「演出配音」节点`);
    if (!(dur > 0)) throw new Error(`第 ${i + 1} 句配音缺少有效时长，请重新运行「演出配音」节点`);
    lines.push({
      index: lines.length,
      speaker,
      speakerName: String(raw.speakerName || host.name || speaker).trim(),
      text,
      mood: String(raw.mood || '').trim(),
      action,
      sceneId: String(raw.sceneId || '').trim(),
      duration: roundSecond(dur),
      audio: audioSrc,
      audioPath: audio.path || '',
      audioName: audio.name || '',
      visuals: [],
    });
  }
  if (!lines.length) throw new Error('没有有效演出配音台词');
  for (const ln of lines) {
    const hid = resolveHost(ln.speaker);
    if (hid && !castIds.includes(hid)) castIds.push(hid);
  }

  // 场景
  const scenes = [];
  const sceneMap = new Map();
  const rawScenes = Array.isArray(script.scenes) && script.scenes.length ? script.scenes : [{ id: 's1', title: '正片' }];
  rawScenes.forEach((s, i) => {
    let id = String(s.id || `s${i + 1}`).trim() || `s${i + 1}`;
    if (sceneMap.has(id)) id = `s${i + 1}`;
    const title = String(s.title || `第 ${i + 1} 幕`).trim();
    const picked = perfChooseSceneVisual({
      title, purpose: s.purpose, backgroundPrompt: s.backgroundPrompt, bgmMood: s.bgmMood,
      sceneType: s.sceneType, style: s.style,
    }, i, catalogState.data);
    const item = { id, title, background: picked.background || '', backgroundSource: picked.background ? 'embedded' : '' };
    if (picked.sceneType) {
      item.sceneType = picked.sceneType;
      item.style = picked.style;
      if (picked.layout) item.layout = picked.layout;
    }
    sceneMap.set(id, item);
    scenes.push(item);
  });
  lines.forEach((ln, i) => {
    if (!ln.sceneId || !sceneMap.has(ln.sceneId)) {
      const idx = Math.min(scenes.length - 1, Math.floor((i * scenes.length) / lines.length));
      ln.sceneId = scenes[idx].id;
    }
  });

  // 视觉素材：背景 / 配图 / 转场 CG
  const visualInput = visuals || {};
  const srcOf = (media) => (media && (media.dataUrl || media.url)) || '';
  (visualInput.backgrounds || []).forEach((bg, i) => {
    const sid = bg.sceneId || (scenes[i] && scenes[i].id);
    const sc = sceneMap.get(sid);
    const src = srcOf(bg.image);
    if (sc && src) { sc.background = src; sc.backgroundSource = 'custom'; }
  });
  const visualSeq = new Map();
  (visualInput.visuals || []).forEach((v, i) => {
    const li = Number(v.lineIndex);
    const src = srcOf(v.image);
    if (!Number.isInteger(li) || li < 0 || li >= lines.length || !src) return;
    const seq = (visualSeq.get(li) || 0) + 1;
    visualSeq.set(li, seq);
    lines[li].visuals.push(src);
  });

  // 转场与时间轴
  const trs = normalizeTransitionList(script, lines.length);
  const trImages = new Map();
  (visualInput.transitions || []).forEach((tv, i) => {
    const src = srcOf(tv.image);
    if (!src || !trs.length) return;
    let idx = Number(tv.index) > 0 && Number(tv.index) <= trs.length ? Number(tv.index) - 1 : -1;
    if (idx < 0) idx = trs.findIndex((t) => t.afterLine === Number(tv.afterLine));
    if (idx < 0) idx = i % trs.length;
    if (!trImages.has(idx)) trImages.set(idx, src);
  });

  const afterToTr = new Map();
  trs.forEach((t, i) => afterToTr.set(t.afterLine, i));
  const transitions = [];
  let cursor = PERF_LEAD_IN;
  for (let i = 0; i < lines.length; i++) {
    const ln = lines[i];
    ln.start = roundSecond(cursor);
    ln.end = roundSecond(cursor + ln.duration);
    cursor = ln.end;
    const rawPause = Number(voiceLines[i]?.pauseAfter);
    let gap = Number.isFinite(rawPause) && rawPause > 0 ? rawPause : PERF_DEFAULT_GAP;
    gap = Math.max(0.18, Math.min(1.15, gap));
    cursor += gap;
    if (afterToTr.has(i + 1)) {
      const ti = afterToTr.get(i + 1);
      const t = trs[ti];
      const start = roundSecond(ln.end + 0.08);
      const end = roundSecond(start + 1.58);
      const nextScene = lines[i + 1] && sceneMap.get(lines[i + 1].sceneId);
      const chapterTitle = nextScene && nextScene.title && !/^第\s*\d+\s*幕$/.test(nextScene.title) ? nextScene.title : '幕间';
      transitions.push({
        index: t.index || ti + 1,
        afterLine: t.afterLine,
        title: t.title || chapterTitle,
        caption: t.caption || '',
        image: trImages.get(ti) || '',
        start,
        end,
      });
      if (cursor < ln.end + PERF_TRANSITION_GAP) cursor = ln.end + PERF_TRANSITION_GAP;
    }
  }
  transitions.sort((a, b) => a.start - b.start);
  transitions.forEach((t, i) => { t.index = i + 1; });
  // 片尾谢幕：最后一句后留一小拍呼吸，再进入固定时长的「本期完」谢幕卡。
  const outroStart = roundSecond(cursor + PERF_OUTRO_DELAY);
  const outroEnd = roundSecond(outroStart + PERF_OUTRO_DURATION);
  const duration = outroEnd;
  const rawOutro = script.outro && typeof script.outro === 'object' ? script.outro : {};
  const showOutro = {
    start: outroStart,
    end: outroEnd,
    message: String(rawOutro.message || '').trim() || '本期就聊到这里，感谢你的陪伴。',
    signoff: String(rawOutro.signoff || '').trim() || '感谢观看 · 记得点赞关注，我们下期见！',
    teaser: String(rawOutro.teaser || '').trim(),
  };

  // 主持团动作帧（录制时直接走表演资源接口；后端出片时复制进作品夹）
  const cast = castIds.map((id) => {
    const h = hostById.get(id) || PERF_HOST_FALLBACK.find((x) => x.id === id) || { id, name: id, role: '', accent: '#f6c177', accent2: '#7f6cff', dark: '#221a2c', soft: '#fff' };
    const actionSet = new Set(['c01_speak_open', 'c02_speak_closed', 'c13_heart', h.defaultAction || 'c01_speak_open']);
    lines.forEach((ln) => { if (ln.speaker === id) actionSet.add(ln.action); });
    const frames = {};
    for (const a of actionSet) {
      if (!perfActionById(a)) continue;
      frames[a] = perfAssetUrl(id, a);
    }
    return {
      id: h.id, name: h.name, role: h.role || '', accent: h.accent || '#f6c177', accent2: h.accent2 || '#7f6cff',
      dark: h.dark || '#221a2c', soft: h.soft || '#fff', defaultAction: h.defaultAction || 'c01_speak_open', frames,
    };
  });

  // BGM
  let showBgm = null;
  const bgmInput = bgm || {};
  if (bgmInput.source && bgmInput.source !== 'none') {
    let audioSrc = srcOf(bgmInput.audio);
    if (!audioSrc && bgmInput.source === 'preset' && bgmInput.presetId) {
      const fileName = String(bgmInput.presetId).replace(/^res:/, '');
      if (fileName) audioSrc = `/api/performance/bgm/${encodeURIComponent(fileName)}`;
    }
    if (audioSrc) {
      const volRaw = Number(bgmInput.volume);
      showBgm = {
        source: bgmInput.source,
        title: String(bgmInput.title || '').trim() || '演出背景音乐',
        audio: audioSrc,
        volume: Number.isFinite(volRaw) && volRaw > 0 ? Math.max(0, Math.min(1, volRaw)) : 0.28,
        loop: bgmInput.loop !== false,
        lyrics: String(bgmInput.lyrics || '').trim(),
        style: String(bgmInput.style || '').trim(),
      };
    }
  }
  if (!showBgm && script.bgm && bgmInput.allowScriptFallback !== false) {
    // script.bgm 只是文字设定，不伪造音频；交给下游 BGM 节点生成或选择。
  }

  return {
    title: String(title || script.title || '星月科普局演出').trim(),
    subtitle: String(script.subtitle || '').trim(),
    logline: String(script.logline || '').trim(),
    presentation: presentation === 'subtitle' ? 'subtitle' : 'dialogue',
    duration,
    cast,
    scenes,
    transitions,
    outro: showOutro,
    lines: lines.map((ln) => ({
      index: ln.index, speaker: ln.speaker, speakerName: ln.speakerName, text: ln.text, mood: ln.mood,
      action: ln.action, sceneId: ln.sceneId, start: ln.start, end: ln.end, duration: ln.duration,
      audio: ln.audio, audioPath: ln.audioPath, visuals: ln.visuals,
    })),
    bgm: showBgm,
  };
}

// ============ 浏览器实时合成演出视频（Canvas + WebAudio + MediaRecorder） ============

function pickPerfVideoMime() {
  const candidates = [
    'video/mp4;codecs=avc1.42E01E,mp4a.40.2',
    'video/webm;codecs=vp9,opus',
    'video/webm;codecs=vp8,opus',
    'video/webm',
  ];
  if (typeof MediaRecorder === 'undefined') return '';
  for (const mime of candidates) {
    try { if (MediaRecorder.isTypeSupported(mime)) return mime; } catch { /* ignore */ }
  }
  return '';
}

function loadPerfImage(src) {
  return new Promise((resolve) => {
    if (!src) { resolve(null); return; }
    const img = new Image();
    img.decoding = 'async';
    img.onload = () => resolve(img);
    img.onerror = () => resolve(null);
    if (!/^data:/i.test(src)) img.crossOrigin = 'anonymous';
    img.src = src;
  });
}

async function fetchDecodeAudio(ctx, src) {
  if (!src) return null;
  let res;
  try { res = await fetch(src, { cache: 'no-store' }); } catch { throw new Error('无法读取音频文件'); }
  if (!res.ok) throw new Error(`音频读取失败（HTTP ${res.status}）`);
  const buf = await res.arrayBuffer();
  return await new Promise((resolve, reject) => {
    try {
      const p = ctx.decodeAudioData(buf, resolve, reject);
      if (p && typeof p.catch === 'function') p.catch(reject);
    } catch (e) { reject(e); }
  });
}

function rr(ctx, x, y, w, h, r) {
  const rad = Math.min(r, w / 2, h / 2);
  ctx.beginPath();
  ctx.moveTo(x + rad, y);
  ctx.arcTo(x + w, y, x + w, y + h, rad);
  ctx.arcTo(x + w, y + h, x, y + h, rad);
  ctx.arcTo(x, y + h, x, y, rad);
  ctx.arcTo(x, y, x + w, y, rad);
  ctx.closePath();
}

function wrapPerfText(ctx, text, maxWidth, maxLines = 3) {
  const chars = Array.from(String(text || ''));
  const lines = [];
  let cur = '';
  for (const ch of chars) {
    if (ch === '\n') { lines.push(cur); cur = ''; continue; }
    const test = cur + ch;
    if (ctx.measureText(test).width > maxWidth && cur) {
      lines.push(cur);
      cur = ch === ' ' ? '' : ch;
      if (lines.length >= maxLines) break;
    } else {
      cur = test;
    }
  }
  if (lines.length < maxLines && cur) lines.push(cur);
  return lines.slice(0, maxLines);
}

function drawCover(ctx, img, dx, dy, dw, dh) {
  if (!img) return;
  const iw = img.naturalWidth || img.width || 1;
  const ih = img.naturalHeight || img.height || 1;
  const scale = Math.max(dw / iw, dh / ih);
  const sw = dw / scale, sh = dh / scale;
  const sx = (iw - sw) / 2, sy = (ih - sh) / 2;
  ctx.drawImage(img, sx, sy, sw, sh, dx, dy, dw, dh);
}

function drawContainCentered(ctx, img, cx, bottom, size) {
  if (!img) return;
  const iw = img.naturalWidth || img.width || 1;
  const ih = img.naturalHeight || img.height || 1;
  const scale = Math.min(size / iw, size / ih);
  const w = iw * scale, h = ih * scale;
  ctx.drawImage(img, cx - w / 2, bottom - h, w, h);
}

function perfLineAt(show, t) {
  const lines = show.lines || [];
  for (const ln of lines) if (t >= ln.start && t < ln.end) return { speaking: ln, prior: ln };
  let prior = null;
  for (const ln of lines) { if (t >= ln.start) prior = ln; else break; }
  return { speaking: null, prior };
}

// 打字机逐字字幕：按当前句已播放时长决定可见字数，句长越短语速越快，确保在配音结束前完整显示。
function perfTypedText(text, elapsed, duration) {
  const chars = Array.from(String(text || ''));
  if (!chars.length) return '';
  if (elapsed <= 0) return '';
  const total = Math.max(0.3, Number(duration) || 0);
  const cps = Math.max(12, chars.length / Math.max(0.25, total * 0.72));
  const n = Math.min(chars.length, Math.max(1, Math.floor(elapsed * cps)));
  return chars.slice(0, n).join('');
}

// 均衡标题换行：优先在中间靠标点处拆分，避免末尾只剩一两个字（如「的？」）。
function splitBalancedPerfTitle(ctx, title, maxWidth) {
  const chars = Array.from(String(title || '').trim());
  if (!chars.length) return [''];
  if (ctx.measureText(chars.join('')).width <= maxWidth) return [chars.join('')];
  const punct = new Set(Array.from('，。？！：；、,?!:;'));
  let cut = -1, best = Infinity;
  for (let i = 1; i < chars.length; i++) {
    const a = chars.slice(0, i).join(''), b = chars.slice(i).join('');
    if (ctx.measureText(a).width > maxWidth || ctx.measureText(b).width > maxWidth) continue;
    const score = Math.abs(i - chars.length / 2) - (punct.has(chars[i - 1]) ? 2.5 : 0);
    if (score < best) { best = score; cut = i; }
  }
  return cut > 0 ? [chars.slice(0, cut).join(''), chars.slice(cut).join('')] : wrapPerfText(ctx, title, maxWidth, 3);
}

function drawPerfOutro(ctx, { show, outro, t, width, height, images }) {
  const local = Math.max(0, t - Number(outro.start));
  const p = Math.min(1, local / 0.6);
  const ease = 1 - Math.pow(1 - p, 3);
  ctx.save();
  ctx.scale(width / 1280, height / 720);

  // 1) 星月谢幕底：深紫渐变 + 三向柔光 + 轨道弧线 + 星点呼吸。
  const bg = ctx.createLinearGradient(0, 0, 1280, 592);
  bg.addColorStop(0, '#070512');
  bg.addColorStop(0.36, '#120d28');
  bg.addColorStop(0.62, '#1e143b');
  bg.addColorStop(1, '#0d0a1e');
  ctx.fillStyle = bg; ctx.fillRect(0, 0, 1280, 720);

  const goldGlow = ctx.createRadialGradient(884, 330, 8, 884, 330, 590);
  goldGlow.addColorStop(0, `rgba(255,190,112,${(0.27 * ease).toFixed(3)})`);
  goldGlow.addColorStop(0.56, `rgba(255,190,112,${(0.08 * ease).toFixed(3)})`);
  goldGlow.addColorStop(1, 'rgba(255,190,112,0)');
  ctx.fillStyle = goldGlow; ctx.fillRect(0, 0, 1280, 720);
  const purpleGlow = ctx.createRadialGradient(86, 676, 6, 86, 676, 470);
  purpleGlow.addColorStop(0, `rgba(163,104,255,${(0.24 * ease).toFixed(3)})`);
  purpleGlow.addColorStop(1, 'rgba(163,104,255,0)');
  ctx.fillStyle = purpleGlow; ctx.fillRect(0, 0, 1280, 720);
  const blueGlow = ctx.createRadialGradient(614, 14, 6, 614, 14, 390);
  blueGlow.addColorStop(0, `rgba(108,152,255,${(0.17 * ease).toFixed(3)})`);
  blueGlow.addColorStop(1, 'rgba(108,152,255,0)');
  ctx.fillStyle = blueGlow; ctx.fillRect(0, 0, 1280, 720);

  for (let i = 0; i < 46; i++) {
    const fx = Math.abs(Math.sin((i + 1) * 12.9898) * 43758.5453) % 1;
    const fy = Math.abs(Math.sin((i + 3) * 78.233) * 12543.123) % 1;
    const tw = 0.34 + 0.58 * Math.abs(Math.sin(local * 0.9 + i * 1.17));
    const rad = 0.62 + (i % 4) * 0.32;
    ctx.globalAlpha = ease * tw;
    ctx.fillStyle = i % 3 === 0 ? '#ffe6b8' : (i % 3 === 1 ? '#d8e6ff' : '#ffffff');
    ctx.beginPath(); ctx.arc(26 + fx * 1228, 24 + fy * 664, rad, 0, Math.PI * 2); ctx.fill();
  }
  ctx.globalAlpha = ease;
  const star4 = (cx, cy, r, alpha) => {
    ctx.save(); ctx.globalAlpha = ease * alpha; ctx.fillStyle = '#fff7e4';
    ctx.beginPath();
    for (let j = 0; j < 8; j++) {
      const a = -Math.PI / 2 + j * Math.PI / 4;
      const rr2 = j % 2 === 0 ? r : r * 0.28;
      const px = cx + Math.cos(a) * rr2, py = cy + Math.sin(a) * rr2;
      if (j === 0) ctx.moveTo(px, py); else ctx.lineTo(px, py);
    }
    ctx.closePath(); ctx.fill(); ctx.restore();
  };
  star4(84, 138, 8.6, 0.9);
  star4(598, 92, 6.2, 0.72);

  // 贯穿左上—右上的星轨弧线。
  ctx.save();
  ctx.beginPath(); ctx.arc(718, 720, 790, -2.999, -1.482);
  const arcGrad = ctx.createLinearGradient(-70, 664, 790, -66);
  arcGrad.addColorStop(0, 'rgba(255,159,188,0)');
  arcGrad.addColorStop(0.56, 'rgba(255,215,147,.28)');
  arcGrad.addColorStop(1, 'rgba(255,215,147,0)');
  ctx.strokeStyle = arcGrad; ctx.lineWidth = 1.3; ctx.stroke();
  ctx.restore();

  // 2) 主视觉背后的星月舞台（椭圆轨道 + 虚线轨道 + 月牙），不是单角色圆形头像框。
  const halo = ctx.createRadialGradient(884, 352, 12, 884, 352, 238);
  halo.addColorStop(0, `rgba(255,213,145,${(0.18 * ease).toFixed(3)})`);
  halo.addColorStop(0.62, `rgba(255,159,188,${(0.07 * ease).toFixed(3)})`);
  halo.addColorStop(1, 'rgba(255,159,188,0)');
  ctx.save(); ctx.globalAlpha = 1; ctx.fillStyle = halo;
  ctx.beginPath(); ctx.arc(884, 352, 238, 0, Math.PI * 2); ctx.fill(); ctx.restore();

  const ring = (cx, cy, rx, ry, rot, color, lw, dash) => {
    ctx.save(); ctx.translate(cx, cy); ctx.rotate(rot);
    ctx.beginPath(); ctx.ellipse(0, 0, rx, ry, 0, 0, Math.PI * 2);
    ctx.strokeStyle = color; ctx.lineWidth = lw;
    if (dash) ctx.setLineDash(dash);
    ctx.stroke(); ctx.restore();
  };
  ctx.save(); ctx.globalAlpha = ease;
  ring(884, 352, 332, 280, -16 * Math.PI / 180, 'rgba(255,212,140,.38)', 1.5, null);
  ring(884, 352, 290, 338, 20 * Math.PI / 180, 'rgba(188,198,255,.20)', 1.1, [2, 10]);
  [[634, 176, 3.2, '#ffe2aa', 0.92], [1138, 470, 3.6, '#ffd2e0', 0.88], [1080, 138, 2.2, '#ffffff', 0.82]].forEach(([x, y, r, col, a]) => {
    ctx.globalAlpha = ease * a; ctx.fillStyle = col;
    ctx.beginPath(); ctx.arc(x, y, r, 0, Math.PI * 2); ctx.fill();
  });
  ctx.restore();

  // 月牙：独立离屏画布上做「外圆减内圆」，避免合成模式破坏主画面背景。
  ctx.save(); ctx.globalAlpha = ease * 0.95;
  const moonCv = document.createElement('canvas');
  moonCv.width = 480; moonCv.height = 440;
  const moonCtx = moonCv.getContext('2d');
  moonCtx.scale(2, 2); moonCtx.translate(-960, 0);
  const moonG = moonCtx.createRadialGradient(1086, 110, 6, 1108, 132, 74);
  moonG.addColorStop(0, '#fff8e2'); moonG.addColorStop(0.5, '#ffd589'); moonG.addColorStop(1, '#ff9fbc');
  moonCtx.fillStyle = moonG;
  moonCtx.beginPath(); moonCtx.arc(1108, 132, 63, 0, Math.PI * 2); moonCtx.fill();
  moonCtx.globalCompositeOperation = 'destination-out';
  moonCtx.beginPath(); moonCtx.arc(1143, 101, 69, 0, Math.PI * 2); moonCtx.fill();
  ctx.drawImage(moonCv, 960, 0, 240, 220);
  ctx.restore();

  // 舞台光晕与地面反射线。
  ctx.save(); ctx.globalAlpha = ease;
  ctx.save(); ctx.translate(884, 668); ctx.scale(1, 0.16);
  const stageGlow = ctx.createRadialGradient(0, 0, 4, 0, 0, 400);
  stageGlow.addColorStop(0, 'rgba(255,202,134,.28)');
  stageGlow.addColorStop(0.42, 'rgba(255,150,180,.11)');
  stageGlow.addColorStop(0.74, 'rgba(255,150,180,0)');
  ctx.fillStyle = stageGlow; ctx.beginPath(); ctx.arc(0, 0, 400, 0, Math.PI * 2); ctx.fill();
  ctx.restore();
  const rim = ctx.createLinearGradient(594, 0, 1174, 0);
  rim.addColorStop(0, 'rgba(255,224,170,0)'); rim.addColorStop(0.3, 'rgba(255,224,170,.55)');
  rim.addColorStop(0.66, 'rgba(255,170,190,.58)'); rim.addColorStop(1, 'rgba(255,170,190,0)');
  ctx.save(); ctx.beginPath(); ctx.ellipse(884, 666, 278, 24, 0, Math.PI * 0.06, Math.PI * 0.94);
  ctx.strokeStyle = rim; ctx.lineWidth = 1.2; ctx.shadowColor = 'rgba(255,190,150,.55)'; ctx.shadowBlur = 14; ctx.stroke(); ctx.restore();
  ctx.restore();

  // 3) 右侧主持团：大幅全身比心帧，三人错落且完整落在安全区内，底部齐平落地无裁切。
  const cast = Array.isArray(show.cast) ? show.cast : [];
  const n = cast.length;
  let figureH, heroPos;
  if (n <= 1) { figureH = 720 * 0.68; heroPos = [0.715]; }
  else if (n === 2) { figureH = 720 * 0.61; heroPos = [0.60, 0.815]; }
  else if (n === 3) { figureH = 720 * 0.56; heroPos = [0.556, 0.691, 0.826]; }
  else {
    figureH = 720 * 0.45;
    const span = 0.46, start = 0.435, step = span / Math.max(1, n - 1);
    heroPos = cast.map((_, i) => start + step * i);
  }
  const figureBottom = 720 * (1 - 0.082);

  ctx.save();
  ctx.translate(0, (1 - ease) * 14);
  ctx.globalAlpha = ease;
  cast.forEach((h, i) => {
    const bob = Math.sin(local * 1.7 + i * 1.35) * 2.4;
    const frames = h.frames || {};
    const src = frames.c13_heart || frames[h.defaultAction] || frames.c01_speak_open;
    const img = src ? images.get(src) : null;
    if (!img) return;
    const px = 1280 * (heroPos[i] != null ? heroPos[i] : 0.435 + 0.115 * i);
    ctx.save();
    ctx.shadowColor = 'rgba(3,2,12,.58)'; ctx.shadowBlur = 22; ctx.shadowOffsetY = 10;
    drawContainCentered(ctx, img, px, figureBottom + bob, figureH);
    ctx.restore();
  });
  ctx.restore();

  // 4) 左侧品牌文案区（编辑式排版）。
  ctx.save();
  ctx.translate(0, (1 - ease) * 14);
  ctx.globalAlpha = ease;
  ctx.textAlign = 'left'; ctx.textBaseline = 'alphabetic';
  const drawSpaced = (text, x, y, gap) => {
    let cur = x;
    for (const ch of Array.from(String(text))) {
      ctx.fillText(ch, cur, y);
      cur += ctx.measureText(ch).width + gap;
    }
    return cur;
  };
  const spacedW = (text, gap) => {
    let w = 0;
    for (const ch of Array.from(String(text))) w += ctx.measureText(ch).width + gap;
    return w - gap;
  };
  const left = 64;

  // 品牌徽记 + 本期完胶囊 + 英文副标
  const sealX = left + 15.5, sealY = 68;
  ctx.save();
  ctx.beginPath(); ctx.arc(sealX, sealY, 18.5, 0, Math.PI * 2);
  ctx.strokeStyle = 'rgba(255,214,160,.18)'; ctx.lineWidth = 2.6; ctx.stroke();
  const sealG = ctx.createLinearGradient(sealX - 14, sealY - 14, sealX + 14, sealY + 14);
  sealG.addColorStop(0, '#ffe8b6'); sealG.addColorStop(1, '#ff9fbe');
  ctx.fillStyle = sealG; ctx.beginPath(); ctx.arc(sealX, sealY, 15.5, 0, Math.PI * 2); ctx.fill();
  ctx.fillStyle = '#1c122e'; ctx.font = '800 14px "Microsoft YaHei", sans-serif';
  ctx.textAlign = 'center'; ctx.textBaseline = 'middle';
  ctx.fillText('✦', sealX, sealY + 0.5);
  ctx.restore();
  ctx.textAlign = 'left'; ctx.textBaseline = 'alphabetic';

  const capY = 52, capH = 32;
  const capX = left + 41;
  ctx.font = '800 12.5px "Microsoft YaHei", sans-serif';
  const kicker = '星月科普局 · 本期完';
  const capW = ctx.measureText(kicker).width + 30;
  ctx.fillStyle = 'rgba(255,207,130,.08)';
  rr(ctx, capX, capY, capW, capH, capH / 2); ctx.fill();
  ctx.strokeStyle = 'rgba(255,207,130,.42)'; ctx.lineWidth = 1.1;
  rr(ctx, capX, capY, capW, capH, capH / 2); ctx.stroke();
  ctx.fillStyle = '#ffe1a6'; ctx.textBaseline = 'middle';
  ctx.fillText(kicker, capX + 15, capY + capH / 2 + 1);
  ctx.textBaseline = 'alphabetic';
  ctx.fillStyle = 'rgba(255,255,255,.38)';
  ctx.font = '700 8.5px "Microsoft YaHei", sans-serif';
  drawSpaced('LUNAR SCIENCE THEATER', capX + capW + 12, capY + 20, 1.9);

  // 正式标题（最多两行，长标题自动缩小）
  const titleText = String(show.title || '星月科普局演出').trim();
  const isLong = Array.from(titleText).length > 15;
  const titleFont = isLong ? 35 : 41;
  const titleLineH = isLong ? 42 : 48;
  const maxTextW = 500;
  let cursorY = capY + capH + 22;
  ctx.fillStyle = '#fffdf8';
  ctx.font = `900 ${titleFont}px "Microsoft YaHei", sans-serif`;
  ctx.shadowColor = 'rgba(0,0,0,.5)'; ctx.shadowBlur = 20; ctx.shadowOffsetY = 5;
  const titleLines = splitBalancedPerfTitle(ctx, titleText, maxTextW).slice(0, 3);
  titleLines.forEach((line) => {
    ctx.fillText(line, left, cursorY + titleFont * 0.92);
    cursorY += titleLineH;
  });
  ctx.shadowColor = 'transparent'; ctx.shadowBlur = 0; ctx.shadowOffsetY = 0;

  const sub = String(show.subtitle || show.logline || '').trim();
  if (sub) {
    // 副标题自动缩字号以单行完整落在文案栏内，避免压到右侧主视觉；与标题保留清晰行间呼吸。
    let subSize = 14;
    const subFont = (sz) => `500 ${sz}px "Microsoft YaHei", sans-serif`;
    ctx.font = subFont(subSize);
    while (subSize > 10 && ctx.measureText(sub).width > maxTextW) { subSize -= 0.5; ctx.font = subFont(subSize); }
    ctx.fillStyle = 'rgba(255,246,232,.72)';
    ctx.fillText(subSize > 10 ? sub : (wrapPerfText(ctx, sub, maxTextW, 1)[0] || sub), left, cursorY + 22);
    cursorY += 34;
  }

  // 渐变分隔线 + 星点 + 渐隐尾线
  cursorY += 12;
  const divW = 146;
  const divGrad = ctx.createLinearGradient(left, 0, left + divW, 0);
  divGrad.addColorStop(0, '#ffd58a'); divGrad.addColorStop(0.62, '#ff9fbc'); divGrad.addColorStop(1, 'rgba(255,159,188,.2)');
  ctx.fillStyle = divGrad; rr(ctx, left, cursorY, divW, 3, 1.5); ctx.fill();
  ctx.fillStyle = '#ffdca0'; ctx.font = '700 10px "Microsoft YaHei", sans-serif';
  ctx.fillText('✦', left + divW + 8, cursorY + 5);
  const tailG = ctx.createLinearGradient(left + divW + 24, 0, left + divW + 66, 0);
  tailG.addColorStop(0, 'rgba(255,224,170,.5)'); tailG.addColorStop(1, 'rgba(255,224,170,0)');
  ctx.fillStyle = tailG; ctx.fillRect(left + divW + 24, cursorY + 1.5, 42, 1);
  cursorY += 17 + 18;

  // 收束金句（左侧渐变引文竖条）
  const message = String(outro.message || '本期就聊到这里，感谢你的陪伴。');
  ctx.font = '600 20px "Microsoft YaHei", sans-serif';
  const msgLines = wrapPerfText(ctx, message, maxTextW - 17, 3);
  const msgLineH = 32.5;
  const msgTop = cursorY;
  const msgBottom = msgTop + Math.max(1, msgLines.length) * msgLineH - 6;
  const barGrad = ctx.createLinearGradient(0, msgTop + 2, 0, msgBottom);
  barGrad.addColorStop(0, '#ffd88f'); barGrad.addColorStop(0.58, '#ff9fbc'); barGrad.addColorStop(1, 'rgba(159,200,255,.2)');
  ctx.fillStyle = barGrad; rr(ctx, left, msgTop + 2, 3, msgBottom - msgTop - 2, 1.5); ctx.fill();
  ctx.fillStyle = 'rgba(255,249,239,.95)';
  ctx.shadowColor = 'rgba(0,0,0,.4)'; ctx.shadowBlur = 12; ctx.shadowOffsetY = 3;
  msgLines.forEach((line, i) => ctx.fillText(line, left + 17, msgTop + 22 + i * msgLineH));
  ctx.shadowColor = 'transparent'; ctx.shadowBlur = 0; ctx.shadowOffsetY = 0;
  cursorY = msgTop + Math.max(1, msgLines.length) * msgLineH;

  // 道别胶囊
  const signoff = String(outro.signoff || '感谢观看 · 记得点赞关注，我们下期见！');
  ctx.font = '800 14.5px "Microsoft YaHei", sans-serif';
  cursorY += 18;
  const pillH = 38;
  const pillW = Math.min(maxTextW, ctx.measureText(signoff).width + 52);
  const pillG = ctx.createLinearGradient(left, cursorY, left + pillW, cursorY + pillH);
  pillG.addColorStop(0, '#ffe4ab'); pillG.addColorStop(1, '#ffa7bf');
  ctx.fillStyle = pillG; rr(ctx, left, cursorY, pillW, pillH, pillH / 2); ctx.fill();
  ctx.fillStyle = '#241222'; ctx.textAlign = 'center'; ctx.textBaseline = 'middle';
  ctx.fillText(signoff, left + pillW / 2, cursorY + pillH / 2 + 1);
  ctx.textAlign = 'left'; ctx.textBaseline = 'alphabetic';
  cursorY += pillH;

  if (outro.teaser) {
    ctx.fillStyle = 'rgba(255,246,232,.58)';
    ctx.font = '500 11.5px "Microsoft YaHei", sans-serif';
    ctx.fillText(wrapPerfText(ctx, `下期预告 · ${outro.teaser}`, maxTextW, 1)[0] || '', left, cursorY + 24);
  }

  // 出演名单（左下，与正文同左基线）
  const castBase = 630;
  ctx.strokeStyle = 'rgba(255,255,255,.12)'; ctx.lineWidth = 1;
  ctx.beginPath(); ctx.moveTo(left, 589); ctx.lineTo(left + 461, 589); ctx.stroke();
  ctx.fillStyle = 'rgba(255,214,150,.64)';
  ctx.font = '800 9.5px "Microsoft YaHei", sans-serif';
  drawSpaced('CAST · 本期出演', left, 607, 2.2);
  let nx = left;
  cast.forEach((h) => {
    const accent = h.accent || '#f6c177';
    ctx.fillStyle = accent;
    ctx.beginPath(); ctx.arc(nx + 3, castBase - 5, 3, 0, Math.PI * 2); ctx.fill();
    ctx.fillStyle = 'rgba(255,250,242,.95)';
    ctx.font = '800 15px "Microsoft YaHei", sans-serif';
    const nm = h.name || h.id || '';
    ctx.fillText(nm, nx + 12, castBase);
    nx += ctx.measureText(nm).width + 19;
    if (h.role) {
      ctx.fillStyle = 'rgba(255,246,232,.44)';
      ctx.font = '500 10px "Microsoft YaHei", sans-serif';
      ctx.fillText(h.role, nx, castBase - 1);
      nx += ctx.measureText(h.role).width + 15;
    }
  });
  ctx.restore();

  // 5) 底部品牌落款与收尾标识
  ctx.save();
  ctx.globalAlpha = ease;
  ctx.textAlign = 'left'; ctx.textBaseline = 'alphabetic';
  const fy = 676;
  let fx = left;
  ctx.fillStyle = 'rgba(255,214,138,.82)'; ctx.font = '700 11px "Microsoft YaHei", sans-serif';
  ctx.fillText('✦', fx, fy); fx += 16;
  ctx.fillStyle = 'rgba(255,255,255,.36)'; ctx.font = '700 9.5px "Microsoft YaHei", sans-serif';
  fx = drawSpaced('LUNAR ASTRAL AGENTS', fx, fy, 1.8);
  ctx.fillStyle = 'rgba(255,214,138,.65)';
  ctx.beginPath(); ctx.arc(fx + 8, fy - 3, 1.6, 0, Math.PI * 2); ctx.fill();
  fx += 18;
  ctx.fillStyle = 'rgba(255,255,255,.36)';
  drawSpaced('星月智能', fx, fy, 2.2);

  const rightEdge = 1216;
  const endText = 'END · 本期完';
  const seeText = 'SEE YOU NEXT TIME';
  const seeW = spacedW(seeText, 2.0);
  ctx.fillStyle = 'rgba(255,255,255,.28)';
  ctx.textAlign = 'right';
  ctx.fillText(endText, rightEdge - seeW - 24, fy);
  ctx.textAlign = 'left';
  ctx.fillStyle = 'rgba(255,255,255,.34)';
  drawSpaced(seeText, rightEdge - seeW, fy, 2.0);
  ctx.restore();

  ctx.restore();
}

export async function renderPerformanceVideo({ show, width = 1280, height = 720, fps = 30, onProgress = () => {} } = {}) {
  if (!show || !Array.isArray(show.lines) || !show.lines.length) throw new Error('没有可渲染的演出数据');
  if (typeof MediaRecorder === 'undefined') throw new Error('当前浏览器不支持视频录制');
  const mime = pickPerfVideoMime();
  if (!mime) throw new Error('当前浏览器不支持可用的视频编码');
  const AudioCtx = window.AudioContext || window.webkitAudioContext;
  if (!AudioCtx) throw new Error('当前浏览器不支持 WebAudio，无法合成带声音的演出视频');

  // 1) 加载全部画面素材
  const imageUrls = new Set();
  (show.cast || []).forEach((h) => Object.values(h.frames || {}).forEach((u) => imageUrls.add(u)));
  (show.scenes || []).forEach((s) => { if (s.background) imageUrls.add(s.background); });
  (show.transitions || []).forEach((t) => { if (t.image) imageUrls.add(t.image); });
  (show.lines || []).forEach((ln) => (ln.visuals || []).forEach((u) => imageUrls.add(u)));
  onProgress(3, '加载主持团动作帧与画面素材…');
  const imageEntries = await Promise.all(Array.from(imageUrls).map(async (u) => [u, await loadPerfImage(u)]));
  const images = new Map(imageEntries);

  // 2) 解码逐句配音与 BGM
  const audioCtx = new AudioCtx();
  try { await audioCtx.resume(); } catch { /* ignore */ }
  const lineBuffers = [];
  for (let i = 0; i < show.lines.length; i++) {
    const ln = show.lines[i];
    onProgress(5 + (i / show.lines.length) * 22, `解码第 ${i + 1}/${show.lines.length} 句配音…`);
    try {
      lineBuffers.push(await fetchDecodeAudio(audioCtx, ln.audio));
    } catch (e) {
      throw new Error(`第 ${i + 1} 句配音解码失败：${e && e.message ? e.message : e}`);
    }
  }
  let bgmBuffer = null;
  if (show.bgm && show.bgm.audio) {
    onProgress(28, '解码背景音乐…');
    try { bgmBuffer = await fetchDecodeAudio(audioCtx, show.bgm.audio); } catch { bgmBuffer = null; }
  }

  const canvas = document.createElement('canvas');
  canvas.width = width;
  canvas.height = height;
  const ctx = canvas.getContext('2d', { alpha: false });
  const duration = Number(show.duration) > 0 ? Number(show.duration) : 1;
  const hostAnimState = new Map();

  function drawFrame(t) {
    ctx.fillStyle = '#151029';
    ctx.fillRect(0, 0, width, height);
    const tr = (show.transitions || []).find((x) => t >= x.start && t <= x.end) || null;
    const found = perfLineAt(show, t);
    const ln = found && found.speaking ? found.speaking : (found && found.prior) || null;
    const activeLine = found && found.speaking && !tr ? found.speaking : null;
    const scene = (ln && (show.scenes || []).find((s) => s.id === ln.sceneId)) || (show.scenes && show.scenes[0]) || null;

    // 背景
    const bgImg = scene && scene.background ? images.get(scene.background) : null;
    if (bgImg) {
      drawCover(ctx, bgImg, -20, -20, width + 40, height + 40);
      ctx.fillStyle = 'rgba(12,8,24,.2)';
      ctx.fillRect(0, 0, width, height);
    } else {
      const g = ctx.createLinearGradient(0, 0, width, height);
      g.addColorStop(0, '#1b1436'); g.addColorStop(0.52, '#2a1f4f'); g.addColorStop(1, '#110e22');
      ctx.fillStyle = g; ctx.fillRect(0, 0, width, height);
      const glows = [[0.18, 0.2, '#fb7299'], [0.82, 0.18, '#6e7be8'], [0.5, 0.9, '#7ec8f8']];
      glows.forEach(([px, py, color]) => {
        const rg = ctx.createRadialGradient(width * px, height * py, 0, width * px, height * py, width * 0.42);
        rg.addColorStop(0, color + '55'); rg.addColorStop(1, color + '00');
        ctx.fillStyle = rg; ctx.fillRect(0, 0, width, height);
      });
    }
    const veil = ctx.createLinearGradient(0, 0, 0, height);
    veil.addColorStop(0, 'rgba(10,8,20,.16)'); veil.addColorStop(0.5, 'rgba(10,8,20,.04)'); veil.addColorStop(1, 'rgba(10,8,20,.68)');
    ctx.fillStyle = veil; ctx.fillRect(0, 0, width, height);

    // 片尾谢幕卡：盖住舞台，展示本期完、收束金句、主持团头像与道别互动。
    const outro = show.outro && Number(show.outro.end) > Number(show.outro.start) ? show.outro : null;
    const inOutro = !!(outro && t >= Number(outro.start) - 0.001);
    if (inOutro) {
      drawPerfOutro(ctx, { show, outro, t, width, height, images });
      ctx.fillStyle = 'rgba(255,230,184,.9)';
      ctx.font = '700 16px "Microsoft YaHei", sans-serif';
      ctx.textAlign = 'left'; ctx.textBaseline = 'alphabetic';
      ctx.fillText(`✦ ${show.title || '星月科普局演出'}`, 28, 32);
      const outroRatio = duration > 0 ? Math.max(0, Math.min(1, t / duration)) : 0;
      ctx.fillStyle = 'rgba(255,255,255,.16)'; ctx.fillRect(0, height - 7, width, 7);
      ctx.fillStyle = '#ffcf70'; ctx.fillRect(0, height - 7, width * outroRatio, 7);
      return;
    }

    // 主持人：采用背景包 layout.positions 的单人/双人/三人/多人站位框，
    // 每个站点以框底部中心为锚点；动作帧切换时触发独立的弹性回弹缩放。
    const cast = show.cast || [];
    const callouts = cast.length === 1 ? [0.5] : cast.length === 2 ? [0.34, 0.66] : cast.length >= 4 ? [0.16, 0.38, 0.62, 0.84] : [0.21, 0.5, 0.79];
    const fallbackHostH = cast.length >= 4 ? height * 0.58 : height * 0.68;
    const fallbackBottom = height * 0.84;
    const layout = scene && scene.layout && typeof scene.layout === 'object' ? scene.layout : null;
    const countKey = cast.length <= 1 ? 'single' : cast.length === 2 ? 'duo' : cast.length === 3 ? 'trio' : 'multi';
    const layoutBoxes = layout && layout.positions && Array.isArray(layout.positions[countKey]) ? layout.positions[countKey] : null;
    // 主持团等大展示：发言者通过图层置顶 + 不透明强调，其余保持原图层并降低透明度；
    // 说完恢复原始叠放顺序（按 cast 顺序依次绘制）。动作帧切换时仍触发独立 Q 弹缩放。
    const hostDraws = [];
    cast.forEach((h, i) => {
      const speaking = !!(activeLine && activeLine.speaker === h.id) && !tr;
      let action = h.defaultAction || 'c01_speak_open';
      if (speaking) {
        action = activeLine.action || action;
        if (action === 'c01_speak_open' || action === 'c02_speak_closed') {
          const open = (Math.floor((t - activeLine.start) / 0.16) % 2 === 0);
          action = open ? 'c01_speak_open' : 'c02_speak_closed';
        }
      }
      let src = (h.frames || {})[action] || (h.frames || {})[h.defaultAction] || (h.frames || {}).c01_speak_open || Object.values(h.frames || {})[0];
      const img = src ? images.get(src) : null;
      if (!img) return;
      // 口型交替只换帧，不重新触发缩放；进入新台词/新动作帧时才开启一次独立 Q 弹动画。
      const actionKey = speaking ? `speak:${activeLine.index}:${activeLine.action || action}` : `idle:${h.defaultAction || 'c01_speak_open'}`;
      let anim = hostAnimState.get(h.id);
      if (!anim) {
        anim = { key: actionKey, popStart: speaking ? t : -1 };
        hostAnimState.set(h.id, anim);
      } else if (anim.key !== actionKey) {
        anim.key = actionKey;
        anim.popStart = speaking ? t : -1;
      }
      let popScale = 1;
      if (speaking && anim.popStart >= 0) popScale += perfElasticPop(t - anim.popStart);
      const box = layoutBoxes && layoutBoxes[i] ? layoutBoxes[i] : null;
      const cx = box ? width * (Number(box.x) + Number(box.w) / 2) : width * callouts[Math.min(i, callouts.length - 1)];
      const baseSize = box ? height * Number(box.h) : fallbackHostH;
      const bottomBase = box ? height * (Number(box.y) + Number(box.h)) : fallbackBottom;
      hostDraws.push({ h, i, speaking, img, cx, bottomBase, baseSize, popScale });
    });
    // 整组平移：按 Q 弹最大过冲（1.30×）预留 4.2% 安全边距，先保证最左侧主持人不贴边出画，再检查右边界；
    // 只平移站位、不改变角色间距，也不改变背景清单中的相对站位关系。
    const marginPx = width * 0.042;
    const halfBound = (d) => d.baseSize * 1.30 / 2;
    let shiftX = 0;
    hostDraws.forEach((d) => {
      const minC = marginPx + halfBound(d);
      if (d.cx < minC) shiftX = Math.max(shiftX, minC - d.cx);
    });
    if (shiftX > 0) hostDraws.forEach((d) => { d.cx += shiftX; });
    let overflowX = 0;
    hostDraws.forEach((d) => {
      const maxC = width - marginPx - halfBound(d);
      if (d.cx > maxC) overflowX = Math.max(overflowX, d.cx - maxC);
    });
    if (overflowX > 0) hostDraws.forEach((d) => { d.cx = Math.max(marginPx + halfBound(d), d.cx - overflowX); });

    // 讲解配图 / 补充图片：优先落入背景清单 visualZone 预留位（大屏 / 白板 / 信息卡墙面）。
    // 配图位于主持人图层之下：大幅铺满右侧展示区并向右延展到接近画面边缘，由前景主持人自然叠压。
    if (!tr && activeLine && Array.isArray(activeLine.visuals) && activeLine.visuals.length) {
      const vi = Math.floor(Math.max(0, t - activeLine.start) * 1000 / 2400) % activeLine.visuals.length;
      const vImg = images.get(activeLine.visuals[vi]);
      if (vImg) {
        const embeddedBackground = !scene || !scene.backgroundSource || scene.backgroundSource === 'embedded';
        const vZone = embeddedBackground && layout && layout.visualZone && typeof layout.visualZone === 'object' ? layout.visualZone : null;
        const hasZone = !!(vZone && isFinite(vZone.x) && isFinite(vZone.y) && isFinite(vZone.w) && isFinite(vZone.h) && Number(vZone.w) > 0 && Number(vZone.h) > 0);
        const vx = hasZone ? width * Number(vZone.x) : width * 0.525;
        const vy = hasZone ? height * Number(vZone.y) : height * 0.062;
        const cw = hasZone ? width * Number(vZone.w) : width * 0.462;
        const ch = hasZone ? height * Number(vZone.h) : Math.min(height * 0.66, cw * 0.75 + 34);
        const radius = hasZone ? 16 : 18;
        ctx.save();
        ctx.shadowColor = 'rgba(0,0,0,.46)'; ctx.shadowBlur = hasZone ? 22 : 26; ctx.shadowOffsetY = 9;
        ctx.fillStyle = hasZone ? 'rgba(247,244,255,.95)' : '#120e24';
        rr(ctx, vx, vy, cw, ch, radius); ctx.fill();
        ctx.shadowColor = 'transparent';
        if (!hasZone) { ctx.translate(vx + cw / 2, vy + ch / 2); ctx.rotate(0.035); ctx.translate(-(vx + cw / 2), -(vy + ch / 2)); }
        ctx.save();
        rr(ctx, vx, vy, cw, ch, radius); ctx.clip();
        if (hasZone) {
          ctx.fillStyle = 'rgba(247,244,255,.95)'; ctx.fillRect(vx, vy, cw, ch);
          const iw = vImg.naturalWidth || vImg.width || 1, ih = vImg.naturalHeight || vImg.height || 1;
          const fit = Math.min(cw / iw, ch / ih);
          const dw = iw * fit, dh = ih * fit;
          ctx.drawImage(vImg, vx + (cw - dw) / 2, vy + (ch - dh) / 2, dw, dh);
        } else {
          drawCover(ctx, vImg, vx, vy, cw, ch);
        }
        ctx.restore();
        ctx.lineWidth = hasZone ? 3 : 4; ctx.strokeStyle = hasZone ? 'rgba(255,255,255,.88)' : 'rgba(255,255,255,.86)';
        rr(ctx, vx, vy, cw, ch, radius); ctx.stroke();
        const capTextRaw = String(activeLine.visualCaption || '').trim();
        if (capTextRaw && hasZone) {
          ctx.save();
          ctx.font = '700 14px "Microsoft YaHei", sans-serif';
          let capText = capTextRaw;
          while (capText.length > 2 && ctx.measureText(capText + '…').width > cw * 0.9 - 34) capText = capText.slice(0, -1);
          if (capText !== capTextRaw) capText += '…';
          const tw = ctx.measureText(capText).width;
          const pillW = Math.min(cw * 0.9, tw + 30), pillH = 30;
          const pillX = vx + (cw - pillW) / 2, pillY = vy + ch - pillH - 12;
          ctx.fillStyle = 'rgba(18,13,34,.84)'; rr(ctx, pillX, pillY, pillW, pillH, pillH / 2); ctx.fill();
          ctx.strokeStyle = 'rgba(255,255,255,.16)'; ctx.lineWidth = 1; rr(ctx, pillX, pillY, pillW, pillH, pillH / 2); ctx.stroke();
          ctx.fillStyle = 'rgba(255,250,242,.96)'; ctx.textAlign = 'center'; ctx.textBaseline = 'middle';
          ctx.fillText(capText, pillX + pillW / 2, pillY + pillH / 2 + 1);
          ctx.restore();
        }
        ctx.restore();
      }
    }

    // 主持图层位于讲解配图之上：先画未发言者（保持原 cast 顺序），最后画发言者；
    // 发言者图层置顶 + 不透明，其余角色降低透明度，说完后恢复原始叠放顺序。
    hostDraws.sort((a, b) => (Number(a.speaking) - Number(b.speaking)) || (a.i - b.i));
    hostDraws.forEach((d) => {
      ctx.save();
      ctx.globalAlpha = tr ? 0.16 : (d.speaking ? 1 : 0.68);
      drawContainCentered(ctx, d.img, d.cx, d.bottomBase, d.baseSize * d.popScale);
      ctx.restore();
    });

    // 转场层
    if (tr) {
      const g = ctx.createRadialGradient(width / 2, height * 0.42, 20, width / 2, height * 0.42, width * 0.7);
      g.addColorStop(0, 'rgba(46,32,84,.96)'); g.addColorStop(1, 'rgba(10,8,20,.98)');
      ctx.fillStyle = g; ctx.fillRect(0, 0, width, height);
      const cg = tr.image ? images.get(tr.image) : null;
      if (cg) {
        ctx.save(); ctx.globalAlpha = 0.62;
        const grow = 1.06 - 0.05 * Math.max(0, Math.min(1, (t - tr.start) / Math.max(0.1, tr.end - tr.start)));
        drawCover(ctx, cg, (1 - grow) * width / 2, (1 - grow) * height / 2, width * grow, height * grow);
        ctx.restore();
      }
      ctx.textAlign = 'center'; ctx.textBaseline = 'middle';
      ctx.fillStyle = '#ffffff';
      ctx.font = '800 56px "Microsoft YaHei", sans-serif';
      const titleLines = wrapPerfText(ctx, tr.title || '幕间', width * 0.8, 2);
      const titleStartY = height / 2 - 28 - (titleLines.length - 1) * 32;
      titleLines.forEach((tl, i) => ctx.fillText(tl, width / 2, titleStartY + i * 64));
      if (tr.caption) {
        ctx.fillStyle = 'rgba(255,255,255,.82)';
        ctx.font = '500 23px "Microsoft YaHei", sans-serif';
        ctx.fillText(tr.caption, width / 2, titleStartY + (titleLines.length - 1) * 64 + 64);
      }
      ctx.textAlign = 'left'; ctx.textBaseline = 'alphabetic';
    } else if (activeLine) {
      const host = cast.find((h) => h.id === activeLine.speaker) || { name: activeLine.speakerName || '主持人', accent: '#f6c177' };
      const name = activeLine.speakerName || host.name || '主持人';
      const elapsed = Math.max(0, t - activeLine.start);
      const typedLine = perfTypedText(activeLine.text, elapsed, activeLine.duration || (activeLine.end - activeLine.start));
      const typing = Array.from(typedLine).length < Array.from(String(activeLine.text || '')).length;
      if (show.presentation === 'subtitle') {
        const bx = 66, bh = 90, by = height - bh - 28, bw = width - bx * 2;
        ctx.fillStyle = 'rgba(10,8,20,.86)';
        rr(ctx, bx, by, bw, bh, 16); ctx.fill();
        ctx.strokeStyle = 'rgba(255,255,255,.16)'; ctx.lineWidth = 2; rr(ctx, bx, by, bw, bh, 16); ctx.stroke();
        ctx.font = '800 18px "Microsoft YaHei", sans-serif';
        const nameW = Math.min(150, ctx.measureText(name).width + 30);
        ctx.fillStyle = host.accent || '#f6c177';
        rr(ctx, bx + 18, by + 26, nameW, 36, 18); ctx.fill();
        ctx.fillStyle = '#17102a'; ctx.textAlign = 'center'; ctx.textBaseline = 'middle';
        ctx.fillText(name, bx + 18 + nameW / 2, by + 45);
        ctx.textAlign = 'left';
        ctx.fillStyle = '#fffdf8';
        ctx.font = '700 26px "Microsoft YaHei", sans-serif';
        const tx = bx + 18 + nameW + 20;
        const tl = wrapPerfText(ctx, typedLine, bw - (nameW + 60), 2);
        tl.forEach((line, i) => ctx.fillText(line, tx, by + 34 + i * 34));
        if (typing) {
          const lastLine = tl[tl.length - 1] || '';
          const cx = tx + ctx.measureText(lastLine).width + 4;
          const cy = by + 34 + Math.max(0, tl.length - 1) * 34 - 11;
          ctx.fillStyle = 'rgba(246,193,119,.9)';
          ctx.fillRect(cx, cy, 3, 24);
        }
        ctx.textBaseline = 'alphabetic';
      } else {
        const bx = 76, by = 512, bw = width - bx * 2, bh = 182;
        ctx.fillStyle = 'rgba(22,17,38,.94)';
        rr(ctx, bx, by, bw, bh, 24); ctx.fill();
        ctx.strokeStyle = 'rgba(255,255,255,.18)'; ctx.lineWidth = 2; rr(ctx, bx, by, bw, bh, 24); ctx.stroke();
        // 气泡尖角
        ctx.fillStyle = 'rgba(22,17,38,.94)';
        ctx.beginPath(); ctx.moveTo(width / 2 - 16, by + 1); ctx.lineTo(width / 2, by - 14); ctx.lineTo(width / 2 + 16, by + 1); ctx.closePath(); ctx.fill();
        ctx.font = '800 20px "Microsoft YaHei", sans-serif';
        const nameW = ctx.measureText(name).width + 34;
        ctx.fillStyle = host.accent || '#f6c177';
        rr(ctx, bx + 26, by - 18, nameW, 40, 20); ctx.fill();
        ctx.fillStyle = '#17102a'; ctx.textAlign = 'center'; ctx.textBaseline = 'middle';
        ctx.fillText(name, bx + 26 + nameW / 2, by + 2);
        ctx.textAlign = 'left';
        ctx.fillStyle = '#fffaf2';
        ctx.font = '700 30px "Microsoft YaHei", sans-serif';
        const tl = wrapPerfText(ctx, typedLine, bw - 56, 3);
        ctx.textBaseline = 'middle';
        const startY = by + 76 - (tl.length - 1) * 20;
        tl.forEach((line, i) => ctx.fillText(line, bx + 28, startY + i * 42));
        if (typing) {
          const lastLine = tl[tl.length - 1] || '';
          const cx = bx + 28 + ctx.measureText(lastLine).width + 4;
          const cy = startY + Math.max(0, tl.length - 1) * 42 - 15;
          ctx.fillStyle = 'rgba(246,193,119,.9)';
          ctx.fillRect(cx, cy, 4, 30);
        }
        ctx.textBaseline = 'alphabetic';
      }
    }

    // 顶部品牌与进度
    ctx.fillStyle = 'rgba(255,230,184,.9)';
    ctx.font = '700 16px "Microsoft YaHei", sans-serif';
    ctx.fillText(`✦ ${show.title || '星月科普局演出'}`, 28, 32);
    const ratio = duration > 0 ? Math.max(0, Math.min(1, t / duration)) : 0;
    ctx.fillStyle = 'rgba(255,255,255,.16)'; ctx.fillRect(0, height - 7, width, 7);
    ctx.fillStyle = '#ffcf70'; ctx.fillRect(0, height - 7, width * ratio, 7);
  }

  // 3) 搭建录制流：音频只进 MediaStreamDestination，避免录制时外放干扰。
  const dest = audioCtx.createMediaStreamDestination();
  const stream = canvas.captureStream(fps);
  dest.stream.getAudioTracks().forEach((tr) => stream.addTrack(tr));
  const recorder = new MediaRecorder(stream, {
    mimeType: mime,
    videoBitsPerSecond: 5_000_000,
    audioBitsPerSecond: 160_000,
  });
  const chunks = [];
  recorder.ondataavailable = (e) => { if (e.data && e.data.size) chunks.push(e.data); };

  const startAt = audioCtx.currentTime + 0.16;
  const sources = [];
  show.lines.forEach((ln, i) => {
    const buf = lineBuffers[i];
    if (!buf) return;
    const src = audioCtx.createBufferSource();
    src.buffer = buf;
    src.connect(dest);
    src.start(startAt + ln.start);
    sources.push(src);
  });
  if (bgmBuffer && show.bgm) {
    const bgmSrc = audioCtx.createBufferSource();
    bgmSrc.buffer = bgmBuffer;
    bgmSrc.loop = show.bgm.loop !== false;
    const gain = audioCtx.createGain();
    const bgmVol = Math.max(0, Math.min(1, Number(show.bgm.volume) || 0.28));
    // 进入片尾谢幕卡时，背景音乐平滑淡出而不是随录制一起硬切。
    const outroAt = show.outro && Number.isFinite(Number(show.outro.start)) ? Number(show.outro.start) : Math.max(0, duration - 1.8);
    const fadeStart = startAt + Math.max(0, Math.min(duration - 0.65, outroAt + 0.05));
    const fadeEnd = startAt + Math.max(outroAt + 1.0, duration - 0.08);
    gain.gain.setValueAtTime(bgmVol, startAt);
    gain.gain.setValueAtTime(bgmVol, fadeStart);
    gain.gain.linearRampToValueAtTime(0.0001, Math.min(startAt + duration - 0.03, fadeEnd));
    bgmSrc.connect(gain); gain.connect(dest);
    bgmSrc.start(startAt);
    sources.push(bgmSrc);
  }

  drawFrame(0);
  return await new Promise((resolve, reject) => {
    let finished = false;
    let raf = 0;
    const cleanup = () => {
      cancelAnimationFrame(raf);
      try { recorder.stop(); } catch { /* ignore */ }
      sources.forEach((s) => { try { s.stop(); } catch { /* ignore */ } try { s.disconnect(); } catch { /* ignore */ } });
      stream.getTracks().forEach((tr) => { try { tr.stop(); } catch { /* ignore */ } });
    };
    const finish = () => {
      if (finished) return;
      finished = true;
      cleanup();
      setTimeout(() => {
        try { audioCtx.close(); } catch { /* ignore */ }
        // Blob 只保留基础 MIME，避免 data URL 头部带 codecs 参数逗号（如 vp8,opus）干扰解析。
        const blobType = String(mime || 'video/webm').split(';')[0].trim() || 'video/webm';
        const blob = new Blob(chunks, { type: blobType });
        if (!blob.size) { reject(new Error('演出视频录制结果为空')); return; }
        const reader = new FileReader();
        reader.onload = () => resolve({ dataUrl: String(reader.result || ''), mime, bytes: blob.size, duration });
        reader.onerror = () => reject(new Error('读取录制视频失败'));
        reader.readAsDataURL(blob);
      }, 260);
    };
    recorder.onerror = (e) => {
      if (finished) return;
      finished = true;
      cleanup();
      try { audioCtx.close(); } catch { /* ignore */ }
      reject(new Error(`视频录制失败：${e && e.error && e.error.message ? e.error.message : 'MediaRecorder 错误'}`));
    };
    recorder.onstop = () => { /* resolve 在 finish 定时器中统一收尾 */ };
    recorder.start(1000);
    const tick = () => {
      if (finished) return;
      const t = audioCtx.currentTime - startAt;
      if (t < 0) { drawFrame(0); raf = requestAnimationFrame(tick); return; }
      if (t >= duration) {
        drawFrame(duration);
        onProgress(100, '演出视频录制完成');
        finish();
        return;
      }
      drawFrame(t);
      onProgress(30 + (t / duration) * 68, `实时合成演出视频 ${formatClock(t)} / ${formatClock(duration)}`);
      raf = requestAnimationFrame(tick);
    };
    raf = requestAnimationFrame(tick);
    // 安全超时
    setTimeout(() => {
      if (!finished) {
        onProgress(100, '演出视频录制完成');
        finish();
      }
    }, (duration + 20) * 1000);
  });
}

// ============ 独立主题封面（1280×720）============
// 使用当前作品首幕背景（内嵌背景走 HTTP API，自定义背景走 dataURL/库 URL）与出演主持比心动作帧，
// 在画布上合成带正式标题、主题副标题与品牌标识的封面，随 /api/performance/build 提交落盘为 cover.png。
export async function renderPerformanceCover({ show, width = 1280, height = 720 } = {}) {
  if (!show || typeof show !== 'object') throw new Error('缺少演出数据，无法生成封面');
  const canvas = document.createElement('canvas');
  canvas.width = width;
  canvas.height = height;
  const ctx = canvas.getContext('2d', { alpha: false });
  ctx.fillStyle = '#151029';
  ctx.fillRect(0, 0, width, height);

  const scene = (show.scenes || [])[0] || null;
  const bg = scene && scene.background ? await loadPerfImage(scene.background) : null;
  if (bg) {
    drawCover(ctx, bg, 0, 0, width, height);
  } else {
    const g = ctx.createLinearGradient(0, 0, width, height);
    g.addColorStop(0, '#241a49');
    g.addColorStop(0.55, '#2b2058');
    g.addColorStop(1, '#100c22');
    ctx.fillStyle = g;
    ctx.fillRect(0, 0, width, height);
  }
  // 左侧深色渐变保证标题清晰，底部压暗托住人物。
  const shade = ctx.createLinearGradient(0, 0, width, 0);
  shade.addColorStop(0, 'rgba(11,8,23,.95)');
  shade.addColorStop(0.38, 'rgba(12,9,26,.86)');
  shade.addColorStop(0.64, 'rgba(12,9,26,.42)');
  shade.addColorStop(1, 'rgba(12,9,26,.06)');
  ctx.fillStyle = shade;
  ctx.fillRect(0, 0, width, height);
  const bottom = ctx.createLinearGradient(0, height * 0.55, 0, height);
  bottom.addColorStop(0, 'rgba(8,6,18,0)');
  bottom.addColorStop(1, 'rgba(8,6,18,.56)');
  ctx.fillStyle = bottom;
  ctx.fillRect(0, 0, width, height);

  // 柔光与星点（固定种子式坐标，保证每次生成同一张封面可复现）。
  const glow = ctx.createRadialGradient(width * 0.76, height * 0.36, 12, width * 0.76, height * 0.42, width * 0.46);
  glow.addColorStop(0, 'rgba(246,193,119,.24)');
  glow.addColorStop(0.55, 'rgba(155,200,255,.1)');
  glow.addColorStop(1, 'rgba(0,0,0,0)');
  ctx.fillStyle = glow;
  ctx.fillRect(0, 0, width, height);
  const stars = [[0.08, 0.14], [0.18, 0.24], [0.3, 0.12], [0.4, 0.3], [0.52, 0.1], [0.6, 0.22], [0.7, 0.12], [0.82, 0.2], [0.9, 0.12], [0.94, 0.34], [0.06, 0.46], [0.46, 0.46]];
  stars.forEach(([px, py], i) => {
    ctx.save();
    ctx.globalAlpha = 0.32 + (i % 3) * 0.16;
    ctx.fillStyle = i % 4 === 0 ? '#ffe2ae' : '#ffffff';
    ctx.beginPath();
    ctx.arc(width * px, height * py, i % 3 === 0 ? 2.4 : 1.5, 0, Math.PI * 2);
    ctx.fill();
    ctx.restore();
  });

  // 左侧文字区
  const x = Math.round(width * 0.06);
  const maxTextW = Math.round(width * 0.585);
  ctx.textAlign = 'left';
  ctx.textBaseline = 'alphabetic';
  // 品牌胶囊
  ctx.font = '800 20px "Microsoft YaHei", sans-serif';
  const brand = '✦ 星月科普局 · 科普演出';
  const brandW = ctx.measureText(brand).width + 34;
  ctx.fillStyle = 'rgba(246,193,119,.16)';
  rr(ctx, x, 64, brandW, 42, 21); ctx.fill();
  ctx.strokeStyle = 'rgba(246,193,119,.55)'; ctx.lineWidth = 1.5;
  rr(ctx, x, 64, brandW, 42, 21); ctx.stroke();
  ctx.fillStyle = '#ffe2ae';
  ctx.fillText(brand, x + 17, 92);

  // 正式标题：优先单行；需要换行时按中点/标点均衡分行，避免「红色的？」被拆成孤零零的短尾行。
  const title = String(show.title || '星月科普局演出').trim();
  ctx.fillStyle = '#ffffff';
  ctx.font = '900 56px "Microsoft YaHei", sans-serif';
  let titleLines = [title];
  if (ctx.measureText(title).width > maxTextW) {
    const chars = Array.from(title);
    const punct = new Set(Array.from('，。？！：；、,?!:;'));
    let cut = -1, bestScore = Infinity;
    for (let i = 1; i < chars.length; i++) {
      const a = chars.slice(0, i).join(''), b = chars.slice(i).join('');
      if (ctx.measureText(a).width > maxTextW || ctx.measureText(b).width > maxTextW) continue;
      const score = Math.abs(i - chars.length / 2) - (punct.has(chars[i - 1]) ? 2.5 : 0);
      if (score < bestScore) { bestScore = score; cut = i; }
    }
    titleLines = cut > 0 ? [chars.slice(0, cut).join(''), chars.slice(cut).join('')] : wrapPerfText(ctx, title, maxTextW, 3);
  }
  let ty = 182;
  titleLines.forEach((line) => {
    ctx.save();
    ctx.shadowColor = 'rgba(0,0,0,.55)';
    ctx.shadowBlur = 20;
    ctx.shadowOffsetY = 5;
    ctx.fillText(line, x, ty);
    ctx.restore();
    ty += 72;
  });

  // 金色分隔线
  const lineY = ty - 34;
  const lineG = ctx.createLinearGradient(x, 0, x + 240, 0);
  lineG.addColorStop(0, '#ffd48f');
  lineG.addColorStop(0.7, '#ff9fbc');
  lineG.addColorStop(1, 'rgba(255,159,188,0)');
  ctx.fillStyle = lineG;
  rr(ctx, x, lineY, 240, 5, 2.5); ctx.fill();

  // 主题副标题 / 收束金句
  const sub = String(show.subtitle || show.logline || '').trim();
  if (sub) {
    ctx.fillStyle = 'rgba(251,247,255,.86)';
    ctx.font = '600 25px "Microsoft YaHei", sans-serif';
    const subLines = wrapPerfText(ctx, sub, maxTextW, 2);
    let sy = lineY + 50;
    subLines.forEach((line) => {
      ctx.fillText(line, x, sy);
      sy += 38;
    });
  }

  // 出演阵容与时长信息
  const cast = (show.cast || []).slice(0, 3);
  const names = cast.map((h) => h.name).filter(Boolean).join(' / ');
  const duration = Math.max(0, Number(show.duration) || 0);
  const mm = Math.floor(duration / 60);
  const ss = Math.floor(duration % 60);
  const metaText = [names ? `出演 · ${names}` : '', (show.lines || []).length ? `${(show.lines || []).length} 句对谈` : '', duration > 0 ? `${mm}:${ss < 10 ? '0' : ''}${ss}` : ''].filter(Boolean).join('   ·   ');
  if (metaText) {
    ctx.font = '700 18px "Microsoft YaHei", sans-serif';
    ctx.fillStyle = 'rgba(255,255,255,.78)';
    ctx.fillText(metaText, x, height - 56);
  }

  // 右侧出演主持（比心动作，直接展示透明全身立绘）
  const frameImgs = await Promise.all(cast.map((h) => {
    const frames = h.frames || {};
    const src = frames.c13_heart || frames[h.defaultAction] || frames.c01_speak_open || Object.values(frames)[0] || '';
    return src ? loadPerfImage(src) : Promise.resolve(null);
  }));
  // 主持构图按 1536×1536 动作帧的完整包围盒预留安全边距，右侧与底部均不裁切。
  const centers = cast.length >= 3 ? [0.60, 0.715, 0.83] : cast.length === 2 ? [0.65, 0.80] : [0.76];
  const hostSize = cast.length >= 3 ? height * 0.56 : cast.length === 2 ? height * 0.68 : height * 0.80;
  frameImgs.forEach((img, i) => {
    if (!img) return;
    ctx.save();
    ctx.shadowColor = 'rgba(0,0,0,.5)';
    ctx.shadowBlur = 30;
    ctx.shadowOffsetY = 12;
    drawContainCentered(ctx, img, width * centers[Math.min(i, centers.length - 1)], height + 10, hostSize);
    ctx.restore();
  });

  return canvas.toDataURL('image/png');
}