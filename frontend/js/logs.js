// logs.js: the log popup.

import { showModal } from './modal.js';
import { state } from './state.js';

// LOG_LEVELS orders the levels, so a filter shows its level and worse.
export const LOG_LEVELS = { info: 0, warn: 1, error: 2 };
// A log entry from the backend: { time, source, level, message }. Entries
// the page makes itself (appendLog) have the same shape.
export function appendLog(message, source = '', level = 'info') {
  addLog({ time: new Date().toISOString(), source, level, message });
}
export function addLog(entry) {
  state.logs.push(entry);
  if (state.logs.length > 2000) state.logs.shift();
  const view = state.logView;
  if (view !== null && (view === '' || view === entry.source)) {
    state.logShown.push(entry);
    addLogLine(entry);
  }
}
export function addLogLine({ time, level = 'info', message }) {
  const filter = document.getElementById('log-level').value;
  if (LOG_LEVELS[level] < LOG_LEVELS[filter]) return;
  const output = document.getElementById('log-output');
  const nearBottom =
    output.scrollHeight - output.scrollTop - output.clientHeight < 40;
  const div = document.createElement('div');
  div.className = `log-line log-${level}`;
  const clock = time ? new Date(time).toLocaleTimeString() + ' ' : '';
  div.textContent = clock + message;
  output.appendChild(div);
  if (nearBottom) {
    output.scrollTop = output.scrollHeight;
  }
}
export function renderLogs() {
  document.getElementById('log-output').innerHTML = '';
  state.logShown.forEach(addLogLine);
  const output = document.getElementById('log-output');
  output.scrollTop = output.scrollHeight;
}
// Log popup. source is a drive ("/dev/sr0"), an encode ("encode:<id>") or
// '' for everything; it keeps following new entries. A ripped movie's log is
// a saved file, so its lines are shown as is (live = false).
export function openLogs(title, entries, source = '', live = true) {
  document.getElementById('logs-title').textContent = title;
  document.getElementById('log-level').value = 'info';
  state.logShown = entries.map(entry =>
    typeof entry === 'string' ? { message: entry } : entry
  );
  state.logView = live ? source : null;
  showModal('modal-logs');
  renderLogs();
}
