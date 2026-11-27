// mkvauto Wails frontend
// Bound Go methods: window.go.ui.WailsApp.*
// Events from Go: via window.runtime.EventsOn

const go = () => window.go?.ui?.WailsApp
const rt = () => window.runtime

// ---- State ----

const state = {
  drives: {},           // driveID -> DriveCard state
  queue: [],            // array of QueueItem
  logs: [],             // { time, line, source }
  // Log popup: the source it shows ('' = everything), or null when closed.
  logView: null,
  workers: [],          // array of WorkerInfo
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
  // TMDB prompts
  promptEvent: null,
  promptDrive: null,
  // What the movie dialogs are editing instead of answering a rip's
  // question: { kind: 'drive' | 'rip', id, movieID }, or null.
  editTarget: null,
  artwork: {},
}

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
      totalTitles: 0,
    }
  }
  return state.drives[driveID]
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
  })
  renderDrives()
}

// Auto encode is per disc type; the Presets dialog's "Auto encode every
// disc" switch shows and sets all three at once.
function renderAutoEncode() {
  const c = state.config
  const flags = [c.autoBluray, c.autoDVD, c.autoUHD4K].map(Boolean)
  const box = document.getElementById('pm-auto-encode-all')
  box.checked = flags.every(f => f)
  box.indeterminate = !box.checked && flags.some(f => f)
}

async function setAutoEncode(bluray, dvd, uhd4k) {
  try {
    await go()?.UpdateAutoTranscode(bluray, dvd, uhd4k)
    Object.assign(state.config,
      { autoBluray: bluray, autoDVD: dvd, autoUHD4K: uhd4k })
    renderAutoEncode()
    document.querySelectorAll('.auto-transcode').forEach(cb => {
      const flag = { 1: bluray, 0: dvd, 2: uhd4k }[cb.dataset.dtype]
      cb.checked = flag && !cb.disabled
    })
  } catch (e) {
    alert('Could not change auto encode: ' + e)
  }
}

// ---- Render functions ----

// Card icons (16px, stroke = text colour). Each icon button is named by its
// title, which the browser shows after a short hover.
const ICONS = {
  pause: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="6" y="4" width="4" height="16"/><rect x="14" y="4" width="4" height="16"/></svg>',
  resume: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polygon points="6 4 20 12 6 20 6 4"/></svg>',
  stop: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="5" y="5" width="14" height="14"/></svg>',
  delete: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polyline points="3 6 5 6 21 6"/><path d="M19 6l-1 14H6L5 6"/><path d="M10 11v6M14 11v6"/><path d="M9 6V4h6v2"/></svg>',
  logs: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/><line x1="8" y1="13" x2="16" y2="13"/><line x1="8" y1="17" x2="16" y2="17"/></svg>',
  encode: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="2" y="4" width="20" height="16" rx="2"/><polyline points="10 9 15 12 10 15 10 9"/></svg>',
  eject: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polygon points="12 5 20 14 4 14 12 5"/><line x1="4" y1="19" x2="20" y2="19"/></svg>',
  retry: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polyline points="1 4 1 10 7 10"/><path d="M3.5 15a9 9 0 1 0 2.1-9.4L1 10"/></svg>'
}

// One card layout for drives, encodes and rips. With artwork, the cover
// sits on the left and the banner fills the background.
function mediaCard({
  state = 'waiting', label = '', badge = '', badgeClass = 'badge-waiting',
  title = '', lines = [], error = '', progress = null, progressText = '',
  artwork = '', tooltip = '', actions = [], kind = '', id = ''
} = {}) {
  const card = document.createElement('div')
  card.className = `drive-card state-${state}${artwork ? ' has-art' : ''}`
  // Clicking the card (not an icon) edits its movie; see setupControls.
  if (kind) {
    card.dataset.kind = kind
    card.dataset.id = id
  }
  if (tooltip) {
    card.title = tooltip
  }
  if (artwork) {
    card.style.setProperty('--backdrop',
      `url("${artworkURL(artwork, 'backdrop')}")`)
  }
  const progressHTML = progress === null ? '' : `
    <div class="progress-bar-track">
      <div class="progress-bar-fill" style="width:${progress}%"></div>
    </div>
    <div class="drive-progress-text">${escapeHTML(progressText)}</div>`
  card.innerHTML = `
    ${artwork ? `<img class="card-cover" src="${artworkURL(artwork, 'cover')}"
      alt="" width="60" height="90">` : ''}
    <div class="card-body">
      <div class="drive-id">${escapeHTML(label)}</div>
      <span class="drive-status-badge ${badgeClass}">${escapeHTML(badge)}</span>
      ${title ? `<div class="drive-disc-name">${escapeHTML(title)}</div>` : ''}
      ${lines.filter(Boolean).map(line =>
        `<div class="drive-status-text">${escapeHTML(line)}</div>`).join('')}
      ${error ? `<div class="drive-error-text">${escapeHTML(error)}</div>` : ''}
      ${progressHTML}
    </div>
    <div class="card-icons">${actions.map(a => `<button type="button"
      class="card-icon${a.name === 'delete' ? ' danger' : ''}"
      data-action="${a.name}" title="${escapeHTML(a.title)}"
      aria-label="${escapeHTML(a.title)}">${ICONS[a.icon || a.name]}</button>`)
      .join('')}</div>
  `
  // No cover saved (only a banner, or files removed): drop the broken image.
  card.querySelector('.card-cover')
    ?.addEventListener('error', e => e.target.remove())
  return card
}

function artworkURL(folder, kind) {
  return `/artwork/${encodeURIComponent(folder)}/${kind}`
}

const DRIVE_BADGES = {
  waiting: ['Waiting', 'badge-waiting'],
  'disc-type-select': ['Input', 'badge-input'],
  scanning: ['Scanning', 'badge-scanning'],
  ripping: ['Ripping', 'badge-ripping'],
  complete: ['Complete', 'badge-complete'],
  error: ['Error', 'badge-error']
}

// A drive that is scanning or ripping (ejecting it stops that).
function busyDrive(d) {
  return ['ripping', 'scanning', 'disc-type-select'].includes(d.state)
}

function renderDrives() {
  const grid = document.getElementById('drives-grid')
  grid.innerHTML = ''
  const drives = Object.values(state.drives)
  if (drives.length === 0) {
    grid.innerHTML = '<div class="list-empty">No drives configured.</div>'
    return
  }
  drives.forEach(d => {
    const [badge, badgeClass] = d.paused && d.state === 'ripping'
      ? ['Paused', 'badge-input']
      : DRIVE_BADGES[d.state] || [d.state, '']
    const showProgress = d.state === 'ripping' || d.state === 'scanning'
    const actions = []
    if (d.state === 'ripping') {
      actions.push(d.paused
        ? { name: 'resume', title: 'Resume rip' }
        : { name: 'pause', title: 'Pause rip' })
    }
    if (['ripping', 'scanning', 'disc-type-select'].includes(d.state)) {
      actions.push({ name: 'stop', title: 'Stop rip and eject' })
    }
    if (d.state === 'error') {
      actions.push({ name: 'retry', title: 'Retry scan' })
    }
    actions.push({ name: 'eject', title: busyDrive(d)
      ? 'Stop and eject' : 'Eject' })
    actions.push({ name: 'logs', title: 'Logs' })
    const titleOf = d.totalTitles > 1
      ? ` — Title ${d.currentTitle}/${d.totalTitles}` : ''
    const card = mediaCard({
      state: d.state,
      label: d.id,
      badge,
      badgeClass,
      // The TMDB movie, once settled, replaces the disc label as the title.
      title: (d.movieTitle || d.discName || '') +
        (d.discName && d.discType ? ' · ' + d.discType : ''),
      lines: [d.movieTitle && d.discName ? 'Disc: ' + d.discName : '',
        showProgress && d.titleName ? 'Title: ' + d.titleName : '',
        d.statusText],
      error: d.errorText,
      progress: showProgress ? d.progress : null,
      progressText: `${d.progress.toFixed(1)}%${titleOf}`,
      artwork: d.artwork,
      actions,
      kind: 'drive',
      id: d.id
    })
    card.dataset.drive = d.id
    grid.appendChild(card)
  })
}

// Index matches encode.ItemStatus in internal/encode/queue.go.
const QUEUE_STATUSES = ['queued', 'encoding', 'paused', 'completed', 'failed']

function queueStatus(item) {
  return QUEUE_STATUSES[item.status] || 'queued'
}

// Card look per encode status: [card state, badge, badge class].
const QUEUE_CARDS = {
  encoding: ['ripping', 'Encoding', 'badge-ripping'],
  queued: ['waiting', 'Queued', 'badge-waiting'],
  paused: ['disc-type-select', 'Paused', 'badge-input'],
  completed: ['complete', 'Encoded', 'badge-complete'],
  failed: ['error', 'Failed', 'badge-error']
}

// Disc and title names come from the disc itself; escape before innerHTML.
function escapeHTML(text = '') {
  return String(text).replace(/[&<>"']/g, ch => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
  })[ch])
}

function discTypeLabel(discType = 0) {
  return discType === 1 ? 'BluRay' : discType === 2 ? '4K UHD' : 'DVD'
}

function renderList(listID, items, renderItem, emptyText) {
  const list = document.getElementById(listID)
  list.innerHTML = ''
  if (items.length === 0) {
    list.innerHTML = `<div class="list-empty">${emptyText}</div>`
    return
  }
  items.forEach(item => list.appendChild(renderItem(item)))
}

function renderQueueCard(item) {
  const status = queueStatus(item)
  const [cardState, badge, badgeClass] = QUEUE_CARDS[status]
  const title = item.movie_title || item.title_name || item.disc_name ||
    'Unknown'
  const progress = item.progress || 0
  const actions = []
  if (status === 'encoding') {
    actions.push(state.encodePaused
      ? { name: 'resume', title: 'Resume encoding' }
      : { name: 'pause', title: 'Pause encoding' })
    actions.push({ name: 'stop', title: 'Stop encoding' })
  }
  if (status === 'completed' || status === 'failed') {
    actions.push({ name: 'delete', title: 'Remove from list (files are kept)' })
  }
  actions.push({ name: 'logs', title: 'Logs' })
  const paused = status === 'encoding' && state.encodePaused
  const owner = status === 'encoding' && item.worker ?
    workerById(item.worker) : null
  const remote = status === 'encoding' && item.worker_name
  const stage = stageLabel(item.stage)
  const card = mediaCard({
    actions,
    kind: 'encode',
    id: item.id,
    state: cardState,
    label: item.preset_label || discTypeLabel(item.disc_type),
    badge: paused ? 'Paused' : badge,
    badgeClass: paused ? 'badge-input' : badgeClass,
    title,
    lines: [
      item.disc_name && item.disc_name !== title ? item.disc_name : '',
      remote ? `${stage} on ${owner?.name || item.worker_name}` : ''
    ],
    error: status === 'failed' ? item.error : '',
    progress: status === 'encoding' ? progress : null,
    progressText: remote ? `${stage} ${progress.toFixed(1)}%` :
      `${progress.toFixed(1)}%`,
    artwork: item.artwork,
    tooltip: item.source_path
  })
  // The task is outlined in the colour of the worker that holds it.
  if (owner?.color) {
    card.style.borderColor = owner.color
    card.style.boxShadow = `0 0 0 2px ${owner.color}`
    // A name tag on the top-left of the outline says whose task it is.
    const tag = document.createElement('span')
    tag.className = 'worker-tag'
    tag.textContent = owner.name
    tag.style.background = owner.color
    card.appendChild(tag)
  }
  return card
}

// What a remote worker is doing with a job.
function stageLabel(stage) {
  return { downloading: 'Downloading', encoding: 'Encoding',
    uploading: 'Uploading', paused: 'Paused' }[stage] || 'Encoding'
}

function ago(iso) {
  const seconds = Math.max(0, (Date.now() - new Date(iso)) / 1000)
  if (seconds < 90) { return 'just now' }
  if (seconds < 5400) { return `${Math.round(seconds / 60)} min ago` }
  if (seconds < 172800) { return `${Math.round(seconds / 3600)} h ago` }
  return `${Math.round(seconds / 86400)} days ago`
}

// ---- Workers panel ----
// One card per joined worker, kept between refreshes so a setting being
// typed is never wiped by a progress update. A worker that is busy or
// switched off is greyed out; the task it holds is outlined in its colour.

const workerCards = new Map() // worker id -> { el, ref, open }

// Simple line icons for the buttons on a worker card; they take the text
// colour and are never dimmed with the card.
const WORKER_ICONS = {
  gear: '<path d="M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z"/>' +
    '<path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06A1.65 1.65 0 0 0 4.68 15a1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06A1.65 1.65 0 0 0 9 4.68a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06A1.65 1.65 0 0 0 19.4 9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/>',
  pause: '<path d="M8 5v14M16 5v14"/>',
  play: '<path d="M7 4.5v15l12-7.5z"/>',
  close: '<path d="M6 6l12 12M18 6L6 18"/>'
}

function workerIcon(name) {
  return '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" ' +
    'stroke="currentColor" stroke-width="1.8" stroke-linecap="round" ' +
    `stroke-linejoin="round" aria-hidden="true">${WORKER_ICONS[name]}</svg>`
}

function workerById(id) {
  return state.workers.find(w => w.id === id)
}

function createWorkerCard(w) {
  const el = document.createElement('div')
  el.className = 'worker-card'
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
    <div class="worker-job"></div>
    <div class="progress-bar-track"><div class="progress-bar-fill"></div></div>
    <div class="worker-settings" hidden>
      <label>Name <input type="text" class="ws-name" maxlength="64"></label>
      <label class="inline">Colour <input type="color" class="ws-color"></label>
      <label>Cores per encode
        <input type="number" class="ws-threads" min="0" step="1">
        <span class="hint ws-cores-hint"></span>
      </label>
      <label>Pin to cores (optional)
        <input type="text" class="ws-cpus" placeholder="e.g. 0-9 or 0,2,4-7">
        <span class="hint">Use this to give two workers on one machine
          separate cores. It wins over the count above.</span>
      </label>
      <div class="worker-error"></div>
    </div>`
  const ref = {
    dot: el.querySelector('.worker-dot'),
    name: el.querySelector('.worker-name'),
    status: el.querySelector('.worker-status'),
    job: el.querySelector('.worker-job'),
    track: el.querySelector('.progress-bar-track'),
    fill: el.querySelector('.progress-bar-fill'),
    settings: el.querySelector('.worker-settings'),
    inName: el.querySelector('.ws-name'),
    inColor: el.querySelector('.ws-color'),
    inThreads: el.querySelector('.ws-threads'),
    inCpus: el.querySelector('.ws-cpus'),
    pause: el.querySelector('.worker-pause'),
    hint: el.querySelector('.ws-cores-hint'),
    error: el.querySelector('.worker-error')
  }
  const entry = { el, ref }
  ref.pause.addEventListener('click', () => {
    const cur = workerById(w.id)
    if (cur) { saveWorker(w.id, ref, !cur.enabled) }
  })
  el.querySelector('.worker-gear').addEventListener('click', () => {
    ref.settings.hidden = !ref.settings.hidden
  })
  el.querySelector('.worker-remove').addEventListener('click', async () => {
    const cur = workerById(w.id) || w
    const busy = state.queue.some(i => i.worker === w.id &&
      queueStatus(i) === 'encoding')
    if (confirm(`Remove worker "${cur.name}"? ` +
      (busy ? 'Its job goes back to the queue.' : ''))) {
      try { await go()?.RevokeWorker(w.id) } catch (e) { alert(e) }
      refreshWorkers()
      refreshQueue()
    }
  })
  // Every change in the settings is saved right away.
  el.querySelectorAll('.worker-settings input').forEach(input => {
    input.addEventListener('change', () => saveWorker(w.id, ref))
  })
  return entry
}

// Saves a worker's settings. enabled is only passed when the pause button
// is pressed; otherwise the worker keeps its current state.
async function saveWorker(id, ref, enabled) {
  const settings = {
    name: ref.inName.value,
    color: ref.inColor.value,
    threads: parseInt(ref.inThreads.value, 10) || 0,
    cpus: ref.inCpus.value,
    enabled: enabled ?? workerById(id)?.enabled ?? true
  }
  const w = workerById(id)
  if (w) {
    Object.assign(w, { name: settings.name.trim() || w.name,
      color: settings.color, threads: settings.threads,
      cpus: settings.cpus.replace(/\s/g, ''), enabled: settings.enabled })
  }
  try {
    await go()?.UpdateWorker(id, settings)
    ref.error.textContent = ''
  } catch (e) {
    ref.error.textContent = String(e)
  }
  renderWorkers()
  renderQueue()
}

function updateWorkerCard(entry, w) {
  const { el, ref } = entry
  const job = state.queue.find(i => i.worker === w.id &&
    queueStatus(i) === 'encoding')
  const progress = job ? job.progress || 0 : 0
  el.style.setProperty('--worker-color', w.color || '#4fc3f7')
  el.classList.toggle('online', w.online)
  el.classList.toggle('offline', !w.online)
  el.classList.toggle('working', !!job)
  el.classList.toggle('paused', !w.enabled)
  const pauseIcon = workerIcon(w.enabled ? 'pause' : 'play')
  if (ref.pause.dataset.icon !== pauseIcon) {
    ref.pause.innerHTML = pauseIcon
    ref.pause.dataset.icon = pauseIcon
  }
  ref.pause.title = w.enabled ? 'Pause this worker' : 'Resume this worker'
  ref.name.textContent = w.name
  ref.status.textContent = !w.online ?
    `Offline, last seen ${ago(w.last_seen)}` :
    job && !w.enabled && job.stage !== 'paused' ? 'Pausing\u2026' :
      job ? `${stageLabel(job.stage)} ${progress.toFixed(0)}%` :
        !w.enabled ? 'Paused' : 'Idle'
  const title = job ?
    (job.movie_title || job.title_name || job.disc_name || '') : ''
  ref.job.textContent = title
  ref.job.title = title
  ref.job.hidden = !job
  ref.track.hidden = !job
  ref.fill.style.width = `${progress}%`
  // Settings fields follow the server, except the one being edited.
  const set = (input, value, prop = 'value') => {
    if (document.activeElement !== input) { input[prop] = value }
  }
  set(ref.inName, w.name)
  set(ref.inColor, w.color || '#4fc3f7')
  set(ref.inThreads, w.threads || 0)
  set(ref.inCpus, w.cpus || '')
  ref.inThreads.max = w.cores || ''
  ref.hint.textContent = (w.cores ? `This machine has ${w.cores} cores. ` : '') +
    '0 uses the worker\u2019s own default. Applies from the next job.'
}

function renderWorkers() {
  const list = document.getElementById('workers-list')
  const online = state.workers.filter(w => w.online).length
  document.getElementById('workers-title').textContent =
    `WORKERS (${online}/${state.workers.length})`
  const ids = new Set(state.workers.map(w => w.id))
  workerCards.forEach((entry, id) => {
    if (!ids.has(id)) { entry.el.remove(); workerCards.delete(id) }
  })
  list.querySelectorAll('.list-empty').forEach(e => e.remove())
  if (state.workers.length === 0) {
    const empty = document.createElement('div')
    empty.className = 'list-empty'
    empty.textContent = 'No workers. Add one to encode on another machine.'
    list.appendChild(empty)
    return
  }
  state.workers.forEach(w => {
    let entry = workerCards.get(w.id)
    if (!entry) {
      entry = createWorkerCard(w)
      workerCards.set(w.id, entry)
    }
    updateWorkerCard(entry, w)
    list.appendChild(entry.el) // keeps the order of the list
  })
}

async function refreshWorkers() {
  try {
    state.workers = await go()?.GetWorkers() || []
    renderQueue() // colours on the task cards; it draws the workers too
  } catch (e) { console.error('workers panel:', e) }
}

// Copies text with the clipboard API, or a hidden field where that API is
// not allowed (a page opened by a LAN address is not a secure context).
async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text)
    return
  } catch (e) { /* fall through */ }
  const field = document.createElement('textarea')
  field.value = text
  field.style.position = 'fixed'
  field.style.opacity = '0'
  document.body.appendChild(field)
  field.select()
  document.execCommand('copy')
  field.remove()
}

function setupCopyButtons() {
  document.querySelectorAll('.copy-btn').forEach(button => {
    button.addEventListener('click', async () => {
      const source = document.getElementById(button.dataset.copy)
      await copyText(source.textContent)
      button.textContent = 'Copied'
      button.classList.add('copied')
      setTimeout(() => {
        button.textContent = 'Copy'
        button.classList.remove('copied')
      }, 1500)
    })
  })
}

// The add-worker dialog: a fresh join code and the commands that use it.
async function openWorkerDialog() {
  const code = await go()?.CreateWorkerJoinCode()
  const listen = (await go()?.WorkerListen()) || ''
  if (!listen) {
    alert('Encode workers are turned off (worker_listen is "off").')
    return
  }
  const port = listen.split(':').pop()
  const host = location.hostname
  const local = ['', 'localhost', '127.0.0.1'].includes(host) ||
    host.endsWith('wails.localhost')
  const server = `http://${local ? 'THIS-MACHINE' : host}:${port}`
  document.getElementById('worker-code').textContent = code
  document.getElementById('worker-cmd-docker').textContent =
    'docker run -d --name mkvauto-worker --restart unless-stopped --init \\\n' +
    '  -v mkvauto-work:/work -e MKVAUTO_WORKER_DIR=/work mkvauto:local \\\n' +
    `  worker --server ${server} --join ${code} --name MY-WORKER`
  document.getElementById('worker-cmd-native').textContent =
    `mkvauto worker --server ${server} --join ${code} --name MY-WORKER`
  document.getElementById('worker-note').textContent = local ?
    'Replace THIS-MACHINE with this computer\u2019s address, and ' +
    'MY-WORKER with a name for the worker. ' :
    'Replace MY-WORKER with a name for the worker. '
  document.getElementById('worker-note').textContent +=
    `The worker connects to port ${port}; make sure the firewall allows it.`
  showModal('modal-worker')
}

// ---- Setup banner ----
// Shows what this machine still needs (programs, the sg module, drive
// access) with a Fix button where the app can do it itself.

let setupBusy = false
let setupTimer = null

function renderSetup(checks, error = '') {
  const banner = document.getElementById('setup-banner')
  const bad = (checks || []).filter(c => !c.ok)
  banner.classList.toggle('hidden', bad.length === 0)
  clearInterval(setupTimer)
  if (bad.length === 0) { return }
  // While something is missing, look again now and then: the user may fix
  // it in a terminal.
  setupTimer = setInterval(checkSetup, 20000)
  const list = document.getElementById('setup-list')
  list.innerHTML = ''
  bad.forEach(c => {
    const item = document.createElement('div')
    item.className = 'setup-item'
    item.innerHTML = `
      <div class="setup-text">
        <div><span class="setup-name">${escapeHTML(c.name)}</span>
          <span class="setup-detail"> ${escapeHTML(c.detail)}</span></div>
        ${c.fix ? `<code class="setup-cmd">${escapeHTML(c.fix)}</code>` : ''}
      </div>
      ${c.can_fix ? '<button class="btn-primary setup-fix">Fix</button>' : ''}`
    const button = item.querySelector('.setup-fix')
    if (button) {
      button.addEventListener('click', () => fixSetup(c.id, button))
    }
    list.appendChild(item)
  })
  if (error) {
    const err = document.createElement('div')
    err.className = 'setup-error'
    err.textContent = error
    list.appendChild(err)
  }
}

async function checkSetup() {
  if (setupBusy) { return }
  try {
    renderSetup(await go()?.SystemCheck() || [])
  } catch (e) { /* the page is still starting */ }
}

async function fixSetup(id, button) {
  setupBusy = true
  button.disabled = true
  button.textContent = 'Fixing\u2026'
  let checks = []
  let error = ''
  try {
    checks = await go()?.FixSystem(id) || []
  } catch (e) {
    error = String(e)
    checks = await go()?.SystemCheck() || []
  }
  setupBusy = false
  renderSetup(checks, error)
}

function renderQueue() {
  const items = state.queue
  const byStatus = (...wanted) =>
    items.filter(i => wanted.includes(queueStatus(i)))
  const encoding = byStatus('encoding')
  const queued = byStatus('queued', 'paused')
  const finished = byStatus('completed', 'failed')

  document.getElementById('queued-title').textContent =
    `Queued (${queued.length})`
  document.getElementById('finished-title').textContent =
    `Finished (${finished.length})`
  renderList('encode-current', encoding, renderQueueCard,
    'Nothing encoding.')
  renderList('queue-list', queued, renderQueueCard, 'Nothing queued.')
  renderList('finished-list', finished, renderQueueCard,
    'No finished encodes.')

  state.encodeRunning = encoding.length > 0
  renderWorkers()

  // Rip rows show their encode status, which comes from the queue.
  renderRips()
}

// The Ripped list comes from the library folders: a movie is encoded when
// its "- Encoded" file exists, otherwise the queue says how far it is.
function ripEncodeStatus(rip) {
  const item = state.queue.find(i => i.source_path === rip.path)
  if (!item) {
    return rip.encoded_path ? 'Encoded' : 'Not encoded'
  }
  const status = queueStatus(item)
  const labels = {
    queued: 'Queued',
    paused: 'Paused',
    encoding: `Encoding ${(item.progress || 0).toFixed(0)}%`,
    completed: 'Encoded',
    failed: 'Encode failed'
  }
  return labels[status]
}

function renderRipCard(rip) {
  const when = new Date(rip.ripped_at).toLocaleString()
  const status = ripEncodeStatus(rip)
  const actions = []
  if (status === 'Not encoded') {
    actions.push({ name: 'encode', title: 'Encode' })
  }
  actions.push({ name: 'delete', title: 'Delete from disk' })
  actions.push({ name: 'logs', title: 'Logs' })
  return mediaCard({
    actions,
    kind: 'rip',
    id: rip.id,
    state: 'complete',
    label: [discTypeLabel(rip.disc_type),
      (rip.drive || '').replace('/dev/', ''), when].filter(Boolean).join(' · '),
    badge: 'Ripped',
    badgeClass: 'badge-complete',
    title: rip.movie_title || rip.id,
    lines: [rip.disc_name ? 'Disc: ' + rip.disc_name : '', status],
    artwork: rip.artwork,
    tooltip: rip.path
  })
}

function renderRips() {
  const rips = [...state.rips].reverse()
  document.getElementById('rips-title').textContent =
    `RIPPED (${rips.length})`
  renderList('rips-list', rips, renderRipCard, 'Nothing ripped yet.')
}

function appendLog(line, source = '') {
  const entry = { time: new Date().toLocaleTimeString(), line, source }
  state.logs.push(entry)
  if (state.logs.length > 2000) state.logs.shift()
  const view = state.logView
  if (view !== null && (view === '' || view === source)) {
    addLogLine(entry)
  }
}

function addLogLine({ time, line }) {
  const output = document.getElementById('log-output')
  const nearBottom =
    output.scrollHeight - output.scrollTop - output.clientHeight < 40
  const div = document.createElement('div')
  div.className = 'log-line'
  div.textContent = (time ? time + ' ' : '') + line
  output.appendChild(div)
  if (nearBottom) {
    output.scrollTop = output.scrollHeight
  }
}

// Log popup. source is a drive ("/dev/sr0"), an encode ("encode:<id>") or
// '' for everything; it keeps following new lines. A ripped movie's log is
// a saved file, so it is shown as is (live = false).
function openLogs(title, lines, source = '', live = true) {
  document.getElementById('logs-title').textContent = title
  document.getElementById('log-output').innerHTML = ''
  lines.forEach(line => addLogLine({ line }))
  state.logView = live ? source : null
  showModal('modal-logs')
  const output = document.getElementById('log-output')
  output.scrollTop = output.scrollHeight
}

// ---- Modals ----

function showModal(id) {
  document.getElementById('modal-overlay').classList.remove('hidden')
  document.querySelectorAll('.modal').forEach(m => m.classList.add('hidden'))
  document.getElementById(id).classList.remove('hidden')
}

function hideModal() {
  state.logView = null
  document.getElementById('modal-overlay').classList.add('hidden')
  document.querySelectorAll('.modal').forEach(m => m.classList.add('hidden'))
}

// Title selection modal
function openTitleSelectModal(driveID, titles) {
  state.pendingTitleDrive = driveID
  state.pendingTitles = titles.map(t => ({ ...t, selected: false }))
  document.getElementById('title-select-disc').textContent = `Drive: ${driveID}`
  renderTitleList()
  showModal('modal-title-select')
}

function renderTitleList() {
  const list = document.getElementById('title-list')
  list.innerHTML = ''
  state.pendingTitles.forEach((t, idx) => {
    const item = document.createElement('div')
    item.className = `title-item${t.selected ? ' selected' : ''}`

    const check = document.createElement('span')
    check.className = 'title-check'
    check.textContent = t.selected ? '☑' : '☐'

    const name = document.createElement('span')
    name.className = 'title-item-name'
    name.textContent = t.name || 'Title ' + t.id

    const meta = document.createElement('span')
    meta.className = 'title-item-meta'
    meta.textContent = `${t.duration} · ${t.size}`

    item.appendChild(check)
    item.appendChild(name)
    item.appendChild(meta)

    // Toggle in-place — do NOT call renderTitleList() here; re-rendering from within
    // a pointerdown handler destroys the element and causes webkit2gtk to misfire events.
    item.addEventListener('pointerdown', (e) => {
      e.preventDefault()
      const sel = !state.pendingTitles[idx].selected
      state.pendingTitles[idx].selected = sel
      item.classList.toggle('selected', sel)
      check.textContent = sel ? '☑' : '☐'
    })

    list.appendChild(item)
  })
}

// "Already ripped" modal: overwrite or keep the files from an earlier rip.
function openRipExistsModal(driveID, discName, files) {
  state.promptEvent = 'rip:exists'
  state.promptDrive = driveID
  document.getElementById('rip-exists-disc').textContent =
    `${driveID} · disc "${discName}" was ripped before:`
  const list = document.getElementById('rip-exists-files')
  list.innerHTML = ''
  files.forEach(name => {
    const item = document.createElement('li')
    item.textContent = name
    list.appendChild(item)
  })
  showModal('modal-rip-exists')
}

function answerRipExists(overwrite) {
  state.promptEvent = null
  go()?.SubmitOverwrite(overwrite)
  hideModal()
}

// TMDB match modal. The rip is already running; this only names the movie
// and its artwork. With no automatic match the list starts empty and the
// search box is prefilled from the disc label.
function openTMDBSelectModal(driveID, discName, candidates = [], query = '') {
  state.promptEvent = 'tmdb:select'
  state.promptDrive = driveID
  state.editTarget = null
  setCancelRipLabels('Cancel rip')
  document.getElementById('tmdb-select-disc').textContent =
    `${driveID} · disc "${discName}" (ripping continues meanwhile)`
  document.getElementById('tmdb-search-input').value = query
  renderTMDBCandidates(candidates,
    `No TMDB match for "${discName}". Search by the movie's name above.`)
  showModal('modal-tmdb-select')
}

// Edit the movie and artwork of a card: a ripped movie, the disc being
// ripped on a drive, or (via its movie) an encode. The same dialogs as the
// rip's own questions, but the answers go to SetRipMovie / SetDriveMovie.
function openEditModal(target, description, query) {
  state.promptEvent = null
  state.promptDrive = null
  state.editTarget = { ...target, movieID: 0 }
  setCancelRipLabels('Close')
  document.getElementById('tmdb-select-disc').textContent = description
  const cleaned = (query || '').replace(/[_.]+/g, ' ')
    .replace(/\(\d{4}\)( \[tmdbid-\d+\])?$/, '').trim()
  document.getElementById('tmdb-search-input').value = cleaned
  renderTMDBCandidates([], 'Search TMDB for the movie.')
  showModal('modal-tmdb-select')
  searchTMDB(cleaned)
}

function editCard(kind, id) {
  if (!state.config.tmdbEnabled) {
    alert('Turn on TMDB in Settings to set movies and artwork.')
    return
  }
  if (kind === 'drive') {
    const d = state.drives[id]
    if (!d || !['ripping', 'scanning', 'disc-type-select'].includes(d.state)) {
      return
    }
    openEditModal({ kind: 'drive', id },
      `${id} · disc "${d.discName}" (ripping continues meanwhile)`,
      d.movieTitle || d.discName)
    return
  }
  let rip = null
  if (kind === 'rip') {
    rip = state.rips.find(r => r.id === id)
  } else if (kind === 'encode') {
    const item = state.queue.find(i => i.id === id)
    rip = item && state.rips.find(r => r.path === item.source_path)
  }
  if (!rip) {
    return
  }
  openEditModal({ kind: 'rip', id: rip.id },
    `Ripped file: ${rip.path.split('/').pop()}`,
    rip.movie_title || rip.disc_name)
}

async function cardAction(kind, id, action) {
  try {
    if (action === 'logs') {
      return await showCardLogs(kind, id)
    }
    if (kind === 'drive') {
      const d = state.drives[id]
      if (action === 'pause') await go()?.PauseRip(id)
      if (action === 'resume') await go()?.ResumeRip(id)
      if (action === 'stop') go()?.CancelRip(id)
      if (action === 'eject' && (!busyDrive(d) ||
        confirm(`${id} is busy. Stop it and eject the disc?`))) {
        await go()?.EjectDrive(id)
      }
      if (action === 'retry') {
        await go()?.RetryScan(id)
        Object.assign(d, { state: 'scanning', errorText: '',
          statusText: 'Retrying scan...' })
        renderDrives()
      }
    } else if (kind === 'encode') {
      if (action === 'pause') await go()?.PauseEncode()
      if (action === 'resume') await go()?.ResumeEncode()
      if (action === 'stop') await go()?.StopEncode()
      if (action === 'delete') await go()?.RemoveQueueItem(id)
    } else if (kind === 'rip') {
      const rip = state.rips.find(r => r.id === id)
      if (action === 'encode') await go()?.EncodeRip(id)
      if (action === 'delete' && confirm(`Delete "${rip?.movie_title ||
        id}" from disk? This removes its folder: the raw rip, the encode, ` +
        'extras and artwork.')) {
        await go()?.DeleteMovie(id)
      }
    }
  } catch (e) {
    alert(e)
  }
}

async function showCardLogs(kind, id) {
  if (kind === 'drive') {
    openLogs(`Logs · ${id}`, await go()?.GetLogs(id) || [], id)
  } else if (kind === 'encode') {
    const item = state.queue.find(i => i.id === id)
    const source = 'encode:' + id
    openLogs(`Encode logs · ${item?.movie_title || item?.title_name || id}`,
      await go()?.GetLogs(source) || [], source)
  } else if (kind === 'rip') {
    openLogs(`Rip log · ${id}`, await go()?.GetMovieLog(id) || [], '', false)
  }
}

function renderPauseAll() {
  const btn = document.getElementById('btn-pause-all')
  btn.textContent = state.allPaused ? 'Resume all' : 'Pause all'
  btn.title = state.allPaused ? 'Resume every rip and encode'
    : 'Pause every rip and encode'
  btn.classList.toggle('paused', state.allPaused)
}

// The dialogs' red button cancels a rip, or only closes when editing an
// earlier rip.
function setCancelRipLabels(label) {
  document.querySelectorAll('.btn-cancel-rip')
    .forEach(btn => { btn.textContent = label })
}

async function pickMovie(movieID) {
  if (!state.editTarget) {
    state.promptEvent = null
    go()?.SubmitMovieChoice(movieID)
    hideModal()
    return
  }
  try {
    const options = await go()?.ArtworkOptions(movieID)
    state.editTarget.movieID = movieID
    openArtworkSelectModal(null, options.title, options.posters || [],
      options.backdrops || [], true)
  } catch (e) {
    alert('Could not load artwork: ' + e)
  }
}

function renderTMDBCandidates(candidates, emptyText) {
  const list = document.getElementById('tmdb-candidates')
  list.innerHTML = ''
  if (candidates.length === 0) {
    list.innerHTML = `<div class="list-empty">${escapeHTML(emptyText)}</div>`
    return
  }
  candidates.forEach(c => {
    const item = document.createElement('div')
    item.className = 'tmdb-candidate'
    const poster = c.posterURL
      ? `<img src="${escapeHTML(c.posterURL)}" alt="" width="46" height="69">`
      : '<div class="no-poster"></div>'
    const year = c.year ? ` (${escapeHTML(c.year)})` : ''
    item.innerHTML = `
      ${poster}
      <div>
        <div class="tmdb-candidate-title">${escapeHTML(c.title)}${year}</div>
        <div class="tmdb-candidate-overview">${escapeHTML(c.overview)}</div>
      </div>
    `
    item.addEventListener('pointerdown', (e) => {
      e.preventDefault()
      pickMovie(c.id)
    })
    list.appendChild(item)
  })
}

async function searchTMDB(query) {
  if (!query.trim()) {
    return
  }
  try {
    const results = await go()?.SearchTMDB(query) || []
    renderTMDBCandidates(results, `Nothing on TMDB for "${query}".`)
  } catch (e) {
    renderTMDBCandidates([], 'Search failed: ' + e)
  }
}

// Artwork modal: one cover and one banner, first TMDB option preselected.
// TMDB options are shown ARTWORK_PAGE at a time; the user can also upload
// their own image, which is sent base64-encoded with the answer.
const ARTWORK_PAGE = 3
const MAX_UPLOAD_BYTES = 20 * 1024 * 1024
const UPLOAD_TYPES = ['image/jpeg', 'image/png', 'image/webp']

function openArtworkSelectModal(driveID, title, posters, backdrops,
  editing = false) {
  state.promptEvent = editing ? null : 'artwork:select'
  state.promptDrive = driveID
  if (!editing) {
    state.editTarget = null
    setCancelRipLabels('Cancel rip')
  }
  state.artwork = {
    poster: newArtworkPick(posters),
    backdrop: newArtworkPick(backdrops)
  }
  document.getElementById('artwork-select-title').textContent = title
  renderArtworkOptions('poster')
  renderArtworkOptions('backdrop')
  showModal('modal-artwork-select')
}

function newArtworkPick(options = []) {
  return {
    options,
    shown: ARTWORK_PAGE,
    path: options[0]?.path || '',
    upload: '',      // base64 of the user's own image
    previewURL: ''   // object URL to preview that image
  }
}

function renderArtworkOptions(kind) {
  const pick = state.artwork[kind]
  const grid = document.getElementById('artwork-' + kind)
  grid.innerHTML = ''

  const selectTile = (tile) => {
    grid.querySelectorAll('.artwork-option')
      .forEach(el => el.classList.remove('selected'))
    tile.classList.add('selected')
  }

  pick.options.slice(0, pick.shown).forEach(option => {
    const tile = artworkTile(option.url,
      !pick.upload && pick.path === option.path)
    // Toggle classes in place; re-rendering inside pointerdown misfires in
    // webkit2gtk.
    tile.addEventListener('pointerdown', (e) => {
      e.preventDefault()
      pick.path = option.path
      pick.upload = ''
      selectTile(tile)
    })
    grid.appendChild(tile)
  })

  if (pick.upload) {
    const tile = artworkTile(pick.previewURL, true)
    tile.addEventListener('pointerdown', (e) => {
      e.preventDefault()
      selectTile(tile)
    })
    grid.appendChild(tile)
  }

  const upload = document.createElement('label')
  upload.className = 'artwork-option artwork-upload'
  upload.textContent = pick.upload ? 'Replace your image' : '+ Upload your own'
  const input = document.createElement('input')
  input.type = 'file'
  input.accept = UPLOAD_TYPES.join(',')
  input.hidden = true
  input.addEventListener('change', () => loadUpload(kind, input.files[0]))
  upload.appendChild(input)
  grid.appendChild(upload)

  const more = document.getElementById(`artwork-${kind}-more`)
  const left = pick.options.length - pick.shown
  more.classList.toggle('hidden', left <= 0)
  more.textContent = `Load more (${left} left)`
}

function artworkTile(url, selected) {
  const tile = document.createElement('div')
  tile.className = `artwork-option${selected ? ' selected' : ''}`
  const img = document.createElement('img')
  img.src = url
  img.alt = ''
  tile.appendChild(img)
  return tile
}

function loadUpload(kind, file) {
  if (!file) {
    return
  }
  if (!UPLOAD_TYPES.includes(file.type)) {
    alert('Choose a JPEG, PNG or WebP image.')
    return
  }
  if (file.size > MAX_UPLOAD_BYTES) {
    alert('That image is over 20 MB.')
    return
  }
  const reader = new FileReader()
  reader.onload = () => {
    const pick = state.artwork[kind]
    if (pick.previewURL) {
      URL.revokeObjectURL(pick.previewURL)
    }
    // Data URL is "data:<type>;base64,<data>"; Go decodes the base64 part.
    pick.upload = reader.result.split(',')[1]
    pick.previewURL = URL.createObjectURL(file)
    renderArtworkOptions(kind)
  }
  reader.onerror = () => appendLog('Could not read ' + file.name)
  reader.readAsDataURL(file)
}

// MakeMKV key file banner. 4K UHD discs need their AACS 2.0 key from a
// KEYDB.cfg; without one their scan fails with "volume key is unknown".
// Upload limit before base64 (the headless call limit is 64 MB). A full
// keydb.cfg is larger, so the zip it is distributed in is accepted too.
const MAX_KEYDB_UPLOAD_BYTES = 45 * 1024 * 1024

function showKeyDBBanner(message, sourceURL = '') {
  document.getElementById('keydb-message').textContent = message
  if (sourceURL) {
    document.getElementById('keydb-source').href = sourceURL
  }
  document.getElementById('keydb-banner').classList.remove('hidden')
}

// Opens a link in the system browser (desktop) or a new tab (web).
function openExternal(url) {
  if (rt()?.BrowserOpenURL) {
    rt().BrowserOpenURL(url)
  } else {
    window.open(url, '_blank', 'noopener')
  }
}

function hideKeyDBBanner() {
  document.getElementById('keydb-banner').classList.add('hidden')
}

function uploadKeyDB(file) {
  if (!file) {
    return
  }
  if (file.size > MAX_KEYDB_UPLOAD_BYTES) {
    alert('That file is over 45 MB. Upload the zip it came in ' +
      '(e.g. keydb_eng.zip) instead.')
    return
  }
  const reader = new FileReader()
  reader.onload = async () => {
    try {
      // Data URL is "data:<type>;base64,<data>"; Go decodes the base64 part.
      await go()?.SubmitKeyDB(reader.result.split(',')[1])
      hideKeyDBBanner()
      appendLog('Key file added. Eject and reinsert a disc that failed ' +
        'to decrypt to scan it again.')
    } catch (e) {
      alert('Key file not added: ' + e)
    }
  }
  reader.onerror = () => appendLog('Could not read ' + file.name)
  reader.readAsDataURL(file)
}

// License modal
function openLicenseModal(mandatory) {
  document.getElementById('license-input').value = ''
  const cancelBtn = document.getElementById('btn-cancel-license')
  cancelBtn.style.display = mandatory ? 'none' : ''
  showModal('modal-license')
}

// Preset manager
async function openPresetManager() {
  document.querySelectorAll('.preset-inline-picker').forEach(p => p.classList.add('hidden'))
  await refreshPresets()
  renderPresetManager()
  showModal('modal-presets')
}

async function refreshPresets() {
  try {
    const files = await go()?.GetPresetFiles() || []
    state.presets.custom = files.map(f => ({ file: f, name: f }))
    const cfg = await go()?.GetConfig()
    if (cfg) state.config = cfg
  } catch (e) {
    appendLog('Error loading presets: ' + e)
  }
}

function renderPresetManager() {
  const cfg = state.config
  renderAutoEncode()
  const files = state.presets.custom || []

  // Presets directory
  document.getElementById('pm-presets-dir').value = cfg.hbPresetsDir || ''

  // Per disc type rows
  ;[{dtype: 1, preset: cfg.blurayPreset, auto: cfg.autoBluray},
    {dtype: 0, preset: cfg.dvdPreset,    auto: cfg.autoDVD},
    {dtype: 2, preset: cfg.uhd4kPreset,  auto: cfg.autoUHD4K}
  ].forEach(({dtype, preset, auto}) => {
    const btn = document.querySelector(`.btn-select-preset[data-dtype="${dtype}"]`)
    btn.textContent = preset ? preset.replace(/\.json$/i, '') + ' ✓' : 'Select Preset'

    const picker = document.querySelector(`.preset-inline-picker[data-dtype="${dtype}"]`)
    picker.innerHTML = ''
    if (files.length === 0) {
      const empty = document.createElement('div')
      empty.className = 'picker-empty'
      empty.textContent = 'No preset files found. Set a presets directory above and save.'
      picker.appendChild(empty)
    } else {
      const noneBtn = document.createElement('button')
      noneBtn.className = 'preset-file-btn' + (!preset ? ' active' : '')
      noneBtn.textContent = '— none —'
      noneBtn.addEventListener('pointerdown', e => { e.preventDefault(); selectPreset(dtype, '') })
      picker.appendChild(noneBtn)
      files.forEach(p => {
        const fb = document.createElement('button')
        fb.className = 'preset-file-btn' + (p.file === preset ? ' active' : '')
        fb.textContent = p.name.replace(/\.json$/i, '')
        fb.addEventListener('pointerdown', e => { e.preventDefault(); selectPreset(dtype, p.file) })
        picker.appendChild(fb)
      })
    }

    const cb = document.querySelector(`.auto-transcode[data-dtype="${dtype}"]`)
    cb.disabled = !preset
    cb.checked = !!(auto && preset)
  })
}

function selectPreset(dtype, filename) {
  go()?.AssignPreset(dtype, filename, '')
  if (dtype === 1) state.config.blurayPreset = filename
  else if (dtype === 0) state.config.dvdPreset = filename
  else if (dtype === 2) state.config.uhd4kPreset = filename
  document.querySelectorAll('.preset-inline-picker').forEach(p => p.classList.add('hidden'))
  renderPresetManager()
}

// ---- Event handlers from Go ----

function setupEvents() {
  const on = (name, fn) => rt()?.EventsOn?.(name, fn)

  on('disc:detected', ({ driveID }) => {
    getDriveCard(driveID)
    renderDrives()
  })

  on('status', ({ driveID, status }) => {
    const card = getDriveCard(driveID)
    card.statusText = status
    renderDrives()
  })

  on('scan:complete', ({ driveID, discName, discType }) => {
    const card = getDriveCard(driveID)
    card.state = 'ripping'
    card.discName = discName
    card.discType = discType
    card.statusText = ''
    // A new disc: forget the previous disc's movie and cover.
    card.movieTitle = ''
    card.artwork = ''
    renderDrives()
  })

  on('title:select', ({ driveID, titles }) => {
    const card = getDriveCard(driveID)
    card.state = 'disc-type-select'
    renderDrives()
    openTitleSelectModal(driveID, titles)
  })

  on('rip:progress', ({ driveID, progress, currentTitle, totalTitles,
    titleName }) => {
    const card = getDriveCard(driveID)
    card.state = 'ripping'
    card.progress = progress
    card.currentTitle = currentTitle
    card.totalTitles = totalTitles
    card.titleName = titleName || card.titleName
    renderDrives()
  })

  on('rip:complete', ({ driveID }) => {
    const card = getDriveCard(driveID)
    card.state = 'complete'
    card.progress = 100
    card.statusText = 'Rip complete!'
    renderDrives()
    // Reset after 5 seconds
    setTimeout(() => {
      if (state.drives[driveID]) {
        const c = state.drives[driveID]
        c.state = 'waiting'
        c.discName = ''
        c.discType = ''
        c.titleName = ''
        c.paused = false
        c.artwork = ''
        c.movieTitle = ''
        c.statusText = ''
        c.progress = 0
        renderDrives()
      }
    }, 5000)
  })

  on('error', ({ driveID, error }) => {
    if (driveID) {
      const card = getDriveCard(driveID)
      card.state = 'error'
      card.errorText = error
      renderDrives()
    } else {
      appendLog('Error: ' + error)
    }
  })

  on('workers:update', () => {
    refreshWorkers()
  })

  on('encode:progress', ({ itemID, progress, stage }) => {
    const item = state.queue.find(i => i.id === itemID)
    if (item) {
      item.progress = progress
      if (stage) { item.stage = stage }
      item.status = QUEUE_STATUSES.indexOf('encoding')
      renderQueue()
    } else {
      refreshQueue()
    }
  })

  on('encode:complete', () => {
    refreshQueue()
  })

  on('queue:update', () => {
    refreshQueue()
  })

  on('drive:movie', ({ driveID, title }) => {
    getDriveCard(driveID).movieTitle = title
    renderDrives()
  })

  on('drive:artwork', ({ driveID, artwork }) => {
    getDriveCard(driveID).artwork = artwork
    renderDrives()
  })

  on('rips:update', () => {
    refreshRips()
  })

  on('log', ({ line, source }) => {
    appendLog(line, source || '')
  })

  on('drive:paused', ({ driveID, paused }) => {
    getDriveCard(driveID).paused = paused
    renderDrives()
  })

  on('encode:paused', ({ paused }) => {
    state.encodePaused = paused
    renderQueue()
  })

  on('all:paused', ({ paused }) => {
    state.allPaused = paused
    renderPauseAll()
  })

  on('rip:exists', ({ driveID, discName, files }) => {
    openRipExistsModal(driveID, discName, files || [])
  })

  // The backend stopped everything for this drive (e.g. rip cancelled).
  on('drive:reset', ({ driveID, status }) => {
    resetDriveCard(driveID, status)
    // A question about this drive is moot now.
    if (state.promptDrive === driveID && state.promptEvent) {
      state.promptEvent = null
      hideModal()
    }
  })

  on('rip:skipped', ({ driveID, status }) => {
    const card = getDriveCard(driveID)
    card.state = 'complete'
    card.statusText = status
    renderDrives()
  })

  on('tmdb:select', ({ driveID, discName, candidates, query }) => {
    openTMDBSelectModal(driveID, discName, candidates || [], query)
  })

  on('artwork:select', ({ driveID, title, posters, backdrops }) => {
    openArtworkSelectModal(driveID, title, posters, backdrops)
  })

  // The backend stopped waiting (timeout or cancelled rip).
  on('prompt:expired', ({ event }) => {
    if (state.promptEvent === event) {
      state.promptEvent = null
      hideModal()
    }
  })

  on('keydb:needed', ({ driveID, sourceURL }) => {
    showKeyDBBanner(`MakeMKV has no decryption key for the disc in ${
      driveID}. After adding the key file, eject and reinsert the disc.`,
    sourceURL)
  })

  on('license:needed', () => {
    openLicenseModal(true)
  })

  on('license:activated', () => {
    hideModal()
    appendLog('MakeMKV license activated.')
  })

  on('fatal-error', ({ error }) => {
    appendLog('FATAL: ' + error)
    alert('Fatal error: ' + error)
  })
}

async function refreshQueue() {
  try {
    state.queue = await go()?.GetQueueItems() || []
    renderQueue()
  } catch (e) { /* ignore */ }
}

async function refreshRips() {
  try {
    state.rips = await go()?.GetRippedMovies() || []
    renderRips()
  } catch (e) {
    appendLog('Could not load rip history: ' + e)
  }
}

// ---- Wiring UI controls ----

function setupControls() {
  // F5 / Ctrl+R reload the page in the desktop window too, which picks up
  // page changes when the files come from MKVAUTO_WEB_DIR.
  window.addEventListener('keydown', (e) => {
    if (e.key === 'F5' || ((e.ctrlKey || e.metaKey) && e.key === 'r')) {
      e.preventDefault()
      location.reload()
    }
  })

  // Title list uses pointerdown on each item directly — no delegation needed

  // Header buttons
  document.getElementById('btn-scan').addEventListener('click', () => go()?.ScanForMissing())
  document.getElementById('btn-settings').addEventListener('click', openSettingsModal)
  document.getElementById('btn-presets').addEventListener('click', openPresetManager)
  document.getElementById('btn-license').addEventListener('click', () => openLicenseModal(false))

  // Card icons and card clicks, delegated so they work on re-rendered
  // cards: an icon runs its action, anywhere else edits the movie.
  document.getElementById('app').addEventListener('click', (e) => {
    const card = e.target.closest('.drive-card[data-kind]')
    if (!card) {
      return
    }
    const icon = e.target.closest('.card-icon')
    if (icon) {
      cardAction(card.dataset.kind, card.dataset.id, icon.dataset.action)
    } else {
      editCard(card.dataset.kind, card.dataset.id)
    }
  })

  document.getElementById('btn-pause-all').addEventListener('click', () => {
    if (state.allPaused) {
      go()?.ResumeAll()
    } else {
      go()?.PauseAll()
    }
  })

  document.getElementById('btn-setup-recheck')
    .addEventListener('click', checkSetup)
  setupCopyButtons()
  document.getElementById('btn-add-worker')
    .addEventListener('click', openWorkerDialog)
  document.getElementById('btn-new-worker-code')
    .addEventListener('click', openWorkerDialog)
  document.getElementById('btn-close-worker').addEventListener('click', hideModal)

  document.getElementById('btn-logs').addEventListener('click', async () => {
    openLogs('All logs', (await go()?.GetLogs('')) || [], '')
  })
  document.getElementById('btn-close-logs').addEventListener('click', hideModal)

  document.getElementById('btn-skip-artwork').addEventListener('click', () => {
    // Skipping keeps the preselected (top-rated) artwork.
    document.getElementById('btn-confirm-artwork').click()
  })

  // Title selection modal
  document.getElementById('btn-select-all').addEventListener('click', () => {
    state.pendingTitles.forEach(t => t.selected = true)
    renderTitleList()
  })
  document.getElementById('btn-select-none').addEventListener('click', () => {
    state.pendingTitles.forEach(t => t.selected = false)
    renderTitleList()
  })
  document.getElementById('btn-confirm-titles').addEventListener('click', () => {
    const ids = state.pendingTitles.filter(t => t.selected).map(t => t.id)
    go()?.SubmitTitleSelection(ids)
    hideModal()
  })

  document.getElementById('tmdb-search').addEventListener('submit', (e) => {
    e.preventDefault()
    searchTMDB(document.getElementById('tmdb-search-input').value)
  })
  // The dialogs cover the drive card's Cancel button, so they carry their
  // own. Cancelling the rip also ends the question on the backend.
  document.querySelectorAll('.btn-cancel-rip').forEach(btn => {
    btn.addEventListener('click', () => {
      if (state.promptDrive) {
        go()?.CancelRip(state.promptDrive)
      }
      state.promptEvent = null
      hideModal()
    })
  })
  document.getElementById('btn-keep-rips')
    .addEventListener('click', () => answerRipExists(false))
  document.getElementById('btn-overwrite-rips')
    .addEventListener('click', () => answerRipExists(true))
  document.getElementById('btn-tmdb-none').addEventListener('click', () => {
    if (!state.editTarget) {
      state.promptEvent = null
      go()?.SubmitMovieChoice(0)
    }
    hideModal()
  })
  document.getElementById('btn-confirm-artwork').addEventListener('click',
    async () => {
      const { poster, backdrop } = state.artwork
      const uploads = [poster.upload || null, backdrop.upload || null]
      const target = state.editTarget
      if (!target) {
        state.promptEvent = null
        go()?.SubmitArtworkChoice(poster.path, backdrop.path, ...uploads)
        hideModal()
        return
      }
      try {
        const save = target.kind === 'drive' ? go()?.SetDriveMovie
          : go()?.SetRipMovie
        await save(target.id, target.movieID, poster.path, backdrop.path,
          ...uploads)
        state.editTarget = null
        hideModal()
        refreshRips()
        refreshQueue()
      } catch (e) {
        alert('Could not save the movie and artwork: ' + e)
      }
    })
  for (const kind of ['poster', 'backdrop']) {
    document.getElementById(`artwork-${kind}-more`)
      .addEventListener('click', () => {
        state.artwork[kind].shown += ARTWORK_PAGE
        renderArtworkOptions(kind)
      })
  }

  const keyDBInput = document.getElementById('keydb-input')
  keyDBInput.addEventListener('change', () => {
    uploadKeyDB(keyDBInput.files[0])
    keyDBInput.value = ''
  })
  document.getElementById('keydb-source').addEventListener('click', (e) => {
    e.preventDefault()
    openExternal(e.currentTarget.href)
  })
  const keyDBDrop = document.getElementById('keydb-drop')
  keyDBDrop.addEventListener('dragover', (e) => {
    e.preventDefault()
    keyDBDrop.classList.add('dragging')
  })
  keyDBDrop.addEventListener('dragleave', () => {
    keyDBDrop.classList.remove('dragging')
  })
  keyDBDrop.addEventListener('drop', (e) => {
    e.preventDefault()
    keyDBDrop.classList.remove('dragging')
    uploadKeyDB(e.dataTransfer.files[0])
  })
  // A file dropped next to the drop area must not replace the page.
  window.addEventListener('dragover', (e) => e.preventDefault())
  window.addEventListener('drop', (e) => e.preventDefault())

  // License modal
  document.getElementById('btn-submit-license').addEventListener('click', async () => {
    const key = document.getElementById('license-input').value.trim()
    if (!key) return
    try {
      await go()?.SubmitLicense(key)
      hideModal()
      appendLog('License key submitted.')
    } catch (e) {
      appendLog('License error: ' + e)
      alert('License key not saved: ' + e)
    }
  })
  document.getElementById('btn-cancel-license').addEventListener('click', hideModal)

  // Settings modal
  document.getElementById('btn-save-settings').addEventListener('click', async () => {
    const csv = s => s.split(',').map(x => x.trim()).filter(Boolean)
    const drives = document.getElementById('setting-drives').value
      .split('\n').map(x => x.trim()).filter(Boolean)
    const s = {
      rawDir:          document.getElementById('setting-raw-dir').value.trim(),
      encodedDir:      document.getElementById('setting-encoded-dir').value.trim(),
      drives:          drives.length ? drives : (state.config.drives || []),
      hbBinary:        document.getElementById('setting-hb-binary').value.trim(),
      hbThreads:       parseInt(document.getElementById('setting-hb-threads').value) || 0,
      blurayAudio:     csv(document.getElementById('setting-bluray-audio').value),
      bluraySubtitle:  csv(document.getElementById('setting-bluray-sub').value),
      dvdAudio:        csv(document.getElementById('setting-dvd-audio').value),
      dvdSubtitle:     csv(document.getElementById('setting-dvd-sub').value),
      uhd4kAudio:      csv(document.getElementById('setting-uhd4k-audio').value),
      uhd4kSubtitle:   csv(document.getElementById('setting-uhd4k-sub').value),
      mkvBinary:       document.getElementById('setting-mkv-binary').value.trim(),
      movieMinMins:    parseInt(document.getElementById('setting-movie-min').value) || 60,
      episodeMinMins:  parseInt(document.getElementById('setting-episode-min').value) || 18,
      sizeTolerance:   parseFloat(document.getElementById('setting-size-tolerance').value) || 0.1,
      autoBluray:      state.config.autoBluray || false,
      autoDVD:         state.config.autoDVD || false,
      autoUHD4K:       state.config.autoUHD4K || false,
      skipPrompt:      state.config.skipPrompt || false,
      discordWebhook:  document.getElementById('setting-discord').value.trim(),
      ntfyURL:         document.getElementById('setting-ntfy-url').value.trim(),
      tmdbEnabled:     document.getElementById('setting-tmdb-enabled').checked,
      tmdbAPIKey:      document.getElementById('setting-tmdb-key').value.trim(),
    }
    try {
      await go()?.UpdateAllSettings(s)
      // Sync local state
      state.config = { ...state.config,
        rawDir: s.rawDir, encodedDir: s.encodedDir, drives: s.drives,
        hbBinary: s.hbBinary, hbThreads: s.hbThreads,
        blurayAudio: s.blurayAudio.join(', '), bluraySubtitle: s.bluraySubtitle.join(', '),
        dvdAudio: s.dvdAudio.join(', '), dvdSubtitle: s.dvdSubtitle.join(', '),
        uhd4kAudio: s.uhd4kAudio.join(', '), uhd4kSubtitle: s.uhd4kSubtitle.join(', '),
        mkvBinary: s.mkvBinary, movieMinMins: s.movieMinMins, episodeMinMins: s.episodeMinMins,
        sizeTolerance: s.sizeTolerance,
        discordWebhook: s.discordWebhook, ntfyURL: s.ntfyURL,
        tmdbEnabled: s.tmdbEnabled, tmdbAPIKey: s.tmdbAPIKey,
      }
      hideModal()
      appendLog('Settings saved.')
    } catch (e) {
      appendLog('Error saving settings: ' + e)
    }
  })
  document.getElementById('btn-cancel-settings').addEventListener('click', hideModal)

  // Preset manager
  document.getElementById('btn-close-presets').addEventListener('click', hideModal)

  // Select Preset buttons — toggle inline picker
  document.querySelectorAll('.btn-select-preset').forEach(btn => {
    btn.addEventListener('pointerdown', e => {
      e.preventDefault()
      const dtype = btn.dataset.dtype
      const picker = document.querySelector(`.preset-inline-picker[data-dtype="${dtype}"]`)
      const isOpen = !picker.classList.contains('hidden')
      document.querySelectorAll('.preset-inline-picker').forEach(p => p.classList.add('hidden'))
      if (!isOpen) picker.classList.remove('hidden')
    })
  })

  // Auto transcode checkboxes — auto-save on change
  document.querySelectorAll('.auto-transcode').forEach(cb => {
    cb.addEventListener('change', () => {
      const bluray = document.querySelector('.auto-transcode[data-dtype="1"]').checked
      const dvd    = document.querySelector('.auto-transcode[data-dtype="0"]').checked
      const uhd4k  = document.querySelector('.auto-transcode[data-dtype="2"]').checked
      setAutoEncode(bluray, dvd, uhd4k)
    })
  })

  // Presets switch: auto encode for every disc type at once.
  document.getElementById('pm-auto-encode-all')
    .addEventListener('change', (e) => {
      const on = e.target.checked
      setAutoEncode(on, on, on)
    })


  // Save presets dir
  document.getElementById('btn-save-presets-dir').addEventListener('click', async () => {
    const dir = document.getElementById('pm-presets-dir').value.trim()
    try {
      await go()?.UpdatePresetsDir(dir)
      state.config.hbPresetsDir = dir
      await refreshPresets()
      renderPresetManager()
      appendLog('Presets directory saved.')
    } catch (e) {
      appendLog('Error saving presets dir: ' + e)
    }
  })
}

function openSettingsModal() {
  const c = state.config
  document.getElementById('setting-raw-dir').value = c.rawDir || ''
  document.getElementById('setting-encoded-dir').value = c.encodedDir || ''
  document.getElementById('setting-drives').value = (c.drives || []).join('\n')
  document.getElementById('setting-hb-binary').value = c.hbBinary || ''
  document.getElementById('setting-hb-threads').value = c.hbThreads ?? 0
  if (c.maxCores) {
    document.getElementById('setting-hb-threads').max = c.maxCores
    document.getElementById('setting-hb-threads-label').textContent = `CPU cores for encoding (0 = all ${c.maxCores})`
  }
  document.getElementById('setting-bluray-audio').value = c.blurayAudio || ''
  document.getElementById('setting-bluray-sub').value = c.bluraySubtitle || ''
  document.getElementById('setting-dvd-audio').value = c.dvdAudio || ''
  document.getElementById('setting-dvd-sub').value = c.dvdSubtitle || ''
  document.getElementById('setting-uhd4k-audio').value = c.uhd4kAudio || ''
  document.getElementById('setting-uhd4k-sub').value = c.uhd4kSubtitle || ''
  document.getElementById('setting-mkv-binary').value = c.mkvBinary || ''
  document.getElementById('setting-movie-min').value = c.movieMinMins ?? 60
  document.getElementById('setting-episode-min').value = c.episodeMinMins ?? 18
  document.getElementById('setting-size-tolerance').value = c.sizeTolerance ?? 0.1
  document.getElementById('setting-discord').value = c.discordWebhook || ''
  document.getElementById('setting-ntfy-url').value = c.ntfyURL || ''
  document.getElementById('setting-tmdb-enabled').checked = c.tmdbEnabled || false
  document.getElementById('setting-tmdb-key').value = c.tmdbAPIKey || ''
  showModal('modal-settings')
}

// ---- Init ----

async function init() {
  setupControls()

  // Wait for Wails runtime to be ready
  const waitForRuntime = () => new Promise(resolve => {
    if (window.runtime && window.go?.ui?.WailsApp) {
      resolve()
    } else {
      window.addEventListener('load', () => {
        let attempts = 0
        const check = setInterval(() => {
          attempts++
          if (window.runtime && window.go?.ui?.WailsApp) {
            clearInterval(check)
            resolve()
          } else if (attempts > 50) {
            clearInterval(check)
            resolve() // give up waiting, try anyway
          }
        }, 100)
      }, { once: true })
    }
  })

  await waitForRuntime()
  setupEvents()

  // Load initial state
  try {
    state.config = await go()?.GetConfig() || {}
    state.queue = await go()?.GetQueueItems() || []
    state.rips = await go()?.GetRippedMovies() || []
    renderQueue()
    refreshWorkers()
    setInterval(refreshWorkers, 15000)
    checkSetup()
    renderAutoEncode()
    if (!(await go()?.HasKeyDB())) {
      showKeyDBBanner('No MakeMKV key file (KEYDB.cfg). 4K UHD discs ' +
        'cannot be decrypted without one: add it before inserting a 4K disc.')
    }
  } catch (e) {
    // Not ready yet — events will update state
  }
  // Show every configured drive, not only ones that have seen a disc.
  for (const drive of state.config.drives || []) {
    getDriveCard(drive)
  }

  renderDrives()
  appendLog('mkvauto started.')
}

// Start when DOM is ready
if (document.readyState === 'loading') {
  document.addEventListener('DOMContentLoaded', init)
} else {
  init()
}
