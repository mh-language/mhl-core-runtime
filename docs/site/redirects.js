/* Links into pages of the previous site keep working: an old fragment opens the place its
   content moved to. Loaded by index.html and examples.html, before the page renders. */
(() => {
  // The six programs of the old home and examples pages are chapters of the tour now.
  const chapters = {
    workflow: 'workflows', limits: 'loops', fanout: 'concurrency',
    parallel: 'concurrency', approval: 'humans', contracts: 'contracts',
  };
  const programs = {};
  for (const [example, chapter] of Object.entries(chapters)) {
    for (const old of [`#panel-${example}`, `#tab-${example}`, `#${example}-code`]) {
      programs[old] = 'tour.html#' + chapter;
    }
  }
  const moved = {
    'index.html': {
      ...programs,
      '#start': 'tour.html#hello', '#hello-code': 'tour.html#hello', '#run-command': 'tour.html#hello',
      '#install-unix': 'ecosystem.html#install', '#install-windows': 'ecosystem.html#install',
      '#examples': 'examples.html', '#hero-code': 'examples.html#refine',
      '#choose-code': 'tour.html#workflows', '#why': 'why-mhl.html', '#docs': 'index.html#learn',
    },
    'examples.html': { ...programs, '#refine-code': 'examples.html#refine' },
  };
  const page = location.pathname.split('/').pop() || 'index.html';
  const redirect = () => {
    const target = (moved[page] || {})[location.hash];
    if (target) location.replace(target);
  };
  redirect();
  window.addEventListener('hashchange', redirect);
})();
