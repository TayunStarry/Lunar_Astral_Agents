// runner.js：工作流执行器与全局「运行队列」。
// 画布上唯一渲染进度条的位置是运行队列面板；节点卡片只显示状态文字，绝不重复渲染进度条。
import { NODE_DEFS, esc } from './node-defs.js';

function fmtElapsed(ms) {
  const total = Math.max(0, Math.floor((Number(ms) || 0) / 1000));
  const m = Math.floor(total / 60);
  const s = total % 60;
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
}

export class Runner {
  constructor({ editor, api, hooks = {} }) {
    this.editor = editor;
    this.api = api;
    this.hooks = hooks;
    this.running = false;
    this.jobs = [];
    this.seq = 0;
    this.pollTimer = null;
    this.clockTimer = null;

    this.panel = document.getElementById('queue-panel');
    this.listEl = document.getElementById('queue-list');
    this.emptyEl = document.getElementById('queue-empty');
    this.countEl = document.getElementById('queue-count');
    this.toggleBtn = document.getElementById('queue-toggle');
    this.runAllBtn = document.getElementById('btn-run-all');

    this.toggleBtn?.addEventListener('click', () => {
      const collapsed = this.panel.classList.toggle('collapsed');
      this.toggleBtn.setAttribute('aria-expanded', String(!collapsed));
    });
    this.clockTimer = setInterval(() => {
      if (!this.running) return;
      const now = Date.now();
      for (const job of this.jobs) {
        if (job.status === 'running') job.elapsedMs = now - job.startedAt;
      }
      this.renderQueue();
    }, 400);
    this.renderQueue();
  }

  isRunning() { return this.running; }

  makeTaskId(kind) {
    this.seq += 1;
    return `ui-${kind || 'node'}-${Date.now().toString(36)}-${this.seq.toString(36)}${Math.random().toString(36).slice(2, 6)}`;
  }

  addJob(node, def, taskId) {
    const job = {
      id: taskId,
      nodeId: node.id,
      title: def.title,
      label: (node.data && node.data.name) ? String(node.data.name) : def.title,
      status: 'running',
      progress: 2,
      stage: def.usesTask ? '提交任务…' : '准备执行节点…',
      startedAt: Date.now(),
      elapsedMs: 0,
      error: '',
      source: 'local',
    };
    this.jobs.unshift(job);
    if (this.jobs.length > 16) this.jobs.length = 16;
    // 运行开始自动展开运行队列，让用户始终看到创作进度。
    this.panel.classList.remove('collapsed');
    this.toggleBtn?.setAttribute('aria-expanded', 'true');
    this.renderQueue();
    return job;
  }

  startTaskPolling(job, taskId) {
    let stopped = false;
    let timer = null;
    const poll = async () => {
      if (stopped) return;
      try {
        const data = await this.api.tasks([taskId]);
        const task = Array.isArray(data.tasks) ? data.tasks[0] : null;
        if (task && !stopped) {
          const pct = Number(task.percent);
          if (Number.isFinite(pct) && pct >= 1) job.progress = Math.max(job.progress, Math.min(99, Math.max(1, pct)));
          if (task.stage) job.stage = String(task.stage);
          const em = Number(task.elapsedMs);
          if (Number.isFinite(em) && em >= 0) job.elapsedMs = em;
          if (task.source) job.source = String(task.source);
          this.renderQueue();
        }
      } catch {
        // 轮询失败不打断节点执行；节点自身仍会返回最终结果或错误。
      } finally {
        if (!stopped) timer = setTimeout(poll, 220);
      }
    };
    poll();
    return () => {
      stopped = true;
      if (timer) clearTimeout(timer);
    };
  }

  renderQueue() {
    if (!this.listEl) return;
    const active = this.jobs.filter((j) => j.status === 'running').length;
    this.panel.classList.toggle('busy', active > 0);
    if (this.countEl) {
      if (active > 0) this.countEl.textContent = `运行中 ${active} 项`;
      else if (this.jobs.length) this.countEl.textContent = '最近任务';
      else this.countEl.textContent = '空闲';
    }
    if (this.emptyEl) this.emptyEl.hidden = this.jobs.length > 0;
    const shown = this.jobs.slice(0, 8);
    this.listEl.innerHTML = shown.map((job) => {
      const running = job.status === 'running';
      const done = job.status === 'done';
      const failed = job.status === 'error';
      const pct = running ? Math.max(1, Math.min(99, Math.round(Number(job.progress) || 1)))
        : done ? 100 : Math.max(1, Math.min(99, Math.round(Number(job.progress) || 1)));
      const cls = running ? 'active' : done ? 'ok' : 'err';
      const icon = running ? 'i-clock' : done ? 'i-check' : 'i-alert';
      const statusLine = running ? `${job.source === 'engine' ? '引擎实时阶段' : '任务执行中'}${job.label && job.label !== job.title ? ` · ${job.label}` : ''}`
        : done ? '已完成' : '失败';
      return `<div class="queue-item ${cls}" data-job-id="${esc(job.id)}" data-node-id="${esc(job.nodeId)}">
        <div class="qi-top">
          <div class="qi-title"><svg><use href="#${icon}"/></svg><span>${esc(job.title)}</span></div>
          <span class="qi-percent">${pct}%</span>
        </div>
        <div class="progress-track" role="progressbar" aria-valuemin="0" aria-valuemax="100" aria-valuenow="${pct}"><div class="progress-fill" style="width:${pct}%"></div></div>
        <div class="qi-stage">${esc(job.error || job.stage || '')}</div>
        <div class="qi-meta"><span>${esc(failed ? '运行失败' : statusLine)}</span><span>${fmtElapsed(running ? Date.now() - job.startedAt : job.elapsedMs)}</span></div>
      </div>`;
    }).join('');
    if (failedCount(shown) && !active && this.runAllBtn) this.runAllBtn.disabled = false;
  }

  setRunningUI(running) {
    if (this.runAllBtn) {
      this.runAllBtn.disabled = running;
      const label = this.runAllBtn.querySelector('.btn-label');
      if (label) label.textContent = running ? '运行中…' : '运行全部';
    }
    this.hooks.onRunningChange?.(running);
  }

  topoOrder(subsetIds = null) {
    const allowed = subsetIds ? new Set(subsetIds) : null;
    const nodes = this.editor.state.nodes.filter((n) => !allowed || allowed.has(n.id));
    const ids = nodes.map((n) => n.id);
    const indeg = new Map(ids.map((id) => [id, 0]));
    const outEdges = new Map(ids.map((id) => [id, []]));
    for (const e of this.editor.state.edges) {
      if (!indeg.has(e.from.node) || !indeg.has(e.to.node)) continue;
      outEdges.get(e.from.node).push(e.to.node);
      indeg.set(e.to.node, indeg.get(e.to.node) + 1);
    }
    const queue = ids.filter((id) => indeg.get(id) === 0);
    const order = [];
    while (queue.length) {
      const cur = queue.shift();
      order.push(cur);
      for (const next of outEdges.get(cur)) {
        indeg.set(next, indeg.get(next) - 1);
        if (indeg.get(next) === 0) queue.push(next);
      }
    }
    if (order.length !== ids.length) return null; // 存在环
    return order;
  }

  subgraphOrder(targetId) {
    if (!this.editor.getNode(targetId)) return [];
    const subset = new Set([targetId]);
    const stack = [targetId];
    while (stack.length) {
      const cur = stack.pop();
      for (const e of this.editor.state.edges) {
        if (e.to.node !== cur || subset.has(e.from.node)) continue;
        subset.add(e.from.node);
        stack.push(e.from.node);
      }
    }
    return this.topoOrder([...subset]);
  }

  collectInputs(node, def) {
    const inputs = {};
    for (const port of def.inputs || []) {
      const edge = this.editor.incomingEdge(node.id, port.id);
      if (!edge) continue;
      const src = this.editor.getNode(edge.from.node);
      if (!src || !src.result || !src.result.outputs) continue;
      const value = src.result.outputs[edge.from.port];
      if (value !== undefined && value !== null) inputs[port.id] = value;
    }
    return inputs;
  }

  async executeNode(node, def) {
    const taskId = this.makeTaskId(def.taskKind || node.type.replace('.', '-'));
    const job = this.addJob(node, def, taskId);
    this.editor.setNodeRunning(node.id);
    const stopPoll = def.usesTask ? this.startTaskPolling(job, taskId) : () => {};
    if (!def.usesTask) {
      job.progress = 30;
      job.stage = '执行节点逻辑…';
      this.renderQueue();
    }
    const inputs = this.collectInputs(node, def);
    const ctx = this.hooks.buildContext ? this.hooks.buildContext({ editor: this.editor, api: this.api, node, def, taskId, job, runner: this }) : { api: this.api, taskId };
    ctx.taskId = taskId;
    try {
      const result = await def.execute(ctx, node, inputs);
      stopPoll();
      if (!result || typeof result.outputs !== 'object' || result.outputs === null) {
        throw new Error('节点没有返回有效输出');
      }
      job.progress = 100;
      job.status = 'done';
      job.stage = '完成';
      job.elapsedMs = Date.now() - job.startedAt;
      job.error = '';
      this.editor.setNodeResult(node.id, {
        outputs: result.outputs,
        summary: result.summary || '',
        meta: result.meta || {},
      });
      this.renderQueue();
      return { ok: true };
    } catch (err) {
      stopPoll();
      const msg = err && err.message ? err.message : String(err);
      job.status = 'error';
      job.error = msg;
      job.stage = '失败';
      job.elapsedMs = Date.now() - job.startedAt;
      this.editor.setNodeError(node.id, msg);
      this.renderQueue();
      this.hooks.onToast?.(`${def.title} 失败：${msg}`, 'error');
      return { ok: false, error: msg };
    }
  }

  async run(targetNodeId = null) {
    if (this.running) {
      this.hooks.onToast?.('已有工作流正在运行，请等待当前任务完成', 'info');
      return false;
    }
    let order;
    if (targetNodeId) {
      order = this.subgraphOrder(targetNodeId);
    } else {
      order = this.topoOrder();
    }
    if (order === null) {
      this.hooks.onToast?.('工作流存在循环连线，无法确定运行顺序', 'error');
      return false;
    }
    if (!order.length) {
      this.hooks.onToast?.('画布上还没有节点，请先添加节点或选择模板', 'info');
      return false;
    }
    this.running = true;
    this.setRunningUI(true);
    try {
      for (const id of order) {
        const node = this.editor.getNode(id);
        if (!node) continue;
        const def = NODE_DEFS[node.type];
        if (!def) continue;
        const outcome = await this.executeNode(node, def);
        if (!outcome.ok) break;
      }
    } finally {
      this.running = false;
      this.setRunningUI(false);
      this.renderQueue();
    }
    return true;
  }
}

function failedCount(jobs) {
  return jobs.filter((j) => j.status === 'error').length;
}