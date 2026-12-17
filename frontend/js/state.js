// state.js: what the page knows, and the bound backend.


// mkvauto Wails frontend
// Bound Go methods: window.go.ui.API.*
// Events from Go: via window.runtime.EventsOn

export const go = () => window.go?.ui?.API;
export const rt = () => window.runtime;
// ---- State ----

export const state = {
  drives: {}, // driveID -> DriveCard state
  queue: [], // array of QueueItem
  logs: [], // { time, source, level, message }
  logShown: [], // the entries the log popup shows
  // Log popup: the source it shows ('' = everything), or null when closed.
  logView: null,
  workers: [], // array of WorkerInfo
  encodeRunning: false,
  encodePaused: false,
  allPaused: false,
  // disc type modal
  // title select modal
  pendingTitleDrive: null,
  pendingTitles: [],
  // preset manager
  presets: { custom: [], builtin: [] },
  presetAssignTarget: null, // discType int being assigned
  config: {},
  rips: [],
  // Target drive: its settings, space and movie tasks (uploads and
  // checks before deleting raw rips), and the movies on it.
  archiveStatus: { tasks: [] },
  archiveMovies: [],
  archiveError: '',
  // This machine's CPU, memory and GPU use.
  stats: null,
  storage: [], // GetStorage: the disks, each with its drive temperature
  // TMDB prompts
  promptEvent: null,
  promptDrive: null,
  // What the movie dialogs are editing instead of answering a rip's
  // question: { kind: 'drive' | 'rip' | 'archive', id, movieID }, or null.
  editTarget: null,
  artwork: {},
  // Damaged discs: failed rips that can be recovered, recoveries running,
  // and those that are over (GetRecoveries, event recovery:update).
  recoveries: [],
  // Artwork saves made from this page, so cards reload their images.
  artworkRev: 0
};
