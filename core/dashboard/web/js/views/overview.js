// ── Overview View ──────────────────────────────────────

var lastOverviewStatus = null;

function getServiceInfo(containers, statusData) {
  var tld = (statusData && statusData.tld) || activeTLD || 'test';
  var dnsActive = Boolean(statusData && statusData.dns_active);

  var serviceMap = [
    { key: 'damp-caddy',      id: 'caddy',      label: 'Caddy',         desc: 'reverseProxy', url: '' },
    { key: 'damp-db',         id: 'mysql',      label: 'MySQL 8.4',     desc: 'databases',    url: '', port: '3306' },
    { key: 'damp-postgres',   id: 'postgres',   label: 'PostgreSQL 16', desc: 'databases',    url: '', port: '5432' },
    { key: 'damp-redis',      id: 'redis',      label: 'Redis 7',       desc: 'cache',        url: '', port: '6379' },
    { key: 'damp-phpmyadmin', id: 'phpmyadmin', label: 'PHPMyAdmin',    desc: 'dbManagement', url: 'https://pma.' + tld },
    { key: 'damp-mailpit',    id: 'mailpit',    label: 'Mailpit',       desc: 'emailTesting', url: 'https://mail.' + tld },
    { key: 'damp-dashboard',  id: 'dashboard',  label: 'Dashboard',     desc: 'controlPlane', url: 'https://damp.' + tld, controllable: false, badge: t('controlPlane') },
    { key: 'damp-dns',        id: 'dns',        label: '*.' + tld + ' DNS', desc: 'dns',      url: '', controllable: false, virtualState: dnsActive ? 'running' : 'stopped', badge: dnsActive ? t('hostService') : t('dnsMissingHint') }
  ];

  return serviceMap.map(function(info) {
    var container = null;
    for (var i = 0; i < containers.length; i++) {
      if (containers[i].name === info.key) { container = containers[i]; break; }
    }
    var state = info.virtualState || (container ? container.state : 'stopped');
    return {
      name: info.key,
      id: info.id,
      label: info.label,
      desc: t(info.desc),
      url: info.url,
      port: info.port || '',
      state: state,
      controllable: info.controllable !== false,
      badge: info.badge || ''
    };
  });
}

function renderServiceGrid(services) {
  return services.map(function(s, i) {
    var running = s.state === 'running';
    var action = running ? 'stop' : 'start';
    var control = s.controllable
      ? '<button class="btn btn-sm ' + (running ? 'btn-danger' : 'btn-primary') + ' service-control" data-service-action="' + escapeHtml(s.id) + '" onclick="serviceAction(event,\'' + escapeHtml(s.id) + '\',\'' + action + '\')">' + t(action) + '</button>'
      : '<span class="service-control-plane">' + escapeHtml(s.badge || t('controlPlane')) + '</span>';
    return '<div class="service-card fade-in stagger-' + ((i % 5) + 1) + '" data-service="' + escapeHtml(s.name) + '">' +
        '<div class="service-header">' +
          '<span class="dot ' + escapeHtml(s.state) + '"></span>' +
        '</div>' +
        '<div class="service-name">' + escapeHtml(s.label) + '</div>' +
        '<div class="service-desc">' + escapeHtml(s.desc) +
          (s.port ? ' · :' + escapeHtml(s.port) : '') +
        '</div>' +
        '<div class="service-actions">' + control +
          (s.url && running ? '<a href="' + escapeHtml(s.url) + '" target="_blank" rel="noopener" class="btn btn-sm">' + t('open') + '</a>' : '') +
        '</div>' +
      '</div>';
  }).join('');
}

function renderOverviewProjects(projects) {
  if (!projects || projects.length === 0) {
    return '<div class="empty p-20"><div class="empty-icon">⚙</div><div class="empty-text">' + t('noProjects') + '</div>' +
      '<div class="empty-hint"><a href="#/projects" class="text-accent">' + t('noProjectsHint') + ' →</a></div></div>';
  }
  return projects.map(function(p) {
    var running = p.status === 'running';
    var starting = p.status === 'starting';
    var dotClass = running ? 'running' : starting ? 'starting' : 'stopped';
    var nextAction = running ? 'stop' : 'start';
    return '<div class="container-row">' +
      '<div class="container-info">' +
        '<span class="dot ' + dotClass + '"></span>' +
        '<div>' +
          '<div class="container-name">' + escapeHtml(p.name) + '</div>' +
          '<div class="container-meta">' + escapeHtml(p.domain) + (p.template ? ' · ' + escapeHtml(p.template) : '') + '</div>' +
        '</div>' +
      '</div>' +
      '<div class="container-actions">' +
        (running ? '<a href="https://' + escapeHtml(p.domain) + '" target="_blank" rel="noopener" class="btn btn-sm no-underline">' + t('open') + ' ↗</a>' : '') +
        '<button class="btn btn-sm ' + (running ? 'btn-danger' : 'btn-primary') + '" onclick="overviewProjectToggle(event,\'' + escapeHtml(p.name) + '\',\'' + nextAction + '\')">' +
          (starting ? t('starting') : t(nextAction)) +
        '</button>' +
      '</div>' +
    '</div>';
  }).join('');
}

async function overviewProjectToggle(event, name, action) {
  event.stopPropagation();
  var btn = event.currentTarget;
  btn.disabled = true;
  btn.textContent = action === 'start' ? t('starting') : t('stopping');
  setActionNotice('', '');
  try {
    await api('/api/projects/' + encodeURIComponent(name) + '/' + action, { method: 'POST' });
    setActionNotice(name + ': ' + action, 'success');
    setTimeout(function() { renderOverview(document.getElementById('view')); }, 800);
  } catch (e) {
    btn.disabled = false;
    btn.textContent = t(action);
    if (e.status === 428) {
      location.hash = '#/projects';
      return;
    }
    setActionNotice(e.message, 'error');
  }
}

async function serviceAction(event, service, action) {
  event.stopPropagation();
  var btn = event.currentTarget;
  var original = btn.textContent;
  btn.disabled = true;
  btn.textContent = action === 'start' ? t('starting') : t('stopping');
  setActionNotice('', '');
  try {
    await api('/api/services/' + encodeURIComponent(service) + '/' + action, { method: 'POST' });
    setActionNotice(t('serviceActionComplete'), 'success');
    setTimeout(function() { renderOverview(document.getElementById('view')); }, 600);
  } catch (e) {
    btn.disabled = false;
    btn.textContent = original;
    setActionNotice(e.message, 'error');
  }
}

function setActionNotice(message, kind) {
  var notice = document.getElementById('action-notice');
  if (!notice) return;
  notice.textContent = message;
  notice.className = message ? 'action-notice ' + kind : 'action-notice hidden';
}

function formatRuntimeBytes(bytes) {
  if (!bytes) return '0 MiB';
  if (bytes >= 1073741824) return (bytes / 1073741824).toFixed(2) + ' GiB';
  return (bytes / 1048576).toFixed(1) + ' MiB';
}

function renderRuntimeObservability(data, containers) {
  var runtime = data.runtime || {};
  var measured = containers.filter(function(c) { return c.resources; }).sort(function(a, b) {
    return b.resources.memory_usage - a.resources.memory_usage;
  });
  var rows = measured.map(function(c) {
    var r = c.resources;
    var budget = r.memory_limited ? formatRuntimeBytes(r.memory_limit) : t('unbounded');
    var percent = r.memory_limited ? r.memory_percent.toFixed(0) + '%' : '—';
    return '<div class="runtime-row pressure-' + escapeHtml(r.pressure) + '">' +
      '<span class="runtime-name">' + escapeHtml(c.name) + '</span>' +
      '<span>' + formatRuntimeBytes(r.memory_usage) + ' / ' + budget + '</span>' +
      '<span>' + percent + '</span>' +
      '<span>' + r.cpu_percent.toFixed(1) + '% CPU</span>' +
      '<span>' + r.pids + ' PIDs</span>' +
    '</div>';
  }).join('');
  if (!rows) rows = '<div class="empty-text p-12">' + t('noRuntimeSamples') + '</div>';
  return '<div class="card fade-in runtime-observability">' +
    '<div class="card-header"><span class="card-title">' + t('runtimeHealth') + '</span>' +
      '<span class="runtime-latency">API ' + (data.response_time_ms || 0) + ' ms</span></div>' +
    '<div class="runtime-summary">' +
      '<strong>' + formatRuntimeBytes(runtime.memory_usage || 0) + '</strong> ' + t('containerMemory') +
      '<span>' + (runtime.limited_containers || 0) + '/' + (runtime.running_containers || 0) + ' ' + t('bounded') + '</span>' +
      '<span class="' + ((runtime.warnings || 0) ? 'runtime-alert' : '') + '">' + (runtime.warnings || 0) + ' ' + t('warnings') + '</span>' +
    '</div><div class="runtime-list">' + rows + '</div></div>';
}

function refreshOverviewFromSSE(liveContainers) {
  if (!lastOverviewStatus) return;
  var el = document.getElementById('view');
  if (!el || !el.querySelector('.service-grid')) return;
  var services = getServiceInfo(liveContainers, lastOverviewStatus);
  el.querySelector('.service-grid').innerHTML = renderServiceGrid(services);
  var running = liveContainers.filter(function(c) { return c.state === 'running'; }).length;
  var runningEl = el.querySelector('.running-stat .stat-mini-value');
  if (runningEl) runningEl.textContent = running;
}

async function renderOverview(el) {
  if (!el.innerHTML) {
    el.innerHTML = '<div class="loading-box">Loading DAMP...</div>';
  }

  try {
    var data = await api('/api/status');
    lastOverviewStatus = data;
    if (data.tld) updateSidebarLinks(data.tld);

    var allContainers = data.containers || [];
    var projects = data.projects || [];
    var running = allContainers.filter(function(c) { return c.state === 'running'; }).length;
    var mysqlDbs = data.databases || [];
    var pgDbs = data.postgres_databases || [];
    var allDbs = mysqlDbs.concat(pgDbs);
    var services = getServiceInfo(allContainers, data);

    if (el.querySelector('.service-grid')) {
      updateOverviewStats(el, running, projects.length, allDbs.length);
      el.querySelector('.service-grid').innerHTML = renderServiceGrid(services);
      el.querySelector('#overview-project-list').innerHTML = renderOverviewProjects(projects);
      el.querySelector('#overview-db-list').innerHTML = renderOverviewDbs(mysqlDbs, pgDbs);
      var runtimeEl = el.querySelector('.runtime-observability');
      if (runtimeEl) runtimeEl.outerHTML = renderRuntimeObservability(data, allContainers);
      return;
    }

    el.innerHTML =
      '<div id="action-notice" class="action-notice hidden" role="status" aria-live="polite"></div>' +
      '<div class="grid-3 fade-in mb-20">' +
        renderStatMini(running, t('containersRunning'), 'running-stat') +
        renderStatMini(projects.length, t('projects'), 'projects-stat') +
        renderStatMini(allDbs.length, t('databases'), 'dbs-stat') +
      '</div>' +

      renderRuntimeObservability(data, allContainers) +

      '<div class="card fade-in p-16 rounded-16 bg-subtle">' +
        '<div class="card-header mb-12">' +
          '<span class="card-title">' + t('services') + '</span>' +
          '<div class="container-actions">' +
            '<button class="btn btn-sm btn-primary" id="btn-engine-up" onclick="engineAction(\'up\')">' + t('startMinimal') + '</button>' +
            '<button class="btn btn-sm btn-danger" id="btn-engine-down" onclick="engineAction(\'down\')">' + t('stopEngine') + '</button>' +
          '</div>' +
        '</div>' +
        '<div class="service-grid">' +
          renderServiceGrid(services) +
        '</div>' +
      '</div>' +

      '<div class="grid-2">' +
        '<div class="card fade-in">' +
          '<div class="card-header">' +
            '<span class="card-title">' + t('projects') + '</span>' +
            '<span class="card-count projects-count">' + projects.length + '</span>' +
          '</div>' +
          '<div id="overview-project-list">' + renderOverviewProjects(projects) + '</div>' +
        '</div>' +

        '<div class="card fade-in">' +
          '<div class="card-header">' +
            '<span class="card-title">' + t('databases') + '</span>' +
            '<span class="card-count dbs-count">' + allDbs.length + '</span>' +
          '</div>' +
          '<div class="db-grid" id="overview-db-list">' +
            renderOverviewDbs(mysqlDbs, pgDbs) +
          '</div>' +
        '</div>' +
      '</div>';
  } catch (e) {
    el.innerHTML = '<div class="empty"><div class="empty-icon">⚠️</div><div class="empty-text">' + t('cannotConnect') + '</div><div class="empty-hint">' + escapeHtml(e.message) + '</div></div>';
  }
}

function renderOverviewDbs(mysqlDbs, pgDbs) {
  var items = [];
  (mysqlDbs || []).forEach(function(db) {
    items.push('<div class="db-card"><span>' + escapeHtml(db) + '</span><span class="font-10 text-muted">mysql</span></div>');
  });
  (pgDbs || []).forEach(function(db) {
    items.push('<div class="db-card"><span>' + escapeHtml(db) + '</span><span class="font-10 text-muted">pg</span></div>');
  });
  if (items.length === 0) {
    return '<div class="empty-text p-12">' + t('noDatabases') + '</div>';
  }
  return items.join('');
}

function renderStatMini(value, label, className) {
  return '<div class="stat-mini ' + className + '">' +
    '<div class="stat-mini-value">' + value + '</div>' +
    '<div class="stat-mini-label">' + escapeHtml(label) + '</div>' +
  '</div>';
}

function updateOverviewStats(el, running, projects, dbs) {
  var runningEl = el.querySelector('.running-stat .stat-mini-value');
  var projectsEl = el.querySelector('.projects-stat .stat-mini-value');
  var dbsEl = el.querySelector('.dbs-stat .stat-mini-value');

  if (runningEl) runningEl.textContent = running;
  if (projectsEl) projectsEl.textContent = projects;
  if (dbsEl) dbsEl.textContent = dbs;

  var projectsCount = el.querySelector('.projects-count');
  var dbsCount = el.querySelector('.dbs-count');
  if (projectsCount) projectsCount.textContent = projects;
  if (dbsCount) dbsCount.textContent = dbs;
}

async function engineAction(action) {
  var btn = document.getElementById('btn-engine-' + action);
  if (!btn) return;
  var origText = btn.textContent;
  btn.disabled = true;
  btn.textContent = action === 'up' ? t('starting') : t('stopping');

  try {
    await api('/api/engine/' + action, { method: 'POST' });
    setActionNotice(action === 'up' ? t('minimalStarted') : t('engineStopped'), 'success');
    setTimeout(function() {
      btn.disabled = false;
      btn.textContent = origText;
      renderOverview(document.getElementById('view'));
    }, 600);
  } catch (e) {
    btn.textContent = origText;
    btn.disabled = false;
    setActionNotice(e.message, 'error');
  }
}
