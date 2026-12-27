// templates.js：示例工作流模板。只描述通用节点与连线，不硬编码任何模型 id；
// 模型加载器通过 kindHint 引用 local_data/config/models.yaml 推导出的 defaults 动态选择方案。

function node(id, type, x, y, data = {}) {
  return { id, type, x, y, collapsed: false, data };
}

function edge(id, fromNode, fromPort, toNode, toPort) {
  return { id, from: { node: fromNode, port: fromPort }, to: { node: toNode, port: toPort } };
}

export const TEMPLATES = [
  {
    id: 'text2image',
    name: '文生图全流程',
    desc: '文本提示词 + 图像生成模型 → 独立图像预览节点',
    icon: 'i-image',
    build() {
      return {
        name: '文生图全流程',
        nodes: [
          node('t2i-model', 'model.loader', 30, 36, { kindHint: 'image' }),
          node('t2i-prompt', 'text.input', 30, 450, {
            content: '星月下的玻璃花房，银发少女轻抚发光的竖琴，梦幻光斑与漂浮星尘，电影级构图，细腻光影',
          }),
          node('t2i-gen', 'image.generate', 350, 70, {
            negativePrompt: '模糊、畸形、水印、低质量', width: 1024, height: 1024, steps: '', seed: -1, strength: 0.55,
          }),
          node('t2i-preview', 'image.preview', 700, 120, {}),
        ],
        edges: [
          edge('t2i-e1', 't2i-model', 'model', 't2i-gen', 'model'),
          edge('t2i-e2', 't2i-prompt', 'text', 't2i-gen', 'prompt'),
          edge('t2i-e3', 't2i-gen', 'image', 't2i-preview', 'image'),
        ],
      };
    },
  },
  {
    id: 'song',
    name: '歌曲创作全流程',
    desc: '需求描述 → AI 作词三路输出 → 歌曲生成 → 独立音频预览',
    icon: 'i-audio',
    build() {
      return {
        name: '星月歌曲创作',
        nodes: [
          node('song-chat', 'model.loader', 20, 20, { kindHint: 'chat' }),
          node('song-req', 'text.input', 20, 440, {
            content: '写一首关于星月夜晚重逢的温柔流行歌曲，女声演唱，副歌抓耳，8 到 12 行',
          }),
          node('song-lyrics', 'text.lyrics', 320, 20, {}),
          node('song-music-model', 'model.loader', 320, 692, { kindHint: 'music' }),
          node('song-music', 'music.generate', 660, 80, { duration: '', steps: '', seed: -1, name: '' }),
          node('song-preview', 'audio.preview', 985, 120, {}),
        ],
        edges: [
          edge('song-e1', 'song-chat', 'model', 'song-lyrics', 'model'),
          edge('song-e2', 'song-req', 'text', 'song-lyrics', 'requirement'),
          edge('song-e3', 'song-lyrics', 'style', 'song-music', 'style'),
          edge('song-e4', 'song-lyrics', 'lyrics', 'song-music', 'lyrics'),
          edge('song-e5', 'song-music-model', 'model', 'song-music', 'model'),
          edge('song-e6', 'song-music', 'audio', 'song-preview', 'audio'),
        ],
      };
    },
  },
  {
    id: 'tts',
    name: '语音合成',
    desc: '文本 + 语音模型 → TTS 语音合成 → 独立音频预览（支持克隆与音色设计）',
    icon: 'i-mic',
    build() {
      return {
        name: '语音合成工作流',
        nodes: [
          node('tts-model', 'model.loader', 20, 20, { kindHint: 'tts' }),
          node('tts-text', 'text.input', 20, 470, {
            content: '星月落在窗台，今晚的风很轻。欢迎来到星月艺术工坊，让我们一起把灵感变成作品。',
          }),
          node('tts-gen', 'tts.generate', 345, 70, {
            instruct: '', lang: '', refText: '', seed: '', temperature: '', name: '',
          }),
          node('tts-preview', 'audio.preview', 690, 110, {}),
        ],
        edges: [
          edge('tts-e1', 'tts-model', 'model', 'tts-gen', 'model'),
          edge('tts-e2', 'tts-text', 'text', 'tts-gen', 'text'),
          edge('tts-e3', 'tts-gen', 'audio', 'tts-preview', 'audio'),
        ],
      };
    },
  },
  {
    id: 'lyrics',
    name: 'AI 作词',
    desc: '需求 + 文本模型 → 风格氛围 / 歌词文本 / 歌词设定三路输出',
    icon: 'i-text',
    build() {
      return {
        name: 'AI 作词工作流',
        nodes: [
          node('ly-chat', 'model.loader', 30, 30, { kindHint: 'chat' }),
          node('ly-req', 'text.input', 30, 450, {
            content: '写一首关于星月夜晚重逢的温柔流行歌曲，女声演唱，副歌抓耳，8 到 12 行',
          }),
          node('ly-node', 'text.lyrics', 360, 30, {}),
          node('ly-preview', 'text.preview', 730, 90, {}),
        ],
        edges: [
          edge('ly-e1', 'ly-chat', 'model', 'ly-node', 'model'),
          edge('ly-e2', 'ly-req', 'text', 'ly-node', 'requirement'),
          edge('ly-e3', 'ly-node', 'lyrics', 'ly-preview', 'text'),
        ],
      };
    },
  },
  {
    id: 'lyric-format',
    name: '已有歌词排版',
    desc: '上传已有歌词 → 本地结构标签排版 → 歌词与歌词设定预览',
    icon: 'i-text',
    build() {
      return {
        name: '已有歌词排版',
        nodes: [
          node('lf-input', 'text.input', 20, 36, {
            content: '夜色落在窗台\n月光把心事轻轻拆开\n我们沿着星屑走来\n在旧时光里重逢对白\n\n风吹过你的发梢\n心跳写成同一首歌谣\n就算世界忽然安静\n我也能听见你的微笑',
          }),
          node('lf-lyrics', 'text.lyrics', 350, 36, {}),
          node('lf-preview', 'text.preview', 715, 70, {}),
          node('lf-spec', 'text.preview', 715, 420, {}),
        ],
        edges: [
          edge('lf-e1', 'lf-input', 'text', 'lf-lyrics', 'lyrics'),
          edge('lf-e2', 'lf-lyrics', 'lyrics', 'lf-preview', 'text'),
          edge('lf-e3', 'lf-lyrics', 'spec', 'lf-spec', 'text'),
        ],
      };
    },
  },
  {
    id: 'image2image',
    name: '图生图 / 图像编辑',
    desc: '图像素材 + 编辑指令 + 图像模型 → 独立图像预览',
    icon: 'i-image',
    build() {
      return {
        name: '图生图 / 图像编辑',
        nodes: [
          node('i2i-model', 'model.loader', 20, 20, { kindHint: 'image' }),
          node('i2i-source', 'image.source', 20, 430, {}),
          node('i2i-prompt', 'text.input', 20, 680, {
            content: '将画面改为水彩手绘风格，保留主体构图与人物姿态，柔和星月色调，细腻纸纹',
          }),
          node('i2i-gen', 'image.generate', 345, 60, {
            negativePrompt: '模糊、低质量、畸形', width: 1024, height: 1024, steps: '', seed: -1, strength: 0.6,
          }),
          node('i2i-preview', 'image.preview', 700, 110, {}),
        ],
        edges: [
          edge('i2i-e1', 'i2i-model', 'model', 'i2i-gen', 'model'),
          edge('i2i-e2', 'i2i-source', 'image', 'i2i-gen', 'image'),
          edge('i2i-e3', 'i2i-prompt', 'text', 'i2i-gen', 'prompt'),
          edge('i2i-e4', 'i2i-gen', 'image', 'i2i-preview', 'image'),
        ],
      };
    },
  },
  {
    id: 'align',
    name: '歌词对齐',
    desc: 'WAV 音频素材 + 歌词 + 对齐模型 → 独立时间轴预览',
    icon: 'i-audio',
    build() {
      return {
        name: '歌词对齐工作流',
        nodes: [
          node('al-model', 'model.loader', 20, 20, { kindHint: 'align' }),
          node('al-audio', 'audio.source', 20, 390, {}),
          node('al-lyrics', 'text.input', 20, 620, {
            content: '夜色落在窗台\n月光把心事轻轻拆开\n我们沿着星屑走来\n在旧时光里重逢对白',
          }),
          node('al-node', 'audio.align', 345, 70, {}),
          node('al-preview', 'timeline.preview', 690, 90, {}),
        ],
        edges: [
          edge('al-e1', 'al-model', 'model', 'al-node', 'model'),
          edge('al-e2', 'al-audio', 'audio', 'al-node', 'audio'),
          edge('al-e3', 'al-lyrics', 'text', 'al-node', 'lyrics'),
          edge('al-e4', 'al-node', 'timeline', 'al-preview', 'timeline'),
        ],
      };
    },
  },
{
    id: 'mv',
    name: '音乐 MV 创作',
    desc: '人设库 + 歌曲 + 歌词 + 时间轴 → 自动分段分镜 → 分镜配图 → MV 生成（HTML / 视频）→ MV 预览',
    icon: 'i-video',
    build() {
      return {
        name: '音乐 MV 创作工作流',
        nodes: [
          node('mv-img-model', 'model.loader', 20, 20, { kindHint: 'image' }),
          node('mv-audio', 'audio.source', 20, 380, {}),
          node('mv-lyrics', 'text.input', 20, 585, {
            content: '[verse]\n夜色落在窗台\n月光把心事轻轻拆开\n我们沿着星屑走来\n在旧时光里重逢对白\n\n[chorus]\n让风把歌谣送向星海\n每一次心跳都为你等待\n月光写下温柔的对白\n星月之下不再分开\n\n[outro]\n夜风轻轻合上期待\n我们在星光里醒来',
          }),
          node('mv-align-model', 'model.loader', 20, 850, { kindHint: 'align' }),
          node('mv-persona', 'persona.library', 20, 1085, { personaIds: ['yuehua'] }),
          node('mv-storyboard', 'mv.storyboard', 350, 20, {}),
          node('mv-shots', 'mv.shots', 675, 20, {
            negativePrompt: '模糊、畸形、水印、文字、低质量', steps: '', seed: -1,
          }),
          node('mv-align', 'audio.align', 350, 360, {}),
          node('mv-generate', 'mv.generate', 1000, 300, { outputFormat: 'html', title: '' }),
          node('mv-preview', 'mv.preview', 1335, 340, {}),
        ],
        edges: [
          edge('mv-e1', 'mv-align-model', 'model', 'mv-align', 'model'),
          edge('mv-e2', 'mv-audio', 'audio', 'mv-align', 'audio'),
          edge('mv-e3', 'mv-lyrics', 'text', 'mv-align', 'lyrics'),
          edge('mv-e4', 'mv-lyrics', 'text', 'mv-storyboard', 'lyrics'),
          edge('mv-e5', 'mv-align', 'timeline', 'mv-storyboard', 'timeline'),
          edge('mv-e6', 'mv-img-model', 'model', 'mv-shots', 'model'),
          edge('mv-e7', 'mv-storyboard', 'scenes', 'mv-shots', 'scenes'),
          edge('mv-e8', 'mv-shots', 'images', 'mv-generate', 'images'),
          edge('mv-e9', 'mv-storyboard', 'scenes', 'mv-generate', 'scenes'),
          edge('mv-e10', 'mv-audio', 'audio', 'mv-generate', 'audio'),
          edge('mv-e11', 'mv-lyrics', 'text', 'mv-generate', 'lyrics'),
          edge('mv-e12', 'mv-align', 'timeline', 'mv-generate', 'timeline'),
          edge('mv-e13', 'mv-generate', 'mv', 'mv-preview', 'mv'),
          edge('mv-e14', 'mv-persona', 'personas', 'mv-storyboard', 'personas'),
          edge('mv-e15', 'mv-persona', 'personas', 'mv-shots', 'personas'),
        ],
      };
    },
  },
  {
    id: 'long',
    name: '长图处理',
    desc: '长图素材 → 长图裁剪（自动/手动）→ 分块生成 → 长图拼接 → 图像预览',
    icon: 'i-image',
    build() {
      return {
        name: '长图处理工作流',
        nodes: [
          node('lg-model', 'model.loader', 20, 20, { kindHint: 'image' }),
          node('lg-source', 'image.source', 20, 405, {}),
          node('lg-prompt', 'text.input', 20, 675, {
            content: '将每个分块统一改为温暖的晨光胶片质感，保持原有构图、主体位置与画面衔接，柔和光影，细腻颗粒',
          }),
          node('lg-split', 'image.long_split', 345, 40, { mode: 'auto', maxEdge: 512 }),
          node('lg-tile', 'image.tile_process', 690, 40, {
            negativePrompt: '模糊、畸形、水印、低质量', steps: '', seed: -1, strength: 0.45,
          }),
          node('lg-stitch', 'image.long_stitch', 1040, 40, {}),
          node('lg-preview', 'image.preview', 1380, 70, {}),
        ],
        edges: [
          edge('lg-e1', 'lg-model', 'model', 'lg-tile', 'model'),
          edge('lg-e2', 'lg-source', 'image', 'lg-split', 'image'),
          edge('lg-e3', 'lg-split', 'tiles', 'lg-tile', 'tiles'),
          edge('lg-e4', 'lg-prompt', 'text', 'lg-tile', 'prompt'),
          edge('lg-e5', 'lg-tile', 'tiles', 'lg-stitch', 'tiles'),
          edge('lg-e6', 'lg-split', 'layout', 'lg-stitch', 'layout'),
          edge('lg-e7', 'lg-stitch', 'image', 'lg-preview', 'image'),
        ],
      };
    },
  },
  {
    id: 'full-mv',
    name: '歌曲 MV 全流程',
    desc: '需求 → AI 作词 → 歌曲生成 → 歌词对齐 → 人设库 / 分镜规划 → 分镜配图 → MV 生成（HTML / 视频）→ MV 预览',
    icon: 'i-video',
    build() {
      return {
        name: '歌曲 MV 全流程',
        nodes: [
          node('fm-chat', 'model.loader', 20, 20, { kindHint: 'chat' }),
          node('fm-req', 'text.input', 20, 400, {
            content: '写一首关于星月夜晚重逢的温柔流行歌曲，女声演唱，副歌抓耳，8 到 12 行',
          }),
          node('fm-music-model', 'model.loader', 20, 680, { kindHint: 'music' }),
          node('fm-lyrics', 'text.lyrics', 350, 20, {}),
          node('fm-music', 'music.generate', 350, 330, { duration: '', steps: '', seed: -1, name: '' }),
          node('fm-align-model', 'model.loader', 350, 780, { kindHint: 'align' }),
          node('fm-audio-preview', 'audio.preview', 690, 20, {}),
          node('fm-align', 'audio.align', 690, 330, {}),
          node('fm-img-model', 'model.loader', 690, 640, { kindHint: 'image' }),
          node('fm-persona', 'persona.library', 690, 900, { personaIds: ['yuehua'] }),
          node('fm-storyboard', 'mv.storyboard', 1025, 20, {}),
          node('fm-shots', 'mv.shots', 1025, 330, {
            negativePrompt: '模糊、畸形、水印、文字、低质量', steps: '', seed: -1,
          }),
          node('fm-mv', 'mv.generate', 1360, 250, { outputFormat: 'html', title: '' }),
          node('fm-preview', 'mv.preview', 1700, 290, {}),
        ],
        edges: [
          edge('fm-e1', 'fm-chat', 'model', 'fm-lyrics', 'model'),
          edge('fm-e2', 'fm-req', 'text', 'fm-lyrics', 'requirement'),
          edge('fm-e3', 'fm-lyrics', 'style', 'fm-music', 'style'),
          edge('fm-e4', 'fm-lyrics', 'lyrics', 'fm-music', 'lyrics'),
          edge('fm-e5', 'fm-music-model', 'model', 'fm-music', 'model'),
          edge('fm-e6', 'fm-music', 'audio', 'fm-audio-preview', 'audio'),
          edge('fm-e7', 'fm-music', 'audio', 'fm-align', 'audio'),
          edge('fm-e8', 'fm-lyrics', 'lyrics', 'fm-align', 'lyrics'),
          edge('fm-e9', 'fm-align-model', 'model', 'fm-align', 'model'),
          edge('fm-e10', 'fm-lyrics', 'lyrics', 'fm-storyboard', 'lyrics'),
          edge('fm-e11', 'fm-align', 'timeline', 'fm-storyboard', 'timeline'),
          edge('fm-e12', 'fm-storyboard', 'scenes', 'fm-shots', 'scenes'),
          edge('fm-e13', 'fm-img-model', 'model', 'fm-shots', 'model'),
          edge('fm-e14', 'fm-shots', 'images', 'fm-mv', 'images'),
          edge('fm-e15', 'fm-shots', 'scenes', 'fm-mv', 'scenes'),
          edge('fm-e16', 'fm-music', 'audio', 'fm-mv', 'audio'),
          edge('fm-e17', 'fm-lyrics', 'lyrics', 'fm-mv', 'lyrics'),
          edge('fm-e18', 'fm-align', 'timeline', 'fm-mv', 'timeline'),
          edge('fm-e19', 'fm-mv', 'mv', 'fm-preview', 'mv'),
          edge('fm-e20', 'fm-persona', 'personas', 'fm-storyboard', 'personas'),
          edge('fm-e21', 'fm-persona', 'personas', 'fm-shots', 'personas'),
        ],
      };
    },
  },
];

export function templateById(id) {
  return TEMPLATES.find((t) => t.id === id) || null;
}