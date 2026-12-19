// icons.js: the icons, and the (i) hint.


// ---- Render functions ----
// Card icons (16px, stroke = text colour). Each icon button is named by its
// title, which the browser shows after a short hover.
// icon wraps the shapes of a 24x24 line icon in its <svg>; round gives
// the lines round ends and joins.
export function icon(shapes, round = false) {
  const ends = round ? ' stroke-linecap="round" stroke-linejoin="round"' : '';
  return (
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" ' +
    `stroke-width="2"${ends}>${shapes}</svg>`
  );
}
export const ICONS = {
  folder: icon(
    '<path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2' +
      ' 3h9a2 2 0 0 1 2 2z"/>'
  ),
  pause: icon(
    '<rect x="6" y="4" width="4" height="16"/>' +
      '<rect x="14" y="4" width="4" height="16"/>'
  ),
  resume: icon('<polygon points="6 4 20 12 6 20 6 4"/>'),
  stop: icon('<rect x="5" y="5" width="14" height="14"/>'),
  delete: icon(
    '<polyline points="3 6 5 6 21 6"/><path d="M19 6l-1 14H6L5 6"/>' +
      '<path d="M10 11v6M14 11v6"/><path d="M9 6V4h6v2"/>'
  ),
  logs: icon(
    '<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0' +
      ' 2-2V8z"/><polyline points="14 2 14 8 20 8"/>' +
      '<line x1="8" y1="13" x2="16" y2="13"/>' +
      '<line x1="8" y1="17" x2="16" y2="17"/>'
  ),
  encode: icon(
    '<rect x="2" y="4" width="20" height="16" rx="2"/>' +
      '<polyline points="10 9 15 12 10 15 10 9"/>'
  ),
  eject: icon(
    '<polygon points="12 5 20 14 4 14 12 5"/>' +
      '<line x1="4" y1="19" x2="20" y2="19"/>'
  ),
  // Hold: an open hand offers it; a fist shows the movie is held.
  hold: icon(
    '<path d="M18 11V6a2 2 0 0 0-4 0"/>' +
      '<path d="M14 10V4a2 2 0 0 0-4 0v2"/>' +
      '<path d="M10 10.5V6a2 2 0 0 0-4 0v8"/>' +
      '<path d="M18 8a2 2 0 1 1 4 0v6a8 8 0 0 1-8 8h-2c-2.8' +
      ' 0-4.5-.86-6-2.34l-3.6-3.6a2 2 0 0 1 2.83-2.82L7 15"/>',
    true
  ),
  release: icon(
    '<path d="M18 11.5V9a2 2 0 0 0-4 0v1.4"/>' +
      '<path d="M14 10V8a2 2 0 0 0-4 0v2"/>' +
      '<path d="M10 9.9V9a2 2 0 0 0-4 0v5"/>' +
      '<path d="M6 14a2 2 0 0 0-4 0"/>' +
      '<path d="M18 11a2 2 0 1 1 4 0v3a8 8 0 0 1-8 8h-4a8 8 0 0 1-8-8 2' +
      ' 2 0 1 1 4 0"/>',
    true
  ),
  retry: icon(
    '<polyline points="1 4 1 10 7 10"/>' +
      '<path d="M3.5 15a9 9 0 1 0 2.1-9.4L1 10"/>'
  ),
  // Quality: bars, for the charts of the encode against the raw.
  quality: icon(
    '<line x1="6" y1="20" x2="6" y2="11"/><line x1="12" y1="20" x2="12" y2="4"/>' +
      '<line x1="18" y1="20" x2="18" y2="14"/>',
    true
  ),
  // Report: a flag, to report a problem with this card.
  report: icon(
    '<path d="M4 15s1-1 4-1 5 2 8 2 4-1 4-1V3s-1 1-4 1-5-2-8-2-4 1-4 1z"/>' +
      '<line x1="4" y1="22" x2="4" y2="15"/>'
  ),
  // Recover: a life buoy, for a disc that is only partly readable.
  recover: icon(
    '<circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="4"/>' +
      '<line x1="5.6" y1="5.6" x2="9.2" y2="9.2"/>' +
      '<line x1="14.8" y1="14.8" x2="18.4" y2="18.4"/>' +
      '<line x1="18.4" y1="5.6" x2="14.8" y2="9.2"/>' +
      '<line x1="9.2" y1="14.8" x2="5.6" y2="18.4"/>'
  ),
  // Send: an arrow up to the target drive.
  send: icon(
    '<line x1="12" y1="17" x2="12" y2="4"/>' +
      '<polyline points="6 10 12 4 18 10"/>' +
      '<line x1="5" y1="21" x2="19" y2="21"/>',
    true
  ),
  // Clean raw: an eraser.
  clean: icon(
    '<path d="M20 20H9l-5-5a2 2 0 0 1 0-2.8L13.2 3a2 2 0 0 1 2.8 0L21 8' +
      'a2 2 0 0 1 0 2.8L11 20"/><line x1="7" y1="10" x2="14" y2="17"/>',
    true
  )
};
// One card layout for drives, encodes and rips. With artwork, the cover
// sits on the left and the banner fills the background.
// STEP_TABS are the steps (QueueItem.analysis_step, from profile and
// encode) that show as a tab of their own on the card.
export const STEP_TABS = {
  'Processing subtitles': 'Processing Subtitles',
  'Adding grain': 'Adding Grain'
};
// Simple line icons for the buttons on a worker card; they take the text
// colour and are never dimmed with the card.
export const WORKER_ICONS = {
  gear:
    '<path d="M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z"/>' +
    '<path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 ' +
    '2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 ' +
    '1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 ' +
    '0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06A1.65 1.65 0 0 0 ' +
    '4.68 15a1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 ' +
    '0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 ' +
    '2.83-2.83l.06.06A1.65 1.65 0 0 0 9 4.68a1.65 1.65 0 0 0 ' +
    '1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 ' +
    '1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06A1.65 1.65 0 0 0 19.4 ' +
    '9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 ' +
    '0-1.51 1z"/>',
  pause: '<path d="M8 5v14M16 5v14"/>',
  play: '<path d="M7 4.5v15l12-7.5z"/>',
  close: '<path d="M6 6l12 12M18 6L6 18"/>'
};
export function workerIcon(name) {
  return (
    '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" ' +
    'stroke="currentColor" stroke-width="1.8" stroke-linecap="round" ' +
    `stroke-linejoin="round" aria-hidden="true">${WORKER_ICONS[name]}</svg>`
  );
}
// infoTip is a small (i) that shows its text on hover or focus, in place
// of a hint written out on the card.
export function infoTip(text) {
  const tip = document.createElement('span');
  tip.className = 'info-tip';
  tip.tabIndex = 0;
  tip.setAttribute('role', 'img');
  tip.textContent = 'i';
  tip.title = text;
  tip.setAttribute('aria-label', text);
  return tip.outerHTML;
}
// A tip inside a checkbox's label must not tick the box.
document.addEventListener(
  'click',
  event => {
    if (event.target.closest('.info-tip')) event.preventDefault();
  },
  true
);
