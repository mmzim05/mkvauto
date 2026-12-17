// mkvauto Wails frontend
// Bound Go methods: window.go.ui.API.*
// Events from Go: via window.runtime.EventsOn

const go = () => window.go?.ui?.API;
const rt = () => window.runtime;

// ---- State ----

const state = {
  drives: {}, // driveID -> DriveCard state
  queue: [], // array of QueueItem
  logs: [], // { time, source, level, message }
  logShown: [], // the entries the log popup shows
  // Log popup: the source it shows ('' = everything), or null when closed.
  logView: null,
  workers: [], // array of WorkerInfo
  encodeRunning: false,
  encodePaused: false,
  allPaused: false,
  // disc type modal
  // title select modal
  pendingTitleDrive: null,
  pendingTitles: [],
  // preset manager
  presets: { custom: [], builtin: [] },
  presetAssignTarget: null, // discType int being assigned
  config: {},
  rips: [],
  // Target drive: its settings, space and movie tasks (uploads and
  // checks before deleting raw rips), and the movies on it.
  archiveStatus: { tasks: [] },
  archiveMovies: [],
  archiveError: '',
  // This machine's CPU, memory and GPU use.
  stats: null,
  storage: [], // GetStorage: the disks, each with its drive temperature
  // TMDB prompts
  promptEvent: null,
  promptDrive: null,
  // What the movie dialogs are editing instead of answering a rip's
  // question: { kind: 'drive' | 'rip' | 'archive', id, movieID }, or null.
  editTarget: null,
  artwork: {},
  // Damaged discs: failed rips that can be recovered, recoveries running,
  // and those that are over (GetRecoveries, event recovery:update).
  recoveries: []
};

// ---- Drive card helpers ----

function getDriveCard(driveID) {
  if (!state.drives[driveID]) {
    state.drives[driveID] = {
      id: driveID,
      state: 'waiting',
      discName: '',
      discType: '',
      statusText: '',
      errorText: '',
      progress: 0,
      currentTitle: 0,
      totalTitles: 0
    };
  }
  return state.drives[driveID];
}

// Puts a drive card back to waiting, keeping a short note (e.g.
// "Cancelled") until the next disc.
function resetDriveCard(driveID, note = '') {
  Object.assign(getDriveCard(driveID), {
    state: 'waiting',
    discName: '',
    discType: '',
    movieTitle: '',
    titleName: '',
    artwork: '',
    paused: false,
    errorText: '',
    statusText: note,
    progress: 0,
    currentTitle: 0,
    totalTitles: 0
  });
  renderDrives();
}

// Auto encode lives on the workers: each one takes queued encodes by
// itself while its switch is on; the panel button sets all of them.
async function setAutoEncodeAll(on) {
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

function renderAutoEncodeAll() {
  const btn = document.getElementById('btn-auto-encode-all');
  const on = state.workers.some(w => w.auto_encode);
  btn.textContent = on ? 'Auto encode: on' : 'Auto encode: off';
  btn.classList.toggle('active', on);
  btn.title = on
    ? 'Stop every worker from taking queued encodes by itself'
    : 'Let every worker take queued encodes by itself';
  btn.hidden = state.workers.length === 0;
}

// ---- Render functions ----

// Card icons (16px, stroke = text colour). Each icon button is named by its
// title, which the browser shows after a short hover.
// icon wraps the shapes of a 24x24 line icon in its <svg>; round gives
// the lines round ends and joins.
function icon(shapes, round = false) {
  const ends = round ? ' stroke-linecap="round" stroke-linejoin="round"' : '';
  return (
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" ' +
    `stroke-width="2"${ends}>${shapes}</svg>`
  );
}

const ICONS = {
  folder: icon(
    '<path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2' +
      ' 3h9a2 2 0 0 1 2 2z"/>'
  ),
  pause: icon(
    '<rect x="6" y="4" width="4" height="16"/>' +
      '<rect x="14" y="4" width="4" height="16"/>'
  ),
  resume: icon('<polygon points="6 4 20 12 6 20 6 4"/>'),
  stop: icon('<rect x="5" y="5" width="14" height="14"/>'),
  delete: icon(
    '<polyline points="3 6 5 6 21 6"/><path d="M19 6l-1 14H6L5 6"/>' +
      '<path d="M10 11v6M14 11v6"/><path d="M9 6V4h6v2"/>'
  ),
  logs: icon(
    '<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0' +
      ' 2-2V8z"/><polyline points="14 2 14 8 20 8"/>' +
      '<line x1="8" y1="13" x2="16" y2="13"/>' +
      '<line x1="8" y1="17" x2="16" y2="17"/>'
  ),
  encode: icon(
    '<rect x="2" y="4" width="20" height="16" rx="2"/>' +
      '<polyline points="10 9 15 12 10 15 10 9"/>'
  ),
  eject: icon(
    '<polygon points="12 5 20 14 4 14 12 5"/>' +
      '<line x1="4" y1="19" x2="20" y2="19"/>'
  ),
  // Hold: an open hand offers it; a fist shows the movie is held.
  hold: icon(
    '<path d="M18 11V6a2 2 0 0 0-4 0"/>' +
      '<path d="M14 10V4a2 2 0 0 0-4 0v2"/>' +
      '<path d="M10 10.5V6a2 2 0 0 0-4 0v8"/>' +
      '<path d="M18 8a2 2 0 1 1 4 0v6a8 8 0 0 1-8 8h-2c-2.8' +
      ' 0-4.5-.86-6-2.34l-3.6-3.6a2 2 0 0 1 2.83-2.82L7 15"/>',
    true
  ),
  release: icon(
    '<path d="M18 11.5V9a2 2 0 0 0-4 0v1.4"/>' +
      '<path d="M14 10V8a2 2 0 0 0-4 0v2"/>' +
      '<path d="M10 9.9V9a2 2 0 0 0-4 0v5"/>' +
      '<path d="M6 14a2 2 0 0 0-4 0"/>' +
      '<path d="M18 11a2 2 0 1 1 4 0v3a8 8 0 0 1-8 8h-4a8 8 0 0 1-8-8 2' +
      ' 2 0 1 1 4 0"/>',
    true
  ),
  retry: icon(
    '<polyline points="1 4 1 10 7 10"/>' +
      '<path d="M3.5 15a9 9 0 1 0 2.1-9.4L1 10"/>'
  ),
  // Recover: a life buoy, for a disc that is only partly readable.
  recover: icon(
    '<circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="4"/>' +
      '<line x1="5.6" y1="5.6" x2="9.2" y2="9.2"/>' +
      '<line x1="14.8" y1="14.8" x2="18.4" y2="18.4"/>' +
      '<line x1="18.4" y1="5.6" x2="14.8" y2="9.2"/>' +
      '<line x1="9.2" y1="14.8" x2="5.6" y2="18.4"/>'
  ),
  // Send: an arrow up to the target drive.
  send: icon(
    '<line x1="12" y1="17" x2="12" y2="4"/>' +
      '<polyline points="6 10 12 4 18 10"/>' +
      '<line x1="5" y1="21" x2="19" y2="21"/>',
    true
  ),
  // Clean raw: an eraser.
  clean: icon(
    '<path d="M20 20H9l-5-5a2 2 0 0 1 0-2.8L13.2 3a2 2 0 0 1 2.8 0L21 8' +
      'a2 2 0 0 1 0 2.8L11 20"/><line x1="7" y1="10" x2="14" y2="17"/>',
    true
  )
};

// One card layout for drives, encodes and rips. With artwork, the cover
// sits on the left and the banner fills the background.
// STEP_TABS are the steps (QueueItem.analysis_step, from profile and
// encode) that show as a tab of their own on the card.
const STEP_TABS = {
  'Processing subtitles': 'Processing Subtitles',
  'Adding grain': 'Adding Grain'
};

function mediaCard({
  state = 'waiting',
  label = '',
  badge = '',
  badgeClass = 'badge-waiting',
  title = '',
  lines = [],
  error = '',
  progress = null,
  progressText = '',
  artwork = '',
  tooltip = '',
  actions = [],
  kind = '',
  id = '',
  hold = null,
  step = '',
  // tags are more tabs after the stage's: {text, kind, title}.
  tags = [],
  draggable = false,
  archive = false,
  // timeline marks where a recovered film is lost: {length, gaps: [{at,
  // lost}]} in seconds.
  timeline = null
} = {}) {
  const card = document.createElement('div');
  if (draggable) {
    card.draggable = true;
  }
  card.className =
    `drive-card state-${state}${artwork ? ' has-art' : ''}` +
    (hold?.held ? ' is-held' : '');
  // Clicking the card (not an icon) edits its movie; see setupControls.
  if (kind) {
    card.dataset.kind = kind;
    card.dataset.id = id;
  }
  if (tooltip) {
    card.title = tooltip;
  }
  if (artwork) {
    card.style.setProperty(
      '--backdrop',
      `url("${artworkURL(artwork, 'backdrop', archive)}")`
    );
  }
  // The status lines stay off the card; hovering the stage tab shows them.
  const status = lines.filter(Boolean).join('\n');
  const progressHTML =
    progress === null
      ? ''
      : `
    <div class="progress-bar-track">
      <div class="progress-bar-fill" style="width:${progress}%"></div>
    </div>
    <div class="drive-progress-text">${escapeHTML(progressText)}</div>`;
  card.innerHTML = `
    ${
      artwork
        ? `<img class="card-cover"
      src="${artworkURL(artwork, 'cover', archive)}"
      alt="" width="60" height="90">`
        : ''
    }
    <div class="card-tags">${
      badge
        ? `<span
      class="drive-status-badge ${badgeClass}"
      title="${escapeHTML(status)}">${escapeHTML(badge)}</span>`
        : ''
    }${
      step
        ? `<span class="step-tag" title="${escapeHTML(step)}">${escapeHTML(step)}</span>`
        : ''
    }${
      hold?.held ? '<span class="hold-tag" title="On Hold">On Hold</span>' : ''
    }${tags
      .map(
        t => `<span class="card-tag tag-${t.kind}"
      title="${escapeHTML(t.title || t.text)}">${escapeHTML(t.text)}</span>`
      )
      .join('')}</div>
    <div class="card-body">
      <div class="drive-id">${escapeHTML(label)}</div>
      ${title ? `<div class="drive-disc-name">${escapeHTML(title)}</div>` : ''}
      ${error ? `<div class="drive-error-text">${escapeHTML(error)}</div>` : ''}
      ${progressHTML}
      ${timeline ? timelineHTML(timeline) : ''}
    </div>
    <div class="card-icons">${actions
      .map(
        a => `<button type="button"
      class="card-icon${a.name === 'delete' ? ' danger' : ''}"
      data-action="${a.name}" title="${escapeHTML(a.title)}"
      aria-label="${escapeHTML(a.title)}">${ICONS[a.icon || a.name]}</button>`
      )
      .join('')}</div>
    ${
      hold
        ? `<button type="button" class="card-icon card-hold${
            hold.held ? ' held' : ''
          }" data-action="${hold.held ? 'release' : 'hold'}"
      title="${
        hold.held
          ? 'Held: click to release it'
          : 'Hold: no settings detection or encode until released'
      }"
      aria-pressed="${hold.held}" aria-label="Hold">${
        ICONS[hold.held ? 'release' : 'hold']
      }</button>`
        : ''
    }
  `;
  // No cover saved (only a banner, or files removed): drop the broken image.
  card
    .querySelector('.card-cover')
    ?.addEventListener('error', e => e.target.remove());
  return card;
}

// timelineHTML draws the film as a bar with a red mark for each gap the
// disc could not give.
function timelineHTML({ length, gaps }) {
  const marks = gaps
    .map(
      gap => `<span class="recovery-gap"
    style="left:${(100 * gap.at) / length}%;width:${(100 * gap.lost) / length}%"
    title="${escapeHTML(gapText(gap))}"></span>`
    )
    .join('');
  return `<div class="recovery-bar">${marks}</div>`;
}

// lostPercent is how much of the film a recovery lost, to one decimal.
function lostPercent({ lost, length }) {
  return ((100 * lost) / length).toFixed(1);
}

// gapText says where a gap is, by the film's clock.
function gapText(gap) {
  const at = Math.floor(gap.at);
  const minutes = Math.floor(at / 60);
  const clock = `${minutes}:${String(at % 60).padStart(2, '0')}`;
  const chapter = gap.chapter ? `, chapter ${gap.chapter}` : '';
  return `${gap.lost.toFixed(1)} s lost at ${clock}${chapter}`;
}

// artworkRev counts the artwork saves made from this page. It rides on
// every artwork URL, so a card whose folder keeps its name after an edit
// loads the new image instead of keeping the old one on screen.
let artworkRev = 0;

// artworkURL is where a movie's artwork is served; archive asks for the
// copy on the target drive.
function artworkURL(folder, kind, archive = false) {
  const query = new URLSearchParams();
  if (archive) {
    query.set('archive', '1');
  }
  if (artworkRev) {
    query.set('v', artworkRev);
  }
  const search = query.toString();
  return (
    `/artwork/${encodeURIComponent(folder)}/${kind}` +
    (search ? `?${search}` : '')
  );
}

const DRIVE_BADGES = {
  waiting: ['Waiting', 'badge-waiting'],
  'disc-type-select': ['Input', 'badge-input'],
  scanning: ['Scanning', 'badge-scanning'],
  ripping: ['Ripping', 'badge-ripping'],
  complete: ['Complete', 'badge-complete'],
  error: ['Error', 'badge-error']
};

// A drive that is scanning or ripping (ejecting it stops that).
function busyDrive(d) {
  return ['ripping', 'scanning', 'disc-type-select'].includes(d.state);
}

// Drives, rips and encodes all live on one board (renderBoard).
function renderDrives() {
  scheduleBoard();
}

function driveCard(d) {
  const recovery = recoveryOf(d.id);
  if (recovery) return recoveryDriveCard(d, recovery);
  const [badge, badgeClass] =
    d.paused && d.state === 'ripping'
      ? ['Paused', 'badge-input']
      : DRIVE_BADGES[d.state] || [d.state, ''];
  const showProgress = d.state === 'ripping' || d.state === 'scanning';
  const actions = [];
  if (d.state === 'ripping') {
    actions.push(
      d.paused
        ? { name: 'resume', title: 'Resume rip' }
        : { name: 'pause', title: 'Pause rip' }
    );
  }
  if (['ripping', 'scanning', 'disc-type-select'].includes(d.state)) {
    actions.push({ name: 'stop', title: 'Stop rip and eject' });
  }
  if (d.state === 'error') {
    actions.push({ name: 'retry', title: 'Retry scan' });
  }
  actions.push({
    name: 'eject',
    title: busyDrive(d) ? 'Stop and eject' : 'Eject'
  });
  actions.push({ name: 'logs', title: 'Logs' });
  const titleOf =
    d.totalTitles > 1 ? ` — Title ${d.currentTitle}/${d.totalTitles}` : '';
  const card = mediaCard({
    state: d.state,
    label: d.id,
    badge,
    badgeClass,
    // The TMDB movie, once settled, replaces the disc label as the title.
    title:
      (d.movieTitle || d.discName || '') +
      (d.discName && d.discType ? ' · ' + d.discType : ''),
    lines: [
      d.movieTitle && d.discName ? 'Disc: ' + d.discName : '',
      showProgress && d.titleName ? 'Title: ' + d.titleName : '',
      d.statusText
    ],
    error: d.errorText,
    progress: showProgress ? d.progress : null,
    progressText:
      `${d.progress.toFixed(1)}%${titleOf}` +
      timeLeft(`${d.id}:${d.state}:${d.currentTitle}`, d.progress),
    artwork: d.artwork,
    actions,
    kind: 'drive',
    id: d.id
  });
  card.dataset.drive = d.id;
  return card;
}

// ---- Damaged discs: recovery (internal/rescue) ----

const RECOVERY_PHASES = {
  key: 'Reading the disc key',
  image: 'Reading the disc',
  extract: 'Unpacking the image',
  locate: 'Finding the damage',
  rip: 'Ripping the clean parts',
  join: 'Joining the parts',
  report: 'Checking the joins'
};

// recoveryOf is the recovery a drive's card shows: the latest one that is
// not filed yet (a filed one is a movie, and shows on its own card).
function recoveryOf(device) {
  return state.recoveries.findLast(
    r => r.device === device && r.status !== 'filed'
  );
}

// offeredText is what a damaged disc's card says, with why the automatic
// recovery did not start when it did not.
function offeredText(recovery) {
  const text =
    `The disc could not be read (${recovery.read_errors} read errors). ` +
    'Recover what can be read?';
  return recovery.error
    ? `${text} Automatic recovery did not start: ${recovery.error}`
    : text;
}

// recoveryDriveCard is a drive card whose disc is being recovered, or can
// be: it offers the recovery, shows its progress, or says why it failed.
function recoveryDriveCard(d, recovery) {
  const running = recovery.status === 'running';
  const offered = recovery.status === 'offered';
  const actions = [];
  if (offered) {
    actions.push({
      name: 'recover',
      title: 'Recover the film from this disc (reads it with ddrescue)'
    });
  } else if (running) {
    actions.push({
      name: 'cancel-recovery',
      icon: 'stop',
      title: 'Stop the recovery (it can be resumed)'
    });
  } else {
    actions.push({
      name: 'retry-recovery',
      icon: 'retry',
      title: 'Start the recovery again (the disc must be in the drive)'
    });
    actions.push({
      name: 'delete-recovery',
      icon: 'delete',
      title: 'Delete the recovery files'
    });
  }
  if (!running) actions.push({ name: 'eject', title: 'Eject' });
  actions.push({ name: 'logs', title: 'Logs' });
  const pct = (recovery.fraction * 100).toFixed(1);
  const read =
    recovery.phase === 'image'
      ? ` · ${recovery.rescued.toFixed(1)}% of the disc read`
      : '';
  const card = mediaCard({
    state: running ? 'ripping' : 'error',
    label: d.id,
    badge: offered
      ? 'Damaged'
      : running
        ? 'Recovering'
        : recovery.status === 'cancelled'
          ? 'Cancelled'
          : 'Failed',
    badgeClass: running ? 'badge-ripping' : 'badge-error',
    title: recovery.movie_title || recovery.disc_name,
    error: offered ? offeredText(recovery) : recovery.error,
    progress: running ? recovery.fraction * 100 : null,
    progressText: `${RECOVERY_PHASES[recovery.phase] || 'Starting'} ${pct}%` + read,
    artwork: d.artwork,
    actions,
    kind: 'drive',
    id: d.id
  });
  card.dataset.drive = d.id;
  return card;
}

async function refreshRecoveries() {
  try {
    state.recoveries = (await go()?.GetRecoveries()) || [];
    renderDrives();
  } catch (e) {
    appendLog('Could not load the recoveries: ' + e, '', 'error');
  }
}

// Index matches encode.ItemStatus in internal/encode/queue.go.
const QUEUE_STATUSES = ['queued', 'encoding', 'paused', 'completed', 'failed'];

function queueStatus(item) {
  return QUEUE_STATUSES[item.status] || 'queued';
}

// Card look per encode status: [card state, badge, badge class].
const QUEUE_CARDS = {
  encoding: ['ripping', 'Encoding', 'badge-ripping'],
  queued: ['waiting', 'Queued', 'badge-waiting'],
  paused: ['disc-type-select', 'Paused', 'badge-input'],
  completed: ['complete', 'Done', 'badge-complete'],
  failed: ['error', 'Failed', 'badge-error']
};

// Disc and title names come from the disc itself; escape before innerHTML.
function escapeHTML(text = '') {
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

function discTypeLabel(discType = 0) {
  return discType === 1 ? 'BluRay' : discType === 2 ? '4K UHD' : 'DVD';
}

// resolutionLabel is a movie card's one stat line: the picture size its
// disc type carries.
function resolutionLabel(discType = 0) {
  return discType === 1 ? '1080p' : discType === 2 ? '2160p (4K)' : '480p';
}

function renderQueueCard(item) {
  const status = queueStatus(item);
  const [cardState, badge, badgeClass] = QUEUE_CARDS[status];
  const title =
    item.movie_title || item.title_name || item.disc_name || 'Unknown';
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
function workerOf(item) {
  const status = queueStatus(item);
  if (status === 'encoding' || status === 'paused') {
    return item.worker ? workerById(item.worker) : localWorker();
  }
  if (status === 'queued' && item.analyzing && item.worker) {
    return workerById(item.worker);
  }
  return null;
}

// Progress samples per bar (key: what it measures), for timeLeft.
const progressRates = new Map();

// pruneProgressRates forgets the samples of bars whose movie or drive is
// gone, so the map does not grow over a long session.
function pruneProgressRates() {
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
function timeLeft(key, percent) {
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
function stageLabel(stage) {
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

function ago(iso) {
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

// ---- Workers panel ----
// One card per joined worker, kept between refreshes so a setting being
// typed is never wiped by a progress update. A worker that is busy or
// switched off is greyed out; the task it holds is outlined in its colour.

const workerCards = new Map(); // worker id -> { el, ref, open }

// Simple line icons for the buttons on a worker card; they take the text
// colour and are never dimmed with the card.
const WORKER_ICONS = {
  gear:
    '<path d="M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z"/>' +
    '<path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 ' +
    '2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 ' +
    '1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 ' +
    '0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06A1.65 1.65 0 0 0 ' +
    '4.68 15a1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 ' +
    '0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 ' +
    '2.83-2.83l.06.06A1.65 1.65 0 0 0 9 4.68a1.65 1.65 0 0 0 ' +
    '1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 ' +
    '1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06A1.65 1.65 0 0 0 19.4 ' +
    '9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 ' +
    '0-1.51 1z"/>',
  pause: '<path d="M8 5v14M16 5v14"/>',
  play: '<path d="M7 4.5v15l12-7.5z"/>',
  close: '<path d="M6 6l12 12M18 6L6 18"/>'
};

function workerIcon(name) {
  return (
    '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" ' +
    'stroke="currentColor" stroke-width="1.8" stroke-linecap="round" ' +
    `stroke-linejoin="round" aria-hidden="true">${WORKER_ICONS[name]}</svg>`
  );
}

// infoTip is a small (i) that shows its text on hover or focus, in place
// of a hint written out on the card.
function infoTip(text) {
  const tip = document.createElement('span');
  tip.className = 'info-tip';
  tip.tabIndex = 0;
  tip.setAttribute('role', 'img');
  tip.textContent = 'i';
  tip.title = text;
  tip.setAttribute('aria-label', text);
  return tip.outerHTML;
}

// A tip inside a checkbox's label must not tick the box.
document.addEventListener(
  'click',
  event => {
    if (event.target.closest('.info-tip')) event.preventDefault();
  },
  true
);

function workerById(id) {
  return state.workers.find(w => w.id === id);
}

// This machine's own encoder; it takes items no remote worker holds.
function localWorker() {
  return state.workers.find(w => w.local);
}

const AUTO_ENCODE_HINT =
  'On: takes queued encodes by itself. ' + 'Off: finishes its job, then waits.';

function createWorkerCard(w) {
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
function renderWorkerUpdate(ref, w) {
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

// saveWorker saves changes to a worker's settings, keeping the rest as
// they are; an error shows in errorEl.
async function saveWorker(id, changes, errorEl) {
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

let workerSettingsID = '';

function openWorkerSettings(id) {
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

function setupWorkerSettings() {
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

function updateWorkerCard(entry, w) {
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

function renderWorkers() {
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
let workersRequest = 0;
async function refreshWorkers() {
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

// formatBytes writes a size the way file managers do (base 1000).
function formatBytes(bytes) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
  let value = bytes;
  let unit = 0;
  while (value >= 1000 && unit < units.length - 1) {
    value /= 1000;
    unit++;
  }
  return `${value.toFixed(value < 10 && unit > 0 ? 1 : 0)} ${units[unit]}`;
}

// The update card in the header, left of Settings: names the next version
// and offers to download it, then restarts once running rips and settings
// detections are done; encodes go on through the restart. A system
// package or a source checkout only says a release is out and opens its
// page.
let updateState = {};

function renderUpdate(update = {}) {
  updateState = update;
  renderWorkers(); // their Update buttons name this app's version
  const button = document.getElementById('btn-update');
  const self = update.kind === 'self';
  const how =
    update.kind === 'package'
      ? 'Update it with your package manager.'
      : 'Pull and rebuild to update.';
  const looks = {
    available: self
      ? ['Update available', 'Download it now: running rips and encodes go on']
      : ['Update available', how],
    downloading: ['Downloading\u2026', ''],
    installed: update.restarting
      ? [
          'Restarting after current work\u2026',
          'Waits for running rips, settings detections and uploads; ' +
            'encodes go on through the restart'
        ]
      : [
          'Restart to update',
          'Encodes keep running through the restart; it waits only for ' +
            'running rips, settings detections and uploads'
        ],
    failed: ['Update failed', `${update.error || ''} (click to try again)`]
  };
  const look = looks[update.status];
  button.hidden = !look;
  if (!look) return;
  button.innerHTML = `<span class="update-label">${escapeHTML(look[0])}</span>
    <span class="update-version">v${escapeHTML(update.version || '')}</span>`;
  button.title = look[1];
  button.disabled = update.status === 'downloading' || !!update.restarting;
}

async function updateAction() {
  const update = updateState;
  try {
    if (update.status === 'installed') {
      await go()?.RestartForUpdate();
    } else if (update.kind !== 'self') {
      if (onThisComputer()) {
        await go()?.OpenUpdatePage();
      } else {
        window.open(update.url, '_blank', 'noopener');
      }
    } else {
      await go()?.InstallUpdate();
    }
  } catch (e) {
    alert('Update: ' + e);
  }
}

// The power choice ("When all done"): once the work is done the backend
// waits a minute before it suspends or shuts down; Cancel keeps it running.
let powerTimer = null;

function startPowerCountdown(action, seconds) {
  stopPowerCountdown();
  const label = action === 'suspend' ? 'Suspending' : 'Shutting down';
  const pending = document.getElementById('power-pending');
  let left = seconds;
  const tick = () => {
    pending.textContent = `All done. ${label} in ${Math.max(left, 0)} s`;
    left--;
  };
  tick();
  powerTimer = setInterval(tick, 1000);
  pending.hidden = false;
  document.getElementById('btn-power-cancel').hidden = false;
}

function stopPowerCountdown() {
  clearInterval(powerTimer);
  document.getElementById('power-pending').hidden = true;
  document.getElementById('btn-power-cancel').hidden = true;
}

// showWhenDone shows the chosen power action.
function showWhenDone(action = '') {
  document.getElementById('when-done').value = action || '';
}

async function setWhenDone(action) {
  try {
    await go()?.SetWhenDone(action);
  } catch (e) {
    alert('Could not set the power option: ' + e);
  }
}

// usageBar is one labelled bar of the panel's bottom cards; red from 90%.
// usageBar is a labelled bar; temp ({ c, hot }) shows the temperature of
// what it measures beside the label.
function usageBar(label, value, percent, tooltip = '', temp = null) {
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
async function refreshStats() {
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
function renderWorkerStats(ref, w) {
  const stats = w.local ? state.stats : w.stats;
  ref.stats.hidden = !stats;
  morphChildren(ref.stats, stats ? statRows(stats) : []);
}

// statRows are the usage bars of one machine's stats.
function statRows(stats) {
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

// ---- Target drive card: settings, space and the upload ----

// netCard holds the card's parts; it is built once so typing in its
// settings is never interrupted by an update.
let netCard = null;

function createNetworkCard() {
  const el = document.getElementById('network-card');
  el.className = 'side-card';
  el.innerHTML = `
    <div class="side-card-head">
      <span>TARGET DRIVE</span>
      <button class="worker-icon net-gear" title="Target drive settings"
        aria-label="Target drive settings">${workerIcon('gear')}</button>
    </div>
    <div class="side-card-line net-status"></div>
    <div class="net-space"></div>
    <label class="worker-auto net-send"><input type="checkbox">
      Send when encoded ${infoTip(
        'Moves each encode, its artwork and extras to the target drive ' +
          'once it is encoded. The raw rip stays here unless Settings ' +
          '\u203a Library deletes it.'
      )}</label>
    <label class="worker-auto net-overwrite"><input type="checkbox">
      Overwrite matching titles ${infoTip(
        'A film already on the target drive (same title and year, under ' +
          'any folder name) is replaced without asking. Off: you are ' +
          'asked, and no answer keeps it.'
      )}</label>
    <div class="net-tasks"></div>`;
  netCard = {
    status: el.querySelector('.net-status'),
    space: el.querySelector('.net-space'),
    send: el.querySelector('.net-send input'),
    overwrite: el.querySelector('.net-overwrite input'),
    tasks: el.querySelector('.net-tasks')
  };
  el.querySelector('.net-gear').addEventListener('click', openTargetSettings);
  netCard.send.addEventListener('change', async () => {
    try {
      await go()?.SetAutoSend(netCard.send.checked);
    } catch (e) {
      console.error('send when encoded:', e);
    }
    refreshArchiveStatus();
  });
  netCard.overwrite.addEventListener('change', async () => {
    try {
      await go()?.SetOverwriteTarget(netCard.overwrite.checked);
    } catch (e) {
      console.error('overwrite matching titles:', e);
    }
    refreshArchiveStatus();
  });
}

// ---- Target drive dialog: settings and the folder browser ----

const byID = id => document.getElementById(id);


function openTargetSettings() {
  const status = state.archiveStatus;
  byID('target-dir').value = status.dir || '';
  byID('target-browser').hidden = true;
  byID('target-error').textContent = '';
  byID('target-login').hidden = true;
  showModal('modal-target');
  if (String(status.error || '').startsWith('login needed:')) {
    showLogin(status.dir, status.error);
  }
}

// probeSeq numbers the folder box's login checks, so a late answer for
// text since changed is dropped.
let probeSeq = 0;
let probeTimer = 0;

// probeLogin asks a typed network address's server, after a pause in
// typing, whether it wants a login, and shows the login form if so.
function probeLogin() {
  clearTimeout(probeTimer);
  const typed = byID('target-dir').value.trim();
  const seq = ++probeSeq;
  if (!/^[a-z]+:\/\/[^/]+/i.test(typed)) return;
  probeTimer = setTimeout(async () => {
    try {
      await go()?.ListFolders(typed);
      if (seq === probeSeq && loginFor !== typed) {
        byID('target-login').hidden = true;
      }
    } catch (e) {
      const message = String(e);
      if (seq === probeSeq && message.startsWith('login needed:')) {
        showLogin(typed, message);
      }
    }
  }, 800);
}

// showLogin opens the folder browser at its login form.
function showLogin(address, message) {
  byID('target-browser').hidden = false;
  byID('target-browse-error').textContent = '';
  askLogin(address, message);
}

function setupTargetSettings() {
  byID('target-dir-tip').innerHTML = infoTip(
    'The folder that holds the movie folders, e.g. a Jellyfin movie ' +
      'library: on a drive of this computer or a network folder ' +
      '(smb://host/share/Movies, nfs://, sftp://user@host/, ftp://, ' +
      'dav://). Browse to pick one; a server that asks for a login gets ' +
      'one there, saved on this computer only.'
  );
  byID('btn-target-browse').addEventListener('click', () => {
    const browser = byID('target-browser');
    browser.hidden = !browser.hidden;
    if (!browser.hidden) openFolderBrowser();
  });
  byID('target-dir').addEventListener('input', probeLogin);
  // Enter in the folder box opens what was typed in the browser.
  byID('target-dir').addEventListener('keydown', e => {
    if (e.key === 'Enter') {
      e.preventDefault();
      byID('target-browser').hidden = false;
      openFolderBrowser();
    }
  });
  byID('btn-target-login').addEventListener('click', logInFolder);
  byID('target-login-password').addEventListener('keydown', e => {
    if (e.key === 'Enter') {
      e.preventDefault();
      logInFolder();
    }
  });
  byID('btn-target-cancel').addEventListener('click', hideModal);
  byID('target-form').addEventListener('submit', async e => {
    e.preventDefault();
    try {
      await go()?.SetTargetFolder(byID('target-dir').value.trim());
      hideModal();
    } catch (err) {
      const message = String(err);
      if (message.startsWith('login needed:')) {
        showLogin(byID('target-dir').value.trim(), message);
      } else {
        byID('target-error').textContent = message;
      }
    }
    await refreshArchiveStatus();
    refreshArchiveMovies();
  });
}

// isNetworkPath: a network address (smb://, nfs://, sftp:// ...) rather
// than a folder of this computer.
function isNetworkPath(path) {
  return /^[a-z]+:\/\//i.test(path);
}

// loginFor is the address the login form logs in to.
let loginFor = '';

// askLogin shows the login form for an address whose server wants one
// (an error starting "login needed:"); the domain is SMB's only.
function askLogin(address, message) {
  loginFor = address;
  byID('target-login-server').textContent = message.replace(/^login needed: /, '');
  byID('target-login-domain').hidden = !address.toLowerCase().startsWith('smb://');
  byID('target-login-password').value = '';
  byID('target-login').hidden = false;
  // Typing in the folder box keeps its focus.
  if (document.activeElement !== byID('target-dir')) {
    byID('target-login-user').focus();
  }
}

async function logInFolder() {
  const error = byID('target-browse-error');
  error.textContent = 'Logging in\u2026';
  try {
    const list = await go()?.LogInNetwork(
      loginFor,
      byID('target-login-user').value,
      byID('target-login-domain').value,
      byID('target-login-password').value
    );
    byID('target-login-password').value = '';
    showFolders(list);
  } catch (e) {
    const message = String(e);
    error.textContent = message.replace(/^login needed: /, '');
  }
}

// The folder browser lists the folders in the folder box: of the computer
// running mkvauto, or of a network address (a bare host is taken as SMB).
// Picking a folder fills the box, so Save keeps what is shown. This
// computer's other drives are shortcuts.
async function openFolderBrowser() {
  let typed = byID('target-dir').value.trim();
  if (typed && !typed.startsWith('/') && !isNetworkPath(typed)) {
    typed = 'smb://' + typed;
  }
  await browseFolder(typed);
  try {
    const drives = (await go()?.GetTargetDrives()) || [];
    byID('target-drives').replaceChildren(
      ...drives.map(drive =>
        folderButton(
          drive.name,
          drive.path,
          `${drive.path}: ${formatBytes(drive.free)} free of ` +
            formatBytes(drive.total),
          'folder-drive'
        )
      )
    );
  } catch (e) {
    console.error('target drives:', e);
  }
}

// browseFolder shows the folders in path; it reports whether it could.
async function browseFolder(path) {
  const error = byID('target-browse-error');
  error.textContent = isNetworkPath(path) ? 'Connecting\u2026' : '';
  try {
    showFolders(await go()?.ListFolders(path));
    return true;
  } catch (e) {
    const message = String(e);
    if (message.startsWith('login needed:')) {
      error.textContent = '';
      askLogin(path, message);
    } else {
      error.textContent = message;
    }
    return false;
  }
}

// showFolders lists a folder in the folder browser.
function showFolders(list) {
  byID('target-login').hidden = true;
  byID('target-dir').value = list.path;
  const join = name => (list.path === '/' ? '' : list.path) + '/' + name;
  const rows = list.folders.map(name =>
    folderButton(name, join(name), join(name))
  );
  if (list.parent) {
    rows.unshift(folderButton('\u2191 Up', list.parent, list.parent));
  }
  if (!rows.length) {
    const empty = document.createElement('div');
    empty.className = 'folder-empty';
    empty.textContent = 'No folders here.';
    rows.push(empty);
  }
  byID('target-folders').replaceChildren(...rows);
  byID('target-browse-error').textContent = '';
}

function folderButton(text, path, title, className = 'folder-item') {
  const button = document.createElement('button');
  button.type = 'button';
  button.className = className;
  button.textContent = text;
  button.title = title;
  button.addEventListener('click', () => browseFolder(path));
  return button;
}

function renderNetworkCard() {
  if (!netCard) createNetworkCard();
  const status = state.archiveStatus;
  const line = !status.dir
    ? ['Not set: choose a folder with the gear.', 'dim']
    : status.online
      ? [status.dir, 'dim']
      : [status.error || `Cannot reach ${status.dir}`, 'error'];
  netCard.status.textContent = '\u200e' + line[0];
  netCard.status.title = line[0];
  netCard.status.className = `side-card-line net-status ${line[1]}`;
  netCard.send.checked = !!status.auto_send;
  netCard.send.disabled = !status.dir;
  netCard.overwrite.checked = !!status.overwrite;
  netCard.overwrite.disabled = !status.dir;
  const used = status.total ? 100 * (1 - status.free / status.total) : 0;
  morphChildren(
    netCard.space,
    status.online
      ? [
          usageBar(
            'Space',
            `${formatBytes(status.free)} free of ${formatBytes(status.total)}`,
            used,
            status.dir
          )
        ]
      : []
  );
  const tasks = status.tasks || [];
  const running = tasks.find(t => t.running);
  const rows = [];
  const sendingRip =
    running?.uploading && state.rips.find(r => r.id === running.id);
  if (sendingRip) {
    // Like a worker's job: the movie sits in the card while it is sent.
    const card = renderRipCard(sendingRip);
    card.classList.add('stage-encoded');
    const slot = document.createElement('div');
    slot.className = 'worker-slot';
    slot.append(card);
    rows.push(slot);
  } else if (running) {
    const rip = state.rips.find(r => r.id === running.id);
    rows.push(
      usageBar(
        `${TASK_NAMES[running.kind]}: ${rip?.movie_title || running.id}`,
        `${running.step} ${running.progress.toFixed(0)}%`,
        running.progress
      )
    );
  }
  const waiting = tasks.length - (running ? 1 : 0);
  if (waiting > 0) {
    const more = document.createElement('div');
    more.className = 'side-card-line dim net-task';
    more.textContent = `${waiting} more waiting (one at a time)`;
    rows.push(more);
  }
  rows.forEach(row => row.classList.add('net-task'));
  morphChildren(netCard.tasks, rows);
}

async function refreshArchiveStatus() {
  try {
    showArchiveStatus((await go()?.GetArchiveStatus()) || { tasks: [] });
  } catch (e) {
    console.error('target drive:', e);
  }
}

function showArchiveStatus(status) {
  const hadDir = state.archiveStatus.dir;
  state.archiveStatus = { ...status, tasks: status.tasks || [] };
  renderNetworkCard();
  if (view.page === 'archive' && hadDir !== status.dir) {
    refreshArchiveMovies();
  }
  scheduleBoard(); // the Done cards show their tasks
}

// The storage indicator at the bottom of the Workers panel: one bar per
// disk (the library's, and the rips' when they are staged elsewhere).
async function refreshStorage() {
  try {
    state.storage = (await go()?.GetStorage()) || [];
  } catch (e) {
    console.error('storage:', e);
    return;
  }
  renderStorage();
}

// renderStorage draws the disk bars (no drive temperatures: not wanted).
function renderStorage() {
  const rows = state.storage.map(disk => {
    const used = disk.total ? 100 * (1 - disk.free / disk.total) : 0;
    return usageBar(
      disk.label,
      `${formatBytes(disk.free)} free of ${formatBytes(disk.total)}`,
      used,
      disk.path + (disk.temp?.title ? ` (${disk.temp.title})` : '')
    );
  });
  morphChildren(document.getElementById('storage'), rows);
}

// Copies text with the clipboard API, or a hidden field where that API is
// not allowed (a page opened by a LAN address is not a secure context).
async function copyText(text) {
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

function setupCopyButtons() {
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
async function openWorkerDialog() {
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

// ---- Setup banner ----
// Shows what this machine still needs (programs, the sg module, drive
// access) with a Fix button where the app can do it itself.

let setupBusy = false;
let setupTimer = null;

function renderSetup(checks, error = '') {
  const banner = document.getElementById('setup-banner');
  const bad = (checks || []).filter(c => !c.ok);
  banner.classList.toggle('hidden', bad.length === 0);
  clearInterval(setupTimer);
  if (bad.length === 0) {
    return;
  }
  // While something is missing, look again now and then: the user may fix
  // it in a terminal.
  setupTimer = setInterval(checkSetup, 20000);
  const list = document.getElementById('setup-list');
  list.innerHTML = '';
  bad.forEach(c => {
    const item = document.createElement('div');
    item.className = 'setup-item';
    item.innerHTML = `
      <div class="setup-text">
        <div><span class="setup-name">${escapeHTML(c.name)}</span>
          <span class="setup-detail"> ${escapeHTML(c.detail)}</span></div>
        ${c.fix ? `<code class="setup-cmd">${escapeHTML(c.fix)}</code>` : ''}
      </div>
      ${c.can_fix ? '<button class="btn-primary setup-fix">Fix</button>' : ''}`;
    const button = item.querySelector('.setup-fix');
    if (button) {
      button.addEventListener('click', () => fixSetup(c.id, button));
    }
    list.appendChild(item);
  });
  if (error) {
    const err = document.createElement('div');
    err.className = 'setup-error';
    err.textContent = error;
    list.appendChild(err);
  }
}

async function checkSetup() {
  if (setupBusy) {
    return;
  }
  try {
    renderSetup((await go()?.SystemCheck()) || []);
  } catch (e) {
    /* the page is still starting */
  }
}

async function fixSetup(id, button) {
  setupBusy = true;
  button.disabled = true;
  button.textContent = 'Fixing\u2026';
  let checks = [];
  let error = '';
  try {
    checks = (await go()?.FixSystem(id)) || [];
  } catch (e) {
    error = String(e);
    checks = (await go()?.SystemCheck()) || [];
  }
  setupBusy = false;
  renderSetup(checks, error);
}

function renderQueue() {
  state.encodeRunning = state.queue.some(i => queueStatus(i) === 'encoding');
  pruneProgressRates();
  scheduleBoard();
}

// The Ripped list comes from the library folders: a movie is encoded when
// its "- Encoded" file exists, otherwise the queue says how far it is.
function ripEncodeStatus(rip) {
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
const TASK_NAMES = {
  report: 'Encode report',
  finish: 'After encode',
  clean: 'Clean raw',
  send: 'Send'
};

// uploadingTask is the movie task sending a movie to the target drive
// now, if one is.
function uploadingTask() {
  return state.archiveStatus.tasks.find(t => t.running && t.uploading);
}

function renderRipCard(rip) {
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

function renderRips() {
  scheduleBoard();
  renderNetworkCard(); // the movie being sent sits in it
}

// ---- The board: every drive, rip and encode in one place ----

// Stages in process order. Each has its own outline colour (style.css,
// .stage-<name>); the stage sort lists the furthest stage first.
const STAGES = {
  drive: { rank: 0, label: 'Drive' },
  ripping: { rank: 1, label: 'Ripping' },
  ripped: { rank: 2, label: 'Ripped' },
  queued: { rank: 3, label: 'Queued' },
  analyzing: { rank: 4, label: 'Detecting Settings' },
  encoding: { rank: 5, label: 'Encoding' },
  failed: { rank: 6, label: 'Failed' },
  encoded: { rank: 7, label: 'Done' }
};

// queueOrder is an entry's place in the queue, which workers follow; rips
// that are not queued come after.
const queueOrder = entry => entry.order ?? Number.MAX_SAFE_INTEGER;

const SORTS = {
  // Furthest along first, down to the drives; within a stage, the order
  // workers take the movies in.
  stage: (a, b) =>
    STAGES[b.stage].rank - STAGES[a.stage].rank ||
    queueOrder(a) - queueOrder(b) ||
    b.date - a.date,
  title: (a, b) => a.title.localeCompare(b.title, undefined, { numeric: true }),
  newest: (a, b) => b.date - a.date,
  oldest: (a, b) => a.date - b.date,
  type: (a, b) => a.type.localeCompare(b.type) || a.title.localeCompare(b.title)
};

// How the board looks; a per-viewer convenience kept in localStorage.
// hidden lists the stages switched off in the legend.
// page: 'library' (rips, queue and encodes) or 'archive' (the target
// drive); mode and size: how the library shows.
const view = {
  page: 'library',
  sort: 'stage',
  mode: 'cards',
  size: 'm',
  hidden: []
};
try {
  Object.assign(view, JSON.parse(localStorage.getItem('mkvauto.view') || '{}'));
  // The archive was once a view mode; it is a page of its own now.
  if (view.page === 'archive') Object.assign(view, { page: 'archive', mode: 'cards' });
} catch (e) {
  /* storage blocked: defaults */
}

function saveView() {
  try {
    localStorage.setItem('mkvauto.view', JSON.stringify(view));
  } catch (e) {
    /* storage blocked: the choice lasts this visit */
  }
}

// driveStage is the outline of a drive card: ripping, or an idle drive.
const driveStage = d => (busyDrive(d) ? 'ripping' : 'drive');

// boardEntries turns queue items and library rips into one entry per film.
// A rip with an unfinished queue item shows as that item; a finished encode
// shows as its rip ("Encoded"). Drives have their own row above (renderDrives
// in renderBoard).
function boardEntries(withWorking = false) {
  const entries = [];
  const time = iso => (iso ? new Date(iso).getTime() || 0 : 0);
  const ripPaths = new Set(state.rips.map(r => r.path));
  const activeItem = {};
  state.queue.forEach((item, order) => {
    const status = queueStatus(item);
    if (status === 'completed' && ripPaths.has(item.source_path)) return;
    if (status !== 'completed') activeItem[item.source_path] = item;
    // A movie a worker holds is shown in that worker's card instead (the
    // Kanban view shows it in its column too).
    const working = workerOf(item);
    if (working && !withWorking) return;
    const stage =
      status === 'completed'
        ? 'encoded'
        : status === 'failed'
          ? 'failed'
          : status === 'encoding' || status === 'paused'
            ? 'encoding'
            : item.analyzing
              ? working
                ? 'analyzing'
                : 'ripped'
              : 'queued';
    entries.push({
      stage,
      held: !!item.held,
      title: item.movie_title || item.title_name || item.disc_name || 'Unknown',
      date: time(item.created_at),
      type: resolutionLabel(item.disc_type),
      disc: item.disc_name || '',
      progress: null,
      worker: '',
      kind: 'encode',
      id: item.id,
      order,
      card: () => renderQueueCard(item)
    });
  });
  // The movie being sent sits in the TARGET DRIVE card instead, as a
  // worker's does (Kanban shows it in its column too).
  const sending = uploadingTask();
  state.rips.forEach(rip => {
    if (activeItem[rip.path]) return;
    if (!withWorking && sending?.id === rip.id) return;
    entries.push({
      stage: rip.encoded_path || rip.archived_to ? 'encoded' : 'ripped',
      title: rip.movie_title || rip.id,
      date: time(rip.ripped_at),
      type: resolutionLabel(rip.disc_type),
      disc: rip.disc_name || '',
      progress: null,
      worker: '',
      kind: 'rip',
      id: rip.id,
      card: () => renderRipCard(rip)
    });
  });
  // Done movies always go to the back, after the held ones, whatever the
  // sort.
  const sort = SORTS[view.sort] || SORTS.stage;
  const done = entry => entry.stage === 'encoded';
  return entries.sort(
    (a, b) => done(a) - done(b) || !!a.held - !!b.held || sort(a, b)
  );
}

// Progress events arrive many times a second; draw the board and the
// worker cards (which hold the movies being worked on) at most once a frame.
let boardPending = false;
function scheduleBoard() {
  if (boardPending) return;
  boardPending = true;
  requestAnimationFrame(() => {
    boardPending = false;
    renderWorkers();
    renderBoard();
  });
}

// morphChildren makes container's children match nodes while keeping the
// elements that stay the same, so an update never reloads cover images or
// makes the board flash: only changed attributes and text are touched.
function morphChildren(container, nodes) {
  nodes.forEach((node, index) => {
    const old = container.childNodes[index];
    if (!old) {
      container.appendChild(node);
    } else if (
      old.nodeType !== node.nodeType ||
      old.nodeName !== node.nodeName
    ) {
      container.replaceChild(node, old);
    } else if (old.nodeType === Node.ELEMENT_NODE) {
      morphElement(old, node);
    } else if (old.nodeValue !== node.nodeValue) {
      old.nodeValue = node.nodeValue;
    }
  });
  while (container.childNodes.length > nodes.length) {
    container.lastChild.remove();
  }
}

function morphElement(old, node) {
  for (const { name } of [...old.attributes]) {
    if (!node.hasAttribute(name)) old.removeAttribute(name);
  }
  for (const { name, value } of [...node.attributes]) {
    if (old.getAttribute(name) !== value) old.setAttribute(name, value);
  }
  morphChildren(old, [...node.childNodes]);
}

function renderBoard() {
  const drives = Object.values(state.drives);
  const driveGrid = document.getElementById('drives');
  driveGrid.className = `card-grid board-cards size-${view.size}`;
  const shown = stage => !view.hidden.includes(stage);
  morphChildren(
    driveGrid,
    drives
      .filter(d => shown(driveStage(d)))
      .map(d => {
        const card = driveCard(d);
        card.classList.add('stage-' + driveStage(d));
        return card;
      })
  );
  const drivesTitle = document.getElementById('drives-title');
  drivesTitle.textContent = `DRIVES (${drives.length})`;
  // The target drive page shows only what is on the target drive.
  drivesTitle.hidden = drives.length === 0 || view.page === 'archive';
  driveGrid.hidden = view.page === 'archive';

  const board = document.getElementById('board');
  renderViewControls();
  if (view.page === 'archive') {
    renderArchive(board);
    return;
  }
  const all = boardEntries(view.mode === 'kanban');
  const entries = all.filter(e => shown(e.stage));
  setBoardTitle(`MOVIES (${entries.length})`);
  renderLegend([...all, ...drives.map(d => ({ stage: driveStage(d) }))]);
  board.className =
    view.mode === 'details'
      ? 'board-details'
      : view.mode === 'kanban'
        ? 'board-kanban'
        : `card-grid board-${view.mode} size-${view.size}`;
  if (view.mode === 'details') {
    morphChildren(board, [detailsTable(entries)]);
  } else if (view.mode === 'kanban') {
    morphChildren(board, kanbanColumns(entries));
  } else {
    morphChildren(
      board,
      entries.map(entry => {
        const card = entry.card();
        card.classList.add('stage-' + entry.stage);
        return card;
      })
    );
  }
  markDrag();
}

function setBoardTitle(text) {
  const title = document.getElementById('board-title');
  if (title.textContent !== text) {
    title.textContent = text;
  }
}

// KANBAN_STAGES are the Kanban view's columns, in process order; drives
// keep their own row above.
const KANBAN_STAGES = [
  'ripped',
  'queued',
  'analyzing',
  'encoding',
  'failed',
  'encoded'
];

// kanbanColumns puts the entries in one column per stage. Empty columns
// stay, so the board keeps its shape; hidden stages are left out.
function kanbanColumns(entries) {
  return KANBAN_STAGES.filter(stage => !view.hidden.includes(stage)).map(
    stage => {
      const cards = entries.filter(e => e.stage === stage);
      const column = document.createElement('div');
      column.className = 'kanban-col';
      column.dataset.stage = stage;
      column.innerHTML = `<div class="kanban-col-head">
        <span>${STAGES[stage].label.toUpperCase()}</span>
        <span>${cards.length}</span></div>
        <div class="kanban-cards"></div>`;
      const list = column.querySelector('.kanban-cards');
      cards.forEach(entry => {
        const card = entry.card();
        card.classList.add('stage-' + entry.stage);
        list.appendChild(card);
      });
      return column;
    }
  );
}

// ---- Archive: the movies on the target drive ----

const ARCHIVE_SORTS = {
  newest: (a, b) => b.date - a.date,
  oldest: (a, b) => a.date - b.date,
  type: (a, b) => a.type.localeCompare(b.type) || a.title.localeCompare(b.title)
};

// renderArchive shows the target drive's movies as cards without stage
// tabs; a click changes a movie's title and artwork.
function renderArchive(board) {
  document.getElementById('board-legend').replaceChildren();
  board.className = `card-grid board-archive size-${view.size}`;
  const message = !state.archiveStatus.dir
    ? 'No target drive is set: set it in its card at the bottom left.'
    : state.archiveError ||
      (state.archiveMovies.length === 0
        ? 'No movies on the target drive yet.'
        : '');
  setBoardTitle(`TARGET DRIVE (${state.archiveMovies.length})`);
  if (message) {
    const empty = document.createElement('div');
    empty.className = 'board-empty';
    empty.textContent = message;
    morphChildren(board, [empty]);
    return;
  }
  const movies = state.archiveMovies.map(movie => ({
    movie,
    // A folder mkvauto did not write: its name without the TMDB id.
    title: movie.movie_title || movie.id.replace(/ \[tmdbid-\d+\]$/, ''),
    date: new Date(movie.added_at).getTime() || 0,
    type: discTypeLabel(movie.disc_type)
  }));
  const sort =
    ARCHIVE_SORTS[view.sort] ||
    ((a, b) => a.title.localeCompare(b.title, undefined, { numeric: true }));
  morphChildren(
    board,
    movies.sort(sort).map(({ movie, title }) =>
      mediaCard({
        kind: 'archive',
        id: movie.id,
        state: 'waiting', // a plain outline: archive cards have no stage
        // Only a movie mkvauto sent knows its disc, so its resolution.
        label: movie.disc_name
          ? resolutionLabel(movie.disc_type)
          : movie.path
            ? ''
            : 'No movie file',
        title,
        artwork: movie.artwork,
        archive: true,
        tooltip: movie.path || movie.id
      })
    )
  );
}

let archiveRequest = 0;
async function refreshArchiveMovies() {
  const request = ++archiveRequest;
  let movies = [];
  let error = '';
  try {
    movies = state.archiveStatus.dir ? (await go()?.GetArchive()) || [] : [];
  } catch (e) {
    error = 'Cannot read the target drive: ' + e;
  }
  if (request !== archiveRequest) return; // a newer answer is coming
  state.archiveMovies = movies;
  state.archiveError = error;
  scheduleBoard();
}

// ---- Queue order: drag waiting movies to where they should go ----

// drag is the movie being dragged and where it would land. The board is
// redrawn during a drag, so its marks are put back after each draw.
const drag = { id: '', target: '', before: true };

function markDrag() {
  document.querySelectorAll('#board [data-kind="encode"]').forEach(el => {
    const id = el.dataset.id;
    el.classList.toggle('dragging', id === drag.id);
    el.classList.toggle('drop-before', id === drag.target && drag.before);
    el.classList.toggle('drop-after', id === drag.target && !drag.before);
  });
}

function dropTarget(e) {
  const el = e.target.closest('[draggable="true"][data-kind="encode"]');
  return el && el.dataset.id !== drag.id ? el : null;
}

function setupQueueDrag() {
  const board = document.getElementById('board');
  board.addEventListener('dragstart', e => {
    const el = e.target.closest('[draggable="true"][data-kind="encode"]');
    if (!el) return;
    drag.id = el.dataset.id;
    e.dataTransfer.effectAllowed = 'move';
    e.dataTransfer.setData('text/plain', drag.id);
    markDrag();
  });
  board.addEventListener('dragover', e => {
    const el = drag.id ? dropTarget(e) : null;
    if (!el) return;
    e.preventDefault();
    const box = el.getBoundingClientRect();
    drag.target = el.dataset.id;
    // Cards sit side by side, list rows above each other.
    drag.before =
      view.mode === 'cards'
        ? e.clientX < box.left + box.width / 2
        : e.clientY < box.top + box.height / 2;
    markDrag();
  });
  board.addEventListener('drop', async e => {
    const el = drag.id ? dropTarget(e) : null;
    if (!el) return;
    e.preventDefault();
    const id = drag.id;
    const index = state.queue.findIndex(i => i.id === el.dataset.id);
    const before = drag.before
      ? el.dataset.id
      : state.queue[index + 1]?.id || '';
    endDrag();
    if (before === id) return; // already there
    try {
      await go()?.MoveQueueItem(id, before);
    } catch (err) {
      alert(err);
    }
  });
  board.addEventListener('dragend', endDrag);
}

function endDrag() {
  Object.assign(drag, { id: '', target: '', before: true });
  markDrag();
}

// The legend names each stage's outline colour, for the stages present;
// each is a switch that shows or hides that stage's cards.
function renderLegend(entries) {
  const present = new Set(entries.map(e => e.stage));
  // Patched in place, not rebuilt: it is drawn on every progress update,
  // and rebuilt buttons flash and lose their hover.
  const chips = document.createElement('div');
  chips.innerHTML = Object.keys(STAGES)
    .filter(s => present.has(s) || view.hidden.includes(s))
    .map(s => {
      const on = !view.hidden.includes(s);
      return `<button type="button" class="legend-chip stage-${s}"
        data-stage="${s}" aria-pressed="${on}"
        title="${on ? 'Hide' : 'Show'} ${STAGES[s].label.toLowerCase()}">
        ${STAGES[s].label}</button>`;
    })
    .join('');
  morphChildren(document.getElementById('board-legend'), [...chips.childNodes]);
}

function renderViewControls() {
  const archive = view.page === 'archive';
  document.getElementById('board-sort').value = view.sort;
  // The target drive shows cards only: its choices are their sizes.
  const select = document.getElementById('board-view');
  for (const option of select.options) {
    option.hidden = archive && !option.value.startsWith('cards:');
  }
  select.value =
    archive || view.mode === 'cards' ? `cards:${view.size}` : view.mode;
  document.getElementById('board-sort-field').hidden = archive;
  document.getElementById('board-legend').hidden = archive;
  document.querySelectorAll('#page-tabs [role="tab"]').forEach(tab => {
    tab.setAttribute('aria-selected', String(tab.dataset.page === view.page));
  });
}

// detailsTable is the detailed list view: one row per film, with the same
// icons as the cards (the clicks are handled the same way).
function detailsTable(entries) {
  const table = document.createElement('table');
  table.className = 'details-table';
  table.innerHTML = `<thead><tr><th>Stage</th><th>Title</th>
    <th>Resolution</th><th>Progress</th><th>Worker</th><th></th>
    </tr></thead>`;
  const body = document.createElement('tbody');
  entries.forEach(entry => {
    const card = entry.card(); // its icons, reused in the row
    const row = document.createElement('tr');
    row.className = 'stage-' + entry.stage;
    row.dataset.kind = entry.kind;
    row.dataset.id = entry.id;
    row.draggable = card.draggable;
    row.innerHTML = `
      <td><span class="legend-chip stage-${entry.stage}">
        ${STAGES[entry.stage].label}</span></td>
      <td class="details-title">${escapeHTML(entry.title)}</td>
      <td>${escapeHTML(entry.type)}</td>
      <td>${entry.progress === null ? '' : entry.progress.toFixed(1) + '%'}</td>
      <td>${escapeHTML(entry.worker)}</td>
      <td class="details-icons"></td>`;
    const icons = card.querySelector('.card-icons');
    const hold = card.querySelector('.card-hold');
    if (icons && hold) icons.prepend(hold);
    if (icons) row.querySelector('.details-icons').appendChild(icons);
    body.appendChild(row);
  });
  table.appendChild(body);
  return table;
}

// LOG_LEVELS orders the levels, so a filter shows its level and worse.
const LOG_LEVELS = { info: 0, warn: 1, error: 2 };

// A log entry from the backend: { time, source, level, message }. Entries
// the page makes itself (appendLog) have the same shape.
function appendLog(message, source = '', level = 'info') {
  addLog({ time: new Date().toISOString(), source, level, message });
}

function addLog(entry) {
  state.logs.push(entry);
  if (state.logs.length > 2000) state.logs.shift();
  const view = state.logView;
  if (view !== null && (view === '' || view === entry.source)) {
    state.logShown.push(entry);
    addLogLine(entry);
  }
}

function addLogLine({ time, level = 'info', message }) {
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

function renderLogs() {
  document.getElementById('log-output').innerHTML = '';
  state.logShown.forEach(addLogLine);
  const output = document.getElementById('log-output');
  output.scrollTop = output.scrollHeight;
}

// Log popup. source is a drive ("/dev/sr0"), an encode ("encode:<id>") or
// '' for everything; it keeps following new entries. A ripped movie's log is
// a saved file, so its lines are shown as is (live = false).
function openLogs(title, entries, source = '', live = true) {
  document.getElementById('logs-title').textContent = title;
  document.getElementById('log-level').value = 'info';
  state.logShown = entries.map(entry =>
    typeof entry === 'string' ? { message: entry } : entry
  );
  state.logView = live ? source : null;
  showModal('modal-logs');
  renderLogs();
}

// ---- Modals ----

function showModal(id) {
  document.getElementById('modal-overlay').classList.remove('hidden');
  document.querySelectorAll('.modal').forEach(m => m.classList.add('hidden'));
  document.getElementById(id).classList.remove('hidden');
}

function hideModal() {
  state.logView = null;
  document.getElementById('modal-overlay').classList.add('hidden');
  document.querySelectorAll('.modal').forEach(m => m.classList.add('hidden'));
}

// Prompt countdown: a question from the backend takes its default after a
// few seconds (the payload's `seconds`), so unattended rips keep going. Using
// the dialog holds it (HoldPrompt) until the user answers.
const PROMPT_MODALS = {
  'rip:exists': 'modal-rip-exists',
  'send:exists': 'modal-send-exists',
  'tmdb:select': 'modal-tmdb-select',
  'artwork:select': 'modal-artwork-select'
};
const PROMPT_DEFAULTS = {
  'rip:exists': 'Keeping the earlier rip',
  'send:exists': 'Keeping the film on the target drive',
  'tmdb:select': 'Using the best match',
  'artwork:select': 'Using the top voted artwork'
};
const countdown = { timer: null, event: null, held: false, el: null };

function startCountdown(event, seconds) {
  stopCountdown();
  const modal = document.getElementById(PROMPT_MODALS[event]);
  let el = modal.querySelector('.prompt-countdown');
  if (!el) {
    el = document.createElement('p');
    el.className = 'prompt-countdown';
    el.setAttribute('role', 'status');
    modal.querySelector('h3').after(el);
  }
  Object.assign(countdown, { event, held: false, el });
  let left = seconds || 10;
  const tick = () => {
    if (left < 0) return stopCountdown();
    el.textContent =
      `${PROMPT_DEFAULTS[event]} in ${left} s. ` +
      'Click or type here to take your time.';
    left--;
  };
  tick();
  countdown.timer = setInterval(tick, 1000);
}

// holdCountdown shows the question waiting for the user; seconds is how
// long the backend now waits.
function holdCountdown(seconds) {
  if (!countdown.event || countdown.held) return;
  clearInterval(countdown.timer);
  countdown.held = true;
  const minutes = Math.round(seconds / 60);
  countdown.el.textContent = `Waiting for your choice (up to ${minutes} min).`;
}

function stopCountdown() {
  clearInterval(countdown.timer);
  countdown.event = null;
}

// The first touch of a counting-down dialog holds its question.
function setupPromptHold() {
  Object.entries(PROMPT_MODALS).forEach(([event, id]) => {
    const hold = () => {
      if (countdown.event !== event || countdown.held) return;
      go()?.HoldPrompt();
      holdCountdown(120);
    };
    const modal = document.getElementById(id);
    for (const type of ['pointerdown', 'keydown', 'input']) {
      modal.addEventListener(type, hold);
    }
  });
}

// Title selection modal
function openTitleSelectModal(driveID, titles) {
  state.pendingTitleDrive = driveID;
  state.pendingTitles = titles.map(t => ({ ...t, selected: false }));
  document.getElementById('title-select-disc').textContent =
    `Drive: ${driveID}`;
  renderTitleList();
  showModal('modal-title-select');
}

function renderTitleList() {
  const list = document.getElementById('title-list');
  list.innerHTML = '';
  state.pendingTitles.forEach((t, idx) => {
    const item = document.createElement('div');
    item.className = `title-item${t.selected ? ' selected' : ''}`;

    const check = document.createElement('span');
    check.className = 'title-check';
    check.textContent = t.selected ? '☑' : '☐';

    const name = document.createElement('span');
    name.className = 'title-item-name';
    name.textContent = t.name || 'Title ' + t.id;

    const meta = document.createElement('span');
    meta.className = 'title-item-meta';
    meta.textContent = `${t.duration} · ${t.size}`;

    item.appendChild(check);
    item.appendChild(name);
    item.appendChild(meta);

    // Toggle in place; never call renderTitleList() here: re-rendering
    // from a pointerdown handler destroys the element and makes
    // webkit2gtk misfire events.
    item.addEventListener('pointerdown', e => {
      e.preventDefault();
      const sel = !state.pendingTitles[idx].selected;
      state.pendingTitles[idx].selected = sel;
      item.classList.toggle('selected', sel);
      check.textContent = sel ? '☑' : '☐';
    });

    list.appendChild(item);
  });
}

// "Already ripped" modal: overwrite or keep the files from an earlier rip.
function openRipExistsModal(driveID, discName, files) {
  state.promptEvent = 'rip:exists';
  state.promptDrive = driveID;
  document.getElementById('rip-exists-disc').textContent =
    `${driveID} · disc "${discName}" was ripped before:`;
  const list = document.getElementById('rip-exists-files');
  list.innerHTML = '';
  files.forEach(name => {
    const item = document.createElement('li');
    item.textContent = name;
    list.appendChild(item);
  });
  showModal('modal-rip-exists');
}

// The movie being sent is already on the target drive (the same film,
// maybe under another folder name): overwrite it or keep it.
function openSendExistsModal(movie, existing) {
  state.promptEvent = 'send:exists';
  state.promptDrive = 'target';
  byID('send-exists-text').textContent =
    existing === movie
      ? `${movie} is already on the target drive.`
      : `${movie} is already on the target drive as \u201c${existing}\u201d.`;
  showModal('modal-send-exists');
}

function answerSendExists(overwrite) {
  state.promptEvent = null;
  go()?.AnswerSendExists(overwrite);
  hideModal();
}

function answerRipExists(overwrite) {
  state.promptEvent = null;
  go()?.SubmitOverwrite(overwrite);
  hideModal();
}

// TMDB match modal. The rip is already running; this only names the movie
// and its artwork. With no automatic match the list starts empty and the
// search box is prefilled from the disc label.
function openTMDBSelectModal(driveID, discName, candidates = [], query = '') {
  state.promptEvent = 'tmdb:select';
  state.promptDrive = driveID;
  state.editTarget = null;
  setCancelRipLabels('Cancel rip');
  document.getElementById('tmdb-select-disc').textContent =
    `${driveID} · disc "${discName}" (ripping continues meanwhile)`;
  document.getElementById('tmdb-search-input').value = query;
  renderTMDBCandidates(
    candidates,
    `No TMDB match for "${discName}". Search by the movie's name above.`
  );
  showModal('modal-tmdb-select');
}

// closeMovieSelection closes the movie or artwork dialog. An edit changes
// nothing; a rip's question keeps its default (the best match after its
// countdown, the top voted artwork right away), as if left unanswered.
function closeMovieSelection() {
  const open = id => !document.getElementById(id).classList.contains('hidden');
  if (!open('modal-tmdb-select') && !open('modal-artwork-select')) return;
  if (!state.editTarget && open('modal-artwork-select')) {
    document.getElementById('btn-skip-artwork').click();
    return;
  }
  state.editTarget = null;
  hideModal();
}

// Edit the movie and artwork of a card: a ripped movie, the disc being
// ripped on a drive, or (via its movie) an encode. The same dialogs as the
// rip's own questions, but the answers go to SetRipMovie / SetDriveMovie.
function openEditModal(target, description, query) {
  state.promptEvent = null;
  state.promptDrive = null;
  state.editTarget = { ...target, movieID: 0 };
  setCancelRipLabels('Close');
  document.getElementById('tmdb-select-disc').textContent = description;
  const cleaned = (query || '')
    .replace(/[_.]+/g, ' ')
    .replace(/\(\d{4}\)( \[tmdbid-\d+\])?$/, '')
    .trim();
  document.getElementById('tmdb-search-input').value = cleaned;
  renderTMDBCandidates([], 'Search TMDB for the movie.');
  showModal('modal-tmdb-select');
  searchTMDB(cleaned);
}

function editCard(kind, id) {
  if (!state.config.tmdbEnabled) {
    alert('Turn on TMDB in Settings to set movies and artwork.');
    return;
  }
  if (kind === 'drive') {
    const d = state.drives[id];
    if (!d || !['ripping', 'scanning', 'disc-type-select'].includes(d.state)) {
      return;
    }
    openEditModal(
      { kind: 'drive', id },
      `${id} · disc "${d.discName}" (ripping continues meanwhile)`,
      d.movieTitle || d.discName
    );
    return;
  }
  if (kind === 'archive') {
    const movie = state.archiveMovies.find(m => m.id === id);
    if (movie) {
      openEditModal(
        { kind: 'archive', id },
        `On the target drive: ${movie.id}`,
        movie.movie_title || movie.id
      );
    }
    return;
  }
  let rip = null;
  if (kind === 'rip') {
    rip = state.rips.find(r => r.id === id);
  } else if (kind === 'encode') {
    const item = state.queue.find(i => i.id === id);
    rip = item && state.rips.find(r => r.path === item.source_path);
  }
  if (!rip) {
    return;
  }
  openEditModal(
    { kind: 'rip', id: rip.id },
    `Ripped file: ${(rip.path || rip.encoded_path || rip.id)
      .split('/')
      .pop()}`,
    rip.movie_title || rip.disc_name
  );
}

async function cardAction(kind, id, action) {
  try {
    if (action === 'logs') {
      return await showCardLogs(kind, id);
    }
    if (action === 'folder') {
      return showLocation(kind, id);
    }
    if (kind === 'drive') {
      const d = state.drives[id];
      if (action === 'pause') await go()?.PauseRip(id);
      if (action === 'resume') await go()?.ResumeRip(id);
      if (action === 'stop') go()?.CancelRip(id);
      if (
        action === 'eject' &&
        (!busyDrive(d) || confirm(`${id} is busy. Stop it and eject the disc?`))
      ) {
        await go()?.EjectDrive(id);
      }
      const recovery = recoveryOf(id);
      if (action === 'recover') await go()?.StartRecovery(id);
      if (action === 'cancel-recovery') await go()?.CancelRecovery(recovery.id);
      if (action === 'retry-recovery') await go()?.RetryRecovery(recovery.id);
      if (
        action === 'delete-recovery' &&
        confirm(
          `Delete the recovery files of "${recovery.disc_name}"? ` +
            'This removes the disc image and the segment rips (the film ' +
            'in the library stays), so the disc must be read again to ' +
            'recover it.'
        )
      ) {
        await go()?.DeleteRecoveryFiles(recovery.id);
      }
      if (action === 'retry') {
        await go()?.RetryScan(id);
        Object.assign(d, {
          state: 'scanning',
          errorText: '',
          statusText: 'Retrying scan...'
        });
        renderDrives();
      }
    } else if (kind === 'encode') {
      if (action === 'pause') await go()?.PauseEncode();
      if (action === 'resume') await go()?.ResumeEncode();
      if (action === 'stop') await go()?.StopQueueItem(id);
      if (action === 'delete') await go()?.RemoveQueueItem(id);
      if (action === 'retry') await go()?.RetryQueueItem(id);
      if (action === 'hold') await go()?.SetQueueItemHeld(id, true);
      if (action === 'release') await go()?.SetQueueItemHeld(id, false);
    } else if (kind === 'rip') {
      const rip = state.rips.find(r => r.id === id);
      if (action === 'encode') await go()?.EncodeRip(id);
      if (action === 'send') await go()?.SendMovie(id);
      if (action === 'stop') await go()?.CancelMovieTask(id);
      if (
        action === 'clean' &&
        confirm(
          `Delete the raw rip of "${rip?.movie_title || id}"? ` +
            'The encode is checked first (length, and decoding at 5 spots ' +
            'from start to end); the raw stays if it does not check out.'
        )
      ) {
        await go()?.CleanRaw(id);
      }
      if (
        action === 'delete' &&
        confirm(
          `Delete "${
            rip?.movie_title || id
          }" from disk? This removes its folder: the raw rip, the encode, ` +
            'extras and artwork.'
        )
      ) {
        await go()?.DeleteMovie(id);
      }
    }
  } catch (e) {
    alert(e);
  }
}

// The page runs on the computer running mkvauto: always in the desktop
// window, and in a browser when the server says so (window.mkvautoLocal).
const onThisComputer = () => window.mkvautoLocal !== false;

// showLocation takes the user to a movie's files. On the computer running
// mkvauto it opens the folder in the file manager. Elsewhere that folder is
// out of reach, so it shows the paths and copies the folder's to the
// clipboard.
function showLocation(kind, id) {
  let rip;
  if (kind === 'rip') {
    rip = state.rips.find(r => r.id === id);
  } else {
    const item = state.queue.find(i => i.id === id);
    rip = state.rips.find(r => r.path === item?.source_path);
    if (!rip && item) {
      const done = queueStatus(item) === 'completed';
      rip = {
        path: item.source_path,
        encoded_path: done ? item.dest_path : '',
        movie_title: item.movie_title || item.title_name
      };
    }
  }
  if (!rip) return;
  const folder = rip.path.slice(0, rip.path.lastIndexOf('/'));
  const note = document.getElementById('location-note');
  if (onThisComputer() && rip.id) {
    go()
      ?.OpenMovieFolder(rip.id)
      .catch(e => {
        note.textContent = 'Could not open the folder: ' + e;
        fillLocation(rip, folder);
      });
    return;
  }
  // Copy now, while the click still counts as the user's: browsers only
  // allow the fallback copy inside a user action.
  copyText(folder);
  note.textContent =
    'This computer is not the one running mkvauto; ' +
    'the folder path is copied to the clipboard.';
  fillLocation(rip, folder);
}

// fillLocation shows the location dialog with a movie's paths.
function fillLocation(rip, folder) {
  document.getElementById('location-title').textContent =
    rip.movie_title || rip.id || 'File location';
  document.getElementById('location-folder').textContent = folder;
  document.getElementById('location-raw').textContent = rip.path;
  document.getElementById('location-encoded').textContent =
    rip.encoded_path || '';
  document.getElementById('location-encoded-block').hidden = !rip.encoded_path;
  const open = document.getElementById('btn-open-folder');
  // Opening a folder only helps on the computer whose file manager opens.
  open.hidden = !rip.id || !onThisComputer();
  open.onclick = async () => {
    try {
      await go()?.OpenMovieFolder(rip.id);
    } catch (e) {
      alert('Could not open the folder: ' + e);
    }
  };
  showModal('modal-location');
}

async function showCardLogs(kind, id) {
  if (kind === 'drive') {
    openLogs(`Logs · ${id}`, (await go()?.GetLogs(id)) || [], id);
  } else if (kind === 'encode') {
    const item = state.queue.find(i => i.id === id);
    const source = 'encode:' + id;
    openLogs(
      `Encode logs · ${item?.movie_title || item?.title_name || id}`,
      (await go()?.GetLogs(source)) || [],
      source
    );
  } else if (kind === 'rip') {
    openLogs(`Rip log · ${id}`, (await go()?.GetMovieLog(id)) || [], '', false);
  }
}

function renderPauseAll() {
  const btn = document.getElementById('btn-pause-all');
  btn.textContent = state.allPaused ? 'Resume all' : 'Pause all';
  btn.title = state.allPaused
    ? 'Resume every rip and encode'
    : 'Pause every rip and encode';
  btn.classList.toggle('paused', state.allPaused);
}

// The dialogs' red button cancels a rip, or only closes when editing an
// earlier rip.
function setCancelRipLabels(label) {
  document.querySelectorAll('.btn-cancel-rip').forEach(btn => {
    btn.textContent = label;
  });
}

async function pickMovie(movieID) {
  if (!state.editTarget) {
    state.promptEvent = null;
    go()?.SubmitMovieChoice(movieID);
    hideModal();
    return;
  }
  try {
    const options = await go()?.ArtworkOptions(movieID);
    state.editTarget.movieID = movieID;
    openArtworkSelectModal(
      null,
      options.title,
      options.posters || [],
      options.backdrops || [],
      true
    );
  } catch (e) {
    alert('Could not load artwork: ' + e);
  }
}

function renderTMDBCandidates(candidates, emptyText) {
  const list = document.getElementById('tmdb-candidates');
  list.innerHTML = '';
  if (candidates.length === 0) {
    list.innerHTML = `<div class="list-empty">${escapeHTML(emptyText)}</div>`;
    return;
  }
  candidates.forEach(c => {
    const item = document.createElement('div');
    item.className = 'tmdb-candidate';
    const poster = c.posterURL
      ? `<img src="${escapeHTML(c.posterURL)}" alt="" width="46" height="69">`
      : '<div class="no-poster"></div>';
    const year = c.year ? ` (${escapeHTML(c.year)})` : '';
    item.innerHTML = `
      ${poster}
      <div>
        <div class="tmdb-candidate-title">${escapeHTML(c.title)}${year}</div>
        <div class="tmdb-candidate-overview">${escapeHTML(c.overview)}</div>
      </div>
    `;
    item.addEventListener('pointerdown', e => {
      e.preventDefault();
      pickMovie(c.id);
    });
    list.appendChild(item);
  });
}

async function searchTMDB(query) {
  if (!query.trim()) {
    return;
  }
  try {
    const results = (await go()?.SearchTMDB(query)) || [];
    renderTMDBCandidates(results, `Nothing on TMDB for "${query}".`);
  } catch (e) {
    renderTMDBCandidates([], 'Search failed: ' + e);
  }
}

// Artwork modal: one cover and one banner, first TMDB option preselected.
// TMDB options are shown ARTWORK_PAGE at a time; the user can also upload
// their own image, which is sent base64-encoded with the answer.
const ARTWORK_PAGE = 3;
const MAX_UPLOAD_BYTES = 20 * 1024 * 1024;
const UPLOAD_TYPES = ['image/jpeg', 'image/png', 'image/webp'];

function openArtworkSelectModal(
  driveID,
  title,
  posters,
  backdrops,
  editing = false
) {
  state.promptEvent = editing ? null : 'artwork:select';
  state.promptDrive = driveID;
  if (!editing) {
    state.editTarget = null;
    setCancelRipLabels('Cancel rip');
  }
  state.artwork = {
    poster: newArtworkPick(posters),
    backdrop: newArtworkPick(backdrops)
  };
  document.getElementById('artwork-select-title').textContent = title;
  renderArtworkOptions('poster');
  renderArtworkOptions('backdrop');
  showModal('modal-artwork-select');
}

function newArtworkPick(options = []) {
  return {
    options,
    shown: ARTWORK_PAGE,
    path: options[0]?.path || '',
    upload: '', // base64 of the user's own image
    previewURL: '' // object URL to preview that image
  };
}

function renderArtworkOptions(kind) {
  const pick = state.artwork[kind];
  const grid = document.getElementById('artwork-' + kind);
  grid.innerHTML = '';

  const selectTile = tile => {
    grid
      .querySelectorAll('.artwork-option')
      .forEach(el => el.classList.remove('selected'));
    tile.classList.add('selected');
  };

  pick.options.slice(0, pick.shown).forEach(option => {
    const tile = artworkTile(
      option.url,
      !pick.upload && pick.path === option.path
    );
    // Toggle classes in place; re-rendering inside pointerdown misfires in
    // webkit2gtk.
    tile.addEventListener('pointerdown', e => {
      e.preventDefault();
      pick.path = option.path;
      pick.upload = '';
      selectTile(tile);
    });
    grid.appendChild(tile);
  });

  if (pick.upload) {
    const tile = artworkTile(pick.previewURL, true);
    tile.addEventListener('pointerdown', e => {
      e.preventDefault();
      selectTile(tile);
    });
    grid.appendChild(tile);
  }

  const upload = document.createElement('label');
  upload.className = 'artwork-option artwork-upload';
  upload.textContent = pick.upload ? 'Replace your image' : '+ Upload your own';
  const input = document.createElement('input');
  input.type = 'file';
  input.accept = UPLOAD_TYPES.join(',');
  input.hidden = true;
  input.addEventListener('change', () => loadUpload(kind, input.files[0]));
  upload.appendChild(input);
  grid.appendChild(upload);

  const more = document.getElementById(`artwork-${kind}-more`);
  const left = pick.options.length - pick.shown;
  more.classList.toggle('hidden', left <= 0);
  more.textContent = `Load more (${left} left)`;
}

function artworkTile(url, selected) {
  const tile = document.createElement('div');
  tile.className = `artwork-option${selected ? ' selected' : ''}`;
  const img = document.createElement('img');
  img.src = url;
  img.alt = '';
  tile.appendChild(img);
  return tile;
}

function loadUpload(kind, file) {
  if (!file) {
    return;
  }
  if (!UPLOAD_TYPES.includes(file.type)) {
    alert('Choose a JPEG, PNG or WebP image.');
    return;
  }
  if (file.size > MAX_UPLOAD_BYTES) {
    alert('That image is over 20 MB.');
    return;
  }
  const reader = new FileReader();
  reader.onload = () => {
    const pick = state.artwork[kind];
    if (pick.previewURL) {
      URL.revokeObjectURL(pick.previewURL);
    }
    // Data URL is "data:<type>;base64,<data>"; Go decodes the base64 part.
    pick.upload = reader.result.split(',')[1];
    pick.previewURL = URL.createObjectURL(file);
    renderArtworkOptions(kind);
  };
  reader.onerror = () => appendLog('Could not read ' + file.name, '', 'error');
  reader.readAsDataURL(file);
}

// MakeMKV key file banner. 4K UHD discs need their AACS 2.0 key from a
// KEYDB.cfg; without one their scan fails with "volume key is unknown".
// Upload limit before base64 (the headless call limit is 64 MB). A full
// keydb.cfg is larger, so the zip it is distributed in is accepted too.
const MAX_KEYDB_UPLOAD_BYTES = 45 * 1024 * 1024;

function showKeyDBBanner(message, sourceURL = '') {
  document.getElementById('keydb-message').textContent = message;
  if (sourceURL) {
    document.getElementById('keydb-source').href = sourceURL;
  }
  document.getElementById('keydb-banner').classList.remove('hidden');
}

// Opens a link in the system browser (desktop) or a new tab (web).
function openExternal(url) {
  if (rt()?.BrowserOpenURL) {
    rt().BrowserOpenURL(url);
  } else {
    window.open(url, '_blank', 'noopener');
  }
}

function hideKeyDBBanner() {
  document.getElementById('keydb-banner').classList.add('hidden');
}

function uploadKeyDB(file) {
  if (!file) {
    return;
  }
  if (file.size > MAX_KEYDB_UPLOAD_BYTES) {
    alert(
      'That file is over 45 MB. Upload the zip it came in ' +
        '(e.g. keydb_eng.zip) instead.'
    );
    return;
  }
  const reader = new FileReader();
  reader.onload = async () => {
    try {
      // Data URL is "data:<type>;base64,<data>"; Go decodes the base64 part.
      await go()?.SubmitKeyDB(reader.result.split(',')[1]);
      hideKeyDBBanner();
      appendLog(
        'Key file added. Eject and reinsert a disc that failed ' +
          'to decrypt to scan it again.'
      );
    } catch (e) {
      alert('Key file not added: ' + e);
    }
  };
  reader.onerror = () => appendLog('Could not read ' + file.name, '', 'error');
  reader.readAsDataURL(file);
}

// License modal
function openLicenseModal(mandatory) {
  document.getElementById('license-input').value = '';
  const cancelBtn = document.getElementById('btn-cancel-license');
  cancelBtn.style.display = mandatory ? 'none' : '';
  showModal('modal-license');
}

// Preset manager
async function openPresetManager() {
  document
    .querySelectorAll('.preset-inline-picker')
    .forEach(p => p.classList.add('hidden'));
  await refreshPresets();
  renderPresetManager();
  showModal('modal-presets');
}

async function refreshPresets() {
  try {
    const files = (await go()?.GetPresetFiles()) || [];
    state.presets.custom = files.map(f => ({ file: f, name: f }));
    const cfg = await go()?.GetConfig();
    if (cfg) state.config = cfg;
  } catch (e) {
    appendLog('Error loading presets: ' + e, '', 'error');
  }
}

function renderPresetManager() {
  const cfg = state.config;
  const files = state.presets.custom || [];

  // Presets directory
  document.getElementById('pm-presets-dir').value = cfg.hbPresetsDir || '';

  // Per disc type rows
  [
    { dtype: 1, preset: cfg.blurayPreset },
    { dtype: 0, preset: cfg.dvdPreset },
    { dtype: 2, preset: cfg.uhd4kPreset }
  ].forEach(({ dtype, preset }) => {
    const btn = document.querySelector(
      `.btn-select-preset[data-dtype="${dtype}"]`
    );
    btn.textContent = preset
      ? preset.replace(/\.json$/i, '') + ' ✓'
      : 'Select Preset';

    const picker = document.querySelector(
      `.preset-inline-picker[data-dtype="${dtype}"]`
    );
    picker.innerHTML = '';
    if (files.length === 0) {
      const empty = document.createElement('div');
      empty.className = 'picker-empty';
      empty.textContent =
        'No preset files found. Set a presets directory above and save.';
      picker.appendChild(empty);
    } else {
      const noneBtn = document.createElement('button');
      noneBtn.className = 'preset-file-btn' + (!preset ? ' active' : '');
      noneBtn.textContent = '— none —';
      noneBtn.addEventListener('pointerdown', e => {
        e.preventDefault();
        selectPreset(dtype, '');
      });
      picker.appendChild(noneBtn);
      files.forEach(p => {
        const fb = document.createElement('button');
        fb.className = 'preset-file-btn' + (p.file === preset ? ' active' : '');
        fb.textContent = p.name.replace(/\.json$/i, '');
        fb.addEventListener('pointerdown', e => {
          e.preventDefault();
          selectPreset(dtype, p.file);
        });
        picker.appendChild(fb);
      });
    }
  });
}

function selectPreset(dtype, filename) {
  go()?.AssignPreset(dtype, filename, '');
  if (dtype === 1) state.config.blurayPreset = filename;
  else if (dtype === 0) state.config.dvdPreset = filename;
  else if (dtype === 2) state.config.uhd4kPreset = filename;
  document
    .querySelectorAll('.preset-inline-picker')
    .forEach(p => p.classList.add('hidden'));
  renderPresetManager();
}

// ---- Event handlers from Go ----

// Listens for an event from the backend.
const onEvent = (name, fn) => rt()?.EventsOn?.(name, fn);

// What happens to the discs in the drives and their rips.
function setupDriveEvents() {
  onEvent('disc:detected', ({ driveID }) => {
    // A new disc starts clean: the last disc's failure no longer applies.
    const card = getDriveCard(driveID);
    card.errorText = '';
    if (card.state === 'error') card.state = 'waiting';
    renderDrives();
  });

  onEvent('status', ({ driveID, status }) => {
    const card = getDriveCard(driveID);
    card.statusText = status;
    renderDrives();
  });

  onEvent('scan:complete', ({ driveID, discName, discType }) => {
    const card = getDriveCard(driveID);
    card.state = 'ripping';
    card.discName = discName;
    card.discType = discType;
    card.statusText = '';
    // A new disc: forget the previous disc's movie and cover.
    card.movieTitle = '';
    card.artwork = '';
    renderDrives();
  });

  onEvent('title:select', ({ driveID, titles }) => {
    const card = getDriveCard(driveID);
    card.state = 'disc-type-select';
    renderDrives();
    openTitleSelectModal(driveID, titles);
  });

  onEvent(
    'rip:progress',
    ({ driveID, progress, currentTitle, totalTitles, titleName }) => {
      const card = getDriveCard(driveID);
      card.state = 'ripping';
      card.progress = progress;
      card.currentTitle = currentTitle;
      card.totalTitles = totalTitles;
      card.titleName = titleName || card.titleName;
      renderDrives();
    }
  );

  onEvent('rip:complete', ({ driveID }) => {
    const card = getDriveCard(driveID);
    card.state = 'complete';
    card.progress = 100;
    card.statusText = 'Rip complete!';
    renderDrives();
    // Reset after 5 seconds
    setTimeout(() => {
      if (state.drives[driveID]) {
        const c = state.drives[driveID];
        c.state = 'waiting';
        c.discName = '';
        c.discType = '';
        c.titleName = '';
        c.paused = false;
        c.artwork = '';
        c.movieTitle = '';
        c.statusText = '';
        c.progress = 0;
        renderDrives();
      }
    }, 5000);
  });

  onEvent('error', ({ driveID, error }) => {
    if (driveID) {
      const card = getDriveCard(driveID);
      card.state = 'error';
      card.errorText = error;
      renderDrives();
    } else {
      appendLog('Error: ' + error, '', 'error');
    }
  });

  onEvent('recovery:update', info => {
    const at = state.recoveries.findIndex(r => r.id === info.id);
    if (info.removed) {
      state.recoveries = state.recoveries.filter(r => r.id !== info.id);
    } else if (at < 0) {
      state.recoveries.push(info);
    } else {
      state.recoveries[at] = info;
    }
    renderDrives();
  });
}

// Encodes, queue, workers, updates and the target drive.
function setupWorkEvents() {
  onEvent('update:state', renderUpdate);

  onEvent('power:update', ({ action }) => {
    showWhenDone(action);
    stopPowerCountdown();
  });

  onEvent('power:pending', ({ action, seconds }) => {
    startPowerCountdown(action, seconds);
  });

  onEvent('workers:update', () => {
    refreshWorkers();
  });

  onEvent('encode:progress', ({ itemID, progress, stage }) => {
    const item = state.queue.find(i => i.id === itemID);
    if (item) {
      item.progress = progress;
      if (stage) {
        item.stage = stage;
      }
      if (!item.analyzing) {
        item.status = QUEUE_STATUSES.indexOf('encoding');
      }
      renderQueue();
    } else {
      refreshQueue();
    }
  });

  onEvent('encode:complete', () => {
    refreshQueue();
    refreshStorage();
  });

  onEvent('vision:update', refreshVisionModel);
  onEvent('queue:update', () => {
    refreshQueue();
  });

  onEvent('drive:movie', ({ driveID, title }) => {
    getDriveCard(driveID).movieTitle = title;
    renderDrives();
  });

  onEvent('drive:artwork', ({ driveID, artwork }) => {
    getDriveCard(driveID).artwork = artwork;
    renderDrives();
  });

  onEvent('archive:update', showArchiveStatus);
  onEvent('archive:changed', () => {
    if (view.page === 'archive') refreshArchiveMovies();
  });
  onEvent('rips:update', () => {
    refreshRips();
  });

  onEvent('log', entry => {
    addLog(entry);
  });

  onEvent('drive:paused', ({ driveID, paused }) => {
    getDriveCard(driveID).paused = paused;
    renderDrives();
  });

  onEvent('encode:paused', ({ paused }) => {
    state.encodePaused = paused;
    refreshWorkers(); // the local worker card shows this pause too
  });

  onEvent('all:paused', ({ paused }) => {
    state.allPaused = paused;
    renderPauseAll();
  });
}

// Questions from the backend, and fatal errors.
function setupPromptEvents() {
  onEvent('send:exists', ({ movie, existing, seconds }) => {
    openSendExistsModal(movie, existing);
    startCountdown('send:exists', seconds);
  });

  onEvent('rip:exists', ({ driveID, discName, files, seconds }) => {
    openRipExistsModal(driveID, discName, files || []);
    startCountdown('rip:exists', seconds);
  });

  // The drive was unplugged: its card goes.
  onEvent('drive:removed', ({ driveID }) => {
    delete state.drives[driveID];
    renderDrives();
  });

  // The backend stopped everything for this drive (e.g. rip cancelled).
  onEvent('drive:reset', ({ driveID, status }) => {
    resetDriveCard(driveID, status);
    // A question about this drive is moot now.
    if (state.promptDrive === driveID && state.promptEvent) {
      state.promptEvent = null;
      hideModal();
    }
  });

  onEvent('rip:skipped', ({ driveID, status }) => {
    const card = getDriveCard(driveID);
    card.state = 'complete';
    card.statusText = status;
    renderDrives();
  });

  onEvent('tmdb:select', e => {
    openTMDBSelectModal(e.driveID, e.discName, e.candidates || [], e.query);
    startCountdown('tmdb:select', e.seconds);
  });

  onEvent('artwork:select', e => {
    openArtworkSelectModal(e.driveID, e.title, e.posters, e.backdrops);
    startCountdown('artwork:select', e.seconds);
  });

  // Someone (here or in another window) started using the dialog.
  onEvent('prompt:held', ({ event, seconds }) => {
    if (countdown.event === event) holdCountdown(seconds);
  });

  // The backend stopped waiting (timeout or cancelled rip).
  onEvent('prompt:expired', ({ event }) => {
    if (countdown.event === event) stopCountdown();
    if (state.promptEvent === event) {
      state.promptEvent = null;
      hideModal();
    }
  });

  onEvent('keydb:needed', ({ driveID, sourceURL }) => {
    showKeyDBBanner(
      `MakeMKV has no decryption key for the disc in ${
        driveID
      }. After adding the key file, eject and reinsert the disc.`,
      sourceURL
    );
  });

  onEvent('license:needed', () => {
    openLicenseModal(true);
  });

  onEvent('license:activated', () => {
    hideModal();
    appendLog('MakeMKV license activated.');
  });

  onEvent('fatal-error', ({ error }) => {
    appendLog('FATAL: ' + error, '', 'error');
    alert('Fatal error: ' + error);
  });
}

function setupEvents() {
  setupDriveEvents();
  setupWorkEvents();
  setupPromptEvents();
}

let queueRequest = 0;
async function refreshQueue() {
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

let ripsRequest = 0;
async function refreshRips() {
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

// ---- Subtitle language: one choice for every disc type ----

// SUBTITLE_LANGUAGES are the choices, as ISO 639-2 codes (what HandBrake
// and the disc's track tags use).
const SUBTITLE_LANGUAGES = [
  ['eng', 'English'],
  ['spa', 'Spanish'],
  ['fra', 'French'],
  ['deu', 'German'],
  ['ita', 'Italian'],
  ['por', 'Portuguese'],
  ['nld', 'Dutch'],
  ['swe', 'Swedish'],
  ['nor', 'Norwegian'],
  ['dan', 'Danish'],
  ['fin', 'Finnish'],
  ['pol', 'Polish'],
  ['ces', 'Czech'],
  ['hun', 'Hungarian'],
  ['ell', 'Greek'],
  ['tur', 'Turkish'],
  ['rus', 'Russian'],
  ['ukr', 'Ukrainian'],
  ['heb', 'Hebrew'],
  ['ara', 'Arabic'],
  ['hin', 'Hindi'],
  ['tha', 'Thai'],
  ['vie', 'Vietnamese'],
  ['ind', 'Indonesian'],
  ['jpn', 'Japanese'],
  ['kor', 'Korean'],
  ['zho', 'Chinese']
];

// showSubtitleLanguage selects the configured languages ('' = all). A list
// the menu does not offer (set in the config file) stays as its own choice.
function showSubtitleLanguage(value) {
  const select = document.getElementById('setting-subtitle-lang');
  const codes = value
    .split(',')
    .map(x => x.trim())
    .filter(Boolean)
    .join(', ');
  const options = [['', 'All languages'], ...SUBTITLE_LANGUAGES];
  if (codes && !SUBTITLE_LANGUAGES.some(([code]) => code === codes)) {
    options.push([codes, codes]);
  }
  select.replaceChildren(
    ...options.map(([code, name]) => new Option(name, code))
  );
  select.value = codes;
}

// subtitleLanguages is the chosen languages, as a list for the config.
function subtitleLanguages() {
  return document
    .getElementById('setting-subtitle-lang')
    .value.split(',')
    .map(x => x.trim())
    .filter(Boolean);
}

// ---- Wiring UI controls ----

// Reload and Escape keys.
function setupPageKeys() {
  // F5 / Ctrl+R reload the page in the desktop window too, which picks up
  // page changes when the files come from MKVAUTO_WEB_DIR.
  window.addEventListener('keydown', e => {
    if (e.key === 'F5' || ((e.ctrlKey || e.metaKey) && e.key === 'r')) {
      e.preventDefault();
      location.reload();
    }
    if (e.key === 'Escape') {
      closeMovieSelection();
    }
  });

  // Title list uses pointerdown on each item directly — no delegation needed
}

// The header, the card icons and the log dialog.
function setupHeaderControls() {
  // Header buttons
  setupPromptHold();
  document
    .getElementById('btn-scan')
    .addEventListener('click', () => go()?.ScanForMissing());
  document
    .getElementById('btn-settings')
    .addEventListener('click', openSettingsModal);
  document
    .getElementById('btn-presets')
    .addEventListener('click', openPresetManager);
  document
    .getElementById('btn-license')
    .addEventListener('click', () => openLicenseModal(false));

  // Card icons and card clicks, delegated so they work on re-rendered
  // cards: an icon runs its action, anywhere else edits the movie.
  document.getElementById('app').addEventListener('click', e => {
    const card = e.target.closest('.drive-card[data-kind], tr[data-kind]');
    if (!card) {
      return;
    }
    const icon = e.target.closest('.card-icon');
    if (icon) {
      cardAction(card.dataset.kind, card.dataset.id, icon.dataset.action);
    } else {
      editCard(card.dataset.kind, card.dataset.id);
    }
  });

  document.getElementById('btn-pause-all').addEventListener('click', () => {
    if (state.allPaused) {
      go()?.ResumeAll();
    } else {
      go()?.PauseAll();
    }
  });

  document
    .getElementById('btn-setup-recheck')
    .addEventListener('click', checkSetup);
  setupCopyButtons();
  document
    .getElementById('btn-close-location')
    .addEventListener('click', hideModal);

  setupQueueDrag();
}

// Board sort, view and legend.
function setupBoardView() {
  // Board view: sort, card / list / details, card size.
  document.getElementById('board-legend').addEventListener('click', e => {
    const chip = e.target.closest('[data-stage]');
    if (!chip) return;
    const stage = chip.dataset.stage;
    view.hidden = view.hidden.includes(stage)
      ? view.hidden.filter(s => s !== stage)
      : [...view.hidden, stage];
    saveView();
    renderBoard();
  });
  document.getElementById('board-sort').addEventListener('change', e => {
    view.sort = e.target.value;
    saveView();
    renderBoard();
  });
  document.getElementById('board-view').addEventListener('change', e => {
    const [mode, size] = e.target.value.split(':');
    if (size) view.size = size;
    // On the target drive page only the size changes.
    if (view.page !== 'archive') view.mode = mode;
    saveView();
    renderBoard();
  });
}

// Page tabs, worker and update buttons, When all done.
function setupPageControls() {
  document.querySelectorAll('#page-tabs [role="tab"]').forEach(tab =>
    tab.addEventListener('click', () => {
      view.page = tab.dataset.page;
      saveView();
      if (view.page === 'archive') refreshArchiveMovies();
      renderBoard();
    })
  );
  document
    .getElementById('btn-add-worker')
    .addEventListener('click', openWorkerDialog);
  document
    .getElementById('btn-new-worker-code')
    .addEventListener('click', openWorkerDialog);
  document
    .getElementById('btn-close-worker')
    .addEventListener('click', hideModal);

  document
    .getElementById('btn-close-logs')
    .addEventListener('click', hideModal);
  document.getElementById('log-level').addEventListener('change', renderLogs);
  setupWorkerSettings();
  setupTargetSettings();
  document
    .getElementById('when-done')
    .addEventListener('change', e => setWhenDone(e.target.value));
  document.getElementById('btn-update').addEventListener('click', updateAction);
  document
    .getElementById('btn-power-cancel')
    .addEventListener('click', () => setWhenDone(''));

  document.getElementById('btn-skip-artwork').addEventListener('click', () => {
    // Skipping keeps the preselected (top-rated) artwork.
    document.getElementById('btn-confirm-artwork').click();
  });
}

// Title, movie and artwork questions and the edit dialog.
function setupMovieDialogs() {
  // Title selection modal
  document.getElementById('btn-select-all').addEventListener('click', () => {
    state.pendingTitles.forEach(t => (t.selected = true));
    renderTitleList();
  });
  document.getElementById('btn-select-none').addEventListener('click', () => {
    state.pendingTitles.forEach(t => (t.selected = false));
    renderTitleList();
  });
  document
    .getElementById('btn-confirm-titles')
    .addEventListener('click', () => {
      const ids = state.pendingTitles.filter(t => t.selected).map(t => t.id);
      go()?.SubmitTitleSelection(ids);
      hideModal();
    });

  document.getElementById('tmdb-search').addEventListener('submit', e => {
    e.preventDefault();
    searchTMDB(document.getElementById('tmdb-search-input').value);
  });
  // The dialogs cover the drive card's Cancel button, so they carry their
  // own. Cancelling the rip also ends the question on the backend.
  document.querySelectorAll('.btn-cancel-rip').forEach(btn => {
    btn.addEventListener('click', () => {
      if (state.promptDrive) {
        go()?.CancelRip(state.promptDrive);
      }
      state.promptEvent = null;
      hideModal();
    });
  });
  byID('btn-send-keep').addEventListener('click', () => answerSendExists(false));
  byID('btn-send-overwrite').addEventListener('click', () =>
    answerSendExists(true)
  );
  document
    .getElementById('btn-keep-rips')
    .addEventListener('click', () => answerRipExists(false));
  document
    .getElementById('btn-overwrite-rips')
    .addEventListener('click', () => answerRipExists(true));
  document.getElementById('btn-tmdb-none').addEventListener('click', () => {
    if (!state.editTarget) {
      state.promptEvent = null;
      go()?.SubmitMovieChoice(0);
    }
    hideModal();
  });
  document
    .getElementById('btn-confirm-artwork')
    .addEventListener('click', async () => {
      const { poster, backdrop } = state.artwork;
      const uploads = [poster.upload || null, backdrop.upload || null];
      const target = state.editTarget;
      if (!target) {
        state.promptEvent = null;
        go()?.SubmitArtworkChoice(poster.path, backdrop.path, ...uploads);
        hideModal();
        return;
      }
      try {
        const save = {
          drive: go()?.SetDriveMovie,
          rip: go()?.SetRipMovie,
          archive: go()?.SetArchiveMovie
        }[target.kind];
        await save(
          target.id,
          target.movieID,
          poster.path,
          backdrop.path,
          ...uploads
        );
        state.editTarget = null;
        artworkRev++;
        hideModal();
        refreshRips();
        refreshQueue();
        if (target.kind === 'archive') refreshArchiveMovies();
      } catch (e) {
        alert('Could not save the movie and artwork: ' + e);
      }
    });
  for (const kind of ['poster', 'backdrop']) {
    document
      .getElementById(`artwork-${kind}-more`)
      .addEventListener('click', () => {
        state.artwork[kind].shown += ARTWORK_PAGE;
        renderArtworkOptions(kind);
      });
  }
}

// The key database upload and the license key.
function setupLicenseDialogs() {
  const keyDBInput = document.getElementById('keydb-input');
  keyDBInput.addEventListener('change', () => {
    uploadKeyDB(keyDBInput.files[0]);
    keyDBInput.value = '';
  });
  document.getElementById('keydb-source').addEventListener('click', e => {
    e.preventDefault();
    openExternal(e.currentTarget.href);
  });
  const keyDBDrop = document.getElementById('keydb-drop');
  keyDBDrop.addEventListener('dragover', e => {
    e.preventDefault();
    keyDBDrop.classList.add('dragging');
  });
  keyDBDrop.addEventListener('dragleave', () => {
    keyDBDrop.classList.remove('dragging');
  });
  keyDBDrop.addEventListener('drop', e => {
    e.preventDefault();
    keyDBDrop.classList.remove('dragging');
    uploadKeyDB(e.dataTransfer.files[0]);
  });
  // A file dropped next to the drop area must not replace the page.
  window.addEventListener('dragover', e => e.preventDefault());
  window.addEventListener('drop', e => e.preventDefault());

  // License modal
  document
    .getElementById('btn-submit-license')
    .addEventListener('click', async () => {
      const key = document.getElementById('license-input').value.trim();
      if (!key) return;
      try {
        await go()?.SubmitLicense(key);
        hideModal();
        appendLog('License key submitted.');
      } catch (e) {
        appendLog('License error: ' + e, '', 'error');
        alert('License key not saved: ' + e);
      }
    });
  document
    .getElementById('btn-cancel-license')
    .addEventListener('click', hideModal);
}

// The settings dialog.
function setupSettingsDialog() {
  // Settings modal
  document
    .getElementById('btn-save-settings')
    .addEventListener('click', async () => {
      const csv = s =>
        s
          .split(',')
          .map(x => x.trim())
          .filter(Boolean);
      const s = {
        rawDir: document.getElementById('setting-raw-dir').value.trim(),
        encodedDir: document.getElementById('setting-encoded-dir').value.trim(),
        recoveryDir: document
          .getElementById('setting-recovery-dir')
          .value.trim(),
        recoveryRetryMinutes:
          parseInt(document.getElementById('setting-recovery-retry').value) ||
          0,
        recoveryAuto: document.getElementById('setting-recovery-auto').checked,
        hbBinary: document.getElementById('setting-hb-binary').value.trim(),
        hbThreads:
          parseInt(document.getElementById('setting-hb-threads').value) || 0,
        blurayAudio: csv(document.getElementById('setting-bluray-audio').value),
        bluraySubtitle: subtitleLanguages(),
        dvdAudio: csv(document.getElementById('setting-dvd-audio').value),
        dvdSubtitle: subtitleLanguages(),
        uhd4kAudio: csv(document.getElementById('setting-uhd4k-audio').value),
        uhd4kSubtitle: subtitleLanguages(),
        mkvBinary: document.getElementById('setting-mkv-binary').value.trim(),
        movieMinMins:
          parseInt(document.getElementById('setting-movie-min').value) || 60,
        episodeMinMins:
          parseInt(document.getElementById('setting-episode-min').value) || 18,
        sizeTolerance:
          parseFloat(document.getElementById('setting-size-tolerance').value) ||
          0.1,
        discordWebhook: document.getElementById('setting-discord').value.trim(),
        ntfyURL: document.getElementById('setting-ntfy-url').value.trim(),
        tmdbEnabled: document.getElementById('setting-tmdb-enabled').checked,
        tmdbAPIKey: document.getElementById('setting-tmdb-key').value.trim(),
        ...visionForm(),
        tuningSpots:
          parseInt(document.getElementById('setting-tuning-spots').value) || 8,
        tuningPasses:
          parseInt(document.getElementById('setting-tuning-passes').value) ||
          3,
        tuningTolerance:
          (parseFloat(
            document.getElementById('setting-tuning-tolerance').value
          ) || 10) / 100
      };
      try {
        await go()?.UpdateAllSettings(s);
        await go()?.SetDeleteRaw(
          document.getElementById('setting-delete-raw').checked
        );
        refreshArchiveStatus();
        // Sync local state
        state.config = {
          ...state.config,
          rawDir: s.rawDir,
          encodedDir: s.encodedDir,
          recoveryDir: s.recoveryDir,
          recoveryRetryMinutes: s.recoveryRetryMinutes,
          hbBinary: s.hbBinary,
          hbThreads: s.hbThreads,
          blurayAudio: s.blurayAudio.join(', '),
          bluraySubtitle: s.bluraySubtitle.join(', '),
          dvdAudio: s.dvdAudio.join(', '),
          dvdSubtitle: s.dvdSubtitle.join(', '),
          uhd4kAudio: s.uhd4kAudio.join(', '),
          uhd4kSubtitle: s.uhd4kSubtitle.join(', '),
          mkvBinary: s.mkvBinary,
          movieMinMins: s.movieMinMins,
          episodeMinMins: s.episodeMinMins,
          sizeTolerance: s.sizeTolerance,
          discordWebhook: s.discordWebhook,
          ntfyURL: s.ntfyURL,
          tmdbEnabled: s.tmdbEnabled,
          tmdbAPIKey: s.tmdbAPIKey,
          subtitleOCR: s.subtitleOCR,
          vision: s.vision,
          visionURL: s.visionURL,
          visionModel: s.visionModel,
          visionAPIKey: s.visionAPIKey,
          tuningSpots: s.tuningSpots,
          tuningPasses: s.tuningPasses,
          tuningTolerance: s.tuningTolerance
        };
        hideModal();
        appendLog('Settings saved.');
      } catch (e) {
        appendLog('Error saving settings: ' + e, '', 'error');
      }
    });
  document
    .getElementById('btn-cancel-settings')
    .addEventListener('click', hideModal);
  setupVisionControls();
  setupSettingsTabs();
}

// The preset manager.
function setupPresetManager() {
  // Preset manager
  document
    .getElementById('btn-close-presets')
    .addEventListener('click', hideModal);

  // Select Preset buttons — toggle inline picker
  document.querySelectorAll('.btn-select-preset').forEach(btn => {
    btn.addEventListener('pointerdown', e => {
      e.preventDefault();
      const dtype = btn.dataset.dtype;
      const picker = document.querySelector(
        `.preset-inline-picker[data-dtype="${dtype}"]`
      );
      const isOpen = !picker.classList.contains('hidden');
      document
        .querySelectorAll('.preset-inline-picker')
        .forEach(p => p.classList.add('hidden'));
      if (!isOpen) picker.classList.remove('hidden');
    });
  });

  document
    .getElementById('btn-auto-encode-all')
    .addEventListener('click', () =>
      setAutoEncodeAll(!state.workers.some(w => w.auto_encode))
    );

  // Save presets dir
  document
    .getElementById('btn-save-presets-dir')
    .addEventListener('click', async () => {
      const dir = document.getElementById('pm-presets-dir').value.trim();
      try {
        await go()?.UpdatePresetsDir(dir);
        state.config.hbPresetsDir = dir;
        await refreshPresets();
        renderPresetManager();
        appendLog('Presets directory saved.');
      } catch (e) {
        appendLog('Error saving presets dir: ' + e, '', 'error');
      }
    });
}

function setupControls() {
  setupPageKeys();
  setupHeaderControls();
  setupBoardView();
  setupPageControls();
  setupMovieDialogs();
  setupLicenseDialogs();
  setupSettingsDialog();
  setupPresetManager();
}

function openSettingsModal() {
  const c = state.config;
  document.getElementById('setting-raw-dir').value = c.rawDir || '';
  document.getElementById('setting-encoded-dir').value = c.encodedDir || '';
  document.getElementById('setting-recovery-dir').value = c.recoveryDir || '';
  document.getElementById('setting-recovery-retry').value =
    c.recoveryRetryMinutes ?? 0;
  document.getElementById('setting-recovery-auto').checked = !!c.recoveryAuto;
  document.getElementById('setting-delete-raw').checked =
    !!state.archiveStatus.delete_raw;
  document.getElementById('setting-hb-binary').value = c.hbBinary || '';
  document.getElementById('setting-hb-threads').value = c.hbThreads ?? 0;
  if (c.maxCores) {
    document.getElementById('setting-hb-threads').max = c.maxCores;
    document.getElementById('setting-hb-threads-label').textContent =
      `CPU cores for encoding (0 = all ${c.maxCores})`;
  }
  document.getElementById('setting-bluray-audio').value = c.blurayAudio || '';
  showSubtitleLanguage(c.bluraySubtitle || '');
  document.getElementById('setting-dvd-audio').value = c.dvdAudio || '';
  document.getElementById('setting-uhd4k-audio').value = c.uhd4kAudio || '';
  document.getElementById('setting-mkv-binary').value = c.mkvBinary || '';
  document.getElementById('setting-movie-min').value = c.movieMinMins ?? 60;
  document.getElementById('setting-episode-min').value = c.episodeMinMins ?? 18;
  document.getElementById('setting-size-tolerance').value =
    c.sizeTolerance ?? 0.1;
  document.getElementById('setting-discord').value = c.discordWebhook || '';
  document.getElementById('setting-ntfy-url').value = c.ntfyURL || '';
  document.getElementById('setting-tmdb-enabled').checked =
    c.tmdbEnabled || false;
  document.getElementById('setting-tmdb-key').value = c.tmdbAPIKey || '';
  document.getElementById('setting-subtitle-ocr').checked =
    c.subtitleOCR ?? true;
  document.getElementById('setting-tuning-spots').value = c.tuningSpots || 8;
  document.getElementById('setting-tuning-passes').value =
    c.tuningPasses || 3;
  document.getElementById('setting-tuning-tolerance').value = Math.round(
    (c.tuningTolerance || 0.1) * 100
  );
  document.getElementById('setting-vision').value = c.vision || 'off';
  document.getElementById('setting-vision-url').value = c.visionURL || '';
  document.getElementById('setting-vision-model').value = c.visionModel || '';
  document.getElementById('setting-vision-key').value = c.visionAPIKey || '';
  document.getElementById('vision-test-result').textContent = '';
  showVisionFields();
  refreshVisionModel();
  selectSettingsTab(state.settingsTab || 'library');
  showModal('modal-settings');
}

// ---- Settings tabs ----

// selectSettingsTab shows the sections of one settings tab.
function selectSettingsTab(name) {
  state.settingsTab = name;
  document.querySelectorAll('.settings-tabs [role="tab"]').forEach(tab => {
    const selected = tab.dataset.tab === name;
    tab.setAttribute('aria-selected', String(selected));
    tab.tabIndex = selected ? 0 : -1;
  });
  document.querySelectorAll('.settings-section[data-tab]').forEach(panel => {
    panel.hidden = panel.dataset.tab !== name;
  });
  document.querySelector('#modal-settings .settings-body').scrollTop = 0;
}

// setupSettingsTabs switches tabs on click, and with the arrow keys as
// tab lists do.
function setupSettingsTabs() {
  const tabs = [...document.querySelectorAll('.settings-tabs [role="tab"]')];
  tabs.forEach((tab, index) => {
    tab.addEventListener('click', () => selectSettingsTab(tab.dataset.tab));
    tab.addEventListener('keydown', event => {
      const step = { ArrowRight: 1, ArrowLeft: -1 }[event.key];
      if (!step) return;
      event.preventDefault();
      const next = tabs[(index + step + tabs.length) % tabs.length];
      selectSettingsTab(next.dataset.tab);
      next.focus();
    });
  });
}

// ---- Vision model (Settings > Subtitles) ----

// visionForm reads the subtitle settings from the form.
function visionForm() {
  return {
    subtitleOCR: document.getElementById('setting-subtitle-ocr').checked,
    vision: document.getElementById('setting-vision').value,
    visionURL: document.getElementById('setting-vision-url').value.trim(),
    visionModel: document.getElementById('setting-vision-model').value.trim(),
    visionAPIKey: document.getElementById('setting-vision-key').value.trim()
  };
}

// showVisionFields shows the fields of the chosen vision model.
function showVisionFields() {
  const mode = document.getElementById('setting-vision').value;
  document
    .getElementById('vision-local')
    .classList.toggle('hidden', mode !== 'local');
  document
    .getElementById('vision-server')
    .classList.toggle('hidden', mode !== 'server');
  document
    .getElementById('vision-test-row')
    .classList.toggle('hidden', mode === 'off');
}

// gigabytes formats a size in bytes for the download text.
function gigabytes(bytes) {
  return (bytes / 1e9).toFixed(1) + ' GB';
}

// refreshVisionModel shows whether the local model is downloaded, and
// how far a download is.
async function refreshVisionModel() {
  let model;
  try {
    model = await go()?.GetVisionModel();
  } catch (e) {
    document.getElementById('vision-local-status').textContent = String(e);
    return;
  }
  if (!model) return;
  const status = document.getElementById('vision-local-status');
  const bar = document.getElementById('vision-progress');
  if (model.downloading) {
    status.textContent =
      `Downloading GLM-OCR and llama.cpp: ${gigabytes(model.done)} of ` +
      `${gigabytes(model.size)}`;
  } else if (model.installed) {
    status.textContent = `Downloaded (${gigabytes(model.size)}) in ${model.folder}`;
  } else {
    status.textContent =
      `GLM-OCR (MIT licence) runs on llama.cpp: ${gigabytes(model.size)} ` +
      'to download. It uses the graphics card when it can.';
  }
  if (model.error)
    status.textContent += ` Last download failed: ${model.error}`;
  bar.classList.toggle('hidden', !model.downloading);
  bar.value = model.size ? model.done / model.size : 0;
  document
    .getElementById('btn-vision-download')
    .classList.toggle('hidden', model.downloading || model.installed);
  document
    .getElementById('btn-vision-cancel')
    .classList.toggle('hidden', !model.downloading);
  document
    .getElementById('btn-vision-remove')
    .classList.toggle('hidden', model.downloading || !model.installed);
}

// setupVisionControls wires the vision model's buttons.
function setupVisionControls() {
  const run = action => async () => {
    try {
      await action();
    } catch (e) {
      appendLog('Vision model: ' + e);
    }
    refreshVisionModel();
  };
  document
    .getElementById('setting-vision')
    .addEventListener('change', showVisionFields);
  document.getElementById('btn-vision-download').addEventListener(
    'click',
    run(() => go()?.DownloadVisionModel())
  );
  document.getElementById('btn-vision-cancel').addEventListener(
    'click',
    run(() => go()?.CancelVisionDownload())
  );
  document.getElementById('btn-vision-remove').addEventListener(
    'click',
    run(() => go()?.RemoveVisionModel())
  );
  document
    .getElementById('btn-vision-test')
    .addEventListener('click', async () => {
      const result = document.getElementById('vision-test-result');
      const form = visionForm();
      result.textContent = 'Reading a sample line...';
      try {
        const test = await go()?.TestVision(
          form.vision,
          form.visionURL,
          form.visionModel,
          form.visionAPIKey
        );
        result.textContent =
          test.read.trim() === test.want
            ? `Works: it read "${test.read.trim()}".`
            : `It read "${test.read.trim()}" (the line says "${test.want}").`;
      } catch (e) {
        result.textContent = 'Failed: ' + e;
      }
    });
}

// ---- Init ----

async function init() {
  setupControls();

  // Wait for Wails runtime to be ready
  const waitForRuntime = () =>
    new Promise(resolve => {
      if (window.runtime && window.go?.ui?.API) {
        resolve();
      } else {
        window.addEventListener(
          'load',
          () => {
            let attempts = 0;
            const check = setInterval(() => {
              attempts++;
              if (window.runtime && window.go?.ui?.API) {
                clearInterval(check);
                resolve();
              } else if (attempts > 50) {
                clearInterval(check);
                resolve(); // give up waiting, try anyway
              }
            }, 100);
          },
          { once: true }
        );
      }
    });

  await waitForRuntime();
  setupEvents();

  // Load initial state
  try {
    state.config = (await go()?.GetConfig()) || {};
    state.queue = (await go()?.GetQueueItems()) || [];
    state.rips = (await go()?.GetRippedMovies()) || [];
    renderQueue();
    refreshRecoveries();
    refreshWorkers();
    setInterval(refreshWorkers, 5000); // remote workers' stats
    refreshStorage();
    setInterval(refreshStorage, 30000);
    refreshStats();
    setInterval(refreshStats, 2000);
    await refreshArchiveStatus();
    setInterval(refreshArchiveStatus, 30000);
    if (view.page === 'archive') refreshArchiveMovies();
    showWhenDone(await go()?.GetWhenDone());
    // Updates are optional: a failed check must not stop the page loading.
    go()
      ?.GetUpdate()
      .then(renderUpdate)
      .catch(e => console.error('update:', e));
    checkSetup();
    if (!(await go()?.HasKeyDB())) {
      showKeyDBBanner(
        'No MakeMKV key file (KEYDB.cfg). 4K UHD discs ' +
          'cannot be decrypted without one: add it before inserting a 4K disc.'
      );
    }
  } catch (e) {
    // Not ready yet — events will update state
  }
  // Show every connected drive, not only ones that have seen a disc.
  try {
    for (const drive of (await go()?.GetDrives()) || []) {
      getDriveCard(drive);
    }
  } catch (e) {
    console.error('drive list:', e);
  }

  renderDrives();
  appendLog('mkvauto started.');
}

// Start when DOM is ready
if (document.readyState === 'loading') {
  document.addEventListener('DOMContentLoaded', init);
} else {
  init();
}
