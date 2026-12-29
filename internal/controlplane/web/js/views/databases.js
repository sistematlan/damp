// ── Databases View (Zero-Docker Native + Optional Docker + Native Export) ──

function setDbNotice(msg, kind) {
  if (!msg) return;
  showToast(msg, kind || 'info');
}

async function fetchEngineDatabases(engine) {
  var url = engine === 'postgres' ? '/api/databases?engine=postgres' : '/api/databases';
  try {
    var list = await api(url);
    return { online: true, list: list || [], error: '' };
  } catch (e) {
    return { online: false, list: [], error: e.message };
  }
}

async function renderDatabases(el) {
  if (!el.innerHTML) {
    el.innerHTML = '<div class="loading-box">Loading...</div>';
  }

  try {
    var results = await Promise.all([
      fetchEngineDatabases('mysql'),
      fetchEngineDatabases('postgres'),
      api('/api/redis').catch(function() { return { connected: false }; }),
    ]);
    var mysql = results[0];
    var pg = results[1];
    var redis = results[2];
    var redisPend = getPending('svc:redis');

    var redisStatus = redis.connected
      ? '<div class="stat-value text-green font-16">' + t('connected') + '</div>' +
        '<div class="stat-label">Redis ' + escapeHtml(redis.version ? 'v' + redis.version : '') + '</div>' +
        '<div class="font-11 text-muted mt-4">' + escapeHtml(redis.memory || '') + (redis.keys ? ' · ' + escapeHtml(redis.keys) : '') + '</div>'
      : '<div class="stat-value text-red font-16">' + t('offline') + '</div>' +
        '<div class="stat-label">Redis</div>' +
        '<div class="mt-8"><button class="btn btn-sm btn-primary" ' + (redisPend ? 'disabled ' : '') + 'onclick="startDbService(event,\'redis\')">' +
          (redisPend ? '<span class="btn-spinner"></span> ' + escapeHtml(t('starting')) : escapeHtml(t('startRedis'))) +
        '</button></div>';

    el.innerHTML =
      '<div class="fade-in">' +
        '<div class="grid-3 mb-16" id="db-stats">' +
          renderStatCard(mysql.online ? mysql.list.length : '—', t('mysqlDatabases'), 'mysql-stat') +
          renderStatCard(pg.online ? pg.list.length : '—', t('postgresDatabases'), 'pg-stat') +
          '<div class="card stat" id="redis-stat-card">' + redisStatus + '</div>' +
        '</div>' +

        '<div class="card">' +
          '<div class="card-header">' +
            '<span class="card-title">' + t('createDatabase') + '</span>' +
          '</div>' +
          '<div class="input-group">' +
            '<input type="text" class="input" id="new-db-name" placeholder="new_database_name">' +
            '<select class="input w-160" id="db-engine">' +
              '<option value="mysql">MySQL 8.4</option>' +
              '<option value="postgres">PostgreSQL 16</option>' +
            '</select>' +
            '<button class="btn btn-primary" id="btn-create-db" onclick="createDatabase()">' + t('create') + '</button>' +
          '</div>' +
        '</div>' +

        '<div class="grid-2">' +
          '<div class="card">' +
            '<div class="card-header">' +
              '<span class="card-title">MySQL 8.4</span>' +
              '<span class="card-count mysql-count">' + (mysql.online ? mysql.list.length : t('offline')) + '</span>' +
            '</div>' +
            '<div class="db-grid" id="mysql-db-list">' + renderEngineBody(mysql, 'mysql') + '</div>' +
          '</div>' +
          '<div class="card">' +
            '<div class="card-header">' +
              '<span class="card-title">PostgreSQL 16</span>' +
              '<span class="card-count pg-count">' + (pg.online ? pg.list.length : t('offline')) + '</span>' +
            '</div>' +
            '<div class="db-grid" id="pg-db-list">' + renderEngineBody(pg, 'postgres') + '</div>' +
          '</div>' +
        '</div>' +
      '</div>';

    document.getElementById('new-db-name').addEventListener('keydown', function(e) {
      if (e.key === 'Enter') createDatabase();
    });
  } catch (e) {
    el.innerHTML = '<div class="empty"><div class="empty-icon">&#9888;</div><div class="empty-text">' + t('cannotLoad') + '</div><div class="empty-hint">' + escapeHtml(e.message) + '</div></div>';
  }
}

function renderStatCard(value, label, className) {
  return '<div class="card stat ' + className + '">' +
    '<div class="stat-value">' + escapeHtml(value) + '</div>' +
    '<div class="stat-label">' + escapeHtml(label) + '</div>' +
  '</div>';
}

function renderEngineBody(state, engine) {
  if (!state.online) {
    var btnLabel = engine === 'postgres' ? t('startPostgres') : t('startMysql');
    var svcId = engine === 'postgres' ? 'postgres' : 'mysql';
    var pend = getPending('svc:' + svcId);
    var hintMsg = (state.error && state.error.toLowerCase().indexOf('offline') === -1)
      ? state.error
      : t('serviceOfflineDb');
    return '<div class="empty p-20 grid-col-all">' +
      '<div class="empty-text">' + escapeHtml(t('offline')) + '</div>' +
      '<div class="empty-hint mb-12">' + escapeHtml(hintMsg) + '</div>' +
      '<button class="btn btn-sm btn-primary" ' + (pend ? 'disabled ' : '') + 'onclick="startDbService(event,\'' + svcId + '\')">' +
        (pend ? '<span class="btn-spinner"></span> ' + escapeHtml(t('starting')) : escapeHtml(btnLabel)) +
      '</button>' +
    '</div>';
  }
  return renderDbCards(state.list, engine);
}

function renderDbCards(dbs, engine) {
  if (!dbs || dbs.length === 0) {
    return '<div class="empty p-20 grid-col-all"><div class="empty-icon">&#9776;</div>' + escapeHtml(t('noDatabases')) + '</div>';
  }
  return dbs.map(function(db) {
    var expPend = getPending('exp:' + engine + ':' + db);
    return '<div class="db-card">' +
      '<button type="button" class="db-name-btn" onclick="copyTextWithToast(event,\'' + escapeHtml(db) + '\',\'' + escapeHtml(db) + '\')" title="Click to copy database name">' +
        escapeHtml(db) +
      '</button>' +
      '<div class="db-actions">' +
        '<button type="button" class="db-action-btn" ' + (expPend ? 'disabled ' : '') + 'onclick="exportDatabase(event,\'' + escapeHtml(db) + '\',\'' + escapeHtml(engine) + '\')" title="' + escapeHtml(t('exportSql')) + '">' +
          (expPend ? '<span class="btn-spinner"></span>' : '⬇') +
        '</button>' +
        '<button type="button" class="db-action-btn danger" onclick="dropDatabase(\'' + escapeHtml(db) + '\',\'' + engine + '\')" title="Drop ' + escapeHtml(db) + '">&times;</button>' +
      '</div>' +
    '</div>';
  }).join('');
}

async function exportDatabase(event, db, engine) {
  if (event) event.stopPropagation();
  var key = 'exp:' + engine + ':' + db;
  setPending(key, '...');
  var toastId = showToast(db + ': ' + t('exportingSql'), 'loading', { id: 'export-' + db });
  await refreshAllDatabases();

  try {
    var res = await api('/api/databases/' + encodeURIComponent(db) + '/export?engine=' + encodeURIComponent(engine), {
      method: 'POST',
    });
    clearPending(key);
    showToast(t('exportedSql'), 'success', {
      id: toastId,
      detail: res.path || res.filename,
      duration: 7000,
      actionLabel: '📂 ' + t('showInFinder'),
      onAction: function() {
        api('/api/host/open', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ target: 'reveal', path: res.path }),
        }).catch(function(err) {
          showToast(err.message, 'error');
        });
      },
    });
  } catch (e) {
    clearPending(key);
    showToast(db + ': ' + e.message, 'error', { id: toastId });
  } finally {
    await refreshAllDatabases();
  }
}

async function startDbService(event, svc) {
  var btn = event.currentTarget;
  btn.disabled = true;
  setPending('svc:' + svc, t('starting'));
  btn.innerHTML = '<span class="btn-spinner"></span> ' + escapeHtml(t('starting'));
  var toastId = showToast(svc.toUpperCase() + ': ' + t('starting'), 'loading', { id: 'svc-' + svc });

  try {
    var res = await api('/api/services/' + encodeURIComponent(svc) + '/start', { method: 'POST' });
    clearPending('svc:' + svc);
    showToast((res && res.output) || t('serviceActionComplete'), 'success', { id: toastId });
    await renderDatabases(document.getElementById('view'));
  } catch (e) {
    clearPending('svc:' + svc);
    btn.disabled = false;
    showToast(svc + ': ' + e.message, 'error', { id: toastId });
    renderDatabases(document.getElementById('view'));
  }
}

async function createDatabase() {
  var input = document.getElementById('new-db-name');
  var engine = document.getElementById('db-engine').value;
  var btn = document.getElementById('btn-create-db');
  var name = input.value.trim();
  if (!name) { input.focus(); return; }

  var origText = btn.textContent;
  btn.disabled = true;
  btn.innerHTML = '<span class="btn-spinner"></span> ' + escapeHtml(t('creating'));
  var toastId = showToast(name + ': ' + t('creating'), 'loading', { id: 'create-db-' + name });

  try {
    await api('/api/databases', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: name, engine: engine }),
    });
    input.value = '';
    showToast(t('dbCreated') + ': ' + name, 'success', { id: toastId });
    await refreshAllDatabases();
  } catch (e) {
    showToast(e.message, 'error', { id: toastId });
  } finally {
    btn.disabled = false;
    btn.textContent = origText;
  }
}

async function dropDatabase(name, engine) {
  if (!confirm('Drop database "' + name + '" (' + engine + ')?')) return;
  var toastId = showToast('Dropping ' + name + '...', 'loading', { id: 'drop-db-' + name });

  try {
    await api('/api/databases/' + encodeURIComponent(name) + '?engine=' + encodeURIComponent(engine), { method: 'DELETE' });
    showToast(t('dbDropped') + ': ' + name, 'success', { id: toastId });
    await refreshAllDatabases();
  } catch (e) {
    showToast(e.message, 'error', { id: toastId });
  }
}

async function refreshAllDatabases() {
  var results = await Promise.all([
    fetchEngineDatabases('mysql'),
    fetchEngineDatabases('postgres'),
  ]);
  var mysql = results[0];
  var pg = results[1];

  var mysqlEl = document.getElementById('mysql-db-list');
  var pgEl = document.getElementById('pg-db-list');
  if (mysqlEl) mysqlEl.innerHTML = renderEngineBody(mysql, 'mysql');
  if (pgEl) pgEl.innerHTML = renderEngineBody(pg, 'postgres');

  var mysqlStat = document.querySelector('.mysql-stat .stat-value');
  var pgStat = document.querySelector('.pg-stat .stat-value');
  if (mysqlStat) mysqlStat.textContent = mysql.online ? mysql.list.length : '—';
  if (pgStat) pgStat.textContent = pg.online ? pg.list.length : '—';

  var mysqlCount = document.querySelector('.mysql-count');
  var pgCount = document.querySelector('.pg-count');
  if (mysqlCount) mysqlCount.textContent = mysql.online ? mysql.list.length : t('offline');
  if (pgCount) pgCount.textContent = pg.online ? pg.list.length : t('offline');
}
