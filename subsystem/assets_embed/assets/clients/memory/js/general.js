/**
 * 星月智能 · 记忆库 — 超长文本精简
 *
 * 精简走后端记忆库端点 /memory/condense：提示词、模型调用与长度校验
 * 都在后端完成，前端只提交原文与字符上限。
 */

const CONDENSE_ENDPOINT = '/memory/condense';

/**
 * 把超长文本精简到指定字符数以内。
 * 精简由后端记忆库端点完成；只返回精简结果，未超限时原样返回。
 */
export async function condenseText(text, limit = 512) {
    const source = String(text || '').trim();
    if (!source) throw new Error('没有可精简的文本');
    let response;
    try {
        response = await fetch(CONDENSE_ENDPOINT, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ text: source, limit }),
        });
    } catch (error) {
        throw new Error(`无法连接记忆精简端点：${error.message}`);
    }
    let payload = null;
    try {
        payload = await response.json();
    } catch {
        payload = null;
    }
    if (!response.ok || (payload && payload.success === false)) {
        const message = payload?.error || `记忆精简失败（HTTP ${response.status}）`;
        throw new Error(message);
    }
    const condensed = String(payload?.data?.text || '').trim();
    if (!condensed) throw new Error('记忆精简没有返回内容');
    return condensed;
}