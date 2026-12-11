(function () {
  'use strict';

  var body = document.body;

  function sanitizeBasePath(raw) {
    var s = String(raw || '').trim();
    if (!s || s === '/' || s.charAt(0) !== '/' || s.indexOf('//') === 0) {
      return '';
    }
    var segments = s.replace(/\/+$/, '').split('/').filter(Boolean);
    if (!segments.length) return '';
    return '/' + segments.map(encodeURIComponent).join('/');
  }

  var basePath = sanitizeBasePath(body.getAttribute('data-base-path'));
  var hasCodeCache = body.getAttribute('data-has-code-cache') === 'true';
  var cacheMode = body.getAttribute('data-cache-mode') || (hasCodeCache ? 'cited' : 'none');
  var repoOwner = body.getAttribute('data-owner') || '';
  var repoName = body.getAttribute('data-repo') || '';
  var commitHash = body.getAttribute('data-commit') || '';
  var pageType = body.getAttribute('data-page') || 'article';

  // --- Theme toggle ---
  function currentTheme() {
    return document.documentElement.classList.contains('light') ? 'light' : 'dark';
  }

  function applyTheme(theme) {
    var root = document.documentElement;
    if (theme === 'light') {
      root.classList.remove('dark');
      root.classList.add('light');
    } else {
      root.classList.remove('light');
      root.classList.add('dark');
    }
    try {
      localStorage.setItem('dw-theme', theme);
    } catch (e) {}
    updateThemeButton();
    renderMermaidDiagrams();
  }

  function updateThemeButton() {
    var btn = document.getElementById('dw-theme-toggle');
    if (!btn) return;
    btn.textContent = currentTheme() === 'dark' ? 'Light' : 'Dark';
  }

  var themeBtn = document.getElementById('dw-theme-toggle');
  if (themeBtn) {
    updateThemeButton();
    themeBtn.addEventListener('click', function () {
      applyTheme(currentTheme() === 'dark' ? 'light' : 'dark');
    });
  }

  // --- Mobile sidebar toggle ---
  var sidebarToggle = document.getElementById('dw-sidebar-toggle');
  var sidebar = document.getElementById('dw-sidebar');
  if (sidebarToggle && sidebar) {
    sidebarToggle.addEventListener('click', function () {
      var open = sidebar.classList.toggle('open');
      sidebarToggle.setAttribute('aria-expanded', open ? 'true' : 'false');
    });
  }

  // --- Copy buttons ---
  function copyText(text, btn) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(function () {
        flashCopied(btn);
      });
    } else {
      var ta = document.createElement('textarea');
      ta.value = text;
      document.body.appendChild(ta);
      ta.select();
      try { document.execCommand('copy'); } catch (e) {}
      document.body.removeChild(ta);
      flashCopied(btn);
    }
  }

  function flashCopied(btn) {
    if (!btn) return;
    var orig = btn.textContent;
    btn.textContent = 'Copied';
    setTimeout(function () {
      btn.textContent = orig;
    }, 1400);
  }

  document.addEventListener('click', function (e) {
    var btn = e.target.closest('.dw-copy-btn');
    if (!btn) return;
    if (btn.hasAttribute('data-copy-code')) {
      var block = btn.closest('.dw-codeblock');
      var pre = block && block.querySelector('pre');
      if (pre) copyText(pre.textContent || '', btn);
      return;
    }
    var targetId = btn.getAttribute('data-copy-target');
    if (targetId) {
      var target = document.getElementById(targetId);
      if (target) copyText(target.textContent || '', btn);
      return;
    }
    if (btn.hasAttribute('data-copy-prev')) {
      var prev = btn.previousElementSibling;
      if (prev) copyText(prev.textContent || '', btn);
    }
  });

  // --- Client-side full-text search ---
  var searchInput = document.getElementById('dw-search-input');
  var searchResults = document.getElementById('dw-search-results');
  var searchIndex = null;
  var searchLoading = false;

  function loadSearchIndex(cb) {
    if (searchIndex !== null) {
      cb(searchIndex);
      return;
    }
    if (searchLoading) return;
    searchLoading = true;
    fetch(basePath + '/search-index.json')
      .then(function (r) { return r.json(); })
      .then(function (data) {
        searchIndex = Array.isArray(data) ? data : [];
        searchLoading = false;
        cb(searchIndex);
      })
      .catch(function () {
        searchIndex = [];
        searchLoading = false;
        cb(searchIndex);
      });
  }

  function escapeHTML(str) {
    return String(str)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;');
  }

  function runSearch(query) {
    if (!searchResults) return;
    var q = query.trim().toLowerCase();
    if (!q) {
      searchResults.hidden = true;
      searchResults.innerHTML = '';
      return;
    }
    loadSearchIndex(function (items) {
      var terms = q.split(/\s+/).filter(Boolean);
      var matches = [];
      for (var i = 0; i < items.length; i++) {
        var item = items[i];
        var titleLow = (item.title || '').toLowerCase();
        var textLow = (item.text || '').toLowerCase();
        var score = 0;
        var allFound = true;
        for (var t = 0; t < terms.length; t++) {
          var term = terms[t];
          var inTitle = titleLow.indexOf(term) !== -1;
          var inText = textLow.indexOf(term) !== -1;
          if (!inTitle && !inText) {
            allFound = false;
            break;
          }
          if (inTitle) score += 10;
          if (inText) score += 2;
        }
        if (allFound) {
          matches.push({ item: item, score: score });
        }
      }
      matches.sort(function (a, b) { return b.score - a.score; });
      matches = matches.slice(0, 12);

      if (matches.length === 0) {
        searchResults.innerHTML = '<div class="dw-search-empty">No matching articles found.</div>';
        searchResults.hidden = false;
        return;
      }

      var html = '';
      for (var m = 0; m < matches.length; m++) {
        var doc = matches[m].item;
        var snippet = buildSnippet(doc.text || '', terms[0]);
        html += '<a class="dw-search-item" href="' + escapeHTML(doc.url) + '">' +
          '<div class="dw-search-item-title">' + escapeHTML(doc.title) + '</div>' +
          '<div class="dw-search-item-snippet">' + snippet + '</div>' +
          '</a>';
      }
      searchResults.innerHTML = html;
      searchResults.hidden = false;
    });
  }

  function buildSnippet(text, term) {
    if (!text) return '';
    var low = text.toLowerCase();
    var idx = low.indexOf(term);
    var start = idx > 40 ? idx - 40 : 0;
    var end = Math.min(text.length, start + 140);
    var slice = (start > 0 ? '...' : '') + text.slice(start, end) + (end < text.length ? '...' : '');
    var escaped = escapeHTML(slice);
    var safeTerm = escapeHTML(term).replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    if (!safeTerm) return escaped;
    return escaped.replace(new RegExp('(' + safeTerm + ')', 'gi'), '<mark>$1</mark>');
  }

  if (searchInput && searchResults) {
    searchInput.addEventListener('focus', function () {
      loadSearchIndex(function () {});
    });
    searchInput.addEventListener('input', function () {
      runSearch(searchInput.value);
    });
    document.addEventListener('click', function (e) {
      if (!e.target.closest('.dw-search-wrap')) {
        searchResults.hidden = true;
      }
    });
    document.addEventListener('keydown', function (e) {
      if (e.key === '/' && document.activeElement !== searchInput && !/INPUT|TEXTAREA/.test(document.activeElement.tagName)) {
        e.preventDefault();
        searchInput.focus();
      } else if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        searchInput.focus();
      } else if (e.key === 'Escape') {
        searchResults.hidden = true;
        closeModal();
      }
    });
  }

  // --- Interactive Mermaid diagrams ---
  function renderMermaidDiagrams() {
    if (typeof window.mermaid === 'undefined') return;
    var containers = document.querySelectorAll('.dw-diagram');
    if (!containers.length) return;

    var isDark = currentTheme() === 'dark';
    window.mermaid.initialize({
      startOnLoad: false,
      securityLevel: 'strict',
      theme: isDark ? 'dark' : 'default'
    });

    containers.forEach(function (container, idx) {
      var srcEl = container.querySelector('.dw-mermaid-src');
      var canvas = container.querySelector('.dw-diagram-canvas');
      if (!srcEl || !canvas) return;
      var code = srcEl.textContent || '';
      var renderId = 'dw-mermaid-svg-' + idx + '-' + Date.now();

      window.mermaid.render(renderId, code).then(function (result) {
        canvas.innerHTML = result.svg;
        initDiagramPanZoom(container);
      }).catch(function (err) {
        canvas.innerHTML = '<div class="dw-diagram-error">Diagram could not be rendered: ' + escapeHTML(err && err.message ? err.message : String(err)) + '</div>';
      });
    });
  }

  function initDiagramPanZoom(container) {
    var viewport = container.querySelector('.dw-diagram-viewport');
    var canvas = container.querySelector('.dw-diagram-canvas');
    if (!viewport || !canvas) return;

    var state = { scale: 1, x: 0, y: 0, dragging: false, startX: 0, startY: 0 };
    function apply() {
      canvas.style.transform = 'translate(' + state.x + 'px, ' + state.y + 'px) scale(' + state.scale + ')';
    }
    apply();

    if (container.getAttribute('data-pz-bound') === 'true') return;
    container.setAttribute('data-pz-bound', 'true');

    container.addEventListener('click', function (e) {
      var btn = e.target.closest('.dw-diagram-btn');
      if (!btn) return;
      var action = btn.getAttribute('data-action');
      if (action === 'zoom-in') {
        state.scale = Math.min(4, +(state.scale * 1.25).toFixed(3));
      } else if (action === 'zoom-out') {
        state.scale = Math.max(0.25, +(state.scale / 1.25).toFixed(3));
      } else if (action === 'reset') {
        state.scale = 1;
        state.x = 0;
        state.y = 0;
      }
      apply();
    });

    viewport.addEventListener('wheel', function (e) {
      e.preventDefault();
      var factor = e.deltaY < 0 ? 1.12 : 1 / 1.12;
      state.scale = Math.min(4, Math.max(0.25, +(state.scale * factor).toFixed(3)));
      apply();
    }, { passive: false });

    viewport.addEventListener('mousedown', function (e) {
      state.dragging = true;
      state.startX = e.clientX - state.x;
      state.startY = e.clientY - state.y;
    });

    window.addEventListener('mousemove', function (e) {
      if (!state.dragging) return;
      state.x = e.clientX - state.startX;
      state.y = e.clientY - state.startY;
      apply();
    });

    window.addEventListener('mouseup', function () {
      state.dragging = false;
    });
  }

  renderMermaidDiagrams();

  // --- Code data loader ---
  var codeIndexCache = null;
  var codeFileCache = {};
  var highlightEndpointAvailable = true;

  function loadCodeIndex() {
    if (codeIndexCache) return Promise.resolve(codeIndexCache);
    return fetch(basePath + '/code-data/index.json')
      .then(function (r) { return r.json(); })
      .then(function (data) {
        codeIndexCache = data;
        return data;
      });
  }

  function encodePathSegments(relPath) {
    return String(relPath || '').split('/').map(encodeURIComponent).join('/');
  }

  function loadRawCodeFile(entry) {
    return fetch(basePath + '/code/' + encodePathSegments(entry.path))
      .then(function (r) {
        if (!r.ok) return null;
        return r.arrayBuffer();
      })
      .then(function (buf) {
        if (!buf) return null;
        var bytes = new Uint8Array(buf);
        var limit = Math.min(bytes.length, 8192);
        var isBin = false;
        for (var j = 0; j < limit; j++) {
          if (bytes[j] === 0) {
            isBin = true;
            break;
          }
        }
        var fileData;
        if (isBin) {
          fileData = { path: entry.path, language: 'Binary', lines: [], binary: true };
        } else {
          var text = new TextDecoder('utf-8').decode(bytes);
          var rawLines = text.replace(/\r\n/g, '\n').split('\n');
          var escaped = new Array(rawLines.length);
          for (var k = 0; k < rawLines.length; k++) {
            escaped[k] = escapeHTML(rawLines[k]);
          }
          fileData = { path: entry.path, language: entry.language || 'Plain Text', lines: escaped, binary: false };
        }
        codeFileCache[entry.path] = fileData;
        return fileData;
      });
  }

  function loadCodeFile(relPath) {
    if (codeFileCache[relPath]) return Promise.resolve(codeFileCache[relPath]);
    return loadCodeIndex().then(function (idx) {
      if (!idx || !idx.cached || !Array.isArray(idx.files)) {
        return null;
      }
      var entry = null;
      for (var i = 0; i < idx.files.length; i++) {
        if (idx.files[i].path === relPath) {
          entry = idx.files[i];
          break;
        }
      }
      if (!entry) return null;
      if (entry.data_file) {
        return fetch(basePath + '/code-data/' + entry.data_file)
          .then(function (r) { return r.json(); })
          .then(function (fileData) {
            codeFileCache[relPath] = fileData;
            return fileData;
          });
      }
      if (highlightEndpointAvailable) {
        return fetch(basePath + '/code-data/highlight?file=' + encodeURIComponent(entry.path))
          .then(function (r) {
            if (r.ok) {
              return r.json().then(function (fileData) {
                codeFileCache[relPath] = fileData;
                return fileData;
              });
            }
            if (r.status === 404 && !r.headers.get('X-DeepWiki-Highlight')) {
              highlightEndpointAvailable = false;
            }
            return loadRawCodeFile(entry);
          })
          .catch(function () {
            return loadRawCodeFile(entry);
          });
      }
      return loadRawCodeFile(entry);
    });
  }

  function shellQuote(value) {
    return "'" + String(value).replace(/'/g, "'\\''") + "'";
  }

  function buildGHCommand(relPath, startLine, endLine) {
    var endpoint = 'repos/' + repoOwner + '/' + repoName + '/contents/' + relPath + '?ref=' + commitHash;
    var cmd = 'gh api ' + shellQuote(endpoint) + ' -q .content | base64 -d';
    var start = parseInt(startLine, 10);
    if (start > 0) {
      var end = parseInt(endLine, 10);
      if (!(end >= start)) end = start;
      cmd += ' | sed -n ' + shellQuote(start + ',' + end + 'p');
    }
    return cmd;
  }

  function renderHighlightedLinesTable(lines, startLine, endLine) {
    var html = '<table class="dw-code-table chroma"><tbody>';
    for (var i = 0; i < lines.length; i++) {
      var lineNo = i + 1;
      var isHighlighted = startLine > 0 && lineNo >= startLine && lineNo <= (endLine || startLine);
      html += '<tr id="L' + lineNo + '" class="dw-code-row' + (isHighlighted ? ' highlighted' : '') + '">' +
        '<td class="dw-line-num">' + lineNo + '</td>' +
        '<td class="dw-line-code">' + lines[i] + '</td>' +
        '</tr>';
    }
    html += '</tbody></table>';
    return html;
  }

  // --- Code citation modal popup ---
  var modalBackdrop = document.getElementById('dw-code-modal');
  var modalTitle = document.getElementById('dw-modal-title');
  var modalLang = document.getElementById('dw-modal-lang');
  var modalRange = document.getElementById('dw-modal-range');
  var modalOpenPage = document.getElementById('dw-modal-open-page');
  var modalBody = document.getElementById('dw-modal-body');
  var modalClose = document.getElementById('dw-modal-close');

  function closeModal() {
    if (modalBackdrop) modalBackdrop.hidden = true;
  }

  if (modalClose) {
    modalClose.addEventListener('click', closeModal);
  }
  if (modalBackdrop) {
    modalBackdrop.addEventListener('click', function (e) {
      if (e.target === modalBackdrop) closeModal();
    });
  }

  function openCodeModal(relPath, startLine, endLine) {
    if (!modalBackdrop || !modalBody) return;
    modalTitle.textContent = relPath;
    modalLang.textContent = '';
    if (startLine > 0) {
      modalRange.textContent = endLine > startLine ? ('L' + startLine + '-L' + endLine) : ('L' + startLine);
      modalRange.hidden = false;
    } else {
      modalRange.textContent = '';
      modalRange.hidden = true;
    }

    var localHref = basePath + '/code/?file=' + encodeURIComponent(relPath);
    if (startLine > 0) {
      localHref += '#L' + startLine + '-L' + (endLine >= startLine ? endLine : startLine);
    }
    if (hasCodeCache && modalOpenPage && localHref.charAt(0) === '/' && localHref.indexOf('//') !== 0) {
      modalOpenPage.href = localHref;
      modalOpenPage.hidden = false;
    } else if (modalOpenPage) {
      modalOpenPage.hidden = true;
    }

    modalBackdrop.hidden = false;

    if (!hasCodeCache) {
      modalLang.textContent = 'Not cached';
      var ghCmd = buildGHCommand(relPath, startLine, endLine);
      modalBody.innerHTML = '<div class="dw-modal-uncached">' +
        '<p>This source file is not on disk in this build.</p>' +
        '<p>View it using the GitHub CLI (<code>gh</code>):</p>' +
        '<div class="dw-gh-block">' +
        '<pre class="dw-gh-cmd">' + escapeHTML(ghCmd) + '</pre>' +
        '<button type="button" class="dw-copy-btn" data-copy-prev>Copy</button>' +
        '</div></div>';
      return;
    }

    modalBody.innerHTML = '<div class="dw-empty-state">Loading source...</div>';
    loadCodeFile(relPath).then(function (fileData) {
      if (!fileData) {
        modalLang.textContent = 'Not on disk';
        var ghCmd = buildGHCommand(relPath, startLine, endLine);
        modalBody.innerHTML = '<div class="dw-modal-uncached">' +
          '<p>This file was not found in the local code cache.</p>' +
          '<div class="dw-gh-block">' +
          '<pre class="dw-gh-cmd">' + escapeHTML(ghCmd) + '</pre>' +
          '<button type="button" class="dw-copy-btn" data-copy-prev>Copy</button>' +
          '</div></div>';
        return;
      }
      modalLang.textContent = fileData.language || 'Plain Text';
      if (fileData.binary) {
        modalBody.innerHTML = '<div class="dw-empty-state">Binary file cannot be previewed as text.</div>';
        return;
      }
      modalBody.innerHTML = renderHighlightedLinesTable(fileData.lines || [], startLine, endLine);
      if (startLine > 0) {
        var row = modalBody.querySelector('#L' + startLine);
        if (row) row.scrollIntoView({ block: 'center' });
      }
    }).catch(function () {
      modalBody.innerHTML = '<div class="dw-empty-state">Failed to load source file.</div>';
    });
  }

  // Intercept clicks on code citations to open on-page modal popup (never new tab).
  document.addEventListener('click', function (e) {
    var cite = e.target.closest('a.dw-cite');
    if (!cite) return;
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    var relPath = cite.getAttribute('data-path') || '';
    var startLine = parseInt(cite.getAttribute('data-start') || '0', 10) || 0;
    var endLine = parseInt(cite.getAttribute('data-end') || '0', 10) || startLine;
    openCodeModal(relPath, startLine, endLine);
  });

  // --- Local Code Viewer Page (/code/) ---
  if (pageType === 'code') {
    var treeEl = document.getElementById('dw-file-tree');
    var fileFilter = document.getElementById('dw-file-filter');
    var scopeTabs = document.querySelectorAll('.dw-scope-tab');
    var MAX_FILTER_RESULTS = 200;

    var allEntries = [];
    var citedEntries = [];
    var entryByPath = Object.create(null);
    var activeScope = 'all';
    var activeFilePath = '';
    var treeCache = Object.create(null);
    var expandedDirs = Object.create(null);

    function parseLineRangeHash() {
      var h = window.location.hash || '';
      var m = h.match(/^#L(\d+)(?:-L?(\d+))?$/);
      if (!m) return { start: 0, end: 0 };
      var s = parseInt(m[1], 10);
      var e = m[2] ? parseInt(m[2], 10) : s;
      return { start: s, end: e >= s ? e : s };
    }

    function getActiveEntries() {
      if (cacheMode === 'full' && activeScope === 'cited') {
        return citedEntries;
      }
      return allEntries;
    }

    function buildFileTree(entries) {
      var root = { name: '', relPath: '', dirs: Object.create(null), files: [], totalFiles: 0, citedFiles: 0 };
      for (var i = 0; i < entries.length; i++) {
        var entry = entries[i];
        var parts = entry.path.split('/');
        var cur = root;
        cur.totalFiles++;
        if (entry.cited) cur.citedFiles++;
        for (var j = 0; j < parts.length - 1; j++) {
          var seg = parts[j];
          var next = cur.dirs[seg];
          if (!next) {
            var rel = cur.relPath ? (cur.relPath + '/' + seg) : seg;
            next = { name: seg, relPath: rel, dirs: Object.create(null), files: [], totalFiles: 0, citedFiles: 0 };
            cur.dirs[seg] = next;
          }
          cur = next;
          cur.totalFiles++;
          if (entry.cited) cur.citedFiles++;
        }
        cur.files.push({ name: parts[parts.length - 1], path: entry.path, cited: !!entry.cited });
      }
      finalizeTreeNode(root, true);
      return root;
    }

    function finalizeTreeNode(node, isRoot) {
      var dirKeys = Object.keys(node.dirs);
      var dirList = [];
      for (var i = 0; i < dirKeys.length; i++) {
        var child = node.dirs[dirKeys[i]];
        var label = child.name;
        while (child.files.length === 0) {
          var subKeys = Object.keys(child.dirs);
          if (subKeys.length !== 1) break;
          child = child.dirs[subKeys[0]];
          label += '/' + child.name;
        }
        child.label = label;
        finalizeTreeNode(child, false);
        dirList.push(child);
      }
      dirList.sort(function (a, b) {
        return a.label.toLowerCase().localeCompare(b.label.toLowerCase());
      });
      node.files.sort(function (a, b) {
        return a.name.toLowerCase().localeCompare(b.name.toLowerCase());
      });
      node.dirList = dirList;
      if (isRoot) node.label = '';
    }

    function getTreeForScope(scope) {
      if (!treeCache[scope]) {
        var list = (cacheMode === 'full' && scope === 'cited') ? citedEntries : allEntries;
        treeCache[scope] = buildFileTree(list);
      }
      return treeCache[scope];
    }

    function expandAncestorsForFile(relPath) {
      if (!relPath) return;
      var tree = getTreeForScope(activeScope);
      var cur = tree;
      while (cur && cur.dirList && cur.dirList.length) {
        var matched = null;
        for (var i = 0; i < cur.dirList.length; i++) {
          var d = cur.dirList[i];
          if (relPath.indexOf(d.relPath + '/') === 0) {
            matched = d;
            break;
          }
        }
        if (!matched) break;
        expandedDirs[matched.relPath] = true;
        cur = matched;
      }
    }

    function showCitedDot() {
      return cacheMode === 'full' && activeScope === 'all';
    }

    function renderTreeNodes(node, depth, out) {
      var showDot = showCitedDot();
      for (var i = 0; i < node.dirList.length; i++) {
        var d = node.dirList[i];
        var isOpen = !!expandedDirs[d.relPath];
        var title = d.relPath + ' (' + d.totalFiles + (d.totalFiles === 1 ? ' file' : ' files') +
          (showDot && d.citedFiles > 0 ? ', ' + d.citedFiles + ' cited' : '') + ')';
        out.push(
          '<button type="button" class="dw-tree-row dw-tree-dir' + (isOpen ? ' open' : '') + '"' +
          ' data-dir-path="' + escapeHTML(d.relPath) + '"' +
          ' role="treeitem" aria-expanded="' + (isOpen ? 'true' : 'false') + '"' +
          ' style="--dw-depth:' + depth + '" title="' + escapeHTML(title) + '">' +
          '<span class="dw-tree-chevron" aria-hidden="true">' + (isOpen ? '&#9662;' : '&#9656;') + '</span>' +
          '<span class="dw-tree-label">' + escapeHTML(d.label) + '</span>' +
          (showDot && d.citedFiles > 0 ? '<span class="dw-cited-dot" title="Contains cited files"></span>' : '') +
          '<span class="dw-tree-count">' + d.totalFiles + '</span>' +
          '</button>'
        );
        if (isOpen) {
          renderTreeNodes(d, depth + 1, out);
        }
      }
      for (var j = 0; j < node.files.length; j++) {
        var f = node.files[j];
        var isActive = f.path === activeFilePath;
        var href = basePath + '/code/?file=' + encodeURIComponent(f.path);
        out.push(
          '<a class="dw-tree-row dw-tree-file' + (isActive ? ' active' : '') + '"' +
          ' href="' + escapeHTML(href) + '" data-code-file="' + escapeHTML(f.path) + '"' +
          ' role="treeitem" style="--dw-depth:' + depth + '" title="' + escapeHTML(f.path) + '">' +
          '<span class="dw-tree-label">' + escapeHTML(f.name) + '</span>' +
          (showDot && f.cited ? '<span class="dw-cited-dot" title="Cited in wiki"></span>' : '') +
          '</a>'
        );
      }
    }

    function renderFilteredList(query) {
      var q = query.trim().toLowerCase();
      var list = getActiveEntries();
      var nameMatches = [];
      var pathMatches = [];
      for (var i = 0; i < list.length; i++) {
        var entry = list[i];
        var low = entry.path.toLowerCase();
        var idx = low.indexOf(q);
        if (idx === -1) continue;
        var slash = low.lastIndexOf('/');
        if (low.indexOf(q, slash + 1) !== -1) {
          nameMatches.push(entry);
        } else {
          pathMatches.push(entry);
        }
      }
      var totalMatches = nameMatches.length + pathMatches.length;
      if (totalMatches === 0) {
        treeEl.innerHTML = '<div class="dw-tree-empty">No matching files.</div>';
        return;
      }
      var combined = nameMatches.concat(pathMatches);
      var limit = Math.min(combined.length, MAX_FILTER_RESULTS);
      var showDot = showCitedDot();
      var out = [];
      for (var k = 0; k < limit; k++) {
        var item = combined[k];
        var sIdx = item.path.lastIndexOf('/');
        var base = sIdx === -1 ? item.path : item.path.slice(sIdx + 1);
        var dir = sIdx === -1 ? '' : item.path.slice(0, sIdx);
        var isActive = item.path === activeFilePath;
        var href = basePath + '/code/?file=' + encodeURIComponent(item.path);
        out.push(
          '<a class="dw-tree-row dw-tree-match' + (isActive ? ' active' : '') + '"' +
          ' href="' + escapeHTML(href) + '" data-code-file="' + escapeHTML(item.path) + '"' +
          ' title="' + escapeHTML(item.path) + '">' +
          '<span class="dw-tree-match-text">' +
            '<span class="dw-tree-match-name">' + escapeHTML(base) + '</span>' +
            (dir ? '<span class="dw-tree-match-dir">' + escapeHTML(dir) + '</span>' : '') +
          '</span>' +
          (showDot && item.cited ? '<span class="dw-cited-dot" title="Cited in wiki"></span>' : '') +
          '</a>'
        );
      }
      if (totalMatches > limit) {
        out.push('<div class="dw-tree-truncated">Showing ' + limit + ' of ' + totalMatches + ' matches. Refine filter to narrow results.</div>');
      }
      treeEl.innerHTML = out.join('');
    }

    function renderSidebar() {
      if (!treeEl) return;
      var q = fileFilter ? fileFilter.value.trim() : '';
      if (q) {
        renderFilteredList(q);
        return;
      }
      var list = getActiveEntries();
      if (list.length === 0) {
        treeEl.innerHTML = '<div class="dw-tree-empty">No files available.</div>';
        return;
      }
      var tree = getTreeForScope(activeScope);
      var out = [];
      renderTreeNodes(tree, 0, out);
      treeEl.innerHTML = out.join('');
    }

    function updateActiveLinkInDOM(relPath) {
      if (!treeEl) return;
      treeEl.querySelectorAll('.dw-tree-row.active').forEach(function (el) {
        el.classList.remove('active');
      });
      if (!relPath) return;
      var links = treeEl.querySelectorAll('a[data-code-file]');
      for (var i = 0; i < links.length; i++) {
        if (links[i].getAttribute('data-code-file') === relPath) {
          links[i].classList.add('active');
          break;
        }
      }
    }

    function showCodeViewerFile(relPath, startLine, endLine) {
      activeFilePath = relPath;
      var pathEl = document.getElementById('dw-viewer-path');
      var langEl = document.getElementById('dw-viewer-lang');
      var citedEl = document.getElementById('dw-viewer-cited');
      var viewerBody = document.getElementById('dw-code-viewer-body');
      if (!pathEl || !viewerBody) return;

      pathEl.textContent = relPath;
      if (langEl) {
        langEl.textContent = '';
        langEl.hidden = true;
      }
      if (citedEl) {
        var meta = entryByPath[relPath];
        citedEl.hidden = !(cacheMode === 'full' && meta && meta.cited);
      }
      viewerBody.innerHTML = '<div class="dw-empty-state">Loading source...</div>';
      updateActiveLinkInDOM(relPath);

      loadCodeFile(relPath).then(function (fileData) {
        if (!fileData) {
          if (langEl) { langEl.textContent = 'Not found'; langEl.hidden = false; }
          viewerBody.innerHTML = '<div class="dw-empty-state">File not found in local code cache.</div>';
          return;
        }
        if (langEl) {
          langEl.textContent = fileData.language || 'Plain Text';
          langEl.hidden = false;
        }
        if (fileData.binary) {
          viewerBody.innerHTML = '<div class="dw-empty-state">Binary file cannot be rendered as text.</div>';
          return;
        }
        viewerBody.innerHTML = renderHighlightedLinesTable(fileData.lines || [], startLine, endLine);
        if (startLine > 0) {
          var row = viewerBody.querySelector('#L' + startLine);
          if (row) row.scrollIntoView({ block: 'center' });
        }
      });
    }

    function showUncachedFile(relPath, startLine, endLine) {
      activeFilePath = relPath;
      updateActiveLinkInDOM(relPath);
      var box = document.getElementById('dw-uncached-selected');
      var titleEl = document.getElementById('dw-uncached-selected-title');
      var cmdEl = document.getElementById('dw-gh-selected-cmd');
      if (!box || !cmdEl) return;
      if (titleEl) {
        var rangeSuffix = startLine > 0 ? (endLine > startLine ? ' (L' + startLine + '-L' + endLine + ')' : ' (L' + startLine + ')') : '';
        titleEl.textContent = relPath + rangeSuffix;
      }
      cmdEl.textContent = buildGHCommand(relPath, startLine, endLine);
      box.hidden = false;
    }

    function pickInitialFile(entries) {
      for (var i = 0; i < entries.length; i++) {
        var low = entries[i].path.toLowerCase();
        if (low === 'readme.md' || low === 'readme.txt' || low === 'readme') {
          return entries[i].path;
        }
      }
      if (entries.length > 0 && entries.length <= 30) {
        return entries[0].path;
      }
      return '';
    }

    if (scopeTabs.length) {
      scopeTabs.forEach(function (btn) {
        btn.addEventListener('click', function () {
          var nextScope = btn.getAttribute('data-scope') || 'all';
          if (nextScope === activeScope) return;
          activeScope = nextScope;
          scopeTabs.forEach(function (t) {
            var on = t === btn;
            t.classList.toggle('active', on);
            t.setAttribute('aria-selected', on ? 'true' : 'false');
          });
          if (activeFilePath) expandAncestorsForFile(activeFilePath);
          renderSidebar();
        });
      });
    }

    if (fileFilter) {
      fileFilter.addEventListener('input', function () {
        renderSidebar();
      });
    }

    if (treeEl) {
      treeEl.addEventListener('click', function (e) {
        var dirBtn = e.target.closest('button[data-dir-path]');
        if (dirBtn) {
          var dirPath = dirBtn.getAttribute('data-dir-path');
          if (expandedDirs[dirPath]) {
            delete expandedDirs[dirPath];
          } else {
            expandedDirs[dirPath] = true;
          }
          renderSidebar();
          return;
        }
        var fileLink = e.target.closest('a[data-code-file]');
        if (!fileLink) return;
        if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
        e.preventDefault();
        var p = fileLink.getAttribute('data-code-file');
        window.history.replaceState(null, '', basePath + '/code/?file=' + encodeURIComponent(p));
        if (hasCodeCache) {
          showCodeViewerFile(p, 0, 0);
        } else {
          showUncachedFile(p, 0, 0);
        }
      });
    }

    loadCodeIndex().then(function (idx) {
      if (!idx) {
        if (treeEl) treeEl.innerHTML = '<div class="dw-tree-empty">Failed to load file index.</div>';
        return;
      }
      if (hasCodeCache && Array.isArray(idx.files)) {
        allEntries = idx.files.map(function (f) {
          var entry = { path: f.path, language: f.language || '', cited: !!f.cited };
          entryByPath[entry.path] = entry;
          return entry;
        });
        citedEntries = allEntries.filter(function (f) { return f.cited; });
      } else if (Array.isArray(idx.cited_files)) {
        allEntries = idx.cited_files.map(function (p) {
          var entry = { path: p, language: '', cited: true };
          entryByPath[entry.path] = entry;
          return entry;
        });
        citedEntries = allEntries;
      }

      var params = new URLSearchParams(window.location.search);
      var requestedFile = params.get('file');
      var range = parseLineRangeHash();

      if (allEntries.length <= 30) {
        var smallTree = getTreeForScope(activeScope);
        for (var i = 0; i < smallTree.dirList.length; i++) {
          expandedDirs[smallTree.dirList[i].relPath] = true;
        }
      }

      if (requestedFile) {
        activeFilePath = requestedFile;
        expandAncestorsForFile(requestedFile);
        renderSidebar();
        if (hasCodeCache) {
          showCodeViewerFile(requestedFile, range.start, range.end);
        } else {
          showUncachedFile(requestedFile, range.start, range.end);
        }
      } else if (hasCodeCache) {
        var initial = pickInitialFile(allEntries);
        if (initial) {
          activeFilePath = initial;
          expandAncestorsForFile(initial);
          renderSidebar();
          showCodeViewerFile(initial, 0, 0);
        } else {
          renderSidebar();
        }
      } else {
        renderSidebar();
      }
    }).catch(function () {
      if (treeEl) treeEl.innerHTML = '<div class="dw-tree-empty">Failed to load file index.</div>';
    });
  }
})();
