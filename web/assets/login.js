// Immutera Mail 前端入口：登录 + 应用壳 + 视图路由
// 约定：只与网关 /api/v1/* 通信；JMAP 由网关反代，前端不直连引擎。

import {
  renderOverview, renderDomains, renderAccounts, renderMailingLists, renderAudit, renderSettings,
  renderQueue, renderRelay, renderSharedMailboxes, renderDepartments, renderDirectory,
  renderTemplates, renderWebhooks, renderTenants, renderSecurity, renderArchive, renderDLP, renderCrypto,
} from './admin.js?v=1.10.2';
import { renderMail, renderMailSettings, teardownMail } from './mail.js?v=1.10.2';
import { renderContacts } from './contacts.js?v=1.10.2';
import { renderCalendar } from './calendar.js?v=1.10.2';
import { initPWA, syncPushSubscription, logoutCleanup, openPWAPanel } from './pwa.js?v=1.10.2';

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
  org: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="3" width="6" height="4" rx="1"/><rect x="3" y="17" width="6" height="4" rx="1"/><rect x="15" y="17" width="6" height="4" rx="1"/><path d="M12 7v4M6 17v-3h12v3"/></svg>',
  archive: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="18" height="5" rx="2"/><path d="M5 9v9a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V9M9 13h6"/></svg>',
  shield: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3 4.5 6v6c0 4.4 3.1 7.6 7.5 9 4.4-1.4 7.5-4.6 7.5-9V6L12 3Z"/><path d="m9 12 2 2 4-4"/></svg>',
  dlp: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3 4.5 6v6c0 4.4 3.1 7.6 7.5 9 4.4-1.4 7.5-4.6 7.5-9V6L12 3Z"/><path d="M8.5 12h7M12 8.5v7"/></svg>',
  crypto: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="4" y="10" width="16" height="10" rx="2"/><path d="M8 10V7a4 4 0 0 1 8 0v3"/><circle cx="12" cy="15" r="1.4"/><path d="M12 16.4V18"/></svg>',
  bell: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M18 8a6 6 0 0 0-12 0c0 7-3 9-3 9h18s-3-2-3-9"/><path d="M13.7 21a2 2 0 0 1-3.4 0"/></svg>',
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

/* 渠道标记：只接受短白名单字符，随登录请求带给网关/Nginx，用于统计各来源的演示登录量；不参与鉴权。 */
function promoSource() {
  try {
    const raw = (new URLSearchParams(location.search).get('from') || '').trim().toLowerCase();
    if (/^[a-z0-9_-]{1,24}$/.test(raw)) {
      sessionStorage.setItem('im_promo_from', raw);
      return raw;
    }
    const saved = sessionStorage.getItem('im_promo_from') || '';
    return /^[a-z0-9_-]{1,24}$/.test(saved) ? saved : '';
  } catch {
    return '';
  }
}

/* ---------------- 在线演示模式 ----------------
   演示会话由后端签发并强制只读；前端的写操作在这里直接模拟成功，
   不发送到服务器，刷新即恢复初始状态，避免公共访客改动演示环境。 */
const DEMO = { active: false };
function demoMockResponse(path) {
  const now = Date.now();
  const base = {
    ok: true, status: 'ok', demo: true, simulated: true,
    id: 'demo-' + now, sync_state: 'synced',
    repaired: 0, failed: 0, synced: 1, created: 1, updated: 0, skipped: 0,
    submission_id: 'demo-sub-' + now, undo_seconds: 0,
  };
  if (path.includes('/mail/drafts')) return { ...base, id: 'demo-draft-' + now, mailbox_id: 'drafts' };
  if (path.includes('/mail/send')) return { ...base, submission_id: 'demo-sub-' + now, undo_seconds: 0 };
  if (path.includes('/mail/submissions/')) return { ...base, state: 'canceled' };
  if (path.includes('/mail/filters')) return { ...base, rules: [] };
  if (path.includes('/mail/vacation')) return { ...base, enabled: false };
  if (path.includes('/security/mfa/setup')) return {
    ...base,
    secret: 'JBSWY3DPEHPK3PXP',
    otpauth_uri: 'otpauth://totp/Immutera%20Mail%20Demo:admin?secret=JBSWY3DPEHPK3PXP&issuer=Immutera',
  };
  if (path.includes('/security/mfa/enable')) return { ...base, recovery_codes: ['DEMO-1111-2222', 'DEMO-3333-4444'] };
  if (path.includes('/relay/test')) return { ...base, reachable: true, latency_ms: 8 };
  if (path.includes('/webhooks/') && path.endsWith('/test')) return { ...base, status_code: 200 };
  if (path.includes('/directory/scim/token')) return { ...base, token: 'demo-scim-token' };
  if (path.includes('/tenants')) return { ...base, id: 'demo-tenant', tenant_id: 'demo-tenant' };
  if (path.includes('/accounts/') && path.includes('/password')) return { ...base, ok: true };
  return base;
}

async function api(path, opts = {}) {
  if (DEMO.active) {
    const method = String(opts.method || 'GET').toUpperCase();
    if (method !== 'GET' && method !== 'HEAD' && path !== '/session' && path !== '/session/mfa') {
      toast('演示模式：操作已模拟，不会保存', 'ok');
      await new Promise((resolve) => setTimeout(resolve, 160));
      return demoMockResponse(path);
    }
  }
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
initPWA();
(async function boot() {
  const bootParams = new URLSearchParams(location.search);
  const mfaChallenge = bootParams.get('mfa');
  if (mfaChallenge) {
    renderMFA(mfaChallenge, '');
    return;
  }
  try {
    const s = await api('/session');
    renderShell(s.address, s.is_admin, s);
  } catch (err) {
    // 网络不可达（离线）或服务端暂时异常时显示离线外壳，而不是误导为“未登录”
    if (!err || !err.status || err.status >= 500) renderOffline(err);
    else renderLogin();
  }
})();

// renderOffline：断网时 Service Worker 会回退缓存的应用外壳；这里提示离线并提供重试，
// 不缓存任何邮件内容，恢复网络后自动重新加载。
function renderOffline(err) {
  app.innerHTML = `
    <div class="offline-page">
      <div class="card offline-card">
        <div class="brand-mobile">${LOGO}<div class="brand-name">立言邮<small>IMMUTERA MAIL</small></div></div>
        <div class="offline-icon">${ICON.globe}</div>
        <h2>当前处于离线状态</h2>
        <div class="sub">已从本机缓存打开应用外壳。邮件内容不会离线缓存在设备上，恢复网络后即可重新连接。</div>
        <div class="offline-err">${esc(err && err.status ? err.message : '无法连接服务器，请检查网络后重试')}</div>
        <button class="btn primary block" id="offline-retry" type="button">重新连接</button>
        <div class="foot">Immutera Mail · 立言邮 <span style="opacity:.5">v1.10.0</span> · <a href="https://gitee.com/l-zhiyuan/immutera-mail" target="_blank" rel="noopener">源代码</a></div>
      </div>
    </div>`;
  app.querySelector('#offline-retry').addEventListener('click', () => location.reload());
  window.addEventListener('online', () => location.reload(), { once: true });
}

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
          <div id="sso-box" class="sso-box" hidden></div>
          <div class="foot">Immutera Mail · 立言邮 <span style="opacity:.5">v1.10.0</span> · <a href="https://gitee.com/l-zhiyuan/immutera-mail" target="_blank" rel="noopener">源代码</a></div>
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
      const src = promoSource();
      const s = await api('/session' + (src ? '?from=' + encodeURIComponent(src) : ''), {
        method: 'POST',
        body: JSON.stringify({ address: addr.value.trim(), password: pwd.value }),
      });
      if (app.querySelector('#remember').checked) localStorage.setItem(LAST_ADDR, addr.value.trim());
      else localStorage.removeItem(LAST_ADDR);
      if (s.mfa_required && s.challenge_id) {
        renderMFA(s.challenge_id, addr.value.trim());
        return;
      }
      renderShell(s.address, s.is_admin, s);
    } catch (err) {
      submit.disabled = false;
      submit.classList.remove('loading');
      showError(err.message);
      pwd.select();
    }
  });

  // 企业 SSO 入口：仅在服务端配置 OIDC 后显示
  api('/auth/oidc/config').then((c) => {
    if (!c.enabled) return;
    const box = app.querySelector('#sso-box');
    if (!box) return;
    box.hidden = false;
    box.innerHTML = `<div class="sso-divider"><span>或</span></div>
      <button class="btn ghost block" type="button" id="sso-login">${esc(c.label || '企业 SSO 登录')}</button>`;
    box.querySelector('#sso-login').addEventListener('click', () => {
      location.href = `/api/v1/auth/oidc/start?redirect=${encodeURIComponent('/#/mail')}`;
    });
  }).catch(() => {});
  // 回调失败信息：URL 携带 sso_error 时展示并清理
  const sp = new URLSearchParams(location.search);
  if (sp.get('sso_error')) {
    showError(sp.get('sso_error'));
    sp.delete('sso_error');
    const qs = sp.toString();
    history.replaceState({}, '', location.pathname + (qs ? `?${qs}` : '') + (location.hash || '#/login'));
  }

  // 引擎可达性：只做提示，不阻断登录；公开演示模式会下发固定演示账号并在表单中预填
  api('/meta')
    .then(async (m) => {
      if (m && m.demo_login) {
        const a = app.querySelector('#addr');
        const p = app.querySelector('#pwd');
        const rm = app.querySelector('#remember');
        if (a) a.value = m.demo_login.address || '';
        if (p) p.value = m.demo_login.password || '';
        if (rm) rm.checked = true;
        const sub = app.querySelector('.card .sub');
        if (sub) sub.textContent = '在线演示 · 演示账号和密码已预填，点击登录即可体验';
        const hint = app.querySelector('.meta-row > span');
        if (hint) hint.textContent = '演示模式 · 所有修改不会保存';
        app.querySelectorAll('.foot').forEach((el) => {
          el.innerHTML = 'Immutera Mail · 立言邮 <span style="opacity:.5">v1.10.0</span> · 在线演示 · <a href="https://gitee.com/l-zhiyuan/immutera-mail" target="_blank" rel="noopener">源代码</a>';
        });
      }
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

/* ---------------- 二次验证（MFA） ---------------- */
function renderMFA(challengeId, address = '') {
  app.innerHTML = `
    <div class="auth">
      <aside class="auth-brand">
        <div class="brand-lockup">${LOGO}<div class="brand-name">立言邮<small>IMMUTERA MAIL</small></div></div>
        <div class="brand-hero">
          <div class="kicker">企业身份与接入安全</div>
          <h1>多一步验证，<br>多一层保障。</h1>
          <div class="rule"></div>
          <p>请输入身份验证器 App 中的 6 位动态验证码；如手机更换，可使用一次恢复码登录。</p>
        </div>
        <div class="brand-foot"><span class="dot"></span><span>TOTP 二次验证</span></div>
      </aside>
      <main class="auth-pane">
        <div class="card">
          <h2>二次验证</h2>
          <div class="sub">${address ? `账号 ${esc(address)} 已通过密码校验` : '请输入动态验证码完成登录'}</div>
          <div class="alert" id="alert" role="alert">${ICON.alert}<span id="alert-text"></span></div>
          <form id="mfa-form" novalidate>
            <div class="field">
              <label for="mfa-code">验证码 / 恢复码</label>
              <div class="box">${ICON.lock}
                <input id="mfa-code" type="text" inputmode="text" autocomplete="one-time-code" placeholder="6 位动态码或 XXXX-XXXX 恢复码" required autofocus>
              </div>
            </div>
            <button class="btn block" type="submit" id="mfa-submit">验 证</button>
          </form>
          <div class="meta-row" style="margin-top:12px"><a href="/#/login" id="mfa-back" style="color:var(--brand);text-decoration:none">使用其他账号重新登录</a></div>
          <div class="foot">Immutera Mail · 立言邮 <span style="opacity:.5">v1.10.0</span> · <a href="https://gitee.com/l-zhiyuan/immutera-mail" target="_blank" rel="noopener">源代码</a></div>
        </div>
      </main>
    </div>`;
  const form = app.querySelector('#mfa-form');
  const code = app.querySelector('#mfa-code');
  const submit = app.querySelector('#mfa-submit');
  app.querySelector('#mfa-back').addEventListener('click', (e) => {
    e.preventDefault();
    history.replaceState({}, '', '/');
    renderLogin();
  });
  form.addEventListener('submit', async (e) => {
    e.preventDefault();
    const box = app.querySelector('#alert');
    box.classList.remove('show');
    if (!code.value.trim()) { code.focus(); return; }
    submit.disabled = true; submit.classList.add('loading');
    try {
      const s = await api('/session/mfa', {
        method: 'POST',
        body: JSON.stringify({ challenge_id: challengeId, code: code.value.trim() }),
      });
      history.replaceState({}, '', '/#/mail');
      renderShell(s.address, s.is_admin, s);
    } catch (err) {
      submit.disabled = false; submit.classList.remove('loading');
      app.querySelector('#alert-text').textContent = err.message;
      box.classList.add('show'); code.select();
    }
  });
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
  departments: { label: '部门', icon: ICON.dept, title: '部门与动态邮件组', admin: true, superOnly: true, render: renderDepartments },
  directory: { label: '目录同步', icon: ICON.directory, title: '目录同步', admin: true, superOnly: true, render: renderDirectory },
  lists: { label: '邮件列表', icon: ICON.mailList, title: '邮件列表', admin: true, superOnly: true, render: renderMailingLists },
  queue: { label: '队列', icon: ICON.queue, title: '队列投递', admin: true, superOnly: true, render: renderQueue },
  relay: { label: '中继', icon: ICON.relay, title: '外发中继', admin: true, superOnly: true, render: renderRelay },
  templates: { label: '模板签名', icon: ICON.template, title: '模板与签名', admin: true, render: renderTemplates },
  webhooks: { label: 'Webhook', icon: ICON.webhook, title: 'Webhook 联动', admin: true, render: renderWebhooks },
  tenants: { label: '租户', icon: ICON.org, title: '租户管理', admin: true, superOnly: true, render: renderTenants },
  audit: { label: '留痕', icon: ICON.list, title: '操作留痕', admin: true, render: renderAudit },
  archive: { label: '归档审计', icon: ICON.archive, title: '归档与 eDiscovery', archive: true, render: renderArchive },
  dlp: { label: 'DLP 与审批', icon: ICON.dlp, title: 'DLP 与外发审批', admin: true, render: renderDLP },
  crypto: { label: '加密与认证', icon: ICON.crypto, title: '加密与认证', admin: true, render: renderCrypto },
  security: { label: '安全中心', icon: ICON.shield, title: '安全中心', render: renderSecurity },
  mailsettings: { label: '邮箱设置', icon: ICON.template, title: '邮箱设置', render: renderMailSettings },
  settings: { label: '系统设置', icon: ICON.gear, title: '系统设置', admin: true, render: renderSettings },
};

let shellState = { address: '', view: 'mail', isAdmin: false, isSuper: false, isAuditor: false, tenantId: '', tenantName: '', isTenantAdmin: false, demo: false };

function currentView() {
  const raw = (location.hash || '').replace(/^#\/?/, '').trim();
  const v = Object.hasOwn(VIEWS, raw) ? VIEWS[raw] : null;
  return v && (!v.admin || shellState.isAdmin) && (!v.superOnly || shellState.isSuper) && (!v.archive || shellState.isAdmin || shellState.isAuditor) ? raw : 'mail';
}

const MOBILE_PRIMARY = ['mail', 'contacts', 'calendar'];
const NAV_PRIMARY = ['mail', 'contacts', 'calendar'];
// 桌面侧栏按功能分组折叠，避免菜单过长；移动端仍使用底部「更多」面板。
const NAV_GROUPS = [
  { id: 'mail-admin', label: '邮箱管理', icon: ICON.mail, views: ['overview', 'domains', 'accounts', 'shared', 'templates', 'webhooks'] },
  { id: 'org-delivery', label: '组织与投递', icon: ICON.org, views: ['departments', 'directory', 'lists', 'queue', 'relay', 'tenants'] },
  { id: 'security', label: '安全与合规', icon: ICON.shield, views: ['audit', 'archive', 'dlp', 'crypto', 'security'] },
];

async function doLogout() {
  const ctx = { api, toast, session: { address: shellState.address, isAdmin: shellState.isAdmin, isSuper: shellState.isSuper, isAuditor: shellState.isAuditor, isTenantAdmin: shellState.isTenantAdmin, tenantId: shellState.tenantId, tenantName: shellState.tenantName } };
  // 共享设备退出前关闭本设备推送订阅，避免下一位使用者收到上一位的新邮件提醒
  await logoutCleanup(ctx);
  try { await fetch('/api/v1/session', { method: 'DELETE' }); } catch {}
  DEMO.active = false;
  shellState.demo = false;
  renderLogin();
}

function renderShell(address, isAdmin = false, session = {}) {
  document.title = `${address} · 立言邮`;
  shellState.address = address;
  shellState.isAdmin = !!isAdmin;
  shellState.demo = !!session.demo;
  DEMO.active = shellState.demo;
  shellState.isSuper = !!session.is_super_admin;
  shellState.isTenantAdmin = !!session.is_tenant_admin;
  shellState.isAuditor = !!session.is_auditor;
  shellState.tenantId = session.tenant_id || '';
  shellState.tenantName = session.tenant_name || '';
  const name = address.split('@')[0];
  const allowed = Object.entries(VIEWS).filter(([, v]) => (!v.admin || shellState.isAdmin) && (!v.superOnly || shellState.isSuper) && (!v.archive || shellState.isAdmin || shellState.isAuditor));
  const allowedMap = new Map(allowed);
  const navItem = ([key, v]) => `
    <button class="nav-item" data-view="${key}">${v.icon}<span>${v.label}</span></button>`;
  const primaryItems = NAV_PRIMARY.filter((key) => allowedMap.has(key)).map((key) => navItem([key, VIEWS[key]])).join('');
  const FOOTER_VIEWS = ['mailsettings', 'settings'];
  const footerItems = FOOTER_VIEWS.filter((key) => allowedMap.has(key)).map((key) => navItem([key, VIEWS[key]])).join('');
  const groupedKeys = new Set();
  const navGroups = NAV_GROUPS.map((g) => {
    const entries = g.views.filter((key) => allowedMap.has(key)).map((key) => [key, VIEWS[key]]);
    entries.forEach(([key]) => groupedKeys.add(key));
    return entries.length ? { ...g, entries } : null;
  }).filter(Boolean);
  const leftoverItems = allowed.filter(([key]) => !NAV_PRIMARY.includes(key) && !FOOTER_VIEWS.includes(key) && !groupedKeys.has(key));
  if (leftoverItems.length) navGroups.push({ id: 'more', label: '更多功能', icon: ICON.grid, entries: leftoverItems });
  const groupsHtml = navGroups.map((g) => `
    <div class="nav-group" data-group="${g.id}">
      <button class="nav-item nav-group-toggle" type="button" aria-expanded="false" aria-controls="nav-group-${g.id}">${g.icon}<span>${g.label}</span><span class="nav-caret" aria-hidden="true"></span></button>
      <div class="nav-group-menu" id="nav-group-${g.id}" hidden>${g.entries.map(navItem).join('')}</div>
    </div>`).join('');
  const items = primaryItems + groupsHtml + footerItems;
  const extraItems = allowed.filter(([key]) => !MOBILE_PRIMARY.includes(key)).map(([key, v]) => `
    <button class="mob-more-item" data-view="${key}">${v.icon}<span>${v.label}</span></button>`).join('');

  app.innerHTML = `
    <div class="shell">
      <nav class="nav">
        <div class="brand-lockup">${LOGO}<div class="brand-name">立言邮<small>IMMUTERA MAIL</small></div></div>
        <div class="nav-items">${items}</div>
        <div class="nav-foot">
          <div class="who">
            <span class="av">${esc(name.slice(0, 1).toUpperCase())}</span>
            <div class="meta"><b>${esc(name)}</b><span>${esc(address)}</span>${shellState.isSuper ? '<span>平台管理 · 全部租户</span>' : shellState.tenantName ? `<span>${esc(shellState.tenantName)}${shellState.isTenantAdmin ? ' · 租户管理员' : ''}</span>` : ''}</div>
          </div>
          <button class="nav-item" id="logout">${ICON.logout}<span>退出登录</span></button>
        </div>
      </nav>
      <div class="main">
        <div class="demo-banner" id="demo-banner"${shellState.demo ? '' : ' hidden'}>
          <b>在线演示模式</b> · 可点击体验各项功能；为保护演示环境，所有修改仅模拟展示、不会保存，刷新页面即恢复初始状态。
        </div>
        <div class="net-banner" id="net-banner" hidden>当前网络已断开，恢复后将自动重新连接</div>
        <div class="topbar">
          <h3 id="view-title">${VIEWS[shellState.view]?.title || VIEWS.mail.title}</h3>
          <button class="top-action" id="pwa-open" title="安装 App 与新邮件通知" aria-label="安装 App 与新邮件通知">${ICON.bell}<span>App 与通知</span></button>
          <span class="theme-pick" style="margin-left:auto"><span class="label">配色</span>${themeDots()}</span>
          <span class="chip" id="engine-chip" style="margin-left:0"><span class="dot"></span><span>检测中</span></span>
        </div>
        <div class="content" id="view"></div>
      </div>
      <nav class="mob-nav" aria-label="移动端主导航">
        <button class="mob-nav-item" data-view="mail">${ICON.mail}<span>邮件</span></button>
        <button class="mob-nav-item" data-view="contacts">${ICON.contacts}<span>通讯录</span></button>
        <button class="mob-nav-item" data-view="calendar">${ICON.calendar}<span>日历</span></button>
        <button class="mob-nav-item" data-mob="more">${ICON.grid}<span>更多</span></button>
      </nav>
      <div class="mob-more-mask" id="mob-more-mask" hidden></div>
      <section class="mob-more" id="mob-more" aria-label="更多功能" hidden>
        <div class="mob-more-head">
          <div class="who">
            <span class="av">${esc(name.slice(0, 1).toUpperCase())}</span>
            <div class="meta"><b>${esc(name)}</b><span>${esc(address)}</span></div>
          </div>
          <button class="mob-more-x" id="mob-more-x" aria-label="关闭">✕</button>
        </div>
        <div class="mob-more-scroll">
          ${extraItems ? `<div class="mob-more-title">全部功能</div>
          <div class="mob-more-grid">${extraItems}</div>` : ''}
          <div class="mob-more-title">外观与设备</div>
          <div class="mob-more-row"><span>配色主题</span>${themeDots()}</div>
          <button class="btn block" id="mob-pwa-btn">${ICON.bell}<span>安装 App 与通知</span></button>
          <button class="btn ghost block mob-logout" id="mob-logout">${ICON.logout}<span>退出登录</span></button>
          <div class="mob-more-foot">立言邮 · Immutera Mail <span>v1.10.0</span></div>
        </div>
      </section>
      <div class="toasts" id="toasts"></div>
    </div>`;

  const closeMore = () => {
    const sheet = app.querySelector('#mob-more');
    const mask = app.querySelector('#mob-more-mask');
    if (sheet) sheet.hidden = true;
    if (mask) mask.hidden = true;
  };
  const openMore = () => {
    const sheet = app.querySelector('#mob-more');
    const mask = app.querySelector('#mob-more-mask');
    if (sheet) sheet.hidden = false;
    if (mask) mask.hidden = false;
  };
  const setGroupOpen = (group, open) => {
    const toggle = group.querySelector('.nav-group-toggle');
    const menu = group.querySelector('.nav-group-menu');
    if (toggle) toggle.setAttribute('aria-expanded', open ? 'true' : 'false');
    if (menu) menu.hidden = !open;
  };
  const closeAllGroups = (except) => {
    app.querySelectorAll('.nav-group').forEach((g) => setGroupOpen(g, g === except));
  };
  app.querySelectorAll('.nav-group-toggle').forEach((toggle) => {
    toggle.addEventListener('click', () => {
      const group = toggle.closest('.nav-group');
      const willOpen = toggle.getAttribute('aria-expanded') !== 'true';
      closeAllGroups(willOpen ? group : null);
    });
  });
  app.querySelectorAll('.nav-item[data-view], .mob-more-item[data-view]').forEach((b) => {
    b.addEventListener('click', () => {
      closeMore();
      if (!b.closest('.nav-group-menu')) closeAllGroups(null);
      location.hash = '#/' + b.dataset.view;
    });
  });
  app.querySelectorAll('.mob-nav-item[data-view]').forEach((b) => {
    b.addEventListener('click', () => { closeMore(); location.hash = '#/' + b.dataset.view; });
  });
  app.querySelector('.mob-nav-item[data-mob="more"]').addEventListener('click', openMore);
  app.querySelector('#mob-more-x').addEventListener('click', closeMore);
  app.querySelector('#mob-more-mask').addEventListener('click', closeMore);
  app.querySelector('#mob-pwa-btn').addEventListener('click', () => { closeMore(); openPWAPanel({ api, toast }); });
  app.querySelector('#mob-logout').addEventListener('click', doLogout);
  app.querySelector('#pwa-open').addEventListener('click', () => openPWAPanel({ api, toast }));
  app.querySelector('#logout').addEventListener('click', doLogout);

  const netBanner = app.querySelector('#net-banner');
  const syncNet = () => { if (netBanner) netBanner.hidden = navigator.onLine; };
  if (window._imNetSync) {
    window.removeEventListener('online', window._imNetSync);
    window.removeEventListener('offline', window._imNetSync);
  }
  window._imNetSync = syncNet;
  window.addEventListener('online', syncNet);
  window.addEventListener('offline', syncNet);
  if (window._imNetOnline) window.removeEventListener('online', window._imNetOnline);
  window._imNetOnline = () => { syncNet(); refreshChip(); toast('网络已恢复', 'ok'); };
  window.addEventListener('online', window._imNetOnline);
  syncNet();

  window.removeEventListener('hashchange', route);
  window.addEventListener('hashchange', route);
  route();
  refreshChip();
  // 已授权过的设备在登录后静默同步推送订阅（例如密码修改后刷新服务端凭据）
  syncPushSubscription({ api, toast }).catch(() => {});
}

function route() {
  const view = currentView();
  const prev = shellState.view;
  shellState.view = view;
  app.querySelectorAll('.nav-item[data-view]').forEach((b) => {
    b.classList.toggle('active', b.dataset.view === view);
  });
  app.querySelectorAll('.nav-group').forEach((g) => {
    const hasActive = !!g.querySelector(`.nav-item[data-view="${view}"]`);
    g.classList.toggle('has-active', hasActive);
    const toggle = g.querySelector('.nav-group-toggle');
    const menu = g.querySelector('.nav-group-menu');
    if (toggle) toggle.setAttribute('aria-expanded', hasActive ? 'true' : 'false');
    if (menu) menu.hidden = !hasActive;
  });
  app.querySelectorAll('.mob-nav-item[data-view]').forEach((b) => {
    b.classList.toggle('active', b.dataset.view === view);
  });
  const moreBtn = app.querySelector('.mob-nav-item[data-mob="more"]');
  if (moreBtn) moreBtn.classList.toggle('active', !MOBILE_PRIMARY.includes(view));
  const title = app.querySelector('#view-title');
  if (title) title.textContent = VIEWS[view].title;

  const root = app.querySelector('#view');
  if (!root) return;
  if (prev === 'mail' && view !== 'mail') teardownMail();
  root.innerHTML = '';
  root.classList.toggle('fill', view === 'mail');

  const ctx = { api, toast, session: { address: shellState.address, isAdmin: shellState.isAdmin, isSuper: shellState.isSuper, isAuditor: shellState.isAuditor, tenantId: shellState.tenantId, tenantName: shellState.tenantName } };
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

