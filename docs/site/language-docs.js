/* Search and workflow traces for the documentation pages. */
(() => {
  'use strict';

  const page = document.querySelector('.language-docs');
  const article = page.querySelector('.docs-content');
  const isPortuguese = () => document.documentElement.lang === 'pt-BR';
  const translate = (en, pt) => isPortuguese() ? pt : en;
  const compact = text => text.replace(/\s+/g, ' ').trim();
  const normalize = text => compact(text.normalize('NFD').replace(/\p{M}/gu, '').toLowerCase());
  const words = text => text.match(/[\p{L}\p{N}_]+|[^\s\p{L}\p{N}_]+/gu) ?? [];
  const resultPageSize = 8;
  const contentHeadings = 'h2, h3[id], h4[id], .doc-note > summary[id]';
  const codeTabs = new WeakMap();

  // Common Portuguese search terms also match English technical clauses.
  const terms = [
    ['aprovação', 'approval'], ['arquivo', 'file'], ['arrastar', 'drag'], ['assíncrono', 'async'],
    ['atalho', 'shortcut'], ['atribuição', 'assignment'], ['barreira', 'barrier'], ['busca', 'search'], ['cancelamento', 'cancel'],
    ['concorrência', 'concurrency'], ['conformidade', 'conformance'], ['credencial', 'credential'],
    ['declaração', 'declaration'], ['diagrama', 'diagram'], ['duração', 'duration'], ['entrada', 'input'], ['erro', 'error'],
    ['estado', 'state'], ['etapa', 'step'], ['execução', 'execution'], ['extensão', 'extension'],
    ['falha', 'failure'], ['ferramenta', 'tool'], ['função', 'function'], ['gramática', 'grammar'], ['juntar', 'merge'],
    ['limite', 'limit'], ['laço', 'loop'], ['manifesto', 'manifest'], ['memória', 'memory'], ['módulo', 'module'],
    ['opcional', 'optional'], ['paralelo', 'parallel'], ['pausa', 'pause'], ['pausar', 'pause'],
    ['permissão', 'permission'], ['permissões', 'permissions'], ['prazo', 'timeout'], ['provedor', 'provider'],
    ['repetição', 'loop'], ['retomar', 'resume'], ['retomada', 'resume'], ['sessão', 'session'],
    ['retentativa', 'retry'], ['rota', 'route'], ['roteamento', 'routing'], ['saída', 'output'],
    ['segredo', 'secret'], ['segurança', 'security'], ['servidor', 'server'], ['teste', 'test'],
    ['tipo', 'type'], ['valor', 'value'], ['variável', 'variable'],
  ];
  const equivalents = new Map(terms.map(([pt, en]) => [normalize(pt), en]));

  // Index one result per heading or note. Content between headings is searchable
  // without needing a generated index that can drift from the HTML.
  function indexDocument() {
    const links = new Map([...page.querySelectorAll('[data-toc]')]
      .map(link => [link.getAttribute('href').slice(1), link]));
    return [...article.querySelectorAll('.doc-section')].flatMap(section => {
      const headings = [...section.querySelectorAll(contentHeadings)];
      const sectionTitle = compact(headings[0].textContent);
      const sectionTitlePt = headings[0].dataset.pt || links.get(section.id)?.dataset.pt || sectionTitle;
      return headings.map((heading, index) => {
        const id = heading.id || section.id;
        const title = compact(heading.textContent);
        const tocLink = links.get(id);
        const titlePt = heading.dataset.pt || tocLink?.dataset.pt || title;
        const parentNote = heading.closest('.doc-note');
        const range = document.createRange();
        range.setStartAfter(heading);
        if (parentNote) range.setEnd(parentNote, parentNote.childNodes.length);
        else if (headings[index + 1]) range.setEndBefore(headings[index + 1].closest('.doc-note') || headings[index + 1]);
        else range.setEnd(section, section.childNodes.length);
        const fragment = range.cloneContents();
        const blocks = 'p, pre, li, tr, figcaption, .cli-command, .pipeline-anatomy > div, .doc-warning > strong';
        const paragraphs = [...fragment.querySelectorAll(blocks)].map(el =>
          compact(el.cells ? [...el.cells].map(cell => cell.textContent).join(' ') : el.textContent));
        const translated = [...fragment.querySelectorAll('[data-pt]')].map(el => el.dataset.pt);
        const names = normalize([title, titlePt, heading.dataset.search, tocLink?.textContent].join(' '));
        const body = normalize([...paragraphs, ...translated, index === 0 ? section.dataset.title : ''].join(' '));
        return { id, sectionTitle, sectionTitlePt, title, titlePt, names, body, paragraphs };
      });
    });
  }

  function termMatcher(term, prefix = false) {
    if (/^\w+$/.test(term)) {
      // Treat underscore-separated names as single identifiers and match ordinary plurals.
      const tail = prefix ? '' : 's?(?=$|[^a-z0-9_])';
      const pattern = new RegExp('(?:^|[^a-z0-9_])' + term + tail);
      return text => pattern.test(text);
    }
    return text => text.includes(term);
  }

  function equivalentFor(token) {
    return equivalents.get(token) || (token.endsWith('s') && equivalents.get(token.slice(0, -1)));
  }

  function searchIndex(index, rawQuery) {
    const query = normalize(rawQuery);
    const tokens = words(query).slice(0, 14);
    const exactPhrase = termMatcher(query);
    const matchers = tokens.map((token, i) => {
      const equivalent = equivalentFor(token);
      const exact = (equivalent ? [token, equivalent] : [token]).map(term => termMatcher(term));
      const prefix = i === tokens.length - 1 && /^[a-z0-9_]{3,}$/.test(token) ? termMatcher(token, true) : null;
      return { exact, prefix };
    });
    return index.map(entry => {
      let score = exactPhrase(entry.names) ? 18 : 0;
      for (const { exact, prefix } of matchers) {
        if (exact.some(match => match(entry.names))) score += 8;
        else if (prefix?.(entry.names)) score += 4;
        else if (exact.some(match => match(entry.body))) score += 2;
        else if (prefix?.(entry.body)) score += 1;
        else return null;
      }
      return { entry, score };
    }).filter(Boolean).sort((left, right) => right.score - left.score);
  }

  function prepareCodeBlocks() {
    article.querySelectorAll('pre').forEach((pre, index) => {
      let code = pre.querySelector('code');
      if (!code) {
        code = document.createElement('code');
        code.textContent = pre.textContent;
        pre.replaceChildren(code);
      }
      code.id ||= 'code-example-' + (index + 1);
      const container = document.createElement('div');
      container.className = 'code-window';
      const bar = document.createElement('div');
      bar.className = 'window-bar';
      const label = document.createElement('span');
      const format = { 'language-mhl': 'MHL', 'language-sh': 'CLI', 'language-json': 'JSON' };
      label.textContent = code.dataset.example ||
        (pre.classList.contains('grammar-block') ? 'Grammar' : format[code.className] || 'Text');
      if (pre.classList.contains('grammar-block')) label.dataset.pt = 'Gramática';
      if (label.textContent === 'Text') label.dataset.pt = 'Texto';
      const button = document.createElement('button');
      button.type = 'button';
      button.className = 'copy-button';
      button.dataset.copy = code.id;
      button.dataset.pt = 'Copiar';
      button.textContent = 'Copy';
      bar.append(label, button);
      pre.before(container);
      container.append(bar, pre);
    });
    if ('ResizeObserver' in window) {
      const observer = new ResizeObserver(entries => {
        for (const { target } of entries) {
          if (target.scrollWidth > target.clientWidth + 1) target.tabIndex = 0;
          else target.removeAttribute('tabindex');
        }
      });
      article.querySelectorAll('pre, .table-scroll').forEach(el => observer.observe(el));
    }
  }

  function prepareCodeTabs() {
    article.querySelectorAll('.code-examples').forEach((group, groupIndex) => {
      const panels = [...group.children];
      if (panels.length < 2) return;

      const bar = document.createElement('div');
      bar.className = 'code-tabs-bar window-bar';
      const tabList = document.createElement('div');
      tabList.className = 'code-tab-list';
      tabList.setAttribute('role', 'tablist');
      tabList.setAttribute('aria-label', group.dataset.label);
      tabList.dataset.ptAriaLabel = group.dataset.ptLabel;
      const actions = document.createElement('div');
      actions.className = 'code-tabs-actions';
      bar.append(tabList, actions);

      const examples = panels.map((panel, index) => {
        const label = panel.firstElementChild;
        const block = panel.querySelector('.code-window');
        const copy = block.querySelector('[data-copy]');
        const tab = document.createElement('button');
        const id = 'code-tabs-' + (groupIndex + 1) + '-' + (index + 1);
        tab.type = 'button';
        tab.id = id + '-tab';
        tab.className = 'code-tab';
        tab.textContent = label.textContent;
        if (label.dataset.pt) tab.dataset.pt = label.dataset.pt;
        tab.setAttribute('role', 'tab');
        panel.id = label.id || id + '-panel';
        panel.setAttribute('role', 'tabpanel');
        panel.setAttribute('aria-labelledby', tab.id);
        panel.tabIndex = 0;
        tab.setAttribute('aria-controls', panel.id);

        actions.append(copy);
        block.replaceWith(block.querySelector('pre'));
        label.remove();
        tabList.append(tab);
        return { panel, tab, copy };
      });

      function select(index) {
        examples.forEach(({ panel, tab, copy }, position) => {
          const selected = position === index;
          tab.setAttribute('aria-selected', String(selected));
          tab.tabIndex = selected ? 0 : -1;
          panel.hidden = !selected;
          copy.hidden = !selected;
        });
      }

      examples.forEach(({ panel, tab }, index) => {
        codeTabs.set(panel, () => select(index));
        tab.addEventListener('click', () => select(index));
        tab.addEventListener('keydown', event => {
          if (event.altKey || event.ctrlKey || event.metaKey) return;

          let next;
          if (event.key === 'Home') next = 0;
          else if (event.key === 'End') next = examples.length - 1;
          else if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') {
            const offset = event.key === 'ArrowLeft' ? -1 : 1;
            next = (index + offset + examples.length) % examples.length;
          } else return;
          event.preventDefault();
          select(next);
          examples[next].tab.focus({ preventScroll: true });
          examples[next].tab.scrollIntoView({ block: 'nearest', inline: 'nearest' });
        });
      });

      group.classList.add('code-window');
      group.prepend(bar);
      select(0);
    });
  }

  function prepareReferenceTables() {
    article.querySelectorAll('.doc-table').forEach(table => {
      const headerRow = table.tHead?.rows[0];
      if (!headerRow) return;

      const headers = [...headerRow.cells];
      const labels = headers.map(header => compact(header.textContent));
      // Keep column associations when the narrow layout displays each row vertically.
      table.setAttribute('role', 'table');
      table.tHead.setAttribute('role', 'rowgroup');
      headerRow.setAttribute('role', 'row');
      headers.forEach(header => header.setAttribute('role', 'columnheader'));
      for (const body of table.tBodies) {
        body.setAttribute('role', 'rowgroup');
        for (const row of body.rows) {
          row.setAttribute('role', 'row');
          [...row.cells].forEach((cell, index) => {
            if (cell.scope === 'row') {
              cell.setAttribute('role', 'rowheader');
              return;
            }
            cell.setAttribute('role', 'cell');
            const label = document.createElement('span');
            label.className = 'table-cell-label';
            label.setAttribute('aria-hidden', 'true');
            label.textContent = labels[index];
            if (headers[index].dataset.pt) label.dataset.pt = headers[index].dataset.pt;
            cell.prepend(label);
          });
        }
      }
      table.classList.add('is-stacked');
    });
  }

  function setupTrace(figure) {
    const framesList = figure.querySelector('.trace-frames');
    const allFrames = [...framesList.children];
    const controls = figure.querySelector('.trace-controls');
    const play = controls.querySelector('[data-trace-play]');
    const next = controls.querySelector('[data-trace-next]');
    const reset = controls.querySelector('[data-trace-reset]');
    const graph = figure.querySelector('.trace-graph');
    const nodes = [...graph.querySelectorAll('[data-node]')];
    const status = figure.querySelector('.trace-status');
    const input = figure.querySelector('[data-trace-input]');
    const motion = matchMedia('(prefers-reduced-motion: reduce)');
    let playing = false;
    let timer;
    let frameNumber = 0;

    const frames = () => allFrames.filter(frame => !frame.dataset.path || frame.dataset.path === input?.value);
    const hasNode = (frame, state, node) => (frame.dataset[state] || '').split(' ').includes(node.dataset.node);

    function paint() {
      const sequence = frames();
      const frame = sequence[frameNumber];
      const holding = frame.hasAttribute('data-hold');
      const last = frameNumber === sequence.length - 1;

      for (const node of nodes) {
        node.classList.toggle('is-active', hasNode(frame, 'active', node));
        node.classList.toggle('is-done', hasNode(frame, 'done', node));
        node.classList.toggle('is-skipped', hasNode(frame, 'skip', node));
      }
      graph.toggleAttribute('data-playing', playing);
      const message = frame.firstElementChild;
      status.textContent = translate(message.dataset.en || message.textContent, message.dataset.pt);
      status.lang = isPortuguese() ? 'pt-BR' : 'en-US';

      if (holding) play.textContent = translate('Approve and resume', 'Aprovar e retomar');
      else if (playing) play.textContent = translate('Pause', 'Pausar');
      else if (last) play.textContent = translate('Replay', 'Reproduzir de novo');
      else play.textContent = translate('Play', 'Reproduzir');

      play.hidden = motion.matches && !holding;
      next.disabled = last || holding;
      reset.disabled = frameNumber === 0 && !playing;
    }

    function stop() {
      clearTimeout(timer);
      playing = false;
    }

    function advance() {
      const sequence = frames();
      if (frameNumber < sequence.length - 1) frameNumber++;
      if (frameNumber === sequence.length - 1 || sequence[frameNumber].hasAttribute('data-hold')) stop();
      paint();
      if (playing) timer = setTimeout(advance, 1150);
    }

    play.addEventListener('click', () => {
      if (frames()[frameNumber].hasAttribute('data-hold')) {
        advance();
      } else if (playing) {
        stop();
        paint();
      } else {
        if (frameNumber === frames().length - 1) frameNumber = 0;
        playing = true;
        paint();
        timer = setTimeout(advance, 1150);
      }
    });
    next.addEventListener('click', () => { stop(); advance(); });

    function restart() {
      stop();
      frameNumber = 0;
      paint();
    }
    reset.addEventListener('click', restart);
    input?.addEventListener('change', restart);
    input?.closest('label').removeAttribute('hidden');
    motion.addEventListener('change', () => { stop(); paint(); });
    document.addEventListener('mhl:language', paint);
    framesList.hidden = true;
    controls.hidden = false;
    status.hidden = false;
    paint();
  }

  const form = page.querySelector('.docs-search');
  const input = form.querySelector('input');
  const searchPlaceholder = input.placeholder;
  const results = page.querySelector('#search-results');
  const list = results.querySelector('[data-search-list]');
  const summary = results.querySelector('[data-search-summary]');
  const more = results.querySelector('[data-more-results]');
  const searchStatus = page.querySelector('#search-status');
  const index = indexDocument();
  let limit = resultPageSize;

  function clearSearch(focus = false) {
    input.value = '';
    renderResults();
    if (focus) input.focus();
  }

  function resultSnippet(entry, query) {
    const tokens = words(normalize(query)).flatMap(token => [token, equivalentFor(token)].filter(Boolean));
    const tests = tokens.map(term => termMatcher(term));
    const matched = entry.paragraphs.find(paragraph => tests.some(test => test(normalize(paragraph))));
    const text = matched || entry.paragraphs[0] || entry.sectionTitle;
    const normalized = normalize(text);
    const offset = normalized.indexOf(normalize(query));
    const start = offset >= 145 ? Math.max(0, text.lastIndexOf(' ', offset - 45)) : 0;
    return (start ? '…' : '') + text.substring(start, start + 158).trim() + (text.length > start + 158 ? '…' : '');
  }

  function renderResults() {
    const query = input.value.trim();
    const active = query.length > 0;
    results.hidden = !active;
    article.hidden = active;
    if (!active) {
      searchStatus.textContent = '';
      return;
    }

    const ranked = searchIndex(index, query);
    const resultCount = ranked.length;
    const message = resultCount
      ? translate(`${resultCount} ${resultCount === 1 ? 'result' : 'results'}`, `${resultCount} ${resultCount === 1 ? 'resultado' : 'resultados'}`)
      : translate(
        results.dataset.empty || 'No results. Try a keyword such as route, type, or timeout.',
        results.dataset.ptEmpty || 'Nenhum resultado. Tente um termo como rota, tipo ou timeout.'
      );
    summary.textContent = message;
    searchStatus.textContent = message;
    more.hidden = resultCount <= limit;

    const items = ranked.slice(0, limit).map(({ entry }) => {
      const li = document.createElement('li');
      const link = document.createElement('a');
      const snippet = document.createElement('p');
      link.href = '#' + entry.id;
      link.textContent = translate(entry.title, entry.titlePt);
      const section = translate(entry.sectionTitle, entry.sectionTitlePt);
      if (section !== link.textContent) {
        const topic = document.createElement('small');
        topic.textContent = section;
        li.append(topic);
      }
      snippet.lang = 'en-US';
      snippet.textContent = resultSnippet(entry, query);
      li.append(link, snippet);
      return li;
    });
    list.replaceChildren(...items);
  }

  form.hidden = false;
  input.addEventListener('input', () => {
    limit = resultPageSize;
    renderResults();
  });
  form.addEventListener('submit', event => {
    event.preventDefault();
    const first = list.querySelector('a');
    if (!results.hidden && first) first.click();
  });
  results.querySelector('[data-clear-search]').addEventListener('click', () => clearSearch(true));
  more.addEventListener('click', () => {
    const previousLimit = limit;
    limit += resultPageSize;
    renderResults();
    list.children[previousLimit]?.querySelector('a').focus();
  });

  const toc = page.querySelector('.docs-toc');
  const wide = matchMedia('(min-width: 821px)');
  toc.open = wide.matches;
  wide.addEventListener('change', () => { toc.open = wide.matches; });

  function revealTarget(hash, { focus = false, scroll = focus } = {}) {
    if (!hash || hash === '#') return;
    let id;
    try { id = decodeURIComponent(hash.slice(1)); } catch { return; }
    const target = document.getElementById(id);
    if (!target) return;
    for (let container = target; container; container = container.parentElement) {
      if (container.matches('.doc-note')) container.open = true;
      if (container.hidden) codeTabs.get(container)?.();
    }
    if (focus) {
      if (!target.matches('a, button, summary, input, select')) target.tabIndex = -1;
      target.focus({ preventScroll: true });
    }
    if (scroll) target.scrollIntoView();
  }

  document.addEventListener('click', event => {
    const link = event.target.closest('a[href^="#"]');
    if (!link || !link.hash || event.button !== 0 || event.ctrlKey || event.metaKey || event.altKey || event.shiftKey) return;
    const fromSearch = results.contains(link);
    if (!results.hidden) clearSearch();
    if (!wide.matches && toc.contains(link)) toc.open = false;
    if (fromSearch) {
      event.preventDefault();
      if (location.hash !== link.hash) history.pushState(null, '', link.hash);
      revealTarget(link.hash, { focus: true });
    } else {
      revealTarget(link.hash);
    }
  });

  window.addEventListener('hashchange', () => {
    if (!results.hidden) clearSearch();
    revealTarget(location.hash, { scroll: true });
  });
  window.addEventListener('load', () => {
    const target = document.getElementById(location.hash.slice(1));
    if (target?.closest('.doc-note, [role="tabpanel"]')) {
      revealTarget(location.hash, { scroll: true });
    }
  }, { once: true });

  document.addEventListener('keydown', event => {
    if (event.defaultPrevented || event.altKey || event.ctrlKey || event.metaKey || event.isComposing) return;
    const editing = event.target.closest?.('input, textarea, select, [contenteditable]');
    if (event.key === '/' && !editing) {
      event.preventDefault();
      input.focus();
      input.select();
    }
    if (event.key === 'Escape' && input.value && (event.target === input || results.contains(event.target))) {
      event.preventDefault();
      clearSearch(true);
    }
    if (event.key === 'ArrowDown' && event.target === input && !results.hidden) {
      const first = list.querySelector('a');
      if (first) {
        event.preventDefault();
        first.focus();
      }
    }
  });

  const links = [...toc.querySelectorAll('[data-toc]')];
  const articleTargets = links.map(link => ({ link, element: document.getElementById(link.hash.slice(1)) }));
  articleTargets.sort((a, b) => a.element.compareDocumentPosition(b.element) & Node.DOCUMENT_POSITION_FOLLOWING ? -1 : 1);
  let ticking = false;
  function updateToc() {
    ticking = false;
    let active;
    if (results.hidden) {
      for (const target of articleTargets) {
        if (target.element.getBoundingClientRect().top > innerHeight * 0.3) break;
        active = target.link;
      }
    }
    links.forEach(link => {
      if (link === active) link.setAttribute('aria-current', 'location');
      else link.removeAttribute('aria-current');
    });
  }
  window.addEventListener('scroll', () => {
    if (!ticking) requestAnimationFrame(updateToc);
    ticking = true;
  }, { passive: true });

  document.addEventListener('mhl:language', () => {
    input.placeholder = translate(searchPlaceholder, input.dataset.ptPlaceholder);
    article.querySelectorAll('[data-pt]').forEach(element => { element.lang = isPortuguese() ? 'pt-BR' : 'en-US'; });
    if (!results.hidden) renderResults();
  });

  prepareReferenceTables();
  prepareCodeBlocks();
  prepareCodeTabs();
  page.querySelectorAll('[data-trace]').forEach(setupTrace);
  revealTarget(location.hash);
  updateToc();
})();
