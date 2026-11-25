// ===== 语音合成：/broadcaster/* 统一播报链路 =====

import { studio } from './api.js';
import {
    $, $$, base64ToBlob, downloadBlob, readFileAsDataUrl, setBusy, showToast,
} from './shared.js';

const ttsEngine = $('#ttsEngine');
const ttsText = $('#ttsText');
const ttsLangField = $('#ttsLangField');
const ttsLang = $('#ttsLang');
const ttsInstructField = $('#ttsInstructField');
const ttsInstruct = $('#ttsInstruct');
const ttsSeedField = $('#ttsSeedField');
const ttsSeed = $('#ttsSeed');
const ttsPostprocField = $('#ttsPostprocField');
const ttsPostproc = $('#ttsPostproc');
const ttsSampling = $('#ttsSampling');
const ttsTemperature = $('#ttsTemperature');
const ttsTopK = $('#ttsTopK');
const ttsTopP = $('#ttsTopP');
const ttsMaxTokens = $('#ttsMaxTokens');
const ttsRepPenalty = $('#ttsRepPenalty');
const ttsRefAudioField = $('#ttsRefAudioField');
const ttsRefAudioInput = $('#ttsRefAudioInput');
const ttsRefAudioPick = $('#ttsRefAudioPick');
const ttsRefAudioMeta = $('#ttsRefAudioMeta');
const ttsRefAudioName = $('#ttsRefAudioName');
const ttsRefAudioClear = $('#ttsRefAudioClear');
const ttsRefTextField = $('#ttsRefTextField');
const ttsRefText = $('#ttsRefText');
const ttsSynthesize = $('#ttsSynthesize');
const ttsActivate = $('#ttsActivate');
const ttsAudio = $('#ttsAudio');
const ttsDownload = $('#ttsDownload');
const ttsResultMeta = $('#ttsResultMeta');
const ttsSlot = $('#ttsSlot');
const ttsCapability = $('#ttsCapability');
const ttsLangs = $('#ttsLangs');

const ENGINE_ALIAS = { qwen: 'Qwen', qwendesign: 'QwenDesign', omnivoice: 'OmniVoice' };

const state = {
    engine: 'Qwen',
    capabilities: {},
    refAudio: null,
    languagesLoaded: false,
    audioBase64: '',
    busy: false,
};

function capability() {
    return state.capabilities[state.engine] || null;
}

function setFieldVisible(element, visible) {
    element.classList.toggle('hidden', !visible);
}

function applyCapability() {
    const cap = capability();
    const supports = {
        lang: Boolean(cap?.lang),
        instruct: Boolean(cap?.instruct),
        seed: Boolean(cap?.seed),
        postproc: Boolean(cap?.postproc_toggle),
        sampling: Boolean(cap?.sampling),
        refAudio: Boolean(cap?.ref_audio_clone),
        refText: Boolean(cap?.ref_text),
    };

    setFieldVisible(ttsLangField, supports.lang);
    setFieldVisible(ttsInstructField, supports.instruct);
    setFieldVisible(ttsSeedField, supports.seed);
    setFieldVisible(ttsPostprocField, supports.postproc);
    setFieldVisible(ttsSampling, supports.sampling);
    setFieldVisible(ttsRefAudioField, supports.refAudio);
    setFieldVisible(ttsRefTextField, supports.refText);

    ttsInstruct.placeholder = state.engine === 'QwenDesign'
        ? '必填：如「温柔的女声，语速偏慢」'
        : '如：女声, 温柔';
    ttsRefAudioField.querySelector('.field-label').textContent = supports.refText
        ? '参考音频 + 转写（声音克隆）'
        : '参考音频（声音克隆）';

    if (!supports.refAudio) state.refAudio = null;
    renderRefAudio();

    if (state.engine === 'OmniVoice') {
        loadLanguages();
    }
    renderCapability();
}

function renderCapability() {
    const cap = capability();
    if (!cap) {
        ttsCapability.textContent = '能力矩阵尚未加载';
        return;
    }
    const flags = [
        ['参考音频克隆', cap.ref_audio_clone],
        ['参考文本', cap.ref_text],
        ['语言提示', cap.lang],
        ['音色指令', cap.instruct],
        ['随机种子', cap.seed],
        ['采样控制', cap.sampling],
        ['后处理开关', cap.postproc_toggle],
        ['合成缓存', cap.synth_cache],
    ];
    ttsCapability.innerHTML = '';
    const label = document.createElement('div');
    label.className = 'capability-label';
    label.textContent = cap.label || cap.engine;
    ttsCapability.append(label);

    const list = document.createElement('div');
    list.className = 'capability-flags';
    for (const [name, enabled] of flags) {
        const tag = document.createElement('span');
        tag.className = `flag ${enabled ? 'on' : 'off'}`;
        tag.textContent = `${enabled ? '✓' : '—'} ${name}`;
        list.append(tag);
    }
    ttsCapability.append(list);

    const rate = document.createElement('div');
    rate.className = 'muted';
    rate.textContent = `输出采样率：${cap.sample_rate || '—'} Hz`;
    ttsCapability.append(rate);
}

function renderSlot(slot) {
    if (!slot) {
        ttsSlot.textContent = '暂无槽位信息';
        return;
    }
    ttsSlot.innerHTML = '';
    const rows = [
        ['在位引擎', slot.engine || '空槽'],
        ['状态', slot.state || '—'],
        ['默认引擎', slot.default_engine || '—'],
        ['切换次数', slot.switch_count ?? '—'],
    ];
    if (slot.version) rows.push(['构建版本', slot.version]);
    for (const [key, value] of rows) {
        const row = document.createElement('div');
        row.className = 'status-row';
        const k = document.createElement('span');
        k.textContent = key;
        const v = document.createElement('span');
        v.textContent = String(value);
        row.append(k, v);
        ttsSlot.append(row);
    }
}

async function refreshSlot() {
    try {
        const data = await studio.tts.status();
        renderSlot(data?.slot);
    } catch (error) {
        ttsSlot.textContent = `槽位读取失败：${error.message}`;
    }
}

function renderRefAudio() {
    if (!state.refAudio) {
        ttsRefAudioMeta.classList.add('hidden');
        ttsRefAudioPick.classList.remove('hidden');
        ttsRefAudioName.textContent = '未选择';
        return;
    }
    ttsRefAudioName.textContent = state.refAudio.name;
    ttsRefAudioPick.classList.add('hidden');
    ttsRefAudioMeta.classList.remove('hidden');
}

async function acceptRefAudio(file) {
    if (!file) return;
    if (!/\.wav$/i.test(file.name) && file.type !== 'audio/wav') {
        showToast('参考音频仅支持 WAV 格式', 'error');
        return;
    }
    try {
        const dataUrl = await readFileAsDataUrl(file);
        state.refAudio = { dataUrl, name: file.name };
        renderRefAudio();
        showToast('参考音频已就绪', 'success');
    } catch (error) {
        showToast(error.message, 'error');
    }
}

async function loadLanguages() {
    if (state.languagesLoaded) return;
    try {
        const data = await studio.tts.languages();
        const languages = Array.isArray(data?.languages) ? data.languages : [];
        ttsLangs.innerHTML = '';
        if (!languages.length) {
            ttsLangs.innerHTML = '<span class="muted">引擎未返回语言列表</span>';
            return;
        }
        ttsLang.innerHTML = '<option value="">自动识别</option>';
        for (const language of languages) {
            const option = document.createElement('option');
            option.value = language.id;
            option.textContent = `${language.name} (${language.id})`;
            ttsLang.append(option);

            const tag = document.createElement('span');
            tag.className = 'lang-tag';
            tag.textContent = `${language.name} (${language.id})`;
            ttsLangs.append(tag);
        }
        ttsLang.value = 'zh';
        state.languagesLoaded = true;
    } catch (error) {
        ttsLangs.textContent = `语言列表加载失败：${error.message}`;
    }
}

function numericValue(input) {
    const raw = input.value.trim();
    if (!raw) return undefined;
    const value = Number(raw);
    return Number.isFinite(value) ? value : undefined;
}

async function synthesize() {
    if (state.busy) return;
    const text = ttsText.value.trim();
    if (!text) {
        showToast('请输入要合成的文本', 'error');
        ttsText.focus();
        return;
    }

    const cap = capability();
    if (state.engine === 'QwenDesign' && !ttsInstruct.value.trim()) {
        showToast('QwenDesign 需要填写音色 / 指令', 'error');
        ttsInstruct.focus();
        return;
    }
    if (cap?.ref_text && state.refAudio && !ttsRefText.value.trim()) {
        showToast('声音克隆需要填写参考音频的转写文本', 'error');
        ttsRefText.focus();
        return;
    }

    const body = { text, engine: state.engine };
    if (cap?.lang && ttsLang.value) body.lang = ttsLang.value;
    if (cap?.instruct && ttsInstruct.value.trim()) body.instruct = ttsInstruct.value.trim();
    if (cap?.seed) {
        const seed = numericValue(ttsSeed);
        if (seed !== undefined) body.seed = seed;
    }
    if (cap?.postproc_toggle) body.disable_postproc = !ttsPostproc.checked;
    if (cap?.ref_audio_clone && state.refAudio) {
        body.ref_audio_data = state.refAudio.dataUrl;
        if (cap?.ref_text) body.ref_text = ttsRefText.value.trim();
    }
    if (cap?.sampling) {
        const sampling = {
            temperature: numericValue(ttsTemperature),
            top_k: numericValue(ttsTopK),
            top_p: numericValue(ttsTopP),
            max_tokens: numericValue(ttsMaxTokens),
            repetition_penalty: numericValue(ttsRepPenalty),
        };
        for (const [key, value] of Object.entries(sampling)) {
            if (value !== undefined) body[key] = value;
        }
    }

    state.busy = true;
    setBusy(ttsSynthesize, true, '合成中');
    ttsResultMeta.textContent = '合成中，首次运行需要预热…';

    const startedAt = performance.now();
    try {
        const data = await studio.tts.synthesize(body);
        if (!data?.success || !data.audio) {
            throw new Error(data?.error || `响应中没有音频：\n${JSON.stringify(data, null, 2)}`);
        }
        state.audioBase64 = data.audio;
        const blob = base64ToBlob(data.audio, 'audio/wav');
        ttsAudio.src = URL.createObjectURL(blob);
        ttsAudio.play().catch(() => {});
        ttsDownload.disabled = false;

        const elapsed = data.elapsed_ms ?? performance.now() - startedAt;
        ttsResultMeta.textContent = [
            data.engine || state.engine,
            data.voice ? `音色：${data.voice}` : '',
            data.sample_rate ? `${data.sample_rate} Hz` : '',
            `${Math.round(elapsed)} ms`,
        ].filter(Boolean).join(' · ');
        showToast('合成完成', 'success');
        refreshSlot();
    } catch (error) {
        ttsResultMeta.textContent = '合成失败';
        showToast(`合成失败：${error.message}`, 'error');
    } finally {
        state.busy = false;
        setBusy(ttsSynthesize, false);
    }
}

async function activate() {
    setBusy(ttsActivate, true, '激活中');
    try {
        const data = await studio.tts.activate(state.engine);
        renderSlot(data?.slot);
        showToast(`${state.engine} 引擎已激活`, 'success');
    } catch (error) {
        showToast(`激活失败：${error.message}`, 'error');
    } finally {
        setBusy(ttsActivate, false);
    }
}

function selectEngine(engine) {
    state.engine = engine;
    $$('.mode-btn', ttsEngine).forEach((button) => {
        button.classList.toggle('active', button.dataset.engine === engine);
    });
    applyCapability();
}

export async function initTts() {
    $$('.mode-btn', ttsEngine).forEach((button) => {
        button.addEventListener('click', () => selectEngine(button.dataset.engine));
    });

    ttsSynthesize.addEventListener('click', synthesize);
    ttsActivate.addEventListener('click', activate);
    ttsRefAudioPick.addEventListener('click', () => ttsRefAudioInput.click());
    ttsRefAudioInput.addEventListener('change', () => {
        acceptRefAudio(ttsRefAudioInput.files[0]);
        ttsRefAudioInput.value = '';
    });
    ttsRefAudioClear.addEventListener('click', () => {
        state.refAudio = null;
        renderRefAudio();
    });

    ['dragover', 'dragleave', 'drop'].forEach((eventName) => {
        ttsRefAudioPick.addEventListener(eventName, (event) => {
            event.preventDefault();
            ttsRefAudioPick.classList.toggle('dragover', eventName === 'dragover');
            if (eventName === 'drop') acceptRefAudio(event.dataTransfer.files[0]);
        });
    });

    ttsDownload.addEventListener('click', () => {
        if (!state.audioBase64) return;
        downloadBlob(base64ToBlob(state.audioBase64, 'audio/wav'), `selenode_tts_${Date.now()}.wav`);
    });

    try {
        const data = await studio.tts.capabilities();
        state.capabilities = {};
        for (const capabilityItem of data?.engines || []) {
            state.capabilities[capabilityItem.engine] = capabilityItem;
        }
        const defaultEngine = ENGINE_ALIAS[String(data?.default_engine || '').toLowerCase()];
        if (defaultEngine && state.capabilities[defaultEngine]) {
            selectEngine(defaultEngine);
        } else {
            applyCapability();
        }
    } catch (error) {
        ttsCapability.textContent = `能力矩阵加载失败：${error.message}`;
        applyCapability();
    }

    refreshSlot();
}
