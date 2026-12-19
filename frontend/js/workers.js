// workers.js: the Workers panel, worker settings and machine stats.

import { morphChildren } from './board.js';
import { updateState } from './header.js';
import { infoTip, workerIcon } from './icons.js';
import { hideModal, showModal } from './modal.js';
import {
  refreshQueue,
  renderQueue,
  renderQueueCard,
  renderRips,
  workerOf
} from './queue.js';
import { go, state } from './state.js';
import { renderStorage } from './target.js';
import { ago, copyText, escapeHTML, formatBytes, stageLabel } from './util.js';

// Auto encode lives on the workers: each one takes queued encodes by
// itself while its switch is on; the panel button sets all of them.
export async function setAutoEncodeAll(on) {
  workersRequest++; // answers asked for before this change are stale
  state.workers.forEach(w => (w.auto_encode = on));
  renderWorkers();
  try {
    await go()?.SetAutoEncodeAll(on);
  } catch (e) {
    alert('Could not change auto encode: ' + e);
  }
  refreshWorkers();
}
export function renderAutoEncodeAll() {
  const btn = document.getElementById('btn-auto-encode-all');
  const on = state.workers.some(w => w.auto_encode);
  btn.textContent = on ? 'Auto encode: on' : 'Auto encode: off';
  btn.classList.toggle('active', on);
  btn.title = on
    ? 'Stop every worker from taking queued encodes by itself'
    : 'Let every worker take queued encodes by itself';
  btn.hidden = state.workers.length === 0;
}
// ---- Workers panel ----
// One card per joined worker, kept between refreshes so a setting being
// typed is never wiped by a progress update. A worker that is busy or
// switched off is greyed out; the task it holds is outlined in its colour.

export const workerCards = new Map(); // worker id -> { el, ref, open }
export function workerById(id) {
  return state.workers.find(w => w.id === id);
}
// This machine's own encoder; it takes items no remote worker holds.
export function localWorker() {
  return state.workers.find(w => w.local);
}
export const AUTO_ENCODE_HINT =
  'On: takes queued encodes by itself. ' + 'Off: finishes its job, then waits.';
export function createWorkerCard(w) {
  const el = document.createElement('div');
  el.className = 'worker-card';
  el.innerHTML = `
    <div class="worker-head">
      <span class="worker-dot"></span>
      <span class="worker-name"></span>
      <button class="worker-icon worker-pause" title="Pause this worker"
        aria-label="Pause this worker">${workerIcon('pause')}</button>
      <button class="worker-icon worker-gear" title="Settings"
        aria-label="Worker settings">${workerIcon('gear')}</button>
      <button class="worker-icon worker-remove" title="Remove this worker"
        aria-label="Remove this worker">${workerIcon('close')}</button>
    </div>
    <div class="worker-status"></div>
    <div class="worker-stats" aria-label="How busy this machine is"></div>
    <button type="button" class="worker-update" hidden></button>
    <div class="worker-update-steps" hidden></div>
    <label class="worker-auto"
      title="${AUTO_ENCODE_HINT}">
      <input type="checkbox" class="ws-auto"> Auto encode</label>
    <div class="worker-slot"></div>
    <div class="worker-error"></div>`;
  const ref = {
    dot: el.querySelector('.worker-dot'),
    name: el.querySelector('.worker-name'),
    status: el.querySelector('.worker-status'),
    stats: el.querySelector('.worker-stats'),
    slot: el.querySelector('.worker-slot'),
    inAuto: el.querySelector('.ws-auto'),
    pause: el.querySelector('.worker-pause'),
    update: el.querySelector('.worker-update'),
    updateSteps: el.querySelector('.worker-update-steps'),
    error: el.querySelector('.worker-error')
  };
  const entry = { el, ref };
  ref.update.addEventListener('click', async () => {
    try {
      await go()?.UpdateWorkerVersion(w.id);
      ref.error.textContent = '';
    } catch (e) {
      ref.error.textContent = String(e);
    }
    refreshWorkers();
  });
  ref.pause.addEventListener('click', () => {
    const cur = workerById(w.id);
    if (cur) {
      saveWorker(w.id, { enabled: !cur.enabled }, ref.error);
    }
  });
  // This machine's encoder cannot be removed, only paused.
  el.querySelector('.worker-remove').hidden = !!w.local;
  el.querySelector('.worker-gear').addEventListener('click', () =>
    openWorkerSettings(w.id)
  );
  el.querySelector('.worker-remove').addEventListener('click', async () => {
    const cur = workerById(w.id) || w;
    const busy = state.queue.some(i => workerOf(i)?.id === w.id);
    if (
      confirm(
        `Remove worker "${cur.name}"? ` +
          (busy ? 'Its job goes back to the queue.' : '')
      )
    ) {
      try {
        await go()?.RevokeWorker(w.id);
      } catch (e) {
        alert(e);
      }
      refreshWorkers();
      refreshQueue();
    }
  });
  ref.inAuto.addEventListener('change', () =>
    saveWorker(w.id, { auto_encode: ref.inAuto.checked }, ref.error)
  );
  return entry;
}
// renderWorkerUpdate offers a remote worker that runs another version
// than this app an update to the app's version. It updates between jobs:
// a running job finishes first.
export function renderWorkerUpdate(ref, w) {
  renderUpdateSteps(ref, w);
  const target = updateState.current ? ` to v${updateState.current}` : '';
  const runs = w.version ? `It runs v${w.version}.` : 'Its version is unknown.';
  ref.update.hidden = !!w.local || !w.outdated;
  ref.update.disabled = !!w.updating;
  ref.update.textContent = w.updating
    ? `Updating${target}\u2026`
    : w.update_error
      ? `Update failed: try again`
      : `Update${target}`;
  ref.update.title = w.updating
    ? `${runs} It updates once its current job is done.`
    : w.update_error
      ? `${runs} ${w.update_error}`
      : `${runs} It updates between jobs and restarts itself.`;
}
// UPDATE_STEPS says what an updating worker's step is.
const UPDATE_STEPS = {
  downloading: 'Downloading',
  checking: 'Checking the download',
  installing: 'Installing',
  restarting: 'Restarting'
};
// updateStep is the line and bar of an update that is under way: waiting
// for the worker's job to end until it reports a step of its own.
export function updateStep(progress) {
  if (!progress) return { text: 'Waiting for its job to end', percent: 0 };
  const text = UPDATE_STEPS[progress.stage] || progress.stage;
  if (progress.stage === 'downloading' && progress.total) {
    return {
      text: `${text} ${formatBytes(progress.done || 0)} of ${formatBytes(progress.total)}`,
      percent: (100 * (progress.done || 0)) / progress.total
    };
  }
  return { text, percent: progress.stage === 'downloading' ? 0 : 100 };
}
// renderUpdateSteps shows the step of a running update on the card, and
// nothing otherwise (a failed update keeps the error on its button).
function renderUpdateSteps(ref, w) {
  const show = !w.local && !!w.updating;
  ref.updateSteps.hidden = !show;
  if (!show) {
    morphChildren(ref.updateSteps, []);
    return;
  }
  const step = updateStep(w.update_progress);
  morphChildren(ref.updateSteps, [usageBar('Update', step.text, step.percent)]);
}
// saveWorker saves changes to a worker's settings, keeping the rest as
// they are; an error shows in errorEl.
export async function saveWorker(id, changes, errorEl) {
  const w = workerById(id);
  if (!w) return false;
  const settings = {
    name: w.name,
    color: w.color,
    threads: w.threads || 0,
    enabled: w.enabled,
    auto_encode: w.auto_encode,
    encode_first: !!w.encode_first,
    adaptive: !!w.adaptive,
    ...changes
  };
  Object.assign(w, settings, { name: settings.name.trim() || w.name });
  workersRequest++; // answers asked for before this change are stale
  renderWorkers();
  let saved = true;
  try {
    await go()?.UpdateWorker(id, settings);
    errorEl.textContent = '';
  } catch (e) {
    errorEl.textContent = String(e);
    saved = false;
  }
  refreshWorkers();
  return saved;
}
// ---- Worker settings dialog ----

export let workerSettingsID = '';
export function openWorkerSettings(id) {
  const w = workerById(id);
  if (!w) return;
  workerSettingsID = id;
  document.getElementById('ws-title').textContent = `${w.name} settings`;
  document.getElementById('ws-name').value = w.name;
  document.getElementById('ws-color').value = w.color || '#4fc3f7';
  const threads = document.getElementById('ws-threads');
  threads.value = w.threads || 0;
  threads.max = w.cores || '';
  document.getElementById('ws-encode-first').checked = !!w.encode_first;
  document.getElementById('ws-adaptive').checked = !!w.adaptive;
  document.getElementById('ws-cores-tip').innerHTML = infoTip(
    (w.cores ? `This machine has ${w.cores} cores. ` : '') +
      (w.local
        ? '0 uses all cores. Saved as handbrake.threads in the config. '
        : '0 uses the worker\u2019s own default. ') +
      'Applies from the next job.'
  );
  document.getElementById('ws-error').textContent = '';
  showModal('modal-worker-settings');
}
export function setupWorkerSettings() {
  document.getElementById('ws-encode-first-tip').innerHTML = infoTip(
    'Encode queued movies before detecting the settings of ripped ' +
      'movies. Off: detects settings first.'
  );
  document.getElementById('ws-adaptive-tip').innerHTML = infoTip(
    'Encodes at the lowest priority: other programs get the cores and ' +
      'disk first, and the encode uses what is left, all of it when the ' +
      'computer is idle. Applies from the next job.'
  );
  document
    .getElementById('btn-ws-cancel')
    .addEventListener('click', hideModal);
  document.getElementById('ws-form').addEventListener('submit', async e => {
    e.preventDefault();
    const saved = await saveWorker(
      workerSettingsID,
      {
        name: document.getElementById('ws-name').value,
        color: document.getElementById('ws-color').value,
        threads:
          parseInt(document.getElementById('ws-threads').value, 10) || 0,
        encode_first: document.getElementById('ws-encode-first').checked,
        adaptive: document.getElementById('ws-adaptive').checked
      },
      document.getElementById('ws-error')
    );
    if (saved) hideModal();
  });
}
export function updateWorkerCard(entry, w) {
  const { el, ref } = entry;
  // The movie it works on lives in its card, not on the board.
  const job = state.queue.find(i => workerOf(i)?.id === w.id);
  const detecting = !!job?.analyzing;
  el.style.setProperty('--worker-color', w.color || '#4fc3f7');
  el.classList.toggle('online', w.online);
  el.classList.toggle('offline', !w.online);
  el.classList.toggle('working', !!job);
  el.classList.toggle('paused', !w.enabled);
  renderWorkerStats(ref, w);
  const pauseIcon = workerIcon(w.enabled ? 'pause' : 'play');
  if (ref.pause.dataset.icon !== pauseIcon) {
    ref.pause.innerHTML = pauseIcon;
    ref.pause.dataset.icon = pauseIcon;
  }
  ref.pause.title = w.enabled ? 'Pause this worker' : 'Resume this worker';
  ref.pause.setAttribute('aria-label', ref.pause.title);
  // Pausing only matters for a running encode; a paused worker keeps the
  // button so it can be resumed.
  ref.pause.hidden = (!job || detecting) && w.enabled;
  ref.name.textContent = w.name;
  const where = w.local ? 'This machine \u00b7 ' : '';
  ref.status.textContent =
    where +
    (!w.online
      ? `Offline, last seen ${ago(w.last_seen)}`
      : job && !w.enabled && job.stage !== 'paused'
        ? 'Pausing\u2026'
        : job
          ? stageLabel(
              detecting && job.stage !== 'downloading' ? 'detecting' : job.stage
            )
          : !w.enabled
            ? 'Paused'
            : w.auto_encode
              ? 'Idle'
              : 'Idle, auto encode off');
  renderWorkerUpdate(ref, w);
  const card = job ? renderQueueCard(job) : null;
  card?.classList.add(detecting ? 'stage-analyzing' : 'stage-encoding');
  morphChildren(ref.slot, card ? [card] : []);
  if (document.activeElement !== ref.inAuto) {
    ref.inAuto.checked = !!w.auto_encode;
  }
}
export function renderWorkers() {
  renderAutoEncodeAll();
  const list = document.getElementById('workers-list');
  const online = state.workers.filter(w => w.online).length;
  document.getElementById('workers-title').textContent =
    `WORKERS (${online}/${state.workers.length})`;
  const ids = new Set(state.workers.map(w => w.id));
  workerCards.forEach((entry, id) => {
    if (!ids.has(id)) {
      entry.el.remove();
      workerCards.delete(id);
    }
  });
  list.querySelectorAll('.list-empty').forEach(e => e.remove());
  if (state.workers.length === 0) {
    const empty = document.createElement('div');
    empty.className = 'list-empty';
    empty.textContent =
      'No workers. This machine does not encode ' +
      '(handbrake.no_local_encode); add a worker to encode elsewhere.';
    list.appendChild(empty);
    return;
  }
  state.workers.forEach(w => {
    let entry = workerCards.get(w.id);
    if (!entry) {
      entry = createWorkerCard(w);
      workerCards.set(w.id, entry);
    }
    updateWorkerCard(entry, w);
    list.appendChild(entry.el); // keeps the order of the list
  });
}
// Worker list answers can arrive out of order, and one asked for before a
// change would undo the change on screen (Auto encode flipped back off, so
// the next click turned it off for real). Only the newest request's answer
// is used, and a change makes every request before it stale.
export let workersRequest = 0;
export async function refreshWorkers() {
  const request = ++workersRequest;
  try {
    const workers = (await go()?.GetWorkers()) || [];
    if (request !== workersRequest) return; // a newer answer is coming
    state.workers = workers;
    renderQueue(); // colours on the task cards; it draws the workers too
    renderRips(); // and on the films being encoded
  } catch (e) {
    console.error('workers panel:', e);
  }
}
// usageBar is one labelled bar of the panel's bottom cards; red from 90%.
// usageBar is a labelled bar; temp ({ c, hot }) shows the temperature of
// what it measures beside the label.
export function usageBar(label, value, percent, tooltip = '', temp = null) {
  const row = document.createElement('div');
  row.className = 'storage-row' + (percent >= 90 ? ' storage-full' : '');
  row.title = tooltip;
  const degrees = temp
    ? ` <span class="bar-temp${temp.c >= temp.hot ? ' temp-hot' : ''}">` +
      `${temp.c.toFixed(0)}\u00b0C</span>`
    : '';
  row.innerHTML = `
    <div class="storage-text">
      <span>${escapeHTML(label)}${degrees}</span>
      <span>${escapeHTML(value)}</span>
    </div>
    <div class="progress-bar-track">
      <div class="progress-bar-fill"
        style="width:${Math.min(percent, 100).toFixed(1)}%"></div>
    </div>`;
  return row;
}
// ---- Machine stats: CPU, memory and GPU use on each worker card ----
// This machine's stats are polled here; a remote worker's come with its
// claims and heartbeats (WorkerInfo.stats).
export async function refreshStats() {
  try {
    state.stats = await go()?.GetSystemStats();
  } catch (e) {
    return;
  }
  const local = localWorker();
  const entry = local && workerCards.get(local.id);
  if (entry) {
    renderWorkerStats(entry.ref, local);
  }
  renderStorage(); // its drive temperatures follow the stats
}
// renderWorkerStats draws the bars of the machine a worker runs on; a
// worker that reports none (offline, or too old to send them) shows none.
export function renderWorkerStats(ref, w) {
  const stats = w.local ? state.stats : w.stats;
  ref.stats.hidden = !stats;
  morphChildren(ref.stats, stats ? statRows(stats) : []);
}
// statRows are the usage bars of one machine's stats.
export function statRows(stats) {
  const percent = (used, total) => (total ? (100 * used) / total : 0);
  const temps = stats.temps || [];
  const sensor = name => temps.find(t => t.name === name) || null;
  const rows = [
    usageBar(
      'CPU',
      `${stats.cpu.toFixed(0)}% of ${stats.cores} cores`,
      stats.cpu,
      '',
      sensor('CPU')
    ),
    usageBar(
      'RAM',
      `${formatBytes(stats.mem_used)} of ${formatBytes(stats.mem_total)}`,
      percent(stats.mem_used, stats.mem_total),
      '',
      sensor('RAM')
    )
  ];
  (stats.gpus || []).forEach(gpu => {
    const temp = gpu.temp > 0 ? { c: gpu.temp, hot: 85 } : null;
    rows.push(
      usageBar('GPU', `${gpu.busy.toFixed(0)}%`, gpu.busy, gpu.name, temp)
    );
    if (gpu.mem_total) {
      rows.push(
        usageBar(
          'VRAM',
          `${formatBytes(gpu.mem_used)} of ${formatBytes(gpu.mem_total)}`,
          percent(gpu.mem_used, gpu.mem_total),
          gpu.name
        )
      );
    }
  });
  rows.forEach(row => row.classList.add('stat-row'));
  return rows;
}
export function setupCopyButtons() {
  document.querySelectorAll('.copy-btn').forEach(button => {
    button.addEventListener('click', async () => {
      const source = document.getElementById(button.dataset.copy);
      await copyText(source.textContent);
      button.textContent = 'Copied';
      button.classList.add('copied');
      setTimeout(() => {
        button.textContent = 'Copy';
        button.classList.remove('copied');
      }, 1500);
    });
  });
}
// The add-worker dialog: a fresh join code and the commands that use it.
export async function openWorkerDialog() {
  const code = await go()?.CreateWorkerJoinCode();
  const listen = (await go()?.WorkerListen()) || '';
  if (!listen) {
    alert('Encode workers are turned off (worker_listen is "off").');
    return;
  }
  const port = listen.split(':').pop();
  const host = location.hostname;
  const local =
    ['', 'localhost', '127.0.0.1'].includes(host) ||
    host.endsWith('wails.localhost');
  const server = `http://${local ? 'THIS-MACHINE' : host}:${port}`;
  document.getElementById('worker-code').textContent = code;
  document.getElementById('worker-cmd-docker').textContent =
    'docker run -d --name mkvauto-worker --restart unless-stopped --init \\\n' +
    '  -v mkvauto-work:/work -e MKVAUTO_WORKER_DIR=/work mkvauto:local \\\n' +
    `  worker --server ${server} --join ${code} --name MY-WORKER`;
  document.getElementById('worker-cmd-native').textContent =
    `mkvauto worker --server ${server} --join ${code} --name MY-WORKER`;
  document.getElementById('worker-note').textContent = local
    ? 'Replace THIS-MACHINE with this computer\u2019s address, and ' +
      'MY-WORKER with a name for the worker. '
    : 'Replace MY-WORKER with a name for the worker. ';
  document.getElementById('worker-note').textContent +=
    `The worker connects to port ${port}; make sure the firewall allows it.`;
  showModal('modal-worker');
}
