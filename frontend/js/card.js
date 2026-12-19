// card.js: the card every list draws (mediaCard) and its artwork.

import { ICONS } from './icons.js';
import { state } from './state.js';
import { escapeHTML } from './util.js';

export function mediaCard({
  state = 'waiting',
  label = '',
  badge = '',
  badgeClass = 'badge-waiting',
  title = '',
  lines = [],
  error = '',
  progress = null,
  progressText = '',
  artwork = '',
  tooltip = '',
  actions = [],
  kind = '',
  id = '',
  hold = null,
  step = '',
  // tags are more tabs after the stage's: {text, kind, title}.
  tags = [],
  draggable = false,
  archive = false,
  // timeline marks where a recovered film is lost: {length, gaps: [{at,
  // lost}]} in seconds.
  timeline = null
} = {}) {
  const card = document.createElement('div');
  if (draggable) {
    card.draggable = true;
  }
  card.className =
    `drive-card state-${state}${artwork ? ' has-art' : ''}` +
    (hold?.held ? ' is-held' : '');
  // Clicking the card (not an icon) edits its movie; see setupControls.
  if (kind) {
    card.dataset.kind = kind;
    card.dataset.id = id;
  }
  if (tooltip) {
    card.title = tooltip;
  }
  if (artwork) {
    card.style.setProperty(
      '--backdrop',
      `url("${artworkURL(artwork, 'backdrop', archive)}")`
    );
  }
  // The status lines stay off the card; hovering the stage tab shows them.
  const status = lines.filter(Boolean).join('\n');
  const progressHTML =
    progress === null
      ? ''
      : `
    <div class="progress-bar-track">
      <div class="progress-bar-fill" style="width:${progress}%"></div>
    </div>
    <div class="drive-progress-text">${escapeHTML(progressText)}</div>`;
  card.innerHTML = `
    ${
      artwork
        ? `<img class="card-cover"
      src="${artworkURL(artwork, 'cover', archive)}"
      alt="" width="60" height="90" loading="lazy" decoding="async">`
        : ''
    }
    <div class="card-tags">${
      badge
        ? `<span
      class="drive-status-badge ${badgeClass}"
      title="${escapeHTML(status)}">${escapeHTML(badge)}</span>`
        : ''
    }${
      step
        ? `<span class="step-tag" title="${escapeHTML(step)}">${escapeHTML(step)}</span>`
        : ''
    }${
      hold?.held ? '<span class="hold-tag" title="On Hold">On Hold</span>' : ''
    }${tags
      .map(
        t => `<span class="card-tag tag-${t.kind}"
      title="${escapeHTML(t.title || t.text)}">${escapeHTML(t.text)}</span>`
      )
      .join('')}</div>
    <div class="card-body">
      <div class="drive-id">${escapeHTML(label)}</div>
      ${title ? `<div class="drive-disc-name">${escapeHTML(title)}</div>` : ''}
      ${error ? `<div class="drive-error-text">${escapeHTML(error)}</div>` : ''}
      ${progressHTML}
      ${timeline ? timelineHTML(timeline) : ''}
    </div>
    <div class="card-icons">${actions
      .map(
        a => `<button type="button"
      class="card-icon${a.name === 'delete' ? ' danger' : ''}"
      data-action="${a.name}" title="${escapeHTML(a.title)}"
      aria-label="${escapeHTML(a.title)}">${ICONS[a.icon || a.name]}</button>`
      )
      .join('')}</div>
    ${
      hold
        ? `<button type="button" class="card-icon card-hold${
            hold.held ? ' held' : ''
          }" data-action="${hold.held ? 'release' : 'hold'}"
      title="${
        hold.held
          ? 'Held: click to release it'
          : 'Hold: no settings detection or encode until released'
      }"
      aria-pressed="${hold.held}" aria-label="Hold">${
        ICONS[hold.held ? 'release' : 'hold']
      }</button>`
        : ''
    }
  `;
  // No cover saved (only a banner, or files removed): drop the broken image.
  card
    .querySelector('.card-cover')
    ?.addEventListener('error', e => e.target.remove());
  return card;
}
// timelineHTML draws the film as a bar with a red mark for each gap the
// disc could not give.
export function timelineHTML({ length, gaps }) {
  const marks = gaps
    .map(
      gap => `<span class="recovery-gap"
    style="left:${(100 * gap.at) / length}%;width:${(100 * gap.lost) / length}%"
    title="${escapeHTML(gapText(gap))}"></span>`
    )
    .join('');
  return `<div class="recovery-bar">${marks}</div>`;
}
// lostPercent is how much of the film a recovery lost, to one decimal.
export function lostPercent({ lost, length }) {
  return ((100 * lost) / length).toFixed(1);
}
// gapText says where a gap is, by the film's clock.
export function gapText(gap) {
  const at = Math.floor(gap.at);
  const minutes = Math.floor(at / 60);
  const clock = `${minutes}:${String(at % 60).padStart(2, '0')}`;
  const chapter = gap.chapter ? `, chapter ${gap.chapter}` : '';
  return `${gap.lost.toFixed(1)} s lost at ${clock}${chapter}`;
}
// state.artworkRev counts the artwork saves made from this page. It rides on
// every artwork URL, so a card whose folder keeps its name after an edit
// loads the new image instead of keeping the old one on screen.
// artworkURL is where a movie's artwork is served; archive asks for the
// copy on the target drive.
export function artworkURL(folder, kind, archive = false) {
  const query = new URLSearchParams();
  if (archive) {
    query.set('archive', '1');
  }
  if (state.artworkRev) {
    query.set('v', state.artworkRev);
  }
  const search = query.toString();
  return (
    `/artwork/${encodeURIComponent(folder)}/${kind}` +
    (search ? `?${search}` : '')
  );
}
