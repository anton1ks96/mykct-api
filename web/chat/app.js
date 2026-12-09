// Веб-клиент чатов МойКЦТ для преподавателей и администраторов.
import {ApiError, SESSION_FLAG, api, authLost, maybeSignedIn, restore, signIn, signOut, stream, user} from './api.js';
import {MAX_FILES, formatSize, forget, label, prepare, renderAttachments, safeURL} from './attach.js';

const $ = (id) => document.getElementById(id);

// el собирает элемент; текст - только через textContent, разметку из данных не строим.
function el(tag, props, ...children) {
  const node = Object.assign(document.createElement(tag), props);
  node.append(...children.filter((c) => c != null && c !== false));
  return node;
}

const KINDS = {group: 'группа', course: 'курс', profile: 'профиль', english: 'английский'};
const ROLES = {admin: 'администратор', teacher: 'преподаватель'};
const PAGE = 50;

const state = {
  chats: [], // В порядке активности, как отдаёт API
  byId: new Map(),
  openId: null,
  feed: null, // Лента открытого чата
  pending: new Map(), // id чата -> свои неотправленные
  queue: Promise.resolve(), // Отправка по одному: порядок как набрали
  seen: null, // id чата -> последний виденный seq, в localStorage
  search: '',
  files: [], // Выбранные к отправке файлы открытого чата
  drafts: new Map(), // id чата -> недописанный текст
};

// ---------- Экраны ----------

const NOTICE_KEY = 'mykct.chat.notice'; // Пояснение для экрана входа сквозь перезагрузку

function show(screen) {
  for (const id of ['login', 'denied', 'app']) $(id).hidden = id !== screen;
}

function takeNotice() {
  try {
    const notice = sessionStorage.getItem(NOTICE_KEY) || '';
    sessionStorage.removeItem(NOTICE_KEY);
    return notice;
  } catch {
    return '';
  }
}

function showLogin(notice) {
  $('login-error').textContent = notice;
  show('login');
}

async function boot() {
  const notice = takeNotice();
  if (!maybeSignedIn()) {
    showLogin(notice);
    return;
  }
  try {
    await restore();
    enter();
    if (notice) toast(notice); // Например, в браузере теперь вошёл другой - сказать, почему он
  } catch (e) {
    showLogin(authLost(e) ? notice : e.message);
  }
}

function enter() {
  // Студентам чаты в приложении; сессию сразу отзываем, чтобы не висела месяц.
  // Не вышло - флаг входа остался, и следующая загрузка повторит отзыв
  if (!ROLES[user.role]) {
    signOut().catch(report);
    show('denied');
    return;
  }
  $('me-name').textContent = user.username;
  $('me-role').textContent = ROLES[user.role];
  state.seen = loadSeen();
  show('app');
  loadChats();
  startStream();
  onVisibility();
}

// goLogin завершает сессию в вкладке целиком: перезагрузка обрывает очередь
// отправки, загрузки, поток и таймеры, а черновик не достаётся следующему.
function goLogin(notice) {
  stopStream();
  try {
    if (notice) sessionStorage.setItem(NOTICE_KEY, notice);
  } catch {
    // Без хранилища вход просто откроется без пояснения
  }
  $('text').value = '';
  location.reload();
}

function lost(e) {
  // Своё пояснение есть у «вошли другим аккаунтом» и у пропавшей сессии
  goLogin(e?.code === 'SESSION_NOT_FOUND' ? e.message : 'Сессия истекла, войдите заново');
}

// Вышли в другой вкладке - эта тоже уходит на вход, а не держит сессию в памяти
window.addEventListener('storage', (e) => {
  if ((e.key === SESSION_FLAG || e.key === null) && !maybeSignedIn() && user) goLogin('');
});

$('login-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const form = e.currentTarget;
  const button = form.querySelector('button');
  $('login-error').textContent = '';
  button.disabled = true;
  try {
    await signIn(form.username.value.trim(), form.password.value, form.remember.checked);
    form.password.value = '';
    enter();
  } catch (err) {
    $('login-error').textContent = err.message;
  } finally {
    button.disabled = false;
  }
});

$('denied-back').addEventListener('click', () => show('login'));

$('logout').addEventListener('click', async () => {
  try {
    await signOut();
  } catch (e) {
    toast(`Не удалось выйти: ${e.message}`);
    return;
  }
  goLogin('');
});

// ---------- Ошибки ----------

let toastTimer = 0;

function toast(text) {
  $('toast').textContent = text;
  $('toast').hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => {
    $('toast').hidden = true;
  }, 5000);
}

function report(e) {
  if (authLost(e)) return lost(e);
  if (!(e instanceof ApiError)) console.error(e);
  toast(e.message || String(e));
}

// ---------- Время ----------

const timeFmt = new Intl.DateTimeFormat('ru-RU', {hour: '2-digit', minute: '2-digit'});
const dayFmt = new Intl.DateTimeFormat('ru-RU', {day: 'numeric', month: 'short'});
const fullFmt = new Intl.DateTimeFormat('ru-RU', {dateStyle: 'long', timeStyle: 'short'});

function isToday(d) {
  return d.toDateString() === new Date().toDateString();
}

function shortTime(iso) {
  const d = new Date(iso);
  return isToday(d) ? timeFmt.format(d) : dayFmt.format(d);
}

function longTime(iso) {
  const d = new Date(iso);
  return isToday(d) ? timeFmt.format(d) : `${dayFmt.format(d)}, ${timeFmt.format(d)}`;
}

// ---------- Отметки «новое» ----------
// У персонала нет непрочитанных на сервере, поэтому что видели - помним локально.

function seenKey() {
  return `mykct.chat.seen.${user.id}`;
}

function loadSeen() {
  try {
    return JSON.parse(localStorage.getItem(seenKey()));
  } catch {
    return null;
  }
}

function saveSeen() {
  try {
    localStorage.setItem(seenKey(), JSON.stringify(state.seen));
  } catch {
    // Хранилище недоступно - отметки проживут до перезагрузки
  }
}

function markSeen(chat) {
  if (!state.seen || (state.seen[chat.id] ?? 0) >= chat.last_seq) return;
  state.seen[chat.id] = chat.last_seq;
  saveSeen();
}

function isNew(chat) {
  return chat.id !== state.openId && chat.last_seq > (state.seen?.[chat.id] ?? 0) &&
    chat.last_message != null && chat.last_message.sender.id !== user.id;
}

// ---------- Список чатов ----------

async function loadChats() {
  try {
    const {chats} = await api('GET', '/chats');
    // Поток мог принести сообщения новее снимка списка: их не откатываем
    const fresher = [];
    const rest = [];
    for (const chat of chats) {
      const old = state.byId.get(chat.id);
      if (old && old.last_seq > chat.last_seq) {
        Object.assign(chat, {last_seq: old.last_seq, last_message: old.last_message});
        fresher.push(chat);
      } else {
        rest.push(chat);
      }
    }
    state.chats = [...fresher, ...rest];
    state.byId = new Map(chats.map((c) => [c.id, c]));
    for (const id of chatNodes.keys()) if (!state.byId.has(id)) chatNodes.delete(id);
    // Первый вход: всё, что уже есть, - не новое
    if (!state.seen) {
      state.seen = Object.fromEntries(chats.map((c) => [c.id, c.last_seq]));
      saveSeen();
    }
    const open = state.byId.get(state.openId);
    if (open) renderHeader(open);
    renderChats();
  } catch (e) {
    report(e);
  }
}

let refreshTimer = 0;

// refreshSoon перечитывает список: появился чат или удалили сообщение из превью.
function refreshSoon() {
  clearTimeout(refreshTimer);
  refreshTimer = setTimeout(loadChats, 1000);
}

function preview(msg) {
  if (!msg) return 'Сообщений пока нет';
  return `${msg.sender.name}: ${msg.content || label(msg)}`;
}

// Узлы списка живут по id чата и обновляются на месте: пересоздание кнопки
// между нажатием и отпусканием съедало бы клик, а заодно и фокус клавиатуры.
const chatNodes = new Map();

function chatNode(chat) {
  let n = chatNodes.get(chat.id);
  if (!n) {
    n = {
      title: el('span', {className: 'title'}),
      kind: el('span', {className: 'kind'}),
      preview: el('span', {className: 'preview muted'}),
      time: el('time', {className: 'time muted'}),
      dot: el('span', {className: 'dot', title: 'Новые сообщения'}),
    };
    n.dot.setAttribute('role', 'img');
    n.dot.setAttribute('aria-label', 'Новые сообщения');
    const id = chat.id;
    n.button = el('button', {type: 'button', className: 'chat', onclick: () => openChat(id)},
      el('span', {className: 'row'}, n.title, n.kind),
      el('span', {className: 'row'}, n.preview, n.time, n.dot));
    n.li = el('li', {}, n.button);
    chatNodes.set(id, n);
  }

  const last = chat.last_message;
  const active = chat.id === state.openId;
  n.button.classList.toggle('active', active);
  if (active) n.button.setAttribute('aria-current', 'true');
  else n.button.removeAttribute('aria-current');
  n.title.textContent = chat.title;
  n.kind.textContent = KINDS[chat.kind] || chat.kind;
  n.preview.textContent = preview(last);
  n.time.textContent = last ? shortTime(last.created_at) : '';
  n.dot.hidden = !isNew(chat);
  return n.li;
}

let renderQueued = false;

// renderChats склеивает перерисовки списка за 50 мс: события всех чатов приходят
// пачками. Таймер, а не кадр: кадров у не отрисовываемой страницы нет вовсе.
function renderChats() {
  if (renderQueued) return;
  renderQueued = true;
  setTimeout(() => {
    renderQueued = false;
    drawChats();
  }, 50);
}

// drawChats двигает только узлы не на своём месте: остальные не трогаются.
function drawChats() {
  const q = state.search.trim().toLowerCase();
  const items = state.chats.filter((c) => !q || c.title.toLowerCase().includes(q)).map(chatNode);
  if (!items.length) {
    items.push(el('li', {className: 'empty muted', textContent: q ? 'Ничего не найдено' : 'Чатов пока нет'}));
  }

  const list = $('chats');
  let cursor = list.firstChild;
  for (const li of items) {
    if (li === cursor) cursor = cursor.nextSibling;
    else list.insertBefore(li, cursor);
  }
  while (cursor) {
    const next = cursor.nextSibling;
    cursor.remove();
    cursor = next;
  }
}

$('search').addEventListener('input', (e) => {
  state.search = e.target.value;
  renderChats();
});

// ---------- Открытый чат ----------

function newFeed(chatId) {
  return {
    chatId,
    msgs: new Map(), // seq -> сообщение или надгробие
    els: new Map(), // seq -> узел ленты
    min: Infinity,
    max: 0,
    hasOlder: false,
    loaded: false, // Последняя страница легла: до этого живые сообщения только копятся
    loading: false,
    loadingOlder: false,
    catching: false,
    gen: 0, // Растёт при замене ленты: ответы запросов к прежней выбрасываются
    later: [], // События, пришедшие во время загрузки
    deleted: new Set(), // Удалённые seq: надгробие побеждает и страницу, снятую до удаления
    refreshed: new Set(), // seq, за свежими ссылками которых уже ходили
    retry: 0, // Таймер повтора загрузки
    waitUntil: 0, // Догрузка пропуска - не раньше этого момента (Retry-After)
    olderAfter: 0, // Подгрузка вверх - не раньше этого момента
  };
}

function saveDraft() {
  if (state.openId) state.drafts.set(state.openId, $('text').value);
}

function openChat(id) {
  const chat = state.byId.get(id);
  if (!chat) return;
  if (state.openId !== id) {
    saveDraft();
    clearTimeout(state.feed?.retry);
    state.openId = id;
    state.feed = newFeed(id);
    state.files = [];
    renderFiles();
    $('feed').replaceChildren();
    for (const p of pendingOf(id)) {
      p.node = null;
      showPending(p);
    }
    $('text').value = state.drafts.get(id) || '';
    loadLatest(state.feed);
  } else if (!state.feed.loaded && !state.feed.loading) {
    loadLatest(state.feed); // Первая загрузка не удалась - клик по чату повторяет
  }
  $('app').classList.add('open');
  renderHeader(chat);
  autosize(); // Только теперь поле видно и знает свою высоту
  markSeen(chat);
  renderChats();
  // На телефоне фокус открыл бы клавиатуру поверх ленты
  if (chat.can_write && matchMedia('(hover: hover)').matches) $('text').focus();
}

function renderHeader(chat) {
  $('placeholder').hidden = true;
  $('chat-bar').hidden = $('feed').hidden = false;
  $('chat-title').textContent = chat.title;
  $('chat-kind').textContent = KINDS[chat.kind] || chat.kind;
  $('composer').hidden = !chat.can_write;
}

// «Назад» на узком экране закрывает чат: скрытая лента не грузится и не
// помечает виденным то, чего пользователь не видит.
$('back').addEventListener('click', () => {
  saveDraft();
  clearTimeout(state.feed?.retry);
  state.openId = null;
  state.feed = null;
  $('feed').replaceChildren();
  $('placeholder').hidden = false;
  $('chat-bar').hidden = $('feed').hidden = $('composer').hidden = true;
  $('app').classList.remove('open');
  renderChats();
});

function nearBottom() {
  const box = $('feed');
  return box.scrollHeight - box.scrollTop - box.clientHeight < 120;
}

function scrollToBottom() {
  $('feed').scrollTop = $('feed').scrollHeight;
}

// retryDelay - пауза перед повтором: не раньше Retry-After и не чаще раза в 3 с.
function retryDelay(e) {
  return Math.max((e?.retryAfter || 0) * 1000, 3000);
}

// loadLatest грузит последнюю страницу: стыкуется с лентой - сливается, разрыв -
// лента заменяется. Так же после каждого переподключения потока.
async function loadLatest(feed) {
  feed.loading = true;
  clearTimeout(feed.retry);
  if (!feed.loaded) $('feed').dataset.state = 'loading';
  try {
    const page = await api('GET', `/chats/${feed.chatId}/messages?limit=${PAGE}`);
    if (state.feed !== feed) return;
    const msgs = page.messages;
    if (feed.msgs.size && msgs.length && msgs[0].seq > feed.max + 1) clearFeed(feed);
    const fresh = feed.msgs.size === 0;
    const stick = fresh || nearBottom();
    for (const m of msgs) upsert(feed, m);
    if (fresh) feed.hasOlder = page.has_more;
    feed.loaded = true;
    feed.waitUntil = 0; // Отменённый выше повтор догрузки сделает flushLater
    $('feed').dataset.state = 'ready';
    if (stick) scrollToBottom();
  } catch (e) {
    if (state.feed !== feed) return;
    report(e);
    if (!feed.loaded) $('feed').dataset.state = 'error';
    // Без повтора пустая лента так и осталась бы пустой, а отложенное - неразобранным
    feed.retry = setTimeout(() => {
      if (state.feed !== feed || feed.loading) return;
      if (feed.loaded) flushLater(feed);
      else loadLatest(feed);
    }, retryDelay(e));
    return;
  } finally {
    feed.loading = false;
  }
  flushLater(feed);
  fillViewport(feed);
}

// loadOlder догружает историю вверх, не сдвигая то, что на экране.
async function loadOlder() {
  const feed = state.feed;
  if (!feed || !feed.loaded || !feed.hasOlder || feed.loadingOlder || feed.loading) return;
  if (Date.now() < feed.olderAfter) return;
  feed.loadingOlder = true;
  const gen = feed.gen;
  try {
    const page = await api('GET', `/chats/${feed.chatId}/messages?before_seq=${feed.min}&limit=${PAGE}`);
    if (state.feed !== feed || feed.gen !== gen) return;
    const box = $('feed');
    const height = box.scrollHeight;
    for (const m of page.messages) upsert(feed, m);
    feed.hasOlder = page.has_more;
    box.scrollTop += box.scrollHeight - height;
  } catch (e) {
    // Сразу не повторяем: следующую попытку даст прокрутка, и не раньше паузы
    feed.olderAfter = Date.now() + retryDelay(e);
    report(e);
    return;
  } finally {
    feed.loadingOlder = false;
  }
  fillViewport(feed);
}

// fillViewport догружает историю, пока лента не заполнит экран: иначе нечем
// скроллить. У скрытой ленты высоты нет - вслепую не грузим.
function fillViewport(feed) {
  const box = $('feed');
  if (state.feed === feed && feed.hasOlder && box.clientHeight > 0 &&
    box.scrollHeight <= box.clientHeight + 50) loadOlder();
}

$('feed').addEventListener('scroll', () => {
  if ($('feed').scrollTop < 300) loadOlder();
});

function clearFeed(feed) {
  for (const node of feed.els.values()) node.remove();
  feed.msgs.clear();
  feed.els.clear();
  feed.min = Infinity;
  feed.max = 0;
  feed.gen++;
}

// upsert кладёт сообщение в ленту по seq. Уже показанное не перерисовывается,
// только надгробие заменяет живое.
function upsert(feed, msg) {
  if (state.feed !== feed) return;
  if (!msg.deleted && feed.deleted.has(msg.seq)) msg = {chat_id: msg.chat_id, seq: msg.seq, deleted: true};
  const old = feed.msgs.get(msg.seq);
  if (old && (old.deleted || !msg.deleted)) return;

  feed.msgs.set(msg.seq, msg);
  feed.min = Math.min(feed.min, msg.seq);
  feed.max = Math.max(feed.max, msg.seq);

  const node = renderMessage(msg);
  const prev = feed.els.get(msg.seq);
  feed.els.set(msg.seq, node);
  if (prev) prev.replaceWith(node);
  else $('feed').insertBefore(node, nextNode(feed, msg.seq));

  if (msg.client_id) dropPending(msg.chat_id, msg.client_id);
}

// nextNode - узел, перед которым встаёт seq: следующий по номеру или первый
// неотправленный (они всегда внизу).
function nextNode(feed, seq) {
  let next = Infinity;
  for (const s of feed.els.keys()) if (s > seq && s < next) next = s;
  return next === Infinity ? $('feed').querySelector(':scope > .pending') : feed.els.get(next);
}

// acceptLive принимает сообщение из потока или ответа на отправку.
function acceptLive(feed, msg) {
  // До первой страницы пропуск не отличить от пустой ленты: догрузка пошла бы с начала чата
  if (!feed.loaded || feed.loading || feed.catching) {
    feed.later.push(msg);
    return;
  }
  // Старее загруженного куска: дырой в середине ленту не портим
  if (msg.seq < feed.min && feed.hasOlder) return;
  if (msg.seq > feed.max + 1) {
    feed.later.push(msg);
    catchUp(feed);
    return;
  }
  upsert(feed, msg);
}

// catchUp догружает пропуск после последнего известного seq.
async function catchUp(feed) {
  if (feed.catching || Date.now() < feed.waitUntil) return;
  feed.catching = true;
  clearTimeout(feed.retry);
  try {
    for (let more = true; more;) {
      const gen = feed.gen;
      const page = await api('GET', `/chats/${feed.chatId}/messages?after_seq=${feed.max}&limit=100`);
      if (state.feed !== feed) return;
      if (feed.gen !== gen) continue; // Ленту заменили - догоняем уже от её конца
      const stick = nearBottom();
      for (const m of page.messages) upsert(feed, m);
      if (stick) scrollToBottom();
      more = page.has_more && page.messages.length > 0;
    }
  } catch (e) {
    if (state.feed !== feed) return;
    // Поток жив, сорвался только запрос: отложенное держим и повторяем после паузы
    report(e);
    const delay = retryDelay(e);
    feed.waitUntil = Date.now() + delay;
    feed.retry = setTimeout(() => {
      feed.waitUntil = 0;
      if (state.feed === feed) catchUp(feed);
    }, delay);
    return;
  } finally {
    feed.catching = false;
  }
  flushLater(feed);
}

function flushLater(feed) {
  if (state.feed !== feed) return;
  for (const m of feed.later.splice(0)) acceptLive(feed, m);
}

function renderMessage(msg) {
  if (msg.deleted) return el('div', {className: 'msg deleted', textContent: 'Сообщение удалено'});

  const node = el('div', {className: msg.sender.id === user.id ? 'msg own' : 'msg'},
    el('div', {className: 'who', textContent: msg.sender.name}),
    msg.attachments?.length > 0 && renderAttachments(msg,
      (media, fallback) => brokenMedia(msg, media, fallback),
      (attId) => openFresh(msg, attId)),
    msg.content && el('div', {className: 'text', textContent: msg.content}));

  const meta = el('div', {className: 'meta'},
    el('time', {className: 'muted', textContent: longTime(msg.created_at), title: fullFmt.format(new Date(msg.created_at))}));
  if (user.role === 'admin') {
    meta.append(el('button', {
      type: 'button',
      className: 'link danger del',
      textContent: 'Удалить',
      onclick: () => removeMessage(msg),
    }));
  }
  node.append(meta);
  return node;
}

// brokenMedia - картинка или видео не загрузились. Ссылка живёт 6 ч: один раз
// перечитать сообщение за свежей, не помогло (HEIC в Chrome) - показать файлом.
async function brokenMedia(msg, media, fallback) {
  const feed = state.feed;
  const node = media.closest('.att') || media;
  if (feed?.chatId !== msg.chat_id || feed.refreshed.has(msg.seq)) {
    node.replaceWith(fallback);
    return;
  }
  feed.refreshed.add(msg.seq);
  try {
    if (!redraw(feed, await refetch(msg))) throw new Error('message gone');
  } catch {
    node.replaceWith(fallback);
  }
}

// refetch перечитывает одно сообщение: в ответе свежие ссылки на вложения.
async function refetch(msg) {
  const page = await api('GET', `/chats/${msg.chat_id}/messages?after_seq=${msg.seq - 1}&limit=1`);
  const fresh = page.messages[0];
  return fresh?.seq === msg.seq && !fresh.deleted ? fresh : null;
}

// redraw заменяет показанное сообщение свежим; false - его в ленте уже нет.
function redraw(feed, fresh) {
  const prev = fresh && state.feed === feed ? feed.els.get(fresh.seq) : null;
  if (!prev) return false;
  const node = renderMessage(fresh);
  feed.msgs.set(fresh.seq, fresh);
  feed.els.set(fresh.seq, node);
  prev.replaceWith(node);
  return true;
}

// openFresh открывает файл, чья ссылка протухла (живёт 6 ч): вкладка заводится
// сразу, пока жив жест пользователя, а адрес ей даётся после перечитывания.
async function openFresh(msg, attId) {
  const tab = window.open('', '_blank');
  if (tab) tab.opener = null;
  try {
    const fresh = await refetch(msg);
    if (state.feed) redraw(state.feed, fresh);
    const url = safeURL(fresh?.attachments.find((a) => a.id === attId)?.url);
    if (!url) throw new ApiError(404, {message: 'Файл больше недоступен'});
    if (tab) tab.location.href = url;
    else toast('Ссылка обновлена, откройте файл ещё раз');
  } catch (e) {
    tab?.close();
    report(e);
  }
}

async function removeMessage(msg) {
  if (!confirm('Удалить сообщение у всех участников чата?')) return;
  try {
    await api('DELETE', `/chats/${msg.chat_id}/messages/${msg.seq}`);
    onDeleted({chat_id: msg.chat_id, seq: msg.seq});
  } catch (e) {
    report(e);
  }
}

// ---------- Отправка ----------

function pendingOf(chatId) {
  let list = state.pending.get(chatId);
  if (!list) state.pending.set(chatId, (list = []));
  return list;
}

function showPending(p) {
  // Уже подтверждённый не возвращаем: иначе он повис бы в ленте вторым разом
  if (!pendingOf(p.chatId).includes(p)) return;
  const meta = el('div', {className: 'meta'});
  if (p.error) {
    meta.append(
      el('span', {className: 'error', textContent: p.error}),
      p.retryable && el('button', {type: 'button', className: 'link', textContent: 'Повторить', onclick: () => retry(p)}),
      el('button', {type: 'button', className: 'link', textContent: 'Убрать', onclick: () => dismiss(p)}));
  } else {
    meta.append(el('span', {className: 'muted', textContent: p.status || 'Отправка…'}));
  }
  const node = el('div', {className: p.error ? 'msg own pending failed' : 'msg own pending'},
    p.files.length > 0 && el('div', {className: 'muted', textContent: p.files.map((f) => f.file.name).join(', ')}),
    p.content && el('div', {className: 'text', textContent: p.content}),
    meta);

  if (p.node?.isConnected) p.node.replaceWith(node);
  else if (state.feed?.chatId === p.chatId) $('feed').append(node);
  p.node = node;
}

function dropPending(chatId, clientId) {
  const list = state.pending.get(chatId);
  const i = list ? list.findIndex((p) => p.clientId === clientId.toLowerCase()) : -1;
  if (i < 0) return;
  list[i].node?.remove();
  list.splice(i, 1);
}

function submit() {
  const feed = state.feed;
  const content = $('text').value.trim();
  if (!feed || (!content && !state.files.length)) return;
  $('text').value = '';
  autosize();

  const p = {
    clientId: crypto.randomUUID(),
    chatId: feed.chatId,
    content,
    files: state.files.map((file) => ({file, id: null, form: null, uploaded: false})),
    status: '',
    error: '',
    node: null,
  };
  state.files = [];
  renderFiles();
  pendingOf(p.chatId).push(p);
  showPending(p);
  scrollToBottom();
  enqueue(p);
}

function enqueue(p) {
  state.queue = state.queue.then(() => deliver(p));
}

// deliver грузит вложения и отправляет сообщение; повтор с тем же client_id
// дубля не создаёт, а уже загруженные файлы второй раз не грузятся.
async function deliver(p) {
  for (let attempt = 0; ; attempt++) {
    if (!pendingOf(p.chatId).includes(p)) return; // Подтверждён или убран, пока ждал очереди
    try {
      const ids = await prepare(p.chatId, p.files, (i, n) => {
        p.status = n > 1 ? `Загрузка ${i} из ${n}…` : 'Загрузка…';
        showPending(p);
      });
      p.status = '';
      const msg = await api('POST', `/chats/${p.chatId}/messages`, {
        client_id: p.clientId,
        content: p.content,
        attachment_ids: ids,
      });
      // Ответ может быть надгробием без client_id: свой pending снимаем по запросу
      dropPending(p.chatId, p.clientId);
      onMessage(msg);
      return;
    } catch (e) {
      if (authLost(e)) return lost(e);
      // Файл не дошёл до хранилища или заявка протухла: перезалить и повторить раз
      if (e.code === 'ATTACHMENT_NOT_UPLOADED' && attempt === 0) {
        forget(p.files, e.details.attachment_ids || '');
        continue;
      }
      p.status = '';
      p.error = e.message;
      // Сеть, перегрузка и сбой сервера проходят повтором, остальные 4xx - нет
      p.retryable = !(e instanceof ApiError) || e.status === 0 || e.status === 429 || e.status >= 500 ||
        e.code === 'ATTACHMENT_NOT_UPLOADED';
      showPending(p);
      return;
    }
  }
}

function retry(p) {
  p.error = '';
  showPending(p);
  enqueue(p);
}

// dismiss убирает неотправленное и возвращает текст и файлы в форму, если она
// этого чата и пуста: поправить и отправить заново.
function dismiss(p) {
  const list = pendingOf(p.chatId);
  list.splice(list.indexOf(p), 1);
  p.node?.remove();
  if (state.openId !== p.chatId) return;
  if (!$('text').value) {
    $('text').value = p.content;
    autosize();
  }
  if (!state.files.length) {
    state.files = p.files.map((f) => f.file);
    renderFiles();
  }
}

// ---------- Выбор файлов ----------

// Разрешённые расширения - из accept у поля выбора, там тот же список, что на сервере
const ALLOWED = new Set($('file-input').accept.split(','));

function addFiles(list) {
  const all = [...list];
  const files = all.filter((f) => ALLOWED.has(f.name.slice(f.name.lastIndexOf('.')).toLowerCase()));
  if (files.length < all.length) toast('Такие файлы не отправить: можно фото, видео mp4/mov и документы');
  if (!files.length) return;
  const room = MAX_FILES - state.files.length;
  if (files.length > room) toast(`В сообщении до ${MAX_FILES} вложений`);
  state.files.push(...files.slice(0, Math.max(room, 0)));
  renderFiles();
}

function renderFiles() {
  $('files').hidden = state.files.length === 0;
  $('files').replaceChildren(...state.files.map((file, i) => el('span', {className: 'chip'},
    el('span', {className: 'name', textContent: file.name}),
    el('span', {className: 'muted', textContent: formatSize(file.size)}),
    el('button', {
      type: 'button',
      title: 'Убрать',
      ariaLabel: `Убрать ${file.name}`,
      textContent: '×',
      onclick: () => {
        state.files.splice(i, 1);
        renderFiles();
      },
    }))));
}

$('attach').addEventListener('click', () => $('file-input').click());

$('file-input').addEventListener('change', (e) => {
  addFiles(e.target.files);
  e.target.value = '';
});

// Картинку из буфера обмена - вложением, текст вставляется как обычно
$('text').addEventListener('paste', (e) => {
  if (!e.clipboardData?.files.length) return;
  e.preventDefault();
  addFiles(e.clipboardData.files);
});

function canAttach() {
  return state.feed != null && !$('app').hidden && !$('composer').hidden;
}

// Файл, брошенный мимо чата, браузер открыл бы вместо приложения
document.addEventListener('dragover', (e) => {
  if (!e.dataTransfer?.types.includes('Files')) return;
  e.preventDefault();
  $('chat').classList.toggle('drop', canAttach());
});

document.addEventListener('dragleave', (e) => {
  if (!e.relatedTarget) $('chat').classList.remove('drop');
});

document.addEventListener('drop', (e) => {
  if (!e.dataTransfer?.types.includes('Files')) return;
  e.preventDefault();
  $('chat').classList.remove('drop');
  if (canAttach()) addFiles(e.dataTransfer.files);
});

function autosize() {
  const text = $('text');
  text.style.height = 'auto';
  // У скрытого поля высоты нет: остаётся высота по умолчанию, иначе сжалось бы в 2px
  if (text.scrollHeight) text.style.height = `${Math.min(text.scrollHeight + 2, 160)}px`;
}

$('composer').addEventListener('submit', (e) => {
  e.preventDefault();
  submit();
});

$('text').addEventListener('input', autosize);

$('text').addEventListener('keydown', (e) => {
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
    e.preventDefault();
    submit();
  }
});

// ---------- Участники ----------

let membersReq = 0; // Номер последнего запроса: ответ прежнего чата не перетирает список

$('members-open').addEventListener('click', async () => {
  const chatId = state.openId;
  const req = ++membersReq;
  const list = $('members-list');
  $('members-title').textContent = 'Участники';
  list.replaceChildren(el('li', {className: 'muted', textContent: 'Загрузка…'}));
  $('members').showModal();
  try {
    const {members} = await api('GET', `/chats/${chatId}/members`);
    if (req !== membersReq || state.openId !== chatId) return;
    $('members-title').textContent = `Участники (${members.length})`;
    list.replaceChildren(...(members.length
      ? members.map((m) => el('li', {}, el('span', {textContent: m.name}), el('span', {className: 'muted', textContent: ` · ${m.id}`})))
      : [el('li', {className: 'muted', textContent: 'Участников нет'})]));
  } catch (e) {
    if (authLost(e)) return lost(e);
    if (req === membersReq) list.replaceChildren(el('li', {className: 'error', textContent: e.message}));
  }
});

$('members-close').addEventListener('click', () => $('members').close());

// ---------- Поток событий ----------

function onEvent(type, data) {
  if (type === 'ready') resync();
  else if (type === 'message') onMessage(data);
  else if (type === 'message_deleted') onDeleted(data);
}

// resync после (пере)подключения: пока потока не было, могло прийти что угодно.
async function resync() {
  await loadChats();
  if (state.feed) await loadLatest(state.feed);
}

function onMessage(msg) {
  const chat = state.byId.get(msg.chat_id);
  if (!chat) {
    refreshSoon();
    return;
  }
  chat.last_seq = Math.max(chat.last_seq, msg.seq);
  if (!msg.deleted && (!chat.last_message || msg.seq >= chat.last_message.seq)) {
    chat.last_message = msg;
    state.chats = [chat, ...state.chats.filter((c) => c !== chat)];
  }

  const feed = state.feed;
  if (feed?.chatId === chat.id) {
    const stick = nearBottom();
    acceptLive(feed, msg);
    if (stick) scrollToBottom();
    if (!document.hidden) markSeen(chat);
  }
  renderChats();
}

function onDeleted({chat_id: chatId, seq}) {
  const feed = state.feed;
  if (feed?.chatId === chatId) {
    feed.deleted.add(seq); // Страница, снятая до удаления, не оживит сообщение
    if (feed.msgs.has(seq)) upsert(feed, {chat_id: chatId, seq, deleted: true});
  }
  if (state.byId.get(chatId)?.last_message?.seq === seq) refreshSoon();
}

// setStatus пишет и в список, и в шапку чата: на узком экране виден только один.
function setStatus(text) {
  $('status').textContent = text;
  $('chat-status').textContent = text;
}

let streamCtl = null;

function startStream() {
  stopStream();
  streamCtl = new AbortController();
  runStream(streamCtl.signal);
}

function stopStream() {
  streamCtl?.abort();
  streamCtl = null;
}

function sleep(ms, signal) {
  return new Promise((resolve) => {
    const timer = setTimeout(resolve, ms);
    signal.addEventListener('abort', () => {
      clearTimeout(timer);
      resolve();
    }, {once: true});
  });
}

// runStream держит поток, пока его не остановят: сервер закрывает его к
// истечению токена, при смене состава и перегрузке - тогда переподключаемся.
async function runStream(stop) {
  for (let delay = 1000; !stop.aborted;) {
    const conn = new AbortController();
    const cut = () => conn.abort();
    stop.addEventListener('abort', cut);
    let watchdog = 0;
    // Ping раз в 15 с: тишина дольше 30 с - соединение мертво
    const alive = () => {
      clearTimeout(watchdog);
      watchdog = setTimeout(cut, 30_000);
    };
    let failed = false;

    if (!$('status').textContent) setStatus('Подключение…');
    try {
      alive();
      await stream(conn.signal, (type, data) => {
        if (type === 'ready') {
          delay = 1000;
          setStatus('');
        }
        // Сбой отрисовки одного события не рвёт поток
        try {
          onEvent(type, data);
        } catch (e) {
          console.error(e);
        }
      }, alive);
    } catch (e) {
      if (authLost(e)) {
        lost(e);
        return;
      }
      failed = true;
      if (e instanceof ApiError && e.retryAfter) delay = Math.max(delay, e.retryAfter * 1000);
    } finally {
      clearTimeout(watchdog);
      stop.removeEventListener('abort', cut);
      conn.abort(); // Любой выход из stream() освобождает соединение
    }

    if (stop.aborted) return;
    if (failed) setStatus('Нет связи, переподключение…');
    await sleep(delay, stop);
    delay = Math.min(delay * 2, 30_000);
  }
}

let hiddenTimer = 0;

// onVisibility: скрытая вкладка не держит поток зря (лимит потоков общий с
// телефонами), а вернувшись, помечает открытый чат виденным.
function onVisibility() {
  clearTimeout(hiddenTimer);
  if (document.hidden) {
    hiddenTimer = setTimeout(stopStream, 3 * 60_000);
    return;
  }
  if (!user || $('app').hidden) return;
  if (!streamCtl) startStream();
  const open = state.byId.get(state.openId);
  if (open) {
    markSeen(open);
    renderChats();
  }
}

document.addEventListener('visibilitychange', onVisibility);

boot();
