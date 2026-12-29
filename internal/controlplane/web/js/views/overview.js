// ── Overview View (Hybrid Zero-Docker Native + Optional Docker) ──

var lastOverviewStatus = null;
var overviewProjectFilter = '';
var overviewProjectTab = 'all'; // 'all' | 'active' | 'pinned' | 'unlinked'

function getServiceInfo(workloads, statusData) {
  var tld = (statusData && statusData.tld) || activeTLD || 'test';
  var dnsActive = Boolean(statusData && statusData.dns_active);
  var suffix = dnsActive ? tld : 'localhost';
  var portSuffix = (statusData && statusData.port_forwarding === false) ? ':8443' : '';
  var rts = (statusData && statusData.runtimes) || [];

  function hasNativeKind(kind) {
    for (var i = 0; i < rts.length; i++) {
      if (rts[i].kind === kind && rts[i].installed) return true;
    }
    return false;
  }

  var serviceMap = [
    { nativeKey: 'native-web',      dockerKey: 'damp-caddy',      id: 'caddy',      label: 'FrankenPHP / Caddy', desc: 'reverseProxy', url: '', nativeCapable: hasNativeKind('web') },
    { nativeKey: 'native-mysql',    dockerKey: 'damp-db',         id: 'mysql',      label: 'MySQL 8.4',          desc: 'databases',    url: '', port: '3306', nativeCapable: hasNativeKind('mysql') },
    { nativeKey: 'native-postgres', dockerKey: 'damp-postgres',   id: 'postgres',   label: 'PostgreSQL 16',      desc: 'databases',    url: '', port: '5432', nativeCapable: hasNativeKind('postgres') },
    { nativeKey: 'native-redis',    dockerKey: 'damp-redis',      id: 'redis',      label: 'Redis 7',            desc: 'cache',        url: '', port: '6379', nativeCapable: hasNativeKind('redis') },
    { nativeKey: 'native-mailpit',  dockerKey: 'damp-mailpit',    id: 'mailpit',    label: 'Mailpit',            desc: 'emailTesting', url: 'https://mail.' + suffix + portSuffix, nativeCapable: hasNativeKind('mailpit') },
    { nativeKey: '',                dockerKey: 'damp-phpmyadmin', id: 'phpmyadmin', label: 'PHPMyAdmin',         desc: 'dbManagement', url: 'https://pma.' + suffix + portSuffix, nativeCapable: false },
    { nativeKey: 'damp-host',       dockerKey: '',                id: 'dashboard',  label: t('controlPanelTitle'), desc: 'controlPlane', url: '', controllable: false, virtualState: 'running', badge: '⚡ ' + t('controlPlane') },
    { nativeKey: 'damp-dns',        dockerKey: '',                id: 'dns',        label: dnsActive ? ('*.' + tld + ' + *.localhost') : '*.localhost', desc: 'dns', url: '', controllable: false, virtualState: 'running', badge: dnsActive ? t('hostService') : t('dnsZeroSudo') }
  ];

  return serviceMap.map(function(info) {
    var found = null;
    for (var i = 0; i < workloads.length; i++) {
      var w = workloads[i];
      if ((info.nativeKey && w.name === info.nativeKey) || (info.dockerKey && w.name === info.dockerKey)) {
        found = w;
        if (w.state === 'running') break;
      }
    }
    var state = info.virtualState || (found ? found.state : 'stopped');
    var driver = '';
    var logTarget = '';
    if (found && found.state === 'running') {
      driver = found.execution_mode === 'native' ? '⚡ native' : '🐳 docker';
      if (found.name !== 'native-mysql' && found.name !== 'native-postgres' && found.name !== 'native-redis') {
        logTarget = found.name;
      }
    } else if (info.controllable !== false) {
      driver = info.nativeCapable ? '⚡ native' : '🐳 docker';
    }
    var canStart = info.nativeCapable || Boolean(statusData && statusData.docker_running);
    return {
      name: info.nativeKey || info.dockerKey,
      id: info.id,
      label: info.label,
      desc: t(info.desc),
      url: info.url,
      port: info.port || '',
      state: state,
      driver: driver,
      logTarget: logTarget,
      canControl: canStart,
      controllable: info.controllable !== false,
      badge: info.badge || ''
    };
  });
}

function renderMigrationBanner(data) {
  var mig = data && data.migration;
  if (!mig || !mig.show_banner) return '';
  var busy = Boolean(getPending('migrate:v1'));
  var ctrsNote = (mig.legacy_containers && mig.legacy_containers.length > 0)
    ? '<div class="font-11 text-accent mt-4">Docker: ' + escapeHtml(mig.legacy_containers.join(', ')) + '</div>'
    : '';

  return '<div class="migration-banner">' +
    '<div class="migration-main">' +
      '<div class="font-12"><strong>🔄 ' + escapeHtml(t('migrateBannerTitle')) + '</strong></div>' +
      '<div class="font-11 text-muted mt-4">' + escapeHtml(t('migrateBannerSub')) + '</div>' +
      ctrsNote +
      '<label class="checkbox-inline mt-8">' +
        '<input type="checkbox" id="migrate-prune-images" ' + (busy ? 'disabled ' : '') + '>' +
        '<span>' + escapeHtml(t('migratePruneLabel')) + '</span>' +
      '</label>' +
    '</div>' +
    '<div class="flex-gap-6 flex-shrink-0">' +
      '<button type="button" class="btn btn-sm btn-primary" ' + (busy ? 'disabled ' : '') + 'onclick="runLegacyMigration(event)">' +
        (busy ? '<span class="btn-spinner"></span> ' + escapeHtml(t('migrateRunning')) : '⚡ ' + escapeHtml(t('migrateRunBtn'))) +
      '</button>' +
      '<button type="button" class="btn btn-sm" ' + (busy ? 'disabled ' : '') + 'onclick="dismissLegacyMigration(event)">' +
        escapeHtml(t('migrateDismissBtn')) +
      '</button>' +
    '</div>' +
  '</div>';
}

async function runLegacyMigration(event) {
  if (event) event.stopPropagation();
  var pruneEl = document.getElementById('migrate-prune-images');
  var pruneImages = Boolean(pruneEl && pruneEl.checked);
  setPending('migrate:v1', t('migrateRunning'));
  var toastId = showToast(t('migrateRunning'), 'loading', { id: 'migrate-v1' });
  renderOverview(document.getElementById('view'), true);

  try {
    var rep = await api('/api/migrate', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        migrate_databases: true,
        retire_containers: true,
        prune_images: pruneImages,
        auto_start_docker: true,
      }),
    });
    clearPending('migrate:v1');
    var detail = (rep.warnings && rep.warnings.length > 0) ? rep.warnings[0] : (rep.backup_dir || '');
    var opts = { id: toastId, detail: detail, duration: 8500 };
    if (rep.backup_dir) {
      opts.actionLabel = '📂 ' + t('migrateOpenBackups');
      opts.onAction = function() {
        api('/api/host/open', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ target: 'reveal', path: rep.backup_dir }),
        }).catch(function(err) { showToast(err.message, 'error'); });
      };
    }
    showToast(rep.summary || 'Migration complete', 'success', opts);
    await renderOverview(document.getElementById('view'), true);
  } catch (e) {
    clearPending('migrate:v1');
    showToast(e.message, 'error', { id: toastId });
    renderOverview(document.getElementById('view'), true);
  }
}

async function dismissLegacyMigration(event) {
  if (event) event.stopPropagation();
  try {
    await api('/api/migrate/dismiss', { method: 'POST' });
    renderOverview(document.getElementById('view'), true);
  } catch (e) {
    showToast(e.message, 'error');
  }
}

function renderEngineBanner(data) {
  var provider = data.docker_provider || 'Docker';
  var dockerStarting = getPending('docker:start');
  var dockerBtnText = dockerStarting
    ? '<span class="btn-spinner"></span> ' + escapeHtml(t('startingDocker'))
    : '🐳 ' + escapeHtml(t('startDockerBtn')) + ' ' + escapeHtml(provider);

  if (data.native_web_ready && !data.docker_running) {
    return '<div class="native-ready-banner">' +
      '<div>' +
        '<div class="font-12"><strong class="text-green">⚡ ' + escapeHtml(t('nativeBannerTitle')) + '</strong></div>' +
        '<div class="font-11 text-muted mt-4">' + escapeHtml(t('nativeBannerSub')) +
          (!data.port_forwarding
            ? ' <span class="text-yellow">' + escapeHtml(t('portForwardHint')) + '</span> ' +
              '<button type="button" class="inline-cmd-btn" onclick="copyTextWithToast(event,\'damp trust\',\'damp trust\')">⎘ damp trust</button>'
            : '') +
        '</div>' +
      '</div>' +
      '<button class="btn btn-sm flex-shrink-0" id="btn-start-docker" ' + (dockerStarting ? 'disabled ' : '') + 'onclick="startHostDocker()">' + dockerBtnText + '</button>' +
    '</div>';
  }
  if (!data.native_web_ready && !data.docker_running) {
    var rtPending = getPending('rt:frankenphp');
    return '<div class="docker-offline-banner">' +
      '<div>' +
        '<div class="font-12"><strong>○ ' + escapeHtml(provider) + ' ' + escapeHtml(t('dockerOfflineTitle')) + '</strong></div>' +
        '<div class="font-11 text-muted mt-4">' + escapeHtml(t('dockerOfflineSub')) + '</div>' +
      '</div>' +
      '<div class="flex-gap-6 flex-shrink-0">' +
        '<button class="btn btn-primary" ' + (rtPending ? 'disabled ' : '') + 'onclick="installNativeRuntime(event,\'frankenphp\')">' +
          (rtPending ? '<span class="btn-spinner"></span> frankenphp...' : '⚡ Install Native FrankenPHP') +
        '</button>' +
        '<button class="btn" id="btn-start-docker" ' + (dockerStarting ? 'disabled ' : '') + 'onclick="startHostDocker()">' + dockerBtnText + '</button>' +
      '</div>' +
    '</div>';
  }
  return '';
}

function renderRuntimesStrip(data) {
  var rts = (data && data.runtimes) || [];
  if (!rts.length) return '';
  var pills = rts.map(function(rt) {
    if (rt.installed) {
      var ver = rt.version ? ' ' + rt.version : '';
      if (rt.embedded_php && rt.id === 'frankenphp') ver += ' (PHP ' + rt.embedded_php + ')';
      return '<span class="runtime-pill installed" title="' + escapeHtml(rt.binary_path || rt.source) + '">' +
        '<span class="text-green">✓</span> ' + escapeHtml(rt.id + ver) +
      '</span>';
    }
    if (rt.installable) {
      var pend = getPending('rt:' + rt.id);
      if (pend) {
        return '<button class="runtime-pill installable is-busy" disabled>' +
          '<span class="btn-spinner"></span> ' + escapeHtml(rt.id) + '...' +
        '</button>';
      }
      return '<button class="runtime-pill installable" onclick="installNativeRuntime(event,\'' + escapeHtml(rt.id) + '\')" title="Download standalone static binary into ~/.damp/runtimes/">' +
        '<span>⬇</span> + ' + escapeHtml(rt.id) +
      '</button>';
    }
    return '';
  }).filter(Boolean).join('');

  return '<div class="card p-12 mb-16">' +
    '<div class="flex-gap-8 mb-8">' +
      '<span class="card-title">' + escapeHtml(t('nativeRuntimesTitle')) + '</span>' +
    '</div>' +
    '<div class="runtimes-strip">' + pills + '</div>' +
  '</div>';
}

function refreshRuntimesStripDOM() {
  var wrap = document.getElementById('overview-runtimes');
  if (wrap && lastOverviewStatus) {
    wrap.innerHTML = renderRuntimesStrip(lastOverviewStatus);
  }
}

function renderAdaptiveBar(data) {
  var ad = data.adaptive;
  if (!ad) return '';
  var hw = ad.hardware || {};
  var cfg = ad.configured_mode || 'auto';
  var resolved = (ad.resolved_tier || 'balanced').toUpperCase();
  var hostGiB = hw.host_ram_bytes ? (hw.host_ram_bytes / 1073741824).toFixed(0) : '?';
  var engineTag = data.native_web_ready ? 'Hybrid Native + ' + (hw.docker_provider || 'Docker') : (hw.docker_provider || 'Docker');
  var budget = ad.budget || {};

  var modes = [
    { id: 'auto',        label: 'AUTO (' + resolved + ')' },
    { id: 'eco',         label: 'ECO' },
    { id: 'balanced',    label: 'BALANCED' },
    { id: 'performance', label: 'PERF' }
  ];

  return '<div class="adaptive-bar">' +
    '<div class="adaptive-meta">' +
      '<div class="adaptive-title">' + escapeHtml(t('adaptiveEngine')) + ' · <span class="text-green">' + escapeHtml(resolved) + '</span></div>' +
      '<div class="adaptive-sub">' +
        'Host: ' + hostGiB + ' GiB RAM · ' + (hw.host_cpus || '?') + ' CPUs · ' + escapeHtml(engineTag) +
        ' · Docker Caps: MySQL ' + escapeHtml(budget.mysql_memory || '384m') + ' / App ' + escapeHtml(budget.project_php_memory || '512m') +
      '</div>' +
      (hw.bottleneck_notice ? '<div class="font-11 text-yellow mt-4">⚠ ' + escapeHtml(hw.bottleneck_notice) + '</div>' : '') +
    '</div>' +
    '<div class="tier-group" role="group" aria-label="Adaptive Hardware Profile">' +
      modes.map(function(m) {
        return '<button class="tier-btn ' + (cfg === m.id ? 'active' : '') + '" onclick="changeAdaptiveMode(\'' + m.id + '\')">' + escapeHtml(m.label) + '</button>';
      }).join('') +
    '</div>' +
  '</div>';
}

async function startHostDocker() {
  setPending('docker:start', t('startingDocker'));
  var toastId = showToast(t('startingDocker'), 'loading', { id: 'docker-start' });
  if (currentView === '/') renderOverview(document.getElementById('view'), true);

  try {
    var res = await api('/api/docker/start', { method: 'POST' });
    var attempts = 0;
    var poll = setInterval(async function() {
      attempts++;
      try {
        var st = await api('/api/status');
        if (st.docker_running || attempts >= 16) {
          clearInterval(poll);
          clearPending('docker:start');
          if (st.docker_running) {
            showToast((res.provider || 'Docker') + ' ' + t('running').toLowerCase(), 'success', { id: toastId });
          } else {
            dismissToast(toastId);
          }
          if (currentView === '/') renderOverview(document.getElementById('view'), true);
        }
      } catch (_) {}
    }, 1800);
  } catch (e) {
    clearPending('docker:start');
    showToast(e.message, 'error', { id: toastId });
    if (currentView === '/') renderOverview(document.getElementById('view'), true);
  }
}

async function changeAdaptiveMode(mode) {
  var toastId = showToast(t('adaptiveSwitched') + ' ' + mode.toUpperCase() + '...', 'loading', { id: 'adaptive-mode' });
  try {
    var st = await api('/api/adaptive/mode', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ mode: mode }),
    });
    var tier = ((st && st.resolved_tier) || mode).toUpperCase();
    showToast(t('adaptiveSwitched') + ' ' + mode.toUpperCase() + ' (' + tier + ')', 'success', { id: toastId, duration: 2800 });
    renderOverview(document.getElementById('view'), true);
  } catch (e) {
    showToast(e.message, 'error', { id: toastId });
  }
}

function renderServiceGrid(services) {
  return services.map(function(s) {
    var running = s.state === 'running';
    var action = running ? 'stop' : 'start';
    var pend = getPending('svc:' + s.id);
    var disabledAttr = (pend || (!running && !s.canControl)) ? 'disabled ' : '';
    var btnLabel = pend
      ? '<span class="btn-spinner"></span> ' + escapeHtml(pend.label)
      : escapeHtml(t(action));

    var control = s.controllable
      ? '<button class="btn btn-sm ' + (running ? 'btn-danger' : 'btn-primary') + ' service-control" ' + disabledAttr + 'data-service-action="' + escapeHtml(s.id) + '" onclick="serviceAction(event,\'' + escapeHtml(s.id) + '\',\'' + action + '\')">' + btnLabel + '</button>'
      : '<span class="service-control-plane">' + escapeHtml(s.badge || t('controlPlane')) + '</span>';

    return '<div class="service-card" data-service="' + escapeHtml(s.name) + '">' +
        '<div class="service-header">' +
          '<span class="dot ' + escapeHtml(pend ? 'starting' : s.state) + '"></span>' +
          (s.driver ? '<span class="svc-driver-tag">' + escapeHtml(s.driver) + '</span>' : '') +
        '</div>' +
        '<div class="service-name">' + escapeHtml(s.label) + '</div>' +
        '<div class="service-desc">' + escapeHtml(s.desc) +
          (s.port ? ' · :' + escapeHtml(s.port) : '') +
        '</div>' +
        '<div class="service-actions">' + control +
          (s.url && running ? '<a href="' + escapeHtml(s.url) + '" onclick="openExternalUrl(event,\'' + escapeHtml(s.url) + '\')" class="btn btn-sm no-underline">' + escapeHtml(t('open')) + ' ↗</a>' : '') +
          (s.logTarget ? '<a href="#/logs?container=' + encodeURIComponent(s.logTarget) + '" class="btn-icon no-underline" title="' + escapeHtml(t('viewLogs')) + '">☷</a>' : '') +
        '</div>' +
      '</div>';
  }).join('');
}

function renderPhpInlineSelect(p) {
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

function renderExecToggle(p) {
  var isDocker = p.execution_mode === 'docker';
  var cls = isDocker ? 'docker' : 'native';
  var pend = getPending('exec:' + p.name);
  var lbl = pend
    ? '<span class="btn-spinner"></span> ' + escapeHtml(pend.label)
    : (isDocker ? '🐳 docker' : '⚡ native');
  return '<button class="exec-toggle ' + cls + '" ' + (pend ? 'disabled ' : '') + 'title="Click to toggle between Zero-Docker Native and Docker Container" onclick="toggleProjectExecMode(event,\'' + escapeHtml(p.name) + '\',\'' + (isDocker ? 'docker' : 'native') + '\')">' + lbl + '</button>';
}

function matchesProjectQuery(p, query) {
  if (!query) return true;
  var q = query.toLowerCase();
  return (p.name && p.name.toLowerCase().indexOf(q) !== -1) ||
    (p.template && p.template.toLowerCase().indexOf(q) !== -1) ||
    (p.php_version && p.php_version.toLowerCase().indexOf(q) !== -1) ||
    (p.path && p.path.toLowerCase().indexOf(q) !== -1) ||
    (p.domain && p.domain.toLowerCase().indexOf(q) !== -1);
}

function matchesProjectTab(p, tab) {
  var isUnlinked = p.health === 'unlinked' || p.health === 'broken_path';
  if (tab === 'active') return p.status === 'running' || p.status === 'starting';
  if (tab === 'pinned') return Boolean(p.pinned);
  if (tab === 'unlinked') return isUnlinked;
  return true;
}

function renderOverviewFilterTabs(projects) {
  var list = projects || [];
  var activeCount = list.filter(function(p) { return p.status === 'running' || p.status === 'starting'; }).length;
  var pinnedCount = list.filter(function(p) { return p.pinned; }).length;
  var unlinkedCount = list.filter(function(p) { return p.health === 'unlinked' || p.health === 'broken_path'; }).length;

  var tabs = [
    { id: 'all', label: t('filterAll') + ' (' + list.length + ')' },
    { id: 'active', label: '● ' + t('filterActive') + ' (' + activeCount + ')' },
  ];
  if (pinnedCount > 0 || overviewProjectTab === 'pinned') {
    tabs.push({ id: 'pinned', label: '★ ' + t('filterPinned') + ' (' + pinnedCount + ')' });
  }
  if (unlinkedCount > 0 || overviewProjectTab === 'unlinked') {
    tabs.push({ id: 'unlinked', label: '⚠ ' + t('filterUnlinked') + ' (' + unlinkedCount + ')' });
  }

  return tabs.map(function(tb) {
    return '<button type="button" class="pill-tab ' + (overviewProjectTab === tb.id ? 'active' : '') + '" onclick="setOverviewProjectTab(\'' + tb.id + '\')">' +
      escapeHtml(tb.label) +
    '</button>';
  }).join('');
}

function setOverviewProjectTab(tab) {
  overviewProjectTab = tab || 'all';
  if (!lastOverviewStatus) return;
  var tabsEl = document.getElementById('overview-project-tabs');
  if (tabsEl) tabsEl.innerHTML = renderOverviewFilterTabs(lastOverviewStatus.projects || []);
  var listEl = document.getElementById('overview-project-list');
  if (listEl) listEl.innerHTML = renderOverviewProjects(lastOverviewStatus.projects || [], lastOverviewStatus);
}

function onOverviewFilterInput(val) {
  overviewProjectFilter = val || '';
  if (!lastOverviewStatus) return;
  var listEl = document.getElementById('overview-project-list');
  if (listEl) {
    listEl.innerHTML = renderOverviewProjects(lastOverviewStatus.projects || [], lastOverviewStatus);
  }
}

function renderOverviewProjects(projects, data) {
  if (!projects || projects.length === 0) {
    return '<div class="empty p-20"><div class="empty-icon">⚙</div><div class="empty-text">' + t('noProjects') + '</div>' +
      '<div class="empty-hint"><a href="#/projects" class="text-accent">' + t('noProjectsHint') + ' →</a></div></div>';
  }
  var filtered = projects.filter(function(p) {
    return matchesProjectTab(p, overviewProjectTab) && matchesProjectQuery(p, overviewProjectFilter);
  });
  if (filtered.length === 0) {
    return '<div class="empty p-20"><div class="empty-text">' + escapeHtml(t('noMatchingProjects')) + '</div></div>';
  }

  return filtered.map(function(p) {
    var pend = getPending('proj:' + p.name);
    var running = p.status === 'running';
    var starting = Boolean(pend) || p.status === 'starting';
    var needsLink = p.health === 'unlinked' || p.health === 'broken_path';
    var dotClass = starting ? 'starting' : running ? 'running' : 'stopped';
    var nextAction = running ? 'stop' : 'start';
    var targetUrl = p.primary_url || ('https://' + (p.local_domain || p.domain));
    var hostLabel = targetUrl.replace(/^https?:\/\//, '');
    var canToggle = (p.execution_mode !== 'docker') || Boolean(data && data.docker_running) || running;

    var healthChip = '';
    if (needsLink) {
      var hLabel = p.health === 'broken_path' ? t('folderNotFound') : t('unlinked');
      healthChip = '<span class="health-chip">⚠ ' + escapeHtml(hLabel) + '</span>';
    }

    var primaryBtn = '';
    if (needsLink) {
      primaryBtn = '<button class="btn btn-sm" onclick="promptLinkProjectFolder(\'' + escapeHtml(p.name) + '\',{action:\'start\'})">📁 ' + escapeHtml(t('relinkFolder')) + '</button>';
    } else {
      primaryBtn = '<button class="btn btn-sm ' + (running ? 'btn-danger' : 'btn-primary') + '" ' + ((!canToggle || pend) ? 'disabled ' : '') + 'onclick="overviewProjectToggle(event,\'' + escapeHtml(p.name) + '\',\'' + nextAction + '\')">' +
        (pend ? '<span class="btn-spinner"></span> ' + escapeHtml(pend.label) : (starting ? escapeHtml(t('starting')) : escapeHtml(t(nextAction)))) +
      '</button>';
    }

    var urlTag = running
      ? '<button type="button" class="url-chip is-live" onclick="openExternalUrl(event,\'' + escapeHtml(targetUrl) + '\')" title="' + escapeHtml(t('open')) + '">' + escapeHtml(hostLabel) + ' ↗</button>'
      : '<button type="button" class="url-chip" onclick="copyTextWithToast(event,\'' + escapeHtml(targetUrl) + '\',\'' + escapeHtml(hostLabel) + '\')" title="Copy URL">' + escapeHtml(hostLabel) + '</button>';

    var pinBtn = '<button type="button" class="pin-btn ' + (p.pinned ? 'is-pinned' : '') + '" title="' + escapeHtml(t('pinProject')) + '" onclick="toggleProjectPin(event,\'' + escapeHtml(p.name) + '\')">' + (p.pinned ? '★' : '☆') + '</button>';

    return '<div class="container-row">' +
      '<div class="container-info">' +
        '<span class="dot ' + dotClass + '"></span>' +
        '<div>' +
          '<div class="flex-gap-6">' +
            pinBtn +
            '<span class="container-name">' + escapeHtml(p.name) + '</span>' +
            renderExecToggle(p) +
            renderPhpInlineSelect(p) +
            healthChip +
          '</div>' +
          '<div class="container-meta">' + urlTag + (p.template ? ' <span class="meta-sep">·</span> ' + escapeHtml(p.template) : '') + '</div>' +
        '</div>' +
      '</div>' +
      '<div class="container-actions">' +
        (p.path && !needsLink ? '<button class="host-btn" title="' + escapeHtml(t('openEditor')) + '" onclick="openOnHost(event,\'' + escapeHtml(p.name) + '\',\'editor\')">⌨</button>' : '') +
        (p.path && !needsLink ? '<button class="host-btn" title="' + escapeHtml(t('openFolder')) + '" onclick="openOnHost(event,\'' + escapeHtml(p.name) + '\',\'folder\')">📂</button>' : '') +
        (running ? '<a href="' + escapeHtml(targetUrl) + '" onclick="openExternalUrl(event,\'' + escapeHtml(targetUrl) + '\')" class="btn btn-sm no-underline">' + escapeHtml(t('open')) + ' ↗</a>' : '') +
        primaryBtn +
      '</div>' +
    '</div>';
  }).join('');
}

function scheduleFollowUpOverviewSync() {
  setTimeout(function() {
    if (currentView === '/') renderOverview(document.getElementById('view'), true);
  }, 1500);
}

async function overviewProjectToggle(event, name, action) {
  event.stopPropagation();
  var pendLabel = action === 'start' ? t('starting') : t('stopping');
  setPending('proj:' + name, pendLabel);
  var toastId = showToast(name + ': ' + pendLabel, 'loading', { id: 'proj-' + name });
  renderOverview(document.getElementById('view'), true);

  try {
    await api('/api/projects/' + encodeURIComponent(name) + '/' + action, { method: 'POST' });
    clearPending('proj:' + name);
    var projUrl = '';
    if (lastOverviewStatus && lastOverviewStatus.projects) {
      for (var i = 0; i < lastOverviewStatus.projects.length; i++) {
        if (lastOverviewStatus.projects[i].name === name) {
          projUrl = lastOverviewStatus.projects[i].primary_url;
          break;
        }
      }
    }
    var toastOpts = { id: toastId };
    if (action === 'start' && projUrl) {
      toastOpts.actionLabel = t('open') + ' ↗';
      toastOpts.onAction = function() { openExternalUrl(null, projUrl); };
    }
    showToast(name + ': ' + (action === 'start' ? t('running') : t('stopped')), 'success', toastOpts);
    await renderOverview(document.getElementById('view'), true);
    scheduleFollowUpOverviewSync();
  } catch (e) {
    clearPending('proj:' + name);
    if (e.status === 428) {
      dismissToast(toastId);
      promptLinkProjectFolder(name, { action: action });
      renderOverview(document.getElementById('view'), true);
      return;
    }
    showToast(name + ': ' + e.message, 'error', { id: toastId });
    renderOverview(document.getElementById('view'), true);
  }
}

async function serviceAction(event, service, action) {
  event.stopPropagation();
  var pendLabel = action === 'start' ? t('starting') : t('stopping');
  setPending('svc:' + service, pendLabel);
  var toastId = showToast(service.toUpperCase() + ': ' + pendLabel, 'loading', { id: 'svc-' + service });
  if (lastOverviewStatus) {
    var grid = document.querySelector('.service-grid');
    if (grid) grid.innerHTML = renderServiceGrid(getServiceInfo(containers, lastOverviewStatus));
  }

  try {
    var res = await api('/api/services/' + encodeURIComponent(service) + '/' + action, { method: 'POST' });
    clearPending('svc:' + service);
    showToast((res && res.output) || (service + ': ' + t('serviceActionComplete')), 'success', { id: toastId });
    await renderOverview(document.getElementById('view'), true);
    scheduleFollowUpOverviewSync();
  } catch (e) {
    clearPending('svc:' + service);
    showToast(service + ': ' + e.message, 'error', { id: toastId });
    renderOverview(document.getElementById('view'), true);
  }
}

function setActionNotice(message, kind) {
  if (!message) return;
  showToast(message, kind || 'info');
}

function formatRuntimeBytes(bytes) {
  if (!bytes) return '0 MiB';
  if (bytes >= 1073741824) return (bytes / 1073741824).toFixed(2) + ' GiB';
  return (bytes / 1048576).toFixed(1) + ' MiB';
}

function renderRuntimeObservability(data, workloads) {
  var runtime = (data && data.runtime) || {};
  var measured = workloads.filter(function(c) { return c.resources; }).sort(function(a, b) {
    return b.resources.memory_usage - a.resources.memory_usage;
  });
  var rows = measured.map(function(c) {
    var r = c.resources;
    var isNative = c.execution_mode === 'native';
    var budget = r.memory_limited ? formatRuntimeBytes(r.memory_limit) : t('unbounded');
    var percent = r.memory_limited ? r.memory_percent.toFixed(0) + '%' : (isNative ? '⚡' : '—');
    return '<div class="runtime-row pressure-' + escapeHtml(isNative ? 'ok' : r.pressure) + '">' +
      '<span class="runtime-name">' + escapeHtml(c.name) + '</span>' +
      '<span>' + formatRuntimeBytes(r.memory_usage) + (isNative ? ' · ' + budget : ' / ' + budget) + '</span>' +
      '<span>' + percent + '</span>' +
      '<span>' + (isNative ? (c.image || 'native') : (r.cpu_percent.toFixed(1) + '% CPU')) + '</span>' +
      '<span>' + r.pids + (isNative ? ' proc' : ' PIDs') + '</span>' +
    '</div>';
  }).join('');
  if (!rows) rows = '<div class="empty-text p-12">' + t('noRuntimeSamples') + '</div>';
  return '<div class="card runtime-observability">' +
    '<div class="card-header"><span class="card-title">' + t('runtimeHealth') + '</span>' +
      '<span class="runtime-latency">Host API ' + ((data && data.response_time_ms) || 0) + ' ms</span></div>' +
    '<div class="runtime-summary">' +
      '<strong>' + formatRuntimeBytes(runtime.memory_usage || 0) + '</strong> ' + t('containerMemory') +
      '<span>' + (runtime.running_containers || 0) + ' ' + t('active').toLowerCase() + '</span>' +
      '<span class="' + ((runtime.warnings || 0) ? 'runtime-alert' : '') + '">' + (runtime.warnings || 0) + ' ' + t('warnings') + '</span>' +
    '</div><div class="runtime-list">' + rows + '</div></div>';
}

function renderEngineActionButtons(canStartEngine) {
  var pendUp = getPending('engine:up');
  var pendDown = getPending('engine:down');
  return '<button class="btn btn-sm btn-primary" id="btn-engine-up" ' + ((!canStartEngine || pendUp || pendDown) ? 'disabled ' : '') + 'onclick="engineAction(\'up\')">' +
      (pendUp ? '<span class="btn-spinner"></span> ' + escapeHtml(t('starting')) : '▶ ' + escapeHtml(t('startMinimal'))) +
    '</button>' +
    '<button class="btn btn-sm btn-danger" id="btn-engine-down" ' + ((pendUp || pendDown) ? 'disabled ' : '') + 'onclick="engineAction(\'down\')">' +
      (pendDown ? '<span class="btn-spinner"></span> ' + escapeHtml(t('stopping')) : '■ ' + escapeHtml(t('stopEngine'))) +
    '</button>';
}

function isSelectFocusedIn(containerEl) {
  if (!containerEl || !document.activeElement) return false;
  return containerEl.contains(document.activeElement) && document.activeElement.tagName === 'SELECT';
}

function refreshOverviewFromHybridSSE(payload) {
  if (!lastOverviewStatus || !payload) return;
  var el = document.getElementById('view');
  if (!el || !el.querySelector('.service-grid')) return;

  var liveWorkloads = payload.containers || [];
  lastOverviewStatus.containers = liveWorkloads;
  if (payload.runtime) lastOverviewStatus.runtime = payload.runtime;
  if (typeof payload.docker_running === 'boolean') lastOverviewStatus.docker_running = payload.docker_running;
  if (typeof payload.native_web_running === 'boolean') lastOverviewStatus.native_web_running = payload.native_web_running;
  if (Array.isArray(payload.projects)) lastOverviewStatus.projects = payload.projects;

  var services = getServiceInfo(liveWorkloads, lastOverviewStatus);
  el.querySelector('.service-grid').innerHTML = renderServiceGrid(services);

  var running = liveWorkloads.filter(function(c) { return c.state === 'running'; }).length;
  var runningEl = el.querySelector('.running-stat .stat-mini-value');
  if (runningEl) runningEl.textContent = running;

  var obsWrap = document.getElementById('overview-observability');
  if (obsWrap) obsWrap.innerHTML = renderRuntimeObservability(lastOverviewStatus, liveWorkloads);

  if (Array.isArray(payload.projects)) {
    var tabsEl = document.getElementById('overview-project-tabs');
    if (tabsEl) tabsEl.innerHTML = renderOverviewFilterTabs(payload.projects);
    var projList = document.getElementById('overview-project-list');
    if (projList && !isSelectFocusedIn(projList)) {
      projList.innerHTML = renderOverviewProjects(payload.projects, lastOverviewStatus);
    }
    var pStat = el.querySelector('.projects-stat .stat-mini-value');
    if (pStat) pStat.textContent = payload.projects.length;
    var pCount = el.querySelector('.projects-count');
    if (pCount) pCount.textContent = payload.projects.length;
  }
}

async function renderOverview(el, preserveScroll) {
  if (!el) return;
  var hasExistingShell = Boolean(preserveScroll && el.querySelector('.service-grid'));
  if (!el.innerHTML) {
    el.innerHTML = '<div class="loading-box">Loading DAMP...</div>';
  }

  try {
    var data = await api('/api/status');
    lastOverviewStatus = data;
    window.lastOverviewStatus = data;
    updateSidebarLinks(data.tld, data.dns_active, data.version, data.port_forwarding);
    containers = data.containers || [];
    updateStatusBar();

    var allWorkloads = data.containers || [];
    var projects = data.projects || [];
    var running = allWorkloads.filter(function(c) { return c.state === 'running'; }).length;
    var mysqlDbs = data.databases || [];
    var pgDbs = data.postgres_databases || [];
    var allDbs = mysqlDbs.concat(pgDbs);
    var services = getServiceInfo(allWorkloads, data);
    var canStartEngine = Boolean(data.native_web_ready || data.docker_running);

    if (hasExistingShell) {
      var migWrap = document.getElementById('overview-migration');
      if (migWrap) migWrap.innerHTML = renderMigrationBanner(data);
      var bannerWrap = document.getElementById('overview-banners');
      if (bannerWrap) bannerWrap.innerHTML = renderEngineBanner(data);
      var adaptWrap = document.getElementById('overview-adaptive');
      if (adaptWrap) adaptWrap.innerHTML = renderAdaptiveBar(data);
      var rtWrap = document.getElementById('overview-runtimes');
      if (rtWrap) rtWrap.innerHTML = renderRuntimesStrip(data);

      var rStat = el.querySelector('.running-stat .stat-mini-value');
      if (rStat) rStat.textContent = running;
      var pStat = el.querySelector('.projects-stat .stat-mini-value');
      if (pStat) pStat.textContent = projects.length;
      var dStat = el.querySelector('.dbs-stat .stat-mini-value');
      if (dStat) dStat.textContent = allDbs.length;

      var obsWrap = document.getElementById('overview-observability');
      if (obsWrap) obsWrap.innerHTML = renderRuntimeObservability(data, allWorkloads);

      var engBtns = document.getElementById('overview-engine-btns');
      if (engBtns) engBtns.innerHTML = renderEngineActionButtons(canStartEngine);

      var grid = el.querySelector('.service-grid');
      if (grid) grid.innerHTML = renderServiceGrid(services);

      var tabsEl = document.getElementById('overview-project-tabs');
      if (tabsEl) tabsEl.innerHTML = renderOverviewFilterTabs(projects);
      var projList = document.getElementById('overview-project-list');
      if (projList && !isSelectFocusedIn(projList)) {
        projList.innerHTML = renderOverviewProjects(projects, data);
      }
      var pCount = el.querySelector('.projects-count');
      if (pCount) pCount.textContent = projects.length;

      var dbList = document.getElementById('overview-db-list');
      if (dbList) dbList.innerHTML = renderOverviewDbs(mysqlDbs, pgDbs);
      var dCount = el.querySelector('.dbs-count');
      if (dCount) dCount.textContent = allDbs.length;
      return;
    }

    el.innerHTML =
      '<div id="overview-migration">' + renderMigrationBanner(data) + '</div>' +
      '<div id="overview-banners">' + renderEngineBanner(data) + '</div>' +
      '<div id="overview-adaptive">' + renderAdaptiveBar(data) + '</div>' +
      '<div id="overview-runtimes">' + renderRuntimesStrip(data) + '</div>' +

      '<div class="grid-3 fade-in mb-20" id="overview-stats">' +
        renderStatMini(running, t('containersRunning'), 'running-stat') +
        renderStatMini(projects.length, t('projects'), 'projects-stat') +
        renderStatMini(allDbs.length, t('databases'), 'dbs-stat') +
      '</div>' +

      '<div id="overview-observability">' + renderRuntimeObservability(data, allWorkloads) + '</div>' +

      '<div class="card fade-in p-16 rounded-16 bg-subtle">' +
        '<div class="card-header mb-12">' +
          '<span class="card-title">' + t('services') + '</span>' +
          '<div class="container-actions" id="overview-engine-btns">' +
            renderEngineActionButtons(canStartEngine) +
          '</div>' +
        '</div>' +
        '<div class="service-grid">' +
          renderServiceGrid(services) +
        '</div>' +
      '</div>' +

      '<div class="grid-2">' +
        '<div class="card fade-in">' +
          '<div class="card-header gap-10">' +
            '<div class="flex-gap-6">' +
              '<span class="card-title">' + t('projects') + '</span>' +
              '<span class="card-count projects-count">' + projects.length + '</span>' +
            '</div>' +
            '<input type="search" class="filter-input" id="overview-project-filter" value="' + escapeHtml(overviewProjectFilter) + '" placeholder="' + escapeHtml(t('filterProjects')) + '" oninput="onOverviewFilterInput(this.value)">' +
          '</div>' +
          '<div class="pill-tabs mb-12" id="overview-project-tabs">' + renderOverviewFilterTabs(projects) + '</div>' +
          '<div id="overview-project-list" class="overview-projects-scroll">' + renderOverviewProjects(projects, data) + '</div>' +
        '</div>' +

        '<div class="card fade-in">' +
          '<div class="card-header">' +
            '<div class="flex-gap-6">' +
              '<span class="card-title">' + t('databases') + '</span>' +
              '<span class="card-count dbs-count">' + allDbs.length + '</span>' +
            '</div>' +
            '<a href="#/databases" class="btn btn-sm no-underline">' + escapeHtml(t('databases')) + ' →</a>' +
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
    items.push(
      '<button type="button" class="db-card db-card-copy" onclick="copyTextWithToast(event,\'' + escapeHtml(db) + '\',\'' + escapeHtml(db) + '\')" title="Click to copy database name">' +
        '<span>' + escapeHtml(db) + '</span><span class="font-10 text-muted">mysql</span>' +
      '</button>'
    );
  });
  (pgDbs || []).forEach(function(db) {
    items.push(
      '<button type="button" class="db-card db-card-copy" onclick="copyTextWithToast(event,\'' + escapeHtml(db) + '\',\'' + escapeHtml(db) + '\')" title="Click to copy database name">' +
        '<span>' + escapeHtml(db) + '</span><span class="font-10 text-muted">pg</span>' +
      '</button>'
    );
  });
  if (items.length === 0) {
    return '<div class="empty-text p-12 grid-col-all">' + t('noDatabases') + '</div>';
  }
  return items.join('');
}

function renderStatMini(value, label, className) {
  return '<div class="stat-mini ' + className + '">' +
    '<div class="stat-mini-value">' + value + '</div>' +
    '<div class="stat-mini-label">' + escapeHtml(label) + '</div>' +
  '</div>';
}

async function engineAction(action) {
  var pendKey = 'engine:' + action;
  var pendLabel = action === 'up' ? t('starting') : t('stopping');
  setPending(pendKey, pendLabel);
  var toastId = showToast(pendLabel, 'loading', { id: 'engine-action' });
  renderOverview(document.getElementById('view'), true);

  try {
    var res = await api('/api/engine/' + action, { method: 'POST' });
    clearPending(pendKey);
    var msg = action === 'up' ? t('minimalStarted') : t('engineStopped');
    showToast(msg, 'success', { id: toastId, detail: (res && res.output) || '' });
    await renderOverview(document.getElementById('view'), true);
    scheduleFollowUpOverviewSync();
  } catch (e) {
    clearPending(pendKey);
    showToast(e.message, 'error', { id: toastId });
    renderOverview(document.getElementById('view'), true);
  }
}
