// settings.js: the settings dialog.

import { appendLog } from './logs.js';
import { showModal } from './modal.js';
import { go, state } from './state.js';

// ---- Subtitle language: one choice for every disc type ----
// SUBTITLE_LANGUAGES are the choices, as ISO 639-2 codes (what HandBrake
// and the disc's track tags use).
export const SUBTITLE_LANGUAGES = [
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
export function showSubtitleLanguage(value) {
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
export function subtitleLanguages() {
  return document
    .getElementById('setting-subtitle-lang')
    .value.split(',')
    .map(x => x.trim())
    .filter(Boolean);
}
export function openSettingsModal() {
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
  renderTuningFields();
  fillTuning(c);
  showLedger();
  document.getElementById('setting-clips-dir').value = c.clipsDir || '';
  document.getElementById('setting-tune-pipeline').checked =
    c.tunePipeline ?? true;
  document.getElementById('setting-tune-parallel').checked =
    c.tuneParallel || false;
  document.getElementById('setting-tune-preset').value =
    c.tunePreset || 'balanced';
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
export function selectSettingsTab(name) {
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
export function setupSettingsTabs() {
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
export function visionForm() {
  return {
    subtitleOCR: document.getElementById('setting-subtitle-ocr').checked,
    vision: document.getElementById('setting-vision').value,
    visionURL: document.getElementById('setting-vision-url').value.trim(),
    visionModel: document.getElementById('setting-vision-model').value.trim(),
    visionAPIKey: document.getElementById('setting-vision-key').value.trim()
  };
}
// showVisionFields shows the fields of the chosen vision model.
export function showVisionFields() {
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
export function gigabytes(bytes) {
  return (bytes / 1e9).toFixed(1) + ' GB';
}
// refreshVisionModel shows whether the local model is downloaded, and
// how far a download is.
export async function refreshVisionModel() {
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
export function setupVisionControls() {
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

// ---- Encoder tuning: the loop's attempts, thresholds and saving goal ----
// Each field: its key in the settings, label, unit, how the stored value
// shows (scale: stored 0.02 is shown 2 with scale 100), the default, the
// range and what raising it does.
export const TUNING_FIELDS = [
  {
    key: 'tuningMinSaving', label: 'Minimum saving against the raw', unit: '%',
    scale: 100, def: 35, min: 0, max: 90, step: 1,
    hint: 'How much smaller than the raw rip the encode should be. A higher goal makes smaller files and pushes the quality down until a floor below stops it; films that save more already keep what they have.'
  },
  {
    key: 'tuningCapHours', label: 'Longest encode', unit: 'h',
    scale: 1, def: 6, min: 1, max: 24, step: 0.5,
    hint: 'No film may take longer than this to encode. The tuning times a short trial and takes a faster encoder preset when the projected time would pass it, and says so when even the fastest does.'
  },
  {
    key: 'tuningTargetHours', label: 'Target encode time', unit: 'h',
    scale: 1, def: 4, min: 1, max: 24, step: 0.5,
    hint: 'What an encode should take at most. The slowest encoder preset (the best compression) that fits is taken; films that cannot fit it fall back to the longest encode above.'
  },
  {
    key: 'tuningAttempts', label: 'Encoder tuning attempts', unit: '',
    scale: 1, def: 6, min: 1, max: 20, step: 1,
    hint: 'Most trial encodes the CRF search may spend. More attempts find the best CRF more exactly and take longer.'
  },
  {
    key: 'tuningVMAFMean', label: 'VMAF mean', unit: '',
    scale: 1, def: 96, min: 0, max: 100, step: 0.5,
    hint: 'The mean VMAF of the trial encodes against the film. Higher keeps more quality and makes bigger files.'
  },
  {
    key: 'tuningVMAFLow', label: 'VMAF 1% low', unit: '',
    scale: 1, def: 92, min: 0, max: 100, step: 0.5,
    hint: 'The VMAF of the worst 1% of frames: a floor against short blurry stretches. Higher means bigger files.'
  },
  {
    key: 'tuningCambiMargin', label: 'Banding margin (CAMBI)', unit: '',
    scale: 1, def: 0.5, min: 0, max: 10, step: 0.1,
    hint: 'How much more banding than the film itself the encode may show. Lower keeps gradients smoother and makes bigger files.'
  },
  {
    key: 'tuningDetailLoss', label: 'Detail loss limit', unit: '%',
    scale: 100, def: 2, min: 0.1, max: 50, step: 0.1,
    hint: 'How much of the fine detail the encode may lose. Lower keeps more detail and makes bigger files.'
  },
  {
    key: 'tuningSoftness', label: 'Softness limit', unit: '%',
    scale: 100, def: 10, min: 0.5, max: 100, step: 0.5,
    hint: 'How much of the picture\'s edge strength the encode may lose before it counts as blurry. Lower is sharper and makes bigger files.'
  }
];

// renderTuningFields builds the rows of TUNING_FIELDS in the dialog.
export function renderTuningFields() {
  const host = document.getElementById('tuning-fields');
  if (!host || host.childElementCount) return;
  for (const f of TUNING_FIELDS) {
    const row = document.createElement('div');
    row.className = 'setting-row';
    row.innerHTML =
      `<label class="setting-label" for="setting-${f.key}">${f.label}` +
      `${f.unit ? ` (${f.unit})` : ''}</label>` +
      `<input type="number" id="setting-${f.key}" class="setting-path" ` +
      `min="${f.min}" max="${f.max}" step="${f.step}" placeholder="${f.def}" ` +
      `title="${f.hint}">` +
      `<p class="setting-desc">${f.hint}</p>`;
    host.appendChild(row);
  }
  document
    .getElementById('btn-tuning-reset')
    .addEventListener('click', () => fillTuning({}));
}

// showLedger says how much the tuning's knowledge ledger holds: what it
// knows is bad is never tried again.
function showLedger() {
  const line = document.getElementById('tuning-ledger');
  go()
    ?.GetKnowledgeSummary?.()
    .then((k) => {
      if (!line || !k) return;
      line.textContent = `Knowledge ledger: ${k.findings} findings (${k.bad} known bad, never tried again; ${k.good} known good).`;
    })
    .catch(() => {});
}

// fillTuning shows the stored values (defaults for the unset ones).
export function fillTuning(config = {}) {
  for (const f of TUNING_FIELDS) {
    const stored = config[f.key];
    const shown = stored > 0 ? Math.round(stored * f.scale * 1000) / 1000 : f.def;
    document.getElementById(`setting-${f.key}`).value = shown;
  }
}

// tuningForm reads the values back, in their stored scale.
export function tuningForm() {
  const form = {};
  for (const f of TUNING_FIELDS) {
    const value = parseFloat(document.getElementById(`setting-${f.key}`).value);
    form[f.key] = (Number.isFinite(value) ? value : f.def) / f.scale;
  }
  return form;
}
