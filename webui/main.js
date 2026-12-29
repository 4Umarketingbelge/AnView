import { chacha20poly1305 } from '@noble/ciphers/chacha.js';
import { hmac } from '@noble/hashes/hmac.js';
import { sha256 } from '@noble/hashes/sha2.js';

const $ = id => document.getElementById(id);
const App = window.AnApp || null; // мост Android-приложения
const store = {
  get(k, d) { try { return JSON.parse(localStorage.getItem('av.' + k)) ?? d; } catch { return d; } },
  set(k, v) { try { localStorage.setItem('av.' + k, JSON.stringify(v)); } catch {} },
};
const enc = new TextEncoder(), dec = new TextDecoder();
const buzz = ms => { try { App ? App.buzz(ms) : navigator.vibrate?.(ms); } catch {} };
const normCode = s => (s || '').toUpperCase().replace(/[^A-HJKMNP-Z2-9]/g, '');

// ---------- список ПК ----------
let pcs = store.get('pcs', []);     // {id,name,host,code}
let found = {};                     // id -> {name,host}
const savePcs = () => store.set('pcs', pcs);

function showErr(t) { $('err').textContent = t || ''; $('err').hidden = !t; }

function renderHome() {
  const box = $('pcs'); box.textContent = '';
  for (const p of pcs) {
    const on = !!found[p.id];
    const row = document.createElement('div'); row.className = 'pc' + (on ? ' on' : '');
    const go = document.createElement('button'); go.className = 'go';
    const b = document.createElement('b'); b.textContent = p.name || 'ПК';
    const s = document.createElement('small'); s.textContent = App ? (on ? 'В сети, нажми для подключения' : 'Ищу в сети…') : p.host;
    go.append(b, s); go.onclick = () => connect(p);
    const del = document.createElement('button'); del.className = 'del'; del.textContent = '✕'; del.setAttribute('aria-label', 'Забыть ПК');
    let armed = 0;
    del.onclick = () => {
      if (Date.now() - armed > 3000) { armed = Date.now(); s.textContent = 'Нажми ✕ ещё раз, чтобы забыть этот ПК'; return; }
      pcs = pcs.filter(x => x !== p); savePcs(); renderHome();
    };
    row.append(go, del); box.append(row);
  }
  for (const [id, f] of Object.entries(found)) {
    if (pcs.some(p => p.id === id)) continue;
    const row = document.createElement('div'); row.className = 'pc on';
    const go = document.createElement('button'); go.className = 'go';
    const b = document.createElement('b'); b.textContent = f.name;
    const s = document.createElement('small'); s.textContent = 'Найден в сети, нужен код';
    go.append(b, s);
    go.onclick = () => { $('manual').open = true; $('host').value = f.host; $('code').focus(); };
    row.append(go); box.append(row);
  }
  if (!box.children.length) {
    const p = document.createElement('p'); p.className = 'empty';
    p.textContent = App
      ? 'Запусти AnView на ПК и наведи на QR-код обычную камеру телефона. На открывшейся странице нажми «открыть в нём».'
      : 'Запусти AnView на ПК и отсканируй QR-код с его экрана.';
    box.append(p);
  }
}

window.onFound = (id, name, host) => {
  const isNew = !found[id] || found[id].host !== host;
  found[id] = { name, host };
  const p = pcs.find(x => x.id === id);
  if (p && p.host !== host) { p.host = host; savePcs(); }
  if (isNew && !S) renderHome();
};

// ---------- соединение ----------
let S = null;       // текущий сеанс
let want = null;    // к чему переподключаться
let retry = 0, retryT = 0;

function connect(p) {
  clearTimeout(retryT);
  want = p; showErr('');
  if (S) { S.dead = true; try { S.ws.close(); } catch {} }
  const s = S = { p, ready: false, dead: false, tx: null, rx: null, tn: 0, rn: 0, frames: 0, bytes: 0, rtt: 0 };
  showSession(); note('Подключаюсь к ' + (p.name || p.host) + '…');
  let ws;
  try { ws = new WebSocket('ws://' + p.host + '/ws'); } catch { return fail(s, 'Неверный адрес ПК.', true); }
  s.ws = ws; ws.binaryType = 'arraybuffer';
  const cn = crypto.getRandomValues(new Uint8Array(32));
  const to = setTimeout(() => { if (!s.ready) ws.close(); }, 6000);
  ws.onopen = () => ws.send(cn);
  ws.onmessage = e => {
    if (s.dead) return;
    const d = new Uint8Array(e.data);
    if (!s.rx) {
      const sec = sha256(enc.encode('anview-secret:' + p.code));
      const key = l => { const a = enc.encode(l), m = new Uint8Array(a.length + 64); m.set(a); m.set(cn, a.length); m.set(d, a.length + 32); return hmac(sha256, sec, m); };
      s.tx = key('c2s'); s.rx = key('s2c');
      send({ name: deviceName(), q: opt.q });
      return;
    }
    let pt;
    try { pt = chacha20poly1305(s.rx, nonce(s.rn++)).decrypt(d); } catch { return ws.close(); }
    s.bytes += d.length;
    if (pt[0] === 2) onFrame(s, pt);
    else if (pt[0] === 3) onCursor(pt);
    else if (pt[0] === 1) onJSON(s, JSON.parse(dec.decode(pt.subarray(1))), to);
  };
  ws.onclose = e => {
    clearTimeout(to);
    if (s.dead) return;
    if (e.code === 4001) return fail(s, 'Код не подошёл. Отсканируй QR-код в окне AnView на ПК ещё раз.', true);
    if (e.code === 4002) return fail(s, e.reason === 'other' ? 'К этому ПК подключились с другого устройства.' : 'Подключение завершено на ПК.', true);
    fail(s, s.ready || retry ? 'Связь прервалась.' : 'ПК не отвечает.\n• AnView запущен на ПК?\n• Телефон в той же сети Wi-Fi и без VPN?\n• Windows спросит про доступ к сети: нужно разрешить.', false);
  };
}

function fail(s, text, final) {
  s.dead = true; S = null; releaseMods(true); stopTouch();
  if (!final && want && (s.ready || retry) && retry < 8 && !document.hidden) {
    retry++; note('Связь прервалась, подключаюсь снова…');
    retryT = setTimeout(() => want && connect(want), Math.min(400 * retry, 2500));
    return;
  }
  if (document.hidden && !final) return; // вернёмся при открытии экрана
  want = null; retry = 0; showHome(); showErr(text);
}

function disconnect() {
  want = null; retry = 0; clearTimeout(retryT); releaseMods(true); stopTouch();
  if (S) { S.dead = true; S.ws.close(); S = null; }
  showHome();
}

const nonce = n => { const b = new Uint8Array(12); new DataView(b.buffer).setUint32(4, n, true); return b; };
function send(o) {
  if (!S || !S.tx || S.ws.readyState !== 1) return;
  S.ws.send(chacha20poly1305(S.tx, nonce(S.tn++)).encrypt(enc.encode(JSON.stringify(o))));
}
function deviceName() {
  try { if (App) return App.model(); } catch {}
  return /iPhone|iPad/.test(navigator.userAgent) ? 'iPhone' : 'Телефон (браузер)';
}

function onJSON(s, m, to) {
  if (m.t === 'hello') {
    clearTimeout(to); s.ready = true; retry = 0; s.info = m;
    const p = s.p; p.id = m.id; p.name = m.name;
    pcs = [p, ...pcs.filter(x => x !== p && x.id !== m.id)]; savePcs();
    note('');
    if (!store.get('tip', false)) showTip();
  } else if (m.t === 'p') s.rtt = Math.round(performance.now() - s.pingAt);
  else if (m.t === 'lock') note(m.b ? 'Windows скрыла экран: блокировка или запрос прав администратора. Подтверди на самом ПК.' : '');
}
setInterval(() => { if (S?.ready) { S.pingAt = performance.now(); send({ t: 'p', n: 1 }); } }, 3000);

document.addEventListener('visibilitychange', () => {
  if (document.hidden) { // в фоне ПК не тратит силы на картинку
    clearTimeout(retryT); releaseMods(true); stopTouch();
    if (S) { S.dead = true; S.ws.close(); S = null; }
  } else if (want) { retry = 1; connect(want); }
});

// ---------- картинка ----------
const cv = $('cv'), ctx = cv.getContext('2d', { alpha: false, desynchronized: true });
let W = 16, H = 9;
let chain = Promise.resolve();

function onFrame(s, b) {
  const v = new DataView(b.buffer, b.byteOffset, b.length);
  const seq = v.getUint32(1, true), w = v.getUint16(5, true), h = v.getUint16(7, true), n = v.getUint16(9, true);
  const jobs = []; let o = 11;
  for (let i = 0; i < n; i++) {
    const x = v.getUint16(o, true), y = v.getUint16(o + 2, true), len = v.getUint32(o + 8, true); o += 12;
    const blob = new Blob([b.subarray(o, o + len)], { type: 'image/jpeg' }); o += len;
    jobs.push(createImageBitmap(blob).then(im => ({ im, x, y }), () => null));
  }
  const all = Promise.all(jobs);
  chain = chain.then(() => all).then(ims => {
    if (s.dead) { ims.forEach(i => i?.im.close()); return; }
    if (cv.width !== w || cv.height !== h) { // вид не прыгает при смене качества
      cv.width = w; cv.height = h; W = w; H = h; layout();
    }
    for (const i of ims) if (i) { ctx.drawImage(i.im, i.x, i.y); i.im.close(); }
    s.frames++; send({ t: 'ack', n: seq });
  }).catch(() => {});
}

// ---------- масштаб и курсор ----------
// zoom = 1: весь экран ПК помещается. cx, cy: центр видимой области, доли 0..1.
const view = { zoom: 1, cx: .5, cy: .5 };
let vw = 1, vh = 1, scale = 1, ox = 0, oy = 0;
const cur = { x: .5, y: .5, shape: 1 };

function layout() {
  const r = $('view').getBoundingClientRect(); vw = r.width || 1; vh = r.height || 1;
  const fit = Math.min(vw / W, vh / H);
  scale = fit * view.zoom;
  const dw = W * scale, dh = H * scale;
  const place = (size, room, c, top) => size <= room ? [(room - size) * top, .5] : (() => {
    const half = room / 2 / size, k = Math.max(half, Math.min(1 - half, c)); return [room / 2 - k * size, k];
  })();
  [ox, view.cx] = place(dw, vw, view.cx, .5);
  [oy, view.cy] = place(dh, vh, view.cy, vh > vw ? .12 : .5); // вертикально: картинка выше, внизу место для пальца
  cv.style.transform = `translate(${ox}px,${oy}px) scale(${scale})`;
  drawCur();
}
const curSvg = {
  1: ['<svg width="22" height="26" viewBox="0 0 22 26"><path d="M2 2l0 18 4.600-4 3 7 3.600-1.500-3-6.800 6.300-.300z" fill="#fff" stroke="#000" stroke-width="1.500" stroke-linejoin="round"/></svg>', 2, 2],
  2: ['<svg width="12" height="24" viewBox="0 0 12 24"><path d="M2 2h3l1 1 1-1h3M6 3v18M2 22h3l1-1 1 1h3" fill="none" stroke="#000" stroke-width="4"/><path d="M2 2h3l1 1 1-1h3M6 3v18M2 22h3l1-1 1 1h3" fill="none" stroke="#fff" stroke-width="1.800"/></svg>', 6, 12],
  3: ['<svg width="24" height="26" viewBox="0 0 24 26"><path d="M8 13V4a2 2 0 014 0v7l6 1.500a3 3 0 012 3.500l-1 6a3 3 0 01-3 2h-5a4 4 0 01-3-1.500L3 16a2 2 0 013-2.500z" fill="#fff" stroke="#000" stroke-width="1.500" stroke-linejoin="round"/></svg>', 10, 2],
};
const arrows = a => `<svg width="24" height="24" viewBox="0 0 24 24"><g transform="rotate(${a} 12 12)"><path d="M2 12l5-5v3.500h10V7l5 5-5 5v-3.500H7V17z" fill="#fff" stroke="#000" stroke-width="1.300" stroke-linejoin="round"/></g></svg>`;
curSvg[4] = [arrows(0), 12, 12]; curSvg[5] = [arrows(90), 12, 12]; curSvg[6] = [arrows(45), 12, 12]; curSvg[7] = [arrows(-45), 12, 12];
curSvg[8] = ['<svg width="24" height="24" viewBox="0 0 24 24"><circle cx="12" cy="12" r="8" fill="none" stroke="#000" stroke-width="6"/><circle cx="12" cy="12" r="8" fill="none" stroke="#ffb54a" stroke-width="3" stroke-dasharray="36 15"/></svg>', 12, 12];
let shownShape = -1;
function drawCur() {
  const e = $('cur'), d = curSvg[cur.shape];
  if (cur.shape !== shownShape) { shownShape = cur.shape; e.innerHTML = d ? d[0] : ''; }
  if (d) e.style.transform = `translate(${ox + cur.x * W * scale - d[1]}px,${oy + cur.y * H * scale - d[2]}px)`;
}
function onCursor(b) {
  cur.x = (b[1] | b[2] << 8) / 65535; cur.y = (b[3] | b[4] << 8) / 65535; cur.shape = b[5];
  if (opt.mode === 'pad' && view.zoom > 1.01 && !G.pinch) follow(); else drawCur();
}
function follow() { // при увеличении картинка едет за курсором
  const mx = Math.min(vw * .22, 110), my = Math.min(vh * .22, 90);
  const px = ox + cur.x * W * scale, py = oy + cur.y * H * scale;
  if (W * scale > vw) { if (px < mx) view.cx -= (mx - px) / (W * scale); else if (px > vw - mx) view.cx += (px - vw + mx) / (W * scale); }
  if (H * scale > vh) { if (py < my) view.cy -= (my - py) / (H * scale); else if (py > vh - my) view.cy += (py - vh + my) / (H * scale); }
  layout();
}
new ResizeObserver(() => { layout(); if (opt.mode === 'pad' && view.zoom > 1.01) follow(); }).observe($('view'));

// ---------- жесты ----------
const opt = Object.assign({ mode: 'pad', q: 1, sens: 1 }, store.get('opt', {}));
const saveOpt = () => store.set('opt', opt);
const G = { n: 0, pinch: false };
let mx = 0, my = 0, wx = 0, wy = 0, raf = 0, absTo = null;

function flush() {
  raf = 0;
  if (absTo) { send({ t: 'a', x: absTo[0], y: absTo[1] }); absTo = null; }
  const ix = Math.trunc(mx), iy = Math.trunc(my);
  if (ix || iy) { mx -= ix; my -= iy; send({ t: 'm', x: ix, y: iy }); }
  const sx = Math.trunc(wx / 40) * 40, sy = Math.trunc(wy / 40) * 40;
  if (sx || sy) { wx -= sx; wy -= sy; send({ t: 'w', x: sx, y: sy }); }
}
const queue = () => { if (!raf) raf = requestAnimationFrame(flush); };
const flushNow = () => { if (raf) cancelAnimationFrame(raf); flush(); };
const held = [0, 0, 0];
const btn = (b, d) => { flushNow(); if (held[b] === d) return; held[b] = d; send({ t: 'b', b, d }); };
const clickBtn = b => { btn(b, 1); btn(b, 0); clearOneShot(); };
const toPc = (x, y) => [Math.max(0, Math.min(1, (x - ox) / (W * scale))), Math.max(0, Math.min(1, (y - oy) / (H * scale)))];

let tapUpT = 0, holdT = 0, tapPending = false;
function endTap() { clearTimeout(tapUpT); if (tapPending) { tapPending = false; btn(0, 0); clearOneShot(); } }
function stopTouch() { clearTimeout(tapUpT); clearTimeout(holdT); tapPending = false; for (const b of [0, 1, 2]) if (held[b]) btn(b, 0); Object.assign(G, { n: 0, pinch: false, drag: false, kind: '' }); }

const el = $('view');
const pts = e => { const r = el.getBoundingClientRect(); return [...e.targetTouches].map(t => ({ x: t.clientX - r.left, y: t.clientY - r.top })); };
const isUi = e => e.target.closest('#unhide,#tip');

el.addEventListener('touchstart', e => {
  if (isUi(e) || !S) return;
  e.preventDefault();
  const p = pts(e), now = performance.now();
  if (p.length === 1) {
    Object.assign(G, { n: 1, max: 1, t0: now, sx: p[0].x, sy: p[0].y, x: p[0].x, y: p[0].y, lt: now, moved: false, kind: '', drag: false, pinch: false, second: false, holdFired: false });
    if (tapPending) { clearTimeout(tapUpT); G.second = true; } // тап + ведение = перетаскивание
    clearTimeout(holdT);
    holdT = setTimeout(() => {
      if (G.n !== 1 || G.moved || G.second) return;
      G.holdFired = true; buzz(25);
      if (opt.mode === 'touch') { absTo = toPc(G.sx, G.sy); flushNow(); }
    }, 430);
  } else {
    clearTimeout(holdT);
    if (G.second) { endTap(); G.second = false; }
    if (G.drag) { btn(0, 0); G.drag = false; }
    G.n = p.length; G.max = Math.max(G.max || 0, p.length);
    if (p.length === 2) {
      G.cx0 = G.cx = (p[0].x + p[1].x) / 2; G.cy0 = G.cy = (p[0].y + p[1].y) / 2;
      G.d0 = G.d = Math.hypot(p[0].x - p[1].x, p[0].y - p[1].y); G.kind = '';
    }
  }
}, { passive: false });

el.addEventListener('touchmove', e => {
  if (isUi(e) || !S) return;
  e.preventDefault();
  const p = pts(e), now = performance.now();
  if (p.length === 1 && G.max === 1) {
    const { x, y } = p[0];
    if (!G.moved) {
      if (Math.hypot(x - G.sx, y - G.sy) < 7) return;
      G.moved = true; clearTimeout(holdT);
      if (G.second) { tapPending = false; G.drag = true; }               // кнопка уже зажата
      else if (G.holdFired) { G.drag = true; btn(0, 1); }
      else if (opt.mode === 'touch') G.kind = view.zoom > 1.01 ? 'pan' : 'scroll';
      if (opt.mode === 'touch' && G.kind === 'scroll') { absTo = toPc(G.sx, G.sy); flushNow(); }
    }
    const dx = x - G.x, dy = y - G.y, dt = Math.max(now - G.lt, 4);
    G.x = x; G.y = y; G.lt = now;
    if (opt.mode === 'pad') {
      const speed = Math.hypot(dx, dy) / dt;                              // медленно: точно, быстро: далеко
      const k = opt.sens * (.55 + Math.min(1.9, speed * 1.5)) / Math.max(scale * dprScale(), .25);
      mx += dx * k; my += dy * k; queue();
    } else if (G.drag) { absTo = toPc(x, y); queue(); }
    else if (G.kind === 'pan') { view.cx -= dx / (W * scale); view.cy -= dy / (H * scale); layout(); }
    else { wy += dy * 3; wx -= dx * 3; queue(); }
  } else if (p.length === 2 && G.max === 2) {
    const cx = (p[0].x + p[1].x) / 2, cy = (p[0].y + p[1].y) / 2, d = Math.hypot(p[0].x - p[1].x, p[0].y - p[1].y);
    if (!G.kind) {
      if (Math.abs(d - G.d0) > 22) G.kind = 'zoom';
      else if (Math.hypot(cx - G.cx0, cy - G.cy0) > 9) {
        G.kind = opt.mode === 'touch' && view.zoom > 1.01 ? 'zoom' : 'scroll';
        if (opt.mode === 'touch' && G.kind === 'scroll') { absTo = toPc(cx, cy); flushNow(); }
      } else return;
      G.pinch = G.kind === 'zoom'; G.moved = true;
    }
    if (G.kind === 'zoom') {
      const [ax, ay] = [(G.cx - ox) / (W * scale), (G.cy - oy) / (H * scale)];
      view.zoom = Math.max(1, Math.min(8, view.zoom * d / G.d));
      const s2 = Math.min(vw / W, vh / H) * view.zoom;
      view.cx = ax + (vw / 2 - cx) / (W * s2); view.cy = ay + (vh / 2 - cy) / (H * s2);
      layout();
    } else { wy += (cy - G.cy) * 3; wx -= (cx - G.cx) * 3; queue(); }
    G.cx = cx; G.cy = cy; G.d = d;
  }
}, { passive: false });
const dprScale = () => 1; // дельты в CSS-пикселях, scale тоже в них

function touchEnd(e) {
  if (isUi(e) || !S) return;
  e.preventDefault();
  if (e.targetTouches.length) return;
  clearTimeout(holdT);
  const quick = performance.now() - G.t0 < 320;
  G.pinch = false;
  if (e.type === 'touchcancel') { stopTouch(); return; }
  if (G.max === 1) {
    if (G.drag) { G.drag = false; btn(0, 0); clearOneShot(); }
    else if (G.second) { endTap(); btn(0, 1); btn(0, 0); }                 // двойной клик
    else if (G.holdFired) clickBtn(1);                                    // удержание = правая кнопка
    else if (!G.moved && quick) {
      if (opt.mode === 'touch') {
        const last = G.lastTap, now = performance.now();
        const same = last && now - last.t < 450 && Math.hypot(last.x - G.sx, last.y - G.sy) < 28;
        if (!same) { absTo = toPc(G.sx, G.sy); G.lastTap = { t: now, x: G.sx, y: G.sy }; }
        clickBtn(0);
      } else { btn(0, 1); tapPending = true; tapUpT = setTimeout(endTap, 140); }
    }
  } else if (!G.moved && quick) {
    if (G.max === 2) { if (opt.mode === 'touch') absTo = toPc(G.cx0, G.cy0); clickBtn(1); }
    else if (G.max === 3) toggleKb();
  }
  flushNow(); G.n = 0;
}
el.addEventListener('touchend', touchEnd, { passive: false });
el.addEventListener('touchcancel', touchEnd, { passive: false });
document.addEventListener('contextmenu', e => { if (!$('sess').hidden) e.preventDefault(); });
document.addEventListener('gesturestart', e => e.preventDefault());

// ---------- клавиатура ----------
const VK = { bksp: 8, tab: 9, enter: 13, shift: 16, ctrl: 17, alt: 18, esc: 27, space: 32, pgup: 33, pgdn: 34, end: 35, home: 36, left: 37, up: 38, right: 39, down: 40, prt: 44, ins: 45, del: 46, win: 91, mute: 173, vdn: 174, vup: 175, play: 179 };
const RU = 'йцукенгшщзхъфывапролджэячсмитьбю.ё', EN = "qwertyuiop[]asdfghjkl;'zxcvbnm,./`";
const OEM = { ';': 186, '=': 187, ',': 188, '-': 189, '.': 190, '/': 191, '`': 192, '[': 219, '\\': 220, ']': 221, "'": 222, ' ': 32 };
function vkOf(ch) {
  ch = ch.toLowerCase(); const i = ch === '.' ? -1 : RU.indexOf(ch); if (i >= 0) ch = EN[i];
  if (/[a-z0-9]/.test(ch)) return ch.toUpperCase().charCodeAt(0);
  return OEM[ch] || 0;
}
const key = (k, d) => send({ t: 'k', k, d });
const tapKey = k => { key(k, 1); key(k, 0); };
const combo = (...ks) => { ks.forEach(k => key(k, 1)); ks.reverse().forEach(k => key(k, 0)); };

const mods = {}; // vk -> 1 (на одно нажатие) | 2 (зажато)
const anyMod = () => Object.values(mods).some(Boolean);
function setMod(k, st) {
  if (!!mods[k] !== !!st) key(k, st ? 1 : 0);
  mods[k] = st; paintMods();
}
function clearOneShot() { for (const k in mods) if (mods[k] === 1) setMod(+k, 0); }
function releaseMods(silent) { for (const k in mods) if (mods[k]) { if (S?.ready) key(+k, 0); mods[k] = 0; } paintMods(); }
function paintMods() {
  document.querySelectorAll('#keys [data-mod]').forEach(b => {
    const st = mods[b.dataset.mod] || 0; b.classList.toggle('on', !!st); b.setAttribute('aria-pressed', !!st);
    b.textContent = b.dataset.t + (st === 2 ? ' •' : '');
  });
}

const kb = $('kb'), PAD = ' '.repeat(24);
let last = PAD, idleT = 0, composing = false;
function resetKb() { kb.value = last = PAD; try { kb.setSelectionRange(PAD.length, PAD.length); } catch {} }
kb.addEventListener('compositionstart', () => composing = true);
kb.addEventListener('compositionend', () => { composing = false; });
kb.addEventListener('input', () => { // сравнение «было/стало» переживает автозамену и подсказки
  const now = kb.value; let i = 0; const m = Math.min(now.length, last.length);
  while (i < m && now[i] === last[i]) i++;
  if (i && /[\uD800-\uDBFF]/.test(now[i - 1] || '')) i--;
  const del = [...last.slice(i)].length, ins = now.slice(i); last = now;
  if (anyMod()) {
    for (let j = 0; j < del && !ins; j++) tapKey(VK.bksp);
    for (const ch of ins) { if (ch === '\n') tapKey(VK.enter); else { const v = vkOf(ch); if (v) tapKey(v); } }
    clearOneShot();
  } else if (del || ins) {
    const s = '\b'.repeat(del) + ins;
    for (let j = 0; j < s.length; j += 1500) send({ t: 'x', s: s.slice(j, j + 1500) });
  }
  clearTimeout(idleT);
  if (!composing && now.length < 6) resetKb(); else idleT = setTimeout(() => { if (!composing) resetKb(); }, 1500);
});
kb.addEventListener('keydown', e => { // Bluetooth-клавиатура и клавиши без символов
  const m = { Escape: VK.esc, Tab: VK.tab, ArrowLeft: VK.left, ArrowRight: VK.right, ArrowUp: VK.up, ArrowDown: VK.down, Home: VK.home, End: VK.end, PageUp: VK.pgup, PageDown: VK.pgdn, Delete: VK.del }[e.key]
    || (/^F\d+$/.test(e.key) ? 111 + +e.key.slice(1) : 0);
  if (m) { e.preventDefault(); tapKey(m); clearOneShot(); }
  else if ((e.ctrlKey || e.altKey || e.metaKey) && e.key.length === 1) {
    const v = vkOf(e.key); if (!v) return; e.preventDefault();
    combo(...[e.ctrlKey && VK.ctrl, e.altKey && VK.alt, e.shiftKey && VK.shift, e.metaKey && VK.win].filter(Boolean), v);
  }
});
let kbOn = false;
kb.addEventListener('focus', () => { kbOn = true; paintBar(); });
kb.addEventListener('blur', () => { kbOn = false; paintBar(); });
function toggleKb() {
  if (kbOn) { kb.blur(); try { App?.hideKeyboard(); } catch {} }
  else { resetKb(); kb.focus({ preventScroll: true }); try { App?.showKeyboard(); } catch {} }
}
window.onKeyboardHidden = () => { if (kbOn) kb.blur(); };

const rowDef = [['Esc', VK.esc], ['Tab', VK.tab], ['Ctrl', VK.ctrl, 1], ['Alt', VK.alt, 1], ['Shift', VK.shift, 1], ['Win', VK.win], ['←', VK.left], ['↑', VK.up], ['↓', VK.down], ['→', VK.right], ['Enter', VK.enter], ['⌫', VK.bksp], ['Del', VK.del], ['Home', VK.home], ['End', VK.end], ['PgUp', VK.pgup], ['PgDn', VK.pgdn], ['PrtSc', VK.prt], ...Array.from({ length: 12 }, (_, i) => ['F' + (i + 1), 112 + i])];
for (const [t, k, mod] of rowDef) {
  const b = document.createElement('button'); b.textContent = t; b.tabIndex = -1;
  b.addEventListener('mousedown', e => e.preventDefault()); // не забираем фокус у клавиатуры
  if (mod) { b.dataset.mod = k; b.dataset.t = t; b.onclick = () => { buzz(8); setMod(k, ((mods[k] || 0) + 1) % 3); }; }
  else {
    let rep = 0, held = false; const end = () => { clearTimeout(rep); };
    b.addEventListener('touchstart', () => { held = false; rep = setTimeout(function f() { held = true; tapKey(k); rep = setTimeout(f, 60); }, 420); }, { passive: true });
    b.addEventListener('touchmove', () => { if (!held) end(); }, { passive: true });
    b.addEventListener('touchend', end); b.addEventListener('touchcancel', end);
    b.onclick = () => { if (held) { held = false; return; } buzz(8); tapKey(k); clearOneShot(); };
  }
  $('keys').append(b);
}

// Кнопки мыши в вертикальном режиме: одним пальцем держишь кнопку, другим ведёшь.
function paintMb() { $('mb').hidden = $('bar').hidden || kbOn || opt.mode !== 'pad' || innerHeight < innerWidth; }
addEventListener('resize', paintMb);
document.querySelectorAll('#mb button').forEach(b => {
  const n = +b.dataset.b;
  b.addEventListener('touchstart', e => { e.preventDefault(); endTap(); buzz(8); b.classList.add('on'); btn(n, 1); }, { passive: false });
  const up = e => { e.preventDefault(); b.classList.remove('on'); btn(n, 0); clearOneShot(); };
  b.addEventListener('touchend', up); b.addEventListener('touchcancel', up);
});

// ---------- панель и меню ----------
const ic = p => `<svg class="i" viewBox="0 0 24 24" aria-hidden="true">${p}</svg>`;
const I = {
  kb: ic('<rect x="2.500" y="6" width="19" height="12" rx="2.500"/><path d="M6 9.800h.01M9 9.800h.01M12 9.800h.01M15 9.800h.01M18 9.800h.01M8 14h8"/>'),
  keys: ic('<rect x="3" y="4" width="8" height="7" rx="2"/><rect x="13" y="4" width="8" height="7" rx="2"/><rect x="3" y="13" width="18" height="7" rx="2"/>'),
  pad: ic('<path d="M6 3l12 9.500-5.500.800 3 6-2.700 1.300-3-6L6 18z"/>'),
  touch: ic('<path d="M9 13V5.500a1.700 1.700 0 013.400 0V11l4.800 1.200a2.300 2.300 0 011.700 2.700l-.800 4A2.600 2.600 0 0115.600 21h-3.400a3.500 3.500 0 01-2.800-1.400L5.800 15a1.500 1.500 0 012.200-2z"/>'),
  fit: ic('<path d="M4 9V5.500A1.500 1.500 0 015.500 4H9M15 4h3.500A1.500 1.500 0 0120 5.500V9M20 15v3.500a1.500 1.500 0 01-1.500 1.500H15M9 20H5.500A1.500 1.500 0 014 18.500V15"/>'),
  menu: ic('<path d="M4 7h16M4 12h16M4 17h16"/>'),
  hide: ic('<path d="M6 9l6 6 6-6"/>'),
  show: ic('<path d="M6 15l6-6 6 6"/>'),
};
let keysOn = false;
function paintBar() {
  const bar = $('bar'); bar.textContent = '';
  const add = (icon, label, on, fn) => {
    const b = document.createElement('button'); b.innerHTML = icon; b.setAttribute('aria-label', label); b.title = label; b.className = on ? 'on' : '';
    b.addEventListener('mousedown', e => e.preventDefault()); b.onclick = () => { buzz(8); fn(); }; bar.append(b);
  };
  add(I.kb, 'Клавиатура', kbOn, toggleKb);
  add(I.keys, 'Клавиши Ctrl, Alt, Esc', keysOn, () => { keysOn = !keysOn; if (!keysOn) releaseMods(); paintBar(); });
  add(opt.mode === 'pad' ? I.pad : I.touch, opt.mode === 'pad' ? 'Режим: тачпад' : 'Режим: касание', false, () => setMode(opt.mode === 'pad' ? 'touch' : 'pad'));
  add(I.fit, 'Масштаб', view.zoom > 1.01, () => { if (view.zoom > 1.01) view.zoom = 1; else { view.zoom = Math.max(2, 1 / Math.min(vw / W, vh / H) * .6); view.cx = cur.x; view.cy = cur.y; } layout(); paintBar(); });
  add(I.menu, 'Меню', false, openSheet);
  add(I.hide, 'Скрыть панель', false, () => { setBar(false); });
  $('keys').hidden = !(keysOn || kbOn) || bar.hidden;
  paintMb();
}
function setBar(on) { $('bar').hidden = !on; $('unhide').hidden = on; if (!on) { releaseMods(); kb.blur(); } paintBar(); }
$('unhide').innerHTML = I.show; $('unhide').onclick = () => setBar(true);
function setMode(m) { opt.mode = m; saveOpt(); paintBar(); flash(m === 'pad' ? 'Тачпад: палец двигает курсор' : 'Касание: нажимай прямо по экрану'); }

let noteT = 0, sticky = '';
function note(t) { sticky = t; clearTimeout(noteT); $('note').textContent = t; $('note').hidden = !t; }
function flash(t) { clearTimeout(noteT); $('note').textContent = t; $('note').hidden = false; noteT = setTimeout(() => { $('note').textContent = sticky; $('note').hidden = !sticky; }, 1600); }

function openSheet() {
  kb.blur(); const sh = $('sheet'); sh.textContent = '';
  const h = t => { const e = document.createElement('h2'); e.textContent = t; sh.append(e); };
  const seg = items => { const d = document.createElement('div'); d.className = 'seg'; for (const [t, on, fn, cls] of items) { const b = document.createElement('button'); b.textContent = t; b.className = (on ? 'on ' : '') + (cls || ''); b.onclick = () => { buzz(8); fn(); }; d.append(b); } sh.append(d); };
  const act = fn => () => { fn(); closeSheet(); };
  h('Картинка');
  seg(['Быстро', 'Баланс', 'Чётко'].map((t, i) => [t, opt.q === i, () => { opt.q = i; saveOpt(); send({ t: 'q', b: i }); openSheet(); }]));
  const mons = S?.info?.mons || [];
  if (mons.length > 1) { h('Экран ПК'); seg(mons.map((t, i) => [t, (S.mon || 0) === i, () => { S.mon = i; send({ t: 'mon', b: i }); view.zoom = 1; closeSheet(); }])); }
  h('Скорость курсора');
  const r = document.createElement('input'); r.type = 'range'; r.min = .4; r.max = 2.5; r.step = .1; r.value = opt.sens; r.setAttribute('aria-label', 'Скорость курсора');
  r.oninput = () => { opt.sens = +r.value; saveOpt(); }; sh.append(r);
  h('Действия на ПК');
  seg([
    ['Alt + Tab', 0, act(() => combo(VK.alt, VK.tab))], ['Все окна', 0, act(() => combo(VK.win, VK.tab))], ['Рабочий стол', 0, act(() => combo(VK.win, 68))],
    ['Копировать', 0, act(() => combo(VK.ctrl, 67))], ['Вставить', 0, act(() => combo(VK.ctrl, 86))], ['Отменить', 0, act(() => combo(VK.ctrl, 90))],
    ['Закрыть окно', 0, act(() => combo(VK.alt, 115))], ['Диспетчер задач', 0, act(() => combo(VK.ctrl, VK.shift, VK.esc))], ['Раскладка', 0, act(() => combo(VK.win, VK.space))],
    ['Громкость −', 0, () => tapKey(VK.vdn)], ['Пауза / пуск', 0, () => tapKey(VK.play)], ['Громкость +', 0, () => tapKey(VK.vup)],
  ]);
  h('AnView');
  const last = [['Подсказка', 0, act(showTip)]];
  if (!App && document.documentElement.requestFullscreen) last.push(['Полный экран', 0, act(() => document.fullscreenElement ? document.exitFullscreen() : document.documentElement.requestFullscreen({ navigationUI: 'hide' }).catch(() => {}))]);
  last.push(['Отключиться', 0, act(disconnect), 'bad']);
  seg(last);
  const st = document.createElement('p'); st.id = 'stat'; sh.append(st); statText();
  $('shade').hidden = sh.hidden = false;
}
function closeSheet() { $('sheet').hidden = $('shade').hidden = true; }
$('shade').onclick = closeSheet;
let fps = 0, kbs = 0;
function statText() { const e = $('stat'); if (e) e.textContent = `Отклик ${S?.rtt ?? 0} мс · ${fps} кадр/с · ${kbs < 1000 ? kbs + ' КБ/с' : (kbs / 1000).toFixed(1) + ' МБ/с'}`; }
setInterval(() => { if (S) { fps = S.frames; kbs = Math.round(S.bytes / 1000); S.frames = S.bytes = 0; if (!$('sheet').hidden) statText(); } }, 1000);

function showTip() {
  const rows = opt.mode === 'pad'
    ? [['Палец', 'двигает курсор'], ['Тап', 'клик, два тапа: двойной'], ['Два пальца', 'тап: правая кнопка, ведение: прокрутка'], ['Щипок', 'приблизить'], ['Удержание', 'отпустил: правая кнопка, повёл: перетащить'], ['Три пальца', 'клавиатура']]
    : [['Тап', 'клик в этом месте'], ['Ведение', 'прокрутка, при увеличении: сдвиг'], ['Удержание', 'отпустил: правая кнопка, повёл: перетащить'], ['Щипок', 'приблизить'], ['Три пальца', 'клавиатура']];
  const t = $('tip'); t.innerHTML = '<b></b><dl></dl><button class="btn main">Понятно</button>';
  t.querySelector('b').textContent = opt.mode === 'pad' ? 'Экран работает как тачпад' : 'Нажимай прямо по экрану';
  for (const [a, b] of rows) { const x = document.createElement('dt'), y = document.createElement('dd'); x.textContent = a; y.textContent = b; t.querySelector('dl').append(x, y); }
  t.querySelector('button').onclick = () => { t.hidden = true; store.set('tip', true); };
  t.hidden = false;
}

function showSession() { $('home').hidden = true; $('sess').hidden = false; paintBar(); layout(); }
function showHome() { closeSheet(); $('tip').hidden = true; kb.blur(); $('sess').hidden = true; $('home').hidden = false; if (document.fullscreenElement) document.exitFullscreen(); renderHome(); }

// Кнопка «Назад» в приложении. true = обработано здесь.
window.onBack = () => {
  if (!$('sheet').hidden) closeSheet(); else if (!$('tip').hidden) $('tip').hidden = true; else if (kbOn) kb.blur();
  else if (!$('sess').hidden) disconnect(); else return false;
  return true;
};

// ---------- запуск ----------
function pair(host, code) {
  code = normCode(code); host = (host || '').trim().replace(/^https?:\/\//, '').replace(/\/.*$/, '');
  if (host && !/:\d+$/.test(host)) host += ':47800';
  if (!/^[\w.\-]+:\d+$/.test(host)) return showErr('Проверь адрес ПК, например 192.168.0.10:47800.');
  if (code.length !== 16) return showErr('В коде должно быть 16 знаков, он показан в окне AnView на ПК.');
  retry = 0; connect(pcs.find(p => p.host === host && p.code === code) || { id: '', name: '', host, code });
}
$('go').onclick = () => pair(App ? $('host').value : ($('host').value || location.host), $('code').value);
window.onLink = l => { try { const u = new URL(l); const q = new URLSearchParams(u.hash.slice(1)); if (q.get('h') && q.get('k')) pair(q.get('h'), q.get('k')); } catch {} };

if (App) {
  document.documentElement.classList.add('app');
  $('hostl').hidden = false;
  try { App.discover(); } catch {}
  const l = App.takeLink(); renderHome();
  if (l) window.onLink(l);
} else {
  $('hostl').hidden = true;
  if (/Android/.test(navigator.userAgent)) $('appcard').hidden = false;
  const k = normCode(new URLSearchParams(location.hash.slice(1)).get('k'));
  if (k) {
    let p = pcs.find(x => x.host === location.host);
    if (!p) { p = { id: '', name: 'ПК', host: location.host }; pcs.unshift(p); }
    p.code = k; savePcs();
    history.replaceState(null, '', '/'); // код не остаётся в адресной строке
  }
  $('openapp').onclick = () => { const p = pcs.find(x => x.host === location.host); if (!p) return showErr('Сначала отсканируй QR-код с ПК.'); location.href = 'anview://pair#h=' + encodeURIComponent(p.host) + '&k=' + p.code; };
  renderHome();
}
paintBar();
