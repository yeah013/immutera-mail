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
  const cards = records.map((r) => {
    const isMX = r.type === 'MX' && r.target;
    const valueBlock = isMX ? `
      <div class="dns-value-block">
        <div class="dns-value-head">
          <span class="dns-label">优先级</span>
          <button type="button" class="btn tiny dns-copy" data-copy="${esc(r.priority)}">复制</button>
        </div>
        <pre class="dns-value"><code>${esc(r.priority)}</code></pre>
        <div class="dns-value-head" style="margin-top:10px">
          <span class="dns-label">邮件服务器（记录值）</span>
          <button type="button" class="btn tiny dns-copy" data-copy="${esc(r.target)}">复制</button>
        </div>
        <pre class="dns-value"><code>${esc(r.target)}</code></pre>
      </div>` : `
      <div class="dns-value-block">
        <div class="dns-value-head">
          <span class="dns-label">记录值</span>
          <button type="button" class="btn tiny dns-copy" data-copy="${esc(r.value)}">复制</button>
        </div>
        <pre class="dns-value"><code>${esc(r.value)}</code></pre>
      </div>`;
    return `
    <article class="dns-card">
      <div class="dns-card-head">
        <div class="dns-card-title">
          <span class="dns-type">${esc(r.type)}</span>
          <span class="dns-kind">${esc(dnsRecordLabel(r.type))}</span>
        </div>
        <div class="dns-host-row">
          <span class="dns-label">主机记录${r.host === '@' ? '（Cloudflare 填 @）' : ''}</span>
          <code class="dns-host">${esc(r.host)}</code>
          <button type="button" class="btn tiny dns-copy" data-copy="${esc(r.host)}">复制</button>
        </div>
      </div>
      ${valueBlock}
      ${r.note ? `<p class="dns-note">${esc(r.note)}</p>` : ''}
    </article>`;
  }).join('');

  box.innerHTML = `<div class="drawer-mask"></div>
    <div class="drawer wide dns-drawer" role="dialog" aria-modal="true" aria-label="${esc(name)} 的 DNS 记录">
      <div class="dns-head">
        <div>
          <h3>${esc(name)} 的 DNS 记录</h3>
          <p class="sub">共 ${records.length} 条记录。MX 的优先级与邮件服务器已拆开显示；DKIM 公钥已从邮件引擎自动读取，按字段复制到域名服务商即可。</p>
          ${data.dkim_error ? `<p class="sub" style="color:var(--danger);margin-top:6px">DKIM 读取提示：${esc(data.dkim_error)}</p>` : ''}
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
    const text = records.map((r) => (r.type === 'MX' && r.target ? `${r.type}\t${r.host}\t${r.target}\t优先级=${r.priority}` : `${r.type}\t${r.host}\t${r.value}`)).join('\n');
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
  let data, deptData = { items: [] };
  try {
    [data, deptData] = await Promise.all([
      ctx.api('/accounts'),
      ctx.api('/departments').catch(() => ({ items: [] })),
    ]);
  } catch (e) {
    root.innerHTML = empty('无法读取账号列表', e.message);
    return;
  }
  const departments = deptData.items || [];
  const rows = data.items.map((a) => {
    const aliasChips = Array.isArray(a.aliases) && a.aliases.length
      ? `<div class="chip-line">${a.aliases.map((x) => `<span class="mini-chip">${esc(x)}</span>`).join('')}</div>` : '';
    const restoreBtn = a.forward_to
      ? `<button class="btn tiny" data-restore="${esc(a.address)}">恢复</button>`
      : `<button class="btn tiny" data-offboard="${esc(a.address)}">离职交接</button>`;
    const toggleBtn = a.forward_to ? ''
      : `<button class="btn tiny" data-toggle="${esc(a.address)}" data-disabled="${a.disabled}">${a.disabled ? '启用' : '停用'}</button>`;
    const dirLine = a.external_id ? `<div class="meta-line">目录 ID：${esc(a.external_id)}</div>` : '';
    const roleTag = a.role === 'admin' ? '<span class="badge info">租户管理员</span>' : a.role === 'auditor' ? '<span class="badge info">合规审计员</span>' : '';
    return `
    <tr>
      <td><b>${esc(a.address)}</b> ${roleTag}${a.display_name ? `<div class="err">${esc(a.display_name)}</div>` : ''}${aliasChips}${dirLine}</td>
      <td>${a.department ? `<span class="badge info">${esc(a.department)}</span>` : '<span class="muted">未分配</span>'}</td>
      <td>${esc(a.domain)}</td>
      <td>${fmtSize(a.quota_bytes)}</td>
      <td>${accountRisk(a)}</td>
      <td>${accountStatus(a)}</td>
      <td>${badge(a.sync_state)}${a.last_error ? `<div class="err">${esc(a.last_error)}</div>` : ''}</td>
      <td class="ops">
        <button class="btn tiny" data-edit="${esc(a.address)}">编辑</button>
        <button class="btn tiny" data-reset-pwd="${esc(a.address)}" title="重置登录密码">${ICONS.key}</button>
        <button class="btn tiny" data-wipe="${esc(a.address)}" title="远程擦除该账号已绑定设备的邮件缓存并吊销全部会话">远程擦除</button>
        <button class="btn tiny" data-mfa-reset="${esc(a.address)}" title="重置该账号的二次验证">重置MFA</button>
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
        <thead><tr><th>邮箱 / 别名</th><th>部门</th><th>域名</th><th>容量</th><th>外发风控</th><th>状态</th><th>同步</th><th>操作</th></tr></thead>
        <tbody>${rows}</tbody></table></div>`}
    <div id="drawer"></div>`;

  root.querySelector('#a-new').addEventListener('click', () => accountForm(root, ctx, departments));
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
    b.addEventListener('click', () => accountEditForm(root, ctx, a, departments));
  });
  root.querySelectorAll('[data-reset-pwd]').forEach((b) => {
    const a = data.items.find((x) => x.address === b.dataset.resetPwd);
    b.addEventListener('click', () => accountPasswordForm(root, ctx, a));
  });
  root.querySelectorAll('[data-wipe]').forEach((b) => {
    b.addEventListener('click', async () => {
      const addr = b.dataset.wipe;
      if (!confirm(`远程擦除 ${addr} 已绑定设备上的邮件缓存并吊销全部会话？\n该操作不可撤销，设备需重新登录。`)) return;
      try {
        const r = await ctx.api(`/accounts/${encodeURIComponent(addr)}/wipe`, { method: 'POST', body: '{}' });
        ctx.toast(`已吊销会话并清理 ${r.devices_notified || 0} 台设备`, 'ok');
      } catch (e) {
        ctx.toast(e.message, 'bad');
      }
    });
  });
  root.querySelectorAll('[data-mfa-reset]').forEach((b) => {
    b.addEventListener('click', async () => {
      const addr = b.dataset.mfaReset;
      if (!confirm(`重置 ${addr} 的二次验证？重置后该账号将暂时不再要求动态验证码，旧会话会失效。`)) return;
      try {
        await ctx.api(`/accounts/${encodeURIComponent(addr)}/mfa-reset`, { method: 'POST', body: '{}' });
        ctx.toast('二次验证已重置', 'ok');
      } catch (e) {
        ctx.toast(e.message, 'bad');
      }
    });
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

function accountPasswordForm(root, ctx, a) {
  const box = root.querySelector('#drawer');
  if (!a) return;
  box.innerHTML = `<div class="drawer-mask"></div>
    <form class="drawer" id="apf">
      <h3>重置登录密码 · ${esc(a.address)}</h3>
      <p class="sub">重置后该账号的网页会话会立即失效，需要使用新密码重新登录。</p>
      <label class="field"><span>新密码</span>
        <input id="ap-pwd" type="password" autocomplete="new-password" placeholder="至少 10 位且包含大小写、数字与符号" required>
        <em>口令将写入引擎账号；适用于目录同步/批量导入创建的账号首次设置密码</em>
      </label>
      <div class="drawer-ops">
        <button type="button" class="btn ghost" id="ap-cancel">取消</button>
        <button type="submit" class="btn primary">确认重置</button>
      </div>
    </form>`;
  const close = () => { box.innerHTML = ''; };
  box.querySelector('.drawer-mask').addEventListener('click', close);
  box.querySelector('#ap-cancel').addEventListener('click', close);
  box.querySelector('#apf').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const password = box.querySelector('#ap-pwd').value;
    const btn = ev.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      await ctx.api(`/accounts/${encodeURIComponent(a.address)}/password`, {
        method: 'POST', body: JSON.stringify({ password }),
      });
      ctx.toast('登录密码已重置，旧网页会话已失效', 'ok');
      close();
    } catch (e) {
      ctx.toast(e.message, 'bad');
      btn.disabled = false;
    }
  });
}

function parseAddressLines(text) {
  return text.split(/[\n,，;；]+/).map((x) => x.trim()).filter(Boolean);
}

function accountEditForm(root, ctx, a, departments = []) {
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
      <label class="field"><span>所属部门</span>
        <select id="ae-dept">
          <option value="">未分配</option>
          ${departments.map((d) => `<option value="${esc(d.name)}" ${a.department === d.name ? 'selected' : ''}>${esc(d.name)}</option>`).join('')}
        </select>
        <em>归属部门后会自动加入该部门的动态邮件组，调整部门会同时更新新旧两个组</em>
      </label>
      <label class="field"><span>账号别名</span>
        <textarea id="ae-alias" rows="3" placeholder="每行一个地址，例如 sales@example.com">${esc((a.aliases || []).join('\n'))}</textarea>
        <em>别名与主邮箱共用同一收件箱，也可作为发件身份；域名需已登记</em>
      </label>
      <label class="field"><span>租户角色</span>
        <select id="ae-role">
          <option value="user" ${a.role !== 'admin' && a.role !== 'auditor' ? 'selected' : ''}>普通成员</option>
          <option value="admin" ${a.role === 'admin' ? 'selected' : ''}>租户管理员（可管理本租户域名、账号、共享邮箱、模板与 Webhook）</option>
          <option value="auditor" ${a.role === 'auditor' ? 'selected' : ''}>合规审计员（只读检索与导出归档邮件，不能管理账号）</option>
        </select>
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
    const department = box.querySelector('#ae-dept').value;
    const role = box.querySelector('#ae-role').value;
    const btn = ev.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      await ctx.api(`/accounts/${encodeURIComponent(a.address)}`, {
        method: 'PATCH',
        body: JSON.stringify({
          display_name, quota_bytes: Math.round(gb * 1024 ** 3), aliases,
          daily_send_limit, max_recipients, department, role,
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

function accountForm(root, ctx, departments = []) {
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
      <label class="field"><span>所属部门（选填）</span>
        <select id="af-dept">
          <option value="">未分配</option>
          ${departments.map((d) => `<option value="${esc(d.name)}">${esc(d.name)}</option>`).join('')}
        </select>
      </label>
      <label class="field"><span>初始口令</span>
        <input id="af-pwd" type="password" placeholder="至少 10 位，含三类字符" required>
        <em>口令只在创建时下发一次，本系统不保存明文</em>
      </label>
      <label class="field"><span>容量（GB）</span>
        <input id="af-quota" type="number" min="1" max="1024" value="5">
      </label>
      <label class="field"><span>账号角色</span>
        <select id="af-role">
          <option value="user">普通成员</option>
          <option value="admin">租户管理员</option>
          <option value="auditor">合规审计员（只读归档检索与导出）</option>
        </select>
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
    const department = box.querySelector('#af-dept').value;
    const password = box.querySelector('#af-pwd').value;
    const gb = Number(box.querySelector('#af-quota').value || 5);
    const role = box.querySelector('#af-role').value;
    const btn = ev.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      const r = await ctx.api('/accounts', {
        method: 'POST',
        body: JSON.stringify({
          address, display_name, password, quota_bytes: Math.round(gb * 1024 ** 3), department, role,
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
    const dyn = m.dynamic
      ? `<span class="badge info" style="margin-left:6px">部门动态组${m.department ? ` · ${esc(m.department)}` : ''}</span>` : '';
    const ops = m.dynamic
      ? '<span class="muted">由部门管理自动同步</span>'
      : `<button class="btn tiny" data-ml-edit="${esc(m.id)}">编辑</button>
        <button class="btn tiny danger" data-ml-del="${esc(m.id)}" data-addr="${esc(m.address)}">${ICONS.trash}</button>`;
    return `
    <tr>
      <td><b>${esc(m.address)}</b>${dyn}${m.description ? `<div class="err">${esc(m.description)}</div>` : ''}</td>
      <td><div class="chip-line">${recips || '<span class="muted">暂无成员</span>'}</div></td>
      <td class="ops">${ops}</td>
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

/* ---------------- 共享邮箱 ---------------- */
const SHARED_ROLE_LABEL = { readonly: '只读', reply: '可回复', send: '可代发' };

export async function renderSharedMailboxes(root, ctx) {
  let data, acctData = { items: [] };
  try {
    [data, acctData] = await Promise.all([ctx.api('/shared-mailboxes'), ctx.api('/accounts')]);
  } catch (e) {
    root.innerHTML = empty('无法读取共享邮箱', e.message);
    return;
  }
  const accounts = acctData.items || [];
  const rows = (data.items || []).map((m) => {
    const members = (m.members || []).map((x) =>
      `<span class="mini-chip">${esc(x.address)} <b class="role-tag role-${esc(x.role)}">${SHARED_ROLE_LABEL[x.role] || esc(x.role)}</b></span>`).join('');
    const risk = `<div class="meta-line">${m.daily_send_limit ? `每日 ${m.daily_send_limit} 封` : '每日不限'}</div>
      <div class="meta-line">${m.max_recipients ? `单封 ≤${m.max_recipients} 人` : '单封 ≤100 人'}</div>
      <div class="meta-line">${m.client_access ? 'IMAP / SMTP 已启用' : '客户端未就绪'}</div>`;
    return `
    <tr>
      <td><b>${esc(m.address)}</b>${m.display_name ? `<div class="meta-line">${esc(m.display_name)}</div>` : ''}
        ${m.description ? `<div class="err">${esc(m.description)}</div>` : ''}
        ${m.quota_bytes ? `<div class="meta-line">容量 ${fmtSize(m.quota_bytes)}</div>` : ''}</td>
      <td><div class="chip-line">${members || '<span class="muted">未委派成员</span>'}</div></td>
      <td>${risk}</td>
      <td class="muted">${fmtTime(m.created_at)}</td>
      <td class="ops">
        <button class="btn tiny" data-sm-client="${esc(m.address)}">客户端</button>
        <button class="btn tiny" data-sm-audit="${esc(m.address)}">发送记录</button>
        <button class="btn tiny" data-sm-edit="${esc(m.address)}">编辑</button>
        <button class="btn tiny danger" data-sm-del="${esc(m.address)}">${ICONS.trash}</button>
      </td>
    </tr>`;
  }).join('');

  root.innerHTML = `
    <section class="page-head">
      <div>
        <h2>共享邮箱</h2>
        <p class="sub">共 ${data.count} 个共享邮箱；sales@、support@ 等地址由多人按权限共同使用，无需共享密码</p>
      </div>
      <button class="btn primary" id="sm-new">${ICONS.plus}<span>新建共享邮箱</span></button>
    </section>
    <div class="notice-box" style="margin-bottom:14px">
      权限矩阵：<b>只读</b> 仅可查看与下载附件；<b>可回复</b> 可查看、回复/转发已有邮件，不能新建邮件；
      <b>可代发</b> 可新建、回复、整理邮件。网页发送都会记录实际操作人，并以「共享邮箱名义 + 操作人 Sender」发出。<br>
      需要 Outlook / 手机邮件客户端直连时，点击「客户端」查看或重置 IMAP/POP3/SMTP 密码；直连发信不受 Webmail 角色约束，也不记录网页操作人，请谨慎保管密码。
    </div>
    ${data.count === 0 ? empty('还没有共享邮箱', '创建 sales@、support@ 等共享地址，并委派团队成员')
      : `<div class="table-wrap"><table class="grid">
        <thead><tr><th>共享邮箱</th><th>委派成员与权限</th><th>外发风控 / 客户端</th><th>创建时间</th><th>操作</th></tr></thead>
        <tbody>${rows}</tbody></table></div>`}
    <div id="drawer"></div>`;

  root.querySelector('#sm-new').addEventListener('click', () => sharedMailboxForm(root, ctx, accounts));
  root.querySelectorAll('[data-sm-edit]').forEach((b) => {
    const m = data.items.find((x) => x.address === b.dataset.smEdit);
    b.addEventListener('click', () => sharedMailboxForm(root, ctx, accounts, m));
  });
  root.querySelectorAll('[data-sm-audit]').forEach((b) => {
    const m = data.items.find((x) => x.address === b.dataset.smAudit);
    b.addEventListener('click', () => sharedAuditDrawer(root, ctx, m));
  });
  root.querySelectorAll('[data-sm-client]').forEach((b) => {
    const m = data.items.find((x) => x.address === b.dataset.smClient);
    b.addEventListener('click', () => sharedClientDrawer(root, ctx, m));
  });
  root.querySelectorAll('[data-sm-del]').forEach((b) => {
    b.addEventListener('click', async () => {
      const addr = b.dataset.smDel;
      if (!confirm(`删除共享邮箱 ${addr}？其引擎账号与全部邮件将一并删除，且不可恢复。`)) return;
      try {
        await ctx.api(`/shared-mailboxes/${encodeURIComponent(addr)}`, { method: 'DELETE' });
        ctx.toast('共享邮箱已删除', 'ok');
        renderSharedMailboxes(root, ctx);
      } catch (e) {
        ctx.toast(e.message, 'bad');
      }
    });
  });
}

function sharedMemberRow(accounts, m = { address: '', role: 'readonly' }) {
  const opts = accounts.map((a) =>
    `<option value="${esc(a.address)}" ${a.address === m.address ? 'selected' : ''}>${esc(a.address)}${a.display_name ? ` · ${esc(a.display_name)}` : ''}${a.disabled ? '（已停用）' : ''}</option>`).join('');
  const roles = Object.entries(SHARED_ROLE_LABEL).map(([v, label]) =>
    `<option value="${v}" ${m.role === v ? 'selected' : ''}>${label}</option>`).join('');
  return `<div class="sm-mrow">
    <select class="sm-m-addr">${opts}</select>
    <select class="sm-m-role">${roles}</select>
    <button type="button" class="btn tiny danger sm-m-del" title="移除该成员">×</button>
  </div>`;
}

function sharedMailboxForm(root, ctx, accounts, m = null) {
  const box = root.querySelector('#drawer');
  const editing = !!m;
  const quotaGb = editing ? Math.max(1, Math.round((m.quota_bytes || 0) / (1024 ** 3))) : 5;
  const memberRows = (m?.members || []).map((x) => sharedMemberRow(accounts, x)).join('');
  box.innerHTML = `<div class="drawer-mask"></div>
    <form class="drawer wide" id="smf">
      <h3>${editing ? '编辑共享邮箱' : '新建共享邮箱'}</h3>
      <div class="form-grid">
        <label class="field"><span>共享邮箱地址</span>
          <input id="sm-addr" value="${editing ? esc(m.address) : ''}" placeholder="sales@example.com" autocomplete="off" ${editing ? 'disabled' : 'required'}>
          <em>${editing ? '共享邮箱地址不可修改' : '将在引擎中创建独立账号，成员无需知道其密码'}</em>
        </label>
        <label class="field"><span>显示名</span>
          <input id="sm-name" value="${editing ? esc(m.display_name || '') : ''}" placeholder="销售团队 / 客服邮箱" maxlength="64">
        </label>
      </div>
      <label class="field"><span>说明</span>
        <input id="sm-desc" value="${editing ? esc(m.description || '') : ''}" placeholder="例如：官网询盘与订单通知共用邮箱" maxlength="200">
      </label>
      <div class="form-grid three">
        <label class="field"><span>容量（GB）</span>
          <input id="sm-quota" type="number" min="1" max="1024" value="${quotaGb}">
        </label>
        <label class="field"><span>单日外发上限（封）</span>
          <input id="sm-daily" type="number" min="0" max="100000" value="${editing ? (m.daily_send_limit || 0) : 0}">
          <em>0 表示不限；同步引擎限速</em>
        </label>
        <label class="field"><span>单封收件人上限（人）</span>
          <input id="sm-max" type="number" min="0" max="1000" value="${editing ? (m.max_recipients || 0) : 0}">
          <em>0 表示默认 100</em>
        </label>
      </div>
      <div class="field"><span>委派成员与权限</span>
        <div id="sm-members" class="sm-members">${memberRows}</div>
        <button type="button" class="btn tiny" id="sm-add-member" ${accounts.length === 0 ? 'disabled' : ''}>${ICONS.plus}<span>添加成员</span></button>
        <em>${accounts.length === 0 ? '还没有普通邮箱账号，请先到「账号」页开设邮箱后再委派成员' : '同一成员只能出现一次；权限可选只读 / 可回复 / 可代发'}</em>
      </div>
      <div class="drawer-ops">
        <button type="button" class="btn ghost" id="sm-cancel">取消</button>
        <button type="submit" class="btn primary">${editing ? '保存' : '创建'}</button>
      </div>
    </form>`;
  const close = () => { box.innerHTML = ''; };
  const listEl = box.querySelector('#sm-members');
  const bindRows = () => {
    listEl.querySelectorAll('.sm-m-del').forEach((b) => {
      b.onclick = () => b.closest('.sm-mrow').remove();
    });
  };
  bindRows();
  box.querySelector('.drawer-mask').addEventListener('click', close);
  box.querySelector('#sm-cancel').addEventListener('click', close);
  box.querySelector('#sm-add-member').addEventListener('click', () => {
    listEl.insertAdjacentHTML('beforeend', sharedMemberRow(accounts));
    bindRows();
  });
  box.querySelector('#smf').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const address = box.querySelector('#sm-addr').value.trim();
    const display_name = box.querySelector('#sm-name').value.trim();
    const description = box.querySelector('#sm-desc').value.trim();
    const quotaGbVal = Number(box.querySelector('#sm-quota').value) || 5;
    const daily_send_limit = Number(box.querySelector('#sm-daily').value) || 0;
    const max_recipients = Number(box.querySelector('#sm-max').value) || 0;
    const members = [];
    listEl.querySelectorAll('.sm-mrow').forEach((row) => {
      const addr = row.querySelector('.sm-m-addr').value;
      const role = row.querySelector('.sm-m-role').value;
      if (addr) members.push({ address: addr, role });
    });
    const btn = ev.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      if (editing) {
        await ctx.api(`/shared-mailboxes/${encodeURIComponent(m.address)}`, {
          method: 'PATCH',
          body: JSON.stringify({
            display_name, description, members,
            quota_bytes: Math.round(quotaGbVal * 1024 ** 3),
            daily_send_limit, max_recipients,
          }),
        });
        ctx.toast('共享邮箱已更新', 'ok');
      } else {
        await ctx.api('/shared-mailboxes', {
          method: 'POST',
          body: JSON.stringify({
            address, display_name, description, members,
            quota_bytes: Math.round(quotaGbVal * 1024 ** 3),
            daily_send_limit, max_recipients,
          }),
        });
        ctx.toast('共享邮箱已创建并同步到引擎', 'ok');
      }
      close();
      renderSharedMailboxes(root, ctx);
    } catch (e) {
      ctx.toast(e.message, 'bad');
      btn.disabled = false;
    }
  });
}

function sharedClientDrawer(root, ctx, m) {
  const box = root.querySelector('#drawer');
  if (!m) return;
  const host = location.hostname || 'mail.example.com';
  box.innerHTML = `<div class="drawer-mask"></div>
    <div class="drawer wide">
      <h3>客户端接入 · ${esc(m.address)}</h3>
      <p class="sub">使用共享邮箱账号密码登录 Outlook / 手机邮件客户端；重置密码后旧密码无法再次登录。</p>
      <div class="client-grid">
        <div class="client-card"><span>IMAP</span><b>${esc(host)}</b><em>端口 993 · SSL/TLS</em></div>
        <div class="client-card"><span>SMTP</span><b>${esc(host)}</b><em>端口 587 · STARTTLS</em></div>
        <div class="client-card"><span>POP3</span><b>${esc(host)}</b><em>端口 995 · SSL/TLS</em></div>
      </div>
      <div class="client-box">
        <div class="meta-line">登录账号：<code>${esc(m.address)}</code></div>
        <div id="smc-secret-line" class="meta-line">客户端密码：已加密保存，点击「显示密码」查看</div>
        <div class="client-ops">
          <button type="button" class="btn tiny primary" id="smc-show">显示密码</button>
          <button type="button" class="btn tiny" id="smc-copy" disabled>复制账号配置</button>
          <button type="button" class="btn tiny danger" id="smc-rotate">重置密码</button>
        </div>
      </div>
      <div class="notice-box" style="margin-top:14px">
        查看密码与重置密码都会写入操作留痕。直连客户端发信使用共享邮箱名义，无法像 Webmail 一样记录实际操作人；如团队协作回复客户，建议优先使用 Webmail 并分配权限。
      </div>
      <div class="drawer-ops"><button type="button" class="btn ghost" id="smc-close">关闭</button></div>
    </div>`;
  const close = () => { box.innerHTML = ''; };
  let current = null;
  const renderCred = (data) => {
    current = data;
    box.querySelector('#smc-secret-line').innerHTML = `客户端密码：<code class="smc-pwd">${esc(data.password)}</code>`;
    box.querySelector('#smc-copy').disabled = false;
  };
  box.querySelector('.drawer-mask').addEventListener('click', close);
  box.querySelector('#smc-close').addEventListener('click', close);
  box.querySelector('#smc-show').addEventListener('click', async (ev) => {
    const btn = ev.currentTarget;
    btn.disabled = true;
    try {
      const data = await ctx.api(`/shared-mailboxes/${encodeURIComponent(m.address)}/client-credentials`);
      renderCred(data);
      btn.textContent = '刷新密码';
      btn.disabled = false;
    } catch (e) {
      ctx.toast(e.message, 'bad');
      btn.disabled = false;
    }
  });
  box.querySelector('#smc-copy').addEventListener('click', async () => {
    if (!current) return;
    const text = `邮箱账号：${current.username}\n客户端密码：${current.password}\nIMAP：${current.imap.host}:${current.imap.port}（${current.imap.security}）\nSMTP：${current.smtp.host}:${current.smtp.port}（${current.smtp.security}）\nPOP3：${current.pop3.host}:${current.pop3.port}（${current.pop3.security}）`;
    const ok = await copyPlainText(text);
    ctx.toast(ok ? '账号配置已复制' : '复制失败，请手动选择文本复制', ok ? 'ok' : 'warn');
  });
  box.querySelector('#smc-rotate').addEventListener('click', async () => {
    if (!confirm(`重置 ${m.address} 的客户端密码？已配置该密码的设备需要重新填写新密码。`)) return;
    const btn = box.querySelector('#smc-rotate');
    btn.disabled = true;
    try {
      const data = await ctx.api(`/shared-mailboxes/${encodeURIComponent(m.address)}/client-password/rotate`, { method: 'POST' });
      renderCred(data);
      ctx.toast('客户端密码已重置，请复制新密码', 'ok');
      btn.disabled = false;
    } catch (e) {
      ctx.toast(e.message, 'bad');
      btn.disabled = false;
    }
  });
}

function sharedAuditDrawer(root, ctx, m) {
  const box = root.querySelector('#drawer');
  if (!m) return;
  box.innerHTML = `<div class="drawer-mask"></div>
    <div class="drawer wide">
      <h3>发送记录 · ${esc(m.address)}</h3>
      <p class="sub">记录通过该共享邮箱发出的邮件与操作人，最新在前</p>
      <div id="sm-audit-body"><div class="skeleton-grid"><div class="sk-card"></div></div></div>
      <div class="drawer-ops"><button type="button" class="btn ghost" id="sm-audit-close">关闭</button></div>
    </div>`;
  const close = () => { box.innerHTML = ''; };
  box.querySelector('.drawer-mask').addEventListener('click', close);
  box.querySelector('#sm-audit-close').addEventListener('click', close);
  ctx.api(`/shared-mailboxes/${encodeURIComponent(m.address)}/audit`).then((data) => {
    const body = box.querySelector('#sm-audit-body');
    if (!body) return;
    if (!data.items?.length) {
      body.innerHTML = `<div class="empty"><div class="empty-title">暂无发送记录</div><div class="empty-hint">成员以该共享邮箱发出邮件后会出现在这里</div></div>`;
      return;
    }
    body.innerHTML = `<div class="audit-list">${data.items.map((e) => `
      <div class="audit-row">
        <div class="audit-head"><b>${esc(e.actor)}</b><time>${fmtTime(e.at)}</time></div>
        <div class="audit-detail">${esc(e.detail || '')}</div>
      </div>`).join('')}</div>`;
  }).catch((e) => {
    const body = box.querySelector('#sm-audit-body');
    if (body) body.innerHTML = `<div class="empty"><div class="empty-title">读取发送记录失败</div><div class="empty-hint">${esc(e.message)}</div></div>`;
  });
}

/* ---------------- 部门与动态邮件组 ---------------- */
export async function renderDepartments(root, ctx) {
  let data;
  try {
    data = await ctx.api('/departments');
  } catch (e) {
    root.innerHTML = empty('无法读取部门列表', e.message);
    return;
  }
  const rows = (data.items || []).map((d) => {
    const members = (d.members || []).map((x) => `<span class="mini-chip">${esc(x)}</span>`).join('');
    return `
    <tr>
      <td><b>${esc(d.name)}</b>${d.description ? `<div class="meta-line">${esc(d.description)}</div>` : ''}</td>
      <td>${d.group_address ? `<code>${esc(d.group_address)}</code>` : '<span class="muted">未启用动态组</span>'}</td>
      <td><div class="meta-line">活跃成员 ${d.member_count} 人</div><div class="chip-line">${members || '<span class="muted">暂无正常状态成员</span>'}</div></td>
      <td class="ops">
        <button class="btn tiny" data-dept-edit="${esc(d.name)}">编辑</button>
        <button class="btn tiny danger" data-dept-del="${esc(d.name)}">${ICONS.trash}</button>
      </td>
    </tr>`;
  }).join('');

  root.innerHTML = `
    <section class="page-head">
      <div>
        <h2>部门与动态邮件组</h2>
        <p class="sub">共 ${data.count} 个部门；部门成员的入职、转岗、离职交接与恢复会自动同步到对应邮件组</p>
      </div>
      <div class="head-ops">
        <button class="btn ghost" id="dept-sync">${ICONS.refresh}<span>同步全部动态组</span></button>
        <button class="btn primary" id="dept-new">${ICONS.plus}<span>新建部门</span></button>
      </div>
    </section>
    <div class="notice-box" style="margin-bottom:14px">
      动态组成员由「账号」页的所属部门自动维护：仅包含已同步、未停用、未离职交接的账号。
      成员变动后自动更新引擎邮件组；这里也可以手动触发全量同步进行修复。
    </div>
    ${data.count === 0 ? empty('还没有部门', '新建部门并设置动态组地址（如 dev@example.com），再把账号分配到部门')
      : `<div class="table-wrap"><table class="grid">
        <thead><tr><th>部门</th><th>动态组地址</th><th>活跃成员</th><th>操作</th></tr></thead>
        <tbody>${rows}</tbody></table></div>`}
    <div id="drawer"></div>`;

  root.querySelector('#dept-new').addEventListener('click', () => departmentForm(root, ctx));
  root.querySelector('#dept-sync').addEventListener('click', async (ev) => {
    const btn = ev.currentTarget;
    btn.disabled = true;
    try {
      const r = await ctx.api('/departments/sync', { method: 'POST' });
      ctx.toast(`动态组同步完成：成功 ${r.synced} 个，失败 ${r.failed} 个`, r.failed ? 'warn' : 'ok');
      renderDepartments(root, ctx);
    } catch (e) {
      ctx.toast(e.message, 'bad');
      btn.disabled = false;
    }
  });
  root.querySelectorAll('[data-dept-edit]').forEach((b) => {
    const d = data.items.find((x) => x.name === b.dataset.deptEdit);
    b.addEventListener('click', () => departmentForm(root, ctx, d));
  });
  root.querySelectorAll('[data-dept-del]').forEach((b) => {
    b.addEventListener('click', async () => {
      const name = b.dataset.deptDel;
      if (!confirm(`删除部门「${name}」？请先确保部门下没有账号。`)) return;
      try {
        await ctx.api(`/departments/${encodeURIComponent(name)}`, { method: 'DELETE' });
        ctx.toast('部门已删除', 'ok');
        renderDepartments(root, ctx);
      } catch (e) {
        ctx.toast(e.message, 'bad');
      }
    });
  });
}

function departmentForm(root, ctx, d = null) {
  const box = root.querySelector('#drawer');
  const editing = !!d;
  box.innerHTML = `<div class="drawer-mask"></div>
    <form class="drawer" id="deptf">
      <h3>${editing ? '编辑部门' : '新建部门'}</h3>
      <label class="field"><span>部门名称</span>
        <input id="dept-name" value="${editing ? esc(d.name) : ''}" placeholder="例如：研发部 / 客服部" maxlength="40" ${editing ? 'disabled' : 'required'}>
        <em>${editing ? '部门名称创建后不可修改' : '账号编辑时可选择所属部门，名称将显示在账号与邮件组中'}</em>
      </label>
      <label class="field"><span>部门说明</span>
        <input id="dept-desc" value="${editing ? esc(d.description || '') : ''}" placeholder="选填，例如：负责产品研发与发布" maxlength="200">
      </label>
      <label class="field"><span>动态邮件组地址</span>
        <input id="dept-group" value="${editing ? esc(d.group_address || '') : ''}" placeholder="例如：dev@example.com（留空表示暂不启用）" autocomplete="off">
        <em>创建或修改后立即按部门当前活跃成员同步到引擎 MailingList；地址所属域名需已登记，且不能与邮箱/共享邮箱冲突</em>
      </label>
      <div class="drawer-ops">
        <button type="button" class="btn ghost" id="dept-cancel">取消</button>
        <button type="submit" class="btn primary">${editing ? '保存' : '创建'}</button>
      </div>
    </form>`;
  const close = () => { box.innerHTML = ''; };
  box.querySelector('.drawer-mask').addEventListener('click', close);
  box.querySelector('#dept-cancel').addEventListener('click', close);
  box.querySelector('#deptf').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const name = box.querySelector('#dept-name').value.trim();
    const description = box.querySelector('#dept-desc').value.trim();
    const group_address = box.querySelector('#dept-group').value.trim();
    const btn = ev.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      if (editing) {
        await ctx.api(`/departments/${encodeURIComponent(d.name)}`, {
          method: 'PATCH',
          body: JSON.stringify({ description, group_address }),
        });
        ctx.toast('部门已更新并同步动态组', 'ok');
      } else {
        await ctx.api('/departments', {
          method: 'POST',
          body: JSON.stringify({ name, description, group_address }),
        });
        ctx.toast('部门已创建', 'ok');
      }
      close();
      renderDepartments(root, ctx);
    } catch (e) {
      ctx.toast(e.message, 'bad');
      btn.disabled = false;
    }
  });
}

/* ---------------- 目录同步（SCIM 2.0 + CSV 批量导入） ---------------- */
function directoryResultHTML(data, dryRun) {
  const items = data.items || [];
  const head = dryRun
    ? `预演完成：将创建 ${data.created} 个，将更新 ${data.updated} 个，校验失败 ${data.failed} 个`
    : `导入完成：创建 ${data.created} 个，更新 ${data.updated} 个，失败 ${data.failed} 个`;
  const failed = items.filter((x) => x.status === 'failed');
  const withPwd = items.filter((x) => x.initial_password);
  const displayItems = items.slice(0, 120);
  const rows = displayItems.map((x) => `
    <tr>
      <td>${esc(x.address || '—')}</td>
      <td>${x.action === 'create' ? '创建' : x.action === 'update' ? '更新' : '失败'}</td>
      <td>${x.status === 'ok' ? '<span class="badge ok">成功</span>' : x.status === 'would_ok' ? '<span class="badge info">可执行</span>' : '<span class="badge bad">失败</span>'}</td>
      <td class="muted">${esc(x.error || '—')}</td>
    </tr>`).join('');
  const pwdBlock = withPwd.length ? `
    <div class="dir-pwd-box">
      <div class="dir-pwd-head">
        <b>初始密码（仅本次展示）</b>
        <button type="button" class="btn tiny" id="dir-copy-pwd">复制全部初始密码</button>
      </div>
      <p class="sub">以下账号未提供密码，系统已生成随机强密码；请立即保存并分别通知使用者，关闭页面后不再明文展示。</p>
      <div class="audit-list">${withPwd.map((x) => `
        <div class="audit-row"><b>${esc(x.address)}</b><code>${esc(x.initial_password)}</code></div>`).join('')}</div>
    </div>` : '';
  return `<div class="dir-result-head">
      <b>${head}</b>
      ${failed.length ? `<span class="muted">失败明细见下表</span>` : ''}
    </div>
    ${pwdBlock}
    ${items.length ? `<div class="table-wrap dir-result-table"><table class="grid">
      <thead><tr><th>邮箱地址</th><th>动作</th><th>结果</th><th>说明</th></tr></thead>
      <tbody>${rows}</tbody></table></div>` : ''}
    ${items.length > displayItems.length ? `<p class="sub">仅展示前 ${displayItems.length} 条，共 ${items.length} 条。</p>` : ''}`;
}

export async function renderDirectory(root, ctx, highlightToken = '') {
  let cfg, domData;
  try {
    [cfg, domData] = await Promise.all([ctx.api('/directory/scim'), ctx.api('/domains')]);
  } catch (e) {
    root.innerHTML = empty('无法读取目录同步配置', e.message);
    return;
  }
  const domains = domData.items || [];
  const selectedDomain = cfg.default_domain || '';
  const domainOpts = `<option value="">未设置（要求填写完整邮箱地址）</option>` + domains.map((d) =>
    `<option value="${esc(d.name)}" ${d.name === selectedDomain ? 'selected' : ''}>${esc(d.name)}</option>`).join('');
  const endpoint = `${location.origin}/scim/v2`;
  const tokenBox = highlightToken ? `
    <div class="token-box">
      <div class="dir-pwd-head">
        <b>SCIM 接入令牌（仅本次展示）</b>
        <button type="button" class="btn tiny" id="dir-copy-token">复制令牌</button>
      </div>
      <p class="sub">请立即复制到目录服务（飞书 / 企业微信 / Okta / Azure AD 等）的 SCIM 配置中；关闭或刷新页面后不再显示明文。</p>
      <code id="dir-token-value">${esc(highlightToken)}</code>
    </div>` : '';
  const statusBadge = cfg.enabled
    ? '<span class="badge ok">已启用</span>'
    : cfg.token_hint ? '<span class="badge wait">已停用</span>' : '<span class="badge wait">未配置</span>';
  const lastSync = cfg.last_sync_at
    ? `${fmtTime(cfg.last_sync_at)} · ${esc(cfg.last_sync_target || '—')} · ${esc(cfg.last_sync_result || '—')}`
    : '暂无同步记录';
  const scimActions = (cfg.token_hint
    ? `<button class="btn tiny" id="dir-token-create">轮换令牌</button>
       ${cfg.enabled ? '<button class="btn tiny" id="dir-scim-disable">停用接入</button>' : '<button class="btn tiny primary" id="dir-scim-enable">启用接入</button>'}
       <button class="btn tiny danger" id="dir-scim-revoke">撤销令牌</button>`
    : '<button class="btn primary" id="dir-token-create">生成接入令牌</button>');

  root.innerHTML = `
    <section class="page-head">
      <div>
        <h2>目录同步</h2>
        <p class="sub">把企业目录（HR / 飞书 / 企业微信 / Okta / Azure AD）的账号与部门变更同步到立言邮</p>
      </div>
      <button class="btn ghost" id="dir-refresh">${ICONS.refresh}<span>刷新</span></button>
    </section>
    <div class="dir-grid">
      <section class="panel-card">
        <div class="panel-head">
          <div><h3>SCIM 2.0 入站</h3><p class="sub">由目录服务主动推送 Users / Groups，组会映射为部门并自动同步动态邮件组</p></div>
          ${statusBadge}
        </div>
        ${tokenBox}
        <div class="dir-kv">
          <div><span>SCIM 端点（Base URL）</span><code>${esc(endpoint)}</code></div>
          <div><span>令牌提示</span><b>${cfg.token_hint ? `尾号 ${esc(cfg.token_hint)}` : '未生成'}</b></div>
          <div><span>最近同步</span><b>${lastSync}</b></div>
        </div>
        <label class="field"><span>默认域名</span>
          <select id="dir-domain">${domainOpts}</select>
          <em>目录推送未带 @ 的用户名时自动补全此域名；已有完整地址时以其域名为准</em>
        </label>
        <div class="dir-actions">${scimActions}</div>
        <div class="notice-box">
          客户端配置：在目录服务中填写上方 SCIM 端点与 Bearer Token 即可。支持标准 SCIM 2.0 Users / Groups 的创建、更新、停用与成员调整；删除用户为停用并保留历史邮件。组地址可通过扩展字段 <code>urn:immutera:mail:groupAddress</code> 的 <code>groupAddress</code> 提供，或在部门页补充。
        </div>
      </section>

      <section class="panel-card">
        <div class="panel-head">
          <div><h3>CSV 批量导入</h3><p class="sub">适合从 HR 系统导出名单批量开账号；支持预演校验，预演不会写入任何数据</p></div>
          <button class="btn tiny" id="dir-template">下载模板</button>
        </div>
        <div class="dir-upload-row">
          <label class="btn tiny" for="dir-csv-file">选择 CSV 文件</label>
          <input type="file" id="dir-csv-file" accept=".csv,text/csv,text/plain" hidden>
          <span class="muted">也可直接粘贴 CSV 内容；单次最多 500 行，大小不超过 512 KB</span>
        </div>
        <label class="field"><span>CSV 内容</span>
          <textarea id="dir-csv" rows="8" placeholder="邮箱地址,姓名,部门,停用,别名,单日外发上限,单封收件人上限,密码&#10;alice@example.com,爱丽丝,研发部,正常,,50,20,&quot;StrongPass-123!&quot;&#10;bob@example.com,鲍勃,市场部,停用,,,,"></textarea>
          <em>表头可用中文或英文：地址列必须为 address / email / 邮箱地址；缺省密码的新账号会自动生成随机初始密码并在结果中展示一次</em>
        </label>
        <div class="dir-actions">
          <button class="btn ghost" id="dir-dry">仅预演校验</button>
          <button class="btn primary" id="dir-import">开始导入</button>
        </div>
        <div id="dir-result" class="dir-result"></div>
      </section>
    </div>`;

  root.querySelector('#dir-refresh').addEventListener('click', () => renderDirectory(root, ctx));
  const copyBtn = root.querySelector('#dir-copy-token');
  if (copyBtn) {
    copyBtn.addEventListener('click', async () => {
      const ok = await copyPlainText(highlightToken);
      ctx.toast(ok ? 'SCIM 令牌已复制' : '复制失败，请手动选择文本复制', ok ? 'ok' : 'warn');
    });
  }
  root.querySelector('#dir-domain').addEventListener('change', async (ev) => {
    try {
      await ctx.api('/directory/scim', {
        method: 'PATCH', body: JSON.stringify({ default_domain: ev.target.value }),
      });
      ctx.toast('默认域名已保存', 'ok');
    } catch (e) {
      ctx.toast(e.message, 'bad');
    }
  });
  root.querySelector('#dir-token-create').addEventListener('click', async () => {
    if (cfg.token_hint && !confirm('轮换 SCIM 令牌后，原令牌立即失效，需要同步更新目录服务配置。继续？')) return;
    try {
      const data = await ctx.api('/directory/scim/token', {
        method: 'POST', body: JSON.stringify({ default_domain: root.querySelector('#dir-domain').value }),
      });
      ctx.toast('SCIM 接入令牌已生成，请立即复制保存', 'ok');
      renderDirectory(root, ctx, data.token || '');
    } catch (e) {
      ctx.toast(e.message, 'bad');
    }
  });
  root.querySelector('#dir-scim-enable')?.addEventListener('click', async () => {
    try {
      await ctx.api('/directory/scim', { method: 'PATCH', body: JSON.stringify({ enabled: true }) });
      ctx.toast('SCIM 接入已启用', 'ok');
      renderDirectory(root, ctx);
    } catch (e) { ctx.toast(e.message, 'bad'); }
  });
  root.querySelector('#dir-scim-disable')?.addEventListener('click', async () => {
    try {
      await ctx.api('/directory/scim', { method: 'PATCH', body: JSON.stringify({ enabled: false }) });
      ctx.toast('SCIM 接入已停用', 'ok');
      renderDirectory(root, ctx);
    } catch (e) { ctx.toast(e.message, 'bad'); }
  });
  root.querySelector('#dir-scim-revoke')?.addEventListener('click', async () => {
    if (!confirm('撤销 SCIM 令牌？撤销后目录服务将无法再同步。')) return;
    try {
      await ctx.api('/directory/scim/token', { method: 'DELETE' });
      ctx.toast('SCIM 令牌已撤销', 'ok');
      renderDirectory(root, ctx);
    } catch (e) { ctx.toast(e.message, 'bad'); }
  });

  const fileInput = root.querySelector('#dir-csv-file');
  const csvArea = root.querySelector('#dir-csv');
  fileInput.addEventListener('change', async () => {
    const f = fileInput.files?.[0];
    if (!f) return;
    if (f.size > 512 * 1024) {
      ctx.toast('CSV 文件超过 512 KB，请拆分后导入', 'warn');
      fileInput.value = '';
      return;
    }
    csvArea.value = await f.text();
    ctx.toast(`已载入 ${f.name}`, 'ok');
  });
  root.querySelector('#dir-template').addEventListener('click', () => {
    const tpl = '邮箱地址,姓名,部门,停用,别名,单日外发上限,单封收件人上限,密码\n' +
      'alice@example.com,爱丽丝,研发部,正常,,50,20,"StrongPass-123!"\n' +
      'bob@example.com,鲍勃,市场部,正常,,,,' + '\n';
    const blob = new Blob([`\ufeff${tpl}`], { type: 'text/csv;charset=utf-8' });
    const a = document.createElement('a');
    a.href = URL.createObjectURL(blob);
    a.download = 'immutera-mail-directory-template.csv';
    document.body.appendChild(a);
    a.click();
    setTimeout(() => { URL.revokeObjectURL(a.href); a.remove(); }, 800);
  });
  const resultEl = root.querySelector('#dir-result');
  const runImport = async (dryRun) => {
    const csv = csvArea.value.trim();
    if (!csv) {
      ctx.toast('请先选择 CSV 文件或粘贴 CSV 内容', 'warn');
      csvArea.focus();
      return;
    }
    const buttons = [root.querySelector('#dir-dry'), root.querySelector('#dir-import')];
    buttons.forEach((b) => { b.disabled = true; });
    try {
      const data = await ctx.api('/directory/import', {
        method: 'POST',
        body: JSON.stringify({ csv, dry_run: dryRun, default_domain: root.querySelector('#dir-domain').value }),
      });
      resultEl.innerHTML = directoryResultHTML(data, dryRun);
      ctx.toast(dryRun ? '预演校验完成，未修改任何账号' : `导入完成：创建 ${data.created}，更新 ${data.updated}，失败 ${data.failed}`,
        data.failed ? 'warn' : 'ok');
      const copyPwd = resultEl.querySelector('#dir-copy-pwd');
      if (copyPwd) {
        copyPwd.addEventListener('click', async () => {
          const lines = (data.items || []).filter((x) => x.initial_password)
            .map((x) => `${x.address}\t${x.initial_password}`).join('\n');
          const ok = await copyPlainText(lines);
          ctx.toast(ok ? '初始密码已复制' : '复制失败，请手动选择复制', ok ? 'ok' : 'warn');
        });
      }
    } catch (e) {
      resultEl.innerHTML = `<div class="notice-box bad">${esc(e.message)}</div>`;
      ctx.toast(e.message, 'bad');
    } finally {
      buttons.forEach((b) => { b.disabled = false; });
    }
  };
  root.querySelector('#dir-dry').addEventListener('click', () => runImport(true));
  root.querySelector('#dir-import').addEventListener('click', () => {
    if (!confirm('确认执行 CSV 导入？会立即创建或更新账号并同步部门动态组。')) return;
    runImport(false);
  });
}

/* ---------------- 模板与统一企业签名档（第 7 期） ---------------- */
async function copyText(text) {
  try {
    if (navigator.clipboard && window.isSecureContext) { await navigator.clipboard.writeText(text); return true; }
  } catch {}
  try {
    const ta = document.createElement('textarea');
    ta.value = text; ta.style.position = 'fixed'; ta.style.opacity = '0';
    document.body.appendChild(ta); ta.select();
    const ok = document.execCommand('copy'); ta.remove(); return ok;
  } catch { return false; }
}

export async function renderTemplates(root, ctx) {
  let sig, tplData;
  try {
    [sig, tplData] = await Promise.all([ctx.api('/signature'), ctx.api('/templates')]);
  } catch (e) {
    root.innerHTML = empty('无法读取模板与签名档', e.message);
    return;
  }
  const templates = tplData.templates || [];
  const rows = templates.map((t) => `
    <tr>
      <td><b>${esc(t.name)}</b>${t.owner === '' || !t.owner ? ' <span class="badge info">全局</span>' : ''}</td>
      <td>${esc(t.subject || '（空主题）')}</td>
      <td class="muted">${esc(fmtTime(t.updated_at))}</td>
      <td class="ops">
        <button class="btn tiny" data-tpl-edit="${esc(t.id)}">编辑</button>
        <button class="btn tiny danger" data-tpl-del="${esc(t.id)}" data-name="${esc(t.name)}">${ICONS.trash}</button>
      </td>
    </tr>`).join('');
  root.innerHTML = `
    <section class="page-head">
      <div>
        <h2>模板与签名</h2>
        <p class="sub">邮件模板供写信时一键套用；统一企业签名档启用后由服务端强制追加到所有 Webmail 外发邮件</p>
      </div>
      <div class="head-ops">
        <button class="btn ghost" id="tpl-reload">${ICONS.refresh}<span>刷新</span></button>
      </div>
    </section>
    <div class="p7-grid">
      <section class="panel-card p7-card">
        <div class="panel-head"><div><h3>统一企业签名档</h3><p class="muted">强制下发 · 仅对经网关的 Webmail 发信生效（直连 SMTP 客户端不经过网关）</p></div>
          <span class="badge ${sig.enabled ? 'ok' : 'wait'}" id="sig-state">${sig.enabled ? '已启用' : '未启用'}</span></div>
        <label class="relay-check"><input type="checkbox" id="sig-enabled"${sig.enabled ? ' checked' : ''}>
          <span>启用强制统一签名档（所有成员的 Webmail 外发邮件末尾自动追加）</span></label>
        <label class="field"><span>签名内容</span>
          <textarea id="sig-text" rows="7" placeholder="例如：&#10;——&#10;深圳市优思迪科技有限公司&#10;联系人：张三 · 0755-xxxxxxx&#10;官网：https://www.ysdv.cn">${esc(sig.text || '')}</textarea>
          <em>最多 4000 字符；纯文本，自动空一行追加在正文与超大附件链接之后，不重复追加</em>
        </label>
        <div class="relay-actions"><button class="btn primary" id="sig-save">保存签名档</button>
          <span class="muted" id="sig-updated">${sig.updated_at ? '上次更新：' + esc(fmtTime(sig.updated_at)) : ''}</span></div>
      </section>
      <section class="panel-card p7-card">
        <div class="panel-head"><div><h3>邮件模板（${templates.length}）</h3><p class="muted">统一话术、报价单说明、售后回复等常用正文</p></div>
          <button class="btn primary" id="tpl-new">${ICONS.plus}<span>新建模板</span></button></div>
        ${templates.length === 0 ? `<div class="p7-empty">还没有模板，点击右上角「新建模板」创建第一条。</div>` : `
        <div class="table-wrap"><table class="grid">
          <thead><tr><th>模板名称</th><th>默认主题</th><th>更新时间</th><th>操作</th></tr></thead>
          <tbody>${rows}</tbody></table></div>`}
      </section>
    </div>
    <div id="tpl-drawer"></div>`;

  root.querySelector('#tpl-reload').addEventListener('click', () => renderTemplates(root, ctx));
  root.querySelector('#sig-save').addEventListener('click', async () => {
    const enabled = root.querySelector('#sig-enabled').checked;
    const text = root.querySelector('#sig-text').value;
    if (enabled && !text.trim()) { ctx.toast('启用签名档时签名内容不能为空', 'warn'); return; }
    const btn = root.querySelector('#sig-save');
    btn.disabled = true;
    try {
      const r = await ctx.api('/signature', { method: 'PUT', body: JSON.stringify({ enabled, text }) });
      root.querySelector('#sig-state').className = `badge ${r.signature.enabled ? 'ok' : 'wait'}`;
      root.querySelector('#sig-state').textContent = r.signature.enabled ? '已启用' : '未启用';
      root.querySelector('#sig-updated').textContent = '上次更新：' + fmtTime(r.signature.updated_at);
      ctx.toast(r.signature.enabled ? '签名档已保存并生效' : '签名档已保存（未启用）', 'ok');
    } catch (e) { ctx.toast(e.message, 'bad'); }
    finally { btn.disabled = false; }
  });
  root.querySelector('#tpl-new').addEventListener('click', () => templateDrawer(root, ctx, null));
  root.querySelectorAll('[data-tpl-edit]').forEach((b) => {
    const t = templates.find((x) => x.id === b.dataset.tplEdit);
    b.addEventListener('click', () => templateDrawer(root, ctx, t));
  });
  root.querySelectorAll('[data-tpl-del]').forEach((b) => {
    b.addEventListener('click', async () => {
      if (!confirm(`删除模板「${b.dataset.name}」？`)) return;
      try {
        await ctx.api('/templates/' + encodeURIComponent(b.dataset.tplDel), { method: 'DELETE' });
        ctx.toast('模板已删除', 'ok');
        renderTemplates(root, ctx);
      } catch (e) { ctx.toast(e.message, 'bad'); }
    });
  });
}

function templateDrawer(root, ctx, tpl) {
  const box = root.querySelector('#tpl-drawer');
  const editing = !!tpl;
  box.innerHTML = `<div class="drawer-mask"></div>
    <form class="drawer wide" id="tpl-form">
      <h3>${editing ? '编辑模板' : '新建模板'}</h3>
      <label class="field"><span>模板名称</span>
        <input id="tpl-name" maxlength="80" required placeholder="例如：报价回复 / 售后跟进" value="${editing ? esc(tpl.name) : ''}">
      </label>
      <label class="field"><span>默认主题</span>
        <input id="tpl-subject" maxlength="400" placeholder="例如：关于您的询价——优思迪科技" value="${editing ? esc(tpl.subject || '') : ''}">
      </label>
      <label class="field"><span>正文</span>
        <textarea id="tpl-body" rows="12" placeholder="模板正文（纯文本），写信时选择后会自动填入">${editing ? esc(tpl.body || '') : ''}</textarea>
      </label>
      <div class="drawer-ops">
        <button type="button" class="btn ghost" id="tpl-cancel">取消</button>
        <button type="submit" class="btn primary">${editing ? '保存' : '创建'}</button>
      </div>
    </form>`;
  const close = () => { box.innerHTML = ''; };
  box.querySelector('.drawer-mask').addEventListener('click', close);
  box.querySelector('#tpl-cancel').addEventListener('click', close);
  box.querySelector('#tpl-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const payload = {
      name: box.querySelector('#tpl-name').value.trim(),
      subject: box.querySelector('#tpl-subject').value.trim(),
      body: box.querySelector('#tpl-body').value,
    };
    if (!payload.name) { ctx.toast('请填写模板名称', 'warn'); return; }
    const btn = ev.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      if (editing) await ctx.api('/templates/' + encodeURIComponent(tpl.id), { method: 'PUT', body: JSON.stringify(payload) });
      else await ctx.api('/templates', { method: 'POST', body: JSON.stringify(payload) });
      ctx.toast(editing ? '模板已更新' : '模板已创建', 'ok');
      close();
      renderTemplates(root, ctx);
    } catch (e) { ctx.toast(e.message, 'bad'); btn.disabled = false; }
  });
}

/* ---------------- Webhook 跨系统联动（第 7 期） ---------------- */
export async function renderWebhooks(root, ctx) {
  let data, accounts, shared;
  try {
    [data, accounts, shared] = await Promise.all([
      ctx.api('/webhooks'), ctx.api('/accounts').catch(() => ({ items: [] })), ctx.api('/shared-mailboxes').catch(() => ({ items: [] })),
    ]);
  } catch (e) {
    root.innerHTML = empty('无法读取 Webhook 列表', e.message);
    return;
  }
  const hooks = data.webhooks || [];
  const cards = hooks.map((h) => {
    const deliveries = (h.deliveries || []).slice().reverse();
    const dRows = deliveries.map((d) => `<tr>
        <td>${esc(fmtTime(d.at))}</td><td><code>${esc(d.event)}</code></td>
        <td>${esc(d.subject || d.message_id || '—')}</td>
        <td><span class="badge ${d.status === 'ok' ? 'ok' : 'bad'}">${d.status === 'ok' ? '成功' : '失败'}${d.code ? ' · HTTP ' + d.code : ''}</span></td>
        <td class="muted">${esc(d.error || '')}</td></tr>`).join('');
    return `<section class="panel-card p7-card">
      <div class="panel-head">
        <div><h3>${esc(h.name)} <span class="badge ${h.enabled ? 'ok' : 'wait'}">${h.enabled ? '运行中' : '已停用'}</span>
          <span class="badge ${h.mailbox_kind === 'shared' ? 'info' : ''}">${h.mailbox_kind === 'shared' ? '共享邮箱' : '普通账号'}</span></h3>
          <p class="muted">监听 <b>${esc(h.address)}</b> 的新邮件 → <code>${esc(h.url)}</code></p></div>
        <div class="head-ops">
          <button class="btn tiny" data-wh-test="${esc(h.id)}">发送测试</button>
          <button class="btn tiny" data-wh-edit="${esc(h.id)}">编辑</button>
          <button class="btn tiny danger" data-wh-del="${esc(h.id)}" data-name="${esc(h.name)}">${ICONS.trash}</button>
        </div>
      </div>
      <div class="p7-meta">
        <span>最近轮询：<b>${esc(h.last_poll_at ? fmtTime(h.last_poll_at) : '尚未轮询')}</b></span>
        <span>最近结果：<b>${esc(h.last_result || '—')}</b></span>
        <span>游标：<b>${esc(h.last_seen_at ? fmtTime(h.last_seen_at) : '—')}</b></span>
      </div>
      <div class="p7-secret"><span class="muted">签名密钥</span>${h.signing_secret
        ? `<code>${esc(h.signing_secret)}</code><button class="btn tiny" data-wh-copy="${esc(h.id)}">复制</button>`
        : '<code>已隐藏（创建/编辑时仅展示一次，如需更换请编辑重设）</code>'}
        <span class="muted">签名算法：<code>HMAC-SHA256(secret, timestamp + "." + body)</code>，请求头 <code>X-Immutera-Signature</code></span>
      </div>
      ${deliveries.length ? `<details class="p7-deliveries"><summary>最近投递记录（${deliveries.length}）</summary>
        <div class="table-wrap"><table class="grid"><thead><tr><th>时间</th><th>事件</th><th>邮件/主题</th><th>状态</th><th>错误</th></tr></thead>
        <tbody>${dRows}</tbody></table></div></details>` : '<div class="p7-empty">还没有投递记录；新邮件到达或点击「发送测试」后会在这里显示结果。</div>'}
    </section>`;
  }).join('');
  root.innerHTML = `
    <section class="page-head">
      <div>
        <h2>Webhook 联动</h2>
        <p class="sub">指定邮箱收到新邮件时，网关按 HMAC-SHA256 签名实时推送到外部系统（客服工单 / 订单跟进 / 审批流）</p>
      </div>
      <div class="head-ops">
        <button class="btn ghost" id="wh-reload">${ICONS.refresh}<span>刷新</span></button>
        <button class="btn primary" id="wh-new">${ICONS.plus}<span>新建 Webhook</span></button>
      </div>
    </section>
    ${hooks.length === 0 ? empty('还没有 Webhook 订阅', '例如把 service@ 的新邮件推送到工单系统，或把 sales@ 的来信推送到 CRM') : cards}
    <section class="hint-block">
      <h3>接入说明</h3>
      <ol>
        <li>网关每 5 秒轮询被监听邮箱的收件箱，只推送创建/启用之后收到的新邮件，不回溯历史邮件。</li>
        <li>POST 请求为 JSON（<code>event: "message.received"</code>，含 from/to/subject/preview/text_body/attachments）；附带 <code>X-Immutera-Timestamp</code>、<code>X-Immutera-Delivery</code>、<code>X-Immutera-Signature</code>。</li>
        <li>接收端校验：<code>X-Immutera-Signature === "sha256=" + HMAC_SHA256(secret, X-Immutera-Timestamp + "." + rawBody)</code>，建议同时拒绝超过 5 分钟的时间戳防重放。</li>
        <li>普通账号需要填写邮箱密码用于轮询（AES-GCM 加密保存，不回显）；共享邮箱直接复用已有共享凭据。</li>
      </ol>
    </section>
    <div id="wh-drawer"></div>`;

  root.querySelector('#wh-reload').addEventListener('click', () => renderWebhooks(root, ctx));
  root.querySelector('#wh-new').addEventListener('click', () => webhookDrawer(root, ctx, null, accounts.items || [], shared.items || []));
  root.querySelectorAll('[data-wh-edit]').forEach((b) => {
    const h = hooks.find((x) => x.id === b.dataset.whEdit);
    b.addEventListener('click', () => webhookDrawer(root, ctx, h, accounts.items || [], shared.items || []));
  });
  root.querySelectorAll('[data-wh-del]').forEach((b) => {
    b.addEventListener('click', async () => {
      if (!confirm(`删除 Webhook「${b.dataset.name}」？外部系统将不再收到推送。`)) return;
      try {
        await ctx.api('/webhooks/' + encodeURIComponent(b.dataset.whDel), { method: 'DELETE' });
        ctx.toast('Webhook 已删除', 'ok');
        renderWebhooks(root, ctx);
      } catch (e) { ctx.toast(e.message, 'bad'); }
    });
  });
  root.querySelectorAll('[data-wh-copy]').forEach((b) => {
    const h = hooks.find((x) => x.id === b.dataset.whCopy);
    b.addEventListener('click', async () => {
      if (!h?.signing_secret) { ctx.toast('签名密钥已隐藏，请编辑重设后查看', 'warn'); return; }
      const ok = await copyText(h.signing_secret);
      ctx.toast(ok ? '签名密钥已复制' : '复制失败，请手动选择复制', ok ? 'ok' : 'warn');
    });
  });
  root.querySelectorAll('[data-wh-test]').forEach((b) => {
    b.addEventListener('click', async () => {
      b.disabled = true; b.textContent = '发送中…';
      try {
        const r = await ctx.api('/webhooks/' + encodeURIComponent(b.dataset.whTest) + '/test', { method: 'POST', body: '{}' });
        ctx.toast(r.ok ? '测试推送成功，接收端返回 2xx' : `测试推送失败：${r.delivery?.error || '请检查接收地址'}`, r.ok ? 'ok' : 'bad');
        renderWebhooks(root, ctx);
      } catch (e) { ctx.toast(e.message, 'bad'); b.disabled = false; b.textContent = '发送测试'; }
    });
  });
}

function webhookDrawer(root, ctx, h, accounts, shared) {
  const box = root.querySelector('#wh-drawer');
  const editing = !!h;
  const opts = [
    ...accounts.map((a) => `<option value="${esc(a.address)}">${esc(a.address)}（普通账号）</option>`),
    ...shared.map((m) => `<option value="${esc(m.address)}">${esc(m.address)}（共享邮箱）</option>`),
  ].join('');
  box.innerHTML = `<div class="drawer-mask"></div>
    <form class="drawer wide" id="wh-form">
      <h3>${editing ? '编辑 Webhook' : '新建 Webhook'}</h3>
      <label class="field"><span>名称</span>
        <input id="wh-name" maxlength="80" placeholder="例如：客服工单 / 销售线索" value="${editing ? esc(h.name) : ''}">
      </label>
      <label class="field"><span>被监听的邮箱</span>
        ${editing ? `<input value="${esc(h.address)}" disabled>` : `<select id="wh-address" required><option value="">请选择邮箱账号或共享邮箱</option>${opts}</select>`}
        <em>${editing ? '监听邮箱创建后不可修改' : '该邮箱收件箱收到新邮件时触发推送'}</em>
      </label>
      <label class="field"><span>接收地址（URL）</span>
        <input id="wh-url" type="url" required placeholder="https://your-system.example.com/hooks/immutera-mail" value="${editing ? esc(h.url) : ''}">
      </label>
      <label class="field"><span>邮箱密码（仅普通账号需要）</span>
        <input id="wh-pwd" type="password" autocomplete="new-password" placeholder="${editing ? (h.mailbox_kind === 'shared' ? '共享邮箱无需填写密码' : (h.has_mailbox_password ? '已保存，留空保持不变' : '必填：该邮箱的登录密码')) : '共享邮箱无需填写；普通账号必填'}">
        <em>AES-GCM 加密保存在网关，仅用于后台轮询收件箱，不回显、不落入日志</em>
      </label>
      <label class="field"><span>签名密钥（可选）</span>
        <input id="wh-secret" maxlength="200" placeholder="${editing ? '留空保持不变' : '留空自动生成 whsec_ 开头的随机密钥'}" value="">
        <em>接收端用同一密钥校验 HMAC-SHA256 签名</em>
      </label>
      <label class="relay-check"><input type="checkbox" id="wh-enabled"${(!editing || h.enabled) ? ' checked' : ''}><span>启用订阅</span></label>
      <div class="drawer-ops">
        <button type="button" class="btn ghost" id="wh-cancel">取消</button>
        <button type="submit" class="btn primary">${editing ? '保存' : '创建'}</button>
      </div>
    </form>`;
  const close = () => { box.innerHTML = ''; };
  box.querySelector('.drawer-mask').addEventListener('click', close);
  box.querySelector('#wh-cancel').addEventListener('click', close);
  box.querySelector('#wh-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const payload = {
      name: box.querySelector('#wh-name').value.trim(),
      url: box.querySelector('#wh-url').value.trim(),
      mailbox_password: box.querySelector('#wh-pwd').value,
      signing_secret: box.querySelector('#wh-secret').value.trim(),
      enabled: box.querySelector('#wh-enabled').checked,
    };
    if (!editing) {
      payload.address = box.querySelector('#wh-address')?.value || '';
      if (!payload.address) { ctx.toast('请选择被监听的邮箱', 'warn'); return; }
    }
    const btn = ev.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      if (editing) await ctx.api('/webhooks/' + encodeURIComponent(h.id), { method: 'PUT', body: JSON.stringify(payload) });
      else await ctx.api('/webhooks', { method: 'POST', body: JSON.stringify(payload) });
      ctx.toast(editing ? 'Webhook 已更新' : 'Webhook 已创建', 'ok');
      close();
      renderWebhooks(root, ctx);
    } catch (e) { ctx.toast(e.message, 'bad'); btn.disabled = false; }
  });
}


/* ---------------- 租户（多租户 SaaS） ---------------- */
const PLAN_LABEL = { starter: '入门版', business: '商业版', enterprise: '企业版' };
const TENANT_STATUS = { active: ['正常', 'ok'], suspended: ['已停用', 'bad'] };

function quotaText(used, max) {
  return max > 0 ? `${used} / ${max}` : `${used} / 不限`;
}

export async function renderTenants(root, ctx) {
  let data;
  try {
    data = await ctx.api('/tenants');
  } catch (e) {
    root.innerHTML = empty('无法读取租户列表', e.message);
    return;
  }
  const rows = data.items.map((t) => {
    const st = TENANT_STATUS[t.status] || [t.status, 'wait'];
    const u = t.usage || {};
    const storageUsed = fmtSize(u.storage_bytes || 0);
    const storageMax = t.max_storage_bytes > 0 ? fmtSize(t.max_storage_bytes) : '不限';
    return `
    <tr>
      <td><b>${esc(t.name)}</b><div class="meta-line"><code>${esc(t.id)}</code>${t.slug && t.slug !== t.id ? ` · ${esc(t.slug)}` : ''}</div></td>
      <td><span class="badge info">${esc(PLAN_LABEL[t.plan] || t.plan)}</span> <span class="badge ${st[1]}">${esc(st[0])}</span></td>
      <td>${quotaText(u.domains || 0, t.max_domains)}</td>
      <td>${quotaText((u.accounts || 0) + (u.shared_mailboxes || 0), t.max_accounts)}${t.admin_count ? `<div class="meta-line">管理员 ${t.admin_count} 人</div>` : ''}</td>
      <td>${esc(storageUsed)} / ${esc(storageMax)}</td>
      <td class="muted">${esc(t.owner_email || '—')}<div class="meta-line">${fmtTime(t.created_at)}</div></td>
      <td class="ops">
        <button class="btn tiny" data-edit-t="${esc(t.id)}">编辑</button>
        <button class="btn tiny" data-toggle-t="${esc(t.id)}" data-status="${esc(t.status)}">${t.status === 'active' ? '停用' : '启用'}</button>
        ${t.id === 'default' ? '' : `<button class="btn tiny danger" data-del-t="${esc(t.id)}">${ICONS.trash}</button>`}
      </td>
    </tr>`;
  }).join('');
  root.innerHTML = `
    <section class="page-head">
      <div><h2>租户</h2><p class="sub">共 ${data.count} 个租户 · 多租户 SaaS 隔离与套餐配额，数据快照存于 PostgreSQL</p></div>
      <div class="head-ops"><button class="btn primary" id="t-new">${ICONS.plus}<span>开通租户</span></button></div>
    </section>
    <div class="cards">
      <div class="card"><div class="k">租户总数</div><div class="v">${data.count}</div><div class="t">含默认组织 default</div></div>
      <div class="card"><div class="k">正常租户</div><div class="v">${data.items.filter((x) => x.status === 'active').length}</div><div class="t">停用后无法登录与新增资源</div></div>
      <div class="card"><div class="k">套餐分布</div><div class="v small">${['starter', 'business', 'enterprise'].map((p) => `${PLAN_LABEL[p]} ${data.items.filter((x) => x.plan === p).length}`).join(' · ')}</div><div class="t">配额可在编辑中单独覆盖</div></div>
    </div>
    ${data.count === 0 ? empty('还没有租户', '点击「开通租户」创建第一个客户组织')
      : `<div class="table-wrap"><table class="grid">
        <thead><tr><th>租户</th><th>套餐 / 状态</th><th>域名配额</th><th>账号配额</th><th>存储配额</th><th>负责人 / 创建时间</th><th>操作</th></tr></thead>
        <tbody>${rows}</tbody></table></div>`}
    <section class="hint-block">
      <h3>租户隔离说明</h3>
      <ol>
        <li>平台管理员可管理全部租户；租户管理员只能管理本租户域名、账号、共享邮箱、模板签名与 Webhook。</li>
        <li>部门动态组、目录同步、邮件列表、投递队列与外发中继属于平台级能力，仅平台管理员可操作。</li>
        <li>停用租户会立即撤销该租户全部账号会话，并阻止其继续登录或新建资源；历史邮件不丢失。</li>
      </ol>
    </section>
    <div id="drawer"></div>`;

  root.querySelector('#t-new')?.addEventListener('click', () => tenantForm(root, ctx));
  root.querySelectorAll('[data-edit-t]').forEach((b) => {
    b.addEventListener('click', () => {
      const t = data.items.find((x) => x.id === b.dataset.editT);
      if (t) tenantEditForm(root, ctx, t);
    });
  });
  root.querySelectorAll('[data-toggle-t]').forEach((b) => {
    b.addEventListener('click', async () => {
      const id = b.dataset.toggleT;
      const next = b.dataset.status === 'active' ? 'suspended' : 'active';
      if (next === 'suspended' && !confirm(`停用租户 ${id}？该租户所有账号将被立即登出且无法再登录。`)) return;
      try {
        await ctx.api(`/tenants/${encodeURIComponent(id)}`, { method: 'PATCH', body: JSON.stringify({ status: next }) });
        ctx.toast(next === 'active' ? '租户已启用' : '租户已停用', 'ok');
        renderTenants(root, ctx);
      } catch (e) { ctx.toast(e.message, 'bad'); }
    });
  });
  root.querySelectorAll('[data-del-t]').forEach((b) => {
    b.addEventListener('click', async () => {
      const id = b.dataset.delT;
      if (!confirm(`删除租户 ${id}？仅当该租户下没有域名、账号、共享邮箱、模板或 Webhook 时允许删除。`)) return;
      try {
        await ctx.api(`/tenants/${encodeURIComponent(id)}`, { method: 'DELETE' });
        ctx.toast('租户已删除', 'ok');
        renderTenants(root, ctx);
      } catch (e) { ctx.toast(e.message, 'bad'); }
    });
  });
}

function tenantForm(root, ctx) {
  const box = root.querySelector('#drawer');
  if (!box) return;
  box.innerHTML = `<div class="drawer-mask"></div>
    <form class="drawer wide" id="tnf">
      <h3>开通租户</h3>
      <div class="form-grid">
        <label class="field"><span>租户名称</span>
          <input id="tn-name" placeholder="例如：深圳某某科技有限公司" maxlength="80" required>
        </label>
        <label class="field"><span>租户标识（slug）</span>
          <input id="tn-slug" placeholder="例如：acme" pattern="[a-z0-9][a-z0-9-]{1,30}[a-z0-9]" required>
          <em>3–32 位小写字母、数字或连字符，创建后不可修改</em>
        </label>
      </div>
      <div class="form-grid">
        <label class="field"><span>套餐</span>
          <select id="tn-plan">
            <option value="starter" selected>入门版（1 域名 / 5 账号 / 10 GB）</option>
            <option value="business">商业版（5 域名 / 50 账号 / 100 GB）</option>
            <option value="enterprise">企业版（不限）</option>
          </select>
        </label>
        <label class="field"><span>负责人邮箱</span>
          <input id="tn-owner" type="email" placeholder="admin@customer.com">
        </label>
      </div>
      <div class="hint-block" style="margin:8px 0 12px"><h3 style="margin:0 0 4px;font-size:13px">可选：同时登记主域名并创建租户管理员</h3>
        <p class="sub" style="margin:0">填写域名、管理员邮箱与初始密码后，开通时自动登记域名并创建该租户的管理员账号（可勾选跳过引擎推送，仅建登记记录）。</p></div>
      <div class="form-grid">
        <label class="field"><span>主域名</span>
          <input id="tn-domain" placeholder="例如：customer.com" autocomplete="off">
        </label>
        <label class="field"><span>DKIM 选择器</span>
          <input id="tn-dkim" placeholder="im" autocomplete="off">
        </label>
      </div>
      <div class="form-grid">
        <label class="field"><span>管理员邮箱（需属于主域名）</span>
          <input id="tn-admin" type="email" placeholder="admin@customer.com" autocomplete="off">
        </label>
        <label class="field"><span>管理员显示名</span>
          <input id="tn-admin-name" placeholder="租户管理员" maxlength="64">
        </label>
      </div>
      <label class="field"><span>管理员初始密码</span>
        <input id="tn-admin-pwd" type="password" placeholder="至少 10 位，包含大小写字母、数字或符号中的三类" autocomplete="new-password">
        <em>创建后请通过安全渠道交给客户并提醒尽快修改</em>
      </label>
      <label class="field" style="flex-direction:row;align-items:center;gap:8px"><input id="tn-skip" type="checkbox" style="width:auto">
        <span>跳过引擎推送（仅写入控制面登记簿，稍后可在域名/账号页重试同步）</span></label>
      <div class="drawer-ops">
        <button type="button" class="btn ghost" id="tn-cancel">取消</button>
        <button type="submit" class="btn primary">开通</button>
      </div>
    </form>`;
  const close = () => { box.innerHTML = ''; };
  box.querySelector('.drawer-mask').addEventListener('click', close);
  box.querySelector('#tn-cancel').addEventListener('click', close);
  box.querySelector('#tnf').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const payload = {
      name: box.querySelector('#tn-name').value.trim(),
      slug: box.querySelector('#tn-slug').value.trim(),
      plan: box.querySelector('#tn-plan').value,
      owner_email: box.querySelector('#tn-owner').value.trim(),
      primary_domain: box.querySelector('#tn-domain').value.trim(),
      dkim_selector: box.querySelector('#tn-dkim').value.trim(),
      admin_email: box.querySelector('#tn-admin').value.trim(),
      admin_display_name: box.querySelector('#tn-admin-name').value.trim(),
      admin_password: box.querySelector('#tn-admin-pwd').value,
      skip_engine: box.querySelector('#tn-skip').checked,
    };
    if (payload.admin_email && !payload.admin_password) { ctx.toast('请填写管理员初始密码', 'warn'); return; }
    if (payload.primary_domain && !payload.admin_email) { ctx.toast('登记主域名时请同时填写管理员邮箱', 'warn'); return; }
    const btn = ev.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      await ctx.api('/tenants', { method: 'POST', body: JSON.stringify(payload) });
      close();
      ctx.toast('租户已开通', 'ok');
      renderTenants(root, ctx);
    } catch (e) { ctx.toast(e.message, 'bad'); btn.disabled = false; }
  });
}

function tenantEditForm(root, ctx, t) {
  const box = root.querySelector('#drawer');
  if (!box || !t) return;
  const gb = t.max_storage_bytes > 0 ? Math.round(t.max_storage_bytes / 1024 ** 3) : 0;
  box.innerHTML = `<div class="drawer-mask"></div>
    <form class="drawer" id="tef">
      <h3>编辑租户 · ${esc(t.name)}</h3>
      <label class="field"><span>租户名称</span>
        <input id="te-name" value="${esc(t.name)}" maxlength="80">
      </label>
      <div class="form-grid">
        <label class="field"><span>状态</span>
          <select id="te-status">
            <option value="active" ${t.status === 'active' ? 'selected' : ''}>正常</option>
            <option value="suspended" ${t.status === 'suspended' ? 'selected' : ''}>已停用（立即登出全部账号）</option>
          </select>
        </label>
        <label class="field"><span>套餐</span>
          <select id="te-plan">
            <option value="starter" ${t.plan === 'starter' ? 'selected' : ''}>入门版</option>
            <option value="business" ${t.plan === 'business' ? 'selected' : ''}>商业版</option>
            <option value="enterprise" ${t.plan === 'enterprise' ? 'selected' : ''}>企业版</option>
          </select>
          <em>切换套餐会按套餐默认值重置下方配额</em>
        </label>
      </div>
      <div class="form-grid">
        <label class="field"><span>域名上限（0 不限）</span>
          <input id="te-domains" type="number" min="0" value="${t.max_domains}">
        </label>
        <label class="field"><span>账号上限（0 不限）</span>
          <input id="te-accounts" type="number" min="0" value="${t.max_accounts}">
        </label>
      </div>
      <label class="field"><span>总存储上限（GB，0 不限）</span>
        <input id="te-storage" type="number" min="0" value="${gb}">
      </label>
      <label class="field"><span>负责人邮箱</span>
        <input id="te-owner" type="email" value="${esc(t.owner_email || '')}">
      </label>
      <div class="drawer-ops">
        <button type="button" class="btn ghost" id="te-cancel">取消</button>
        <button type="submit" class="btn primary">保存</button>
      </div>
    </form>`;
  const presets = { starter: [1, 5, 10], business: [5, 50, 100], enterprise: [0, 0, 0] };
  const planSel = box.querySelector('#te-plan');
  planSel.addEventListener('change', () => {
    const p = presets[planSel.value] || presets.starter;
    box.querySelector('#te-domains').value = p[0];
    box.querySelector('#te-accounts').value = p[1];
    box.querySelector('#te-storage').value = p[2];
  });
  const close = () => { box.innerHTML = ''; };
  box.querySelector('.drawer-mask').addEventListener('click', close);
  box.querySelector('#te-cancel').addEventListener('click', close);
  box.querySelector('#tef').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const payload = {
      name: box.querySelector('#te-name').value.trim(),
      status: box.querySelector('#te-status').value,
      plan: planSel.value,
      max_domains: Number(box.querySelector('#te-domains').value || 0),
      max_accounts: Number(box.querySelector('#te-accounts').value || 0),
      max_storage_bytes: Math.round(Number(box.querySelector('#te-storage').value || 0) * 1024 ** 3),
      owner_email: box.querySelector('#te-owner').value.trim(),
    };
    const btn = ev.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      await ctx.api(`/tenants/${encodeURIComponent(t.id)}`, { method: 'PATCH', body: JSON.stringify(payload) });
      close();
      ctx.toast('租户设置已保存', 'ok');
      renderTenants(root, ctx);
    } catch (e) { ctx.toast(e.message, 'bad'); btn.disabled = false; }
  });
}

/* ---------------- 安全中心（第 10 期） ---------------- */

function securityMethodLabel(m) {
  const map = { password: '密码', mfa: '密码 + TOTP', recovery: '恢复码', oidc: '企业 SSO', oidc_mfa: 'SSO + TOTP', oidc_recovery: 'SSO + 恢复码' };
  return map[m] || m || '—';
}

export async function renderSecurity(root, ctx) {
  let data;
  try {
    data = await ctx.api('/security/overview');
  } catch (e) {
    root.innerHTML = empty('无法读取安全中心', e.message);
    return;
  }
  const isAdmin = !!(ctx.session && ctx.session.isAdmin);
  let posture = null;
  if (isAdmin) {
    try { posture = await ctx.api('/security/posture'); } catch { /* 降级隐藏合规状态 */ }
  }
  const events = data.login_events || [];
  const devices = data.devices || [];
  const alerts = data.org_alerts || [];

  const eventRows = events.map((ev) => `
    <tr>
      <td class="muted nowrap">${fmtTime(ev.at)}</td>
      <td><b class="mono">${esc(ev.ip || '—')}</b></td>
      <td>${esc(securityMethodLabel(ev.method))}</td>
      <td class="wrap">${ev.anomaly ? `<span class="badge bad">异常</span> ${esc(ev.reason || '')}` : '<span class="badge ok">正常</span>'}
        ${ev.user_agent ? `<div class="muted" style="font-size:12px">${esc(ev.user_agent)}</div>` : ''}</td>
    </tr>`).join('');

  const deviceRows = devices.map((d) => `
    <tr>
      <td><b>${esc(d.device_name || '未命名设备')}</b></td>
      <td class="wrap muted" style="font-size:12px">${esc(d.user_agent || '—')}</td>
      <td class="muted nowrap">${fmtTime(d.updated_at)}</td>
    </tr>`).join('');

  const domainRows = posture ? (posture.domains || []).map((d) => `
    <tr>
      <td><b class="mono">${esc(d.domain)}</b></td>
      <td>${d.mta_sts_dns ? '<span class="badge ok">已配置</span>' : '<span class="badge bad">缺失</span>'}</td>
      <td>${d.mta_sts_host ? '<span class="badge ok">已解析</span>' : '<span class="badge bad">缺失</span>'}</td>
      <td>${d.tls_rpt_dns ? '<span class="badge ok">已配置</span>' : '<span class="badge wait">未配置</span>'}</td>
      <td class="wrap">${d.ok ? '<span class="badge ok">核查通过</span>' : `<span class="badge bad">待完善</span> <span class="muted">${esc(d.detail || '')}</span>`}
        ${d.mx && d.mx.length ? `<div class="muted" style="font-size:12px">MX：${esc(d.mx.join('、'))}</div>` : ''}</td>
    </tr>`).join('') : '';

  const alertRows = alerts.map((a) => `
    <tr>
      <td class="muted nowrap">${fmtTime(a.at)}</td>
      <td><b class="mono">${esc(a.address)}</b></td>
      <td class="mono">${esc(a.ip || '—')}</td>
      <td class="wrap">${esc(a.reason || '新设备 / 新地点登录')}</td>
    </tr>`).join('');

  root.innerHTML = `
    <section class="page-head">
      <div><h2>安全中心</h2><p class="sub">二次验证、客户端专用密码、设备与登录告警${isAdmin ? '，以及企业 TLS / MTA-STS / SSO 合规状态' : ''}</p></div>
    </section>
    <div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(320px,1fr));gap:16px;margin-bottom:16px">
      <section class="table-wrap" style="padding:16px">
        <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:8px">
          <h3 style="margin:0">二次验证（TOTP）</h3>
          ${data.mfa_enabled ? '<span class="badge ok">已启用</span>' : '<span class="badge wait">未启用</span>'}
        </div>
        <p class="sub" style="margin:0 0 10px">登录时在密码之后要求动态验证码；建议所有管理员和财务账号开启。</p>
        ${data.mfa_enabled
          ? `<div class="muted" style="margin-bottom:10px">剩余恢复码：<b>${Number(data.recovery_codes_remaining) || 0}</b> 个</div>
             <div style="display:flex;gap:8px;flex-wrap:wrap;align-items:center">
               <input id="mfa-disable-code" class="input" placeholder="动态码或恢复码" autocomplete="off" style="max-width:180px">
               <button class="btn danger" id="mfa-disable-btn" type="button">关闭二次验证</button>
             </div>`
          : '<button class="btn primary" id="mfa-setup-btn" type="button">开启二次验证</button>'}
        <div id="mfa-setup-box" hidden style="margin-top:12px"></div>
      </section>
      <section class="table-wrap" style="padding:16px">
        <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:8px">
          <h3 style="margin:0">客户端专用密码</h3>
          ${data.client_password_enabled ? '<span class="badge ok">已启用</span>' : '<span class="badge wait">未启用</span>'}
        </div>
        <p class="sub" style="margin:0 0 10px">为 IMAP / SMTP / POP3 客户端生成独立密码，避免把网页主密码写进第三方客户端。${data.client_password_enabled ? `当前：<b>${esc(data.client_password_hint || 'Imc-••••')}</b>` : ''}</p>
        <div style="display:flex;gap:8px;flex-wrap:wrap;align-items:center">
          <input id="cp-pwd" class="input" type="password" placeholder="当前网页登录主密码" autocomplete="current-password" style="max-width:200px">
          ${data.client_password_enabled
            ? '<button class="btn" id="cp-rotate-btn" type="button">重置专用密码</button><button class="btn ghost" id="cp-disable-btn" type="button">停用</button>'
            : '<button class="btn primary" id="cp-enable-btn" type="button">生成专用密码</button>'}
        </div>
        <div id="cp-result" hidden style="margin-top:12px"></div>
      </section>
    </div>

    <section class="table-wrap" style="padding:16px;margin-bottom:16px">
      <h3 style="margin:0 0 8px">已绑定通知设备（${devices.length}）</h3>
      ${devices.length === 0 ? '<p class="muted" style="margin:0">当前账号尚未在手机或桌面浏览器开启新邮件通知。管理员可在「账号」页对离职账号执行「远程擦除」，清理已绑定设备缓存并吊销会话。</p>'
        : `<table class="grid sec-table"><thead><tr><th>设备</th><th>浏览器 / 系统</th><th>最近更新</th></tr></thead><tbody>${deviceRows}</tbody></table>`}
    </section>

    <section class="table-wrap" style="padding:16px;margin-bottom:16px">
      <h3 style="margin:0 0 8px">最近登录记录（含异常告警）</h3>
      ${events.length === 0 ? '<p class="muted" style="margin:0">暂无登录记录。</p>'
        : `<table class="grid sec-table"><thead><tr><th>时间</th><th>来源 IP</th><th>方式</th><th>设备 / 判定</th></tr></thead><tbody>${eventRows}</tbody></table>`}
    </section>

    ${isAdmin ? `
    <section class="table-wrap" style="padding:16px;margin-bottom:16px">
      <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:8px">
        <h3 style="margin:0">企业接入安全核查</h3>
        ${posture ? '<a class="btn tiny ghost" href="/.well-known/mta-sts.txt" target="_blank" rel="noopener">查看 MTA-STS 策略</a>' : ''}
      </div>
      ${posture ? `
      <div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(200px,1fr));gap:10px;margin-bottom:12px">
        <div><div class="muted">HTTPS 强制跳转</div><b>${posture.force_https ? '<span class="badge ok">已开启</span>' : '<span class="badge wait">未开启（仅 HTTP 访问）</span>'}</b></div>
        <div><div class="muted">HSTS</div><b>${posture.hsts_enabled ? '<span class="badge ok">当前连接已启用</span>' : '<span class="badge wait">需 HTTPS 访问</span>'}</b></div>
        <div><div class="muted">MTA-STS</div><b>${esc((posture.mta_sts || {}).mode || '—')} · mx ${esc((posture.mta_sts || {}).mx || '未配置')}</b></div>
        <div><div class="muted">OIDC 企业登录</div><b>${(posture.oidc || {}).enabled ? '<span class="badge ok">已配置</span>' : '<span class="badge wait">未配置</span>'} ${esc((posture.oidc || {}).label || '')}</b></div>
      </div>
      <table class="grid sec-table"><thead><tr><th>邮件域名</th><th>_mta-sts TXT</th><th>mta-sts 主机</th><th>TLS-RPT</th><th>核查结论</th></tr></thead>
        <tbody>${domainRows || '<tr><td colspan="5" class="muted">尚未登记域名</td></tr>'}</tbody></table>
      <p class="muted" style="margin:10px 0 0;font-size:12px">MTA-STS 需要外部 DNS 配置：_mta-sts.域名 TXT 指向 v=STSv1; id=...，mta-sts.域名 CNAME 到本站；同时 MTA 需配置 TLS 证书与 TLS-RPT。</p>
      ` : '<p class="muted" style="margin:0">无法读取企业安全核查数据。</p>'}
    </section>
    <section class="table-wrap" style="padding:16px">
      <h3 style="margin:0 0 8px">组织异常登录告警（最近 ${alerts.length} 条）</h3>
      ${alerts.length === 0 ? '<p class="muted" style="margin:0">近期没有异常登录记录。</p>'
        : `<table class="grid sec-table"><thead><tr><th>时间</th><th>账号</th><th>来源 IP</th><th>原因</th></tr></thead><tbody>${alertRows}</tbody></table>`}
    </section>` : ''}`;

  const toast = (msg, kind) => ctx.toast ? ctx.toast(msg, kind) : null;
  const copyText = async (text, label) => {
    try { await navigator.clipboard.writeText(text); toast(`${label || '内容'}已复制`, 'ok'); }
    catch { toast('复制失败，请手动选择文本复制', 'bad'); }
  };

  const setupBtn = root.querySelector('#mfa-setup-btn');
  if (setupBtn) {
    setupBtn.addEventListener('click', async () => {
      setupBtn.disabled = true;
      try {
        const r = await ctx.api('/security/mfa/setup', { method: 'POST', body: '{}' });
        const box = root.querySelector('#mfa-setup-box');
        box.hidden = false;
        box.innerHTML = `
          <div class="hint-block" style="margin:0">
            <p style="margin:0 0 6px"><b>1. 把密钥添加到身份验证器</b>（Google Authenticator / 微软 Authenticator / 1Password 等）</p>
            <div style="display:flex;gap:8px;align-items:center;flex-wrap:wrap;margin-bottom:6px">
              <code style="font-size:14px;padding:4px 8px;background:var(--bg-soft,#f4f4f5);border-radius:6px">${esc(r.secret)}</code>
              <button class="btn tiny" id="mfa-copy-secret" type="button">复制密钥</button>
            </div>
            <div class="muted" style="font-size:12px;word-break:break-all;margin-bottom:10px">或手动输入 URI：${esc(r.otpauth_uri)}</div>
            <p style="margin:0 0 6px"><b>2. 输入验证器显示的 6 位验证码</b></p>
            <div style="display:flex;gap:8px;align-items:center;flex-wrap:wrap">
              <input id="mfa-confirm-code" class="input" placeholder="6 位动态码" autocomplete="one-time-code" style="max-width:160px">
              <button class="btn primary" id="mfa-confirm-btn" type="button">确认开启</button>
            </div>
          </div>`;
        box.querySelector('#mfa-copy-secret').addEventListener('click', () => copyText(r.secret, '密钥'));
        box.querySelector('#mfa-confirm-btn').addEventListener('click', async () => {
          const code = box.querySelector('#mfa-confirm-code').value.trim();
          if (!code) { toast('请输入 6 位验证码', 'bad'); return; }
          try {
            const er = await ctx.api('/security/mfa/enable', { method: 'POST', body: JSON.stringify({ code }) });
            const codes = er.recovery_codes || [];
            box.innerHTML = `<div class="hint-block" style="margin:0">
              <p style="margin:0 0 6px"><b>二次验证已开启</b>。请立即保存以下恢复码（只显示这一次）：</p>
              <pre style="margin:0 0 8px;padding:10px;background:var(--bg-soft,#f4f4f5);border-radius:8px;white-space:pre-wrap">${esc(codes.join('\n'))}</pre>
              <div style="display:flex;gap:8px;flex-wrap:wrap">
                <button class="btn tiny" id="mfa-copy-codes" type="button">复制恢复码</button>
                <button class="btn tiny primary" id="mfa-done" type="button">我已保存，刷新安全中心</button>
              </div></div>`;
            box.querySelector('#mfa-copy-codes').addEventListener('click', () => copyText(codes.join('\n'), '恢复码'));
            box.querySelector('#mfa-done').addEventListener('click', () => renderSecurity(root, ctx));
            toast('二次验证已开启', 'ok');
          } catch (err) { toast(err.message, 'bad'); }
        });
      } catch (err) { toast(err.message, 'bad'); setupBtn.disabled = false; }
    });
  }

  const disableMfaBtn = root.querySelector('#mfa-disable-btn');
  if (disableMfaBtn) {
    disableMfaBtn.addEventListener('click', async () => {
      const code = root.querySelector('#mfa-disable-code').value.trim();
      if (!code) { toast('请输入动态码或恢复码', 'bad'); return; }
      if (!confirm('确定关闭二次验证？关闭后登录只需密码。')) return;
      try {
        await ctx.api('/security/mfa/disable', { method: 'POST', body: JSON.stringify({ code }) });
        toast('二次验证已关闭', 'ok');
        renderSecurity(root, ctx);
      } catch (err) { toast(err.message, 'bad'); }
    });
  }

  const showClientPassword = (r) => {
    const box = root.querySelector('#cp-result');
    if (!box) return;
    box.hidden = false;
    box.innerHTML = `<div class="hint-block" style="margin:0">
      <p style="margin:0 0 6px"><b>客户端专用密码（只显示这一次）</b></p>
      <div style="display:flex;gap:8px;align-items:center;flex-wrap:wrap;margin-bottom:8px">
        <code id="cp-secret" style="font-size:14px;padding:4px 8px;background:var(--bg-soft,#f4f4f5);border-radius:6px;word-break:break-all">${esc(r.client_password)}</code>
        <button class="btn tiny" id="cp-copy" type="button">复制密码</button>
      </div>
      <div class="muted" style="font-size:13px;line-height:1.7">
        服务器：<b>${esc(r.host)}</b> · 用户名：<b>${esc(r.username)}</b><br>
        IMAP <b>${Number(r.imap_port)}</b>（SSL/TLS） · SMTP <b>${Number(r.smtp_port)}</b>（STARTTLS） · POP3 <b>${Number(r.pop3_port)}</b>（SSL/TLS）<br>
        ${esc(r.note || '')}
      </div>
      <div style="margin-top:8px"><button class="btn tiny primary" id="cp-done" type="button">我已保存，刷新安全中心</button></div>
    </div>`;
    box.querySelector('#cp-copy').addEventListener('click', () => copyText(r.client_password, '客户端专用密码'));
    box.querySelector('#cp-done').addEventListener('click', () => renderSecurity(root, ctx));
  };

  const cpPwd = root.querySelector('#cp-pwd');
  const callClientPwd = async (path) => {
    const pwd = cpPwd ? cpPwd.value : '';
    if (!pwd) { toast('请输入当前网页登录主密码', 'bad'); if (cpPwd) cpPwd.focus(); return; }
    try {
      const r = await ctx.api(path, { method: 'POST', body: JSON.stringify({ password: pwd }) });
      showClientPassword(r);
      toast(path.includes('enable') ? '客户端专用密码已生成' : path.includes('rotate') ? '客户端专用密码已重置' : '客户端专用密码已停用', 'ok');
      if (path.includes('disable')) renderSecurity(root, ctx);
    } catch (err) { toast(err.message, 'bad'); }
  };
  root.querySelector('#cp-enable-btn')?.addEventListener('click', () => callClientPwd('/security/client-password/enable'));
  root.querySelector('#cp-rotate-btn')?.addEventListener('click', () => {
    if (!confirm('重置后旧客户端专用密码立即失效，需要更新所有第三方客户端。继续？')) return;
    callClientPwd('/security/client-password/rotate');
  });
  root.querySelector('#cp-disable-btn')?.addEventListener('click', () => {
    if (!confirm('停用后旧客户端专用密码立即失效，IMAP/SMTP 客户端将恢复使用网页主密码登录。继续？')) return;
    callClientPwd('/security/client-password/disable');
  });
}

/* ---------------- 归档与 eDiscovery（企业能力第 2 阶段） ---------------- */
function fmtBytes(n) {
  const v = Number(n) || 0;
  if (v < 1024) return `${v} B`;
  if (v < 1024 ** 2) return `${(v / 1024).toFixed(1)} KB`;
  if (v < 1024 ** 3) return `${(v / 1024 ** 2).toFixed(1)} MB`;
  return `${(v / 1024 ** 3).toFixed(2)} GB`;
}

function archiveDirection(d) {
  if (d === 'outbound') return '<span class="badge wait">外发</span>';
  if (d === 'internal') return '<span class="badge ok">内部</span>';
  return '<span class="badge info">收信</span>';
}

function archiveAccountChip(a) {
  const cls = a.state === 'ok' ? 'ok' : a.state === 'error' ? 'bad' : 'wait';
  const label = a.state === 'ok' ? '已归档' : a.state === 'error' ? '同步异常' : a.state === 'pending_credentials' ? '待激活' : '等待同步';
  return `<span class="mini-chip" title="${esc(a.message || '')}">${esc(a.address)} <span class="badge ${cls}" style="font-size:10.5px;padding:0 6px">${label}</span></span>`;
}

export async function renderArchive(root, ctx) {
  let status;
  try {
    status = await ctx.api('/archive/status');
  } catch (e) {
    root.innerHTML = empty('无法读取邮件归档', e.message);
    return;
  }
  const canManage = !!status.can_manage;
  const stats = status.stats || {};
  const accounts = status.accounts || [];
  const years = Number(status.retention_years) || 5;
  const yearOpts = Array.from(new Set([3, 5, 7, 10, years])).sort((a, b) => a - b)
    .map((y) => `<option value="${y}" ${y === years ? 'selected' : ''}>${y} 年</option>`).join('');
  const accountOpts = accounts.map((a) => `<option value="${esc(a.address)}"></option>`).join('');
  const toast = (msg, kind) => ctx.toast ? ctx.toast(msg, kind) : null;

  root.innerHTML = `
    <section class="page-head">
      <div>
        <h2>归档审计</h2>
        <p class="sub">只读归档库 · 跨邮箱全文检索与 eDiscovery 导出${ctx.session?.isAuditor ? '（合规审计员只读）' : ''}</p>
      </div>
      <div class="head-ops">
        ${canManage ? `<button class="btn ghost" id="ar-sync">${ICONS.refresh}<span>立即同步</span></button>` : ''}
        <button class="btn ghost" id="ar-export-csv"><span>导出 CSV</span></button>
        <button class="btn primary" id="ar-export-mbox"><span>导出 MBOX</span></button>
      </div>
    </section>
    <div class="cards">
      <div class="card"><div class="k">已归档邮件</div><div class="v">${Number(stats.messages) || 0}</div>
        <div class="t">${status.enabled ? `每 ${Number(status.poll_seconds) || 20} 秒自动旁路采集` : '后台自动采集已关闭'}</div></div>
      <div class="card"><div class="k">归档原文容量</div><div class="v">${fmtBytes(stats.raw_bytes)}</div>
        <div class="t">SHA-256 内容寻址 · 只追加存储</div></div>
      <div class="card"><div class="k">覆盖邮箱账号</div><div class="v">${Number(status.covered_accounts) || 0} / ${accounts.length}</div>
        <div class="t">${accounts.length ? '含共享邮箱与普通账号' : '尚未开设邮箱'}</div></div>
      <div class="card"><div class="k">最近同步</div><div class="v small">${status.last_sync_at ? fmtTime(status.last_sync_at) : '等待同步'}</div>
        <div class="t">${esc(status.last_result || '首轮采集将在启动后自动运行')}</div></div>
    </div>

    <section class="table-wrap" style="padding:16px;margin-bottom:16px">
      <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:8px">
        <h3 style="margin:0">留存与合规策略</h3>
        <span class="muted" style="font-size:12px">索引：${esc(status.backend)} · 原文：${esc(status.raw_storage)}</span>
      </div>
      <p class="sub" style="margin:0 0 12px">所有收发邮件在后台旁路复制到独立只读归档库，员工删除邮箱中的邮件不会影响归档；原始邮件按 SHA-256 只追加保存，仅超过留存期且未设法务保留的记录会被系统清理。</p>
      <div style="display:flex;gap:16px;align-items:end;flex-wrap:wrap">
        <label class="field" style="margin:0;min-width:120px"><span>留存年限</span>
          <select id="ar-ret" ${canManage ? '' : 'disabled'}>${yearOpts}</select>
        </label>
        <label style="display:flex;align-items:center;gap:8px;min-height:38px">
          <input type="checkbox" id="ar-hold" ${status.legal_hold ? 'checked' : ''} ${canManage ? '' : 'disabled'}>
          <span>全局法务保留（暂停到期清理）</span>
        </label>
        ${canManage ? '<button class="btn primary" id="ar-save-policy" type="button">保存策略</button>' : '<span class="badge wait">只读视图</span>'}
      </div>
      ${accounts.length ? `<div style="display:flex;flex-wrap:wrap;gap:6px;margin-top:12px">${accounts.map(archiveAccountChip).join('')}</div>` : ''}
    </section>

    <section class="table-wrap" style="padding:16px;margin-bottom:16px">
      <div style="display:flex;justify-content:space-between;align-items:center;gap:12px;margin-bottom:14px;flex-wrap:wrap">
        <h3 style="margin:0">eDiscovery 跨邮箱检索</h3>
        <div class="ar-head-actions">
          <button class="btn primary" type="submit" form="ar-search-form">检索</button>
          <button class="btn ghost" type="button" id="ar-reset">重置</button>
        </div>
      </div>
      <form id="ar-search-form" class="ar-filter">
        ${ctx.session?.isSuper ? `<label class="field"><span>租户 ID</span>
          <input id="ar-tenant" class="input" placeholder="全部租户" autocomplete="off">
        </label>` : ''}
        <label class="field" style="grid-column:span 2"><span>全文关键词</span>
          <input id="ar-q" class="input" placeholder="主题、正文、收发件人、附件名" autocomplete="off">
        </label>
        <label class="field"><span>邮箱账号</span>
          <input id="ar-acct" class="input" list="ar-acct-list" placeholder="全部账号" autocomplete="off">
          <datalist id="ar-acct-list">${accountOpts}</datalist>
        </label>
        <label class="field"><span>收发方向</span>
          <select id="ar-dir">
            <option value="">全部方向</option>
            <option value="inbound">收信</option>
            <option value="outbound">外发</option>
            <option value="internal">内部</option>
          </select>
        </label>
        <label class="field"><span>起始日期</span>
          <input id="ar-since" class="input" type="date">
        </label>
        <label class="field"><span>截止日期</span>
          <input id="ar-until" class="input" type="date">
        </label>
        <label class="field"><span>法务保留</span>
          <select id="ar-lh">
            <option value="">全部</option>
            <option value="true">仅法务保留</option>
            <option value="false">未保留</option>
          </select>
        </label>
        <label class="field"><span>附件</span>
          <select id="ar-att">
            <option value="">全部</option>
            <option value="true">有附件</option>
            <option value="false">无附件</option>
          </select>
        </label>
      </form>
      <div id="ar-meta" class="muted" style="margin:14px 0 8px;font-size:12.5px">加载中…</div>
      <div class="table-wrap">
        <table class="grid ar-table">
          <thead><tr><th>接收时间</th><th>邮箱账号</th><th>方向</th><th>主题</th><th>发件人 → 收件人</th><th>大小</th><th>保留</th><th style="text-align:right">操作</th></tr></thead>
          <tbody id="ar-tbody"><tr><td colspan="8" class="muted">加载中…</td></tr></tbody>
        </table>
      </div>
      <div id="ar-pager" style="display:flex;justify-content:space-between;align-items:center;gap:8px;margin-top:12px"></div>
    </section>
    <div id="drawer"></div>`;

  const pageSize = 25;
  let filter = {};
  let offset = 0;
  let total = 0;
  let items = [];
  let searchSeq = 0;

  const queryString = (extra = {}) => {
    const p = new URLSearchParams();
    Object.entries({ ...filter, ...extra }).forEach(([k, v]) => {
      if (v !== '' && v !== null && v !== undefined) p.set(k, v);
    });
    return p.toString();
  };

  const readFilter = () => {
    const f = {};
    const q = root.querySelector('#ar-q').value.trim();
    const acct = root.querySelector('#ar-acct').value.trim().toLowerCase();
    const dir = root.querySelector('#ar-dir').value;
    const since = root.querySelector('#ar-since').value;
    const until = root.querySelector('#ar-until').value;
    const lh = root.querySelector('#ar-lh').value;
    const att = root.querySelector('#ar-att').value;
    if (q) f.query = q;
    if (acct) f.account = acct;
    if (dir) f.direction = dir;
    if (since) f.since = since;
    if (until) f.until = until;
    if (lh) f.legal_hold = lh;
    if (att) f.has_attachment = att;
    if (ctx.session?.isSuper) {
      const tid = root.querySelector('#ar-tenant')?.value.trim();
      if (tid) f.tenant_id = tid;
    }
    return f;
  };

  const briefAddrs = (list) => {
    const arr = Array.isArray(list) ? list : [];
    if (!arr.length) return '—';
    const head = arr.slice(0, 2).join('、');
    return arr.length > 2 ? `${head} 等 ${arr.length} 人` : head;
  };

  const pager = () => {
    const el = root.querySelector('#ar-pager');
    if (!el) return;
    const from = total === 0 ? 0 : offset + 1;
    const to = Math.min(offset + pageSize, total);
    el.innerHTML = `
      <span class="muted" style="font-size:12px">第 ${from}–${to} 条，共 ${total} 条匹配记录</span>
      <span style="display:flex;gap:6px">
        <button class="btn tiny" id="ar-prev" ${offset <= 0 ? 'disabled' : ''}>上一页</button>
        <button class="btn tiny" id="ar-next" ${offset + pageSize >= total ? 'disabled' : ''}>下一页</button>
      </span>`;
    el.querySelector('#ar-prev')?.addEventListener('click', () => search(Math.max(0, offset - pageSize)));
    el.querySelector('#ar-next')?.addEventListener('click', () => search(offset + pageSize));
  };

  const renderRows = () => {
    const tbody = root.querySelector('#ar-tbody');
    const meta = root.querySelector('#ar-meta');
    if (!tbody) return;
    if (meta) meta.textContent = `共 ${total} 封归档邮件${Object.keys(filter).length ? ' · 已应用筛选条件' : ''}`;
    if (!items.length) {
      tbody.innerHTML = `<tr><td colspan="8"><div class="empty" style="padding:34px 12px"><div class="empty-title">没有匹配的归档邮件</div><div class="empty-hint">${Number(stats.messages) ? '试试调整关键词或日期范围' : '等待后台首轮归档采集，或点击右上角「立即同步」'}</div></div></td></tr>`;
      pager();
      return;
    }
    tbody.innerHTML = items.map((m) => `
      <tr>
        <td class="muted nowrap">${fmtTime(m.received_at)}</td>
        <td class="nowrap"><b class="mono">${esc(m.account)}</b></td>
        <td>${archiveDirection(m.direction)}</td>
        <td class="wrap"><b>${esc(m.subject || '（无主题）')}</b>${m.attachments && m.attachments.length ? `<div class="muted" style="font-size:11.5px">附件：${esc(m.attachments.join('、'))}</div>` : ''}</td>
        <td class="wrap" style="font-size:12px">${esc(briefAddrs(m.from))}<div class="muted">→ ${esc(briefAddrs(m.to))}</div></td>
        <td class="muted nowrap">${fmtBytes(m.size_bytes)}</td>
        <td class="nowrap">${m.legal_hold ? '<span class="badge bad">法务保留</span>' : '<span class="muted">—</span>'}</td>
        <td class="ops">
          <button class="btn tiny" data-ar-view="${esc(m.id)}">查看</button>
          <button class="btn tiny" data-ar-raw="${esc(m.id)}">原文</button>
          ${canManage ? `<button class="btn tiny ${m.legal_hold ? 'ghost' : ''}" data-ar-hold="${esc(m.id)}" data-hold="${m.legal_hold ? '0' : '1'}">${m.legal_hold ? '取消保留' : '法务保留'}</button>` : ''}
        </td>
      </tr>`).join('');
    pager();
  };

  async function downloadFile(url, fallbackName) {
    const res = await fetch(url, { credentials: 'same-origin' });
    if (!res.ok) {
      let msg = `下载失败 (${res.status})`;
      try { msg = (await res.json()).error || msg; } catch {}
      throw new Error(msg);
    }
    const blob = await res.blob();
    const cd = res.headers.get('Content-Disposition') || '';
    const mm = /filename="?([^";]+)"?/i.exec(cd);
    const a = document.createElement('a');
    a.href = URL.createObjectURL(blob);
    a.download = mm ? mm[1] : fallbackName;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(a.href), 5000);
    return res;
  }

  async function search(nextOffset = 0) {
    offset = nextOffset;
    const seq = ++searchSeq;
    const qs = queryString({ limit: pageSize, offset });
    try {
      const r = await ctx.api(`/archive/search?${qs}`);
      if (seq !== searchSeq) return; // 已有更新的检索请求，忽略旧响应
      items = r.items || [];
      total = Number(r.total) || 0;
      renderRows();
    } catch (e) {
      if (seq !== searchSeq) return;
      const tbody = root.querySelector('#ar-tbody');
      if (tbody) tbody.innerHTML = `<tr><td colspan="8" class="muted">检索失败：${esc(e.message)}</td></tr>`;
    }
  }

  const closeDrawer = () => { const d = root.querySelector('#drawer'); if (d) d.innerHTML = ''; };

  async function openDetail(id) {
    let m;
    try { m = await ctx.api(`/archive/messages/${encodeURIComponent(id)}`); }
    catch (e) { toast(e.message, 'bad'); return; }
    const drawer = root.querySelector('#drawer');
    drawer.innerHTML = `<div class="drawer-mask"></div>
      <div class="drawer wide" role="dialog" aria-modal="true" aria-label="归档邮件详情">
        <h3>归档邮件 #${esc(m.id)}</h3>
        <div class="meta-line">${archiveDirection(m.direction)} <span class="muted">· ${esc(m.account)} · ${fmtTime(m.received_at)} · ${fmtBytes(m.size_bytes)}</span></div>
        <div class="notice-box" style="margin:12px 0">
          <b>${esc(m.subject || '（无主题）')}</b>
          <div style="font-size:12px;line-height:1.8;margin-top:6px">
            发件人：${esc(briefAddrs(m.from))}<br>
            收件人：${esc(briefAddrs(m.to))}${m.cc && m.cc.length ? `<br>抄送：${esc(briefAddrs(m.cc))}` : ''}<br>
            原始存放：${esc(m.mailbox_name || m.mailbox_role || '—')} · 归档时间：${fmtTime(m.archived_at)}
          </div>
        </div>
        ${m.attachments && m.attachments.length ? `<div class="meta-line">附件：${esc(m.attachments.join('、'))}</div>` : ''}
        <div class="muted" style="font-size:11.5px;word-break:break-all;margin:8px 0">SHA-256：<code>${esc(m.raw_sha256)}</code>${m.rfc_message_id ? `<br>Message-ID：${esc(m.rfc_message_id)}` : ''}</div>
        <div class="muted" style="margin:10px 0 6px">正文内容（归档快照）</div>
        <pre style="margin:0;padding:12px;background:var(--bg-soft,#f4f4f5);border-radius:8px;white-space:pre-wrap;word-break:break-word;max-height:320px;overflow:auto;font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;font-size:12.5px">${esc(m.body_text || '（无正文文本，请下载原始邮件查看）')}</pre>
        <div class="drawer-ops">
          <button type="button" class="btn ghost" id="ar-drawer-close">关闭</button>
          ${canManage ? `<button type="button" class="btn ghost" id="ar-drawer-hold">${m.legal_hold ? '取消法务保留' : '设为法务保留'}</button>` : ''}
          <button type="button" class="btn primary" id="ar-drawer-raw">下载原始邮件 (.eml)</button>
        </div>
      </div>`;
    drawer.querySelector('.drawer-mask').addEventListener('click', closeDrawer);
    drawer.querySelector('#ar-drawer-close').addEventListener('click', closeDrawer);
    drawer.querySelector('#ar-drawer-raw').addEventListener('click', async () => {
      try {
        await downloadFile(`/api/v1/archive/messages/${encodeURIComponent(id)}/raw`, `archive-${id}.eml`);
        toast('原始邮件已下载', 'ok');
      } catch (e) { toast(e.message, 'bad'); }
    });
    drawer.querySelector('#ar-drawer-hold')?.addEventListener('click', async () => {
      try {
        await ctx.api(`/archive/messages/${encodeURIComponent(id)}/hold`, { method: 'POST', body: JSON.stringify({ hold: !m.legal_hold }) });
        toast(!m.legal_hold ? '已设置法务保留' : '已取消法务保留', 'ok');
        closeDrawer();
        await search(offset);
      } catch (e) { toast(e.message, 'bad'); }
    });
  }

  root.querySelector('#ar-search-form').addEventListener('submit', (ev) => {
    ev.preventDefault();
    filter = readFilter();
    search(0);
  });
  root.querySelector('#ar-reset').addEventListener('click', () => {
    root.querySelector('#ar-search-form').reset();
    filter = {};
    search(0);
  });
  root.querySelector('#ar-tbody').addEventListener('click', async (ev) => {
    const view = ev.target.closest('[data-ar-view]');
    if (view) { openDetail(view.dataset.arView); return; }
    const raw = ev.target.closest('[data-ar-raw]');
    if (raw) {
      try {
        await downloadFile(`/api/v1/archive/messages/${encodeURIComponent(raw.dataset.arRaw)}/raw`, `archive-${raw.dataset.arRaw}.eml`);
        toast('原始邮件已下载', 'ok');
      } catch (e) { toast(e.message, 'bad'); }
      return;
    }
    const hold = ev.target.closest('[data-ar-hold]');
    if (hold) {
      const want = hold.dataset.hold === '1';
      try {
        await ctx.api(`/archive/messages/${encodeURIComponent(hold.dataset.arHold)}/hold`, { method: 'POST', body: JSON.stringify({ hold: want }) });
        toast(want ? '已设置法务保留' : '已取消法务保留', 'ok');
        await search(offset);
      } catch (e) { toast(e.message, 'bad'); }
    }
  });

  root.querySelector('#ar-export-csv')?.addEventListener('click', async (ev) => {
    const btn = ev.currentTarget;
    btn.disabled = true;
    try {
      const qs = queryString({ format: 'csv', limit: 5000 });
      const res = await downloadFile(`/api/v1/archive/export?${qs}`, 'archive-export.csv');
      const count = res.headers.get('X-Archive-Export-Count') || '0';
      const all = res.headers.get('X-Archive-Export-Total') || count;
      toast(Number(all) > Number(count) ? `已导出 ${count} 封（共 ${all} 封，超出单次上限）` : `已导出 ${count} 封`, 'ok');
    } catch (e) { toast(e.message, 'bad'); }
    finally { btn.disabled = false; }
  });
  root.querySelector('#ar-export-mbox')?.addEventListener('click', async (ev) => {
    const btn = ev.currentTarget;
    btn.disabled = true;
    try {
      const qs = queryString({ format: 'mbox', limit: 5000 });
      const res = await downloadFile(`/api/v1/archive/export?${qs}`, 'archive-export.mbox');
      const count = res.headers.get('X-Archive-Export-Count') || '0';
      const all = res.headers.get('X-Archive-Export-Total') || count;
      toast(Number(all) > Number(count) ? `已导出 ${count} 封原始邮件（共 ${all} 封，超出单次上限）` : `已导出 ${count} 封原始邮件`, 'ok');
    } catch (e) { toast(e.message, 'bad'); }
    finally { btn.disabled = false; }
  });

  root.querySelector('#ar-sync')?.addEventListener('click', async (ev) => {
    const btn = ev.currentTarget;
    btn.disabled = true;
    btn.querySelector('span').textContent = '同步中…';
    try {
      const r = await ctx.api('/archive/sync', { method: 'POST', body: '{}' });
      toast(`同步完成：新归档 ${Number(r.archived) || 0} 封${r.errors ? `，失败 ${r.errors} 次` : ''}`, r.errors ? 'warn' : 'ok');
      renderArchive(root, ctx);
    } catch (e) { toast(e.message, 'bad'); btn.disabled = false; btn.querySelector('span').textContent = '立即同步'; }
  });

  root.querySelector('#ar-save-policy')?.addEventListener('click', async (ev) => {
    const btn = ev.currentTarget;
    btn.disabled = true;
    try {
      const body = {
        retention_years: Number(root.querySelector('#ar-ret').value),
        legal_hold: root.querySelector('#ar-hold').checked,
      };
      await ctx.api('/archive/settings', { method: 'PUT', body: JSON.stringify(body) });
      toast('归档留存策略已保存', 'ok');
      renderArchive(root, ctx);
    } catch (e) { toast(e.message, 'bad'); btn.disabled = false; }
  });

  await search(0);
}

/* ---------------- 第 3 阶段：DLP 与外发审批 ---------------- */

function dlpTypeLabel(t) {
  return t === 'keyword' ? '敏感词' : t === 'regex' ? '正则匹配' : t === 'attachment' ? '附件类型' : t;
}
function dlpActionLabel(a) {
  return a === 'block' ? '拦截' : a === 'redact' ? '脱敏放行' : a === 'approve' ? '转交审批' : a;
}
function dlpActionBadge(a) {
  const cls = a === 'block' ? 'bad' : a === 'redact' ? 'wait' : 'info';
  return `<span class="badge ${cls}">${esc(dlpActionLabel(a))}</span>`;
}
function dlpSeverityLabel(s) {
  return s === 'high' ? '高' : s === 'medium' ? '中' : '低';
}
function dlpStatusLabel(s) {
  return ({ pending: '待审批', sending: '发送中', sent: '已通过并发送', rejected: '已驳回', failed: '发送失败', canceled: '已撤回' })[s] || s;
}
function dlpStatusBadge(s) {
  const cls = s === 'sent' ? 'ok' : s === 'pending' || s === 'sending' ? 'wait' : s === 'failed' || s === 'rejected' ? 'bad' : 'info';
  return `<span class="badge ${cls}">${esc(dlpStatusLabel(s))}</span>`;
}
function dlpRuleSummary(r) {
  if (r.type === 'keyword') return `关键词：${(r.keywords || []).join('、')}`;
  if (r.type === 'attachment') {
    const parts = [];
    if ((r.extensions || []).length) parts.push('扩展名：' + r.extensions.map((x) => '.' + x).join(' '));
    if ((r.mime_types || []).length) parts.push('MIME：' + r.mime_types.join(' '));
    return parts.join('；');
  }
  const pat = r.pattern || '';
  return '正则：' + (pat.length > 68 ? pat.slice(0, 68) + '…' : pat);
}

export async function renderDLP(root, ctx) {
  const toast = (msg, kind) => ctx.toast ? ctx.toast(msg, kind) : null;
  let tenantId = '';
  let data = null;
  let editingId = '';

  const q = (sel) => root.querySelector(sel);
  const tenantQuery = () => tenantId ? `?tenant_id=${encodeURIComponent(tenantId)}` : '';
  const load = async () => {
    data = await ctx.api('/dlp' + tenantQuery());
    tenantId = data.tenant_id || tenantId;
  };
  const policyPayload = () => ({
    enabled: !!data.enabled,
    rules: data.rules || [],
    internal_only_departments: data.internal_only_departments || [],
  });
  const savePolicy = async (msg) => {
    const r = await ctx.api('/dlp/policy' + tenantQuery(), { method: 'PUT', body: JSON.stringify(policyPayload()) });
    data.enabled = !!r.enabled;
    data.rules = r.rules || [];
    data.internal_only_departments = r.internal_only_departments || [];
    data.updated_at = r.updated_at;
    toast(msg || 'DLP 策略已保存', 'ok');
  };

  try { await load(); }
  catch (e) { root.innerHTML = empty('无法读取 DLP 策略', e.message); return; }

  const syncRuleFields = () => {
    const type = q('#dlp-r-type')?.value || 'keyword';
    const isKw = type === 'keyword', isRe = type === 'regex', isAtt = type === 'attachment';
    const show = (id, on) => { const el = q(id); if (el) el.style.display = on ? '' : 'none'; };
    show('#dlp-kw-wrap', isKw); show('#dlp-re-wrap', isRe); show('#dlp-att-wrap', isAtt); show('#dlp-mime-wrap', isAtt); show('#dlp-mask-wrap', !isAtt);
    const act = q('#dlp-r-action');
    if (act) {
      const redOpt = act.querySelector('option[value="redact"]');
      if (redOpt) { redOpt.disabled = isAtt; if (isAtt && act.value === 'redact') act.value = 'approve'; }
    }
    if (isKw) { const mw = q('#dlp-mask-wrap'); if (mw) mw.style.display = ''; }
  };

  const fillRuleForm = (r) => {
    editingId = r ? r.id : '';
    q('#dlp-r-name').value = r?.name || '';
    q('#dlp-r-type').value = r?.type || 'keyword';
    q('#dlp-r-action').value = r?.action || 'block';
    q('#dlp-r-sev').value = r?.severity || 'medium';
    q('#dlp-r-kw').value = (r?.keywords || []).join('\n');
    q('#dlp-r-re').value = r?.pattern || '';
    q('#dlp-r-ext').value = (r?.extensions || []).join(',');
    q('#dlp-r-mime').value = (r?.mime_types || []).join(',');
    q('#dlp-r-mask').value = r?.mask || '';
    q('#dlp-rule-save').textContent = r ? '保存修改' : '添加规则';
    q('#dlp-rule-cancel').hidden = !r;
    syncRuleFields();
  };

  const closeDrawer = () => { const d = q('#dlp-drawer'); if (d) d.innerHTML = ''; };
  const renderDrawer = (a) => {
    const hits = a.hits || [];
    const drawer = q('#dlp-drawer');
    drawer.innerHTML = `<div class="drawer-mask"></div>
      <div class="drawer wide" role="dialog" aria-modal="true" aria-label="外发审批详情">
        <h3>外发审批 · ${esc(a.subject || '（无主题）')}</h3>
        <div class="meta-line">${dlpStatusBadge(a.status)} <span class="muted">· 申请人 ${esc(a.requester)} · ${fmtTime(a.created_at)}</span></div>
        <div class="notice-box" style="margin:12px 0">
          <div style="font-size:12px;line-height:1.9">
            <b>发件邮箱：</b>${esc(a.mailbox)}${a.shared ? '（共享邮箱）' : ''}<br>
            <b>收件人：</b>${esc((a.to || []).join('、') || '—')}${(a.cc || []).length ? `<br><b>抄送：</b>${esc(a.cc.join('、'))}` : ''}${(a.bcc || []).length ? `<br><b>密送：</b>${esc(a.bcc.join('、'))}` : ''}<br>
            <b>附件：</b>${(a.attachments || []).length ? esc(a.attachments.map((x) => x.name).join('、')) : '无'}
          </div>
        </div>
        <div class="muted" style="margin:10px 0 6px">命中规则</div>
        <div style="display:flex;flex-wrap:wrap;gap:6px;margin-bottom:10px">${hits.map((h) => `<span class="badge ${h.action === 'block' ? 'bad' : h.action === 'redact' ? 'wait' : 'info'}">${esc(h.rule_name)} · ${esc(dlpActionLabel(h.action))}${h.field ? ' · ' + esc(h.field) : ''}${h.count ? ' ×' + h.count : ''}</span>`).join('') || '<span class="muted">—</span>'}</div>
        ${a.send_error ? `<div class="alert show" style="margin:0 0 10px"><span>${esc(a.send_error)}</span></div>` : ''}
        <div class="muted" style="margin:10px 0 6px">邮件正文（${a.status === 'pending' ? '审批预览' : '提交时快照'}）</div>
        <pre style="margin:0;padding:12px;background:var(--bg-soft,#f4f4f5);border-radius:8px;white-space:pre-wrap;word-break:break-word;max-height:300px;overflow:auto;font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;font-size:12.5px">${esc(a.text || '')}</pre>
        ${a.decision_note ? `<div class="muted" style="margin-top:10px;font-size:12px">审批意见：${esc(a.decision_note)}</div>` : ''}
        <div class="drawer-ops">
          <button type="button" class="btn ghost" id="dlp-drawer-close">关闭</button>
          ${a.status === 'pending' ? `<button type="button" class="btn ghost" id="dlp-drawer-reject">驳回</button><button type="button" class="btn primary" id="dlp-drawer-approve">通过并发送</button>` : ''}
        </div>
        ${a.status === 'pending' ? `<label class="field" style="margin-top:12px"><span>审批意见（可选）</span><input id="dlp-note" placeholder="例如：已确认收件方与内容，可以发送"></label>` : ''}
      </div>`;
    drawer.querySelector('.drawer-mask').addEventListener('click', closeDrawer);
    drawer.querySelector('#dlp-drawer-close').addEventListener('click', closeDrawer);
    const decide = async (decision) => {
      const note = (q('#dlp-note')?.value || '').trim();
      const btn = q(decision === 'approve' ? '#dlp-drawer-approve' : '#dlp-drawer-reject');
      if (btn) { btn.disabled = true; btn.textContent = decision === 'approve' ? '发送中…' : '处理中…'; }
      try {
        await ctx.api(`/dlp/approvals/${encodeURIComponent(a.id)}/decide`, { method: 'POST', body: JSON.stringify({ decision, note }) });
        toast(decision === 'approve' ? '已通过审批并发送邮件' : '已驳回外发申请', 'ok');
        closeDrawer();
        await reload();
      } catch (e) {
        toast(e.message, 'bad');
        closeDrawer();
        await reload().catch(() => {});
      }
    };
    drawer.querySelector('#dlp-drawer-approve')?.addEventListener('click', () => decide('approve'));
    drawer.querySelector('#dlp-drawer-reject')?.addEventListener('click', () => decide('reject'));
  };

  async function reload() {
    await load();
    renderAll();
  }

  function renderAll() {
    const rules = data.rules || [];
    const approvals = data.approvals || [];
    const depts = data.departments || [];
    const internal = data.internal_only_departments || [];
    const stats = data.stats || {};
    const tenants = data.tenants || [];
    const presets = data.presets || [];
    root.innerHTML = `
      <section class="page-head">
        <div>
          <h2>DLP 与外发审批</h2>
          <p class="sub">敏感内容扫描 · 自动脱敏/拦截 · 外发审批与部门收发范围控制${ctx.session?.isSuper ? '（平台管理员）' : '（租户级）'}</p>
        </div>
        <div class="head-ops">
          ${ctx.session?.isSuper && tenants.length ? `<label style="display:flex;align-items:center;gap:8px;font-size:12px;color:var(--ink-2)">租户
            <select id="dlp-tenant" class="dlp-select">${tenants.map((t) => `<option value="${esc(t.id)}" ${t.id === (data.tenant_id || '') ? 'selected' : ''}>${esc(t.name)}（${esc(t.id)}）</option>`).join('')}</select></label>` : ''}
          <button class="btn ghost" id="dlp-refresh">${ICONS.refresh}<span>刷新</span></button>
        </div>
      </section>
      <div class="cards">
        <div class="card"><div class="k">外发防护</div><div class="v small">${data.enabled ? '已启用' : '未启用'}</div><div class="t">${data.enabled ? '发信时实时扫描主题、正文与附件' : '当前不拦截、不脱敏、不转审批'}</div></div>
        <div class="card"><div class="k">生效规则</div><div class="v">${Number(stats.rules) || rules.filter((r) => r.enabled).length}</div><div class="t">共 ${rules.length} 条规则 · 支持拦截 / 脱敏 / 审批</div></div>
        <div class="card"><div class="k">待审批外发</div><div class="v">${Number(stats.pending_approvals) || 0}</div><div class="t">通过后由网关以原发件人身份发出</div></div>
        <div class="card"><div class="k">仅限内部收发部门</div><div class="v">${internal.length}</div><div class="t">${internal.length ? esc(internal.join('、')) : '未限制部门外发范围'}</div></div>
      </div>

      <section class="table-wrap" style="padding:16px;margin-bottom:16px">
        <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:10px;flex-wrap:wrap">
          <h3 style="margin:0">外发防护策略</h3>
          <div style="display:flex;align-items:center;gap:12px;flex-wrap:wrap">
            <label style="display:flex;align-items:center;gap:8px;font-size:13px;cursor:pointer">
              <input type="checkbox" id="dlp-enabled" ${data.enabled ? 'checked' : ''}> <span>启用 DLP 外发防护</span>
            </label>
            <button class="btn primary" id="dlp-save" type="button">保存策略</button>
          </div>
        </div>
        <p class="sub" style="margin:0 0 12px">规则命中优先级：拦截 &gt; 转交审批 &gt; 脱敏放行。拦截不消耗当日外发配额；审批单通过后才会真正投递，并继续沿用账号的收件人上限与日限额。</p>
        <div class="dlp-depts">
          <span class="dlp-depts-title">仅限内部收发的部门（不能向外域地址发信）</span>
          ${depts.length ? `<div class="dlp-dept-list">${depts.map((d) => `<label class="dlp-dept"><input type="checkbox" data-dlp-dept="${esc(d)}" ${internal.some((x) => x.toLowerCase() === d.toLowerCase()) ? 'checked' : ''}><span>${esc(d)}</span></label>`).join('')}</div>` : '<div class="muted" style="font-size:12px;margin-top:6px">尚未配置部门；可先在账号管理中为账号设置「所属部门」，或直接保存策略后在此选择。</div>'}
        </div>
      </section>

      <section class="table-wrap" style="padding:16px;margin-bottom:16px">
        <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:12px;flex-wrap:wrap">
          <h3 style="margin:0">DLP 规则</h3>
          <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap">
            <select id="dlp-preset" class="dlp-select"><option value="">套用内置模板…</option>${presets.map((p) => `<option value="${esc(p.id)}">${esc(p.name)}（${esc(dlpActionLabel(p.action))}）</option>`).join('')}</select>
            <button class="btn ghost" id="dlp-rule-reset" type="button">清空表单</button>
          </div>
        </div>
        <form id="dlp-rule-form" class="ar-filter" style="margin-bottom:14px">
          <label class="field" style="grid-column:span 2"><span>规则名称</span><input id="dlp-r-name" maxlength="80" placeholder="例如：身份证号外发审批" autocomplete="off"></label>
          <label class="field"><span>规则类型</span><select id="dlp-r-type"><option value="keyword">敏感词</option><option value="regex">正则匹配</option><option value="attachment">附件类型</option></select></label>
          <label class="field"><span>处置动作</span><select id="dlp-r-action"><option value="block">拦截</option><option value="redact">脱敏放行</option><option value="approve">转交审批</option></select></label>
          <label class="field" id="dlp-kw-wrap" style="grid-column:span 2"><span>敏感词（每行或逗号分隔，不区分大小写）</span><textarea id="dlp-r-kw" rows="2" placeholder="报价单&#10;内部机密"></textarea></label>
          <label class="field" id="dlp-re-wrap" style="grid-column:span 2;display:none"><span>正则表达式（RE2 语法）</span><input id="dlp-r-re" placeholder="例如：[1-9]\\d{5}..." autocomplete="off" spellcheck="false"></label>
          <label class="field" id="dlp-att-wrap" style="grid-column:span 1;display:none"><span>附件扩展名（逗号分隔）</span><input id="dlp-r-ext" placeholder="zip,rar,7z" autocomplete="off"></label>
          <label class="field" id="dlp-mime-wrap" style="grid-column:span 1;display:none"><span>MIME 类型（可选）</span><input id="dlp-r-mime" placeholder="application/zip,image/*" autocomplete="off"></label>
          <label class="field"><span>严重级别</span><select id="dlp-r-sev"><option value="high">高</option><option value="medium" selected>中</option><option value="low">低</option></select></label>
          <label class="field" id="dlp-mask-wrap"><span>脱敏替换文本（可选）</span><input id="dlp-r-mask" placeholder="默认 ***" autocomplete="off"></label>
          <div style="grid-column:1/-1;display:flex;justify-content:flex-end;gap:8px">
            <button class="btn ghost" id="dlp-rule-cancel" type="button" hidden>取消编辑</button>
            <button class="btn primary" id="dlp-rule-save" type="submit">添加规则</button>
          </div>
        </form>
        <div class="table-wrap">
          <table class="grid ar-table">
            <thead><tr><th>规则名称</th><th>类型</th><th>匹配条件</th><th>处置</th><th>级别</th><th>状态</th><th style="text-align:right">操作</th></tr></thead>
            <tbody>${rules.length ? rules.map((r) => `
              <tr>
                <td><b>${esc(r.name)}</b></td>
                <td class="nowrap">${esc(dlpTypeLabel(r.type))}</td>
                <td class="wrap" style="font-size:12px"><span class="muted">${esc(dlpRuleSummary(r))}</span></td>
                <td class="nowrap">${dlpActionBadge(r.action)}</td>
                <td class="nowrap">${esc(dlpSeverityLabel(r.severity))}</td>
                <td class="nowrap">${r.enabled ? '<span class="badge ok">启用</span>' : '<span class="badge wait">停用</span>'}</td>
                <td class="ops"><button type="button" class="btn tiny" data-dlp-edit="${esc(r.id)}">编辑</button><button type="button" class="btn tiny" data-dlp-toggle="${esc(r.id)}">${r.enabled ? '停用' : '启用'}</button><button type="button" class="btn tiny" data-dlp-del="${esc(r.id)}">删除</button></td>
              </tr>`).join('') : '<tr><td colspan="7"><div class="empty" style="padding:28px 12px"><div class="empty-title">尚未配置 DLP 规则</div><div class="empty-hint">从右上角「套用内置模板」开始，或手动添加敏感词 / 正则 / 附件类型规则</div></div></td></tr>'}</tbody>
          </table>
        </div>
      </section>

      <section class="table-wrap" style="padding:16px;margin-bottom:16px">
        <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:12px">
          <h3 style="margin:0">外发审批队列</h3>
          <span class="muted" style="font-size:12px">待审批 ${Number(stats.pending_approvals) || 0} 条 · 最近 ${approvals.length} 条</span>
        </div>
        <div class="table-wrap">
          <table class="grid ar-table">
            <thead><tr><th>提交时间</th><th>申请人</th><th>主题</th><th>收件人</th><th>命中规则</th><th>状态</th><th style="text-align:right">操作</th></tr></thead>
            <tbody>${approvals.length ? approvals.map((a) => `
              <tr>
                <td class="muted nowrap">${fmtTime(a.created_at)}</td>
                <td class="nowrap"><b class="mono">${esc(a.requester)}</b>${a.shared ? '<div class="muted" style="font-size:11px">共享邮箱 ' + esc(a.mailbox) + '</div>' : ''}</td>
                <td class="wrap"><b>${esc(a.subject || '（无主题）')}</b></td>
                <td class="wrap" style="font-size:12px">${esc((a.to || []).join('、') || '—')}</td>
                <td class="wrap" style="font-size:12px">${(a.hits || []).map((h) => `<span class="badge ${h.action === 'block' ? 'bad' : h.action === 'redact' ? 'wait' : 'info'}">${esc(h.rule_name)}</span>`).join(' ') || '—'}</td>
                <td class="nowrap">${dlpStatusBadge(a.status)}</td>
                <td class="ops"><button type="button" class="btn tiny ${a.status === 'pending' ? 'primary' : ''}" data-dlp-view="${esc(a.id)}">${a.status === 'pending' ? '审批' : '详情'}</button></td>
              </tr>`).join('') : '<tr><td colspan="7"><div class="empty" style="padding:28px 12px"><div class="empty-title">暂无外发审批记录</div><div class="empty-hint">当邮件命中「转交审批」规则时，会出现在这里等待管理员处理</div></div></td></tr>'}</tbody>
          </table>
        </div>
      </section>
      <div id="dlp-drawer"></div>`;

    // 事件绑定
    q('#dlp-tenant')?.addEventListener('change', async (ev) => {
      tenantId = ev.target.value;
      try { await reload(); } catch (e) { toast(e.message, 'bad'); }
    });
    q('#dlp-refresh')?.addEventListener('click', () => reload().catch((e) => toast(e.message, 'bad')));
    q('#dlp-save')?.addEventListener('click', async (ev) => {
      const btn = ev.currentTarget;
      btn.disabled = true;
      data.enabled = !!q('#dlp-enabled')?.checked;
      data.internal_only_departments = Array.from(root.querySelectorAll('[data-dlp-dept]:checked')).map((x) => x.getAttribute('data-dlp-dept'));
      try { await savePolicy('DLP 策略已保存'); await reload(); }
      catch (e) { toast(e.message, 'bad'); btn.disabled = false; }
    });
    q('#dlp-r-type')?.addEventListener('change', syncRuleFields);
    q('#dlp-preset')?.addEventListener('change', (ev) => {
      const p = (data.presets || []).find((x) => x.id === ev.target.value);
      if (!p) return;
      fillRuleForm(null);
      q('#dlp-r-name').value = p.name;
      q('#dlp-r-type').value = p.type;
      q('#dlp-r-action').value = p.action;
      q('#dlp-r-sev').value = p.severity || 'medium';
      if (p.type === 'regex') q('#dlp-r-re').value = p.pattern || '';
      if (p.type === 'attachment') q('#dlp-r-ext').value = (p.extensions || []).join(',');
      syncRuleFields();
      ev.target.value = '';
    });
    q('#dlp-rule-reset')?.addEventListener('click', () => fillRuleForm(null));
    q('#dlp-rule-cancel')?.addEventListener('click', () => fillRuleForm(null));
    const form = q('#dlp-rule-form');
    form?.addEventListener('submit', async (ev) => {
      ev.preventDefault();
      const name = q('#dlp-r-name').value.trim();
      const type = q('#dlp-r-type').value;
      const action = q('#dlp-r-action').value;
      if (!name) { toast('请填写规则名称', 'warn'); q('#dlp-r-name').focus(); return; }
      const rule = { id: editingId || '', name, type, enabled: true, action, severity: q('#dlp-r-sev').value };
      const mask = q('#dlp-r-mask').value.trim();
      if (mask) rule.mask = mask;
      if (type === 'keyword') {
        const kws = q('#dlp-r-kw').value.split(/[\n,，;；]+/).map((x) => x.trim()).filter(Boolean);
        if (!kws.length) { toast('请至少填写一个敏感词', 'warn'); q('#dlp-r-kw').focus(); return; }
        rule.keywords = kws;
      } else if (type === 'regex') {
        const pat = q('#dlp-r-re').value.trim();
        if (!pat) { toast('请填写正则表达式', 'warn'); q('#dlp-r-re').focus(); return; }
        rule.pattern = pat;
      } else {
        const exts = q('#dlp-r-ext').value.split(/[\s,，]+/).map((x) => x.trim().replace(/^\./, '')).filter(Boolean);
        const mimes = q('#dlp-r-mime').value.split(/[\s,，]+/).map((x) => x.trim()).filter(Boolean);
        if (!exts.length && !mimes.length) { toast('请填写附件扩展名或 MIME 类型', 'warn'); q('#dlp-r-ext').focus(); return; }
        rule.extensions = exts; rule.mime_types = mimes;
      }
      const btn = q('#dlp-rule-save');
      btn.disabled = true;
      try {
        if (editingId) {
          const old = (data.rules || []).find((x) => x.id === editingId);
          if (old) rule.enabled = old.enabled;
          data.rules = (data.rules || []).map((x) => x.id === editingId ? rule : x);
        } else {
          data.rules = [...(data.rules || []), rule];
        }
        await savePolicy(editingId ? '规则已更新' : '规则已添加');
        editingId = '';
        await reload();
      } catch (e) { toast(e.message, 'bad'); btn.disabled = false; }
    });
    root.querySelectorAll('[data-dlp-edit]').forEach((btn) => btn.addEventListener('click', () => {
      const r = (data.rules || []).find((x) => x.id === btn.getAttribute('data-dlp-edit'));
      if (!r) return;
      fillRuleForm(r);
      q('#dlp-rule-form')?.scrollIntoView({ behavior: 'smooth', block: 'center' });
    }));
    root.querySelectorAll('[data-dlp-toggle]').forEach((btn) => btn.addEventListener('click', async () => {
      const id = btn.getAttribute('data-dlp-toggle');
      const r = (data.rules || []).find((x) => x.id === id);
      if (!r) return;
      btn.disabled = true;
      try {
        data.rules = data.rules.map((x) => x.id === id ? { ...x, enabled: !x.enabled } : x);
        await savePolicy(r.enabled ? '规则已停用' : '规则已启用');
        await reload();
      } catch (e) { toast(e.message, 'bad'); btn.disabled = false; }
    }));
    root.querySelectorAll('[data-dlp-del]').forEach((btn) => btn.addEventListener('click', async () => {
      const id = btn.getAttribute('data-dlp-del');
      const r = (data.rules || []).find((x) => x.id === id);
      if (!r) return;
      if (!window.confirm(`确定删除规则「${r.name}」吗？`)) return;
      btn.disabled = true;
      try {
        data.rules = data.rules.filter((x) => x.id !== id);
        await savePolicy('规则已删除');
        if (editingId === id) editingId = '';
        await reload();
      } catch (e) { toast(e.message, 'bad'); btn.disabled = false; }
    }));
    root.querySelectorAll('[data-dlp-view]').forEach((btn) => btn.addEventListener('click', () => {
      const a = (data.approvals || []).find((x) => x.id === btn.getAttribute('data-dlp-view'));
      if (a) renderDrawer(a);
    }));
    syncRuleFields();
  }

  renderAll();
}

/* ---------------- 第 4 阶段：加密与认证 ---------------- */
const CRYPTO_MODES = [
  ['off', '不加密（普通邮件）'],
  ['smime_sign', 'S/MIME 签名'],
  ['smime_encrypt', 'S/MIME 加密'],
  ['smime_sign_encrypt', 'S/MIME 签名并加密'],
  ['pgp_sign', 'OpenPGP 签名'],
  ['pgp_encrypt', 'OpenPGP 加密'],
  ['pgp_sign_encrypt', 'OpenPGP 签名并加密'],
];

function cryptoModeLabel(mode) {
  return (CRYPTO_MODES.find((m) => m[0] === mode) || [mode, mode || '—'])[1];
}

function cryptoKeySummary(kind, rec) {
  if (!rec) return '<span class="badge wait">未配置</span>';
  const info = rec.info || {};
  const ok = rec.has_private_key !== false && !!(info.subject || info.fingerprint || info.emails || info.user_ids || info.serial);
  const bits = [];
  if (kind === 'smime') {
    if (info.subject) bits.push(info.subject);
    if (info.serial) bits.push('序列号 ' + String(info.serial).slice(0, 16));
    if (info.not_after) bits.push('到期 ' + fmtTime(info.not_after));
  } else {
    if (info.fingerprint) bits.push('指纹 ' + String(info.fingerprint).slice(-16).toUpperCase());
    if (info.emails && info.emails.length) bits.push(info.emails.join('、'));
    if (info.not_after) bits.push('到期 ' + fmtTime(info.not_after));
  }
  return `<span class="badge ${ok ? 'ok' : 'wait'}">${ok ? '已托管私钥' : '仅有公钥'}</span><div class="muted" style="font-size:11.5px;margin-top:4px;line-height:1.6;word-break:break-all">${esc(bits.join(' · ') || '—')}</div>`;
}

export async function renderCrypto(root, ctx) {
  const toast = (msg, kind) => ctx.toast ? ctx.toast(msg, kind) : null;
  let data = null;
  const q = (sel) => root.querySelector(sel);

  const load = async () => { data = await ctx.api('/crypto'); };

  const post = async (path, body, method = 'POST') => ctx.api(path, { method, body: JSON.stringify(body || {}) });
  const addrPath = (addr, tail) => `/crypto/accounts/${encodeURIComponent(addr)}/${tail}`;

  const closeModal = () => { const m = q('#crypto-modal'); if (m) m.remove(); };
  const openModal = (addr, kind, action) => {
    const existing = q('#crypto-modal');
    if (existing) existing.remove();
    const wrap = document.createElement('div');
    wrap.id = 'crypto-modal';
    wrap.innerHTML = `<div class="drawer-mask"></div>
      <div class="drawer wide" role="dialog" aria-modal="true" aria-label="配置加密密钥">
        <h3>${action === 'upload' ? '导入' : '生成'} ${kind === 'smime' ? 'S/MIME 证书' : 'OpenPGP 密钥'} · ${esc(addr)}</h3>
        <div class="meta-line muted">私钥由网关加密后托管，仅用于代发时的签名和收信解密，管理页面不会回显私钥内容。</div>
        <div id="crypto-modal-body" style="margin-top:14px"></div>
        <div class="drawer-ops">
          <button type="button" class="btn ghost" id="cm-cancel">取消</button>
          <button type="button" class="btn primary" id="cm-ok">${action === 'upload' ? '保存密钥' : '生成密钥'}</button>
        </div>
      </div>`;
    document.body.appendChild(wrap);
    const body = wrap.querySelector('#crypto-modal-body');
    if (action === 'generate') {
      body.innerHTML = kind === 'smime'
        ? `<label class="field"><span>证书名称（Common Name）</span><input id="cm-name" value="${esc(addr)}" autocomplete="off"></label>
           <label class="field" style="margin-top:10px"><span>有效期（天）</span><input id="cm-days" type="number" value="730" min="30" max="3650"></label>
           <div class="muted" style="margin-top:10px;font-size:12px">将生成 RSA 2048 自签名证书；对接外部客户时建议导入受信任 CA 签发的证书。</div>`
        : `<label class="field"><span>密钥名称（Name）</span><input id="cm-name" value="${esc(addr)}" autocomplete="off"></label>
           <label class="field" style="margin-top:10px"><span>有效期（天，0 表示不过期）</span><input id="cm-days" type="number" value="0" min="0" max="3650"></label>
           <div class="muted" style="margin-top:10px;font-size:12px">将生成 RSA 2048 OpenPGP 密钥对；私钥由网关加密托管。</div>`;
    } else if (kind === 'smime') {
      body.innerHTML = `<label class="field"><span>证书（PEM，可包含证书链）</span><textarea id="cm-cert" rows="6" placeholder="-----BEGIN CERTIFICATE-----" spellcheck="false"></textarea></label>
        <label class="field" style="margin-top:10px"><span>私钥（PEM）</span><textarea id="cm-key" rows="6" placeholder="-----BEGIN PRIVATE KEY-----" spellcheck="false"></textarea></label>
        <label class="field" style="margin-top:10px"><span>私钥口令（可选）</span><input id="cm-pass" type="password" autocomplete="off"></label>`;
    } else {
      body.innerHTML = `<label class="field"><span>PGP 私钥（ASCII Armor，含私钥块）</span><textarea id="cm-key" rows="7" placeholder="-----BEGIN PGP PRIVATE KEY BLOCK-----" spellcheck="false"></textarea></label>
        <label class="field" style="margin-top:10px"><span>PGP 公钥（可选，留空从私钥提取）</span><textarea id="cm-pub" rows="5" placeholder="-----BEGIN PGP PUBLIC KEY BLOCK-----" spellcheck="false"></textarea></label>
        <label class="field" style="margin-top:10px"><span>私钥口令（可选）</span><input id="cm-pass" type="password" autocomplete="off"></label>`;
    }
    wrap.querySelector('.drawer-mask').addEventListener('click', closeModal);
    wrap.querySelector('#cm-cancel').addEventListener('click', closeModal);
    wrap.querySelector('#cm-ok').addEventListener('click', async () => {
      const btn = wrap.querySelector('#cm-ok');
      btn.disabled = true;
      try {
        if (action === 'generate') {
          const name = (wrap.querySelector('#cm-name')?.value || addr).trim();
          const days = Number(wrap.querySelector('#cm-days')?.value || 0);
          const r = kind === 'smime'
            ? await post(addrPath(addr, 'smime/generate'), { common_name: name, valid_days: days })
            : await post(addrPath(addr, 'pgp/generate'), { name, valid_days: days });
          toast(r.message || '密钥已生成', 'ok');
        } else if (kind === 'smime') {
          await post(addrPath(addr, 'smime'), {
            cert_pem: wrap.querySelector('#cm-cert').value,
            private_key_pem: wrap.querySelector('#cm-key').value,
            password: wrap.querySelector('#cm-pass').value,
          }, 'PUT');
          toast('S/MIME 证书与私钥已保存', 'ok');
        } else {
          await post(addrPath(addr, 'pgp'), {
            public_key: wrap.querySelector('#cm-pub').value,
            private_key: wrap.querySelector('#cm-key').value,
            passphrase: wrap.querySelector('#cm-pass').value,
          }, 'PUT');
          toast('OpenPGP 密钥已保存', 'ok');
        }
        closeModal();
        await reload();
      } catch (e) {
        toast(e.message, 'bad');
        btn.disabled = false;
      }
    });
  };

  async function reload() {
    await load();
    renderAll();
  }

  function renderAll() {
    const ids = data.identities || [];
    const accounts = data.accounts || [];
    const contacts = data.contacts || [];
    const stats = data.stats || {};
    const tr = data.transport || {};
    const byAddr = new Map(ids.map((x) => [String(x.address || '').toLowerCase(), x]));
    const maxAgeTxt = tr.mta_sts_max_age ? `${Math.round(Number(tr.mta_sts_max_age) / 86400)} 天` : '—';
    // 合并账号登记簿与已有加密身份：即使账号不在登记簿（例如外部代管或历史数据），也要能看到并维护其密钥。
    const rowAccountMap = new Map();
    accounts.forEach((a) => rowAccountMap.set(String(a.address || '').toLowerCase(), a));
    ids.forEach((id) => {
      const addr = String(id.address || '').toLowerCase();
      if (addr && !rowAccountMap.has(addr)) rowAccountMap.set(addr, { address: id.address, display_name: '未在账号登记簿', disabled: false });
    });
    const rowAccounts = Array.from(rowAccountMap.values()).sort((a, b) => String(a.address || '').localeCompare(String(b.address || '')));

    const rows = rowAccounts.map((a) => {
      const addr = String(a.address || '').toLowerCase();
      const id = byAddr.get(addr) || {};
      const hasSmime = !!(id.smime && id.smime.info);
      const hasPgp = !!(id.pgp && id.pgp.info);
      const smimePriv = !!(id.smime && id.smime.has_private_key);
      const pgpPriv = !!(id.pgp && id.pgp.has_private_key);
      const currentMode = id.default_mode || 'off';
      return `<tr>
        <td style="min-width:185px"><b>${esc(a.address)}</b>${a.display_name ? `<div class="muted" style="font-size:11.5px;margin-top:2px">${esc(a.display_name)}</div>` : ''}${a.disabled ? ' <span class="badge bad">已禁用</span>' : ''}</td>
        <td style="min-width:210px">${cryptoKeySummary('smime', id.smime)}</td>
        <td style="min-width:210px">${cryptoKeySummary('pgp', id.pgp)}</td>
        <td>
          <select class="crypto-select" data-crypto-mode="${esc(addr)}" title="该账号默认外发加密方式">
            ${CRYPTO_MODES.map(([m, label]) => {
              const needsSmime = m.startsWith('smime_');
              const needsPgp = m.startsWith('pgp_');
              const disabled = (needsSmime && !smimePriv) || (needsPgp && !pgpPriv);
              return `<option value="${m}" ${m === currentMode ? 'selected' : ''} ${disabled ? 'disabled' : ''}>${disabled ? label + '（需先配置私钥）' : label}</option>`;
            }).join('')}
          </select>
        </td>
        <td class="ops"><div class="crypto-ops">
          <div class="crypto-op-row"><span class="crypto-op-tag">S/MIME</span>
            <button type="button" class="btn tiny" data-crypto-gen="smime" data-addr="${esc(addr)}">生成</button>
            <button type="button" class="btn tiny" data-crypto-up="smime" data-addr="${esc(addr)}">导入</button>
            ${hasSmime ? `<button type="button" class="btn tiny danger" data-crypto-del="smime" data-addr="${esc(addr)}">删除</button>` : ''}
          </div>
          <div class="crypto-op-row"><span class="crypto-op-tag">PGP</span>
            <button type="button" class="btn tiny" data-crypto-gen="pgp" data-addr="${esc(addr)}">生成</button>
            <button type="button" class="btn tiny" data-crypto-up="pgp" data-addr="${esc(addr)}">导入</button>
            ${hasPgp ? `<button type="button" class="btn tiny danger" data-crypto-del="pgp" data-addr="${esc(addr)}">删除</button>` : ''}
          </div>
        </div></td>
      </tr>`;
    }).join('');

    root.innerHTML = `
      <section class="page-head">
        <div>
          <h2>加密与认证</h2>
          <p class="sub">S/MIME 与 OpenPGP 密钥托管 · 外发签名/加密 · 收信解密验签 · 传输层合规${ctx.session?.isSuper ? '（平台管理员）' : '（租户级）'}</p>
        </div>
        <div class="head-ops">
          <button class="btn ghost" id="crypto-refresh">${ICONS.refresh}<span>刷新</span></button>
        </div>
      </section>
      <div class="cards">
        <div class="card"><div class="k">S/MIME 就绪账号</div><div class="v">${Number(stats.smime_ready) || 0}</div><div class="t">已托管证书与私钥，可用于签名/加密</div></div>
        <div class="card"><div class="k">OpenPGP 就绪账号</div><div class="v">${Number(stats.pgp_ready) || 0}</div><div class="t">已托管 OpenPGP 密钥对</div></div>
        <div class="card"><div class="k">外部联系人公钥</div><div class="v">${Number(stats.contacts) || contacts.length}</div><div class="t">用于给外部收件人加密</div></div>
        <div class="card"><div class="k">传输认证</div><div class="v small">${tr.force_https ? 'HTTPS 已强制' : 'HTTPS 未强制'}</div><div class="t">MTA-STS：${esc(tr.mta_sts_mode || '未启用')}${tr.mta_sts_mx ? ' · ' + esc(tr.mta_sts_mx) : ''}</div></div>
      </div>

      <section class="table-wrap" style="padding:16px;margin-bottom:16px">
        <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:10px;flex-wrap:wrap">
          <h3 style="margin:0">传输与认证</h3>
          <span class="badge ${tr.force_https && tr.mta_sts_mode === 'enforce' ? 'ok' : tr.mta_sts_mode ? 'info' : 'wait'}">${tr.force_https && tr.mta_sts_mode === 'enforce' ? '已强制加密传输' : '部分启用'}</span>
        </div>
        <div style="display:flex;flex-wrap:wrap;gap:8px">
          <span class="badge ${tr.force_https ? 'ok' : 'wait'}">强制 HTTPS：${tr.force_https ? '已启用' : '未启用'}</span>
          <span class="badge ${tr.mta_sts_mode ? 'ok' : 'wait'}">MTA-STS：${esc(tr.mta_sts_mode || '未启用')}</span>
          <span class="badge info">策略 MX：${esc(tr.mta_sts_mx || '—')}</span>
          <span class="badge info">策略缓存：${esc(maxAgeTxt)}</span>
          <span class="badge info">外发签名/加密：已接入发信链路</span>
        </div>
        <p class="sub" style="margin:10px 0 0">SMTP 入站/出站传输层 TLS 与 MTA-STS 策略由引擎和反向代理执行；S/MIME、OpenPGP 在网关层完成 MIME 封装、签名、加密与收信解密验签。</p>
      </section>

      <section class="table-wrap" style="padding:16px;margin-bottom:16px">
        <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:12px;flex-wrap:wrap">
          <h3 style="margin:0">账号加密身份</h3>
          <span class="muted" style="font-size:12px">共 ${rowAccounts.length} 个账号 · 私钥加密托管，页面不回显</span>
        </div>
        ${rowAccounts.length ? `<div style="overflow:auto"><table class="grid ar-table">
          <thead><tr><th>账号</th><th>S/MIME</th><th>OpenPGP</th><th>默认发送方式</th><th>密钥操作</th></tr></thead>
          <tbody>${rows}</tbody>
        </table></div>` : empty('暂无邮箱账号', '先在「账号」页创建邮箱账号，再为其配置加密身份')}
      </section>

      <section class="table-wrap" style="padding:16px;margin-bottom:16px">
        <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:12px;flex-wrap:wrap">
          <h3 style="margin:0">外部联系人公钥 / 证书</h3>
          <span class="muted" style="font-size:12px">给外部收件人发送加密邮件前，需先登记对方的 S/MIME 证书或 PGP 公钥</span>
        </div>
        <form id="crypto-contact-form" class="ar-filter" style="margin-bottom:14px">
          <label class="field"><span>联系人邮箱</span><input id="cc-email" placeholder="client@example.com" autocomplete="off"></label>
          <label class="field"><span>协议</span><select id="cc-proto"><option value="smime">S/MIME 证书</option><option value="pgp">OpenPGP 公钥</option></select></label>
          <label class="field" style="grid-column:span 2"><span>证书 / 公钥（PEM 或 ASCII Armor）</span><textarea id="cc-material" rows="2" placeholder="-----BEGIN CERTIFICATE----- 或 -----BEGIN PGP PUBLIC KEY BLOCK-----" spellcheck="false"></textarea></label>
          <div style="display:flex;align-items:flex-end;gap:8px"><button class="btn primary" type="submit">保存公钥</button></div>
        </form>
        ${contacts.length ? `<div style="overflow:auto"><table class="grid ar-table">
          <thead><tr><th>联系人</th><th>协议</th><th>摘要</th><th>更新时间</th><th>操作</th></tr></thead>
          <tbody>${contacts.map((c) => {
            const info = c.smime_info || c.pgp_info || {};
            let line = '';
            if (c.protocol === 'smime') line = [info.subject, info.serial, info.not_after ? '到期 ' + fmtTime(info.not_after) : ''].filter(Boolean).join(' · ');
            else line = [info.fingerprint ? '指纹 ' + String(info.fingerprint).toUpperCase() : '', (info.emails || []).join('、')].filter(Boolean).join(' · ');
            return `<tr>
              <td><b>${esc(c.email)}</b></td>
              <td><span class="badge ${c.protocol === 'smime' ? 'info' : 'ok'}">${c.protocol === 'smime' ? 'S/MIME' : 'OpenPGP'}</span></td>
              <td class="wrap" style="font-size:12px"><span class="muted" style="word-break:break-all">${esc(line || '—')}</span></td>
              <td class="nowrap">${fmtTime(c.updated_at)}</td>
              <td class="ops"><button type="button" class="btn tiny danger" data-contact-del="${esc(c.email)}">删除</button></td>
            </tr>`;
          }).join('')}</tbody>
        </table></div>` : empty('尚未登记联系人公钥', '登记外部客户的 S/MIME 证书或 PGP 公钥后，即可在写信时选择对应方式加密')}
      </section>`;

    q('#crypto-refresh')?.addEventListener('click', () => reload().catch((e) => toast(e.message, 'bad')));

    root.querySelectorAll('[data-crypto-gen]').forEach((btn) => btn.addEventListener('click', () => openModal(btn.dataset.addr, btn.dataset.cryptoGen, 'generate')));
    root.querySelectorAll('[data-crypto-up]').forEach((btn) => btn.addEventListener('click', () => openModal(btn.dataset.addr, btn.dataset.cryptoUp, 'upload')));
    root.querySelectorAll('[data-crypto-del]').forEach((btn) => btn.addEventListener('click', async () => {
      const kind = btn.dataset.cryptoDel;
      const addr = btn.dataset.addr;
      if (!confirm(`确定删除 ${addr} 的 ${kind === 'smime' ? 'S/MIME' : 'PGP'} 密钥吗？删除后将无法使用该协议签名或解密。`)) return;
      try {
        await post(addrPath(addr, kind), {}, 'DELETE');
        toast('密钥已删除', 'ok');
        await reload();
      } catch (e) { toast(e.message, 'bad'); }
    }));
    root.querySelectorAll('[data-crypto-mode]').forEach((sel) => sel.addEventListener('change', async () => {
      const addr = sel.dataset.cryptoMode;
      const mode = sel.value;
      try {
        await post(addrPath(addr, 'preferences'), { default_mode: mode }, 'PUT');
        toast(`已将 ${addr} 的默认发送方式设为「${cryptoModeLabel(mode)}」`, 'ok');
        await reload();
      } catch (e) {
        toast(e.message, 'bad');
        await reload().catch(() => {});
      }
    }));
    root.querySelectorAll('[data-contact-del]').forEach((btn) => btn.addEventListener('click', async () => {
      const email = btn.dataset.contactDel;
      if (!confirm(`确定删除联系人 ${email} 的公钥/证书吗？`)) return;
      try {
        await post(`/crypto/contacts/${encodeURIComponent(email)}`, {}, 'DELETE');
        toast('联系人公钥已删除', 'ok');
        await reload();
      } catch (e) { toast(e.message, 'bad'); }
    }));
    q('#crypto-contact-form')?.addEventListener('submit', async (ev) => {
      ev.preventDefault();
      const email = q('#cc-email').value.trim();
      const protocol = q('#cc-proto').value;
      const material = q('#cc-material').value.trim();
      if (!email || !material) { toast('请填写联系人邮箱与证书/公钥内容', 'warn'); return; }
      try {
        await post('/crypto/contacts', { email, protocol, material }, 'PUT');
        toast('联系人公钥已保存', 'ok');
        await reload();
      } catch (e) { toast(e.message, 'bad'); }
    });
  }

  try { await load(); }
  catch (e) { root.innerHTML = empty('无法读取加密与认证配置', e.message); return; }
  renderAll();
}
