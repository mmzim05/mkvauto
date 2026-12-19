// queue.js: encode queue cards and ripped movie cards.

import { scheduleBoard, view } from './board.js';
import { lostPercent, mediaCard } from './card.js';
import { STEP_TABS } from './icons.js';
import { appendLog } from './logs.js';
import { go, state } from './state.js';
import { renderNetworkCard } from './target.js';
import {
  extrasSummary,
  pruneProgressRates,
  queueTitle,
  resolutionLabel,
  stageLabel,
  timeLeft
} from './util.js';
import { localWorker, workerById } from './workers.js';

// Index matches encode.ItemStatus in internal/encode/queue.go.
export const QUEUE_STATUSES = ['queued', 'encoding', 'paused', 'completed', 'failed'];
export function queueStatus(item) {
  return QUEUE_STATUSES[item.status] || 'queued';
}
// Card look per encode status: [card state, badge, badge class].
export const QUEUE_CARDS = {
  encoding: ['ripping', 'Encoding', 'badge-ripping'],
  queued: ['waiting', 'Queued', 'badge-waiting'],
  paused: ['disc-type-select', 'Paused', 'badge-input'],
  completed: ['complete', 'Done', 'badge-complete'],
  failed: ['error', 'Failed', 'badge-error']
};
export function renderQueueCard(item) {
  const status = queueStatus(item);
  const [cardState, badge, badgeClass] = QUEUE_CARDS[status];
  const title = queueTitle(item);
  const progress = item.progress || 0;
  const actions = [];
  if (status === 'encoding') {
    actions.push(
      state.encodePaused
        ? { name: 'resume', title: 'Resume encoding' }
        : { name: 'pause', title: 'Pause encoding' }
    );
    actions.push({ name: 'stop', title: 'Stop: back to the queue, on hold' });
  }
  if (status === 'queued' && !item.worker) {
    actions.push({
      name: 'delete',
      title: 'Remove from queue (files are kept)'
    });
  } else if (status === 'completed' || status === 'failed') {
    if (status === 'failed') {
      actions.push({ name: 'retry', title: 'Retry encode' });
      actions.push({ name: 'report', title: 'Report this problem' });
    }
    actions.push({
      name: 'delete',
      title: 'Remove from list (files are kept)'
    });
  }
  actions.push({ name: 'folder', title: 'File location' });
  actions.push({ name: 'logs', title: 'Logs' });
  const paused = status === 'encoding' && state.encodePaused;
  // A movie is Queued only once its settings are detected; until a worker
  // takes the detection it is still just Ripped. Inspection and grain
  // trials take minutes: the card says which step, and a remote worker
  // first downloads the movie.
  const waiting = status === 'queued' && item.analyzing && !item.worker;
  const detecting = status === 'queued' && item.analyzing && !!item.worker;
  const working = !!workerOf(item);
  const detectLine = waiting
    ? 'Waiting for a worker to detect settings'
    : !detecting
      ? ''
      : item.stage === 'downloading'
        ? 'Downloading the movie'
        : item.analysis_step || 'Detecting optimal encoder settings';
  // A slow step of its own (reading the subtitles, writing the grain
  // table) gets a second tab beside the stage's.
  const step = working ? STEP_TABS[item.analysis_step] || '' : '';
  const stageLine =
    status === 'encoding' && item.stage && item.stage !== 'encoding'
      ? stageLabel(item.stage)
      : '';
  return mediaCard({
    actions,
    kind: 'encode',
    id: item.id,
    state: cardState,
    label: resolutionLabel(item.disc_type),
    badge: paused
      ? 'Paused'
      : detecting
        ? 'Detecting Settings'
        : waiting
          ? 'Ripped'
          : badge,
    badgeClass: paused
      ? 'badge-input'
      : detecting
        ? 'badge-detecting'
        : badgeClass,
    title,
    lines: [detectLine, stageLine],
    step,
    error: status === 'failed' ? item.error : '',
    progress: working ? progress : null,
    progressText:
      `${progress.toFixed(1)}%` +
      timeLeft(
        `${item.id}:${step || (item.analyzing ? 'detect' : item.stage)}`,
        progress
      ),
    artwork: item.artwork,
    tooltip: item.source_path,
    hold: status === 'queued' && !item.worker ? { held: !!item.held } : null,
    // Waiting movies can be dragged into processing order (stage sort).
    draggable: status === 'queued' && !item.worker && view.sort === 'stage'
  });
}
// workerOf is the worker holding a queue item, detecting its settings or
// encoding it, if any. This machine encodes items with no worker id and
// detects as "local"; a worker holds one item at a time.
export function workerOf(item) {
  const status = queueStatus(item);
  if (status === 'encoding' || status === 'paused') {
    return item.worker ? workerById(item.worker) : localWorker();
  }
  if (status === 'queued' && item.analyzing && item.worker) {
    return workerById(item.worker);
  }
  return null;
}
export function renderQueue() {
  state.encodeRunning = state.queue.some(i => queueStatus(i) === 'encoding');
  pruneProgressRates();
  scheduleBoard();
}
// The Ripped list comes from the library folders: a movie is encoded when
// its "- Encoded" file exists, otherwise the queue says how far it is.
export function ripEncodeStatus(rip) {
  const item = state.queue.find(i => i.source_path === rip.path);
  if (!item) {
    return rip.encoded_path || rip.archived_to ? 'Encoded' : 'Not encoded';
  }
  const status = queueStatus(item);
  const labels = {
    queued: 'Queued',
    paused: 'Paused',
    encoding: `Encoding ${(item.progress || 0).toFixed(0)}%`,
    completed: 'Encoded',
    failed: 'Encode failed'
  };
  return labels[status];
}
// What the movie tasks are called on a card.
export const TASK_NAMES = {
  report: 'Encode report',
  finish: 'After encode',
  clean: 'Clean raw',
  send: 'Send'
};
// uploadingTask is the movie task sending a movie to the target drive
// now, if one is.
export function uploadingTask() {
  return state.archiveStatus.tasks.find(t => t.running && t.uploading);
}
export function renderRipCard(rip) {
  const status = ripEncodeStatus(rip);
  const actions = [];
  // A Done movie's after-encode job (check and raw delete, or upload)
  // shows as a progress bar on its card.
  const task = state.archiveStatus.tasks.find(t => t.id === rip.id);
  if (status === 'Not encoded') {
    actions.push({ name: 'encode', title: 'Encode' });
  }
  if (!task && status === 'Encoded') {
    if (rip.encoded_path && state.archiveStatus.dir) {
      actions.push({ name: 'send', title: 'Send to the target drive' });
    }
    if (rip.path) {
      actions.push({
        name: 'clean',
        title: 'Clean raw: check the encode, then delete the raw rip'
      });
    }
  }
  if (task) {
    actions.unshift({
      name: 'stop',
      title: task.running
        ? 'Cancel the running job (an upload can be sent again later)'
        : 'Cancel the waiting job'
    });
  }
  actions.push({ name: 'delete', title: 'Delete from disk' });
  actions.push({ name: 'folder', title: 'File location' });
  if (rip.encoded_path && rip.path) {
    actions.push({ name: 'quality', title: 'Quality: the encode against the raw' });
  }
  actions.push({ name: 'report', title: 'Report a problem with this movie' });
  actions.push({ name: 'logs', title: 'Logs' });
  const tags = [];
  if (status === 'Encoded') {
    tags.push({
      text: 'Encoded',
      kind: 'encoded',
      title: rip.encoded_path
        ? `Encode: ${rip.encoded_path}`
        : `Encoded and sent: ${rip.archived_to}`
    });
  }
  if (status === 'Encoded' && rip.path) {
    tags.push({ text: 'Raw', kind: 'raw', title: `Raw rip kept: ${rip.path}` });
  }
  if (rip.clips) {
    tags.push({
      text: 'Clips',
      kind: 'clips',
      title: 'Test clips of this film are saved for tuning the encoder'
    });
  }
  if (rip.extras?.length) {
    tags.push({
      text: rip.extras.length === 1 ? '1 extra' : `${rip.extras.length} extras`,
      kind: 'extras',
      title: rip.extras
        .map(e => `${e.name}: ${e.encoded ? 'encoded' : 'not encoded yet'}`)
        .join('\n')
    });
  }
  if (rip.recovery) {
    tags.push({
      text: 'Recovered',
      kind: 'recovered',
      title:
        `Rescued from a damaged disc: ${rip.recovery.lost.toFixed(0)} s ` +
        `of the film (${lostPercent(rip.recovery)}%) could not be read. ` +
        'The logs show where.'
    });
  }
  if (task?.uploading) {
    tags.push({
      text: 'Uploading',
      kind: 'uploading',
      title: `Sending to the target drive: ${task.step} ${task.progress.toFixed(0)}%`
    });
  } else if (
    state.archiveStatus.tasks.some(t => t.id === rip.id && t.kind === 'send')
  ) {
    tags.push({
      text: 'Upload Queued',
      kind: 'upload-queued',
      title: 'Waiting to be sent to the target drive'
    });
  } else if (rip.archived_to) {
    tags.push({
      text: 'Uploaded',
      kind: 'uploaded',
      title: `On the target drive: ${rip.archived_to}`
    });
  }
  return mediaCard({
    actions,
    tags,
    kind: 'rip',
    id: rip.id,
    state: 'complete',
    label: resolutionLabel(rip.disc_type),
    // The badge says how far the movie got; the line below only adds the
    // encode state while it is not done yet.
    badge: status === 'Encoded' ? 'Done' : 'Ripped',
    badgeClass: status === 'Encoded' ? 'badge-complete' : 'badge-ripped',
    title: rip.movie_title || rip.id,
    lines: [
      status === 'Encoded' ? '' : status,
      extrasSummary(rip.extras),
      rip.archived_to ? 'On the target drive' : '',
      rip.encoded_path && !rip.path ? 'Raw rip deleted' : ''
    ],
    progress: task ? (task.running ? task.progress : 0) : null,
    progressText: task
      ? task.running
        ? `${task.step} ${task.progress.toFixed(0)}%` +
          timeLeft(`task-${task.id}:${task.kind}:${task.step}`, task.progress)
        : `${TASK_NAMES[task.kind]}: waiting`
      : '',
    artwork: rip.artwork,
    tooltip: rip.path || rip.encoded_path || rip.archived_to,
    timeline: rip.recovery
      ? { length: rip.recovery.length, gaps: rip.recovery.gaps || [] }
      : null
  });
}
export function renderRips() {
  scheduleBoard();
  renderNetworkCard(); // the movie being sent sits in it
}
export let queueRequest = 0;
export async function refreshQueue() {
  const request = ++queueRequest;
  try {
    const queue = (await go()?.GetQueueItems()) || [];
    if (request !== queueRequest) return; // a newer answer is coming
    state.queue = queue;
    renderQueue();
  } catch (e) {
    /* ignore */
  }
}
export let ripsRequest = 0;
export async function refreshRips() {
  const request = ++ripsRequest;
  try {
    const rips = (await go()?.GetRippedMovies()) || [];
    if (request !== ripsRequest) return; // a newer answer is coming
    state.rips = rips;
    renderRips();
  } catch (e) {
    appendLog('Could not load rip history: ' + e, '', 'error');
  }
}
