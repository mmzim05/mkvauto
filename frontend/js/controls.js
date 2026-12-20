// controls.js: buttons and keys of the page.

import { cardAction, editCard } from './actions.js';
import {
  refreshArchiveMovies,
  renderBoard,
  saveView,
  setupQueueDrag,
  view
} from './board.js';
import {
  openExternal,
  openLicenseModal,
  openPresetManager,
  refreshPresets,
  renderPresetManager,
  uploadKeyDB
} from './dialogs.js';
import { setWhenDone, updateAction } from './header.js';
import { appendLog, renderLogs } from './logs.js';
import { hideModal, setupPromptHold } from './modal.js';
import {
  ARTWORK_PAGE,
  answerRipExists,
  answerSendExists,
  closeMovieSelection,
  renderArtworkOptions,
  renderTitleList,
  searchTMDB
} from './movies.js';
import { refreshQueue, refreshRips } from './queue.js';
import { setupQuality } from './quality.js';
import { setupReport } from './report.js';
import {
  openSettingsModal,
  setupSettingsTabs,
  setupVisionControls,
  subtitleLanguages,
  tuningForm,
  visionForm
} from './settings.js';
import { checkSetup } from './setup.js';
import { go, state } from './state.js';
import { refreshArchiveStatus, setupTargetSettings } from './target.js';
import { byID } from './util.js';
import {
  openWorkerDialog,
  setAutoEncodeAll,
  setupCopyButtons,
  setupWorkerSettings
} from './workers.js';

// ---- Wiring UI controls ----
// Reload, fullscreen and Escape keys.
export function setupPageKeys() {
  // F5 / Ctrl+R reload the page in the desktop window too, which picks up
  // page changes when the files come from MKVAUTO_WEB_DIR.
  window.addEventListener('keydown', e => {
    if (e.key === 'F5' || ((e.ctrlKey || e.metaKey) && e.key === 'r')) {
      e.preventDefault();
      location.reload();
    }
    // The desktop window has no browser chrome of its own; a browser tab
    // keeps its own F11.
    if (e.key === 'F11' && window.runtime?.WindowIsFullscreen) {
      e.preventDefault();
      toggleFullscreen();
    }
    if (e.key === 'Escape') {
      closeMovieSelection();
    }
  });

  // Title list uses pointerdown on each item directly — no delegation needed
}
// toggleFullscreen puts the desktop window into fullscreen, or back.
async function toggleFullscreen() {
  const { WindowIsFullscreen, WindowFullscreen, WindowUnfullscreen } =
    window.runtime;
  if (await WindowIsFullscreen()) {
    WindowUnfullscreen();
  } else {
    WindowFullscreen();
  }
}
// The header, the card icons and the log dialog.
export function setupHeaderControls() {
  setupReport();
  setupQuality();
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
export function setupBoardView() {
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
export function setupPageControls() {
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
export function setupMovieDialogs() {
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
        state.artworkRev++;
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
export function setupLicenseDialogs() {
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
export function setupSettingsDialog() {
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
          ) || 10) / 100,
        clipsDir: document.getElementById('setting-clips-dir').value.trim(),
        tunePipeline: document.getElementById('setting-tune-pipeline').checked,
        tuneParallel: document.getElementById('setting-tune-parallel').checked,
        tunePreset: document.getElementById('setting-tune-preset').value,
        ...tuningForm()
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
          tuningTolerance: s.tuningTolerance,
          clipsDir: s.clipsDir,
          tunePipeline: s.tunePipeline,
          tuneParallel: s.tuneParallel,
          tunePreset: s.tunePreset,
          ...tuningForm()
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
export function setupPresetManager() {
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
export function setupControls() {
  setupPageKeys();
  setupHeaderControls();
  setupBoardView();
  setupPageControls();
  setupMovieDialogs();
  setupLicenseDialogs();
  setupSettingsDialog();
  setupPresetManager();
}
