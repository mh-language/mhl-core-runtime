const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const vm = require('node:vm');
const { spawnSync } = require('node:child_process');

const reference = 'Docs-Reference.dc.html';
const extensions = 'Docs-Extensions.dc.html';
const servers = 'Docs-Servers.dc.html';
const studio = 'Docs-Studio.dc.html';
const read = file => fs.readFileSync(path.join(__dirname, file), 'utf8');
const html = read(reference);
const decode = text => text.replace(/&(amp|lt|gt);/g, (_, entity) =>
  ({ amp: '&', lt: '<', gt: '>' })[entity]);

for (const [page, traceCount] of [[reference, 4], [extensions, 2], [servers, 2], [studio, 2]]) {
test(page + ' links and workflow trace frames have valid targets', () => {
  const source = read(page);
  const ids = [...source.matchAll(/\bid="([^"]+)"/g)].map(match => match[1]);
  assert.equal(new Set(ids).size, ids.length);
  for (const [, url] of source.matchAll(/\b(?:href|src)="(?!https?:)([^"]+)"/g)) {
    const [file, hash] = url.split('#');
    if (hash) assert.ok(read(file || page).includes(`id="${hash}"`), url);
    else assert.ok(fs.existsSync(path.join(__dirname, file)), url);
  }
  const traces = [...source.matchAll(/<figure class="workflow-trace" data-trace>([\s\S]*?)<\/figure>/g)];
  assert.equal(traces.length, traceCount);
  for (const [, trace] of traces) {
    const nodes = new Set([...trace.matchAll(/data-node="([^"]+)"/g)].map(match => match[1]));
    const paths = new Set([...trace.matchAll(/<option value="([^"]+)"/g)].map(match => match[1]));
    for (const [, state, keys] of trace.matchAll(/data-(active|done|skip|path)="([^"]+)"/g)) {
      const targets = state === 'path' ? paths : nodes;
      for (const key of keys.split(' ')) assert.ok(targets.has(key), key);
    }
  }
});
}

test('the extension guide preserves section anchors and uses one JSON object per wire line', () => {
  const source = read(extensions);
  for (const anchor of ['overview', 'model', 'layout', 'manifest', 'protocol', 'permissions', 'workflow', 'checklist']) {
    assert.ok(source.includes(`id="${anchor}"`), anchor);
  }
  const wire = source.slice(source.indexOf('id="wire-examples"'), source.indexOf('id="cancellation"'));
  const messages = [...wire.matchAll(/<code class="language-json">([\s\S]*?)<\/code>/g)]
    .flatMap(([, lines]) => decode(lines).split('\n').map(line => JSON.parse(line)));
  assert.deepEqual(messages.filter(message => message.method).map(message => message.method),
    ['initialize', 'call', '$/cancel', 'shutdown']);
  assert.equal(messages.find(message => message.method === '$/cancel').params.id,
    messages.find(message => message.method === 'call').id);
});

test('the server guide preserves published section anchors', () => {
  const source = read(servers);
  for (const anchor of ['intro', 'overview', 'quickstart', 'mcp-stdio', 'mcp-http', 'async',
    'resume', 'resources', 'a2a', 'clients']) {
    assert.ok(source.includes(`id="${anchor}"`), anchor);
  }
});

test('the Studio guide preserves section anchors and annotates the window tour', () => {
  const source = read(studio);
  for (const anchor of ['intro', 'model', 'install', 'tour', 'files', 'mapping', 'editing',
    'inspector', 'tools', 'code', 'running', 'mcp', 'example', 'limits']) {
    assert.ok(source.includes(`id="${anchor}"`), anchor);
  }
  const pins = [...source.matchAll(/class="studio-pin" href="#([^"]+)"/g)].map(([, target]) => target);
  const controls = [...source.matchAll(/<li id="(tour-[^"]+)"/g)].map(([, id]) => id);
  assert.equal(pins.length, 9);
  assert.deepEqual(pins, controls);
});

test('the server guide examples lint and both stdio modes run Triage',
  { skip: !process.env.MHL_BIN }, () => {
    const source = read(servers);
    const binary = path.resolve(process.env.MHL_BIN);
    const cwd = fs.mkdtempSync(path.join(os.tmpdir(), 'mhl-server-docs-'));
    try {
      const examples = source.matchAll(/<code class="language-mhl" data-example="([^"]+)">([\s\S]*?)<\/code>/g);
      for (const [, name, code] of examples) fs.writeFileSync(path.join(cwd, name), decode(code) + '\n');
      const lint = spawnSync(binary, ['lint', cwd], { cwd, encoding: 'utf8', timeout: 15000 });
      assert.equal(lint.status, 0, lint.stdout + lint.stderr);

      const section = source.slice(source.indexOf('id="mcp-stdio"'), source.indexOf('id="mcp-http"'));
      const tabs = [...section.matchAll(/<code class="language-sh">([\s\S]*?)<\/code>/g)];
      assert.equal(tabs.length, 2);
      for (const [, shell] of tabs) {
        const input = [...shell.matchAll(/^  '(\{.*\})' \\$/gm)].map(([, message]) => decode(message)).join('\n');
        const result = spawnSync(binary, ['serve', 'mcp', cwd], { cwd, input: input + '\n', encoding: 'utf8', timeout: 15000 });
        assert.equal(result.status, 0, result.stderr);
        const replies = result.stdout.trim().split('\n').map(line => JSON.parse(line));
        assert.ok(replies.every(reply => !reply.error), JSON.stringify(replies));
        assert.equal(replies.at(-1).result.structuredContent.priority, 'urgent');
      }
    } finally {
      fs.rmSync(cwd, { recursive: true, force: true });
    }
  });

test('legacy URLs route directly to the matching topic in the unified reference', () => {
  const cases = {
    'Docs-Specification.dc.html': {
      '': '', '#syntax': '#syntactic-grammar', '#types': '#syntax',
      '#extensions': '#extension', '#pipelines': '#pipeline',
      '#context': '#context', '#parallel-join': '#parallel-join', '#annex-a': '#annex-a',
    },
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

test('reference.html sends a fragment it does not have to the unified reference', () => {
  // reference.html used to forward every link to Docs-Reference.dc.html; it is the summary now.
  const page = read('reference.html');
  const ids = [...page.matchAll(/\bid="([^"]+)"/g)].map(([, id]) => id);
  const script = [...page.matchAll(/<script>([\s\S]*?)<\/script>/g)].map(([, body]) => body)
    .find(body => body.includes('Docs-Reference.dc.html'));
  assert.ok(script, 'reference.html lost its forwarder');
  const base = 'https://example.test/mhl/';
  for (const [hash, forwarded] of [['', false], ['#stdlib', false], ['#cli', false], ['#syntax', true], ['#pipeline', true]]) {
    let destination;
    const location = new URL('reference.html?tag=docs' + hash, base);
    location.replace = href => { destination = new URL(href, location.href).href; };
    const document = { getElementById: id => (ids.includes(id) ? {} : null) };
    vm.runInNewContext(script, { location, document, decodeURIComponent });
    assert.equal(destination, forwarded ? base + reference + '?tag=docs' + hash : undefined, hash);
    if (forwarded) assert.ok(html.includes(`id="${hash.slice(1)}"`), hash);
  }
});

for (const page of [reference, extensions, servers, studio]) {
test(page + ' tables define row and column headers for the narrow layout', () => {
  const source = read(page);
  const tables = [...source.matchAll(/<table class="doc-table[^"]*">\s*<thead>([\s\S]*?)<\/thead>\s*<tbody>([\s\S]*?)<\/tbody>/g)];
  assert.equal(tables.length, [...source.matchAll(/<table class="doc-table/g)].length);
  assert.ok(tables.length > 0);
  for (const [, head, body] of tables) {
    const columns = [...head.matchAll(/<th scope="col"[ >]/g)].length;
    assert.ok(columns >= 2);
    for (const [, row] of body.matchAll(/<tr>([\s\S]*?)<\/tr>/g)) {
      assert.match(row.trimStart(), /^<th scope="row"[ >]/);
      assert.equal([...row.matchAll(/<t[hd](?:\s|>)/g)].length, columns);
    }
  }
});
}

test('Studio code tabs lint and the support example branches and resumes as shown',
  { skip: !process.env.MHL_BIN }, () => {
    const binary = path.resolve(process.env.MHL_BIN);
    const cwd = fs.mkdtempSync(path.join(os.tmpdir(), 'mhl-studio-docs-'));
    const invoke = (...args) => {
      const result = spawnSync(binary, args, { cwd, encoding: 'utf8', timeout: 15000 });
      assert.equal(result.status, 0, [args.join(' '), result.error, result.stdout, result.stderr].join('\n'));
      return result.stdout;
    };
    const run = (file, ...args) => JSON.parse(invoke('run', file, '--format', 'json', ...args));
    try {
      const examples = read(studio).matchAll(/<code class="language-mhl" data-example="([^"]+)">([\s\S]*?)<\/code>/g);
      for (const [, name, code] of examples) {
        const filename = path.join(cwd, name);
        fs.mkdirSync(path.dirname(filename), { recursive: true });
        fs.writeFileSync(filename, decode(code) + '\n');
      }
      assert.match(invoke('lint', '.'), /No problems found/);
      assert.match(invoke('test', 'reply_format.mh'), /1 passed, 0 failed/);
      assert.deepEqual(run('choose.mh', '--input', 'urgent=true').executed, ['Choose', 'Review']);
      assert.deepEqual(run('route.mh').executed, ['Choose', 'Answer']);
      assert.deepEqual(run('support_triage.mh', '--input', 'ticket=hello').executed,
        ['Normalize', 'Classify', 'AutoReply', 'Send']);

      // The urgent demo's two agents use a POSIX shell.
      if (process.platform !== 'win32') {
        const session = ['--session', 'support-demo'];
        const paused = run('support_triage.mh', ...session);
        assert.equal(paused.paused, true);
        assert.equal(paused.executed.at(-1), 'Approve');
        assert.ok(paused.executed.includes('DraftEmpathetic') && paused.executed.includes('DraftConcise'));
        assert.equal(paused.awaiting.type, 'Review');
        const resumed = run('support_triage.mh', ...session, '--resume', '--decision', '{"action": "Approve"}');
        assert.deepEqual(resumed.executed, ['Approve', 'Send']);
        assert.equal(resumed.vars.urgency, 4);
        assert.equal(resumed.vars.sent, true);
      }
    } finally {
      fs.rmSync(cwd, { recursive: true, force: true });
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
