(function () {
  'use strict';

  var SVG_NS = 'http://www.w3.org/2000/svg';
  var TOKEN_KEY = 'harness2_mcp_token';
  var THEME_KEY = 'harness2_ui_theme';
  var ALWAYS_ON_LIMIT = 12000;
  var TAB_IDS = ['search', 'graph', 'consolidate', 'audit', 'plugins'];

  var DOMAIN_PALETTE = [
    'var(--dom-1)',
    'var(--dom-2)',
    'var(--dom-3)',
    'var(--dom-4)',
    'var(--dom-5)',
    'var(--dom-6)'
  ];

  var state = {
    activeTab: 'search',
    overview: null,
    readOnly: false,
    authRequired: false,
    searchResults: [],
    searchDebounce: null,
    graphData: null,
    graphLoaded: false,
    graphTransform: { x: 0, y: 0, k: 1 },
    graphDragging: false,
    graphDragStart: { x: 0, y: 0, tx: 0, ty: 0 },
    graphDragMoved: false,
    graphNodeEls: [],
    graphEdgeEls: [],
    consolidateReport: null,
    consolidateLoaded: false,
    upgradeLoaded: false,
    driftLoaded: false,
    auditReport: null,
    auditLoaded: false,
    pluginsData: null,
    pluginsLoaded: false,
    drawerRecord: null,
    editorMode: 'create',
    editorReturnFocus: null,
    lastFocusEl: null,
    pendingRetry: null
  };

  function byId(id) {
    return document.getElementById(id);
  }

  function el(tag, className, text) {
    var node = document.createElement(tag);
    if (className) {
      node.className = className;
    }
    if (text !== undefined && text !== null) {
      node.textContent = String(text);
    }
    return node;
  }

  function svgEl(tag, attrs) {
    var node = document.createElementNS(SVG_NS, tag);
    if (attrs) {
      var keys = Object.keys(attrs);
      for (var i = 0; i < keys.length; i++) {
        node.setAttribute(keys[i], String(attrs[keys[i]]));
      }
    }
    return node;
  }

  function clearNode(node) {
    while (node && node.firstChild) {
      node.removeChild(node.firstChild);
    }
  }

  function getToken() {
    try {
      return window.sessionStorage.getItem(TOKEN_KEY) || '';
    } catch (_err) {
      return '';
    }
  }

  function setToken(tok) {
    try {
      if (tok) {
        window.sessionStorage.setItem(TOKEN_KEY, tok);
      } else {
        window.sessionStorage.removeItem(TOKEN_KEY);
      }
    } catch (_err) {
      // sessionStorage may be blocked in restricted contexts.
    }
    updateTokenButton();
  }

  function updateTokenButton() {
    var btn = byId('btn-token');
    if (!btn) {
      return;
    }
    var hasTok = getToken().length > 0;
    btn.textContent = hasTok ? 'Token set' : 'Token';
    btn.setAttribute('aria-label', hasTok ? 'Manage Bearer token (currently set)' : 'Set Bearer token');
  }

  function initTheme() {
    var saved = '';
    try {
      saved = window.sessionStorage.getItem(THEME_KEY) || '';
    } catch (_err) {
      saved = '';
    }
    var prefersDark = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches;
    var theme = saved === 'light' || saved === 'dark' ? saved : (prefersDark ? 'dark' : 'light');
    applyTheme(theme);
  }

  function applyTheme(theme) {
    document.documentElement.setAttribute('data-theme', theme);
    var btn = byId('btn-theme');
    if (btn) {
      var isDark = theme === 'dark';
      btn.setAttribute('aria-pressed', isDark ? 'true' : 'false');
      btn.textContent = isDark ? 'Light mode' : 'Dark mode';
      btn.setAttribute('aria-label', isDark ? 'Switch to light mode' : 'Switch to dark mode');
    }
  }

  function toggleTheme() {
    var cur = document.documentElement.getAttribute('data-theme') === 'dark' ? 'dark' : 'light';
    var next = cur === 'dark' ? 'light' : 'dark';
    applyTheme(next);
    try {
      window.sessionStorage.setItem(THEME_KEY, next);
    } catch (_err) {
      // Ignore storage errors.
    }
  }

  function showGlobalStatus(message, kind) {
    var banner = byId('global-status');
    if (!banner) {
      return;
    }
    if (!message) {
      banner.hidden = true;
      banner.textContent = '';
      banner.removeAttribute('data-kind');
      return;
    }
    banner.textContent = message;
    banner.setAttribute('data-kind', kind || 'info');
    banner.hidden = false;
  }

  function apiFetch(path, options, retryFn) {
    var opts = options || {};
    var headers = {};
    if (opts.headers) {
      var hKeys = Object.keys(opts.headers);
      for (var i = 0; i < hKeys.length; i++) {
        headers[hKeys[i]] = opts.headers[hKeys[i]];
      }
    }
    var tok = getToken();
    if (tok) {
      headers.Authorization = 'Bearer ' + tok;
    }
    if (opts.body !== undefined) {
      headers['Content-Type'] = 'application/json';
    }
    return fetch(path, {
      method: opts.method || 'GET',
      headers: headers,
      body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
      credentials: 'same-origin'
    }).then(function (resp) {
      return resp.text().then(function (raw) {
        var data = null;
        if (raw) {
          try {
            data = JSON.parse(raw);
          } catch (_e) {
            data = { error: raw.trim() };
          }
        }
        if (resp.status === 401) {
          state.authRequired = true;
          if (retryFn) {
            state.pendingRetry = retryFn;
          }
          openTokenModal(true, 'Authentication required. Enter the MCP Bearer token configured on the server.');
          var authErr = new Error('Unauthorized (401): enter a valid Bearer token.');
          authErr.status = 401;
          throw authErr;
        }
        if (!resp.ok) {
          var msg = (data && data.error) ? data.error : ('Request failed (' + resp.status + ')');
          var err = new Error(msg);
          err.status = resp.status;
          throw err;
        }
        return data;
      });
    });
  }

  function renderStateBox(container, title, detail, kind) {
    clearNode(container);
    var box = el('div', 'state-box');
    if (kind) {
      box.setAttribute('data-kind', kind);
    }
    box.appendChild(el('strong', 'state-title', title));
    if (detail) {
      box.appendChild(el('p', 'state-detail', detail));
    }
    container.appendChild(box);
  }

  function formatTimestamp(ts) {
    if (!ts) {
      return 'n/a';
    }
    var d = new Date(ts);
    if (isNaN(d.getTime())) {
      return ts;
    }
    return d.toISOString().replace('T', ' ').slice(0, 19) + 'Z';
  }

  function formatNum(v, digits) {
    var n = Number(v);
    if (!isFinite(n)) {
      return '0';
    }
    return n.toFixed(digits === undefined ? 2 : digits);
  }

  function makeBadge(text, tone) {
    var b = el('span', 'badge', text);
    if (tone) {
      b.setAttribute('data-tone', tone);
    }
    return b;
  }

  function populateSelect(selectEl, items, defaultLabel) {
    if (!selectEl) {
      return;
    }
    var prev = selectEl.value;
    clearNode(selectEl);
    var optAll = el('option', '', defaultLabel);
    optAll.value = '';
    selectEl.appendChild(optAll);
    for (var i = 0; i < items.length; i++) {
      var opt = el('option', '', items[i]);
      opt.value = items[i];
      selectEl.appendChild(opt);
    }
    if (prev && items.indexOf(prev) !== -1) {
      selectEl.value = prev;
    }
  }

  function updateOverviewUI(ov) {
    state.overview = ov;
    state.readOnly = Boolean(ov.read_only);
    state.authRequired = Boolean(ov.auth_required);

    byId('app-version').textContent = 'v' + (ov.version || 'unknown');
    var modeBadge = byId('mode-badge');
    modeBadge.textContent = state.readOnly ? 'Read-Only' : 'Writable';
    modeBadge.setAttribute('data-tone', state.readOnly ? 'warn' : 'ok');

    var stats = ov.stats || {};
    byId('stat-records').textContent = String(stats.total_records || 0);
    byId('stat-domains').textContent = String(stats.domain_count || 0);
    byId('stat-sessions').textContent = String(ov.active_sessions || 0);

    var watchEl = byId('watcher-status');
    var watchLabel = byId('watcher-label');
    var active = Boolean(ov.watcher_active);
    watchEl.setAttribute('data-active', active ? 'true' : 'false');
    watchLabel.textContent = active ? 'Watcher active' : 'Watcher idle';

    var domains = [];
    var rawDomains = Array.isArray(stats.domains) ? stats.domains : [];
    for (var i = 0; i < rawDomains.length; i++) {
      if (rawDomains[i] && rawDomains[i].domain) {
        domains.push(rawDomains[i].domain);
      }
    }
    domains.sort();

    var projects = [];
    if (stats.projects && typeof stats.projects === 'object') {
      projects = Object.keys(stats.projects).sort();
    }

    populateSelect(byId('search-domain'), domains, 'All domains');
    populateSelect(byId('search-project'), projects, 'All projects');
    populateSelect(byId('graph-domain'), domains, 'All domains');
    populateSelect(byId('graph-project'), projects, 'All projects');
    populateSelect(byId('cons-domain'), domains, 'All domains');

    var domainList = byId('editor-domain-list');
    if (domainList) {
      clearNode(domainList);
      for (var di = 0; di < domains.length; di++) {
        var dlOpt = document.createElement('option');
        dlOpt.value = domains[di];
        domainList.appendChild(dlOpt);
      }
    }

    var applyBtn = byId('btn-cons-apply');
    var roNote = byId('cons-ro-note');
    applyBtn.disabled = state.readOnly;
    roNote.hidden = !state.readOnly;

    var newBtn = byId('btn-new-lesson');
    if (newBtn) {
      newBtn.disabled = state.readOnly;
      newBtn.title = state.readOnly ? 'Disabled in read-only mode' : '';
    }
    var upgApplyBtn = byId('btn-upgrade-apply');
    if (upgApplyBtn) {
      upgApplyBtn.disabled = state.readOnly;
    }
    var alApplyBtn = byId('btn-autolink-apply');
    if (alApplyBtn) {
      alApplyBtn.disabled = state.readOnly;
    }
    var upgRoNote = byId('upgrade-ro-note');
    if (upgRoNote) {
      upgRoNote.hidden = !state.readOnly;
    }
  }

  function refreshAfterMutation(keepConsolidatePanels) {
    if (state.activeTab === 'graph') {
      loadGraph();
    } else {
      state.graphLoaded = false;
    }
    if (!keepConsolidatePanels) {
      state.consolidateLoaded = false;
      state.upgradeLoaded = false;
      state.driftLoaded = false;
    }
    loadOverview().catch(function () {});
    runSearch();
  }

  function parseCSVList(raw) {
    var parts = String(raw || '').split(',');
    var out = [];
    for (var i = 0; i < parts.length; i++) {
      var trimmed = parts[i].trim();
      if (trimmed) {
        out.push(trimmed);
      }
    }
    return out;
  }

  function loadOverview() {
    return apiFetch('/api/overview', null, bootstrap)
      .then(function (ov) {
        updateOverviewUI(ov);
        showGlobalStatus('', '');
        return ov;
      })
      .catch(function (err) {
        if (err.status !== 401) {
          showGlobalStatus('Could not load server overview: ' + err.message, 'error');
        }
        throw err;
      });
  }

  // ---- Tabs ----

  function switchTab(tabName, focusTab) {
    if (TAB_IDS.indexOf(tabName) === -1) {
      return;
    }
    state.activeTab = tabName;
    for (var i = 0; i < TAB_IDS.length; i++) {
      var id = TAB_IDS[i];
      var isActive = id === tabName;
      var btn = byId('tab-' + id);
      var panel = byId('panel-' + id);
      if (btn) {
        btn.setAttribute('aria-selected', isActive ? 'true' : 'false');
        btn.setAttribute('tabindex', isActive ? '0' : '-1');
        if (isActive && focusTab) {
          btn.focus();
        }
      }
      if (panel) {
        panel.hidden = !isActive;
      }
    }

    if (tabName === 'graph' && !state.graphLoaded) {
      loadGraph();
    } else if (tabName === 'consolidate') {
      if (!state.consolidateLoaded) {
        loadConsolidateDryRun();
      }
      if (!state.upgradeLoaded) {
        loadUpgradeDryRun();
      }
      if (!state.driftLoaded) {
        loadDrift();
      }
    } else if (tabName === 'audit' && !state.auditLoaded) {
      loadAudit();
    } else if (tabName === 'plugins' && !state.pluginsLoaded) {
      loadPlugins();
    }
  }

  function bindTabs() {
    for (var i = 0; i < TAB_IDS.length; i++) {
      (function (tabName, idx) {
        var btn = byId('tab-' + tabName);
        if (!btn) {
          return;
        }
        btn.addEventListener('click', function () {
          switchTab(tabName, false);
        });
        btn.addEventListener('keydown', function (ev) {
          var nextIdx = idx;
          if (ev.key === 'ArrowRight') {
            nextIdx = (idx + 1) % TAB_IDS.length;
          } else if (ev.key === 'ArrowLeft') {
            nextIdx = (idx - 1 + TAB_IDS.length) % TAB_IDS.length;
          } else if (ev.key === 'Home') {
            nextIdx = 0;
          } else if (ev.key === 'End') {
            nextIdx = TAB_IDS.length - 1;
          } else {
            return;
          }
          ev.preventDefault();
          switchTab(TAB_IDS[nextIdx], true);
        });
      })(TAB_IDS[i], i);
    }
  }

  // ---- Search ----

  function buildScoreBreakdownSVG(details) {
    var metrics = [
      { key: 'bm25f', label: 'BM25F', val: Number(details.bm25f || 0), max: 12, cls: 'bar-primary' },
      { key: 'trigram_dice', label: 'Trigram', val: Number(details.trigram_dice || 0), max: 1, cls: 'bar-signal' },
      { key: 'spread_boost', label: 'Spread', val: Number(details.spread_boost || 0), max: 8, cls: 'bar-signal' },
      { key: 'vector_sim', label: 'Vector', val: Number(details.vector_sim || 0), max: 1, cls: 'bar-signal' },
      { key: 'rrf', label: 'RRF', val: Number(details.rrf || 0), max: 0.05, cls: 'bar-neutral' }
    ];

    var rowH = 14;
    var labelW = 54;
    var trackX = 58;
    var trackW = 112;
    var valX = 178;
    var totalH = metrics.length * rowH + 2;

    var svg = svgEl('svg', {
      viewBox: '0 0 232 ' + totalH,
      width: '232',
      height: String(totalH),
      class: 'score-bars',
      role: 'img',
      'aria-label': 'Score breakdown: BM25F ' + formatNum(details.bm25f, 2) +
        ', Trigram ' + formatNum(details.trigram_dice, 2) +
        ', Spread ' + formatNum(details.spread_boost, 2) +
        ', Vector ' + formatNum(details.vector_sim, 2) +
        ', RRF ' + formatNum(details.rrf, 4)
    });

    for (var i = 0; i < metrics.length; i++) {
      var m = metrics[i];
      var y = i * rowH + 1;
      var ratio = m.max > 0 ? Math.min(1, Math.max(0, m.val / m.max)) : 0;
      var fillW = ratio > 0 ? Math.max(2, ratio * trackW) : 0;

      var lbl = svgEl('text', { x: String(labelW), y: String(y + 9), 'text-anchor': 'end', class: 'bar-label' });
      lbl.textContent = m.label;
      svg.appendChild(lbl);

      svg.appendChild(svgEl('rect', {
        x: String(trackX),
        y: String(y + 2),
        width: String(trackW),
        height: '7',
        rx: '1.5',
        class: 'bar-track'
      }));
      if (fillW > 0) {
        svg.appendChild(svgEl('rect', {
          x: String(trackX),
          y: String(y + 2),
          width: formatNum(fillW, 1),
          height: '7',
          rx: '1.5',
          class: m.cls
        }));
      }
      var digits = m.key === 'rrf' ? 4 : 2;
      var valText = svgEl('text', { x: String(valX), y: String(y + 9), class: 'bar-value' });
      valText.textContent = formatNum(m.val, digits);
      svg.appendChild(valText);
    }
    return svg;
  }

  function renderSearchResults(data) {
    var list = byId('search-results');
    var summary = byId('search-summary');
    var rootEl = byId('search-root');
    list.setAttribute('aria-busy', 'false');
    rootEl.textContent = data.store_root || '';

    var results = Array.isArray(data.results) ? data.results : [];
    state.searchResults = results;
    if (data.query) {
      summary.textContent = results.length + ' result(s) for "' + data.query + '"';
    } else {
      summary.textContent = 'Showing ' + results.length + ' most recent record(s)';
    }

    if (results.length === 0) {
      if (data.query) {
        renderStateBox(
          list,
          'No matching records',
          'No experience records matched this query and filter combination. Clear filters, broaden the query, or enable Include superseded.'
        );
      } else {
        renderStateBox(
          list,
          'Experience library is empty',
          'No records are stored in this workspace yet. Add records via the harness2 exp add CLI or MCP harness2_exp_add tool.'
        );
      }
      return;
    }

    clearNode(list);
    for (var i = 0; i < results.length; i++) {
      (function (item) {
        var rec = item.record || {};
        var details = item.details || {};
        var row = el('button', 'result-row');
        row.type = 'button';
        row.addEventListener('click', function () {
          openRecordDrawer(rec.domain || '', rec.id || '', row);
        });

        var mainCol = el('div', 'result-main');
        var titleRow = el('div', 'result-title-row');
        titleRow.appendChild(el('span', 'result-cue', rec.cue || '(untitled record)'));
        titleRow.appendChild(el('span', 'result-score mono-num', formatNum(item.score, 2)));
        mainCol.appendChild(titleRow);

        var metaRow = el('div', 'result-meta');
        metaRow.appendChild(makeBadge(rec.domain || 'unknown', 'neutral'));
        if (rec.project) {
          metaRow.appendChild(makeBadge(rec.project, 'neutral'));
        }
        var conf = (rec.confidence || 'medium').toLowerCase();
        metaRow.appendChild(makeBadge(conf, conf === 'high' ? 'ok' : (conf === 'low' ? 'warn' : 'neutral')));
        if (rec.status && rec.status !== 'active') {
          metaRow.appendChild(makeBadge(rec.status, 'warn'));
        }
        if (details.via_link) {
          metaRow.appendChild(makeBadge('via ' + details.via_link, 'accent'));
        }
        var counts = el('span', 'mono-text muted-text',
          'hits ' + (rec.hits || 0) + ' / +' + (rec.helpful_count || 0) + ' / stale ' + (rec.stale_count || 0));
        metaRow.appendChild(counts);
        mainCol.appendChild(metaRow);

        if (rec.lesson) {
          mainCol.appendChild(el('p', 'result-lesson', rec.lesson));
        }

        if (details.confidence_mult || details.feedback_mult || details.recency_freq) {
          var multLine = el('div', 'result-mults mono-text muted-text',
            'conf ' + formatNum(details.confidence_mult || 1, 2) + 'x' +
            ' | fb ' + formatNum(details.feedback_mult || 1, 2) + 'x' +
            ' | rec ' + formatNum(details.recency_freq || 0, 2));
          mainCol.appendChild(multLine);
        }

        var barCol = el('div', 'result-bars');
        barCol.appendChild(buildScoreBreakdownSVG(details));

        row.appendChild(mainCol);
        row.appendChild(barCol);
        list.appendChild(row);
      })(results[i]);
    }
  }

  function runSearch() {
    var list = byId('search-results');
    var summary = byId('search-summary');
    var params = new URLSearchParams();
    var q = byId('search-query').value.trim();
    var dom = byId('search-domain').value;
    var proj = byId('search-project').value;
    var tag = byId('search-tag').value.trim();
    var spread = byId('search-spread').value;
    var budget = byId('search-budget').value.trim();
    var incSup = byId('search-superseded').checked;

    if (q) {
      params.set('q', q);
    }
    if (dom) {
      params.set('domain', dom);
    }
    if (proj) {
      params.set('project', proj);
    }
    if (tag) {
      params.set('tag', tag);
    }
    if (spread && spread !== '0') {
      params.set('spread_hops', spread);
    }
    if (budget && Number(budget) > 0) {
      params.set('budget_chars', budget);
    }
    if (incSup) {
      params.set('include_superseded', 'true');
    }
    params.set('limit', '30');

    list.setAttribute('aria-busy', 'true');
    summary.textContent = 'Searching experience library...';

    return apiFetch('/api/search?' + params.toString(), null, runSearch)
      .then(renderSearchResults)
      .catch(function (err) {
        list.setAttribute('aria-busy', 'false');
        if (err.status !== 401) {
          summary.textContent = 'Search failed';
          renderStateBox(list, 'Search error', err.message + '. Check filter values and try again.', 'error');
        }
      });
  }

  function scheduleSearch() {
    if (state.searchDebounce) {
      window.clearTimeout(state.searchDebounce);
    }
    state.searchDebounce = window.setTimeout(runSearch, 180);
  }

  function bindSearch() {
    byId('search-form').addEventListener('submit', function (ev) {
      ev.preventDefault();
      runSearch();
    });
    byId('search-query').addEventListener('input', scheduleSearch);
    byId('search-domain').addEventListener('change', runSearch);
    byId('search-project').addEventListener('change', runSearch);
    byId('search-tag').addEventListener('input', scheduleSearch);
    byId('search-spread').addEventListener('change', runSearch);
    byId('search-budget').addEventListener('change', runSearch);
    byId('search-superseded').addEventListener('change', runSearch);
    byId('btn-search-clear').addEventListener('click', function () {
      byId('search-query').value = '';
      byId('search-domain').value = '';
      byId('search-project').value = '';
      byId('search-tag').value = '';
      byId('search-spread').value = '0';
      byId('search-budget').value = '';
      byId('search-superseded').checked = false;
      runSearch();
    });
  }

  // ---- Memory Graph ----

  function applyGraphTransform() {
    var vp = byId('graph-viewport');
    var t = state.graphTransform;
    if (vp) {
      vp.setAttribute('transform', 'translate(' + formatNum(t.x, 1) + ' ' + formatNum(t.y, 1) + ') scale(' + formatNum(t.k, 3) + ')');
    }
  }

  function layoutGraph(nodes, edges, width, height) {
    var domainGroups = {};
    var domains = [];
    for (var i = 0; i < nodes.length; i++) {
      var d = nodes[i].domain || 'unknown';
      if (!domainGroups[d]) {
        domainGroups[d] = [];
        domains.push(d);
      }
      domainGroups[d].push(nodes[i]);
    }
    domains.sort();

    var cx = width / 2;
    var cy = height / 2;
    var clusterR = domains.length === 1 ? 0 : Math.min(width, height) * 0.30;
    var pos = {};
    var domainColor = {};
    var domainCenters = [];

    for (var di = 0; di < domains.length; di++) {
      var dName = domains[di];
      domainColor[dName] = DOMAIN_PALETTE[di % DOMAIN_PALETTE.length];
      var angle = (Math.PI * 2 * di) / Math.max(1, domains.length) - Math.PI / 2;
      var gcx = cx + Math.cos(angle) * clusterR;
      var gcy = cy + Math.sin(angle) * clusterR;
      domainCenters.push({ domain: dName, x: gcx, y: gcy, color: domainColor[dName] });

      var members = domainGroups[dName];
      var localR = members.length <= 1 ? 0 : Math.min(130, 32 + Math.sqrt(members.length) * 26);
      for (var mi = 0; mi < members.length; mi++) {
        var ma = (Math.PI * 2 * mi) / Math.max(1, members.length);
        var ring = members.length > 10 ? (0.65 + (mi % 2) * 0.35) : 1.0;
        pos[members[mi].id] = {
          x: gcx + Math.cos(ma) * localR * ring,
          y: gcy + Math.sin(ma) * localR * ring,
          vx: 0,
          vy: 0,
          homeX: gcx,
          homeY: gcy
        };
      }
    }

    // Deterministic bounded force-relaxation (no rAF loop).
    var steps = nodes.length > 160 ? 32 : 65;
    var kRepel = 1400;
    var kSpring = 0.035;
    var kHome = 0.04;
    var restLen = 68;

    for (var s = 0; s < steps; s++) {
      for (var a = 0; a < nodes.length; a++) {
        var pa = pos[nodes[a].id];
        for (var b = a + 1; b < nodes.length; b++) {
          var pb = pos[nodes[b].id];
          var dx = pa.x - pb.x;
          var dy = pa.y - pb.y;
          var distSq = dx * dx + dy * dy;
          if (distSq < 1) {
            dx = (a % 2 === 0 ? 1 : -1) * 0.5;
            dy = (b % 2 === 0 ? 1 : -1) * 0.5;
            distSq = dx * dx + dy * dy;
          }
          if (distSq > 260 * 260) {
            continue;
          }
          var dist = Math.sqrt(distSq);
          var force = kRepel / distSq;
          var fx = (dx / dist) * force;
          var fy = (dy / dist) * force;
          pa.vx += fx;
          pa.vy += fy;
          pb.vx -= fx;
          pb.vy -= fy;
        }
      }
      for (var ei = 0; ei < edges.length; ei++) {
        var p1 = pos[edges[ei].source];
        var p2 = pos[edges[ei].target];
        if (!p1 || !p2) {
          continue;
        }
        var edx = p2.x - p1.x;
        var edy = p2.y - p1.y;
        var edist = Math.sqrt(edx * edx + edy * edy) || 1;
        var pull = (edist - restLen) * kSpring;
        var efx = (edx / edist) * pull;
        var efy = (edy / edist) * pull;
        p1.vx += efx;
        p1.vy += efy;
        p2.vx -= efx;
        p2.vy -= efy;
      }
      for (var ni = 0; ni < nodes.length; ni++) {
        var p = pos[nodes[ni].id];
        p.vx += (p.homeX - p.x) * kHome;
        p.vy += (p.homeY - p.y) * kHome;
        p.vx *= 0.65;
        p.vy *= 0.65;
        p.x = Math.max(44, Math.min(width - 44, p.x + Math.max(-18, Math.min(18, p.vx))));
        p.y = Math.max(44, Math.min(height - 44, p.y + Math.max(-18, Math.min(18, p.vy))));
      }
    }

    return { pos: pos, domainColor: domainColor, domainCenters: domainCenters };
  }

  function applyGraphHighlight() {
    var needle = byId('graph-filter').value.trim().toLowerCase();
    for (var i = 0; i < state.graphNodeEls.length; i++) {
      var entry = state.graphNodeEls[i];
      var matched = !needle ||
        entry.node.id.toLowerCase().indexOf(needle) !== -1 ||
        (entry.node.cue || '').toLowerCase().indexOf(needle) !== -1 ||
        (entry.node.domain || '').toLowerCase().indexOf(needle) !== -1;
      entry.el.setAttribute('data-dim', matched ? 'false' : 'true');
    }
    for (var j = 0; j < state.graphEdgeEls.length; j++) {
      var ee = state.graphEdgeEls[j];
      var edgeMatch = !needle ||
        ee.edge.source.toLowerCase().indexOf(needle) !== -1 ||
        ee.edge.target.toLowerCase().indexOf(needle) !== -1;
      ee.el.setAttribute('data-dim', edgeMatch ? 'false' : 'true');
    }
  }

  function renderGraph(data) {
    var stage = byId('graph-stage');
    var svg = byId('graph-svg');
    var vp = byId('graph-viewport');
    var empty = byId('graph-empty');
    var summary = byId('graph-summary');

    stage.setAttribute('aria-busy', 'false');
    clearNode(vp);
    state.graphNodeEls = [];
    state.graphEdgeEls = [];

    var nodes = Array.isArray(data.nodes) ? data.nodes : [];
    var edges = Array.isArray(data.edges) ? data.edges : [];
    var total = data.total_records || nodes.length;
    summary.textContent = nodes.length + ' node(s), ' + edges.length + ' edge(s)' +
      (total > nodes.length ? ' (showing ' + nodes.length + ' of ' + total + ')' : '');

    if (nodes.length === 0) {
      svg.setAttribute('hidden', '');
      empty.hidden = false;
      renderStateBox(
        empty,
        'No graph nodes to display',
        'Adjust domain, project, or Include superseded filters, or add experience records to populate the memory graph.'
      );
      return;
    }

    svg.removeAttribute('hidden');
    empty.hidden = true;

    var layout = layoutGraph(nodes, edges, 960, 560);

    // Subtle domain cluster captions.
    for (var ci = 0; ci < layout.domainCenters.length; ci++) {
      var dc = layout.domainCenters[ci];
      var lbl = svgEl('text', {
        x: formatNum(dc.x, 1),
        y: formatNum(Math.max(22, dc.y - 10), 1),
        'text-anchor': 'middle',
        class: 'graph-domain-label'
      });
      lbl.textContent = dc.domain;
      vp.appendChild(lbl);
    }

    // Edges first so nodes paint on top.
    for (var ei = 0; ei < edges.length; ei++) {
      var edge = edges[ei];
      var p1 = layout.pos[edge.source];
      var p2 = layout.pos[edge.target];
      if (!p1 || !p2) {
        continue;
      }
      var isSup = edge.kind === 'supersedes';
      var dx = p2.x - p1.x;
      var dy = p2.y - p1.y;
      var dist = Math.sqrt(dx * dx + dy * dy) || 1;
      var pad = 12;
      var line = svgEl('line', {
        x1: formatNum(p1.x + (dx / dist) * 8, 1),
        y1: formatNum(p1.y + (dy / dist) * 8, 1),
        x2: formatNum(p2.x - (dx / dist) * pad, 1),
        y2: formatNum(p2.y - (dy / dist) * pad, 1),
        class: isSup ? 'graph-edge-supersedes' : 'graph-edge-link',
        'marker-end': isSup ? 'url(#arrow-supersedes)' : 'url(#arrow-link)',
        'data-dim': 'false'
      });
      vp.appendChild(line);
      state.graphEdgeEls.push({ edge: edge, el: line });
    }

    // Nodes as interactive SVG groups with keyboard access.
    for (var ni = 0; ni < nodes.length; ni++) {
      (function (node) {
        var p = layout.pos[node.id];
        var radius = Math.min(13, 6 + Math.sqrt((node.link_count || 0) + (node.hits || 0) * 0.25) * 1.4);
        var isSup = node.status === 'superseded';

        var g = svgEl('g', {
          class: 'graph-node',
          role: 'button',
          tabindex: '0',
          transform: 'translate(' + formatNum(p.x, 1) + ' ' + formatNum(p.y, 1) + ')',
          'aria-label': node.domain + ' / ' + node.record_id + ': ' + (node.cue || ''),
          'data-superseded': isSup ? 'true' : 'false',
          'data-dim': 'false'
        });

        var circle = svgEl('circle', {
          r: formatNum(radius, 1),
          fill: isSup ? 'var(--surface)' : (layout.domainColor[node.domain] || 'var(--accent)'),
          stroke: isSup ? 'var(--warn-fg)' : 'var(--surface)',
          'stroke-width': isSup ? '2' : '1.5',
          'stroke-dasharray': isSup ? '3 2' : 'none'
        });
        g.appendChild(circle);

        var shortCue = (node.cue || node.record_id || '').slice(0, 22);
        if ((node.cue || '').length > 22) {
          shortCue += '...';
        }
        var label = svgEl('text', {
          x: '0',
          y: formatNum(radius + 11, 1),
          'text-anchor': 'middle',
          class: 'graph-node-label'
        });
        label.textContent = shortCue;
        g.appendChild(label);

        function showFocusInfo() {
          byId('graph-hover-info').textContent = node.id + ' (' + node.status + '): ' + (node.cue || '');
        }
        g.addEventListener('mouseenter', showFocusInfo);
        g.addEventListener('focus', showFocusInfo);
        g.addEventListener('click', function (ev) {
          if (state.graphDragMoved) {
            return;
          }
          ev.stopPropagation();
          openRecordDrawer(node.domain, node.record_id, g);
        });
        g.addEventListener('keydown', function (ev) {
          if (ev.key === 'Enter' || ev.key === ' ') {
            ev.preventDefault();
            openRecordDrawer(node.domain, node.record_id, g);
          }
        });

        vp.appendChild(g);
        state.graphNodeEls.push({ node: node, el: g });
      })(nodes[ni]);
    }

    state.graphTransform = { x: 0, y: 0, k: 1 };
    applyGraphTransform();
    applyGraphHighlight();
  }

  function loadGraph() {
    var stage = byId('graph-stage');
    var summary = byId('graph-summary');
    var params = new URLSearchParams();
    var dom = byId('graph-domain').value;
    var proj = byId('graph-project').value;
    var incSup = byId('graph-superseded').checked;
    if (dom) {
      params.set('domain', dom);
    }
    if (proj) {
      params.set('project', proj);
    }
    if (incSup) {
      params.set('include_superseded', 'true');
    }
    params.set('max_nodes', '250');

    stage.setAttribute('aria-busy', 'true');
    summary.textContent = 'Loading graph...';

    return apiFetch('/api/graph?' + params.toString(), null, loadGraph)
      .then(function (data) {
        state.graphLoaded = true;
        state.graphData = data;
        renderGraph(data);
      })
      .catch(function (err) {
        stage.setAttribute('aria-busy', 'false');
        if (err.status !== 401) {
          var empty = byId('graph-empty');
          byId('graph-svg').setAttribute('hidden', '');
          empty.hidden = false;
          summary.textContent = 'Graph error';
          renderStateBox(empty, 'Could not load memory graph', err.message, 'error');
        }
      });
  }

  function bindGraph() {
    byId('graph-domain').addEventListener('change', loadGraph);
    byId('graph-project').addEventListener('change', loadGraph);
    byId('graph-superseded').addEventListener('change', loadGraph);
    byId('graph-filter').addEventListener('input', applyGraphHighlight);
    byId('btn-graph-refresh').addEventListener('click', loadGraph);
    byId('btn-graph-zoom-in').addEventListener('click', function () {
      state.graphTransform.k = Math.min(4, state.graphTransform.k * 1.25);
      applyGraphTransform();
    });
    byId('btn-graph-zoom-out').addEventListener('click', function () {
      state.graphTransform.k = Math.max(0.35, state.graphTransform.k / 1.25);
      applyGraphTransform();
    });
    byId('btn-graph-reset').addEventListener('click', function () {
      state.graphTransform = { x: 0, y: 0, k: 1 };
      applyGraphTransform();
    });

    var svg = byId('graph-svg');
    svg.addEventListener('pointerdown', function (ev) {
      if (ev.target && ev.target.closest && ev.target.closest('.graph-node')) {
        return;
      }
      state.graphDragging = true;
      state.graphDragMoved = false;
      state.graphDragStart = {
        x: ev.clientX,
        y: ev.clientY,
        tx: state.graphTransform.x,
        ty: state.graphTransform.y
      };
      if (svg.setPointerCapture) {
        try {
          svg.setPointerCapture(ev.pointerId);
        } catch (_err) {
          // Ignore pointer capture errors.
        }
      }
    });
    svg.addEventListener('pointermove', function (ev) {
      if (!state.graphDragging) {
        return;
      }
      var dx = ev.clientX - state.graphDragStart.x;
      var dy = ev.clientY - state.graphDragStart.y;
      if (Math.abs(dx) > 3 || Math.abs(dy) > 3) {
        state.graphDragMoved = true;
      }
      var rect = svg.getBoundingClientRect();
      var scaleX = rect.width > 0 ? 960 / rect.width : 1;
      var scaleY = rect.height > 0 ? 560 / rect.height : 1;
      state.graphTransform.x = state.graphDragStart.tx + dx * scaleX;
      state.graphTransform.y = state.graphDragStart.ty + dy * scaleY;
      applyGraphTransform();
    });
    svg.addEventListener('pointerup', function () {
      state.graphDragging = false;
    });
    svg.addEventListener('pointercancel', function () {
      state.graphDragging = false;
    });
    svg.addEventListener('wheel', function (ev) {
      ev.preventDefault();
      var factor = ev.deltaY < 0 ? 1.12 : 0.89;
      state.graphTransform.k = Math.max(0.35, Math.min(4, state.graphTransform.k * factor));
      applyGraphTransform();
    }, { passive: false });
  }

  // ---- Consolidate ----

  function makeRefButton(ref, triggerPrefix) {
    var parts = String(ref || '').split('/');
    var dom = parts.length > 1 ? parts.slice(0, parts.length - 1).join('/') : '';
    var id = parts.length > 1 ? parts[parts.length - 1] : ref;
    var btn = el('button', 'link-btn mono-text', triggerPrefix ? triggerPrefix + ref : ref);
    btn.type = 'button';
    btn.addEventListener('click', function () {
      openRecordDrawer(dom, id, btn);
    });
    return btn;
  }

  function makeStatItem(label, value, tone) {
    var item = el('div', 'summary-item');
    if (tone) {
      item.setAttribute('data-tone', tone);
    }
    item.appendChild(el('span', 'summary-label', label));
    item.appendChild(el('strong', 'summary-val mono-num', String(value)));
    return item;
  }

  function renderConsolidateReport(rep) {
    var container = byId('cons-content');
    container.setAttribute('aria-busy', 'false');
    clearNode(container);

    var dups = Array.isArray(rep.duplicate_clusters) ? rep.duplicate_clusters : [];
    var frags = Array.isArray(rep.fragmented_projects) ? rep.fragmented_projects : [];
    var over = Array.isArray(rep.oversized_records) ? rep.oversized_records : [];
    var stale = Array.isArray(rep.stale_candidates) ? rep.stale_candidates : [];

    var strip = el('div', 'summary-strip');
    strip.appendChild(makeStatItem('Scanned', rep.scanned_records || 0));
    strip.appendChild(makeStatItem('Duplicate clusters', dups.length, dups.length > 0 ? 'warn' : 'ok'));
    strip.appendChild(makeStatItem('Fragmented projects', frags.length, frags.length > 0 ? 'warn' : 'ok'));
    strip.appendChild(makeStatItem('Oversized lessons', over.length, over.length > 0 ? 'warn' : 'ok'));
    strip.appendChild(makeStatItem('Stale candidates', stale.length, stale.length > 0 ? 'warn' : 'ok'));
    if (!rep.dry_run) {
      strip.appendChild(makeStatItem('Merged', rep.merged_count || 0, 'accent'));
      strip.appendChild(makeStatItem('Superseded', rep.superseded_count || 0, 'accent'));
      strip.appendChild(makeStatItem('Archived', rep.archived_count || 0, 'accent'));
    }
    container.appendChild(strip);

    if (dups.length === 0 && frags.length === 0 && over.length === 0 && stale.length === 0) {
      var clean = el('div', 'state-box');
      clean.setAttribute('data-kind', 'ok');
      clean.appendChild(el('strong', 'state-title', rep.dry_run ? 'Store hygiene looks clean' : 'Consolidation applied'));
      clean.appendChild(el('p', 'state-detail',
        rep.dry_run
          ? 'No duplicate clusters, fragmented projects, oversized lessons, or stale candidates matched the current filters.'
          : 'Completed consolidation scan across ' + (rep.scanned_records || 0) + ' record(s).'));
      container.appendChild(clean);
      return;
    }

    if (dups.length > 0) {
      var dupSec = el('section', 'sub-section');
      dupSec.appendChild(el('h3', '', 'Duplicate Clusters (' + dups.length + ')'));
      var dupList = el('div', 'flat-list');
      for (var i = 0; i < dups.length; i++) {
        var c = dups[i];
        var row = el('div', 'flat-row');
        var top = el('div', 'row-head');
        top.appendChild(el('span', 'muted-text', 'Keeper:'));
        top.appendChild(makeRefButton(c.keeper_ref));
        top.appendChild(makeBadge('sim ' + formatNum(c.similarity, 2), 'neutral'));
        top.appendChild(makeBadge(c.same_domain ? 'same domain' : 'cross domain', c.same_domain ? 'warn' : 'neutral'));
        if (c.auto_merged) {
          top.appendChild(makeBadge('auto-merged', 'ok'));
        }
        row.appendChild(top);
        var members = Array.isArray(c.member_refs) ? c.member_refs : [];
        if (members.length > 0) {
          var mRow = el('div', 'ref-group');
          mRow.appendChild(el('span', 'muted-text', 'Members: '));
          for (var m = 0; m < members.length; m++) {
            mRow.appendChild(makeRefButton(members[m]));
          }
          row.appendChild(mRow);
        }
        dupList.appendChild(row);
      }
      dupSec.appendChild(dupList);
      container.appendChild(dupSec);
    }

    if (frags.length > 0) {
      var fragSec = el('section', 'sub-section');
      fragSec.appendChild(el('h3', '', 'Fragmented Projects (' + frags.length + ')'));
      var fTable = el('table', 'data-table');
      var fHead = el('thead', '');
      var fhr = el('tr', '');
      ['Project', 'Domains', 'Records', 'Avg / domain', 'Domain list'].forEach(function (h) {
        fhr.appendChild(el('th', '', h));
      });
      fHead.appendChild(fhr);
      fTable.appendChild(fHead);
      var fBody = el('tbody', '');
      for (var fi = 0; fi < frags.length; fi++) {
        var fp = frags[fi];
        var tr = el('tr', '');
        tr.appendChild(el('td', 'mono-text', fp.project || ''));
        tr.appendChild(el('td', 'mono-num', String(fp.domain_count || 0)));
        tr.appendChild(el('td', 'mono-num', String(fp.record_count || 0)));
        tr.appendChild(el('td', 'mono-num', formatNum(fp.avg_per_domain || 0, 2)));
        tr.appendChild(el('td', 'mono-text', (fp.domains || []).join(', ')));
        fBody.appendChild(tr);
      }
      fTable.appendChild(fBody);
      var fWrap = el('div', 'table-scroll');
      fWrap.appendChild(fTable);
      fragSec.appendChild(fWrap);
      container.appendChild(fragSec);
    }

    if (over.length > 0) {
      var overSec = el('section', 'sub-section');
      overSec.appendChild(el('h3', '', 'Oversized Lessons (' + over.length + ')'));
      var oList = el('div', 'flat-list');
      for (var oi = 0; oi < over.length; oi++) {
        var ov = over[oi];
        var oRow = el('div', 'flat-row');
        var oHead = el('div', 'row-head');
        oHead.appendChild(makeRefButton(ov.ref));
        oHead.appendChild(makeBadge((ov.lesson_runes || 0) + ' runes', 'warn'));
        oRow.appendChild(oHead);
        oRow.appendChild(el('p', 'result-lesson', ov.cue || ''));
        oList.appendChild(oRow);
      }
      overSec.appendChild(oList);
      container.appendChild(overSec);
    }

    if (stale.length > 0) {
      var staleSec = el('section', 'sub-section');
      staleSec.appendChild(el('h3', '', 'Stale Candidates (' + stale.length + ')'));
      var sList = el('div', 'flat-list');
      for (var si = 0; si < stale.length; si++) {
        var sc = stale[si];
        var sRow = el('div', 'flat-row');
        var sHead = el('div', 'row-head');
        sHead.appendChild(makeRefButton(sc.ref));
        sHead.appendChild(makeBadge('stale ' + (sc.stale_count || 0), 'warn'));
        sHead.appendChild(makeBadge('helpful ' + (sc.helpful_count || 0), 'neutral'));
        sHead.appendChild(makeBadge(sc.confidence || 'low', 'neutral'));
        if (sc.archived) {
          sHead.appendChild(makeBadge('archived', 'ok'));
        }
        sRow.appendChild(sHead);
        sList.appendChild(sRow);
      }
      staleSec.appendChild(sList);
      container.appendChild(staleSec);
    }
  }

  function loadConsolidateDryRun() {
    var container = byId('cons-content');
    var params = new URLSearchParams();
    var dom = byId('cons-domain').value;
    var proj = byId('cons-project').value.trim();
    if (dom) {
      params.set('domain', dom);
    }
    if (proj) {
      params.set('project', proj);
    }
    container.setAttribute('aria-busy', 'true');
    renderStateBox(container, 'Scanning experience store...', 'Evaluating duplicates, fragmented projects, lesson size, and stale feedback.');

    return apiFetch('/api/consolidate?' + params.toString(), null, loadConsolidateDryRun)
      .then(function (rep) {
        state.consolidateLoaded = true;
        state.consolidateReport = rep;
        renderConsolidateReport(rep);
      })
      .catch(function (err) {
        container.setAttribute('aria-busy', 'false');
        if (err.status !== 401) {
          renderStateBox(container, 'Consolidation scan failed', err.message, 'error');
        }
      });
  }

  function applyConsolidation() {
    var container = byId('cons-content');
    byId('cons-confirm').hidden = true;
    var body = {};
    var dom = byId('cons-domain').value;
    var proj = byId('cons-project').value.trim();
    if (dom) {
      body.domain = dom;
    }
    if (proj) {
      body.project = proj;
    }
    container.setAttribute('aria-busy', 'true');
    renderStateBox(container, 'Applying consolidation...', 'Merging high-similarity duplicates and archiving clearly stale records.');

    return apiFetch('/api/consolidate/apply', { method: 'POST', body: body }, applyConsolidation)
      .then(function (rep) {
        state.consolidateLoaded = true;
        state.consolidateReport = rep;
        renderConsolidateReport(rep);
        showGlobalStatus(
          'Consolidation applied: merged ' + (rep.merged_count || 0) +
          ', superseded ' + (rep.superseded_count || 0) +
          ', archived ' + (rep.archived_count || 0) + '.',
          'ok'
        );
        state.graphLoaded = false;
        loadOverview().catch(function () {});
        runSearch();
      })
      .catch(function (err) {
        container.setAttribute('aria-busy', 'false');
        if (err.status !== 401) {
          renderStateBox(container, 'Consolidation apply failed', err.message, 'error');
        }
      });
  }

  function bindConsolidate() {
    byId('btn-cons-dryrun').addEventListener('click', loadConsolidateDryRun);
    byId('btn-cons-apply').addEventListener('click', function () {
      if (state.readOnly) {
        return;
      }
      byId('cons-confirm').hidden = false;
      byId('btn-cons-confirm').focus();
    });
    byId('btn-cons-cancel').addEventListener('click', function () {
      byId('cons-confirm').hidden = true;
    });
    byId('btn-cons-confirm').addEventListener('click', applyConsolidation);
  }

  // ---- Upgrade, Auto-Link & Code Drift ----

  function buildEdgeSampleSection(title, edges) {
    var sec = el('section', 'sub-section');
    var list = Array.isArray(edges) ? edges : [];
    var limit = 50;
    var heading = title + ' (' + list.length + (list.length > limit ? ', showing first ' + limit : '') + ')';
    sec.appendChild(el('h4', '', heading));

    if (list.length === 0) {
      sec.appendChild(el('p', 'muted-text', 'No new link edges proposed for the current threshold and filters.'));
      return sec;
    }

    var wrap = el('div', 'table-scroll');
    var table = el('table', 'data-table');
    var thead = el('thead', '');
    var hr = el('tr', '');
    ['From', 'To', 'Score', 'Reason'].forEach(function (h) {
      hr.appendChild(el('th', '', h));
    });
    thead.appendChild(hr);
    table.appendChild(thead);

    var tbody = el('tbody', '');
    var count = Math.min(limit, list.length);
    for (var i = 0; i < count; i++) {
      var e = list[i];
      var tr = el('tr', '');
      var fromTd = el('td', '');
      fromTd.appendChild(makeRefButton(e.from));
      var toTd = el('td', '');
      toTd.appendChild(makeRefButton(e.to));
      tr.appendChild(fromTd);
      tr.appendChild(toTd);
      tr.appendChild(el('td', 'mono-num', formatNum(e.score, 2)));
      tr.appendChild(el('td', 'mono-text muted-text', e.reason || ''));
      tbody.appendChild(tr);
    }
    table.appendChild(tbody);
    wrap.appendChild(table);
    sec.appendChild(wrap);
    return sec;
  }

  function renderUpgradeReport(rep) {
    var container = byId('upgrade-content');
    container.setAttribute('aria-busy', 'false');
    clearNode(container);

    var strip = el('div', 'summary-strip');
    strip.appendChild(makeStatItem('Mode', rep.dry_run ? 'Dry-run' : 'Applied', rep.dry_run ? 'neutral' : 'accent'));
    strip.appendChild(makeStatItem('Scanned', rep.scanned_records || 0));
    strip.appendChild(makeStatItem('valid_from backfilled', rep.valid_from_backfilled || 0, (rep.valid_from_backfilled || 0) > 0 ? 'warn' : 'ok'));
    strip.appendChild(makeStatItem('Anchors backfilled', rep.anchors_backfilled || 0, (rep.anchors_backfilled || 0) > 0 ? 'warn' : 'ok'));
    strip.appendChild(makeStatItem('Links added', rep.links_added || 0, (rep.links_added || 0) > 0 ? 'accent' : 'ok'));
    strip.appendChild(makeStatItem('BOMs stripped', rep.boms_stripped || 0, (rep.boms_stripped || 0) > 0 ? 'warn' : 'ok'));
    strip.appendChild(makeStatItem('Domains rewritten', rep.domains_rewritten || 0));
    container.appendChild(strip);

    if (rep.consolidate) {
      var cr = rep.consolidate;
      var cNote = el('p', 'muted-text',
        'Included consolidate (' + (cr.dry_run ? 'dry-run' : 'applied') + '): scanned ' +
        (cr.scanned_records || 0) + ', merged ' + (cr.merged_count || 0) +
        ', superseded ' + (cr.superseded_count || 0) +
        ', archived ' + (cr.archived_count || 0) + '.');
      container.appendChild(cNote);
    }

    var edges = rep.auto_link && Array.isArray(rep.auto_link.proposed_edges) ? rep.auto_link.proposed_edges : [];
    container.appendChild(buildEdgeSampleSection('Proposed upgrade edges', edges));
  }

  function renderAutoLinkReport(rep) {
    var container = byId('upgrade-content');
    container.setAttribute('aria-busy', 'false');
    clearNode(container);

    var strip = el('div', 'summary-strip');
    strip.appendChild(makeStatItem('Mode', rep.dry_run ? 'Dry-run' : 'Applied', rep.dry_run ? 'neutral' : 'accent'));
    strip.appendChild(makeStatItem('Scanned', rep.scanned_records || 0));
    strip.appendChild(makeStatItem('Records updated', rep.records_updated || 0, (rep.records_updated || 0) > 0 ? 'accent' : 'ok'));
    strip.appendChild(makeStatItem('Edges added', rep.edges_added || 0, (rep.edges_added || 0) > 0 ? 'accent' : 'ok'));
    container.appendChild(strip);

    container.appendChild(buildEdgeSampleSection('Proposed auto-link edges', rep.proposed_edges));
  }

  function readUpgradeFilters() {
    var minSimRaw = byId('upgrade-min-sim').value.trim();
    var maxLinksRaw = byId('autolink-max-links').value.trim();
    var out = {
      domain: byId('cons-domain').value,
      project: byId('cons-project').value.trim(),
      include_consolidate: byId('upgrade-include-cons').checked,
      same_domain_only: byId('autolink-same-domain').checked
    };
    if (minSimRaw !== '') {
      out.min_similarity = Number(minSimRaw);
    }
    if (maxLinksRaw !== '') {
      out.max_links_per_record = Number(maxLinksRaw);
    }
    return out;
  }

  function loadUpgradeDryRun() {
    var container = byId('upgrade-content');
    var f = readUpgradeFilters();
    var params = new URLSearchParams();
    if (f.domain) {
      params.set('domain', f.domain);
    }
    if (f.project) {
      params.set('project', f.project);
    }
    if (f.include_consolidate) {
      params.set('include_consolidate', 'true');
    }
    if (f.min_similarity !== undefined) {
      params.set('min_similarity', String(f.min_similarity));
    }
    container.setAttribute('aria-busy', 'true');
    renderStateBox(container, 'Previewing store upgrade...', 'Checking BOMs, valid_from timestamps, code anchors, and proposed links.');

    return apiFetch('/api/upgrade?' + params.toString(), null, loadUpgradeDryRun)
      .then(function (rep) {
        state.upgradeLoaded = true;
        renderUpgradeReport(rep);
      })
      .catch(function (err) {
        container.setAttribute('aria-busy', 'false');
        if (err.status !== 401) {
          renderStateBox(container, 'Upgrade preview failed', err.message, 'error');
        }
      });
  }

  function applyUpgrade() {
    var container = byId('upgrade-content');
    byId('upgrade-confirm').hidden = true;
    var f = readUpgradeFilters();
    var body = { include_consolidate: f.include_consolidate };
    if (f.domain) {
      body.domain = f.domain;
    }
    if (f.project) {
      body.project = f.project;
    }
    if (f.min_similarity !== undefined) {
      body.min_similarity = f.min_similarity;
    }
    container.setAttribute('aria-busy', 'true');
    renderStateBox(container, 'Applying store upgrade...', 'Modernizing legacy metadata, backfilling anchors, and rewriting index files.');

    return apiFetch('/api/upgrade/apply', { method: 'POST', body: body }, applyUpgrade)
      .then(function (rep) {
        state.upgradeLoaded = true;
        renderUpgradeReport(rep);
        showGlobalStatus(
          'Upgrade applied: valid_from ' + (rep.valid_from_backfilled || 0) +
          ', anchors ' + (rep.anchors_backfilled || 0) +
          ', links ' + (rep.links_added || 0) +
          ', BOMs ' + (rep.boms_stripped || 0) + '.',
          'ok'
        );
        refreshAfterMutation(true);
      })
      .catch(function (err) {
        container.setAttribute('aria-busy', 'false');
        if (err.status !== 401) {
          renderStateBox(container, 'Upgrade apply failed', err.message, 'error');
        }
      });
  }

  function loadAutoLinkDryRun() {
    var container = byId('upgrade-content');
    var f = readUpgradeFilters();
    var params = new URLSearchParams();
    if (f.domain) {
      params.set('domain', f.domain);
    }
    if (f.project) {
      params.set('project', f.project);
    }
    if (f.same_domain_only) {
      params.set('same_domain_only', 'true');
    }
    if (f.min_similarity !== undefined) {
      params.set('min_similarity', String(f.min_similarity));
    }
    if (f.max_links_per_record !== undefined) {
      params.set('max_links_per_record', String(f.max_links_per_record));
    }
    container.setAttribute('aria-busy', 'true');
    renderStateBox(container, 'Previewing auto-link...', 'Scoring active record pairs across tokens, tags, and code anchors.');

    return apiFetch('/api/autolink?' + params.toString(), null, loadAutoLinkDryRun)
      .then(function (rep) {
        state.upgradeLoaded = true;
        renderAutoLinkReport(rep);
      })
      .catch(function (err) {
        container.setAttribute('aria-busy', 'false');
        if (err.status !== 401) {
          renderStateBox(container, 'Auto-link preview failed', err.message, 'error');
        }
      });
  }

  function applyAutoLink() {
    var container = byId('upgrade-content');
    byId('autolink-confirm').hidden = true;
    var f = readUpgradeFilters();
    var body = { same_domain_only: f.same_domain_only };
    if (f.domain) {
      body.domain = f.domain;
    }
    if (f.project) {
      body.project = f.project;
    }
    if (f.min_similarity !== undefined) {
      body.min_similarity = f.min_similarity;
    }
    if (f.max_links_per_record !== undefined) {
      body.max_links_per_record = f.max_links_per_record;
    }
    container.setAttribute('aria-busy', 'true');
    renderStateBox(container, 'Applying auto-link...', 'Writing proposed bidirectional links to matching records.');

    return apiFetch('/api/autolink/apply', { method: 'POST', body: body }, applyAutoLink)
      .then(function (rep) {
        state.upgradeLoaded = true;
        renderAutoLinkReport(rep);
        showGlobalStatus(
          'Auto-link applied: updated ' + (rep.records_updated || 0) +
          ' record(s), added ' + (rep.edges_added || 0) + ' edge(s).',
          'ok'
        );
        refreshAfterMutation(true);
      })
      .catch(function (err) {
        container.setAttribute('aria-busy', 'false');
        if (err.status !== 401) {
          renderStateBox(container, 'Auto-link apply failed', err.message, 'error');
        }
      });
  }

  function bindUpgradeAndAutoLink() {
    byId('btn-upgrade-preview').addEventListener('click', loadUpgradeDryRun);
    byId('btn-upgrade-apply').addEventListener('click', function () {
      if (state.readOnly) {
        return;
      }
      byId('autolink-confirm').hidden = true;
      byId('upgrade-confirm').hidden = false;
      byId('btn-upgrade-confirm').focus();
    });
    byId('btn-upgrade-cancel').addEventListener('click', function () {
      byId('upgrade-confirm').hidden = true;
    });
    byId('btn-upgrade-confirm').addEventListener('click', applyUpgrade);

    byId('btn-autolink-preview').addEventListener('click', loadAutoLinkDryRun);
    byId('btn-autolink-apply').addEventListener('click', function () {
      if (state.readOnly) {
        return;
      }
      byId('upgrade-confirm').hidden = true;
      byId('autolink-confirm').hidden = false;
      byId('btn-autolink-confirm').focus();
    });
    byId('btn-autolink-cancel').addEventListener('click', function () {
      byId('autolink-confirm').hidden = true;
    });
    byId('btn-autolink-confirm').addEventListener('click', applyAutoLink);
  }

  function renderDriftReport(rep) {
    var container = byId('drift-content');
    container.setAttribute('aria-busy', 'false');
    clearNode(container);
    byId('drift-repo-root').textContent = rep.repo_root || '';

    var items = Array.isArray(rep.items) ? rep.items : [];
    var strip = el('div', 'summary-strip');
    strip.appendChild(makeStatItem('Scanned', rep.scanned_records || 0));
    strip.appendChild(makeStatItem('Anchored records', rep.anchored_records || 0));
    strip.appendChild(makeStatItem('Drifted', rep.drifted_count || items.length, items.length > 0 ? 'warn' : 'ok'));
    container.appendChild(strip);

    if (items.length === 0) {
      var clean = el('div', 'state-box');
      clean.setAttribute('data-kind', 'ok');
      clean.appendChild(el('strong', 'state-title', 'No code anchor drift detected'));
      clean.appendChild(el('p', 'state-detail',
        (rep.anchored_records || 0) > 0
          ? 'All checked file and symbol anchors across ' + rep.anchored_records + ' record(s) match the current workspace.'
          : 'No active records in the current filter have file or symbol anchors yet.'));
      container.appendChild(clean);
      return;
    }

    var list = el('div', 'flat-list');
    for (var i = 0; i < items.length; i++) {
      var item = items[i];
      var row = el('div', 'flat-row');
      var head = el('div', 'row-head');
      head.appendChild(makeRefButton(item.ref || ((item.domain || '') + '/' + (item.id || ''))));
      head.appendChild(makeBadge(item.kind || 'drift', item.kind === 'missing_file' ? 'err' : 'warn'));
      head.appendChild(el('span', 'code-chip', item.target || ''));
      row.appendChild(head);
      if (item.cue) {
        row.appendChild(el('p', 'result-lesson', item.cue));
      }
      if (item.detail) {
        row.appendChild(el('div', 'cell-sub', item.detail));
      }
      list.appendChild(row);
    }
    container.appendChild(list);
  }

  function loadDrift() {
    var container = byId('drift-content');
    var params = new URLSearchParams();
    var dom = byId('cons-domain').value;
    var proj = byId('cons-project').value.trim();
    if (dom) {
      params.set('domain', dom);
    }
    if (proj) {
      params.set('project', proj);
    }
    container.setAttribute('aria-busy', 'true');
    renderStateBox(container, 'Scanning code anchors...', 'Checking anchored files and symbols against the server workspace root.');

    return apiFetch('/api/drift?' + params.toString(), null, loadDrift)
      .then(function (rep) {
        state.driftLoaded = true;
        renderDriftReport(rep);
      })
      .catch(function (err) {
        container.setAttribute('aria-busy', 'false');
        if (err.status !== 401) {
          renderStateBox(container, 'Drift scan failed', err.message, 'error');
        }
      });
  }

  function bindDrift() {
    byId('btn-drift-scan').addEventListener('click', loadDrift);
  }

  // ---- IDE Audit ----

  function buildTokenGauge(chars, estTokens) {
    var ratio = Math.min(1, Math.max(0, chars / ALWAYS_ON_LIMIT));
    var over = chars > ALWAYS_ON_LIMIT;
    var wrap = el('div', 'gauge-box');
    var head = el('div', 'gauge-head');
    head.appendChild(el('span', '', 'Always-on rule budget (recommended max 12,000 chars)'));
    head.appendChild(el('strong', 'mono-num', chars + ' chars (~' + estTokens + ' tokens)'));
    wrap.appendChild(head);

    var svg = svgEl('svg', {
      viewBox: '0 0 600 16',
      class: 'gauge-svg',
      role: 'img',
      'aria-label': 'Always-on rule budget: ' + chars + ' of ' + ALWAYS_ON_LIMIT + ' characters'
    });
    svg.appendChild(svgEl('rect', { x: '0', y: '2', width: '600', height: '12', rx: '2', class: 'bar-track' }));
    if (ratio > 0) {
      svg.appendChild(svgEl('rect', {
        x: '0',
        y: '2',
        width: formatNum(Math.max(4, ratio * 600), 1),
        height: '12',
        rx: '2',
        class: over ? 'bar-warn' : 'bar-primary'
      }));
    }
    wrap.appendChild(svg);
    return wrap;
  }

  function renderAuditFindingsTable(findings) {
    var sevFilter = byId('audit-severity').value;
    var textFilter = byId('audit-filter').value.trim().toLowerCase();
    var filtered = [];
    for (var i = 0; i < findings.length; i++) {
      var f = findings[i];
      if (sevFilter !== 'all' && f.severity !== sevFilter) {
        continue;
      }
      if (textFilter) {
        var hay = ((f.rule_id || '') + ' ' + (f.ide || '') + ' ' + (f.file || '') + ' ' + (f.message || '')).toLowerCase();
        if (hay.indexOf(textFilter) === -1) {
          continue;
        }
      }
      filtered.push(f);
    }

    if (filtered.length === 0) {
      var box = el('div', 'state-box');
      box.setAttribute('data-kind', findings.length === 0 ? 'ok' : 'info');
      box.appendChild(el('strong', 'state-title', findings.length === 0 ? 'No findings reported' : 'No findings match filter'));
      box.appendChild(el('p', 'state-detail',
        findings.length === 0
          ? 'All audited checks passed for the selected IDE configuration.'
          : 'Clear the severity or text filter to view all ' + findings.length + ' finding(s).'));
      return box;
    }

    var wrap = el('div', 'table-scroll');
    var table = el('table', 'data-table');
    var thead = el('thead', '');
    var hr = el('tr', '');
    ['Severity', 'Rule', 'IDE', 'File', 'Message'].forEach(function (h) {
      hr.appendChild(el('th', '', h));
    });
    thead.appendChild(hr);
    table.appendChild(thead);

    var tbody = el('tbody', '');
    for (var j = 0; j < filtered.length; j++) {
      var item = filtered[j];
      var tr = el('tr', '');
      var sevTd = el('td', '');
      var tone = item.severity === 'error' ? 'err' : (item.severity === 'warning' ? 'warn' : 'neutral');
      sevTd.appendChild(makeBadge(item.severity || 'note', tone));
      tr.appendChild(sevTd);
      tr.appendChild(el('td', 'mono-text', item.rule_id || ''));
      tr.appendChild(el('td', 'mono-text', item.ide || ''));
      var fileLabel = item.file || '';
      if (fileLabel && item.line) {
        fileLabel += ':' + item.line;
      }
      tr.appendChild(el('td', 'mono-text', fileLabel || 'workspace'));
      tr.appendChild(el('td', '', item.message || ''));
      tbody.appendChild(tr);
    }
    table.appendChild(tbody);
    wrap.appendChild(table);
    return wrap;
  }

  function renderAuditReport(rep) {
    var container = byId('audit-content');
    container.setAttribute('aria-busy', 'false');
    clearNode(container);
    byId('audit-path').textContent = rep.path || '';

    var findings = Array.isArray(rep.findings) ? rep.findings : [];
    var errCount = 0;
    var warnCount = 0;
    var noteCount = 0;
    for (var i = 0; i < findings.length; i++) {
      if (findings[i].severity === 'error') {
        errCount++;
      } else if (findings[i].severity === 'warning') {
        warnCount++;
      } else {
        noteCount++;
      }
    }

    var stats = rep.stats || {};
    var chars = stats.always_on_chars || 0;
    var estTokens = rep.estimated_always_on_tokens || Math.floor(chars / 4);
    container.appendChild(buildTokenGauge(chars, estTokens));

    var strip = el('div', 'summary-strip');
    strip.appendChild(makeStatItem('Status', rep.ok ? 'OK' : 'FAIL', rep.ok ? 'ok' : 'err'));
    strip.appendChild(makeStatItem('Errors', errCount, errCount > 0 ? 'err' : 'ok'));
    strip.appendChild(makeStatItem('Warnings', warnCount, warnCount > 0 ? 'warn' : 'ok'));
    strip.appendChild(makeStatItem('Notes', noteCount));
    strip.appendChild(makeStatItem('Skills', stats.skill_count || 0));
    strip.appendChild(makeStatItem('Rules', stats.rule_count || 0));
    strip.appendChild(makeStatItem('Agents', stats.agent_count || 0));
    strip.appendChild(makeStatItem('MCP servers', stats.mcp_server_count || 0));
    container.appendChild(strip);

    var tableMount = el('div', '');
    tableMount.id = 'audit-table-mount';
    tableMount.appendChild(renderAuditFindingsTable(findings));
    container.appendChild(tableMount);
  }

  function refreshAuditTableOnly() {
    if (!state.auditReport) {
      return;
    }
    var mount = byId('audit-table-mount');
    if (!mount) {
      return;
    }
    clearNode(mount);
    mount.appendChild(renderAuditFindingsTable(Array.isArray(state.auditReport.findings) ? state.auditReport.findings : []));
  }

  function loadAudit() {
    var container = byId('audit-content');
    var ide = byId('audit-ide').value || 'auto';
    container.setAttribute('aria-busy', 'true');
    renderStateBox(container, 'Running harness audit...', 'Inspecting workspace configuration for ' + ide + '.');

    return apiFetch('/api/audit?ide=' + encodeURIComponent(ide), null, loadAudit)
      .then(function (rep) {
        state.auditLoaded = true;
        state.auditReport = rep;
        renderAuditReport(rep);
      })
      .catch(function (err) {
        container.setAttribute('aria-busy', 'false');
        if (err.status !== 401) {
          renderStateBox(container, 'Audit failed', err.message, 'error');
        }
      });
  }

  function bindAudit() {
    byId('btn-audit-run').addEventListener('click', loadAudit);
    byId('audit-ide').addEventListener('change', loadAudit);
    byId('audit-severity').addEventListener('change', refreshAuditTableOnly);
    byId('audit-filter').addEventListener('input', refreshAuditTableOnly);
  }

  // ---- Plugins ----

  function renderPlugins(data) {
    var container = byId('plugins-content');
    var summary = byId('plugins-summary');
    container.setAttribute('aria-busy', 'false');
    clearNode(container);

    var manifests = Array.isArray(data.manifests) ? data.manifests : [];
    var healthList = Array.isArray(data.health) ? data.health : [];
    var healthByName = {};
    for (var i = 0; i < healthList.length; i++) {
      healthByName[healthList[i].name] = healthList[i];
    }

    var healthy = 0;
    for (var j = 0; j < healthList.length; j++) {
      var ph = healthList[j];
      if (!ph.external || (ph.fail_count === 0 && !ph.last_error && (!ph.running || ph.alive))) {
        healthy++;
      }
    }
    summary.textContent = healthy + ' / ' + healthList.length + ' healthy';

    if (manifests.length === 0 && healthList.length === 0) {
      renderStateBox(container, 'No plugins registered', 'Configure builtin or external MCP plugins in the active harness2 profile.');
      return;
    }

    var wrap = el('div', 'table-scroll');
    var table = el('table', 'data-table');
    var thead = el('thead', '');
    var hr = el('tr', '');
    ['Name', 'Kind', 'State', 'Restarts', 'Fails', 'Cached tools', 'Config keys', 'Last error'].forEach(function (h) {
      hr.appendChild(el('th', '', h));
    });
    thead.appendChild(hr);
    table.appendChild(thead);

    var tbody = el('tbody', '');
    for (var k = 0; k < manifests.length; k++) {
      var m = manifests[k];
      var h = healthByName[m.name] || { external: Boolean(m.entry), running: false, alive: false, restarts: 0, fail_count: 0, cached_tools: 0 };
      var tr = el('tr', '');
      var nameTd = el('td', '');
      nameTd.appendChild(el('strong', 'mono-text', m.name));
      if (m.description) {
        nameTd.appendChild(el('div', 'cell-sub', m.description));
      }
      tr.appendChild(nameTd);
      tr.appendChild(el('td', 'mono-text', m.kind || ''));

      var stateTd = el('td', '');
      var stateLabel = 'builtin';
      var tone = 'ok';
      if (h.external) {
        if (h.last_error || h.fail_count > 0) {
          stateLabel = 'error';
          tone = 'err';
        } else if (h.running && h.alive) {
          stateLabel = 'alive';
          tone = 'ok';
        } else if (h.running && !h.alive) {
          stateLabel = 'stopped';
          tone = 'warn';
        } else {
          stateLabel = 'idle (lazy)';
          tone = 'neutral';
        }
      }
      stateTd.appendChild(makeBadge(stateLabel, tone));
      tr.appendChild(stateTd);

      tr.appendChild(el('td', 'mono-num', String(h.restarts || 0)));
      tr.appendChild(el('td', 'mono-num', String(h.fail_count || 0)));
      tr.appendChild(el('td', 'mono-num', String(h.cached_tools || 0)));

      var cfgKeys = [];
      if (m.config && typeof m.config === 'object') {
        var cKeys = Object.keys(m.config).sort();
        for (var ci = 0; ci < cKeys.length; ci++) {
          cfgKeys.push(cKeys[ci] + '=<redacted>');
        }
      }
      tr.appendChild(el('td', 'mono-text muted-text', cfgKeys.length > 0 ? cfgKeys.join(', ') : 'none'));
      tr.appendChild(el('td', h.last_error ? 'mono-text err-text' : 'muted-text', h.last_error || 'none'));
      tbody.appendChild(tr);
    }

    table.appendChild(tbody);
    wrap.appendChild(table);
    container.appendChild(wrap);
  }

  function loadPlugins() {
    var container = byId('plugins-content');
    container.setAttribute('aria-busy', 'true');
    renderStateBox(container, 'Loading plugins...', 'Fetching registered manifests and runtime health.');

    return apiFetch('/api/plugins', null, loadPlugins)
      .then(function (data) {
        state.pluginsLoaded = true;
        state.pluginsData = data;
        renderPlugins(data);
      })
      .catch(function (err) {
        container.setAttribute('aria-busy', 'false');
        if (err.status !== 401) {
          renderStateBox(container, 'Could not load plugins', err.message, 'error');
        }
      });
  }

  function bindPlugins() {
    byId('btn-plugins-refresh').addEventListener('click', loadPlugins);
  }

  // ---- Detail Drawer ----

  function renderDrawerRecord(rec) {
    state.drawerRecord = rec;
    byId('drawer-ref').textContent = (rec.domain || '') + ' / ' + (rec.id || '');
    byId('drawer-title').textContent = rec.cue || 'Record Detail';

    var body = byId('drawer-body');
    clearNode(body);

    var badges = el('div', 'result-meta');
    badges.appendChild(makeBadge(rec.domain || 'unknown', 'neutral'));
    if (rec.project) {
      badges.appendChild(makeBadge(rec.project, 'neutral'));
    }
    badges.appendChild(makeBadge(rec.confidence || 'medium', rec.confidence === 'high' ? 'ok' : (rec.confidence === 'low' ? 'warn' : 'neutral')));
    badges.appendChild(makeBadge(rec.status || 'active', (rec.status && rec.status !== 'active') ? 'warn' : 'ok'));
    body.appendChild(badges);

    var metrics = el('div', 'drawer-metrics mono-text muted-text');
    metrics.textContent = 'hits ' + (rec.hits || 0) +
      ' | helpful ' + (rec.helpful_count || 0) +
      ' | stale ' + (rec.stale_count || 0) +
      ' | updated ' + formatTimestamp(rec.updated_at);
    body.appendChild(metrics);

    if (rec.valid_from || rec.valid_to) {
      var temporal = el('div', 'temporal-line mono-text muted-text');
      temporal.textContent = 'valid_from ' + formatTimestamp(rec.valid_from) +
        (rec.valid_to ? (' | valid_to ' + formatTimestamp(rec.valid_to)) : '');
      body.appendChild(temporal);
    }

    function addSection(title, content) {
      if (!content) {
        return;
      }
      var sec = el('div', 'drawer-section');
      sec.appendChild(el('h3', '', title));
      sec.appendChild(el('p', 'drawer-text', content));
      body.appendChild(sec);
    }

    addSection('Lesson', rec.lesson);
    addSection('Evidence', rec.evidence);
    addSection('Edits', rec.edits);

    if (Array.isArray(rec.files) && rec.files.length > 0) {
      var fileSec = el('div', 'drawer-section');
      fileSec.appendChild(el('h3', '', 'Files'));
      var fWrap = el('div', 'ref-group');
      for (var fi = 0; fi < rec.files.length; fi++) {
        fWrap.appendChild(el('span', 'code-chip', rec.files[fi]));
      }
      fileSec.appendChild(fWrap);
      body.appendChild(fileSec);
    }

    if (Array.isArray(rec.symbols) && rec.symbols.length > 0) {
      var symSec = el('div', 'drawer-section');
      symSec.appendChild(el('h3', '', 'Symbols'));
      var syWrap = el('div', 'ref-group');
      for (var syi = 0; syi < rec.symbols.length; syi++) {
        syWrap.appendChild(el('span', 'code-chip', rec.symbols[syi]));
      }
      symSec.appendChild(syWrap);
      body.appendChild(symSec);
    }

    if (Array.isArray(rec.tags) && rec.tags.length > 0) {
      var tagSec = el('div', 'drawer-section');
      tagSec.appendChild(el('h3', '', 'Tags'));
      var tagWrap = el('div', 'ref-group');
      for (var ti = 0; ti < rec.tags.length; ti++) {
        tagWrap.appendChild(makeBadge(rec.tags[ti], 'neutral'));
      }
      tagSec.appendChild(tagWrap);
      body.appendChild(tagSec);
    }

    if (Array.isArray(rec.links) && rec.links.length > 0) {
      var linkSec = el('div', 'drawer-section');
      linkSec.appendChild(el('h3', '', 'Links'));
      var lWrap = el('div', 'ref-group');
      for (var li = 0; li < rec.links.length; li++) {
        lWrap.appendChild(makeRefButton(rec.links[li]));
      }
      linkSec.appendChild(lWrap);
      body.appendChild(linkSec);
    }

    if (Array.isArray(rec.supersedes) && rec.supersedes.length > 0) {
      var supSec = el('div', 'drawer-section');
      supSec.appendChild(el('h3', '', 'Supersedes'));
      var spWrap = el('div', 'ref-group');
      for (var si = 0; si < rec.supersedes.length; si++) {
        spWrap.appendChild(makeRefButton(rec.supersedes[si]));
      }
      supSec.appendChild(spWrap);
      body.appendChild(supSec);
    }

    if (rec.superseded_by) {
      var bySec = el('div', 'drawer-section');
      bySec.appendChild(el('h3', '', 'Superseded by'));
      bySec.appendChild(makeRefButton(rec.superseded_by));
      body.appendChild(bySec);
    }

    // CRUD Actions (Edit, Supersede, inline two-step Delete)
    var actSec = el('div', 'drawer-section');
    actSec.appendChild(el('h3', '', 'Manage Record'));
    var actRow = el('div', 'drawer-actions');
    var btnEdit = el('button', 'btn', 'Edit');
    btnEdit.type = 'button';
    btnEdit.disabled = state.readOnly;
    var btnSupersede = el('button', 'btn', 'Supersede');
    btnSupersede.type = 'button';
    btnSupersede.disabled = state.readOnly;
    var btnDelete = el('button', 'btn btn-danger', 'Delete');
    btnDelete.type = 'button';
    btnDelete.disabled = state.readOnly;

    var delConfirm = el('div', 'inline-confirm');
    delConfirm.hidden = true;
    delConfirm.setAttribute('role', 'region');
    delConfirm.setAttribute('aria-label', 'Confirm delete record');
    delConfirm.appendChild(el('p', '', 'Permanently delete ' + (rec.domain || '') + '/' + (rec.id || '') + '? This removes it from records.json.'));
    var delActions = el('div', 'confirm-actions');
    var btnDelYes = el('button', 'btn btn-danger', 'Confirm Delete');
    btnDelYes.type = 'button';
    var btnDelNo = el('button', 'btn', 'Cancel');
    btnDelNo.type = 'button';
    var delStatus = el('p', 'feedback-status', '');
    delStatus.setAttribute('aria-live', 'polite');

    btnEdit.addEventListener('click', function () {
      if (state.readOnly) {
        return;
      }
      var returnTo = state.lastFocusEl || btnEdit;
      closeRecordDrawer(true);
      openEditorDrawer('edit', rec, returnTo);
    });
    btnSupersede.addEventListener('click', function () {
      if (state.readOnly) {
        return;
      }
      var returnTo = state.lastFocusEl || btnSupersede;
      closeRecordDrawer(true);
      openEditorDrawer('supersede', rec, returnTo);
    });
    btnDelete.addEventListener('click', function () {
      if (state.readOnly) {
        return;
      }
      delConfirm.hidden = false;
      btnDelYes.focus();
    });
    btnDelNo.addEventListener('click', function () {
      delConfirm.hidden = true;
      btnDelete.focus();
    });
    function sendDelete() {
      btnDelYes.disabled = true;
      btnDelNo.disabled = true;
      delStatus.textContent = 'Deleting record...';
      apiFetch('/api/record/delete', {
        method: 'POST',
        body: { domain: rec.domain || '', id: rec.id || '' }
      }, sendDelete)
        .then(function () {
          closeRecordDrawer(false);
          showGlobalStatus('Deleted lesson ' + (rec.domain || '') + '/' + (rec.id || '') + '.', 'ok');
          refreshAfterMutation(false);
        })
        .catch(function (err) {
          btnDelYes.disabled = false;
          btnDelNo.disabled = false;
          delStatus.textContent = err.status === 401 ? 'Token required.' : ('Delete failed: ' + err.message);
        });
    }
    btnDelYes.addEventListener('click', sendDelete);

    delActions.appendChild(btnDelYes);
    delActions.appendChild(btnDelNo);
    delConfirm.appendChild(delActions);
    delConfirm.appendChild(delStatus);
    actRow.appendChild(btnEdit);
    actRow.appendChild(btnSupersede);
    actRow.appendChild(btnDelete);
    actSec.appendChild(actRow);
    actSec.appendChild(delConfirm);
    body.appendChild(actSec);

    // Feedback controls
    var fbSec = el('div', 'drawer-section drawer-feedback');
    fbSec.appendChild(el('h3', '', 'Feedback'));
    if (state.readOnly) {
      fbSec.appendChild(el('p', 'inline-note', 'Read-only mode is active; feedback mutations are disabled.'));
    }
    var noteField = el('div', 'field');
    var noteLabel = el('label', '', 'Optional note');
    noteLabel.setAttribute('for', 'fb-note');
    var noteInput = el('input', 'input');
    noteInput.type = 'text';
    noteInput.id = 'fb-note';
    noteInput.placeholder = 'Context appended to evidence';
    noteInput.disabled = state.readOnly;
    noteField.appendChild(noteLabel);
    noteField.appendChild(noteInput);
    fbSec.appendChild(noteField);

    var fbStatus = el('p', 'feedback-status', '');
    fbStatus.setAttribute('aria-live', 'polite');

    var btnRow = el('div', 'drawer-actions');
    var btnHelpful = el('button', 'btn btn-primary', 'Helpful');
    btnHelpful.type = 'button';
    btnHelpful.disabled = state.readOnly;
    var btnStale = el('button', 'btn btn-danger', 'Mark Stale');
    btnStale.type = 'button';
    btnStale.disabled = state.readOnly;

    function sendFeedback(outcome) {
      btnHelpful.disabled = true;
      btnStale.disabled = true;
      fbStatus.textContent = 'Saving feedback...';
      apiFetch('/api/feedback', {
        method: 'POST',
        body: {
          domain: rec.domain || '',
          id: rec.id || '',
          outcome: outcome,
          note: noteInput.value.trim()
        }
      }, function () {
        sendFeedback(outcome);
      })
        .then(function (updated) {
          renderDrawerRecord(updated);
          showGlobalStatus('Recorded "' + outcome + '" feedback on ' + updated.domain + '/' + updated.id + '.', 'ok');
          state.graphLoaded = false;
          loadOverview().catch(function () {});
          runSearch();
        })
        .catch(function (err) {
          btnHelpful.disabled = state.readOnly;
          btnStale.disabled = state.readOnly;
          fbStatus.textContent = err.status === 401 ? 'Token required.' : ('Failed: ' + err.message);
        });
    }

    btnHelpful.addEventListener('click', function () { sendFeedback('helpful'); });
    btnStale.addEventListener('click', function () { sendFeedback('stale'); });

    btnRow.appendChild(btnHelpful);
    btnRow.appendChild(btnStale);
    fbSec.appendChild(btnRow);
    fbSec.appendChild(fbStatus);
    body.appendChild(fbSec);
  }

  function openRecordDrawer(domain, id, triggerEl) {
    if (!id) {
      return;
    }
    if (triggerEl && byId('record-drawer').hidden) {
      state.lastFocusEl = triggerEl;
    }
    var drawer = byId('record-drawer');
    var backdrop = byId('drawer-backdrop');
    var body = byId('drawer-body');
    byId('drawer-ref').textContent = domain ? (domain + ' / ' + id) : id;
    byId('drawer-title').textContent = 'Loading record...';
    renderStateBox(body, 'Fetching full record...', '');
    backdrop.hidden = false;
    drawer.hidden = false;
    byId('btn-drawer-close').focus();

    var params = new URLSearchParams();
    if (domain) {
      params.set('domain', domain);
    }
    params.set('id', id);

    apiFetch('/api/record?' + params.toString(), null, function () {
      openRecordDrawer(domain, id, triggerEl);
    })
      .then(renderDrawerRecord)
      .catch(function (err) {
        if (err.status !== 401) {
          byId('drawer-title').textContent = 'Record unavailable';
          renderStateBox(body, 'Could not load record', err.message, 'error');
        }
      });
  }

  function closeRecordDrawer(suppressRestore) {
    var drawer = byId('record-drawer');
    if (drawer.hidden) {
      return;
    }
    drawer.hidden = true;
    byId('drawer-backdrop').hidden = true;
    if (!suppressRestore && state.lastFocusEl && typeof state.lastFocusEl.focus === 'function') {
      state.lastFocusEl.focus();
    }
    if (!suppressRestore) {
      state.lastFocusEl = null;
    }
  }

  // ---- Lesson Editor Drawer ----

  function setEditorResult(res) {
    var box = byId('editor-result');
    clearNode(box);
    var rec = res && res.record ? res.record : {};
    var hints = res && Array.isArray(res.similar_hints) ? res.similar_hints : [];
    var conflicts = res && Array.isArray(res.conflicts) ? res.conflicts : [];
    var hasAlerts = hints.length > 0 || conflicts.length > 0;

    box.setAttribute('data-tone', conflicts.length > 0 ? 'warn' : 'ok');
    box.appendChild(el('strong', 'editor-result-title',
      (res.upserted ? 'Updated ' : 'Created ') + (rec.domain || '') + '/' + (rec.id || '')));

    if (rec.id) {
      var openWrap = el('div', 'editor-result-list');
      var openItem = el('div', 'editor-result-item');
      openItem.appendChild(el('span', 'muted-text', 'Saved record:'));
      var refBtn = makeRefButton((rec.domain || '') + '/' + (rec.id || ''));
      refBtn.addEventListener('click', function () {
        closeEditorDrawer(true);
      });
      openItem.appendChild(refBtn);
      openWrap.appendChild(openItem);
      box.appendChild(openWrap);
    }

    if (hints.length > 0) {
      var hWrap = el('div', 'editor-result-list');
      hWrap.appendChild(el('span', '', 'Similar active lessons (' + hints.length + '):'));
      for (var hi = 0; hi < hints.length; hi++) {
        var h = hints[hi];
        var hRow = el('div', 'editor-result-item');
        var hBtn = makeRefButton((h.domain || '') + '/' + (h.id || ''));
        hBtn.addEventListener('click', function () {
          closeEditorDrawer(true);
        });
        hRow.appendChild(hBtn);
        hRow.appendChild(makeBadge('sim ' + formatNum(h.similarity, 2), 'neutral'));
        hRow.appendChild(el('span', 'muted-text', h.cue || ''));
        hWrap.appendChild(hRow);
      }
      box.appendChild(hWrap);
    }

    if (conflicts.length > 0) {
      var cWrap = el('div', 'editor-result-list');
      cWrap.appendChild(el('span', '', 'Potential directive conflicts (' + conflicts.length + '):'));
      for (var ci = 0; ci < conflicts.length; ci++) {
        var c = conflicts[ci];
        var cRow = el('div', 'editor-result-item');
        var cBtn = makeRefButton((c.domain || '') + '/' + (c.id || ''));
        cBtn.addEventListener('click', function () {
          closeEditorDrawer(true);
        });
        cRow.appendChild(cBtn);
        cRow.appendChild(makeBadge('sim ' + formatNum(c.similarity, 2), 'warn'));
        cRow.appendChild(el('span', 'muted-text', c.reason || c.cue || ''));
        cWrap.appendChild(cRow);
      }
      box.appendChild(cWrap);
    }

    box.hidden = false;
    return hasAlerts;
  }

  function openEditorDrawer(mode, rec, triggerEl) {
    if (state.readOnly) {
      return;
    }
    state.editorMode = mode || 'create';
    state.editorReturnFocus = triggerEl || document.activeElement;

    var errEl = byId('editor-error');
    var resEl = byId('editor-result');
    var ctxEl = byId('editor-context-note');
    errEl.hidden = true;
    errEl.textContent = '';
    resEl.hidden = true;
    clearNode(resEl);
    ctxEl.hidden = true;
    ctxEl.textContent = '';

    var idEl = byId('editor-id');
    var domEl = byId('editor-domain');
    var projEl = byId('editor-project');
    var cueEl = byId('editor-cue');
    var lessonEl = byId('editor-lesson');
    var evEl = byId('editor-evidence');
    var editsEl = byId('editor-edits');
    var confEl = byId('editor-confidence');
    var tagsEl = byId('editor-tags');
    var filesEl = byId('editor-files');
    var symsEl = byId('editor-symbols');
    var linksEl = byId('editor-links');
    var supEl = byId('editor-supersedes');
    var autoEl = byId('editor-autolink');

    if (mode === 'edit' && rec) {
      byId('editor-title').textContent = 'Edit Lesson';
      byId('editor-ref').textContent = (rec.domain || '') + ' / ' + (rec.id || '');
      idEl.value = rec.id || '';
      domEl.value = rec.domain || '';
      projEl.value = rec.project || '';
      cueEl.value = rec.cue || '';
      lessonEl.value = rec.lesson || '';
      evEl.value = rec.evidence || '';
      editsEl.value = rec.edits || '';
      confEl.value = rec.confidence || 'medium';
      tagsEl.value = Array.isArray(rec.tags) ? rec.tags.join(', ') : '';
      filesEl.value = Array.isArray(rec.files) ? rec.files.join(', ') : '';
      symsEl.value = Array.isArray(rec.symbols) ? rec.symbols.join(', ') : '';
      linksEl.value = Array.isArray(rec.links) ? rec.links.join(', ') : '';
      supEl.value = Array.isArray(rec.supersedes) ? rec.supersedes.join(', ') : '';
      autoEl.checked = false;
    } else if (mode === 'supersede' && rec) {
      var supRef = (rec.domain || '') + '/' + (rec.id || '');
      byId('editor-title').textContent = 'Supersede Lesson';
      byId('editor-ref').textContent = 'Replaces ' + supRef;
      ctxEl.textContent = 'Replacing "' + (rec.cue || supRef) + '". Write a new cue so the store creates a new record instead of upserting the old one.';
      ctxEl.hidden = false;
      idEl.value = '';
      domEl.value = rec.domain || '';
      projEl.value = rec.project || '';
      cueEl.value = '';
      lessonEl.value = '';
      evEl.value = '';
      editsEl.value = '';
      confEl.value = rec.confidence || 'medium';
      tagsEl.value = Array.isArray(rec.tags) ? rec.tags.join(', ') : '';
      filesEl.value = Array.isArray(rec.files) ? rec.files.join(', ') : '';
      symsEl.value = Array.isArray(rec.symbols) ? rec.symbols.join(', ') : '';
      linksEl.value = '';
      supEl.value = supRef;
      autoEl.checked = true;
    } else {
      byId('editor-title').textContent = 'New Lesson';
      byId('editor-ref').textContent = 'Create record';
      idEl.value = '';
      domEl.value = byId('search-domain').value || '';
      projEl.value = byId('search-project').value || '';
      cueEl.value = '';
      lessonEl.value = '';
      evEl.value = '';
      editsEl.value = '';
      confEl.value = 'medium';
      tagsEl.value = '';
      filesEl.value = '';
      symsEl.value = '';
      linksEl.value = '';
      supEl.value = '';
      autoEl.checked = true;
    }

    byId('btn-editor-save').disabled = false;
    byId('editor-backdrop').hidden = false;
    byId('editor-drawer').hidden = false;
    if (mode === 'supersede' && domEl.value) {
      cueEl.focus();
    } else {
      domEl.focus();
    }
  }

  function closeEditorDrawer(suppressRestore) {
    var drawer = byId('editor-drawer');
    if (drawer.hidden) {
      return;
    }
    drawer.hidden = true;
    byId('editor-backdrop').hidden = true;
    if (!suppressRestore && state.editorReturnFocus && typeof state.editorReturnFocus.focus === 'function') {
      state.editorReturnFocus.focus();
    }
    if (!suppressRestore) {
      state.editorReturnFocus = null;
    }
  }

  function submitEditorForm(ev) {
    ev.preventDefault();
    if (state.readOnly) {
      return;
    }
    var errEl = byId('editor-error');
    var saveBtn = byId('btn-editor-save');
    var resEl = byId('editor-result');
    errEl.hidden = true;
    errEl.textContent = '';
    resEl.hidden = true;

    var payload = {
      id: byId('editor-id').value.trim(),
      domain: byId('editor-domain').value.trim(),
      project: byId('editor-project').value.trim(),
      cue: byId('editor-cue').value.trim(),
      lesson: byId('editor-lesson').value.trim(),
      evidence: byId('editor-evidence').value.trim(),
      edits: byId('editor-edits').value.trim(),
      confidence: byId('editor-confidence').value,
      tags: parseCSVList(byId('editor-tags').value),
      files: parseCSVList(byId('editor-files').value),
      symbols: parseCSVList(byId('editor-symbols').value),
      links: parseCSVList(byId('editor-links').value),
      supersedes: parseCSVList(byId('editor-supersedes').value),
      auto_link: byId('editor-autolink').checked
    };

    if (!payload.domain || !payload.cue || !payload.lesson || !payload.evidence) {
      errEl.textContent = 'Domain, cue, lesson, and evidence are required.';
      errEl.hidden = false;
      return;
    }

    saveBtn.disabled = true;
    function sendSave() {
      return apiFetch('/api/record/save', { method: 'POST', body: payload }, sendSave)
        .then(function (res) {
          saveBtn.disabled = false;
          var saved = res && res.record ? res.record : {};
          var label = (res.upserted ? 'Updated ' : 'Created ') + (saved.domain || payload.domain) + '/' + (saved.id || '');
          showGlobalStatus(label + '.', 'ok');
          refreshAfterMutation(false);
          var hasAlerts = setEditorResult(res);
          if (hasAlerts) {
            if (saved.id) {
              byId('editor-id').value = saved.id;
              byId('editor-ref').textContent = (saved.domain || payload.domain) + ' / ' + saved.id;
              byId('editor-title').textContent = 'Edit Lesson';
            }
          } else {
            closeEditorDrawer(false);
          }
        })
        .catch(function (err) {
          saveBtn.disabled = false;
          if (err.status !== 401) {
            errEl.textContent = err.message;
            errEl.hidden = false;
          }
        });
    }
    sendSave();
  }

  function bindEditor() {
    byId('btn-new-lesson').addEventListener('click', function () {
      openEditorDrawer('create', null, byId('btn-new-lesson'));
    });
    byId('btn-editor-close').addEventListener('click', function () { closeEditorDrawer(false); });
    byId('btn-editor-cancel').addEventListener('click', function () { closeEditorDrawer(false); });
    byId('editor-backdrop').addEventListener('click', function () { closeEditorDrawer(false); });
    byId('editor-form').addEventListener('submit', submitEditorForm);
  }

  // ---- Token Modal ----

  function openTokenModal(fromAuthError, msg) {
    var modal = byId('token-modal');
    var backdrop = byId('modal-backdrop');
    var errEl = byId('token-error');
    if (msg) {
      byId('token-modal-desc').textContent = msg;
    }
    errEl.hidden = true;
    errEl.textContent = '';
    byId('token-input').value = getToken();
    backdrop.hidden = false;
    modal.hidden = false;
    if (!fromAuthError && !state.lastFocusEl) {
      state.lastFocusEl = document.activeElement;
    }
    byId('token-input').focus();
  }

  function closeTokenModal() {
    var modal = byId('token-modal');
    if (modal.hidden) {
      return;
    }
    modal.hidden = true;
    byId('modal-backdrop').hidden = true;
    if (byId('record-drawer').hidden && state.lastFocusEl && typeof state.lastFocusEl.focus === 'function') {
      state.lastFocusEl.focus();
      state.lastFocusEl = null;
    }
  }

  function bindOverlaysAndKeys() {
    byId('btn-drawer-close').addEventListener('click', function () { closeRecordDrawer(false); });
    byId('drawer-backdrop').addEventListener('click', function () { closeRecordDrawer(false); });

    byId('btn-token').addEventListener('click', function () {
      openTokenModal(false, 'Enter the Bearer token configured via --auth-token or HARNESS2_MCP_TOKEN. Stored only in sessionStorage for this tab.');
    });
    byId('btn-token-close').addEventListener('click', closeTokenModal);
    byId('btn-token-cancel').addEventListener('click', closeTokenModal);
    byId('modal-backdrop').addEventListener('click', closeTokenModal);
    byId('btn-token-clear').addEventListener('click', function () {
      setToken('');
      byId('token-input').value = '';
      byId('token-error').hidden = true;
      showGlobalStatus('Cleared Bearer token from sessionStorage.', 'info');
    });
    byId('token-form').addEventListener('submit', function (ev) {
      ev.preventDefault();
      var val = byId('token-input').value.trim();
      if (!val) {
        var errEl = byId('token-error');
        errEl.textContent = 'Enter a non-empty Bearer token, or click Clear Token.';
        errEl.hidden = false;
        return;
      }
      setToken(val);
      closeTokenModal();
      var retry = state.pendingRetry;
      state.pendingRetry = null;
      if (retry) {
        retry();
      } else {
        bootstrap();
      }
    });

    document.addEventListener('keydown', function (ev) {
      if (ev.key === 'Escape') {
        if (!byId('token-modal').hidden) {
          closeTokenModal();
        } else if (!byId('editor-drawer').hidden) {
          closeEditorDrawer(false);
        } else if (!byId('record-drawer').hidden) {
          closeRecordDrawer(false);
        } else if (!byId('cons-confirm').hidden) {
          byId('cons-confirm').hidden = true;
        } else if (!byId('upgrade-confirm').hidden) {
          byId('upgrade-confirm').hidden = true;
        } else if (!byId('autolink-confirm').hidden) {
          byId('autolink-confirm').hidden = true;
        }
        return;
      }
      if (ev.key === '/' && !ev.ctrlKey && !ev.metaKey && !ev.altKey) {
        var tag = (ev.target && ev.target.tagName) ? ev.target.tagName.toLowerCase() : '';
        if (tag === 'input' || tag === 'textarea' || tag === 'select') {
          return;
        }
        if (!byId('token-modal').hidden || !byId('editor-drawer').hidden || !byId('record-drawer').hidden) {
          return;
        }
        ev.preventDefault();
        switchTab('search', false);
        byId('search-query').focus();
      }
    });
  }

  function bootstrap() {
    loadOverview()
      .then(function () {
        return runSearch();
      })
      .catch(function () {
        // 401 opens token modal; other errors shown in status banner.
      });
  }

  function init() {
    initTheme();
    updateTokenButton();
    byId('btn-theme').addEventListener('click', toggleTheme);
    bindTabs();
    bindSearch();
    bindGraph();
    bindConsolidate();
    bindUpgradeAndAutoLink();
    bindDrift();
    bindAudit();
    bindPlugins();
    bindEditor();
    bindOverlaysAndKeys();
    bootstrap();
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
