// header.js: the update button and When all done.

import { go } from './state.js';
import { escapeHTML, onThisComputer } from './util.js';
import { renderWorkers } from './workers.js';

// The update card in the header, left of Settings: names the next version
// and offers to download it, then restarts once running rips and settings
// detections are done; encodes go on through the restart. A system
// package or a source checkout only says a release is out and opens its
// page.
export let updateState = {};
export function renderUpdate(update = {}) {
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
export async function updateAction() {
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
export let powerTimer = null;
export function startPowerCountdown(action, seconds) {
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
export function stopPowerCountdown() {
  clearInterval(powerTimer);
  document.getElementById('power-pending').hidden = true;
  document.getElementById('btn-power-cancel').hidden = true;
}
// showWhenDone shows the chosen power action.
export function showWhenDone(action = '') {
  document.getElementById('when-done').value = action || '';
}
export async function setWhenDone(action) {
  try {
    await go()?.SetWhenDone(action);
  } catch (e) {
    alert('Could not set the power option: ' + e);
  }
}
