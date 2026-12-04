const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const vm = require('node:vm');
const { spawnSync } = require('node:child_process');

const reference = 'Docs-Reference.dc.html';
const read = file => fs.readFileSync(path.join(__dirname, file), 'utf8');
const html = read(reference);
const decode = text => text.replace(/&(amp|lt|gt);/g, (_, entity) =>
  ({ amp: '&', lt: '<', gt: '>' })[entity]);

test('documentation links and workflow trace frames have valid targets', () => {
  const ids = [...html.matchAll(/\bid="([^"]+)"/g)].map(match => match[1]);
  assert.equal(new Set(ids).size, ids.length);
  for (const [, url] of html.matchAll(/\b(?:href|src)="(?!https?:)([^"]+)"/g)) {
    const [file, hash] = url.split('#');
    if (hash) assert.ok(read(file || reference).includes(`id="${hash}"`), url);
    else assert.ok(fs.existsSync(path.join(__dirname, file)), url);
  }
  const traces = [...html.matchAll(/<figure class="workflow-trace" data-trace>([\s\S]*?)<\/figure>/g)];
  assert.equal(traces.length, 4);
  for (const [, trace] of traces) {
    const nodes = new Set([...trace.matchAll(/data-node="([^"]+)"/g)].map(match => match[1]));
    const paths = new Set([...trace.matchAll(/<option value="([^"]+)"/g)].map(match => match[1]));
    for (const [, state, keys] of trace.matchAll(/data-(active|done|skip|path)="([^"]+)"/g)) {
      const targets = state === 'path' ? paths : nodes;
      for (const key of keys.split(' ')) assert.ok(targets.has(key), key);
    }
  }
});

test('legacy URLs route directly to the matching topic in the unified reference', () => {
  const cases = {
    'Docs-Specification.dc.html': {
      '': '', '#syntax': '#syntactic-grammar', '#types': '#syntax',
      '#extensions': '#extension', '#pipelines': '#pipeline',
      '#context': '#context', '#parallel-join': '#parallel-join', '#annex-a': '#annex-a',
    },
    'reference.html': { '': '', '#syntax': '#syntax', '#pipeline': '#pipeline' },
  };
  const base = 'https://example.test/mhl/';
  for (const [page, mapping] of Object.entries(cases)) {
    const source = read(page);
    assert.match(source, /<link rel="canonical" href="Docs-Reference\.dc\.html">/);
    const script = source.match(/<script>([\s\S]*?)<\/script>/)[1];
    for (const [, target] of script.matchAll(/"[^"]+": "([^"]+)"/g)) {
      assert.ok(html.includes(`id="${target}"`), target);
    }
    for (const [before, after] of Object.entries(mapping)) {
      const location = new URL(page + '?tag=docs' + before, base);
      let destination;
      location.replace = href => { destination = new URL(href, location.href).href; };
      vm.runInNewContext(script, { location, URL });
      assert.equal(destination, base + reference + '?tag=docs' + after);
      if (after) assert.ok(html.includes(`id="${after.slice(1)}"`), after);
    }
  }
});

test('reference tables define row and column headers for the narrow layout', () => {
  const tables = [...html.matchAll(/<table class="doc-table[^"]*">\s*<thead>([\s\S]*?)<\/thead>\s*<tbody>([\s\S]*?)<\/tbody>/g)];
  assert.equal(tables.length, [...html.matchAll(/<table class="doc-table/g)].length);
  assert.ok(tables.length > 0);
  for (const [, head, body] of tables) {
    const columns = [...head.matchAll(/<th scope="col">/g)].length;
    assert.ok(columns >= 2);
    for (const [, row] of body.matchAll(/<tr>([\s\S]*?)<\/tr>/g)) {
      assert.match(row.trimStart(), /^<th scope="row"[ >]/);
      assert.equal([...row.matchAll(/<t[hd](?:\s|>)/g)].length, columns);
    }
  }
});

test('the copyable examples lint and the workflow traces match CLI behavior',
  { skip: !process.env.MHL_BIN }, () => {
    const binary = path.resolve(process.env.MHL_BIN);
    const cwd = fs.mkdtempSync(path.join(os.tmpdir(), 'mhl-language-docs-'));
    function invoke(...args) {
      const result = spawnSync(binary, args, { cwd, encoding: 'utf8', timeout: 15000 });
      assert.equal(result.status, 0, [args.join(' '), result.error, result.stdout, result.stderr].join('\n'));
      return result.stdout;
    }
    const run = (file, ...args) => JSON.parse(invoke('run', file, '--format', 'json', ...args));
    try {
      const snippets = html.matchAll(/<code class="language-mhl" data-example="([^"]+)">([\s\S]*?)<\/code>/g);
      for (const [, filename, snippet] of snippets) {
        const source = decode(snippet);
        fs.writeFileSync(path.join(cwd, filename), source + '\n');
        assert.match(invoke('lint', filename), /No problems found/, filename);
        if (/^test /m.test(source)) assert.match(invoke('test', filename), /[1-9]\d* passed, 0 failed/);
      }

      assert.deepEqual(run('dispatch.mh', '--input', 'kind=brief').executed, ['Choose', 'Brief']);
      assert.deepEqual(run('dispatch.mh', '--input', 'kind=report').executed, ['Choose', 'Report']);

      const approval = ['approval.mh', '--session', 'approval-demo'];
      const paused = run(...approval);
      assert.equal(paused.paused, true);
      assert.deepEqual(paused.executed, ['Gate']);
      const approved = run(...approval, '--resume', '--input', 'approved=true');
      assert.equal(approved.resumed, true);
      assert.deepEqual(approved.executed, ['Gate', 'Publish']);

      for (const [target, stop, count] of [[2, 'break', 2], [5, 'max_iterations', 3]]) {
        const result = run('count-to.mh', '--input', 'target=' + target);
        assert.equal(result.terminal_reason, stop);
        assert.equal(result.vars.count, count);
      }

      const joined = run('parallel-join.mh');
      assert.deepEqual(joined.vars.summary, { title: 'mhl docs', words: 2 });
      assert.match(joined.log, /step: Gather\.merge\nstep: Report/);
      assert.deepEqual(run('group-vars.mh').vars, { text: 'Draft: 2 pages' });

      const review = ['checkpoint-status.mh', '--session', 'review-demo'];
      assert.equal(run(...review).paused, true);
      const resumed = run(...review, '--resume', '--input', 'ready=true');
      assert.equal(resumed.resumed, true);
      assert.match(resumed.log, /\ntrue\n/);

      assert.match(invoke('run', 'optional-field.mh', '--input', 'title=docs'), /docs vs main/);
      assert.match(invoke('run', 'catch-failure.mh'), /unavailable/);
      assert.match(invoke('run', 'workflow-alias.mh', '--workflow', 'Delivery'), /customers/);
      assert.match(invoke('run', 'agent-retry.mh'), /hello/);
    } finally {
      fs.rmSync(cwd, { recursive: true, force: true });
    }
  });
