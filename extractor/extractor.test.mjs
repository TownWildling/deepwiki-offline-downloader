import test from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, writeFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const require = createRequire(import.meta.url);
const extractor = require('./deepwiki-extractor.user.js');

function makeTChunk(id, text) {
  const byteLen = Buffer.byteLength(text, 'utf8');
  return `${id}:T${byteLen.toString(16)},${text}`;
}

function wrapNextFHtml(chunks) {
  const scripts = chunks
    .map((c) => `<script>self.__next_f.push([1,${JSON.stringify(c)}])</script>`)
    .join('\n');
  return `<!doctype html><html><body>${scripts}</body></html>`;
}

function mockResponse({ status = 200, headers = {}, body = '' }) {
  const hdrMap = new Map(
    Object.entries(headers).map(([k, v]) => [k.toLowerCase(), String(v)])
  );
  return {
    status,
    ok: status >= 200 && status < 300,
    headers: {
      get(name) {
        return hdrMap.get(String(name).toLowerCase()) ?? null;
      },
    },
    async text() {
      return typeof body === 'string' ? body : Buffer.from(body).toString('utf8');
    },
    async arrayBuffer() {
      if (body instanceof Uint8Array) {
        return body.buffer.slice(body.byteOffset, body.byteOffset + body.byteLength);
      }
      const buf = Buffer.from(String(body), 'utf8');
      return buf.buffer.slice(buf.byteOffset, buf.byteOffset + buf.byteLength);
    },
  };
}

test('parseWikiFromHtml resolves UTF-8 T-chunks across split __next_f pushes', () => {
  const md1 = '# 概览 — Overview 🚀\n\nCafé résumé line with [README.md:1-3]().\n';
  const md2 = '## Setup\n\nSecond page immediately following first T-chunk.\n';
  // Concatenate two T-chunks with NO separator newline to test exact UTF-8 byte slicing
  const combinedChunks = makeTChunk('17', md1) + makeTChunk('1a', md2) + '\n';
  const wikiRow =
    '14:' +
    JSON.stringify([
      '$',
      'div',
      null,
      {
        wiki: {
          metadata: {
            repo_name: 'awesome',
            repo_full_name: 'sindresorhus/awesome',
            commit_hash: 'c4919d3',
            full_commit_sha: 'c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90',
            generated_at: '2026-12-08T12:00:00Z',
          },
          pages: [
            { page_plan: { id: '1', title: 'Overview' }, content: '$17' },
            { page_plan: { id: '1.1', title: 'Setup' }, content: '$1a' },
          ],
        },
      },
    ]) +
    '\n';

  // Split across two separate __next_f.push calls
  const splitAt = Math.floor(combinedChunks.length / 2);
  const html = wrapNextFHtml([
    combinedChunks.slice(0, splitAt),
    combinedChunks.slice(splitAt) + wikiRow,
  ]);

  const parsed = extractor.parseWikiFromHtml(html);
  assert.equal(parsed.metadata.repo_full_name, 'sindresorhus/awesome');
  assert.equal(parsed.metadata.full_commit_sha, 'c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90');
  assert.equal(parsed.pages.length, 2);
  assert.equal(parsed.pages[0].content, md1);
  assert.equal(parsed.pages[1].content, md2);
});

test('buildTocTree constructs nested tree in order and honors sidebar slugs', () => {
  const pages = [
    { id: '1', title: 'Overview' },
    { id: '1.1', title: 'Getting Started and Build Setup' },
    { id: '1.2', title: 'App Startup' },
    { id: '4', title: 'Data Layer' },
    { id: '4.3', title: 'Sync Engine' },
    { id: '4.3.1', title: 'Conflict Resolution' },
  ];
  const sidebarSlugs = {
    '1.2': '1.2-custom-startup-slug',
    '4.3': '4.3-sync-engine:-workers-(rust)',
  };
  const { toc } = extractor.buildTocTree(pages, sidebarSlugs);

  assert.equal(toc.length, 2);
  assert.equal(toc[0].slug, '1-overview');
  assert.equal(toc[0].children.length, 2);
  assert.equal(toc[0].children[0].slug, '1.1-getting-started-and-build-setup');
  assert.equal(toc[0].children[0].file, 'articles/1.1-getting-started-and-build-setup.md');
  assert.equal(toc[0].children[1].slug, '1.2-custom-startup-slug');
  assert.equal(toc[1].id, '4');
  assert.equal(toc[1].children[0].id, '4.3');
  assert.equal(toc[1].children[0].slug, '4.3-sync-engine-workers-rust');
  assert.equal(toc[1].children[0].file, 'articles/4.3-sync-engine-workers-rust.md');
  assert.equal(toc[1].children[0].children[0].id, '4.3.1');
  assert.equal(toc[1].children[0].children[0].slug, '4.3.1-conflict-resolution');
});

test('extractDiagrams extracts mermaid blocks 1-based while preserving inline markdown', () => {
  const md = [
    '# Architecture',
    '',
    '```mermaid',
    'flowchart TD',
    '  A --> B',
    '```',
    '',
    'See [src/main.go:10-25]() and [README.md](README.md).',
    '',
    '```js',
    'console.log("not a diagram");',
    '```',
    '',
    '```mermaid',
    'sequenceDiagram',
    '  Client->>Server: GET',
    '```',
  ].join('\n');

  const { diagrams, files } = extractor.extractDiagrams(md, '1-overview');
  assert.equal(diagrams.length, 2);
  assert.deepEqual(diagrams[0], {
    article_slug: '1-overview',
    index: 1,
    format: 'mermaid',
    file: 'diagrams/1-overview-1.mmd',
  });
  assert.deepEqual(diagrams[1], {
    article_slug: '1-overview',
    index: 2,
    format: 'mermaid',
    file: 'diagrams/1-overview-2.mmd',
  });
  assert.equal(files[0].content, 'flowchart TD\n  A --> B\n');
  assert.equal(files[1].content, 'sequenceDiagram\n  Client->>Server: GET\n');
});

test('parseRetryAfter handles seconds (>60s) and HTTP-date accurately', () => {
  const now = Date.UTC(2026, 11, 8, 18, 0, 0);
  assert.equal(extractor.parseRetryAfter('75', now), 75000);
  assert.equal(extractor.parseRetryAfter('180', now), 180000);
  assert.equal(extractor.parseRetryAfter('0', now), 0);
  assert.equal(extractor.parseRetryAfter('Tue, 08 Dec 2026 18:01:35 GMT', now), 95000);
  assert.equal(extractor.parseRetryAfter('Tue, 08 Dec 2026 17:59:00 GMT', now), 0);
  assert.equal(extractor.parseRetryAfter('invalid-header', now), null);
  assert.equal(extractor.parseRetryAfter(null, now), null);
});

test('fetchWithRetry waits full >60s Retry-After on 429 and retries cleanly', async () => {
  const now = Date.UTC(2026, 11, 8, 18, 0, 0);
  let calls = 0;
  let sleptMs = 0;
  const pauseEvents = [];

  const resp = await extractor.fetchWithRetry('https://deepwiki.com/a/b/2-page', {
    nowFn: () => now,
    sleepFn: async (ms) => {
      sleptMs += ms;
    },
    onPause: (secs, reason) => {
      if (secs > 0) pauseEvents.push({ secs, reason });
    },
    fetchFn: async () => {
      calls++;
      if (calls === 1) {
        return mockResponse({ status: 429, headers: { 'Retry-After': '75' } });
      }
      return mockResponse({ status: 200, body: 'ok' });
    },
  });

  assert.equal(calls, 2);
  assert.equal(await resp.text(), 'ok');
  assert.equal(sleptMs, 75000);
  assert.equal(pauseEvents[0].secs, 75);
  assert.equal(pauseEvents[0].reason, 'Retry-After');
});

test('extractArchive aborts cleanly without returning partial archive on failure', async () => {
  const wikiRow = `14:${JSON.stringify({
    wiki: {
      metadata: {
        repo_name: 'demo',
        repo_full_name: 'acme/demo',
        commit_hash: 'abc1234',
      },
      pages: [
        { page_plan: { id: '1', title: 'Overview' }, content: '$17' },
        { page_plan: { id: '2', title: 'Missing Page' }, content: '$99' },
      ],
    },
  })}\n`;
  const html = wrapNextFHtml([makeTChunk('17', '# Overview\n') + '\n' + wikiRow]);

  await assert.rejects(
    () =>
      extractor.extractArchive({
        html,
        repoUrl: 'https://deepwiki.com/acme/demo',
        delaySeconds: 0,
        maxRetries: 1,
        backoffFloorMs: 10,
        sleepFn: async () => {},
        fetchFn: async () => mockResponse({ status: 404 }),
      }),
    /HTTP 404/
  );
});

test('extractArchive builds valid ZIP readable by Python zipfile with schema v1 layout', async () => {
  const md1 = [
    '# Overview',
    '',
    '```mermaid',
    'graph LR',
    '  A --> B',
    '```',
    '',
    'Code ref: [lib/app.dart:10-25]() and [handler](lib/app.dart#L10-L25).',
  ].join('\n');

  const md2 = '# Details — UTF-8 ✅\n\nFetched sequentially.\n';

  const initialWikiRow = `14:${JSON.stringify({
    wiki: {
      metadata: {
        repo_name: 'awesome',
        repo_full_name: 'sindresorhus/awesome',
        commit_hash: 'c4919d3',
        full_commit_sha: 'c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90',
        generated_at: '2026-12-08T12:00:00Z',
      },
      pages: [
        { page_plan: { id: '1', title: 'Overview' }, content: '$17' },
        { page_plan: { id: '1.1', title: 'Details' }, content: '$18' },
      ],
    },
  })}\n`;

  // Note: $18 is intentionally omitted from initial HTML to test sequential fallback.
  const initialHtml = wrapNextFHtml([makeTChunk('17', md1) + '\n' + initialWikiRow]);
  const page2Html = wrapNextFHtml([makeTChunk('18', md2) + '\n' + initialWikiRow]);

  const fetchedUrls = [];
  const progressEvents = [];
  let totalSleptMs = 0;

  const result = await extractor.extractArchive({
    html: initialHtml,
    repoUrl: 'https://deepwiki.com/sindresorhus/awesome',
    delaySeconds: 3,
    nowFn: () => Date.UTC(2026, 11, 8, 18, 0, 0),
    sleepFn: async (ms) => {
      totalSleptMs += ms;
    },
    onProgress: (event) => progressEvents.push(event),
    fetchFn: async (url) => {
      fetchedUrls.push(url);
      if (url === 'https://deepwiki.com/sindresorhus/awesome/1.1-details') {
        return mockResponse({ status: 200, body: page2Html });
      }
      return mockResponse({ status: 404 });
    },
  });

  assert.equal(result.zipFilename, 'sindresorhus-awesome-deepwiki.zip');
  // Only 1 fetch: missing page 1.1.
  assert.deepEqual(fetchedUrls, [
    'https://deepwiki.com/sindresorhus/awesome/1.1-details',
  ]);
  assert.equal(totalSleptMs, 0);
  assert.deepEqual(progressEvents, [
    { phase: 'page', current: 1, total: 2, title: 'sindresorhus/awesome' },
    { phase: 'page', current: 2, total: 2, title: 'sindresorhus/awesome' },
    { phase: 'packing', title: 'sindresorhus/awesome', files: 4 },
    { phase: 'done', filename: 'sindresorhus-awesome-deepwiki.zip', pages: 2, diagrams: 1 },
  ]);

  // Verify ZIP structure and contents using Python zipfile.
  const dir = mkdtempSync(join(tmpdir(), 'deepwiki-zip-test-'));
  try {
    const zipPath = join(dir, result.zipFilename);
    writeFileSync(zipPath, result.zipBytes);

    const pyScript = `
import json, sys, zipfile
with zipfile.ZipFile(sys.argv[1], 'r') as zf:
    bad = zf.testzip()
    assert bad is None, f'corrupt entry: {bad}'
    names = sorted(zf.namelist())
    manifest = json.loads(zf.read('manifest.json').decode('utf-8'))
    art1 = zf.read('articles/1-overview.md').decode('utf-8')
    art2 = zf.read('articles/1.1-details.md').decode('utf-8')
    diag1 = zf.read('diagrams/1-overview-1.mmd').decode('utf-8')
    print(json.dumps({
        'names': names,
        'manifest': manifest,
        'art1': art1,
        'art2': art2,
        'diag1': diag1,
    }))
`;
    const stdout = execFileSync('python3', ['-c', pyScript, zipPath], { encoding: 'utf8' });
    const inspected = JSON.parse(stdout);

    assert.deepEqual(inspected.names, [
      'articles/1-overview.md',
      'articles/1.1-details.md',
      'diagrams/1-overview-1.mmd',
      'manifest.json',
    ]);
    assert.equal(inspected.manifest.schema_version, 1);
    assert.equal(inspected.manifest.owner, 'sindresorhus');
    assert.equal(inspected.manifest.repo, 'awesome');
    assert.equal(inspected.manifest.commit_hash, 'c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90');
    assert.equal(inspected.manifest.extracted_at, '2026-12-08T18:00:00Z');
    assert.equal(inspected.manifest.toc.length, 1);
    assert.equal(inspected.manifest.toc[0].children.length, 1);
    assert.deepEqual(inspected.manifest.assets, []);
    assert.equal(inspected.manifest.diagrams.length, 1);
    assert.equal(inspected.manifest.diagrams[0].file, 'diagrams/1-overview-1.mmd');

    assert.ok(inspected.art1.includes('[lib/app.dart:10-25]()'));
    assert.ok(inspected.art1.includes('[handler](lib/app.dart#L10-L25)'));
    assert.ok(inspected.art1.includes('```mermaid\ngraph LR\n  A --> B\n```'));
    assert.equal(inspected.art2, md2);
    assert.equal(inspected.diag1, 'graph LR\n  A --> B\n');
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('extractArchive refetches active repo HTML when DOM holds stale SPA repo payload', async () => {
  const staleWikiRow = `14:${JSON.stringify({
    wiki: {
      metadata: {
        repo_full_name: 'oldowner/oldrepo',
        commit_hash: '1111111',
      },
      pages: [{ page_plan: { id: '1', title: 'Old' }, content: '$17' }],
    },
  })}\n`;
  const freshWikiRow = `14:${JSON.stringify({
    wiki: {
      metadata: {
        repo_full_name: 'sindresorhus/awesome',
        commit_hash: 'c4919d35',
      },
      pages: [{ page_plan: { id: '1', title: 'Awesome Overview' }, content: '$17' }],
    },
  })}\n`;

  const staleHtml = wrapNextFHtml([makeTChunk('17', '# Old\n') + '\n' + staleWikiRow]);
  const freshHtml = wrapNextFHtml([makeTChunk('17', '# Awesome\n') + '\n' + freshWikiRow]);
  const fetchedUrls = [];

  const result = await extractor.extractArchive({
    html: staleHtml,
    repoUrl: 'https://deepwiki.com/sindresorhus/awesome',
    delaySeconds: 0,
    fetchFn: async (url) => {
      fetchedUrls.push(url);
      if (url === 'https://deepwiki.com/sindresorhus/awesome') {
        return mockResponse({ status: 200, body: freshHtml });
      }
      return mockResponse({ status: 404 });
    },
  });

  assert.deepEqual(fetchedUrls, ['https://deepwiki.com/sindresorhus/awesome']);
  assert.equal(result.zipFilename, 'sindresorhus-awesome-deepwiki.zip');
  assert.equal(result.manifest.owner, 'sindresorhus');
  assert.equal(result.manifest.repo, 'awesome');
  assert.equal(result.manifest.commit_hash, 'c4919d35');
});

test('extractArchive parses host-prefixed repo_full_name (github.com/owner/repo)', async () => {
  const wikiRow = `14:${JSON.stringify({
    wiki: {
      metadata: {
        repo_name: 'sindresorhus/awesome',
        repo_full_name: 'github.com/sindresorhus/awesome',
        commit_hash: 'c4919d35',
        full_commit_sha: 'c4919d35a1b2c3d4e5f60718293a4b5c6d7e8f90',
      },
      pages: [{ page_plan: { id: '1', title: 'Overview' }, content: '$17' }],
    },
  })}\n`;
  const html = wrapNextFHtml([makeTChunk('17', '# Overview\n') + '\n' + wikiRow]);

  const result = await extractor.extractArchive({
    html,
    repoUrl: 'https://deepwiki.com/sindresorhus/awesome',
    delaySeconds: 0,
  });

  assert.equal(result.zipFilename, 'sindresorhus-awesome-deepwiki.zip');
  assert.equal(result.manifest.owner, 'sindresorhus');
  assert.equal(result.manifest.repo, 'awesome');
  assert.equal(result.manifest.title, 'sindresorhus/awesome');
  assert.equal(result.manifest.deepwiki_url, 'https://deepwiki.com/sindresorhus/awesome');
  assert.equal(result.manifest.github_url, 'https://github.com/sindresorhus/awesome');
});

test('parseWikiFromHtml handles direct wiki rows and buildTocTree deduplicates slugs cleanly', () => {
  const wikiRow =
    '14:' +
    JSON.stringify({
      metadata: { repo_full_name: 'sindresorhus/awesome', commit_hash: 'abc1234' },
      pages: [
        { page_plan: { id: '1', title: 'Overview' }, content: '# One\n' },
        { page_plan: { id: '2', title: 'Overview' }, content: '# Two\n' },
      ],
    }) +
    '\n';
  const html = wrapNextFHtml([wikiRow]);
  const parsed = extractor.parseWikiFromHtml(html);
  assert.equal(parsed.pages.length, 2);
  assert.equal(parsed.pages[0].content, '# One\n');

  const { toc } = extractor.buildTocTree([
    { id: '1', title: 'Intro', slug: 'dup-slug' },
    { id: '2', title: 'Intro Copy', slug: 'dup-slug' },
  ]);
  assert.equal(toc[0].slug, 'dup-slug');
  assert.equal(toc[1].slug, 'dup-slug-2');
  assert.deepEqual(Object.keys(toc[0]).sort(), ['file', 'id', 'slug', 'title']);
});

test('extractDiagrams handles tilde fences and ignores shorter closing fences', () => {
  const md = ['~~~~mermaid', 'graph TD', '~~~', '  A --> B', '~~~~'].join('\n');
  const { diagrams, files } = extractor.extractDiagrams(md, '1-overview');
  assert.equal(diagrams.length, 1);
  assert.equal(files[0].content, 'graph TD\n~~~\n  A --> B\n');
});

test('parseOwnerRepo handles owner/repo, dotted repo names, and host prefixes', () => {
  assert.deepEqual(extractor.parseOwnerRepo('sindresorhus/awesome'), {
    owner: 'sindresorhus',
    repo: 'awesome',
  });
  assert.deepEqual(extractor.parseOwnerRepo('owner/repo.js'), {
    owner: 'owner',
    repo: 'repo.js',
  });
  assert.deepEqual(extractor.parseOwnerRepo('https://deepwiki.com/sindresorhus/awesome/1-overview'), {
    owner: 'sindresorhus',
    repo: 'awesome',
  });
  assert.equal(extractor.parseOwnerRepo('owner/repo/extra'), null);
});

test('parseWikiFromHtml locates wiki payloads nested inside wrapped RSC rows', () => {
  const wiki = {
    metadata: { repo_full_name: 'sindresorhus/awesome', commit_hash: 'abc1234' },
    pages: [{ page_plan: { id: '1', title: 'Overview' }, content: '# Wrapped\n' }],
  };
  const cases = [
    ['$', 'div', null, { children: { wiki } }],
    { data: { wiki } },
    ['$', 'div', null, { children: [['$', 'span', null, {}], ['$', 'section', null, { data: wiki }]] }],
    ['$', 'div', null, { children: '...' }, wiki],
    ['$', 'div', null, null, { wiki }],
    [['$', 'div', null, null], ['$', 'section', null, { wiki }]],
  ];

  for (const row of cases) {
    const html = wrapNextFHtml([`14:${JSON.stringify(row)}\n`]);
    const parsed = extractor.parseWikiFromHtml(html);
    assert.equal(parsed.metadata.repo_full_name, 'sindresorhus/awesome');
    assert.equal(parsed.pages.length, 1);
    assert.equal(parsed.pages[0].content, '# Wrapped\n');
  }
});

test('parseWikiFromHtml skips decoy metadata/pages and non-payload wiki objects', () => {
  const realWiki = {
    metadata: { repo_full_name: 'sindresorhus/awesome', commit_hash: 'abc1234' },
    pages: [{ page_plan: { id: '1', title: 'Overview' }, content: '# Real\n' }],
  };
  const directPageWiki = {
    metadata: { repo_full_name: 'sindresorhus/awesome', commit_hash: 'abc1234' },
    pages: [{ id: '1', title: 'Overview', content: '# Real\n' }],
  };
  const decoyBeforeReal = [
    {
      props: { metadata: { note: 'not a wiki' }, pages: ['not-objects'] },
      data: { wiki: realWiki },
    },
    {
      wiki: { title: 'decoy', pages: [{ id: '1' }] },
      payload: realWiki,
    },
    {
      props: { metadata: { note: 'not a wiki' }, pages: [] },
      data: directPageWiki,
    },
  ];

  for (const row of decoyBeforeReal) {
    const html = wrapNextFHtml([`14:${JSON.stringify(row)}\n`]);
    const parsed = extractor.parseWikiFromHtml(html);
    assert.equal(parsed.metadata.repo_full_name, 'sindresorhus/awesome');
    assert.equal(parsed.pages.length, 1);
    assert.equal(parsed.pages[0].content, '# Real\n');
  }

  const decoyOnlyHtml = wrapNextFHtml([
    `14:${JSON.stringify({ metadata: { note: 'not a wiki' }, pages: ['not-objects'] })}\n`,
  ]);
  assert.throws(() => extractor.parseWikiFromHtml(decoyOnlyHtml), /Could not locate DeepWiki payload/);
});

test('buildTocTree normalizes dots and underscores in fallback titles and keeps baseSlug as sourceSlug', () => {
  const { toc, nodes } = extractor.buildTocTree([
    { id: '1.1', title: 'Next.js Setup' },
    { id: '1.2', title: 'snake_case Module' },
    { id: '1.1', title: 'Next.js Setup' },
  ]);

  assert.equal(toc[0].slug, '1.1-next-js-setup');
  assert.equal(toc[1].slug, '1.2-snake-case-module');
  assert.equal(toc[2].slug, '1.1-next-js-setup-2');
  assert.equal(nodes[2].sourceSlug, '1.1-next-js-setup');
});

test('parseWikiFromHtml accepts lazy payloads with null or omitted content', () => {
  const lazyCases = [
    {
      metadata: { repo_full_name: 'sindresorhus/awesome', commit_hash: 'abc1234' },
      pages: [{ page_plan: { id: '1', title: 'Overview' }, content: null }],
    },
    {
      metadata: { repo_full_name: 'sindresorhus/awesome', commit_hash: 'abc1234' },
      pages: [{ id: '1', title: 'Overview' }],
    },
  ];

  for (const wiki of lazyCases) {
    const html = wrapNextFHtml([`14:${JSON.stringify({ wiki })}\n`]);
    const parsed = extractor.parseWikiFromHtml(html);
    assert.equal(parsed.pages.length, 1);
    assert.equal(parsed.pages[0].resolved, false);
    assert.equal(parsed.pages[0].content, '');
  }
});
