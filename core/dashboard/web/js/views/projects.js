// ── Projects View ─────────────────────────────────────

var browserTargetInputId = null;

async function renderProjects(el) {
  el.innerHTML = '<div class="loading-box">Loading...</div>';

  try {
    var results = await Promise.all([api('/api/projects'), api('/api/templates')]);
    var projects = results[0] || [];
    var templates = results[1] || [];

    el.innerHTML =
      '<div class="fade-in">' +
        '<div id="projects-notice" class="action-notice hidden" role="status" aria-live="polite"></div>' +

        // ── Adopt Existing Folder (primary real-world workflow) ─────────
        '<div class="card">' +
          '<div class="card-header">' +
            '<span class="card-title">' + t('adoptProject') + '</span>' +
          '</div>' +
          '<div class="font-12 text-muted mb-12">' + escapeHtml(t('adoptHint')) + '</div>' +
          '<div class="input-group wrap-mobile">' +
            '<div class="flex-grow-1 flex-gap-6">' +
              '<input type="text" class="input flex-1" id="adopt-path" placeholder="/Users/you/sourcecode/my-app" readonly>' +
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
          '<label class="checkbox-inline mb-8">' +
            '<input type="checkbox" id="adopt-create-db" checked> ' + t('createDbLabel') +
          '</label>' +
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
                '<input type="text" class="input flex-1" id="project-path" placeholder="' + escapeHtml(t('optionalFolder')) + '" readonly>' +
                '<button class="btn btn-sm flex-shrink-0" onclick="openFolderBrowser(\'new\')">📁</button>' +
              '</div>' +
              '<button class="btn btn-primary" id="btn-create-project" onclick="createProject()">' + t('create') + '</button>' +
            '</div>' +
          '</div>' +
          '<div id="create-project-status" class="hidden"></div>' +
        '</div>' +

        // ── Registered Projects List ───────────────────────────────────
        '<div class="card">' +
          '<div class="card-header">' +
            '<span class="card-title">' + t('projects') + '</span>' +
            '<button class="btn btn-sm" onclick="refreshProjectList()">' + t('refresh') + '</button>' +
          '</div>' +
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
    document.getElementById('adopt-name').addEventListener('input', refreshAdoptInspection);
    document.getElementById('adopt-template').addEventListener('change', function() {
      refreshAdoptInspection(true);
    });
    document.getElementById('adopt-create-db').addEventListener('change', renderCurrentInspectionPreview);
    document.getElementById('adopt-name').addEventListener('keydown', function(e) {
      if (e.key === 'Enter') adoptProject();
    });
  } catch (e) {
    el.innerHTML = '<div class="empty"><div class="empty-icon">&#9888;</div><div class="empty-text">' + t('cannotLoad') + '</div><div class="empty-hint">' + escapeHtml(e.message) + '</div></div>';
  }
}

function setProjectsNotice(msg, kind) {
  var el = document.getElementById('projects-notice');
  if (!el) return;
  el.textContent = msg;
  el.className = msg ? 'action-notice ' + kind : 'action-notice hidden';
}

function renderProjectRows(projects) {
  if (!projects || projects.length === 0) {
    return '<div class="empty"><div class="empty-icon">&#9881;</div><div class="empty-text">' + t('noProjects') + '</div>' +
      '<div class="empty-hint">' + t('noProjectsHint') + '</div></div>';
  }

  return projects.map(function(p) {
    var actions = '';
    var statusClass = p.status === 'running' ? 'running' : p.status === 'starting' ? 'starting' : 'stopped';
    var statusLabel = t(p.status) || p.status;

    var healthTag = '';
    if (p.health && p.health !== 'ok') {
      var healthColor = p.health === 'broken_path' || p.health === 'unlinked' ? '#ef4444' : '#f59e0b';
      var healthLabel = t(p.health === 'broken_path' ? 'folderNotFound' : p.health === 'missing_compose' ? 'missingCompose' : 'unlinked');
      healthTag = '<span class="badge" style="background:rgba(239,68,68,0.1);color:' + healthColor + ';border:1px solid ' + healthColor + '40;">⚠️ ' + escapeHtml(healthLabel) + '</span>';
      actions += '<button class="btn-icon" onclick="repairProject(\'' + escapeHtml(p.name) + '\')" title="' + escapeHtml(t('fixProject')) + '">🛠️</button>';
    }

    if (p.status === 'running') {
      actions +=
        '<button class="btn-icon danger" onclick="projectAction(event,\'' + escapeHtml(p.name) + '\',\'stop\')" title="' + escapeHtml(t('stop')) + '">&#9632;</button>' +
        '<button class="btn-icon" onclick="projectAction(event,\'' + escapeHtml(p.name) + '\',\'restart\')" title="' + escapeHtml(t('restart')) + '">&#8635;</button>' +
        '<a href="#/logs?container=' + encodeURIComponent(p.name) + '" class="btn-icon no-underline" title="' + escapeHtml(t('viewLogs')) + '">☷</a>' +
        '<a href="https://' + escapeHtml(p.domain) + '" target="_blank" rel="noopener" class="btn btn-sm ml-4 no-underline">' + escapeHtml(p.domain) + ' &#8594;</a>';
    } else if (p.status === 'stopped' || p.status === 'created') {
      actions +=
        '<button class="btn-icon" onclick="projectAction(event,\'' + escapeHtml(p.name) + '\',\'start\')" title="' + escapeHtml(t('start')) + '">&#9654;</button>' +
        '<a href="#/logs?container=' + encodeURIComponent(p.name) + '" class="btn-icon no-underline" title="' + escapeHtml(t('viewLogs')) + '">☷</a>';
      if (p.health === 'unlinked') {
        actions += '<button class="btn btn-sm ml-4" onclick="repairProject(\'' + escapeHtml(p.name) + '\')">' + escapeHtml(t('relinkFolder')) + '</button>';
      } else {
        actions += '<span class="btn btn-sm opacity-50 ml-4">' + escapeHtml(p.domain) + '</span>';
      }
    } else if (p.status === 'starting') {
      actions +=
        '<span class="font-11 text-muted">' + escapeHtml(t('starting')) + '</span>' +
        '<a href="#/logs?container=' + encodeURIComponent(p.name) + '" class="btn-icon no-underline ml-4" title="' + escapeHtml(t('viewLogs')) + '">☷</a>';
    }

    actions += '<button class="btn-icon danger ml-4" onclick="deleteProject(\'' + escapeHtml(p.name) + '\')" title="Delete">&#128465;</button>';

    return '<div class="container-row fade-in">' +
      '<div class="container-info">' +
        '<span class="dot ' + statusClass + '"></span>' +
        '<div>' +
          '<div class="flex-gap-8">' +
            '<span class="container-name">' + escapeHtml(p.name) + '</span>' +
            (p.template ? '<span class="project-type">' + escapeHtml(p.template) + '</span>' : '') +
            '<span class="badge badge-' + statusClass + '">' + escapeHtml(statusLabel) + '</span>' +
            healthTag +
          '</div>' +
          (p.path ? '<div class="container-meta">' + escapeHtml(p.path) + '</div>' : '') +
        '</div>' +
      '</div>' +
      '<div class="container-actions">' + actions + '</div>' +
    '</div>';
  }).join('');
}

async function projectAction(event, name, action) {
  if (event) event.stopPropagation();
  setProjectsNotice('', '');
  try {
    var res = await fetch('/api/projects/' + encodeURIComponent(name) + '/' + action, { method: 'POST' });

    if (res.status === 428) {
      if (confirm('Project "' + name + '" has no linked folder.\n\nSelect its folder now to configure and start it?')) {
        window._linkingProject = name;
        openFolderBrowser('link');
      }
      return;
    }

    if (!res.ok) {
      var errData = {};
      try { errData = await res.json(); } catch (_) {}
      setProjectsNotice((errData.error || 'Action failed'), 'error');
      return;
    }

    setProjectsNotice(name + ': ' + action, 'success');
    setTimeout(refreshProjectList, 1000);
    setTimeout(refreshProjectList, 3500);
  } catch (e) {
    setProjectsNotice(e.message, 'error');
  }
}

function repairProject(name) {
  window._linkingProject = name;
  openFolderBrowser('link');
}

function selectTemplate(name) {
  var select = document.getElementById('project-template');
  if (select) select.value = name;
  var input = document.getElementById('project-name');
  if (input) input.focus();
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
  if (!previewEl || !lastInspection) return;

  var info = lastInspection;
  var wantDb = dbCheck ? dbCheck.checked : info.create_db;
  var dbLabel = wantDb ? (info.database || (info.name.replace(/-/g, '_') + '_db')) : 'none';
  var runtimeDetail = info.template;
  if (info.php_version) runtimeDetail += ' (PHP ' + info.php_version + ', root: ' + (info.document_root || 'public') + ')';
  if (info.node_port) runtimeDetail += ' (port :' + info.node_port + ')';

  previewEl.innerHTML =
    '<div class="preview-title">' + escapeHtml(t('project_preview')) + '</div>' +
    '<div class="preview-grid">' +
      '<div><span class="text-muted">' + escapeHtml(t('domain')) + ':</span> <code class="text-accent">https://' + escapeHtml(info.domain) + '</code></div>' +
      '<div><span class="text-muted">Runtime:</span> <code>' + escapeHtml(runtimeDetail) + '</code></div>' +
      '<div><span class="text-muted">' + escapeHtml(t('database')) + ':</span> <code class="text-accent">' + escapeHtml(dbLabel) + '</code></div>' +
      '<div><span class="text-muted">Caddy Upstream:</span> <code class="text-green">' + escapeHtml(info.proxy_target) + '</code></div>' +
      (info.has_compose ? '<div class="grid-col-all text-green font-11">✓ ' + escapeHtml(t('preservedCompose')) + '</div>' : '') +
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
  btn.textContent = t('creating');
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

    statusEl.innerHTML =
      '<div class="text-green py-8">' +
        '&#10003; <strong>' + escapeHtml(result.name) + '</strong> &mdash; ' +
        '<a href="https://' + escapeHtml(result.domain) + '" target="_blank" rel="noopener" class="text-green">https://' + escapeHtml(result.domain) + '</a>' +
        (result.database ? ' &middot; DB: <code>' + escapeHtml(result.database) + '</code>' : '') +
        '<br><span class="text-muted font-11">' + escapeHtml(result.path) + '</span>' +
      '</div>';
    nameInput.value = '';
    refreshProjectList();
    setTimeout(refreshProjectList, 3000);
  } catch (e) {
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
  var btn = document.getElementById('btn-adopt-project');
  var statusEl = document.getElementById('adopt-project-status');
  var name = nameInput.value.trim().toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-|-$/g, '');
  var path = pathInput.value.trim();

  if (!path) { alert(t('please_select_folder')); return; }
  if (!name) { nameInput.focus(); return; }

  btn.disabled = true;
  btn.textContent = t('adding');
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
        create_db: dbCheck ? dbCheck.checked : undefined
      }),
    });

    statusEl.innerHTML =
      '<div class="text-green py-8">✓ <strong>' + escapeHtml(result.name) + '</strong> → ' +
      '<a href="https://' + escapeHtml(result.domain) + '" target="_blank" rel="noopener" class="text-green">https://' + escapeHtml(result.domain) + '</a></div>';
    nameInput.value = '';
    pathInput.value = '';
    document.getElementById('adopt-preview').classList.add('hidden');
    refreshProjectList();
    setTimeout(refreshProjectList, 3500);
  } catch (e) {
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

  var modal = document.createElement('div');
  modal.id = 'folder-modal';
  modal.innerHTML =
    '<div class="modal-overlay" onclick="closeFolderBrowser()">' +
      '<div class="modal-content" onclick="event.stopPropagation()">' +
        '<div class="modal-header">' +
          '<span class="card-title">' + escapeHtml(t('select_folder')) + '</span>' +
          '<button class="btn-icon" onclick="closeFolderBrowser()">&times;</button>' +
        '</div>' +
        '<div class="modal-path" id="browser-path">' + escapeHtml(startPath) + '</div>' +
        '<div class="modal-list" id="browser-list"><div class="loading-box">Loading...</div></div>' +
        '<div class="modal-footer">' +
          '<button class="btn" onclick="closeFolderBrowser()">' + escapeHtml(t('cancel')) + '</button>' +
          '<button class="btn btn-primary" onclick="selectCurrentFolder()">' + escapeHtml(t('select_this_folder')) + '</button>' +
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
  var mode = browserTargetInputId;

  if (linkingName) {
    try {
      var info = await api('/api/detect-template?path=' + encodeURIComponent(selectedPath) + '&name=' + encodeURIComponent(linkingName));
      await api('/api/projects', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          name: linkingName,
          template: info.template || 'frankenphp',
          path: selectedPath,
          create_db: info.create_db
        }),
      });
      closeFolderBrowser();
      setProjectsNotice(linkingName + ' linked & starting', 'success');
      refreshProjectList();
      setTimeout(refreshProjectList, 3000);
    } catch (e) {
      alert('Failed to link: ' + e.message);
    }
    return;
  }

  if (mode === 'new') {
    var newPathInput = document.getElementById('project-path');
    if (newPathInput) newPathInput.value = selectedPath;
    closeFolderBrowser();
    return;
  }

  document.getElementById('adopt-path').value = selectedPath;
  var folderName = selectedPath.split('/').filter(Boolean).pop() || '';
  folderName = folderName.toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-|-$/g, '');
  if (!document.getElementById('adopt-name').value) {
    document.getElementById('adopt-name').value = folderName;
  }
  closeFolderBrowser();
  refreshAdoptInspection(false);
}

async function deleteProject(name) {
  if (!confirm('Unregister project "' + name + '" from DAMP?\n\nYour source code files will NOT be deleted (any MySQL DB is backed up to the project folder first).')) return;
  setProjectsNotice('', '');
  try {
    var res = await api('/api/projects/' + encodeURIComponent(name), { method: 'DELETE' });
    var msg = 'Deleted ' + name + (res.dump ? ' (DB backup: ' + res.dump + ')' : '');
    setProjectsNotice(msg, 'success');
    refreshProjectList();
  } catch (e) {
    setProjectsNotice(e.message, 'error');
  }
}

async function refreshProjectList() {
  try {
    var projects = await api('/api/projects');
    var listEl = document.getElementById('project-list');
    if (listEl) listEl.innerHTML = renderProjectRows(projects);
  } catch (e) {
    setProjectsNotice(e.message, 'error');
  }
}
