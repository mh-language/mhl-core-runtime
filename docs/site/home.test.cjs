const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const lessons = require('./playground-lessons.js');

const read = file => fs.readFileSync(path.join(__dirname, file), 'utf8');
const benchmarkPages = ['benchmark-en.html', 'benchmark.html'];
const concurrencyPages = ['benchmark-concurrency-en.html', 'benchmark-concurrency.html'];
const mainPages = ['index.html', 'why-mhl.html', 'concepts.html', 'tour.html', 'examples.html', 'reference.html', 'ecosystem.html'];
const playgroundPages = ['playground.html', 'playground-en.html'];
// Every page sits on site.css/site.js and its header; the guides, download, benchmark and playground add their own styles.
const shellPages = [...mainPages, 'download.html', 'studio.html', ...benchmarkPages, ...concurrencyPages, ...playgroundPages,
  ...['Reference', 'Extensions', 'Servers', 'Studio'].map(name => 'Docs-' + name + '.dc.html')];
const redirectPages = ['start.html', 'docs.html'];
const navigation = ['why-mhl.html', 'tour.html', 'concepts.html', 'examples.html', 'ecosystem.html', 'reference.html'];
const idsIn = html => [...html.matchAll(/\bid="([^"]+)"/g)].map(match => match[1]);
const hrefsIn = html => [...html.matchAll(/href="([^"]+)"/g)].map(([, href]) => href);
const decode = text => text.replace(/<[^>]+>/g, '').replace(/&(amp|lt|gt|quot|#39);/g, (_, entity) =>
  ({ amp: '&', lt: '<', gt: '>', quot: '"', '#39': "'" })[entity]);

test('page links, copy targets and anchors point to existing content', () => {
  const lessonIds = lessons.map(lesson => lesson.id);
  for (const page of [...mainPages, 'download.html', 'studio.html', ...benchmarkPages, ...concurrencyPages, ...playgroundPages,
    ...redirectPages]) {
    const html = read(page);
    const ids = idsIn(html);
    assert.equal(new Set(ids).size, ids.length, 'IDs must be unique in ' + page);
    for (const [, id] of html.matchAll(/\b(?:data-copy|aria-controls|aria-labelledby)="([^"]+)"/g)) {
      assert.ok(ids.includes(id), page + ' missing target: ' + id);
    }
    const links = [...html.matchAll(/\b(?:href|src)="([^"]+)"/g)].map(([, url]) => url);
    for (const [, srcset] of html.matchAll(/\bsrcset="([^"]+)"/g)) {
      links.push(...srcset.split(',').map(candidate => candidate.trim().split(/\s+/)[0]));
    }
    for (const href of links) {
      if (/^[a-z]+:/i.test(href)) continue;
      const [file, fragment] = href.split('#');
      assert.ok(!file || fs.existsSync(path.join(__dirname, file)), page + ' → ' + href);
      if (!fragment) continue;
      const targets = /^playground(?:-en)?\.html$/.test(file) ? lessonIds : idsIn(read(file || page));
      assert.ok(targets.includes(fragment), page + ' → ' + href);
    }
  }
});

test('every page shows the same primary navigation', () => {
  for (const page of shellPages) {
    const html = read(page);
    assert.ok(html.includes('<link rel="stylesheet" href="site.css">'), page + ' does not load site.css');
    assert.ok(html.includes('<script src="site.js" defer></script>'), page + ' does not load site.js');
    const menu = html.match(/<nav class="site-nav"[^>]*>([\s\S]*?)<\/nav>/)?.[1];
    assert.ok(menu, page + ' is missing the primary navigation');
    // The Portuguese editions (benchmark reports, playground) lead to the Portuguese playground.
    const portuguese = ['playground.html', 'benchmark.html', 'benchmark-concurrency.html'];
    const playground = portuguese.includes(page) ? 'playground.html' : 'playground-en.html';
    assert.deepEqual(hrefsIn(menu), [...navigation, playground], page);
    if (playgroundPages.includes(page)) assert.ok(menu.includes(`href="${playground}" aria-current="page"`), page);
  }
});

// The runs both editions of a report link to, each with its manifest and raw results, checked for
// what a published run must never contain. Both editions share their section ids.
const publishedRuns = (english, portuguese) => {
  const sectionIds = html => [...html.matchAll(/<section id="([^"]+)"/g)].map(([, id]) => id);
  assert.deepEqual(sectionIds(english), sectionIds(portuguese));
  const runsOf = html => [...new Set([...html.matchAll(/href="(benchmarks\/[\w.-]+)\/manifest\.json"/g)]
    .map(([, run]) => run))].sort();
  const runs = runsOf(portuguese);
  assert.deepEqual(runsOf(english), runs);
  // What a run must never publish: local paths, AWS account and instance ids, private
  // addresses and hostnames, API keys.
  const leaks = [
    /\/(?:Users|home|root|private)\//,
    /(?<![\w.])\d{12}(?![\w.])/,
    /\bi-[0-9a-f]{8,17}\b/,
    /\bip-\d+-\d+-\d+-\d+\b/,
    /\b(?:10\.\d+\.\d+\.\d+|172\.(?:1[6-9]|2\d|3[01])\.\d+\.\d+|192\.168\.\d+\.\d+)\b/,
    /AIza[\w-]{10,}/,
  ];
  for (const run of runs) {
    for (const page of [english, portuguese]) {
      for (const file of ['manifest.json', 'results.jsonl']) {
        assert.ok(page.includes('href="' + run + '/' + file + '"'), run + '/' + file);
      }
    }
    const raw = { manifest: read(run + '/manifest.json'), results: read(run + '/results.jsonl') };
    for (const [name, text] of Object.entries(raw)) {
      for (const leak of leaks) assert.doesNotMatch(text, leak, run + ' ' + name);
    }
    const manifest = JSON.parse(raw.manifest);
    assert.ok(!Object.hasOwn(manifest.environment, 'mhl_path'), run);
    const rows = raw.results.trim().split('\n').map(line => JSON.parse(line));
    assert.deepEqual(new Set(rows.map(row => row.suite)), new Set(manifest.suites), run);
  }
  return runs;
};

test('both benchmark languages share section links and published run data', () => {
  for (const source of ['index.html', 'why-mhl.html']) {
    assert.match(read(source), /href="benchmark-en\.html"/, source);
  }
  const [english, portuguese] = benchmarkPages.map(read);
  assert.match(english, /<a id="lang-toggle" [^>]*href="benchmark\.html" hreflang="pt-BR"/);
  assert.match(portuguese, /<a id="lang-toggle" [^>]*href="benchmark-en\.html" hreflang="en"/);
  // Every published run (one per machine, plus superseded ones), linked from both languages.
  const runs = publishedRuns(english, portuguese);
  assert.equal(runs.filter(run => run.startsWith('benchmarks/aws-')).length, 10);
  assert.ok(runs.includes('benchmarks/20261208-135435'));
  for (const page of [english, portuguese]) {
    assert.ok(page.includes('href="benchmarks/20261208-135435/MASSIVE-LICENSE.txt"'));
  }
});

test('the concurrency report: both languages, its runs, and the pages that lead to it', () => {
  for (const source of ['index.html', 'why-mhl.html', 'benchmark-en.html']) {
    assert.match(read(source), /href="benchmark-concurrency-en\.html"/, source);
  }
  assert.match(read('benchmark.html'), /href="benchmark-concurrency\.html"/);
  const [english, portuguese] = concurrencyPages.map(read);
  assert.match(english, /<a id="lang-toggle" [^>]*href="benchmark-concurrency\.html" hreflang="pt-BR"/);
  assert.match(portuguese, /<a id="lang-toggle" [^>]*href="benchmark-concurrency-en\.html" hreflang="en"/);
  const runs = publishedRuns(english, portuguese);
  // The two runs the page shows, with every engine, and the six it superseded.
  assert.deepEqual(runs, ['benchmarks/aws-arm64-20261209-110306', 'benchmarks/aws-arm64-20261219-200816',
    'benchmarks/aws-arm64-20261220-122129', 'benchmarks/aws-arm64-20261222-173955', 'benchmarks/aws-x86_64-20261209-110306',
    'benchmarks/aws-x86_64-20261219-200816', 'benchmarks/aws-x86_64-20261220-122129', 'benchmarks/aws-x86_64-20261222-173955']);
  for (const run of runs) assert.ok(JSON.parse(read(run + '/manifest.json')).suites.includes('concurrency'), run);
  const sections = ['resumo', 'rodadas', 'metodologia', 'vazao', 'latencia', 'orquestracao', 'memoria', 'cpu',
    'tabelas', 'limites', 'fontes'];
  for (const file of concurrencyPages) {
    const html = read(file);
    assert.deepEqual([...html.matchAll(/<section id="([^"]+)"/g)].map(([, id]) => id), sections, file);
    assert.equal([...html.matchAll(/<table\b/g)].length, 5, file);
    assert.equal([...html.matchAll(/<svg class="chart"/g)].length, 20, file);
    assert.equal([...html.matchAll(/<svg class="diagram"/g)].length, 1, file);
    // 6 engines × 4 levels on each of the 20 panels.
    assert.equal([...html.matchAll(/\bdata-tip="/g)].length, 480, file);
  }
});

test('both AWS benchmark pages include all sections, tables, charts, and architecture diagrams', () => {
  const sections = ['resumo', 'rodadas', 'metodologia', 'arquitetura', 'sobrecarga', 'escala', 'retomada',
    'qualidade', 'memoria', 'cpu', 'tokens', 'custo', 'limites', 'fontes'];
  for (const file of benchmarkPages) {
    const html = read(file);
    assert.deepEqual([...html.matchAll(/<section id="([^"]+)"/g)].map(([, id]) => id), sections, file);
    assert.equal([...html.matchAll(/<table\b/g)].length, 12, file);
    assert.equal([...html.matchAll(/<svg class="chart"/g)].length, 14, file);
    assert.equal([...html.matchAll(/<svg class="diagram"/g)].length, 3, file);
    assert.equal([...html.matchAll(/\bdata-tip="/g)].length, 444, file);
  }
});

test('fragments of the previous home and examples pages open the place their content moved to', () => {
  const script = read('redirects.js');
  const cases = {
    'index.html': {
      '#start': 'tour.html#hello', '#hello-code': 'tour.html#hello', '#install-windows': 'ecosystem.html#install',
      '#examples': 'examples.html', '#docs': 'index.html#learn', '#why': 'why-mhl.html',
      '#hero-code': 'examples.html#refine', '#choose-code': 'tour.html#workflows',
      '#tab-limits': 'tour.html#loops', '#panel-approval': 'tour.html#humans', '#parallel-code': 'tour.html#concurrency',
      '#features': undefined, '#main': undefined, '': undefined,
    },
    'examples.html': {
      '#refine-code': 'examples.html#refine', '#panel-fanout': 'tour.html#concurrency',
      '#refine': undefined, '#pr-review': undefined,
    },
  };
  for (const [page, moved] of Object.entries(cases)) {
    const ids = idsIn(read(page));
    for (const pathname of ['/mhl-core-runtime/' + page, ...(page === 'index.html' ? ['/mhl-core-runtime/'] : [])]) {
      for (const [hash, target] of Object.entries(moved)) {
        let actual;
        vm.runInNewContext(script, {
          location: { pathname, hash, replace: url => { actual = url; } },
          window: { addEventListener() {} },
        });
        assert.equal(actual, target, pathname + hash);
        // A fragment the page still has must never be redirected away.
        if (target) assert.ok(!ids.includes(hash.slice(1)), page + ' has ' + hash);
        if (actual) {
          const [file, fragment] = actual.split('#');
          if (fragment) assert.ok(idsIn(read(file)).includes(fragment), actual);
        }
      }
    }
  }
});

test('the pages that moved redirect to their new place', () => {
  const cases = {
    'start.html': { '': 'tour.html#hello', '#install-unix': 'ecosystem.html#install', '#run-command': 'tour.html#hello' },
    'docs.html': { '': 'index.html#learn', '#anything': 'index.html#learn' },
  };
  for (const [page, moved] of Object.entries(cases)) {
    const html = read(page);
    const script = html.match(/<script>([\s\S]*?)<\/script>/)[1];
    for (const [hash, target] of Object.entries(moved)) {
      let actual;
      vm.runInNewContext(script, { location: { hash, replace: url => { actual = url; } } });
      assert.equal(actual, target, page + hash);
    }
    const fallback = html.match(/<meta http-equiv="refresh" content="0; url=([^"]+)">/)[1];
    assert.equal(fallback, moved['']);
  }
});

test('the tour starts with the sample `mhl init` writes', () => {
  const template = read('../../src/mhl-runtime/internal/scaffold/template/main.mh').split('\n');
  while (template.length && (template[0].startsWith('//') || !template[0].trim())) template.shift();
  const hello = read('tour.html').match(/<code class="language-mhl" data-example="tour-hello\.mh">([\s\S]*?)<\/code>/)[1];
  assert.equal(decode(hello).trimEnd(), template.join('\n').trimEnd(),
    'tour.html#hello must show internal/scaffold/template/main.mh without its header comment');
});
