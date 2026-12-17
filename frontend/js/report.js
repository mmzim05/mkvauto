// report.js: the problem report dialog.

import { showModal, hideModal } from './modal.js';
import { go } from './state.js';
import { byID, copyText } from './util.js';

// What the open dialog is about, and the report it made.
const open = { subject: '', saved: null };

// The subject of a card's report: what the backend names it by.
export function subjectOf(kind, id) {
  const kinds = { drive: 'drive', encode: 'item', rip: 'movie' };
  return kinds[kind] ? `${kinds[kind]}:${id}` : '';
}

// openReport shows the dialog for subject ('' = the app as a whole).
export function openReport(subject = '') {
  open.subject = subject;
  open.saved = null;
  byID('report-about').textContent = subject
    ? `About: ${subject.replace(':', ' ')}`
    : 'About: the app as a whole';
  byID('report-note').value = '';
  byID('report-result').classList.add('hidden');
  byID('btn-report-create').disabled = false;
  showModal('modal-report');
  byID('report-note').focus();
}

async function createReport() {
  const button = byID('btn-report-create');
  button.disabled = true;
  button.textContent = 'Collecting...';
  try {
    open.saved = await go()?.CreateReport(open.subject, byID('report-note').value);
    byID('report-path').textContent = open.saved.path;
    byID('report-help').textContent =
      'Tell Claude: "read the latest report" (' + open.saved.latest + ').';
    byID('btn-report-copy-text').hidden = !open.saved.text;
    byID('report-result').classList.remove('hidden');
  } catch (e) {
    byID('report-help').textContent = 'Could not make the report: ' + e;
    byID('report-result').classList.remove('hidden');
  }
  button.disabled = false;
  button.textContent = 'Create report';
}

export function setupReport() {
  byID('btn-report').addEventListener('click', () => openReport(''));
  byID('btn-report-create').addEventListener('click', createReport);
  byID('btn-close-report').addEventListener('click', hideModal);
  byID('btn-report-copy-path').addEventListener('click', () =>
    copyText(open.saved?.path || '')
  );
  byID('btn-report-copy-text').addEventListener('click', () =>
    copyText(open.saved?.text || '')
  );
}
