/**
 * 星月智能 · 数据库 — 后端接口封装
 */

const API_BASE = '/database/api';

async function request(path, { method = 'GET', body, signal } = {}) {
    const options = { method, signal, headers: {} };
    if (body !== undefined) {
        options.headers['Content-Type'] = 'application/json';
        options.body = JSON.stringify(body);
    }
    let response;
    try {
        response = await fetch(`${API_BASE}${path}`, options);
    } catch (error) {
        throw new Error(`无法连接数据库服务：${error.message}`);
    }
    let payload = null;
    try {
        payload = await response.json();
    } catch {
        payload = null;
    }
    if (!response.ok || !payload || payload.ok === false) {
        const message = payload?.error || `请求失败（HTTP ${response.status}）`;
        throw new Error(message);
    }
    return payload;
}

export const databaseApi = {
    /** 数据库文件列表 */
    list(signal) {
        return request('/list', { signal });
    },
    /** 表与视图 */
    tables(dbPath, signal) {
        return request(`/tables?path=${encodeURIComponent(dbPath)}`, { signal });
    },
    /** 单表结构 */
    schema(dbPath, table, signal) {
        return request(`/schema?path=${encodeURIComponent(dbPath)}&table=${encodeURIComponent(table)}`, { signal });
    },
    /** 全库表结构 */
    schemas(dbPath, signal) {
        return request(`/schemas?path=${encodeURIComponent(dbPath)}`, { signal });
    },
    /** 一行数据 */
    rows(dbPath, table, { offset = 0, limit = 100, sort = '', order = 'asc' } = {}, signal) {
        const query = new URLSearchParams({
            path: dbPath,
            table,
            offset: String(offset),
            limit: String(limit),
            sort: sort || '',
            order: order || 'asc',
        });
        return request(`/rows?${query.toString()}`, { signal });
    },
    /** 新增行 */
    createRow(payload) {
        return request('/rows', { method: 'POST', body: payload });
    },
    /** 更新行 */
    updateRow(payload) {
        return request('/rows', { method: 'PUT', body: payload });
    },
    /** 删除行 */
    deleteRow(payload) {
        return request('/rows', { method: 'DELETE', body: payload });
    },
    /** 执行 SQL */
    query(dbPath, sql) {
        return request('/query', { method: 'POST', body: { path: dbPath, sql } });
    },
};
