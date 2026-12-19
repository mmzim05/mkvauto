// Measures how the target drive page behaves while work runs: a long list
// of movies with posters, a stream of progress events (as rips and encodes
// send them) and a scroll. Run it by hand, it prints numbers and checks
// nothing about time: PERF=1 PERF_COVER=/path/cover.jpg npx playwright test perf
const fs = require('fs');
const { test, expect } = require('./fixture');

const movies = count =>
  Array.from({ length: count }, (_, i) => ({
    id: `Movie ${String(i).padStart(4, '0')} (2000) [tmdbid-${i}]`,
    movie_title: `Movie ${i} (2000)`,
    artwork: `Movie ${i} (2000) [tmdbid-${i}]`,
    disc_name: 'DISC',
    disc_type: 1,
    added_at: '2026-01-01T00:00:00Z'
  }));

test('scrolling the target drive page while progress events arrive', async ({
  page,
  backend
}) => {
  test.skip(!process.env.PERF, 'a measurement, not a check: set PERF=1');
  const cover = fs.readFileSync(process.env.PERF_COVER);
  await page.route('**/artwork/**', route =>
    route.fulfill({ body: cover, contentType: 'image/jpeg' })
  );
  await backend.start({
    GetArchiveStatus: { dir: '/target', tasks: [] },
    GetArchive: movies(400)
  });
  await page.getByRole('tab', { name: 'Target drive' }).click();
  await expect(page.locator('.board-archive .drive-card')).toHaveCount(400);
  await page.waitForTimeout(1500); // the posters load

  await page.evaluate(on => {
    window.__events = on;
    window.__long = [];
    window.__frames = [];
    new PerformanceObserver(list =>
      window.__long.push(...list.getEntries().map(e => e.duration))
    ).observe({ entryTypes: ['longtask'] });
    let last = performance.now();
    const tick = now => {
      window.__frames.push(now - last);
      last = now;
      requestAnimationFrame(tick);
    };
    requestAnimationFrame(tick);
    // Two rips and an encode: 20 progress events a second each.
    let n = 0;
    window.__timer = setInterval(() => {
      if (!window.__events) return;
      n++;
      for (const id of ['/dev/sr0', '/dev/sr1']) {
        window.__emit('rip:progress', {
          driveID: id, progress: (n % 1000) / 10, currentTitle: 1, totalTitles: 1
        });
      }
      window.__emit('encode:progress', { itemID: 'x', progress: (n % 1000) / 10 });
    }, 50);
  }, process.env.PERF_EVENTS !== '0');
  await page.evaluate(() => {
    window.__mutations = 0;
    new MutationObserver(list => (window.__mutations += list.length)).observe(
      document.getElementById('board'),
      { subtree: true, childList: true, attributes: true, characterData: true }
    );
  });
  const scrolled = await page.evaluate(async () => {
    const board = document.scrollingElement;
    const started = performance.now();
    for (let y = 0; y < 6000; y += 100) {
      board.scrollTop = y;
      await new Promise(r => requestAnimationFrame(r));
    }
    return performance.now() - started;
  });
  const result = await page.evaluate(() => {
    clearInterval(window.__timer);
    const frames = [...window.__frames].sort((a, b) => a - b);
    const sum = list => list.reduce((a, b) => a + b, 0);
    return {
      frames: frames.length,
      p50: frames[Math.floor(frames.length * 0.5)],
      p95: frames[Math.floor(frames.length * 0.95)],
      worst: frames[frames.length - 1],
      slowFrames: frames.filter(f => f > 20).length,
      longTasks: window.__long.length,
      longTaskMs: Math.round(sum(window.__long)),
      boardMutations: window.__mutations
    };
  });
  console.log('SCROLL', Math.round(scrolled), 'ms', JSON.stringify(result));
});
