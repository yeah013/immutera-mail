// 立言邮 PWA：Service Worker 注册、安装引导、Web Push 新邮件通知。
// 只与网关 /api/v1/push/* 通信；VAPID 公钥由服务端下发，浏览器推送端点保存在服务端。

let deferredPrompt = null;
let installedEventSeen = false;
let swRegPromise = null;

export function initPWA() {
  window.addEventListener('beforeinstallprompt', (e) => {
    e.preventDefault();
    deferredPrompt = e;
    window.dispatchEvent(new CustomEvent('im:pwa-install', { detail: { available: true } }));
  });
  window.addEventListener('appinstalled', () => {
    deferredPrompt = null;
    installedEventSeen = true;
    window.dispatchEvent(new CustomEvent('im:pwa-install', { detail: { available: false, installed: true } }));
  });
  if ('serviceWorker' in navigator) {
    swRegPromise = navigator.serviceWorker.register('/sw.js', { scope: '/' })
      .catch((err) => { console.warn('[pwa] Service Worker 注册失败', err); return null; });
    navigator.serviceWorker.addEventListener('message', (event) => {
      if (event.data && event.data.type === 'im-wipe') handleRemoteWipe();
    });
  }
}

// handleRemoteWipe：收到远程擦除指令后清理浏览器本地保存的账号/主题外全部站点数据并回到登录页。
function handleRemoteWipe() {
  try {
    Object.keys(localStorage).forEach((k) => { if (k.startsWith('im_') && k !== 'im_theme') localStorage.removeItem(k); });
    sessionStorage.clear();
  } catch (e) { /* ignore */ }
  try {
    if ('serviceWorker' in navigator) {
      navigator.serviceWorker.getRegistration().then((reg) => { if (reg && reg.pushManager) reg.pushManager.getSubscription().then((sub) => sub && sub.unsubscribe()).catch(() => {}); });
    }
  } catch (e) { /* ignore */ }
  window.location.replace('/?wiped=1');
}

export function isStandalone() {
  return window.matchMedia('(display-mode: standalone)').matches
    || window.matchMedia('(display-mode: minimal-ui)').matches
    || window.navigator.standalone === true;
}

export function isIOS() {
  const ua = navigator.userAgent || '';
  return /iPad|iPhone|iPod/.test(ua) || (ua.includes('Macintosh') && navigator.maxTouchPoints > 1);
}

export function pushSupported() {
  return ('serviceWorker' in navigator) && ('PushManager' in window) && ('Notification' in window)
    && (window.isSecureContext !== false);
}

async function swReady() {
  if (!('serviceWorker' in navigator)) throw new Error('当前浏览器不支持 Service Worker');
  if (!swRegPromise) swRegPromise = navigator.serviceWorker.register('/sw.js', { scope: '/' });
  const reg = await swRegPromise;
  if (!reg) throw new Error('Service Worker 注册失败');
  return navigator.serviceWorker.ready;
}

function urlBase64ToUint8Array(base64String) {
  const padding = '='.repeat((4 - (base64String.length % 4)) % 4);
  const base64 = (base64String + padding).replace(/-/g, '+').replace(/_/g, '/');
  const raw = atob(base64);
  const out = new Uint8Array(raw.length);
  for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
  return out;
}

function sameKey(a, b) {
  if (!a || !b) return false;
  const x = new Uint8Array(a);
  const y = new Uint8Array(b);
  if (x.length !== y.length) return false;
  for (let i = 0; i < x.length; i++) if (x[i] !== y[i]) return false;
  return true;
}

export function describeDevice() {
  const ua = navigator.userAgent || '';
  const os = /iPhone/.test(ua) ? 'iPhone' : /iPad/.test(ua) ? 'iPad' : /Android/.test(ua) ? 'Android'
    : /Windows/.test(ua) ? 'Windows' : /Mac OS X|Macintosh/.test(ua) ? 'macOS' : /Linux/.test(ua) ? 'Linux' : '';
  const br = /Edg\//.test(ua) ? 'Edge' : /CriOS\//.test(ua) || /Chrome\//.test(ua) ? 'Chrome'
    : /Firefox\//.test(ua) ? 'Firefox' : /Safari\//.test(ua) ? 'Safari' : '浏览器';
  return (os ? os + ' · ' : '') + br;
}

function serverSubscribe(ctx, sub) {
  const j = sub.toJSON ? sub.toJSON() : {};
  const keys = j.keys || {};
  return ctx.api('/push/subscribe', {
    method: 'POST',
    body: JSON.stringify({
      endpoint: sub.endpoint,
      keys: { p256dh: keys.p256dh || btoa(String.fromCharCode(...new Uint8Array(sub.getKey('p256dh') || new ArrayBuffer(0)))), auth: keys.auth || '' },
      device_name: describeDevice(),
    }),
  });
}

// syncPushSubscription 在登录进入应用壳后静默同步：浏览器里已有订阅且已授权时，把当前 endpoint
// 与刷新后的账号凭据回写到服务端（例如修改密码后重新登录），不会主动弹权限框。
export async function syncPushSubscription(ctx) {
  if (!pushSupported() || Notification.permission !== 'granted') return null;
  try {
    const reg = await swReady();
    const sub = await reg.pushManager.getSubscription();
    if (!sub) return null;
    await serverSubscribe(ctx, sub);
    return sub;
  } catch (e) {
    console.warn('[pwa] 同步推送订阅失败', e);
    return null;
  }
}

export async function enablePush(ctx) {
  if (!pushSupported()) {
    throw new Error('当前浏览器不支持 Web Push（需要 HTTPS 与支持 Push 的浏览器）');
  }
  if (isIOS() && !isStandalone()) {
    throw new Error('iPhone / iPad 请先点“分享 → 添加到主屏幕”，从主屏幕打开后再开启通知');
  }
  const cfg = await ctx.api('/push/config');
  if (!cfg.enabled || !cfg.public_key) throw new Error(cfg.reason || '服务端未启用新邮件推送');
  if (Notification.permission === 'denied') {
    throw new Error('通知权限已被浏览器拒绝，请在浏览器站点设置中允许通知后重试');
  }
  let perm = Notification.permission;
  if (perm === 'default') perm = await Notification.requestPermission();
  if (perm !== 'granted') throw new Error('未获得通知权限，无法开启新邮件提醒');
  const reg = await swReady();
  const key = urlBase64ToUint8Array(cfg.public_key);
  let sub = await reg.pushManager.getSubscription();
  if (sub && sub.options && sub.options.applicationServerKey && !sameKey(new Uint8Array(sub.options.applicationServerKey), key)) {
    // 服务端 VAPID 密钥已轮换，旧订阅失效，重新订阅
    try { await sub.unsubscribe(); } catch { /* ignore */ }
    sub = null;
  }
  if (!sub) {
    try {
      sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
    } catch (e) {
      const msg = String(e && e.message || e);
      if (/not supported|push service|registration failed/i.test(msg)) {
        throw new Error('浏览器推送服务不可用（例如缺少 Google Play 服务，或无网络代理）。请换用 Chrome / Edge / Safari 正常安装环境。');
      }
      throw new Error('订阅浏览器推送失败：' + msg);
    }
  }
  await serverSubscribe(ctx, sub);
  return sub;
}

export async function disablePush(ctx) {
  if (!pushSupported()) return false;
  try {
    const reg = await swReady();
    const sub = await reg.pushManager.getSubscription();
    if (!sub) return false;
    try {
      await ctx.api('/push/unsubscribe', { method: 'POST', body: JSON.stringify({ endpoint: sub.endpoint }) });
    } catch { /* 即使服务端会话已失效也继续在浏览器侧退订，避免残留通知 */ }
    await sub.unsubscribe();
    return true;
  } catch (e) {
    console.warn('[pwa] 关闭推送失败', e);
    return false;
  }
}

export async function logoutCleanup(ctx) {
  // 共享设备退出登录时关闭本设备的推送订阅，避免后续新邮件提醒泄露给下一个使用者
  try { await disablePush(ctx); } catch { /* ignore */ }
}

export async function sendTestPush(ctx) {
  return ctx.api('/push/test', { method: 'POST', body: '{}' });
}

export async function getPushState(ctx) {
  let cfg = { enabled: false, subscription_count: 0 };
  try { cfg = await ctx.api('/push/config'); } catch { /* 使用降级状态 */ }
  const supported = pushSupported();
  const permission = ('Notification' in window) ? Notification.permission : 'unsupported';
  let subscribed = false;
  let endpointId = '';
  if (supported) {
    try {
      const reg = await swReady();
      const sub = await reg.pushManager.getSubscription();
      subscribed = !!sub;
    } catch { /* ignore */ }
  }
  return { cfg, supported, permission, subscribed, standalone: isStandalone(), ios: isIOS() };
}

function esc(s) {
  return String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}

// openPWAPanel 打开“App 与通知”弹层：安装引导 + 新邮件通知开关/测试/关闭。
export function openPWAPanel(ctx) {
  document.querySelectorAll('.pwa-modal-mask').forEach((x) => x.remove());
  const mask = document.createElement('div');
  mask.className = 'pwa-modal-mask';
  mask.innerHTML = `
    <div class="pwa-modal" role="dialog" aria-modal="true" aria-label="App 与通知">
      <div class="pwa-modal-head">
        <div><h3>App 与通知</h3><p class="sub">安装到手机或桌面，新邮件到达时及时提醒</p></div>
        <button class="pwa-x" id="pwa-x" aria-label="关闭">✕</button>
      </div>
      <div class="pwa-modal-body" id="pwa-body"><div class="pwa-loading">正在检测设备能力…</div></div>
    </div>`;
  document.body.appendChild(mask);
  const close = () => mask.remove();
  mask.addEventListener('mousedown', (e) => { if (e.target === mask) close(); });
  mask.querySelector('#pwa-x').addEventListener('click', close);

  async function refresh() {
    const body = mask.querySelector('#pwa-body');
    if (!body) return;
    const st = await getPushState(ctx);
    const soon = st.standalone
      ? '<span class="pwa-badge ok">已作为 App 运行</span>'
      : installedEventSeen
        ? '<span class="pwa-badge ok">刚刚已安装</span>'
        : deferredPrompt
          ? '<span class="pwa-badge">可一键安装</span>'
          : '<span class="pwa-badge muted">未安装</span>';
    let installHtml;
    if (st.standalone) {
      installHtml = `<p class="pwa-desc">当前已经在独立 App 窗口中运行，拥有自己的主屏图标与全屏体验。</p>`;
    } else if (st.ios) {
      installHtml = `<p class="pwa-desc">在 Safari 中点击底部 <b>分享</b> 按钮，选择 <b>添加到主屏幕</b>。从主屏幕启动后即可开启新邮件通知（需 iOS 16.4 及以上）。</p>
        <div class="pwa-actions"><button class="btn primary" id="pwa-install-btn" disabled>请使用 Safari 分享菜单安装</button></div>`;
    } else if (deferredPrompt) {
      installHtml = `<p class="pwa-desc">把立言邮安装到桌面/手机主屏：独立窗口启动、更快打开，并可接收新邮件通知。</p>
        <div class="pwa-actions"><button class="btn primary" id="pwa-install-btn">安装 App</button></div>`;
    } else {
      installHtml = `<p class="pwa-desc">在浏览器地址栏右侧或菜单中找到 <b>“安装应用 / 添加到主屏幕”</b>，即可把立言邮安装为 App。Chrome、Edge、Android Chrome 与 iOS Safari 均支持。</p>
        <div class="pwa-actions"><button class="btn" id="pwa-install-btn" disabled>当前浏览器未提供一键安装按钮</button></div>`;
    }

    const supportedText = !st.supported
      ? '当前浏览器或连接环境不支持 Web Push（需要 HTTPS 与支持 Push 的浏览器）'
      : !st.cfg.enabled
        ? '服务端尚未启用 Web Push 推送'
        : st.permission === 'denied'
          ? '浏览器已拒绝通知权限，请在站点设置中重新允许'
          : st.permission === 'granted'
            ? (st.subscribed ? '已开启 · 本设备将接收新邮件提醒' : '已授权，但本设备尚未订阅')
            : '点击下方按钮开启新邮件通知';
    const canEnable = st.supported && st.cfg.enabled && st.permission !== 'denied' && !(st.ios && !st.standalone);
    const statusClass = st.subscribed ? 'ok' : (st.permission === 'denied' || !st.supported || !st.cfg.enabled) ? 'bad' : 'muted';
    const last = st.cfg.last_result
      ? `<div class="pwa-kv"><span>最近轮询</span><b>${esc(st.cfg.last_result)}</b></div>` : '';
    const pushHtml = `
      <div class="pwa-status"><span class="pwa-badge ${statusClass}">${st.subscribed ? '已开启' : '未开启'}</span>
        <span class="pwa-desc">${esc(supportedText)}</span></div>
      <div class="pwa-kv"><span>已绑定设备</span><b>${Number(st.cfg.subscription_count) || 0} 台</b></div>
      ${last}
      <p class="pwa-tip">通知只显示发件人与邮件主题，不显示正文；仅推送个人邮箱收件箱的新邮件，不回溯历史邮件。每账号最多绑定 10 台设备。</p>
      <div class="pwa-actions">
        ${st.subscribed
          ? '<button class="btn" id="pwa-test-btn">发送测试通知</button><button class="btn" id="pwa-disable-btn">关闭本设备通知</button>'
          : `<button class="btn primary" id="pwa-enable-btn" ${canEnable ? '' : 'disabled'}>开启新邮件通知</button>`}
      </div>
      ${st.ios && !st.standalone ? '<p class="pwa-note">iOS 需要先从主屏幕打开应用，才能接收 Web Push 通知。</p>' : ''}`;

    body.innerHTML = `
      <section class="pwa-section">
        <div class="pwa-section-head"><h4>安装到桌面 / 手机</h4>${soon}</div>
        ${installHtml}
      </section>
      <section class="pwa-section">
        <div class="pwa-section-head"><h4>新邮件通知</h4></div>
        ${pushHtml}
      </section>
      <p class="pwa-foot-note">设备：${esc(describeDevice())} · 通知通道由浏览器推送服务提供（FCM / APNs / Mozilla 等）</p>`;

    body.querySelector('#pwa-install-btn')?.addEventListener('click', async () => {
      if (!deferredPrompt) return;
      deferredPrompt.prompt();
      const choice = await deferredPrompt.userChoice;
      if (choice && choice.outcome === 'accepted') ctx.toast('已开始安装立言邮', 'ok');
      deferredPrompt = null;
      await refresh();
    });
    body.querySelector('#pwa-enable-btn')?.addEventListener('click', async (e) => {
      const btn = e.currentTarget;
      btn.disabled = true; btn.textContent = '正在开启…';
      try {
        await enablePush(ctx);
        ctx.toast('新邮件通知已开启，可发送测试通知验证', 'ok');
      } catch (err) {
        ctx.toast(err.message || '开启新邮件通知失败', 'bad');
      }
      await refresh();
    });
    body.querySelector('#pwa-disable-btn')?.addEventListener('click', async (e) => {
      const btn = e.currentTarget;
      btn.disabled = true; btn.textContent = '正在关闭…';
      await disablePush(ctx);
      ctx.toast('已关闭本设备的新邮件通知', 'ok');
      await refresh();
    });
    body.querySelector('#pwa-test-btn')?.addEventListener('click', async (e) => {
      const btn = e.currentTarget;
      btn.disabled = true; btn.textContent = '正在发送…';
      try {
        const r = await sendTestPush(ctx);
        if (r.ok) ctx.toast(`测试通知已发送（成功 ${r.delivered} 台）`, 'ok');
        else ctx.toast(`测试通知发送失败（失败 ${r.failed} 台）`, 'bad');
      } catch (err) {
        ctx.toast(err.message || '发送测试通知失败', 'bad');
      }
      await refresh();
    });
  }
  refresh();
}

window.addEventListener('im:pwa-install', () => {
  // 若弹层正开着，重绘提示“可一键安装”
  const btn = document.querySelector('.pwa-modal #pwa-install-btn');
  if (btn && deferredPrompt) { btn.disabled = false; btn.textContent = '安装 App'; }
});
