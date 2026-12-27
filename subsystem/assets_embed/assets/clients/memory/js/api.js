/**
 * 星月智能 · 记忆库 — 后端接口封装
 */

const API_BASE = '/memory';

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
        throw new Error(`无法连接记忆库服务：${error.message}`);
    }
    let payload = null;
    try {
        payload = await response.json();
    } catch {
        payload = null;
    }
    if (!response.ok || (payload && payload.success === false)) {
        const message = payload?.error || `请求失败（HTTP ${response.status}）`;
        throw new Error(message);
    }
    return payload?.data ?? null;
}

export const memoryApi = {
    /** 集合列表 */
    listCollections(signal) {
        return request('/collections', { signal });
    },
    /** 新建集合 */
    createCollection(name) {
        return request('/collections', { method: 'POST', body: { name } });
    },
    /** 删除集合 */
    deleteCollection(name) {
        return request(`/collections?name=${encodeURIComponent(name)}`, { method: 'DELETE' });
    },
    /** 集合内条目 */
    listEntries(collection, signal) {
        return request(`/entries?collection=${encodeURIComponent(collection)}`, { signal });
    },
    /** 新增条目 */
    createEntry({ collection, content, url }) {
        return request('/entries', { method: 'POST', body: { collection, content, url } });
    },
    /** 改写条目（图片条目按图片本体、文本条目按正文重新生成向量） */
    updateEntry({ collection, id, content, url }) {
        return request('/entries', { method: 'PUT', body: { collection, id, content, url } });
    },
    /** 删除条目 */
    deleteEntry(collection, id) {
        return request(`/entries?collection=${encodeURIComponent(collection)}&id=${encodeURIComponent(id)}`, {
            method: 'DELETE',
        });
    },
};
