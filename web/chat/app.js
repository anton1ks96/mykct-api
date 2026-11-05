// Веб-клиент чатов МойКЦТ для преподавателей и администраторов.
import {ApiError, api, authLost, maybeSignedIn, restore, signIn, signOut, stream, user} from './api.js';
import {MAX_FILES, formatSize, forget, label, prepare, renderAttachments} from './attach.js';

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
};

// ---------- Экраны ----------

function show(screen) {
  for (const id of ['login', 'denied', 'app']) $(id).hidden = id !== screen;
}

async function boot() {
  if (!maybeSignedIn()) {
    show('login');
    return;
  }
  try {
    await restore();
    enter();
  } catch (e) {
    show('login');
    if (!authLost(e)) $('login-error').textContent = e.message;
  }
}

function enter() {
  // Студентам чаты в приложении; сессию сразу отзываем, чтобы не висела месяц
  if (!ROLES[user.role]) {
    signOut();
    show('denied');
    return;
  }
  $('me-name').textContent = user.username;
  $('me-role').textContent = ROLES[user.role];
  state.seen = loadSeen();
  show('app');
  loadChats();
  startStream();
}

// goLogin сбрасывает всё состояние и показывает вход с пояснением.
function goLogin(notice) {
  stopStream();
  Object.assign(state, {chats: [], byId: new Map(), openId: null, feed: null, seen: null, files: []});
  state.pending.clear();
  renderFiles();
  $('chats').replaceChildren();
  $('feed').replaceChildren();
  $('placeholder').hidden = false;
  $('chat-bar').hidden = $('feed').hidden = $('composer').hidden = true;
  $('app').classList.remove('open');
  $('login-error').textContent = notice;
  show('login');
}

function lost() {
  goLogin('Сессия истекла, войдите заново');
}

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
    $('login-error').textContent = [err.message, ...Object.values(err.details || {})].join('. ');
  } finally {
    button.disabled = false;
  }
});

$('denied-back').addEventListener('click', () => show('login'));

$('logout').addEventListener('click', async () => {
  await signOut();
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
  if (authLost(e)) return lost();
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
    state.chats = chats;
    state.byId = new Map(chats.map((c) => [c.id, c]));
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

function chatItem(chat) {
  const last = chat.last_message;
  const button = el('button', {
    type: 'button',
    className: chat.id === state.openId ? 'chat active' : 'chat',
    onclick: () => openChat(chat.id),
  },
  el('span', {className: 'row'},
    el('span', {className: 'title', textContent: chat.title}),
    el('span', {className: 'kind', textContent: KINDS[chat.kind] || chat.kind})),
  el('span', {className: 'row'},
    el('span', {className: 'preview muted', textContent: preview(last)}),
    last && el('time', {className: 'time muted', textContent: shortTime(last.created_at)}),
    isNew(chat) && el('span', {className: 'dot', title: 'Новые сообщения'})));
  return el('li', {}, button);
}

function renderChats() {
  const q = state.search.trim().toLowerCase();
  const items = state.chats.filter((c) => !q || c.title.toLowerCase().includes(q)).map(chatItem);
  if (!items.length) {
    items.push(el('li', {className: 'empty muted', textContent: q ? 'Ничего не найдено' : 'Чатов пока нет'}));
  }
  $('chats').replaceChildren(...items);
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
    loading: false,
    loadingOlder: false,
    catching: false,
    later: [], // События, пришедшие во время загрузки
    refreshed: new Set(), // seq, за свежими ссылками которых уже ходили
  };
}

function openChat(id) {
  const chat = state.byId.get(id);
  if (!chat) return;
  if (state.openId !== id) {
    state.openId = id;
    state.feed = newFeed(id);
    state.files = [];
    renderFiles();
    $('feed').replaceChildren();
    for (const p of pendingOf(id)) {
      p.node = null;
      showPending(p);
    }
    loadLatest(state.feed);
  }
  $('app').classList.add('open');
  renderHeader(chat);
  markSeen(chat);
  renderChats();
  if (chat.can_write) $('text').focus();
}

function renderHeader(chat) {
  $('placeholder').hidden = true;
  $('chat-bar').hidden = $('feed').hidden = false;
  $('chat-title').textContent = chat.title;
  $('chat-kind').textContent = KINDS[chat.kind] || chat.kind;
  $('composer').hidden = !chat.can_write;
}

$('back').addEventListener('click', () => $('app').classList.remove('open'));

function nearBottom() {
  const box = $('feed');
  return box.scrollHeight - box.scrollTop - box.clientHeight < 120;
}

function scrollToBottom() {
  $('feed').scrollTop = $('feed').scrollHeight;
}

// loadLatest грузит последнюю страницу: стыкуется с лентой - сливается, разрыв -
// лента заменяется. Так же после каждого переподключения потока.
async function loadLatest(feed) {
  feed.loading = true;
  try {
    const page = await api('GET', `/chats/${feed.chatId}/messages?limit=${PAGE}`);
    if (state.feed !== feed) return;
    const msgs = page.messages;
    if (feed.msgs.size && msgs.length && msgs[0].seq > feed.max + 1) clearFeed(feed);
    const fresh = feed.msgs.size === 0;
    const stick = fresh || nearBottom();
    for (const m of msgs) upsert(feed, m);
    if (fresh) feed.hasOlder = page.has_more;
    if (stick) scrollToBottom();
  } catch (e) {
    report(e);
  } finally {
    feed.loading = false;
  }
  flushLater(feed);
  fillViewport(feed);
}

// loadOlder догружает историю вверх, не сдвигая то, что на экране.
async function loadOlder() {
  const feed = state.feed;
  if (!feed || !feed.hasOlder || feed.loadingOlder || feed.loading) return;
  feed.loadingOlder = true;
  try {
    const page = await api('GET', `/chats/${feed.chatId}/messages?before_seq=${feed.min}&limit=${PAGE}`);
    if (state.feed !== feed) return;
    const box = $('feed');
    const height = box.scrollHeight;
    for (const m of page.messages) upsert(feed, m);
    feed.hasOlder = page.has_more;
    box.scrollTop += box.scrollHeight - height;
  } catch (e) {
    report(e);
  } finally {
    feed.loadingOlder = false;
  }
  fillViewport(feed);
}

// fillViewport догружает историю, пока лента не заполнит экран: иначе нечем скроллить.
function fillViewport(feed) {
  const box = $('feed');
  if (state.feed === feed && feed.hasOlder && box.scrollHeight <= box.clientHeight + 50) loadOlder();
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
}

// upsert кладёт сообщение в ленту по seq. Уже показанное не перерисовывается,
// только надгробие заменяет живое.
function upsert(feed, msg) {
  if (state.feed !== feed) return;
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
  if (feed.loading || feed.catching) {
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
  if (feed.catching) return;
  feed.catching = true;
  try {
    for (let more = true; more && state.feed === feed;) {
      const page = await api('GET', `/chats/${feed.chatId}/messages?after_seq=${feed.max}&limit=100`);
      if (state.feed !== feed) return;
      const stick = nearBottom();
      for (const m of page.messages) upsert(feed, m);
      if (stick) scrollToBottom();
      more = page.has_more && page.messages.length > 0;
    }
  } catch (e) {
    // Не крутим повтор вхолостую: переподключение потока всё перечитает
    feed.later = [];
    report(e);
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
    msg.attachments?.length > 0 && renderAttachments(msg, (media, fallback) => brokenMedia(msg, media, fallback)),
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
    const page = await api('GET', `/chats/${msg.chat_id}/messages?after_seq=${msg.seq - 1}&limit=1`);
    const fresh = page.messages[0];
    const prev = feed.els.get(msg.seq);
    if (state.feed !== feed || fresh?.seq !== msg.seq || fresh.deleted || !prev) throw new Error('gone');
    const redrawn = renderMessage(fresh);
    feed.msgs.set(fresh.seq, fresh);
    feed.els.set(fresh.seq, redrawn);
    prev.replaceWith(redrawn);
  } catch {
    node.replaceWith(fallback);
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
  const meta = el('div', {className: 'meta'});
  if (p.error) {
    meta.append(
      el('span', {className: 'error', textContent: p.error}),
      el('button', {type: 'button', className: 'link', textContent: 'Повторить', onclick: () => retry(p)}));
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
      if (authLost(e)) return lost();
      // Файл не дошёл до хранилища или заявка протухла: перезалить и повторить раз
      if (e.code === 'ATTACHMENT_NOT_UPLOADED' && attempt === 0) {
        forget(p.files, e.details.attachment_ids || '');
        continue;
      }
      p.status = '';
      p.error = e.message;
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

// ---------- Выбор файлов ----------

function addFiles(list) {
  const files = [...list];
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
  text.style.height = `${Math.min(text.scrollHeight + 2, 160)}px`;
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

$('members-open').addEventListener('click', async () => {
  const chatId = state.openId;
  const list = $('members-list');
  $('members-title').textContent = 'Участники';
  list.replaceChildren(el('li', {className: 'muted', textContent: 'Загрузка…'}));
  $('members').showModal();
  try {
    const {members} = await api('GET', `/chats/${chatId}/members`);
    $('members-title').textContent = `Участники (${members.length})`;
    list.replaceChildren(...(members.length
      ? members.map((m) => el('li', {}, el('span', {textContent: m.name}), el('span', {className: 'muted', textContent: ` · ${m.id}`})))
      : [el('li', {className: 'muted', textContent: 'Участников нет'})]));
  } catch (e) {
    list.replaceChildren(el('li', {className: 'error', textContent: e.message}));
    if (authLost(e)) lost();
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
  if (feed?.chatId === chatId && feed.msgs.has(seq)) upsert(feed, {chat_id: chatId, seq, deleted: true});
  if (state.byId.get(chatId)?.last_message?.seq === seq) refreshSoon();
}

function setStatus(text) {
  $('status').textContent = text;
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
        onEvent(type, data);
      }, alive);
    } catch (e) {
      if (authLost(e)) {
        lost();
        return;
      }
      failed = true;
      if (e instanceof ApiError && e.retryAfter) delay = Math.max(delay, e.retryAfter * 1000);
    } finally {
      clearTimeout(watchdog);
      stop.removeEventListener('abort', cut);
    }

    if (stop.aborted) return;
    if (failed) setStatus('Нет связи, переподключение…');
    await sleep(delay, stop);
    delay = Math.min(delay * 2, 30_000);
  }
}

// Скрытая вкладка не держит поток зря: лимит потоков общий с телефонами.
let hiddenTimer = 0;
document.addEventListener('visibilitychange', () => {
  clearTimeout(hiddenTimer);
  if (document.hidden) {
    hiddenTimer = setTimeout(stopStream, 3 * 60_000);
  } else if (!streamCtl && user && !$('app').hidden) {
    startStream();
  }
});

boot();
