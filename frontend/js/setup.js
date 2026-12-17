// setup.js: the setup checks.

import { go } from './state.js';
import { escapeHTML } from './util.js';

// ---- Setup banner ----
// Shows what this machine still needs (programs, the sg module, drive
// access) with a Fix button where the app can do it itself.

export let setupBusy = false;
export let setupTimer = null;
export function renderSetup(checks, error = '') {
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
export async function checkSetup() {
  if (setupBusy) {
    return;
  }
  try {
    renderSetup((await go()?.SystemCheck()) || []);
  } catch (e) {
    /* the page is still starting */
  }
}
export async function fixSetup(id, button) {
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
