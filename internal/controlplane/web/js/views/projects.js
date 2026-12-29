// ── Projects View (MAMP Non-Invasive + 1-Click PHP Switcher + Host Open) ──

var browserTargetInputId = null;
var cachedProjects = [];
var projectsViewFilter = '';
var projectsViewTab = 'all'; // 'all' | 'active' | 'pinned' | 'unlinked'

async function renderProjects(el) {
  el.innerHTML = '<div class="loading-box">Loading...</div>';

  try {
    var results = await Promise.all([api('/api/projects'), api('/api/templates')]);
    var projects = results[0] || [];
    var templates = results[1] || [];
    cachedProjects = projects;

    el.innerHTML =
      '<div class="fade-in">' +
        // ── Point to Existing Folder (MAMP Non-Invasive Default) ───────
        '<div class="card">' +
          '<div class="card-header">' +
            '<span class="card-title">' + t('adoptProject') + '</span>' +
          '</div>' +
          '<div class="font-12 text-muted mb-12">' + escapeHtml(t('adoptHint')) + '</div>' +
          '<div class="input-group wrap-mobile">' +
            '<div class="flex-grow-1 flex-gap-6">' +
              '<input type="text" class="input flex-1" id="adopt-path" placeholder="/Users/you/sourcecode/my-app" readonly onclick="openFolderBrowser(\'adopt\')">' +
              '<button class="btn btn-sm flex-shrink-0" onclick="openFolderBrowser(\'adopt\')">📁 ' + t('browse') + '</button>' +
            '</div>' +
            '<input type="text" class="input w-180" id="adopt-name" placeholder="my-app">' +
            '<select class="input w-200" id="adopt-template">' +
              templates.map(function(tp) {
                return '<option value="' + escapeHtml(tp.name) + '">' + escapeHtml(tp.name) + '</option>';
              }).join('') +
            '</select>' +
            '<button class="btn btn-primary" id="btn-adopt-project" onclick="adoptProject()">' + t('adoptBtn') + '</button>' +
          '</div>' +
          '<div class="flex-gap-8 mb-8">' +
            '<label class="checkbox-inline">' +
              '<input type="checkbox" id="adopt-create-db" checked> ' + t('createDbLabel') +
            '</label>' +
            '<label class="checkbox-inline">' +
              '<input type="checkbox" id="adopt-write-repo"> ' + t('writeInRepoLabel') +
            '</label>' +
          '</div>' +
          '<div id="adopt-preview" class="hidden project-preview-box"></div>' +
          '<div id="adopt-project-status" class="hidden"></div>' +
        '</div>' +

        // ── Create New Project from Template ───────────────────────────
        '<div class="card">' +
          '<div class="card-header">' +
            '<span class="card-title">' + t('newProject') + '</span>' +
          '</div>' +
          '<div class="font-12 text-muted mb-12">' + escapeHtml(t('newProjectHint')) + '</div>' +
          '<div id="create-project-form">' +
            '<div class="input-group wrap-mobile">' +
              '<input type="text" class="input w-180" id="project-name" placeholder="my-new-app">' +
              '<select class="input w-260" id="project-template">' +
                templates.map(function(tp) {
                  return '<option value="' + escapeHtml(tp.name) + '">' + escapeHtml(tp.name + ' — ' + tp.description) + '</option>';
                }).join('') +
              '</select>' +
              '<div class="flex-grow-1 flex-gap-6">' +
                '<input type="text" class="input flex-1" id="project-path" placeholder="' + escapeHtml(t('optionalFolder')) + '" readonly onclick="openFolderBrowser(\'new\')">' +
                '<button class="btn btn-sm flex-shrink-0" onclick="openFolderBrowser(\'new\')">📁</button>' +
              '</div>' +
              '<button class="btn btn-primary" id="btn-create-project" onclick="createProject()">' + t('create') + '</button>' +
            '</div>' +
          '</div>' +
          '<div id="create-project-status" class="hidden"></div>' +
        '</div>' +

        // ── Registered Projects List ───────────────────────────────────
        '<div class="card">' +
          '<div class="card-header gap-10">' +
            '<div class="flex-gap-6">' +
              '<span class="card-title">' + t('projects') + '</span>' +
              '<span class="card-count" id="projects-view-count">' + projects.length + '</span>' +
            '</div>' +
            '<div class="flex-gap-6">' +
              '<span id="projects-prune-wrap">' + renderPruneUnlinkedButton(projects) + '</span>' +
              '<input type="search" class="filter-input" id="projects-filter" value="' + escapeHtml(projectsViewFilter) + '" placeholder="' + escapeHtml(t('filterProjects')) + '" oninput="onProjectsFilterInput(this.value)">' +
              '<button class="btn btn-sm" onclick="refreshProjectList(true)">' + t('refresh') + '</button>' +
            '</div>' +
          '</div>' +
          '<div class="pill-tabs mb-12" id="projects-view-tabs">' + renderProjectsViewTabs(projects) + '</div>' +
          '<div id="project-list">' + renderProjectRows(projects) + '</div>' +
        '</div>' +

        // ── Runtimes Reference ─────────────────────────────────────────
        '<div class="card">' +
          '<div class="card-header">' +
            '<span class="card-title">' + t('templates') + '</span>' +
          '</div>' +
          '<div class="grid-3">' +
            templates.map(function(tp) {
              return '<div class="template-card" onclick="selectTemplate(\'' + escapeHtml(tp.name) + '\')">' +
                '<div class="template-name">' + escapeHtml(tp.name) + '</div>' +
                '<div class="template-desc">' + escapeHtml(tp.description) + '</div>' +
              '</div>';
            }).join('') +
          '</div>' +
        '</div>' +
      '</div>';

    document.getElementById('project-name').addEventListener('keydown', function(e) {
      if (e.key === 'Enter') createProject();
    });
    document.getElementById('adopt-name').addEventListener('input', function() { refreshAdoptInspection(false); });
    document.getElementById('adopt-template').addEventListener('change', function() {
      refreshAdoptInspection(true);
    });
    document.getElementById('adopt-create-db').addEventListener('change', renderCurrentInspectionPreview);
    document.getElementById('adopt-write-repo').addEventListener('change', renderCurrentInspectionPreview);
    document.getElementById('adopt-name').addEventListener('keydown', function(e) {
      if (e.key === 'Enter') adoptProject();
    });
  } catch (e) {
    el.innerHTML = '<div class="empty"><div class="empty-icon">&#9888;</div><div class="empty-text">' + t('cannotLoad') + '</div><div class="empty-hint">' + escapeHtml(e.message) + '</div></div>';
  }
}

function setProjectsNotice(msg, kind) {
  if (!msg) return;
  showToast(msg, kind || 'info');
}

function renderPruneUnlinkedButton(projects) {
  var unlinked = (projects || []).filter(function(p) { return p.health === 'unlinked'; }).length;
  if (!unlinked) return '';
  return '<button type="button" class="btn btn-sm" onclick="pruneUnlinkedProjects(event)" title="' + escapeHtml(t('pruneUnlinkedConfirm')) + '">🧹 ' + escapeHtml(t('pruneUnlinkedBtn')) + ' (' + unlinked + ')</button>';
}

function renderProjectsViewTabs(projects) {
  var list = projects || [];
  var activeCount = list.filter(function(p) { return p.status === 'running' || p.status === 'starting'; }).length;
  var pinnedCount = list.filter(function(p) { return p.pinned; }).length;
  var unlinkedCount = list.filter(function(p) { return p.health === 'unlinked' || p.health === 'broken_path'; }).length;

  var tabs = [
    { id: 'all', label: t('filterAll') + ' (' + list.length + ')' },
    { id: 'active', label: '● ' + t('filterActive') + ' (' + activeCount + ')' },
    { id: 'pinned', label: '★ ' + t('filterPinned') + ' (' + pinnedCount + ')' },
  ];
  if (unlinkedCount > 0 || projectsViewTab === 'unlinked') {
    tabs.push({ id: 'unlinked', label: '⚠ ' + t('filterUnlinked') + ' (' + unlinkedCount + ')' });
  }
  return tabs.map(function(tb) {
    return '<button type="button" class="pill-tab ' + (projectsViewTab === tb.id ? 'active' : '') + '" onclick="setProjectsViewTab(\'' + tb.id + '\')">' +
      escapeHtml(tb.label) +
    '</button>';
  }).join('');
}

function setProjectsViewTab(tab) {
  projectsViewTab = tab || 'all';
  var tabsEl = document.getElementById('projects-view-tabs');
  if (tabsEl) tabsEl.innerHTML = renderProjectsViewTabs(cachedProjects);
  var listEl = document.getElementById('project-list');
  if (listEl) listEl.innerHTML = renderProjectRows(cachedProjects);
}

function onProjectsFilterInput(val) {
  projectsViewFilter = val || '';
  var listEl = document.getElementById('project-list');
  if (listEl) listEl.innerHTML = renderProjectRows(cachedProjects);
}

function refreshProjectsFromHybridSSE(payload) {
  if (!payload || !Array.isArray(payload.projects)) return;
  cachedProjects = payload.projects;
  var countEl = document.getElementById('projects-view-count');
  if (countEl) countEl.textContent = cachedProjects.length;
  var tabsEl = document.getElementById('projects-view-tabs');
  if (tabsEl) tabsEl.innerHTML = renderProjectsViewTabs(cachedProjects);
  var pruneWrap = document.getElementById('projects-prune-wrap');
  if (pruneWrap) pruneWrap.innerHTML = renderPruneUnlinkedButton(cachedProjects);
  var listEl = document.getElementById('project-list');
  if (listEl && !(document.activeElement && listEl.contains(document.activeElement) && document.activeElement.tagName === 'SELECT')) {
    listEl.innerHTML = renderProjectRows(cachedProjects);
  }
}

function renderProjectPhpSelector(p) {
  if (!p.php_version) return '';
  var versions = ['8.4', '8.3', '8.2', '8.1', '7.4', '5.6'];
  if (versions.indexOf(p.php_version) === -1) versions.unshift(p.php_version);
  var busy = Boolean(getPending('proj:' + p.name));
  var viaNote = (p.effective_php && p.effective_php !== p.php_version) ? (' (' + t('phpViaEmbeddedHint') + ' ' + p.effective_php + ')') : '';
  return '<select class="php-select" title="Switch PHP Version' + escapeHtml(viaNote) + '" ' + (busy ? 'disabled ' : '') + 'onchange="switchProjectPHP(event,\'' + escapeHtml(p.name) + '\',this.value)">' +
    versions.map(function(v) {
      var suffix = (p.php_version === v && p.effective_php && p.effective_php !== v) ? (' · ' + p.effective_php) : '';
      return '<option value="' + escapeHtml(v) + '"' + (p.php_version === v ? ' selected' : '') + '>PHP ' + escapeHtml(v + suffix) + '</option>';
    }).join('') +
  '</select>';
}

function renderProjectExecButton(p) {
  var isDocker = p.execution_mode === 'docker';
  var cls = isDocker ? 'docker' : 'native';
  var pend = getPending('exec:' + p.name);
  var lbl = pend
    ? '<span class="btn-spinner"></span> ' + escapeHtml(pend.label)
    : (isDocker ? '🐳 docker' : '⚡ native');
  return '<button class="exec-toggle ' + cls + '" ' + (pend ? 'disabled ' : '') + 'title="Click to toggle between Zero-Docker Native and Docker Container" onclick="toggleProjectExecMode(event,\'' + escapeHtml(p.name) + '\',\'' + (isDocker ? 'docker' : 'native') + '\')">' + lbl + '</button>';
}

function renderProjectRows(projects) {
  if (!projects || projects.length === 0) {
    return '<div class="empty"><div class="empty-icon">&#9881;</div><div class="empty-text">' + t('noProjects') + '</div>' +
      '<div class="empty-hint">' + t('noProjectsHint') + '</div></div>';
  }

  var filtered = projects.filter(function(p) {
    var isUnlinked = p.health === 'unlinked' || p.health === 'broken_path';
    if (projectsViewTab === 'active' && p.status !== 'running' && p.status !== 'starting') return false;
    if (projectsViewTab === 'pinned' && !p.pinned) return false;
    if (projectsViewTab === 'unlinked' && !isUnlinked) return false;
    if (!projectsViewFilter) return true;
    var q = projectsViewFilter.toLowerCase();
    return (p.name && p.name.toLowerCase().indexOf(q) !== -1) ||
      (p.template && p.template.toLowerCase().indexOf(q) !== -1) ||
      (p.php_version && p.php_version.toLowerCase().indexOf(q) !== -1) ||
      (p.path && p.path.toLowerCase().indexOf(q) !== -1) ||
      (p.domain && p.domain.toLowerCase().indexOf(q) !== -1);
  });

  if (filtered.length === 0) {
    return '<div class="empty p-20"><div class="empty-text">' + escapeHtml(t('noMatchingProjects')) + '</div></div>';
  }

  return filtered.map(function(p) {
    var actions = '';
    var pend = getPending('proj:' + p.name);
    var statusClass = pend ? 'starting' : (p.status === 'running' ? 'running' : p.status === 'starting' ? 'starting' : 'stopped');
    var statusLabel = pend ? pend.label : (t(p.status) || p.status);
    var targetUrl = p.primary_url || ('https://' + (p.local_domain || p.domain));
    var displayHost = targetUrl.replace(/^https?:\/\//, '');
    var isCleanRepo = p.runtime_mode !== 'repo';
    var needsLink = p.health === 'unlinked' || p.health === 'broken_path';

    var healthTag = '';
    if (p.health && p.health !== 'ok') {
      var healthLabel = t(p.health === 'broken_path' ? 'folderNotFound' : p.health === 'missing_compose' ? 'missingCompose' : 'unlinked');
      healthTag = '<span class="health-chip">⚠ ' + escapeHtml(healthLabel) + '</span>';
    }

    if (p.path && !needsLink) {
      actions +=
        '<button class="host-btn" onclick="openOnHost(event,\'' + escapeHtml(p.name) + '\',\'editor\')" title="' + escapeHtml(t('openEditor')) + '">⌨ Code</button>' +
        '<button class="host-btn" onclick="openOnHost(event,\'' + escapeHtml(p.name) + '\',\'folder\')" title="' + escapeHtml(t('openFolder')) + '">📂</button>' +
        '<button class="host-btn" onclick="openOnHost(event,\'' + escapeHtml(p.name) + '\',\'terminal\')" title="' + escapeHtml(t('openTerminal')) + '">&gt;_</button>';
      if (isCleanRepo) {
        actions += '<button class="host-btn" onclick="ejectProject(\'' + escapeHtml(p.name) + '\')" title="' + escapeHtml(t('ejectBtn')) + '">⤓</button>';
      }
    }

    if (needsLink) {
      actions += '<button class="btn btn-sm btn-primary" onclick="repairProject(\'' + escapeHtml(p.name) + '\')">📁 ' + escapeHtml(t('relinkFolder')) + '</button>';
    } else if (pend) {
      actions += '<button class="btn btn-sm" disabled><span class="btn-spinner"></span> ' + escapeHtml(pend.label) + '</button>';
    } else if (p.status === 'running') {
      actions +=
        '<button class="btn-icon danger" onclick="projectAction(event,\'' + escapeHtml(p.name) + '\',\'stop\')" title="' + escapeHtml(t('stop')) + '">&#9632;</button>' +
        '<button class="btn-icon" onclick="projectAction(event,\'' + escapeHtml(p.name) + '\',\'restart\')" title="' + escapeHtml(t('restart')) + '">&#8635;</button>' +
        '<a href="#/logs?container=' + encodeURIComponent(p.name) + '" class="btn-icon no-underline" title="' + escapeHtml(t('viewLogs')) + '">☷</a>' +
        '<a href="' + escapeHtml(targetUrl) + '" onclick="openExternalUrl(event,\'' + escapeHtml(targetUrl) + '\')" class="btn btn-sm ml-4 no-underline">' + escapeHtml(displayHost) + ' &#8594;</a>';
    } else if (p.status === 'stopped' || p.status === 'created') {
      actions +=
        '<button class="btn-icon" onclick="projectAction(event,\'' + escapeHtml(p.name) + '\',\'start\')" title="' + escapeHtml(t('start')) + '">&#9654;</button>' +
        '<a href="#/logs?container=' + encodeURIComponent(p.name) + '" class="btn-icon no-underline" title="' + escapeHtml(t('viewLogs')) + '">☷</a>' +
        '<button type="button" class="btn btn-sm opacity-50 ml-4" onclick="copyTextWithToast(event,\'' + escapeHtml(targetUrl) + '\',\'' + escapeHtml(displayHost) + '\')" title="Click to copy URL">' + escapeHtml(displayHost) + '</button>';
    } else if (p.status === 'starting') {
      actions +=
        '<span class="font-11 text-muted"><span class="btn-spinner"></span> ' + escapeHtml(t('starting')) + '</span>' +
        '<a href="#/logs?container=' + encodeURIComponent(p.name) + '" class="btn-icon no-underline ml-4" title="' + escapeHtml(t('viewLogs')) + '">☷</a>';
    }

    actions += '<button class="btn-icon danger ml-4" onclick="deleteProject(\'' + escapeHtml(p.name) + '\')" title="Delete">&#128465;</button>';

    var pinBtn = '<button type="button" class="pin-btn ' + (p.pinned ? 'is-pinned' : '') + '" title="' + escapeHtml(t('pinProject')) + '" onclick="toggleProjectPin(event,\'' + escapeHtml(p.name) + '\')">' + (p.pinned ? '★' : '☆') + '</button>';

    return '<div class="container-row">' +
      '<div class="container-info">' +
        '<span class="dot ' + statusClass + '"></span>' +
        '<div>' +
          '<div class="flex-gap-8">' +
            pinBtn +
            '<span class="container-name">' + escapeHtml(p.name) + '</span>' +
            renderProjectExecButton(p) +
            (p.template ? '<span class="project-type">' + escapeHtml(p.template) + '</span>' : '') +
            renderProjectPhpSelector(p) +
            '<span class="mode-chip">' + escapeHtml(isCleanRepo ? t('cleanRepoBadge') : t('inRepoBadge')) + '</span>' +
            '<span class="badge badge-' + statusClass + '">' + escapeHtml(statusLabel) + '</span>' +
            healthTag +
          '</div>' +
          '<div class="container-meta">' +
            (p.path ? escapeHtml(p.path) + ' · ' : '') +
            '<code>' + escapeHtml(targetUrl) + '</code>' +
          '</div>' +
        '</div>' +
      '</div>' +
      '<div class="container-actions">' + actions + '</div>' +
    '</div>';
  }).join('');
}

async function ejectProject(name) {
  if (!confirm('Export Dockerfile, docker-compose.yml, and Dampfile into "' + name + '" project folder?')) return;
  var toastId = showToast(name + ': ' + t('ejectBtn') + '...', 'loading', { id: 'eject-' + name });
  try {
    var res = await api('/api/projects/' + encodeURIComponent(name) + '/eject', { method: 'POST' });
    showToast(t('ejectedMsg'), 'success', { id: toastId, detail: res.path });
    refreshProjectList();
  } catch (e) {
    showToast(e.message, 'error', { id: toastId });
  }
}

async function projectAction(event, name, action) {
  if (event) event.stopPropagation();
  var pendLabel = action === 'stop' ? t('stopping') : t('starting');
  setPending('proj:' + name, pendLabel);
  var toastId = showToast(name + ': ' + pendLabel, 'loading', { id: 'proj-' + name });
  var listEl = document.getElementById('project-list');
  if (listEl) listEl.innerHTML = renderProjectRows(cachedProjects);

  try {
    await api('/api/projects/' + encodeURIComponent(name) + '/' + action, { method: 'POST' });
    clearPending('proj:' + name);
    var projUrl = '';
    for (var i = 0; i < cachedProjects.length; i++) {
      if (cachedProjects[i].name === name) {
        projUrl = cachedProjects[i].primary_url;
        break;
      }
    }
    var opts = { id: toastId };
    if ((action === 'start' || action === 'restart') && projUrl) {
      opts.actionLabel = t('open') + ' ↗';
      opts.onAction = function() { openExternalUrl(null, projUrl); };
    }
    showToast(name + ': ' + (action === 'stop' ? t('stopped') : t('running')), 'success', opts);
    await refreshProjectList();
    setTimeout(refreshProjectList, 2000);
  } catch (e) {
    clearPending('proj:' + name);
    if (e.status === 428) {
      dismissToast(toastId);
      promptLinkProjectFolder(name, { action: action });
      refreshProjectList();
      return;
    }
    showToast(name + ': ' + e.message, 'error', { id: toastId });
    refreshProjectList();
  }
}

function repairProject(name) {
  promptLinkProjectFolder(name, { action: 'start' });
}

function selectTemplate(name) {
  var select = document.getElementById('project-template');
  if (select) select.value = name;
  var input = document.getElementById('project-name');
  if (input) {
    input.focus();
    showToast('Runtime: ' + name, 'info', { duration: 1800 });
  }
}

var lastInspection = null;

async function refreshAdoptInspection(keepSelectedTemplate) {
  var pathEl = document.getElementById('adopt-path');
  var nameEl = document.getElementById('adopt-name');
  var tplEl = document.getElementById('adopt-template');
  var dbCheck = document.getElementById('adopt-create-db');
  if (!pathEl || !pathEl.value) return;

  var qs = 'path=' + encodeURIComponent(pathEl.value) + '&name=' + encodeURIComponent(nameEl.value || '');
  if (keepSelectedTemplate && tplEl && tplEl.value) {
    qs += '&template=' + encodeURIComponent(tplEl.value);
  }

  try {
    var info = await api('/api/detect-template?' + qs);
    lastInspection = info;
    if (!keepSelectedTemplate && tplEl && info.template) {
      tplEl.value = info.template;
    }
    if (dbCheck && !keepSelectedTemplate) {
      dbCheck.checked = Boolean(info.create_db);
    }
    renderCurrentInspectionPreview();
  } catch (e) {
    console.error(e);
  }
}

function renderCurrentInspectionPreview() {
  var previewEl = document.getElementById('adopt-preview');
  var dbCheck = document.getElementById('adopt-create-db');
  var repoCheck = document.getElementById('adopt-write-repo');
  if (!previewEl || !lastInspection) return;

  var info = lastInspection;
  var wantDb = dbCheck ? dbCheck.checked : info.create_db;
  var writeRepo = repoCheck && repoCheck.checked;
  var dbLabel = wantDb ? (info.database || (info.name.replace(/-/g, '_') + '_db')) : 'none';
  var runtimeDetail = info.template;
  if (info.php_version) runtimeDetail += ' (PHP ' + info.php_version + ', root: ' + (info.document_root || 'public') + ')';
  if (info.node_port) runtimeDetail += ' (port :' + info.node_port + ')';

  previewEl.innerHTML =
    '<div class="preview-title">' + escapeHtml(t('project_preview')) + '</div>' +
    '<div class="preview-grid">' +
      '<div><span class="text-muted">' + escapeHtml(t('domain')) + ':</span> <code class="text-green">' + escapeHtml(formatLocalHttpsUrl(info.local_domain || (info.name + '.localhost'))) + '</code></div>' +
      '<div><span class="text-muted">Custom DNS:</span> <code class="text-accent">' + escapeHtml(formatLocalHttpsUrl(info.domain)) + '</code></div>' +
      '<div><span class="text-muted">Runtime:</span> <code>' + escapeHtml(runtimeDetail) + '</code></div>' +
      '<div><span class="text-muted">' + escapeHtml(t('database')) + ':</span> <code class="text-accent">' + escapeHtml(dbLabel) + '</code></div>' +
      (info.has_compose
        ? '<div class="grid-col-all text-green font-11">✓ ' + escapeHtml(t('preservedCompose')) + '</div>'
        : (!writeRepo ? '<div class="grid-col-all text-green font-11">✓ ' + escapeHtml(t('nonInvasivePreview')) + '</div>' : '')) +
    '</div>';
  previewEl.classList.remove('hidden');
}

async function createProject() {
  var nameInput = document.getElementById('project-name');
  var pathInput = document.getElementById('project-path');
  var templateSelect = document.getElementById('project-template');
  var btn = document.getElementById('btn-create-project');
  var statusEl = document.getElementById('create-project-status');
  var name = nameInput.value.trim().toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-|-$/g, '');

  if (!name) { nameInput.focus(); return; }

  var baseFolder = pathInput.value.trim();
  var fullPath = baseFolder ? (baseFolder.replace(/\/$/, '') + '/' + name) : '';

  btn.disabled = true;
  btn.innerHTML = '<span class="btn-spinner"></span> ' + escapeHtml(t('creating'));
  var toastId = showToast(name + ': ' + t('creatingDbCaddy'), 'loading', { id: 'create-' + name });
  statusEl.classList.remove('hidden');
  statusEl.innerHTML = '<div class="text-muted py-8">' + escapeHtml(t('creatingDbCaddy')) + '</div>';

  try {
    var result = await api('/api/projects', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        name: name,
        template: templateSelect.value,
        path: fullPath
      }),
    });

    var url = result.primary_url || ('https://' + (result.local_domain || result.domain));
    showToast(result.name + ' ' + t('running').toLowerCase(), 'success', {
      id: toastId,
      detail: url,
      actionLabel: t('open') + ' ↗',
      onAction: function() { openExternalUrl(null, url); },
    });
    statusEl.innerHTML =
      '<div class="text-green py-8">' +
        '&#10003; <strong>' + escapeHtml(result.name) + '</strong> &mdash; ' +
        '<a href="' + escapeHtml(url) + '" onclick="openExternalUrl(event,\'' + escapeHtml(url) + '\')" class="text-green">' + escapeHtml(url) + '</a>' +
        (result.database ? ' &middot; DB: <code>' + escapeHtml(result.database) + '</code>' : '') +
        '<br><span class="text-muted font-11">' + escapeHtml(result.path) + '</span>' +
      '</div>';
    nameInput.value = '';
    refreshProjectList();
    setTimeout(refreshProjectList, 2500);
  } catch (e) {
    showToast(t('failedCreate') + ': ' + e.message, 'error', { id: toastId });
    statusEl.innerHTML = '<div class="text-red py-8">' + escapeHtml(t('failedCreate')) + ': ' + escapeHtml(e.message) + '</div>';
  } finally {
    btn.disabled = false;
    btn.textContent = t('create');
  }
}

async function adoptProject() {
  var nameInput = document.getElementById('adopt-name');
  var pathInput = document.getElementById('adopt-path');
  var templateSelect = document.getElementById('adopt-template');
  var dbCheck = document.getElementById('adopt-create-db');
  var repoCheck = document.getElementById('adopt-write-repo');
  var btn = document.getElementById('btn-adopt-project');
  var statusEl = document.getElementById('adopt-project-status');
  var name = nameInput.value.trim().toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-|-$/g, '');
  var path = pathInput.value.trim();

  if (!path) {
    showToast(t('please_select_folder'), 'info');
    openFolderBrowser('adopt');
    return;
  }
  if (!name) { nameInput.focus(); return; }

  btn.disabled = true;
  btn.innerHTML = '<span class="btn-spinner"></span> ' + escapeHtml(t('adding'));
  var toastId = showToast(name + ': ' + t('creatingDbCaddy'), 'loading', { id: 'adopt-' + name });
  statusEl.classList.remove('hidden');
  statusEl.innerHTML = '<div class="text-muted py-8">' + escapeHtml(t('creatingDbCaddy')) + '</div>';

  try {
    var result = await api('/api/projects', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        name: name,
        template: templateSelect.value,
        path: path,
        create_db: dbCheck ? dbCheck.checked : undefined,
        write_in_repo: repoCheck ? repoCheck.checked : false
      }),
    });

    var url = result.primary_url || ('https://' + (result.local_domain || result.domain));
    showToast(result.name + ' ' + t('running').toLowerCase(), 'success', {
      id: toastId,
      detail: url,
      actionLabel: t('open') + ' ↗',
      onAction: function() { openExternalUrl(null, url); },
    });
    statusEl.innerHTML =
      '<div class="text-green py-8">✓ <strong>' + escapeHtml(result.name) + '</strong> (' + escapeHtml(result.runtime_mode) + ') → ' +
      '<a href="' + escapeHtml(url) + '" onclick="openExternalUrl(event,\'' + escapeHtml(url) + '\')" class="text-green">' + escapeHtml(url) + '</a></div>';
    nameInput.value = '';
    pathInput.value = '';
    document.getElementById('adopt-preview').classList.add('hidden');
    refreshProjectList();
    setTimeout(refreshProjectList, 2500);
  } catch (e) {
    showToast(t('failedAdopt') + ': ' + e.message, 'error', { id: toastId });
    statusEl.innerHTML = '<div class="text-red py-8">' + escapeHtml(t('failedAdopt')) + ': ' + escapeHtml(e.message) + '</div>';
  } finally {
    btn.disabled = false;
    btn.textContent = t('adoptBtn');
  }
}

async function openFolderBrowser(mode) {
  browserTargetInputId = mode || 'adopt';
  var homeData = await api('/api/home');
  var startPath = homeData.start || homeData.home || '/';

  var existing = document.getElementById('folder-modal');
  if (existing) existing.remove();

  var modalTitle = window._linkingProject
    ? (t('select_folder') + ' — ' + window._linkingProject)
    : t('select_folder');

  var modal = document.createElement('div');
  modal.id = 'folder-modal';
  modal.innerHTML =
    '<div class="modal-overlay" onclick="closeFolderBrowser()">' +
      '<div class="modal-content" onclick="event.stopPropagation()">' +
        '<div class="modal-header">' +
          '<span class="card-title">' + escapeHtml(modalTitle) + '</span>' +
          '<button class="btn-icon" onclick="closeFolderBrowser()">&times;</button>' +
        '</div>' +
        '<div class="modal-path" id="browser-path">' + escapeHtml(startPath) + '</div>' +
        '<div class="modal-list" id="browser-list"><div class="loading-box">Loading...</div></div>' +
        '<div class="modal-footer">' +
          '<button class="btn" onclick="closeFolderBrowser()">' + escapeHtml(t('cancel')) + '</button>' +
          '<button class="btn btn-primary" id="btn-confirm-folder" onclick="selectCurrentFolder()">' + escapeHtml(t('select_this_folder')) + '</button>' +
        '</div>' +
      '</div>' +
    '</div>';
  document.body.appendChild(modal);
  browseTo(startPath);
}

function closeFolderBrowser() {
  var modal = document.getElementById('folder-modal');
  if (modal) modal.remove();
  window._linkingProject = null;
  window._linkingFollowUp = null;
  browserTargetInputId = null;
}

async function browseTo(path) {
  var listEl = document.getElementById('browser-list');
  var pathEl = document.getElementById('browser-path');
  if (!listEl || !pathEl) return;

  listEl.innerHTML = '<div class="loading-box">Loading...</div>';
  pathEl.textContent = path;

  try {
    var data = await api('/api/browse?path=' + encodeURIComponent(path));
    var currentPath = data.path || path;
    pathEl.textContent = currentPath;
    var entries = data.entries || [];
    var html = '';
    var pathParts = currentPath.split('/').filter(Boolean);
    if (pathParts.length > 0) {
      var parent = pathParts.length === 1 ? '/' : '/' + pathParts.slice(0, -1).join('/');
      html += '<div class="browser-item" data-path="' + escapeHtml(parent) + '" onclick="browseTo(this.dataset.path)"><span>&#128194;</span> ..</div>';
    }
    if (entries.length === 0) {
      html += '<div class="p-12 text-muted font-12">' + escapeHtml(t('empty_directory')) + '</div>';
    }

    entries.forEach(function(e) {
      var fullPath = (currentPath === '/' ? '' : currentPath) + '/' + e.name;
      html += '<div class="browser-item" data-path="' + escapeHtml(fullPath) + '" onclick="browseTo(this.dataset.path)"><span>&#128193;</span> ' + escapeHtml(e.name) + '</div>';
    });
    listEl.innerHTML = html;
  } catch (err) {
    listEl.innerHTML = '<div class="p-12 text-red">' + escapeHtml(err.message) + '</div>';
  }
}

async function selectCurrentFolder() {
  var selectedPath = document.getElementById('browser-path').textContent;
  var linkingName = window._linkingProject;
  var followUp = window._linkingFollowUp;
  var mode = browserTargetInputId;
  var confirmBtn = document.getElementById('btn-confirm-folder');

  if (linkingName) {
    if (confirmBtn) {
      confirmBtn.disabled = true;
      confirmBtn.innerHTML = '<span class="btn-spinner"></span> ' + escapeHtml(t('adding'));
    }
    var toastId = showToast(linkingName + ': ' + t('adding'), 'loading', { id: 'link-' + linkingName });
    try {
      var info = await api('/api/detect-template?path=' + encodeURIComponent(selectedPath) + '&name=' + encodeURIComponent(linkingName));
      var created = await api('/api/projects', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          name: linkingName,
          template: info.template || 'frankenphp',
          php_version: (followUp && followUp.php_version) || info.php_version || '',
          execution_mode: (followUp && followUp.execution_mode) || '',
          path: selectedPath,
          create_db: info.create_db
        }),
      });
      closeFolderBrowser();
      var liveUrl = created.primary_url || ('https://' + (created.local_domain || created.domain));
      showToast(linkingName + ' → ' + t('running').toLowerCase(), 'success', {
        id: toastId,
        detail: selectedPath,
        actionLabel: t('open') + ' ↗',
        onAction: function() { openExternalUrl(null, liveUrl); },
      });
      if (currentView === '/') {
        renderOverview(document.getElementById('view'), true);
      } else {
        refreshProjectList();
        setTimeout(refreshProjectList, 2500);
      }
    } catch (e) {
      if (confirmBtn) {
        confirmBtn.disabled = false;
        confirmBtn.textContent = t('select_this_folder');
      }
      showToast(linkingName + ': ' + e.message, 'error', { id: toastId });
    }
    return;
  }

  if (mode === 'new') {
    var newPathInput = document.getElementById('project-path');
    if (newPathInput) newPathInput.value = selectedPath;
    closeFolderBrowser();
    return;
  }

  var adoptPathEl = document.getElementById('adopt-path');
  if (adoptPathEl) adoptPathEl.value = selectedPath;
  var folderName = selectedPath.split('/').filter(Boolean).pop() || '';
  folderName = folderName.toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-|-$/g, '');
  var adoptNameEl = document.getElementById('adopt-name');
  if (adoptNameEl && !adoptNameEl.value) {
    adoptNameEl.value = folderName;
  }
  closeFolderBrowser();
  refreshAdoptInspection(false);
}

async function deleteProject(name) {
  if (!confirm('Unregister project "' + name + '" from DAMP?\n\nYour source code files will NOT be deleted (any MySQL DB is backed up to the project folder first).')) return;
  var toastId = showToast('Removing ' + name + '...', 'loading', { id: 'del-' + name });
  try {
    var res = await api('/api/projects/' + encodeURIComponent(name), { method: 'DELETE' });
    var msg = 'Deleted ' + name;
    showToast(msg, 'success', { id: toastId, detail: res.dump ? ('DB backup: ' + res.dump) : '' });
    refreshProjectList();
  } catch (e) {
    showToast(e.message, 'error', { id: toastId });
  }
}

async function refreshProjectList(withToast) {
  try {
    var projects = await api('/api/projects');
    cachedProjects = projects || [];
    var countEl = document.getElementById('projects-view-count');
    if (countEl) countEl.textContent = cachedProjects.length;
    var tabsEl = document.getElementById('projects-view-tabs');
    if (tabsEl) tabsEl.innerHTML = renderProjectsViewTabs(cachedProjects);
    var pruneWrap = document.getElementById('projects-prune-wrap');
    if (pruneWrap) pruneWrap.innerHTML = renderPruneUnlinkedButton(cachedProjects);
    var listEl = document.getElementById('project-list');
    if (listEl) listEl.innerHTML = renderProjectRows(cachedProjects);
    if (withToast) {
      showToast(t('projects') + ' (' + cachedProjects.length + ')', 'success', { duration: 1600 });
    }
  } catch (e) {
    showToast(e.message, 'error');
  }
}
