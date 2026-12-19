# Page tests

Browser tests of `frontend/` against a fake backend: `fixture.js` fakes
`window.go.ui.API` and `window.runtime`, so no Go program or drive is
needed. The page is served as plain files.

```bash
cd frontend/tests
npm install
npx playwright install chromium   # once
npx playwright test
npm run lint        # names a module uses but does not import
```

A test calls `backend.start({ GetConfig: {...}, ... })` with the answers
the fake API gives, then `backend.emit(event, payload)` to send events from
the backend and `backend.calls(method)` to see what the page called.

`perf.spec.js` is a measurement, skipped unless `PERF=1`: it scrolls the target drive page (400 movies with posters) while rip and encode progress events arrive, and prints frame times and long tasks. `PERF_COVER` is a JPEG to serve as every poster; `PERF_EVENTS=0` runs it without the events. Used for #101.
