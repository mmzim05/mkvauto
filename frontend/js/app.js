// mkvauto page: loads the state and starts every part. The parts are
// the other modules of this folder.

import { refreshArchiveMovies, view } from './board.js';
import { setupControls } from './controls.js';
import { showKeyDBBanner } from './dialogs.js';
import { getDriveCard, refreshRecoveries, renderDrives } from './drives.js';
import { setupEvents } from './events.js';
import { renderUpdate, showWhenDone } from './header.js';
import { appendLog } from './logs.js';
import { renderQueue } from './queue.js';
import { checkSetup } from './setup.js';
import { go, state } from './state.js';
import { refreshArchiveStatus, refreshStorage } from './target.js';
import { refreshStats, refreshWorkers } from './workers.js';

// ---- Init ----

export async function init() {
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
