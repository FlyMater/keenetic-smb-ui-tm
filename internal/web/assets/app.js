'use strict';

const $ = (id) => document.getElementById(id);
const state = { cfg: null, settingsReady: false, status: null, view: 'overview', timer: null, autorefresh: true };

document.addEventListener('click', (event) => {
  const button = event.target.closest('button:not(:disabled),a.btn');
  if (!button || button.classList.contains('button-pressed')) return;
  button.classList.add('button-pressed');
  setTimeout(() => button.classList.remove('button-pressed'), 120);
}, { capture: true });

// Which toolbar controls make sense on which page. "Обновить" only where data is
// live, "Применить" only where settings are written to smb.conf.
const TOOLBAR = {
  refresh: ['overview', 'shares', 'users'],
  apply: ['shares', 'settings'],
};

const VIEW_TITLES = {
  overview: 'Обзор', smb: 'SMB-сервер', shares: 'Общие диски', users: 'Пользователи',
  acl: 'Доступ к папкам', logs: 'Логи', settings: 'Настройки',
};

async function api(path, opts = {}) {
  const res = await fetch(path, {
    credentials: 'same-origin',
    ...opts,
    headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'keenetic-smb-ui', ...opts.headers },
  });
  if (res.status === 401) {
    showLogin('Сессия истекла, войдите заново');
    throw new Error('unauthorized');
  }
  const ct = res.headers.get('content-type') || '';
  if (!res.ok) {
    const detail = ct.includes('json') ? await res.json().catch(() => ({})) : {};
    const error = new Error(detail.error || `${res.status} ${res.statusText}`);
    error.field = detail.field;
    error.status = res.status;
    throw error;
  }
  return ct.includes('json') ? res.json() : res.text();
}

async function runButtonAction(buttons, message, progress, action) {
  if (buttons.some((button) => button.disabled)) return;
  buttons.forEach((button) => { button.disabled = true; });
  message.textContent = t(progress);
  try {
    await action();
  } catch (error) {
    message.textContent = t('Ошибка: ') + t(error.message);
  } finally {
    buttons.forEach((button) => { button.disabled = false; });
  }
}

function showLogin(msg) {
  $('login').classList.remove('hidden');
  $('login-msg').textContent = msg || '';
  clearInterval(state.timer);
}

async function doLogin(ev) {
  ev.preventDefault();
  const r = await fetch('/api/login', {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ user: $('login-user').value.trim(), pass: $('login-pass').value }),
  });
  const data = await r.json().catch(() => ({}));
  if (data.status === 'ok') {
    $('login').classList.add('hidden');
    startApp();
  } else {
    $('login-msg').textContent = 'Неверный логин или пароль';
  }
}

function show(view) {
  const backupLink = view === 'timemachine';
  if (backupLink) view = 'smb';
  if (view === 'stats') view = 'overview';
  if (!VIEW_TITLES[view]) view = 'overview';
  state.view = view;
  $('main').classList.toggle('main-overview', view === 'overview');
  if (location.hash !== '#' + view) history.replaceState(null, '', '#' + view);
  document.querySelectorAll('.nav').forEach((b) => b.classList.toggle('active', b.dataset.view === view));
  document.querySelectorAll('.view').forEach((s) => s.classList.toggle('active', s.id === `view-${view}`));
  $('title').textContent = VIEW_TITLES[view] || view;
  updateToolbar(view);
  if (view === 'logs') {
    loadLogs();
    updateLogDebug();
  }
  if (view === 'acl') loadAcl();
  if (view === 'smb') {
    restoreDiskFormatStatus();
    loadLocalDisks();
    if (backupLink) $('smb-disks').scrollIntoView();
  }
  if (view === 'smb') {
    loadSMBSettings();
    loadSMBConflicts();
  }
  if (view === 'settings' || view === 'shares' || view === 'users') fillForms();
  if (view !== 'logs' && view !== 'acl') refresh();
  refreshI18nSoon();
}

// Hide controls that do nothing on the current page.
function updateToolbar(view) {
  const has = (k) => (TOOLBAR[k] || []).includes(view);
  $('btn-refresh').classList.toggle('hidden', !has('refresh'));
  $('btn-apply').classList.toggle('hidden', !has('apply'));
}

function setAutoRefresh(on) {
  state.autorefresh = !!on;
  localStorage.setItem('ksmbui.autorefresh', on ? '1' : '0');
  clearInterval(state.timer);
  state.timer = null;
  if (on) state.timer = setInterval(refresh, 5000);
}

function currentView() {
  const v = (location.hash || '').replace('#', '');
  return v === 'timemachine' || v === 'stats' || VIEW_TITLES[v] ? v : null;
}


/* ── i18n: dictionary files live next to the config on the router ────────── */

const I18N = { code: 'ru', dict: {}, languages: [], dir: '' };
const i18nTextOrig = new WeakMap();
const i18nAttrOrig = new WeakMap();

function t(s) {
  return (I18N.dict && I18N.dict[s]) || s;
}

// applyI18n walks text nodes and a few attributes, always translating from the
// original value, so switching ru → en → ru is lossless.
function applyI18n(root) {
  const dict = I18N.dict || {};
  const scope = root || document.body;
  if (!scope) return;
  const walker = document.createTreeWalker(scope, NodeFilter.SHOW_TEXT, null);
  const nodes = [];
  while (walker.nextNode()) nodes.push(walker.currentNode);
  for (const n of nodes) {
    if (!n.nodeValue) continue;
    if (i18nTextOrig.has(n)) { /* keep original */ } else { i18nTextOrig.set(n, n.nodeValue); }
    const orig = i18nTextOrig.get(n);
    const key = orig.trim();
    if (!key) continue;
    const val = dict[key];
    if (val) {
      const lead = orig.match(/^\s*/)[0];
      const tail = orig.match(/\s*$/)[0];
      n.nodeValue = lead + val + tail;
    } else {
      n.nodeValue = orig;
    }
  }
  scope.querySelectorAll('[title],[placeholder],[aria-label]').forEach((el) => {
    let saved = i18nAttrOrig.get(el);
    if (!saved) { saved = {}; i18nAttrOrig.set(el, saved); }
    for (const attr of ['title', 'placeholder', 'aria-label']) {
      const cur = el.getAttribute(attr);
      if (cur === null) continue;
      if (!(attr in saved)) saved[attr] = cur;
      const orig = saved[attr];
      const val = dict[attr + '||' + orig.trim()];
      el.setAttribute(attr, val || orig);
    }
  });
}

function renderLangSwitchers() {
  const opts = (I18N.languages || []).map((l) => `<option value="${l.code}">${l.label}</option>`).join('');
  for (const id of ['lang', 'lang-settings']) {
    const el = $(id);
    if (!el) continue;
    el.innerHTML = opts;
    el.value = I18N.code;
    el.onchange = () => setLang(el.value);
  }
  const dir = $('lang-dir');
  if (dir && I18N.dir) dir.textContent = I18N.dir;
}

async function setLang(code) {
  I18N.code = code;
  localStorage.setItem('ksmbui.lang', code);
  try {
    const res = await fetch('/api/locales/' + code, { cache: 'no-store' });
    I18N.dict = res.ok ? await res.json() : {};
  } catch (e) {
    I18N.dict = {};
  }
  applyI18n(document.body);
  renderLangSwitchers();
  if (state.cfg || state.status) {
    fillForms();
    if (state.view === 'acl') loadAcl();
    if (state.view === 'logs') loadLogs();
    refresh();
  }
}

function refreshI18nSoon() { setTimeout(() => applyI18n(document.body), 60); }

async function initI18n() {
  let meta = { languages: [{ code: 'ru', label: 'Русский' }], default: 'ru', dir: '' };
  try {
    meta = await fetch('/api/locales', { cache: 'no-store' }).then((r) => r.json());
  } catch (e) { /* keep the built-in default */ }
  I18N.languages = meta.languages || [];
  I18N.dir = meta.dir || '';
  const saved = localStorage.getItem('ksmbui.lang');
  const nav = (navigator.language || 'ru').slice(0, 2).toLowerCase();
  let code = saved;
  if (!code || !I18N.languages.some((l) => l.code === code)) {
    code = I18N.languages.some((l) => l.code === nav) ? nav : (meta.default || 'ru');
  }
  await setLang(code);
}

function fmtBytes(n) {
  if (!n) return '0 B';
  const u = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
  let i = 0, v = n;
  while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
  return `${v.toFixed(v >= 100 ? 0 : 1)} ${u[i]}`;
}

function fmtUptime(sec) {
  const d = Math.floor(sec / 86400), h = Math.floor((sec % 86400) / 3600), m = Math.floor((sec % 3600) / 60);
  if (d > 0) return `${d}${t('д')} ${h}${t('ч')}`;
  return h > 0 ? `${h}${t('ч')} ${m}${t('м')}` : `${m}${t('м')}`;
}

function sparkline(el, series, max, color, unit) {
  const w = Math.max(el.clientWidth || 600, 200);
  const h = Math.max(el.clientHeight || 140, 80);
  el.setAttribute('viewBox', `0 0 ${w} ${h}`);
  const pad = { l: 34, r: 8, t: 10, b: 16 };
  if (!series.length) { el.innerHTML = ''; return; }
  const iw = w - pad.l - pad.r, ih = h - pad.t - pad.b;
  const step = iw / Math.max(series.length - 1, 1);
  const y = (v) => pad.t + ih - (Math.min(v, max) / max) * ih;
  const pts = series.map((v, i) => `${(pad.l + i * step).toFixed(1)},${y(v).toFixed(1)}`);
  const area = `${pad.l},${pad.t + ih} ${pts.join(' ')} ${pad.l + iw},${pad.t + ih}`;
  const grid = [0, 0.5, 1].map((f) => {
    const gy = pad.t + ih - f * ih;
    const label = (max * f).toFixed(max < 10 ? 1 : 0);
    return `<line class="grid" x1="${pad.l}" y1="${gy}" x2="${pad.l + iw}" y2="${gy}"/>` +
      `<text x="2" y="${gy + 3}">${label}</text>`;
  }).join('');
  const last = series[series.length - 1];
  el.innerHTML =
    `<defs><linearGradient id="g${el.id}" x1="0" y1="0" x2="0" y2="1">` +
    `<stop offset="0%" stop-color="${color}" stop-opacity=".35"/><stop offset="100%" stop-color="${color}" stop-opacity="0"/>` +
    `</linearGradient></defs>` + grid +
    `<polygon points="${area}" fill="url(#g${el.id})"/>` +
    `<polyline points="${pts.join(' ')}" fill="none" stroke="${color}" stroke-width="2"/>` +
    `<circle cx="${pad.l + (series.length - 1) * step}" cy="${y(last)}" r="3" fill="${color}"/>` +
    `<text x="${w - pad.r}" y="${pad.t + 9}" text-anchor="end">${last.toFixed(unit === '%' ? 0 : 1)}${unit || ''}</text>`;
}

const smartHealthLabels = new Map([
  ['ok', ['ok', 'В норме']],
  ['warning', ['warn', 'Внимание']],
  ['critical', ['err', 'Критично']],
]);
const smartReasons = new Map([
  ['smart_failed', 'Диск сообщил о критическом состоянии SMART'],
  ['threshold', 'Достигнут критический порог SMART'],
  ['past_threshold', 'Ранее был достигнут порог SMART'],
  ['media_errors', 'Обнаружены ошибки носителя'],
  ['reallocated_sectors', 'Обнаружены переназначенные секторы'],
  ['pending_sectors', 'Есть секторы, ожидающие переназначения'],
  ['uncorrectable_sectors', 'Обнаружены неисправимые секторы'],
]);

function formatTemperature(celsius) {
  return Number.isFinite(celsius) ? `${celsius} °C` : '—';
}

function smartHealthBadge(disk) {
  const label = smartHealthLabels.get(disk.smart_health);
  if (!label) return '—';
  const [color, text] = label;
  const pill = document.createElement('span');
  pill.className = 'pill ' + color;
  pill.textContent = text;
  const reason = smartReasons.get(disk.smart_reason);
  if (reason) pill.title = reason;
  return pill;
}

function renderOverviewDisks(disks, root, share) {
  const rows = $('ov-disks');
  rows.replaceChildren();
  if (!disks.length) {
    const cell = rows.insertRow().insertCell();
    cell.colSpan = 6;
    cell.className = 'hint';
    cell.textContent = 'нет данных';
    return;
  }
  for (const disk of disks) {
    const row = rows.insertRow();
    const name = row.insertCell();
    name.className = 'diskname';
    name.title = disk.path;
    name.textContent = disk.path === root
      ? t('Корень шары') + ' (' + share + ')'
      : disk.path.slice(disk.path.lastIndexOf('/') + 1);

    const used = row.insertCell();
    const usage = document.createElement('div');
    usage.className = 'diskrow';
    const bar = document.createElement('div');
    bar.className = 'diskbar';
    bar.setAttribute('aria-hidden', 'true');
    bar.appendChild(document.createElement('i')).style.width = disk.used_pc + '%';
    const percent = document.createElement('span');
    percent.className = 'pill ' + (disk.used_pc > 90 ? 'err' : disk.used_pc > 75 ? 'warn' : 'ok');
    percent.textContent = disk.used_pc + '%';
    usage.append(bar, fmtBytes(disk.used), percent);
    used.appendChild(usage);
    row.insertCell().textContent = fmtBytes(disk.free);
    row.insertCell().textContent = fmtBytes(disk.total);
    row.insertCell().textContent = formatTemperature(disk.temperature_c);
    row.insertCell().append(smartHealthBadge(disk));
  }
}

async function refresh() {
  try {
    const st = await api('/api/status');
    state.status = st;
    const s = st.stats;
    $('ver').textContent = 'v' + st.version;
    const running = st.service === 'running';
    $('srvdot').className = 'dot ' + (running ? 'ok' : 'err');
    $('srvtext').textContent = running ? 'SMB работает' : 'SMB остановлен';

    $('ov-service').textContent = running ? 'работает' : 'остановлен';
    $('ov-ip').textContent = st.smb_ip + ':445';
    $('ov-share').textContent = '\\\\' + st.smb_ip + '\\' + st.share;
    $('ov-root').textContent = st.root;
    $('ov-root').title = st.root;
    $('ov-sessions').textContent = s.sessions_available === false ? '—' : (s.sessions ?? '—');
    $('ov-net').innerHTML = `<span class="rx">↓ ${s.rx_kbps.toFixed(0)}</span> <span class="tx">↑ ${s.tx_kbps.toFixed(0)}</span> <small>КБ/с</small>`;

    const hist = s.history || [];
    const loadMax = Math.max(1, ...hist.map((p) => p.load1)) * 1.2;
    const netMax = Math.max(64, ...hist.map((p) => Math.max(p.rx_kbps, p.tx_kbps))) * 1.2;
    sparkline($('chart-load'), hist.map((p) => p.load1), loadMax, '#4ea1ff', '');
    sparkline($('chart-net'), hist.map((p) => p.rx_kbps), netMax, '#3ddc97', '');

    $('st-uptime').textContent = fmtUptime(s.uptime_sec);
    $('st-load').textContent = s.load.map((v) => v.toFixed(2)).join(' / ');
    $('st-mem').textContent = `${s.mem_used_pc.toFixed(0)}%`;
    $('st-membar').style.width = s.mem_used_pc + '%';
    $('st-cpu-temp').textContent = formatTemperature(s.cpu_temperature_c);

    renderOverviewDisks(s.disks || [], st.root, st.share);

    if (state.view === 'shares') renderRemoteStatus(st.remotes);
    applyI18n(document.body);
  } catch (e) {
    $('srvdot').className = 'dot err';
    $('srvtext').textContent = 'нет связи с API';
  }
}

function renderRemoteStatus(list) {
  const map = new Map((list || []).map((r) => [r.id, r]));
  document.querySelectorAll('#remotes tr').forEach((tr) => {
    const st = map.get(tr.dataset.id);
    const cell = tr.querySelector('.status');
    if (!cell) return;
    if (!st) { cell.innerHTML = '<span class="pill">—</span>'; return; }
    if (st.mounted) {
      cell.innerHTML = '<span class="pill ok">подключён</span>';
      cell.title = '';
      return;
    }
    // A missing mount is not fatal: the app retries every 30 seconds and mounts
    // the disk as soon as the host answers again.
    const retries = st.retries ? `, попыток: ${st.retries}` : '';
    cell.innerHTML = `<span class="pill warn" title="Автоматически переподключается каждые 30 секунд${retries ? ', ' + st.retries + ' неудачных попыток' : ''}">не смонтирован</span>`;
    cell.title = `${st.error || 'не смонтирован'}${retries}\nПовтор каждые 30 с — диск появится сам, когда хост снова ответит.`;
  });
}

function rowRemote(r = {}) {
  const tr = document.createElement('tr');
  tr.dataset.id = r.id || '';
  tr.innerHTML = `
    <td><input class="f-name" value="${r.name || ''}" placeholder="proxmox-24tb" autocomplete="off"></td>
    <td><input class="f-host" value="${r.host || ''}" placeholder="192.168.165.200" autocomplete="off" inputmode="decimal"></td>
    <td><input class="f-share" value="${r.share || ''}" placeholder="hddshare24tb-2" autocomplete="off"></td>
    <td><input class="f-sub" value="${r.subpath || ''}" placeholder="/путь/к_ресурсу" autocomplete="off" title="Подкаталог внутри шары (необязательно)"></td>
    <td><input class="f-user" value="${r.user || ''}" placeholder="admin" autocomplete="off" spellcheck="false"></td>
    <td><input class="f-pass" type="password" placeholder="пароль" autocomplete="new-password"></td>
    <td><input class="f-en" type="checkbox" ${r.enabled !== false ? 'checked' : ''}></td>
    <td><input class="f-ro" type="checkbox" ${r.readonly ? 'checked' : ''} title="только чтение"></td>
    <td class="status"><span class="pill">—</span></td>
    <td><button class="icon-btn" aria-label="Удалить диск" title="Удалить диск">✕</button></td>`;
  tr.querySelector('.icon-btn').onclick = () => {
    if (confirm('Удалить диск из шары?')) tr.remove();
  };
  return tr;
}

function collectRemotes() {
  return [...document.querySelectorAll('#remotes tr')].map((tr) => ({
    id: tr.dataset.id,
    name: tr.querySelector('.f-name').value.trim(),
    host: tr.querySelector('.f-host').value.trim(),
    share: tr.querySelector('.f-share').value.trim(),
    subpath: tr.querySelector('.f-sub').value.trim().replace(/^\/+|\/+$/g, ''),
    user: tr.querySelector('.f-user').value.trim(),
    password: tr.querySelector('.f-pass').value,
    enabled: tr.querySelector('.f-en').checked,
    readonly: tr.querySelector('.f-ro').checked,
  }));
}

function rowUser(u = {}) {
  const tr = document.createElement('tr');
  tr.dataset.id = u.name || '';
  tr.innerHTML = `
    <td><input class="f-name" value="${u.name || ''}" placeholder="admin" autocomplete="off" spellcheck="false"></td>
    <td><input class="f-pass" type="password" placeholder="без изменений" autocomplete="new-password"></td>
    <td><input class="f-ro" type="checkbox" title="Только чтение для этого пользователя: он сможет открывать и копировать файлы, но не записывать" ${u.readonly ? 'checked' : ''}></td>
    <td><input class="f-en" type="checkbox" ${u.enabled !== false ? 'checked' : ''}></td>
    <td><button class="icon-btn" aria-label="Удалить пользователя" title="Удалить пользователя">✕</button></td>`;
  tr.querySelector('.icon-btn').onclick = () => {
    if (confirm('Удалить пользователя из списка?')) tr.remove();
  };
  return tr;
}

function collectUsers() {
  return [...document.querySelectorAll('#users tr')].map((tr) => ({
    name: tr.querySelector('.f-name').value.trim(),
    password: tr.querySelector('.f-pass').value,
    readonly: tr.querySelector('.f-ro').checked,
    enabled: tr.querySelector('.f-en').checked,
  }));
}

const smbFields = {
  listen_ip: 'smb-ip', bind_device: 'smb-dev', ports: 'smb-ports', share_name: 'smb-share',
  server_string: 'smb-name', workgroup: 'smb-wg', min_protocol: 'smb-min', max_protocol: 'smb-max',
  enabled: 'smb-enabled', guest_ok: 'smb-guest', share_readonly: 'smb-sharero',
  auto_disable_entware_samba: 'smb-auto-disable-entware',
  force_user: 'smb-forceuser', extra_options: 'smb-extra',
};
const smbProtocols = ['SMB2', 'SMB2_02', 'SMB2_10', 'SMB3_00', 'SMB3_02', 'SMB3', 'SMB3_11'];
const smbSettingsEndpoint = '/api/smb/settings';
const smbConflictsEndpoint = '/api/smb/conflicts';
let smbConflictReport;
let smbConflictBusy = false;
let smbSettings;
let smbBusy = false;

function renderSMBConflicts(report, error) {
  smbConflictReport = report;
  const lines = (report?.listeners || []).map(({ address, port, owner }) =>
    t('Порт занят') + ' · ' + (address.includes(':') ? '[' + address + ']' : address) + ':' + port + ' · ' + t(owner));
  if (report?.autostart) lines.push(t('При запуске Entware его Samba может занять нужный порт.'));
  if (report?.reason) lines.push(t(report.reason));
  if (error) lines.push(t(error.message));
  $('smb-conflict-status').textContent = lines.join('\n') || t('Конфликтов портов SMB не обнаружено.');
  $('smb-resolve-conflict').classList.toggle('hidden', !report?.id);
}

async function loadSMBConflicts(useDraft = false) {
  if (smbConflictBusy) return;
  smbConflictBusy = true;
  $('smb-check-conflicts').disabled = $('smb-resolve-conflict').disabled = true;
  try {
    const query = useDraft ? '?' + new URLSearchParams({ ip: $('smb-ip').value.trim(), ports: $('smb-ports').value.trim() }) : '';
    renderSMBConflicts(await api(smbConflictsEndpoint + query));
  } catch (error) {
    renderSMBConflicts(undefined, error);
  } finally {
    smbConflictBusy = false;
    $('smb-check-conflicts').disabled = $('smb-resolve-conflict').disabled = false;
  }
}

async function resolveSMBConflict() {
  if (smbConflictBusy || !smbConflictReport?.id) return;
  if (!window.confirm(t('Остановить отдельную Samba Entware и отключить её автозапуск?'))) return;
  smbConflictBusy = true;
  $('smb-check-conflicts').disabled = $('smb-resolve-conflict').disabled = true;
  try {
    renderSMBConflicts(await api(smbConflictsEndpoint + '/resolve', {
      method: 'POST', body: JSON.stringify({ id: smbConflictReport.id }),
    }));
  } catch (error) {
    renderSMBConflicts(undefined, error);
  } finally {
    smbConflictBusy = false;
    $('smb-check-conflicts').disabled = $('smb-resolve-conflict').disabled = false;
  }
}

function renderSMBSettings(report) {
  smbSettings = report;
  for (const [key, id] of Object.entries(smbFields)) {
    const control = $(id);
    const value = report.settings[key];
    if (control.type === 'checkbox') control.checked = value;
    else if (key === 'extra_options') control.value = (value || []).join('\n');
    else {
      if (control.tagName === 'SELECT') {
        const protocols = smbProtocols.includes(value) ? smbProtocols : [value, ...smbProtocols];
        control.replaceChildren(...protocols.map((protocol) => new Option(protocol, protocol)));
      }
      control.value = value;
    }
    control.disabled = report.readonly || !!report.locked[key];
    control.removeAttribute('aria-invalid');
  }
  $('smb-path').value = report.share_path;
  for (const [id, reason] of [
    ['smb-enabled-lock', report.locked.enabled],
    ['smb-network-lock', report.locked.listen_ip],
  ]) {
    $(id).classList.toggle('hidden', !reason);
    $(id).textContent = reason ? t(reason) : '';
  }
  $('smb-acl-lock').classList.toggle('hidden', !report.locked.share_readonly);
  $('smb-acl-reason').textContent = report.locked.share_readonly ? t(report.locked.share_readonly) : '';
  for (const id of ['smb-save', 'smb-start', 'smb-stop', 'smb-restart']) $(id).disabled = report.readonly;
}

async function loadSMBSettings() {
  if (smbBusy || $('smb-start').disabled && !smbSettings?.readonly) return;
  try {
    const report = await api(smbSettingsEndpoint);
    if (state.view === 'smb' && !smbBusy) renderSMBSettings(report);
  } catch (error) {
    if (state.view === 'smb') $('smb-msg').textContent = t('Не удалось загрузить настройки') + ' — ' + error.message;
  }
}

function collectSMBPatch() {
  const patch = {};
  for (const [key, id] of Object.entries(smbFields)) {
    const control = $(id);
    if (control.disabled) continue;
    let value = control.type === 'checkbox' ? control.checked : control.value.trim();
    const previous = smbSettings.settings[key];
    if (key === 'extra_options') {
      if (value === (previous || []).join('\n').trim()) continue;
      value = value.split(/\r?\n/).map((line) => line.trim()).filter(Boolean);
    }
    if (value !== previous) patch[key] = value;
  }
  return patch;
}

async function saveSMBSettings(event) {
  event.preventDefault();
  if (smbBusy || !smbSettings || smbSettings.readonly || $('smb-start').disabled) return;
  const form = $('smb-settings-form');
  const patch = collectSMBPatch();
  if (!Object.keys(patch).length) return;
  for (const id of Object.values(smbFields)) $(id).removeAttribute('aria-invalid');
  const actions = ['smb-save', 'smb-start', 'smb-stop', 'smb-restart'];
  smbBusy = form.inert = true;
  actions.forEach((id) => { $(id).disabled = true; });
  $('smb-msg').textContent = t('Сохраняю настройки SMB…');
  let invalid;
  try {
    renderSMBSettings(await api(smbSettingsEndpoint, { method: 'PATCH', body: JSON.stringify(patch) }));
    state.cfg = null;
    $('smb-msg').textContent = t('Настройки SMB применены.');
    await loadLocalDisks(true);
    refresh();
  } catch (error) {
    $('smb-msg').textContent = t('Ошибка: ') + t(error.message);
    if (error.status === 409) await loadSMBConflicts(true);
    if (Object.keys(patch).some((key) => $('smb-advanced').contains($(smbFields[key])))) {
      $('smb-advanced').open = true;
    }
    if (Object.hasOwn(smbFields, error.field)) {
      invalid = $(smbFields[error.field]);
      if ($('smb-advanced').contains(invalid)) $('smb-advanced').open = true;
      invalid.setAttribute('aria-invalid', 'true');
    }
  } finally {
    smbBusy = form.inert = false;
    actions.forEach((id) => { $(id).disabled = smbSettings.readonly; });
    invalid?.focus();
  }
}

async function fillForms() {
  const view = state.view;
  const message = view === 'settings' ? $('cfg-msg') : null;
  const actionPending = () => view === 'settings' && $('cfg-save').disabled;
  if (actionPending()) return;
  if (message && !state.cfg) message.textContent = t('Загрузка настроек…');
  try {
    if (!state.cfg) state.cfg = await api('/api/config');
  } catch (error) {
    if (message && view === state.view) {
      message.textContent = t('Не удалось загрузить настройки') + ' — ' + error.message;
    }
    return;
  }
  if (view !== state.view || actionPending()) return;
  if (message) message.textContent = '';
  const c = state.cfg;
  if (state.view === 'shares') {
    const body = $('remotes');
    body.innerHTML = '';
    if (!(c.remotes || []).length) {
      body.innerHTML = '<tr><td colspan="9" class="hint">Дисков пока нет — нажмите «Добавить диск», укажите хост, шару и логин.</td></tr>';
    }
    (c.remotes || []).forEach((r) => body.appendChild(rowRemote(r)));
  }
  if (state.view === 'users') {
    const body = $('users');
    body.innerHTML = '';
    if (!(c.smb.users || []).length) {
      body.innerHTML = '<tr><td colspan="5" class="hint">Пользователей нет — добавьте вручную или импортируйте из роутера.</td></tr>';
    }
    (c.smb.users || []).forEach((u) => body.appendChild(rowUser(u)));
  }
  if (state.view === 'settings') {
    $('web-listen').value = c.web.listen;
    $('web-user').value = c.web.user;
    $('web-ro').checked = !!c.web.readonly;
    $('st-interval').value = c.stats.interval_sec;
    $('st-len').value = c.stats.history_len;
    state.settingsReady = true;
  }
}

async function saveSettings() {
  const settings = {
    web: {
      listen: $('web-listen').value.trim(),
      user: $('web-user').value.trim(),
      password: $('web-pass').value,
      readonly: $('web-ro').checked,
    },
    stats: {
      interval_sec: Number($('st-interval').value) || 5,
      history_len: Number($('st-len').value) || 120,
    },
  };
  await api('/api/settings', { method: 'POST', body: JSON.stringify(settings) });
  $('web-pass').value = '';
  state.cfg = null;
  $('cfg-msg').textContent = t('Сохранено.');
}

async function startApp() {
  document.querySelectorAll('.nav').forEach((b) => (b.onclick = () => show(b.dataset.view)));
  $('btn-logout').onclick = async () => {
    try { await fetch('/api/logout', { method: 'POST', credentials: 'same-origin' }); } catch (e) { /* ignore */ }
    location.reload();
  };
  $('btn-refresh').onclick = () => refresh();
  $('btn-apply').onclick = async () => {
    try { const r = await api('/api/remotes/apply', { method: 'POST' }); console.log(r); } catch (e) { alert(e.message); }
    refresh();
  };
  // auto-refresh switch: remembers the choice between visits
  const saved = localStorage.getItem('ksmbui.autorefresh');
  state.autorefresh = saved === null ? true : saved === '1';
  const box = $('autorefresh');
  if (box) {
    box.checked = state.autorefresh;
    box.onchange = () => setAutoRefresh(box.checked);
  }
  window.addEventListener('hashchange', () => {
    const view = currentView();
    if (view && view !== state.view) show(view);
  });
  $('remote-add').onclick = () => $('remotes').appendChild(rowRemote());
  $('user-add').onclick = () => $('users').appendChild(rowUser());
  $('acl-mkdir').onclick = async () => {
    const name = prompt('Название новой папки в «' + aclPathLabel(aclState.selected) + '»:');
    if (name === null) return;
    try {
      await api('/api/fs/mkdir', { method: 'POST', body: JSON.stringify({ path: aclState.selected, name: name.trim() }) });
      aclState.entries.delete(aclState.selected);
      await aclLoadDir(aclState.selected);
      aclRenderTree();
      $('acl-msg').textContent = 'Папка создана.';
    } catch (e) { $('acl-msg').textContent = 'Не удалось создать папку: ' + e.message; }
  };
  $('acl-perms').onclick = () => {
    const panel = $('acl-perms-panel');
    panel.hidden = !panel.hidden;
    $('acl-perms').classList.toggle('kbtn--active', !panel.hidden);
    aclSyncPanel();
    if (!panel.hidden) aclRenderPerms();
  };
  $('acl-refresh').onclick = async () => {
    aclState.entries.clear();
    aclState.expanded.clear();
    aclState.expanded.add('');
    await aclLoadDir('');
    aclRenderTree();
  };
  $('acl-save').onclick = async () => {
    try {
      const folders = [...aclState.folders.values()].map((f) => ({
        id: f.id || '', path: f.path || '', name: f.name || '',
        enabled: f.enabled !== false, rules: f.rules || [],
      }));
      const r = await api('/api/folders', { method: 'POST', body: JSON.stringify({ folders }) });
      aclState.dirty = false;
      $('acl-save').disabled = true;
      await loadAcl(true);
      $('acl-msg').textContent = r.warning ? ('Сохранено с предупреждением: ' + r.warning) : 'Права сохранены, Samba перезапущена.';
    } catch (e) { $('acl-msg').textContent = 'Ошибка: ' + e.message; }
  };
  $('users-import').onclick = async () => {
    const msg = $('users-msg');
    try {
      const r = await api('/api/ndms/users');
      if (!r.available) { msg.textContent = 'NDMS CLI недоступен на этом устройстве'; return; }
      if (r.error) { msg.textContent = 'Ошибка NDMS: ' + r.error; return; }
      const have = new Set([...document.querySelectorAll('#users tr .f-name')].map((i) => i.value.trim()));
      let added = 0;
      for (const u of r.users || []) {
        if (have.has(u.name)) continue;
        $('users').appendChild(rowUser({ name: u.name, enabled: true, readonly: !!u.readonly }));
        added++;
      }
      msg.textContent = added
        ? `Добавлено из роутера: ${added}. Задайте пароли и нажмите «Сохранить».`
        : 'Все пользователи роутера уже добавлены';
    } catch (e) {
      msg.textContent = 'Ошибка: ' + e.message;
    }
  };
  $('remotes-save').onclick = async () => {
    await api('/api/remotes', { method: 'POST', body: JSON.stringify({ remotes: collectRemotes() }) });
    state.cfg = null; fillForms(); refresh();
  };
  const usersSave = $('users-save');
  usersSave.onclick = () => runButtonAction([usersSave], $('users-msg'), 'Сохраняю пользователей…', async () => {
    const result = await api('/api/users', { method: 'POST', body: JSON.stringify(collectUsers()) });
    state.cfg = null;
    fillForms();
    refresh();
    $('users-msg').textContent = result.warning ? t(result.warning) : t('Пользователи сохранены.');
  });
  const settingsSave = $('cfg-save');
  settingsSave.onclick = () => {
    if (!state.settingsReady) return;
    return runButtonAction([settingsSave], $('cfg-msg'), 'Сохраняю настройки…', saveSettings);
  };
  const requestUpdate = async (install) => {
    let installing = false;
    $('upd-check').disabled = $('upd-install').disabled = true;
    $('upd-msg').textContent = t(install ? 'Загрузка пакета обновления…' : 'Проверяю обновления…');
    try {
      const result = await api('/api/update', { method: install ? 'POST' : 'GET' });
      const info = install ? result.info : result;
      if (info?.repository) $('upd-source').textContent = info.repository;
      installing = result.status === 'installing';
      if (installing) {
        $('upd-msg').textContent = t('Пакет передан opkg. Страница перезагрузится через 20 секунд…');
        setTimeout(() => location.reload(), 20000);
      } else if (result.error || info?.error) {
        $('upd-msg').textContent = t(result.error || info.error);
      } else if (info?.newer) {
        $('upd-msg').textContent = t('Доступна новая версия %s').replace('%s', info.latest);
      } else {
        $('upd-msg').textContent = t('Обновлений нет');
      }
    } catch (e) {
      $('upd-msg').textContent = e.message;
    } finally {
      if (!installing) $('upd-check').disabled = $('upd-install').disabled = false;
    }
  };
  $('upd-check').onclick = () => requestUpdate(false);
  $('upd-install').onclick = () => requestUpdate(true);
  const serviceActions = [
    ['smb-start', 'start', 'Запускаю Samba…', 'Samba запущена.'],
    ['smb-stop', 'stop', 'Останавливаю Samba…', 'Samba остановлена.'],
    ['smb-restart', 'restart', 'Перезапускаю Samba…', 'Samba перезапущена.'],
  ];
  const serviceButtons = serviceActions.map(([id]) => $(id));
  const serviceMessage = $('smb-msg');
  $('smb-settings-form').onsubmit = saveSMBSettings;
  $('smb-check-conflicts').onclick = () => loadSMBConflicts(true);
  $('smb-resolve-conflict').onclick = resolveSMBConflict;
  for (const [id, action, progress, success] of serviceActions) {
    $(id).onclick = () => runButtonAction(serviceButtons, serviceMessage, progress, async () => {
      try {
        const result = await api(`/api/service?action=${action}`, { method: 'POST' });
        if (result.error) throw new Error(result.error);
        if (action !== 'stop' && result.service === 'disabled') throw new Error('Сервер SMB отключён в настройках.');
        if (action !== 'stop' && result.service !== 'running') throw new Error('Samba не запустилась.');
        serviceMessage.textContent = t(success);
      } finally {
        refresh();
        if (action !== 'stop') loadSMBConflicts();
      }
    });
  }
  $('smb-preview').onclick = async () => {
    const txt = await api('/api/config/raw');
    $('smb-conf').textContent = txt;
    $('smb-conf').classList.toggle('hidden');
  };
  $('btn-apply').onclick = async () => {
    try { await api('/api/remotes/apply', { method: 'POST' }); } catch (e) { /* показать ниже */ }
    refresh();
  };
  await refresh();
  show(currentView() || 'overview');
  setAutoRefresh(state.autorefresh);
}

/* ── «Файлы и папки»: права на папки в стиле Keenetic ─────────────────── */

const ACL_LEVELS = [
  ['rw', 'Чтение и запись'],
  ['ro', 'Только чтение'],
  ['none', 'Доступ запрещен'],
];

const ICON = {
  chevron: '<svg viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4.5 2.5 8 6l-3.5 3.5"/></svg>',
  folder: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linejoin="round" aria-hidden="true"><path d="M1.5 4.5A1.5 1.5 0 0 1 3 3h3l1.4 1.5H13A1.5 1.5 0 0 1 14.5 6v6A1.5 1.5 0 0 1 13 13.5H3A1.5 1.5 0 0 1 1.5 12z"/></svg>',
};

const aclState = {
  users: [],
  folders: new Map(),   // path → {id,path,name,enabled,rules[]}
  share: '',
  selected: '',
  expanded: new Set(['']),
  entries: new Map(),   // path → entries[]
  sizes: new Map(),     // path → formatted size
  pending: new Set(),
  dirty: false,
  loaded: false,
};

function aclPathLabel(p) {
  if (!p) return aclState.share || 'шара';
  const parts = p.split('/');
  return parts[parts.length - 1];
}

function aclFolder(p) {
  return aclState.folders.get(p) || null;
}

function aclRuleFor(p, user) {
  const f = aclFolder(p);
  if (!f) return null;
  return (f.rules || []).find((r) => (r.user || '').toLowerCase() === user.toLowerCase()) || null;
}

// aclEffective repeats the server-side inheritance: an explicit rule on the
// folder wins, otherwise the nearest ancestor rule with inherit applies.
function aclEffective(p, user) {
  const own = aclRuleFor(p, user);
  if (own) return own.access || 'none';
  let cur = p;
  while (cur !== '') {
    const cut = cur.lastIndexOf('/');
    cur = cut < 0 ? '' : cur.slice(0, cut);
    const r = aclRuleFor(cur, user);
    if (r && r.inherit !== false) return r.access || 'none';
  }
  return 'none';
}

function aclSetAccess(p, user, access) {
  let f = aclFolder(p);
  if (!f) {
    f = { id: '', path: p, name: '', enabled: true, rules: [] };
    aclState.folders.set(p, f);
  }
  f.rules = f.rules || [];
  const i = f.rules.findIndex((r) => (r.user || '').toLowerCase() === user.toLowerCase());
  const rule = { user, access, inherit: true };
  if (i >= 0) f.rules[i] = rule; else f.rules.push(rule);
  aclState.dirty = true;
  $('acl-save').disabled = false;
  $('acl-msg').textContent = 'Есть несохранённые изменения';
}

async function aclLoadDir(p) {
  if (aclState.entries.has(p)) return aclState.entries.get(p);
  const data = await api('/api/fs?path=' + encodeURIComponent(p || ''));
  if (data.share) aclState.share = data.share;
  aclState.entries.set(p, data.entries || []);
  return aclState.entries.get(p);
}

function aclFormatSize(bytes) {
  if (bytes === null || bytes === undefined || bytes < 0) return '—';
  const units = ['Б', 'КБ', 'МБ', 'ГБ', 'ТБ'];
  let v = bytes;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i += 1; }
  const num = v >= 10 || i === 0 ? Math.round(v) : Math.round(v * 10) / 10;
  return String(num).replace('.', ',') + ' ' + units[i];
}

function aclShareLabel() {
  const st = state.status || {};
  if (st.smb_ip && st.share) return '\\\\' + st.smb_ip + '\\' + st.share;
  return aclState.share || '';
}

function aclRenderTree() {
  const tree = $('acl-tree');
  tree.innerHTML = '';
  const rootEntries = aclState.entries.get('') || [];
  aclNode(tree, { path: '', name: aclState.share || 'шара', dir: true, hasChildren: rootEntries.some((e) => e.dir), size: -1 }, 0, true);
  const walk = (parent, depth) => {
    for (const e of aclState.entries.get(parent) || []) {
      if (!e.dir) continue;
      aclNode(tree, e, depth, false);
      if (aclState.expanded.has(e.path)) walk(e.path, depth + 1);
    }
  };
  if (aclState.expanded.has('')) walk('', 1);
  $('acl-share').textContent = aclShareLabel();
}

function aclNode(tree, e, depth, isRoot) {
  const expanded = aclState.expanded.has(e.path);
  const row = document.createElement('div');
  row.className = 'kfm-node' + (aclState.selected === e.path ? ' kfm-node--active' : '');
  row.dataset.path = e.path;
  row.setAttribute('role', 'treeitem');
  row.setAttribute('aria-expanded', expanded ? 'true' : 'false');
  const hasChev = isRoot || e.hasChildren;
  row.innerHTML =
    '<div class="kfm-node__main" style="--depth:' + (isRoot ? 0 : depth) + '">' +
      '<span class="kfm-chev' + (hasChev ? '' : ' kfm-chev--none') + '" data-chev>' + ICON.chevron + '</span>' +
      '<span class="kfm-type">' + ICON.folder + '</span>' +
      '<span class="kfm-name"></span>' +
    '</div>' +
    '<span class="kfm-size" data-size></span>';
  row.querySelector('.kfm-name').textContent = e.name;
  const chev = row.querySelector('[data-chev]');
  if (expanded) chev.classList.add('kfm-chev--open');
  const sizeEl = row.querySelector('[data-size]');
  if (isRoot) {
    sizeEl.textContent = '';
  } else if (e.remote) {
    sizeEl.textContent = '—';
    sizeEl.title = 'Сетевой диск: размер не подсчитывается';
  } else if (typeof e.size === 'number' && e.size >= 0) {
    sizeEl.textContent = aclFormatSize(e.size);
  } else if (aclState.sizes.has(e.path)) {
    sizeEl.textContent = aclState.sizes.get(e.path);
  } else {
    sizeEl.textContent = '…';
    aclRequestSize(e.path, sizeEl);
  }
  row.onclick = () => aclSelectPath(e.path);
  chev.onclick = async (ev) => {
    ev.stopPropagation();
    if (!hasChev) return;
    if (aclState.expanded.has(e.path)) {
      aclState.expanded.delete(e.path);
    } else {
      aclState.expanded.add(e.path);
      try { await aclLoadDir(e.path); } catch (err) { $('acl-msg').textContent = 'Ошибка: ' + err.message; }
    }
    aclRenderTree();
  };
  tree.appendChild(row);
}

async function aclRequestSize(p, el) {
  if (aclState.pending.has(p)) return;
  if (aclState.sizes.has(p)) { el.textContent = aclState.sizes.get(p); return; }
  aclState.pending.add(p);
  try {
    const st = await api('/api/fs/size?path=' + encodeURIComponent(p));
    if (st.ready) {
      const txt = (st.partial ? '≈ ' : '') + aclFormatSize(st.bytes);
      aclState.sizes.set(p, txt);
      if (el.isConnected) el.textContent = txt;
      aclState.pending.delete(p);
    } else {
      aclState.pending.delete(p);
      setTimeout(() => { if (el.isConnected) aclRequestSize(p, el); }, 1500);
    }
  } catch (err) {
    aclState.pending.delete(p);
    if (el.isConnected) el.textContent = '—';
  }
}

function aclSyncPanel() {
  const body = document.querySelector('#view-acl .kfm-body');
  const panel = $('acl-perms-panel');
  if (body && panel) body.classList.toggle('kfm-body--perms', !panel.hidden);
}

function aclSelectPath(p) {
  aclState.selected = p;
  $('acl-perms').disabled = false;
  aclRenderTree();
  if (!$('acl-perms-panel').hidden) aclRenderPerms();
}

function aclRenderPerms() {
  const box = $('acl-users');
  box.innerHTML = '';
  if (!aclState.users.length) {
    box.innerHTML = '<div class="kfm-empty">Нет пользователей SMB — добавьте их в разделе «Пользователи».</div>';
    return;
  }
  const p = aclState.selected;
  for (const u of aclState.users) {
    const row = document.createElement('div');
    row.className = 'kfm-perm';
    const user = document.createElement('div');
    user.className = 'kfm-perm__user';
    user.textContent = u;
    user.title = u;
    const wrap = document.createElement('div');
    wrap.className = 'kfm-select';
    const sel = document.createElement('select');
    sel.setAttribute('aria-label', 'Доступ ' + u + ' к папке ' + aclPathLabel(p));
    const cur = aclEffective(p, u);
    for (const [v, label] of ACL_LEVELS) {
      const o = document.createElement('option');
      o.value = v;
      o.textContent = label;
      o.selected = v === cur;
      sel.appendChild(o);
    }
    sel.onchange = () => aclSetAccess(p, u, sel.value);
    wrap.appendChild(sel);
    row.appendChild(user);
    row.appendChild(wrap);
    box.appendChild(row);
  }
}

async function loadAcl(force) {
  if (aclState.loaded && !force) {
    aclRenderTree();
    return;
  }
  const msg = $('acl-msg');
  try {
    const data = await api('/api/folders');
    aclState.users = data.users || [];
    aclState.folders.clear();
    for (const f of data.folders || []) aclState.folders.set(f.path || '', f);
    aclState.entries.clear();
    aclState.sizes.clear();
    aclState.expanded.clear();
    aclState.expanded.add('');
    await aclLoadDir('');
    aclState.loaded = true;
    aclState.dirty = false;
    $('acl-save').disabled = true;
    aclRenderTree();
    if (!$('acl-perms-panel').hidden) aclRenderPerms();
    aclSyncPanel();
    if (force) msg.textContent = '';
  } catch (e) {
    msg.textContent = 'Ошибка: ' + e.message;
  }
}

async function loadLogs() {
  try {
    $('logs').textContent = await api('/api/logs');
  } catch (e) {
    $('logs').textContent = 'Лог недоступен: ' + e.message;
  }
}

let logDebugSettings;
let logDebugBusy = false;

async function updateLogDebug(enabled) {
  if (logDebugBusy) return;
  const control = $('logs-debug');
  const message = $('logs-debug-msg');
  logDebugBusy = true;
  control.disabled = true;
  message.textContent = '';
  try {
    logDebugSettings = enabled === undefined
      ? await api('/api/logs/debug')
      : await api('/api/logs/debug', { method: 'PATCH', body: JSON.stringify({ enabled }) });
    if (enabled !== undefined) loadLogs();
  } catch (error) {
    if (enabled === undefined) logDebugSettings = undefined;
    message.textContent = t('Ошибка: ') + t(error.message);
  } finally {
    control.checked = logDebugSettings?.enabled ?? false;
    control.disabled = !logDebugSettings || logDebugSettings.readonly;
    logDebugBusy = false;
  }
}

async function boot() {
  $('login-form').addEventListener('submit', doLogin);
  $('logs-debug').addEventListener('change', (event) => updateLogDebug(event.target.checked));
  await initI18n();
  try {
    const s = await fetch('/api/session', { credentials: 'same-origin' }).then((r) => r.json());
    if (s.authenticated) {
      $('login').classList.add('hidden');
      startApp();
    } else {
      showLogin();
    }
  } catch (e) {
    showLogin('Панель недоступна');
  }
}

boot();
