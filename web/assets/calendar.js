// 日历视图：通过网关 /api/v1/calendar/events 读写引擎 JMAP Calendars，与 CalDAV 同步共享。

const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({
  '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
}[c]));

const ICONS = {
  plus: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M12 5v14M5 12h14"/></svg>',
  chevL: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m15 18-6-6 6-6"/></svg>',
  chevR: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m9 18 6-6-6-6"/></svg>',
  edit: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z"/></svg>',
  trash: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M3 6h18M8 6V4h8v2M19 6l-1 14H6L5 6"/></svg>',
};

const pad = (n) => String(n).padStart(2, '0');
const WEEK = ['一', '二', '三', '四', '五', '六', '日'];
const MONTH_WEEK = ['日', '一', '二', '三', '四', '五', '六'];

function dateKey(d) {
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

function parseKey(k) {
  const [y, m, d] = String(k || '').split('-').map(Number);
  return new Date(y, (m || 1) - 1, d || 1);
}

function dayLabel(k) {
  const d = parseKey(k);
  return `${d.getMonth() + 1}月${d.getDate()}日 周${MONTH_WEEK[d.getDay()]}`;
}

function timeOf(iso) {
  return (iso || '').slice(11, 16);
}

function eventDay(e) {
  return (e.start || '').slice(0, 10);
}

function localTimeZone() {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'Asia/Shanghai';
  } catch { return 'Asia/Shanghai'; }
}

function openEventModal(existing, defaults, ctx, onSaved) {
  const isEdit = !!(existing && existing.id);
  const initDate = existing ? eventDay(existing) : (defaults.date || dateKey(new Date()));
  const initStart = existing ? timeOf(existing.start) : (defaults.start || '09:00');
  const initEnd = existing ? timeOf(existing.end || existing.start) : (defaults.end || '10:00');
  const mask = document.createElement('div');
  mask.className = 'drawer-mask';
  mask.innerHTML = `
    <aside class="drawer collab-drawer" role="dialog" aria-modal="true" aria-label="${isEdit ? '编辑日程' : '新建日程'}">
      <h3>${isEdit ? '编辑日程' : '新建日程'}</h3>
      <p class="sub">保存后同步到 CalDAV，可在手机与桌面日历客户端查看</p>
      <label class="drawer-field"><span>标题</span>
        <input id="ev-title" maxlength="200" value="${esc(existing?.title || '')}" placeholder="例如：客户会议"></label>
      <div class="ev-row">
        <label class="drawer-field"><span>日期</span>
          <input id="ev-date" type="date" value="${esc(initDate)}"></label>
        <label class="drawer-field"><span>开始</span>
          <input id="ev-start" type="time" value="${esc(initStart)}"></label>
        <label class="drawer-field"><span>结束</span>
          <input id="ev-end" type="time" value="${esc(initEnd)}"></label>
      </div>
      <label class="drawer-field"><span>地点</span>
        <input id="ev-loc" maxlength="200" value="${esc(existing?.location || '')}" placeholder="可选"></label>
      <label class="drawer-field"><span>备注</span>
        <textarea id="ev-desc" rows="4" maxlength="4000" placeholder="可选">${esc(existing?.description || '')}</textarea></label>
      <div class="drawer-ops">
        <button type="button" class="btn ghost" id="ev-cancel">取消</button>
        <button type="button" class="btn primary" id="ev-save">${isEdit ? '保存修改' : '创建日程'}</button>
      </div>
    </aside>`;
  document.body.appendChild(mask);
  const close = () => mask.remove();
  mask.addEventListener('click', (e) => { if (e.target === mask) close(); });
  mask.querySelector('#ev-cancel').addEventListener('click', close);
  setTimeout(() => mask.querySelector('#ev-title').focus(), 50);
  mask.querySelector('#ev-save').addEventListener('click', async () => {
    const title = mask.querySelector('#ev-title').value.trim();
    const date = mask.querySelector('#ev-date').value;
    const start = mask.querySelector('#ev-start').value;
    const end = mask.querySelector('#ev-end').value;
    if (!title) { ctx.toast('请填写日程标题', 'bad'); mask.querySelector('#ev-title').focus(); return; }
    if (!date || !start || !end) { ctx.toast('请填写日期与起止时间', 'bad'); return; }
    if (end <= start) { ctx.toast('结束时间必须晚于开始时间', 'bad'); return; }
    const payload = {
      title,
      start: `${date}T${start}`,
      end: `${date}T${end}`,
      time_zone: existing?.time_zone || localTimeZone(),
      location: mask.querySelector('#ev-loc').value.trim(),
      description: mask.querySelector('#ev-desc').value.trim(),
    };
    const btn = mask.querySelector('#ev-save');
    btn.disabled = true; btn.textContent = '保存中…';
    try {
      if (isEdit) await ctx.api('/calendar/events/' + encodeURIComponent(existing.id), { method: 'PUT', body: JSON.stringify(payload) });
      else await ctx.api('/calendar/events', { method: 'POST', body: JSON.stringify(payload) });
      close();
      ctx.toast(isEdit ? '日程已更新' : '日程已创建');
      await onSaved();
    } catch (e) {
      btn.disabled = false; btn.textContent = isEdit ? '保存修改' : '创建日程';
      ctx.toast(e.message || '保存失败', 'bad');
    }
  });
}

export async function renderCalendar(root, ctx) {
  const now = new Date();
  const state = {
    year: now.getFullYear(),
    month: now.getMonth(),
    selected: dateKey(now),
    events: [],
  };

  root.innerHTML = `<div class="collab-page"><div class="sk-card"></div></div>`;

  async function load() {
    try {
      const data = await ctx.api('/calendar/events');
      state.events = data.items || [];
    } catch (e) {
      root.innerHTML = `<div class="collab-page"><div class="empty"><div class="empty-title">日历读取失败</div><div class="empty-hint">${esc(e.message)}</div></div></div>`;
      return;
    }
    renderAll();
  }

  function renderAll() {
    const { year, month, selected, events } = state;
    const todayKey = dateKey(new Date());
    const first = new Date(year, month, 1);
    const offset = (first.getDay() + 6) % 7;
    const cells = [];
    for (let i = 0; i < 42; i++) {
      const d = new Date(year, month, 1 - offset + i);
      const key = dateKey(d);
      const dayEvents = events.filter((e) => eventDay(e) === key);
      const outside = d.getMonth() !== month ? ' outside' : '';
      const isToday = key === todayKey ? ' today' : '';
      const sel = key === selected ? ' selected' : '';
      const chips = dayEvents.slice(0, 3).map((e) => `
        <button type="button" class="cal-ev" data-eid="${esc(e.id)}" title="${esc(e.title)} ${esc(timeOf(e.start))}">
          <time>${esc(timeOf(e.start))}</time><span>${esc(e.title)}</span>
        </button>`).join('');
      const more = dayEvents.length > 3 ? `<div class="cal-more">还有 ${dayEvents.length - 3} 项</div>` : '';
      cells.push(`<div class="cal-cell${outside}${isToday}${sel}" data-date="${key}" role="button" tabindex="0">
        <div class="cal-daynum">${d.getDate()}</div>
        <div class="cal-events">${chips}${more}</div>
      </div>`);
    }

    const dayEvents = events
      .filter((e) => eventDay(e) === selected)
      .sort((a, b) => String(a.start).localeCompare(String(b.start)));
    const agenda = dayEvents.length ? dayEvents.map((e) => `
      <div class="cal-agenda-item" data-eid="${esc(e.id)}">
        <div class="cal-agenda-time">${esc(timeOf(e.start))} – ${esc(timeOf(e.end || e.start))}</div>
        <b>${esc(e.title)}</b>
        ${e.location ? `<div class="cal-agenda-loc">${esc(e.location)}</div>` : ''}
        ${e.description ? `<p>${esc(e.description)}</p>` : ''}
        <div class="cal-agenda-ops">
          <button type="button" class="btn tiny" data-act="edit" data-eid="${esc(e.id)}">${ICONS.edit}<span>编辑</span></button>
          <button type="button" class="btn tiny danger" data-act="del" data-eid="${esc(e.id)}">${ICONS.trash}</button>
        </div>
      </div>`).join('')
      : `<div class="cal-agenda-empty">这一天没有日程<br><small>点击右上角「新建日程」添加</small></div>`;

    root.innerHTML = `
      <div class="collab-page">
        <section class="page-head">
          <div><h2>日历</h2><p class="sub">${year} 年 ${month + 1} 月 · 与 CalDAV 共享同一份日历</p></div>
          <div class="head-ops">
            <button class="btn tiny" id="cal-prev" title="上个月">${ICONS.chevL}</button>
            <button class="btn tiny" id="cal-today">今天</button>
            <button class="btn tiny" id="cal-next" title="下个月">${ICONS.chevR}</button>
            <button class="btn primary" id="cal-new">${ICONS.plus}<span>新建日程</span></button>
          </div>
        </section>
        <div class="cal-layout">
          <div class="cal-card">
            <div class="cal-month">${year}年${month + 1}月</div>
            <div class="cal-week">${WEEK.map((w) => `<div>${w}</div>`).join('')}</div>
            <div class="cal-grid">${cells.join('')}</div>
          </div>
          <aside class="cal-side">
            <div class="cal-side-head"><b>${esc(dayLabel(selected))}</b>
              <button class="btn tiny" id="cal-day-new">${ICONS.plus}<span>添加</span></button></div>
            <div class="cal-agenda">${agenda}</div>
          </aside>
        </div>
      </div>`;

    root.querySelector('#cal-prev').addEventListener('click', () => shiftMonth(-1));
    root.querySelector('#cal-next').addEventListener('click', () => shiftMonth(1));
    root.querySelector('#cal-today').addEventListener('click', () => {
      const t = new Date();
      state.year = t.getFullYear(); state.month = t.getMonth(); state.selected = dateKey(t);
      renderAll();
    });
    const newEvent = (date) => openEventModal(null, { date }, ctx, load);
    root.querySelector('#cal-new').addEventListener('click', () => newEvent(state.selected));
    root.querySelector('#cal-day-new').addEventListener('click', () => newEvent(state.selected));

    root.querySelectorAll('.cal-cell').forEach((cell) => {
      const pick = () => { state.selected = cell.dataset.date; renderAll(); };
      cell.addEventListener('click', (e) => {
        if (e.target.closest('.cal-ev')) return;
        pick();
      });
      cell.addEventListener('keydown', (e) => {
        if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); pick(); }
      });
    });
    root.querySelectorAll('.cal-ev').forEach((btn) => {
      btn.addEventListener('click', (e) => {
        e.stopPropagation();
        const ev = state.events.find((x) => x.id === btn.dataset.eid);
        if (ev) openEventModal(ev, {}, ctx, load);
      });
    });
    root.querySelectorAll('button[data-act]').forEach((btn) => {
      btn.addEventListener('click', async () => {
        const ev = state.events.find((x) => x.id === btn.dataset.eid);
        if (!ev) return;
        if (btn.dataset.act === 'edit') {
          openEventModal(ev, {}, ctx, load);
          return;
        }
        if (!confirm(`确定删除日程「${ev.title}」？`)) return;
        btn.disabled = true;
        try {
          await ctx.api('/calendar/events/' + encodeURIComponent(ev.id), { method: 'DELETE' });
          ctx.toast('日程已删除');
          await load();
        } catch (e) { btn.disabled = false; ctx.toast(e.message || '删除失败', 'bad'); }
      });
    });
  }

  function shiftMonth(delta) {
    const d = new Date(state.year, state.month + delta, 1);
    state.year = d.getFullYear();
    state.month = d.getMonth();
    state.selected = dateKey(d);
    renderAll();
  }

  await load();
}
