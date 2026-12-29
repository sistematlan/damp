// ── Logs View ─────────────────────────────────────────

var logSource = null;

async function renderLogs(el, query) {
  if (logSource) {
    logSource.close();
    logSource = null;
  }

  try {
    var data = await api('/api/status');
    var allContainers = data.containers || [];
    var requested = (query && query.container) || '';

    // Allow matching exact workload name, native Node `proj-<name>`, or shared `native-web`
    var preselected = '';
    var sharedFallback = false;
    if (requested) {
      for (var i = 0; i < allContainers.length; i++) {
        var c = allContainers[i];
        var cname = c.name;
        if (cname === requested || cname === 'proj-' + requested || c.project === requested || cname.indexOf(requested + '-') === 0) {
          preselected = cname;
          break;
        }
      }
      if (!preselected) {
        for (var j = 0; j < allContainers.length; j++) {
          if (allContainers[j].name === 'native-web') {
            preselected = 'native-web';
            sharedFallback = true;
            break;
          }
        }
      }
    }

    el.innerHTML =
      '<div class="fade-in">' +
        '<div class="log-controls">' +
          '<select id="log-container" onchange="switchLogContainer()">' +
            '<option value="">' + escapeHtml(t('selectContainer')) + '</option>' +
            allContainers.map(function(c) {
              var suffix = c.state === 'running' ? '' : ' (' + c.state + ')';
              var sel = c.name === preselected ? ' selected' : '';
              return '<option value="' + escapeHtml(c.name) + '"' + sel + '>' + escapeHtml(c.name + suffix) + '</option>';
            }).join('') +
          '</select>' +
          '<button class="btn btn-sm" onclick="copyCurrentLogs(event)">⎘ Copy</button>' +
          '<button class="btn btn-sm" onclick="clearLogs()">' + escapeHtml(t('clear')) + '</button>' +
          '<label class="checkbox-inline">' +
            '<input type="checkbox" id="log-autoscroll" checked> ' + escapeHtml(t('autoScroll')) +
          '</label>' +
        '</div>' +
        '<div class="log-viewer" id="log-output">' + escapeHtml(t('selectContainerHint')) + '</div>' +
      '</div>';

    if (preselected) {
      if (sharedFallback && typeof showToast === 'function') {
        showToast(requested + ' → native-web', 'info', { duration: 2500 });
      }
      switchLogContainer();
    }
  } catch (e) {
    el.innerHTML = '<div class="empty"><div class="empty-icon">&#9888;</div><div class="empty-text">' + t('cannotLoad') + '</div><div class="empty-hint">' + escapeHtml(e.message) + '</div></div>';
  }
}

function appendLogNotice(output, text, colorVar) {
  var div = document.createElement('div');
  div.style.color = colorVar;
  div.style.marginTop = '8px';
  div.textContent = text;
  output.appendChild(div);
}

function switchLogContainer() {
  var select = document.getElementById('log-container');
  var name = select ? select.value : '';
  if (logSource) {
    logSource.close();
    logSource = null;
  }
  if (!name) return;

  var output = document.getElementById('log-output');
  output.textContent = t('connecting') + ' ' + name + '...\n';

  function connect() {
    if (logSource) logSource.close();

    logSource = new EventSource('/api/containers/' + encodeURIComponent(name) + '/logs');

    logSource.addEventListener('log-line', function(event) {
      var checkbox = document.getElementById('log-autoscroll');
      var isAtBottom = output.scrollHeight - output.clientHeight <= output.scrollTop + 60;

      output.appendChild(document.createTextNode(event.data + '\n'));

      if (checkbox && checkbox.checked && isAtBottom) {
        output.scrollTop = output.scrollHeight;
      }
    });

    logSource.addEventListener('error', function(event) {
      if (event && event.data) {
        appendLogNotice(output, t('error') + ': ' + event.data, 'var(--red)');
      }
    });

    logSource.onerror = function() {
      if (logSource && logSource.readyState === EventSource.CLOSED) {
        appendLogNotice(output, t('connectionLost'), 'var(--yellow)');
        setTimeout(function() {
          var curr = document.getElementById('log-container');
          if (curr && curr.value === name) connect();
        }, 3000);
      }
    };
  }

  connect();
}

function clearLogs() {
  var output = document.getElementById('log-output');
  if (output) output.textContent = '';
}

function copyCurrentLogs(event) {
  var output = document.getElementById('log-output');
  if (!output) return;
  if (typeof copyTextWithToast === 'function') {
    copyTextWithToast(event, output.textContent || '', 'logs');
  }
}

window.addEventListener('hashchange', function() {
  if (logSource) {
    logSource.close();
    logSource = null;
  }
});
