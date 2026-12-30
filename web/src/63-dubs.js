/* ================= ОЗВУЧКА СЕРИАЛА =================
   У сериала раздач в разных озвучках много, и смотреть его обычно хотят в
   одной. Выбор помнит демон (dubs.json), и он работает везде:
   - в карточке сериала остаются раздачи только с этой озвучкой, «Смотреть
     лучшую» выбирает среди них;
   - подписка считает новой серию только в этой озвучке;
   - VLC и mpv открываются сразу с нужной дорожкой, если в файле их несколько.
   Озвучку раздачи видно по названию: «… | LostFilm», «HDRezka Studio». */
const dubState = { prefs: null, studios: [], busy: null };
function loadDubPrefs(force) {
  if (dubState.prefs && !force) return Promise.resolve(dubState.prefs);
  if (dubState.busy) return dubState.busy;
  dubState.busy = api('/api/dubs')
    .then(j => { dubState.prefs = (j && j.prefs) || {}; dubState.studios = (j && j.studios) || []; return dubState.prefs; })
    .catch(() => { dubState.prefs = dubState.prefs || {}; return dubState.prefs; })
    .finally(() => { dubState.busy = null; });
  return dubState.busy;
}
/* dubKeysOf — под какими именами мог быть запомнен выбор: раздача называется
   «Русское / English / Сезон…», а выбор сделан в карточке «Русское». Ключ —
   как у демона (normTitle): без регистра, знаков и с «ё» → «е». */
function dubKeysOf(title) {
  const raw = String(title || '');
  const out = new Set();
  const add = s => { const k = subsKey(s); if (k.length >= 2) out.add(k); };
  add(raw);
  add(subsName(raw));
  raw.split(' / ').forEach(part => add(subsName(part.trim())));
  add(cleanSearchTitle(raw).q);
  return [...out];
}
function dubFor(title) {
  const p = dubState.prefs || {};
  for (const k of dubKeysOf(title)) if (p[k]) return p[k];
  return '';
}
// releaseHasDub — есть ли в раздаче эта озвучка (студии нет в списке — ищем
// её название словом).
function releaseHasDub(title, dub) {
  if (!dub) return true;
  if (dubsOf(title).includes(dub)) return true;
  if (DUB_STUDIOS.some(([n]) => n === dub)) return false;
  const k = subsKey(dub);
  return !!k && (' ' + subsKey(title) + ' ').includes(' ' + k + ' ');
}
/* setDubFor запоминает выбор и переносит его в подписку на этот сериал. */
async function setDubFor(series, dub) {
  const name = String(series || '').trim();
  if (!name) return;
  if (dubState.busy) await dubState.busy;
  try {
    const j = await api('/api/dubs', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ series: name, dub: dub || '' }) });
    dubState.prefs = dubState.prefs || {};
    const k = (j && j.series) || subsKey(name);
    if (j && j.dub) dubState.prefs[k] = j.dub; else delete dubState.prefs[k];
  } catch (e) { toast('Озвучка не запомнена: ' + e.message, true); return; }
  const key = subsKey(name);
  const sub = (state.subs || []).find(s => subsKey(s.title) === key || subsKey(s.query) === key);
  if (sub && (sub.dub || '') !== (dub || '')) {
    try { await subsAction('dub', { id: sub.id, dub: dub || '' }); sub.dub = dub || ''; } catch { /* подписка вне сети — останется как была */ }
  }
  return sub || null;
}
// Выбор доступен даже у раздач без пометки студии в названии.
function voicePicker(value) {
  return html`<label class="row" style="flex-wrap:wrap;gap:8px;margin:8px 0">
    <span>Озвучка для всех сезонов</span>
    <select data-series-voice style="width:auto;max-width:100%">${raw(subsDubOptions(value))}<option value="__custom">Указать другую…</option></select>
    <span class="page-sub">VLC и mpv проверяют дорожку в каждой серии</span></label>`;
}
function bindVoicePicker(root, series, title, initial, saved) {
  const select = root.querySelector('[data-series-voice]');
  if (!select) return;
  let value = initial || '';
  function fill() {
    select.innerHTML = subsDubOptions(value) + '<option value="__custom">Указать другую…</option>';
    select.value = value;
  }
  select.disabled = true;
  loadDubPrefs().then(() => {
    value = dubFor(series) || dubFor(title) || value;
    fill(); select.disabled = false;
  });
  select.addEventListener('change', async () => {
    let next = select.value;
    if (next === '__custom') {
      next = (prompt('Название студии, как в подписи дорожки') || '').trim();
      if (!next || next.length > 60) { if (next) toast('Название должно быть не длиннее 60 символов', true); fill(); return; }
    }
    if (next === value) { fill(); return; }
    select.disabled = true;
    const result = await setDubFor(series, next);
    if (result !== undefined) {
      value = dubFor(series);
      saved(value);
      toast('«' + series + '» · все сезоны: ' + (value || 'любая озвучка'));
    }
    fill(); select.disabled = false;
  });
}

/* dubCounts — озвучки в списке раздач с числом раздач, частые первыми. */
function dubCounts(rows) {
  const m = new Map();
  rows.forEach(r => dubsOf(r.title || r.name || '').forEach(d => m.set(d, (m.get(d) || 0) + 1)));
  return [...m.entries()].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0], 'ru'));
}
