// dialogs.js: the key database, license and preset manager dialogs.

import { appendLog } from './logs.js';
import { showModal } from './modal.js';
import { go, rt, state } from './state.js';

// MakeMKV key file banner. 4K UHD discs need their AACS 2.0 key from a
// KEYDB.cfg; without one their scan fails with "volume key is unknown".
// Upload limit before base64 (the headless call limit is 64 MB). A full
// keydb.cfg is larger, so the zip it is distributed in is accepted too.
export const MAX_KEYDB_UPLOAD_BYTES = 45 * 1024 * 1024;
export function showKeyDBBanner(message, sourceURL = '') {
  document.getElementById('keydb-message').textContent = message;
  if (sourceURL) {
    document.getElementById('keydb-source').href = sourceURL;
  }
  document.getElementById('keydb-banner').classList.remove('hidden');
}
// Opens a link in the system browser (desktop) or a new tab (web).
export function openExternal(url) {
  if (rt()?.BrowserOpenURL) {
    rt().BrowserOpenURL(url);
  } else {
    window.open(url, '_blank', 'noopener');
  }
}
export function hideKeyDBBanner() {
  document.getElementById('keydb-banner').classList.add('hidden');
}
export function uploadKeyDB(file) {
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
export function openLicenseModal(mandatory) {
  document.getElementById('license-input').value = '';
  const cancelBtn = document.getElementById('btn-cancel-license');
  cancelBtn.style.display = mandatory ? 'none' : '';
  showModal('modal-license');
}
// Preset manager
export async function openPresetManager() {
  document
    .querySelectorAll('.preset-inline-picker')
    .forEach(p => p.classList.add('hidden'));
  await refreshPresets();
  renderPresetManager();
  showModal('modal-presets');
}
export async function refreshPresets() {
  try {
    const files = (await go()?.GetPresetFiles()) || [];
    state.presets.custom = files.map(f => ({ file: f, name: f }));
    const cfg = await go()?.GetConfig();
    if (cfg) state.config = cfg;
  } catch (e) {
    appendLog('Error loading presets: ' + e, '', 'error');
  }
}
export function renderPresetManager() {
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
export function selectPreset(dtype, filename) {
  go()?.AssignPreset(dtype, filename, '');
  if (dtype === 1) state.config.blurayPreset = filename;
  else if (dtype === 0) state.config.dvdPreset = filename;
  else if (dtype === 2) state.config.uhd4kPreset = filename;
  document
    .querySelectorAll('.preset-inline-picker')
    .forEach(p => p.classList.add('hidden'));
  renderPresetManager();
}
