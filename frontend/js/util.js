// util.js: small helpers: escaping, sizes, times, copying.

import { state } from './state.js';

// Disc and title names come from the disc itself; escape before innerHTML.
export function escapeHTML(text = '') {
  return String(text).replace(
    /[&<>"']/g,
    ch =>
      ({
        '&': '&amp;',
        '<': '&lt;',
        '>': '&gt;',
        '"': '&quot;',
        "'": '&#39;'
      })[ch]
  );
}
export function discTypeLabel(discType = 0) {
  return discType === 1 ? 'BluRay' : discType === 2 ? '4K UHD' : 'DVD';
}
// resolutionLabel is a movie card's one stat line: the picture size its
// disc type carries.
export function resolutionLabel(discType = 0) {
  return discType === 1 ? '1080p' : discType === 2 ? '2160p (4K)' : '480p';
}
// Progress samples per bar (key: what it measures), for timeLeft.
export const progressRates = new Map();
// pruneProgressRates forgets the samples of bars whose movie or drive is
// gone, so the map does not grow over a long session.
export function pruneProgressRates() {
  const ids = new Set([
    ...state.queue.map(i => i.id),
    ...Object.keys(state.drives),
    ...state.archiveStatus.tasks.map(t => 'task-' + t.id)
  ]);
  for (const key of progressRates.keys()) {
    if (!ids.has(key.split(':')[0])) progressRates.delete(key);
  }
}
// timeLeft estimates when a progress bar reaches 100% from how fast it
// moved since it was first seen (or since it last went backwards), e.g.
// " · ~12 min left"; empty until there is enough to go on.
export function timeLeft(key, percent) {
  const now = Date.now();
  let rate = progressRates.get(key);
  if (!rate || percent < rate.percent) {
    rate = { start: now, from: percent };
    progressRates.set(key, rate);
  }
  rate.percent = percent;
  const seconds = (now - rate.start) / 1000;
  const done = percent - rate.from;
  if (seconds < 20 || done <= 0) return '';
  const left = Math.round(((100 - percent) * seconds) / done / 60);
  if (left < 1) return ' \u00b7 <1 min left';
  if (left < 60) return ` \u00b7 ~${left} min left`;
  const minutes = String(left % 60).padStart(2, '0');
  return ` \u00b7 ~${Math.floor(left / 60)} h ${minutes} min left`;
}
// What a worker is doing with a job.
export function stageLabel(stage) {
  return (
    {
      downloading: 'Downloading',
      encoding: 'Encoding',
      uploading: 'Uploading',
      paused: 'Paused',
      detecting: 'Detecting Settings'
    }[stage] || 'Encoding'
  );
}
export function ago(iso) {
  const seconds = Math.max(0, (Date.now() - new Date(iso)) / 1000);
  if (seconds < 90) {
    return 'just now';
  }
  if (seconds < 5400) {
    return `${Math.round(seconds / 60)} min ago`;
  }
  if (seconds < 172800) {
    return `${Math.round(seconds / 3600)} h ago`;
  }
  return `${Math.round(seconds / 86400)} days ago`;
}
// formatBytes writes a size the way file managers do (base 1000).
export function formatBytes(bytes) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
  let value = bytes;
  let unit = 0;
  while (value >= 1000 && unit < units.length - 1) {
    value /= 1000;
    unit++;
  }
  return `${value.toFixed(value < 10 && unit > 0 ? 1 : 0)} ${units[unit]}`;
}
// ---- Target drive dialog: settings and the folder browser ----

export const byID = id => document.getElementById(id);
// isNetworkPath: a network address (smb://, nfs://, sftp:// ...) rather
// than a folder of this computer.
export function isNetworkPath(path) {
  return /^[a-z]+:\/\//i.test(path);
}
// Copies text with the clipboard API, or a hidden field where that API is
// not allowed (a page opened by a LAN address is not a secure context).
export async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    return;
  } catch (e) {
    /* fall through */
  }
  const field = document.createElement('textarea');
  field.value = text;
  field.style.position = 'fixed';
  field.style.opacity = '0';
  document.body.appendChild(field);
  field.select();
  document.execCommand('copy');
  field.remove();
}
// The page runs on the computer running mkvauto: always in the desktop
// window, and in a browser when the server says so (window.mkvautoLocal).
export const onThisComputer = () => window.mkvautoLocal !== false;

// queueTitle is the name a queue item goes by on its card: the movie, or
// for an extra the movie and the extra's own name.
export function queueTitle(item) {
  const movie =
    item.movie_title || item.title_name || item.disc_name || 'Unknown';
  return item.extra && item.title_name
    ? `${movie} \u00b7 ${item.title_name}`
    : movie;
}
// extrasSummary says how many extras a movie has and how many are encoded;
// '' when it has none.
export function extrasSummary(extras = []) {
  if (!extras.length) return '';
  const done = extras.filter(e => e.encoded).length;
  return `${extras.length} extra${extras.length === 1 ? '' : 's'}, ${done} encoded`;
}
