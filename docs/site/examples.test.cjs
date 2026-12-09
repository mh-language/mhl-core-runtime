// Checks every complete MHL program on the main pages (PAGES below) with the real CLI.
//
//   MHL_BIN=/abs/path/to/mhl node --test docs/site/examples.test.cjs
//
// A block is checked when it is <code class="language-mhl" data-example="name.mh">. Blocks without
// data-example are deliberate fragments. Names with a folder ("story/main.mh") share that folder, so a
// multi-file example can import its siblings. Every program must lint clean (a warning about an official
// package that is not installed is allowed); a program that declares a test block must also pass
// `mhl test`. data-env="NAME=value ..." sets variables for that test, typically to swap a model CLI for echo.
'use strict';
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const dir = __dirname;
// The guides (Docs-*.dc.html) use data-example for their own checks, in language-docs.test.cjs.
const PAGES = ['index.html', 'why-mhl.html', 'concepts.html', 'tour.html', 'examples.html', 'reference.html', 'ecosystem.html'];
const bin = process.env.MHL_BIN;

function unescape(s) {
  return s.replace(/<[^>]+>/g, '')
    .replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&amp;/g, '&');
}

function collect() {
  const out = [];
  for (const page of PAGES) {
    const html = fs.readFileSync(path.join(dir, page), 'utf8');
    const re = /<code class="language-mhl"([^>]*)>([\s\S]*?)<\/code>/g;
    let m;
    while ((m = re.exec(html))) {
      const attrs = m[1];
      const name = (/data-example="([^"]+)"/.exec(attrs) || [])[1];
      if (!name) continue;
      const env = (/data-env="([^"]*)"/.exec(attrs) || [])[1] || '';
      out.push({ page, name, env, source: unescape(m[2]) + '\n' });
    }
  }
  return out;
}

const examples = collect();

test('example names are unique', () => {
  const seen = new Map();
  for (const ex of examples) {
    assert.ok(!seen.has(ex.name), `${ex.name} appears in ${seen.get(ex.name)} and ${ex.page}`);
    seen.set(ex.name, ex.page);
  }
});

test('every example lints and passes its tests', { skip: !bin && 'set MHL_BIN to an mhl binary' }, () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'mhl-site-examples-'));
  try {
    for (const ex of examples) {
      const file = path.join(root, ex.name);
      fs.mkdirSync(path.dirname(file), { recursive: true });
      fs.writeFileSync(file, ex.source);
    }
    const failures = [];
    for (const ex of examples) {
      const file = path.join(root, ex.name);
      const cwd = path.dirname(file);
      const lint = spawnSync(bin, ['lint', path.basename(file)], { cwd, encoding: 'utf8' });
      const lintOut = (lint.stdout || '') + (lint.stderr || '');
      const otherWarnings = lintOut.split('\n').filter((l) => /warning:/.test(l) && !/no installed extension has id "mhl\./.test(l));
      if (lint.status !== 0 || otherWarnings.length) failures.push(`${ex.page} ${ex.name}: lint\n${lintOut}`);
      if (/^test\s+\w+\s*\{/m.test(ex.source)) {
        const env = { ...process.env };
        for (const pair of ex.env.split(/\s+/).filter(Boolean)) {
          const i = pair.indexOf('=');
          env[pair.slice(0, i)] = pair.slice(i + 1);
        }
        const run = spawnSync(bin, ['test', path.basename(file)], { cwd, env, encoding: 'utf8', timeout: 60000 });
        if (run.status !== 0) failures.push(`${ex.page} ${ex.name}: test\n${run.stdout}${run.stderr}`);
      }
    }
    assert.deepStrictEqual(failures, [], failures.join('\n\n'));
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});
