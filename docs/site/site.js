// MHL site — theme, menu, syntax highlighting, copy buttons, tabs and table-of-contents tracking.
(function () {
  'use strict';
  var root = document.documentElement;

  function read(key) { try { return localStorage.getItem(key); } catch (e) { return null; } }
  function write(key, value) { try { localStorage.setItem(key, value); } catch (e) { /* storage unavailable */ } }

  // ---------- theme (the "mhl-theme" preference; each page's inline head script applies it before paint) ----------
  function setTheme(theme) {
    root.classList.toggle('dark', theme === 'dark');
    var btn = document.getElementById('theme-toggle');
    if (btn) btn.setAttribute('aria-label', theme === 'dark' ? 'Switch to light theme' : 'Switch to dark theme');
  }
  var saved = read('mhl-theme');
  setTheme(saved || (window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'));

  // ---------- highlighting ----------
  var KW = new Set(('agent router prompt skill schema memory tool extension pipeline workflow type enum test describe eval ' +
    'import export from as internal partial loop entry route step parallel merge spawn wait for in if else while try catch ' +
    'finally return var const mem input goto match break with ref self base on timeout concurrency collect any of max stage default limits').split(' '));
  var LIT = new Set(['true', 'false', 'null']);
  var FN = new Set(['log', 'fail', 'pause', 'complete', 'env', 'nameof', 'type_of', 'are_equal', 'are_not_equal', 'is_true',
    'is_false', 'is_null', 'not_null', 'greater_than', 'less_than', 'greater_than_or_equal', 'less_than_or_equal', 'includes',
    'incomplete', 'is_string', 'is_number', 'is_bool', 'is_array', 'is_object', 'is_enum']);
  var NS = new Set(['cmd', 'fs', 'git', 'http', 'json', 'time', 'dir', 'uuid', 'os', 'html']);
  var PRIMS = new Set(['string', 'number', 'bool', 'any', 'object']);

  function esc(s) { return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;'); }
  function span(cls, s) { return '<span class="' + cls + '">' + esc(s) + '</span>'; }

  function scanString(src, i) {
    var triple = src.startsWith('"""', i);
    var delim = triple ? '"""' : '"';
    var j = i + delim.length, start = i, out = '';
    while (j < src.length) {
      if (src[j] === '\\') { j += 2; continue; }
      if (src[j] === '$' && src[j + 1] === '{') {
        out += span('t-str', src.slice(start, j));
        var depth = 1, k = j + 2;
        while (k < src.length && depth > 0) {
          if (src[k] === '"') { k++; while (k < src.length && src[k] !== '"') { if (src[k] === '\\') k++; k++; } }
          else if (src[k] === '{') depth++;
          else if (src[k] === '}') depth--;
          k++;
        }
        out += span('t-interp', src.slice(j, k));
        j = k; start = j; continue;
      }
      if (src.startsWith(delim, j)) { j += delim.length; break; }
      if (!triple && src[j] === '\n') break;
      j++;
    }
    out += span('t-str', src.slice(start, j));
    return [out, j];
  }

  function highlightMh(src) {
    var out = '', i = 0, n = src.length;
    while (i < n) {
      var ch = src[i];
      if (ch === '/' && src[i + 1] === '/') {
        var e = src.indexOf('\n', i); if (e < 0) e = n;
        var text = src.slice(i, e);
        out += span(text.startsWith('///') ? 't-doc' : 't-com', text); i = e; continue;
      }
      if (ch === '"') { var r = scanString(src, i); out += r[0]; i = r[1]; continue; }
      if (/[0-9]/.test(ch) && !/[A-Za-z_0-9.]/.test(src[i - 1] || '')) {
        var m = /^\d+(?:\.\d+)?(?:ms|s|m|h|d)?(?![A-Za-z_0-9])/.exec(src.slice(i));
        if (m) { out += span('t-num', m[0]); i += m[0].length; continue; }
      }
      if (/[A-Za-z_]/.test(ch)) {
        var id = /^[A-Za-z_][A-Za-z0-9_]*/.exec(src.slice(i))[0];
        var rest = src.slice(i + id.length);
        var prev = src.slice(Math.max(0, i - 1), i);
        var cls = '';
        if (prev === '.') cls = /^[A-Z]/.test(id) ? 't-type' : '';
        else if (LIT.has(id)) cls = 't-lit';
        else if (KW.has(id) && !/^\s*:(?!:)/.test(rest)) cls = 't-kw';
        else if (NS.has(id) && rest[0] === '.') cls = 't-ns';
        else if (FN.has(id) && (rest[0] === '(' || rest[0] === '.')) cls = 't-fn';
        else if (PRIMS.has(id)) cls = 't-type';
        else if (/^[A-Z]/.test(id)) cls = 't-type';
        else if (/^\s*\??:(?!:)/.test(rest)) cls = 't-prop';
        out += cls ? span(cls, id) : esc(id);
        i += id.length; continue;
      }
      out += esc(ch); i++;
    }
    return out;
  }

  function highlightShellCmd(line) {
    var out = '', i = 0;
    while (i < line.length) {
      var ch = line[i];
      if (ch === '#' && (i === 0 || /\s/.test(line[i - 1]))) { out += span('t-com', line.slice(i)); break; }
      if (ch === "'" || ch === '"') {
        var j = line.indexOf(ch, i + 1); if (j < 0) j = line.length - 1;
        out += span('t-str', line.slice(i, j + 1)); i = j + 1; continue;
      }
      if (ch === '-' && /\s/.test(line[i - 1] || ' ')) {
        var m = /^--?[A-Za-z0-9-]+/.exec(line.slice(i));
        if (m) { out += span('t-prop', m[0]); i += m[0].length; continue; }
      }
      out += esc(ch); i++;
    }
    return out;
  }

  function highlightShell(src) {
    var lines = src.split('\n');
    var prompted = lines.some(function (l) { return /^\$ /.test(l); });
    return lines.map(function (l) {
      if (/^\$ /.test(l)) return span('t-prompt', '$') + ' ' + highlightShellCmd(l.slice(2));
      if (!prompted) return highlightShellCmd(l);
      if (/^#/.test(l)) return span('t-com', l);
      if (/^(✓|ok|PASS|No problems)/.test(l)) return span('t-ok', l);
      return span('t-out', l);
    }).join('\n');
  }

  function highlightJson(src) {
    return esc(src)
      .replace(/(&quot;|")((?:\\.|[^"\\])*)"(\s*:)?/g, function (all, q, body, colon) {
        return colon ? '<span class="t-prop">"' + body + '"</span>' + colon : '<span class="t-str">"' + body + '"</span>';
      })
      .replace(/\b(true|false|null)\b/g, '<span class="t-lit">$1</span>')
      .replace(/(^|[\s:\[,])(-?\d+(?:\.\d+)?)(?=[\s,\]}]|$)/gm, '$1<span class="t-num">$2</span>');
  }

  // Splits highlighted HTML (flat spans only) into one block per source line. A line too long for
  // its box wraps instead of scrolling, and its continuation hangs under the line's own indentation.
  function intoLines(markup, src, hang) {
    var parts = markup.match(/<span[^>]*>|<\/span>|\n|[^<\n]+|</g) || [];
    var lines = [], cur = '', open = null;
    parts.forEach(function (p) {
      if (p === '\n') {
        if (open) cur += '</span>';
        lines.push(cur);
        cur = open || '';
      } else {
        if (p.lastIndexOf('<span', 0) === 0) open = p;
        else if (p === '</span>') open = null;
        cur += p;
      }
    });
    lines.push(cur);
    var text = src.split('\n');
    return lines.map(function (line, i) {
      var lead = /^ */.exec(text[i] || '')[0].length;
      if (hang === 2 && /^\$ /.test(text[i] || '')) lead = 0;
      return '<span class="ln" style="--hang:' + (lead + hang) + '">' + line + '</span>';
    }).join('\n'); // the newlines keep the code's text (search, selection) equal to its source
  }

  // A <pre data-plain> keeps its own rendering: the playground editor's highlight layer.
  document.querySelectorAll('pre:not([data-plain]) code').forEach(function (el) {
    var src = el.textContent.replace(/\n$/, '');
    var markup = esc(src), hang = 4;
    if (el.classList.contains('language-mhl') || el.classList.contains('language-mh')) markup = highlightMh(src);
    else if (el.classList.contains('language-sh')) { markup = highlightShell(src); hang = 2; }
    else if (el.classList.contains('language-json')) { markup = highlightJson(src); hang = 2; }
    el.setAttribute('data-src', src);
    el.innerHTML = intoLines(markup, src, hang);
    el.classList.add('lined');
  });

  // ---------- copy buttons ----------
  function copyText(code) {
    var text = code.getAttribute('data-src') || code.textContent;
    if (code.classList.contains('language-sh') && /^\$ /m.test(text)) {
      text = text.split('\n').filter(function (l) { return /^\$ /.test(l); }).map(function (l) { return l.slice(2); }).join('\n');
    }
    return text;
  }
  document.addEventListener('click', function (ev) {
    var btn = ev.target.closest('.copy, [data-copy]');
    if (btn) {
      // A guide's code window names its code by id (language-docs.js); the main pages' figures hold it.
      var holder = btn.closest('.code, .install-line');
      var code = btn.dataset.copy ? document.getElementById(btn.dataset.copy) : holder && holder.querySelector('code');
      if (!code) return;
      var done = function () { var old = btn.textContent; btn.textContent = 'Copied'; setTimeout(function () { btn.textContent = old; }, 1400); };
      if (navigator.clipboard) navigator.clipboard.writeText(copyText(code)).then(done, function () {});
      return;
    }
    var tab = ev.target.closest('.tablist button');
    if (tab) {
      var tabs = tab.closest('.tabs');
      tabs.querySelectorAll('.tablist button').forEach(function (b) { b.setAttribute('aria-selected', String(b === tab)); });
      tabs.querySelectorAll('.tabpanel').forEach(function (p) { p.classList.toggle('active', p.id === tab.getAttribute('aria-controls')); });
      return;
    }
    if (ev.target.closest('#theme-toggle')) {
      var next = root.classList.contains('dark') ? 'light' : 'dark';
      setTheme(next); write('mhl-theme', next);
      return;
    }
    var menu = ev.target.closest('.menu-btn');
    if (menu) {
      var nav = document.querySelector('.site-nav');
      var open = nav.classList.toggle('open');
      menu.setAttribute('aria-expanded', String(open));
    }
  });

  // ---------- table of contents tracking ----------
  var links = Array.prototype.slice.call(document.querySelectorAll('.toc a[href^="#"]'));
  if (links.length) {
    var byId = {};
    links.forEach(function (a) { byId[decodeURIComponent(a.getAttribute('href').slice(1))] = a; });
    var targets = Object.keys(byId).map(function (id) { return document.getElementById(id); }).filter(Boolean);
    var current = null, queued = false;
    // The current section is the last one whose top has passed just below the sticky header.
    var update = function () {
      queued = false;
      var line = 120, pick = targets[0];
      for (var i = 0; i < targets.length; i++) {
        if (targets[i].getBoundingClientRect().top <= line) pick = targets[i]; else break;
      }
      if (window.innerHeight + window.scrollY >= document.documentElement.scrollHeight - 2) pick = targets[targets.length - 1];
      if (!pick || pick === current) return;
      if (current) byId[current.id].classList.remove('active');
      current = pick;
      var link = byId[pick.id];
      link.classList.add('active');
      var toc = link.closest('.toc');
      if (toc && toc.scrollHeight > toc.clientHeight) {
        var lr = link.getBoundingClientRect(), tr = toc.getBoundingClientRect();
        if (lr.top < tr.top || lr.bottom > tr.bottom) toc.scrollTop += lr.top - tr.top - toc.clientHeight / 3;
      }
    };
    var schedule = function () { if (!queued) { queued = true; window.requestAnimationFrame(update); } };
    window.addEventListener('scroll', schedule, { passive: true });
    window.addEventListener('resize', schedule);
    window.addEventListener('hashchange', schedule);
    update();
  }
})();
