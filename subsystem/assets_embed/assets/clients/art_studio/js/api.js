// api.js：独立艺术工坊前端 API 封装。所有网络请求只访问本应用 /api/*。

async function parseResponse(res) {
  const text = await res.text();
  let data = null;
  if (text) {
    try { data = JSON.parse(text); } catch { data = null; }
  }
  if (!res.ok) {
    const message =
      (data && (data.error || data.message)) ||
      (text && text.length < 300 ? text.trim() : '') ||
      `请求失败（HTTP ${res.status}）`;
    const err = new Error(message);
    err.status = res.status;
    throw err;
  }
  if (data === null) throw new Error('服务返回了无法解析的响应');
  return data;
}

async function request(url, options = {}) {
  let res;
  try {
    res = await fetch(url, {
      cache: 'no-store',
      ...options,
      headers: { 'Content-Type': 'application/json', ...(options.headers || {}) },
    });
  } catch (e) {
    throw new Error('无法连接艺术工坊本地服务，请确认应用仍在运行');
  }
  return parseResponse(res);
}

export const api = {
  status() { return request('/api/status'); },
  probeUpstream() { return request('/api/upstream/probe'); },
  models() { return request('/api/models'); },
  personas() { return request('/api/personas'); },
  loadModel(id) { return request('/api/models/load', { method: 'POST', body: JSON.stringify({ id }) }); },
  unloadModel(id) { return request('/api/models/unload', { method: 'POST', body: JSON.stringify({ id }) }); },
  tasks(keys = []) {
    const qs = keys.length ? `?keys=${encodeURIComponent(keys.join(','))}` : '';
    return request(`/api/tasks${qs}`);
  },
  libraryTree() { return request('/api/library/tree'); },
  projectTree() { return request('/api/library/project/tree'); },
  projectEdits(limit = 500) {
    return request(`/api/library/project/edits?offset=0&limit=${Number(limit) || 500}`);
  },
  projectHistory(path, before = 0, limit = 40) {
    const qs = new URLSearchParams({ path, limit: String(limit) });
    if (before) qs.set('before', String(before));
    return request(`/api/library/project/history?${qs.toString()}`);
  },
  projectChanges({ offset = 0, limit = 30, path = '' } = {}) {
    const qs = new URLSearchParams({ offset: String(offset), limit: String(limit) });
    if (path) qs.set('path', path);
    return request(`/api/library/project/changes?${qs.toString()}`);
  },
  projectMeta(path) {
    return request(`/api/library/project/meta?path=${encodeURIComponent(path)}`);
  },
  projectArchive({ path, dir = '', offset = 0, limit = 200 }) {
    const qs = new URLSearchParams({ path, dir, offset: String(offset), limit: String(limit) });
    return request(`/api/library/project/archive?${qs.toString()}`);
  },
  projectRename(path, name) {
    return request('/api/library/project/rename', { method: 'POST', body: JSON.stringify({ path, name }) });
  },
  projectMove(path, target) {
    return request('/api/library/project/move', { method: 'POST', body: JSON.stringify({ path, target }) });
  },
  projectDelete(path) {
    return request('/api/library/project/delete', { method: 'POST', body: JSON.stringify({ path }) });
  },
  saveText(title, content) {
    return request('/api/library/text', { method: 'POST', body: JSON.stringify({ title, content }) });
  },
  deleteLibraryFile(path) {
    return request('/api/library/delete', { method: 'POST', body: JSON.stringify({ path }) });
  },
  uploadImage(file) {
    return fileToDataURL(file).then((dataUrl) =>
      request('/api/library/upload-image', { method: 'POST', body: JSON.stringify({ name: file.name || 'image.png', dataUrl }) }));
  },
  uploadAudio(file) {
    return fileToDataURL(file).then((dataUrl) =>
      request('/api/library/upload-audio', { method: 'POST', body: JSON.stringify({ name: file.name || 'audio.wav', dataUrl }) }));
  },
  saveImage(dataUrl, name = '处理结果') {
    return request('/api/library/save-image', { method: 'POST', body: JSON.stringify({ name, dataUrl }), ...longRequest() });
  },
  runImage(payload) { return request('/api/run/image', { method: 'POST', body: JSON.stringify(payload), ...longRequest() }); },
  runVideo(payload) { return request('/api/run/video', { method: 'POST', body: JSON.stringify(payload), ...longVideoRequest() }); },
  composeVideo(payload) { return request('/api/video/compose', { method: 'POST', body: JSON.stringify(payload), ...longVideoRequest() }); },
  runUpscale(payload) { return request('/api/run/upscale', { method: 'POST', body: JSON.stringify(payload), ...longRequest() }); },
  runMusic(payload) { return request('/api/run/music', { method: 'POST', body: JSON.stringify(payload), ...longRequest() }); },
  runTts(payload) { return request('/api/run/tts', { method: 'POST', body: JSON.stringify(payload), ...longRequest() }); },
  runAlign(payload) { return request('/api/run/align', { method: 'POST', body: JSON.stringify(payload), ...longRequest() }); },
  runChat(payload) { return request('/api/run/chat', { method: 'POST', body: JSON.stringify(payload), ...longRequest() }); },
  mvBuild(payload) { return request('/api/mv/build', { method: 'POST', body: JSON.stringify(payload), ...longRequest() }); },
  performanceCatalog() { return request('/api/performance/catalog'); },
  performanceBuild(payload) { return request('/api/performance/build', { method: 'POST', body: JSON.stringify(payload), ...longRequest() }); },
  webSearch(payload) { return request('/api/web-search', { method: 'POST', body: JSON.stringify(payload), ...longRequest() }); },
  // 文件与编码辅助（供节点执行上下文复用）
  fileToDataURL,
  urlToDataURL,
  urlToBase64,
  urlToBlob,
};

// 图像 / 音乐 / TTS 等长任务不使用浏览器默认短超时；后端各自有 4–15 分钟上限。
function longRequest() {
  if (typeof AbortSignal !== 'undefined' && AbortSignal.timeout) {
    return { signal: AbortSignal.timeout(16 * 60 * 1000) };
  }
  return {};
}

// 本地视频扩散单段约 15–25 分钟，转码与排队可能更久，浏览器侧给到 150 分钟。
function longVideoRequest() {
  if (typeof AbortSignal !== 'undefined' && AbortSignal.timeout) {
    return { signal: AbortSignal.timeout(150 * 60 * 1000) };
  }
  return {};
}

export function fileToDataURL(file) {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result || ''));
    reader.onerror = () => reject(new Error('读取本地文件失败'));
    reader.readAsDataURL(file);
  });
}

export async function urlToBlob(url) {
  let res;
  try {
    res = await fetch(url, { cache: 'no-store' });
  } catch {
    throw new Error('读取资源文件失败：无法连接本地文件服务');
  }
  if (!res.ok) throw new Error(`读取资源文件失败（HTTP ${res.status}）`);
  return res.blob();
}

export async function urlToDataURL(url) {
  return fileToDataURL(await urlToBlob(url));
}

export async function urlToBase64(url) {
  const blob = await urlToBlob(url);
  const buf = new Uint8Array(await blob.arrayBuffer());
  let binary = '';
  const chunk = 0x8000;
  for (let i = 0; i < buf.length; i += chunk) {
    binary += String.fromCharCode.apply(null, buf.subarray(i, i + chunk));
  }
  return btoa(binary);
}

export function projectFileUrl(path) {
  const encoded = String(path || '').replace(/^\/+/, '').split('/').map(encodeURIComponent).join('/');
  return `/api/library/project/file/${encoded}`;
}

// libraryThumbUrl 返回资源库视频首帧封面地址（首帧由后端 ffmpeg 抽取并缓存）。
export function libraryThumbUrl(path, mtime = 0) {
  const parts = String(path || '').replace(/\\/g, '/').replace(/^\/+/, '').split('/').filter(Boolean);
  if (!parts.length) return '';
  const encoded = parts.map(encodeURIComponent).join('/');
  return `/api/library/thumb/${encoded}${mtime ? `?v=${Number(mtime) || 0}` : ''}`;
}

export async function fetchProjectText(path) {
  const url = projectFileUrl(path);
  let res;
  try { res = await fetch(url, { cache: 'no-store' }); }
  catch { throw new Error('读取文件失败：无法连接本地服务'); }
  if (!res.ok) {
    let message = '';
    try { message = (await res.text()).trim(); } catch { /* ignore */ }
    throw new Error(message && message.length < 200 ? message : `读取文件失败（HTTP ${res.status}）`);
  }
  return res.text();
}

export async function fetchText(url) {
  let res;
  try { res = await fetch(url, { cache: 'no-store' }); }
  catch { throw new Error('读取文本文件失败：无法连接本地服务'); }
  if (!res.ok) throw new Error(`读取文本文件失败（HTTP ${res.status}）`);
  return res.text();
}

export function formatBytes(n) {
  const size = Number(n) || 0;
  if (size < 1024) return `${size} B`;
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(size < 10240 ? 1 : 0)} KB`;
  return `${(size / 1024 / 1024).toFixed(1)} MB`;
}

export function formatDateTime(ms) {
  if (!ms) return '';
  const d = new Date(Number(ms));
  if (Number.isNaN(d.getTime())) return '';
  const pad = (v) => String(v).padStart(2, '0');
  return `${d.getMonth() + 1}/${d.getDate()} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}