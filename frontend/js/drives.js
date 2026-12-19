// drives.js: drive cards and the recovery of a damaged disc.

import { scheduleBoard } from './board.js';
import { mediaCard } from './card.js';
import { appendLog } from './logs.js';
import { go, state } from './state.js';
import { timeLeft } from './util.js';

// ---- Drive card helpers ----

export function getDriveCard(driveID) {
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
      totalTitles: 0
    };
  }
  return state.drives[driveID];
}
// Puts a drive card back to waiting, keeping a short note (e.g.
// "Cancelled") until the next disc.
export function resetDriveCard(driveID, note = '') {
  Object.assign(getDriveCard(driveID), {
    state: 'waiting',
    discName: '',
    discType: '',
    movieTitle: '',
    titleName: '',
    extras: false,
    artwork: '',
    paused: false,
    errorText: '',
    statusText: note,
    progress: 0,
    currentTitle: 0,
    totalTitles: 0
  });
  renderDrives();
}
export const DRIVE_BADGES = {
  waiting: ['Waiting', 'badge-waiting'],
  'disc-type-select': ['Input', 'badge-input'],
  scanning: ['Scanning', 'badge-scanning'],
  ripping: ['Ripping', 'badge-ripping'],
  complete: ['Complete', 'badge-complete'],
  error: ['Error', 'badge-error']
};
// A drive that is scanning or ripping (ejecting it stops that).
export function busyDrive(d) {
  return ['ripping', 'scanning', 'disc-type-select'].includes(d.state);
}
// Drives, rips and encodes all live on one board (renderBoard).
export function renderDrives() {
  scheduleBoard();
}
export function driveCard(d) {
  const recovery = recoveryOf(d.id);
  if (recovery) return recoveryDriveCard(d, recovery);
  const [badge, badgeClass] =
    d.paused && d.state === 'ripping'
      ? ['Paused', 'badge-input']
      : DRIVE_BADGES[d.state] || [d.state, ''];
  const showProgress = d.state === 'ripping' || d.state === 'scanning';
  const actions = [];
  if (d.state === 'ripping') {
    actions.push(
      d.paused
        ? { name: 'resume', title: 'Resume rip' }
        : { name: 'pause', title: 'Pause rip' }
    );
  }
  if (['ripping', 'scanning', 'disc-type-select'].includes(d.state)) {
    actions.push({ name: 'stop', title: 'Stop rip and eject' });
  }
  if (d.state === 'error') {
    actions.push({ name: 'retry', title: 'Retry scan' });
    actions.push({ name: 'report', title: 'Report this problem' });
  }
  actions.push({
    name: 'eject',
    title: busyDrive(d) ? 'Stop and eject' : 'Eject'
  });
  actions.push({ name: 'logs', title: 'Logs' });
  const titleOf =
    d.totalTitles > 1 ? ` — Title ${d.currentTitle}/${d.totalTitles}` : '';
  const card = mediaCard({
    state: d.state,
    label: d.id,
    badge: d.extras && showProgress && !d.paused ? 'Ripping extras' : badge,
    badgeClass,
    // The TMDB movie, once settled, replaces the disc label as the title.
    title:
      (d.movieTitle || d.discName || '') +
      (d.discName && d.discType ? ' · ' + d.discType : ''),
    lines: [
      d.movieTitle && d.discName ? 'Disc: ' + d.discName : '',
      showProgress && d.titleName ? 'Title: ' + d.titleName : '',
      showProgress && d.extras
        ? 'Extras: the film is filed and queued for encoding'
        : '',
      d.statusText
    ],
    error: d.errorText,
    progress: showProgress ? d.progress : null,
    progressText:
      `${d.progress.toFixed(1)}%${titleOf}` +
      timeLeft(`${d.id}:${d.state}:${d.currentTitle}`, d.progress),
    artwork: d.artwork,
    actions,
    kind: 'drive',
    id: d.id
  });
  card.dataset.drive = d.id;
  return card;
}
// ---- Damaged discs: recovery (internal/rescue) ----

export const RECOVERY_PHASES = {
  key: 'Reading the disc key',
  image: 'Reading the disc',
  extract: 'Unpacking the image',
  locate: 'Finding the damage',
  rip: 'Ripping the clean parts',
  join: 'Joining the parts',
  report: 'Checking the joins'
};
// recoveryOf is the recovery a drive's card shows: the latest one that is
// not filed yet (a filed one is a movie, and shows on its own card).
export function recoveryOf(device) {
  return state.recoveries.findLast(
    r => r.device === device && r.status !== 'filed'
  );
}
// offeredText is what a damaged disc's card says, with why the automatic
// recovery did not start when it did not.
export function offeredText(recovery) {
  const text =
    `The disc could not be read (${recovery.read_errors} read errors). ` +
    'Recover what can be read?';
  return recovery.error
    ? `${text} Automatic recovery did not start: ${recovery.error}`
    : text;
}
// recoveryDriveCard is a drive card whose disc is being recovered, or can
// be: it offers the recovery, shows its progress, or says why it failed.
export function recoveryDriveCard(d, recovery) {
  const running = recovery.status === 'running';
  const offered = recovery.status === 'offered';
  const actions = [];
  if (offered) {
    actions.push({
      name: 'recover',
      title: 'Recover the film from this disc (reads it with ddrescue)'
    });
  } else if (running) {
    actions.push({
      name: 'cancel-recovery',
      icon: 'stop',
      title: 'Stop the recovery (it can be resumed)'
    });
  } else {
    actions.push({
      name: 'retry-recovery',
      icon: 'retry',
      title: 'Start the recovery again (the disc must be in the drive)'
    });
    actions.push({
      name: 'delete-recovery',
      icon: 'delete',
      title: 'Delete the recovery files'
    });
  }
  if (!running) actions.push({ name: 'eject', title: 'Eject' });
  if (!running && !offered) {
    actions.push({ name: 'report', title: 'Report this problem' });
  }
  actions.push({ name: 'logs', title: 'Logs' });
  const pct = (recovery.fraction * 100).toFixed(1);
  const read =
    recovery.phase === 'image'
      ? ` · ${recovery.rescued.toFixed(1)}% of the disc read`
      : '';
  const card = mediaCard({
    state: running ? 'ripping' : 'error',
    label: d.id,
    badge: offered
      ? 'Damaged'
      : running
        ? 'Recovering'
        : recovery.status === 'cancelled'
          ? 'Cancelled'
          : 'Failed',
    badgeClass: running ? 'badge-ripping' : 'badge-error',
    title: recovery.movie_title || recovery.disc_name,
    error: offered ? offeredText(recovery) : recovery.error,
    progress: running ? recovery.fraction * 100 : null,
    progressText: `${RECOVERY_PHASES[recovery.phase] || 'Starting'} ${pct}%` + read,
    artwork: d.artwork,
    actions,
    kind: 'drive',
    id: d.id
  });
  card.dataset.drive = d.id;
  return card;
}
export async function refreshRecoveries() {
  try {
    state.recoveries = (await go()?.GetRecoveries()) || [];
    renderDrives();
  } catch (e) {
    appendLog('Could not load the recoveries: ' + e, '', 'error');
  }
}
