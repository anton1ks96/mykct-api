// Вложения: заявка на сервере, загрузка файла прямо в хранилище и показ в ленте.
import {ApiError, api} from './api.js';

export const MAX_FILES = 10; // Столько вложений принимает сообщение
const THUMB_SIDE = 64; // Превью - для пузыря до загрузки картинки, сервер берёт до 4 КБ
const THUMB_BYTES = 4096;

// ---------- Отправка ----------

// describe читает размеры и превью, чтобы пузырь сразу встал на место. Что
// браузер не декодирует (HEIC, HEVC), уходит без них.
async function describe(file) {
  try {
    if (file.type.startsWith('image/')) return await imageMeta(file);
    if (file.type.startsWith('video/')) return await videoMeta(file);
  } catch {
    // Без метаданных клиенты покажут файл, просто без заглушки нужного размера
  }
  return {};
}

async function imageMeta(file) {
  const bitmap = await createImageBitmap(file);
  try {
    return {width: bitmap.width, height: bitmap.height, thumb: await thumbOf(bitmap)};
  } finally {
    bitmap.close();
  }
}

function videoMeta(file) {
  return new Promise((resolve, reject) => {
    const video = document.createElement('video');
    const url = URL.createObjectURL(file);
    const finish = (meta) => {
      clearTimeout(timer);
      URL.revokeObjectURL(url);
      if (meta) resolve(meta);
      else reject(new Error('video metadata unavailable'));
    };
    const timer = setTimeout(() => finish(null), 5000);
    video.preload = 'metadata';
    video.muted = true;
    video.onloadedmetadata = () => finish({
      width: video.videoWidth || undefined,
      height: video.videoHeight || undefined,
      duration_ms: Number.isFinite(video.duration) ? Math.round(video.duration * 1000) : undefined,
    });
    video.onerror = () => finish(null);
    video.src = url;
  });
}

// thumbOf - JPEG до THUMB_SIDE по большей стороне, качество снижается, пока не влезет.
async function thumbOf(bitmap) {
  const scale = Math.min(1, THUMB_SIDE / Math.max(bitmap.width, bitmap.height));
  const canvas = document.createElement('canvas');
  canvas.width = Math.max(1, Math.round(bitmap.width * scale));
  canvas.height = Math.max(1, Math.round(bitmap.height * scale));
  const ctx = canvas.getContext('2d');
  ctx.fillStyle = '#fff'; // У JPEG нет прозрачности: иначе фон PNG станет чёрным
  ctx.fillRect(0, 0, canvas.width, canvas.height);
  ctx.drawImage(bitmap, 0, 0, canvas.width, canvas.height);

  for (const quality of [0.7, 0.5, 0.3]) {
    const blob = await new Promise((resolve) => canvas.toBlob(resolve, 'image/jpeg', quality));
    if (blob && blob.size <= THUMB_BYTES) return toBase64(await blob.arrayBuffer());
  }
  return undefined;
}

function toBase64(buffer) {
  let binary = '';
  for (const byte of new Uint8Array(buffer)) binary += String.fromCharCode(byte);
  return btoa(binary);
}

// prepare заводит вложения и грузит файлы, которых ещё нет в хранилище. Уже
// загруженные пропускает: повтор после обрыва не тратит квоту заново.
export async function prepare(chatId, files, onProgress) {
  for (const [i, f] of files.entries()) {
    onProgress(i + 1, files.length);
    // Форма живёт 15 минут: в протухшую хранилище не примет, нужна новая заявка
    if (f.id && !f.uploaded && !alive(f.form)) f.id = null;
    if (!f.id) {
      const meta = await describe(f.file);
      const att = await api('POST', `/chats/${chatId}/attachments`, {name: f.file.name, size: f.file.size, ...meta});
      Object.assign(f, {id: att.id, form: att.upload, uploaded: false});
    }
    if (!f.uploaded) {
      try {
        await put(f.form, f.file);
      } catch (e) {
        if (e.status === 403) f.id = null; // Отказ подписи - форма протухла (или часы отстают)
        throw e;
      }
      f.uploaded = true;
    }
  }
  return files.map((f) => f.id);
}

function alive(form) {
  return Date.parse(form.expires_at) - Date.now() > 60_000;
}

// forget помечает вложения, которые сервер не нашёл в хранилище: в живую форму
// файл грузится заново, в просроченную - через новую заявку.
export function forget(files, ids) {
  const missing = new Set(ids.split(',').map((id) => id.trim().toLowerCase()));
  for (const f of files) {
    if (!missing.has(f.id)) continue;
    if (alive(f.form)) f.uploaded = false;
    else f.id = null;
  }
}

// put - POST формы presigned прямо в хранилище: без Authorization и кук, файл последним.
async function put(form, file) {
  const body = new FormData();
  for (const [key, value] of Object.entries(form.fields)) body.append(key, value);
  body.append('file', file);

  let res;
  try {
    res = await fetch(form.url, {method: 'POST', body, credentials: 'omit'});
  } catch {
    throw new ApiError(0, {message: `Не удалось загрузить «${file.name}»: нет связи с хранилищем`});
  }
  if (!res.ok) throw new ApiError(res.status, {message: `Хранилище не приняло «${file.name}» (${res.status})`});
}

// ---------- Показ ----------

const KIND_LABELS = {image: 'Фото', video: 'Видео', file: 'Файл'};

// label - подпись вложений для превью в списке чатов, как в push.
export function label(msg) {
  const first = msg.attachments?.[0];
  return first ? KIND_LABELS[first.kind] || 'Файл' : '';
}

export function formatSize(bytes) {
  if (bytes < 1024) return `${bytes} Б`;
  if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} КБ`;
  return `${(bytes / 1024 / 1024).toFixed(1).replace('.', ',')} МБ`;
}

// safeURL пропускает только http(s): javascript: и прочее в href не попадёт.
export function safeURL(raw) {
  try {
    const url = new URL(raw);
    return url.protocol === 'https:' || url.protocol === 'http:' ? url.href : '';
  } catch {
    return '';
  }
}

// mediaBox задаёт место под картинку или видео до загрузки: не шире 360 и не выше 360.
function mediaBox(node, att) {
  if (!att.width || !att.height) return;
  const width = Math.min(360, att.width, (att.width * 360) / att.height);
  node.style.width = `${Math.round(width)}px`;
  node.style.aspectRatio = `${att.width} / ${att.height}`;
}

// fileLink открывает файл в новой вкладке: протухшая ссылка не уведёт со страницы
// приложения вместе с неотправленным. Почти протухшую сначала обновляет onStale.
function fileLink(att, url, onStale) {
  const link = document.createElement('a');
  link.className = 'att file';
  if (url) Object.assign(link, {href: url, target: '_blank', rel: 'noopener'});
  link.addEventListener('click', (e) => {
    if (Date.parse(att.url_expires_at) - Date.now() > 60_000) return;
    e.preventDefault();
    onStale(att.id);
  });
  link.append(
    Object.assign(document.createElement('span'), {className: 'name', textContent: att.name}),
    Object.assign(document.createElement('span'), {className: 'muted', textContent: formatSize(att.size)}));
  return link;
}

// renderAttachments собирает вложения сообщения; onBroken - картинка или видео не
// загрузились (истекла ссылка или формат не по силам браузеру), onStale - ссылка
// на файл протухла к моменту клика.
export function renderAttachments(msg, onBroken, onStale) {
  const box = document.createElement('div');
  box.className = 'atts';
  for (const att of msg.attachments) {
    const url = safeURL(att.url);
    if (att.kind === 'image' && url) {
      const img = Object.assign(document.createElement('img'), {src: url, alt: att.name, loading: 'lazy', decoding: 'async'});
      mediaBox(img, att);
      if (/^[A-Za-z0-9+/=]+$/.test(att.thumb || '')) img.style.backgroundImage = `url("data:image/jpeg;base64,${att.thumb}")`;
      img.addEventListener('error', () => onBroken(img, fileLink(att, url, onStale)), {once: true});
      const link = Object.assign(document.createElement('a'), {className: 'att image', href: url, target: '_blank', rel: 'noopener'});
      link.append(img);
      box.append(link);
    } else if (att.kind === 'video' && url) {
      const video = Object.assign(document.createElement('video'), {className: 'att', src: url, controls: true, preload: 'metadata'});
      mediaBox(video, att);
      video.addEventListener('error', () => onBroken(video, fileLink(att, url, onStale)), {once: true});
      box.append(video);
    } else {
      box.append(fileLink(att, url, onStale));
    }
  }
  return box;
}
