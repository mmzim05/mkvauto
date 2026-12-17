// target.js: the target drive card, its folder browser and storage.

import {
  morphChildren,
  refreshArchiveMovies,
  scheduleBoard,
  view
} from './board.js';
import { infoTip, workerIcon } from './icons.js';
import { hideModal, showModal } from './modal.js';
import { TASK_NAMES, renderRipCard } from './queue.js';
import { go, state } from './state.js';
import { byID, formatBytes, isNetworkPath } from './util.js';
import { usageBar } from './workers.js';

// ---- Target drive card: settings, space and the upload ----
// netCard holds the card's parts; it is built once so typing in its
// settings is never interrupted by an update.
export let netCard = null;
export function createNetworkCard() {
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
export function openTargetSettings() {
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
export let probeSeq = 0;
export let probeTimer = 0;
// probeLogin asks a typed network address's server, after a pause in
// typing, whether it wants a login, and shows the login form if so.
export function probeLogin() {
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
export function showLogin(address, message) {
  byID('target-browser').hidden = false;
  byID('target-browse-error').textContent = '';
  askLogin(address, message);
}
export function setupTargetSettings() {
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
// loginFor is the address the login form logs in to.
export let loginFor = '';
// askLogin shows the login form for an address whose server wants one
// (an error starting "login needed:"); the domain is SMB's only.
export function askLogin(address, message) {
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
export async function logInFolder() {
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
export async function openFolderBrowser() {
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
export async function browseFolder(path) {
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
export function showFolders(list) {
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
export function folderButton(text, path, title, className = 'folder-item') {
  const button = document.createElement('button');
  button.type = 'button';
  button.className = className;
  button.textContent = text;
  button.title = title;
  button.addEventListener('click', () => browseFolder(path));
  return button;
}
export function renderNetworkCard() {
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
export async function refreshArchiveStatus() {
  try {
    showArchiveStatus((await go()?.GetArchiveStatus()) || { tasks: [] });
  } catch (e) {
    console.error('target drive:', e);
  }
}
export function showArchiveStatus(status) {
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
export async function refreshStorage() {
  try {
    state.storage = (await go()?.GetStorage()) || [];
  } catch (e) {
    console.error('storage:', e);
    return;
  }
  renderStorage();
}
// renderStorage draws the disk bars (no drive temperatures: not wanted).
export function renderStorage() {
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
