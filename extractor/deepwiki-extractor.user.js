// ==UserScript==
// @name         DeepWiki Archive Extractor
// @namespace    https://deepwiki.com/
// @version      0.1.1
// @license      MIT
// @description  Export complete DeepWiki repositories (TOC, Markdown, images, diagrams) as a portable schema v1 ZIP archive.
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

  const DIAGRAM_EXTENSIONS = {
    mermaid: 'mmd',
    plantuml: 'puml',
    dot: 'dot',
    graphviz: 'dot',
    d2: 'd2',
  };

  const MIME_EXTENSIONS = {
    'image/png': 'png',
    'image/jpeg': 'jpg',
    'image/jpg': 'jpg',
    'image/gif': 'gif',
    'image/webp': 'webp',
    'image/svg+xml': 'svg',
    'image/avif': 'avif',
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
  function parseRscStream(stream) {    const bytes = textEncoder.encode(stream);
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
   * Build a nested TOC tree in exact source order, honoring observed sidebar slugs.
   * @param {Array<{ id: string, title: string, slug?: string|null }>} pages
   * @param {Record<string, string>} [sidebarSlugs]
   */
  function buildTocTree(pages, sidebarSlugs = {}) {
    const toc = [];
    const flat = [];
    const byId = new Map();

    for (const page of pages) {
      const id = String(page.id || '').trim();
      const title = String(page.title || '').trim();
      const slug = (sidebarSlugs && sidebarSlugs[id]) || page.slug || makeSlug(id, title);
      const node = {
        id,
        title,
        slug,
        file: `articles/${slug}.md`,
        children: [],
      };
      flat.push(node);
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

    return { toc, flat };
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
   * Collect image URLs outside fenced code blocks.
   * Supports Markdown images [url] and HTML <img src="url">.
   * @param {string} markdown
   * @returns {string[]}
   */
  function collectImageUrls(markdown) {
    const urls = [];
    const seen = new Set();
    const lines = String(markdown || '').split(/\r?\n/);
    let inFence = false;
    let fenceChar = '';
    let fenceLen = 0;

    const addUrl = (u) => {
      const trimmed = String(u || '').trim();
      if (!trimmed || !/^https?:\/\//i.test(trimmed)) return;
      if (!seen.has(trimmed)) {
        seen.add(trimmed);
        urls.push(trimmed);
      }
    };

    for (const line of lines) {
      if (!inFence) {
        const openMatch = line.match(/^\s*(`{3,}|~{3,})/);
        if (openMatch) {
          inFence = true;
          fenceChar = openMatch[1][0];
          fenceLen = openMatch[1].length;
          continue;
        }
        const mdImgRe = /!\[[^\]]*\]\(\s*([^\s)]+)(?:\s+"[^"]*")?\s*\)/g;
        let m;
        while ((m = mdImgRe.exec(line)) !== null) {
          addUrl(m[1]);
        }
        const htmlImgRe = /<img\b[^>]*\bsrc=["']([^"']+)["'][^>]*>/gi;
        while ((m = htmlImgRe.exec(line)) !== null) {
          addUrl(m[1]);
        }
      } else {
        const closeRe = new RegExp(`^\\s*${fenceChar}{${fenceLen},}\\s*$`);
        if (closeRe.test(line)) {
          inFence = false;
        }
      }
    }

    return urls;
  }

  /**
   * Rewrite downloaded image URLs in markdown outside fenced code blocks.
   * @param {string} markdown
   * @param {Map<string, string>} urlToRelPath
   * @returns {string}
   */
  function rewriteImageUrls(markdown, urlToRelPath) {
    if (urlToRelPath.size === 0) return markdown;
    const lines = String(markdown || '').split(/\r?\n/);
    const out = [];
    let inFence = false;
    let fenceChar = '';
    let fenceLen = 0;

    for (const line of lines) {
      if (!inFence) {
        const openMatch = line.match(/^\s*(`{3,}|~{3,})/);
        if (openMatch) {
          inFence = true;
          fenceChar = openMatch[1][0];
          fenceLen = openMatch[1].length;
          out.push(line);
          continue;
        }
        let updated = line.replace(
          /!\[([^\]]*)\]\(\s*([^\s)]+)(\s+"[^"]*")?\s*\)/g,
          (full, alt, url, titlePart) => {
            const rel = urlToRelPath.get(url);
            if (!rel) return full;
            return '!' + '[' + alt + '](' + rel + (titlePart || '') + ')';
          }
        );
        updated = updated.replace(
          /(<img\b[^>]*\bsrc=)(["'])([^"']+)(\2)/gi,
          (full, prefix, quote, url, closeQuote) => {
            const rel = urlToRelPath.get(url);
            if (!rel) return full;
            return `${prefix}${quote}${rel}${closeQuote}`;
          }
        );
        out.push(updated);
      } else {
        const closeRe = new RegExp(`^\\s*${fenceChar}{${fenceLen},}\\s*$`);
        if (closeRe.test(line)) {
          inFence = false;
        }
        out.push(line);
      }
    }

    return out.join('\n');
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

  /**
   * Derive a unique safe filename under assets/ for a downloaded image URL.
   * @param {string} urlStr
   * @param {string} contentType
   * @param {Set<string>} usedNames
   * @returns {string}
   */
  function makeAssetFilename(urlStr, contentType, usedNames) {
    let base = 'image';
    let ext = '';
    try {
      const u = new URL(urlStr);
      const seg = decodeURIComponent(u.pathname.split('/').pop() || '');
      const cleaned = seg.replace(/[^a-zA-Z0-9._-]+/g, '-').replace(/^-+|-+$/g, '');
      if (cleaned) {
        const dot = cleaned.lastIndexOf('.');
        if (dot > 0 && dot < cleaned.length - 1) {
          base = cleaned.slice(0, dot);
          ext = cleaned.slice(dot + 1).toLowerCase();
        } else {
          base = cleaned;
        }
      }
    } catch (_) {
      // Keep default base.
    }
    if (!ext) {
      const ct = String(contentType || '').split(';')[0].trim().toLowerCase();
      ext = MIME_EXTENSIONS[ct] || 'bin';
    }
    let candidate = `${base}.${ext}`;
    let n = 2;
    while (usedNames.has(candidate)) {
      candidate = `${base}-${n}.${ext}`;
      n++;
    }
    usedNames.add(candidate);
    return candidate;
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

    const parsed = parseWikiFromHtml(html);
    const meta = parsed.metadata || {};
    const cleanRepoUrl = String(repoUrl || '').replace(/\/+$/, '');

    const parsedRepo =
      parseOwnerRepo(meta.repo_full_name) ||
      parseOwnerRepo(meta.repo_name) ||
      parseOwnerRepo(cleanRepoUrl);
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

    const { toc, flat } = buildTocTree(parsed.pages, sidebarSlugs);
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

    // Resolve all pages (sequentially fetching any missing pages).
    const resolvedPages = [];
    for (let i = 0; i < parsed.pages.length; i++) {
      const page = parsed.pages[i];
      const node = flat[i];
      onProgress(`Extracting ${title}: ${i + 1}/${parsed.pages.length} pages`);

      let content = page.content;
      if (!page.resolved) {
        const pageUrl = `${deepwikiUrl}/${node.slug}`;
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

    // Collect and download deduplicated images.
    const allImageUrls = [];
    const imageSeen = new Set();
    for (const rp of resolvedPages) {
      for (const u of collectImageUrls(rp.content)) {
        if (!imageSeen.has(u)) {
          imageSeen.add(u);
          allImageUrls.push(u);
        }
      }
    }

    const usedAssetNames = new Set();
    const urlToRelPath = new Map();
    const assetsManifest = [];
    const zipEntries = [];

    for (let i = 0; i < allImageUrls.length; i++) {
      const imgUrl = allImageUrls[i];
      onProgress(`Downloading images for ${title}: ${i + 1}/${allImageUrls.length}`);
      const resp = await sequentialFetch(imgUrl);
      const contentType = resp.headers && resp.headers.get ? resp.headers.get('Content-Type') || '' : '';
      const buf = new Uint8Array(await resp.arrayBuffer());
      const filename = makeAssetFilename(imgUrl, contentType, usedAssetNames);
      const assetPath = `assets/${filename}`;
      urlToRelPath.set(imgUrl, `../${assetPath}`);
      assetsManifest.push({
        path: assetPath,
        original_url: imgUrl,
        mime_type: contentType || 'application/octet-stream',
      });
      zipEntries.push({ path: assetPath, content: buf });
    }

    // Finalize articles and extract diagrams.
    const diagramsManifest = [];
    for (const rp of resolvedPages) {
      const finalMd = rewriteImageUrls(rp.content, urlToRelPath);
      zipEntries.push({ path: rp.node.file, content: finalMd });
      const { diagrams, files } = extractDiagrams(finalMd, rp.node.slug);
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
      assets: assetsManifest,
      diagrams: diagramsManifest,
    };

    zipEntries.unshift({
      path: 'manifest.json',
      content: JSON.stringify(manifest, null, 2) + '\n',
    });

    onProgress(`Packing ${title} archive (${zipEntries.length} files)...`);
    const zipBytes = buildZip(zipEntries);
    const zipFilename = `${owner}-${repo}-deepwiki.zip`;
    onProgress(`Done: ${zipFilename} (${resolvedPages.length} pages, ${assetsManifest.length} images, ${diagramsManifest.length} diagrams)`);

    return {
      zipFilename,
      zipBytes,
      manifest,
      stats: {
        pages: resolvedPages.length,
        images: assetsManifest.length,
        diagrams: diagramsManifest.length,
      },
    };
  }

  /**
   * Collect sidebar link slugs from the live DeepWiki DOM.
   * @param {Document} doc
   * @returns {Record<string, string>}
   */
  function collectSidebarSlugs(doc) {
    const map = {};
    if (!doc || !doc.querySelectorAll) return map;
    const links = doc.querySelectorAll('a[href]');
    for (const a of links) {
      const href = a.getAttribute('href') || '';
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

  function saveDelay(val) {
    try {
      if (typeof GM_setValue === 'function') {
        GM_setValue(STORAGE_KEY_DELAY, val);
      }
      localStorage.setItem(STORAGE_KEY_DELAY, String(val));
    } catch (_) {
      // Ignore storage access errors.
    }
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

  function mountUi() {
    if (document.getElementById('dw-extractor-panel')) return;
    const segs = window.location.pathname.split('/').filter(Boolean);
    if (segs.length < 2) return;

    const panel = document.createElement('div');
    panel.id = 'dw-extractor-panel';
    panel.style.cssText = [
      'position:fixed',
      'right:16px',
      'bottom:16px',
      'z-index:2147483647',
      'background:#181818',
      'color:#e5e5e5',
      'border:1px solid #333',
      'border-radius:10px',
      'padding:12px 14px',
      'font-family:system-ui,-apple-system,sans-serif',
      'font-size:13px',
      'box-shadow:0 8px 24px rgba(0,0,0,0.45)',
      'min-width:260px',
      'max-width:360px',
    ].join(';');

    const controls = document.createElement('div');
    controls.style.cssText = 'display:flex;align-items:center;gap:8px;margin-bottom:8px;';

    const btn = document.createElement('button');
    btn.textContent = 'Export DeepWiki ZIP';
    btn.style.cssText = [
      'flex:1',
      'background:#2563eb',
      'color:#fff',
      'border:none',
      'border-radius:6px',
      'padding:6px 10px',
      'font-size:13px',
      'font-weight:600',
      'cursor:pointer',
    ].join(';');

    const delayLabel = document.createElement('label');
    delayLabel.style.cssText = 'display:flex;align-items:center;gap:4px;font-size:12px;color:#bbb;';
    delayLabel.textContent = 'Delay (s):';

    const delayInput = document.createElement('input');
    delayInput.type = 'number';
    delayInput.min = '0';
    delayInput.step = '0.5';
    delayInput.value = String(readSavedDelay());
    delayInput.style.cssText = 'width:52px;background:#242424;color:#fff;border:1px solid #444;border-radius:4px;padding:3px 5px;font-size:12px;';
    delayInput.addEventListener('change', () => {
      const v = Math.max(0, Number(delayInput.value) || 0);
      delayInput.value = String(v);
      saveDelay(v);
    });
    delayLabel.appendChild(delayInput);

    controls.appendChild(btn);
    controls.appendChild(delayLabel);

    // Two-line overlay: permanent progress line + separate pause timer line.
    const progressLine = document.createElement('div');
    progressLine.id = 'dw-extractor-progress';
    progressLine.style.cssText = 'font-size:12px;color:#d4d4d4;min-height:18px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;';
    progressLine.textContent = 'Ready to export';

    const pauseLine = document.createElement('div');
    pauseLine.id = 'dw-extractor-pause';
    pauseLine.style.cssText = 'font-size:12px;color:#fbbf24;min-height:18px;margin-top:2px;';
    pauseLine.textContent = '';

    panel.appendChild(controls);
    panel.appendChild(progressLine);
    panel.appendChild(pauseLine);
    document.body.appendChild(panel);

    let running = false;
    const runExport = async () => {
      if (running) return;
      running = true;
      btn.disabled = true;
      btn.style.opacity = '0.6';
      pauseLine.textContent = '';
      try {
        const repoUrl = `${window.location.origin}/${segs[0]}/${segs[1]}`;
        const html = document.documentElement.outerHTML;
        const delaySeconds = Math.max(0, Number(delayInput.value) || 0);
        saveDelay(delaySeconds);
        const result = await extractArchive({
          html,
          repoUrl,
          delaySeconds,
          sidebarSlugs: collectSidebarSlugs(document),
          onProgress: (msg) => {
            progressLine.textContent = msg;
          },
          onPause: (secs, reason) => {
            pauseLine.textContent = secs > 0 ? `Paused (${reason}): resuming in ${secs}s...` : '';
          },
        });
        triggerDownload(result.zipFilename, result.zipBytes);
      } catch (err) {
        progressLine.textContent = `Export aborted: ${err && err.message ? err.message : String(err)}`;
        pauseLine.textContent = '';
      } finally {
        running = false;
        btn.disabled = false;
        btn.style.opacity = '1';
      }
    };

    btn.addEventListener('click', runExport);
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
      collectImageUrls,
      rewriteImageUrls,
      parseRetryAfter,
      fetchWithRetry,
      parseOwnerRepo,
      buildZip,
      extractArchive,
    };
  }
})();
