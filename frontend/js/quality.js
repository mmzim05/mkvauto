// quality.js: the quality dialog of a ripped movie: how the encode compares
// with the raw on the short sections the settings selector worked on
// (profile.Quality, saved as .mkvauto-quality.json), as numbers and charts.

import {
  SERIES,
  barSeriesChart,
  clock,
  legend,
  lineChart,
  stackBar
} from './charts.js';
import { hideModal, showModal } from './modal.js';
import { go } from './state.js';
import { artworkURL } from './card.js';
import { byID, escapeHTML, formatBytes } from './util.js';

const RAW = SERIES[0];
const ENCODED = SERIES[1];

// What the dialog shows now.
const open = { id: '' };

const mean = list => list.reduce((a, b) => a + b, 0) / (list.length || 1);

// vmafWords says what a VMAF score means for the eye.
export function vmafWords(score) {
  if (score >= 95) return 'indistinguishable from the raw at normal viewing';
  if (score >= 90) return 'very good; differences show only when paused';
  if (score >= 80) return 'visibly softer or blockier in places';
  return 'clearly worse than the raw';
}
// detailWords says what the detail score means (1 = identical).
export function detailWords(score) {
  if (score >= 0.95) return 'all the fine lines and texture kept';
  if (score >= 0.85) return 'slightly softer fine detail';
  return 'noticeably softer';
}
// grainWords says what the grain ratio (encode / raw) means.
export function grainWords(ratio) {
  if (ratio >= 0.9 && ratio <= 1.1) return 'the film grain matches the raw';
  return ratio < 0.9 ? 'less grain than the raw' : 'more grain than the raw';
}

// metrics are the panel's rows: a label, the value and a sentence.
export function metrics(q) {
  const sections = q.sections || [];
  const vmaf = sections.map(s => s.vmaf);
  const details = sections.filter(s => s.has_detail).map(s => s.detail);
  const grain = sections.filter(s => s.has_grain && s.raw_fine > 0);
  const ratio = grain.map(s => s.encoded_fine / s.raw_fine);
  const rows = [
    [
      'Size',
      `${formatBytes(q.encoded.bytes)} of ${formatBytes(q.raw.bytes)} ` +
        `(${((100 * q.encoded.bytes) / q.raw.bytes).toFixed(0)}%)`,
      'The encode against the raw rip.'
    ]
  ];
  if (vmaf.length) {
    rows.push([
      'VMAF',
      `${mean(vmaf).toFixed(1)} average, ${Math.min(...vmaf).toFixed(1)} worst section, ` +
        `${Math.min(...sections.map(s => s.vmaf_min)).toFixed(1)} worst frame`,
      `Average: ${vmafWords(mean(vmaf))}.`
    ]);
    rows.push([
      'PSNR / SSIM',
      `${mean(sections.map(s => s.psnr)).toFixed(1)} dB / ` +
        `${mean(sections.map(s => s.ssim)).toFixed(3)}`,
      'Plain pixel differences; above 40 dB and 0.99 they are hard to see.'
    ]);
  }
  if (details.length) {
    rows.push([
      'Detail',
      `${mean(details).toFixed(3)} average, ${Math.min(...details).toFixed(3)} worst`,
      `1 is identical with the grain smoothed away: ${detailWords(mean(details))}.`
    ]);
  }
  if (ratio.length) {
    rows.push([
      'Grain kept',
      `${(100 * mean(ratio)).toFixed(0)}% of the raw's fine grain`,
      `${grainWords(mean(ratio))}.`
    ]);
  }
  return rows;
}

// The film's seconds on the x axis.
const timeTip = (s, text) => `${clock(s.at)}: ${text}`;

// charts returns the dialog's charts as HTML.
export function charts(q) {
  const sections = q.sections || [];
  const xMax = q.duration || Math.max(...sections.map(s => s.at), 1);
  const out = [];
  if (sections.length) {
    const points = sections.map(s => ({
      x: s.at,
      y: s.vmaf,
      tip: timeTip(s, `VMAF ${s.vmaf.toFixed(1)} (worst frame ${s.vmaf_min.toFixed(1)}), ${s.kind}`)
    }));
    const average = mean(sections.map(s => s.vmaf));
    out.push(
      block(
        'Picture quality (VMAF) by section',
        lineChart([{ name: 'VMAF', color: RAW, points }], {
          xMax,
          yMin: Math.max(0, Math.floor(Math.min(...points.map(p => p.y)) - 5)),
          yMax: 100,
          marks: [{ y: average, label: `average ${average.toFixed(1)}` }],
          label: 'VMAF of each measured section along the film'
        })
      )
    );
  }
  const grain = sections.filter(s => s.has_grain);
  if (grain.length) {
    const series = [
      {
        name: 'Raw',
        color: RAW,
        points: grain.map(s => ({ x: s.at, y: s.raw_fine, tip: timeTip(s, `raw fine grain ${s.raw_fine.toFixed(2)}`) }))
      },
      {
        name: 'Encode',
        color: ENCODED,
        points: grain.map(s => ({ x: s.at, y: s.encoded_fine, tip: timeTip(s, `encode fine grain ${s.encoded_fine.toFixed(2)}`) }))
      }
    ];
    out.push(
      block('Fine grain, raw against encode', lineChart(series, { xMax, yMin: 0, label: 'fine grain of the raw and of the encode', dots: true }), legend(series))
    );
  }
  const detail = sections.filter(s => s.has_detail);
  if (detail.length) {
    const points = detail.map(s => ({ x: s.at, y: s.detail, tip: timeTip(s, `detail ${s.detail.toFixed(3)}`) }));
    const average = mean(points.map(p => p.y));
    const worst = Math.min(...points.map(p => p.y));
    out.push(
      block(
        'Detail kept (1 = identical)',
        lineChart([{ name: 'Detail', color: RAW, points }], {
          xMax,
          yMin: Math.max(0, Math.floor(worst * 10 - 1) / 10),
          yMax: 1,
          marks: [
            { y: average, label: `average ${average.toFixed(3)}` },
            { y: worst, label: `worst ${worst.toFixed(3)}` }
          ],
          label: 'detail score of each section'
        })
      )
    );
  }
  out.push(bitrateChart(q, xMax), sizeBars(q));
  return out.filter(Boolean).join('');
}

// bitrateChart is the video's bitrate over the film, raw and encode.
function bitrateChart(q, xMax) {
  const bucket = 30;
  const of = (media, name, color) => ({
    name,
    color,
    points: (media.bitrate || []).map((kbps, i) => ({
      x: i * bucket,
      y: kbps / 1000,
      tip: `${clock(i * bucket)}: ${name.toLowerCase()} video ${(kbps / 1000).toFixed(1)} Mbit/s`
    }))
  });
  const series = [of(q.raw, 'Raw', RAW), of(q.encoded, 'Encode', ENCODED)];
  if (!series[0].points.length && !series[1].points.length) return '';
  return block(
    'Video bitrate over the film (Mbit/s, every 30 s)',
    barSeriesChart(series, { xMax, bucket, unit: '', label: 'video bitrate of the raw and of the encode' }),
    legend(series)
  );
}

// sizeBars splits both files into their streams.
function sizeBars(q) {
  const max = Math.max(q.raw.bytes, q.encoded.bytes, 1);
  const label = (s, i) =>
    s.type === 'video'
      ? `Video (${s.codec})`
      : `${s.type === 'audio' ? 'Audio' : s.type === 'subtitle' ? 'Subtitles' : s.type} ${s.language || s.index} (${s.codec})`;
  const parts = media =>
    (media.streams || []).map((s, i) => ({
      value: s.bytes,
      color: SERIES[i % SERIES.length],
      tip: `${label(s, i)}: ${formatBytes(s.bytes)}`
    }));
  const rows = [
    ['Raw', q.raw],
    ['Encode', q.encoded]
  ]
    .map(
      ([name, media]) =>
        `<div class="size-row"><span>${name}</span>${stackBar(parts(media), max, name)}` +
        `<span>${formatBytes(media.bytes)}</span></div>` +
        '<div class="size-legend">' +
        (media.streams || [])
          .map(
            (s, i) =>
              `<span><i style="background:${SERIES[i % SERIES.length]}"></i>` +
              `${escapeHTML(label(s, i))} ${formatBytes(s.bytes)}</span>`
          )
          .join('') +
        '</div>'
    )
    .join('');
  return block('Where the bytes go', rows);
}

const block = (title, chart, key = '') =>
  `<section class="chart-block"><h4>${escapeHTML(title)}</h4>${key}${chart}</section>`;

// VERDICTS are what the owner can say about a section they looked at.
export const VERDICTS = [
  ['fine', 'Fine'],
  ['little-soft', 'A little soft'],
  ['soft', 'Soft'],
  ['banding', 'Banding'],
  ['other', 'Other']
];

// verdictButtons are the choices under a section's picture; the one chosen
// is pressed, and pressing it again takes it back.
export function verdictButtons(s) {
  return (
    `<div class="verdicts" role="group" aria-label="Your verdict on ${clock(s.at + s.seconds / 2)}" data-at="${s.at}">` +
    VERDICTS.map(
      ([key, label]) =>
        `<button type="button" class="verdict-btn${s.verdict === key ? ' active' : ''}" ` +
        `data-verdict="${key}" aria-pressed="${s.verdict === key}">${label}</button>`
    ).join('') +
    '</div>'
  );
}

// thumbnails are the pictures of the worst sections: raw left, encode right.
export function thumbnails(q, folder) {
  const shown = (q.sections || [])
    .filter(s => s.thumb)
    .sort((a, b) => a.vmaf - b.vmaf);
  if (!shown.length) return '';
  return (
    '<section class="chart-block"><h4>The worst sections: raw left, encode right</h4>' +
    '<div class="quality-thumbs">' +
    shown
      .map(
        s =>
          `<figure><img loading="lazy" decoding="async" alt="Raw and encode at ${clock(s.at + s.seconds / 2)}" ` +
          `src="${artworkURL(folder, s.thumb)}">` +
          `<figcaption>${clock(s.at + s.seconds / 2)} · VMAF ${s.vmaf.toFixed(1)}</figcaption>` +
          `${verdictButtons(s)}</figure>`
      )
      .join('') +
    '</div></section>'
  );
}

// sectionTable is the same data as a table, for reading and screen readers.
export function sectionTable(q) {
  const rows = (q.sections || [])
    .map(
      s =>
        `<tr><td>${clock(s.at)}</td><td>${escapeHTML(s.kind)}</td>` +
        `<td>${s.vmaf.toFixed(1)}</td><td>${s.vmaf_min.toFixed(1)}</td>` +
        `<td>${s.psnr.toFixed(1)}</td><td>${s.ssim.toFixed(3)}</td>` +
        `<td>${s.has_detail ? s.detail.toFixed(3) : ''}</td>` +
        `<td>${s.has_grain ? `${s.raw_fine.toFixed(2)} / ${s.encoded_fine.toFixed(2)}` : ''}</td></tr>`
    )
    .join('');
  return (
    '<details class="chart-block"><summary>Table of the sections</summary>' +
    '<table class="quality-table"><thead><tr><th>Time</th><th>Kind</th><th>VMAF</th>' +
    '<th>Worst frame</th><th>PSNR</th><th>SSIM</th><th>Detail</th><th>Fine grain raw / encode</th>' +
    `</tr></thead><tbody>${rows}</tbody></table></details>`
  );
}

// render fills the dialog for the movie id with the data (null: none yet).
export function render(id, q) {
  byID('quality-title').textContent = `Quality: ${id.replace(/ \[tmdbid-\d+\]$/, '')}`;
  const body = byID('quality-body');
  if (!q) {
    body.innerHTML =
      '<p class="setting-desc">Nothing is measured for this movie yet. ' +
      'Measure sections compares the encode with the raw on the short ' +
      'sections the settings selector worked on; it runs at idle priority.</p>';
    return;
  }
  const rows = metrics(q)
    .map(
      ([name, value, words]) =>
        `<div class="metric"><b>${escapeHTML(name)}</b><span>${escapeHTML(value)}</span>` +
        `<small>${escapeHTML(words)}</small></div>`
    )
    .join('');
  body.innerHTML =
    `<div class="metrics">${rows}</div>` +
    `<p class="setting-desc">Measured ${escapeHTML(new Date(q.measured).toLocaleString())} on ` +
    `${(q.sections || []).length} short sections, not the whole film.</p>` +
    charts(q) +
    thumbnails(q, id) +
    sectionTable(q) +
    '<section class="chart-block" id="quality-calibration"></section>';
  showCalibration();
}

// The calibration the owner turned down, until their verdicts change.
const rejected = { key: '' };

// calibrationKey changes whenever a verdict is added or changed.
const calibrationKey = c =>
  [c.films, c.fine, c.soft, c.banding, c.other].join(',');

// suggestions are the rows the owner can accept: measures the loop has a
// setting for, best separating first.
export function suggestions(c, config = {}) {
  const current = {
    tuningVMAFMean: config.tuningVMAFMean || 96,
    tuningVMAFLow: config.tuningVMAFLow || 92
  };
  return (c.measures || []).map(m => ({
    ...m,
    value: Math.round(m.threshold * 2) / 2,
    current: m.setting ? current[m.setting] : null
  }));
}

// calibrationHTML compares the owner's verdicts with the numbers.
export function calibrationHTML(c, config) {
  const counts =
    `${c.films} film${c.films === 1 ? '' : 's'}: ${c.fine} fine, ${c.soft} soft or a little soft, ` +
    `${c.banding} banding, ${c.other} other`;
  if (!c.enough) {
    return (
      '<h4>Your verdicts against the numbers</h4>' +
      `<p class="setting-desc">${escapeHTML(counts)}. Judge at least 3 fine and 3 soft ` +
      'sections (here or on other movies) and the numbers that tell them apart are suggested.</p>'
    );
  }
  const rows = suggestions(c, config)
    .map(
      m =>
        `<tr><td>${escapeHTML(m.name)}</td><td>${m.threshold.toFixed(2)}</td>` +
        `<td>${(100 * m.accuracy).toFixed(0)}%</td>` +
        `<td>${m.soft_max.toFixed(2)} / ${m.fine_min.toFixed(2)}</td>` +
        `<td>${m.setting ? `now ${m.current}` : 'no setting yet'}</td>` +
        `<td>${
          m.setting
            ? `<button type="button" class="accept-calibration" data-setting="${m.setting}" data-value="${m.value}">Use ${m.value}</button>`
            : ''
        }</td></tr>`
    )
    .join('');
  return (
    '<h4>Your verdicts against the numbers</h4>' +
    `<p class="setting-desc">${escapeHTML(counts)}. A section at or above the threshold is fine, below it soft; ` +
    'the best separating measure is first. Accepting a VMAF threshold makes it the setting for the next encodes.</p>' +
    '<table class="quality-table"><thead><tr><th>Measure</th><th>Threshold</th><th>Sorted right</th>' +
    '<th>Highest soft / lowest fine</th><th>Setting</th><th></th></tr></thead>' +
    `<tbody>${rows}</tbody></table>` +
    '<button type="button" id="btn-reject-calibration">Not now</button>'
  );
}

// showCalibration fills the calibration block once the verdicts are read.
async function showCalibration() {
  const host = byID('quality-calibration');
  if (!host) return;
  try {
    const c = await go()?.GetCalibration();
    if (!c || c.films === 0 || calibrationKey(c) === rejected.key) {
      host.innerHTML = '';
      return;
    }
    host.innerHTML = calibrationHTML(c, await go()?.GetConfig());
    host.dataset.key = calibrationKey(c);
  } catch (e) {
    console.error('calibration:', e);
  }
}

// openQuality shows the dialog for a ripped movie.
export async function openQuality(id) {
  open.id = id;
  byID('quality-body').textContent = 'Loading…';
  showModal('modal-quality');
  try {
    render(id, await go()?.GetQuality(id));
  } catch (e) {
    byID('quality-body').textContent = `Could not read the measurements: ${e}`;
  }
}

// refreshQuality redraws the open dialog after the data changed.
export async function refreshQuality() {
  if (!open.id || byID('modal-quality').classList.contains('hidden')) return;
  try {
    render(open.id, await go()?.GetQuality(open.id));
  } catch (e) {
    console.error('quality dialog:', e);
  }
}

export function setupQuality() {
  byID('btn-close-quality').addEventListener('click', hideModal);
  byID('quality-body').addEventListener('click', async event => {
    const verdict = event.target.closest('.verdict-btn');
    if (verdict) {
      const at = Number(verdict.parentElement.dataset.at);
      const clear = verdict.classList.contains('active');
      try {
        await go()?.SetSectionVerdict(
          open.id,
          at,
          clear ? '' : verdict.dataset.verdict
        );
        await refreshQuality();
      } catch (e) {
        byID('quality-note').textContent = String(e);
      }
      return;
    }
    const accept = event.target.closest('.accept-calibration');
    if (accept) {
      try {
        await go()?.AcceptCalibration(
          accept.dataset.setting,
          Number(accept.dataset.value)
        );
        byID('quality-note').textContent =
          `Saved: ${accept.dataset.setting} is now ${accept.dataset.value}. ` +
          'The next encodes are tuned to it.';
        showCalibration();
      } catch (e) {
        byID('quality-note').textContent = String(e);
      }
      return;
    }
    if (event.target.closest('#btn-reject-calibration')) {
      rejected.key = byID('quality-calibration').dataset.key || '';
      byID('quality-calibration').innerHTML = '';
    }
  });
  byID('btn-measure-quality').addEventListener('click', async () => {
    try {
      await go()?.MeasureQuality(open.id);
      byID('quality-note').textContent =
        'Measuring: the movie card shows how far it is. The dialog updates when it is done.';
    } catch (e) {
      byID('quality-note').textContent = String(e);
    }
  });
}
