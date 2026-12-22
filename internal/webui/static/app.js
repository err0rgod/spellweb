// Spellweb client script: fetches search results and token-aware completion
// from the server API and renders them with safe DOM APIs. No external calls.
(function () {
  'use strict';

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

  // Home page search: ask the server for results and render them.
  var resultsEl = document.querySelector('[data-results]');
  var resultList = document.querySelector('[data-result-list]');
  var resultEmpty = document.querySelector('[data-result-empty]');
  var initialQuery = resultsEl ? (resultsEl.getAttribute('data-query') || '') : '';

  function renderResults(hits) {
    if (!resultList) return;
    resultList.innerHTML = '';
    if (!hits || hits.length === 0) {
      if (resultEmpty) resultEmpty.hidden = false;
      return;
    }
    if (resultEmpty) resultEmpty.hidden = true;
    hits.forEach(function (h) {
      var li = document.createElement('li');
      var a = document.createElement('a');
      a.href = h.url || ('/command/' + encodeURIComponent(h.entry_id));
      a.innerHTML = '<span class="r-tool">' + esc(h.tool_name || h.tool) + '</span><span class="r-cmd">' + esc(h.command || h.entry_id) + '</span>';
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
    fetch('/api/search?limit=20&q=' + encodeURIComponent(query), { headers: { 'Accept': 'application/json' } })
      .then(function (r) { if (!r.ok) throw new Error('search failed'); return r.json(); })
      .then(function (data) { renderResults(data.hits || []); })
      .catch(function () {
        if (resultList) resultList.innerHTML = '';
        if (resultEmpty) { resultEmpty.textContent = 'Search is unavailable right now.'; resultEmpty.hidden = false; }
      });
  }

  if (resultsEl && initialQuery.trim() !== '') runSearch(initialQuery);

  // Token-aware completion for inputs marked with data-suggest.
  var activeInput = null;
  var activeList = null;
  var activeIndex = -1;

  function closeSuggest() {
    if (activeList) activeList.hidden = true;
    activeInput = null;
    activeList = null;
    activeIndex = -1;
  }

  function pickSuggestion(input, item) {
    var cursor = input.selectionStart == null ? input.value.length : input.selectionStart;
    var before = input.value.slice(0, cursor);
    var match = /(?:^|\s)(\S*)$/.exec(before);
    var prefix = match ? match[1] : '';
    var start = cursor - prefix.length;
    var rest = input.value.slice(cursor);
    if (rest.length > 0 && !/^\s/.test(rest)) {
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

  document.querySelectorAll('[data-suggest]').forEach(function (input) {
    var form = input.closest('form');
    var list = form ? form.querySelector('[data-suggest-list]') : null;
    if (!list) return;
    var requestSeq = 0;
    var fetchSuggestions = debounce(function () {
      var cursor = input.selectionStart == null ? input.value.length : input.selectionStart;
      var line = input.value;
      var seq = ++requestSeq;
      fetch('/api/complete?line=' + encodeURIComponent(line) + '&cursor=' + encodeURIComponent(cursor), { headers: { 'Accept': 'application/json' } })
        .then(function (r) { if (!r.ok) throw new Error('complete failed'); return r.json(); })
        .then(function (data) {
          if (seq !== requestSeq) return;
          var items = data.suggestions || [];
          if (items.length === 0) { if (activeInput === input) closeSuggest(); return; }
          list.innerHTML = '';
          activeInput = input;
          activeList = list;
          activeIndex = -1;
          list._items = items;
          items.forEach(function (item) {
            var li = document.createElement('li');
            li.innerHTML = '<span class="s-text">' + esc(item.display || item.text) + '</span>' +
              (item.description ? '<span class="s-desc">' + esc(item.description) + '</span>' : '');
            li.addEventListener('mousedown', function (ev) { ev.preventDefault(); pickSuggestion(input, item); });
            list.appendChild(li);
          });
          list.hidden = false;
        })
        .catch(function () { if (activeInput === input) closeSuggest(); });
    }, 90);

    input.addEventListener('input', fetchSuggestions);
    input.addEventListener('click', fetchSuggestions);
    input.addEventListener('keydown', function (ev) {
      if (ev.key === 'Escape') { closeSuggest(); return; }
      if (!activeList || activeList.hidden) return;
      var items = activeList._items || [];
      var children = activeList.children;
      if (ev.key === 'ArrowDown') {
        ev.preventDefault();
        activeIndex = (activeIndex + 1) % items.length;
      } else if (ev.key === 'ArrowUp') {
        ev.preventDefault();
        activeIndex = (activeIndex - 1 + items.length) % items.length;
      } else if (ev.key === 'Tab' || (ev.key === 'Enter' && activeIndex >= 0)) {
        if (items.length > 0) { ev.preventDefault(); pickSuggestion(input, items[activeIndex >= 0 ? activeIndex : 0]); }
        return;
      } else if (ev.key === 'Enter') {
        closeSuggest();
        return;
      }
      for (var i = 0; i < children.length; i++) children[i].classList.toggle('active', i === activeIndex);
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
            if (step.destructive) {
              var warn = document.createElement('div');
              warn.className = 'note';
              warn.textContent = 'Destructive command: review before running.';
              box.appendChild(warn);
            }
            out.appendChild(box);
          });
        })
        .catch(function (err) {
          out.textContent = 'Cast failed: ' + err.message;
        });
    });
  }
})();
