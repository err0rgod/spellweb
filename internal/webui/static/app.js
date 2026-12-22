// Spellweb client script: fetches search results and token-aware completion
// from the server API and renders them with safe DOM APIs. No external calls.
// Progressive enhancement only: every page works without JavaScript, and
// this file never assigns unescaped server strings to innerHTML.
(function () {
  'use strict';

  // esc escapes a value for safe insertion into an HTML string. Every dynamic
  // fragment passed to innerHTML below goes through this helper.
  function esc(text) {
    var div = document.createElement('div');
    div.textContent = text == null ? '' : String(text);
    return div.innerHTML;
  }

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

  // Home page search: ask the server for results and render them.
  var resultsEl = document.querySelector('[data-results]');
  var resultList = document.querySelector('[data-result-list]');
  var resultEmpty = document.querySelector('[data-result-empty]');
  var resultLoading = document.querySelector('[data-result-loading]');
  var initialQuery = resultsEl ? (resultsEl.getAttribute('data-query') || '') : '';
  var searchSeq = 0;

  function setResultsState(state) {
    if (resultLoading) resultLoading.hidden = state !== 'loading';
    if (resultEmpty) resultEmpty.hidden = state !== 'empty';
  }

  function renderResults(hits) {
    if (!resultList) return;
    resultList.innerHTML = '';
    if (!hits || hits.length === 0) {
      setResultsState('empty');
      return;
    }
    setResultsState('done');
    hits.forEach(function (h) {
      var li = document.createElement('li');
      var a = document.createElement('a');
      var fallback = '/command/' + encodeURIComponent(h.entry_id || '');
      a.href = safeHref(h.url, fallback);
      a.innerHTML = '<span class="r-tool">' + esc(h.tool_name || h.tool) + '</span>' +
        '<span class="r-cmd">' + esc(h.command || h.entry_id) + '</span>';
      var p = document.createElement('div');
      p.className = 'r-summary';
      p.textContent = h.summary || '';
      li.appendChild(a);
      li.appendChild(p);
      resultList.appendChild(li);
    });
  }

  function runSearch(query) {
    if (!resultsEl) return;
    query = (query || '').trim();
    if (!query) { resultsEl.hidden = true; return; }
    resultsEl.hidden = false;
    if (resultEmpty) resultEmpty.textContent = 'No commands matched that search. Try different words.';
    if (resultList) resultList.innerHTML = '';
    setResultsState('loading');
    var seq = ++searchSeq;
    fetch('/api/search?limit=20&q=' + encodeURIComponent(query), { headers: { 'Accept': 'application/json' } })
      .then(function (r) { if (!r.ok) throw new Error('search failed'); return r.json(); })
      .then(function (data) {
        if (seq !== searchSeq) return;
        renderResults(data.hits || []);
      })
      .catch(function () {
        if (seq !== searchSeq) return;
        if (resultList) resultList.innerHTML = '';
        if (resultEmpty) {
          resultEmpty.textContent = 'Search is unavailable right now.';
          resultEmpty.hidden = false;
        }
        if (resultLoading) resultLoading.hidden = true;
      });
  }

  if (resultsEl && initialQuery.trim() !== '') runSearch(initialQuery);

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
    list.innerHTML = '';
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
      li.innerHTML = '<span class="s-text">' + esc(item.display || item.text) + '</span>' +
        (item.description ? '<span class="s-desc">' + esc(item.description) + '</span>' : '');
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

  // Flag table filter on command pages.
  document.querySelectorAll('[data-filter-target]').forEach(function (input) {
    var target = document.querySelector(input.getAttribute('data-filter-target'));
    if (!target) return;
    var rows = Array.prototype.slice.call(target.querySelectorAll('[data-filter-row]'));
    input.addEventListener('input', function () {
      var needle = input.value.trim().toLowerCase();
      rows.forEach(function (row) {
        row.hidden = needle !== '' && row.textContent.toLowerCase().indexOf(needle) === -1;
      });
    });
  });

  // Copy-to-clipboard button on command pages (progressive enhancement).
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

  document.querySelectorAll('[data-copy-target]').forEach(function (button) {
    var target = document.querySelector(button.getAttribute('data-copy-target'));
    if (!target) return;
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

  // Cast form on the home page (enabled only when the server sets SPELLWEB_WEB_CAST=1).
  var castForm = document.querySelector('[data-cast-form]');
  if (castForm) {
    castForm.addEventListener('submit', function (ev) {
      ev.preventDefault();
      var input = castForm.querySelector('input[name="goal"]');
      var out = document.querySelector('[data-cast-result]');
      if (!input || !out) return;
      var goal = input.value.trim();
      if (!goal) return;
      out.hidden = false;
      out.textContent = 'Asking the cast agent...';
      fetch('/api/cast', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'Accept': 'application/json' },
        body: JSON.stringify({ goal: goal })
      })
        .then(function (r) { return r.json().then(function (body) { if (!r.ok) throw new Error(body.error || ('HTTP ' + r.status)); return body; }); })
        .then(function (data) {
          out.textContent = '';
          if (!data.proposals || data.proposals.length === 0) {
            var p = document.createElement('p');
            p.className = 'note';
            p.textContent = data.note || 'No command was proposed for this goal.';
            out.appendChild(p);
            return;
          }
          data.proposals.forEach(function (step) {
            var box = document.createElement('div');
            box.className = 'step' + (step.destructive ? ' destructive' : '');
            var argv = document.createElement('div');
            argv.className = 'argv';
            argv.textContent = '$ ' + (step.argv || []).join(' ');
            var why = document.createElement('div');
            why.textContent = step.explanation || '';
            box.appendChild(argv);
            box.appendChild(why);
            if (step.entry_id) {
              var link = document.createElement('a');
              link.href = '/command/' + encodeURIComponent(step.entry_id);
              link.textContent = 'Open command reference';
              box.appendChild(link);
            }
            if (step.destructive) {
              var warn = document.createElement('div');
              warn.className = 'note';
              warn.textContent = 'Destructive command: review before running.';
              box.appendChild(warn);
            }
            out.appendChild(box);
          });
          if (data.note) {
            var note = document.createElement('p');
            note.className = 'note';
            note.textContent = data.note;
            out.appendChild(note);
          }
        })
        .catch(function (err) {
          out.textContent = 'Cast failed: ' + err.message;
        });
    });
  }
})();
