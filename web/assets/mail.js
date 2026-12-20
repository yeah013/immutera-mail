// Webmail 三栏视图：文件夹、邮件列表、阅读面板，以及写信抽屉。
// 只调用网关 /api/v1/mail/*；凭据保存在网关会话里，前端不接触引擎口令。

const esc = (s) => String(s ?? '').replace(/[&<>"']/g, c => ({
  '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
}[c]));

const ICON = {
  inbox: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M22 12h-6l-2 3h-4l-2-3H2"/><path d="M5.5 5.1 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.5-6.9A2 2 0 0 0 16.7 4H7.3a2 2 0 0 0-1.8 1.1Z"/></svg>',
  folder: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M4 20h16a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.7-.9L9.2 3.9A2 2 0 0 0 7.5 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/></svg>',
  edit: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z"/></svg>',
  search: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/></svg>',
  refresh: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M21 12a9 9 0 1 1-3-6.7"/><path d="M21 3v6h-6"/></svg>',
  star: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linejoin="round"><path d="m12 3 2.7 5.6 6.1.9-4.4 4.3 1 6.1L12 17l-5.4 2.9 1-6.1L3.2 9.5l6.1-.9Z"/></svg>',
  starOn: '<svg viewBox="0 0 24 24" fill="currentColor" stroke="currentColor" stroke-width="1.2" stroke-linejoin="round"><path d="m12 3 2.7 5.6 6.1.9-4.4 4.3 1 6.1L12 17l-5.4 2.9 1-6.1L3.2 9.5l6.1-.9Z"/></svg>',
  trash: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round"><path d="M3 6h18M8 6V4h8v2M19 6l-1 14H6L5 6"/></svg>',
  reply: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M9 17 4 12l5-5"/><path d="M20 18v-2a4 4 0 0 0-4-4H4"/></svg>',
  forward: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="m15 17 5-5-5-5"/><path d="M4 18v-2a4 4 0 0 1 4-4h12"/></svg>',
  mailOpen: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M21.2 8.4c.5.4.8 1 .8 1.6v9a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2v-9c0-.6.3-1.2.8-1.6l8-6a2 2 0 0 1 2.4 0Z"/><path d="m22 10-8.97 5.7a1.94 1.94 0 0 1-2.06 0L2 10"/></svg>',
  paperclip: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="m21.4 11.05-9.19 9.2a6 6 0 0 1-8.49-8.49l9.2-9.19a4 4 0 0 1 5.65 5.66l-9.2 9.19a2 2 0 0 1-2.83-2.83l8.49-8.48"/></svg>',
  close: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M18 6 6 18M6 6l12 12"/></svg>',
};

/* ---------------- 状态 ---------------- */
const state = {
  mailbox: sessionStorage.getItem('im_mailbox') || 'inbox',
  query: '',
  mailboxes: [],
  messages: [],
  total: 0,
  selected: null,
  detail: null,
  loading: false,
  picking: false,
  picked: new Set(),
  collapsed: sessionStorage.getItem('im_threads') === '1',
  threadItems: [],
  shared: sessionStorage.getItem('im_shared_mb') || '',
  sharedRole: '',
  sharedList: [],
  actor: '',
};

const ROLE_LABEL = {
  inbox: '收件箱', drafts: '草稿箱', sent: '已发送', archive: '归档',
  junk: '垃圾邮件', trash: '已删除',
};

const SHARED_ROLE_LABEL = { readonly: '只读', reply: '可回复', send: '可代发' };
const SHARED_ROLE_HINT = {
  readonly: '只读权限：可以查看邮件与下载附件，不能修改或发信。',
  reply: '可回复权限：可以查看并回复/转发已有邮件，不能新建邮件。',
  send: '可代发权限：可以新建、回复与整理邮件；发信时 From 为共享邮箱，Sender 显示实际操作人。',
};

function sharedCurrent() {
  return state.shared ? (state.sharedList.find((x) => x.address === state.shared) || null) : null;
}

// canWrite：能否修改邮件状态（星标/已读/删除、批量操作）与整理共享邮箱。
function canWrite() {
  return !state.shared || state.sharedRole === 'send';
}

// canCompose：能否打开写信/回复抽屉（只读角色完全禁止）。
function canCompose() {
  return !state.shared || state.sharedRole === 'reply' || state.sharedRole === 'send';
}

function mailUrl(path) {
  if (!state.shared) return path;
  return path + (path.includes('?') ? '&' : '?') + 'mb=' + encodeURIComponent(state.shared);
}

function mailApi(ctx, path, opts = {}) {
  return ctx.api(mailUrl(path), opts);
}

function pad(n) { return String(n).padStart(2, '0'); }

function fmtListTime(iso) {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  const now = new Date();
  const sameDay = d.toDateString() === now.toDateString();
  return sameDay ? `${pad(d.getHours())}:${pad(d.getMinutes())}`
    : `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

function fmtFullTime(iso) {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '—';
  const week = ['日', '一', '二', '三', '四', '五', '六'][d.getDay()];
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())} 周${week}`;
}

function fmtSize(n) {
  if (!n) return '';
  if (n < 1024) return `${n} B`;
  if (n < 1048576) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1048576).toFixed(1)} MB`;
}

function fromLabel(m) {
  const f = (m.from || [])[0];
  if (!f) return '（无发件人）';
  return f.name || f.email || '（无发件人）';
}

function initialOf(s) {
  const t = (s || '?').trim();
  return t ? t.slice(0, 1).toUpperCase() : '?';
}

// 头像底色由地址首字母散列到固定色板，同一发件人颜色稳定。
const AVATAR_TONES = ['#0f5257', '#8a5a2b', '#3b5f8a', '#6b4e8a', '#2f6b3f', '#8a3b3b'];
function toneOf(s) {
  let h = 0;
  for (const ch of String(s || '')) h = (h * 31 + ch.codePointAt(0)) >>> 0;
  return AVATAR_TONES[h % AVATAR_TONES.length];
}

/* ---------------- 正文清洗 ---------------- */
const ALLOWED_TAGS = new Set([
  'P', 'BR', 'DIV', 'SPAN', 'B', 'STRONG', 'I', 'EM', 'U', 'S', 'UL', 'OL', 'LI',
  'BLOCKQUOTE', 'A', 'H1', 'H2', 'H3', 'H4', 'PRE', 'CODE', 'HR',
  'TABLE', 'THEAD', 'TBODY', 'TR', 'TD', 'TH',
]);

// sanitizeHTML 用白名单把邮件 HTML 收敛为无脚本、无外链资源的片段。
// 只保留纯排版标签与 http/https/mailto 链接；样式、图片、事件一律丢弃。
function sanitizeHTML(html) {
  const doc = new DOMParser().parseFromString(html, 'text/html');
  const walk = (node) => {
    for (const child of Array.from(node.childNodes)) {
      if (child.nodeType === Node.COMMENT_NODE) { child.remove(); continue; }
      if (child.nodeType !== Node.ELEMENT_NODE) continue;
      walk(child);
      if (!ALLOWED_TAGS.has(child.tagName)) {
        // 未知标签去掉外壳，保留其中的文本
        const frag = document.createDocumentFragment();
        while (child.firstChild) frag.appendChild(child.firstChild);
        child.replaceWith(frag);
        continue;
      }
      for (const attr of Array.from(child.attributes)) {
        if (child.tagName === 'A' && attr.name === 'href') {
          const v = attr.value.trim();
          if (!/^(https?:|mailto:)/i.test(v)) child.removeAttribute('href');
        } else {
          child.removeAttribute(attr.name);
        }
      }
      if (child.tagName === 'A') {
        child.setAttribute('target', '_blank');
        child.setAttribute('rel', 'noopener noreferrer');
      }
    }
  };
  walk(doc.body);
  return doc.body.innerHTML;
}

/* ---------------- 入口 ---------------- */
export async function renderMail(root, ctx) {
  root.innerHTML = `
    <div class="mail-app">
      <aside class="mb-pane">
        <div class="mb-switch-wrap">
          <label class="mb-switch-label" for="mb-switch">当前邮箱</label>
          <select id="mb-switch" class="mb-switch" aria-label="切换邮箱"></select>
          <div id="mb-shared-note" class="mb-shared-note" hidden></div>
        </div>
        <button class="btn primary block" id="m-compose">${ICON.edit}<span>写信</span></button>
        <div class="mb-list" id="mb-list"></div>
        <div class="mb-foot">邮件由网关会话代为收发</div>
      </aside>
      <section class="ml-pane">
        <div class="ml-head">
          <div class="ml-search">${ICON.search}
            <input id="m-search" type="search" placeholder="搜索发件人、主题或正文" value="${esc(state.query)}" spellcheck="false">
          </div>
          <button class="btn tiny${state.collapsed ? ' on' : ''}" id="m-thread" title="按会话聚合邮件">会话</button>
          <button class="btn tiny" id="m-pick" title="批量选择">选择</button>
          <button class="btn tiny" id="m-refresh" title="刷新">${ICON.refresh}</button>
        </div>
        <div class="ml-batch" id="ml-batch" hidden></div>
        <div class="ml-scroll" id="ml-list"></div>
        <div class="ml-foot" id="ml-count"></div>
      </section>
      <section class="mr-pane" id="mr-pane"></section>
    </div>`;

  root.querySelector('#m-compose').addEventListener('click', () => {
    if (!canCompose()) { ctx.toast(state.sharedRole === 'reply' ? '当前为可回复权限，请在邮件工具栏中回复或转发' : '当前共享邮箱为只读权限，不能写信', 'warn'); return; }
    openCompose(root, ctx, {});
  });
  root.querySelector('#m-refresh').addEventListener('click', () => refresh(root, ctx));
  root.querySelector('#m-pick').addEventListener('click', () => {
    setPicking(root, ctx, !state.picking);
  });
  root.querySelector('#m-thread').addEventListener('click', (e) => {
    state.collapsed = !state.collapsed;
    sessionStorage.setItem('im_threads', state.collapsed ? '1' : '0');
    e.currentTarget.classList.toggle('on', state.collapsed);
    state.selected = null; state.detail = null; state.threadItems = [];
    renderReaderPlaceholder(root);
    loadList(root, ctx);
  });

  const search = root.querySelector('#m-search');
  let timer = 0;
  search.addEventListener('input', () => {
    clearTimeout(timer);
    timer = setTimeout(() => {
      state.query = search.value.trim();
      loadList(root, ctx);
    }, 320);
  });
  search.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') {
      clearTimeout(timer);
      state.query = search.value.trim();
      loadList(root, ctx);
    }
    if (e.key === 'Escape') { search.value = ''; state.query = ''; loadList(root, ctx); }
  });

  renderReaderPlaceholder(root);
  root.querySelector('#mb-list').innerHTML = `<div class="mb-skeleton"></div><div class="mb-skeleton"></div><div class="mb-skeleton"></div>`;
  await loadSharedMailboxes(root, ctx);
  await Promise.all([loadFolders(root, ctx), loadList(root, ctx)]);
  const rawPreset = sessionStorage.getItem('im_compose_preset');
  if (rawPreset) {
    sessionStorage.removeItem('im_compose_preset');
    try { openCompose(root, ctx, JSON.parse(rawPreset)); } catch { /* 忽略损坏的预填数据 */ }
  }
}

/* ---------------- 共享邮箱切换 ---------------- */
async function loadSharedMailboxes(root, ctx) {
  let data = { actor: '', items: [] };
  try {
    data = await ctx.api('/shared-mailboxes/mine');
  } catch { /* 共享邮箱列表读取失败不阻断个人邮箱使用 */ }
  state.actor = data.actor || '';
  state.sharedList = data.items || [];
  if (state.shared && !state.sharedList.some((x) => x.address === state.shared)) {
    state.shared = '';
    sessionStorage.removeItem('im_shared_mb');
  }
  const cur = sharedCurrent();
  state.sharedRole = cur ? cur.role : 'owner';
  renderSwitcher(root, ctx);
  applySharedChrome(root, ctx);
}

function renderSwitcher(root, ctx) {
  const sel = root.querySelector('#mb-switch');
  if (!sel) return;
  const ownLabel = `${state.actor || '我的邮箱'} · 我的邮箱`;
  sel.innerHTML = `<option value="">${esc(ownLabel)}</option>` + state.sharedList.map((m) =>
    `<option value="${esc(m.address)}" ${m.address === state.shared ? 'selected' : ''}>${esc(m.address)}${m.display_name ? ' · ' + esc(m.display_name) : ''}（${SHARED_ROLE_LABEL[m.role] || esc(m.role)}）</option>`).join('');
  sel.onchange = () => switchMailbox(root, ctx, sel.value);
}

function switchMailbox(root, ctx, addr) {
  if (addr === state.shared) return;
  closeCompose();
  state.shared = addr;
  if (addr) sessionStorage.setItem('im_shared_mb', addr);
  else sessionStorage.removeItem('im_shared_mb');
  const cur = sharedCurrent();
  state.sharedRole = cur ? cur.role : 'owner';
  state.mailbox = 'inbox';
  sessionStorage.setItem('im_mailbox', 'inbox');
  state.query = '';
  state.messages = [];
  state.total = 0;
  state.selected = null;
  state.detail = null;
  state.threadItems = [];
  state.picking = false;
  state.picked.clear();
  const search = root.querySelector('#m-search');
  if (search) search.value = '';
  applySharedChrome(root, ctx);
  renderReaderPlaceholder(root);
  root.querySelector('#ml-list').innerHTML = `<div class="ml-skeleton"></div><div class="ml-skeleton"></div><div class="ml-skeleton"></div>`;
  loadFolders(root, ctx);
  loadList(root, ctx);
}

function applySharedChrome(root, ctx) {
  const note = root.querySelector('#mb-shared-note');
  const composeBtn = root.querySelector('#m-compose');
  const pickBtn = root.querySelector('#m-pick');
  const foot = root.querySelector('.mb-foot');
  const cur = sharedCurrent();
  if (!state.shared) {
    if (note) { note.hidden = true; note.innerHTML = ''; }
    if (composeBtn) composeBtn.hidden = false;
    if (pickBtn) pickBtn.hidden = false;
    if (foot) foot.textContent = '邮件由网关会话代为收发';
    return;
  }
  const role = state.sharedRole;
  if (composeBtn) composeBtn.hidden = !canCompose();
  if (pickBtn) pickBtn.hidden = !canWrite();
  if (foot) foot.textContent = `共享邮箱 · 操作人：${state.actor || '当前用户'}`;
  if (!note) return;
  note.hidden = false;
  note.innerHTML = `
    <div class="mb-shared-title">
      <b>${esc(cur?.display_name || state.shared)}</b>
      <span class="role-tag role-${esc(role)}">${SHARED_ROLE_LABEL[role] || ''}</span>
    </div>
    <div class="mb-shared-desc">${esc(SHARED_ROLE_HINT[role] || '')}</div>
    <button class="btn tiny" id="mb-audit-btn" type="button">查看发送记录</button>`;
  note.querySelector('#mb-audit-btn')?.addEventListener('click', () => sharedAuditModal(root, ctx, state.shared));
}

function sharedAuditModal(root, ctx, address) {
  const old = document.querySelector('.sm-audit-mask');
  if (old) old.remove();
  const mask = document.createElement('div');
  mask.className = 'sm-audit-mask';
  mask.innerHTML = `<div class="sm-audit-dialog" role="dialog" aria-label="共享邮箱发送记录">
    <div class="sm-audit-head">
      <h3>发送记录 · ${esc(address)}</h3>
      <button class="compose-x" id="sm-audit-x" aria-label="关闭">${ICON.close}</button>
    </div>
    <div class="sm-audit-body" id="sm-audit-list"><div class="ml-skeleton"></div><div class="ml-skeleton"></div></div>
  </div>`;
  document.body.appendChild(mask);
  const close = () => mask.remove();
  mask.addEventListener('mousedown', (e) => { if (e.target === mask) close(); });
  mask.querySelector('#sm-audit-x').addEventListener('click', close);
  ctx.api(`/shared-mailboxes/${encodeURIComponent(address)}/audit`).then((data) => {
    const body = mask.querySelector('#sm-audit-list');
    if (!body) return;
    if (!data.items?.length) {
      body.innerHTML = `<div class="ml-empty"><b>暂无发送记录</b><span>成员以该共享邮箱发出邮件后会显示在这里</span></div>`;
      return;
    }
    body.innerHTML = data.items.map((e) => `
      <div class="sm-audit-item">
        <div class="sm-audit-row"><b>${esc(e.actor)}</b><time>${esc(fmtFullTime(e.at))}</time></div>
        <div class="sm-audit-detail">${esc(e.detail || '')}</div>
      </div>`).join('');
  }).catch((e) => {
    const body = mask.querySelector('#sm-audit-list');
    if (body) body.innerHTML = `<div class="ml-empty"><b>读取发送记录失败</b><span>${esc(e.message)}</span></div>`;
  });
}

async function refresh(root, ctx) {
  await Promise.all([loadFolders(root, ctx), loadList(root, ctx)]);
  if (state.selected) await openMessage(root, ctx, state.selected, { quiet: true });
}

/* ---------------- 文件夹 ---------------- */
async function loadFolders(root, ctx) {
  let data;
  try {
    data = await mailApi(ctx, '/mail/mailboxes');
  } catch (e) {
    root.querySelector('#mb-list').innerHTML =
      `<div class="mb-err">邮箱列表读取失败<br><em>${esc(e.message)}</em></div>`;
    return;
  }
  state.mailboxes = data.items || [];
  // 若当前文件夹已不存在（如首次进入），回退到收件箱
  if (!state.mailboxes.some((b) => (b.role && b.role === state.mailbox) || b.id === state.mailbox) &&
      state.mailbox !== 'all') {
    state.mailbox = 'inbox';
  }
  renderFolders(root, ctx);
}

function renderFolders(root, ctx) {
  const box = root.querySelector('#mb-list');
  if (!box) return;
  box.innerHTML = state.mailboxes.map((b) => {
    const key = b.role || b.id;
    const label = b.role ? (ROLE_LABEL[b.role] || b.name) : b.name;
    const icon = b.role && b.role !== 'inbox' && b.role !== 'sent' && b.role !== 'drafts' && b.role !== 'trash' && b.role !== 'junk'
      ? ICON.folder : ICON.inbox;
    const active = key === state.mailbox ? ' active' : '';
    const unread = b.unread > 0 ? `<span class="mb-badge">${b.unread > 99 ? '99+' : b.unread}</span>` : '';
    return `<button class="mb-item${active}" data-box="${esc(key)}" data-id="${esc(b.id)}">
      ${icon}<span class="mb-name">${esc(label)}</span>${unread}</button>`;
  }).join('');
  box.querySelectorAll('.mb-item').forEach((el) => {
    el.addEventListener('click', () => {
      const key = el.dataset.box;
      if (key === state.mailbox) return;
      state.mailbox = key;
      sessionStorage.setItem('im_mailbox', key);
      state.selected = null; state.detail = null;
      renderFolders(root, ctx);
      renderReaderPlaceholder(root);
      loadList(root, ctx);
    });
  });
}

/* ---------------- 列表 ---------------- */
async function loadList(root, ctx) {
  const listEl = root.querySelector('#ml-list');
  const countEl = root.querySelector('#ml-count');
  if (!listEl) return;
  listEl.innerHTML = `<div class="ml-skeleton"></div><div class="ml-skeleton"></div><div class="ml-skeleton"></div><div class="ml-skeleton"></div><div class="ml-skeleton"></div>`;
  state.loading = true;
  state.picking = false;
  state.picked.clear();
  let data;
  try {
    const p = new URLSearchParams({ mailbox: state.mailbox, limit: '50' });
    if (state.query) p.set('q', state.query);
    if (state.collapsed) p.set('collapse', '1');
    data = await mailApi(ctx, '/mail/messages?' + p.toString());
  } catch (e) {
    state.loading = false;
    if (e.code === 'SESSION_STALE' || e.status === 401) {
      listEl.innerHTML = `<div class="ml-empty"><b>会话已失效</b><span>${esc(e.message)}</span></div>`;
    } else {
      listEl.innerHTML = `<div class="ml-empty"><b>邮件列表读取失败</b><span>${esc(e.message)}</span></div>`;
    }
    if (countEl) countEl.textContent = '';
    syncPickUI(root, ctx);
    return;
  }
  state.loading = false;
  state.messages = data.items || [];
  state.total = data.total || 0;
  syncPickUI(root, ctx);
  renderList(root, ctx);
}

// renderList 只根据内存中的 state.messages 渲染列表、空态、批量栏与"加载更多"，不发起请求。
function renderList(root, ctx) {
  const listEl = root.querySelector('#ml-list');
  const countEl = root.querySelector('#ml-count');
  if (!listEl) return;
  if (!state.messages.length) {
    listEl.innerHTML = state.query
      ? `<div class="ml-empty"><b>没有匹配的邮件</b><span>试试更短的关键词，或清空搜索</span></div>`
      : `<div class="ml-empty"><b>这里还没有邮件</b><span>收到的新邮件会出现在这里</span></div>`;
  } else {
    const rows = state.messages.map((m) => {
      const unread = m.unread ? ' unread' : '';
      const sel = m.id === state.selected ? ' selected' : '';
      const picked = state.picking && state.picked.has(m.id) ? ' picked' : '';
      const who = fromLabel(m);
      const subject = m.subject || '（无主题）';
      const thread = m.thread_count > 1
        ? `<span class="ml-thread" title="会话内共 ${m.thread_count} 封邮件">${m.thread_count}</span>` : '';
      const att = m.has_attachment ? `<span class="ml-att">${ICON.paperclip}</span>` : '';
      const star = m.flagged ? `<span class="ml-star on">${ICON.starOn}</span>` : '';
      const proxy = (m.sender || []).length
        ? `<span class="ml-proxy" title="代发人：${esc(m.sender[0].email || '')}">代发</span>` : '';
      const chk = state.picking
        ? `<input type="checkbox" class="ml-chk" ${state.picked.has(m.id) ? 'checked' : ''} aria-label="选择该邮件">`
        : '';
      return `<div class="ml-item${unread}${sel}${picked}" role="button" tabindex="0" data-id="${esc(m.id)}">
        ${chk}
        <span class="ml-av" style="background:${toneOf(who)}">${esc(initialOf(who))}</span>
        <span class="ml-main">
          <span class="ml-row1"><b class="ml-from">${esc(who)}</b>${proxy}${thread}<time>${esc(fmtListTime(m.received_at))}</time></span>
          <span class="ml-subj">${esc(subject)}</span>
          <span class="ml-prev">${esc(m.preview || '')}</span>
        </span>
        <span class="ml-marks">${star}${att}${m.unread ? '<i class="ml-dot"></i>' : ''}</span>
      </div>`;
    }).join('');
    const more = state.messages.length < state.total
      ? `<div class="ml-more-wrap"><button class="btn tiny" id="ml-more">加载更多（还剩 ${state.total - state.messages.length} 封）</button></div>`
      : '';
    listEl.innerHTML = rows + more;
    listEl.querySelectorAll('.ml-item').forEach((el) => {
      const id = el.dataset.id;
      const activate = () => { if (state.picking) togglePick(root, ctx, id); else openMessage(root, ctx, id); };
      el.addEventListener('click', (e) => {
        if (state.picking && e.target.classList.contains('ml-chk')) return; // 交给 change 事件
        activate();
      });
      el.addEventListener('keydown', (e) => {
        if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); activate(); }
      });
    });
    listEl.querySelectorAll('.ml-chk').forEach((box) => {
      box.addEventListener('click', (e) => e.stopPropagation());
      box.addEventListener('change', () => togglePick(root, ctx, box.closest('.ml-item').dataset.id));
    });
    const moreBtn = listEl.querySelector('#ml-more');
    if (moreBtn) moreBtn.addEventListener('click', () => loadMore(root, ctx));
  }
  if (countEl) {
    const unit = state.collapsed ? '个会话' : '封';
    countEl.textContent = state.query
      ? `匹配 ${state.total} ${unit}${state.messages.length < state.total ? `，已显示前 ${state.messages.length} ${unit}` : ''}`
      : `共 ${state.total} ${unit}${state.messages.length < state.total ? `，已显示前 ${state.messages.length} ${unit}` : ''}`;
  }
  syncPickUI(root, ctx);
}

// loadMore 按 position 续取下一页并追加到当前列表，不重排已显示的邮件。
async function loadMore(root, ctx) {
  const btn = root.querySelector('#ml-more');
  if (btn) { btn.disabled = true; btn.textContent = '加载中…'; }
  const p = new URLSearchParams({ mailbox: state.mailbox, limit: '50', position: String(state.messages.length) });
  if (state.query) p.set('q', state.query);
  if (state.collapsed) p.set('collapse', '1');
  let data;
  try {
    data = await mailApi(ctx, '/mail/messages?' + p.toString());
  } catch (e) {
    ctx.toast(e.message, 'err');
    renderList(root, ctx);
    return;
  }
  const seen = new Set(state.messages.map((m) => m.id));
  for (const m of data.items || []) {
    if (!seen.has(m.id)) { seen.add(m.id); state.messages.push(m); }
  }
  state.total = data.total || state.total;
  renderList(root, ctx);
}

/* ---------------- 批量操作 ---------------- */
function syncPickUI(root, ctx) {
  const btn = root.querySelector('#m-pick');
  if (btn) {
    btn.textContent = state.picking ? '完成' : '选择';
    btn.classList.toggle('on', state.picking);
  }
  const bar = root.querySelector('#ml-batch');
  if (!bar) return;
  if (!state.picking) { bar.hidden = true; bar.innerHTML = ''; return; }
  bar.hidden = false;
  const n = state.picked.size;
  const allChecked = state.messages.length > 0 && state.messages.every((m) => state.picked.has(m.id));
  bar.innerHTML = `
    <label class="ml-batch-all"><input type="checkbox" id="ml-all" ${allChecked ? 'checked' : ''}>全选</label>
    <span class="ml-batch-n">已选 ${n} 封</span>
    <button class="btn tiny" data-act="mark_read" ${n ? '' : 'disabled'}>标为已读</button>
    <button class="btn tiny" data-act="trash" ${n ? '' : 'disabled'}>删除</button>`;
  bar.querySelector('#ml-all').addEventListener('change', (e) => {
    if (e.target.checked) state.messages.forEach((m) => state.picked.add(m.id));
    else state.picked.clear();
    renderList(root, ctx);
  });
  bar.querySelectorAll('button[data-act]').forEach((b) => {
    b.addEventListener('click', () => runBatch(root, ctx, b.dataset.act));
  });
}

function setPicking(root, ctx, on) {
  state.picking = on;
  state.picked.clear();
  renderList(root, ctx);
}

function togglePick(root, ctx, id) {
  if (state.picked.has(id)) state.picked.delete(id);
  else state.picked.add(id);
  renderList(root, ctx);
}

async function runBatch(root, ctx, action) {
  const ids = [...state.picked];
  if (!ids.length) return;
  if (action === 'trash' && !window.confirm(`确定删除选中的 ${ids.length} 封邮件？`)) return;
  try {
    const r = await mailApi(ctx, '/mail/batch', { method: 'POST', body: JSON.stringify({ ids, action }) });
    ctx.toast(action === 'trash' ? `已删除 ${r.count} 封邮件` : `已将 ${r.count} 封邮件标为已读`);
    if (action === 'trash' && state.selected && ids.includes(state.selected)) {
      state.selected = null; state.detail = null;
      renderReaderPlaceholder(root);
    }
    await Promise.all([loadFolders(root, ctx), loadList(root, ctx)]);
  } catch (e) {
    ctx.toast(e.message, 'err');
  }
}

/* ---------------- 阅读 ---------------- */
function renderReaderPlaceholder(root) {
  const pane = root.querySelector('#mr-pane');
  if (!pane) return;
  pane.innerHTML = `
    <div class="mr-empty">
      <div class="mr-empty-icon">${ICON.mailOpen}</div>
      <b>选择一封邮件阅读</b>
      <span>左侧点选邮件，正文会显示在这里</span>
    </div>`;
}

function renderReaderLoading(root) {
  const pane = root.querySelector('#mr-pane');
  if (!pane) return;
  pane.innerHTML = `<div class="mr-body"><div class="mr-sk title"></div><div class="mr-sk line"></div>
    <div class="mr-sk line short"></div><div class="mr-sk block"></div></div>`;
}

function markSelected(root, id) {
  root.querySelectorAll('.ml-item').forEach((el) => {
    el.classList.toggle('selected', el.dataset.id === id);
  });
}

async function openMessage(root, ctx, id, { quiet = false } = {}) {
  state.selected = id;
  markSelected(root, id);
  if (!quiet) renderReaderLoading(root);
  let d;
  try {
    d = await mailApi(ctx, '/mail/messages/' + encodeURIComponent(id));
  } catch (e) {
    root.querySelector('#mr-pane').innerHTML =
      `<div class="mr-empty"><b>邮件读取失败</b><span>${esc(e.message)}</span></div>`;
    return;
  }
  if (state.selected !== id) return; // 用户已切换
  let thread = [];
  if (d.thread_id) {
    try {
      const t = await mailApi(ctx, '/mail/threads/' + encodeURIComponent(d.thread_id));
      thread = t.items || [];
    } catch { /* 会话信息读取失败不阻断阅读 */ }
  }
  if (state.selected !== id) return;
  state.detail = d;
  state.threadItems = thread;
  renderReader(root, ctx, d, thread);

  // 打开未读邮件即标记已读，并同步列表与文件夹角标；共享邮箱只读/可回复角色不修改邮件状态
  if (d.unread && canWrite()) {
    d.unread = false;
    const m = state.messages.find((x) => x.id === id);
    if (m) m.unread = false;
    const itemEl = root.querySelector(`.ml-item[data-id="${CSS.escape(id)}"]`);
    if (itemEl) {
      itemEl.classList.remove('unread');
      const dot = itemEl.querySelector('.ml-dot');
      if (dot) dot.remove();
    }
    try {
      await mailApi(ctx, '/mail/messages/' + encodeURIComponent(id), {
        method: 'PATCH', body: JSON.stringify({ seen: true }),
      });
      loadFolders(root, ctx);
    } catch { /* 标记失败不打断阅读 */ }
  }
}

function addressLine(list) {
  return (list || []).map((a) => (a.name ? `${a.name} <${a.email}>` : a.email)).join('，');
}

function renderReader(root, ctx, d, thread = []) {
  const pane = root.querySelector('#mr-pane');
  if (!pane) return;
  const from = (d.from || [])[0] || { email: '', name: '' };
  const who = from.name || from.email;
  let threadHtml = '';
  if (thread.length > 1) {
    const chips = thread.map((t) => {
      const f = (t.from || [])[0] || {};
      const nm = f.name || f.email || '（无发件人）';
      const active = t.id === d.id ? ' active' : '';
      const unread = t.unread ? ' unread' : '';
      return `<button class="mr-thread-item${active}${unread}" data-id="${esc(t.id)}">
        <b>${esc(nm)}</b><time>${esc(fmtListTime(t.received_at))}</time>
        <span>${esc(t.subject || '（无主题）')}</span></button>`;
    }).join('');
    threadHtml = `<div class="mr-thread">
      <div class="mr-thread-label">会话 · ${thread.length} 封</div>
      <div class="mr-thread-list">${chips}</div>
    </div>`;
  }
  const atts = (d.attachments || []).length
    ? `<div class="mr-atts">${d.attachments.map((a) => {
        const nm = esc(a.name || '附件');
        const sz = `<em>${esc(fmtSize(a.size))}</em>`;
        if (!a.blob_id) return `<span class="mr-att">${ICON.paperclip}<span>${nm}</span>${sz}</span>`;
        let href = `/api/v1/mail/attachments/${encodeURIComponent(a.blob_id)}?name=${encodeURIComponent(a.name || '附件')}&type=${encodeURIComponent(a.type || '')}`;
        if (state.shared) href += `&mb=${encodeURIComponent(state.shared)}`;
        return `<a class="mr-att" href="${href}" download="${nm}" title="下载附件">${ICON.paperclip}<span>${nm}</span>${sz}</a>`;
      }).join('')}</div>`
    : '';

  let bodyHtml;
  if (d.html_body && d.html_body.trim()) {
    const clean = sanitizeHTML(d.html_body);
    bodyHtml = clean.trim() ? `<div class="mr-html">${clean}</div>` : `<pre class="mr-text">${esc(d.text_body || '')}</pre>`;
  } else {
    bodyHtml = `<pre class="mr-text">${esc(d.text_body || '（邮件没有正文）')}</pre>`;
  }

  const canReply = canCompose();
  const canEdit = canWrite();
  const proxyAddr = (d.sender || [])[0];
  pane.innerHTML = `
    <div class="mr-toolbar">
      <div class="mr-actions">
        ${canReply ? `<button class="btn tiny" id="mr-reply">${ICON.reply}<span>回复</span></button>
        <button class="btn tiny" id="mr-forward">${ICON.forward}<span>转发</span></button>` : ''}
        ${d.draft && canEdit ? `<button class="btn tiny" id="mr-edit">${ICON.edit}<span>继续编辑</span></button>` : ''}
        ${!canReply ? '<span class="mr-readonly-tip">只读权限 · 不可回复</span>' : ''}
      </div>
      <div class="mr-actions">
        ${canEdit ? `<button class="btn tiny" id="mr-star" title="${d.flagged ? '取消星标' : '加星标'}">${d.flagged ? ICON.starOn : ICON.star}</button>
        <button class="btn tiny" id="mr-unread" title="标记为未读">${ICON.mailOpen}</button>
        <button class="btn tiny danger" id="mr-delete" title="删除">${ICON.trash}</button>` : ''}
      </div>
    </div>
    <div class="mr-scroll">
      ${threadHtml}
      <article class="mr-article">
        <h1 class="mr-subject">${esc(d.subject || '（无主题）')}</h1>
        <div class="mr-sender">
          <span class="ml-av big" style="background:${toneOf(who)}">${esc(initialOf(who))}</span>
          <div class="mr-meta">
            <div class="mr-from"><b>${esc(who)}</b><span>&lt;${esc(from.email || '')}&gt;</span></div>
            ${proxyAddr ? `<div class="mr-to mr-proxy-line">代发人：<b>${esc(proxyAddr.name || proxyAddr.email || '')}</b>${proxyAddr.email ? ` <span>&lt;${esc(proxyAddr.email)}&gt;</span>` : ''}</div>` : ''}
            <div class="mr-to">收件人：${esc(addressLine(d.to) || '—')}</div>
            ${(d.cc || []).length ? `<div class="mr-to">抄送：${esc(addressLine(d.cc))}</div>` : ''}
          </div>
          <time class="mr-time">${esc(fmtFullTime(d.received_at))}</time>
        </div>
        ${atts}
        <div class="mr-body">${bodyHtml}</div>
      </article>
    </div>`;

  pane.querySelectorAll('.mr-thread-item').forEach((btn) => {
    btn.addEventListener('click', () => {
      if (btn.dataset.id !== d.id) openMessage(root, ctx, btn.dataset.id);
    });
  });
  pane.querySelector('#mr-reply')?.addEventListener('click', () => openCompose(root, ctx, {
    to: from.email || '',
    subject: /^re:/i.test(d.subject || '') ? d.subject : `Re: ${d.subject || ''}`,
    quote: `\n\n—— 原邮件 ——\n发件人：${who} <${from.email || ''}>\n时间：${fmtFullTime(d.received_at)}\n\n${d.text_body || ''}`,
    replyTo: state.shared ? d.id : '',
  }));
  if (d.draft) {
    pane.querySelector('#mr-edit')?.addEventListener('click', () => openCompose(root, ctx, {
      draftId: d.id,
      to: (d.to || []).map((a) => a.email).join(', '),
      cc: (d.cc || []).map((a) => a.email).join(', '),
      subject: d.subject || '',
      text: d.text_body || '',
      attachments: d.attachments || [],
    }));
  }
  pane.querySelector('#mr-forward')?.addEventListener('click', () => openCompose(root, ctx, {
    subject: /^fwd?:/i.test(d.subject || '') ? d.subject : `Fwd: ${d.subject || ''}`,
    quote: `\n\n—— 转发的邮件 ——\n发件人：${who} <${from.email || ''}>\n收件人：${addressLine(d.to)}\n时间：${fmtFullTime(d.received_at)}\n主题：${d.subject || ''}\n\n${d.text_body || ''}`,
    replyTo: state.shared ? d.id : '',
  }));
  pane.querySelector('#mr-star')?.addEventListener('click', async () => {
    const flagged = !d.flagged;
    try {
      await mailApi(ctx, '/mail/messages/' + encodeURIComponent(d.id), {
        method: 'PATCH', body: JSON.stringify({ flagged }),
      });
      d.flagged = flagged;
      const m = state.messages.find((x) => x.id === d.id);
      if (m) m.flagged = flagged;
      const itemEl = root.querySelector(`.ml-item[data-id="${CSS.escape(d.id)}"] .ml-marks`);
      if (itemEl) {
        const star = itemEl.querySelector('.ml-star');
        if (flagged && !star) itemEl.insertAdjacentHTML('afterbegin', `<span class="ml-star on">${ICON.starOn}</span>`);
        if (!flagged && star) star.remove();
      }
      renderReader(root, ctx, d, state.threadItems || []);
      ctx.toast(flagged ? '已加星标' : '已取消星标');
    } catch (e) { ctx.toast(e.message, 'bad'); }
  });
  pane.querySelector('#mr-unread')?.addEventListener('click', async () => {
    try {
      await mailApi(ctx, '/mail/messages/' + encodeURIComponent(d.id), {
        method: 'PATCH', body: JSON.stringify({ seen: false }),
      });
      ctx.toast('已标记为未读');
      await loadFolders(root, ctx);
      await loadList(root, ctx);
      state.selected = null; state.detail = null;
      renderReaderPlaceholder(root);
    } catch (e) { ctx.toast(e.message, 'bad'); }
  });
  pane.querySelector('#mr-delete')?.addEventListener('click', async () => {
    try {
      await mailApi(ctx, '/mail/messages/' + encodeURIComponent(d.id), { method: 'DELETE' });
      ctx.toast('已移入已删除');
      await loadFolders(root, ctx);
      if (state.mailbox !== 'trash') await loadList(root, ctx);
      state.selected = null; state.detail = null;
      renderReaderPlaceholder(root);
    } catch (e) { ctx.toast(e.message, 'bad'); }
  });
}

/* ---------------- 写信 ---------------- */
const MAX_UPLOAD = 10 * 1024 * 1024;

// 当前打开的写信抽屉控制器；同一时刻只保留一个。
let composeCtl = null;

// uploadAttachment 以表单方式把单个文件上传到网关，由网关转存到引擎临时区并返回 blob 描述。
async function uploadAttachment(file) {
  const fd = new FormData();
  fd.append('file', file, file.name);
  let res;
  try {
    const upUrl = '/api/v1/mail/attachments' + (state.shared ? '?mb=' + encodeURIComponent(state.shared) : '');
    res = await fetch(upUrl, { method: 'POST', body: fd });
  } catch {
    throw new Error('网络异常，附件上传失败');
  }
  let body = {};
  try { body = await res.json(); } catch {}
  if (!res.ok) {
    const err = new Error(body.error || `附件上传失败 (${res.status})`);
    err.code = body.code;
    err.status = res.status;
    throw err;
  }
  return body;
}

function openCompose(root, ctx, preset = {}) {
  if (composeCtl) composeCtl.abort();
  else closeCompose();
  const composeShared = state.shared;
  const composeRole = state.sharedRole;
  const composeActor = state.actor;
  const replyTo = composeShared && preset.replyTo ? String(preset.replyTo) : '';

  const mask = document.createElement('div');
  mask.className = 'compose-mask';
  mask.id = 'compose-mask';
  mask.innerHTML = `
    <div class="compose" role="dialog" aria-label="写信">
      <div class="compose-head">
        <h3>${composeShared ? (replyTo ? '回复 · 代发' : '写信 · 代发') : '写信'}</h3>
        <button class="compose-x" id="c-close" aria-label="关闭">${ICON.close}</button>
      </div>
      ${composeShared ? `<div class="compose-proxy">
        将以共享邮箱 <b>${esc(composeShared)}</b> 名义发出，Sender 显示实际操作人 <b>${esc(composeActor || '当前用户')}</b>${composeRole === 'reply' ? '（当前权限仅支持回复/转发已有邮件）' : ''}
      </div>` : ''}
      <div class="compose-fields">
        <div class="cf"><label for="c-to">收件人</label>
          <input id="c-to" type="text" placeholder="name@example.com，多人用逗号分隔" value="${esc(preset.to || '')}" autocomplete="off">
        </div>
        <div class="cf"><label for="c-cc">抄送</label>
          <input id="c-cc" type="text" placeholder="选填" value="${esc(preset.cc || '')}" autocomplete="off">
        </div>
        <div class="cf"><label for="c-subj">主题</label>
          <input id="c-subj" type="text" placeholder="邮件主题" value="${esc(preset.subject || '')}" autocomplete="off">
        </div>
        <div class="cf"><label>附件</label>
          <div class="compose-atts" id="c-atts" hidden></div>
          <input type="file" id="c-file" multiple hidden>
        </div>
        <div class="cf grow"><label for="c-text">正文</label>
          <textarea id="c-text" spellcheck="false" placeholder="写点什么…">${esc(preset.text || preset.quote || '')}</textarea>
        </div>
      </div>
      <div class="compose-foot">
        <span class="compose-hint">Ctrl/⌘ + Enter 发送 <em id="c-status"></em></span>
        <div class="compose-btns">
          <button class="btn ghost" id="c-attach" type="button" title="添加附件（单个不超过 10 MB）">${ICON.paperclip}<span>附件</span></button>
          <button class="btn ghost" id="c-cancel" type="button">取消</button>
          <button class="btn primary" id="c-send" type="button">${ICON.reply}<span>发送</span></button>
        </div>
      </div>
    </div>`;
  document.body.appendChild(mask);
  document.body.classList.add('compose-open');

  const q = (sel) => mask.querySelector(sel);
  const toEl = q('#c-to'), ccEl = q('#c-cc'), subjEl = q('#c-subj'), textEl = q('#c-text');
  const sendBtn = q('#c-send'), fileEl = q('#c-file'), statusEl = q('#c-status');

  let draftId = preset.draftId || null;
  let atts = Array.isArray(preset.attachments)
    ? preset.attachments.map((a) => ({ blob_id: a.blob_id, name: a.name || '附件', type: a.type || '', size: a.size || 0 }))
    : [];
  let closed = false, sending = false, timer = 0;
  let chain = Promise.resolve(true);
  let uploading = 0;

  const split = (v) => v.split(/[,;，；\n]/).map((s) => s.trim()).filter(Boolean);
  const clock = (unix) => {
    const d = new Date(unix * 1000);
    return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
  };
  const setStatus = (t) => { statusEl.textContent = t || ''; };

  function payload() {
    return {
      to: split(toEl.value), cc: split(ccEl.value), bcc: [],
      subject: subjEl.value.trim(), text: textEl.value,
      attachments: atts.map((a) => ({ blob_id: a.blob_id, name: a.name, type: a.type, size: a.size || 0 })),
    };
  }
  function isEmpty(p) {
    return !p.to.length && !p.cc.length && !p.subject && !p.text.trim() && !p.attachments.length;
  }

  function renderAtts() {
    const box = q('#c-atts');
    if (!atts.length) { box.hidden = true; box.innerHTML = ''; return; }
    box.hidden = false;
    box.innerHTML = atts.map((a, i) => `
      <span class="c-att">${ICON.paperclip}<span>${esc(a.name)}</span><em>${esc(fmtSize(a.size))}</em>
        <button type="button" class="c-att-x" data-i="${i}" title="移除附件" aria-label="移除附件">${ICON.close}</button>
      </span>`).join('');
    box.querySelectorAll('.c-att-x').forEach((b) => {
      b.addEventListener('click', () => {
        atts.splice(Number(b.dataset.i), 1);
        renderAtts();
        markDirty();
      });
    });
  }

  // saveNow 把当前内容写入草稿：已有 draftId 则覆盖，否则新建并把返回标识记住。
  async function saveNow() {
    if (sending) return true;
    const p = payload();
    if (isEmpty(p)) return true;
    setStatus('保存中…');
    try {
      let r;
      if (draftId) {
        r = await mailApi(ctx, '/mail/drafts/' + encodeURIComponent(draftId), { method: 'PUT', body: JSON.stringify(p) });
      } else {
        r = await mailApi(ctx, '/mail/drafts', { method: 'POST', body: JSON.stringify(p) });
        draftId = r.id;
      }
      setStatus(`草稿已保存 ${clock(r.saved_at || Math.floor(Date.now() / 1000))}`);
      return true;
    } catch (e) {
      if (e.status === 404 || e.code === 'NOT_FOUND') draftId = null; // 草稿已被清理，下次保存重新创建
      setStatus('草稿保存失败');
      return false;
    }
  }

  // enqueueSave 把保存串成队列，避免并发请求交叉创建出多份草稿。
  function enqueueSave() {
    chain = chain.then(saveNow, saveNow);
    return chain;
  }

  function markDirty() {
    if (closed) return;
    setStatus('未保存');
    clearTimeout(timer);
    timer = setTimeout(() => { if (!closed) enqueueSave(); }, 1200);
  }

  async function closeWithSave(notify) {
    if (closed) return;
    clearTimeout(timer);
    const hasContent = draftId || !isEmpty(payload());
    if (hasContent) {
      if (uploading > 0) setStatus('等待附件上传完成…');
      const ok = await enqueueSave();
      if (notify && ok) ctx.toast('已保存到草稿箱');
    }
    closed = true;
    document.getElementById('compose-mask')?.remove();
    document.body.classList.remove('compose-open');
    composeCtl = null;
    loadFolders(root, ctx);
    if (state.mailbox === 'drafts' || state.mailbox === 'inbox' || state.mailbox === 'all') loadList(root, ctx);
  }

  composeCtl = {
    abort() {
      closed = true;
      clearTimeout(timer);
      mask.remove();
      document.body.classList.remove('compose-open');
    },
  };

  renderAtts();
  setStatus(preset.draftId ? '正在编辑草稿' : '');
  setTimeout(() => { (preset.to ? subjEl : toEl).focus(); }, 30);

  [toEl, ccEl, subjEl, textEl].forEach((el) => el.addEventListener('input', markDirty));
  q('#c-close').addEventListener('click', () => closeWithSave(true));
  q('#c-cancel').addEventListener('click', () => closeWithSave(true));
  mask.addEventListener('mousedown', (e) => { if (e.target === mask) closeWithSave(true); });

  q('#c-attach').addEventListener('click', () => fileEl.click());
  fileEl.addEventListener('change', async () => {
    const files = Array.from(fileEl.files || []);
    fileEl.value = '';
    for (const f of files) {
      if (atts.length >= 10) { ctx.toast('附件最多 10 个', 'warn'); break; }
      if (f.size > MAX_UPLOAD) { ctx.toast(`「${f.name}」超过 10 MB，未上传`, 'warn'); continue; }
      uploading++;
      setStatus(`附件上传中：${f.name}`);
      try {
        const up = await uploadAttachment(f);
        atts.push({ blob_id: up.blob_id, name: up.name || f.name, type: up.type || f.type || '', size: up.size || f.size });
        renderAtts();
        markDirty();
      } catch (e) {
        ctx.toast(e.message, 'bad');
      } finally {
        uploading--;
      }
    }
    if (!closed && uploading === 0 && statusEl.textContent.startsWith('附件上传中')) setStatus('未保存');
  });

  async function doSend() {
    if (sending) return;
    const p = payload();
    if (!p.to.length) { ctx.toast('请填写收件人', 'warn'); toEl.focus(); return; }
    if (!p.text.trim()) { ctx.toast('正文不能为空', 'warn'); textEl.focus(); return; }
    if (uploading > 0) { ctx.toast('附件仍在上传，请稍候', 'warn'); return; }
    sending = true;
    sendBtn.disabled = true;
    sendBtn.classList.add('loading');
    setStatus('发送中…');
    clearTimeout(timer);
    try {
      await enqueueSave(); // 先把最新内容落到草稿，保证 draftId 可用
      await mailApi(ctx, '/mail/send', {
        method: 'POST',
        body: JSON.stringify({ ...p, draft_id: draftId || '', ...(replyTo ? { reply_to: replyTo } : {}) }),
      });
      closed = true;
      mask.remove();
      document.body.classList.remove('compose-open');
      composeCtl = null;
      ctx.toast('邮件已发送');
      await Promise.all([loadFolders(root, ctx), loadList(root, ctx)]);
    } catch (e) {
      sending = false;
      sendBtn.disabled = false;
      sendBtn.classList.remove('loading');
      setStatus('草稿已保存，发送失败');
      ctx.toast(e.message, 'bad');
    }
  }
  sendBtn.addEventListener('click', doSend);
  mask.addEventListener('keydown', (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') { e.preventDefault(); doSend(); }
    if (e.key === 'Escape') closeWithSave(true);
  });
}

function closeCompose() {
  if (composeCtl) { composeCtl.abort(); composeCtl = null; }
  const old = document.getElementById('compose-mask');
  if (old) old.remove();
  document.body.classList.remove('compose-open');
}

/* 导出给路由层用于清理 */
export function teardownMail() {
  closeCompose();
  state.selected = null;
  state.detail = null;
  state.messages = [];
}