// movies.js: the title, movie and artwork questions.

import { setCancelRipLabels } from './actions.js';
import { appendLog } from './logs.js';
import { hideModal, showModal } from './modal.js';
import { go, state } from './state.js';
import { byID, escapeHTML } from './util.js';

// Title selection modal
export function openTitleSelectModal(driveID, titles) {
  state.pendingTitleDrive = driveID;
  state.pendingTitles = titles.map(t => ({ ...t, selected: false }));
  document.getElementById('title-select-disc').textContent =
    `Drive: ${driveID}`;
  renderTitleList();
  showModal('modal-title-select');
}
export function renderTitleList() {
  const list = document.getElementById('title-list');
  list.innerHTML = '';
  state.pendingTitles.forEach((t, idx) => {
    const item = document.createElement('div');
    item.className = `title-item${t.selected ? ' selected' : ''}`;

    const check = document.createElement('span');
    check.className = 'title-check';
    check.textContent = t.selected ? '☑' : '☐';

    const name = document.createElement('span');
    name.className = 'title-item-name';
    name.textContent = t.name || 'Title ' + t.id;

    const meta = document.createElement('span');
    meta.className = 'title-item-meta';
    meta.textContent = `${t.duration} · ${t.size}`;

    item.appendChild(check);
    item.appendChild(name);
    item.appendChild(meta);

    // Toggle in place; never call renderTitleList() here: re-rendering
    // from a pointerdown handler destroys the element and makes
    // webkit2gtk misfire events.
    item.addEventListener('pointerdown', e => {
      e.preventDefault();
      const sel = !state.pendingTitles[idx].selected;
      state.pendingTitles[idx].selected = sel;
      item.classList.toggle('selected', sel);
      check.textContent = sel ? '☑' : '☐';
    });

    list.appendChild(item);
  });
}
// "Already ripped" modal: overwrite or keep the files from an earlier rip.
export function openRipExistsModal(driveID, discName, files) {
  state.promptEvent = 'rip:exists';
  state.promptDrive = driveID;
  document.getElementById('rip-exists-disc').textContent =
    `${driveID} · disc "${discName}" was ripped before:`;
  const list = document.getElementById('rip-exists-files');
  list.innerHTML = '';
  files.forEach(name => {
    const item = document.createElement('li');
    item.textContent = name;
    list.appendChild(item);
  });
  showModal('modal-rip-exists');
}
// Which preset to encode with, once tuning is done: one button per preset
// with its estimated size and time.
export function openTunePresetModal(driveID, movie, options) {
  state.promptEvent = 'tune:preset';
  state.promptDrive = driveID;
  byID('tune-preset-movie').textContent = `${movie} is tuned.`;
  const box = byID('tune-preset-options');
  box.innerHTML = '';
  options.forEach(o => {
    const btn = document.createElement('button');
    btn.className = o.name === 'balanced' ? 'btn-primary' : '';
    const gb = (o.bytes / 1e9).toFixed(1);
    const hours = (o.seconds / 3600).toFixed(1);
    btn.textContent = `${o.name[0].toUpperCase()}${o.name.slice(1)}: ${gb} GB, ${hours} h`;
    btn.title = o.warning || '';
    btn.addEventListener('click', () => {
      state.promptEvent = null;
      go()?.SubmitTunePreset(o.name);
      hideModal();
    });
    box.appendChild(btn);
  });
  showModal('modal-tune-preset');
}
// The movie being sent is already on the target drive (the same film,
// maybe under another folder name): overwrite it or keep it.
export function openSendExistsModal(movie, existing) {
  state.promptEvent = 'send:exists';
  state.promptDrive = 'target';
  byID('send-exists-text').textContent =
    existing === movie
      ? `${movie} is already on the target drive.`
      : `${movie} is already on the target drive as \u201c${existing}\u201d.`;
  showModal('modal-send-exists');
}
export function answerSendExists(overwrite) {
  state.promptEvent = null;
  go()?.AnswerSendExists(overwrite);
  hideModal();
}
export function answerRipExists(overwrite) {
  state.promptEvent = null;
  go()?.SubmitOverwrite(overwrite);
  hideModal();
}
// TMDB match modal. The rip is already running; this only names the movie
// and its artwork. With no automatic match the list starts empty and the
// search box is prefilled from the disc label.
export function openTMDBSelectModal(driveID, discName, candidates = [], query = '') {
  state.promptEvent = 'tmdb:select';
  state.promptDrive = driveID;
  state.editTarget = null;
  setCancelRipLabels('Cancel rip');
  document.getElementById('tmdb-select-disc').textContent =
    `${driveID} · disc "${discName}" (ripping continues meanwhile)`;
  document.getElementById('tmdb-search-input').value = query;
  renderTMDBCandidates(
    candidates,
    `No TMDB match for "${discName}". Search by the movie's name above.`
  );
  showModal('modal-tmdb-select');
}
// closeMovieSelection closes the movie or artwork dialog. An edit changes
// nothing; a rip's question keeps its default (the best match after its
// countdown, the top voted artwork right away), as if left unanswered.
export function closeMovieSelection() {
  const open = id => !document.getElementById(id).classList.contains('hidden');
  if (!open('modal-tmdb-select') && !open('modal-artwork-select')) return;
  if (!state.editTarget && open('modal-artwork-select')) {
    document.getElementById('btn-skip-artwork').click();
    return;
  }
  state.editTarget = null;
  hideModal();
}
// Edit the movie and artwork of a card: a ripped movie, the disc being
// ripped on a drive, or (via its movie) an encode. The same dialogs as the
// rip's own questions, but the answers go to SetRipMovie / SetDriveMovie.
export function openEditModal(target, description, query) {
  state.promptEvent = null;
  state.promptDrive = null;
  state.editTarget = { ...target, movieID: 0 };
  setCancelRipLabels('Close');
  document.getElementById('tmdb-select-disc').textContent = description;
  const cleaned = (query || '')
    .replace(/[_.]+/g, ' ')
    .replace(/\(\d{4}\)( \[tmdbid-\d+\])?$/, '')
    .trim();
  document.getElementById('tmdb-search-input').value = cleaned;
  renderTMDBCandidates([], 'Search TMDB for the movie.');
  showModal('modal-tmdb-select');
  searchTMDB(cleaned);
}
export async function pickMovie(movieID) {
  if (!state.editTarget) {
    state.promptEvent = null;
    go()?.SubmitMovieChoice(movieID);
    hideModal();
    return;
  }
  try {
    const options = await go()?.ArtworkOptions(movieID);
    state.editTarget.movieID = movieID;
    openArtworkSelectModal(
      null,
      options.title,
      options.posters || [],
      options.backdrops || [],
      true
    );
  } catch (e) {
    alert('Could not load artwork: ' + e);
  }
}
export function renderTMDBCandidates(candidates, emptyText) {
  const list = document.getElementById('tmdb-candidates');
  list.innerHTML = '';
  if (candidates.length === 0) {
    list.innerHTML = `<div class="list-empty">${escapeHTML(emptyText)}</div>`;
    return;
  }
  candidates.forEach(c => {
    const item = document.createElement('div');
    item.className = 'tmdb-candidate';
    const poster = c.posterURL
      ? `<img src="${escapeHTML(c.posterURL)}" alt="" width="46" height="69">`
      : '<div class="no-poster"></div>';
    const year = c.year ? ` (${escapeHTML(c.year)})` : '';
    item.innerHTML = `
      ${poster}
      <div>
        <div class="tmdb-candidate-title">${escapeHTML(c.title)}${year}</div>
        <div class="tmdb-candidate-overview">${escapeHTML(c.overview)}</div>
      </div>
    `;
    item.addEventListener('pointerdown', e => {
      e.preventDefault();
      pickMovie(c.id);
    });
    list.appendChild(item);
  });
}
export async function searchTMDB(query) {
  if (!query.trim()) {
    return;
  }
  try {
    const results = (await go()?.SearchTMDB(query)) || [];
    renderTMDBCandidates(results, `Nothing on TMDB for "${query}".`);
  } catch (e) {
    renderTMDBCandidates([], 'Search failed: ' + e);
  }
}
// Artwork modal: one cover and one banner, first TMDB option preselected.
// TMDB options are shown ARTWORK_PAGE at a time; the user can also upload
// their own image, which is sent base64-encoded with the answer.
export const ARTWORK_PAGE = 3;
export const MAX_UPLOAD_BYTES = 20 * 1024 * 1024;
export const UPLOAD_TYPES = ['image/jpeg', 'image/png', 'image/webp'];
export function openArtworkSelectModal(
  driveID,
  title,
  posters,
  backdrops,
  editing = false
) {
  state.promptEvent = editing ? null : 'artwork:select';
  state.promptDrive = driveID;
  if (!editing) {
    state.editTarget = null;
    setCancelRipLabels('Cancel rip');
  }
  state.artwork = {
    poster: newArtworkPick(posters),
    backdrop: newArtworkPick(backdrops)
  };
  document.getElementById('artwork-select-title').textContent = title;
  renderArtworkOptions('poster');
  renderArtworkOptions('backdrop');
  showModal('modal-artwork-select');
}
export function newArtworkPick(options = []) {
  return {
    options,
    shown: ARTWORK_PAGE,
    path: options[0]?.path || '',
    upload: '', // base64 of the user's own image
    previewURL: '' // object URL to preview that image
  };
}
export function renderArtworkOptions(kind) {
  const pick = state.artwork[kind];
  const grid = document.getElementById('artwork-' + kind);
  grid.innerHTML = '';

  const selectTile = tile => {
    grid
      .querySelectorAll('.artwork-option')
      .forEach(el => el.classList.remove('selected'));
    tile.classList.add('selected');
  };

  pick.options.slice(0, pick.shown).forEach(option => {
    const tile = artworkTile(
      option.url,
      !pick.upload && pick.path === option.path
    );
    // Toggle classes in place; re-rendering inside pointerdown misfires in
    // webkit2gtk.
    tile.addEventListener('pointerdown', e => {
      e.preventDefault();
      pick.path = option.path;
      pick.upload = '';
      selectTile(tile);
    });
    grid.appendChild(tile);
  });

  if (pick.upload) {
    const tile = artworkTile(pick.previewURL, true);
    tile.addEventListener('pointerdown', e => {
      e.preventDefault();
      selectTile(tile);
    });
    grid.appendChild(tile);
  }

  const upload = document.createElement('label');
  upload.className = 'artwork-option artwork-upload';
  upload.textContent = pick.upload ? 'Replace your image' : '+ Upload your own';
  const input = document.createElement('input');
  input.type = 'file';
  input.accept = UPLOAD_TYPES.join(',');
  input.hidden = true;
  input.addEventListener('change', () => loadUpload(kind, input.files[0]));
  upload.appendChild(input);
  grid.appendChild(upload);

  const more = document.getElementById(`artwork-${kind}-more`);
  const left = pick.options.length - pick.shown;
  more.classList.toggle('hidden', left <= 0);
  more.textContent = `Load more (${left} left)`;
}
export function artworkTile(url, selected) {
  const tile = document.createElement('div');
  tile.className = `artwork-option${selected ? ' selected' : ''}`;
  const img = document.createElement('img');
  img.src = url;
  img.alt = '';
  tile.appendChild(img);
  return tile;
}
export function loadUpload(kind, file) {
  if (!file) {
    return;
  }
  if (!UPLOAD_TYPES.includes(file.type)) {
    alert('Choose a JPEG, PNG or WebP image.');
    return;
  }
  if (file.size > MAX_UPLOAD_BYTES) {
    alert('That image is over 20 MB.');
    return;
  }
  const reader = new FileReader();
  reader.onload = () => {
    const pick = state.artwork[kind];
    if (pick.previewURL) {
      URL.revokeObjectURL(pick.previewURL);
    }
    // Data URL is "data:<type>;base64,<data>"; Go decodes the base64 part.
    pick.upload = reader.result.split(',')[1];
    pick.previewURL = URL.createObjectURL(file);
    renderArtworkOptions(kind);
  };
  reader.onerror = () => appendLog('Could not read ' + file.name, '', 'error');
  reader.readAsDataURL(file);
}
