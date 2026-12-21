// Immutera Mail 前端入口：登录 + 应用壳 + 视图路由
// 约定：只与网关 /api/v1/* 通信；JMAP 由网关反代，前端不直连引擎。

import {
  renderOverview, renderDomains, renderAccounts, renderMailingLists, renderAudit, renderSettings,
  renderQueue, renderRelay, renderSharedMailboxes, renderDepartments, renderDirectory,
  renderTemplates, renderWebhooks,
} from './admin.js';
import { renderMail, teardownMail } from './mail.js';
import { renderContacts } from './contacts.js';
import { renderCalendar } from './calendar.js';

const app = document.getElementById('app');
const LAST_ADDR = 'im_last_addr';

const ICON = {
  mail: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="2" y="4" width="20" height="16" rx="3"/><path d="m3 6 9 7 9-7"/></svg>',
  users: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87"/><path d="M16 3.13a4 4 0 0 1 0 7.75"/></svg>',
  gear: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h.01a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51h.01a1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v.01a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg>',
  logout: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4"/><polyline points="16 17 21 12 16 7"/><line x1="21" y1="12" x2="9" y2="12"/></svg>',
  eye: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M2 12s3.6-7 10-7 10 7 10 7-3.6 7-10 7-10-7-10-7Z"/><circle cx="12" cy="12" r="3"/></svg>',
  eyeOff: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M9.9 4.24A9.1 9.1 0 0 1 12 4c6.4 0 10 7 10 7a17.6 17.6 0 0 1-2.16 3.19"/><path d="M6.61 6.61A17.6 17.6 0 0 0 2 11s3.6 7 10 7a9.1 9.1 0 0 0 4.24-1.03"/><path d="M14.12 14.12a3 3 0 1 1-4.24-4.24"/><line x1="2" y1="2" x2="22" y2="22"/></svg>',
  alert: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" style="width:15px;height:15px;flex:0 0 15px"><path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 20h16a2 2 0 0 0 1.73-2Z"/><path d="M12 9v4M12 17h.01"/></svg>',
  lock: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="11" width="18" height="10" rx="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/></svg>',
  grid: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/></svg>',
  globe: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M3 12h18"/><path d="M12 3c2.6 3.2 2.6 14.8 0 18"/><path d="M12 3c-2.6 3.2-2.6 14.8 0 18"/></svg>',
  list: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M8 6h13M8 12h13M8 18h13"/><circle cx="3.5" cy="6" r="1.2"/><circle cx="3.5" cy="12" r="1.2"/><circle cx="3.5" cy="18" r="1.2"/></svg>',
  contacts: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><rect x="4" y="3" width="16" height="18" rx="2.5"/><circle cx="12" cy="9" r="2.5"/><path d="M8 16.5c.7-1.7 2.1-2.5 4-2.5s3.3.8 4 2.5"/></svg>',
  calendar: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4.5" width="18" height="16" rx="2.5"/><path d="M8 2.5v4M16 2.5v4M3 9.5h18"/><path d="M7.5 13.5h2M11 13.5h2M14.5 13.5h2M7.5 17h2M11 17h2"/></svg>',
  queue: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M4 6h16M4 12h16M4 18h9"/><path d="m17 16 2.5 2.5L22 16"/></svg>',
  relay: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="5" cy="12" r="2.5"/><circle cx="19" cy="6" r="2.5"/><circle cx="19" cy="18" r="2.5"/><path d="M7.4 10.8 16.6 7.2M7.4 13.2l9.2 3.6"/></svg>',
  mailList: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="5" width="18" height="14" rx="2.5"/><path d="M7 9h6M7 13h4"/><path d="M15 13h2M15 17h2"/></svg>',
  shared: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="5" width="18" height="14" rx="2.5"/><path d="m3.5 7 8.5 6 8.5-6"/><circle cx="18" cy="17" r="3" fill="var(--bg,#fff)"/><path d="M18 15.6v1.5l1 .7"/></svg>',
  dept: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="8" y="3" width="8" height="6" rx="1.5"/><rect x="2.5" y="15" width="7" height="6" rx="1.5"/><rect x="14.5" y="15" width="7" height="6" rx="1.5"/><path d="M12 9v3M6 15v-3h12v3"/></svg>',
  directory: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M4 7h11M4 12h7M4 17h7"/><path d="M17 9v9M14 15l3 3 3-3"/></svg>',
  template: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="4" y="3" width="16" height="18" rx="2.5"/><path d="M8 8h8M8 12h8M8 16h5"/></svg>',
  webhook: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="6" cy="12" r="2.5"/><circle cx="18" cy="6" r="2.5"/><circle cx="18" cy="18" r="2.5"/><path d="M8.2 10.8 15.8 7.2M8.2 13.2l7.6 3.6"/></svg>',
};

const LOGO = `<svg viewBox="0 0 64 64" aria-hidden="true"><rect width="64" height="64" rx="16" fill="var(--brand)"/><rect x="13" y="19" width="38" height="26" rx="4" fill="none" stroke="var(--surface)" stroke-width="3.4"/><path d="M14.5 21.5 32 35l17.5-13.5" fill="none" stroke="var(--surface)" stroke-width="3.4" stroke-linecap="round" stroke-linejoin="round"/><circle cx="47" cy="46" r="7" fill="var(--seal)"/></svg>`;

/* ---------------- 配色主题 ---------------- */
const THEME_KEY = 'im_theme';
const THEMES = [
  { id: 'azure',  label: '清晓 · 蓝白', d1: '#2563eb', d2: '#f59e0b' },
  { id: 'qingci', label: '青瓷 · 青白', d1: '#0f766e', d2: '#d97706' },
  { id: 'muyu',   label: '暮紫 · 鸢尾', d1: '#6d4bd8', d2: '#e0628a' },
  { id: 'paper',  label: '纸墨 · 原版', d1: '#0f5257', d2: '#a9843f' },
];
function currentTheme() {
  const saved = localStorage.getItem(THEME_KEY);
  return THEMES.some((t) => t.id === saved) ? saved : 'azure';
}
function applyTheme(id) {
  if (!THEMES.some((t) => t.id === id)) id = 'azure';
  document.documentElement.dataset.theme = id;
  localStorage.setItem(THEME_KEY, id);
  document.querySelectorAll('.theme-dot').forEach((b) => {
    b.classList.toggle('active', b.dataset.theme === id);
    b.setAttribute('aria-pressed', b.dataset.theme === id ? 'true' : 'false');
  });
}
function themeDots() {
  const cur = document.documentElement.dataset.theme || currentTheme();
  return `<div class="theme-dots" role="group" aria-label="切换配色主题">${THEMES.map((t) =>
    `<button type="button" class="theme-dot${t.id === cur ? ' active' : ''}" data-theme="${t.id}" title="${t.label}" aria-label="切换主题：${t.label}" aria-pressed="${t.id === cur}" style="--d1:${t.d1};--d2:${t.d2}"></button>`).join('')}</div>`;
}
applyTheme(currentTheme());
app.addEventListener('click', (e) => {
  const dot = e.target.closest('.theme-dot');
  if (dot) applyTheme(dot.dataset.theme);
});

const esc = (s) => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

async function api(path, opts = {}) {
  const res = await fetch('/api/v1' + path, {
    headers: { 'Content-Type': 'application/json' },
    ...opts,
  });
  let body = {};
  try { body = await res.json(); } catch {}
  if (!res.ok) {
    const err = new Error(body.error || `请求失败 (${res.status})`);
    err.status = res.status;
    err.code = body.code;
    throw err;
  }
  return body;
}

/* ---------------- 启动 ---------------- */
(async function boot() {
  try {
    const s = await api('/session');
    renderShell(s.address, s.is_admin);
  } catch {
    renderLogin();
  }
})();

/* ---------------- 登录 ---------------- */
function renderLogin() {
  const last = localStorage.getItem(LAST_ADDR) || '';
  app.innerHTML = `
    <div class="auth">
      <aside class="auth-brand">
        <div class="brand-lockup">${LOGO}<div class="brand-name">立言邮<small>IMMUTERA MAIL</small></div></div>
        <div class="brand-hero">
          <div class="kicker">自托管 · 白标 · 可私有化</div>
          <h1>写在纸上的话，<br>要立得住。</h1>
          <div class="rule"></div>
          <p>邮件不是聊天记录，是需要留档、可追溯、能作为凭据的书面材料。<br>立言邮把协议栈交给工业级引擎，把品牌、权限与审计留在你手里。</p>
          <ul class="brand-facts">
            <li>Rust 引擎：SMTP / IMAP / POP3 / JMAP / CalDAV 全协议</li>
            <li>控制面自研：会话、配额、审计、业务集成</li>
            <li>单机双进程，无容器依赖，机房可审计</li>
          </ul>
        </div>
        <div class="brand-foot"><span class="dot"></span><span id="engine-state">正在检测引擎…</span></div>
      </aside>

      <main class="auth-pane">
        <div class="auth-tools"><span class="theme-pick"><span class="label">配色</span>${themeDots()}</span></div>
        <div class="card">
          <div class="brand-mobile">${LOGO}<div class="brand-name">立言邮<small>IMMUTERA MAIL</small></div></div>
          <h2>登录邮箱</h2>
          <div class="sub">使用你的完整邮箱地址与密码</div>
          <div class="alert" id="alert" role="alert">${ICON.alert}<span id="alert-text"></span></div>
          <form id="f" novalidate>
            <div class="field">
              <label for="addr">邮箱地址</label>
              <div class="box">${ICON.mail}
                <input id="addr" name="address" type="email" autocomplete="username" spellcheck="false"
                       placeholder="you@your-domain.com" value="${esc(last)}" autofocus required>
              </div>
            </div>
            <div class="field">
              <label for="pwd">密码</label>
              <div class="box">${ICON.lock}
                <input id="pwd" name="password" type="password" autocomplete="current-password" placeholder="••••••••" required>
                <button class="act" type="button" id="toggle" aria-label="显示密码">${ICON.eye}</button>
              </div>
            </div>
            <div class="meta-row">
              <label class="check"><input type="checkbox" id="remember" ${last ? 'checked' : ''}>记住此账号</label>
              <span>忘记密码请联系管理员</span>
            </div>
            <button class="btn block" type="submit" id="submit">登 录</button>
          </form>
          <div class="foot">Immutera Mail · 立言邮 <span style="opacity:.5">v1.2.0</span></div>
        </div>
      </main>
    </div>`;

  const form = app.querySelector('#f');
  const addr = app.querySelector('#addr');
  const pwd = app.querySelector('#pwd');
  const submit = app.querySelector('#submit');
  const toggle = app.querySelector('#toggle');

  toggle.addEventListener('click', () => {
    const show = pwd.type === 'password';
    pwd.type = show ? 'text' : 'password';
    toggle.innerHTML = show ? ICON.eyeOff : ICON.eye;
  });

  function showError(msg) {
    const box = app.querySelector('#alert');
    app.querySelector('#alert-text').textContent = msg;
    box.classList.remove('show');
    void box.offsetWidth;
    box.classList.add('show');
  }

  form.addEventListener('submit', async (e) => {
    e.preventDefault();
    app.querySelector('#alert').classList.remove('show');
    if (!addr.value.trim() || !pwd.value) {
      showError('请填写邮箱地址与密码');
      (addr.value.trim() ? pwd : addr).focus();
      return;
    }
    submit.disabled = true;
    submit.classList.add('loading');
    try {
      const s = await api('/session', {
        method: 'POST',
        body: JSON.stringify({ address: addr.value.trim(), password: pwd.value }),
      });
      if (app.querySelector('#remember').checked) localStorage.setItem(LAST_ADDR, addr.value.trim());
      else localStorage.removeItem(LAST_ADDR);
      renderShell(s.address, s.is_admin);
    } catch (err) {
      submit.disabled = false;
      submit.classList.remove('loading');
      showError(err.message);
      pwd.select();
    }
  });

  // 引擎可达性：只做提示，不阻断登录
  api('/meta')
    .then(async (m) => {
      const r = await fetch('/healthz');
      const h = await r.json().catch(() => ({}));
      const el = app.querySelector('#engine-state');
      if (!el) return;
      el.textContent = h.engine?.reachable
        ? `邮件引擎在线 · ${h.engine.latency_ms}ms`
        : '邮件引擎未连接 · 请联系管理员';
    })
    .catch(() => {});
}

/* ---------------- 应用壳与路由 ---------------- */

const VIEWS = {
  mail: { label: '邮件', icon: ICON.mail, title: '邮件', render: renderMail },
  contacts: { label: '通讯录', icon: ICON.contacts, title: '通讯录', render: renderContacts },
  calendar: { label: '日历', icon: ICON.calendar, title: '日历', render: renderCalendar },
  overview: { label: '概览', icon: ICON.grid, title: '概览', admin: true, render: renderOverview },
  domains: { label: '域名', icon: ICON.globe, title: '域名管理', admin: true, render: renderDomains },
  accounts: { label: '账号', icon: ICON.users, title: '账号管理', admin: true, render: renderAccounts },
  shared: { label: '共享邮箱', icon: ICON.shared, title: '共享邮箱', admin: true, render: renderSharedMailboxes },
  departments: { label: '部门', icon: ICON.dept, title: '部门与动态邮件组', admin: true, render: renderDepartments },
  directory: { label: '目录同步', icon: ICON.directory, title: '目录同步', admin: true, render: renderDirectory },
  lists: { label: '邮件列表', icon: ICON.mailList, title: '邮件列表', admin: true, render: renderMailingLists },
  queue: { label: '队列', icon: ICON.queue, title: '队列投递', admin: true, render: renderQueue },
  relay: { label: '中继', icon: ICON.relay, title: '外发中继', admin: true, render: renderRelay },
  templates: { label: '模板签名', icon: ICON.template, title: '模板与签名', admin: true, render: renderTemplates },
  webhooks: { label: 'Webhook', icon: ICON.webhook, title: 'Webhook 联动', admin: true, render: renderWebhooks },
  audit: { label: '留痕', icon: ICON.list, title: '操作留痕', admin: true, render: renderAudit },
  settings: { label: '设置', icon: ICON.gear, title: '设置', admin: true, render: renderSettings },
};

let shellState = { address: '', view: 'mail', isAdmin: false };

function currentView() {
  const raw = (location.hash || '').replace(/^#\/?/, '').trim();
  return VIEWS[raw] && (!VIEWS[raw].admin || shellState.isAdmin) ? raw : 'mail';
}

function renderShell(address, isAdmin = false) {
  document.title = `${address} · 立言邮`;
  shellState.address = address;
  shellState.isAdmin = !!isAdmin;
  const name = address.split('@')[0];
  const items = Object.entries(VIEWS)
    .filter(([, v]) => !v.admin || shellState.isAdmin)
    .map(([key, v]) => `
    <button class="nav-item" data-view="${key}">${v.icon}<span>${v.label}</span></button>`).join('');

  app.innerHTML = `
    <div class="shell">
      <nav class="nav">
        <div class="brand-lockup">${LOGO}<div class="brand-name">立言邮<small>IMMUTERA MAIL</small></div></div>
        <div class="nav-items">${items}</div>
        <div class="nav-foot">
          <div class="who">
            <span class="av">${esc(name.slice(0, 1).toUpperCase())}</span>
            <div class="meta"><b>${esc(name)}</b><span>${esc(address)}</span></div>
          </div>
          <button class="nav-item" id="logout">${ICON.logout}<span>退出登录</span></button>
        </div>
      </nav>
      <div class="main">
        <div class="topbar">
          <h3 id="view-title">${VIEWS.mail.title}</h3>
          <span class="theme-pick" style="margin-left:auto"><span class="label">配色</span>${themeDots()}</span>
          <span class="chip" id="engine-chip" style="margin-left:0"><span class="dot"></span><span>检测中</span></span>
        </div>
        <div class="content" id="view"></div>
      </div>
      <div class="toasts" id="toasts"></div>
    </div>`;

  app.querySelectorAll('.nav-item[data-view]').forEach((b) => {
    b.addEventListener('click', () => { location.hash = '#/' + b.dataset.view; });
  });
  app.querySelector('#logout').addEventListener('click', async () => {
    try { await fetch('/api/v1/session', { method: 'DELETE' }); } catch {}
    renderLogin();
  });

  window.removeEventListener('hashchange', route);
  window.addEventListener('hashchange', route);
  route();
  refreshChip();
}

function route() {
  const view = currentView();
  const prev = shellState.view;
  shellState.view = view;
  app.querySelectorAll('.nav-item[data-view]').forEach((b) => {
    b.classList.toggle('active', b.dataset.view === view);
  });
  const title = app.querySelector('#view-title');
  if (title) title.textContent = VIEWS[view].title;

  const root = app.querySelector('#view');
  if (!root) return;
  if (prev === 'mail' && view !== 'mail') teardownMail();
  root.innerHTML = '';
  root.classList.toggle('fill', view === 'mail');

  const ctx = { api, toast };
  VIEWS[view].render(root, ctx).catch((e) => {
    root.innerHTML = `<div class="empty"><div class="empty-title">页面加载失败</div>
      <div class="empty-hint">${esc(e.message)}</div></div>`;
  });
}

/* ---------------- 轻提示 ---------------- */

function toast(message, kind = 'ok') {
  const box = app.querySelector('#toasts');
  if (!box) return;
  const el = document.createElement('div');
  el.className = `toast ${kind}`;
  el.innerHTML = `<span class="tdot"></span><span>${esc(message)}</span>`;
  box.appendChild(el);
  setTimeout(() => {
    el.classList.add('out');
    setTimeout(() => el.remove(), 220);
  }, 3200);
}

/* ---------------- 引擎状态 ---------------- */

function refreshChip() {
  fetch('/healthz')
    .then((r) => r.json())
    .then((h) => {
      const chip = app.querySelector('#engine-chip');
      if (!chip) return;
      const ok = h.engine?.reachable;
      chip.classList.toggle('bad', !ok);
      chip.lastElementChild.textContent = ok ? `引擎在线 · v${h.version}` : '引擎未连接';
    })
    .catch(() => {});
}
