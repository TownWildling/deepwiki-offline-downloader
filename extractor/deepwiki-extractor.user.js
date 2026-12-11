// ==UserScript==
// @name         DeepWiki Archive Extractor
// @namespace    https://deepwiki.com/
// @version      0.3.0
// @license      MIT
// @description  Export complete DeepWiki repositories (TOC, Markdown, diagrams) as a portable schema v1 ZIP archive.
// @match        https://deepwiki.com/*/*
// @grant        GM_getValue
// @grant        GM_setValue
// @grant        GM_registerMenuCommand
// @run-at       document-idle
// ==/UserScript==

(function () {
  'use strict';

  const DEFAULT_DELAY_SECONDS = 3;
  const STORAGE_KEY_DELAY = 'dw_extractor_delay_seconds';
  const EXPORT_BUTTON_ID = 'dw-export-zip-btn';
  const LOCATION_EVENT = 'dw-extractor-location-change';

  const DIAGRAM_EXTENSIONS = {
    mermaid: 'mmd',
    plantuml: 'puml',
    dot: 'dot',
    graphviz: 'dot',
    d2: 'd2',
  };

  const textEncoder = new TextEncoder();
  const textDecoder = new TextDecoder('utf-8');

  /**
   * Extract and concatenate all Next.js App Router RSC flight payloads from HTML.
   * @param {string} html
   * @returns {string}
   */
  function extractNextFlightStream(html) {
    const chunks = [];
    const re = /self\.__next_f\.push\(\s*\[\s*1\s*,\s*"((?:\\.|[^"\\])*)"\s*\]\s*\)/g;
    let match;
    while ((match = re.exec(html)) !== null) {
      try {
        const decoded = JSON.parse('"' + match[1] + '"');
        chunks.push(decoded);
      } catch (_) {
        // Skip malformed script chunks.
      }
    }
    return chunks.join('');
  }

  /**
   * Parse concatenated Next.js RSC flight stream into text chunks (`<id>:T<hexlen>,<utf8>`) and JSON rows.
   * Uses exact UTF-8 byte lengths for T-chunks so adjacent chunks without newlines parse cleanly.
   * @param {string} stream
   * @returns {{ textChunks: Map<string, string>, jsonRows: Array<{ id: string, value: any }> }}
   */
  function parseRscStream(stream) {
    const bytes = textEncoder.encode(stream);
    const len = bytes.length;
    const textChunks = new Map();
    const jsonRows = [];

    let pos = 0;
    while (pos < len) {
      while (pos < len && (bytes[pos] === 0x0a || bytes[pos] === 0x0d)) {
        pos++;
      }
      if (pos >= len) break;

      // Parse hex row ID before ':'
      const idStart = pos;
      while (pos < len && bytes[pos] !== 0x3a && bytes[pos] !== 0x0a) {
        pos++;
      }
      if (pos >= len || bytes[pos] !== 0x3a) {
        while (pos < len && bytes[pos] !== 0x0a) pos++;
        continue;
      }
      const id = textDecoder.decode(bytes.subarray(idStart, pos)).trim();
      pos++; // skip ':'
      if (pos >= len) break;

      // Check for T-chunk: `<id>:T<hexLen>,<exact utf8 bytes>`
      if (bytes[pos] === 0x54) {
        let commaPos = pos + 1;
        while (commaPos < len && bytes[commaPos] !== 0x2c && bytes[commaPos] !== 0x0a) {
          commaPos++;
        }
        if (commaPos < len && bytes[commaPos] === 0x2c) {
          const hexStr = textDecoder.decode(bytes.subarray(pos + 1, commaPos));
          if (/^[0-9a-fA-F]+$/.test(hexStr)) {
            const byteLen = parseInt(hexStr, 16);
            const payloadStart = commaPos + 1;
            const payloadEnd = Math.min(len, payloadStart + byteLen);
            const text = textDecoder.decode(bytes.subarray(payloadStart, payloadEnd));
            textChunks.set(id, text);
            pos = payloadEnd;
            continue;
          }
        }
      }

      // Otherwise read to end of line and attempt JSON parse
      const lineStart = pos;
      while (pos < len && bytes[pos] !== 0x0a) {
        pos++;
      }
      const lineStr = textDecoder.decode(bytes.subarray(lineStart, pos)).trim();
      if (lineStr.startsWith('{') || lineStr.startsWith('[')) {
        try {
          jsonRows.push({ id, value: JSON.parse(lineStr) });
        } catch (_) {
          // Non-JSON RSC row.
        }
      }
    }

    return { textChunks, jsonRows };
  }

  function isWikiPage(entry) {
    if (!entry || typeof entry !== 'object') return false;
    const hasPlan = Boolean(entry.page_plan && typeof entry.page_plan === 'object');
    const plan = hasPlan ? entry.page_plan : entry;
    if (plan.id === undefined || plan.id === null || String(plan.id).trim() === '') return false;
    if (typeof entry.content === 'string') return true;
    return (entry.content === undefined || entry.content === null) && (hasPlan || Boolean(String(plan.title || '').trim()));
  }

  function isWikiPayload(obj) {
    return Boolean(
      obj &&
      typeof obj === 'object' &&
      obj.metadata &&
      typeof obj.metadata === 'object' &&
      Array.isArray(obj.pages) &&
      obj.pages.some(isWikiPage)
    );
  }

  /**
   * Recursively locate the `{ metadata, pages }` wiki object inside an RSC JSON row.
   * @param {any} node
   * @returns {object|null}
   */
  function findWikiObject(node) {
    if (!node || typeof node !== 'object') return null;
    if (Array.isArray(node)) {
      for (const item of node) {
        const found = findWikiObject(item);
        if (found) return found;
      }
      return null;
    }
    if (isWikiPayload(node.wiki)) {
      return node.wiki;
    }
    if (isWikiPayload(node)) {
      return node;
    }
    for (const value of Object.values(node)) {
      const found = findWikiObject(value);
      if (found) return found;
    }
    return null;
  }

  /**
   * Resolve a `$<hex>` RSC reference against parsed textChunks.
   * @param {string} val
   * @param {Map<string, string>} textChunks
   * @returns {{ text: string, resolved: boolean }}
   */
  function resolveChunkRef(val, textChunks) {
    if (typeof val !== 'string') return { text: '', resolved: false };
    const refMatch = val.match(/^\$([0-9a-fA-F]+)$/);
    if (refMatch) {
      const key = refMatch[1];
      if (textChunks.has(key)) {
        return { text: textChunks.get(key), resolved: true };
      }
      return { text: '', resolved: false };
    }
    return { text: val, resolved: val.length > 0 };
  }

  /**
   * Parse DeepWiki HTML and extract wiki metadata and pages from RSC flight payloads.
   * @param {string} html
   */
  function parseWikiFromHtml(html) {
    const stream = extractNextFlightStream(html);
    const { textChunks, jsonRows } = parseRscStream(stream);
    let wiki = null;
    for (const row of jsonRows) {
      wiki = findWikiObject(row.value);
      if (wiki) break;
    }
    if (!wiki) {
      throw new Error('Could not locate DeepWiki payload in page HTML');
    }

    const metadata = wiki.metadata || {};
    const pages = (wiki.pages || []).map((entry) => {
      const plan = entry.page_plan || entry;
      const id = String(plan.id || '').trim();
      const title = String(plan.title || '').trim();
      const rawSlug = plan.slug || entry.slug || null;
      const rawContent = typeof entry.content === 'string' ? entry.content : '';
      const resolved = resolveChunkRef(rawContent, textChunks);
      return {
        id,
        title,
        slug: rawSlug,
        content: resolved.text,
        resolved: resolved.resolved,
      };
    });

    return { metadata, pages };
  }

  /**
   * Build a cross-platform filename-safe slug, preferring rawSlug over id + title.
   * @param {string} id
   * @param {string} title
   * @param {string|null|undefined} [rawSlug]
   * @returns {string}
   */
  function filenameSlug(id, title, rawSlug) {
    const cleanTitle = String(title || '').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '');
    const source = rawSlug || [id, cleanTitle].filter(Boolean).join('-');
    const cleaned = String(source || '')
      .replace(/[^a-zA-Z0-9._-]+/g, '-')
      .replace(/-+/g, '-')
      .replace(/^[-.]+|[-.]+$/g, '');
    return cleaned || 'page';
  }

  /**
   * Build a nested TOC tree in exact source order, honoring observed sidebar slugs.
   * @param {Array<{ id: string, title: string, slug?: string|null }>} pages
   * @param {Record<string, string>} [sidebarSlugs]
   */
  function buildTocTree(pages, sidebarSlugs = {}) {
    const toc = [];
    const nodes = [];
    const byId = new Map();
    const usedSlugs = new Set();

    for (const page of pages) {
      const id = String(page.id || '').trim();
      const title = String(page.title || '').trim();
      const rawSlug = (sidebarSlugs && sidebarSlugs[id]) || page.slug || '';
      const baseSlug = filenameSlug(id, title, rawSlug);
      let slug = baseSlug;
      let n = 2;
      while (usedSlugs.has(slug)) {
        slug = `${baseSlug}-${n}`;
        n++;
      }
      usedSlugs.add(slug);
      const tocNode = {
        id,
        title,
        slug,
        file: `articles/${slug}.md`,
        children: [],
      };
      nodes.push({
        id,
        title,
        slug,
        file: tocNode.file,
        sourceSlug: rawSlug || baseSlug,
        content: page.content || '',
        resolved: Boolean(page.resolved),
      });
      if (id) byId.set(id, tocNode);

      let parent = null;
      if (id.includes('.')) {
        const parts = id.split('.');
        while (parts.length > 1) {
          parts.pop();
          const parentId = parts.join('.');
          if (byId.has(parentId)) {
            parent = byId.get(parentId);
            break;
          }
        }
      }
      if (parent) {
        parent.children.push(tocNode);
      } else {
        toc.push(tocNode);
      }
    }

    const pruneEmptyChildren = (list) => {
      for (const n of list) {
        if (n.children && n.children.length > 0) {
          pruneEmptyChildren(n.children);
        } else {
          delete n.children;
        }
      }
    };
    pruneEmptyChildren(toc);

    return { toc, nodes };
  }

  /**
   * Extract fenced diagram blocks (e.g. mermaid) as plain text while keeping markdown intact.
   * @param {string} markdown
   * @param {string} articleSlug
   */
  function extractDiagrams(markdown, articleSlug) {
    const lines = String(markdown || '').split(/\r?\n/);
    const diagrams = [];
    const files = [];
    let closeRe = null;
    let diagramLang = null;
    let buf = [];
    let index = 0;

    for (const line of lines) {
      if (!closeRe) {
        const openMatch = line.match(/^\s*(`{3,}|~{3,})\s*([^\s`~]*)/);
        if (openMatch) {
          const fenceChar = openMatch[1][0];
          const fenceLen = openMatch[1].length;
          closeRe = new RegExp(`^\\s*${fenceChar}{${fenceLen},}\\s*$`);
          const lang = (openMatch[2] || '').toLowerCase();
          if (Object.prototype.hasOwnProperty.call(DIAGRAM_EXTENSIONS, lang)) {
            diagramLang = lang;
            buf = [];
          } else {
            diagramLang = null;
          }
        }
      } else if (closeRe.test(line)) {
        if (diagramLang) {
          index++;
          const ext = DIAGRAM_EXTENSIONS[diagramLang];
          const filePath = `diagrams/${articleSlug}-${index}.${ext}`;
          const content = buf.join('\n') + '\n';
          diagrams.push({
            article_slug: articleSlug,
            index,
            format: diagramLang,
            file: filePath,
          });
          files.push({ path: filePath, content });
        }
        closeRe = null;
        diagramLang = null;
        buf = [];
      } else if (diagramLang) {
        buf.push(line);
      }
    }

    return { diagrams, files };
  }

  /**
   * Parse an HTTP Retry-After header (delta-seconds or HTTP-date) into milliseconds.
   * Never caps server-directed pauses at 60s.
   * @param {string|null|undefined} value
   * @param {number} [nowMs]
   * @returns {number|null}
   */
  function parseRetryAfter(value, nowMs = Date.now()) {
    if (value === null || value === undefined) return null;
    const trimmed = String(value).trim();
    if (!trimmed) return null;
    if (/^\d+$/.test(trimmed)) {
      return parseInt(trimmed, 10) * 1000;
    }
    const dateMs = Date.parse(trimmed);
    if (!Number.isNaN(dateMs)) {
      return Math.max(0, dateMs - nowMs);
    }
    return null;
  }

  function defaultSleep(ms) {
    return new Promise((resolve) => setTimeout(resolve, ms));
  }

  /**
   * Wait for waitMs while ticking a live countdown via onPause(remainingSeconds, reason).
   * @param {number} waitMs
   * @param {string} reason
   * @param {{ sleepFn?: Function, onPause?: Function }} opts
   */
  async function waitWithCountdown(waitMs, reason, opts = {}) {
    if (waitMs <= 0) return;
    const sleepFn = opts.sleepFn || defaultSleep;
    const onPause = opts.onPause || (() => {});
    const stepMs = opts.stepMs > 0 ? opts.stepMs : 1000;

    let remaining = waitMs;
    while (remaining > 0) {
      onPause(Math.ceil(remaining / 1000), reason);
      const step = Math.min(stepMs, remaining);
      await sleepFn(step);
      remaining -= step;
    }
    onPause(0, '');
  }

  /**
   * Fetch a URL with rate-limit (429/503) retry and full Retry-After honoring.
   * @param {string} url
   * @param {object} [opts]
   */
  async function fetchWithRetry(url, opts = {}) {
    const fetchFn = opts.fetchFn || globalThis.fetch.bind(globalThis);
    const nowFn = opts.nowFn || Date.now;
    const maxRetries = opts.maxRetries !== undefined ? opts.maxRetries : 5;
    const backoffFloorMs = opts.backoffFloorMs !== undefined ? opts.backoffFloorMs : 2000;

    for (let attempt = 0; attempt <= maxRetries; attempt++) {
      const resp = await fetchFn(url, { credentials: 'include' });
      if (resp.ok) {
        return resp;
      }
      if (resp.status !== 429 && resp.status !== 503) {
        throw new Error(`HTTP ${resp.status} for ${url}`);
      }
      if (attempt >= maxRetries) {
        throw new Error(`HTTP ${resp.status} for ${url} after ${maxRetries} retries`);
      }
      const retryAfterRaw = resp.headers && resp.headers.get ? resp.headers.get('Retry-After') : null;
      const retryAfterMs = parseRetryAfter(retryAfterRaw, nowFn());
      const waitMs = retryAfterMs !== null ? retryAfterMs : backoffFloorMs * Math.pow(2, attempt);
      const reason = retryAfterMs !== null ? 'Retry-After' : `HTTP ${resp.status} backoff`;
      await waitWithCountdown(waitMs, reason, opts);
    }
  }

  /**
   * Parse owner and repo from "owner/repo", "host/owner/repo", or a full URL.
   * @param {string|null|undefined} raw
   * @returns {{ owner: string, repo: string } | null}
   */
  function parseOwnerRepo(raw) {
    if (!raw || typeof raw !== 'string') return null;
    const cleaned = raw.trim().replace(/^https?:\/\//i, '').replace(/\.git$/i, '');
    const parts = cleaned
      .split('/')
      .map((s) => s.trim())
      .filter(Boolean);
    const hasHost = parts.length >= 3 && (parts[0].includes('.') || parts[0].includes(':'));
    if (hasHost) return { owner: parts[1], repo: parts[2] };
    if (parts.length === 2) return { owner: parts[0], repo: parts[1] };
    return null;
  }

  function repoFromMetadata(meta) {
    if (!meta || typeof meta !== 'object') return null;
    return parseOwnerRepo(meta.repo_full_name) || parseOwnerRepo(meta.repo_name);
  }

  function sameRepo(a, b) {
    return Boolean(
      a && b &&
      a.owner.toLowerCase() === b.owner.toLowerCase() &&
      a.repo.toLowerCase() === b.repo.toLowerCase()
    );
  }

  /**
   * Parse wiki payload from DOM HTML once, refetching fresh HTML if SPA DOM is stale.
   */
  async function loadWikiPayload(html, urlRepo, sequentialFetch, onProgress) {
    let parsed = null;
    if (html) {
      try {
        parsed = parseWikiFromHtml(html);
      } catch (_) {
        // Fall through to refetch when urlRepo is known.
      }
    }
    if (urlRepo && (!parsed || !sameRepo(repoFromMetadata(parsed.metadata), urlRepo))) {
      onProgress({ phase: 'loading', owner: urlRepo.owner, repo: urlRepo.repo });
      const freshUrl = `https://deepwiki.com/${urlRepo.owner}/${urlRepo.repo}`;
      const resp = await sequentialFetch(freshUrl);
      return parseWikiFromHtml(await resp.text());
    }
    return parsed || parseWikiFromHtml(html);
  }

  /**
   * Resolve content for every TOC node, sequentially fetching unresolved pages.
   */
  async function resolvePages(nodes, deepwikiUrl, title, sequentialFetch, onProgress) {
    const resolved = [];
    for (let i = 0; i < nodes.length; i++) {
      const node = nodes[i];
      onProgress({ phase: 'page', current: i + 1, total: nodes.length, title });
      let content = node.content;
      if (!node.resolved) {
        const pageUrl = `${deepwikiUrl}/${node.sourceSlug}`;
        const resp = await sequentialFetch(pageUrl);
        const subParsed = parseWikiFromHtml(await resp.text());
        const match = subParsed.pages.find((p) => p.id === node.id && p.resolved);
        if (!match) {
          throw new Error(`Failed to resolve page content for ${node.slug}`);
        }
        content = match.content;
      }
      resolved.push({ ...node, content });
    }
    return resolved;
  }

  /**
   * Assemble manifest, extracted diagrams, and final schema v1 ZIP bytes.
   */
  function assembleArchive(info, toc, pages, nowFn, onProgress) {
    const zipEntries = [];
    const diagramsManifest = [];
    for (const page of pages) {
      zipEntries.push({ path: page.file, content: page.content });
      const { diagrams, files } = extractDiagrams(page.content, page.slug);
      diagramsManifest.push(...diagrams);
      for (const df of files) {
        zipEntries.push(df);
      }
    }

    const extractedAt = new Date(nowFn()).toISOString().replace(/\.\d{3}Z$/, 'Z');
    const manifest = {
      schema_version: 1,
      owner: info.owner,
      repo: info.repo,
      title: info.title,
      deepwiki_url: info.deepwikiUrl,
      github_url: info.githubUrl,
      commit_hash: info.commitHash,
      extracted_at: extractedAt,
      ...(info.generatedAt ? { generated_at: info.generatedAt } : {}),
      toc,
      assets: [],
      diagrams: diagramsManifest,
    };

    zipEntries.unshift({
      path: 'manifest.json',
      content: JSON.stringify(manifest, null, 2) + '\n',
    });

    onProgress({ phase: 'packing', title: info.title, files: zipEntries.length });
    const zipBytes = buildZip(zipEntries);
    const zipFilename = `${info.owner}-${info.repo}-deepwiki.zip`;
    onProgress({
      phase: 'done',
      filename: zipFilename,
      pages: pages.length,
      diagrams: diagramsManifest.length,
    });

    return {
      zipFilename,
      zipBytes,
      manifest,
      stats: {
        pages: pages.length,
        images: 0,
        diagrams: diagramsManifest.length,
      },
    };
  }

  /**
   * Extract a full DeepWiki repository archive atomically into an in-memory ZIP.
   * Aborts cleanly without returning a partial archive if any request fails.
   * @param {object} opts
   */
  async function extractArchive(opts) {
    const {
      html,
      repoUrl,
      delaySeconds = DEFAULT_DELAY_SECONDS,
      sidebarSlugs = {},
      nowFn = Date.now,
      sleepFn,
      fetchFn,
      onProgress = () => {},
      onPause = () => {},
      maxRetries,
      backoffFloorMs,
    } = opts;

    const cleanRepoUrl = String(repoUrl || '').replace(/\/+$/, '');
    const urlRepo = parseOwnerRepo(cleanRepoUrl);
    const delayMs = Math.max(0, Number(delaySeconds) || 0) * 1000;
    const fetchOpts = { fetchFn, sleepFn, nowFn, onPause, maxRetries, backoffFloorMs };
    let requestsMade = 0;

    const sequentialFetch = async (url) => {
      if (requestsMade > 0 && delayMs > 0) {
        await waitWithCountdown(delayMs, 'request delay', { sleepFn, onPause });
      }
      requestsMade++;
      return fetchWithRetry(url, fetchOpts);
    };

    const parsed = await loadWikiPayload(html, urlRepo, sequentialFetch, onProgress);
    const meta = parsed.metadata || {};
    const parsedRepo = repoFromMetadata(meta) || urlRepo;
    const owner = parsedRepo ? parsedRepo.owner : '';
    const repo = parsedRepo ? parsedRepo.repo : '';
    if (!owner || !repo) {
      throw new Error('Could not determine repository owner/name');
    }

    const commitHash = String(meta.full_commit_sha || meta.commit_hash || '').trim();
    if (!commitHash) {
      throw new Error('Could not determine repository commit hash from DeepWiki payload');
    }

    const info = {
      owner,
      repo,
      title: `${owner}/${repo}`,
      deepwikiUrl: `https://deepwiki.com/${owner}/${repo}`,
      githubUrl: `https://github.com/${owner}/${repo}`,
      commitHash,
      generatedAt: meta.generated_at || '',
    };

    const { toc, nodes } = buildTocTree(parsed.pages, sidebarSlugs);
    const resolvedPages = await resolvePages(nodes, info.deepwikiUrl, info.title, sequentialFetch, onProgress);
    return assembleArchive(info, toc, resolvedPages, nowFn, onProgress);
  }

  // --- ui ---

  function formatProgress(event) {
    switch (event.phase) {
      case 'loading':
        return { label: 'Loading...', title: `Loading ${event.owner}/${event.repo}...` };
      case 'page':
        return {
          label: `Exporting ${event.current}/${event.total}`,
          title: `Extracting ${event.title}: ${event.current}/${event.total} pages`,
        };
      case 'packing':
        return { label: 'Packing...', title: `Packing ${event.title} archive (${event.files} files)...` };
      case 'done':
        return {
          label: 'Exported',
          title: `Done: ${event.filename} (${event.pages} pages, ${event.diagrams} diagrams)`,
        };
      default:
        return { label: 'Exporting...', title: 'Exporting...' };
    }
  }

  /**
   * Collect sidebar link slugs from the live DeepWiki DOM for the active repo.
   * @param {Document} doc
   * @param {string} [owner]
   * @param {string} [repo]
   * @returns {Record<string, string>}
   */
  function collectSidebarSlugs(doc, owner, repo) {
    const map = {};
    if (!doc || !doc.querySelectorAll) return map;
    const prefix = owner && repo ? `/${owner.toLowerCase()}/${repo.toLowerCase()}/` : null;
    const links = doc.querySelectorAll('a[href]');
    for (const a of links) {
      const href = a.getAttribute('href') || '';
      if (prefix && !href.toLowerCase().startsWith(prefix)) continue;
      const m = href.match(/^\/[^/]+\/[^/]+\/([0-9]+(?:\.[0-9]+)*-[^/?#]+)$/);
      if (m) {
        const slug = m[1];
        const idMatch = slug.match(/^([0-9]+(?:\.[0-9]+)*)-/);
        if (idMatch && !map[idMatch[1]]) {
          map[idMatch[1]] = slug;
        }
      }
    }
    return map;
  }

  function readSavedDelay() {
    try {
      if (typeof GM_getValue === 'function') {
        const v = Number(GM_getValue(STORAGE_KEY_DELAY, DEFAULT_DELAY_SECONDS));
        if (!Number.isNaN(v) && v >= 0) return v;
      }
      const raw = localStorage.getItem(STORAGE_KEY_DELAY);
      if (raw !== null) {
        const v = Number(raw);
        if (!Number.isNaN(v) && v >= 0) return v;
      }
    } catch (_) {
      // Ignore storage access errors.
    }
    return DEFAULT_DELAY_SECONDS;
  }

  function triggerDownload(filename, bytes) {
    const blob = new Blob([bytes], { type: 'application/zip' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 10000);
  }

  function getActiveRepo() {
    const segs = window.location.pathname.split('/').filter(Boolean);
    if (segs.length < 2) return null;
    return { owner: segs[0], repo: segs[1] };
  }

  function findHeaderButtons() {
    const buttons = Array.from(document.querySelectorAll('button'));
    const editBtn = buttons.find((el) => /edit wiki/i.test(el.textContent || ''));
    const shareBtn = buttons.find((el) => /^\s*share\s*$/i.test(el.textContent || ''));
    if (!shareBtn || !shareBtn.parentElement) return null;
    return { container: shareBtn.parentElement, editBtn, shareBtn };
  }

  function patchHistoryForSpa() {
    if (window.__dwExtractorHistoryPatched) return;
    window.__dwExtractorHistoryPatched = true;
    for (const method of ['pushState', 'replaceState']) {
      const original = history[method];
      if (typeof original !== 'function') continue;
      history[method] = function (...args) {
        const ret = original.apply(this, args);
        window.dispatchEvent(new Event(LOCATION_EVENT));
        return ret;
      };
    }
  }

  function mountUi() {
    patchHistoryForSpa();

    let running = false;
    let resetTimer = null;
    let lastRepoKey = '';

    const clearResetTimer = () => {
      if (resetTimer !== null) {
        clearTimeout(resetTimer);
        resetTimer = null;
      }
    };

    const getButton = () => document.getElementById(EXPORT_BUTTON_ID);

    const setButtonState = (label, title) => {
      const btn = getButton();
      if (!btn) return;
      btn.textContent = label;
      btn.title = title || label;
    };

    const runExport = async () => {
      if (running) return;
      const active = getActiveRepo();
      if (!active) return;
      running = true;
      clearResetTimer();
      const btn = getButton();
      if (btn) btn.disabled = true;

      let latestProgress = { label: 'Exporting...', title: `Exporting ${active.owner}/${active.repo}...` };
      setButtonState(latestProgress.label, latestProgress.title);

      try {
        const repoUrl = `${window.location.origin}/${active.owner}/${active.repo}`;
        const html = document.documentElement.outerHTML;
        const delaySeconds = readSavedDelay();
        const result = await extractArchive({
          html,
          repoUrl,
          delaySeconds,
          sidebarSlugs: collectSidebarSlugs(document, active.owner, active.repo),
          onProgress: (event) => {
            latestProgress = formatProgress(event);
            setButtonState(latestProgress.label, latestProgress.title);
          },
          onPause: (secs, reason) => {
            if (secs > 0) {
              setButtonState(`Paused (${secs}s)`, `Paused (${reason}): resuming in ${secs}s...`);
            } else {
              setButtonState(latestProgress.label, latestProgress.title);
            }
          },
        });
        triggerDownload(result.zipFilename, result.zipBytes);
        setButtonState('Exported', `Downloaded ${result.zipFilename}`);
      } catch (err) {
        const msg = err && err.message ? err.message : String(err);
        setButtonState('Export failed', `Export aborted: ${msg}`);
      } finally {
        running = false;
        const currentBtn = getButton();
        if (currentBtn) currentBtn.disabled = false;
        resetTimer = setTimeout(() => {
          if (!running) setButtonState('Export ZIP', 'Export DeepWiki ZIP');
        }, 4000);
      }
    };

    const syncButton = () => {
      const active = getActiveRepo();
      const existing = getButton();
      if (!active) {
        lastRepoKey = '';
        if (existing) existing.remove();
        return;
      }

      const repoKey = `${active.owner}/${active.repo}`;
      if (repoKey !== lastRepoKey) {
        lastRepoKey = repoKey;
        if (!running && existing) {
          clearResetTimer();
          existing.textContent = 'Export ZIP';
          existing.title = `Export ${repoKey} as ZIP`;
        }
      }

      const header = findHeaderButtons();
      if (!header) return;

      if (existing) {
        if (existing.parentElement !== header.container || existing.nextElementSibling !== header.shareBtn) {
          header.container.insertBefore(existing, header.shareBtn);
        }
        return;
      }

      const btn = document.createElement('button');
      btn.id = EXPORT_BUTTON_ID;
      btn.type = 'button';
      btn.textContent = 'Export ZIP';
      btn.title = `Export ${repoKey} as ZIP`;
      btn.setAttribute('aria-label', 'Export DeepWiki ZIP');
      if (header.editBtn && typeof header.editBtn.className === 'string' && header.editBtn.className.trim()) {
        btn.className = header.editBtn.className;
      } else {
        btn.style.cssText = [
          'display:inline-flex',
          'align-items:center',
          'gap:6px',
          'padding:6px 12px',
          'border-radius:6px',
          'border:1px solid rgba(128,128,128,0.35)',
          'background:transparent',
          'color:inherit',
          'font-size:14px',
          'cursor:pointer',
        ].join(';');
      }
      btn.addEventListener('click', runExport);
      header.container.insertBefore(btn, header.shareBtn);
    };

    let syncQueued = false;
    const scheduleSync = () => {
      if (syncQueued) return;
      syncQueued = true;
      requestAnimationFrame(() => {
        syncQueued = false;
        syncButton();
      });
    };

    syncButton();
    window.addEventListener('popstate', scheduleSync);
    window.addEventListener(LOCATION_EVENT, scheduleSync);

    const observer = new MutationObserver(scheduleSync);
    observer.observe(document.body, { childList: true, subtree: true });

    if (typeof GM_registerMenuCommand === 'function') {
      GM_registerMenuCommand('Export DeepWiki ZIP', runExport);
    }
  }

  if (typeof window !== 'undefined' && typeof document !== 'undefined') {
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', mountUi);
    } else {
      mountUi();
    }
  }

  // --- zip ---

  const CRC32_TABLE = new Uint32Array(256);
  for (let i = 0; i < 256; i++) {
    let c = i;
    for (let k = 0; k < 8; k++) {
      c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    }
    CRC32_TABLE[i] = c >>> 0;
  }

  function crc32(bytes) {
    let c = 0xffffffff;
    for (let i = 0; i < bytes.length; i++) {
      c = CRC32_TABLE[(c ^ bytes[i]) & 0xff] ^ (c >>> 8);
    }
    return (c ^ 0xffffffff) >>> 0;
  }

  function writeZipCommon(view, pos, item) {
    const size = item.dataBytes.length;
    view.setUint16(pos, 0x0800, true);
    view.setUint16(pos + 6, 0x21, true);
    view.setUint32(pos + 8, item.crc, true);
    view.setUint32(pos + 12, size, true);
    view.setUint32(pos + 16, size, true);
    view.setUint16(pos + 20, item.nameBytes.length, true);
  }

  /**
   * Build a standard uncompressed (store) ZIP archive with UTF-8 filenames.
   * @param {Array<{ path: string, content: string | Uint8Array }>} entries
   * @returns {Uint8Array}
   */
  function buildZip(entries) {
    let localTotal = 0;
    let centralSize = 0;
    const items = entries.map((entry) => {
      const nameBytes = textEncoder.encode(entry.path);
      const dataBytes = entry.content instanceof Uint8Array
        ? entry.content
        : textEncoder.encode(String(entry.content));
      const item = { nameBytes, dataBytes, crc: crc32(dataBytes), offset: localTotal };
      localTotal += 30 + nameBytes.length + dataBytes.length;
      centralSize += 46 + nameBytes.length;
      return item;
    });

    const out = new Uint8Array(localTotal + centralSize + 22);
    const view = new DataView(out.buffer);
    let cdPos = localTotal;

    for (const item of items) {
      const lh = item.offset;
      view.setUint32(lh, 0x04034b50, true);
      view.setUint16(lh + 4, 20, true);
      writeZipCommon(view, lh + 6, item);
      out.set(item.nameBytes, lh + 30);
      out.set(item.dataBytes, lh + 30 + item.nameBytes.length);

      view.setUint32(cdPos, 0x02014b50, true);
      view.setUint16(cdPos + 4, 20, true);
      view.setUint16(cdPos + 6, 20, true);
      writeZipCommon(view, cdPos + 8, item);
      view.setUint32(cdPos + 42, item.offset, true);
      out.set(item.nameBytes, cdPos + 46);
      cdPos += 46 + item.nameBytes.length;
    }

    view.setUint32(cdPos, 0x06054b50, true);
    view.setUint16(cdPos + 8, items.length, true);
    view.setUint16(cdPos + 10, items.length, true);
    view.setUint32(cdPos + 12, centralSize, true);
    view.setUint32(cdPos + 16, localTotal, true);
    return out;
  }

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = {
      parseWikiFromHtml,
      buildTocTree,
      extractDiagrams,
      parseRetryAfter,
      fetchWithRetry,
      parseOwnerRepo,
      extractArchive,
    };
  }
})();
