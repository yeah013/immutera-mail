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
  const rows = data.items.map((d) => {
    const aliases = Array.isArray(d.aliases) && d.aliases.length
      ? `<div class="meta-line">别名：${esc(d.aliases.join('、'))}</div>` : '';
    const catchAll = d.catch_all ? `<div class="meta-line">全收：<code>${esc(d.catch_all)}</code></div>` : '';
    const desc = d.description ? `<div>${esc(d.description)}</div>` : '';
    const note = (desc || aliases || catchAll) ? desc + catchAll + aliases : '<span class="muted">—</span>';
    return `
    <tr>
      <td><b>${esc(d.name)}</b></td>
      <td class="domain-note">${note}</td>
      <td><code>${esc(d.dkim_selector)}</code></td>
      <td>${badge(d.sync_state)}${d.last_error ? `<div class="err">${esc(d.last_error)}</div>` : ''}</td>
      <td class="muted">${fmtTime(d.created_at)}</td>
      <td class="ops">
        <button class="btn tiny" data-verify="${esc(d.name)}">记录</button>
        <button class="btn tiny" data-meta="${esc(d.name)}">编辑</button>
        <button class="btn tiny danger" data-del="${esc(d.name)}">${ICONS.trash}</button>
      </td>
    </tr>`;
  }).join('');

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
        <thead><tr><th>域名</th><th>说明 / 别名 / 全收</th><th>DKIM 选择器</th><th>同步状态</th><th>登记时间</th><th>操作</th></tr></thead>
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
  root.querySelectorAll('[data-meta]').forEach((b) => {
    const d = data.items.find((x) => x.name === b.dataset.meta);
    b.addEventListener('click', () => domainMetaForm(root, ctx, d));
  });
}

function domainMetaForm(root, ctx, d) {
  const box = root.querySelector('#drawer');
  if (!d) return;
  box.innerHTML = `<div class="drawer-mask"></div>
    <form class="drawer" id="dmf">
      <h3>编辑域名 · ${esc(d.name)}</h3>
      <label class="field"><span>域名说明</span>
        <input id="dm-desc" value="${esc(d.description || '')}" placeholder="例如：官网主域名 / 客服专用域" maxlength="200">
      </label>
      <label class="field"><span>全收地址（catch-all）</span>
        <input id="dm-catch" value="${esc(d.catch_all || '')}" placeholder="catch@${esc(d.name)}" autocomplete="off">
        <em>未匹配到任何账号/别名/列表的来信统一转给该地址；留空表示关闭全收</em>
      </label>
      <label class="field"><span>域名别名</span>
        <textarea id="dm-alias" rows="3" placeholder="每行一个域名，例如 old-brand.com">${esc((d.aliases || []).join('\n'))}</textarea>
        <em>域名别名仅用于收信兼容旧域；对外发信的品牌域名建议单独登记为独立域名</em>
      </label>
      <div class="drawer-ops">
        <button type="button" class="btn ghost" id="dm-cancel">取消</button>
        <button type="submit" class="btn primary">保存</button>
      </div>
    </form>`;
  const close = () => { box.innerHTML = ''; };
  box.querySelector('.drawer-mask').addEventListener('click', close);
  box.querySelector('#dm-cancel').addEventListener('click', close);
  box.querySelector('#dmf').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const description = box.querySelector('#dm-desc').value.trim();
    const catch_all = box.querySelector('#dm-catch').value.trim();
    const aliases = box.querySelector('#dm-alias').value.split(/[\n,，;；]+/).map((x) => x.trim()).filter(Boolean);
    const btn = ev.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      await ctx.api(`/domains/${encodeURIComponent(d.name)}`, {
        method: 'PATCH',
        body: JSON.stringify({ description, catch_all, aliases }),
      });
      close();
      ctx.toast('域名信息已更新', 'ok');
      renderDomains(root, ctx);
    } catch (e) {
      ctx.toast(e.message, 'bad');
      btn.disabled = false;
    }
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

async function copyPlainText(text) {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {}
  const ta = document.createElement('textarea');
  ta.value = text;
  ta.setAttribute('readonly', '');
  ta.style.cssText = 'position:fixed;left:-9999px;top:0;opacity:0';
  document.body.appendChild(ta);
  ta.select();
  let ok = false;
  try { ok = document.execCommand('copy'); } catch {}
  document.body.removeChild(ta);
  return ok;
}

function dnsRecordLabel(type) {
  const map = { MX: '邮件交换记录', TXT: '文本记录', CNAME: '别名记录', A: '地址记录', AAAA: 'IPv6 地址记录' };
  return map[type] || 'DNS 记录';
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
  const records = Array.isArray(data.records) ? data.records : [];
  const cards = records.map((r, idx) => `
    <article class="dns-card">
      <div class="dns-card-head">
        <div class="dns-card-title">
          <span class="dns-type">${esc(r.type)}</span>
          <span class="dns-kind">${esc(dnsRecordLabel(r.type))}</span>
        </div>
        <div class="dns-host-row">
          <span class="dns-label">主机记录</span>
          <code class="dns-host">${esc(r.host)}</code>
          <button type="button" class="btn tiny dns-copy" data-copy="${esc(r.host)}">复制</button>
        </div>
      </div>
      <div class="dns-value-block">
        <div class="dns-value-head">
          <span class="dns-label">记录值</span>
          <button type="button" class="btn tiny dns-copy" data-copy="${esc(r.value)}">复制</button>
        </div>
        <pre class="dns-value"><code>${esc(r.value)}</code></pre>
      </div>
      ${r.note ? `<p class="dns-note">${esc(r.note)}</p>` : ''}
    </article>`).join('');

  box.innerHTML = `<div class="drawer-mask"></div>
    <div class="drawer wide dns-drawer" role="dialog" aria-modal="true" aria-label="${esc(name)} 的 DNS 记录">
      <div class="dns-head">
        <div>
          <h3>${esc(name)} 的 DNS 记录</h3>
          <p class="sub">共 ${records.length} 条记录。在域名服务商处逐条添加，生效时间取决于 TTL 设置。</p>
        </div>
        <button class="btn ghost tiny dns-copy-all" id="dk-copy-all">复制全部记录</button>
      </div>
      ${records.length === 0 ? empty('暂无 DNS 记录', '稍后重试或检查域名是否已同步到引擎')
        : `<div class="dns-list">${cards}</div>`}
      <div class="drawer-ops"><button class="btn ghost" id="dk-close">关闭</button></div>
    </div>`;

  const close = () => { box.innerHTML = ''; };
  box.querySelector('.drawer-mask').addEventListener('click', close);
  box.querySelector('#dk-close').addEventListener('click', close);
  const flashCopied = (btn, text = '已复制') => {
    const old = btn.textContent;
    btn.textContent = text;
    btn.classList.add('copied');
    setTimeout(() => { btn.textContent = old; btn.classList.remove('copied'); }, 1300);
  };
  box.querySelectorAll('.dns-copy').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const ok = await copyPlainText(btn.dataset.copy || '');
      if (ok) flashCopied(btn); else ctx.toast('复制失败，请手动选择文本复制', 'warn');
    });
  });
  box.querySelector('#dk-copy-all')?.addEventListener('click', async () => {
    const text = records.map((r) => `${r.type}\t${r.host}\t${r.value}`).join('\n');
    const btn = box.querySelector('#dk-copy-all');
    const ok = await copyPlainText(text);
    if (ok) {
      flashCopied(btn, '已复制全部');
      ctx.toast('全部 DNS 记录已复制', 'ok');
    } else {
      ctx.toast('复制失败，请手动选择文本复制', 'warn');
    }
  });
}

/* ---------------- 账号 ---------------- */
function accountStatus(a) {
  if (a.forward_to) return `<span class="badge wait">已离职 · 转 ${esc(a.forward_to)}</span>`;
  if (a.disabled) return '<span class="badge bad">已停用</span>';
  return '<span class="badge ok">正常</span>';
}

function accountRisk(a) {
  const daily = a.daily_send_limit ? `每日 ${a.daily_send_limit} 封` : '每日不限';
  const max = a.max_recipients ? `单封 ≤${a.max_recipients} 人` : '单封 ≤100 人';
  return `<div class="meta-line">${daily}</div><div class="meta-line">${max}</div>`;
}

export async function renderAccounts(root, ctx) {
  let data;
  try {
    data = await ctx.api('/accounts');
  } catch (e) {
    root.innerHTML = empty('无法读取账号列表', e.message);
    return;
  }
  const rows = data.items.map((a) => {
    const aliasChips = Array.isArray(a.aliases) && a.aliases.length
      ? `<div class="chip-line">${a.aliases.map((x) => `<span class="mini-chip">${esc(x)}</span>`).join('')}</div>` : '';
    const restoreBtn = a.forward_to
      ? `<button class="btn tiny" data-restore="${esc(a.address)}">恢复</button>`
      : `<button class="btn tiny" data-offboard="${esc(a.address)}">离职交接</button>`;
    const toggleBtn = a.forward_to ? ''
      : `<button class="btn tiny" data-toggle="${esc(a.address)}" data-disabled="${a.disabled}">${a.disabled ? '启用' : '停用'}</button>`;
    return `
    <tr>
      <td><b>${esc(a.address)}</b>${a.display_name ? `<div class="err">${esc(a.display_name)}</div>` : ''}${aliasChips}</td>
      <td>${esc(a.domain)}</td>
      <td>${fmtSize(a.quota_bytes)}</td>
      <td>${accountRisk(a)}</td>
      <td>${accountStatus(a)}</td>
      <td>${badge(a.sync_state)}${a.last_error ? `<div class="err">${esc(a.last_error)}</div>` : ''}</td>
      <td class="ops">
        <button class="btn tiny" data-edit="${esc(a.address)}">编辑</button>
        ${restoreBtn}
        ${toggleBtn}
        <button class="btn tiny danger" data-del="${esc(a.address)}">${ICONS.trash}</button>
      </td>
    </tr>`;
  }).join('');

  root.innerHTML = `
    <section class="page-head">
      <div>
        <h2>账号</h2>
        <p class="sub">共 ${data.count} 个邮箱；支持别名、单日外发限额与离职交接</p>
      </div>
      <button class="btn primary" id="a-new">${ICONS.plus}<span>开设邮箱</span></button>
    </section>
    ${data.count === 0 ? empty('还没有邮箱账号', '先登记域名，再为使用者开设邮箱')
      : `<div class="table-wrap"><table class="grid">
        <thead><tr><th>邮箱 / 别名</th><th>域名</th><th>容量</th><th>外发风控</th><th>状态</th><th>同步</th><th>操作</th></tr></thead>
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
        ctx.toast(next ? '账号已停用，网页会话已失效' : '账号已启用', 'ok');
        renderAccounts(root, ctx);
      } catch (e) {
        ctx.toast(e.message, 'bad');
      }
    });
  });
  root.querySelectorAll('[data-edit]').forEach((b) => {
    const a = data.items.find((x) => x.address === b.dataset.edit);
    b.addEventListener('click', () => accountEditForm(root, ctx, a));
  });
  root.querySelectorAll('[data-offboard]').forEach((b) => {
    const a = data.items.find((x) => x.address === b.dataset.offboard);
    b.addEventListener('click', () => offboardForm(root, ctx, a, data.items));
  });
  root.querySelectorAll('[data-restore]').forEach((b) => {
    b.addEventListener('click', async () => {
      const addr = b.dataset.restore;
      if (!confirm(`恢复账号 ${addr}？将解除冻结、停止自动转发并允许重新登录。`)) return;
      try {
        await ctx.api(`/accounts/${encodeURIComponent(addr)}/restore`, { method: 'POST' });
        ctx.toast('账号已恢复', 'ok');
        renderAccounts(root, ctx);
      } catch (e) {
        ctx.toast(e.message, 'bad');
      }
    });
  });
}

function parseAddressLines(text) {
  return text.split(/[\n,，;；]+/).map((x) => x.trim()).filter(Boolean);
}

function accountEditForm(root, ctx, a) {
  const box = root.querySelector('#drawer');
  if (!a) return;
  const quotaGb = Math.max(1, Math.round((a.quota_bytes || 0) / (1024 ** 3)));
  box.innerHTML = `<div class="drawer-mask"></div>
    <form class="drawer wide" id="aef">
      <h3>编辑账号 · ${esc(a.address)}</h3>
      <div class="form-grid">
        <label class="field"><span>显示名</span>
          <input id="ae-name" value="${esc(a.display_name || '')}" placeholder="张三" maxlength="64">
        </label>
        <label class="field"><span>容量（GB）</span>
          <input id="ae-quota" type="number" min="1" max="1024" value="${quotaGb}">
        </label>
      </div>
      <label class="field"><span>账号别名</span>
        <textarea id="ae-alias" rows="3" placeholder="每行一个地址，例如 sales@example.com">${esc((a.aliases || []).join('\n'))}</textarea>
        <em>别名与主邮箱共用同一收件箱，也可作为发件身份；域名需已登记</em>
      </label>
      <div class="form-grid">
        <label class="field"><span>单日外发上限（封）</span>
          <input id="ae-daily" type="number" min="0" max="100000" value="${a.daily_send_limit || 0}">
          <em>0 表示不限；同步到引擎按发件人限速，超限延迟投递</em>
        </label>
        <label class="field"><span>单封收件人上限（人）</span>
          <input id="ae-max" type="number" min="0" max="1000" value="${a.max_recipients || 0}">
          <em>0 表示默认 100；网页发信超过上限会直接拒绝</em>
        </label>
      </div>
      <div class="drawer-ops">
        <button type="button" class="btn ghost" id="ae-cancel">取消</button>
        <button type="submit" class="btn primary">保存</button>
      </div>
    </form>`;
  const close = () => { box.innerHTML = ''; };
  box.querySelector('.drawer-mask').addEventListener('click', close);
  box.querySelector('#ae-cancel').addEventListener('click', close);
  box.querySelector('#aef').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const display_name = box.querySelector('#ae-name').value.trim();
    const gb = Number(box.querySelector('#ae-quota').value || quotaGb);
    const aliases = parseAddressLines(box.querySelector('#ae-alias').value);
    const daily_send_limit = Number(box.querySelector('#ae-daily').value || 0);
    const max_recipients = Number(box.querySelector('#ae-max').value || 0);
    const btn = ev.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      await ctx.api(`/accounts/${encodeURIComponent(a.address)}`, {
        method: 'PATCH',
        body: JSON.stringify({
          display_name, quota_bytes: Math.round(gb * 1024 ** 3), aliases,
          daily_send_limit, max_recipients,
        }),
      });
      close();
      ctx.toast('账号设置已保存', 'ok');
      renderAccounts(root, ctx);
    } catch (e) {
      ctx.toast(e.message, 'bad');
      btn.disabled = false;
    }
  });
}

function offboardForm(root, ctx, a, items) {
  const box = root.querySelector('#drawer');
  if (!a) return;
  const candidates = items.filter((x) => x.address !== a.address && !x.disabled && !x.forward_to);
  const options = candidates.map((x) =>
    `<option value="${esc(x.address)}">${esc(x.address)}${x.display_name ? ` · ${esc(x.display_name)}` : ''}</option>`).join('');
  box.innerHTML = `<div class="drawer-mask"></div>
    <form class="drawer" id="aof">
      <h3>离职交接 · ${esc(a.address)}</h3>
      <div class="notice-box">
        交接后会立即：<b>冻结该账号登录与外发</b>（保留收信与历史邮件）、
        将新邮件自动转发给接手人，并让该账号的网页登录会话全部失效。
      </div>
      <label class="field"><span>接手人账号</span>
        <select id="ao-successor" required ${candidates.length === 0 ? 'disabled' : ''}>
          ${candidates.length ? `<option value="">请选择接手人…</option>${options}`
            : '<option value="">没有可用的正常账号</option>'}
        </select>
        <em>只能选择本系统内处于正常状态的账号</em>
      </label>
      <label class="check-row"><input type="checkbox" id="ao-keep" checked> 原邮箱保留一份邮件副本</label>
      <div class="drawer-ops">
        <button type="button" class="btn ghost" id="ao-cancel">取消</button>
        <button type="submit" class="btn primary" ${candidates.length === 0 ? 'disabled' : ''}>确认交接</button>
      </div>
    </form>`;
  const close = () => { box.innerHTML = ''; };
  box.querySelector('.drawer-mask').addEventListener('click', close);
  box.querySelector('#ao-cancel').addEventListener('click', close);
  box.querySelector('#aof').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const successor = box.querySelector('#ao-successor').value;
    if (!successor) { ctx.toast('请选择接手人', 'warn'); return; }
    const keep_copy = box.querySelector('#ao-keep').checked;
    if (!confirm(`确认将 ${a.address} 交接给 ${successor}？账号将无法登录。`)) return;
    const btn = ev.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      await ctx.api(`/accounts/${encodeURIComponent(a.address)}/offboard`, {
        method: 'POST',
        body: JSON.stringify({ successor, keep_copy }),
      });
      close();
      ctx.toast('离职交接已完成：已冻结登录、启用自动转发', 'ok');
      renderAccounts(root, ctx);
    } catch (e) {
      ctx.toast(e.message, 'bad');
      btn.disabled = false;
    }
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

/* ---------------- 队列投递 ---------------- */
const QUEUE_STATUS = {
  scheduled: { label: '等待投递', cls: 'wait' },
  temporary_failure: { label: '临时失败', cls: 'wait' },
  permanent_failure: { label: '永久失败', cls: 'bad' },
  completed: { label: '已完成', cls: 'ok' },
};

function queueSize(bytes) {
  if (!bytes) return '—';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1048576) return `${Math.max(1, Math.round(bytes / 1024))} KB`;
  return `${(bytes / 1048576).toFixed(1)} MB`;
}

function recipientLines(q) {
  const list = Array.isArray(q.recipients) ? q.recipients : [];
  if (!list.length) return '<span class="muted">无收件人</span>';
  return list.map((r) => {
    const st = QUEUE_STATUS[r.status] || { label: r.status || '未知', cls: 'wait' };
    const err = r.error ? `<div class="err">${esc(r.error)}</div>` : '';
    const meta = [];
    if (r.queue_name) meta.push(`队列 <code>${esc(r.queue_name)}</code>`);
    meta.push(`已尝试 ${Number(r.retry_count) || 0} 次`);
    if (r.retry_due) meta.push(`下次 ${fmtTime(r.retry_due)}`);
    return `<div class="recipient-row">
      <div class="recipient-head">
        <b class="mono">${esc(r.address)}</b>
        <span class="badge ${st.cls}">${esc(st.label)}</span>
      </div>
      <div class="muted recipient-meta">${meta.join(' · ')}</div>${err}
    </div>`;
  }).join('');
}

export async function renderQueue(root, ctx, filter = '') {
  root.innerHTML = `<div class="skeleton-grid">
    <div class="sk-card"></div><div class="sk-card"></div><div class="sk-card"></div></div>`;
  let data;
  try {
    const qs = filter ? `?q=${encodeURIComponent(filter)}` : '';
    data = await ctx.api(`/queue${qs}`);
  } catch (e) {
    root.innerHTML = empty('无法读取发送队列', e.message);
    return;
  }
  const rows = data.items.map((q) => `
    <tr>
      <td class="muted nowrap">${fmtTime(q.created_at)}</td>
      <td class="wrap"><b class="mono">${esc(q.return_path || '—')}</b>
        ${q.next_retry ? `<div class="muted">下次重试 ${fmtTime(q.next_retry)}</div>` : ''}
        <div class="muted">${queueSize(q.size)}${q.priority ? ` · 优先级 ${esc(q.priority)}` : ''}</div></td>
      <td class="wrap">${recipientLines(q)}</td>
      <td class="ops">
        <button class="btn tiny" data-q-retry="${esc(q.id)}">立即重试</button>
        <button class="btn tiny danger" data-q-cancel="${esc(q.id)}">取消投递</button>
      </td>
    </tr>`).join('');

  root.innerHTML = `
    <section class="page-head">
      <div>
        <h2>队列</h2>
        <p class="sub">发送队列（MTA Queue）· 共 ${data.count} 封${filter ? ` · 筛选「${esc(filter)}」` : ''}</p>
      </div>
      <div class="head-ops">
        <form class="ops-search" id="q-search">
          <input id="q-filter" placeholder="收件人 / 发件人 / 文本" value="${esc(filter)}" autocomplete="off">
          <button class="btn ghost" type="submit">查询</button>
        </form>
        <button class="btn ghost" id="q-pause">暂停投递</button>
        <button class="btn ghost" id="q-resume">恢复投递</button>
        <button class="btn ghost" id="q-refresh">${ICONS.refresh}<span>刷新</span></button>
      </div>
    </section>
    ${data.count === 0 ? empty(filter ? '没有匹配的排队邮件' : '队列为空',
      filter ? '换一个关键词，或清空筛选查看全部' : '当前没有等待投递的邮件；外发失败或对方临时拒收时会出现在这里')
      : `<div class="table-wrap"><table class="grid queue-grid">
        <thead><tr><th>入队时间</th><th>发件人 / 大小</th><th>收件人状态</th><th>操作</th></tr></thead>
        <tbody>${rows}</tbody></table></div>`}
    <section class="hint-block">
      <h3>队列说明</h3>
      <p>「立即重试」会把未永久失败的收件人提前到当前时间重试，永久失败的收件人先恢复为待投递再重排；
      「取消投递」会从队列中移除整封邮件，不可撤销。暂停状态保存在引擎内存中，引擎重启后会自动恢复投递。</p>
    </section>`;

  root.querySelector('#q-search').addEventListener('submit', (ev) => {
    ev.preventDefault();
    renderQueue(root, ctx, root.querySelector('#q-filter').value.trim());
  });
  root.querySelector('#q-refresh').addEventListener('click', () => renderQueue(root, ctx, filter));
  root.querySelector('#q-pause').addEventListener('click', async () => {
    if (!confirm('暂停所有外发投递？暂停期间新邮件会留在队列中，不会发出。')) return;
    try {
      await ctx.api('/queue/pause', { method: 'POST', body: '{}' });
      ctx.toast('已暂停 MTA 队列投递', 'ok');
      renderQueue(root, ctx, filter);
    } catch (e) {
      ctx.toast(e.message, 'bad');
    }
  });
  root.querySelector('#q-resume').addEventListener('click', async () => {
    try {
      await ctx.api('/queue/resume', { method: 'POST', body: '{}' });
      ctx.toast('已恢复 MTA 队列投递', 'ok');
      renderQueue(root, ctx, filter);
    } catch (e) {
      ctx.toast(e.message, 'bad');
    }
  });
  root.querySelectorAll('[data-q-retry]').forEach((b) => {
    b.addEventListener('click', async () => {
      b.disabled = true;
      try {
        await ctx.api(`/queue/${encodeURIComponent(b.dataset.qRetry)}/retry`, { method: 'POST', body: '{}' });
        ctx.toast('已触发立即重试', 'ok');
        renderQueue(root, ctx, filter);
      } catch (e) {
        ctx.toast(e.message, 'bad');
        b.disabled = false;
      }
    });
  });
  root.querySelectorAll('[data-q-cancel]').forEach((b) => {
    b.addEventListener('click', async () => {
      if (!confirm('取消这封排队邮件的投递？此操作不可撤销。')) return;
      b.disabled = true;
      try {
        await ctx.api(`/queue/${encodeURIComponent(b.dataset.qCancel)}`, { method: 'DELETE' });
        ctx.toast('排队邮件已取消', 'ok');
        renderQueue(root, ctx, filter);
      } catch (e) {
        ctx.toast(e.message, 'bad');
        b.disabled = false;
      }
    });
  });
}

/* ---------------- 外发中继 ---------------- */
export async function renderRelay(root, ctx) {
  root.innerHTML = `<div class="skeleton-grid">
    <div class="sk-card"></div><div class="sk-card"></div><div class="sk-card"></div></div>`;
  let cfg;
  try {
    cfg = await ctx.api('/relay');
  } catch (e) {
    root.innerHTML = empty('无法读取中继配置', e.message);
    return;
  }
  const hasRoute = Boolean(cfg.route_id);
  const enc = cfg.encryption === 'starttls' ? 'starttls' : 'ssl';
  root.innerHTML = `
    <section class="page-head">
      <div>
        <h2>中继</h2>
        <p class="sub">外发中继（SMTP Relay）配置 · 保存后立即应用到引擎</p>
      </div>
      <div class="head-ops">
        <button class="btn ghost" id="r-reload">${ICONS.refresh}<span>重新读取</span></button>
      </div>
    </section>
    <div class="table-wrap relay-summary"><table class="grid"><tbody>
      <tr><th>当前路由</th><td>${hasRoute ? `<code>${esc(cfg.name)}</code>` : '<span class="badge wait">尚未配置</span>'}</td></tr>
      <tr><th>默认外发中继</th><td>${cfg.is_default ? '<span class="badge ok">是</span>' : '<span class="badge wait">否</span>'}</td></tr>
      <tr><th>服务器</th><td>${cfg.host ? `<code>${esc(cfg.host)}:${esc(cfg.port)}</code> · ${enc === 'ssl' ? 'SSL/TLS' : 'STARTTLS'}` : '—'}</td></tr>
      <tr><th>认证账号</th><td>${cfg.username ? `${esc(cfg.username)} · 密码${cfg.password_set ? '已保存' : '未设置'}` : '—'}</td></tr>
    </tbody></table></div>

    <form class="relay-form" id="r-form">
      <div class="relay-grid">
        <label class="field"><span>中继主机（SMTP Host）</span>
          <input id="r-host" placeholder="smtp.example.com" value="${esc(cfg.host || '')}" autocomplete="off" required>
        </label>
        <label class="field"><span>端口</span>
          <input id="r-port" type="number" min="1" max="65535" value="${esc(cfg.port || 465)}" required>
        </label>
        <label class="field"><span>加密方式</span>
          <select id="r-enc">
            <option value="ssl"${enc === 'ssl' ? ' selected' : ''}>SSL/TLS（隐式加密，常见 465）</option>
            <option value="starttls"${enc === 'starttls' ? ' selected' : ''}>STARTTLS（常见 587）</option>
          </select>
        </label>
        <label class="field"><span>认证用户名</span>
          <input id="r-user" placeholder="relay-user@example.com" value="${esc(cfg.username || '')}" autocomplete="off" required>
        </label>
        <label class="field"><span>认证密码 / API Key</span>
          <input id="r-pass" type="password" placeholder="${cfg.password_set ? '已保存，留空保持不变；测试时需重新输入' : '必填'}" autocomplete="new-password">
          <em>密码只写入引擎，不回显、不落入日志与页面</em>
        </label>
        <label class="field"><span>备注（可选）</span>
          <input id="r-desc" placeholder="例如：Brevo 自有域名中继" value="${esc(cfg.description || '')}" autocomplete="off">
        </label>
      </div>
      <label class="relay-check"><input type="checkbox" id="r-default"${(!hasRoute || cfg.is_default) ? ' checked' : ''}>
        <span>设为默认外发中继（非本域收件人的邮件都走这条路由）</span></label>
      <div class="relay-actions">
        <button type="submit" class="btn primary" id="r-save">保存配置</button>
        <button type="button" class="btn ghost" id="r-test">测试连接与认证</button>
        <span class="muted" id="r-test-note">测试会真实连接中继并执行 AUTH，但不会发信</span>
      </div>
      <div class="test-result" id="r-test-result" role="status" hidden></div>
    </form>

    <section class="hint-block">
      <h3>配置提示</h3>
      <ol>
        <li>中继服务商必须允许以本域发件地址作为 <code>MAIL FROM</code>（如腾讯企业邮、阿里云邮件推送、Brevo、Mailgun、SMTP2GO 等）。</li>
        <li>QQ 个人邮箱等消费级邮箱不允许代发其他域名，会返回 <code>501 Mail from address must be same as authorization user</code>。</li>
        <li>修改用户名时必须重新填写密码；只改主机、端口或加密方式可留空密码保持原有密码。</li>
        <li>保存后建议在「队列」页观察外发结果；失败邮件会留在队列中，可立即重试或取消。</li>
      </ol>
    </section>`;

  root.querySelector('#r-reload').addEventListener('click', () => renderRelay(root, ctx));
  const form = root.querySelector('#r-form');
  const showResult = (ok, text) => {
    const box = root.querySelector('#r-test-result');
    box.hidden = false;
    box.className = `test-result ${ok ? 'ok' : 'bad'}`;
    box.textContent = text;
  };
  const readForm = () => ({
    host: root.querySelector('#r-host').value.trim(),
    port: Number(root.querySelector('#r-port').value),
    encryption: root.querySelector('#r-enc').value,
    username: root.querySelector('#r-user').value.trim(),
    password: root.querySelector('#r-pass').value,
    description: root.querySelector('#r-desc').value.trim(),
    make_default: root.querySelector('#r-default').checked,
  });

  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const f = readForm();
    if (!f.host || !f.port || !f.username) { ctx.toast('请填写主机、端口和用户名', 'bad'); return; }
    if (!f.password && (!hasRoute || f.username !== (cfg.username || ''))) {
      ctx.toast('首次配置或修改用户名时必须填写密码', 'bad');
      root.querySelector('#r-pass').focus();
      return;
    }
    const btn = root.querySelector('#r-save');
    btn.disabled = true;
    try {
      await ctx.api('/relay', {
        method: 'PUT',
        body: JSON.stringify({
          route_id: cfg.route_id || '',
          host: f.host, port: f.port, encryption: f.encryption,
          username: f.username, password: f.password, description: f.description,
          make_default: f.make_default,
        }),
      });
      ctx.toast('中继配置已保存', 'ok');
      renderRelay(root, ctx);
    } catch (e) {
      ctx.toast(e.message, 'bad');
      btn.disabled = false;
    }
  });

  root.querySelector('#r-test').addEventListener('click', async () => {
    const f = readForm();
    if (!f.host || !f.port || !f.username) { ctx.toast('请填写主机、端口和用户名', 'bad'); return; }
    if (!f.password) {
      showResult(false, '测试连接需要先填写密码（已保存的密码不会回显）');
      root.querySelector('#r-pass').focus();
      return;
    }
    const btn = root.querySelector('#r-test');
    btn.disabled = true;
    showResult(true, '正在连接中继并验证认证…');
    try {
      const r = await ctx.api('/relay/test', {
        method: 'POST',
        body: JSON.stringify({
          host: f.host, port: f.port, encryption: f.encryption,
          username: f.username, password: f.password,
        }),
      });
      showResult(true, r.message || '连接与认证成功');
    } catch (e) {
      showResult(false, e.message);
    } finally {
      btn.disabled = false;
    }
  });
}


/* ---------------- 邮件列表 ---------------- */
export async function renderMailingLists(root, ctx) {
  let data;
  try {
    data = await ctx.api('/mailing-lists');
  } catch (e) {
    root.innerHTML = empty('无法读取邮件列表', e.message);
    return;
  }
  const rows = data.items.map((m) => {
    const recips = (m.recipients || []).map((x) => `<span class="mini-chip">${esc(x)}</span>`).join('');
    return `
    <tr>
      <td><b>${esc(m.address)}</b>${m.description ? `<div class="err">${esc(m.description)}</div>` : ''}</td>
      <td><div class="chip-line">${recips || '<span class="muted">暂无成员</span>'}</div></td>
      <td class="ops">
        <button class="btn tiny" data-ml-edit="${esc(m.id)}">编辑</button>
        <button class="btn tiny danger" data-ml-del="${esc(m.id)}" data-addr="${esc(m.address)}">${ICONS.trash}</button>
      </td>
    </tr>`;
  }).join('');

  root.innerHTML = `
    <section class="page-head">
      <div>
        <h2>邮件列表</h2>
        <p class="sub">共 ${data.count} 个列表；发往列表地址的邮件会展开给全部成员</p>
      </div>
      <button class="btn primary" id="ml-new">${ICONS.plus}<span>新建列表</span></button>
    </section>
    ${data.count === 0 ? empty('还没有邮件列表', '创建 all@、dev@ 等列表地址，集中接收团队邮件')
      : `<div class="table-wrap"><table class="grid">
        <thead><tr><th>列表地址</th><th>成员</th><th>操作</th></tr></thead>
        <tbody>${rows}</tbody></table></div>`}
    <div id="drawer"></div>`;

  root.querySelector('#ml-new').addEventListener('click', () => mailingListForm(root, ctx));
  root.querySelectorAll('[data-ml-edit]').forEach((b) => {
    const m = data.items.find((x) => x.id === b.dataset.mlEdit);
    b.addEventListener('click', () => mailingListForm(root, ctx, m));
  });
  root.querySelectorAll('[data-ml-del]').forEach((b) => {
    b.addEventListener('click', async () => {
      if (!confirm(`删除邮件列表 ${b.dataset.addr}？`)) return;
      try {
        await ctx.api(`/mailing-lists/${encodeURIComponent(b.dataset.mlDel)}`, { method: 'DELETE' });
        ctx.toast('邮件列表已删除', 'ok');
        renderMailingLists(root, ctx);
      } catch (e) {
        ctx.toast(e.message, 'bad');
      }
    });
  });
}

function mailingListForm(root, ctx, m = null) {
  const box = root.querySelector('#drawer');
  const editing = !!m;
  box.innerHTML = `<div class="drawer-mask"></div>
    <form class="drawer wide" id="mlf">
      <h3>${editing ? '编辑邮件列表' : '新建邮件列表'}</h3>
      <label class="field"><span>列表地址</span>
        <input id="ml-addr" value="${editing ? esc(m.address) : ''}" placeholder="all@example.com" autocomplete="off" ${editing ? 'disabled' : 'required'}>
        <em>${editing ? '列表地址创建后不可修改' : '地址不能与已有账号、别名或其他列表重复'}</em>
      </label>
      <label class="field"><span>说明</span>
        <input id="ml-desc" value="${editing ? esc(m.description || '') : ''}" placeholder="例如：全体员工 / 研发讨论" maxlength="200">
      </label>
      <label class="field"><span>成员收件人</span>
        <textarea id="ml-recips" rows="6" placeholder="每行一个邮箱地址">${esc((m?.recipients || []).join('\n'))}</textarea>
        <em>每个成员一行，也支持逗号分隔；最多 500 人</em>
      </label>
      <div class="drawer-ops">
        <button type="button" class="btn ghost" id="ml-cancel">取消</button>
        <button type="submit" class="btn primary">${editing ? '保存' : '创建'}</button>
      </div>
    </form>`;
  const close = () => { box.innerHTML = ''; };
  box.querySelector('.drawer-mask').addEventListener('click', close);
  box.querySelector('#ml-cancel').addEventListener('click', close);
  box.querySelector('#mlf').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const address = box.querySelector('#ml-addr').value.trim();
    const description = box.querySelector('#ml-desc').value.trim();
    const recipients = parseAddressLines(box.querySelector('#ml-recips').value);
    const btn = ev.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      if (editing) {
        await ctx.api(`/mailing-lists/${encodeURIComponent(m.id)}`, {
          method: 'PUT',
          body: JSON.stringify({ address, description, recipients }),
        });
        ctx.toast('邮件列表已更新', 'ok');
      } else {
        await ctx.api('/mailing-lists', {
          method: 'POST',
          body: JSON.stringify({ address, description, recipients }),
        });
        ctx.toast('邮件列表已创建', 'ok');
      }
      close();
      renderMailingLists(root, ctx);
    } catch (e) {
      ctx.toast(e.message, 'bad');
      btn.disabled = false;
    }
  });
}
