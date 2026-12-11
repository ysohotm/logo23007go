var THEME_KEY = 'logo23007_theme';

function getThemePref() {
  try {
    const t = localStorage.getItem(THEME_KEY);
    return t === 'light' || t === 'dark' ? t : 'auto';
  } catch (_) { return 'auto'; }
}

function applyTheme(pref) {
  const root = document.documentElement;
  if (pref === 'light' || pref === 'dark') root.setAttribute('data-theme', pref);
  else root.removeAttribute('data-theme');
}

applyTheme(getThemePref());

function $(id) { return document.getElementById(id); }

function toast(msg, ok) {
  let box = $('toast');
  if (!box) {
    box = document.createElement('div');
    box.id = 'toast';
    box.setAttribute('role', 'status');
    box.setAttribute('aria-live', 'polite');
    document.body.appendChild(box);
  }
  const el = document.createElement('div');
  el.className = 'toast ' + (ok ? 'ok' : 'err');
  const icon = document.createElement('span');
  icon.className = 'ti';
  icon.textContent = ok ? '✓' : '!';
  const text = document.createElement('span');
  text.textContent = msg;
  el.append(icon, text);
  const close = () => { el.classList.add('out'); setTimeout(() => el.remove(), 300); };
  el.onclick = close;
  box.appendChild(el);
  while (box.children.length > 4) box.firstChild.remove();
  setTimeout(close, ok ? 3200 : 5000);
}

function getToken() { return ''; }
function setToken(_t) {}
function clearToken() {}

var apiPending = 0;
var apiBarTimer = null;

function loadbar(delta) {
  apiPending = Math.max(0, apiPending + delta);
  let bar = $('loadbar');
  if (!bar && document.body) {
    bar = document.createElement('div');
    bar.id = 'loadbar';
    document.body.appendChild(bar);
  }
  if (!bar) return;
  if (apiPending > 0) {
    if (!apiBarTimer) apiBarTimer = setTimeout(() => { if (apiPending > 0) bar.classList.add('on'); }, 250);
  } else {
    clearTimeout(apiBarTimer);
    apiBarTimer = null;
    bar.classList.remove('on');
  }
}

async function api(method, path, body) {
  const opts = {
    method,
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' }
  };
  if (body !== undefined) opts.body = JSON.stringify(body);
  loadbar(1);
  let res;
  try {
    res = await fetch(path, opts);
  } catch (e) {
    loadbar(-1);
    throw new Error('网络错误：' + (e && e.message ? e.message : e));
  }
  let data = null;
  try { data = await res.json(); } catch (_) {}
  loadbar(-1);
  if (res.status === 401 && !path.startsWith('/api/auth/')) {
    location.href = './';
    throw new Error('unauthorized');
  }
  if (!res.ok) throw new Error((data && data.error) || ('HTTP ' + res.status));
  return data;
}

function escapeHtml(s) {
  return String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
  })[c]);
}

function fmtTime(s) {
  if (!s || String(s).startsWith('0001')) return '-';
  const d = new Date(s);
  if (isNaN(d)) return String(s);
  return d.toLocaleString('zh-CN', { hour12: false, timeZone: 'Asia/Shanghai' });
}

function fmtNum(x) { return Number(x || 0).toLocaleString('zh-CN'); }

var ICONS = {
  shield: '<path d="M12 3l7 3v6c0 4.4-3 7.6-7 9-4-1.4-7-4.6-7-9V6l7-3z"/><path d="M9 12l2 2 4-4"/>',
  ban: '<circle cx="12" cy="12" r="9"/><path d="M5.7 5.7l12.6 12.6"/>',
  chart: '<path d="M3 20h18"/><path d="M7 16v-5"/><path d="M12 16V6"/><path d="M17 16v-8"/>',
  pulse: '<path d="M3 12h4l3-8 4 16 3-8h4"/>',
  image: '<rect x="3" y="4" width="18" height="16" rx="3"/><circle cx="9" cy="10" r="2"/><path d="M21 16l-5-5-9 9"/>',
  user: '<circle cx="12" cy="8" r="4"/><path d="M4 21c0-4 3.6-6 8-6s8 2 8 6"/>',
  logout: '<path d="M15 4h3a2 2 0 012 2v12a2 2 0 01-2 2h-3"/><path d="M10 17l5-5-5-5"/><path d="M15 12H3"/>',
  sun: '<circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4"/>',
  moon: '<path d="M21 12.8A9 9 0 1111.2 3a7 7 0 009.8 9.8z"/>',
  auto: '<rect x="3" y="4" width="18" height="12" rx="2"/><path d="M8 20h8M12 16v4"/>'
};

function svgIcon(name) { return `<svg viewBox="0 0 24 24" aria-hidden="true">${ICONS[name] || ''}</svg>`; }

var THEME_META = {
  auto: { icon: 'auto', label: '跟随系统' },
  light: { icon: 'sun', label: '浅色' },
  dark: { icon: 'moon', label: '深色' }
};

function themeButton(extraClass) {
  const btn = document.createElement('button');
  btn.type = 'button';
  btn.className = 'icon-btn' + (extraClass ? ' ' + extraClass : '');
  const paint = () => {
    const m = THEME_META[getThemePref()];
    btn.innerHTML = svgIcon(m.icon);
    btn.title = '主题：' + m.label + '（点击切换）';
    btn.setAttribute('aria-label', btn.title);
  };
  btn.onclick = () => {
    const order = ['auto', 'light', 'dark'];
    const next = order[(order.indexOf(getThemePref()) + 1) % order.length];
    try {
      if (next === 'auto') localStorage.removeItem(THEME_KEY);
      else localStorage.setItem(THEME_KEY, next);
    } catch (_) {}
    applyTheme(next);
    paint();
    toast('主题：' + THEME_META[next].label, true);
  };
  paint();
  return btn;
}

const NAV_ITEMS = [
  { href: 'ipguard.html', label: '访问限制', icon: 'shield' },
  { href: 'blocked.html', label: '拦截记录', icon: 'ban' },
  { href: 'traffic.html', label: '访问分析', icon: 'chart' },
  { href: 'system.html', label: '系统', icon: 'pulse' },
  { href: 'covers.html', label: '封面图片池', icon: 'image' },
  { href: 'account.html', label: '账号', icon: 'user' }
];

function renderNav(active) {
  const el = $('nav');
  if (!el) return;
  el.innerHTML =
    '<a class="brand" href="ipguard.html"><span class="brand-mark">L</span>' +
    '<span class="brand-text"><span class="brand-name">logo23007</span><span class="brand-sub">图床后台</span></span></a>' +
    '<div class="nav-links">' +
    NAV_ITEMS.map((it) => `<a class="${it.href === active ? 'active' : ''}" href="${it.href}"${it.href === active ? ' aria-current="page"' : ''}>${svgIcon(it.icon)}<span>${it.label}</span></a>`).join('') +
    '</div>' +
    `<div class="nav-actions"><a href="#" id="navLogout" title="退出登录">${svgIcon('logout')}<span class="lbl">退出</span></a></div>`;
  el.querySelector('.nav-actions').prepend(themeButton());
  const cur = el.querySelector('.nav-links a.active');
  if (cur) {
    const links = cur.parentElement;
    links.scrollLeft = Math.max(0, cur.offsetLeft - links.offsetLeft - (links.clientWidth - cur.offsetWidth) / 2);
  }
  $('navLogout').onclick = async (e) => {
    e.preventDefault();
    try { await api('POST', '/api/auth/logout', {}); } catch (_) {}
    location.href = './';
  };
}

document.addEventListener('DOMContentLoaded', () => {
  if (!$('nav')) document.body.appendChild(themeButton('theme-float'));
});

async function requireAuth() {
  try {
    await api('GET', '/api/auth/me');
    return true;
  } catch (_) {
    location.href = './';
    return false;
  }
}

async function requireToken() {
  return requireAuth();
}
