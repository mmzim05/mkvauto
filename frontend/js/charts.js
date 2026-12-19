// charts.js: small SVG charts for the quality dialog, drawn without a
// library. Marks are thin (2px lines, markers of 8px with a ring in the
// surface colour), the grid is a recessive hairline, and every mark has a
// native tooltip (<title>) and a hit area larger than itself.

import { escapeHTML } from './util.js';

// Series colours, the dark-surface steps of the palette in the dataviz
// skill (blue, orange, aqua, yellow, magenta, green, violet, red), always
// assigned in this order.
export const SERIES = [
  '#338ced',
  '#e76624',
  '#00a888',
  '#d28e05',
  '#e24d8b',
  '#0aac23',
  '#9887ef',
  '#eb6263'
];
const SURFACE = '#1e1e1e';
const GRID = '#343434';
const TEXT = '#b4b4b4';
const WIDTH = 640;
const HEIGHT = 220;
const PAD = { left: 44, right: 14, top: 12, bottom: 28 };

// clock is seconds as h:mm (or m:ss for the first hour's parts).
export function clock(seconds) {
  const s = Math.round(seconds);
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  return h ? `${h}:${String(m).padStart(2, '0')}` : `${m}:${String(s % 60).padStart(2, '0')}`;
}

// hoursMinutes is seconds as h:mm, for the axis of a film's timeline.
function hoursMinutes(seconds) {
  const minutes = Math.round(seconds / 60);
  return `${Math.floor(minutes / 60)}:${String(minutes % 60).padStart(2, '0')}`;
}

// niceTicks are about count round values from lo to hi.
export function niceTicks(lo, hi, count = 4) {
  if (hi <= lo) return [lo];
  const raw = (hi - lo) / count;
  const power = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 5, 10].map(f => f * power).find(s => s >= raw);
  const ticks = [];
  for (let v = Math.ceil(lo / step) * step; v <= hi + 1e-9; v += step) {
    ticks.push(Number(v.toFixed(10)));
  }
  return ticks;
}

// lineChart draws series of {x, y, tip} points over a shared x axis in
// seconds. options: xMax, yMin, yMax, unit (after y tick values), marks
// ([{y, label}] reference lines, dashed, named at their right end), and
// dots (true: a marker on every point, for few points).
export function lineChart(series, options) {
  const { xMax, unit = '', marks = [], dots = true } = options;
  const values = series.flatMap(s => s.points.map(p => p.y)).concat(marks.map(m => m.y));
  const yMin = options.yMin ?? Math.min(...values);
  const yMax = options.yMax ?? Math.max(...values);
  const x = v => PAD.left + (v / xMax) * (WIDTH - PAD.left - PAD.right);
  const y = v =>
    HEIGHT - PAD.bottom - ((v - yMin) / (yMax - yMin || 1)) * (HEIGHT - PAD.top - PAD.bottom);
  const parts = [axes(x, y, xMax, yMin, yMax, unit)];
  for (const mark of marks) {
    parts.push(
      `<line x1="${PAD.left}" x2="${WIDTH - PAD.right}" y1="${y(mark.y)}" y2="${y(mark.y)}" ` +
        `stroke="${TEXT}" stroke-width="1.5" stroke-dasharray="6 4"/>` +
        `<text x="${WIDTH - PAD.right}" y="${y(mark.y) - 4}" text-anchor="end" ` +
        `fill="${TEXT}" font-size="10">${escapeHTML(mark.label)}</text>`
    );
  }
  for (const s of series) parts.push(seriesMarks(s, x, y, dots));
  return svg(parts.join(''), options.label);
}

// axes are the gridlines and the tick labels of both axes.
function axes(x, y, xMax, yMin, yMax, unit) {
  const out = [];
  for (const v of niceTicks(yMin, yMax)) {
    out.push(
      `<line x1="${PAD.left}" x2="${WIDTH - PAD.right}" y1="${y(v)}" y2="${y(v)}" ` +
        `stroke="${GRID}" stroke-width="1"/>` +
        `<text x="${PAD.left - 6}" y="${y(v) + 3}" text-anchor="end" fill="${TEXT}" ` +
        `font-size="10">${v}${unit}</text>`
    );
  }
  for (const v of niceTicks(0, xMax, 6)) {
    out.push(
      `<text x="${x(v)}" y="${HEIGHT - 8}" text-anchor="middle" fill="${TEXT}" ` +
        `font-size="10">${hoursMinutes(v)}</text>`
    );
  }
  return out.join('');
}

// seriesMarks is one series: its 2px line and, for a few points, markers
// with a surface ring and a bigger invisible hit area that carries the tip.
function seriesMarks(series, x, y, dots) {
  const points = series.points;
  const path = points.map((p, i) => `${i ? 'L' : 'M'}${x(p.x).toFixed(1)} ${y(p.y).toFixed(1)}`);
  const out = [
    `<path d="${path.join('')}" fill="none" stroke="${series.color}" stroke-width="2" ` +
      `stroke-linejoin="round" stroke-linecap="round"/>`
  ];
  for (const p of points) {
    const at = `cx="${x(p.x).toFixed(1)}" cy="${y(p.y).toFixed(1)}"`;
    if (dots) {
      out.push(`<circle ${at} r="4" fill="${series.color}" stroke="${SURFACE}" stroke-width="2"/>`);
    }
    out.push(
      `<circle ${at} r="10" fill="transparent"><title>${escapeHTML(p.tip || '')}</title></circle>`
    );
  }
  return out.join('');
}

// bucketChart draws bars (one per bucket of seconds, side by side for
// each series) from 0, capped at 24px, with a 4px rounded end.
export function barSeriesChart(series, options) {
  const { xMax, unit = '' } = options;
  const top = Math.max(...series.flatMap(s => s.points.map(p => p.y)), 1);
  const x = v => PAD.left + (v / xMax) * (WIDTH - PAD.left - PAD.right);
  const y = v => HEIGHT - PAD.bottom - (v / top) * (HEIGHT - PAD.top - PAD.bottom);
  const parts = [axes(x, y, xMax, 0, top, unit)];
  const slot = ((WIDTH - PAD.left - PAD.right) * options.bucket) / xMax;
  const width = Math.min(24, Math.max(1, (slot - 2) / series.length - 2));
  series.forEach((s, k) => {
    for (const p of s.points) {
      const left = x(p.x) + 1 + k * (width + 2);
      const h = HEIGHT - PAD.bottom - y(p.y);
      parts.push(
        `<rect x="${left.toFixed(1)}" y="${y(p.y).toFixed(1)}" width="${width.toFixed(1)}" ` +
          `height="${Math.max(h, 0).toFixed(1)}" rx="${Math.min(4, width / 2)}" fill="${s.color}">` +
          `<title>${escapeHTML(p.tip || '')}</title></rect>`
      );
    }
  });
  return svg(parts.join(''), options.label);
}

// stackBar is one horizontal bar split into parts, with a 2px surface gap
// between them; width is the bar's length for max (so two bars compare).
export function stackBar(parts, max, label) {
  const total = parts.reduce((sum, p) => sum + p.value, 0);
  const span = 560;
  let left = 0;
  const cells = parts.map(p => {
    const w = Math.max((p.value / max) * span, 0);
    const cell =
      `<rect x="${left.toFixed(1)}" y="0" width="${Math.max(w - 2, 1).toFixed(1)}" height="22" ` +
      `rx="4" fill="${p.color}"><title>${escapeHTML(p.tip)}</title></rect>`;
    left += w;
    return cell;
  });
  return (
    `<svg viewBox="0 0 ${span} 22" role="img" aria-label="${escapeHTML(label)} ` +
    `${total}" class="chart chart-bar">${cells.join('')}</svg>`
  );
}

function svg(inner, label = '') {
  return (
    `<svg viewBox="0 0 ${WIDTH} ${HEIGHT}" role="img" aria-label="${escapeHTML(label)}" ` +
    `class="chart">${inner}</svg>`
  );
}

// legend names the series of a chart with two or more.
export function legend(series) {
  if (series.length < 2) return '';
  return (
    '<div class="chart-legend">' +
    series
      .map(
        s =>
          `<span><i style="background:${s.color}"></i>${escapeHTML(s.name)}</span>`
      )
      .join('') +
    '</div>'
  );
}
