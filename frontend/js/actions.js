// actions.js: what the icons and clicks on a card do.

import { busyDrive, recoveryOf, renderDrives } from './drives.js';
import { openLogs } from './logs.js';
import { showModal } from './modal.js';
import { openEditModal } from './movies.js';
import { queueStatus } from './queue.js';
import { openQuality } from './quality.js';
import { openReport, subjectOf } from './report.js';
import { go, state } from './state.js';
import { copyText, onThisComputer } from './util.js';

export function editCard(kind, id) {
  if (!state.config.tmdbEnabled) {
    alert('Turn on TMDB in Settings to set movies and artwork.');
    return;
  }
  if (kind === 'drive') {
    const d = state.drives[id];
    if (!d || !['ripping', 'scanning', 'disc-type-select'].includes(d.state)) {
      return;
    }
    openEditModal(
      { kind: 'drive', id },
      `${id} · disc "${d.discName}" (ripping continues meanwhile)`,
      d.movieTitle || d.discName
    );
    return;
  }
  if (kind === 'archive') {
    const movie = state.archiveMovies.find(m => m.id === id);
    if (movie) {
      openEditModal(
        { kind: 'archive', id },
        `On the target drive: ${movie.id}`,
        movie.movie_title || movie.id
      );
    }
    return;
  }
  let rip = null;
  if (kind === 'rip') {
    rip = state.rips.find(r => r.id === id);
  } else if (kind === 'encode') {
    const item = state.queue.find(i => i.id === id);
    rip = item && state.rips.find(r => r.path === item.source_path);
  }
  if (!rip) {
    return;
  }
  openEditModal(
    { kind: 'rip', id: rip.id },
    `Ripped file: ${(rip.path || rip.encoded_path || rip.id)
      .split('/')
      .pop()}`,
    rip.movie_title || rip.disc_name
  );
}
export async function cardAction(kind, id, action) {
  try {
    if (action === 'logs') {
      return await showCardLogs(kind, id);
    }
    if (action === 'report') {
      return openReport(subjectOf(kind, id));
    }
    if (action === 'quality') {
      return openQuality(id);
    }
    if (action === 'folder') {
      return showLocation(kind, id);
    }
    if (kind === 'drive') {
      const d = state.drives[id];
      if (action === 'pause') await go()?.PauseRip(id);
      if (action === 'resume') await go()?.ResumeRip(id);
      if (action === 'stop') go()?.CancelRip(id);
      if (
        action === 'eject' &&
        (!busyDrive(d) || confirm(`${id} is busy. Stop it and eject the disc?`))
      ) {
        await go()?.EjectDrive(id);
      }
      const recovery = recoveryOf(id);
      if (action === 'recover') await go()?.StartRecovery(id);
      if (action === 'cancel-recovery') await go()?.CancelRecovery(recovery.id);
      if (action === 'retry-recovery') await go()?.RetryRecovery(recovery.id);
      if (
        action === 'delete-recovery' &&
        confirm(
          `Delete the recovery files of "${recovery.disc_name}"? ` +
            'This removes the disc image and the segment rips (the film ' +
            'in the library stays), so the disc must be read again to ' +
            'recover it.'
        )
      ) {
        await go()?.DeleteRecoveryFiles(recovery.id);
      }
      if (action === 'retry') {
        await go()?.RetryScan(id);
        Object.assign(d, {
          state: 'scanning',
          errorText: '',
          statusText: 'Retrying scan...'
        });
        renderDrives();
      }
    } else if (kind === 'encode') {
      if (action === 'pause') await go()?.PauseEncode();
      if (action === 'resume') await go()?.ResumeEncode();
      if (action === 'stop') await go()?.StopQueueItem(id);
      if (action === 'delete') await go()?.RemoveQueueItem(id);
      if (action === 'retry') await go()?.RetryQueueItem(id);
      if (action === 'hold') await go()?.SetQueueItemHeld(id, true);
      if (action === 'release') await go()?.SetQueueItemHeld(id, false);
    } else if (kind === 'rip') {
      const rip = state.rips.find(r => r.id === id);
      if (action === 'encode') await go()?.EncodeRip(id);
      if (action === 'send') await go()?.SendMovie(id);
      if (action === 'stop') await go()?.CancelMovieTask(id);
      if (
        action === 'clean' &&
        confirm(
          `Delete the raw rip of "${rip?.movie_title || id}"? ` +
            'The encode is checked first (length, and decoding at 5 spots ' +
            'from start to end); the raw stays if it does not check out.'
        )
      ) {
        await go()?.CleanRaw(id);
      }
      if (
        action === 'delete' &&
        confirm(
          `Delete "${
            rip?.movie_title || id
          }" from disk? This removes its folder: the raw rip, the encode, ` +
            'extras and artwork.'
        )
      ) {
        await go()?.DeleteMovie(id);
      }
    }
  } catch (e) {
    alert(e);
  }
}
// showLocation takes the user to a movie's files. On the computer running
// mkvauto it opens the folder in the file manager. Elsewhere that folder is
// out of reach, so it shows the paths and copies the folder's to the
// clipboard.
export function showLocation(kind, id) {
  let rip;
  if (kind === 'rip') {
    rip = state.rips.find(r => r.id === id);
  } else {
    const item = state.queue.find(i => i.id === id);
    rip = state.rips.find(r => r.path === item?.source_path);
    if (!rip && item) {
      const done = queueStatus(item) === 'completed';
      rip = {
        path: item.source_path,
        encoded_path: done ? item.dest_path : '',
        movie_title: item.movie_title || item.title_name
      };
    }
  }
  if (!rip) return;
  const folder = rip.path.slice(0, rip.path.lastIndexOf('/'));
  const note = document.getElementById('location-note');
  if (onThisComputer() && rip.id) {
    go()
      ?.OpenMovieFolder(rip.id)
      .catch(e => {
        note.textContent = 'Could not open the folder: ' + e;
        fillLocation(rip, folder);
      });
    return;
  }
  // Copy now, while the click still counts as the user's: browsers only
  // allow the fallback copy inside a user action.
  copyText(folder);
  note.textContent =
    'This computer is not the one running mkvauto; ' +
    'the folder path is copied to the clipboard.';
  fillLocation(rip, folder);
}
// fillLocation shows the location dialog with a movie's paths.
export function fillLocation(rip, folder) {
  document.getElementById('location-title').textContent =
    rip.movie_title || rip.id || 'File location';
  document.getElementById('location-folder').textContent = folder;
  document.getElementById('location-raw').textContent = rip.path;
  document.getElementById('location-encoded').textContent =
    rip.encoded_path || '';
  document.getElementById('location-encoded-block').hidden = !rip.encoded_path;
  const open = document.getElementById('btn-open-folder');
  // Opening a folder only helps on the computer whose file manager opens.
  open.hidden = !rip.id || !onThisComputer();
  open.onclick = async () => {
    try {
      await go()?.OpenMovieFolder(rip.id);
    } catch (e) {
      alert('Could not open the folder: ' + e);
    }
  };
  showModal('modal-location');
}
export async function showCardLogs(kind, id) {
  if (kind === 'drive') {
    openLogs(`Logs · ${id}`, (await go()?.GetLogs(id)) || [], id);
  } else if (kind === 'encode') {
    const item = state.queue.find(i => i.id === id);
    const source = 'encode:' + id;
    openLogs(
      `Encode logs · ${item?.movie_title || item?.title_name || id}`,
      (await go()?.GetLogs(source)) || [],
      source
    );
  } else if (kind === 'rip') {
    openLogs(`Rip log · ${id}`, (await go()?.GetMovieLog(id)) || [], '', false);
  }
}
export function renderPauseAll() {
  const btn = document.getElementById('btn-pause-all');
  btn.textContent = state.allPaused ? 'Resume all' : 'Pause all';
  btn.title = state.allPaused
    ? 'Resume every rip and encode'
    : 'Pause every rip and encode';
  btn.classList.toggle('paused', state.allPaused);
}
// The dialogs' red button cancels a rip, or only closes when editing an
// earlier rip.
export function setCancelRipLabels(label) {
  document.querySelectorAll('.btn-cancel-rip').forEach(btn => {
    btn.textContent = label;
  });
}
