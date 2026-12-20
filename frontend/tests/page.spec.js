const { test, expect } = require('./fixture');

test('an empty page shows the board and no errors', async ({ page, backend }) => {
  const errors = [];
  page.on('pageerror', e => errors.push(e.message));
  await backend.start();
  await expect(page.getByRole('heading', { name: /MOVIES/ })).toBeVisible();
  expect(errors).toEqual([]);
});

test('a damaged disc offers Recover, and the button starts it', async ({
  page,
  backend
}) => {
  await backend.start();
  await backend.emit('disc:detected', { driveID: '/dev/sr0' });
  await backend.emit('recovery:update', {
    id: 'r1',
    device: '/dev/sr0',
    status: 'offered',
    disc_name: 'THE_GRINCH',
    movie_title: 'The Grinch (2018)',
    read_errors: 47,
    fraction: 0
  });
  await expect(page.getByText('Damaged', { exact: true })).toBeVisible();
  await expect(page.getByText('47 read errors')).toBeVisible();
  await page.getByTitle(/Recover the film/).click();
  expect(await backend.calls('StartRecovery')).toEqual([['/dev/sr0']]);
});

test('an automatic recovery that could not start says why', async ({
  page,
  backend
}) => {
  await backend.start();
  await backend.emit('disc:detected', { driveID: '/dev/sr0' });
  await backend.emit('recovery:update', {
    id: 'r1',
    device: '/dev/sr0',
    status: 'offered',
    read_errors: 3,
    error: '/mnt/build has 2 GB free'
  });
  await expect(
    page.getByText('Automatic recovery did not start: /mnt/build has 2 GB free')
  ).toBeVisible();
});

test('a recovered film shows its lost sections in red', async ({
  page,
  backend
}) => {
  await backend.start({
    GetRippedMovies: [
      {
        id: 'The Grinch (2018)',
        title: 'The Grinch (2018)',
        path: '/lib/The Grinch (2018) - Raw.mkv',
        recovery: {
          length: 5149,
          lost: 63.5,
          gaps: [{ at: 2797, lost: 7.3, chapter: 11 }]
        }
      }
    ]
  });
  await expect(page.getByText('Recovered', { exact: true })).toBeVisible();
  await expect(page.locator('.recovery-gap')).toHaveCount(1);
});

test('the log popup can show only the errors', async ({ page, backend }) => {
  await backend.start({
    GetLogs: [
      { time: '2026-12-17T10:00:00Z', source: '/dev/sr0', level: 'info', message: 'Scan done' },
      { time: '2026-12-17T10:00:01Z', source: '/dev/sr0', level: 'error', message: 'Rip failed' }
    ]
  });
  await backend.emit('disc:detected', { driveID: '/dev/sr0' });
  await page.locator('[data-action="logs"]').first().click();
  await expect(page.locator('.log-line')).toHaveCount(2);
  await page.locator('#log-level').selectOption('error');
  await expect(page.locator('.log-line')).toHaveCount(1);
  await expect(page.locator('.log-line.log-error')).toContainText('Rip failed');
});

test('saving settings sends the automatic recovery switch', async ({
  page,
  backend
}) => {
  await backend.start({
    GetConfig: { rawDir: '/raw', encodedDir: '/lib', recoveryAuto: false }
  });
  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  await page.getByLabel('Recover automatically').check();
  await page.getByRole('button', { name: 'Save' }).click();
  const [[settings]] = await backend.calls('UpdateAllSettings');
  expect(settings.recoveryAuto).toBe(true);
  expect(settings.encodedDir).toBe('/lib');
});

test('the report button saves a report and says where it is', async ({
  page,
  backend
}) => {
  await backend.start({
    CreateReport: {
      path: '/home/u/.mkvauto/reports/mkvauto-report-1.md',
      latest: '/home/u/.mkvauto/reports/latest.md',
      size: 1200,
      text: '# mkvauto problem report'
    }
  });
  await page.getByRole('button', { name: 'Report a problem' }).click();
  await page.locator('#report-note').fill('the encode is green');
  await page.getByRole('button', { name: 'Create report' }).click();
  await expect(page.locator('#report-path')).toHaveText(/mkvauto-report-1\.md/);
  await expect(page.locator('#report-help')).toContainText('latest.md');
  expect(await backend.calls('CreateReport')).toEqual([['', 'the encode is green']]);
});

test('a failed encode card reports about its own queue item', async ({
  page,
  backend
}) => {
  await backend.start({
    GetQueueItems: [
      {
        id: 'job1',
        title_name: 'Heat',
        status: 4,
        error: 'HandBrakeCLI failed',
        source_path: '/lib/Heat - Raw.mkv',
        dest_path: '/lib/Heat - Encoded.mkv'
      }
    ]
  });
  await page.getByTitle('Report this problem').click();
  await expect(page.locator('#report-about')).toHaveText('About: item job1');
});

test('a drive ripping extras says so on its tab', async ({
  page,
  backend
}) => {
  await backend.start();
  await backend.emit('disc:detected', { driveID: '/dev/sr1' });
  await backend.emit('rip:progress', {
    driveID: '/dev/sr1',
    progress: 40,
    currentTitle: 2,
    totalTitles: 2,
    titleName: 'Bonus',
    extras: true
  });
  await expect(page.getByText('Ripping extras')).toBeVisible();
  await backend.emit('rip:progress', {
    driveID: '/dev/sr1',
    progress: 10,
    currentTitle: 1,
    totalTitles: 2,
    titleName: 'Film',
    extras: false
  });
  await expect(page.getByText('Ripping extras')).toHaveCount(0);
});

test('F11 toggles the desktop window fullscreen', async ({ page, backend }) => {
  await backend.start();
  await page.evaluate(() => {
    window.calls = [];
    window.fullscreen = false;
    window.runtime.WindowIsFullscreen = async () => window.fullscreen;
    window.runtime.WindowFullscreen = () => window.calls.push('on');
    window.runtime.WindowUnfullscreen = () => window.calls.push('off');
  });
  await page.keyboard.press('F11');
  await expect.poll(() => page.evaluate(() => window.calls)).toEqual(['on']);
  await page.evaluate(() => (window.fullscreen = true));
  await page.keyboard.press('F11');
  await expect
    .poll(() => page.evaluate(() => window.calls))
    .toEqual(['on', 'off']);
});

const worker = extra => ({
  id: 'w1',
  name: 'shire',
  online: true,
  enabled: true,
  auto_encode: true,
  version: '0.2.0',
  outdated: true,
  ...extra
});

test('an updating worker waits, then shows its download and steps', async ({
  page,
  backend
}) => {
  await backend.start({ GetWorkers: [worker({ updating: true })] });
  const card = page.locator('.worker-card, #workers-list > *').first();
  await expect(card.getByText('Waiting for its job to end')).toBeVisible();

  await backend.set('GetWorkers', [
    worker({
      updating: true,
      update_progress: { stage: 'downloading', done: 5000000, total: 20000000 }
    })
  ]);
  await page.evaluate(() => window.__emit('workers:update', {}));
  await expect(card.getByText(/Downloading 5\.0 MB of 20 MB/)).toBeVisible();
  const fill = card.locator('.worker-update-steps .progress-bar-fill');
  await expect(fill).toHaveAttribute('style', /width:25\.0%/);

  await backend.set('GetWorkers', [
    worker({ updating: true, update_progress: { stage: 'restarting' } })
  ]);
  await page.evaluate(() => window.__emit('workers:update', {}));
  await expect(card.getByText('Restarting')).toBeVisible();

  await backend.set('GetWorkers', [worker({ outdated: false })]);
  await page.evaluate(() => window.__emit('workers:update', {}));
  await expect(card.locator('.worker-update-steps')).toBeHidden();
});

test('an extra is named with its film and a movie shows its extras', async ({
  page,
  backend
}) => {
  await backend.start({
    GetQueueItems: [
      {
        id: 'q1',
        status: 0,
        extra: true,
        movie: 'Heat (1995)',
        movie_title: 'Heat (1995)',
        title_name: 'Making of',
        disc_type: 1,
        source_path: '/lib/Heat/.raw-extras/Making of.mkv'
      }
    ],
    GetRippedMovies: [
      {
        id: 'Heat (1995)',
        movie_title: 'Heat (1995)',
        path: '/lib/Heat/Heat - Raw.mkv',
        disc_type: 1,
        extras: [
          { name: 'Making of', raw: '/r', encoded: '/e' },
          { name: 'Extra 1', raw: '/r2' }
        ]
      }
    ]
  });
  await expect(page.getByText('Heat (1995) · Making of')).toBeVisible();
  await expect(page.getByText('2 extras', { exact: true })).toBeVisible();
});

test('progress events do not rebuild the target drive cards', async ({
  page,
  backend
}) => {
  const movies = Array.from({ length: 50 }, (_, i) => ({
    id: `Movie ${i} (2000)`,
    movie_title: `Movie ${i} (2000)`,
    artwork: `Movie ${i} (2000)`,
    added_at: '2026-01-01T00:00:00Z'
  }));
  await backend.start({
    GetArchiveStatus: { dir: '/target', tasks: [] },
    GetArchive: movies
  });
  await page.getByRole('tab', { name: 'Target drive' }).click();
  await expect(page.locator('.board-archive .drive-card')).toHaveCount(50);
  await page.waitForTimeout(500); // the page settles
  await page.evaluate(() => {
    window.__changes = 0;
    new MutationObserver(list => (window.__changes += list.length)).observe(
      document.getElementById('board'),
      { subtree: true, childList: true, attributes: true, characterData: true }
    );
    for (let n = 0; n < 20; n++) {
      window.__emit('rip:progress', {
        driveID: '/dev/sr0',
        progress: n,
        currentTitle: 1,
        totalTitles: 1
      });
    }
  });
  await page.waitForTimeout(200);
  expect(await page.evaluate(() => window.__changes)).toBe(0);

  // A changed list does draw again.
  await backend.set('GetArchive', movies.slice(1));
  await page.evaluate(() => window.__emit('archive:changed', {}));
  await expect(page.locator('.board-archive .drive-card')).toHaveCount(49);
});

// qualityFixture is the data of a 2.5 hour film: 16 sections, 300 bitrate
// buckets, three streams.
const qualityFixture = () => ({
  version: 1,
  measured: '2026-12-18T20:00:00Z',
  duration: 9000,
  raw: {
    bytes: 30e9,
    streams: [
      { index: 0, type: 'video', codec: 'h264', bytes: 24e9 },
      { index: 1, type: 'audio', codec: 'truehd', language: 'eng', bytes: 5e9 },
      { index: 2, type: 'subtitle', codec: 'hdmv_pgs_subtitle', language: 'eng', bytes: 1e9 }
    ],
    bitrate: Array.from({ length: 300 }, (_, i) => 20000 + 5000 * Math.sin(i / 9))
  },
  encoded: {
    bytes: 6e9,
    streams: [
      { index: 0, type: 'video', codec: 'av1', bytes: 1e9 },
      { index: 1, type: 'audio', codec: 'ac3', language: 'eng', bytes: 0.5e9 }
    ],
    bitrate: Array.from({ length: 300 }, (_, i) => 1500 + 300 * Math.sin(i / 7))
  },
  sections: Array.from({ length: 16 }, (_, i) => ({
    at: 300 + i * 540,
    seconds: 6,
    kind: i % 2 ? 'grain' : 'busy',
    vmaf: 97 - (i % 5) * 1.5,
    vmaf_min: 90 - (i % 5),
    psnr: 42 - (i % 4),
    ssim: 0.99,
    detail: 0.95 - (i % 6) * 0.03,
    has_detail: true,
    has_grain: true,
    raw_fine: 4 + (i % 3),
    encoded_fine: 4.2 + (i % 3),
    raw_coarse: 6,
    encoded_coarse: 6.1,
    thumb: i === 3 ? 'section-1920.jpg' : ''
  }))
});

test('the quality dialog draws the numbers and the charts of a film', async ({
  page,
  backend
}) => {
  await backend.start({
    GetRippedMovies: [
      {
        id: 'Heat (1995) [tmdbid-949]',
        movie_title: 'Heat (1995)',
        path: '/lib/Heat/Heat - Raw.mkv',
        encoded_path: '/lib/Heat/Heat - Encoded.mkv',
        disc_type: 1
      }
    ],
    GetQuality: qualityFixture()
  });
  await page.getByTitle('Quality: the encode against the raw').click();
  const dialog = page.locator('#modal-quality');
  await expect(dialog.getByText('Quality: Heat (1995)')).toBeVisible();
  await expect(dialog.getByText(/6\.0 GB of 30 GB \(20%\)/)).toBeVisible();
  await expect(dialog.getByText(/VMAF/).first()).toBeVisible();
  await expect(dialog.locator('svg.chart:not(.chart-bar)')).toHaveCount(4);
  await expect(dialog.locator('svg.chart-bar')).toHaveCount(2);
  // 16 sections, one marker and one hit area each, in the VMAF chart.
  await expect(
    dialog.locator('svg.chart:not(.chart-bar)').first().locator('circle')
  ).toHaveCount(32);
  // The bitrate chart has a bar for each of the 300 buckets, twice.
  await expect(dialog.locator('svg.chart:not(.chart-bar) rect')).toHaveCount(600);
  await expect(dialog.locator('.quality-thumbs img')).toHaveCount(1);
  await expect(dialog.locator('.quality-table tbody tr')).toHaveCount(16);
  expect(await backend.calls('GetQuality')).toEqual([['Heat (1995) [tmdbid-949]']]);

  await dialog.getByRole('button', { name: 'Measure sections' }).click();
  expect(await backend.calls('MeasureQuality')).toEqual([['Heat (1995) [tmdbid-949]']]);
});

test('the owner judges a worst section and the calibration compares the verdicts with the numbers', async ({
  page,
  backend
}) => {
  const quality = qualityFixture();
  quality.sections[3].verdict = 'soft';
  await backend.start({
    GetRippedMovies: [
      {
        id: 'Heat (1995) [tmdbid-949]',
        movie_title: 'Heat (1995)',
        path: '/lib/Heat/Heat - Raw.mkv',
        encoded_path: '/lib/Heat/Heat - Encoded.mkv',
        disc_type: 1
      }
    ],
    GetQuality: quality,
    GetCalibration: {
      films: 2, fine: 4, soft: 3, banding: 1, other: 0, enough: true,
      measures: [
        { name: 'VMAF mean', setting: 'tuningVMAFMean', threshold: 94.25, accuracy: 1, fine_min: 95.5, soft_max: 93 },
        { name: 'XPSNR', threshold: 41.2, accuracy: 0.83, fine_min: 41.5, soft_max: 41.9 }
      ]
    },
    GetConfig: { rawDir: '/raw', encodedDir: '/lib' }
  });
  await page.getByTitle('Quality: the encode against the raw').click();
  const dialog = page.locator('#modal-quality');
  const group = dialog.locator('.verdicts');
  await expect(group.locator('button')).toHaveText(['Fine', 'A little soft', 'Soft', 'Banding', 'Other']);
  // The saved verdict is pressed.
  await expect(group.getByRole('button', { name: 'Soft', exact: true })).toHaveAttribute('aria-pressed', 'true');

  await group.getByRole('button', { name: 'Fine' }).click();
  expect(await backend.calls('SetSectionVerdict')).toEqual([['Heat (1995) [tmdbid-949]', 1920, 'fine']]);
  // Pressing the verdict that is set takes it back.
  await group.getByRole('button', { name: 'Soft', exact: true }).click();
  expect((await backend.calls('SetSectionVerdict')).at(-1)).toEqual(['Heat (1995) [tmdbid-949]', 1920, '']);

  const calibration = dialog.locator('#quality-calibration');
  await expect(calibration.getByText('2 films: 4 fine, 3 soft or a little soft, 1 banding, 0 other')).toBeVisible();
  await expect(calibration.locator('tbody tr')).toHaveCount(2);
  await expect(calibration.getByText('now 96')).toBeVisible();
  await expect(calibration.getByText('no setting yet')).toBeVisible();
  await calibration.getByRole('button', { name: 'Use 94.5' }).click();
  expect(await backend.calls('AcceptCalibration')).toEqual([['tuningVMAFMean', 94.5]]);

  await calibration.getByRole('button', { name: 'Not now' }).click();
  await expect(calibration.locator('table')).toHaveCount(0);
});

test('with too few verdicts the calibration says how many are needed', async ({ page, backend }) => {
  await backend.start({
    GetRippedMovies: [{ id: 'Heat (1995) [tmdbid-949]', movie_title: 'Heat (1995)',
      path: '/lib/Heat/Heat - Raw.mkv', encoded_path: '/lib/Heat/Heat - Encoded.mkv', disc_type: 1 }],
    GetQuality: qualityFixture(),
    GetCalibration: { films: 1, fine: 1, soft: 0, banding: 0, other: 0, enough: false, measures: [] }
  });
  await page.getByTitle('Quality: the encode against the raw').click();
  await expect(page.locator('#quality-calibration').getByText('Judge at least 3 fine and 3 soft')).toBeVisible();
});

test('a movie with no saved measurements offers to measure it', async ({
  page,
  backend
}) => {
  await backend.start({
    GetRippedMovies: [
      {
        id: 'Old (1990)',
        path: '/lib/Old/Old - Raw.mkv',
        encoded_path: '/lib/Old/Old - Encoded.mkv',
        disc_type: 1
      }
    ]
  });
  await page.getByTitle('Quality: the encode against the raw').click();
  await expect(page.getByText('Nothing is measured for this movie yet')).toBeVisible();
  await expect(page.locator('#modal-quality svg.chart')).toHaveCount(0);
});

const ripItem = extra => ({
  id: 'q1',
  status: 0,
  analyzing: true,
  movie_title: 'A Charlie Brown Christmas (1965)',
  title_name: 'A Charlie Brown Christmas',
  artwork: 'A Charlie Brown Christmas (1965) [tmdbid-13187]',
  disc_type: 1,
  source_path: '/lib/CB/CB - Raw.mkv',
  ...extra
});

test('a title is one card: a ripping drive hides its queue item and its rip', async ({
  page,
  backend
}) => {
  await backend.start({
    GetQueueItems: [ripItem()],
    GetRippedMovies: [
      {
        id: 'A Charlie Brown Christmas (1965) [tmdbid-13187]',
        movie_title: 'A Charlie Brown Christmas (1965)',
        path: '/lib/CB/CB - Raw.mkv',
        disc_type: 1
      }
    ]
  });
  const cards = page.locator('.drive-card');
  await expect(cards).toHaveCount(1); // the queue's, before the drive shows it
  await backend.emit('disc:detected', { driveID: '/dev/sr1' });
  await backend.emit('scan:complete', {
    driveID: '/dev/sr1',
    discName: 'CHARLIE_BROWN_XMAS',
    discType: 'Blu-ray'
  });
  await backend.emit('drive:movie', {
    driveID: '/dev/sr1',
    title: 'A Charlie Brown Christmas (1965)'
  });
  await backend.emit('drive:artwork', {
    driveID: '/dev/sr1',
    artwork: 'A Charlie Brown Christmas (1965) [tmdbid-13187]'
  });
  await backend.emit('rip:progress', {
    driveID: '/dev/sr1',
    progress: 40,
    currentTitle: 2,
    totalTitles: 2,
    titleName: 'Making of',
    extras: true
  });
  // One card for the title: the drive's.
  await expect(page.getByText('Ripping extras')).toBeVisible();
  await expect(
    page.locator('.drive-card', { hasText: 'A Charlie Brown Christmas (1965)' })
  ).toHaveCount(1);

  // The disc is done: the card moves to the queue (the same title, one card).
  await backend.emit('rip:complete', { driveID: '/dev/sr1' });
  await expect(page.getByText('Ripping extras')).toHaveCount(0);
  await expect(
    page.locator('.drive-card', { hasText: 'A Charlie Brown Christmas (1965)' })
  ).toHaveCount(1);
  await expect(page.locator('.drive-card[data-kind="encode"]')).toHaveCount(1);
});

test('the encoder tuning settings show their defaults, save in stored units and reset', async ({
  page,
  backend
}) => {
  await backend.start({
    GetConfig: { rawDir: '/raw', encodedDir: '/lib', tuningDetailLoss: 0.03 },
    GetKnowledgeSummary: { findings: 9, bad: 4, good: 5 }
  });
  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  await page.getByRole('tab', { name: 'Encoding' }).click();
  await expect(page.getByLabel('Encoder tuning spots')).toBeVisible();
  await expect(page.locator('#tuning-ledger')).toContainText('9 findings (4 known bad');
  await expect(page.locator('#setting-tuningCapHours')).toHaveValue('6');
  await expect(page.locator('#setting-tuningTargetHours')).toHaveValue('4');
  // Unset values show the defaults; a stored one shows in percent.
  await expect(page.locator('#setting-tuningMinSaving')).toHaveValue('35');
  await expect(page.locator('#setting-tuningVMAFMean')).toHaveValue('96');
  await expect(page.locator('#setting-tuningDetailLoss')).toHaveValue('3');

  await page.locator('#setting-tuningMinSaving').fill('45');
  await page.locator('#setting-tuningSoftness').fill('8');
  await page.getByRole('button', { name: 'Save' }).click();
  const [[saved]] = await backend.calls('UpdateAllSettings');
  expect(saved.tuningMinSaving).toBeCloseTo(0.45);
  expect(saved.tuningSoftness).toBeCloseTo(0.08);
  expect(saved.tuningDetailLoss).toBeCloseTo(0.03);
  expect(saved.tuningVMAFMean).toBe(96);
  expect(saved.tuningAttempts).toBe(6);

  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  await page.getByRole('tab', { name: 'Encoding' }).click();
  await page.getByRole('button', { name: 'Reset to defaults' }).click();
  await expect(page.locator('#setting-tuningMinSaving')).toHaveValue('35');
  await expect(page.locator('#setting-tuningDetailLoss')).toHaveValue('2');
});

test('the test clips folder is a setting and a film shows it has its clips', async ({
  page,
  backend
}) => {
  await backend.start({
    GetConfig: { rawDir: '/raw', encodedDir: '/lib', clipsDir: '/project/testclips' },
    GetRippedMovies: [
      { id: 'Heat (1995)', path: '/lib/Heat/Heat - Raw.mkv', disc_type: 1, clips: true },
      { id: 'Alien (1979)', path: '/lib/Alien/Alien - Raw.mkv', disc_type: 1 }
    ]
  });
  await expect(page.locator('.card-tag', { hasText: 'Clips' })).toHaveCount(1);
  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  await page.getByRole('tab', { name: 'Encoding' }).click();
  await expect(page.locator('#setting-clips-dir')).toHaveValue('/project/testclips');
  await page.locator('#setting-clips-dir').fill('/elsewhere');
  await page.getByRole('button', { name: 'Save' }).click();
  const [[saved]] = await backend.calls('UpdateAllSettings');
  expect(saved.clipsDir).toBe('/elsewhere');
});

test('the tuned encode asks for a preset and sends the choice', async ({
  page,
  backend
}) => {
  await backend.start();
  await backend.emit('tune:preset', {
    driveID: 'encode:q1',
    movie: 'Moneyball (2011)',
    seconds: 10,
    options: [
      { name: 'quality', bytes: 9e9, seconds: 36000 },
      { name: 'balanced', bytes: 6e9, seconds: 30000 },
      { name: 'saver', bytes: 4e9, seconds: 21600 }
    ]
  });
  await expect(page.getByText('Moneyball (2011) is tuned.')).toBeVisible();
  await page.getByRole('button', { name: /Saver: 4.0 GB, 6.0 h/ }).click();
  expect(await backend.calls('SubmitTunePreset')).toEqual([['saver']]);
});
