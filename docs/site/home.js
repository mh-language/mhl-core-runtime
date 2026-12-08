/* Progressive enhancement for the static introduction, examples and guides. */
(() => {
  'use strict';
  const read = key => {
    try { return localStorage.getItem(key); } catch { return null; }
  };
  const write = (key, value) => {
    try { localStorage.setItem(key, value); } catch { /* Keep controls usable without storage. */ }
  };
  const languageButton = document.querySelector('#lang-toggle');
  const languageLink = languageButton.matches('a');
  const pageLanguage = document.documentElement.lang.startsWith('pt') ? 'pt' : 'en';
  let lang = languageLink ? pageLanguage : (read('mhl-lang') === 'pt' ? 'pt' : 'en');
  const savedTheme = read('mhl-theme');
  let theme = savedTheme === 'dark' || savedTheme === 'light' ? savedTheme
    : (window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light');
  const themeButton = document.querySelector('#theme-toggle');
  const status = document.querySelector('#copy-status');
  const copyTimers = new WeakMap();

  function themeLabel() {
    const label = lang === 'pt'
      ? (theme === 'dark' ? 'Ativar tema claro' : 'Ativar tema escuro')
      : (theme === 'dark' ? 'Switch to light theme' : 'Switch to dark theme');
    themeButton.setAttribute('aria-label', label);
    themeButton.title = label;
  }

  function applyLanguage() {
    document.documentElement.lang = lang === 'pt' ? 'pt-BR' : 'en-US';
    document.querySelectorAll('[data-pt]').forEach(element => {
      if (element.dataset.en === undefined) element.dataset.en = element.textContent;
      element.textContent = lang === 'pt' ? element.dataset.pt : element.dataset.en;
    });
    document.querySelectorAll('[data-pt-aria-label]').forEach(element => {
      if (element.dataset.enAriaLabel === undefined) element.dataset.enAriaLabel = element.getAttribute('aria-label');
      element.setAttribute('aria-label', lang === 'pt' ? element.dataset.ptAriaLabel : element.dataset.enAriaLabel);
    });
    document.querySelectorAll('[data-playground]').forEach(link => {
      const fragment = link.hash;
      link.href = (lang === 'pt' ? 'playground.html' : 'playground-en.html') + fragment;
    });
    document.querySelectorAll('[data-pt-href]').forEach(link => {
      if (link.dataset.enHref === undefined) link.dataset.enHref = link.getAttribute('href');
      link.href = lang === 'pt' ? link.dataset.ptHref : link.dataset.enHref;
    });
    languageButton.textContent = lang === 'pt' ? 'EN' : 'PT';
    languageButton.setAttribute('aria-label', lang === 'pt' ? 'Switch to English' : 'Mudar para português');
    if (status) status.textContent = '';
    themeLabel();
    document.dispatchEvent(new Event('mhl:language'));
  }

  function applyTheme() {
    document.documentElement.classList.toggle('dark', theme === 'dark');
    themeLabel();
  }

  if (languageLink) {
    const keepSection = () => { languageButton.hash = location.hash; };
    keepSection();
    window.addEventListener('hashchange', keepSection);
    write('mhl-lang', lang);
  } else {
    languageButton.addEventListener('click', () => {
      lang = lang === 'pt' ? 'en' : 'pt';
      write('mhl-lang', lang);
      applyLanguage();
    });
  }
  themeButton.addEventListener('click', () => {
    theme = theme === 'dark' ? 'light' : 'dark';
    write('mhl-theme', theme);
    applyTheme();
  });

  // One box per line (home.css .code-line): a line too long for its panel
  // wraps under its own indentation instead of scrolling the panel sideways.
  // The newlines stay as text between the boxes, so selecting and copying the
  // code gives back the source unchanged.
  document.querySelectorAll('code.language-mhl').forEach(code => {
    code.dataset.raw = code.textContent;
    if (!window.MhlPlayground) return;
    const lines = window.MhlPlayground.highlightLines(code.dataset.raw).map(({ html, indent }) => {
      const line = document.createElement('span');
      line.className = 'code-line';
      line.style.setProperty('--indent', indent + 'ch');
      line.innerHTML = html;
      return line;
    });
    code.replaceChildren(...lines.flatMap((line, index) => index ? ['\n', line] : [line]));
  });

  document.querySelectorAll('[data-copy]').forEach(button => {
    button.addEventListener('click', async () => {
      const code = document.getElementById(button.dataset.copy);
      const text = code.dataset.raw ?? code.textContent;
      clearTimeout(copyTimers.get(button));
      try {
        await navigator.clipboard.writeText(text);
        button.textContent = lang === 'pt' ? 'Copiado!' : 'Copied!';
        status.textContent = lang === 'pt' ? 'Código copiado.' : 'Code copied.';
      } catch {
        const range = document.createRange();
        range.selectNodeContents(code);
        const selection = window.getSelection();
        selection.removeAllRanges();
        selection.addRange(range);
        button.textContent = lang === 'pt' ? 'Selecionado' : 'Selected';
        status.textContent = lang === 'pt' ? 'Use o comando de copiar para copiar o texto selecionado.' : 'Use your copy command to copy the selected text.';
      }
      copyTimers.set(button, setTimeout(() => { button.textContent = lang === 'pt' ? 'Copiar' : 'Copy'; }, 1800));
    });
  });

  applyTheme();
  applyLanguage();
})();
