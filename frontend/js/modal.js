// modal.js: dialogs and the countdown of the backend questions.

import { go, state } from './state.js';

// ---- Modals ----

export function showModal(id) {
  document.getElementById('modal-overlay').classList.remove('hidden');
  document.querySelectorAll('.modal').forEach(m => m.classList.add('hidden'));
  document.getElementById(id).classList.remove('hidden');
}
export function hideModal() {
  state.logView = null;
  document.getElementById('modal-overlay').classList.add('hidden');
  document.querySelectorAll('.modal').forEach(m => m.classList.add('hidden'));
}
// Prompt countdown: a question from the backend takes its default after a
// few seconds (the payload's `seconds`), so unattended rips keep going. Using
// the dialog holds it (HoldPrompt) until the user answers.
export const PROMPT_MODALS = {
  'rip:exists': 'modal-rip-exists',
  'tune:preset': 'modal-tune-preset',
  'send:exists': 'modal-send-exists',
  'tmdb:select': 'modal-tmdb-select',
  'artwork:select': 'modal-artwork-select'
};
export const PROMPT_DEFAULTS = {
  'rip:exists': 'Keeping the earlier rip',
  'tune:preset': 'Using the balanced preset',
  'send:exists': 'Keeping the film on the target drive',
  'tmdb:select': 'Using the best match',
  'artwork:select': 'Using the top voted artwork'
};
export const countdown = { timer: null, event: null, held: false, el: null };
export function startCountdown(event, seconds) {
  stopCountdown();
  const modal = document.getElementById(PROMPT_MODALS[event]);
  let el = modal.querySelector('.prompt-countdown');
  if (!el) {
    el = document.createElement('p');
    el.className = 'prompt-countdown';
    el.setAttribute('role', 'status');
    modal.querySelector('h3').after(el);
  }
  Object.assign(countdown, { event, held: false, el });
  let left = seconds || 10;
  const tick = () => {
    if (left < 0) return stopCountdown();
    el.textContent =
      `${PROMPT_DEFAULTS[event]} in ${left} s. ` +
      'Click or type here to take your time.';
    left--;
  };
  tick();
  countdown.timer = setInterval(tick, 1000);
}
// holdCountdown shows the question waiting for the user; seconds is how
// long the backend now waits.
export function holdCountdown(seconds) {
  if (!countdown.event || countdown.held) return;
  clearInterval(countdown.timer);
  countdown.held = true;
  const minutes = Math.round(seconds / 60);
  countdown.el.textContent = `Waiting for your choice (up to ${minutes} min).`;
}
export function stopCountdown() {
  clearInterval(countdown.timer);
  countdown.event = null;
}
// The first touch of a counting-down dialog holds its question.
export function setupPromptHold() {
  Object.entries(PROMPT_MODALS).forEach(([event, id]) => {
    const hold = () => {
      if (countdown.event !== event || countdown.held) return;
      go()?.HoldPrompt();
      holdCountdown(120);
    };
    const modal = document.getElementById(id);
    for (const type of ['pointerdown', 'keydown', 'input']) {
      modal.addEventListener(type, hold);
    }
  });
}
