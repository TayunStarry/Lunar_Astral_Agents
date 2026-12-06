/**
 * 星月智能 · 记忆库 — 通用应答与记忆精简
 *
 * 图片描述交给「通用应答」：前端组织 messages，经 /agent/chat/completions 入队，
 * 由后勤 Tick 在模型空闲时处理。
 * 超长文本精简走后端记忆库端点 /memory/condense：提示词、模型调用与长度校验
 * 都在后端完成，前端只提交原文与字符上限。
 */

const CHAT_ENDPOINT = '/agent/chat/completions';
const CONDENSE_ENDPOINT = '/memory/condense';

const IMAGE_SYSTEM_PROMPT = [
    '你是记忆库的图片描述助手。观察图片，输出一段客观、可直接用于向量检索的中文描述。',
    '写清画面主体、关键细节与能看清的文字；只写看得见的事实，不写空泛评价，不编造。',
    '只输出描述本身，不要标题、分点、解释或前后缀。',
].join('');

async function generalRespond(payload) {
    let response;
    try {
        response = await fetch(CHAT_ENDPOINT, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(payload),
        });
    } catch (error) {
        throw new Error(`无法连接通用应答：${error.message}`);
    }
    let body = null;
    try {
        body = await response.json();
    } catch {
        body = null;
    }
    if (!response.ok || body?.error) {
        const message = body?.error?.message || `通用应答失败（HTTP ${response.status}）`;
        throw new Error(message);
    }
    const content = body?.choices?.[0]?.message?.content;
    const text = Array.isArray(content)
        ? content.map((part) => part?.text || '').join('')
        : String(content || '');
    const trimmed = text.trim();
    if (!trimmed) throw new Error('通用应答没有返回内容');
    return trimmed;
}

/**
 * 生成图片描述。
 * @param {{url:string, mime?:string, name?:string, guidance?:string}} input
 */
export async function describeImage({ url, mime, name, guidance }) {
    if (!url) throw new Error('图片地址为空，无法生成描述');
    const focus = String(guidance || '').trim();
    const userText = focus
        ? `请按下面的描述方向观察图片，并写一段不超过 512 个字符的中文描述：\n${focus}`
        : '请观察图片，写一段不超过 512 个字符的中文描述。';
    return generalRespond({
        messages: [
            { role: 'system', content: IMAGE_SYSTEM_PROMPT },
            {
                role: 'user',
                content: [
                    { type: 'text', text: userText },
                    {
                        type: 'image_static',
                        image_static: {
                            source: 'client_upload',
                            url,
                            mime: mime || 'image/png',
                            name: name || 'image',
                        },
                    },
                ],
            },
        ],
        temperature: 0.3,
    });
}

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
