// ── DAMP Dashboard — SPA Router + SSE ──────────────────

const views = {
  '/': { titleKey: 'overview', render: renderOverview },
  '/projects': { titleKey: 'projects', render: renderProjects },
  '/databases': { titleKey: 'databases', render: renderDatabases },
  '/logs': { titleKey: 'logs', render: renderLogs },
};

let currentView = '/';
let currentQuery = {};
let sseConnection = null;
let containers = [];
let activeTLD = 'test';

function parseHashRoute(raw) {
  var clean = raw || '/';
  var qIdx = clean.indexOf('?');
  var params = {};
  if (qIdx >= 0) {
    var qs = clean.slice(qIdx + 1);
    clean = clean.slice(0, qIdx) || '/';
    qs.split('&').forEach(function(pair) {
      var kv = pair.split('=');
      if (kv[0]) params[decodeURIComponent(kv[0])] = decodeURIComponent(kv[1] || '');
    });
  }
  return { path: clean, query: params };
}

function updateSidebarLinks(tld) {
  if (!tld || tld === activeTLD) return;
  activeTLD = tld;
  var pma = document.getElementById('link-pma');
  var mail = document.getElementById('link-mail');
  if (pma) pma.href = 'https://pma.' + tld;
  if (mail) mail.href = 'https://mail.' + tld;
}

// ── Router ─────────────────────────────────────────────
function navigate(rawHash) {
  var parsed = parseHashRoute(rawHash);
  currentView = parsed.path;
  currentQuery = parsed.query;
  const view = views[currentView] || views['/'];

  document.querySelectorAll('.nav-item').forEach(function(el) {
    el.classList.toggle('active', el.getAttribute('href') === '#' + currentView);
  });

  document.getElementById('page-title').textContent = t(view.titleKey);

  const container = document.getElementById('view');
  container.innerHTML = '';
  view.render(container, currentQuery);
}

// ── SSE: Real-time container updates ───────────────────
function connectSSE() {
  if (sseConnection) sseConnection.close();

  sseConnection = new EventSource('/api/events');

  sseConnection.addEventListener('container-status', function(event) {
    try {
      containers = JSON.parse(event.data) || [];
      updateStatusBar();
      // Refresh Overview smoothly without mixing core services into the Projects list
      if (currentView === '/' && typeof refreshOverviewFromSSE === 'function') {
        refreshOverviewFromSSE(containers);
      }
    } catch (e) {
      console.error('SSE JSON parse error:', e);
    }
  });

  sseConnection.onerror = function() {
    sseConnection.close();
    setTimeout(connectSSE, 5000);
  };
}

function updateStatusBar() {
  var running = containers.filter(function(c) { return c.state === 'running'; }).length;
  var indicator = document.getElementById('status-indicator');
  if (!indicator) return;
  var dot = indicator.querySelector('.dot');
  dot.className = 'dot ' + (running > 0 ? 'running' : 'stopped');
  document.getElementById('container-count').textContent = running + ' ' + t('containers');
}

async function api(url, opts) {
  const res = await fetch(url, opts);
  if (!res.ok) {
    let msg = 'HTTP ' + res.status;
    try {
      const err = await res.json();
      msg = err.error || err.message || msg;
    } catch (e) {
      try {
        const text = await res.text();
        if (text) msg = text;
      } catch (_) {}
    }
    const error = new Error(msg);
    error.status = res.status;
    throw error;
  }
  return res.json();
}

// ── Init ───────────────────────────────────────────────
window.addEventListener('hashchange', function() {
  var raw = location.hash.slice(1) || '/';
  navigate(raw);
});

document.addEventListener('DOMContentLoaded', function() {
  connectSSE();
  var savedLang = localStorage.getItem('damp-lang') || 'en';
  setLang(savedLang);
});
