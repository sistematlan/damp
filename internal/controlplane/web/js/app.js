// ── DAMP Dashboard — SPA Router + SSE + Toast Feedback + Host Actions ──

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
let activeDNS = false;
let activePortForwarding = false;

// ── Global In-Flight Action Tracker (survives SSE & DOM re-renders) ──
const dampPending = Object.create(null);

function setPending(key, label) {
  dampPending[key] = { label: label || '...', ts: Date.now() };
}

function clearPending(key) {
  delete dampPending[key];
}

function getPending(key) {
  var entry = dampPending[key];
  if (!entry) return null;
  if (Date.now() - entry.ts > 90000) {
    delete dampPending[key];
    return null;
  }
  return entry;
}

// ── Global Persistent Sonner-Style Toast Stack ────────────
const activeToasts = Object.create(null);
let toastSeq = 0;
let toastStackHovered = false;

function initToastStackHover() {
  var root = document.getElementById('toast-root');
  if (!root || root._hoverBound) return;
  root._hoverBound = true;
  root.addEventListener('mouseenter', function() {
    toastStackHovered = true;
  });
  root.addEventListener('mouseleave', function() {
    toastStackHovered = false;
    Object.keys(activeToasts).forEach(function(id) {
      scheduleToastDismiss(id);
    });
  });
}

function scheduleToastDismiss(id) {
  var item = activeToasts[id];
  if (!item) return;
  if (item.timer) {
    clearTimeout(item.timer);
    item.timer = null;
  }
  if (item.kind === 'loading' || item.duration <= 0) return;
  if (toastStackHovered || document.hidden) return;
  item.timer = setTimeout(function() {
    dismissToast(id);
  }, item.duration);
}

function dismissToast(id) {
  var item = activeToasts[id];
  if (!item) return;
  if (item.timer) clearTimeout(item.timer);
  delete activeToasts[id];
  var el = item.el;
  if (!el) return;
  el.classList.remove('mounted');
  el.classList.add('leaving');
  setTimeout(function() {
    if (el.parentNode) el.parentNode.removeChild(el);
  }, 220);
}

function showToast(message, kind, opts) {
  if (!message) return null;
  initToastStackHover();
  var root = document.getElementById('toast-root');
  if (!root) return null;

  var options = opts || {};
  var toastKind = kind || 'info';
  var id = options.id || ('t-' + (++toastSeq));
  var defaultDuration = toastKind === 'error' ? 8500 : toastKind === 'loading' ? 0 : 3800;
  var duration = typeof options.duration === 'number' ? options.duration : defaultDuration;

  var iconHtml = '<span class="toast-icon">●</span>';
  if (toastKind === 'loading') {
    iconHtml = '<span class="btn-spinner toast-spinner" aria-hidden="true"></span>';
  } else if (toastKind === 'success') {
    iconHtml = '<span class="toast-icon">✓</span>';
  } else if (toastKind === 'error') {
    iconHtml = '<span class="toast-icon">✕</span>';
  } else {
    iconHtml = '<span class="toast-icon">⚡</span>';
  }

  var existing = activeToasts[id];
  var el = existing ? existing.el : document.createElement('div');
  el.className = 'toast-item toast-' + toastKind + (existing ? ' mounted' : '');
  el.setAttribute('data-toast-id', id);

  var detailHtml = options.detail
    ? '<div class="toast-detail">' + escapeHtml(options.detail) + '</div>'
    : '';
  var actionHtml = options.actionLabel
    ? '<button type="button" class="toast-action-btn"></button>'
    : '';

  el.innerHTML =
    '<div class="toast-lead">' + iconHtml + '</div>' +
    '<div class="toast-body">' +
      '<div class="toast-title">' + escapeHtml(message) + '</div>' +
      detailHtml +
    '</div>' +
    actionHtml +
    '<button type="button" class="toast-close" aria-label="Dismiss">&times;</button>';

  var closeBtn = el.querySelector('.toast-close');
  if (closeBtn) {
    closeBtn.onclick = function(e) {
      e.stopPropagation();
      dismissToast(id);
    };
  }
  if (options.actionLabel && typeof options.onAction === 'function') {
    var actBtn = el.querySelector('.toast-action-btn');
    if (actBtn) {
      actBtn.textContent = options.actionLabel;
      actBtn.onclick = function(e) {
        e.stopPropagation();
        var fn = options.onAction;
        dismissToast(id);
        fn();
      };
    }
  }

  if (!existing) {
    // Keep max 4 visible toasts so stack never clutters screen
    var keys = Object.keys(activeToasts);
    if (keys.length >= 4) {
      dismissToast(keys[0]);
    }
    root.appendChild(el);
    requestAnimationFrame(function() {
      el.classList.add('mounted');
    });
  } else if (existing.timer) {
    clearTimeout(existing.timer);
  }

  activeToasts[id] = {
    el: el,
    kind: toastKind,
    duration: duration,
    timer: null,
  };
  scheduleToastDismiss(id);
  return id;
}

document.addEventListener('visibilitychange', function() {
  if (!document.hidden) {
    Object.keys(activeToasts).forEach(function(id) {
      scheduleToastDismiss(id);
    });
  }
});

// ── Route & Sidebar Helpers ───────────────────────────────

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

function formatLocalHttpsUrl(host) {
  var portSuffix = activePortForwarding ? '' : ':8443';
  return 'https://' + host + portSuffix;
}

function updateSidebarLinks(tld, dnsActive, version, portForwarding) {
  activeTLD = tld || 'test';
  activeDNS = Boolean(dnsActive);
  if (typeof portForwarding === 'boolean') {
    activePortForwarding = portForwarding;
  }
  var suffix = activeDNS ? activeTLD : 'localhost';
  var pma = document.getElementById('link-pma');
  var mail = document.getElementById('link-mail');
  if (pma) pma.href = formatLocalHttpsUrl('pma.' + suffix);
  if (mail) mail.href = formatLocalHttpsUrl('mail.' + suffix);
  if (version) {
    var verEl = document.getElementById('sidebar-version');
    if (verEl) verEl.textContent = 'DAMP v' + version + ' · Host';
  }
}

async function openExternalUrl(event, targetUrl) {
  if (event) {
    event.preventDefault();
    event.stopPropagation();
  }
  if (!targetUrl) return;
  showToast(t('openingBrowser'), 'info', { detail: targetUrl, duration: 2200 });
  try {
    await api('/api/host/open', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ target: 'url', url: targetUrl }),
    });
  } catch (_) {
    window.open(targetUrl, '_blank', 'noopener');
  }
}

async function openQuickTool(event, svcId) {
  if (event) {
    event.preventDefault();
    event.stopPropagation();
  }
  var suffix = activeDNS ? activeTLD : 'localhost';
  var toastId = 'tool-' + svcId;

  if (svcId === 'mailpit') {
    var mailRunning = containers.some(function(c) {
      return (c.name === 'native-mailpit' || c.name === 'damp-mailpit') && c.state === 'running';
    });
    var webRunning = containers.some(function(c) {
      return (c.name === 'native-web' || c.name === 'damp-caddy') && c.state === 'running';
    });
    if (!mailRunning) {
      showToast('Mailpit: ' + t('startingTool'), 'loading', { id: toastId });
      try {
        await api('/api/services/mailpit/start', { method: 'POST' });
        if (!webRunning) {
          await api('/api/services/caddy/start', { method: 'POST' }).catch(function() {});
          webRunning = true;
        }
        showToast('Mailpit ' + t('running').toLowerCase(), 'success', { id: toastId, duration: 2400 });
        if (currentView === '/' && typeof renderOverview === 'function') {
          renderOverview(document.getElementById('view'), true);
        }
      } catch (e) {
        showToast(e.message, 'error', { id: toastId });
        return;
      }
    }
    var mailUrl = webRunning ? formatLocalHttpsUrl('mail.' + suffix) : 'http://127.0.0.1:8025';
    await openExternalUrl(null, mailUrl);
    return;
  }

  if (svcId === 'phpmyadmin') {
    var pmaRunning = containers.some(function(c) {
      return c.name === 'damp-phpmyadmin' && c.state === 'running';
    });
    var dockerAlive = Boolean(window.lastOverviewStatus && window.lastOverviewStatus.docker_running);
    if (!pmaRunning) {
      if (!dockerAlive) {
        showToast(t('pmaNeedsDocker'), 'info', {
          id: toastId,
          duration: 7000,
          actionLabel: '🐳 ' + t('startDockerBtn'),
          onAction: function() {
            if (typeof startHostDocker === 'function') startHostDocker();
          },
        });
        return;
      }
      showToast('PHPMyAdmin: ' + t('startingTool'), 'loading', { id: toastId });
      try {
        await api('/api/services/phpmyadmin/start', { method: 'POST' });
        showToast('PHPMyAdmin ' + t('running').toLowerCase(), 'success', { id: toastId, duration: 2400 });
      } catch (e) {
        showToast(e.message, 'error', { id: toastId });
        return;
      }
    }
    var proxyUp = containers.some(function(c) {
      return (c.name === 'native-web' || c.name === 'damp-caddy') && c.state === 'running';
    });
    var pmaUrl = proxyUp ? formatLocalHttpsUrl('pma.' + suffix) : 'http://127.0.0.1:8080';
    await openExternalUrl(null, pmaUrl);
  }
}

async function copyTextWithToast(event, text, label) {
  if (event) {
    event.preventDefault();
    event.stopPropagation();
  }
  if (!text) return;
  try {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      await navigator.clipboard.writeText(text);
    } else {
      throw new Error('fallback');
    }
  } catch (_) {
    var ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    try { document.execCommand('copy'); } catch (_) {}
    document.body.removeChild(ta);
  }
  showToast(t('copiedLabel') + ' ' + (label || text), 'success', { duration: 2200 });
}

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

// ── Live SSE Stream (Workloads + Projects + Runtime RAM) ──

function connectSSE() {
  if (sseConnection) sseConnection.close();

  sseConnection = new EventSource('/api/events');

  sseConnection.addEventListener('hybrid-state', function(event) {
    try {
      var payload = JSON.parse(event.data) || {};
      containers = payload.containers || [];
      updateStatusBar();
      if (currentView === '/' && typeof refreshOverviewFromHybridSSE === 'function') {
        refreshOverviewFromHybridSSE(payload);
      } else if (currentView === '/projects' && typeof refreshProjectsFromHybridSSE === 'function') {
        refreshProjectsFromHybridSSE(payload);
      }
    } catch (e) {
      console.error('SSE hybrid-state parse error:', e);
    }
  });

  sseConnection.addEventListener('container-status', function(event) {
    try {
      containers = JSON.parse(event.data) || [];
      updateStatusBar();
    } catch (e) {
      console.error('SSE container-status parse error:', e);
    }
  });

  sseConnection.onerror = function() {
    sseConnection.close();
    setTimeout(connectSSE, 3500);
  };
}

function updateStatusBar() {
  var running = containers.filter(function(c) { return c.state === 'running'; }).length;
  var indicator = document.getElementById('status-indicator');
  if (!indicator) return;
  var dot = indicator.querySelector('.dot');
  dot.className = 'dot ' + (running > 0 ? 'running' : 'stopped');
  document.getElementById('container-count').textContent = running + ' ' + t('active').toLowerCase();
}

// ── Shared Global Actions ─────────────────────────────────

async function triggerEcoPark() {
  var btn = document.getElementById('btn-eco-park');
  if (btn) btn.disabled = true;
  setPending('eco:park', t('ecoMeetBtn'));
  var toastId = showToast('⚡ ' + t('ecoMeetBtn') + '...', 'loading', { id: 'eco-park' });
  try {
    var res = await api('/api/adaptive/park', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({}),
    });
    var freedMB = res.estimated_freed_bytes ? Math.round(res.estimated_freed_bytes / 1048576) : 0;
    var count = (res.stopped && res.stopped.length) || 0;
    var msg = '⚡ ' + t('ecoParkedMsg') + (count > 0 ? ' (' + count + ' · ~' + freedMB + ' MiB)' : '');
    showToast(msg, 'success', { id: toastId });
    if (currentView === '/') renderOverview(document.getElementById('view'), true);
    if (currentView === '/projects') refreshProjectList();
  } catch (e) {
    showToast(e.message, 'error', { id: toastId });
  } finally {
    clearPending('eco:park');
    if (btn) btn.disabled = false;
  }
}

async function openOnHost(event, projectName, target) {
  if (event) event.stopPropagation();
  var btn = event && event.currentTarget;
  if (btn) btn.disabled = true;
  try {
    var res = await api('/api/host/open', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ project: projectName, target: target }),
    });
    if (target === 'editor') {
      showToast(projectName + ': ' + t('openedInEditor') + ' ' + (res.editor || 'Editor'), 'success', { duration: 2400 });
    } else if (target === 'folder') {
      showToast(projectName + ': ' + t('openedInFinder'), 'success', { duration: 2400 });
    } else if (target === 'terminal') {
      showToast(projectName + ': ' + t('openedInTerminal'), 'success', { duration: 2400 });
    }
  } catch (e) {
    showToast(e.message, 'error');
  } finally {
    if (btn) btn.disabled = false;
  }
}

function promptLinkProjectFolder(projectName, pendingFollowUp) {
  window._linkingProject = projectName;
  window._linkingFollowUp = pendingFollowUp || null;
  showToast(projectName + ': ' + t('linkFolderPrompt'), 'info', { id: 'link-' + projectName, duration: 5500 });
  if (typeof openFolderBrowser === 'function') {
    openFolderBrowser('link');
  } else {
    location.hash = '#/projects';
  }
}

async function toggleProjectPin(event, projectName) {
  if (event) event.stopPropagation();
  try {
    var res = await api('/api/projects/' + encodeURIComponent(projectName) + '/pin', { method: 'POST' });
    showToast(projectName + ': ' + (res.pinned ? '★ ' + t('pinnedMsg') : t('unpinnedMsg')), 'success', { duration: 2000 });
    if (currentView === '/') renderOverview(document.getElementById('view'), true);
    if (currentView === '/projects') refreshProjectList();
  } catch (e) {
    showToast(e.message, 'error');
  }
}

async function pruneUnlinkedProjects(event) {
  if (event) event.stopPropagation();
  if (!confirm(t('pruneUnlinkedConfirm'))) return;
  var toastId = showToast(t('pruneUnlinkedBtn') + '...', 'loading', { id: 'prune-unlinked' });
  try {
    var res = await api('/api/projects/prune-unlinked', { method: 'POST' });
    showToast(t('prunedUnlinkedMsg') + ' ' + (res.count || 0), 'success', {
      id: toastId,
      detail: (res.pruned || []).join(', '),
    });
    if (currentView === '/') renderOverview(document.getElementById('view'), true);
    if (currentView === '/projects') refreshProjectList();
  } catch (e) {
    showToast(e.message, 'error', { id: toastId });
  }
}

async function switchProjectPHP(event, projectName, newPhpVer) {
  if (event) event.stopPropagation();
  var sel = event && event.currentTarget;
  if (sel) sel.disabled = true;
  setPending('proj:' + projectName, 'PHP ' + newPhpVer);
  var toastId = showToast(projectName + ': ' + t('switchingPhp'), 'loading', { id: 'php-' + projectName });
  try {
    await api('/api/projects/' + encodeURIComponent(projectName) + '/runtime', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ php_version: newPhpVer }),
    });
    clearPending('proj:' + projectName);
    var rts = (window.lastOverviewStatus && window.lastOverviewStatus.runtimes) || [];
    var embeddedPhp = '8.4';
    var hasFpm = false;
    var canDownloadFpm = false;
    for (var i = 0; i < rts.length; i++) {
      if (rts[i].id === 'frankenphp' && rts[i].embedded_php) embeddedPhp = rts[i].embedded_php;
      if (rts[i].id === 'php@' + newPhpVer) {
        hasFpm = Boolean(rts[i].installed);
        canDownloadFpm = Boolean(rts[i].installable && !rts[i].installed);
      }
    }
    var toastOpts = { id: toastId };
    if (newPhpVer !== '5.6' && newPhpVer !== embeddedPhp && !hasFpm && canDownloadFpm) {
      toastOpts.detail = t('phpViaEmbeddedHint') + ' ' + embeddedPhp;
      toastOpts.duration = 6500;
      toastOpts.actionLabel = '⬇ + php@' + newPhpVer;
      toastOpts.onAction = function() { installNativeRuntime(null, 'php@' + newPhpVer); };
    }
    showToast(projectName + ': ' + t('phpSwitched') + ' ' + newPhpVer, 'success', toastOpts);
    if (currentView === '/') renderOverview(document.getElementById('view'), true);
    if (currentView === '/projects') refreshProjectList();
  } catch (e) {
    clearPending('proj:' + projectName);
    if (sel) sel.disabled = false;
    if (e.status === 428) {
      dismissToast(toastId);
      promptLinkProjectFolder(projectName, { php_version: newPhpVer });
      if (currentView === '/') renderOverview(document.getElementById('view'), true);
      return;
    }
    showToast(projectName + ': ' + e.message, 'error', { id: toastId });
    if (currentView === '/') renderOverview(document.getElementById('view'), true);
    if (currentView === '/projects') refreshProjectList();
  }
}

async function toggleProjectExecMode(event, projectName, currentMode) {
  if (event) event.stopPropagation();
  var nextMode = currentMode === 'docker' ? 'native' : 'docker';
  var btn = event && event.currentTarget;
  if (btn) btn.disabled = true;
  setPending('exec:' + projectName, nextMode);
  var toastId = showToast(projectName + ' → ' + nextMode.toUpperCase() + '...', 'loading', { id: 'exec-' + projectName });
  try {
    var res = await api('/api/projects/' + encodeURIComponent(projectName) + '/runtime', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ execution_mode: nextMode }),
    });
    clearPending('exec:' + projectName);
    showToast(projectName + ': ' + t('switchedExecMode') + ' ' + (res.execution_mode || nextMode).toUpperCase(), 'success', { id: toastId });
    if (currentView === '/') renderOverview(document.getElementById('view'), true);
    if (currentView === '/projects') refreshProjectList();
  } catch (e) {
    clearPending('exec:' + projectName);
    if (btn) btn.disabled = false;
    if (e.status === 428) {
      dismissToast(toastId);
      promptLinkProjectFolder(projectName, { execution_mode: nextMode });
      return;
    }
    showToast(projectName + ': ' + e.message, 'error', { id: toastId });
  }
}

async function installNativeRuntime(event, runtimeId) {
  if (event) event.stopPropagation();
  var btn = event && event.currentTarget;
  if (btn) btn.disabled = true;
  setPending('rt:' + runtimeId, runtimeId);
  var toastId = showToast(t('installingRuntime') + ' (' + runtimeId + ')', 'loading', { id: 'rt-' + runtimeId });
  if (currentView === '/' && typeof refreshRuntimesStripDOM === 'function') {
    refreshRuntimesStripDOM();
  }
  try {
    var item = await api('/api/runtimes/install', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ id: runtimeId }),
    });
    clearPending('rt:' + runtimeId);
    showToast(t('runtimeInstalled') + ' ' + item.label + ' ' + (item.version || ''), 'success', { id: toastId });
    if (currentView === '/') renderOverview(document.getElementById('view'), true);
  } catch (e) {
    clearPending('rt:' + runtimeId);
    showToast(runtimeId + ': ' + e.message, 'error', { id: toastId });
    if (currentView === '/') renderOverview(document.getElementById('view'), true);
  }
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

window.addEventListener('hashchange', function() {
  var raw = location.hash.slice(1) || '/';
  navigate(raw);
});

document.addEventListener('DOMContentLoaded', function() {
  initToastStackHover();
  connectSSE();
  setLang(currentLang);
});
