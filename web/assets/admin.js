// 管理台视图：概览、域名、账号、留痕。
// 只负责渲染与调用 /api/v1/*，不直接接触引擎；所有写入都带同步状态回显。

const esc = (s) => String(s ?? '').replace(/[&<>"']/g, c => ({
  '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
}[c]));

const ICONS = {
  plus: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M12 5v14M5 12h14"/></svg>',
  trash: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M3 6h18M8 6V4h8v2M19 6l-1 14H6L5 6"/></svg>',
  refresh: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M21 12a9 9 0 1 1-3-6.7"/><path d="M21 3v6h-6"/></svg>',
  globe: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7"><circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c2.5 3 2.5 15 0 18M12 3c-2.5 3-2.5 15 0 18"/></svg>',
  key: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round"><circle cx="8" cy="9" r="4"/><path d="m11 12 9 9M17 18l2-2M14 15l2-2"/></svg>',
};

const STATE_LABEL = { synced: '已同步', pending: '待同步', failed: '同步失败' };

function badge(state) {
  const cls = state === 'synced' ? 'ok' : state === 'failed' ? 'bad' : 'wait';
  return `<span class="badge ${cls}">${STATE_LABEL[state] || esc(state)}</span>`;
}

function fmtTime(iso) {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '—';
  const p = (n) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

function fmtSize(bytes) {
  if (!bytes) return '—';
  const gb = bytes / (1024 ** 3);
  return gb >= 1 ? `${gb.toFixed(gb % 1 === 0 ? 0 : 1)} GB` : `${Math.round(bytes / 1048576)} MB`;
}

function empty(title, hint) {
  return `<div class="empty"><div class="empty-mark">${ICONS.globe}</div>
    <div class="empty-title">${esc(title)}</div>
    <div class="empty-hint">${esc(hint)}</div></div>`;
}

/* ---------------- 概览 ---------------- */
export async function renderOverview(root, ctx) {
  root.innerHTML = `<div class="skeleton-grid">
    <div class="sk-card"></div><div class="sk-card"></div><div class="sk-card"></div></div>`;
  let data;
  try {
    data = await ctx.api('/overview');
  } catch (e) {
    root.innerHTML = empty('无法读取概览', e.message);
    return;
  }
  const engineOk = data.engine.reachable;
  root.innerHTML = `
    <section class="page-head">
      <div>
        <h2>概览</h2>
        <p class="sub">控制面 ${esc(data.version)} · 当前登录 ${esc(data.actor)}</p>
      </div>
      <button class="btn ghost" id="ov-refresh">${ICONS.refresh}<span>刷新</span></button>
    </section>
    <div class="cards">
      <div class="card"><div class="k">已登记域名</div><div class="v">${data.domains}</div>
        <div class="t">含待同步项</div></div>
      <div class="card"><div class="k">邮箱账号</div><div class="v">${data.accounts}</div>
        <div class="t">全部域名合计</div></div>
      <div class="card"><div class="k">待同步</div><div class="v">${data.pending_sync}</div>
        <div class="t">${data.pending_sync > 0 ? '可在域名页触发重试' : '登记簿与引擎一致'}</div></div>
      <div class="card"><div class="k">引擎状态</div>
        <div class="v small">${engineOk ? '在线' : '未连接'}</div>
        <div class="t">${data.engine.configured ? `往返 ${data.engine.latency_ms} ms` : '未配置引擎地址'}</div></div>
    </div>
    <section class="hint-block">
      <h3>接下来做什么</h3>
      <ol>
        <li>在「域名」页登记客户域名，拿到需要配置的 MX、SPF、DKIM、DMARC 记录。</li>
        <li>DNS 生效后，在「账号」页开设邮箱，口令至少 10 位且包含三类字符。</li>
        <li>引擎侧若暂时不可达，登记项会保留为「待同步」，恢复后一键重试。</li>
      </ol>
    </section>`;
  root.querySelector('#ov-refresh').addEventListener('click', () => renderOverview(root, ctx));
}

/* ---------------- 域名 ---------------- */
export async function renderDomains(root, ctx) {
  let data;
  try {
    data = await ctx.api('/domains');
  } catch (e) {
    root.innerHTML = empty('无法读取域名列表', e.message);
    return;
  }
  const rows = data.items.map((d) => `
    <tr>
      <td><b>${esc(d.name)}</b></td>
      <td><code>${esc(d.dkim_selector)}</code></td>
      <td>${badge(d.sync_state)}${d.last_error ? `<div class="err">${esc(d.last_error)}</div>` : ''}</td>
      <td class="muted">${fmtTime(d.created_at)}</td>
      <td class="ops">
        <button class="btn tiny" data-verify="${esc(d.name)}">记录</button>
        <button class="btn tiny danger" data-del="${esc(d.name)}">${ICONS.trash}</button>
      </td>
    </tr>`).join('');

  root.innerHTML = `
    <section class="page-head">
      <div>
        <h2>域名</h2>
        <p class="sub">共 ${data.count} 个域名，登记后需在 DNS 侧完成记录配置</p>
      </div>
      <div class="head-ops">
        <button class="btn ghost" id="d-sync">${ICONS.refresh}<span>重试未同步</span></button>
        <button class="btn primary" id="d-new">${ICONS.plus}<span>登记域名</span></button>
      </div>
    </section>
    ${data.count === 0 ? empty('还没有登记域名', '先登记一个客户域名，再开设邮箱账号')
      : `<div class="table-wrap"><table class="grid">
        <thead><tr><th>域名</th><th>DKIM 选择器</th><th>同步状态</th><th>登记时间</th><th>操作</th></tr></thead>
        <tbody>${rows}</tbody></table></div>`}
    <div id="drawer"></div>`;

  root.querySelector('#d-new')?.addEventListener('click', () => domainForm(root, ctx));
  root.querySelector('#d-sync')?.addEventListener('click', async (ev) => {
    const btn = ev.currentTarget;
    btn.disabled = true;
    try {
      const r = await ctx.api('/sync', { method: 'POST' });
      ctx.toast(`重试完成：修复 ${r.repaired} 项，仍失败 ${r.failed} 项`, r.failed ? 'warn' : 'ok');
      renderDomains(root, ctx);
    } catch (e) {
      ctx.toast(e.message, 'bad');
      btn.disabled = false;
    }
  });
  root.querySelectorAll('[data-del]').forEach((b) => {
    b.addEventListener('click', async () => {
      const name = b.dataset.del;
      if (!confirm(`删除域名 ${name}？该域名下的账号必须先删除。`)) return;
      try {
        await ctx.api(`/domains/${encodeURIComponent(name)}`, { method: 'DELETE' });
        ctx.toast('域名已删除', 'ok');
        renderDomains(root, ctx);
      } catch (e) {
        ctx.toast(e.message, 'bad');
      }
    });
  });
  root.querySelectorAll('[data-verify]').forEach((b) => {
    b.addEventListener('click', () => dnsDrawer(root, ctx, b.dataset.verify));
  });
}

function domainForm(root, ctx) {
  const box = root.querySelector('#drawer');
  box.innerHTML = `<div class="drawer-mask"></div>
    <form class="drawer" id="df">
      <h3>登记域名</h3>
      <label class="field"><span>域名</span>
        <input id="df-name" placeholder="example.com" autocomplete="off" required>
        <em>只填域名本身，不要带 www 或协议前缀</em>
      </label>
      <label class="field"><span>DKIM 选择器</span>
        <input id="df-sel" placeholder="im" value="im">
        <em>用于生成 im._domainkey 记录名，通常保持默认</em>
      </label>
      <div class="drawer-ops">
        <button type="button" class="btn ghost" id="df-cancel">取消</button>
        <button type="submit" class="btn primary">登记</button>
      </div>
    </form>`;
  const close = () => { box.innerHTML = ''; };
  box.querySelector('.drawer-mask').addEventListener('click', close);
  box.querySelector('#df-cancel').addEventListener('click', close);
  box.querySelector('#df').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const name = box.querySelector('#df-name').value.trim();
    const selector = box.querySelector('#df-sel').value.trim() || 'im';
    if (!name) return;
    const btn = ev.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      const r = await ctx.api('/domains', {
        method: 'POST',
        body: JSON.stringify({ name, dkim_selector: selector }),
      });
      close();
      ctx.toast(r.sync_state === 'synced' ? '域名已登记并同步到引擎' : '已登记，等待同步到引擎',
        r.sync_state === 'synced' ? 'ok' : 'warn');
      renderDomains(root, ctx);
    } catch (e) {
      ctx.toast(e.message, 'bad');
      btn.disabled = false;
    }
  });
}

async function dnsDrawer(root, ctx, name) {
  const box = root.querySelector('#drawer');
  let data;
  try {
    data = await ctx.api(`/domains/${encodeURIComponent(name)}/verify`, { method: 'POST' });
  } catch (e) {
    ctx.toast(e.message, 'bad');
    return;
  }
  const rows = data.records.map((r) => `
    <tr><td><code>${esc(r.type)}</code></td><td><code>${esc(r.host)}</code></td>
    <td class="wrap"><code>${esc(r.value)}</code><div class="err">${esc(r.note)}</div></td></tr>`).join('');
  box.innerHTML = `<div class="drawer-mask"></div>
    <div class="drawer wide">
      <h3>${esc(name)} 的 DNS 记录</h3>
      <p class="sub">在域名服务商处逐条添加，生效时间取决于 TTL 设置。</p>
      <div class="table-wrap"><table class="grid">
        <thead><tr><th>类型</th><th>主机记录</th><th>记录值</th></tr></thead>
        <tbody>${rows}</tbody></table></div>
      <div class="drawer-ops"><button class="btn ghost" id="dk-close">关闭</button></div>
    </div>`;
  const close = () => { box.innerHTML = ''; };
  box.querySelector('.drawer-mask').addEventListener('click', close);
  box.querySelector('#dk-close').addEventListener('click', close);
}

/* ---------------- 账号 ---------------- */
export async function renderAccounts(root, ctx) {
  let data;
  try {
    data = await ctx.api('/accounts');
  } catch (e) {
    root.innerHTML = empty('无法读取账号列表', e.message);
    return;
  }
  const rows = data.items.map((a) => `
    <tr>
      <td><b>${esc(a.address)}</b>${a.display_name ? `<div class="err">${esc(a.display_name)}</div>` : ''}</td>
      <td>${esc(a.domain)}</td>
      <td>${fmtSize(a.quota_bytes)}</td>
      <td>${a.disabled ? '<span class="badge bad">已停用</span>' : '<span class="badge ok">正常</span>'}</td>
      <td>${badge(a.sync_state)}${a.last_error ? `<div class="err">${esc(a.last_error)}</div>` : ''}</td>
      <td class="ops">
        <button class="btn tiny" data-toggle="${esc(a.address)}" data-disabled="${a.disabled}">
          ${a.disabled ? '启用' : '停用'}</button>
        <button class="btn tiny danger" data-del="${esc(a.address)}">${ICONS.trash}</button>
      </td>
    </tr>`).join('');

  root.innerHTML = `
    <section class="page-head">
      <div>
        <h2>账号</h2>
        <p class="sub">共 ${data.count} 个邮箱，域名需先登记</p>
      </div>
      <button class="btn primary" id="a-new">${ICONS.plus}<span>开设邮箱</span></button>
    </section>
    ${data.count === 0 ? empty('还没有邮箱账号', '先登记域名，再为使用者开设邮箱')
      : `<div class="table-wrap"><table class="grid">
        <thead><tr><th>邮箱</th><th>域名</th><th>容量</th><th>状态</th><th>同步</th><th>操作</th></tr></thead>
        <tbody>${rows}</tbody></table></div>`}
    <div id="drawer"></div>`;

  root.querySelector('#a-new').addEventListener('click', () => accountForm(root, ctx));
  root.querySelectorAll('[data-del]').forEach((b) => {
    b.addEventListener('click', async () => {
      if (!confirm(`删除账号 ${b.dataset.del}？邮件数据将一并清除。`)) return;
      try {
        await ctx.api(`/accounts/${encodeURIComponent(b.dataset.del)}`, { method: 'DELETE' });
        ctx.toast('账号已删除', 'ok');
        renderAccounts(root, ctx);
      } catch (e) {
        ctx.toast(e.message, 'bad');
      }
    });
  });
  root.querySelectorAll('[data-toggle]').forEach((b) => {
    b.addEventListener('click', async () => {
      const addr = b.dataset.toggle;
      const next = !(b.dataset.disabled === 'true');
      try {
        await ctx.api(`/accounts/${encodeURIComponent(addr)}`, {
          method: 'PATCH',
          body: JSON.stringify({ disabled: next }),
        });
        ctx.toast(next ? '账号已停用' : '账号已启用', 'ok');
        renderAccounts(root, ctx);
      } catch (e) {
        ctx.toast(e.message, 'bad');
      }
    });
  });
}

function accountForm(root, ctx) {
  const box = root.querySelector('#drawer');
  box.innerHTML = `<div class="drawer-mask"></div>
    <form class="drawer" id="af">
      <h3>开设邮箱</h3>
      <label class="field"><span>邮箱地址</span>
        <input id="af-addr" placeholder="someone@example.com" autocomplete="off" required>
      </label>
      <label class="field"><span>显示名</span>
        <input id="af-name" placeholder="张三" autocomplete="off">
      </label>
      <label class="field"><span>初始口令</span>
        <input id="af-pwd" type="password" placeholder="至少 10 位，含三类字符" required>
        <em>口令只在创建时下发一次，本系统不保存明文</em>
      </label>
      <label class="field"><span>容量（GB）</span>
        <input id="af-quota" type="number" min="1" max="1024" value="5">
      </label>
      <div class="drawer-ops">
        <button type="button" class="btn ghost" id="af-cancel">取消</button>
        <button type="submit" class="btn primary">创建</button>
      </div>
    </form>`;
  const close = () => { box.innerHTML = ''; };
  box.querySelector('.drawer-mask').addEventListener('click', close);
  box.querySelector('#af-cancel').addEventListener('click', close);
  box.querySelector('#af').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const address = box.querySelector('#af-addr').value.trim();
    const display_name = box.querySelector('#af-name').value.trim();
    const password = box.querySelector('#af-pwd').value;
    const gb = Number(box.querySelector('#af-quota').value || 5);
    const btn = ev.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      const r = await ctx.api('/accounts', {
        method: 'POST',
        body: JSON.stringify({
          address, display_name, password, quota_bytes: Math.round(gb * 1024 ** 3),
        }),
      });
      close();
      ctx.toast(r.sync_state === 'synced' ? '账号已创建并同步' : '已登记，等待同步到引擎',
        r.sync_state === 'synced' ? 'ok' : 'warn');
      renderAccounts(root, ctx);
    } catch (e) {
      ctx.toast(e.message, 'bad');
      btn.disabled = false;
    }
  });
}

/* ---------------- 留痕 ---------------- */
export async function renderAudit(root, ctx) {
  let data;
  try {
    data = await ctx.api('/audit?limit=100');
  } catch (e) {
    root.innerHTML = empty('无法读取操作留痕', e.message);
    return;
  }
  const rows = data.items.map((e) => `
    <tr>
      <td class="muted">${fmtTime(e.at)}</td>
      <td><code>${esc(e.action)}</code></td>
      <td>${esc(e.target)}</td>
      <td>${e.result === 'ok' || e.result === 'synced'
        ? '<span class="badge ok">成功</span>'
        : e.result === 'failed' ? '<span class="badge bad">失败</span>'
          : '<span class="badge wait">待同步</span>'}</td>
      <td class="muted">${esc(e.actor)}</td>
      <td class="err">${esc(e.detail || '')}</td>
    </tr>`).join('');
  root.innerHTML = `
    <section class="page-head">
      <div><h2>操作留痕</h2><p class="sub">最近 ${data.count} 条，进程内保留 500 条</p></div>
    </section>
    ${data.count === 0 ? empty('暂无操作记录', '登记域名或开设邮箱后，这里会留下操作轨迹')
      : `<div class="table-wrap"><table class="grid">
        <thead><tr><th>时间</th><th>动作</th><th>对象</th><th>结果</th><th>操作者</th><th>说明</th></tr></thead>
        <tbody>${rows}</tbody></table></div>`}`;
}

/* ---------------- 设置 ---------------- */
export async function renderSettings(root, ctx) {
  let meta = {}, health = {};
  try { meta = await ctx.api('/meta'); } catch {}
  try { const r = await fetch('/healthz'); health = await r.json(); } catch {}
  root.innerHTML = `
    <section class="page-head"><div><h2>设置</h2><p class="sub">只读信息，配置通过环境变量注入</p></div></section>
    <div class="table-wrap"><table class="grid">
      <tbody>
        <tr><th>产品</th><td>${esc(meta.product)}</td></tr>
        <tr><th>品牌标识</th><td><code>${esc(meta.brand)}</code></td></tr>
        <tr><th>控制面版本</th><td>${esc(meta.version)}</td></tr>
        <tr><th>引擎地址</th><td><code>${meta.engine ? '已配置' : '未配置'}</code></td></tr>
        <tr><th>引擎连通</th><td>${health.engine?.reachable
          ? `<span class="badge ok">在线</span> 往返 ${health.engine.latency_ms} ms`
          : '<span class="badge bad">未连接</span>'}</td></tr>
        <tr><th>会话密钥</th><td>由 <code>IM_SECRET</code> 注入，页面不可读取</td></tr>
      </tbody></table></div>
    <section class="hint-block">
      <h3>可改的三处白标</h3>
      <p>产品名与副标题、主色与纸色、图标文件。修改 <code>web/assets/brand.css</code> 顶部的设计令牌
      与 <code>web/assets/login.js</code> 中的品牌文案，即可整体换牌，无需改动业务代码。</p>
    </section>`;
}
