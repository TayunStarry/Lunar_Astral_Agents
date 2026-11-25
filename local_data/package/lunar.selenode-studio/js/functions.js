// ===== 函数调用：用 JS 编写工作流，导入后直接调用统一接口 =====
// 运行模型：代码中定义 async function main(studio, args, log)，由本页编译执行。
// 页面本身是本地受信扩展包，这与其他 Zero-LTP 包一样直接运行页面脚本。

import { studio } from './api.js';
import { $, parseJsonObject, showToast } from './shared.js';

const fnName = $('#fnName');
const fnCode = $('#fnCode');
const fnArgs = $('#fnArgs');
const fnRun = $('#fnRun');
const fnSave = $('#fnSave');
const fnDelete = $('#fnDelete');
const fnClearOutput = $('#fnClearOutput');
const fnImport = $('#fnImport');
const fnImportInput = $('#fnImportInput');
const fnOutput = $('#fnOutput');
const fnSaved = $('#fnSaved');

const STORAGE_KEY = 'susFunctions';

const TEMPLATE = `async function main(studio, args, log) {
  // args 来自下方「参数 args」输入框
  const text = args.text || '用一句话介绍月枢统一工作室。';
  log('发送对话：' + text);
  const data = await studio.chat({
    messages: [{ role: 'user', content: text }],
  });
  const content = data?.choices?.[0]?.message?.content || '';
  log('模型：' + (data.model || '—'));
  return content;
}`;

const EXAMPLES = {
    image: {
        name: 'generate_image',
        args: '{"prompt": "月光下的银色小狐狸，动漫风格", "steps": 24, "cfg_scale": 6}',
        code: `async function main(studio, args, log) {
  const prompt = args.prompt || '月光下的银色小狐狸，动漫风格';
  log('提交图像生成：' + prompt);
  const result = await studio.images.generate({
    prompt,
    negative_prompt: args.negative_prompt || 'lowres, blurry',
    size: args.size || '512x512',
    steps: args.steps || 24,
    cfg_scale: args.cfg_scale || 6,
    n: 1,
  });
  const b64 = result?.data?.[0]?.b64_json;
  if (!b64) throw new Error('图像结果为空');
  studio.helpers.downloadDataUrl('data:image/png;base64,' + b64, 'studio_image.png');
  log('已把第一张图下载到本地');
  return { images: result.data.length, bytes: b64.length };
}`,
    },
    chat: {
        name: 'ask_lunar',
        args: '{"prompt": "用一句话介绍月枢统一工作室"}',
        code: `async function main(studio, args, log) {
  const prompt = args.prompt || '用一句话介绍月枢统一工作室';
  const data = await studio.chat({
    messages: [{ role: 'user', content: prompt }],
  });
  const content = data?.choices?.[0]?.message?.content || '';
  log('模型：' + (data.model || '—'));
  return content;
}`,
    },
    embed: {
        name: 'compare_text',
        args: '{"a": "月光下的狐狸", "b": "银色狐狸在月光下奔跑"}',
        code: `async function main(studio, args, log) {
  const a = args.a || '月光下的狐狸';
  const b = args.b || '银色狐狸在月光下奔跑';
  const [resA, resB] = await Promise.all([studio.embed(a), studio.embed(b)]);
  const vectorA = resA?.data?.[0]?.embedding;
  const vectorB = resB?.data?.[0]?.embedding;
  if (!vectorA || !vectorB) throw new Error('嵌入结果为空');
  const score = studio.helpers.cosineSimilarity(vectorA, vectorB);
  log('维度：' + vectorA.length + ' / ' + vectorB.length);
  return { similarity: score };
}`,
    },
    tts: {
        name: 'speak_text',
        args: '{"text": "你好，我是月枢统一工作室。"}',
        code: `async function main(studio, args, log) {
  const text = args.text || '你好，我是月枢统一工作室。';
  const caps = await studio.tts.capabilities();
  const data = await studio.tts.synthesize({
    text,
    engine: args.engine || 'Qwen',
    ...(args.engine === 'QwenDesign' ? { instruct: '温柔的女声' } : {}),
  });
  if (!data?.success || !data.audio) throw new Error(data?.error || 'TTS 失败');
  studio.helpers.downloadBase64(data.audio, 'audio/wav', 'studio_tts.wav');
  log('默认引擎：' + (caps.default_engine || '—'));
  return { engine: data.engine, voice: data.voice, sample_rate: data.sample_rate };
}`,
    },
    asr: {
        name: 'transcribe_audio',
        args: '{"format": "wav", "audio_b64": ""}',
        code: `async function main(studio, args, log) {
  if (!args.audio_b64) {
    throw new Error('请在 args.audio_b64 提供裸 base64 音频，并设置 args.format');
  }
  const data = await studio.asr.transcribe({
    base64: args.audio_b64,
    format: args.format || 'wav',
  });
  log('转写完成');
  return data.text;
}`,
    },
    models: {
        name: 'inspect_models',
        args: '{}',
        code: `async function main(studio, args, log) {
  const [catalog, status] = await Promise.all([
    studio.models.list(),
    studio.status(),
  ]);
  log('统一引擎：' + (catalog.enabled ? '启用' : '未启用'));
  log('图像引擎：' + (status.image_enabled ? '可用' : '不可用'));
  return {
    models: (catalog.models || []).map((item) => ({
      id: item.id,
      kind: item.kind,
      slot: item.slot,
    })),
    slots: catalog.slots || [],
  };
}`,
    },
};

let functions = loadFunctions();

function loadFunctions() {
    try {
        const raw = localStorage.getItem(STORAGE_KEY);
        if (!raw) return [];
        const parsed = JSON.parse(raw);
        return Array.isArray(parsed) ? parsed : [];
    } catch (error) {
        console.warn('读取函数库失败', error);
        return [];
    }
}

function persist() {
    try {
        localStorage.setItem(STORAGE_KEY, JSON.stringify(functions));
    } catch (error) {
        showToast(`保存函数库失败：${error.message}`, 'error');
    }
}

function appendOutput(text) {
    if (fnOutput.textContent.startsWith('//')) fnOutput.textContent = '';
    fnOutput.textContent += `${text}\n`;
    fnOutput.scrollTop = fnOutput.scrollHeight;
}

function formatValue(value) {
    if (value === undefined) return 'undefined';
    if (typeof value === 'string') return value;
    try {
        return JSON.stringify(value, null, 2);
    } catch {
        return String(value);
    }
}

function makeLogger() {
    return (...values) => {
        const time = new Date().toLocaleTimeString('zh-CN', { hour12: false });
        appendOutput(`[${time}] ${values.map(formatValue).join(' ')}`);
    };
}

async function run() {
    const code = fnCode.value.trim();
    if (!code) {
        showToast('请先编写函数代码', 'error');
        return;
    }

    let args;
    try {
        args = parseJsonObject(fnArgs.value, '参数 args');
    } catch (error) {
        showToast(error.message, 'error');
        return;
    }

    fnRun.disabled = true;
    const name = fnName.value.trim() || '(未命名)';
    appendOutput(`▶ 运行 ${name}`);

    try {
        const factory = new Function(
            'studio',
            'args',
            'log',
            `"use strict"; return (async () => {\n${code}\n; return typeof main === "function" ? await main(studio, args, log) : undefined; })();`,
        );
        const result = await factory(studio, args, makeLogger());
        appendOutput(`✔ 返回：${formatValue(result)}`);
        showToast('函数执行完成', 'success');
    } catch (error) {
        appendOutput(`✖ 执行失败：${error && error.stack ? error.stack : String(error)}`);
        showToast(`执行失败：${error.message || error}`, 'error');
    } finally {
        fnRun.disabled = false;
    }
}

function save() {
    const name = fnName.value.trim();
    if (!name) {
        showToast('请填写函数名', 'error');
        fnName.focus();
        return;
    }
    const code = fnCode.value;
    if (!code.trim()) {
        showToast('函数代码不能为空', 'error');
        return;
    }
    const existingIndex = functions.findIndex((item) => item.name === name);
    const record = { name, code, args: fnArgs.value, updatedAt: Date.now() };
    if (existingIndex >= 0) functions[existingIndex] = record;
    else functions.push(record);
    persist();
    renderSaved();
    showToast(`已保存函数 ${name}`, 'success');
}

function removeCurrent() {
    const name = fnName.value.trim();
    if (!name) return;
    const index = functions.findIndex((item) => item.name === name);
    if (index < 0) {
        showToast('函数库中没有该函数', 'error');
        return;
    }
    functions.splice(index, 1);
    persist();
    renderSaved();
    showToast(`已删除函数 ${name}`, 'success');
}

function loadIntoEditor(record) {
    fnName.value = record.name;
    fnCode.value = record.code;
    fnArgs.value = record.args || '{}';
}

function renderSaved() {
    fnSaved.innerHTML = '';
    if (!functions.length) {
        fnSaved.innerHTML = '<span class="muted">尚无保存的函数</span>';
        return;
    }
    const ordered = [...functions].sort((a, b) => b.updatedAt - a.updatedAt);
    for (const record of ordered) {
        const item = document.createElement('button');
        item.className = 'fn-saved-item';
        item.addEventListener('click', () => loadIntoEditor(record));

        const name = document.createElement('span');
        name.className = 'fn-saved-name';
        name.textContent = record.name;

        const time = document.createElement('span');
        time.className = 'fn-saved-time';
        time.textContent = new Date(record.updatedAt).toLocaleDateString('zh-CN');

        item.append(name, time);
        fnSaved.append(item);
    }
}

async function importFile(file) {
    if (!file) return;
    try {
        const code = await file.text();
        fnCode.value = code;
        if (!fnName.value.trim()) {
            fnName.value = file.name.replace(/\.[^.]+$/, '');
        }
        showToast(`已导入 ${file.name}`, 'success');
    } catch (error) {
        showToast(`导入失败：${error.message}`, 'error');
    }
}

export function initFunctions() {
    fnCode.value = TEMPLATE;
    fnArgs.value = '{}';

    fnRun.addEventListener('click', run);
    fnSave.addEventListener('click', save);
    fnDelete.addEventListener('click', removeCurrent);
    fnClearOutput.addEventListener('click', () => {
        fnOutput.textContent = '';
    });

    fnImport.addEventListener('click', () => fnImportInput.click());
    fnImportInput.addEventListener('change', () => {
        importFile(fnImportInput.files[0]);
        fnImportInput.value = '';
    });

    document.querySelectorAll('.fn-example').forEach((button) => {
        button.addEventListener('click', () => {
            const example = EXAMPLES[button.dataset.example];
            if (!example) return;
            fnName.value = example.name;
            fnCode.value = example.code;
            fnArgs.value = example.args;
            showToast('示例已载入，可直接运行', 'success');
        });
    });

    renderSaved();
}
