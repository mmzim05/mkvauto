// mkvauto Wails frontend
// Bound Go methods: window.go.ui.WailsApp.*
// Events from Go: via window.runtime.EventsOn

const go = () => window.go?.ui?.WailsApp
const rt = () => window.runtime

// ---- State ----

const state = {
  drives: {},           // driveID -> DriveCard state
  queue: [],            // array of QueueItem
  logs: [],             // log lines
  logsVisible: true,
  encodeRunning: false,
  encodePaused: false,
  // disc type modal
  pendingDiscDrive: null,
  pendingTranscode: null,
  // title select modal
  pendingTitleDrive: null,
  pendingTitles: [],
  // preset manager
  presets: { custom: [], builtin: [] },
  presetAssignTarget: null, // discType int being assigned
  config: {},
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

// ---- Render functions ----

function renderDrives() {
  const grid = document.getElementById('drives-grid')
  grid.innerHTML = ''
  const drives = Object.values(state.drives)
  if (drives.length === 0) {
    grid.innerHTML = '<span style="color:var(--text-dim);font-size:12px">No drives configured.</span>'
    return
  }
  drives.forEach(d => {
    const card = document.createElement('div')
    card.className = `drive-card state-${d.state}`
    card.dataset.drive = d.id

    const shortID = d.id.replace('/dev/', '')
    const badgeClass = {
      waiting: 'badge-waiting',
      'disc-type-select': 'badge-input',
      scanning: 'badge-scanning',
      ripping: 'badge-ripping',
      complete: 'badge-complete',
      error: 'badge-error',
    }[d.state] || 'badge-waiting'

    const badgeLabel = {
      waiting: 'Waiting',
      'disc-type-select': 'Input',
      scanning: 'Scanning',
      ripping: 'Ripping',
      complete: 'Complete',
      error: 'Error',
    }[d.state] || d.state

    const showProgress = d.state === 'ripping' || d.state === 'scanning'
    const showCancel = d.state !== 'waiting' && d.state !== 'complete'

    card.innerHTML = `
      <div class="drive-id">${d.id}</div>
      <span class="drive-status-badge ${badgeClass}">${badgeLabel}</span>
      ${d.discName ? `<div class="drive-disc-name">${d.discName}${d.discType ? ' · ' + d.discType : ''}</div>` : ''}
      ${d.statusText ? `<div class="drive-status-text">${d.statusText}</div>` : ''}
      ${d.errorText ? `<div class="drive-error-text">${d.errorText}</div>` : ''}
      ${showProgress ? `
        <div class="progress-bar-track"><div class="progress-bar-fill" style="width:${d.progress}%"></div></div>
        <div class="drive-progress-text">${d.progress.toFixed(1)}%${d.totalTitles > 1 ? ` — Title ${d.currentTitle}/${d.totalTitles}` : ''}</div>
      ` : ''}
      ${showCancel ? `<button class="drive-cancel-btn" data-drive="${d.id}">Cancel</button>` : ''}
    `
    grid.appendChild(card)
  })
}

function renderQueue() {
  const list = document.getElementById('queue-list')
  const title = document.getElementById('queue-title')
  list.innerHTML = ''

  const items = state.queue
  title.textContent = `ENCODING QUEUE (${items.length})`

  if (items.length === 0) {
    list.innerHTML = '<div style="color:var(--text-dim);font-size:12px;padding:6px 0">Queue is empty.</div>'
    return
  }

  items.forEach(item => {
    const el = document.createElement('div')
    const statusIcons = { queued: '⏸', encoding: '▶', completed: '✓', failed: '✗', paused: '⏸' }
    const icon = statusIcons[item.Status] || '⏸'
    const isEncoding = item.Status === 'encoding'
    const isCompleted = item.Status === 'completed'
    const isFailed = item.Status === 'failed'
    el.className = `queue-item${isEncoding ? ' encoding' : ''}${isCompleted ? ' completed' : ''}${isFailed ? ' failed' : ''}`

    const discTypeStr = item.DiscType === 1 ? 'BluRay' : item.DiscType === 2 ? '4K UHD' : 'DVD'
    const name = item.TitleName || item.DiscName || 'Unknown'

    if (isEncoding) {
      el.innerHTML = `
        <div class="encode-top">
          <span class="queue-item-icon">${icon}</span>
          <span class="queue-item-name">${name}</span>
          <span class="queue-item-type">${discTypeStr}/AV1</span>
        </div>
        <div class="encode-progress-row">
          <div class="encode-progress-track"><div class="encode-progress-fill" style="width:${item.Progress || 0}%"></div></div>
          <div class="encode-progress-text">${(item.Progress || 0).toFixed(1)}%</div>
        </div>
      `
    } else {
      const errorSuffix = isFailed && item.Error ? ` — ${item.Error.substring(0, 50)}` : ''
      el.innerHTML = `
        <span class="queue-item-icon">${icon}</span>
        <span class="queue-item-name">${name}${errorSuffix}</span>
        <span class="queue-item-type">${discTypeStr}</span>
      `
    }

    list.appendChild(el)
  })

  // Update pause button label
  const pauseBtn = document.getElementById('btn-pause-resume')
  if (pauseBtn) {
    const isEncoding = items.some(i => i.Status === 'encoding')
    const isPaused = items.some(i => i.Status === 'paused')
    pauseBtn.textContent = isPaused ? 'Resume' : 'Pause'
    state.encodeRunning = isEncoding
    state.encodePaused = isPaused
  }
}

function appendLog(line) {
  state.logs.push(line)
  if (state.logs.length > 500) state.logs.shift()

  const output = document.getElementById('log-output')
  const div = document.createElement('div')
  div.className = 'log-line'
  div.textContent = new Date().toLocaleTimeString() + ' ' + line
  output.appendChild(div)

  // Auto-scroll if near bottom
  if (output.scrollHeight - output.scrollTop - output.clientHeight < 40) {
    output.scrollTop = output.scrollHeight
  }
}

// ---- Modals ----

function showModal(id) {
  document.getElementById('modal-overlay').classList.remove('hidden')
  document.querySelectorAll('.modal').forEach(m => m.classList.add('hidden'))
  document.getElementById(id).classList.remove('hidden')
}

function hideModal() {
  document.getElementById('modal-overlay').classList.add('hidden')
  document.querySelectorAll('.modal').forEach(m => m.classList.add('hidden'))
}

// Disc type modal
function openDiscTypeModal(driveID) {
  state.pendingDiscDrive = driveID
  state.pendingTranscode = null
  document.getElementById('disc-type-drive').textContent = `Drive: ${driveID}`
  document.getElementById('disc-type-step2').classList.add('hidden')
  document.querySelectorAll('.disc-type-btn').forEach(b => b.classList.remove('active'))
  showModal('modal-disc-type')
}

function submitDiscType(discType) {
  const transcode = state.pendingTranscode !== false
  go()?.SubmitDiscType(discType, transcode)
  hideModal()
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
    item.dataset.idx = idx
    item.innerHTML = `
      <input type="checkbox" ${t.selected ? 'checked' : ''}>
      <span class="title-item-name">${t.name || 'Title ' + t.id}</span>
      <span class="title-item-meta">${t.duration} · ${t.size}</span>
    `
    list.appendChild(item)
  })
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
  await refreshPresets()
  renderPresetManager()
  showModal('modal-presets')
}

async function refreshPresets() {
  try {
    state.presets = await go()?.GetPresets()
    const cfg = await go()?.GetConfig()
    if (cfg) state.config = cfg
  } catch (e) {
    appendLog('Error loading presets: ' + e)
  }
}

function renderPresetManager() {
  // Update assignment table
  const rows = document.querySelectorAll('#preset-table tbody tr')
  rows.forEach(row => {
    const dtype = parseInt(row.dataset.dtype)
    const nameCell = row.querySelector('.preset-name')
    const cfg = state.config
    let name = '—'
    if (dtype === 1 && cfg.blurayPreset) name = cfg.blurayPreset
    else if (dtype === 0 && cfg.dvdPreset) name = cfg.dvdPreset
    else if (dtype === 2 && cfg.uhd4kPreset) name = cfg.uhd4kPreset
    nameCell.textContent = name
  })

  // Render installed presets
  const list = document.getElementById('preset-list')
  list.innerHTML = ''
  ;(state.presets.custom || []).forEach(p => {
    const el = document.createElement('div')
    el.className = 'preset-entry'
    el.innerHTML = `<span>${p.name}</span><button class="btn-delete-preset" data-file="${p.file}">Delete</button>`
    el.querySelector('.btn-delete-preset').addEventListener('click', async () => {
      await go()?.DeletePreset(p.file)
      await refreshPresets()
      renderPresetManager()
    })
    list.appendChild(el)
  })
  if ((state.presets.custom || []).length === 0) {
    list.innerHTML = '<div style="color:var(--text-dim);font-size:11px">No installed presets.</div>'
  }
}

function openPresetPicker(dtype) {
  state.presetAssignTarget = dtype
  const dtypeNames = { 0: 'DVD', 1: 'Blu-ray', 2: '4K UHD' }
  document.getElementById('preset-picker-title').textContent = `Assign Preset — ${dtypeNames[dtype] || dtype}`

  const pickerList = document.getElementById('preset-picker-list')
  pickerList.innerHTML = ''

  const allPresets = [
    { name: '[Clear assignment]', file: '', builtin: false },
    ...(state.presets.custom || []).map(p => ({ name: p.name, file: p.file, builtin: false })),
    ...(state.presets.builtin || []).map(p => ({ name: p.name + ' (built-in)', file: '', name2: p.name, builtin: true })),
  ]

  allPresets.forEach(p => {
    const el = document.createElement('div')
    el.className = 'picker-item'
    el.textContent = p.name
    el.addEventListener('click', () => {
      const file = p.file || ''
      const name = p.builtin ? (p.name2 || p.name) : ''
      go()?.AssignPreset(state.presetAssignTarget, file, name)
      document.getElementById('preset-picker').classList.add('hidden')
      document.getElementById('preset-assignments').classList.remove('hidden')
      document.getElementById('preset-list-section').classList.remove('hidden')
    })
    pickerList.appendChild(el)
  })

  document.getElementById('preset-assignments').classList.add('hidden')
  document.getElementById('preset-list-section').classList.add('hidden')
  document.getElementById('preset-picker').classList.remove('hidden')
}

// ---- Event handlers from Go ----

function setupEvents() {
  const on = (name, fn) => rt()?.EventsOn?.(name, fn)

  on('disc:detected', ({ driveID }) => {
    getDriveCard(driveID)
    renderDrives()
  })

  on('disc:inserted', ({ driveID }) => {
    const card = getDriveCard(driveID)
    card.state = 'disc-type-select'
    card.statusText = 'Waiting for disc type...'
    renderDrives()
    openDiscTypeModal(driveID)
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
    renderDrives()
  })

  on('title:select', ({ driveID, titles }) => {
    const card = getDriveCard(driveID)
    card.state = 'disc-type-select'
    renderDrives()
    openTitleSelectModal(driveID, titles)
  })

  on('rip:progress', ({ driveID, progress, currentTitle, totalTitles }) => {
    const card = getDriveCard(driveID)
    card.state = 'ripping'
    card.progress = progress
    card.currentTitle = currentTitle
    card.totalTitles = totalTitles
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

  on('encode:progress', ({ itemID, progress }) => {
    const item = state.queue.find(i => i.ID === itemID)
    if (item) {
      item.Progress = progress
      item.Status = 'encoding'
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

  on('log', ({ line }) => {
    appendLog(line)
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

// ---- Wiring UI controls ----

function setupControls() {
  // Drive card cancel — delegated so it works on freshly-rendered cards
  document.getElementById('drives-grid').addEventListener('click', (e) => {
    const btn = e.target.closest('.drive-cancel-btn')
    if (btn) go()?.CancelRip(btn.dataset.drive)
  })

  // Title list — delegated so items are clickable immediately after render
  const titleList = document.getElementById('title-list')
  titleList.addEventListener('click', (e) => {
    if (e.target.tagName === 'INPUT') return
    const item = e.target.closest('.title-item')
    if (!item) return
    const idx = parseInt(item.dataset.idx)
    if (!isNaN(idx)) {
      state.pendingTitles[idx].selected = !state.pendingTitles[idx].selected
      renderTitleList()
    }
  })
  titleList.addEventListener('change', (e) => {
    if (e.target.tagName !== 'INPUT') return
    const item = e.target.closest('.title-item')
    if (!item) return
    const idx = parseInt(item.dataset.idx)
    if (!isNaN(idx)) {
      state.pendingTitles[idx].selected = e.target.checked
      renderTitleList()
    }
  })

  // Header buttons
  document.getElementById('btn-scan').addEventListener('click', () => go()?.ScanForMissing())
  document.getElementById('btn-settings').addEventListener('click', openSettingsModal)
  document.getElementById('btn-presets').addEventListener('click', openPresetManager)
  document.getElementById('btn-license').addEventListener('click', () => openLicenseModal(false))

  // Queue buttons
  document.getElementById('btn-pause-resume').addEventListener('click', () => {
    if (state.encodePaused) {
      go()?.ResumeEncode()
    } else {
      go()?.PauseEncode()
    }
  })
  document.getElementById('btn-stop').addEventListener('click', () => go()?.StopEncode())
  document.getElementById('btn-delete').addEventListener('click', () => go()?.DeleteEncode())
  document.getElementById('btn-clear').addEventListener('click', async () => {
    await go()?.ClearCompleted()
    refreshQueue()
  })
  document.getElementById('btn-retry').addEventListener('click', async () => {
    await go()?.RetryFailed()
    refreshQueue()
  })

  // Log toggle
  document.getElementById('btn-toggle-log').addEventListener('click', () => {
    const output = document.getElementById('log-output')
    const btn = document.getElementById('btn-toggle-log')
    state.logsVisible = !state.logsVisible
    output.classList.toggle('hidden', !state.logsVisible)
    btn.textContent = state.logsVisible ? 'Hide' : 'Show'
  })

  // Disc type modal
  document.getElementById('btn-transcode-yes').addEventListener('click', () => {
    state.pendingTranscode = true
    document.getElementById('disc-type-step2').classList.remove('hidden')
  })
  document.getElementById('btn-transcode-no').addEventListener('click', () => {
    state.pendingTranscode = false
    // Default to BluRay when rip-only
    submitDiscType(1)
  })
  document.querySelectorAll('.disc-type-btn').forEach(btn => {
    btn.addEventListener('click', () => {
      const dt = parseInt(btn.dataset.type)
      submitDiscType(dt)
    })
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
      hbPresetsDir:    document.getElementById('setting-hb-presets-dir').value.trim(),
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
      skipBluray:      document.getElementById('setting-skip-bluray').checked,
      skipDVD:         document.getElementById('setting-skip-dvd').checked,
      skipUHD4K:       document.getElementById('setting-skip-uhd4k').checked,
      skipPrompt:      document.getElementById('setting-skip-prompt').checked,
      defaultTranscode: document.getElementById('setting-default-transcode').checked,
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
        hbBinary: s.hbBinary, hbPresetsDir: s.hbPresetsDir, hbThreads: s.hbThreads,
        blurayAudio: s.blurayAudio.join(', '), bluraySubtitle: s.bluraySubtitle.join(', '),
        dvdAudio: s.dvdAudio.join(', '), dvdSubtitle: s.dvdSubtitle.join(', '),
        uhd4kAudio: s.uhd4kAudio.join(', '), uhd4kSubtitle: s.uhd4kSubtitle.join(', '),
        mkvBinary: s.mkvBinary, movieMinMins: s.movieMinMins, episodeMinMins: s.episodeMinMins,
        sizeTolerance: s.sizeTolerance, skipBluray: s.skipBluray, skipDVD: s.skipDVD,
        skipUHD4K: s.skipUHD4K, skipPrompt: s.skipPrompt, defaultTranscode: s.defaultTranscode,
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
  document.querySelectorAll('.btn-assign').forEach(btn => {
    const dtype = parseInt(btn.closest('tr').dataset.dtype)
    btn.addEventListener('click', () => openPresetPicker(dtype))
  })
  document.getElementById('btn-cancel-assign').addEventListener('click', () => {
    document.getElementById('preset-picker').classList.add('hidden')
    document.getElementById('preset-assignments').classList.remove('hidden')
    document.getElementById('preset-list-section').classList.remove('hidden')
  })
  document.getElementById('btn-install-preset').addEventListener('click', async () => {
    const path = document.getElementById('preset-install-path').value.trim()
    if (!path) return
    try {
      await go()?.InstallPreset(path)
      document.getElementById('preset-install-path').value = ''
      await refreshPresets()
      renderPresetManager()
      appendLog('Preset installed.')
    } catch (e) {
      appendLog('Install preset error: ' + e)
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
  document.getElementById('setting-hb-presets-dir').value = c.hbPresetsDir || ''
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
  document.getElementById('setting-skip-bluray').checked = c.skipBluray || false
  document.getElementById('setting-skip-dvd').checked = c.skipDVD || false
  document.getElementById('setting-skip-uhd4k').checked = c.skipUHD4K || false
  document.getElementById('setting-skip-prompt').checked = c.skipPrompt || false
  document.getElementById('setting-default-transcode').checked = c.defaultTranscode || false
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
    state.queue = await go()?.GetQueueItems() || {}
    renderQueue()
  } catch (e) {
    // Not ready yet — events will update state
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
