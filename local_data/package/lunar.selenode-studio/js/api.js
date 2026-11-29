// ===== 统一推理接口客户端 =====
// 所有面板与「函数调用」共享同一入口：统一记录请求活动、统一错误消息。

import {
    base64ToBlob,
    copyText,
    cosineSimilarity,
    dataUrlToBase64,
    downloadBase64,
    downloadDataUrl,
    readFileAsDataUrl,
    vectorNorm,
} from './shared.js';

const activityListeners = new Set();

export function onActivity(handler) {
    activityListeners.add(handler);
    return () => activityListeners.delete(handler);
}

function emitActivity(entry) {
    for (const handler of activityListeners) {
        try {
            handler(entry);
        } catch (error) {
            console.warn('活动监听器执行失败', error);
        }
    }
}

function extractErrorMessage(data, status) {
    if (data === null || data === undefined || data === '') {
        return `HTTP ${status}`;
    }
    if (typeof data === 'string') return data;
    if (data.error) {
        if (typeof data.error === 'string') return data.error;
        if (typeof data.error.message === 'string') return data.error.message;
        return JSON.stringify(data.error);
    }
    if (typeof data.message === 'string') return data.message;
    return `HTTP ${status}`;
}

export async function request(path, options = {}) {
    const { method = 'GET', body, signal } = options;
    const init = { method, signal };
    if (body !== undefined) {
        init.headers = { 'Content-Type': 'application/json' };
        init.body = JSON.stringify(body);
    }

    const startedAt = performance.now();
    let response;
    let data = null;

    try {
        response = await fetch(path, init);
        const raw = await response.text();
        if (raw) {
            try {
                data = JSON.parse(raw);
            } catch {
                data = raw;
            }
        }
    } catch (error) {
        const message = error && error.message ? error.message : String(error);
        emitActivity({
            method,
            path,
            status: 0,
            ok: false,
            ms: performance.now() - startedAt,
            error: message,
            at: Date.now(),
        });
        throw new Error(message);
    }

    const ms = performance.now() - startedAt;
    const ok = response.ok;
    const errorMessage = ok ? '' : extractErrorMessage(data, response.status);

    emitActivity({
        method,
        path,
        status: response.status,
        ok,
        ms,
        error: errorMessage,
        at: Date.now(),
    });

    if (!ok) {
        const error = new Error(errorMessage);
        error.status = response.status;
        error.payload = data;
        throw error;
    }

    return data;
}

export const studio = {
    request,

    chat(payload) {
        return request('/agent/chat/completions', { method: 'POST', body: payload });
    },

    embed(input) {
        return request('/agent/embeddings', { method: 'POST', body: { input } });
    },

    images: {
        generate(payload) {
            return request('/agent/images/generations', { method: 'POST', body: payload });
        },
    },

    asr: {
        transcribe({ base64, format, model }) {
            const body = { audio_b64: base64, format };
            if (model) body.model = model;
            return request('/agent/audio/transcriptions', { method: 'POST', body });
        },
    },

    music: {
        generate(payload) {
            return request('/agent/music/generations', { method: 'POST', body: payload });
        },
    },

    align: {
        run({ base64, text }) {
            return request('/agent/audio/alignments', {
                method: 'POST',
                body: { audio_b64: base64, format: 'wav', text },
            });
        },
    },

    separate: {
        run({ base64, name }) {
            return request('/agent/audio/separations', {
                method: 'POST',
                body: { audio_b64: base64, format: 'wav', name },
            });
        },
    },

    models: {
        list() {
            return request('/agent/models');
        },
        load(model) {
            return request('/agent/models/load', { method: 'POST', body: { model } });
        },
        unload(model) {
            return request('/agent/models/unload', { method: 'POST', body: { model } });
        },
    },

    status() {
        return request('/agent/status');
    },

    tts: {
        synthesize(payload) {
            return request('/broadcaster/synthesize', { method: 'POST', body: payload });
        },
        status() {
            return request('/broadcaster/status');
        },
        activate(engine) {
            return request('/broadcaster/activate', { method: 'POST', body: { engine } });
        },
        release() {
            return request('/broadcaster/release', { method: 'POST', body: {} });
        },
        capabilities() {
            return request('/broadcaster/capabilities');
        },
        languages() {
            return request('/broadcaster/omnivoice/languages');
        },
    },

    helpers: {
        readFileAsDataUrl,
        dataUrlToBase64,
        base64ToBlob,
        downloadBase64,
        downloadDataUrl,
        copyText,
        cosineSimilarity,
        vectorNorm,
    },
};
