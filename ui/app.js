'use strict';
const $ = id => document.getElementById(id);
const store = { get: (k, d) => JSON.parse(localStorage.getItem(k) ?? JSON.stringify(d)), set: (k, v) => localStorage.setItem(k, JSON.stringify(v)) };
const S = { rev: 0, games: [], settings: null, jobs: [], scan: {}, covers: {}, saving: {}, offline: [], filter: 'all', query: '', picked: [], open: null, view: store.get('view', 'spines'), sort: store.get('sort', 'title') };

// h builds an element. Strings become text, so nothing from a file name or from Steam is ever read as HTML.
function h(tag, props, ...kids) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (v == null || v === false) continue;
    if (k === 'style') for (const [p, x] of Object.entries(v)) e.style.setProperty(p, x);
    else if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
    else if (k in e && k !== 'list') e[k] = v;
    else e.setAttribute(k, v);
  }
  e.append(...kids.flat().filter(k => k != null && k !== false));
  return e;
}

async function post(action, body = {}) {
  const r = await fetch('/api/' + action, { method: 'POST', headers: { 'X-Attic': '1', 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  const out = await r.json();
  if (r.status === 409) throw Object.assign(new Error('full'), { plan: out });
  if (!r.ok) throw new Error(out.error);
  poll();
  return out;
}
const attempt = f => async (...a) => { try { await f(...a); } catch (e) { say(e.message); } };

function size(n) {
  let u = 0;
  while (n >= 1000 && u < 4) { n /= 1024; u++; }
  return (n < 10 && u ? n.toFixed(1) : Math.round(n)) + ' ' + ['B', 'KB', 'MB', 'GB', 'TB'][u];
}
function played(s) { return s < 60 ? 'Not played yet' : s < 3600 ? `Played ${Math.round(s / 60)} min` : `Played ${(s / 3600).toFixed(1)} h`; }
const day = t => new Date(t * 1000).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' });
const plural = (n, w) => `${n} ${w}${n === 1 ? '' : 's'}`;
const ver = v => v.startsWith('build ') ? 'Build ' + v.slice(6) : 'Version ' + v;
const osName = { windows: 'Windows', linux: 'Linux', mac: 'Mac' };
const osShort = { windows: 'WIN', linux: 'LNX', mac: 'MAC' };

// ---- colour ----
const palette = ['#b3382c', '#c96a24', '#d9a62e', '#6b8a35', '#2f7d5b', '#1d7485', '#2b5c9e', '#3f4396', '#7a3f8f', '#a63d6b', '#6a4f3b', '#3d4a52', '#cfc8b6', '#861f33', '#8fb3c4', '#23262b'];
const hash = s => [...s].reduce((a, c) => (a * 31 + c.charCodeAt(0)) >>> 0, 7);
const tints = store.get('tints', {});
const tintKey = g => g.key + (g.meta?.store || '') + (g.meta?.appid || '') + (g.meta?.wide ? 'w' : '') + (g.own?.cover || '');
const tint = g => tints[tintKey(g)] || palette[hash(g.key) % palette.length];
function on(hex) {
  const [r, g, b] = [1, 3, 5].map(i => (parseInt(hex.slice(i, i + 2), 16) / 255) ** 2.2);
  return .2126 * r + .7152 * g + .0722 * b > .28 ? '#15191b' : '#fff';
}
// A spine takes the strongest colour of its cover: every pixel votes, vivid ones louder.
async function learnTints() {
  if (learnTints.busy) return;
  learnTints.busy = true;
  const c = h('canvas', { width: 24, height: 36 }), x = c.getContext('2d', { willReadFrequently: true });
  let n = 0;
  for (const g of S.games) {
    const k = tintKey(g);
    if (!coverURL(g) || tints[k]) continue;
    try {
      const img = new Image();
      img.src = coverURL(g);
      await img.decode();
      x.drawImage(img, 0, 0, 24, 36);
      const d = x.getImageData(0, 0, 24, 36).data, bins = {};
      for (let i = 0; i < d.length; i += 4) {
        const [r, gr, b] = [d[i], d[i + 1], d[i + 2]], hi = Math.max(r, gr, b), lo = Math.min(r, gr, b);
        const w = .15 + (hi - lo) / 255, bin = bins[(r >> 5) << 6 | (gr >> 5) << 3 | b >> 5] ||= [0, 0, 0, 0];
        bin[0] += r * w; bin[1] += gr * w; bin[2] += b * w; bin[3] += w;
      }
      const t = Object.values(bins).sort((a, b) => b[3] - a[3])[0];
      tints[k] = '#' + t.slice(0, 3).map(v => Math.round(v / t[3]).toString(16).padStart(2, '0')).join('');
      n++;
    } catch { tints[k] = palette[hash(g.key) % palette.length]; }
  }
  learnTints.busy = false;
  if (n) { store.set('tints', tints); nodes.clear(); draw(); }
}
const coverURL = g => g.own?.cover ? `/cover/${g.own.cover}` : g.meta?.cover && `/cover/${encodeURIComponent(g.key)}?${g.meta.store || ''}${g.meta.appid}-${g.meta.wide ? 'wide' : 'tall'}`;

// ---- shelves ----
const lead = g => g.copies[0];
const ready = g => g.copies.some(c => c.ready);
const isLocal = c => c.source === 'local';
const onDrive = g => g.copies.filter(c => !isLocal(c));
const packedSize = g => onDrive(g).reduce((a, c) => a + c.size, 0);
const older = g => g.compare.state === 'older';
const systems = g => ['windows', 'linux', 'mac'].filter(o => g.copies.some(c => (c.platforms || []).includes(o)));
const doubles = g => g.copies.filter(c => c.double);
const spare = g => { const d = doubles(g), keep = d.find(c => !c.older); return d.reduce((a, c) => a + (c === keep ? 0 : c.size), 0); };
const gone = g => g.copies.some(c => c.hidden);
// Why a game needs a look. The order is the order of the groups on the page.
const reasons = {
  broken: ['Can\'t be used as it is', 'Attic could not read these, or can\'t unpack them.', g => g.copies.filter(c => c.problem).map(c => sentence(c.problem)).filter((x, i, all) => all.indexOf(x) === i).join(' ')],
  near: ['Steam has a similar name', 'The cover may belong to another game. Say if it is the right one, or search for it.', g => S.settings.steam && g.meta?.appid && g.meta.near && `Steam calls it “${g.meta.name}”.`],
  none: ['Not found on Steam', 'These have no cover or description. Search with another spelling or in another store, or say that no store has the game.', g => S.settings.steam && g.meta && !g.meta.appid && !g.meta.chosen && !g.own && `Steam has no game called “${g.title}”.`],
};
const sentence = s => s[0].toUpperCase() + s.slice(1) + (/[.!?]$/.test(s) ? '' : '.');
const trouble = g => Object.values(reasons).some(([, , why]) => why(g));
const filters = {
  all: ['All', () => true], ready: ['Ready to play', ready],
  windows: ['Windows', g => systems(g).includes('windows')], linux: ['Linux', g => systems(g).includes('linux')], mac: ['Mac', g => systems(g).includes('mac')],
  saves: ['Has saves', g => !!g.saves], older: ['Newer on the drive', older], double: ['Duplicates', g => doubles(g).length > 0], look: ['Needs a look', trouble], adult: ['18+', g => g.adult], hidden: ['Hidden', gone],
};
const apart18 = () => store.get('apart18', true); // adult games stay out of the other lists
const passes = k => g => gone(g) === (k === 'hidden') && (!g.adult || k === 'adult' || k === 'hidden' || !apart18()) && filters[k][1](g);
// The genres and tags of a game, by their plain spelling. Yours and the store's count the same.
const labelled = new WeakMap();
function labels(g) {
  let all = labelled.get(g);
  if (all) return all;
  labelled.set(g, all = new Map());
  const it = told(g);
  for (const t of [...it.genres.split(',').map(t => t.trim()).filter(Boolean), ...it.tags, ...(g.meta?.tags || [])]) { const k = plain(t) || t; if (!all.has(k)) all.set(k, t); }
  return all;
}
const starts = (t, q) => t.split(/[^\p{L}\p{N}]+/u).some((_, i, words) => plain(words.slice(i).join('')).startsWith(q)); // “coop” finds “Online Co-Op”
const sorts = {
  title: (a, b) => (letter(a) > letter(b)) - (letter(a) < letter(b)) || a.title.localeCompare(b.title, undefined, { numeric: true, sensitivity: 'base' }),
  size: (a, b) => packedSize(b) - packedSize(a), last: (a, b) => b.last - a.last, added: (a, b) => b.added - a.added,
};
const letter = g => { const c = plain(g.title)[0]?.toUpperCase(); return c >= 'A' && c <= 'Z' ? c : '#'; };
const plain = s => s.toLowerCase().normalize('NFD').replace(/[^\p{L}\p{N}]/gu, '');

// Steam has some covers only as a wide picture. Its shape is known once it has loaded, and remembered, so that no copy of it shows in the wrong size first.
const shapes = new Map();
const shaped = e => { const s = e.target.naturalWidth > e.target.naturalHeight ? 'wide' : 'tall'; shapes.set(e.target.src, s); e.target.className = s; };
function front(g) {
  const c = tint(g), url = coverURL(g) && new URL(coverURL(g), location).href, shape = shapes.get(url);
  return h('div', { className: 'cover', style: { '--c': c, '--on': on(c) } }, h('i', {}, systems(g).map(o => osName[o]).join(' + ') || '\u00a0'), h('b', {}, g.title),
    url && h('img', { alt: '', loading: shape ? 'eager' : 'lazy', decoding: shape ? 'sync' : 'auto', className: shape || '', onload: shaped, src: url }));
}
const badge = g => doubles(g).length > 0 && h('em', { title: `${doubles(g).length} copies on the drive` }, '×' + doubles(g).length);
const saveNote = ({ count, changed, backups }) => [count ? `${plural(count, 'save file')} on this computer, last changed on ${day(changed)}` : backups ? 'No saves on this computer' : 'Has saves in the Windows registry', backups && plural(backups, 'backup')].filter(Boolean).join('. ') + '.';
const badges = g => [badge(g), g.saves && h('em', { className: 'saves', title: saveNote(g.saves) })];
function spine(g) {
  const c = tint(g), gb = lead(g).unpacked / 2 ** 30, w = Math.round(Math.min(74, 25 + 9 * Math.log2(1 + gb)));
  return h('div', { className: `spine${w < 32 ? ' thin' : w > 43 ? ' wide' : ''}${g.copies.every(x => x.offline) ? ' off' : ''}${lead(g).problem ? ' bad' : ''}` },
    h('button', { style: { '--c': c, '--on': on(c), '--w': w + 'px', '--h': 206 + hash(g.key) % 4 * 8 + 'px' }, title: g.title, onclick: e => take(g, e.currentTarget, 'spine'), 'data-key': g.key },
      h('i', {}, systems(g).map(o => osShort[o]).join(w > 52 ? '+' : ' ').slice(0, w > 52 ? 11 : 3) || (isDisc(lead(g)) ? 'ISO' : '?')), badges(g), h('b', {}, g.title), h('s', {}, size(packedSize(g)).replace(/ (.).*/, '$1'))));
}
function coverCase(g, big) {
  const a = big && action(g);
  return h('div', { className: 'case' }, h('button', { className: 'front', 'aria-label': g.title + (g.saves ? ', has saves' : ''), onclick: e => take(g, e.currentTarget, ready(g) ? 'case' : 'cover'), 'data-key': g.key }, front(g), h('span', { className: 'marks' }, badges(g))),
    h('div', { className: 'name', title: g.title }, g.title),
    h('div', { className: 'sub' }, big ? played(g.played) : size(packedSize(g))),
    big && h('div', { className: older(g) ? 'sub bad-text' : 'sub' }, older(g) ? `Drive has ${ver(g.compare.newest).toLowerCase()}` : g.compare.have ? ver(g.compare.have) : 'Version unknown'),
    a && h('button', { className: 'main', disabled: !a.run, onclick: a.run }, a.label));
}

// Attic matches games on Steam by itself. In the other stores the user searches.
const stores = { '': 'Steam', gog: 'GOG', itch: 'itch.io', epic: 'Epic Games' };
const storeName = m => stores[m?.store || ''];
const pageURL = (store, x) => store ? x.page : `https://store.steampowered.com/app/${x.appid || x.id}`;
const searchURL = { '': 'https://store.steampowered.com/search/?term=', gog: 'https://www.gog.com/en/games?query=', itch: 'https://itch.io/search?q=', epic: 'https://store.epicgames.com/en-US/browse?q=' };
const visit = attempt(url => post('link', { url })); // in the default browser: this window may belong to another one
for (const type of ['click', 'auxclick']) document.addEventListener(type, e => { const a = e.button !== 2 && e.target.closest?.('a[href]'); if (a) { e.preventDefault(); visit(a.href); } });
const site = (href, text) => h('a', { href, target: '_blank', rel: 'noreferrer', title: 'Opens in your browser' }, text);
const storePage = (m, text = `${storeName(m)} page`) => site(pageURL(m.store, m), text);
// Folders with different names can be one game, because the store knows them as one. Then a wrong match is undone per folder.
const mixed = g => g.copies.some(c => c.key !== g.copies[0].key);
const unmatch = c => attempt(() => post('edit', { id: c.id, unmatch: true }));
const apart = (g, c) => mixed(g) && h('button', { onclick: unmatch(c), title: 'Takes this folder out of this game' }, 'This is a different game');
const storeActions = g => [
  g.meta?.near && h('button', { onclick: attempt(() => post('edit', { id: lead(g).id, confirm: true })) }, 'Yes, that is it'),
  h('button', { onclick: () => findInStores(g) }, 'Search the stores…'),
  g.meta?.appid && !mixed(g) && h('button', { onclick: unmatch(lead(g)), title: `Removes the name, cover and text that came from ${storeName(g.meta)}` }, 'This is a different game'),
  g.meta && !g.meta.appid && !g.meta.chosen && h('button', { onclick: unmatch(lead(g)) }, 'No store has it')];
function lookRow(g, k, why) {
  const bad = g.copies.find(c => c.problem), names = g.copies.map(c => c.path.split(/[\\/]/).pop());
  return h('div', { className: 'case' }, h('button', { className: 'front', 'aria-label': g.title, onclick: e => take(g, e.currentTarget, 'cover'), 'data-key': g.key }, front(g)),
    h('div', {}, h('div', { className: 'title' }, g.title), h('div', {}, why, k === 'near' && [' ', storePage(g.meta, 'See its Steam page')]), h('div', { className: 'sub' }, `Folder: ${names[0]}${names.length > 1 ? ` and ${names.length - 1} more` : ''}`)),
    h('div', { className: 'actions' }, k === 'broken' ? h('button', { onclick: reveal(bad, 'source') }, 'Show in folder') : storeActions(g)));
}

const nodes = new Map();
function node(kind, g, make) {
  const sig = JSON.stringify([g, S.jobs.some(j => g.copies.some(c => c.id === j.copy))]), old = nodes.get(kind + g.key);
  if (old?.sig === sig) return old.el;
  const el = make(g);
  nodes.set(kind + g.key, { sig, el });
  return el;
}

// The page is redrawn whenever something changes, so everything that stayed the same must stay in place:
// rebuilding it would throw the reader back to the top.
const kept = new Map();
function keep(id, make) {
  if (!kept.has(id)) kept.set(id, make());
  return kept.get(id);
}
function fill(parent, kids) {
  let at = parent.firstChild;
  for (const k of kids) if (k === at) at = at.nextSibling; else parent.insertBefore(k, at);
  while (at) { const next = at.nextSibling; at.remove(); at = next; }
  return parent;
}
const box = (id, tag, className, kids) => fill(keep(id, () => h(tag, { className })), kids);

function draw() {
  if (!S.settings || menu.matches(':popover-open')) return; // the menu draws again when it closes
  const first = !S.settings.roots.length;
  $('filters').hidden = first;
  for (const id of ['search', 'views', 'sort', 'rescan', 'settings', 'disk']) $(id).hidden = first;
  if (S.filter === 'look') $('views').hidden = true; // this one is always a list
  for (const b of $('views').children) b.setAttribute('aria-pressed', b.dataset.view === S.view);
  if (first) {
    if (!$('main').querySelector('form')) $('main').replaceChildren(h('div', { className: 'welcome' }, h('h2', {}, 'Where are your games?'),
      h('p', {}, 'Attic reads your archives and folders where they are and never changes them. A game is unpacked to this computer when you want to play it, and packed away again when you are done.'), settingsForm('Open the attic')));
    return;
  }
  const unpacked = S.games.flatMap(g => g.copies).filter(c => c.dir).reduce((a, c) => a + c.unpacked, 0);
  $('disk').textContent = `${size(unpacked)} unpacked${S.settings.limitGB ? ` of ${S.settings.limitGB} GB` : ''}, ${size(S.free)} free`;
  $('filters').replaceChildren(...Object.entries(filters).map(([k, [name]]) => {
    const n = S.games.filter(passes(k)).length;
    return (n || k === 'all' || k === 'ready') && h('button', { 'aria-pressed': S.filter === k, onclick: () => { S.filter = k; afresh(); } }, name + ' ', h('small', {}, n));
  }).filter(Boolean));
  const q = plain(S.query), picked = S.picked.map(t => plain(t) || t), tagged = S.games.filter(passes(S.filter)).filter(g => picked.every(k => labels(g).has(k)));
  const hint = drawLabels(q, picked, tagged);
  const list = tagged.filter(g => !q || plain(g.title).includes(q) || labels(g).has(q) || g.copies.some(c => plain(c.path.split(/[\\/]/).pop()).includes(q))).sort(sorts[S.sort]);
  const out = list.filter(ready), away = list.filter(g => !ready(g));
  const focus = document.activeElement?.dataset?.key;
  const parts = [];
  const heading = (id, name, note = '') => { const e = keep(id, () => h('h2', {}, name, h('small', {}))); e.lastChild.textContent = note; return e; };
  if (S.filter === 'adult') parts.push(keep('apart18', () => h('label', { className: 'check' }, h('input', { type: 'checkbox', checked: apart18(), onchange: e => { store.set('apart18', e.target.checked); draw(); } }), 'Keep these games out of all other lists',
    h('small', {}, 'Steam labels adult-only games. For others, right-click a game to add or remove it here.'))));
  if (S.filter === 'saves') {
    const n = S.games.filter(hasSaves).length;
    if (n) parts.push(box('save-all', 'div', 'save-all', [h('button', { disabled: S.saving.active, onclick: backUpAll }, 'Back up all saves…'), h('span', { className: 'why' }, `${plural(n, 'game')} on this computer. Open a game to see its save folders and backups.`)]));
  }
  if (S.filter === 'look') for (const [k, [name, hint, why]] of Object.entries(reasons)) {
    const some = list.filter(why);
    if (some.length) parts.push(box('look ' + k, 'section', '', [heading('look-title ' + k, name, plural(some.length, 'game')), keep('look-hint ' + k, () => h('p', { className: 'why' }, hint)),
      ...(k === 'near' && some.length > 1 ? [h('button', { className: 'all', onclick: () => ask('Are they all right?', h('p', {}, `Attic keeps the Steam name, cover and description of these ${some.length} games.`), 'Yes, all of them', async () => { for (const g of some) await post('edit', { id: lead(g).id, confirm: true }); }) }, `All ${some.length} are right`)] : []),
      box('look-list ' + k, 'div', 'look', some.map(g => node('l' + k, g, x => lookRow(x, k, why(x)))))]));
  }
  else if (S.filter === 'ready' || out.length || (S.filter === 'all' && !q && !picked.length && S.games.length)) parts.push(box('ready', 'section', 'ready', [heading('ready-title', 'Ready to play'),
    out.length ? box('ready-games', 'div', 'covers', out.map(g => node('r', g, x => coverCase(x, true)))) : keep('ready-none', () => h('p', { className: 'empty' }, 'Nothing is unpacked. Pick a game from the shelf below to take it down.'))]));
  if (away.length && S.filter !== 'look') {
    const sum = f => away.reduce((a, g) => a + f(g), 0), releases = sum(g => onDrive(g).length), spines = S.view === 'spines', marks = S.sort === 'title' && away.length > 60;
    const facts = [`${plural(away.length, 'game')}${releases > away.length ? ` in ${releases} releases` : ''}, ${size(sum(packedSize))}.`,
      S.filter === 'double' ? `One copy of each would take ${size(sum(spare))} less.` : spines && 'Thicker spines take more space.'].filter(Boolean).join(' ');
    let last;
    const items = away.flatMap(g => {
      const el = spines ? node('s', g, spine) : node('c', g, x => coverCase(x)), l = letter(g);
      if (!marks || l === last) return el;
      last = l;
      const mark = keep((spines ? 'spine ' : 'cover ') + l, () => h(spines ? 'span' : 'h3', { className: 'mark', 'data-letter': l }, l));
      return spines ? box('first ' + l, 'div', 'first', [mark, el]) : [mark, el]; // a letter never ends a shelf on its own
    });
    const jumps = keep('letters', () => h('nav', { className: 'letters', 'aria-label': 'Jump to a letter' }, [...'#ABCDEFGHIJKLMNOPQRSTUVWXYZ'].map(l =>
      h('button', { 'aria-label': `Jump to ${l === '#' ? 'numbers' : l}`, onclick: () => document.querySelector(`[data-letter="${l}"]`).scrollIntoView() }, l))));
    const used = new Set(away.map(letter));
    for (const b of jumps.children) b.disabled = !used.has(b.textContent);
    parts.push(box('away', 'section', '', [heading('away-title', 'Packed away', facts), ...(marks ? [jumps] : []), box(spines ? 'shelves' : 'covers', 'div', spines ? 'shelves' : 'covers', items)]));
  }
  if (!list.length) parts.push(h('p', { className: 'empty' }, S.games.length ? S.filter === 'look' && !q ? 'Nothing needs a look.' : hint ? 'No game has this in its name. Pick a genre or tag above.' : 'No game matches.' : S.scan.active ? 'Looking through your folders. Games show up here as they are found.' : 'No games found in this folder. Check the folder in Settings.'));
  fill($('main'), parts);
  measure();
  leaveGap();
  if (focus && !document.querySelector('dialog[open]')) document.querySelector(`[data-key="${CSS.escape(focus)}"]`)?.focus({ preventScroll: true });
  if (S.open && $('game').open && !$('game').contains(document.activeElement?.closest('input, select'))) {
    const g = S.games.find(g => g.copies.some(c => c.id === S.copy)) || S.games.find(g => g.key === S.open); // a new name or match can change the key
    if (!g || shownAs(g) !== S.shown) show(g?.key);
  }
}

// The genres and tags that were picked, and those that fit what is typed. Two picked ones show the games that have both.
function drawLabels(q, picked, games) {
  const found = new Map();
  if (q) for (const g of games) for (const [k, t] of labels(g)) if (!picked.includes(k)) found.set(k, { k, t, n: (found.get(k)?.n || 0) + 1 });
  const fit = [...found.values()].filter(x => starts(x.t, q)).sort((a, b) => (b.k === q) - (a.k === q) || b.n - a.n).slice(0, 8);
  const put = to => () => { S.picked = to; $('search').value = S.query = ''; afresh(); $('search').focus(); };
  $('labels').hidden = !picked.length && !fit.length;
  $('labels').replaceChildren(h('span', {}, 'Genre or tag'), ...S.picked.map(t => h('button', { 'aria-pressed': true, title: 'Take this one off', onclick: put(S.picked.filter(x => x !== t)) }, t + ' ×')),
    ...fit.map(x => h('button', { onclick: put([...S.picked, x.t]) }, x.t + ' ', h('small', {}, x.n))));
  return fit.length > 0;
}

function drawNotice() {
  const t = [];
  if (S.offline.length) t.push(`${S.offline.join(', ')} can't be reached. Unpacked games still work.`);
  if (S.scan.active) t.push(`Reading your library: ${S.scan.done} of ${plural(S.scan.total, 'release')}.${S.scan.note ? ` Now on ${S.scan.note}${S.scan.for > 9 ? `, for ${S.scan.for > 99 ? Math.round(S.scan.for / 60) + ' min' : S.scan.for + ' s'}` : ''}.` : ''}`);
  else if (S.covers.active) t.push(`Finding covers on Steam: ${S.covers.done} of ${S.covers.total}`);
  if (S.saving.active) t.push(`Backing up saves: ${S.saving.done} of ${plural(S.saving.total, 'game')}.`);
  if ($('notice').textContent !== t.join(' ')) $('notice').textContent = t.join(' ');
  $('rescan').disabled = S.scan.active;
}
const verbs = { unpack: 'Unpacking', pack: 'Packing away', check: 'Checking' };
function drawJobs() {
  $('jobs').replaceChildren(...S.jobs.map(j => h('div', { className: 'job' },
    j.state === 'failed' ? h('span', { className: 'bad-text' }, `${j.title}: ${j.error}`) : h('span', {}, `${verbs[j.kind]} ${j.title}`, j.state === 'queued' ? ' (waiting)' : j.kind === 'pack' || !j.total ? '' : `, ${size(j.done)} of ${size(j.total)}`),
    (j.state === 'failed' || j.kind !== 'pack' || j.state === 'queued') && h('button', { onclick: attempt(() => post('cancel', { id: j.copy })) }, j.state === 'failed' ? 'Dismiss' : 'Cancel'),
    j.state === 'running' && h('progress', j.kind === 'pack' ? {} : { max: j.total || 1, value: Math.min(j.done, j.total) }))));
}

// ---- one game ----
const isInstaller = c => c.kind === 'installer', isDisc = c => c.kind === 'disc';

function copyAction(c) {
  if (S.jobs.some(j => j.copy === c.id && j.state !== 'failed')) return { label: 'Working on it' };
  if (c.running) return { label: isInstaller(c) ? 'Installing' : 'Running' };
  const go = attempt(() => post('start', { id: c.id })), take = start => attempt(() => unpack(c, start));
  if (c.ready || c.inPlace) {
    if (isDisc(c)) return { label: 'Open disc image', run: go };
    if (c.target) return { label: isInstaller(c) ? 'Install' : 'Play', run: go };
    return { label: 'Open folder', run: attempt(() => post('open', { id: c.id, what: c.dir ? 'game' : 'source' })) };
  }
  if (isLocal(c)) return { label: 'Open folder', run: attempt(() => post('open', { id: c.id, what: 'source' })) };
  if (c.offline) return { label: 'Drive is offline' };
  if (c.problem && !c.unpacked) return { label: 'Show in folder', run: attempt(() => post('open', { id: c.id, what: 'source' })) };
  const verb = c.source === 'folder' ? 'Copy here' : 'Unpack';
  if (isDisc(c)) return { label: verb + ' and open', run: take(true) };
  if (!c.target) return { label: verb, run: take(false) };
  return { label: verb + (isInstaller(c) ? ' and install' : ' and play'), run: take(true) };
}
const action = g => copyAction(lead(g));

function explain(c) {
  if (c.problem) return h('p', { className: 'why bad-text' }, sentence(c.problem));
  const needs = `Takes ${c.approx ? 'about ' : ''}${size(c.unpacked)} on this computer.`;
  if (isLocal(c)) return !c.ready && h('p', { className: 'why' }, 'This folder is on this computer, but Attic found no game to start in it.');
  if (c.dir && isInstaller(c)) return h('p', { className: 'why' }, 'The installer is unpacked. Attic links the game here once it is installed.');
  if (c.dir) return h('p', { className: 'why' }, `Uses ${size(c.unpacked)} on this computer.`);
  if (isInstaller(c)) return h('p', { className: 'why' }, c.inPlace ? 'This is an installer. Attic runs it from the drive. When it asks where to install, pick a folder in ' + S.settings.shelf + '.' : needs + ' It holds an installer.');
  if (isDisc(c)) return h('p', { className: 'why' }, (c.inPlace ? '' : needs + ' ') + 'It holds a disc image.');
  if (!c.target && c.platforms?.length) return h('p', { className: 'why' }, `${c.platforms.map(o => osName[o]).join(' and ')} build, so it won't run on this computer.`);
  if (!c.target) return h('p', { className: 'why' }, needs + ' Attic could not tell what starts it.');
  return h('p', { className: 'why' }, needs + (c.capsule ? ' Your saves and changes from last time go back in.' : ''));
}

async function unpack(c, start, evict = []) {
  try { await post('unpack', { id: c.id, start, evict }); }
  catch (e) {
    if (!e.plan) throw e;
    const p = e.plan;
    if (p.short) return ask('Not enough space', h('p', {}, `This game needs ${size(p.need)}. Even with everything else packed away, ${size(p.short)} is missing. Free some disk space, or raise the limit in Settings.`));
    ask('Make room first?', [h('p', {}, `This game needs ${size(p.need)}. Attic can pack away what you played longest ago. Changed files, such as saves, are kept.`),
      h('div', { className: 'list' }, p.evict.map(x => h('div', {}, `${x.title}, ${size(x.size)}`)))], 'Pack away and continue', () => unpack(c, start, p.evict.map(x => x.id)));
  }
}
async function packAway(c) {
  const r = await fetch('/api/changes?id=' + c.id), ch = await r.json();
  if (!r.ok) throw new Error(ch.error);
  const total = ch.reduce((a, x) => a + x.size, 0);
  ask('Pack away?', [h('p', {}, `This frees ${size(c.unpacked)}. The original stays where it is.`),
    ch.length ? h('p', {}, `Attic keeps ${plural(ch.length, 'file')} that changed since unpacking (${size(total)}) and puts them back next time:`) : h('p', {}, 'No file changed since it was unpacked.'),
    ch.length > 0 && h('div', { className: 'list' }, ch.slice(0, 100).map(x => h('div', {}, `${x.path}, ${size(x.size)}`)), ch.length > 100 && h('div', {}, `and ${ch.length - 100} more`))],
    'Pack away', () => post('pack', { id: c.id }));
}

const shownAs = g => JSON.stringify([g, tint(g), S.settings, S.jobs.filter(j => g.copies.some(c => c.id === j.copy)).map(j => j.state)]);
function show(key) {
  const g = S.games.find(x => x.key === key), d = $('game');
  if (!g) { S.open = null; return d.close(); }
  if (away && away === S.open) away = key;
  S.open = key;
  S.copy = lead(g).id;
  S.shown = shownAs(g);
  remember(key);
  const c = lead(g), a = copyAction(c), m = g.meta, scroll = d.scrollTop;
  const it = told(g), facts = [it.year, it.studio].filter(Boolean).join(', ');
  const version = h('input', { value: c.version || '', placeholder: 'For example 1.2' });
  const pcRows = g.copies.filter(x => isLocal(x) || x.dir), driveRows = onDrive(g), newer = older(g) && g.copies.find(x => x.id === g.compare.newer), na = newer && copyAction(newer);
  const pick = h('select', { 'aria-label': 'Starts with', onchange: attempt(async e => {
    const v = e.target.value;
    e.target.blur();
    if (v !== '*') return post('edit', { id: c.id, launch: v });
    browse(c.dir || (isLocal(c) ? c.path : S.settings.shelf), async p => post('edit', { id: c.id, launch: p }), true);
  }) }, h('option', { value: '' }, isDisc(c) ? 'Not linked yet' : 'Best guess' + (c.target && !c.launch ? `: ${c.target}` : '')),
    ...(c.targets || []).map(t => h('option', { value: t.path, selected: t.path === c.launch }, t.path)), h('option', { value: '*' }, 'Choose a program on this computer…'));
  const look = reasons.near[2](g) || reasons.none[2](g);
  const steam = S.settings.steam && h('div', { className: 'steam' }, h('h3', {}, m?.appid ? storeName(m) : 'Stores'), h('p', { className: 'why' }, look ? look + (m.near ? ' Is that this game?' : ' That is why it has no cover.') :
    m?.appid ? g.own ? `Matched with “${m.name}”. What you wrote yourself comes first.` : `The cover and text come from “${m.name}”.` : m ? 'Not linked to a store page.' : 'Not looked up yet.', !look && m?.appid && mixed(g) && ' The folders below have different names. If one does not belong here, press “This is a different game” beside it.'), h('div', { className: 'actions' }, storeActions(g)));
  d.replaceChildren(...[
    h('button', { className: 'close quiet', onclick: putBack }, 'Close'),
    h('div', { className: 'top' }, front(g), h('div', {}, h('h2', { id: 'game-title' }, g.title), (facts || m?.appid) && h('p', { className: 'facts' }, facts, m?.appid && h('span', {}, facts && '. ', storePage(m))),
      it.about && h('p', { className: 'about' }, it.about), labels(g).size > 0 && h('p', { className: 'tags' }, [...labels(g).values()].slice(0, 12).map(t => h('button', { title: 'Show every game with this genre or tag', onclick: () => { putBack(); $('search').value = S.query = ''; S.picked = [t]; S.filter = g.adult && apart18() ? 'adult' : 'all'; afresh(); } }, t))),
      h('p', { className: 'facts' }, played(g.played) + (g.last ? `, last on ${day(g.last)}` : '')), h('button', { onclick: () => editDetails(g) }, 'Edit details…'))),
    h('div', { className: 'actions' }, h('button', { className: 'main', disabled: !a.run, onclick: a.run }, a.label), na && h('button', { onclick: na.run, disabled: !na.run }, `${na.label} (${ver(newer.version).toLowerCase()})`), c.dir && h('button', { onclick: attempt(() => packAway(c)), disabled: c.running }, 'Pack away')),
    compareLine(g), explain(c), look && steam,
    pcRows.length > 0 && h('div', {}, h('h3', {}, 'On this computer'), pcRows.map(x => pcRow(x, x !== c, apart(g, x)))),
    h('div', {}, h('h3', {}, driveRows.length > 1 ? `On the drive, ${driveRows.length} copies` : 'On the drive'), driveRows.length ? driveRows.map(x => copyRow(x, x === c ? 0 : 1, apart(g, x))) : h('p', { className: 'why' }, 'No copy of this game was found on the drive.')),
    savesPart(g),
    h('form', { onsubmit: e => e.preventDefault() },
      isLocal(c) && h('label', {}, 'Installed version', h('div', { className: 'row' }, version, h('button', { type: 'button', onclick: attempt(async () => { await post('edit', { id: c.id, version: version.value }); version.blur(); }) }, 'Save')), h('small', {}, 'Fill this in when Attic guessed wrong or could not tell.')),
      !isDisc(c) ? h('label', {}, 'Starts with', pick) : h('label', {}, 'Installed game', pick)),
    !look && steam,
  ].filter(Boolean));
  if (!d.open) d.showModal(); else d.scrollTop = scroll;
}
function compareLine(g) {
  const v = g.compare, by = v.by ? ` (${v.by})` : '', rest = v.unclear ? ` ${plural(v.unclear, 'copy').replace('copys', 'copies')} on the drive can't be compared, because the version is missing or written another way.` : '';
  if (v.state === 'older') return h('p', { className: 'why bad-text' }, `You have ${ver(v.have).toLowerCase()}${by}. The drive has ${ver(v.newest).toLowerCase()}.`);
  if (v.state === 'latest') return h('p', { className: 'why ready-text' }, `You have the newest copy on your drive${v.have ? `: ${ver(v.have).toLowerCase()}${by}` : by}.${rest}`);
  if (v.state === 'unknown') return h('p', { className: 'why' }, v.have ? `You have ${ver(v.have).toLowerCase()}${by}.${v.newest ? ` The drive has ${ver(v.newest).toLowerCase()}, which can't be compared with it.` : ' The copy on the drive has no version in its name.'}`
    : `Attic can't tell which version is installed.${v.newest ? ` The drive has ${ver(v.newest).toLowerCase()}.` : ''}`);
}
function pcRow(c, other, extra) {
  const facts = isLocal(c) ? [c.version ? `${ver(c.version)}, ${c.versionBy}` : 'Version unknown', size(c.size)] : [c.version ? ver(c.version) : 'Version unknown', 'unpacked by Attic', size(c.unpacked)];
  return h('div', { className: 'copy' }, h('div', { className: 'path' }, isLocal(c) ? c.path : c.dir), h('div', { className: 'facts' }, facts.join(', ')), c.ready && h('div', { className: 'ready-text' }, 'Ready to play'),
    h('div', { className: 'actions' }, other && c.ready && h('button', { onclick: copyAction(c).run }, 'Play this one'), h('button', { onclick: attempt(() => post('open', { id: c.id, what: c.dir ? 'game' : 'source' })) }, 'Show in folder'), c.capsule && h('button', { onclick: attempt(() => post('open', { id: c.id, what: 'saves' })) }, 'Show kept files'), extra));
}
function copyRow(c, i, extra) {
  const a = copyAction(c), busy = S.jobs.some(j => j.copy === c.id && j.state !== 'failed');
  const facts = [c.version ? ver(c.version) : 'No version in the name', c.update && 'Update or add-on', (c.platforms || []).map(o => osName[o]).join(' and '),
    { portable: 'Ready-made game', installer: 'Installer', disc: 'Disc image' }[c.kind], c.source === 'archive' ? `${size(c.size)} packed, ${c.approx ? 'about ' : ''}${size(c.unpacked)} unpacked` : size(c.size), c.parts > 1 && plural(c.parts, 'part')].filter(Boolean).join(', ');
  return h('div', { className: 'copy' }, h('div', { className: 'path' }, c.path), h('div', { className: 'facts' }, facts),
    c.double && h('div', { className: 'twin' }, c.twin ? `Same files as ${c.twin}` : c.older ? `Older copy: another one is ${ver(c.older).toLowerCase()}` : c.version ? 'Duplicate, with the highest version here' : 'Duplicate, but its version is unknown'),
    c.offline && h('div', { className: 'bad-text' }, 'Not reachable right now'), i > 0 && c.problem && h('div', { className: 'bad-text' }, c.problem),
    c.extras?.length > 0 && h('div', { className: 'facts' }, `Also here: ${c.extras.map(p => p.split(/[\\/]/).pop()).join(', ')}`),
    c.checked > 0 && !c.problem && h('div', { className: 'facts' }, `Archive verified on ${day(c.checked)}`),
    h('div', { className: 'actions' }, i > 0 && h('button', { onclick: a.run, disabled: !a.run }, a.label), i > 0 && c.dir && h('button', { onclick: attempt(() => packAway(c)) }, 'Pack away'),
      h('button', { onclick: attempt(() => post('open', { id: c.id, what: 'source' })), disabled: c.offline }, 'Show in folder'),
      c.capsule && !c.dir && h('button', { onclick: attempt(() => post('open', { id: c.id, what: 'saves' })) }, 'Show kept files'),
      c.source === 'archive' && h('button', { disabled: busy || c.offline, onclick: attempt(() => post('check', { id: c.id })), title: 'Reads the whole archive and compares every checksum' }, 'Check for damage'), extra));
}

// ---- saves ----
const hasSaves = g => g.saves && (g.saves.count > 0 || !g.saves.backups);
const moment = t => new Date(t * 1000).toLocaleString(undefined, { day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit' });
async function backUp(games) {
  const r = await post('backup', { ids: games.map(g => lead(g).id) }), one = games.length === 1;
  if (one && r.failed.length) throw new Error(r.failed[0]);
  ask(one ? r.made ? 'Backed up' : 'Already backed up' : 'Backups are done', [
    h('p', {}, one ? r.made ? `The saves of ${games[0].title} are copied.` : 'The newest backup has the same files.' : r.made || r.failed.length ? `Backed up ${plural(r.made, 'game')}.${r.same ? ` ${r.same} had not changed since the last backup.` : ''}` : 'Nothing has changed since the last backup.'),
    r.failed.length > 0 && h('p', { className: 'bad-text' }, `${plural(r.failed.length, 'game')} could not be backed up:`), r.failed.length > 0 && h('div', { className: 'list' }, r.failed.map(x => h('div', {}, x)))]);
}
function backUpAll() {
  const all = S.games.filter(hasSaves), out = all.filter(g => !passes('saves')(g)).length;
  ask('Back up all saves?', [h('p', {}, `Attic copies the saves of ${plural(all.length, 'game')} (${size(all.reduce((a, g) => a + g.saves.size, 0))}) to ${S.settings.backups}. Games that have not changed since their last backup are skipped.`),
    out > 0 && h('p', {}, `That includes ${plural(out, 'game')} from the 18+ or hidden list.`), h('p', { className: 'why' }, 'You can choose another folder in Settings.')], 'Back up', () => backUp(all));
}
// What is on the disk is asked for each time the page of a game is drawn. The last answer stays until the new one is there.
const seenSaves = new Map();
function savesPart(g) {
  const part = h('div', {}), id = lead(g).id, act = f => attempt(async () => { await f(); await load(); });
  const load = async () => {
    const r = await fetch('/api/saves?id=' + id), s = await r.json();
    if (!r.ok) throw new Error(s.error);
    if (JSON.stringify(s) !== JSON.stringify(seenSaves.get(g.key))) { seenSaves.set(g.key, s); fill(); }
  };
  const row = p => h('div', { className: 'copy' }, h('div', { className: 'path' }, p.dir), h('div', { className: 'facts' }, p.registry ? 'In the Windows registry' : `${plural(p.count, 'file')}, ${size(p.size)}, last changed on ${day(p.changed)}`),
    !p.registry && h('div', { className: 'actions' }, h('button', { onclick: attempt(() => post('opensaves', { id, dir: p.dir })) }, 'Show in folder')));
  const putBackSaves = b => () => ask('Put these saves back?', [h('p', {}, `The saves from ${moment(b.made)} replace the ones on this computer.`), h('p', {}, 'Attic backs up the current ones first, so you can go back to them.')], 'Put back', act(() => post('putback', { id, name: b.name })));
  const fill = () => {
    const s = seenSaves.get(g.key);
    part.replaceChildren(...[h('h3', {}, 'Saves'), s && !s.places.length && h('p', { className: 'why' }, s.picked ? `There is nothing in ${s.picked}.` : 'Attic found no saves of this game on this computer. If you know where they are, choose the folder.'),
      ...(s?.places || []).map(row),
      s && h('div', { className: 'actions save-actions' }, s.places.length > 0 && h('button', { onclick: act(() => backUp([g])) }, 'Back up now'),
        h('button', { onclick: () => browse(s.picked || s.places.find(p => !p.registry)?.dir || '', act(dir => post('picksaves', { id, dir }))) }, 'Choose the save folder…'),
        s.picked && h('button', { onclick: act(() => post('picksaves', { id, dir: '' })) }, 'Find it automatically')),
      s?.backups.length > 0 && h('div', { className: 'copy' }, h('div', { className: 'path' }, plural(s.backups.length, 'backup')), h('div', { className: 'facts' }, s.dir),
        h('div', { className: 'list backups' }, s.backups.map(b => h('div', {}, h('span', {}, `${moment(b.made)}, ${size(b.size)}`), h('button', { onclick: putBackSaves(b) }, 'Put back…')))),
        h('div', { className: 'actions' }, h('button', { onclick: attempt(() => post('opensaves', { id })) }, 'Show in folder')))].filter(Boolean));
  };
  fill();
  load().catch(e => part.append(h('p', { className: 'bad-text' }, sentence(e.message))));
  return part;
}

// ---- taking a game off the shelf ----
// The game you click travels to the panel. A spine is pulled out and turned to its cover; a game that is
// ready to play opens like a case on the way. Closing the panel puts it back.
// Windows switches this off for many people without them knowing, so Attic has its own setting instead of following it.
const setMotion = on => { store.set('motion', on); document.documentElement.classList.toggle('still', !on); };
const still = () => !store.get('motion', true);
setMotion(!still());
let flight, away = null;
const leaveGap = () => { for (const e of document.querySelectorAll('[data-key]')) e.classList.toggle('out', e.dataset.key === away); };

function ghost(g, kind, r, button) {
  flight?.remove();
  const c = tint(g), art = front(g), w = r.height * 2 / 3;
  const el = flight = h('div', { className: 'ghost by-' + kind, popover: 'manual', style: { '--c': c, '--on': on(c), left: (kind === 'spine' ? r.right : r.left) + 'px', top: r.top + 'px', height: r.height + 'px', width: (kind === 'spine' ? w : r.width) + 'px' } });
  if (kind === 'spine') {
    const back = button.parentElement.cloneNode(true);
    back.firstChild.classList.remove('out');
    delete back.firstChild.dataset.key;
    back.style.left = -r.width + 'px';
    el.append(back, h('div', { className: 'face' }, art));
  }
  else el.append(kind === 'case' && h('div', { className: 'inside' }, h('div', { className: 'disc' })), h('div', { className: 'lid' }, art, h('div', { className: 'lining' })));
  document.body.append(el);
  el.showPopover();
  return el;
}
const move = (from, to, kind) => `translate(${to.left - (kind === 'spine' ? from.right : from.left)}px, ${to.top - from.top}px) scale(${to.height / from.height})`;

function take(g, button, kind) {
  const r = button.getBoundingClientRect(), d = $('game');
  show(g.key);
  if (still()) return;
  const to = d.querySelector('.top .cover').getBoundingClientRect(), el = ghost(g, kind, r, button), end = move(r, to, kind);
  away = g.key;
  leaveGap();
  d.classList.add('landing');
  d.animate([{ transform: 'translateX(70px)', opacity: 0 }, { transform: 'none', opacity: 1 }], { duration: 320, easing: 'cubic-bezier(.2,.8,.3,1)' });
  const ms = kind === 'spine' ? 620 : kind === 'case' ? 780 : 380;
  const a = el.animate(kind === 'spine' ? [
    { transform: 'translate(0, 0) scale(1) perspective(900px) rotateY(0deg)', easing: 'ease-out' },
    { transform: 'translate(0, -34px) scale(1) perspective(900px) rotateY(0deg)', offset: .24, easing: 'cubic-bezier(.45,.05,.25,1)' },
    { transform: `${end} perspective(900px) rotateY(-90deg)` },
  ] : [{ transform: 'translate(0, 0) scale(1)', easing: 'ease-out' }, { transform: 'translate(0, -12px) scale(1.06)', offset: .2, easing: 'cubic-bezier(.45,.05,.25,1)' }, { transform: end, offset: kind === 'case' ? .8 : 1 }, { transform: end }], { duration: ms, fill: 'forwards' });
  if (kind === 'case') {
    el.querySelector('.lid').animate([{ transform: 'rotateY(0deg)', offset: 0 }, { transform: 'rotateY(0deg)', offset: .1, easing: 'cubic-bezier(.3,0,.3,1)' }, { transform: 'rotateY(-128deg)', offset: .52 }, { transform: 'rotateY(-128deg)', offset: .62, easing: 'cubic-bezier(.5,0,.6,1)' }, { transform: 'rotateY(0deg)', offset: 1 }], { duration: ms, fill: 'forwards' });
    el.querySelector('.disc').animate([{ transform: 'rotate(0deg)' }, { transform: 'rotate(300deg)' }], { duration: ms, easing: 'ease-in-out' });
  }
  const land = () => { if (flight === el) d.classList.remove('landing'); el.remove(); };
  a.finished.then(land, land);
}

function putBack() {
  const d = $('game'), g = S.games.find(x => x.key === S.open), button = away && document.querySelector(`[data-key="${CSS.escape(away)}"]`);
  const from = d.querySelector('.top .cover')?.getBoundingClientRect(), r = button?.getBoundingClientRect();
  const place = [...$('main').querySelectorAll('[data-key]')].find(e => e.dataset.key === S.open);
  d.classList.remove('landing');
  d.close();
  place?.focus({ preventScroll: true }); // the arrow keys may have moved on from the game that was clicked
  const home = () => { away = null; leaveGap(); };
  if (!g || !from || !r?.height || r.bottom < edge || r.top > innerHeight || still()) { flight?.remove(); return home(); }
  const kind = button.closest('.spine') ? 'spine' : 'cover', el = ghost(g, kind, r, button), start = move(r, from, kind), turn = kind === 'spine';
  const a = el.animate(turn ? [
    { transform: `${start} perspective(900px) rotateY(-90deg)`, easing: 'cubic-bezier(.4,0,.3,1)' },
    { transform: 'translate(0, -26px) scale(1) perspective(900px) rotateY(0deg)', offset: .78, easing: 'ease-in' },
    { transform: 'translate(0, 0) scale(1) perspective(900px) rotateY(0deg)' },
  ] : [{ transform: start }, { transform: 'none' }], { duration: turn ? 440 : 280, easing: turn ? 'linear' : 'cubic-bezier(.4,0,.2,1)', fill: 'forwards' });
  const land = () => { if (flight === el) home(); el.remove(); };
  a.finished.then(land, land);
}

// ---- right click ----
const menu = h('div', { id: 'menu', popover: 'auto', role: 'menu' });
function openMenu(e, items) {
  const [x, y] = e.clientX || e.clientY ? [e.clientX, e.clientY] : (r => [r.left + 12, r.top + 12])(e.target.getBoundingClientRect()); // the menu key has no pointer
  menu.replaceChildren(...items.filter(Boolean).map(i => i === '-' ? h('hr') : h('button', { role: 'menuitem', disabled: !i.run, onclick: () => { menu.hidePopover(); i.run(); } }, h('span', {}, i.label), i.note && h('small', {}, i.note))));
  (document.querySelector('dialog[open]') || document.body).append(menu); // a menu outside an open dialog would be dead
  menu.showPopover();
  const b = menu.getBoundingClientRect();
  menu.style.left = Math.max(6, Math.min(x, innerWidth - b.width - 6)) + 'px';
  menu.style.top = Math.max(6, Math.min(y, innerHeight - b.height - 6)) + 'px';
  menu.querySelector('button:enabled')?.focus();
}
menu.addEventListener('toggle', e => { if (e.newState === 'closed') draw(); });
menu.addEventListener('keydown', e => {
  const all = [...menu.querySelectorAll('button:enabled')], i = all.indexOf(document.activeElement);
  const to = { ArrowDown: i + 1, ArrowUp: i - 1, Home: 0, End: all.length - 1 }[e.key];
  if (to == null) return;
  e.preventDefault();
  all[(to + all.length) % all.length].focus();
});
// A folder that holds several games can be marked in one go.
const folderOf = c => c.path.replace(/[\\/][^\\/]*$/, '');
function together(g) {
  const now = !!g.adult, tops = [...S.settings.roots, S.settings.shelf].map(p => p.replace(/[\\/]+$/, ''));
  return [...new Set(g.copies.map(folderOf))].filter(p => !tops.includes(p)).map(p => [p, S.games.filter(x => !!x.adult === now && x.copies.some(c => folderOf(c) === p))]).filter(([, all]) => all.length > 1)
    .map(([p, all]) => ({ label: now ? `Take all ${all.length} games in this folder out of 18+` : `Mark all ${all.length} games in this folder as 18+`, note: p,
      run: () => ask(now ? 'Take them all out of 18+?' : 'Mark them all as 18+?', h('p', {}, `This is for ${all.length} games in ${p}.`), now ? 'Take them out' : 'Mark them', async () => { for (const x of all) await post('edit', { id: lead(x).id, adult: !now }); }) }));
}
// Any folder around a game can be left out, up to the folder that Attic was told to read.
function ignoreFolder(g) {
  const tops = [...S.settings.roots, S.settings.shelf].map(p => p.replace(/[\\/]+$/, '')), inside = (p, d) => p === d || p.startsWith(d) && /[\\/]/.test(p[d.length]);
  const all = new Set();
  for (const c of g.copies) {
    const top = tops.find(t => inside(c.path, t));
    let p = c.source !== 'folder' && c.path === c.main && !isLocal(c) ? folderOf(c) : c.path; // a loose file has no folder of its own
    if (!top) all.add(p); else for (; p.length > top.length; p = p.replace(/[\\/][^\\/]*$/, '')) all.add(p);
  }
  if (!all.size) return ask('This game has no folder of its own', h('p', {}, 'It is a single file beside your other games, so Attic can only hide it.'));
  const d = $('ask'), leave = p => attempt(async () => { d.close(); await post('settings', { settings: { ...S.settings, ignore: [...S.settings.ignore, p] } }); if ($('game').open) putBack(); });
  ask('Which folder should Attic ignore?', [h('p', {}, 'Its games leave the shelves. Nothing in the folder changes, and you can take it off the list in Settings.'),
    h('div', { className: 'list' }, [...all].map(p => h('button', { onclick: leave(p) }, p, h('small', {}, plural(S.games.filter(x => x.copies.some(c => inside(c.path, p))).length, 'game')))))]);
  d.querySelector('.actions button').textContent = 'Cancel';
}
const reveal = (c, what) => attempt(() => post('open', { id: c.id, what }));
function gameMenu(g, inPanel) {
  const c = lead(g), a = copyAction(c), drive = onDrive(g), short = p => p.split(/[\\/]/).pop(), packed = drive.find(x => x.source === 'archive' && !x.offline), local = g.copies.filter(x => isLocal(x) || x.dir);
  const newer = older(g) && g.copies.find(x => x.id === g.compare.newer);
  return [
    { label: a.label, run: a.run }, newer && { label: copyAction(newer).label, note: ver(newer.version), run: copyAction(newer).run },
    c.dir && { label: 'Pack away…', run: c.running ? null : attempt(() => packAway(c)) },
    !inPanel && { label: 'Details', run: () => show(g.key) },
    '-',
    ...local.slice(0, 3).map(x => ({ label: 'Open its folder on this computer', note: local.length > 1 && short(x.dir || x.path), run: reveal(x, x.dir ? 'game' : 'source') })),
    ...drive.slice(0, 6).map(x => ({ label: 'Open its folder on the drive', note: drive.length > 1 && short(x.path), run: x.offline ? null : reveal(x, 'source') })),
    { label: 'Copy the folder path', run: attempt(() => navigator.clipboard.writeText(c.dir || c.path)) },
    '-',
    packed && { label: 'Check the archive for damage', run: S.jobs.some(j => j.copy === packed.id && j.state !== 'failed') ? null : attempt(() => post('check', { id: packed.id })) },
    hasSaves(g) && { label: 'Back up its saves', run: attempt(() => backUp([g])) },
    { label: 'Edit title, cover and details…', run: () => editDetails(g) },
    S.settings.steam && { label: 'Search the stores for it…', run: () => findInStores(g) },
    g.meta?.appid && !mixed(g) && { label: `Remove the ${storeName(g.meta)} match`, note: g.meta.name, run: unmatch(c) },
    g.meta?.appid && { label: `Open its ${storeName(g.meta)} page`, note: g.meta.near && g.meta.name, run: () => visit(pageURL(g.meta.store, g.meta)) },
    { label: g.adult ? 'Not an 18+ game' : 'Mark as 18+', run: attempt(() => post('edit', { id: c.id, adult: !g.adult })) },
    ...together(g),
    { label: 'Ignore its folder…', run: () => ignoreFolder(g) },
    { label: gone(g) ? 'Stop hiding' : 'Hide from the shelves', run: attempt(async () => { await post('edit', { id: c.id, hide: !gone(g) }); if ($('game').open) putBack(); }) },
  ];
}
const homeMenu = () => [
  { label: 'Rescan the library', run: S.scan.active ? null : attempt(() => post('scan')) },
  { label: S.view === 'spines' ? 'Show covers' : 'Show spines', run: () => setView(S.view === 'spines' ? 'covers' : 'spines') },
  { label: 'Settings', run: openSettings }, { label: 'Keyboard shortcuts', note: '?', run: showKeys },
];
document.addEventListener('contextmenu', e => {
  if (menu.contains(e.target)) return e.preventDefault();
  if (e.target.closest('input, select, textarea') || String(getSelection()) || !S.settings?.roots.length) return; // the browser's own menu can copy and paste
  const key = (e.target.closest('[data-key]') || e.target.closest('.case, .spine')?.querySelector('[data-key]'))?.dataset.key || (e.target.closest('#game') && S.open);
  const g = S.games.find(x => x.key === key);
  if (!g && document.querySelector('dialog[open]')) return;
  e.preventDefault();
  openMenu(e, g ? gameMenu(g, !!e.target.closest('#game')) : homeMenu());
});

// ---- small dialogs ----
function ask(title, body, yes, run) {
  const d = $('ask');
  d.replaceChildren(h('h2', {}, title), ...[body].flat().filter(Boolean), h('div', { className: 'actions' },
    yes && h('button', { className: 'main', onclick: attempt(async () => { d.close(); await run(); }) }, yes), h('button', { onclick: () => d.close() }, yes ? 'Cancel' : 'OK')));
  if (!d.open) d.showModal();
}

// What the user wrote beats what the store says.
const told = g => ({ tags: g.own?.tags || [], ...Object.fromEntries(['about', 'year', 'studio', 'genres'].map(k => [k, g.own?.[k] || g.meta?.[k] || ''])) });
function editDetails(g) {
  const d = $('ask'), it = told(g), own = g.own || {}, error = h('p', { className: 'bad-text', role: 'alert' });
  let cover = own.cover || '', picture = '';
  const title = h('input', { value: g.title }), about = h('textarea', { value: it.about, rows: 5 }), year = h('input', { value: it.year, inputMode: 'numeric', pattern: '[0-9]{4}', title: 'Four digits, such as 2019' }), studio = h('input', { value: it.studio }), genres = h('input', { value: it.genres, placeholder: 'Adventure, Puzzle' });
  const tags = h('input', { value: it.tags.join(', '), placeholder: 'Co-op, Finished' }), adult = h('input', { type: 'checkbox', checked: !!g.adult });
  const box = h('div', { className: 'pic' }), file = h('input', { type: 'file', accept: 'image/*', hidden: true, onchange: async () => {
    error.textContent = '';
    try { if (file.files[0]) picture = await shrink(file.files[0]); } catch { error.textContent = 'This file is not a picture that Attic can read.'; }
    file.value = '';
    preview();
  } });
  const drop = h('button', { type: 'button', onclick: () => { cover = picture = ''; preview(); } }, 'Remove my picture');
  const preview = () => { const src = picture || coverURL({ ...g, own: { cover } }); box.replaceChildren(src ? h('img', { src, alt: 'Cover' }) : h('span', {}, 'No cover')); drop.hidden = !cover && !picture; };
  preview();
  const mine = (input, k) => input.value.trim() === (g.meta?.[k] || '') ? '' : input.value; // what equals the store's text keeps following the store
  d.replaceChildren(h('h2', {}, 'Edit details'), h('form', { onsubmit: async e => {
    e.preventDefault();
    error.textContent = '';
    try {
      await post('edit', { id: lead(g).id, title: title.value.trim() === g.title ? undefined : title.value, adult: adult.checked === !!g.adult ? undefined : adult.checked, picture,
        own: { about: mine(about, 'about'), year: mine(year, 'year'), studio: mine(studio, 'studio'), genres: mine(genres, 'genres'), tags: tags.value.split(','), cover } });
      d.close();
    } catch (x) { error.textContent = sentence(x.message); }
  } },
    h('div', { className: 'pics' }, box, h('div', {}, h('button', { type: 'button', onclick: () => file.click() }, 'Choose a cover…'), drop, file, h('label', { className: 'check' }, adult, '18+ game', apart18() && h('small', {}, 'Moves it to the 18+ list.')))),
    h('label', {}, 'Title', title, h('small', {}, 'Only changes the name in Attic, never the folder.')),
    h('label', {}, 'Description', about),
    h('div', { className: 'pair' }, h('label', {}, 'Year', year), h('label', {}, 'Studio', studio)),
    h('label', {}, 'Genres', genres),
    h('label', {}, 'Tags', tags, h('small', {}, 'Your own words, with commas between them. The search box finds them too.')),
    h('p', { className: 'hint' }, 'What you write here stays when the store match changes. Clear a field to go back to what Attic found.'),
    error, h('div', { className: 'actions' }, h('button', { className: 'main' }, 'Save'), h('button', { type: 'button', onclick: () => d.close() }, 'Cancel'))));
  if (!d.open) d.showModal();
}
async function shrink(file) {
  const b = await createImageBitmap(file), k = Math.min(1, 900 / Math.max(b.width, b.height)), c = h('canvas', { width: Math.round(b.width * k), height: Math.round(b.height * k) });
  c.getContext('2d').drawImage(b, 0, 0, c.width, c.height);
  return c.toDataURL('image/jpeg', .88);
}

// The user picks the store page for a game.
function findInStores(g) {
  const d = $('ask'), id = lead(g).id, q = h('input', { value: g.title, 'aria-label': 'Search for' }), note = h('p', { className: 'hint', role: 'status' }), list = h('div', { className: 'list results' }), hint = h('p', { className: 'hint' });
  let turn = 0, store = g.meta?.store || '';
  const tabs = h('div', { className: 'tabs', role: 'group', 'aria-label': 'Store' }, Object.entries(stores).map(([k, name]) => h('button', { type: 'button', 'data-store': k, onclick: () => { store = k; search(); } }, name)));
  const isAddress = s => /\w\.(com|io)\//.test(s);
  const link = item => async () => {
    const now = ++turn;
    note.textContent = `Getting “${item.name}” from ${stores[store]}…`;
    try { await post('match', { id, store, app: item.id, ref: item.ref }); if (now === turn) d.close(); } catch (e) { if (now === turn) note.textContent = sentence(e.message); }
  };
  const search = async () => {
    const now = ++turn, asked = q.value.trim(), at = isAddress(asked) && [[/steampowered\.com/, ''], [/gog\.com/, 'gog'], [/itch\.io/, 'itch'], [/epicgames\.com/, 'epic']].find(([re]) => re.test(asked));
    if (at) store = at[1];
    const name = stores[store], used = store, tell = term => hint.replaceChildren(`You can also paste the address of its ${name} page. `, site(searchURL[used] + encodeURIComponent(term), `Look on the ${name} site`),
      ...(used === 'itch' && S.itch ? ['. Missing an adult game? Turn on “Show content marked as adult in search & browse” in ', site('https://itch.io/user/settings', 'your itch.io settings'), '. itch.io leaves some of them out of every search. For those, paste the address of the page.'] : []));
    for (const b of tabs.children) b.setAttribute('aria-pressed', b.dataset.store === store);
    tell(isAddress(asked) ? g.title : asked);
    list.hidden = true;
    note.textContent = '';
    if (store === 'itch' && !S.itch) { list.hidden = false; return list.replaceChildren(keyForm()); }
    if (!asked) return;
    note.textContent = 'Searching…';
    let r;
    try { const a = await fetch(`/api/find?store=${store}&q=${encodeURIComponent(asked)}`); r = await a.json(); if (!a.ok) throw new Error(r.error); } catch (e) { r = { error: e.message }; }
    if (now !== turn) return;
    note.textContent = r.error ? sentence(r.error) : !r.items.length ? `${name} found nothing. Try fewer words or another store.` : plain(r.used) !== plain(asked) ? `Nothing for the whole title, so these are for “${r.used}”.` : 'Pick the right one.';
    if (store === 'itch') note.append(' ', h('button', { type: 'button', className: 'quiet', onclick: attempt(async () => { await post('key', { store: 'itch' }); S.itch = false; search(); }) }, 'Forget my key'));
    list.hidden = !r.items?.length;
    list.replaceChildren(...(r.items || []).map(x => h('div', {}, h('button', { onclick: link(x) }, h('img', { src: x.image, alt: '', loading: 'lazy', referrerPolicy: 'no-referrer' }), h('span', {}, x.name, x.note && h('small', {}, x.note), x.id === g.meta?.appid && store === (g.meta.store || '') && h('small', {}, 'Used now'))), site(pageURL(store, x), `${name} page`))));
    if (r.used && !isAddress(asked)) tell(r.used);
  };
  const keyForm = () => {
    const key = h('input', { type: 'password', autocomplete: 'off', required: true, 'aria-label': 'itch.io key' }), error = h('p', { className: 'bad-text', role: 'alert' });
    return h('form', { className: 'key', onsubmit: async e => {
      e.preventDefault();
      error.textContent = '';
      try { await post('key', { store: 'itch', key: key.value }); S.itch = true; search(); } catch (x) { error.textContent = sentence(x.message); }
    } }, h('p', {}, 'itch.io lets a program search only with a key from your own account, which is free. ', site('https://itch.io/api-keys', 'Open your itch.io keys'), ', make a new one there, and paste it here.'),
      h('div', { className: 'row' }, key, h('button', {}, 'Use this key')), error,
      h('small', {}, 'The key opens your whole itch.io account, so keep it to yourself. Attic stores it on this computer and sends it only to itch.io.'));
  };
  d.replaceChildren(h('h2', {}, 'Find it in a store'), tabs, hint,
    h('form', { onsubmit: e => { e.preventDefault(); search(); } }, h('div', { className: 'row' }, q, h('button', { className: 'main' }, 'Search'))), note, list,
    h('div', { className: 'actions' }, !mixed(g) && h('button', { onclick: attempt(async () => { await post('edit', { id, unmatch: true }); d.close(); }) }, g.meta?.appid ? 'Remove the match' : 'No store has it'), h('button', { onclick: () => d.close() }, 'Cancel')));
  if (!d.open) d.showModal();
  q.select();
  search();
}
const say = text => ask('That did not work', h('p', {}, text));

async function browse(path, done, files) {
  const d = $('picker'), r = await fetch('/api/browse?path=' + encodeURIComponent(path)), b = await r.json();
  if (!r.ok) { if (path) return browse('', done, files); return say(b.error); }
  const go = p => () => browse(p, done, files), pick = p => attempt(async () => { d.close(); await done(p); });
  d.replaceChildren(h('h2', {}, files ? 'Choose what starts this game' : 'Choose a folder'), h('p', { className: 'hint' }, b.path || 'This computer'),
    h('div', { className: 'list' }, b.path && h('button', { onclick: go(b.up) }, 'Up one level'), b.dirs.map(p => h('button', { onclick: go(p) }, b.path ? p.split(/[\\/]/).pop() : p)),
      files && b.files.map(p => h('button', { onclick: pick(p) }, h('b', {}, p.split(/[\\/]/).pop())))),
    h('div', { className: 'actions' }, !files && b.path && h('button', { className: 'main', onclick: pick(b.path) }, 'Use this folder'), h('button', { onclick: () => d.close() }, 'Cancel')));
  if (!d.open) d.showModal();
}

function settingsForm(label, done) {
  const s = S.settings;
  const roots = h('div', { className: 'rows' }), shelf = h('input', { value: s.shelf, required: true }), backups = h('input', { value: s.backups, required: true });
  const limit = h('input', { type: 'number', min: 0, value: s.limitGB || '', placeholder: 'No limit' }), steam = h('input', { type: 'checkbox', checked: s.steam }), motion = h('input', { type: 'checkbox', checked: !still() });
  const error = h('p', { className: 'bad-text', role: 'alert' });
  const finder = (input, from = '') => h('button', { type: 'button', onclick: () => browse(input.value || from, p => { input.value = p; }) }, 'Browse');
  const adder = (rows, label, about, from) => {
    const more = h('button', { type: 'button', className: 'more', onclick: () => add('').focus() }, label);
    const add = value => {
      const input = h('input', { value, required: true, ...about });
      const row = h('div', { className: 'row' }, input, finder(input, from), h('button', { type: 'button', className: 'remove', onclick: () => { row.remove(); more.focus(); } }, 'Remove'));
      rows.append(row);
      return input;
    };
    return [more, add];
  };
  const ignore = h('div', { className: 'rows any' });
  const [more, addRoot] = adder(roots, 'Add another folder', { placeholder: 'D:\\Games', 'aria-label': 'Folder with games' });
  const [moreIgnored, addIgnored] = adder(ignore, 'Ignore a folder', { placeholder: 'D:\\Games\\Tools', 'aria-label': 'Folder to ignore' }, s.roots[0]);
  for (const r of s.roots.length ? s.roots : ['']) addRoot(r);
  s.ignore.forEach(addIgnored);
  const listed = rows => [...rows.querySelectorAll('input')].map(i => i.value);
  return h('form', { onsubmit: async e => {
    e.preventDefault();
    error.textContent = '';
    try { await post('settings', { settings: { roots: listed(roots), ignore: listed(ignore), shelf: shelf.value, backups: backups.value, limitGB: Number(limit.value) || 0, steam: steam.checked } }); setMotion(motion.checked); done?.(); } catch (x) { error.textContent = x.message; }
  } },
    h('div', { className: 'field', role: 'group', 'aria-label': 'Games on your drive' }, 'Games on your drive', roots, more, h('small', {}, 'Network drives work. Attic never changes anything in these folders.')),
    done && h('div', { className: 'field', role: 'group', 'aria-label': 'Folders to ignore' }, 'Folders to ignore', ignore, moreIgnored, h('small', {}, 'Attic doesn’t look in these, on the drive or on this computer. You can also right-click a game and ignore its folder.')),
    h('label', {}, 'Games on this computer', h('div', { className: 'row' }, shelf, finder(shelf)), h('small', {}, 'Attic lists what is installed here and unpacks games to it. Most installers will suggest it too. It can’t be inside a folder above.')),
    h('label', {}, 'Use at most this many GB for unpacked games', limit, h('small', {}, 'When it is full, Attic offers to pack away what you played longest ago.')),
    done && h('label', {}, 'Backups of saves', h('div', { className: 'row' }, backups, finder(backups)), h('small', {}, 'Another drive is safest. Backups made before stay where they are. Attic knows where games keep their saves from the ', site('https://github.com/mtkennerly/ludusavi-manifest', 'Ludusavi list'), ', made from PCGamingWiki. It downloads the whole list, so nobody learns which games you have.')),
    h('label', { className: 'check' }, steam, 'Get titles, covers and descriptions from Steam', h('small', {}, 'Sends the cleaned-up titles to the Steam store search, and nothing else. The other stores are asked only when you search there.')),
    done && h('label', { className: 'check' }, motion, 'Animate games when I open and close them', h('small', {}, 'Plays even when animation effects are switched off in Windows.')),
    done && h('p', { className: 'hint' }, 'Press ? on the shelf to see the keyboard shortcuts.'),
    done && aboutUpdates(),
    error, h('div', { className: 'actions' }, h('button', { className: 'main' }, label), done && h('button', { type: 'button', onclick: done }, 'Cancel')));
}

// ---- wiring ----
let edge = 0; // where the games start, below what stays on screen
function measure() {
  const bar = getComputedStyle($('bar')).position === 'sticky' ? $('bar').offsetHeight : 0, root = document.documentElement.style;
  edge = bar + (document.querySelector('.letters')?.offsetHeight || 0);
  root.setProperty('--bar', bar + 'px');
  root.setProperty('--top', edge + 'px');
}
new ResizeObserver(measure).observe($('bar'));
const afresh = () => { draw(); scrollTo(0, 0); }; // another list starts at its beginning
$('search').addEventListener('input', e => { S.query = e.target.value; afresh(); });
$('sort').value = S.sort;
$('sort').addEventListener('change', e => { store.set('sort', S.sort = e.target.value); afresh(); });
const setView = v => { store.set('view', S.view = v); afresh(); };
$('views').addEventListener('click', e => { if (e.target.dataset.view) setView(e.target.dataset.view); });
$('rescan').addEventListener('click', attempt(() => post('scan')));
function openSettings() { const d = $('ask'); d.replaceChildren(h('h2', {}, 'Settings'), h('br'), settingsForm('Save', () => d.close())); d.showModal(); }
$('settings').addEventListener('click', openSettings);

// ---- updates ----
// Attic puts a new version in its own place and starts it. This page then talks to the new one, and loads itself again.
function drawUpdate() {
  const b = $('update'), { newer, busy } = S.update;
  b.hidden = !newer;
  b.disabled = !!busy;
  b.textContent = busy ? 'Updating…' : `Update to ${newer}`;
}
$('update').addEventListener('click', attempt(async () => {
  S.update.busy = true;
  drawUpdate();
  try { await post('update'); } catch (e) { S.update.busy = false; drawUpdate(); throw e; }
}));
const newKey = 'https://github.com/settings/personal-access-tokens/new?name=Attic+updates&description=Lets+Attic+read+its+own+new+versions&expires_in=366&contents=read';
function aboutUpdates() {
  const box = h('div', { className: 'field', role: 'group', 'aria-label': 'New versions' });
  const send = key => async () => {
    try { await post('key', { store: 'github', key }); S.update = (await (await fetch('/api/state')).json()).update; S.github = !!key; fill(); } catch (e) { error.textContent = sentence(e.message); }
  };
  const error = h('p', { className: 'bad-text', role: 'alert' }), input = h('input', { type: 'password', autocomplete: 'off', 'aria-label': 'GitHub key' });
  const fill = () => {
    const { newer, locked } = S.update;
    error.textContent = '';
    box.replaceChildren('New versions', ...!S.version ? [h('small', {}, 'This copy was built by hand, so it does not update itself.')]
      : locked ? [h('small', {}, `This is version ${S.version}. The code is private on GitHub, so Attic can look for new versions only with a key. `, site(newKey, 'Make one that can only read'), ': under “Repository access”, choose “Only select repositories” and pick attic.'),
        h('div', { className: 'row' }, input, h('button', { type: 'button', onclick: () => send(input.value)() }, 'Use this key')), error, h('small', {}, 'Attic stores the key on this computer and sends it only to GitHub.')]
      : [h('small', {}, newer ? `This is version ${S.version}. Version ${newer} is ready: use the button at the top of the page.` : `This is version ${S.version}. Attic looks for a new one each time it starts.`), S.github && h('button', { type: 'button', className: 'more', onclick: send('') }, 'Forget my GitHub key'), error].filter(Boolean));
  };
  fill();
  return box;
}
$('game').addEventListener('close', () => { S.open = null; });
$('game').addEventListener('cancel', e => { if (e.target === $('game')) { e.preventDefault(); putBack(); } });
for (const d of document.querySelectorAll('dialog')) d.addEventListener('click', e => { if (e.target === d) { const r = d.getBoundingClientRect(); if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) d.id === 'game' ? putBack() : d.close(); } });

// ---- keys ----
const keys = [['← →', 'Previous or next game, on the shelf and in an open game'], ['↑ ↓', 'The shelf above or below, once a game is picked'], ['Enter', 'Open the picked game'], ['Esc', 'Put the open game back'],
  ['P', 'In an open game: play it, or whatever its main button says'], ['E', 'In an open game: edit title, cover and details'], ['F', 'In an open game: find it in a store'], ['/', 'Search'], ['?', 'Show this list']];
const showKeys = () => ask('Keyboard shortcuts', h('dl', { className: 'keys' }, keys.flatMap(([k, what]) => [h('dt', {}, k.split(' ').map(x => h('kbd', {}, x))), h('dd', {}, what)])));
// The games on the page in the order you see them, each one once.
const inOrder = () => { const seen = new Set(); return [...$('main').querySelectorAll('[data-key]')].filter(e => !seen.has(e.dataset.key) && seen.add(e.dataset.key)); };
let spot = -1; // where the last game was: a game can leave the list while it is open, and the next one takes its place
const remember = key => { const i = inOrder().findIndex(e => e.dataset.key === key); if (i >= 0) spot = i; return i; };
function beside(key, by) {
  const i = remember(key), to = i < 0 ? by > 0 ? spot : spot - 1 : i + by;
  return inOrder()[to];
}
function above(now, by) {
  const middle = r => r.left + r.width / 2, r = now.getBoundingClientRect();
  let best, least = Infinity;
  for (const e of inOrder()) {
    const q = e.getBoundingClientRect(), down = (q.bottom - r.bottom) * by, far = Math.round(down / 20) * 1e5 + Math.abs(middle(q) - middle(r));
    if (down > 40 && far < least) [best, least] = [e, far]; // a picked spine stands out a little, so its own row is not exactly level
  }
  return best;
}
function pick(e) { if (e) { e.focus({ preventScroll: true }); e.scrollIntoView({ block: 'nearest' }); remember(e.dataset.key); } }
function turnTo(e, by) {
  const d = $('game');
  flight?.remove();
  d.classList.remove('landing');
  if (away) away = e.dataset.key;
  show(e.dataset.key);
  leaveGap();
  e.scrollIntoView({ block: 'nearest' }); // so that it can be put back in sight
  d.scrollTop = 0;
  d.focus();
  if (!still()) d.querySelector('.top').animate([{ transform: `translateX(${by * 26}px)`, opacity: 0 }, { transform: 'none', opacity: 1 }], { duration: 180, easing: 'ease-out' });
}
document.addEventListener('keydown', e => {
  const d = $('game'), across = { ArrowLeft: -1, ArrowRight: 1 }[e.key], along = { ArrowUp: -1, ArrowDown: 1 }[e.key];
  if (e.defaultPrevented || e.ctrlKey || e.altKey || e.metaKey || menu.contains(e.target) || document.querySelector('dialog[open]:not(#game)')) return;
  if (e.target === $('search') && along === 1) { e.preventDefault(); return pick(inOrder()[0]); }
  if (e.target.closest?.('input, select, textarea') || !S.settings?.roots.length) return;
  const letters = { '/': () => !d.open && $('search').focus(), '?': showKeys };
  if (d.open) Object.assign(letters, { p: () => d.querySelector('.actions .main:enabled')?.click(), e: () => editDetails(S.games.find(g => g.key === S.open)), f: () => S.settings.steam && findInStores(S.games.find(g => g.key === S.open)) });
  const run = letters[e.key.toLowerCase()];
  if (run) { e.preventDefault(); if (!e.repeat) run(); return; }
  if (d.open) {
    const next = across && beside(S.open, across);
    if (across) e.preventDefault();
    if (next) turnTo(next, across);
    return;
  }
  if (!across && !along) return;
  const now = document.activeElement?.closest?.('.case, .spine')?.querySelector('[data-key]');
  if (!now && along) return; // the page scrolls
  e.preventDefault();
  if (now) return pick(across ? beside(now.dataset.key, across) : above(now, along));
  const all = inOrder(), seen = x => { const r = x?.getBoundingClientRect(); return r && r.top >= edge && r.bottom <= innerHeight; };
  pick(seen(all[spot]) ? all[spot] : all.find(seen) || all[0]);
});

let timer, asking = false;
async function poll() {
  clearTimeout(timer);
  if (asking) { timer = setTimeout(poll, 200); return; }
  asking = true;
  let wait = 2500;
  try {
    const s = await (await fetch('/api/state?rev=' + S.rev)).json();
    const jobs = JSON.stringify(s.jobs.map(j => [j.copy, j.state])), changed = s.games || jobs !== S.jobSig;
    if (S.version != null && s.version !== S.version) return location.reload();
    Object.assign(S, s, { jobSig: jobs });
    drawUpdate();
    drawNotice();
    drawJobs();
    if (changed) draw();
    if (s.games && !s.covers.active) learnTints();
    if (s.jobs.some(j => j.state !== 'failed') || s.scan.active || s.saving.active) wait = 800;
  } catch (e) {
    console.error(e);
    $('notice').textContent = S.update?.busy ? 'The new version of Attic is starting.' : 'Attic has closed. Start it again from its icon, and this page will reconnect.';
    S.rev = 0;
  }
  asking = false;
  timer = setTimeout(poll, wait);
}
poll();
