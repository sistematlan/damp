// ── Databases View ────────────────────────────────────

function setDbNotice(msg, kind) {
  var el = document.getElementById('db-notice');
  if (!el) return;
  el.textContent = msg;
  el.className = msg ? 'action-notice ' + kind : 'action-notice hidden';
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
  el.innerHTML = '<div class="loading-box">Loading...</div>';

  try {
    var results = await Promise.all([
      fetchEngineDatabases('mysql'),
      fetchEngineDatabases('postgres'),
      api('/api/redis').catch(function() { return { connected: false }; }),
    ]);
    var mysql = results[0];
    var pg = results[1];
    var redis = results[2];

    var redisStatus = redis.connected
      ? '<div class="stat-value text-green font-16">' + t('connected') + '</div>' +
        '<div class="stat-label">Redis ' + escapeHtml(redis.version ? 'v' + redis.version : '') + '</div>' +
        '<div class="font-11 text-muted mt-4">' + escapeHtml(redis.memory || '') + (redis.keys ? ' · ' + escapeHtml(redis.keys) : '') + '</div>'
      : '<div class="stat-value text-red font-16">' + t('offline') + '</div>' +
        '<div class="stat-label">Redis</div>' +
        '<div class="mt-8"><button class="btn btn-sm btn-primary" onclick="startDbService(event,\'redis\')">' + t('startRedis') + '</button></div>';

    el.innerHTML =
      '<div class="fade-in">' +
        '<div id="db-notice" class="action-notice hidden" role="status" aria-live="polite"></div>' +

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
    return '<div class="empty p-20 grid-col-all">' +
      '<div class="empty-text">' + escapeHtml(t('offline')) + '</div>' +
      '<div class="empty-hint mb-12">' + escapeHtml(t('serviceOfflineDb')) + '</div>' +
      '<button class="btn btn-sm btn-primary" onclick="startDbService(event,\'' + svcId + '\')">' + escapeHtml(btnLabel) + '</button>' +
    '</div>';
  }
  return renderDbCards(state.list, engine);
}

function renderDbCards(dbs, engine) {
  if (!dbs || dbs.length === 0) {
    return '<div class="empty p-20 grid-col-all"><div class="empty-icon">&#9776;</div>' + escapeHtml(t('noDatabases')) + '</div>';
  }
  return dbs.map(function(db) {
    var exportUrl = '/api/databases/' + encodeURIComponent(db) + '/export?engine=' + encodeURIComponent(engine);
    return '<div class="db-card">' +
      '<span>' + escapeHtml(db) + '</span>' +
      '<div class="db-actions">' +
        '<a href="' + exportUrl + '" class="db-action-btn no-underline" title="' + escapeHtml(t('exportSql')) + '" download>⬇</a>' +
        '<button class="db-action-btn danger" onclick="dropDatabase(\'' + escapeHtml(db) + '\',\'' + engine + '\')" title="Drop ' + escapeHtml(db) + '">&times;</button>' +
      '</div>' +
    '</div>';
  }).join('');
}

async function startDbService(event, svc) {
  var btn = event.currentTarget;
  btn.disabled = true;
  btn.textContent = t('starting');
  setDbNotice('', '');
  try {
    await api('/api/services/' + encodeURIComponent(svc) + '/start', { method: 'POST' });
    setDbNotice(t('serviceActionComplete'), 'success');
    setTimeout(function() { renderDatabases(document.getElementById('view')); }, 1500);
  } catch (e) {
    btn.disabled = false;
    setDbNotice(e.message, 'error');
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
  btn.textContent = t('creating');
  setDbNotice('', '');

  try {
    await api('/api/databases', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: name, engine: engine }),
    });
    input.value = '';
    setDbNotice(t('dbCreated') + ': ' + name, 'success');
    await refreshAllDatabases();
  } catch (e) {
    setDbNotice(e.message, 'error');
  } finally {
    btn.disabled = false;
    btn.textContent = origText;
  }
}

async function dropDatabase(name, engine) {
  if (!confirm('Drop database "' + name + '" (' + engine + ')?')) return;
  setDbNotice('', '');

  try {
    await api('/api/databases/' + encodeURIComponent(name) + '?engine=' + encodeURIComponent(engine), { method: 'DELETE' });
    setDbNotice(t('dbDropped') + ': ' + name, 'success');
    await refreshAllDatabases();
  } catch (e) {
    setDbNotice(e.message, 'error');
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
