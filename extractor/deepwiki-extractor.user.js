// ==UserScript==
// @name         DeepWiki Archive Extractor
// @namespace    https://deepwiki.com/
// @version      0.1.1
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

  /**
   * Recursively locate the `{ metadata, pages }` wiki object inside an RSC JSON row.
   * @param {any} node
   * @returns {object|null}
   */
  function findWikiObject(node) {
    if (!node || typeof node !== 'object') return null;
    if (node.wiki && typeof node.wiki === 'object' && Array.isArray(node.wiki.pages)) {
      return node.wiki;
    }
    if (node.metadata && Array.isArray(node.pages)) {
      return node;
    }
    if (Array.isArray(node)) {
      for (const item of node) {
        const found = findWikiObject(item);
        if (found) return found;
      }
      return null;
    }
    for (const key of Object.keys(node)) {
      const found = findWikiObject(node[key]);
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

    return { metadata, pages, textChunks };
  }

  /**
   * Create a URL-safe slug `<id>-<kebab-title>`.
   * @param {string} id
   * @param {string} title
   * @returns {string}
   */
  function makeSlug(id, title) {
    const cleanTitle = String(title || '')
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, '-')
      .replace(/^-+|-+$/g, '');
    if (!id) return cleanTitle || 'page';
    if (!cleanTitle) return String(id);
    return `${id}-${cleanTitle}`;
  }

  /**
   * Sanitize a slug so it is safe as a cross-platform filename (no colons, parens, etc.).
   * @param {string} raw
   * @returns {string}
   */
  function sanitizeSlug(raw) {
    const cleaned = String(raw || '')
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
    const flat = [];
    const sourceSlugs = [];
    const byId = new Map();
    const usedSlugs = new Set();

    for (const page of pages) {
      const id = String(page.id || '').trim();
      const title = String(page.title || '').trim();
      const rawSlug = (sidebarSlugs && sidebarSlugs[id]) || page.slug || makeSlug(id, title);
      const baseSlug = sanitizeSlug(rawSlug);
      let slug = baseSlug;
      let n = 2;
      while (usedSlugs.has(slug)) {
        slug = `${baseSlug}-${n}`;
        n++;
      }
      usedSlugs.add(slug);
      const node = {
        id,
        title,
        slug,
        file: `articles/${slug}.md`,
        children: [],
      };
      flat.push(node);
      sourceSlugs.push(rawSlug);
      if (id) byId.set(id, node);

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
        parent.children.push(node);
      } else {
        toc.push(node);
      }
    }

    const pruneEmptyChildren = (nodes) => {
      for (const n of nodes) {
        if (n.children && n.children.length > 0) {
          pruneEmptyChildren(n.children);
        } else {
          delete n.children;
        }
      }
    };
    pruneEmptyChildren(toc);

    return { toc, flat, sourceSlugs };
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
    let inFence = false;
    let fenceChar = '';
    let fenceLen = 0;
    let diagramLang = null;
    let buf = [];
    let index = 0;

    for (const line of lines) {
      if (!inFence) {
        const openMatch = line.match(/^\s*(`{3,}|~{3,})\s*([^\s`~]*)/);
        if (openMatch) {
          inFence = true;
          fenceChar = openMatch[1][0];
          fenceLen = openMatch[1].length;
          const lang = (openMatch[2] || '').toLowerCase();
          if (Object.prototype.hasOwnProperty.call(DIAGRAM_EXTENSIONS, lang)) {
            diagramLang = lang;
            buf = [];
          } else {
            diagramLang = null;
          }
        }
      } else {
        const closeRe = new RegExp(`^\\s*${fenceChar}{${fenceLen},}\\s*$`);
        if (closeRe.test(line)) {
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
          inFence = false;
          diagramLang = null;
          buf = [];
        } else if (diagramLang) {
          buf.push(line);
        }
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

    if (opts.sleepFn) {
      onPause(Math.ceil(waitMs / 1000), reason);
      await sleepFn(waitMs);
      onPause(0, '');
      return;
    }

    let remaining = waitMs;
    while (remaining > 0) {
      onPause(Math.ceil(remaining / 1000), reason);
      const step = Math.min(1000, remaining);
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

    let attempt = 0;
    while (true) {
      const resp = await fetchFn(url, { credentials: 'include' });
      if (resp.ok) {
        return resp;
      }
      if (resp.status === 429 || resp.status === 503) {
        if (attempt >= maxRetries) {
          throw new Error(`HTTP ${resp.status} for ${url} after ${maxRetries} retries`);
        }
        const retryAfterRaw = resp.headers && resp.headers.get ? resp.headers.get('Retry-After') : null;
        const retryAfterMs = parseRetryAfter(retryAfterRaw, nowFn());
        const waitMs = retryAfterMs !== null ? retryAfterMs : backoffFloorMs * Math.pow(2, attempt);
        const reason = retryAfterMs !== null ? 'Retry-After' : `HTTP ${resp.status} backoff`;
        await waitWithCountdown(waitMs, reason, opts);
        attempt++;
        continue;
      }
      throw new Error(`HTTP ${resp.status} for ${url}`);
    }
  }

  // Precompute CRC-32 table for ZIP archive creation.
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

  /**
   * Build a standard uncompressed (store) ZIP archive with UTF-8 filenames.
   * @param {Array<{ path: string, content: string | Uint8Array }>} entries
   * @returns {Uint8Array}
   */
  function buildZip(entries) {
    const localParts = [];
    const centralParts = [];
    let offset = 0;

    for (const entry of entries) {
      const nameBytes = textEncoder.encode(entry.path);
      const dataBytes = entry.content instanceof Uint8Array
        ? entry.content
        : textEncoder.encode(String(entry.content));
      const crc = crc32(dataBytes);
      const size = dataBytes.length;

      const localHeader = new Uint8Array(30 + nameBytes.length);
      const lv = new DataView(localHeader.buffer);
      lv.setUint32(0, 0x04034b50, true);
      lv.setUint16(4, 20, true);
      lv.setUint16(6, 0x0800, true);
      lv.setUint16(8, 0, true);
      lv.setUint16(10, 0, true);
      lv.setUint16(12, 0x21, true);
      lv.setUint32(14, crc, true);
      lv.setUint32(18, size, true);
      lv.setUint32(22, size, true);
      lv.setUint16(26, nameBytes.length, true);
      lv.setUint16(28, 0, true);
      localHeader.set(nameBytes, 30);

      localParts.push(localHeader, dataBytes);

      const centralHeader = new Uint8Array(46 + nameBytes.length);
      const cv = new DataView(centralHeader.buffer);
      cv.setUint32(0, 0x02014b50, true);
      cv.setUint16(4, 20, true);
      cv.setUint16(6, 20, true);
      cv.setUint16(8, 0x0800, true);
      cv.setUint16(10, 0, true);
      cv.setUint16(12, 0, true);
      cv.setUint16(14, 0x21, true);
      cv.setUint32(16, crc, true);
      cv.setUint32(20, size, true);
      cv.setUint32(24, size, true);
      cv.setUint16(28, nameBytes.length, true);
      cv.setUint16(30, 0, true);
      cv.setUint16(32, 0, true);
      cv.setUint16(34, 0, true);
      cv.setUint16(36, 0, true);
      cv.setUint32(38, 0, true);
      cv.setUint32(42, offset, true);
      centralHeader.set(nameBytes, 46);

      centralParts.push(centralHeader);
      offset += localHeader.length + dataBytes.length;
    }

    const centralOffset = offset;
    let centralSize = 0;
    for (const part of centralParts) centralSize += part.length;

    const eocd = new Uint8Array(22);
    const ev = new DataView(eocd.buffer);
    ev.setUint32(0, 0x06054b50, true);
    ev.setUint16(4, 0, true);
    ev.setUint16(6, 0, true);
    ev.setUint16(8, entries.length, true);
    ev.setUint16(10, entries.length, true);
    ev.setUint32(12, centralSize, true);
    ev.setUint32(16, centralOffset, true);
    ev.setUint16(20, 0, true);

    const totalLength = centralOffset + centralSize + eocd.length;
    const out = new Uint8Array(totalLength);
    let pos = 0;
    for (const p of localParts) {
      out.set(p, pos);
      pos += p.length;
    }
    for (const p of centralParts) {
      out.set(p, pos);
      pos += p.length;
    }
    out.set(eocd, pos);
    return out;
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
    if (parts.length >= 3 && (parts[0].includes('.') || parts[0].includes(':'))) {
      return { owner: parts[1], repo: parts[2] };
    }
    if (parts.length === 2) {
      return { owner: parts[0], repo: parts[1] };
    }
    return null;
  }

  /**
   * Check whether a parsed DeepWiki HTML payload belongs to the expected owner/repo.
   * @param {string} html
   * @param {string} owner
   * @param {string} repo
   * @returns {boolean}
   */
  function htmlMatchesRepo(html, owner, repo) {
    if (!html || !owner || !repo) return false;
    try {
      const parsed = parseWikiFromHtml(html);
      const meta = parsed.metadata || {};
      const parsedRepo =
        parseOwnerRepo(meta.repo_full_name) ||
        parseOwnerRepo(meta.repo_name);
      return Boolean(
        parsedRepo &&
        parsedRepo.owner.toLowerCase() === owner.toLowerCase() &&
        parsedRepo.repo.toLowerCase() === repo.toLowerCase()
      );
    } catch (_) {
      return false;
    }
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

    // Next.js SPA navigations keep earlier __next_f scripts in the DOM.
    // Fetch fresh HTML for the active repo when the DOM payload belongs to another repo.
    let sourceHtml = html;
    if (urlRepo && !htmlMatchesRepo(sourceHtml, urlRepo.owner, urlRepo.repo)) {
      onProgress(`Loading ${urlRepo.owner}/${urlRepo.repo}...`);
      const freshUrl = `https://deepwiki.com/${urlRepo.owner}/${urlRepo.repo}`;
      const resp = await sequentialFetch(freshUrl);
      sourceHtml = await resp.text();
    }

    const parsed = parseWikiFromHtml(sourceHtml);
    const meta = parsed.metadata || {};

    const parsedRepo =
      parseOwnerRepo(meta.repo_full_name) ||
      parseOwnerRepo(meta.repo_name) ||
      urlRepo;
    const owner = parsedRepo ? parsedRepo.owner : '';
    const repo = parsedRepo ? parsedRepo.repo : '';
    if (!owner || !repo) {
      throw new Error('Could not determine repository owner/name');
    }

    const title = `${owner}/${repo}`;
    const deepwikiUrl = `https://deepwiki.com/${owner}/${repo}`;
    const githubUrl = `https://github.com/${owner}/${repo}`;
    const commitHash = String(meta.full_commit_sha || meta.commit_hash || '').trim();
    if (!commitHash) {
      throw new Error('Could not determine repository commit hash from DeepWiki payload');
    }

    const { toc, flat, sourceSlugs } = buildTocTree(parsed.pages, sidebarSlugs);

    // Resolve all pages (sequentially fetching any missing pages).
    const resolvedPages = [];
    for (let i = 0; i < parsed.pages.length; i++) {
      const page = parsed.pages[i];
      const node = flat[i];
      onProgress(`Extracting ${title}: ${i + 1}/${parsed.pages.length} pages`);

      let content = page.content;
      if (!page.resolved) {
        const fetchSlug = sourceSlugs[i] || node.slug;
        const pageUrl = `${deepwikiUrl}/${fetchSlug}`;
        const resp = await sequentialFetch(pageUrl);
        const pageHtml = await resp.text();
        const subParsed = parseWikiFromHtml(pageHtml);
        const match = subParsed.pages.find((p) => p.id === page.id && p.resolved);
        if (!match) {
          throw new Error(`Failed to resolve page content for ${node.slug}`);
        }
        content = match.content;
      }
      resolvedPages.push({ node, content });
    }

    // Finalize articles and extract diagrams.
    const zipEntries = [];
    const diagramsManifest = [];
    for (const rp of resolvedPages) {
      zipEntries.push({ path: rp.node.file, content: rp.content });
      const { diagrams, files } = extractDiagrams(rp.content, rp.node.slug);
      diagramsManifest.push(...diagrams);
      for (const df of files) {
        zipEntries.push(df);
      }
    }

    const extractedAt = new Date(nowFn()).toISOString().replace(/\.\d{3}Z$/, 'Z');
    const manifest = {
      schema_version: 1,
      owner,
      repo,
      title,
      deepwiki_url: deepwikiUrl,
      github_url: githubUrl,
      commit_hash: commitHash,
      extracted_at: extractedAt,
      ...(meta.generated_at ? { generated_at: meta.generated_at } : {}),
      toc,
      assets: [],
      diagrams: diagramsManifest,
    };

    zipEntries.unshift({
      path: 'manifest.json',
      content: JSON.stringify(manifest, null, 2) + '\n',
    });

    onProgress(`Packing ${title} archive (${zipEntries.length} files)...`);
    const zipBytes = buildZip(zipEntries);
    const zipFilename = `${owner}-${repo}-deepwiki.zip`;
    onProgress(`Done: ${zipFilename} (${resolvedPages.length} pages, ${diagramsManifest.length} diagrams)`);

    return {
      zipFilename,
      zipBytes,
      manifest,
      stats: {
        pages: resolvedPages.length,
        images: 0,
        diagrams: diagramsManifest.length,
      },
    };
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

      let latestProgress = `Exporting ${active.owner}/${active.repo}...`;
      setButtonState('Exporting...', latestProgress);

      try {
        const repoUrl = `${window.location.origin}/${active.owner}/${active.repo}`;
        const html = document.documentElement.outerHTML;
        const delaySeconds = readSavedDelay();
        const result = await extractArchive({
          html,
          repoUrl,
          delaySeconds,
          sidebarSlugs: collectSidebarSlugs(document, active.owner, active.repo),
          onProgress: (msg) => {
            latestProgress = msg;
            const pageMatch = msg.match(/(\d+\/\d+)\s+pages/);
            if (pageMatch) {
              setButtonState(`Exporting ${pageMatch[1]}`, msg);
            } else if (msg.startsWith('Loading ')) {
              setButtonState('Loading...', msg);
            } else if (msg.startsWith('Packing ')) {
              setButtonState('Packing...', msg);
            } else if (msg.startsWith('Done:')) {
              setButtonState('Exported', msg);
            } else {
              setButtonState('Exporting...', msg);
            }
          },
          onPause: (secs, reason) => {
            if (secs > 0) {
              setButtonState(`Paused (${secs}s)`, `Paused (${reason}): resuming in ${secs}s...`);
            } else {
              setButtonState('Exporting...', latestProgress);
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

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = {
      extractNextFlightStream,
      parseRscStream,
      findWikiObject,
      resolveChunkRef,
      parseWikiFromHtml,
      makeSlug,
      buildTocTree,
      extractDiagrams,
      parseRetryAfter,
      fetchWithRetry,
      parseOwnerRepo,
      htmlMatchesRepo,
      collectSidebarSlugs,
      buildZip,
      extractArchive,
    };
  }
})();
