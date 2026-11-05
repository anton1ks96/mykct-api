// Клиент API МойКЦТ: вход, токены, запросы и поток событий чатов.
const BASE = '/api/mykct/v1';

// ApiError - отказ API в общем конверте: code - для логики, message - для человека.
export class ApiError extends Error {
  constructor(status, body, retryAfter = 0) {
    const message = body?.message || (status ? `Ошибка сервера (${status})` : 'Нет связи с сервером');
    const details = body?.details || {};
    // У VALIDATION_ERROR причина - в details: без неё видно только «Проверьте поля»
    super(body?.code === 'VALIDATION_ERROR' ? [message, ...Object.values(details)].join('. ') : message);
    this.status = status;
    this.code = body?.code || '';
    this.details = details;
    this.retryAfter = retryAfter;
  }
}

// authLost - сессии больше нет, остаётся только войти заново.
export function authLost(e) {
  return e instanceof ApiError && (e.code === 'SESSION_NOT_FOUND' || e.code === 'INVALID_TOKEN' ||
    (e.code === 'VALIDATION_ERROR' && 'refresh_token' in e.details));
}

// Пользователь и access-токен живут только в памяти вкладки, refresh-токен - в
// HttpOnly-куке: из JS его не видно.
export let user = null;
let access = null;
let refreshing = null;

// Признак входа: без него при загрузке не спрашиваем токен, которого нет. Его
// снятие в одной вкладке другие ловят событием storage.
export const SESSION_FLAG = 'mykct.chat.session';

function flag(on) {
  try {
    if (on) localStorage.setItem(SESSION_FLAG, '1');
    else localStorage.removeItem(SESSION_FLAG);
  } catch {
    // Без хранилища - лишний запрос при загрузке, не больше
  }
}

// maybeSignedIn - была ли в этом браузере сессия, которую стоит восстановить.
export function maybeSignedIn() {
  try {
    return localStorage.getItem(SESSION_FLAG) === '1';
  } catch {
    return true;
  }
}

async function call(method, path, body, token) {
  const headers = {};
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (token) headers.Authorization = `Bearer ${token}`;

  let res;
  try {
    res = await fetch(BASE + path, {
      method,
      headers,
      cache: 'no-store',
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new ApiError(0, null);
  }
  return read(res);
}

async function read(res) {
  if (res.status === 204) return null;
  const data = await res.json().catch(() => null);
  if (!res.ok) throw new ApiError(res.status, data, Number(res.headers.get('Retry-After')) || 0);
  return data;
}

function keep(token, expiresIn) {
  access = {token, expiresAt: Date.now() + expiresIn * 1000, ttl: expiresIn * 1000};
}

// signIn входит, refresh-токен сервер кладёт в куку; remember - на весь срок сессии.
export async function signIn(username, password, remember) {
  const r = await call('POST', '/auth/signin', {username, password, cookie: true, remember});
  keep(r.access_token, r.access_expires_in);
  user = r.user;
  flag(true);
  return user;
}

// restore получает access-токен по куке; одновременные вызовы ждут один запрос.
export function restore() {
  refreshing ??= call('POST', '/auth/access', {})
    .then((r) => {
      // Кука одна на браузер: вошли другим аккаунтом в другой вкладке - эта вкладка
      // ему не принадлежит, тихо становиться им нельзя
      if (user && r.user.id !== user.id) {
        access = null;
        throw new ApiError(401, {code: 'SESSION_NOT_FOUND', message: 'В браузере вошли под другим аккаунтом, войдите заново'});
      }
      keep(r.access_token, r.expires_in);
      user = r.user;
      return user;
    }, (e) => {
      if (authLost(e)) flag(false);
      throw e;
    })
    .finally(() => {
      refreshing = null;
    });
  return refreshing;
}

// signOut отзывает сессию и стирает куку. Не вышло - сессия остаётся, ошибка наверх:
// иначе пользователь ушёл бы от общего компьютера с живой кукой.
export async function signOut() {
  try {
    await call('POST', '/auth/signout', {});
  } catch (e) {
    if (!authLost(e)) throw e; // Сессии и так нет - выходить не из чего
  }
  access = null;
  user = null;
  flag(false);
}

// token - access-токен, обновлённый заранее, если жить ему меньше margin.
async function token(margin) {
  if (!access || access.expiresAt - Date.now() < Math.min(margin, access.ttl / 3)) await restore();
  return access.token;
}

// api - запрос с access-токеном; отвергнутый токен обновляется один раз.
export async function api(method, path, body) {
  try {
    return await call(method, path, body, await token(2 * 60_000));
  } catch (e) {
    if (e.code !== 'INVALID_TOKEN') throw e;
    access = null;
    return call(method, path, body, await token(0));
  }
}

// stream держит поток событий: onEvent(type, data) на каждый кадр, onAlive - на
// любые пришедшие байты, ping тоже. Возвращается, когда сервер закрыл поток.
// EventSource не умеет заголовок Authorization, поэтому fetch.
export async function stream(signal, onEvent, onAlive) {
  // Поток закрывается к истечению токена: открывать его с почти истёкшим нет смысла
  const open = async () => fetch(`${BASE}/chats/stream`, {
    headers: {Authorization: `Bearer ${await token(5 * 60_000)}`, Accept: 'text/event-stream'},
    cache: 'no-store',
    signal,
  });

  let res = await open();
  if (res.status === 401) {
    access = null;
    res = await open();
  }
  if (!res.ok) await read(res);

  const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
  let buf = '';
  for (;;) {
    const {value, done} = await reader.read();
    if (done) return;
    onAlive();
    buf += value;

    for (let end = buf.indexOf('\n\n'); end >= 0; end = buf.indexOf('\n\n')) {
      const frame = buf.slice(0, end);
      buf = buf.slice(end + 2);
      let type = 'message';
      let data = '';
      for (const line of frame.split('\n')) {
        if (line.startsWith('event:')) type = line.slice(6).trim();
        else if (line.startsWith('data:')) data += line.slice(5).trim();
      }
      if (data) onEvent(type, JSON.parse(data));
    }
  }
}
