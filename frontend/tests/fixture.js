// The fake backend: methods answer from `answers` (a value or a function)
// and every call is recorded in window.__calls. Events are sent with
// window.__emit(name, payload).
const { test: base, expect } = require('@playwright/test');

const defaults = {
  GetConfig: {},
  GetQueueItems: [],
  GetRippedMovies: [],
  GetRecoveries: [],
  GetWorkers: [],
  GetStorage: [],
  GetSystemStats: null,
  GetTargetStatus: null,
  GetArchiveStatus: { tasks: [] },
  GetArchive: [],
  GetWhenDone: '',
  HasKeyDB: true,
  GetUpdate: {},
  GetKnowledgeSummary: { findings: 0, bad: 0, good: 0 },
  SystemCheck: [],
  GetLogs: []
};

const test = base.extend({
  backend: async ({ page }, use) => {
    const backend = {
      answers: { ...defaults },
      // Answers the page gets from the start: set before page.goto.
      async start(answers = {}) {
        await page.addInitScript(
          ({ defaults, answers }) => {
            const merged = { ...defaults, ...answers };
            window.__calls = [];
            window.__answers = merged;
            const handlers = {};
            window.__emit = (name, payload) =>
              (handlers[name] || []).forEach(fn => fn(payload));
            window.runtime = {
              EventsOn: (name, fn) => (handlers[name] ||= []).push(fn)
            };
            window.go = {
              ui: {
                API: new Proxy(
                  {},
                  {
                    get: (_, method) => async (...args) => {
                      window.__calls.push([method, args]);
                      return merged[method] ?? null;
                    }
                  }
                )
              }
            };
          },
          { defaults, answers }
        );
        await page.goto('/index.html');
        await page.locator('#app, main').first().waitFor();
      },
      // set changes what a method answers from now on.
      set: (method, value) =>
        page.evaluate(([m, v]) => (window.__answers[m] = v), [method, value]),
      emit: (name, payload) =>
        page.evaluate(([n, p]) => window.__emit(n, p), [name, payload]),
      calls: method =>
        page.evaluate(
          m => window.__calls.filter(c => c[0] === m).map(c => c[1]),
          method
        )
    };
    await use(backend);
  }
});

module.exports = { test, expect };
