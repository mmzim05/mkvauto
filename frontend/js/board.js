// board.js: the movie board, its views, sorting and drag and drop.

import { mediaCard } from './card.js';
import { busyDrive, driveCard } from './drives.js';
import {
  queueStatus,
  renderQueueCard,
  renderRipCard,
  uploadingTask,
  workerOf
} from './queue.js';
import { go, state } from './state.js';
import {
  discTypeLabel,
  escapeHTML,
  queueTitle,
  resolutionLabel
} from './util.js';
import { renderWorkers } from './workers.js';

// ---- The board: every drive, rip and encode in one place ----
// Stages in process order. Each has its own outline colour (style.css,
// .stage-<name>); the stage sort lists the furthest stage first.
export const STAGES = {
  drive: { rank: 0, label: 'Drive' },
  ripping: { rank: 1, label: 'Ripping' },
  ripped: { rank: 2, label: 'Ripped' },
  queued: { rank: 3, label: 'Queued' },
  analyzing: { rank: 4, label: 'Detecting Settings' },
  encoding: { rank: 5, label: 'Encoding' },
  failed: { rank: 6, label: 'Failed' },
  encoded: { rank: 7, label: 'Done' }
};
// queueOrder is an entry's place in the queue, which workers follow; rips
// that are not queued come after.
export const queueOrder = entry => entry.order ?? Number.MAX_SAFE_INTEGER;
export const SORTS = {
  // Furthest along first, down to the drives; within a stage, the order
  // workers take the movies in.
  stage: (a, b) =>
    STAGES[b.stage].rank - STAGES[a.stage].rank ||
    queueOrder(a) - queueOrder(b) ||
    b.date - a.date,
  title: (a, b) => a.title.localeCompare(b.title, undefined, { numeric: true }),
  newest: (a, b) => b.date - a.date,
  oldest: (a, b) => a.date - b.date,
  type: (a, b) => a.type.localeCompare(b.type) || a.title.localeCompare(b.title)
};
// How the board looks; a per-viewer convenience kept in localStorage.
// hidden lists the stages switched off in the legend.
// page: 'library' (rips, queue and encodes) or 'archive' (the target
// drive); mode and size: how the library shows.
export const view = {
  page: 'library',
  sort: 'stage',
  mode: 'cards',
  size: 'm',
  hidden: []
};
try {
  Object.assign(view, JSON.parse(localStorage.getItem('mkvauto.view') || '{}'));
  // The archive was once a view mode; it is a page of its own now.
  if (view.page === 'archive') Object.assign(view, { page: 'archive', mode: 'cards' });
} catch (e) {
  /* storage blocked: defaults */
}
export function saveView() {
  try {
    localStorage.setItem('mkvauto.view', JSON.stringify(view));
  } catch (e) {
    /* storage blocked: the choice lasts this visit */
  }
}
// driveStage is the outline of a drive card: ripping, or an idle drive.
export const driveStage = d => (busyDrive(d) ? 'ripping' : 'drive');
// boardEntries turns queue items and library rips into one entry per film.
// A rip with an unfinished queue item shows as that item; a finished encode
// shows as its rip ("Encoded"). Drives have their own row above (renderDrives
// in renderBoard).
export function boardEntries(withWorking = false) {
  const entries = [];
  const time = iso => (iso ? new Date(iso).getTime() || 0 : 0);
  // A title has one card: while its disc is being ripped it is the drive's
  // (the backend queues nothing and flags the rip until the disc is done;
  // this also holds when a list arrives late).
  const onDrive = new Set(
    Object.values(state.drives)
      .filter(d => busyDrive(d) && d.artwork)
      .map(d => d.artwork)
  );
  const ripPaths = new Set(state.rips.map(r => r.path));
  const activeItem = {};
  state.queue.forEach((item, order) => {
    if (onDrive.has(item.artwork)) return;
    const status = queueStatus(item);
    if (status === 'completed' && ripPaths.has(item.source_path)) return;
    if (status !== 'completed') activeItem[item.source_path] = item;
    // A movie a worker holds is shown in that worker's card instead (the
    // Kanban view shows it in its column too).
    const working = workerOf(item);
    if (working && !withWorking) return;
    const stage =
      status === 'completed'
        ? 'encoded'
        : status === 'failed'
          ? 'failed'
          : status === 'encoding' || status === 'paused'
            ? 'encoding'
            : item.analyzing
              ? working
                ? 'analyzing'
                : 'ripped'
              : 'queued';
    entries.push({
      stage,
      held: !!item.held,
      title: queueTitle(item),
      date: time(item.created_at),
      type: resolutionLabel(item.disc_type),
      disc: item.disc_name || '',
      progress: null,
      worker: '',
      kind: 'encode',
      id: item.id,
      order,
      card: () => renderQueueCard(item)
    });
  });
  // The movie being sent sits in the TARGET DRIVE card instead, as a
  // worker's does (Kanban shows it in its column too).
  const sending = uploadingTask();
  state.rips.forEach(rip => {
    if (activeItem[rip.path] || rip.ripping || onDrive.has(rip.id)) return;
    if (!withWorking && sending?.id === rip.id) return;
    entries.push({
      stage: rip.encoded_path || rip.archived_to ? 'encoded' : 'ripped',
      title: rip.movie_title || rip.id,
      date: time(rip.ripped_at),
      type: resolutionLabel(rip.disc_type),
      disc: rip.disc_name || '',
      progress: null,
      worker: '',
      kind: 'rip',
      id: rip.id,
      card: () => renderRipCard(rip)
    });
  });
  // Done movies always go to the back, after the held ones, whatever the
  // sort.
  const sort = SORTS[view.sort] || SORTS.stage;
  const done = entry => entry.stage === 'encoded';
  return entries.sort(
    (a, b) => done(a) - done(b) || !!a.held - !!b.held || sort(a, b)
  );
}
// Progress events arrive many times a second; draw the board and the
// worker cards (which hold the movies being worked on) at most once a frame.
export let boardPending = false;
export function scheduleBoard() {
  if (boardPending) return;
  boardPending = true;
  requestAnimationFrame(() => {
    boardPending = false;
    renderWorkers();
    renderBoard();
  });
}
// morphChildren makes container's children match nodes while keeping the
// elements that stay the same, so an update never reloads cover images or
// makes the board flash: only changed attributes and text are touched.
export function morphChildren(container, nodes) {
  nodes.forEach((node, index) => {
    const old = container.childNodes[index];
    if (!old) {
      container.appendChild(node);
    } else if (
      old.nodeType !== node.nodeType ||
      old.nodeName !== node.nodeName
    ) {
      container.replaceChild(node, old);
    } else if (old.nodeType === Node.ELEMENT_NODE) {
      morphElement(old, node);
    } else if (old.nodeValue !== node.nodeValue) {
      old.nodeValue = node.nodeValue;
    }
  });
  while (container.childNodes.length > nodes.length) {
    container.lastChild.remove();
  }
}
export function morphElement(old, node) {
  for (const { name } of [...old.attributes]) {
    if (!node.hasAttribute(name)) old.removeAttribute(name);
  }
  for (const { name, value } of [...node.attributes]) {
    if (old.getAttribute(name) !== value) old.setAttribute(name, value);
  }
  morphChildren(old, [...node.childNodes]);
}
export function renderBoard() {
  const drives = Object.values(state.drives);
  const driveGrid = document.getElementById('drives');
  driveGrid.className = `card-grid board-cards size-${view.size}`;
  const shown = stage => !view.hidden.includes(stage);
  morphChildren(
    driveGrid,
    drives
      .filter(d => shown(driveStage(d)))
      .map(d => {
        const card = driveCard(d);
        card.classList.add('stage-' + driveStage(d));
        return card;
      })
  );
  const drivesTitle = document.getElementById('drives-title');
  drivesTitle.textContent = `DRIVES (${drives.length})`;
  // The target drive page shows only what is on the target drive.
  drivesTitle.hidden = drives.length === 0 || view.page === 'archive';
  driveGrid.hidden = view.page === 'archive';

  const board = document.getElementById('board');
  renderViewControls();
  if (view.page === 'archive') {
    renderArchive(board);
    return;
  }
  archiveShown = ''; // the board holds something else now
  const all = boardEntries(view.mode === 'kanban');
  const entries = all.filter(e => shown(e.stage));
  setBoardTitle(`MOVIES (${entries.length})`);
  renderLegend([...all, ...drives.map(d => ({ stage: driveStage(d) }))]);
  board.className =
    view.mode === 'details'
      ? 'board-details'
      : view.mode === 'kanban'
        ? 'board-kanban'
        : `card-grid board-${view.mode} size-${view.size}`;
  if (view.mode === 'details') {
    morphChildren(board, [detailsTable(entries)]);
  } else if (view.mode === 'kanban') {
    morphChildren(board, kanbanColumns(entries));
  } else {
    morphChildren(
      board,
      entries.map(entry => {
        const card = entry.card();
        card.classList.add('stage-' + entry.stage);
        return card;
      })
    );
  }
  markDrag();
}
export function setBoardTitle(text) {
  const title = document.getElementById('board-title');
  if (title.textContent !== text) {
    title.textContent = text;
  }
}
// KANBAN_STAGES are the Kanban view's columns, in process order; drives
// keep their own row above.
export const KANBAN_STAGES = [
  'ripped',
  'queued',
  'analyzing',
  'encoding',
  'failed',
  'encoded'
];
// kanbanColumns puts the entries in one column per stage. Empty columns
// stay, so the board keeps its shape; hidden stages are left out.
export function kanbanColumns(entries) {
  return KANBAN_STAGES.filter(stage => !view.hidden.includes(stage)).map(
    stage => {
      const cards = entries.filter(e => e.stage === stage);
      const column = document.createElement('div');
      column.className = 'kanban-col';
      column.dataset.stage = stage;
      column.innerHTML = `<div class="kanban-col-head">
        <span>${STAGES[stage].label.toUpperCase()}</span>
        <span>${cards.length}</span></div>
        <div class="kanban-cards"></div>`;
      const list = column.querySelector('.kanban-cards');
      cards.forEach(entry => {
        const card = entry.card();
        card.classList.add('stage-' + entry.stage);
        list.appendChild(card);
      });
      return column;
    }
  );
}
// ---- Archive: the movies on the target drive ----

export const ARCHIVE_SORTS = {
  newest: (a, b) => b.date - a.date,
  oldest: (a, b) => a.date - b.date,
  type: (a, b) => a.type.localeCompare(b.type) || a.title.localeCompare(b.title)
};
// renderArchive shows the target drive's movies as cards without stage
// tabs; a click changes a movie's title and artwork.
//
// The page is redrawn by every progress event of a rip or an encode, and a
// list of hundreds of movies took long enough to drop frames while it was
// scrolled: it is built again only when what it shows changed
// (archiveShown), not on events that are about something else.
export function renderArchive(board) {
  document.getElementById('board-legend').replaceChildren();
  const shown = [
    archiveVersion,
    view.sort,
    view.size,
    state.artworkRev,
    state.archiveStatus.dir,
    state.archiveError
  ].join('|');
  if (shown === archiveShown) return;
  archiveShown = shown;
  board.className = `card-grid board-archive size-${view.size}`;
  const message = !state.archiveStatus.dir
    ? 'No target drive is set: set it in its card at the bottom left.'
    : state.archiveError ||
      (state.archiveMovies.length === 0
        ? 'No movies on the target drive yet.'
        : '');
  setBoardTitle(`TARGET DRIVE (${state.archiveMovies.length})`);
  if (message) {
    const empty = document.createElement('div');
    empty.className = 'board-empty';
    empty.textContent = message;
    morphChildren(board, [empty]);
    return;
  }
  const movies = state.archiveMovies.map(movie => ({
    movie,
    // A folder mkvauto did not write: its name without the TMDB id.
    title: movie.movie_title || movie.id.replace(/ \[tmdbid-\d+\]$/, ''),
    date: new Date(movie.added_at).getTime() || 0,
    type: discTypeLabel(movie.disc_type)
  }));
  const sort =
    ARCHIVE_SORTS[view.sort] ||
    ((a, b) => a.title.localeCompare(b.title, undefined, { numeric: true }));
  morphChildren(
    board,
    movies.sort(sort).map(({ movie, title }) =>
      mediaCard({
        kind: 'archive',
        id: movie.id,
        state: 'waiting', // a plain outline: archive cards have no stage
        // Only a movie mkvauto sent knows its disc, so its resolution.
        label: movie.disc_name
          ? resolutionLabel(movie.disc_type)
          : movie.path
            ? ''
            : 'No movie file',
        title,
        artwork: movie.artwork,
        archive: true,
        tooltip: movie.path || movie.id
      })
    )
  );
}
export let archiveRequest = 0;
// archiveShown says what the board's archive cards were built from; ''
// when the board holds something else.
let archiveShown = '';
// archiveVersion counts the lists of movies the page got.
let archiveVersion = 0;
export async function refreshArchiveMovies() {
  const request = ++archiveRequest;
  let movies = [];
  let error = '';
  try {
    movies = state.archiveStatus.dir ? (await go()?.GetArchive()) || [] : [];
  } catch (e) {
    error = 'Cannot read the target drive: ' + e;
  }
  if (request !== archiveRequest) return; // a newer answer is coming
  state.archiveMovies = movies;
  state.archiveError = error;
  archiveVersion++;
  scheduleBoard();
}
// ---- Queue order: drag waiting movies to where they should go ----
// drag is the movie being dragged and where it would land. The board is
// redrawn during a drag, so its marks are put back after each draw.
export const drag = { id: '', target: '', before: true };
export function markDrag() {
  document.querySelectorAll('#board [data-kind="encode"]').forEach(el => {
    const id = el.dataset.id;
    el.classList.toggle('dragging', id === drag.id);
    el.classList.toggle('drop-before', id === drag.target && drag.before);
    el.classList.toggle('drop-after', id === drag.target && !drag.before);
  });
}
export function dropTarget(e) {
  const el = e.target.closest('[draggable="true"][data-kind="encode"]');
  return el && el.dataset.id !== drag.id ? el : null;
}
export function setupQueueDrag() {
  const board = document.getElementById('board');
  board.addEventListener('dragstart', e => {
    const el = e.target.closest('[draggable="true"][data-kind="encode"]');
    if (!el) return;
    drag.id = el.dataset.id;
    e.dataTransfer.effectAllowed = 'move';
    e.dataTransfer.setData('text/plain', drag.id);
    markDrag();
  });
  board.addEventListener('dragover', e => {
    const el = drag.id ? dropTarget(e) : null;
    if (!el) return;
    e.preventDefault();
    const box = el.getBoundingClientRect();
    drag.target = el.dataset.id;
    // Cards sit side by side, list rows above each other.
    drag.before =
      view.mode === 'cards'
        ? e.clientX < box.left + box.width / 2
        : e.clientY < box.top + box.height / 2;
    markDrag();
  });
  board.addEventListener('drop', async e => {
    const el = drag.id ? dropTarget(e) : null;
    if (!el) return;
    e.preventDefault();
    const id = drag.id;
    const index = state.queue.findIndex(i => i.id === el.dataset.id);
    const before = drag.before
      ? el.dataset.id
      : state.queue[index + 1]?.id || '';
    endDrag();
    if (before === id) return; // already there
    try {
      await go()?.MoveQueueItem(id, before);
    } catch (err) {
      alert(err);
    }
  });
  board.addEventListener('dragend', endDrag);
}
export function endDrag() {
  Object.assign(drag, { id: '', target: '', before: true });
  markDrag();
}
// The legend names each stage's outline colour, for the stages present;
// each is a switch that shows or hides that stage's cards.
export function renderLegend(entries) {
  const present = new Set(entries.map(e => e.stage));
  // Patched in place, not rebuilt: it is drawn on every progress update,
  // and rebuilt buttons flash and lose their hover.
  const chips = document.createElement('div');
  chips.innerHTML = Object.keys(STAGES)
    .filter(s => present.has(s) || view.hidden.includes(s))
    .map(s => {
      const on = !view.hidden.includes(s);
      return `<button type="button" class="legend-chip stage-${s}"
        data-stage="${s}" aria-pressed="${on}"
        title="${on ? 'Hide' : 'Show'} ${STAGES[s].label.toLowerCase()}">
        ${STAGES[s].label}</button>`;
    })
    .join('');
  morphChildren(document.getElementById('board-legend'), [...chips.childNodes]);
}
export function renderViewControls() {
  const archive = view.page === 'archive';
  document.getElementById('board-sort').value = view.sort;
  // The target drive shows cards only: its choices are their sizes.
  const select = document.getElementById('board-view');
  for (const option of select.options) {
    option.hidden = archive && !option.value.startsWith('cards:');
  }
  select.value =
    archive || view.mode === 'cards' ? `cards:${view.size}` : view.mode;
  document.getElementById('board-sort-field').hidden = archive;
  document.getElementById('board-legend').hidden = archive;
  document.querySelectorAll('#page-tabs [role="tab"]').forEach(tab => {
    tab.setAttribute('aria-selected', String(tab.dataset.page === view.page));
  });
}
// detailsTable is the detailed list view: one row per film, with the same
// icons as the cards (the clicks are handled the same way).
export function detailsTable(entries) {
  const table = document.createElement('table');
  table.className = 'details-table';
  table.innerHTML = `<thead><tr><th>Stage</th><th>Title</th>
    <th>Resolution</th><th>Progress</th><th>Worker</th><th></th>
    </tr></thead>`;
  const body = document.createElement('tbody');
  entries.forEach(entry => {
    const card = entry.card(); // its icons, reused in the row
    const row = document.createElement('tr');
    row.className = 'stage-' + entry.stage;
    row.dataset.kind = entry.kind;
    row.dataset.id = entry.id;
    row.draggable = card.draggable;
    row.innerHTML = `
      <td><span class="legend-chip stage-${entry.stage}">
        ${STAGES[entry.stage].label}</span></td>
      <td class="details-title">${escapeHTML(entry.title)}</td>
      <td>${escapeHTML(entry.type)}</td>
      <td>${entry.progress === null ? '' : entry.progress.toFixed(1) + '%'}</td>
      <td>${escapeHTML(entry.worker)}</td>
      <td class="details-icons"></td>`;
    const icons = card.querySelector('.card-icons');
    const hold = card.querySelector('.card-hold');
    if (icons && hold) icons.prepend(hold);
    if (icons) row.querySelector('.details-icons').appendChild(icons);
    body.appendChild(row);
  });
  table.appendChild(body);
  return table;
}
