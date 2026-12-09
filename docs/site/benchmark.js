/* Benchmark report: chart tooltips and the link between its two editions. */
(() => {
  const tip = document.getElementById('tip');
  let active = null;
  const place = (x, y) => {
    const r = tip.getBoundingClientRect();
    let left = x + 14, top = y + 14;
    if (left + r.width > innerWidth - 8) left = x - r.width - 14;
    if (top + r.height > innerHeight - 8) top = y - r.height - 14;
    tip.style.left = Math.max(8, left) + 'px';
    tip.style.top = Math.max(8, top) + 'px';
  };
  const show = (el) => { active = el; tip.textContent = el.dataset.tip; tip.hidden = false; };
  const hide = () => { tip.hidden = true; active = null; };
  document.addEventListener('pointermove', (e) => {
    const el = e.target.closest && e.target.closest('[data-tip]');
    if (!el) { if (active) hide(); return; }
    if (el !== active) show(el);
    place(e.clientX, e.clientY);
  });
  document.addEventListener('focusin', (e) => {
    const el = e.target.closest && e.target.closest('[data-tip]');
    if (!el) return;
    show(el);
    const b = el.getBoundingClientRect();
    place(b.right, b.top);
  });
  document.addEventListener('focusout', hide);

  // The link to the other edition opens it at the section being read.
  const edition = document.getElementById('lang-toggle');
  if (edition) {
    const keepSection = () => { edition.hash = location.hash; };
    keepSection();
    addEventListener('hashchange', keepSection);
  }
})();
