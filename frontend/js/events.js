// events.js: events from the backend.

import { refreshQuality } from './quality.js';
import { renderPauseAll } from './actions.js';
import { refreshArchiveMovies, view } from './board.js';
import { openLicenseModal, showKeyDBBanner } from './dialogs.js';
import { getDriveCard, renderDrives, resetDriveCard } from './drives.js';
import {
  renderUpdate,
  showWhenDone,
  startPowerCountdown,
  stopPowerCountdown
} from './header.js';
import { addLog, appendLog } from './logs.js';
import {
  countdown,
  hideModal,
  holdCountdown,
  startCountdown,
  stopCountdown
} from './modal.js';
import {
  openArtworkSelectModal,
  openRipExistsModal,
  openSendExistsModal,
  openTMDBSelectModal,
  openTitleSelectModal
} from './movies.js';
import {
  QUEUE_STATUSES,
  refreshQueue,
  refreshRips,
  renderQueue
} from './queue.js';
import { refreshVisionModel } from './settings.js';
import { rt, state } from './state.js';
import { refreshStorage, showArchiveStatus } from './target.js';
import { refreshWorkers } from './workers.js';

// ---- Event handlers from Go ----
// Listens for an event from the backend.
export const onEvent = (name, fn) => rt()?.EventsOn?.(name, fn);
// What happens to the discs in the drives and their rips.
export function setupDriveEvents() {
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
    ({ driveID, progress, currentTitle, totalTitles, titleName, extras }) => {
      const card = getDriveCard(driveID);
      card.state = 'ripping';
      card.progress = progress;
      card.currentTitle = currentTitle;
      card.totalTitles = totalTitles;
      card.titleName = titleName || card.titleName;
      card.extras = Boolean(extras);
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
export function setupWorkEvents() {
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
    refreshQuality();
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
export function setupPromptEvents() {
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
export function setupEvents() {
  setupDriveEvents();
  setupWorkEvents();
  setupPromptEvents();
}
