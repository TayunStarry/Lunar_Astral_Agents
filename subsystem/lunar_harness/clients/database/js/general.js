/**
 * 星月智能 · 数据库 — 自然语言生成 SQL（通用应答）
 *
 * 前端只组织 messages；推理经 /agent/chat/completions 入队，
 * 生成的 SQL 仅回填到输入框，必须由用户确认后才会执行。
 */

const CHAT_ENDPOINT = '/agent/chat/completions';

const SYSTEM_PROMPT = [
    '你是数据库管理页的 SQL 生成助手。根据用户需求，生成一条可直接执行的 SQLite 语句。',
    '硬性规则：',
    '1. 只输出一条 SQL，不要解释、不要 Markdown 代码块、不要任何前后缀。',
    '2. 只允许 SELECT / INSERT / UPDATE / DELETE；禁止 CREATE、ALTER、DROP、TRUNCATE、VACUUM、ATTACH、PRAGMA 赋值。',
    '3. 禁止多语句；不要使用 WITH 公共表表达式。',
    '4. 只能使用下面列出的表名与列名，不确定时不要臆造字段。',
    '5. UPDATE / DELETE 必须带 WHERE 条件；无法确定条件时只输出：无法生成：<一句话原因>。',
    '6. 字符串用单引号，标识符含空格或特殊字符时用双引号。',
    '7. 查询默认加 LIMIT，修改数据时只影响明确的行。',
].join('\n');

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
        throw new Error(body?.error?.message || `通用应答失败（HTTP ${response.status}）`);
    }
    const content = body?.choices?.[0]?.message?.content;
    const text = Array.isArray(content) ? content.map((part) => part?.text || '').join('') : String(content || '');
    const trimmed = text.trim();
    if (!trimmed) throw new Error('通用应答没有返回内容');
    return trimmed;
}

/** 把表结构整理成模型可读的上下文 */
export function buildSchemaText(schemas) {
    const blocks = [];
    for (const schema of schemas || []) {
        const table = schema?.table || {};
        if (!table.name) continue;
        blocks.push(`${table.type === 'view' ? '视图' : '表'} ${table.name}：`);
        for (const column of schema.columns || []) {
            const flags = [];
            if (column.pk) flags.push('主键');
            if (column.not_null) flags.push('非空');
            if (column.default) flags.push(`默认 ${column.default}`);
            if (column.generated) flags.push('生成列');
            const type = column.type || '未声明类型';
            blocks.push(`  - ${column.name} ${type}${flags.length ? ` ${flags.join(' ')}` : ''}`);
        }
        if (schema.writable === false) {
            blocks.push('  （该对象只读）');
        }
    }
    return blocks.join('\n');
}

/** 自然语言 → 一条 SQL */
export async function generateSQL({ schemas, question }) {
    const prompt = String(question || '').trim();
    if (!prompt) throw new Error('请先描述想执行的操作');
    const schemaText = buildSchemaText(schemas);
    if (!schemaText) throw new Error('当前数据库没有可用的表结构');
    return generalRespond({
        messages: [
            { role: 'system', content: SYSTEM_PROMPT },
            {
                role: 'user',
                content: `当前数据库表结构：\n${schemaText}\n\n用户需求：\n${prompt}`,
            },
        ],
        temperature: 0.2,
    });
}
