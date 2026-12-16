// Lightweight first-party visitor tracking. Sends page views, clicks and time
// on page to /api/track in small batches. It never records what is typed into
// a field - only what was clicked and where.

const ENDPOINT = '/api/track';
const FLUSH_MS = 5000;
const MAX_QUEUE = 100;
const MAX_BATCH = 50;

let queue = [];
let timer = null;
let pageStartedAt = 0;
let currentPath = null;

const safeStorage = (kind) => {
  try { return window[kind]; } catch { return null; }
};

const makeId = () =>
  (globalThis.crypto?.randomUUID?.() ?? `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`);

// visitorId persists across visits (same browser); sessionId lasts per tab session.
const getId = (kind, key) => {
  const store = safeStorage(kind);
  try {
    let id = store?.getItem(key);
    if (!id) {
      id = makeId();
      store?.setItem(key, id);
    }
    return id;
  } catch {
    return makeId();
  }
};

const ids = () => ({
  visitorId: getId('localStorage', 'tt_vid'),
  sessionId: getId('sessionStorage', 'tt_sid'),
});

const envelope = (events) => ({
  ...ids(),
  referrer: document.referrer || '',
  screen: `${window.screen?.width || 0}x${window.screen?.height || 0}`,
  language: navigator.language || '',
  events,
});

const send = (events, { beacon = false } = {}) => {
  if (!events.length) return;
  const body = JSON.stringify(envelope(events));
  try {
    if (beacon && navigator.sendBeacon) {
      // A JSON Blob keeps the content-type the gateway's body parser expects.
      if (navigator.sendBeacon(ENDPOINT, new Blob([body], { type: 'application/json' }))) return;
    }
    fetch(ENDPOINT, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body,
      credentials: 'include',
      keepalive: true,
    }).catch(() => {});
  } catch {
    /* tracking must never break the app */
  }
};

export const flush = ({ beacon = false } = {}) => {
  clearTimeout(timer);
  timer = null;
  while (queue.length) send(queue.splice(0, MAX_BATCH), { beacon });
};

const enqueue = (event) => {
  if (queue.length >= MAX_QUEUE) queue.shift();
  queue.push({ ts: Date.now(), path: currentPath || window.location.pathname, ...event });
  if (!timer) timer = setTimeout(() => flush(), FLUSH_MS);
};

// Best human-readable name for the clicked thing, without reading input values.
const describe = (el) => {
  const explicit = el.getAttribute('data-track');
  const text = (el.getAttribute('aria-label') || el.innerText || el.getAttribute('title') || el.getAttribute('alt') || '')
    .replace(/\s+/g, ' ')
    .trim();
  const isField = /^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName);
  return {
    trackId: explicit || '',
    label: isField ? el.getAttribute('name') || el.getAttribute('placeholder') || el.type || '' : text.slice(0, 100),
    tag: el.tagName.toLowerCase(),
    href: el.tagName === 'A' ? el.getAttribute('href') || '' : '',
  };
};

const onClick = (e) => {
  const target = e.target instanceof Element ? e.target : null;
  const el = target?.closest('a, button, [role="button"], [data-track], input[type="submit"], input[type="checkbox"], summary');
  if (!el) return;
  enqueue({ type: 'click', ...describe(el) });
};

const endPage = () => {
  if (currentPath === null) return;
  enqueue({ type: 'page_leave', path: currentPath, durationMs: Date.now() - pageStartedAt });
};

const onVisibility = () => {
  if (document.visibilityState === 'hidden') {
    endPage();
    pageStartedAt = Date.now(); // if the tab returns, time counts from now
    flush({ beacon: true });
  }
};

let started = false;
export const startTracking = () => {
  if (started || typeof window === 'undefined') return;
  // Respect browser privacy signals.
  if (navigator.doNotTrack === '1') return;
  started = true;
  document.addEventListener('click', onClick, { capture: true });
  document.addEventListener('visibilitychange', onVisibility);
  window.addEventListener('pagehide', () => { endPage(); flush({ beacon: true }); });
};

// Call on every route change (including the first load).
export const trackPageView = (path) => {
  if (!started) return;
  if (currentPath !== null && currentPath !== path) {
    enqueue({ type: 'page_leave', path: currentPath, durationMs: Date.now() - pageStartedAt });
  }
  currentPath = path;
  pageStartedAt = Date.now();
  enqueue({ type: 'page_view', path });
};

// Manual hook for important actions: trackEvent('entry_created').
export const trackEvent = (name, label = '') => {
  if (!started) return;
  enqueue({ type: 'custom', trackId: name, label });
};
