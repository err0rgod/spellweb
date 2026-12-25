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

  // Copy buttons declared in server-rendered markup via data-copy-target.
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

  // Search fallback: when cast is disabled, the ask box submits through
  // GET /api/search?limit=20 and renders ranked links without a page load.
  var searchForm = document.querySelector('[data-search-form]');
  var resultsEl = document.querySelector('[data-results]');
  var resultList = document.querySelector('[data-result-list]');
  var resultEmpty = document.querySelector('[data-result-empty]');
  var resultLoading = document.querySelector('[data-result-loading]');
  var searchSeq = 0;
  var lastSearchQuery = '';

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

  if (searchForm) {
    searchForm.addEventListener('submit', function (ev) {
      ev.preventDefault();
      var input = searchForm.querySelector('input[name="q"]');
      if (input) runSearch(input.value);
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

  // Cast ask box: when the server enables cast, submitting the same box asks
  // the grounded cast agent through POST /api/cast and renders validated
  // command steps with copy buttons and warnings.
  var castForm = document.querySelector('[data-cast-form]');
  if (castForm) {
    castForm.addEventListener('submit', function (ev) {
      ev.preventDefault();
      var input = castForm.querySelector('input[name="q"]');
      var out = document.querySelector('[data-cast-result]');
      if (!input || !out) return;
      var goal = input.value.trim();
      if (!goal) return;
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
        })
        .catch(function (err) {
          out.textContent = '';
          out.appendChild(el('p', 'note', 'Cast failed: ' + err.message));
        });
    });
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

  // Cycle the ask input placeholder with a typing and backspacing effect.
  // The animation pauses while the field is focused or has content, and is
  // disabled for users who prefer reduced motion.
  var placeholderGoals = [
    'undo last commit',
    'purge cloudflare cache',
    'create a github issue and open a pull request',
    'restart a docker container',
    'copy a file to s3',
    'list running ec2 instances',
    'roll back a kubernetes deployment',
    'create a git branch and push it',
    'attach an elastic ip to an ec2 instance',
    'list terraform workspaces',
    'view recent github workflow runs',
    'delete a local docker image'
  ];
  var preferReducedMotion = false;
  try {
    preferReducedMotion = !!(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches);
  } catch (err) {
    preferReducedMotion = false;
  }
  document.querySelectorAll('input[data-suggest]').forEach(function (input) {
    if (preferReducedMotion) {
      input.placeholder = placeholderGoals[0];
      return;
    }
    var goalIndex = 0;
    var charIndex = 0;
    var deleting = false;
    var timer = null;

    function idle() { return document.activeElement !== input && input.value === ''; }
    function schedule(delay) {
      if (timer) clearTimeout(timer);
      timer = setTimeout(tick, delay);
    }
    function stop() {
      if (timer) { clearTimeout(timer); timer = null; }
      input.placeholder = placeholderGoals[goalIndex];
    }
    function tick() {
      timer = null;
      if (!idle() || document.hidden) { schedule(350); return; }
      var goal = placeholderGoals[goalIndex];
      if (!deleting) {
        charIndex++;
        input.placeholder = goal.slice(0, charIndex);
        if (charIndex >= goal.length) {
          deleting = true;
          schedule(1600);
          return;
        }
        schedule(45 + Math.floor(Math.random() * 50));
      } else {
        charIndex--;
        input.placeholder = goal.slice(0, Math.max(0, charIndex));
        if (charIndex <= 0) {
          deleting = false;
          charIndex = 0;
          goalIndex = (goalIndex + 1) % placeholderGoals.length;
          schedule(350);
          return;
        }
        schedule(24 + Math.floor(Math.random() * 20));
      }
    }

    input.placeholder = '';
    schedule(550);
    input.addEventListener('focus', stop);
    input.addEventListener('blur', function () {
      if (input.value !== '') return;
      charIndex = 0;
      deleting = false;
      input.placeholder = '';
      schedule(500);
    });
    document.addEventListener('visibilitychange', function () {
      if (!document.hidden && idle() && !timer) schedule(250);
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

  // Tabbed terminal recordings stage on the home page.
  document.querySelectorAll('[data-demo-stage]').forEach(function (stage) {
    var tabs = Array.prototype.slice.call(stage.querySelectorAll('[data-demo-tab]'));
    var panels = Array.prototype.slice.call(stage.querySelectorAll('[data-demo-panel]'));
    if (tabs.length === 0 || panels.length === 0) return;

    function activate(key) {
      tabs.forEach(function (tab) {
        var on = tab.getAttribute('data-demo-tab') === key;
        tab.classList.toggle('active', on);
        tab.setAttribute('aria-selected', on ? 'true' : 'false');
        tab.setAttribute('tabindex', on ? '0' : '-1');
      });
      panels.forEach(function (panel) {
        var show = panel.getAttribute('data-demo-panel') === key;
        if (!show) {
          var video = panel.querySelector('video');
          if (video && !video.paused) {
            try { video.pause(); } catch (err) { /* ignore */ }
          }
        }
        panel.hidden = !show;
      });
    }

    tabs.forEach(function (tab, idx) {
      tab.addEventListener('click', function () {
        activate(tab.getAttribute('data-demo-tab'));
      });
      tab.addEventListener('keydown', function (ev) {
        var next = -1;
        if (ev.key === 'ArrowRight') next = (idx + 1) % tabs.length;
        else if (ev.key === 'ArrowLeft') next = (idx - 1 + tabs.length) % tabs.length;
        else if (ev.key === 'Home') next = 0;
        else if (ev.key === 'End') next = tabs.length - 1;
        if (next < 0) return;
        ev.preventDefault();
        tabs[next].focus();
        activate(tabs[next].getAttribute('data-demo-tab'));
      });
    });

    activate(tabs[0].getAttribute('data-demo-tab'));
  });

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
