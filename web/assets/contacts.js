// 通讯录视图：通过网关 /api/v1/contacts 读写引擎 JMAP Contacts，与 CardDAV 同步共享。

const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({
  '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
}[c]));

const ICONS = {
  plus: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M12 5v14M5 12h14"/></svg>',
  search: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/></svg>',
  edit: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z"/></svg>',
  trash: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M3 6h18M8 6V4h8v2M19 6l-1 14H6L5 6"/></svg>',
  send: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="m22 2-7 20-4-9-9-4Z"/><path d="M22 2 11 13"/></svg>',
  users: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87"/><path d="M16 3.13a4 4 0 0 1 0 7.75"/></svg>',
};

function initialOf(s) {
  const t = (s || '?').trim();
  return t ? t.slice(0, 1).toUpperCase() : '?';
}

function openModal(root, ctx, contact, onSaved) {
  const isEdit = !!(contact && contact.id);
  const mask = document.createElement('div');
  mask.className = 'drawer-mask';
  mask.innerHTML = `
    <aside class="drawer collab-drawer" role="dialog" aria-modal="true" aria-label="${isEdit ? '编辑联系人' : '新建联系人'}">
      <h3>${isEdit ? '编辑联系人' : '新建联系人'}</h3>
      <p class="sub">保存后同步到 CardDAV，可在手机与桌面通讯录客户端查看</p>
      <label class="drawer-field"><span>姓名</span>
        <input id="ct-name" maxlength="120" value="${esc(contact?.name || '')}" placeholder="姓名（或公司名）"></label>
      <label class="drawer-field"><span>邮箱</span>
        <input id="ct-email" type="email" maxlength="254" value="${esc(contact?.email || '')}" placeholder="name@example.com"></label>
      <label class="drawer-field"><span>电话</span>
        <input id="ct-phone" maxlength="40" value="${esc(contact?.phone || '')}" placeholder="可选"></label>
      <label class="drawer-field"><span>公司 / 组织</span>
        <input id="ct-org" maxlength="160" value="${esc(contact?.org || '')}" placeholder="可选"></label>
      <label class="drawer-field"><span>备注</span>
        <textarea id="ct-note" rows="4" maxlength="2000" placeholder="可选">${esc(contact?.note || '')}</textarea></label>
      <div class="drawer-ops">
        <button type="button" class="btn ghost" id="ct-cancel">取消</button>
        <button type="button" class="btn primary" id="ct-save">${isEdit ? '保存修改' : '保存联系人'}</button>
      </div>
    </aside>`;
  document.body.appendChild(mask);
  const close = () => mask.remove();
  mask.addEventListener('click', (e) => { if (e.target === mask) close(); });
  mask.querySelector('#ct-cancel').addEventListener('click', close);
  const nameEl = mask.querySelector('#ct-name');
  const emailEl = mask.querySelector('#ct-email');
  setTimeout(() => (contact?.name ? emailEl : nameEl).focus(), 50);
  mask.querySelector('#ct-save').addEventListener('click', async () => {
    const payload = {
      name: nameEl.value.trim(),
      email: emailEl.value.trim(),
      phone: mask.querySelector('#ct-phone').value.trim(),
      org: mask.querySelector('#ct-org').value.trim(),
      note: mask.querySelector('#ct-note').value.trim(),
    };
    if (!payload.name && !payload.email) { ctx.toast('请至少填写姓名或邮箱', 'bad'); nameEl.focus(); return; }
    if (payload.email && !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(payload.email)) {
      ctx.toast('邮箱地址格式不正确', 'bad'); emailEl.focus(); return;
    }
    const btn = mask.querySelector('#ct-save');
    btn.disabled = true; btn.textContent = '保存中…';
    try {
      if (isEdit) await ctx.api('/contacts/' + encodeURIComponent(contact.id), { method: 'PUT', body: JSON.stringify(payload) });
      else await ctx.api('/contacts', { method: 'POST', body: JSON.stringify(payload) });
      close();
      ctx.toast(isEdit ? '联系人已更新' : '联系人已添加');
      await onSaved();
    } catch (e) {
      btn.disabled = false; btn.textContent = isEdit ? '保存修改' : '保存联系人';
      ctx.toast(e.message || '保存失败', 'bad');
    }
  });
}

export async function renderContacts(root, ctx) {
  root.innerHTML = `
    <div class="collab-page">
      <section class="page-head">
        <div><h2>通讯录</h2><p class="sub">与 CardDAV 共享同一份地址簿</p></div>
        <div class="head-ops">
          <div class="collab-search">${ICONS.search}
            <input id="ct-q" type="search" placeholder="搜索姓名、邮箱、电话或公司" spellcheck="false">
          </div>
          <button class="btn primary" id="ct-new">${ICONS.plus}<span>新建联系人</span></button>
        </div>
      </section>
      <div id="ct-list"><div class="sk-card"></div></div>
    </div>`;

  let query = '';
  let items = [];

  async function load() {
    const box = root.querySelector('#ct-list');
    if (!box) return;
    try {
      const p = new URLSearchParams();
      if (query) p.set('q', query);
      const data = await ctx.api('/contacts' + (p.toString() ? '?' + p.toString() : ''));
      items = data.items || [];
    } catch (e) {
      box.innerHTML = `<div class="empty"><div class="empty-title">通讯录读取失败</div><div class="empty-hint">${esc(e.message)}</div></div>`;
      return;
    }
    renderList();
  }

  function renderList() {
    const box = root.querySelector('#ct-list');
    if (!box) return;
    if (!items.length) {
      box.innerHTML = query
        ? `<div class="empty"><div class="empty-title">没有匹配的联系人</div><div class="empty-hint">换个关键词试试</div></div>`
        : `<div class="empty"><div class="empty-mark">${ICONS.users}</div><div class="empty-title">通讯录还是空的</div>
           <div class="empty-hint">添加联系人后，可在写信时快速选用，也会同步到 CardDAV 客户端</div></div>`;
      return;
    }
    const rows = items.map((c) => `
      <tr>
        <td><div class="ct-who"><span class="ct-av">${esc(initialOf(c.name || c.email))}</span>
          <div><b>${esc(c.name || c.email)}</b>${c.org ? `<small>${esc(c.org)}</small>` : ''}</div></div></td>
        <td>${c.email ? `<a class="ct-mail" href="mailto:${esc(c.email)}">${esc(c.email)}</a>` : '<span class="muted">—</span>'}</td>
        <td>${c.phone ? esc(c.phone) : '<span class="muted">—</span>'}</td>
        <td class="wrap">${c.note ? esc(c.note) : '<span class="muted">—</span>'}</td>
        <td class="ops">
          ${c.email ? `<button class="btn tiny" data-act="write" data-email="${esc(c.email)}" title="给该联系人写信">${ICONS.send}<span>写信</span></button>` : ''}
          <button class="btn tiny" data-act="edit" data-id="${esc(c.id)}" title="编辑">${ICONS.edit}</button>
          <button class="btn tiny danger" data-act="del" data-id="${esc(c.id)}" title="删除">${ICONS.trash}</button>
        </td>
      </tr>`).join('');
    box.innerHTML = `<div class="table-wrap"><table class="grid ct-table">
      <thead><tr><th>联系人</th><th>邮箱</th><th>电话</th><th>备注</th><th>操作</th></tr></thead>
      <tbody>${rows}</tbody></table></div>`;
    box.querySelectorAll('button[data-act]').forEach((btn) => {
      btn.addEventListener('click', async () => {
        const act = btn.dataset.act;
        if (act === 'edit') {
          const c = items.find((x) => x.id === btn.dataset.id);
          if (c) openModal(root, ctx, c, load);
        } else if (act === 'del') {
          const c = items.find((x) => x.id === btn.dataset.id);
          if (!confirm(`确定删除联系人「${c?.name || c?.email || ''}」？`)) return;
          btn.disabled = true;
          try {
            await ctx.api('/contacts/' + encodeURIComponent(btn.dataset.id), { method: 'DELETE' });
            ctx.toast('联系人已删除');
            await load();
          } catch (e) { btn.disabled = false; ctx.toast(e.message || '删除失败', 'bad'); }
        } else if (act === 'write') {
          sessionStorage.setItem('im_compose_preset', JSON.stringify({ to: btn.dataset.email }));
          if (location.hash === '#/mail') window.dispatchEvent(new HashChangeEvent('hashchange'));
          else location.hash = '#/mail';
        }
      });
    });
  }

  let timer = 0;
  const input = root.querySelector('#ct-q');
  input.addEventListener('input', () => {
    clearTimeout(timer);
    timer = setTimeout(() => { query = input.value.trim(); load(); }, 280);
  });
  root.querySelector('#ct-new').addEventListener('click', () => openModal(root, ctx, null, load));
  await load();
}
