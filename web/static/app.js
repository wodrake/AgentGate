'use strict';
/* AgentGate Console: dependency-free single page app served at /ui/. */
const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => [...r.querySelectorAll(s)];
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const sleep = ms => new Promise(r => setTimeout(r, ms));
const fmt = (n, d = 0) => Number.isFinite(n) ? n.toLocaleString('zh-CN', { maximumFractionDigits: d, minimumFractionDigits: d }) : '–';
const pct = (a, b) => b > 0 ? fmt(a / b * 100, 1) + '%' : '–';
const NODE_COLORS = { n1: '#38bdf8', n2: '#a78bfa', n3: '#34d399', n4: '#fbbf24', deepseek: '#f472b6', provider: '#f472b6' };
const nodeColor = n => NODE_COLORS[n] || '#22d3ee';
const STRATEGY_COLORS = { round_robin: '#f472b6', least_conn: '#fbbf24', prefix_hash: '#22d3ee' };
const STRATEGY_NAMES = { round_robin: '轮询 round_robin', least_conn: '最少连接 least_conn', prefix_hash: '前缀哈希 prefix_hash' };

/* ---------------- credentials ---------------- */
const creds = Object.assign({ reader: 'demo-reader', writer: 'demo-writer', admin: 'local-admin' },
  JSON.parse(sessionStorage.getItem('ag.creds') || '{}'));
const keyOf = tenant => creds[tenant] || tenant;
$('#openKeys').onclick = () => {
  for (const k of ['reader', 'writer', 'admin']) $('#key-' + k).value = creds[k];
  $('#keys').showModal();
};
$('#key-save').onclick = () => {
  for (const k of ['reader', 'writer', 'admin']) creds[k] = $('#key-' + k).value.trim();
  sessionStorage.setItem('ag.creds', JSON.stringify(creds));
  if(location.hash==='#identity') loadIAM();
  toast('凭据已保存');
};

function toast(msg, bad = false) {
  const t = $('#toast');
  t.textContent = msg;
  t.className = 'toast' + (bad ? ' bad' : '');
  t.hidden = false;
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => (t.hidden = true), 3200);
}

/* ---------------- tabs ---------------- */
const TABS = ['overview', 'playground', 'lab', 'mcp', 'quota', 'config', 'identity', 'bench'];
function showTab() {
  let tab = location.hash.slice(1);
  if (!TABS.includes(tab)) tab = 'overview';
  $$('.tab').forEach(s => (s.hidden = s.id !== 'tab-' + tab));
  $$('#nav a').forEach(a => a.classList.toggle('on', a.getAttribute('href') === '#' + tab));
  if (tab === 'identity') loadIAM();
  if (tab === 'config') { if (!cfg) loadConfig(); else renderConfig(); }
  if (tab === 'mcp' && !mcpDiscovered) discoverMcp();
  scrollTo(0, 0);
}
addEventListener('hashchange', showTab);

/* ---------------- architecture diagram helpers ---------------- */
function cloneArch(target) {
  const svg = $('#arch').cloneNode(true);
  svg.removeAttribute('id');
  svg.classList.add('dim');
  // keep marker references unique per clone
  const id = 'arw-' + Math.random().toString(36).slice(2, 7);
  $('marker', svg).id = id;
  $$('[marker-end]', svg).forEach(p => p.setAttribute('marker-end', `url(#${id})`));
  target.innerHTML = '';
  target.appendChild(svg);
  return svg;
}
function highlight(svg, keys, { bad = false, hit = null } = {}) {
  $$('[data-k]', svg).forEach(e => e.classList.remove('act', 'bad', 'hit'));
  keys.forEach((k, i) => {
    const last = i === keys.length - 1;
    $$(`[data-k="${k}"]`, svg).forEach(e => e.classList.add(bad && last ? 'bad' : 'act'));
  });
  if (hit) $$(`[data-k="${hit}"]`, svg).forEach(e => e.classList.add('hit'));
}

/* ---------------- charts ---------------- */
function hbars(el, entries, empty = '暂无数据') {
  const max = Math.max(0, ...entries.map(e => e[1]));
  if (!entries.length || max === 0) { el.innerHTML = `<p class="empty">${empty}</p>`; return; }
  el.innerHTML = entries.map(([label, v, color, suffix = '']) =>
    `<div class="hb"><span title="${esc(label)}">${esc(label)}</span><div class="hb-track"><div class="hb-fill" style="width:${(v / max * 100).toFixed(1)}%;background:${color}"></div></div><b>${fmt(v, v % 1 ? 1 : 0)}${suffix}</b></div>`).join('');
}
function donut(el, entries, label = '请求') {
  const total = entries.reduce((a, e) => a + e[1], 0);
  const r = 42, C = 2 * Math.PI * r;
  let off = 0, arcs = '';
  for (const [, v, c] of entries) {
    if (!v) continue;
    const len = v / total * C;
    arcs += `<circle r="${r}" cx="60" cy="60" fill="none" stroke="${c}" stroke-width="16" stroke-dasharray="${len} ${C - len}" stroke-dashoffset="${-off}" transform="rotate(-90 60 60)"/>`;
    off += len;
  }
  el.innerHTML = `<svg viewBox="0 0 120 120" class="donut"><circle r="${r}" cx="60" cy="60" fill="none" stroke="#1b2640" stroke-width="16"/>${arcs}
    <text x="60" y="62" text-anchor="middle" class="dn-v">${fmt(total)}</text><text x="60" y="78" text-anchor="middle" class="dn-l">${label}</text></svg>
    <ul class="legend">${entries.map(([l, v, c]) => `<li><i style="background:${c}"></i>${esc(l)}<b>${fmt(v)}</b></li>`).join('')}</ul>`;
}
function spark(svg, data) {
  const w = 300, h = 80;
  if (data.length < 2) { svg.innerHTML = ''; return; }
  const max = Math.max(1, ...data);
  const pts = data.map((v, i) => `${(i / (data.length - 1) * w).toFixed(1)},${(h - 4 - v / max * (h - 12)).toFixed(1)}`).join(' ');
  svg.innerHTML = `<defs><linearGradient id="sg" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#22d3ee" stop-opacity=".45"/><stop offset="1" stop-color="#22d3ee" stop-opacity="0"/></linearGradient></defs>
    <polygon points="0,${h} ${pts} ${w},${h}" fill="url(#sg)"/><polyline points="${pts}" fill="none" stroke="#22d3ee" stroke-width="2" vector-effect="non-scaling-stroke"/>`;
}

/* ---------------- Prometheus metrics ---------------- */
function parseProm(text) {
  const out = [];
  for (const line of text.split('\n')) {
    if (!line || line[0] === '#') continue;
    const m = line.match(/^([a-zA-Z_:][\w:]*)(?:\{(.*)\})?\s+(\S+)/);
    if (!m) continue;
    const labels = {};
    if (m[2]) m[2].replace(/(\w+)="((?:[^"\\]|\\.)*)"/g, (_, k, v) => (labels[k] = v));
    out.push({ name: m[1], labels, value: parseFloat(m[3]) });
  }
  return out;
}
const msum = (ms, name, f = () => true) => ms.filter(x => x.name === name && f(x.labels)).reduce((a, x) => a + x.value, 0);
function mgroup(ms, name, label) {
  const o = {};
  for (const m of ms) if (m.name === name) { const k = m.labels[label] ?? ''; o[k] = (o[k] || 0) + m.value; }
  return o;
}
function histQuantile(ms, name, q) {
  const b = {};
  for (const m of ms) if (m.name === name + '_bucket') b[m.labels.le] = (b[m.labels.le] || 0) + m.value;
  const arr = Object.entries(b).map(([k, v]) => [k === '+Inf' ? Infinity : +k, v]).sort((x, y) => x[0] - y[0]);
  const total = b['+Inf'] || 0;
  if (!total) return null;
  for (const [le, v] of arr) if (v >= q * total) return le;
  return null;
}

const rates = [];
let prevTotal = null, lastMetrics = [];
const POLL_MS = 3000;
async function pollMetrics() {
  let ms;
  try { ms = parseProm(await (await fetch('/metrics', { cache: 'no-store' })).text()); } catch { return; }
  lastMetrics = ms;
  const total = msum(ms, 'agentgate_llm_requests_total');
  const byCache = mgroup(ms, 'agentgate_llm_requests_total', 'cache_status');
  const byStatus = mgroup(ms, 'agentgate_llm_requests_total', 'status');
  const exact = byCache['HIT-EXACT'] || 0, sem = byCache['HIT-SEMANTIC'] || 0;
  const pfx = mgroup(ms, 'agentgate_prefix_cache_hits_total', 'result');
  const tok = mgroup(ms, 'agentgate_llm_tokens_total', 'direction');
  const rej = mgroup(ms, 'agentgate_quota_rejections_total', 'reason');
  const mcp = mgroup(ms, 'agentgate_mcp_calls_total', 'decision');
  const ovSum = msum(ms, 'agentgate_gateway_overhead_seconds_sum'), ovCnt = msum(ms, 'agentgate_gateway_overhead_seconds_count');
  const p99 = histQuantile(ms, 'agentgate_gateway_overhead_seconds', 0.99);
  const up = mgroup(ms, 'agentgate_llm_ttft_seconds_count', 'upstream');

  $('#k-req').textContent = fmt(total);
  $('#k-req-s').textContent = `200: ${fmt(byStatus['200'] || 0)} · 其他: ${fmt(total - (byStatus['200'] || 0))}`;
  $('#k-cache').textContent = pct(exact + sem, total);
  $('#k-cache-s').textContent = `精确 ${fmt(exact)} · 语义 ${fmt(sem)}`;
  const ph = pfx.hit || 0, pm = pfx.miss || 0;
  $('#k-prefix').textContent = pct(ph, ph + pm);
  $('#k-prefix-s').textContent = `命中 ${fmt(ph)} / ${fmt(ph + pm)} 次上游调用`;
  $('#k-tokens').textContent = fmt((tok.prompt || 0) + (tok.completion || 0));
  $('#k-tokens-s').textContent = `输入 ${fmt(tok.prompt || 0)} · 输出 ${fmt(tok.completion || 0)}`;
  $('#k-overhead').textContent = ovCnt ? fmt(ovSum / ovCnt * 1000, 2) + ' ms' : '–';
  $('#k-overhead-s').textContent = p99 == null ? '首块前平均开销' : `平均值 · P99 ≤ ${p99 === Infinity ? '>60 s' : fmt(p99 * 1000, 2) + ' ms'}`;
  $('#k-sse').textContent = fmt(msum(ms, 'agentgate_active_sse_connections'));
  const rejTotal = Object.values(rej).reduce((a, b) => a + b, 0);
  $('#k-reject').textContent = fmt(rejTotal);
  $('#k-reject-s').textContent = Object.entries(rej).map(([k, v]) => `${k} ${fmt(v)}`).join(' · ') || '尚无拒绝';
  $('#k-mcp').textContent = fmt(Object.values(mcp).reduce((a, b) => a + b, 0));
  $('#k-mcp-s').textContent = `放行 ${fmt(mcp.ALLOWED || 0)} · 拒绝 ${fmt(mcp.DENIED_RBAC || 0)} · 限流 ${fmt(mcp.RATE_LIMITED || 0)}`;

  if (prevTotal !== null) rates.push(Math.max(0, (total - prevTotal) / (POLL_MS / 1000)));
  prevTotal = total;
  if (rates.length > 60) rates.shift();
  spark($('#spark'), rates);
  $('#sparkNow').textContent = `当前 ${fmt(rates.at(-1) ?? 0, 2)} 次/秒 · 峰值 ${fmt(Math.max(0, ...rates), 2)} 次/秒`;
  const cacheColors = { BYPASS: '#64748b', MISS: '#38bdf8', 'HIT-EXACT': '#34d399', 'HIT-SEMANTIC': '#a78bfa' };
  donut($('#donut'), Object.entries(byCache).sort((a, b) => b[1] - a[1]).map(([k, v]) => [k, v, cacheColors[k] || '#94a3b8']));
  hbars($('#upBars'), Object.entries(up).sort().map(([k, v]) => [k, v, nodeColor(k)]), '发送一次 bypass 请求后显示');
  const decisionColors = { ALLOWED: '#34d399', DENIED_RBAC: '#f87171', RATE_LIMITED: '#fbbf24', ERROR: '#94a3b8' };
  const byToolDecision = {};
  for (const m of ms) if (m.name === 'agentgate_mcp_calls_total') {
    const k = `${m.labels.tenant} · ${m.labels.tool} · ${m.labels.decision}`;
    byToolDecision[k] = [k, (byToolDecision[k]?.[1] || 0) + m.value, decisionColors[m.labels.decision] || '#94a3b8'];
  }
  hbars($('#mcp-metrics'), Object.values(byToolDecision).sort((a, b) => b[1] - a[1]), '尚无 MCP 调用');
  const reasonColors = { rpm: '#fbbf24', tpm: '#f472b6', sse: '#38bdf8', session_budget_exceeded: '#f87171' };
  const byTenantReason = [];
  for (const m of ms) if (m.name === 'agentgate_quota_rejections_total')
    byTenantReason.push([`${m.labels.tenant} · ${m.labels.reason}`, m.value, reasonColors[m.labels.reason] || '#94a3b8']);
  hbars($('#q-metrics'), byTenantReason, '尚无配额拒绝');
  $('#metricsAt').textContent = '每 3 秒刷新 · ' + new Date().toLocaleTimeString('zh-CN');
}

async function pollHealth() {
  const el = $('#health');
  try {
    const r = await fetch('/health', { cache: 'no-store' });
    const ok = r.ok && (await r.json()).ok;
    el.className = 'pill ' + (ok ? 'ok' : 'bad');
    el.textContent = ok ? '网关在线' : '网关异常';
  } catch {
    el.className = 'pill bad';
    el.textContent = '无法连接';
  }
}

/* ---------------- playground ---------------- */
const pgArch = cloneArch($('#pg-arch'));
const mcpArch = cloneArch($('#mcp-arch'));
const reqLog = [];
$('#pg-newsession').onclick = () => ($('#pg-session').value = 'purchase-' + Math.random().toString(36).slice(2, 7));

function buildChat() {
  const tenant = $('#pg-tenant').value;
  const body = { model: $('#pg-model').value.trim() || 'chat', stream: $('#pg-stream').checked, messages: [] };
  const temp = $('#pg-temp').value;
  if (temp !== '') body.temperature = Number(temp);
  const sys = $('#pg-system').value.trim();
  if (sys) body.messages.push({ role: 'system', content: sys });
  body.messages.push({ role: 'user', content: $('#pg-msg').value });
  const headers = { 'Authorization': 'Bearer ' + keyOf(tenant), 'Content-Type': 'application/json' };
  const session = $('#pg-session').value.trim();
  if (session) headers['X-Session-Id'] = session;
  const cache = $('#pg-cache').value;
  if (cache === 'bypass') headers['X-Cache-Control'] = 'bypass';
  if (cache === 'semantic') headers['X-Cache-Policy'] = 'semantic';
  return { tenant, body, headers, session };
}
function renderCurl() {
  const { body, headers } = buildChat();
  const h = Object.entries(headers).map(([k, v]) => `  -H '${k}: ${v}' \\`).join('\n');
  $('#pg-curl').textContent = `curl -iN ${location.origin}/v1/chat/completions \\\n${h}\n  -d '${JSON.stringify(body)}'`;
}
$$('#tab-playground input, #tab-playground select, #tab-playground textarea').forEach(e => e.addEventListener('input', renderCurl));

function chatPath(status, cache, node) {
  const p = ['agent', 'agent-auth', 'auth'];
  if (status === 401 || status === 403 || status === 400) return { keys: p, bad: true };
  p.push('auth-cache', 'cache');
  if (cache.startsWith('HIT')) return { keys: p.concat('quota-redis', 'redis'), hit: 'cache' };
  p.push('cache-quota', 'quota');
  if (status === 429 || (status === 503 && !node)) return { keys: p, bad: true };
  p.push('quota-redis', 'redis', 'quota-router', 'router');
  if (node) {
    if (['n1', 'n2', 'n3', 'n4'].includes(node)) p.push('router-' + node, node);
    else p.push('router-n1', 'n1');
    p.push('router-audit', 'audit');
  }
  return { keys: p, bad: status >= 400 };
}

async function sendChat() {
  const btn = $('#pg-send');
  btn.disabled = true;
  const { tenant, body, headers, session } = buildChat();
  renderCurl();
  const out = $('#pg-out'), raw = $('#pg-raw'), status = $('#pg-status');
  out.textContent = '';
  raw.textContent = '';
  status.className = 'pill warn';
  status.textContent = '请求中…';
  const t0 = performance.now();
  let ttfb = null, res, frames = [];
  try {
    res = await fetch('/v1/chat/completions', { method: 'POST', headers, body: JSON.stringify(body) });
    const ctype = res.headers.get('content-type') || '';
    if (res.ok && ctype.includes('event-stream')) {
      const reader = res.body.getReader(), dec = new TextDecoder();
      let buf = '';
      for (;;) {
        const { value, done } = await reader.read();
        if (done) break;
        if (ttfb === null) ttfb = performance.now() - t0;
        buf += dec.decode(value, { stream: true });
        let i;
        while ((i = buf.indexOf('\n')) >= 0) {
          const line = buf.slice(0, i).trim();
          buf = buf.slice(i + 1);
          if (!line.startsWith('data:')) continue;
          const d = line.slice(5).trim();
          frames.push(`+${(performance.now() - t0).toFixed(0)}ms  data: ${d}`);
          if (d === '[DONE]') continue;
          try {
            const j = JSON.parse(d);
            if (j.error) out.textContent += `\n[错误帧] ${j.error.code || j.error.message}`;
            const c = j.choices?.[0]?.delta?.content;
            if (c) out.textContent += c;
          } catch { /* ignore partial */ }
        }
      }
      raw.textContent = frames.join('\n');
    } else {
      const text = await res.text();
      ttfb = performance.now() - t0;
      raw.textContent = text;
      try {
        const j = JSON.parse(text);
        out.textContent = j.choices?.[0]?.message?.content ?? JSON.stringify(j, null, 2);
      } catch { out.textContent = text; }
    }
  } catch (e) {
    status.className = 'pill bad';
    status.textContent = '网络错误';
    out.textContent = String(e);
    btn.disabled = false;
    return;
  }
  const total = performance.now() - t0;
  const h = n => res.headers.get(n) || '';
  const cache = h('X-Cache-Status') || '–', node = h('X-Upstream'), prefix = h('X-Prefix-Cache');
  status.className = 'pill ' + (res.ok ? 'ok' : res.status === 429 ? 'warn' : 'bad');
  status.textContent = `HTTP ${res.status} · ${fmt(total, 0)} ms`;

  const chip = (k, v, cls = '') => v ? `<span class="chip ${cls}"><em>${k}</em><b>${esc(v)}</b></span>` : '';
  $('#pg-chips').innerHTML = [
    chip('X-Cache-Status', cache, cache.startsWith('HIT') ? 'ok' : cache === 'MISS' ? 'acc' : ''),
    chip('X-Upstream', node, 'acc'),
    chip('X-Prefix-Cache', prefix, prefix === 'HIT' ? 'ok' : prefix === 'MISS' ? 'warn' : ''),
    chip('X-Fallback-Count', h('X-Fallback-Count'), h('X-Fallback-Count') > '0' ? 'warn' : ''),
    chip('首字节', ttfb != null ? fmt(ttfb, 1) + ' ms' : ''),
    chip('Retry-After', h('Retry-After'), 'warn'),
    chip('X-Request-Id', h('X-Request-Id').slice(0, 8)),
  ].join('');

  const prep = +h('X-Prepare-Us'), quota = +h('X-Quota-Us'), route = +h('X-Route-Us'), gw = +h('X-Gateway-Us');
  if (gw > 0 && ttfb) {
    const upstream = Math.max(0, ttfb * 1000 - gw);
    const parts = [['读入与准备', prep, '#38bdf8'], ['Redis 准入', quota, '#a78bfa'], ['路由与其余', Math.max(route, 0), '#34d399'], ['上游与网络（客户端估算）', upstream, '#334155']];
    const sumAll = parts.reduce((a, p) => a + p[1], 0) || 1;
    $('#pg-phases').innerHTML = `<div class="phases"><div class="card-h"><h3>首字节耗时拆分</h3><span class="muted">网关自身 ${fmt(gw / 1000, 3)} ms</span></div>
      <div class="phase-bar">${parts.map(p => `<div style="width:${p[1] / sumAll * 100}%;background:${p[2]}" title="${p[0]} ${fmt(p[1] / 1000, 3)} ms"></div>`).join('')}</div>
      <div class="phase-legend">${parts.map(p => `<span><i style="background:${p[2]}"></i>${p[0]} ${fmt(p[1] / 1000, 3)} ms</span>`).join('')}</div></div>`;
  } else {
    $('#pg-phases').innerHTML = cache.startsWith('HIT')
      ? '<p class="muted small" style="margin-top:12px">缓存命中：网关直接回放，未访问上游节点。</p>' : '';
  }
  const path = chatPath(res.status, cache, node);
  highlight(pgArch, path.keys, path);

  reqLog.unshift({ t: new Date().toLocaleTimeString('zh-CN'), tenant, session: session || '–', status: res.status, cache, node: node || '–', prefix: prefix || '–', fb: h('X-Fallback-Count') || '–', gw: gw || '–', ttfb });
  if (reqLog.length > 50) reqLog.pop();
  renderHistory();
  btn.disabled = false;
}
function renderHistory() {
  $('#pg-hist').innerHTML = reqLog.length ? reqLog.map(r => `<tr><td>${r.t}</td><td>${r.tenant}</td><td>${esc(r.session)}</td>
    <td><span class="pill ${r.status === 200 ? 'ok' : r.status === 429 ? 'warn' : 'bad'}">${r.status}</span></td><td>${r.cache}</td>
    <td>${r.node !== '–' ? `<span class="dot" style="background:${nodeColor(r.node)}"></span>` : ''}${r.node}</td><td>${r.prefix}</td><td>${r.fb}</td><td>${r.gw}</td><td>${r.ttfb != null ? fmt(r.ttfb, 1) : '–'}</td></tr>`).join('')
    : '<tr><td colspan="10" class="empty">暂无请求</td></tr>';
}
$('#pg-send').onclick = sendChat;
$('#pg-repeat').onclick = sendChat;
$('#pg-clear').onclick = () => { reqLog.length = 0; renderHistory(); };

/* ---------------- admin config API ---------------- */
async function adminFetch(method, body) {
  const r = await fetch('/admin/config', {
    method, headers: { 'Authorization': 'Bearer ' + creds.admin, 'Content-Type': 'application/json' },
    body: body ? JSON.stringify(body) : undefined, cache: 'no-store',
  });
  const text = await r.text();
  if (!r.ok) {
    let msg = text;
    try { msg = JSON.parse(text).error.message; } catch { /* plain */ }
    throw new Error(`HTTP ${r.status}：${msg}`);
  }
  return text ? JSON.parse(text) : null;
}

/* ---------------- routing lab ---------------- */
const POLICY = '你是企业采购助手，需要遵守以下采购制度：供应商必须通过资质审核；单笔超过五万元的订单需要二级审批；比较报价时同时考虑交期、质保与历史履约率；不得在用户确认前创建、修改或删除订单。';
const shuffle = a => { for (let i = a.length - 1; i > 0; i--) { const j = Math.random() * (i + 1) | 0; [a[i], a[j]] = [a[j], a[i]]; } return a; };
async function pool(items, limit, fn) {
  let next = 0;
  await Promise.all(Array.from({ length: Math.min(limit, items.length) }, async () => {
    while (next < items.length) { const i = next++; await fn(items[i], i); }
  }));
}
function progress(done, total, label) {
  const el = $('#lab-progress');
  el.hidden = false;
  $('div', el).style.width = (done / total * 100) + '%';
  $('span', el).textContent = `${label} · ${done} / ${total}`;
}

async function labRun(strategy, n, turns, conc, useSession, onCell) {
  const nonce = Math.random().toString(36).slice(2, 8);
  const system = POLICY.repeat(12) + ` [实验 ${nonce}]`;
  const convs = Array.from({ length: n }, (_, i) => [
    { role: 'system', content: system },
    { role: 'user', content: `比较供应商 S-${String(i + 1).padStart(3, '0')} 的交期与报价` }]);
  const cells = Array.from({ length: n }, () => Array(turns).fill(null));
  for (let t = 0; t < turns; t++) {
    await pool(shuffle([...Array(n).keys()]), conc, async i => {
      const headers = { 'Authorization': 'Bearer ' + keyOf('reader'), 'Content-Type': 'application/json', 'X-Cache-Control': 'bypass' };
      if (useSession) headers['X-Session-Id'] = `lab-${nonce}-${i}`;
      const t0 = performance.now();
      let cell = { ok: false };
      try {
        const res = await fetch('/v1/chat/completions', { method: 'POST', headers, body: JSON.stringify({ model: 'chat', messages: convs[i], max_tokens: 32 }) });
        await res.text();
        cell = { ok: res.ok, status: res.status, node: res.headers.get('X-Upstream'), hit: res.headers.get('X-Prefix-Cache') === 'HIT', ms: performance.now() - t0 };
      } catch { /* network error */ }
      cells[i][t] = cell;
      convs[i].push({ role: 'assistant', content: '采购查询完成' }, { role: 'user', content: `把数量调整为 ${(t + 1) * 10} 件后再比较` });
      onCell(cells);
    });
  }
  return { strategy, cells, n, turns };
}
function labStats(r) {
  const flat = r.cells.flat().filter(Boolean);
  const ok = flat.filter(c => c.ok);
  const nodes = {};
  ok.forEach(c => (nodes[c.node] = (nodes[c.node] || 0) + 1));
  return {
    done: flat.length, ok: ok.length, hits: ok.filter(c => c.hit).length,
    mean: ok.length ? ok.reduce((a, c) => a + c.ms, 0) / ok.length : NaN, nodes,
    sticky: r.cells.filter(row => { const s = new Set(row.filter(c => c?.ok).map(c => c.node)); return s.size === 1; }).length,
  };
}
function labCard(r) {
  const s = labStats(r);
  const cells = r.cells.map(row => row.map(c => {
    if (!c) return '<div class="cell pending"></div>';
    if (!c.ok) return `<div class="cell" style="border-color:#f87171;background:rgba(248,113,113,.3)" title="HTTP ${c.status ?? 'ERR'}">✕</div>`;
    const col = nodeColor(c.node);
    return `<div class="cell ${c.hit ? '' : 'miss'}" style="border-color:${col};${c.hit ? `background:${col}` : ''}" title="${c.node} · ${c.hit ? '前缀命中' : '未命中'} · ${fmt(c.ms, 0)} ms">${c.hit ? '' : c.node.slice(1)}</div>`;
  }).join('')).join('');
  return `<div class="card lab-card">
    <div class="card-h"><h3><span class="dot" style="background:${STRATEGY_COLORS[r.strategy]}"></span>${STRATEGY_NAMES[r.strategy] || r.strategy}</h3><span class="muted">${s.done} / ${r.n * r.turns} 请求</span></div>
    <div class="big-row">
      <div><b>${pct(s.hits, s.ok)}</b><span>前缀命中率</span></div>
      <div><b>${fmt(s.mean, 0)}<small style="font-size:14px"> ms</small></b><span>平均响应</span></div>
      <div><b>${s.sticky}/${r.n}</b><span>会话始终同一节点</span></div>
    </div>
    <div class="hbs">${Object.keys(NODE_COLORS).map(k => `<div class="hb"><span>节点 ${k}</span><div class="hb-track"><div class="hb-fill" style="width:${s.ok ? (s.nodes[k] || 0) / s.ok * 100 : 0}%;background:${nodeColor(k)}"></div></div><b>${s.nodes[k] || 0}</b></div>`).join('')}</div>
    <div class="cells" style="grid-template-columns:repeat(${r.turns},1fr)">${cells}</div>
    <div class="cells-axis"><span>每行一个会话 · 每列一轮 →</span><span>第 1–${r.turns} 轮</span></div>
  </div>`;
}
function renderCompare(results) {
  const done = results.filter(r => labStats(r).done === r.n * r.turns);
  if (done.length < 2) { $('#lab-compare').innerHTML = ''; return; }
  const stats = done.map(r => [r.strategy, labStats(r)]);
  $('#lab-compare').innerHTML = `<div class="card"><div class="card-h"><h3>策略对比</h3><span class="muted">相同会话结构，每次实验使用独立前缀，节点缓存互不干扰</span></div><div class="cmp">
    <div><h4 class="muted" style="font-weight:500;margin-bottom:6px">前缀命中率（越高越好）</h4><div id="cmp-hit"></div></div>
    <div><h4 class="muted" style="font-weight:500;margin-bottom:6px">平均响应 ms（越低越好）</h4><div id="cmp-ms"></div></div></div></div>`;
  hbars($('#cmp-hit'), stats.map(([k, s]) => [STRATEGY_NAMES[k], s.ok ? s.hits / s.ok * 100 : 0, STRATEGY_COLORS[k], '%']));
  hbars($('#cmp-ms'), stats.map(([k, s]) => [STRATEGY_NAMES[k], s.mean, STRATEGY_COLORS[k]]));
}
$('#lab-run').onclick = async () => {
  const n = Math.min(60, Math.max(1, +$('#lab-sessions').value || 16));
  const turns = Math.min(12, Math.max(1, +$('#lab-turns').value || 5));
  const conc = Math.min(40, Math.max(1, +$('#lab-conc').value || 8));
  const strategies = $$('input[name=lab-s]:checked').map(i => i.value);
  if (!strategies.length) return toast('请至少选择一种策略', true);
  const btn = $('#lab-run');
  btn.disabled = true;
  let original;
  try { original = await adminFetch('GET'); } catch (e) {
    btn.disabled = false;
    return toast('需要管理令牌才能切换策略：' + e.message, true);
  }
  const results = [];
  const total = strategies.length * n * turns;
  let finished = 0;
  $('#lab-results').innerHTML = '';
  $('#lab-compare').innerHTML = '';
  try {
    for (const s of strategies) {
      await adminFetch('PUT', { ...original, Strategy: s });
      const slot = document.createElement('div');
      $('#lab-results').appendChild(slot);
      const placeholder = { strategy: s, cells: Array.from({ length: n }, () => Array(turns).fill(null)), n, turns };
      slot.innerHTML = labCard(placeholder);
      let last = 0;
      const r = await labRun(s, n, turns, conc, $('#lab-session').checked, cells => {
        finished++;
        progress(finished, total, `正在运行 ${STRATEGY_NAMES[s]}`);
        const now = performance.now();
        if (now - last > 120) { last = now; slot.innerHTML = labCard({ strategy: s, cells, n, turns }); }
      });
      slot.innerHTML = labCard(r);
      results.push(r);
      renderCompare(results);
    }
    progress(total, total, '实验完成，已恢复原策略 ' + original.Strategy);
  } catch (e) {
    toast('实验失败：' + e.message, true);
  } finally {
    try { await adminFetch('PUT', original); } catch (e) { toast('恢复配置失败：' + e.message, true); }
    btn.disabled = false;
    cfg = null;
  }
};

/* ---------------- MCP governance ---------------- */
let mcpTools = ['get_part_price', 'create_purchase_order'];
let mcpDiscovered = false;
const WRITE_RE = /create|delete|update|inbound|outbound|remove|write|cancel/i;
const isWriteTool = name => WRITE_RE.test(name);
const SAMPLE_ARGS = {
  part_search: { name: '制动片' },
  part_page: { current: 1, size: 5 },
  supplier_query: { name: '博世' },
  supplier_page: { current: 1, size: 5 },
  order_page: { current: 1, size: 5 },
  inventory_page: { current: 1, size: 5 },
  inventory_warning: {},
  inventory_check: {},
  order_statistics: {},
  get_part_price: { part: '制动片', contact: '13800006175', email: 'buyer@example.org' },
  create_purchase_order: { part: '制动片', contact: '13800006175', email: 'buyer@example.org' },
};
const sampleArgs = name => SAMPLE_ARGS[name] || {};
async function rpc(tenant, payload) {
  const res = await fetch('/mcp', { method: 'POST', headers: { 'Authorization': 'Bearer ' + keyOf(tenant), 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });
  const text = await res.text();
  let json = null;
  try { json = JSON.parse(text); } catch { /* not json */ }
  return { status: res.status, json, text };
}
function markRedacted(jsonText) {
  return esc(jsonText).replace(/(\d{3}\*{4}\d{4}|\*\*\*)/g, '<mark>$1</mark>');
}
function showMcp(tenant, label, r) {
  const ok = r.status === 200 && !r.json?.error;
  $('#mcp-status').className = 'pill ' + (ok ? 'ok' : r.status === 429 ? 'warn' : 'bad');
  $('#mcp-status').textContent = `${tenant} · ${label} · HTTP ${r.status}${r.json?.error ? ' · ' + r.json.error.code : ''}`;
  $('#mcp-out').innerHTML = markRedacted(r.json ? JSON.stringify(r.json, null, 2) : r.text);
  const keys = ['mcpc', 'mcpc-auth', 'auth', 'auth-rbac', 'rbac'];
  if (r.status === 401) {
    highlight(mcpArch, keys.slice(0, 3), { bad: true });
  } else if (!ok) {
    highlight(mcpArch, keys, { bad: true });
  } else {
    highlight(mcpArch, keys.concat('rbac-mcps', 'mcps', 'mcps-audit', 'audit'));
  }
}
function pickMatrixTools(all) {
  if (all.length <= 6) return all;
  const preferred = ['part_search', 'inventory_warning', 'supplier_page', 'order_page', 'order_create', 'inventory_outbound'];
  const picked = preferred.filter(t => all.includes(t));
  for (const t of all) if (picked.length < 6 && !picked.includes(t)) picked.push(t);
  return picked;
}
function renderMatrix(state = {}) {
  const rows = pickMatrixTools(mcpTools);
  $('#mcp-matrix').innerHTML = rows.map(tool => `<tr><td>${esc(tool)}${isWriteTool(tool) ? '<span class="tag-w">写</span>' : ''}</td>${['reader', 'writer'].map(t => {
    const s = state[t + tool];
    const cls = !s ? '' : s.safe ? 'safe' : s.ok ? 'ok' : 'deny';
    const txt = !s ? '点击调用' : s.safe ? '✓ 已放行（写）' : s.ok ? `✓ 允许 · ${s.status}` : `⛔ 拒绝 · ${s.status}`;
    const tip = s?.safe ? '该写工具已对 writer 开放，自动检查跳过真实写入；点击可手动调用' : (s && !s.ok && s.code ? `HTTP ${s.status} / JSON-RPC ${s.code}` : '');
    return `<td><span class="mx ${cls}" data-t="${t}" data-tool="${esc(tool)}" title="${esc(tip)}">${txt}</span></td>`;
  }).join('')}</tr>`).join('');
}
const matrixState = {};
async function callCell(tenant, tool) {
  const r = await rpc(tenant, { jsonrpc: '2.0', id: Date.now(), method: 'tools/call', params: { name: tool, arguments: sampleArgs(tool) } });
  matrixState[tenant + tool] = { ok: r.status === 200 && !r.json?.error, status: r.status, code: r.json?.error?.code };
  renderMatrix(matrixState);
  showMcp(tenant, tool, r);
}
async function listTools(tenant) {
  const r = await rpc(tenant, { jsonrpc: '2.0', id: 1, method: 'tools/list' });
  const tools = r.json?.result?.tools || [];
  $('#mcp-h-' + tenant).textContent = `${tenant} 可见工具（${tools.length}）`;
  $('#mcp-list-' + tenant).innerHTML = tools.length ? tools.map(t => `<span class="tool" title="${esc(t.description || '')}">${esc(t.name)}</span>`).join('') : `<span class="muted">${r.status === 200 ? '无可见工具' : 'HTTP ' + r.status}</span>`;
  return tools.map(t => t.name);
}
async function discoverMcp() {
  const rTools = await listTools('reader');
  const wTools = await listTools('writer');
  const union = [...new Set([...rTools, ...wTools])];
  if (union.length) {
    mcpTools = union;
    mcpDiscovered = true;
    const isRealErp = union.length > 2;
    $('#mcp-rule-note').textContent = isRealErp
      ? `已发现真实 ERP MCP 共 ${union.length} 个工具：reader 仅可见 ${rTools.length} 个只读工具，writer 可见全部 ${wTools.length} 个工具。自动检查对写工具只验证 reader 拒绝拦截，不向真实 ERP 写入测试数据。`
      : '规则来自配置：reader 允许只读工具并拒绝写操作；writer 允许读写工具。点击单元格可单独调用。';
    renderMatrix(matrixState);
  }
}
$('#mcp-discover').onclick = discoverMcp;
$('#mcp-matrix').addEventListener('click', e => {
  const c = e.target.closest('.mx');
  if (c) callCell(c.dataset.t, c.dataset.tool);
});
$('#mcp-all').onclick = async () => {
  const btn = $('#mcp-all');
  btn.disabled = true;
  try {
    await discoverMcp();
    const isRealErp = mcpTools.length > 2;
    const rows = pickMatrixTools(mcpTools);
    for (const tool of rows) {
      await callCell('reader', tool);
      await sleep(150);
      if (isRealErp && isWriteTool(tool)) {
        matrixState['writer' + tool] = { ok: true, safe: true, status: 200 };
        renderMatrix(matrixState);
      } else {
        await callCell('writer', tool);
        await sleep(150);
      }
    }
    const firstRead = rows.find(t => !isWriteTool(t)) || rows[0];
    if (firstRead) await callCell('reader', firstRead);
    pollMetrics();
  } finally { btn.disabled = false; }
};
function presetPayload(kind) {
  const readTool = mcpTools.find(t => ['part_search', 'inventory_warning', 'get_part_price'].includes(t)) || mcpTools.find(t => !isWriteTool(t)) || 'get_part_price';
  const writeTool = mcpTools.find(t => ['order_create', 'create_purchase_order'].includes(t)) || mcpTools.find(isWriteTool) || 'create_purchase_order';
  return {
    init: { jsonrpc: '2.0', id: 1, method: 'initialize', params: { protocolVersion: '2025-03-26' } },
    list: { jsonrpc: '2.0', id: 2, method: 'tools/list' },
    read: { jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: readTool, arguments: sampleArgs(readTool) } },
    write: { jsonrpc: '2.0', id: 4, method: 'tools/call', params: { name: writeTool, arguments: sampleArgs(writeTool) } },
  }[kind];
}
$$('[data-preset]').forEach(b => (b.onclick = () => ($('#rpc-in').value = JSON.stringify(presetPayload(b.dataset.preset), null, 2))));
$('#rpc-in').value = JSON.stringify(presetPayload('list'), null, 2);
$('#rpc-send').onclick = async () => {
  let payload;
  try { payload = JSON.parse($('#rpc-in').value); } catch { return toast('JSON 格式错误', true); }
  const tenant = $('#rpc-tenant').value;
  const r = await rpc(tenant, payload);
  $('#rpc-out').innerHTML = `<span class="muted">HTTP ${r.status}</span>\n` + markRedacted(r.json ? JSON.stringify(r.json, null, 2) : r.text);
  showMcp(tenant, payload.method, r);
};

/* ---------------- quota burst ---------------- */
$('#q-run').onclick = async () => {
  const tenant = $('#q-tenant').value;
  const count = Math.min(600, Math.max(1, +$('#q-count').value || 150));
  const conc = Math.min(50, Math.max(1, +$('#q-conc').value || 20));
  const btn = $('#q-run');
  btn.disabled = true;
  const grid = $('#q-grid');
  grid.innerHTML = Array.from({ length: count }, () => '<div class="q"></div>').join('');
  const boxes = $$('.q', grid);
  let ok = 0, limited = 0, err = 0, order = 0;
  const reasons = {};
  const body = JSON.stringify({ model: 'chat', temperature: 0, messages: [{ role: 'user', content: '限流演示：查询制动片的标准交期' }] });
  const update = () => {
    $('#q-ok').textContent = ok;
    $('#q-429').textContent = limited;
    $('#q-err').textContent = err;
    $('#q-reason').textContent = Object.entries(reasons).map(([k, v]) => `${k} × ${v}`).join(' · ');
  };
  await pool([...Array(count).keys()], conc, async () => {
    let cls = 'err', title = '';
    try {
      const res = await fetch('/v1/chat/completions', { method: 'POST', headers: { 'Authorization': 'Bearer ' + keyOf(tenant), 'Content-Type': 'application/json' }, body });
      const text = await res.text();
      title = `HTTP ${res.status} · ${res.headers.get('X-Cache-Status') || ''}`;
      if (res.ok) { ok++; cls = 'ok'; } else if (res.status === 429) {
        limited++; cls = 'r429';
        let reason = 'unknown';
        try { reason = JSON.parse(text).error.code; } catch { /* keep */ }
        reasons[reason] = (reasons[reason] || 0) + 1;
        title += ' · ' + reason;
      } else err++;
    } catch { err++; }
    const b = boxes[order++];
    b.className = 'q ' + cls;
    b.title = `#${order} ${title}`;
    update();
  });
  btn.disabled = false;
  pollMetrics();
};

/* ---------------- config center ---------------- */
let cfg = null;
const list = v => (v || []).join(', ');
const unlist = s => s.split(',').map(x => x.trim()).filter(Boolean);
function renderConfig() {
  for (const k of ['Strategy', 'Factor', 'FirstMS', 'TTL', 'Threshold']) $('#cfg-' + k).value = cfg[k];
  $('#cfg-FailOpen').checked = !!cfg.FailOpen;
  $('#cfg-tenants').innerHTML = (cfg.Tenants || []).map((t, i) => `<tr data-i="${i}">
    <td><b>${esc(t.ID)}</b></td>
    <td><input data-f="Models" value="${esc(list(t.Models))}"></td>
    <td><input data-f="Allow" value="${esc(list(t.Allow))}"></td>
    <td><input data-f="Deny" value="${esc(list(t.Deny))}"></td>
    ${['RPM', 'TPM', 'SSE', 'Budget', 'Cost'].map(f => `<td><input data-f="${f}" type="number" min="1" value="${t[f]}"></td>`).join('')}
    <td><input data-f="Inline" type="checkbox" ${t.Inline ? 'checked' : ''}></td></tr>`).join('');
  const nodes = Object.entries(cfg.Nodes || {}).sort();
  $('#cfg-nodes').innerHTML = `<table class="tbl"><thead><tr><th>节点</th><th>上游地址</th><th>单价</th><th>密钥变量</th></tr></thead><tbody>
    ${nodes.map(([id, n]) => `<tr><td><span class="dot" style="background:${nodeColor(id)}"></span>${esc(id)}</td><td>${esc(n.URL)}</td><td>${n.Price}</td><td>${esc(n.KeyEnv || '–')}</td></tr>`).join('')}</tbody></table>
    <div class="kv" style="margin-top:14px">${Object.entries(cfg.Routes || {}).map(([m, tiers]) => `<span>模型 ${esc(m)}</span><div>${tiers.map((tier, i) => `<span class="chip"><em>第 ${i + 1} 层</em><b>${tier.map(esc).join(' · ')}</b></span>`).join(' → ')}</div>`).join('')}</div>`;
  $('#cfg-servers').innerHTML = `<div class="kv">${Object.entries(cfg.Servers || {}).map(([id, s]) => `<span>${esc(id)}</span><div>${esc(s.URL)} ${s.SSE ? '<span class="chip"><b>SSE</b></span>' : '<span class="chip"><b>Streamable HTTP</b></span>'}</div>`).join('')}
    <span>命名空间</span><div>${cfg.Flat ? 'flat：保留原始工具名' : 'server__tool 完整名称'}</div>
    ${Object.entries(cfg.Policies || {}).map(([tool, p]) => `<span>${esc(tool)}</span><div>RPM ${p.RPM} · 超时 ${p.Timeout}s</div>`).join('')}</div>`;
  $('#cfg-raw').value = JSON.stringify(cfg, null, 2);
}
function collectConfig() {
  const c = structuredClone(cfg);
  c.Strategy = $('#cfg-Strategy').value;
  for (const k of ['Factor', 'FirstMS', 'TTL', 'Threshold']) c[k] = Number($('#cfg-' + k).value);
  c.FirstMS = Math.round(c.FirstMS);
  c.TTL = Math.round(c.TTL);
  c.FailOpen = $('#cfg-FailOpen').checked;
  $$('#cfg-tenants tr').forEach(tr => {
    const t = c.Tenants[+tr.dataset.i];
    $$('input', tr).forEach(inp => {
      const f = inp.dataset.f;
      if (inp.type === 'checkbox') t[f] = inp.checked;
      else if (inp.type === 'number') t[f] = Math.round(Number(inp.value));
      else t[f] = unlist(inp.value);
    });
  });
  return c;
}
function syncModelsFromConfig() {
  if (!cfg?.Routes) return;
  const models = Object.keys(cfg.Routes).filter(m => m !== 'embed');
  $('#pg-models').innerHTML = models.map(m => `<option value="${esc(m)}"></option>`).join('');
  if (models.length && !models.includes($('#pg-model').value)) $('#pg-model').value = models[0];
}
async function loadConfig() {
  $('#cfg-msg').textContent = '读取中…';
  try {
    cfg = await adminFetch('GET');
    renderConfig();
    syncModelsFromConfig();
    $('#cfg-msg').textContent = '已读取当前快照 · ' + new Date().toLocaleTimeString('zh-CN');
  } catch (e) {
    $('#cfg-msg').textContent = e.message + '（请在右上角「凭据」中设置管理令牌）';
  }
}
async function applyConfig(c) {
  try {
    await adminFetch('PUT', c);
    toast('配置已校验、持久化并原子替换');
    await loadConfig();
  } catch (e) { toast('应用失败：' + e.message, true); }
}
$('#cfg-load').onclick = loadConfig;
$('#cfg-save').onclick = () => cfg ? applyConfig(collectConfig()) : toast('请先读取配置', true);
$('#cfg-raw-apply').onclick = () => {
  try { applyConfig(JSON.parse($('#cfg-raw').value)); } catch { toast('JSON 格式错误', true); }
};

/* ---------------- benchmark report (static data from BENCHMARK.md) ---------------- */
function benchBars() {
  const real = [
    ['真实 DeepSeek FAQ 缓存 TTFT 均值（ms）', [['MISS 云端', 170.07, '#64748b'], ['L2 ONNX 语义', 8.09, '#a78bfa'], ['L1 Redis 精确', 1.46, '#34d399']], ''],
    ['真实 ERP FastMCP 60 次调用 P50（ms）', [['直连 FastMCP', 61.51, '#64748b'], ['代理 + 审计', 65.04, '#38bdf8'], ['代理 + 内联脱敏', 65.66, '#a78bfa'], ['RBAC 403 拦截', 0.8, '#34d399']], ''],
  ];
  $('#b-real').innerHTML = real.map((g, i) => `<div class="bgroup"><h4>${g[0]}</h4><div id="brl-${i}"></div></div>`).join('');
  real.forEach((g, i) => hbars($('#brl-' + i), g[1].map(e => [...e, g[2]])));

  const groups = [
    ['前缀命中率 %', [['轮询', 54.58, '#f472b6'], ['前缀路由', 86.25, '#22d3ee']], '%'],
    ['平均首块时间 ms', [['轮询', 235.22, '#f472b6'], ['前缀路由', 91.13, '#22d3ee']], ''],
    ['首块前网关开销 P99 ms', [['轮询', 44.39, '#f472b6'], ['前缀路由', 3.39, '#22d3ee']], ''],
  ];
  $('#b-route').innerHTML = groups.map((g, i) => `<div class="bgroup"><h4>${g[0]}</h4><div id="br-${i}"></div></div>`).join('');
  groups.forEach((g, i) => hbars($('#br-' + i), g[1].map(e => [...e, g[2]])));
  const p99 = [
    ['steady 分批 1000 SSE', 2.829, 1.053, 1.038],
    ['burst 突发 1000 SSE', 335.967, 117.679, 27.876],
    ['json 非流式 20 并发', 40.536, 26.427, 2.793],
  ];
  $('#b-p99').innerHTML = p99.map((p, i) => `<div class="bgroup"><h4>${p[0]} · 独立常驻较基线降低 ${fmt((1 - p[3] / p[1]) * 100, 1)}%</h4><div id="bp-${i}"></div></div>`).join('');
  p99.forEach((p, i) => hbars($('#bp-' + i), [['初版同进程', p[1], '#64748b'], ['批量同进程', p[2], '#fbbf24'], ['独立常驻容器', p[3], '#34d399']]));
}

/* ---------------- boot ---------------- */
renderMatrix();
renderCurl();
benchBars();
showTab();
pollHealth();
pollMetrics();
adminFetch('GET').then(c => { cfg = c; syncModelsFromConfig(); }).catch(() => {});
setInterval(pollHealth, 10000);
setInterval(pollMetrics, POLL_MS);
