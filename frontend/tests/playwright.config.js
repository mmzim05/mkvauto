// Tests of the page against a fake backend: the page is served as plain
// files and window.go / window.runtime are faked (fixture.js), so no Go
// program or drive is needed.
const { defineConfig } = require('@playwright/test');

module.exports = defineConfig({
  testDir: '.',
  testMatch: '*.spec.js',
  use: { baseURL: 'http://127.0.0.1:4173' },
  webServer: {
    command: `python3 -m http.server 4173 --bind 127.0.0.1 --directory ${process.env.FRONTEND_DIR || '..'}`,
    url: 'http://127.0.0.1:4173/index.html',
    reuseExistingServer: true
  }
});
