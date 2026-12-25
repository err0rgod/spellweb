// Spell web client script: progressive enhancement for the ask box, search
// fallback, token-aware completion, flag filtering, and copy buttons. Every
// page works without JavaScript. Dynamic content is built with DOM APIs and
// textContent only; server data is never assigned to innerHTML.
(function () {
  'use strict';

  var mainEl = document.getElementById('main');
  if (mainEl) mainEl.classList.remove('no-js');

  function debounce(fn, delay) {
    var timer = null;
    return function () {
      var args = arguments;
      if (timer) clearTimeout(timer);
      timer = setTimeout(function () { timer = null; fn.apply(null, args); }, delay);
    };
  }

  // safeHref only allows same-origin absolute paths, never protocol-relative
  // URLs or script URLs supplied by the server.
  function safeHref(url, fallback) {
    if (typeof url === 'string' && url.charAt(0) === '/' && url.charAt(1) !== '/') {
      return url;
    }
    return fallback;
  }

  // el builds an element with text content and optional children.
  function el(tag, className, text) {
    var node = document.createElement(tag);
    if (className) node.className = className;
    if (text != null) node.textContent = text;
    return node;
  }

  // copyText writes text to the clipboard with a textarea fallback.
  function copyText(text) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      return navigator.clipboard.writeText(text);
    }
    return new Promise(function (resolve, reject) {
      var area = document.createElement('textarea');
      area.value = text;
      area.setAttribute('readonly', '');
      area.setAttribute('aria-hidden', 'true');
      area.style.position = 'fixed';
      area.style.top = '0';
      area.style.left = '-9999px';
      document.body.appendChild(area);
      area.select();
      var ok = false;
      try { ok = document.execCommand('copy'); } catch (err) { ok = false; }
      document.body.removeChild(area);
      if (ok) { resolve(); } else { reject(new Error('copy failed')); }
    });
  }

  // sendTelemetry posts a small product analytics event for hosted website
  // interactions. Failures are ignored so telemetry never blocks the UI.
  function sendTelemetry(event, data) {
    var payload = data || {};
    payload.event = event;
    try {
      fetch('/api/telemetry', {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'Accept': 'application/json',
          'X-Spellweb-Surface': 'web'
        },
        body: JSON.stringify(payload),
        keepalive: true
      }).catch(function () {});
    } catch (err) {}
  }

  // makeCopyButton returns a small button that copies the given text.
  function makeCopyButton(getText) {
    var button = el('button', 'copy-button', 'Copy');
    button.type = 'button';
    var resetTimer = null;
    button.addEventListener('click', function () {
      var text = getText();
      if (!text) return;
      copyText(text).then(function () {
        button.textContent = 'Copied';
        if (resetTimer) clearTimeout(resetTimer);
        resetTimer = setTimeout(function () { button.textContent = 'Copy'; resetTimer = null; }, 1600);
      }).catch(function () {
        button.textContent = 'Copy failed';
        if (resetTimer) clearTimeout(resetTimer);
        resetTimer = setTimeout(function () { button.textContent = 'Copy'; resetTimer = null; }, 2000);
      });
    });
    return button;
  }

  // wireCopyButtons binds copy buttons declared via data-copy-target.
  function wireCopyButtons(root) {
    root.querySelectorAll('[data-copy-target]').forEach(function (button) {
      if (button._copyWired) return;
      var target = document.querySelector(button.getAttribute('data-copy-target'));
      if (!target) return;
      button._copyWired = true;
      var label = button.textContent;
      var resetTimer = null;
      button.hidden = false;
      button.addEventListener('click', function () {
        var text = (target.textContent || '').trim();
        if (!text) return;
        copyText(text).then(function () {
          button.textContent = 'Copied';
          if (resetTimer) clearTimeout(resetTimer);
          resetTimer = setTimeout(function () { button.textContent = label; resetTimer = null; }, 1600);
        }).catch(function () {
          button.textContent = 'Copy failed';
          if (resetTimer) clearTimeout(resetTimer);
          resetTimer = setTimeout(function () { button.textContent = label; resetTimer = null; }, 2000);
        });
      });
    });
  }

  // wireFlagFilters binds flag-table filters on command pages.
  function wireFlagFilters(root) {
    root.querySelectorAll('[data-filter-target]').forEach(function (input) {
      if (input._filterWired) return;
      var target = document.querySelector(input.getAttribute('data-filter-target'));
      if (!target) return;
      input._filterWired = true;
      var rows = Array.prototype.slice.call(target.querySelectorAll('[data-filter-row]'));
      input.addEventListener('input', function () {
        var needle = input.value.trim().toLowerCase();
        rows.forEach(function (row) {
          row.hidden = needle !== '' && row.textContent.toLowerCase().indexOf(needle) === -1;
        });
      });
    });
  }

  wireCopyButtons(document);
  wireFlagFilters(document);

  // Search fallback: when cast is disabled, the ask box submits through
  // GET /api/search?limit=20 and renders ranked links without a page load.
  var staticFrontend = !!(document.body && document.body.hasAttribute('data-spellweb-static'));
  var resultsEl = document.querySelector('[data-results]');
  var resultList = document.querySelector('[data-result-list]');
  var resultEmpty = document.querySelector('[data-result-empty]');
  var resultLoading = document.querySelector('[data-result-loading]');
  var searchSeq = 0;
  var lastSearchQuery = '';

  function ensureResults() {
    if (resultsEl) return;
    resultsEl = el('section', 'band results');
    resultsEl.setAttribute('aria-label', 'Search results');
    resultsEl.hidden = true;
    var frame = el('div', 'frame section-pad');
    frame.appendChild(el('h2', null, 'Results'));
    resultLoading = el('p', 'note', 'Searching...');
    resultLoading.setAttribute('data-result-loading', '');
    resultLoading.hidden = true;
    resultList = el('ol', 'result-list');
    resultList.setAttribute('data-result-list', '');
    resultEmpty = el('p', 'note', 'No commands matched that search. Try different words.');
    resultEmpty.setAttribute('data-result-empty', '');
    resultEmpty.hidden = true;
    frame.appendChild(resultLoading);
    frame.appendChild(resultList);
    frame.appendChild(resultEmpty);
    resultsEl.appendChild(frame);
    var hero = document.querySelector('.hero');
    if (hero && hero.parentNode) {
      hero.parentNode.insertBefore(resultsEl, hero.nextSibling);
    } else if (mainEl) {
      mainEl.appendChild(resultsEl);
    }
  }

  function renderHits(hits) {
    if (!resultList) return;
    resultList.textContent = '';
    if (!hits || hits.length === 0) {
      if (resultEmpty) {
        resultEmpty.textContent = 'No commands matched that search. Try different words.';
        resultEmpty.hidden = false;
      }
      return;
    }
    if (resultEmpty) resultEmpty.hidden = true;
    hits.forEach(function (h, index) {
      var li = document.createElement('li');
      var a = el('a', null, null);
      a.href = safeHref(h.url, '/command/' + encodeURIComponent(h.entry_id || ''));
      a.addEventListener('click', function () {
        sendTelemetry('search_click', {
          query: lastSearchQuery,
          entry_id: h.entry_id || '',
          position: index + 1
        });
      });
      a.appendChild(el('span', 'r-tool', h.tool_name || h.tool || ''));
      a.appendChild(document.createTextNode(' '));
      a.appendChild(el('span', 'r-cmd', h.command || h.entry_id || ''));
      li.appendChild(a);
      li.appendChild(el('div', 'r-summary', h.summary || ''));
      resultList.appendChild(li);
    });
  }

  function runSearch(query) {
    ensureResults();
    if (!resultsEl) return;
    query = (query || '').trim();
    if (!query) { resultsEl.hidden = true; return; }
    lastSearchQuery = query;
    resultsEl.hidden = false;
    if (resultList) resultList.textContent = '';
    if (resultEmpty) resultEmpty.hidden = true;
    if (resultLoading) resultLoading.hidden = false;
    var seq = ++searchSeq;
    fetch('/api/search?limit=20&q=' + encodeURIComponent(query), {
      headers: { 'Accept': 'application/json', 'X-Spellweb-Surface': 'web' }
    })
      .then(function (r) { if (!r.ok) throw new Error('search failed'); return r.json(); })
      .then(function (data) {
        if (seq !== searchSeq) return;
        if (resultLoading) resultLoading.hidden = true;
        renderHits(data.hits || []);
      })
      .catch(function () {
        if (seq !== searchSeq) return;
        if (resultLoading) resultLoading.hidden = true;
        if (resultList) resultList.textContent = '';
        if (resultEmpty) {
          resultEmpty.textContent = 'Search is unavailable right now.';
          resultEmpty.hidden = false;
        }
      });
  }

  // Server-rendered search result links log a click event as well.
  document.querySelectorAll('[data-search-result]').forEach(function (link) {
    link.addEventListener('click', function () {
      var form = document.querySelector('[data-search-form]') || document.querySelector('[data-cast-form]');
      var input = form ? form.querySelector('input[name="q"]') : null;
      sendTelemetry('search_click', {
        query: input ? input.value.trim() : '',
        entry_id: link.getAttribute('data-entry-id') || '',
        position: parseInt(link.getAttribute('data-position') || '0', 10) || 0
      });
    });
  });

  // Home ask form: cast form posts a goal to /api/cast and renders validated
  // steps; search form queries /api/search. The static Cloudflare Pages
  // frontend asks /api/config and falls back to search when cast is disabled.
  var homeForm = document.querySelector('[data-cast-form], [data-search-form]');
  var homeMode = homeForm && homeForm.hasAttribute('data-cast-form') ? 'cast' : 'search';

  function runCast(goal, out) {
    out.hidden = false;
    out.textContent = '';
    out.appendChild(el('p', 'note', 'Asking...'));
    fetch('/api/cast', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        'Accept': 'application/json',
        'X-Spellweb-Surface': 'web'
      },
      body: JSON.stringify({ goal: goal })
    })
      .then(function (r) {
        return r.json().then(function (body) {
          if (!r.ok) throw new Error(body.error || ('HTTP ' + r.status));
          return body;
        });
      })
      .then(function (data) {
        out.textContent = '';
        if (!data.proposals || data.proposals.length === 0) {
          out.appendChild(el('p', 'note', data.note || 'No command was proposed for that. Try rephrasing.'));
          return;
        }
        var total = data.proposals.length;
        data.proposals.forEach(function (step, idx) {
          var argv = (step.argv || []).join(' ');
          var box = el('div', 'step' + (step.destructive ? ' destructive' : ''), null);
          var row = el('div', 'step-cmd', null);
          var prefix = total > 1 ? '[' + (idx + 1) + '/' + total + '] $ ' : '$ ';
          row.appendChild(el('code', null, prefix + argv));
          var copyButton = makeCopyButton(function () { return argv; });
          copyButton.addEventListener('click', function () {
            sendTelemetry('cast_copy', {
              query: goal,
              entry_id: step.entry_id || '',
              position: idx + 1
            });
          });
          row.appendChild(copyButton);
          box.appendChild(row);
          if (step.explanation) {
            box.appendChild(el('p', 'step-why', step.explanation));
          }
          if (/<[^>]*>/.test(argv)) {
            box.appendChild(el('p', 'warn warn-placeholder', 'This command has a placeholder like <name>. Replace it with a real value before running.'));
          }
          if (step.destructive) {
            box.appendChild(el('p', 'warn warn-destructive', 'Destructive command. Review carefully before running.'));
          }
          if (step.entry_id) {
            var link = el('a', 'step-ref', 'Command reference');
            link.href = safeHref('/command/' + encodeURIComponent(step.entry_id), '#');
            box.appendChild(link);
          }
          out.appendChild(box);
        });
        if (data.note) {
          out.appendChild(el('p', 'note', data.note));
        }
        out.appendChild(el('p', 'hint', 'Flags checked against the spellbook. Review before running.'));
      })
      .catch(function (err) {
        out.textContent = '';
        out.appendChild(el('p', 'note', 'Cast failed: ' + err.message));
      });
  }

  if (homeForm) {
    homeForm.addEventListener('submit', function (ev) {
      ev.preventDefault();
      var input = homeForm.querySelector('input[name="q"]');
      if (!input) return;
      if (homeMode === 'cast') {
        var out = document.querySelector('[data-cast-result]');
        if (!out) return;
        var goal = input.value.trim();
        if (!goal) return;
        runCast(goal, out);
      } else {
        runSearch(input.value);
      }
    });
  }

  if (staticFrontend && homeForm && homeMode === 'cast') {
    fetch('/api/config', { headers: { 'Accept': 'application/json' } })
      .then(function (r) { return r.ok ? r.json() : null; })
      .then(function (cfg) {
        if (!cfg || cfg.cast_enabled !== false) return;
        homeMode = 'search';
        homeForm.removeAttribute('data-cast-form');
        homeForm.setAttribute('data-search-form', '');
        var out = document.querySelector('[data-cast-result]');
        if (out) out.hidden = true;
      })
      .catch(function () {});
  }

  if (staticFrontend && homeForm) {
    var initialParams = new URLSearchParams(window.location.search);
    var initialQuery = (initialParams.get('q') || '').trim();
    if (initialQuery) {
      var initialInput = homeForm.querySelector('input[name="q"]');
      if (initialInput) initialInput.value = initialQuery;
      homeMode = 'search';
      runSearch(initialQuery);
    }
  }

  // Example prompt chips fill the ask box and submit it. Without JavaScript
  // the same links fall back to the server-rendered search results page.
  document.querySelectorAll('[data-example-fill]').forEach(function (chip) {
    chip.addEventListener('click', function (ev) {
      var form = document.querySelector('[data-cast-form]') || document.querySelector('[data-search-form]');
      if (!form) return;
      var input = form.querySelector('input[name="q"]');
      if (!input) return;
      ev.preventDefault();
      input.value = chip.getAttribute('data-example-fill') || (chip.textContent || '').trim();
      input.focus();
      if (typeof form.requestSubmit === 'function') {
        form.requestSubmit();
      } else {
        form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
      }
    });
  });

  // Token-aware completion for inputs marked with data-suggest.
  var activeInput = null;
  var activeList = null;
  var activeIndex = -1;

  function closeSuggest() {
    if (activeList) activeList.hidden = true;
    if (activeInput) activeInput.setAttribute('aria-expanded', 'false');
    activeInput = null;
    activeList = null;
    activeIndex = -1;
  }

  function highlight(list, index) {
    if (!list) return;
    var children = list.children;
    for (var i = 0; i < children.length; i++) {
      children[i].classList.toggle('active', i === index);
    }
  }

  function pickSuggestion(input, item) {
    var cursor = input.selectionStart == null ? input.value.length : input.selectionStart;
    var before = input.value.slice(0, cursor);
    var match = /(?:^|\s)(\S*)$/.exec(before);
    var prefix = match ? match[1] : '';
    var start = cursor - prefix.length;
    var rest = input.value.slice(cursor);
    if (rest.length > 0 && !/^\s/.test(rest)) {
      // Replace the remainder of the current token.
      var tail = /^\S*/.exec(rest)[0];
      rest = rest.slice(tail.length);
    }
    var insert = item.text || item.display || '';
    if (rest === '' || !/^\s/.test(rest)) insert += ' ';
    input.value = input.value.slice(0, start) + insert + rest.replace(/^\s+/, '');
    var pos = start + insert.length;
    input.setSelectionRange(pos, pos);
    closeSuggest();
    input.focus();
  }

  function renderSuggest(input, list, items) {
    list.textContent = '';
    if (!items || items.length === 0) {
      list.hidden = true;
      input.setAttribute('aria-expanded', 'false');
      return;
    }
    activeInput = input;
    activeList = list;
    activeIndex = -1;
    items.forEach(function (item, idx) {
      var li = document.createElement('li');
      li.setAttribute('role', 'option');
      li.setAttribute('data-index', String(idx));
      li.appendChild(el('span', 's-text', item.display || item.text || ''));
      if (item.description) li.appendChild(el('span', 's-desc', item.description));
      li.addEventListener('mousedown', function (ev) { ev.preventDefault(); pickSuggestion(input, item); });
      list.appendChild(li);
    });
    list._items = items;
    list.hidden = false;
    input.setAttribute('aria-expanded', 'true');
  }

  document.querySelectorAll('[data-suggest]').forEach(function (input) {
    var form = input.closest('form');
    var list = form ? form.querySelector('[data-suggest-list]') : null;
    if (!list) return;
    list.setAttribute('role', 'listbox');
    input.setAttribute('role', 'combobox');
    input.setAttribute('aria-autocomplete', 'list');
    input.setAttribute('aria-expanded', 'false');
    var requestSeq = 0;
    var fetchSuggestions = debounce(function () {
      var cursor = input.selectionStart == null ? input.value.length : input.selectionStart;
      var line = input.value;
      var seq = ++requestSeq;
      if (line.trim() === '') { closeSuggest(); return; }
      fetch('/api/complete?line=' + encodeURIComponent(line) + '&cursor=' + encodeURIComponent(cursor), { headers: { 'Accept': 'application/json' } })
        .then(function (r) { if (!r.ok) throw new Error('complete failed'); return r.json(); })
        .then(function (data) {
          if (seq !== requestSeq) return;
          var items = data.suggestions || [];
          // Only show suggestions when they complete the token under the cursor,
          // not when the line ends with whitespace after a complete command.
          if (items.length > 0) {
            var cursorNow = input.selectionStart == null ? input.value.length : input.selectionStart;
            if (input.value.slice(0, cursorNow).trim() !== '' ||
                items.some(function (it) { return it.append !== ''; })) {
              renderSuggest(input, list, items);
              return;
            }
          }
          if (activeInput === input) closeSuggest();
        })
        .catch(function () { if (activeInput === input) closeSuggest(); });
    }, 90);

    input.addEventListener('input', fetchSuggestions);
    input.addEventListener('click', fetchSuggestions);
    input.addEventListener('keydown', function (ev) {
      if (ev.key === 'Escape') { closeSuggest(); return; }
      if (!activeList || activeList.hidden) return;
      var items = activeList._items || [];
      if (items.length === 0) return;
      if (ev.key === 'ArrowDown') {
        ev.preventDefault();
        activeIndex = (activeIndex + 1) % items.length;
        highlight(activeList, activeIndex);
      } else if (ev.key === 'ArrowUp') {
        ev.preventDefault();
        activeIndex = (activeIndex - 1 + items.length) % items.length;
        highlight(activeList, activeIndex);
      } else if (ev.key === 'Tab' || (ev.key === 'Enter' && activeIndex >= 0)) {
        ev.preventDefault();
        pickSuggestion(input, items[activeIndex >= 0 ? activeIndex : 0]);
      } else if (ev.key === 'Enter') {
        closeSuggest();
      }
    });
    input.addEventListener('blur', function () {
      setTimeout(function () { if (activeInput === input) closeSuggest(); }, 120);
    });
  });

  // Tabbed quick-install platform switcher (macOS/Linux vs Windows).
  document.querySelectorAll('[data-os-switcher]').forEach(function (root) {
    var tabs = Array.prototype.slice.call(root.querySelectorAll('[data-os-tab]'));
    var panels = Array.prototype.slice.call(root.querySelectorAll('[data-os-panel]'));
    if (tabs.length === 0 || panels.length === 0) return;

    function activate(key) {
      tabs.forEach(function (tab) {
        var on = tab.getAttribute('data-os-tab') === key;
        tab.classList.toggle('active', on);
        tab.setAttribute('aria-selected', on ? 'true' : 'false');
        tab.setAttribute('tabindex', on ? '0' : '-1');
      });
      panels.forEach(function (panel) {
        panel.hidden = panel.getAttribute('data-os-panel') !== key;
      });
    }

    tabs.forEach(function (tab, idx) {
      tab.addEventListener('click', function () {
        activate(tab.getAttribute('data-os-tab'));
      });
      tab.addEventListener('keydown', function (ev) {
        if (ev.key !== 'ArrowRight' && ev.key !== 'ArrowLeft') return;
        ev.preventDefault();
        var next = ev.key === 'ArrowRight' ? (idx + 1) % tabs.length : (idx - 1 + tabs.length) % tabs.length;
        tabs[next].focus();
        activate(tabs[next].getAttribute('data-os-tab'));
      });
    });

    var isWin = /Windows/i.test(navigator.userAgent || '');
    activate(isWin ? 'win' : 'unix');
  });

  // Theme switcher in the footer (light, dark, system). Defaults to dark
  // when nothing is stored; persists in localStorage when available.
  var themeRoot = document.documentElement;
  var themeSwitches = document.querySelectorAll('[data-theme-switch]');
  function applyTheme(mode) {
    if (mode !== 'light' && mode !== 'dark' && mode !== 'system') mode = 'dark';
    themeRoot.setAttribute('data-theme', mode);
    themeSwitches.forEach(function (group) {
      group.querySelectorAll('[data-theme-set]').forEach(function (btn) {
        var on = btn.getAttribute('data-theme-set') === mode;
        btn.classList.toggle('active', on);
        btn.setAttribute('aria-pressed', on ? 'true' : 'false');
      });
    });
  }
  if (themeSwitches.length > 0) {
    var savedTheme = 'dark';
    try { savedTheme = window.localStorage.getItem('spellweb-theme') || 'dark'; } catch (err) {}
    applyTheme(savedTheme);
    themeSwitches.forEach(function (group) {
      group.hidden = false;
      group.querySelectorAll('[data-theme-set]').forEach(function (btn) {
        btn.addEventListener('click', function () {
          var mode = btn.getAttribute('data-theme-set') || 'dark';
          applyTheme(mode);
          try { window.localStorage.setItem('spellweb-theme', mode); } catch (err) {}
        });
      });
    });
  }

  // Close the mobile navigation drawer when clicking outside it or pressing Escape.
  var navDrawer = document.querySelector('.nav-drawer');
  if (navDrawer) {
    document.addEventListener('click', function (ev) {
      if (navDrawer.open && !navDrawer.contains(ev.target)) {
        navDrawer.open = false;
      }
    });
    document.addEventListener('keydown', function (ev) {
      if (ev.key === 'Escape' && navDrawer.open) {
        navDrawer.open = false;
      }
    });
  }

  // --- Static Cloudflare Pages hydration --------------------------------
  function clearNode(node) {
    while (node.firstChild) node.removeChild(node.firstChild);
  }

  function textNode(text) {
    return document.createTextNode(text == null ? '' : String(text));
  }

  function getJSON(url) {
    return fetch(url, { headers: { 'Accept': 'application/json' } }).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (body) {
        if (!r.ok) {
          var err = new Error(body.error || ('HTTP ' + r.status));
          err.status = r.status;
          throw err;
        }
        return body;
      });
    });
  }

  function commandLine(toolName, path) {
    if (!path || path.length === 0) return toolName;
    return toolName + ' ' + path.join(' ');
  }

  function isBoolFlagType(t) {
    var v = (t || '').trim().toLowerCase();
    return v === '' || v === 'bool' || v === 'boolean';
  }

  function flagToken(f) {
    var prefix = (f.single_dash || (f.name && f.name.length === 1)) ? '-' : '--';
    return prefix + (f.name || '');
  }

  function flagDisplay(f) {
    var tok = flagToken(f);
    if (isBoolFlagType(f.type)) return tok;
    return tok + ' <' + (f.type || 'value') + '>';
  }

  function truncateText(s, n) {
    s = String(s || '');
    if (n <= 0 || s.length <= n) return s;
    if (n < 4) return s.slice(0, n);
    return s.slice(0, n - 3).replace(/\s+$/, '') + '...';
  }

  function hasRiskHints(entry) {
    return !!(entry && entry.risk_hints && entry.risk_hints.length > 0);
  }

  function showPageError(message) {
    if (!mainEl) return;
    clearNode(mainEl);
    var section = el('section', 'page-head');
    section.setAttribute('role', 'alert');
    section.appendChild(el('h1', null, 'Something went wrong'));
    section.appendChild(el('p', 'lede', message));
    var p = el('p');
    var homeLink = el('a', null, 'Back to home');
    homeLink.href = '/';
    p.appendChild(homeLink);
    p.appendChild(textNode(' '));
    p.appendChild(el('span', 'muted', 'or'));
    p.appendChild(textNode(' '));
    var toolsLink = el('a', null, 'browse tools');
    toolsLink.href = '/tools';
    p.appendChild(toolsLink);
    section.appendChild(p);
    mainEl.appendChild(section);
  }

  function renderToolsPage() {
    document.title = 'spell - tools';
    return getJSON('/api/tools').then(function (data) {
      if (!mainEl) return;
      var tools = data.tools || [];
      clearNode(mainEl);
      var head = el('section', 'page-head');
      head.appendChild(el('h1', null, 'Tools'));
      head.appendChild(el('p', 'lede', 'Installed tools. Open one to browse commands and flags.'));
      mainEl.appendChild(head);
      if (tools.length === 0) {
        mainEl.appendChild(el('p', 'empty', 'No tools are installed on this server yet.'));
        return;
      }
      var grid = el('div', 'tool-grid');
      tools.forEach(function (t) {
        var name = t.name || t.tool || '';
        var id = t.tool || name;
        var card = el('a', 'tool-card');
        card.href = '/tools/' + encodeURIComponent(id);
        var headRow = el('div', 'tool-card-head');
        headRow.appendChild(el('span', 'tool-name', name));
        if (name !== id) headRow.appendChild(el('span', 'tool-alias', id));
        var count = t.entries || 0;
        headRow.appendChild(el('span', 'tool-count', count === 1 ? '1 command' : count + ' commands'));
        card.appendChild(headRow);
        card.appendChild(el('p', 'tool-summary', t.summary || ''));
        var meta = el('div', 'tool-meta');
        if (t.version) meta.appendChild(el('span', null, 'version ' + t.version));
        if (t.aliases && t.aliases.length) meta.appendChild(el('span', null, 'aliases: ' + t.aliases.join(', ')));
        card.appendChild(meta);
        grid.appendChild(card);
      });
      mainEl.appendChild(grid);
    }).catch(function () {
      showPageError('The spellbook is unavailable right now.');
    });
  }

  function entryMatches(e, toolName, needle) {
    if (commandLine(toolName, e.path || []).toLowerCase().indexOf(needle) !== -1) return true;
    if ((e.summary || '').toLowerCase().indexOf(needle) !== -1) return true;
    if ((e.explanation || '').toLowerCase().indexOf(needle) !== -1) return true;
    var flags = e.flags || [];
    for (var i = 0; i < flags.length; i++) {
      if ((flags[i].name || '').toLowerCase().indexOf(needle) !== -1) return true;
      if ((flags[i].description || '').toLowerCase().indexOf(needle) !== -1) return true;
    }
    var args = e.args || [];
    for (var j = 0; j < args.length; j++) {
      if ((args[j].name || '').toLowerCase().indexOf(needle) !== -1) return true;
      if ((args[j].description || '').toLowerCase().indexOf(needle) !== -1) return true;
    }
    return false;
  }

  function toolHref(id, filter, group, page) {
    var qs = new URLSearchParams();
    if (filter) qs.set('q', filter);
    if (group) qs.set('group', group);
    if (page && page > 1) qs.set('page', String(page));
    var s = qs.toString();
    return '/tools/' + encodeURIComponent(id) + (s ? '?' + s : '');
  }

  function renderToolPage(toolID) {
    var params = new URLSearchParams(window.location.search);
    var filter = (params.get('q') || '').trim();
    var group = (params.get('group') || '').trim();
    var requestedPage = parseInt(params.get('page') || '1', 10);
    if (!(requestedPage >= 1)) requestedPage = 1;
    return getJSON('/api/tool/' + encodeURIComponent(toolID)).then(function (detail) {
      if (!mainEl) return;
      var tool = detail.tool || {};
      var id = tool.tool || toolID;
      var displayName = tool.name || tool.tool || toolID;
      var entries = detail.entries || [];
      var groups = detail.groups || [];
      var needle = filter.toLowerCase();
      var matched = [];
      entries.forEach(function (e) {
        if (group) {
          var groupName = (e.path && e.path.length) ? e.path[0] : '';
          if (groupName !== group) return;
        }
        if (needle && !entryMatches(e, displayName, needle)) return;
        matched.push(e);
      });
      var total = entries.length;
      var totalMatch = matched.length;
      var pages = Math.max(1, Math.ceil(totalMatch / 60));
      var page = requestedPage > pages ? pages : requestedPage;
      var start = (page - 1) * 60;
      var shown = matched.slice(start, start + 60);

      document.title = 'spell - ' + displayName;
      clearNode(mainEl);

      var head = el('section', 'page-head');
      var crumbs = el('p', 'crumbs');
      var back = el('a', null, 'Tools');
      back.href = '/tools';
      crumbs.appendChild(back);
      crumbs.appendChild(textNode(' / ' + displayName));
      head.appendChild(crumbs);
      var h1 = el('h1', null, displayName);
      if (displayName !== id) {
        h1.appendChild(textNode(' '));
        h1.appendChild(el('span', 'muted', id));
      }
      head.appendChild(h1);
      head.appendChild(el('p', 'lede', tool.summary || ''));
      var meta = el('div', 'tool-meta');
      if (tool.version) meta.appendChild(el('span', null, 'version ' + tool.version));
      if (tool.aliases && tool.aliases.length) meta.appendChild(el('span', null, 'aliases: ' + tool.aliases.join(', ')));
      meta.appendChild(el('span', null, total === 1 ? '1 command' : total + ' commands'));
      if (filter || group) meta.appendChild(el('span', null, totalMatch + ' matching'));
      head.appendChild(meta);
      mainEl.appendChild(head);

      var form = el('form', 'tool-filter');
      form.action = '/tools/' + encodeURIComponent(id);
      form.method = 'get';
      form.setAttribute('role', 'search');
      var input = el('input');
      input.type = 'search';
      input.name = 'q';
      input.value = filter;
      input.placeholder = 'Filter ' + displayName + ' commands and flags';
      input.setAttribute('aria-label', 'Filter commands');
      input.autocomplete = 'off';
      input.spellcheck = false;
      form.appendChild(input);
      if (group) {
        var hidden = el('input');
        hidden.type = 'hidden';
        hidden.name = 'group';
        hidden.value = group;
        form.appendChild(hidden);
      }
      var submit = el('button', null, 'Filter');
      submit.type = 'submit';
      form.appendChild(submit);
      if (filter || group) {
        var clear = el('a', 'button-link', 'Clear');
        clear.href = '/tools/' + encodeURIComponent(id);
        form.appendChild(clear);
      }
      mainEl.appendChild(form);

      if (groups.length) {
        var details = el('details', 'group-drawer');
        if (group) details.open = true;
        details.appendChild(el('summary', null, 'Filter by command group (' + groups.length + ')'));
        var nav = el('nav', 'group-chips');
        nav.setAttribute('aria-label', 'Filter by group');
        var all = el('a', null, 'All (' + total + ')');
        all.href = toolHref(id, filter, '', 1);
        if (!group) {
          all.className = 'active';
          all.setAttribute('aria-current', 'page');
        }
        nav.appendChild(all);
        groups.forEach(function (g) {
          if (!g.name) return;
          var a = el('a', null, g.name + ' (' + g.count + ')');
          a.href = toolHref(id, filter, g.name, 1);
          if (group === g.name) {
            a.className = 'active';
            a.setAttribute('aria-current', 'page');
          }
          nav.appendChild(a);
        });
        details.appendChild(nav);
        mainEl.appendChild(details);
      }

      if (totalMatch === 0) {
        var msg = 'No commands or flags match ' + (filter ? '"' + filter + '"' : 'this filter') + '.';
        mainEl.appendChild(el('p', 'empty', msg));
        return;
      }

      var countText = (filter || group)
        ? 'Showing ' + shown.length + ' of ' + totalMatch + ' matching (' + total + ' total).'
        : 'Showing ' + shown.length + ' of ' + total + '.';
      mainEl.appendChild(el('p', 'result-count', countText));

      var list = el('div', 'command-list');
      shown.forEach(function (e) {
        var article = el('article', 'command-row');
        var h3 = el('h3');
        var link = el('a');
        link.href = '/command/' + encodeURIComponent(e.id || '');
        link.appendChild(el('code', null, commandLine(displayName, e.path || [])));
        h3.appendChild(link);
        article.appendChild(h3);
        article.appendChild(el('p', null, e.summary || ''));
        var rowMeta = el('div', 'command-row-meta');
        var flags = e.flags || [];
        var args = e.args || [];
        var examples = e.examples || [];
        if (flags.length) rowMeta.appendChild(el('span', null, flags.length === 1 ? '1 flag' : flags.length + ' flags'));
        if (args.length) rowMeta.appendChild(el('span', null, args.length === 1 ? '1 arg' : args.length + ' args'));
        if (examples.length) rowMeta.appendChild(el('span', null, examples.length === 1 ? '1 example' : examples.length + ' examples'));
        if (hasRiskHints(e)) rowMeta.appendChild(el('span', 'badge badge-danger', 'destructive'));
        article.appendChild(rowMeta);
        if (flags.length) {
          var flagDetails = el('details', 'inline-flags');
          flagDetails.appendChild(el('summary', null, 'Flags'));
          var ul = el('ul');
          flags.forEach(function (f) {
            var li = el('li');
            li.appendChild(el('code', null, flagDisplay(f)));
            if (f.short) {
              li.appendChild(textNode(' ('));
              li.appendChild(el('code', null, '-' + f.short));
              li.appendChild(textNode(')'));
            }
            li.appendChild(textNode(' ' + truncateText(f.description, 160)));
            ul.appendChild(li);
          });
          flagDetails.appendChild(ul);
          article.appendChild(flagDetails);
        }
        list.appendChild(article);
      });
      mainEl.appendChild(list);

      if (pages > 1) {
        var pager = el('nav', 'pager');
        pager.setAttribute('aria-label', 'Pagination');
        if (page > 1) {
          var prev = el('a', null, 'Previous');
          prev.href = toolHref(id, filter, group, page - 1);
          prev.rel = 'prev';
          prev.setAttribute('aria-label', 'Previous page');
          pager.appendChild(prev);
        }
        var cur = el('span', null, 'Page ' + page + ' of ' + pages);
        cur.setAttribute('aria-current', 'page');
        pager.appendChild(cur);
        if (page < pages) {
          var next = el('a', null, 'Next');
          next.href = toolHref(id, filter, group, page + 1);
          next.rel = 'next';
          next.setAttribute('aria-label', 'Next page');
          pager.appendChild(next);
        }
        mainEl.appendChild(pager);
      }
    }).catch(function (err) {
      showPageError(err && err.status === 404 ? 'That tool is not installed on this server.' : 'The spellbook is unavailable right now.');
    });
  }

  function renderCommandPage(entryID) {
    return getJSON('/api/command/' + encodeURIComponent(entryID)).then(function (entry) {
      var toolID = entry.tool || entryID.split(':')[0] || '';
      return getJSON('/api/tool/' + encodeURIComponent(toolID)).then(function (detail) {
        return { entry: entry, detail: detail };
      }, function () {
        return { entry: entry, detail: null };
      });
    }).then(function (result) {
      renderCommandView(result.entry, result.detail);
    }).catch(function (err) {
      showPageError(err && err.status === 404 ? 'That command is not in the spellbook.' : 'The spellbook is unavailable right now.');
    });
  }

  function renderCommandView(entry, detail) {
    if (!mainEl) return;
    var tool = (detail && detail.tool) ? detail.tool : { tool: entry.tool || '', name: entry.tool_name || entry.tool || '' };
    var toolID = tool.tool || entry.tool || '';
    var toolName = entry.tool_name || tool.name || tool.tool || toolID;
    var path = entry.path || [];
    var flags = entry.flags || [];
    var args = entry.args || [];
    var examples = entry.examples || [];
    var usage = entry.usage || [];
    var related = [];
    if (detail && detail.entries) {
      var byID = {};
      detail.entries.forEach(function (e) { byID[e.id] = e; });
      (entry.related || []).forEach(function (relID) {
        if (byID[relID]) related.push({ entry: byID[relID], toolName: toolName });
      });
    }

    document.title = 'spell - ' + commandLine(toolName, path);
    clearNode(mainEl);

    var head = el('section', 'page-head');
    var crumbs = el('p', 'crumbs');
    var toolsLink = el('a', null, 'Tools');
    toolsLink.href = '/tools';
    crumbs.appendChild(toolsLink);
    crumbs.appendChild(textNode(' / '));
    var toolLink = el('a', null, toolName);
    toolLink.href = '/tools/' + encodeURIComponent(toolID);
    crumbs.appendChild(toolLink);
    crumbs.appendChild(textNode(' / ' + (path.length ? path.join(' ') : 'root')));
    head.appendChild(crumbs);

    var titleRow = el('div', 'command-title-row');
    var h1 = el('h1');
    var titleCode = el('code', 'command-title', commandLine(toolName, path));
    titleCode.id = 'command-title';
    h1.appendChild(titleCode);
    titleRow.appendChild(h1);
    var copyButton = el('button', 'copy-button', 'Copy command');
    copyButton.type = 'button';
    copyButton.setAttribute('data-copy-target', '#command-title');
    copyButton.hidden = true;
    titleRow.appendChild(copyButton);
    head.appendChild(titleRow);
    head.appendChild(el('p', 'lede', entry.summary || ''));

    var meta = el('div', 'tool-meta');
    var toolBadge = el('span', 'badge badge-tool');
    var badgeLink = el('a', null, toolName);
    badgeLink.href = '/tools/' + encodeURIComponent(toolID);
    toolBadge.appendChild(badgeLink);
    meta.appendChild(toolBadge);
    if (hasRiskHints(entry)) meta.appendChild(el('span', 'badge badge-danger', 'destructive'));
    head.appendChild(meta);
    if (entry.synopsis) {
      var syn = el('p', 'command-synopsis');
      syn.appendChild(el('code', null, entry.synopsis));
      head.appendChild(syn);
    }
    mainEl.appendChild(head);

    var anatomy = el('div', 'anatomy');

    var anatomySection = el('section', 'anatomy-block');
    anatomySection.appendChild(el('h2', null, 'Anatomy'));
    var anatomyCommand = el('p', 'anatomy-command');
    anatomyCommand.appendChild(el('span', 'tok tok-tool', toolName));
    path.forEach(function (part) {
      anatomyCommand.appendChild(textNode(' '));
      anatomyCommand.appendChild(el('span', 'tok tok-sub', part));
    });
    anatomySection.appendChild(anatomyCommand);
    var legend = el('dl', 'anatomy-legend');
    function addLegend(label, cls, ddNodes) {
      var dt = el('dt');
      dt.appendChild(el('span', 'tok ' + cls, label));
      var dd = el('dd');
      ddNodes.forEach(function (n) { dd.appendChild(n); });
      legend.appendChild(dt);
      legend.appendChild(dd);
    }
    var toolDD = [el('code', null, toolName)];
    if (tool.aliases && tool.aliases.length) toolDD.push(textNode(' (aliases: ' + tool.aliases.join(', ') + ')'));
    addLegend('tool', 'tok-tool', toolDD);
    if (path.length) addLegend('command', 'tok-sub', [textNode(path.join(' '))]);
    if (flags.length) addLegend(flags.length === 1 ? 'flag' : 'flags', 'tok-flag', [textNode(String(flags.length) + ' ' + (flags.length === 1 ? 'flag' : 'flags'))]);
    if (args.length) addLegend(args.length === 1 ? 'arg' : 'args', 'tok-arg', [textNode(String(args.length) + ' ' + (args.length === 1 ? 'argument' : 'arguments'))]);
    anatomySection.appendChild(legend);
    if (usage.length) {
      anatomySection.appendChild(el('h3', null, 'Usage'));
      var usagePre = el('pre', 'usage', usage.join('\n') + '\n');
      anatomySection.appendChild(usagePre);
    }
    anatomy.appendChild(anatomySection);

    if (entry.explanation) {
      var about = el('section', 'anatomy-block');
      about.appendChild(el('h2', null, 'About'));
      about.appendChild(el('p', 'explanation', entry.explanation));
      anatomy.appendChild(about);
    }

    if (args.length) {
      var argsSection = el('section', 'anatomy-block');
      var argsTitle = el('h2', null, 'Arguments ');
      argsTitle.appendChild(el('span', 'count', String(args.length)));
      argsSection.appendChild(argsTitle);
      var argsWrap = el('div', 'table-wrap');
      var argsTable = el('table');
      var argsHead = el('thead');
      var argsHeadRow = el('tr');
      ['Name', 'Type', 'Required', 'Description'].forEach(function (label) {
        var th = el('th', null, label);
        th.scope = 'col';
        argsHeadRow.appendChild(th);
      });
      argsHead.appendChild(argsHeadRow);
      argsTable.appendChild(argsHead);
      var argsBody = el('tbody');
      args.forEach(function (a) {
        var tr = el('tr');
        var tdName = el('td');
        tdName.setAttribute('data-label', 'Name');
        tdName.appendChild(el('code', null, (a.name || '') + (a.variadic ? '...' : '')));
        tr.appendChild(tdName);
        var tdType = el('td');
        tdType.setAttribute('data-label', 'Type');
        if (a.type) tdType.textContent = a.type;
        else tdType.appendChild(el('span', 'muted', 'value'));
        tr.appendChild(tdType);
        var tdReq = el('td');
        tdReq.setAttribute('data-label', 'Required');
        if (a.required) tdReq.textContent = 'yes';
        else tdReq.appendChild(el('span', 'muted', 'no'));
        tr.appendChild(tdReq);
        var tdDesc = el('td');
        tdDesc.setAttribute('data-label', 'Description');
        tdDesc.appendChild(textNode(a.description || ''));
        if (a.default) {
          tdDesc.appendChild(textNode(' '));
          tdDesc.appendChild(el('span', 'muted', '(default: ' + a.default + ')'));
        }
        tr.appendChild(tdDesc);
        argsBody.appendChild(tr);
      });
      argsTable.appendChild(argsBody);
      argsWrap.appendChild(argsTable);
      argsSection.appendChild(argsWrap);
      anatomy.appendChild(argsSection);
    }

    if (flags.length) {
      var flagsSection = el('section', 'anatomy-block');
      var flagsTitle = el('h2', null, 'Flags ');
      flagsTitle.appendChild(el('span', 'count', String(flags.length)));
      flagsSection.appendChild(flagsTitle);
      var filterInput = el('input', 'flag-filter');
      filterInput.type = 'search';
      filterInput.placeholder = 'Filter flags by name or description';
      filterInput.setAttribute('aria-label', 'Filter flags');
      filterInput.setAttribute('data-filter-target', '#flag-table');
      flagsSection.appendChild(filterInput);
      var flagsWrap = el('div', 'table-wrap');
      flagsWrap.id = 'flag-table';
      var flagsTable = el('table');
      var flagsHead = el('thead');
      var flagsHeadRow = el('tr');
      ['Flag', 'Short', 'Type', 'Description'].forEach(function (label) {
        var th = el('th', null, label);
        th.scope = 'col';
        flagsHeadRow.appendChild(th);
      });
      flagsHead.appendChild(flagsHeadRow);
      flagsTable.appendChild(flagsHead);
      var flagsBody = el('tbody');
      flags.forEach(function (f) {
        var tr = el('tr');
        tr.setAttribute('data-filter-row', '');
        tr.id = 'flag-' + (f.name || '');
        var tdFlag = el('td');
        tdFlag.setAttribute('data-label', 'Flag');
        var anchor = el('a', 'flag-anchor', '#');
        anchor.href = '#flag-' + (f.name || '');
        anchor.setAttribute('aria-label', 'Permalink to flag ' + flagToken(f));
        tdFlag.appendChild(anchor);
        tdFlag.appendChild(textNode(' '));
        tdFlag.appendChild(el('code', null, flagToken(f)));
        if (f.global) {
          tdFlag.appendChild(textNode(' '));
          tdFlag.appendChild(el('span', 'badge', 'global'));
        }
        if (f.required) {
          tdFlag.appendChild(textNode(' '));
          tdFlag.appendChild(el('span', 'badge badge-danger', 'required'));
        }
        tr.appendChild(tdFlag);
        var tdShort = el('td');
        tdShort.setAttribute('data-label', 'Short');
        if (f.short) tdShort.appendChild(el('code', null, '-' + f.short));
        else tdShort.appendChild(el('span', 'muted', '-'));
        tr.appendChild(tdShort);
        var tdType = el('td');
        tdType.setAttribute('data-label', 'Type');
        if (f.type) tdType.textContent = f.type;
        else tdType.appendChild(el('span', 'muted', 'bool'));
        if (f.repeatable) {
          tdType.appendChild(textNode(' '));
          tdType.appendChild(el('span', 'muted', '(repeatable)'));
        }
        tr.appendChild(tdType);
        var tdDesc = el('td');
        tdDesc.setAttribute('data-label', 'Description');
        tdDesc.appendChild(textNode(f.description || ''));
        if (f.default) {
          tdDesc.appendChild(textNode(' '));
          tdDesc.appendChild(el('span', 'muted', '(default: ' + f.default + ')'));
        }
        tr.appendChild(tdDesc);
        flagsBody.appendChild(tr);
      });
      flagsTable.appendChild(flagsBody);
      flagsWrap.appendChild(flagsTable);
      flagsSection.appendChild(flagsWrap);
      anatomy.appendChild(flagsSection);
    }

    if (examples.length) {
      var examplesSection = el('section', 'anatomy-block');
      examplesSection.appendChild(el('h2', null, 'Examples'));
      examples.forEach(function (ex) {
        var figure = el('figure', 'example');
        if (ex.description) figure.appendChild(el('figcaption', null, ex.description));
        var pre = el('pre');
        pre.appendChild(el('code', null, ex.command || ''));
        figure.appendChild(pre);
        examplesSection.appendChild(figure);
      });
      anatomy.appendChild(examplesSection);
    }

    if (related.length) {
      var relatedSection = el('section', 'anatomy-block');
      relatedSection.appendChild(el('h2', null, 'Related commands'));
      var relList = el('ul', 'related-list');
      related.forEach(function (rel) {
        var li = el('li');
        var link = el('a');
        link.href = '/command/' + encodeURIComponent(rel.entry.id || '');
        link.appendChild(el('code', null, commandLine(rel.entry, rel.toolName)));
        li.appendChild(link);
        li.appendChild(textNode(' '));
        li.appendChild(el('span', null, rel.entry.summary || ''));
        relList.appendChild(li);
      });
      relatedSection.appendChild(relList);
      anatomy.appendChild(relatedSection);
    }

    if (entry.source_ref) {
      var sourceSection = el('section', 'anatomy-block');
      sourceSection.appendChild(el('h2', null, 'Source'));
      var sourceP = el('p', 'source-ref');
      sourceP.appendChild(textNode(entry.source_ref));
      if (tool.source_ref) sourceP.appendChild(textNode(' from ' + tool.source_ref));
      if (tool.version) sourceP.appendChild(textNode(' (' + tool.version + ')'));
      sourceP.appendChild(textNode(' '));
      sourceP.appendChild(el('span', 'muted', 'entry ' + (entry.id || '')));
      sourceSection.appendChild(sourceP);
      anatomy.appendChild(sourceSection);
    }

    mainEl.appendChild(anatomy);
    wireCopyButtons(mainEl);
    wireFlagFilters(mainEl);
  }

  function hydrateStaticPages() {
    if (!staticFrontend) return;
    var pathname = window.location.pathname.replace(/\/+$/, '') || '/';
    if (pathname === '/tools') {
      renderToolsPage();
    } else if (pathname.indexOf('/tools/') === 0) {
      var toolID = '';
      try { toolID = decodeURIComponent(pathname.slice('/tools/'.length)); } catch (err) { toolID = ''; }
      if (toolID) renderToolPage(toolID);
      else showPageError('That tool is not installed on this server.');
    } else if (pathname.indexOf('/command/') === 0) {
      var entryID = '';
      try { entryID = decodeURIComponent(pathname.slice('/command/'.length)); } catch (err) { entryID = ''; }
      if (entryID) renderCommandPage(entryID);
      else showPageError('That command is not in the spellbook.');
    }
  }

  hydrateStaticPages();

  // Press '/' outside form fields to focus the primary ask/search input.
  document.addEventListener('keydown', function (ev) {
    if (ev.key !== '/' || ev.ctrlKey || ev.metaKey || ev.altKey) return;
    var target = ev.target;
    if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.tagName === 'SELECT' || target.isContentEditable)) {
      return;
    }
    var askInput = document.querySelector('input[data-suggest]');
    if (!askInput) return;
    ev.preventDefault();
    askInput.focus();
  });
})();
