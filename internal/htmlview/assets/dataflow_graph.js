(function() {
  const MAX_UNCHANGED_SUBS_COLLAPSED = 6;
  const COLLAPSE_SUB_THRESHOLD = 10;

  // Bidirectional BFS collecting all nodes and edges reachable downstream or
  // upstream from seedIds along directed edges.
  function bfsConnected(edges, seedIds) {
    const outAdj = Object.create(null);
    const inAdj = Object.create(null);
    const edgeList = edges || [];
    for (let i = 0; i < edgeList.length; i++) {
      const e = edgeList[i];
      if (!outAdj[e.fromNode]) outAdj[e.fromNode] = [];
      if (!inAdj[e.toNode]) inAdj[e.toNode] = [];
      outAdj[e.fromNode].push(e);
      inAdj[e.toNode].push(e);
    }
    const keepNodes = Object.create(null);
    const keepEdges = Object.create(null);
    for (let i = 0; i < seedIds.length; i++) {
      keepNodes[seedIds[i]] = true;
    }
    function traverse(adj, nextField) {
      const visited = Object.create(null);
      const q = [];
      for (let i = 0; i < seedIds.length; i++) {
        const sid = seedIds[i];
        if (!visited[sid]) {
          visited[sid] = true;
          q.push(sid);
        }
      }
      while (q.length > 0) {
        const cur = q.shift();
        const list = adj[cur] || [];
        for (let i = 0; i < list.length; i++) {
          const e = list[i];
          keepEdges[e.id] = true;
          const nxt = e[nextField];
          keepNodes[nxt] = true;
          if (!visited[nxt]) {
            visited[nxt] = true;
            q.push(nxt);
          }
        }
      }
    }
    traverse(outAdj, "toNode");
    traverse(inAdj, "fromNode");
    return { nodes: keepNodes, edges: keepEdges };
  }

  // Pure subgraph filter & Sugiyama-lite layered DAG layout engine.
  // Exported on globalThis.__ellDataflowEngine for deterministic Node tests.
  function filterDataflowGraph(raw, opts) {
    const allNodes = (raw && raw.nodes) ? raw.nodes : [];
    const allEdges = (raw && raw.edges) ? raw.edges : [];
    const mode = (raw && raw.mode) || "view";
    const scope = (opts && opts.scope) || "all";
    const showCallouts = opts && opts.showCallouts !== undefined ? !!opts.showCallouts : true;
    const showSecrets = !!(opts && opts.showSecrets);
    const showOrphans = opts && opts.showOrphans !== undefined ? !!opts.showOrphans : true;
    const focusNodeId = (opts && opts.focusNodeId) || "";

    const nodeById = Object.create(null);
    allNodes.forEach(function(n) { nodeById[n.id] = n; });

    // 1. Layer filtering (secrets & callouts).
    let edges = allEdges.filter(function(e) {
      if (!showSecrets && e.kind === "sds") return false;
      if (!showCallouts && e.kind === "callout") return false;
      return true;
    });

    let nodes = allNodes.filter(function(n) {
      if (!showSecrets && n.kind === "secret") return false;
      if (!showSecrets && n.external && n.subtitle === "external secret") return false;
      if (!showCallouts && n.calloutOnly) return false;
      return true;
    });

    const allowedIds = Object.create(null);
    nodes.forEach(function(n) { allowedIds[n.id] = true; });
    edges = edges.filter(function(e) { return !!allowedIds[e.fromNode] && !!allowedIds[e.toNode]; });

    // 2. Orphan filtering (hide clusters/route_configs/endpoints with zero edges).
    if (!showOrphans) {
      const deg = Object.create(null);
      edges.forEach(function(e) {
        deg[e.fromNode] = (deg[e.fromNode] || 0) + 1;
        deg[e.toNode] = (deg[e.toNode] || 0) + 1;
      });
      nodes = nodes.filter(function(n) {
        if (n.kind === "listener") return true;
        return (deg[n.id] || 0) > 0;
      });
      const kept = Object.create(null);
      nodes.forEach(function(n) { kept[n.id] = true; });
      edges = edges.filter(function(e) { return !!kept[e.fromNode] && !!kept[e.toNode]; });
    }

    // 3. Diff scope filtering ("all" | "paths" | "changed").
    const contextDim = Object.create(null);
    if (mode === "diff" && scope !== "all") {
      const changedSet = Object.create(null);
      nodes.forEach(function(n) {
        if (n.diff && n.diff !== "unchanged") changedSet[n.id] = true;
      });
      edges.forEach(function(e) {
        if (e.diff && e.diff !== "unchanged") {
          changedSet[e.fromNode] = true;
          changedSet[e.toNode] = true;
        }
      });

      if (scope === "changed") {
        nodes = nodes.filter(function(n) { return !!changedSet[n.id]; });
        edges = edges.filter(function(e) { return !!changedSet[e.fromNode] && !!changedSet[e.toNode]; });
      } else {
        // "paths": keep all changed nodes plus upstream/downstream context along directed paths.
        const keep = bfsConnected(edges, Object.keys(changedSet)).nodes;
        nodes = nodes.filter(function(n) {
          if (!keep[n.id]) return false;
          if (!changedSet[n.id] && (!n.diff || n.diff === "unchanged")) {
            contextDim[n.id] = true;
          }
          return true;
        });
        edges = edges.filter(function(e) { return !!keep[e.fromNode] && !!keep[e.toNode]; });
      }
    }

    // 4. Focus connected component isolation (upstream + downstream from focusNodeId).
    if (focusNodeId && allowedIds[focusNodeId]) {
      const keep = bfsConnected(edges, [focusNodeId]).nodes;
      nodes = nodes.filter(function(n) { return !!keep[n.id]; });
      edges = edges.filter(function(e) { return !!keep[e.fromNode] && !!keep[e.toNode]; });
    }

    return { nodes: nodes, edges: edges, contextDim: contextDim };
  }

  function defaultBaseRank(node) {
    switch (node.kind) {
      case "listener": return node.internal ? 2 : 0;
      case "filter_chain": return 1;
      case "route_config": return 2;
      case "cluster": return 3;
      case "endpoints":
      case "secret":
      case "bootstrap": return 4;
      case "drop": return 1;
      default: return 3;
    }
  }

  function visibleSubNodesForCard(node, compact, expandedCards) {
    if (compact) return { items: [], hiddenCount: 0 };
    const subs = node.subnodes || [];
    if (subs.length <= COLLAPSE_SUB_THRESHOLD || (expandedCards && expandedCards[node.id])) {
      return { items: subs, hiddenCount: 0 };
    }
    // Always keep changed sub-nodes plus up to MAX_UNCHANGED_SUBS_COLLAPSED unchanged ones.
    const kept = [];
    let unchangedKept = 0;
    let hiddenCount = 0;
    for (let i = 0; i < subs.length; i++) {
      const s = subs[i];
      if (s.diff && s.diff !== "unchanged") {
        kept.push(s);
      } else if (unchangedKept < MAX_UNCHANGED_SUBS_COLLAPSED) {
        kept.push(s);
        unchangedKept++;
      } else {
        hiddenCount++;
      }
    }
    return { items: kept, hiddenCount: hiddenCount };
  }

  function layoutDataflowGraph(nodes, edges, opts) {
    const compact = !!(opts && opts.compact);
    const expandedCards = (opts && opts.expandedCards) || {};

    const nodeById = Object.create(null);
    nodes.forEach(function(n) { nodeById[n.id] = n; });

    // Adjacency on non-callout edges first for clean spine ranking, then callout/sds.
    const outPrimary = Object.create(null);
    const inDegAll = Object.create(null);
    const inDegPrimary = Object.create(null);
    nodes.forEach(function(n) {
      outPrimary[n.id] = [];
      inDegAll[n.id] = 0;
      inDegPrimary[n.id] = 0;
    });
    edges.forEach(function(e) {
      if (!nodeById[e.fromNode] || !nodeById[e.toNode]) return;
      inDegAll[e.toNode]++;
      if (e.kind !== "callout" && e.kind !== "sds") {
        outPrimary[e.fromNode].push(e);
        inDegPrimary[e.toNode]++;
      }
    });

    // 1. Cycle detection via DFS on primary edges.
    const color = Object.create(null); // 0=white, 1=gray, 2=black
    const backEdgeSet = Object.create(null);
    function dfs(u) {
      color[u] = 1;
      const list = outPrimary[u] || [];
      for (let i = 0; i < list.length; i++) {
        const e = list[i];
        const v = e.toNode;
        if (color[v] === 1) {
          backEdgeSet[e.id] = true;
        } else if (!color[v]) {
          dfs(v);
        }
      }
      color[u] = 2;
    }
    // Start DFS from entry nodes (external listeners / inDeg == 0) first for deterministic cycle breaking.
    nodes.forEach(function(n) {
      if (!color[n.id] && inDegPrimary[n.id] === 0 && !n.internal) dfs(n.id);
    });
    nodes.forEach(function(n) {
      if (!color[n.id]) dfs(n.id);
    });

    // 2. Topological longest-path rank assignment.
    const rank = Object.create(null);
    nodes.forEach(function(n) {
      rank[n.id] = (inDegAll[n.id] === 0) ? defaultBaseRank(n) : 0;
    });

    const dagEdges = edges.filter(function(e) {
      return !backEdgeSet[e.id] && e.kind !== "callout" && e.kind !== "sds" && e.fromNode !== e.toNode;
    });
    // Relax longest paths (bounded by nodes.length).
    for (let iter = 0; iter < nodes.length; iter++) {
      let changed = false;
      for (let i = 0; i < dagEdges.length; i++) {
        const e = dagEdges[i];
        const minTarget = rank[e.fromNode] + 1;
        if (rank[e.toNode] < minTarget) {
          rank[e.toNode] = minTarget;
          changed = true;
        }
      }
      if (!changed) break;
    }

    // Place callout-only / secret / external-secret nodes neatly after their callers.
    edges.forEach(function(e) {
      if (e.kind !== "callout" && e.kind !== "sds") return;
      const tgt = nodeById[e.toNode];
      if (!tgt) return;
      if (tgt.calloutOnly || tgt.kind === "secret" || (tgt.external && tgt.subtitle === "external secret")) {
        const want = Math.max(rank[e.fromNode] + 1, tgt.kind === "secret" ? 2 : 3);
        if (rank[tgt.id] < want) rank[tgt.id] = want;
      }
    });

    // Compress any empty gaps in rank indices while preserving relative order.
    const usedRanks = [];
    const seenRank = Object.create(null);
    nodes.forEach(function(n) {
      const r = rank[n.id];
      if (!seenRank[r]) { seenRank[r] = true; usedRanks.push(r); }
    });
    usedRanks.sort(function(a, b) { return a - b; });
    const rankCompactMap = Object.create(null);
    usedRanks.forEach(function(r, idx) { rankCompactMap[r] = idx; });

    const columns = usedRanks.map(function() { return []; });
    nodes.forEach(function(n) {
      const c = rankCompactMap[rank[n.id]];
      rank[n.id] = c;
      columns[c].push(n);
    });

    // 3. Precompute card sizes & visible sub-nodes.
    const HDR_H = 44;
    const SUB_H = 24;
    const SUB_GAP = 4;
    const CARD_PAD_B = 8;
    const COL_GAP = 86;
    const ROW_GAP = 18;

    const cardMeta = Object.create(null);
    const colWidth = columns.map(function() { return 232; });
    columns.forEach(function(col, cIdx) {
      let maxW = 232;
      col.forEach(function(n) {
        const vis = visibleSubNodesForCard(n, compact, expandedCards);
        const w = (n.kind === "route_config") ? 264 : (n.kind === "filter_chain" ? 248 : 232);
        if (w > maxW) maxW = w;
        const rows = vis.items.length + (vis.hiddenCount > 0 ? 1 : 0);
        const h = rows > 0 ? (HDR_H + rows * (SUB_H + SUB_GAP) + CARD_PAD_B) : (HDR_H + 6);
        cardMeta[n.id] = {
          w: w,
          h: h,
          visSubs: vis.items,
          hiddenCount: vis.hiddenCount
        };
      });
      colWidth[cIdx] = maxW;
    });

    // 4. Crossing minimization (barycenter ordering across columns, 3 alternating sweeps).
    const orderInCol = Object.create(null);
    function refreshOrder() {
      columns.forEach(function(col) {
        col.forEach(function(n, idx) { orderInCol[n.id] = idx; });
      });
    }
    refreshOrder();

    const inNeighbors = Object.create(null);
    const outNeighbors = Object.create(null);
    nodes.forEach(function(n) { inNeighbors[n.id] = []; outNeighbors[n.id] = []; });
    edges.forEach(function(e) {
      if (backEdgeSet[e.id] || !nodeById[e.fromNode] || !nodeById[e.toNode]) return;
      // Record sub-node index fractional offset so Route #1 stays above Route #3!
      let frac = 0;
      if (e.fromSub && cardMeta[e.fromNode]) {
        const subs = cardMeta[e.fromNode].visSubs;
        for (let i = 0; i < subs.length; i++) {
          if (subs[i].id === e.fromSub) {
            frac = (i + 0.5) / Math.max(1, subs.length) * 0.45;
            break;
          }
        }
      }
      inNeighbors[e.toNode].push({ id: e.fromNode, offset: frac });
      outNeighbors[e.fromNode].push({ id: e.toNode, offset: 0 });
    });

    function sortColumnByBarycenter(col, neighborMap) {
      const scored = col.map(function(n, origIdx) {
        const nbrs = neighborMap[n.id] || [];
        if (nbrs.length === 0) {
          return { n: n, score: origIdx + (n.calloutOnly ? 1000 : 0), orig: origIdx };
        }
        let sum = 0;
        for (let i = 0; i < nbrs.length; i++) {
          sum += (orderInCol[nbrs[i].id] || 0) + nbrs[i].offset;
        }
        let avg = sum / nbrs.length;
        if (n.calloutOnly) avg += 50; // Keep callout clusters clustered cleanly near the bottom of their column.
        return { n: n, score: avg, orig: origIdx };
      });
      scored.sort(function(a, b) {
        if (Math.abs(a.score - b.score) > 1e-6) return a.score - b.score;
        return a.orig - b.orig;
      });
      for (let i = 0; i < scored.length; i++) col[i] = scored[i].n;
    }

    for (let pass = 0; pass < 3; pass++) {
      for (let c = 1; c < columns.length; c++) {
        sortColumnByBarycenter(columns[c], inNeighbors);
        refreshOrder();
      }
      for (let c = columns.length - 2; c >= 0; c--) {
        sortColumnByBarycenter(columns[c], outNeighbors);
        refreshOrder();
      }
    }

    // 5. Assign exact (x, y) coordinates for cards and sub-nodes.
    const pos = Object.create(null);
    const subPos = Object.create(null);
    let curX = 20;
    let maxY = 220;

    columns.forEach(function(col, cIdx) {
      let curY = 24;
      const cw = colWidth[cIdx];
      col.forEach(function(n) {
        const m = cardMeta[n.id];
        pos[n.id] = { x: curX, y: curY, w: m.w, h: m.h, rank: cIdx };
        for (let i = 0; i < m.visSubs.length; i++) {
          const s = m.visSubs[i];
          subPos[n.id + "::" + s.id] = {
            x: curX + 8,
            y: curY + HDR_H + i * (SUB_H + SUB_GAP),
            w: m.w - 16,
            h: SUB_H
          };
        }
        curY += m.h + ROW_GAP;
        if (curY > maxY) maxY = curY;
      });
      curX += cw + COL_GAP;
    });

    const totalW = Math.max(curX - COL_GAP + 40, 320);
    const totalH = maxY + 36;

    return {
      pos: pos,
      subPos: subPos,
      cardMeta: cardMeta,
      backEdgeSet: backEdgeSet,
      rank: rank,
      bounds: { w: totalW, h: totalH },
      HDR_H: HDR_H,
      SUB_H: SUB_H,
      SUB_GAP: SUB_GAP
    };
  }

  function computeConnectedSubgraph(startNodeId, edges) {
    if (!startNodeId) {
      return { nodes: Object.create(null), edges: Object.create(null) };
    }
    return bfsConnected(edges, [startNodeId]);
  }

  if (typeof globalThis !== "undefined") {
    globalThis.__ellDataflowEngine = {
      filterDataflowGraph: filterDataflowGraph,
      layoutDataflowGraph: layoutDataflowGraph,
      computeConnectedSubgraph: computeConnectedSubgraph
    };
  }

  if (typeof document === "undefined") return;

  // ===========================================================================
  // Interactive Browser UI Controller
  // ===========================================================================
  const dataEl = document.getElementById("ell-dataflow");
  let graphData = { mode: "view", stats: {}, nodes: [], edges: [] };
  if (dataEl) {
    try { graphData = JSON.parse(dataEl.textContent || "{}"); } catch (_) {}
  }
  if (!graphData.nodes) graphData.nodes = [];
  if (!graphData.edges) graphData.edges = [];

  const btnOpen = document.getElementById("btn-dataflow");
  const panel = document.getElementById("dataflow-panel");
  const resizer = document.getElementById("df-resizer");
  const svg = document.getElementById("df-svg");
  const canvasWrap = document.getElementById("df-canvas-wrap");
  const statsEl = document.getElementById("df-stats");
  const legendEl = document.getElementById("df-legend");
  const searchInput = document.getElementById("df-search");
  const emptyEl = document.getElementById("df-empty");
  const tooltipEl = document.getElementById("df-tooltip");
  const refPickerEl = document.getElementById("df-ref-picker");
  const btnCallouts = document.getElementById("btn-df-callouts");
  const btnSecrets = document.getElementById("btn-df-secrets");
  const btnOrphans = document.getElementById("btn-df-orphans");
  const btnCompact = document.getElementById("btn-df-compact");
  const btnUnpin = document.getElementById("btn-df-unpin");
  const btnClearFocus = document.getElementById("btn-df-clear-focus");
  const btnZoomIn = document.getElementById("btn-df-zin");
  const btnZoomOut = document.getElementById("btn-df-zout");
  const btnFit = document.getElementById("btn-df-fit");
  const btnMax = document.getElementById("btn-df-max");
  const btnClose = document.getElementById("btn-df-close");
  const scopeButtons = document.querySelectorAll("#df-scope-group button[data-df-scope]");

  if (!panel || !svg) return;

  const state = {
    open: false,
    renderedOnce: false,
    maximized: false,
    customHeight: 0,
    scope: "all",
    showCallouts: true,
    showSecrets: false,
    showOrphans: true,
    compact: false,
    search: "",
    focusNodeId: "",
    pinnedNodeId: "",
    selectedId: "",
    expandedCards: Object.create(null),
    tx: 20,
    ty: 16,
    scale: 0.95,
    bounds: { w: 800, h: 300 },
    visibleNodes: [],
    visibleEdges: [],
    anchorToIds: Object.create(null)
  };

  // Show secret count on Secrets toggle button so users know if secrets exist.
  const secretCount = graphData.nodes.filter(function(n) {
    return n.kind === "secret" || (n.external && n.subtitle === "external secret");
  }).length;
  if (btnSecrets) {
    if (secretCount > 0) {
      btnSecrets.textContent = "Secrets (" + secretCount + ")";
    } else {
      btnSecrets.style.display = "none";
    }
  }

  // Index anchor -> graph element IDs for Code -> Graph highlight sync.
  graphData.nodes.forEach(function(n) {
    if (n.anchor) {
      if (!state.anchorToIds[n.anchor]) state.anchorToIds[n.anchor] = [];
      state.anchorToIds[n.anchor].push(n.id);
    }
    (n.subnodes || []).forEach(function(s) {
      if (s.anchor) {
        if (!state.anchorToIds[s.anchor]) state.anchorToIds[s.anchor] = [];
        state.anchorToIds[s.anchor].push(s.id);
      }
    });
  });

  function truncate(str, max) {
    if (!str) return "";
    if (str.length <= max) return str;
    return str.slice(0, max - 1) + "…";
  }

  function diffGlyph(d) {
    if (d === "removed") return "−";
    if (d === "added") return "+";
    if (d === "modified") return "~";
    return "";
  }

  function diffColorVar(d) {
    if (d === "removed") return "var(--diff-del-border, #f85149)";
    if (d === "added") return "var(--diff-add-border, #3fb950)";
    if (d === "modified") return "var(--diff-mod-border, #a371f7)";
    return "";
  }

  function kindStripeColor(node) {
    if (node.diff && node.diff !== "unchanged") return diffColorVar(node.diff);
    switch (node.kind) {
      case "listener": return node.internal ? "var(--tok-var, var(--accent))" : "var(--tok-block, var(--accent))";
      case "filter_chain": return "var(--tok-keyword, var(--accent))";
      case "route_config": return "var(--tok-label, var(--tok-unit))";
      case "cluster": return "var(--tok-string, var(--accent))";
      case "endpoints": return "var(--tok-type, var(--fg-muted))";
      case "secret": return "var(--tok-directive, var(--fg-muted))";
      case "bootstrap": return "var(--tok-fn, var(--fg-muted))";
      case "drop": return "var(--diff-del-border, var(--tok-bool))";
      default: return "var(--fg-muted)";
    }
  }

  function closeRefPicker() {
    if (refPickerEl) refPickerEl.classList.add("hidden");
  }

  function hideTooltip() {
    if (tooltipEl) tooltipEl.classList.add("hidden");
  }

  function positionInCanvas(boxEl, ev, offset, defW, defH, flipUp) {
    const rect = canvasWrap.getBoundingClientRect();
    const w = boxEl.offsetWidth || defW;
    const h = boxEl.offsetHeight || defH;
    const rawX = ev.clientX - rect.left + offset;
    const rawY = ev.clientY - rect.top + offset;
    const fallbackY = flipUp ? (ev.clientY - rect.top - h - 10) : undefined;
    const nav = typeof window !== "undefined" ? window.__ellNav : null;
    let pos;
    if (nav && typeof nav.clampBox === "function") {
      pos = nav.clampBox(rawX, rawY, w, h, rect.width, rect.height, 8, fallbackY);
    } else {
      let left = rawX, top = rawY;
      if (left + w > rect.width - 8) left = Math.max(8, rect.width - w - 8);
      if (top + h > rect.height - 8) top = Math.max(8, typeof fallbackY === "number" ? fallbackY : (rect.height - h - 8));
      pos = { left: left, top: top };
    }
    boxEl.style.left = pos.left + "px";
    boxEl.style.top = pos.top + "px";
  }

  function showTooltip(ev, title, body, meta) {
    if (!tooltipEl || !canvasWrap) return;
    tooltipEl.textContent = "";
    const t = document.createElement("div");
    t.className = "df-tip-title";
    t.textContent = title;
    tooltipEl.appendChild(t);
    if (body) {
      const b = document.createElement("div");
      b.className = "df-tip-body";
      b.textContent = body;
      tooltipEl.appendChild(b);
    }
    if (meta) {
      const m = document.createElement("div");
      m.className = "df-tip-meta";
      m.textContent = meta;
      tooltipEl.appendChild(m);
    }
    tooltipEl.classList.remove("hidden");
    positionInCanvas(tooltipEl, ev, 12, 240, 56, true);
  }

  function showRefPicker(ev, node) {
    if (!refPickerEl || !canvasWrap) return;
    const refs = node.refAnchors || [];
    if (refs.length === 0) return;
    if (refs.length === 1) {
      jumpToAnchor(refs[0]);
      return;
    }
    refPickerEl.textContent = "";
    const head = document.createElement("div");
    head.className = "df-ref-picker-title";
    head.textContent = "Referenced by (" + refs.length + " sites)";
    refPickerEl.appendChild(head);
    refs.forEach(function(anc, i) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "df-ref-picker-item";
      const targetEl = document.getElementById(anc);
      let label = "Reference #" + (i + 1) + " (" + anc + ")";
      if (targetEl) {
        const txt = (targetEl.textContent || "").trim();
        if (txt) label = "#" + (i + 1) + " · " + truncate(txt, 38);
      }
      btn.textContent = label;
      btn.addEventListener("click", function() {
        closeRefPicker();
        jumpToAnchor(anc);
      });
      refPickerEl.appendChild(btn);
    });
    refPickerEl.classList.remove("hidden");
    positionInCanvas(refPickerEl, ev, 8, 240, 120, false);
  }

  function jumpToAnchor(anchorId) {
    if (!anchorId) return;
    const nav = window.__ellNav;
    if (nav && typeof nav.navigateTo === "function") {
      nav.navigateTo(anchorId, nav.getCurrentAnchor ? nav.getCurrentAnchor() : "");
      return;
    }
    const el = document.getElementById(anchorId);
    if (el && el.scrollIntoView) el.scrollIntoView({ behavior: "smooth", block: "center" });
  }

  function maybeOpenProtoDoc(ev, protoType) {
    if (!ev.shiftKey || !protoType) return false;
    const nav = window.__ellNav;
    if (nav && typeof nav.openProtoDoc === "function") {
      nav.openProtoDoc(protoType);
      return true;
    }
    return false;
  }

  function applyTransform() {
    const vp = document.getElementById("df-viewport");
    if (vp) vp.setAttribute("transform", "translate(" + state.tx + "," + state.ty + ") scale(" + state.scale + ")");
  }

  function fitToView() {
    if (!canvasWrap) return;
    const rect = canvasWrap.getBoundingClientRect();
    if (!rect.width || !rect.height) return;
    const sx = (rect.width - 20) / Math.max(1, state.bounds.w);
    const sy = (rect.height - 34) / Math.max(1, state.bounds.h);
    state.scale = Math.min(1.05, Math.max(0.28, Math.min(sx, sy)));
    state.tx = Math.max(10, (rect.width - state.bounds.w * state.scale) / 2);
    state.ty = Math.max(8, (rect.height - 26 - state.bounds.h * state.scale) / 2);
    applyTransform();
  }

  function findVisibleNodeById(id) {
    if (!id) return null;
    for (let i = 0; i < state.visibleNodes.length; i++) {
      if (state.visibleNodes[i].id === id) return state.visibleNodes[i];
    }
    return null;
  }

  function traceConnected(startNodeId) {
    const sub = computeConnectedSubgraph(startNodeId, state.visibleEdges);
    applyHighlight(sub.nodes, sub.edges);
  }

  function applyHighlight(keepNodes, keepEdges) {
    svg.querySelectorAll(".df-node").forEach(function(el) {
      el.classList.toggle("df-dim", !keepNodes[el.getAttribute("data-node-id")]);
    });
    svg.querySelectorAll(".df-edge").forEach(function(el) {
      const hit = !!keepEdges[el.getAttribute("data-edge-id")];
      el.classList.toggle("df-dim", !hit);
      el.classList.toggle("df-edge-hi", hit);
    });
  }

  function clearHighlight() {
    svg.querySelectorAll(".df-dim").forEach(function(el) { el.classList.remove("df-dim"); });
    svg.querySelectorAll(".df-edge-hi").forEach(function(el) { el.classList.remove("df-edge-hi"); });
    hideTooltip();
  }

  function applyPinVisuals() {
    clearHighlight();
    const pinnedId = state.pinnedNodeId;
    const pinnedNode = pinnedId ? findVisibleNodeById(pinnedId) : null;
    if (pinnedId && !pinnedNode) {
      state.pinnedNodeId = "";
    }
    const activeId = state.pinnedNodeId;

    let keepNodes = null;
    let keepEdges = null;
    if (activeId) {
      const sub = computeConnectedSubgraph(activeId, state.visibleEdges);
      keepNodes = sub.nodes;
      keepEdges = sub.edges;
    }

    svg.querySelectorAll(".df-node").forEach(function(el) {
      const nid = el.getAttribute("data-node-id");
      const isPinned = !!activeId && nid === activeId;
      el.classList.toggle("df-pinned", isPinned);
      el.classList.toggle("df-pin-dim", !!activeId && !keepNodes[nid]);
    });

    svg.querySelectorAll(".df-pin-btn").forEach(function(btn) {
      const nid = btn.getAttribute("data-pin-node");
      const isPinned = !!activeId && nid === activeId;
      btn.classList.toggle("df-pin-active", isPinned);
      btn.setAttribute("aria-pressed", String(isPinned));
      const nName = btn.getAttribute("data-pin-name") || nid;
      btn.setAttribute("aria-label", (isPinned ? "Unpin " : "Pin ") + nName + " dataflow");
    });

    svg.querySelectorAll(".df-edge").forEach(function(el) {
      const eid = el.getAttribute("data-edge-id");
      const hit = !!activeId && !!keepEdges[eid];
      el.classList.toggle("df-pin-dim", !!activeId && !hit);
      el.classList.toggle("df-pin-edge-hi", hit);
    });

    if (btnUnpin) {
      if (activeId && pinnedNode) {
        btnUnpin.classList.remove("hidden");
        btnUnpin.textContent = "Pinned: " + truncate(pinnedNode.name || activeId, 20) + " ×";
      } else {
        btnUnpin.classList.add("hidden");
        btnUnpin.textContent = "Unpin ×";
      }
    }
  }

  function togglePinNode(nodeId) {
    state.pinnedNodeId = (state.pinnedNodeId === nodeId) ? "" : nodeId;
    applyPinVisuals();
  }

  function updateLegend() {
    if (!legendEl) return;
    legendEl.textContent = "";
    if (graphData.mode === "diff") {
      [
        { cls: "df-leg-del", txt: "■ −Removed" },
        { cls: "df-leg-add", txt: "■ +Added" },
        { cls: "df-leg-mod", txt: "■ ~Modified" }
      ].forEach(function(it) {
        const s = document.createElement("span");
        s.className = it.cls;
        s.textContent = it.txt;
        legendEl.appendChild(s);
      });
    } else {
      [
        { cls: "df-leg-int", txt: "━ Internal" },
        { cls: "df-leg-call", txt: "┄ Callout" }
      ].forEach(function(it) {
        const s = document.createElement("span");
        s.className = it.cls;
        s.textContent = it.txt;
        legendEl.appendChild(s);
      });
    }
  }

  function nodeMatchesSearch(node, needle) {
    if (!needle) return true;
    if ((node.name || "").toLowerCase().indexOf(needle) >= 0) return true;
    if ((node.subtitle || "").toLowerCase().indexOf(needle) >= 0) return true;
    if ((node.kind || "").toLowerCase().indexOf(needle) >= 0) return true;
    const subs = node.subnodes || [];
    for (let i = 0; i < subs.length; i++) {
      if ((subs[i].label || "").toLowerCase().indexOf(needle) >= 0) return true;
      if ((subs[i].detail || "").toLowerCase().indexOf(needle) >= 0) return true;
    }
    return false;
  }

  function renderGraph(autoFit) {
    closeRefPicker();
    hideTooltip();
    updateLegend();

    const filtered = filterDataflowGraph(graphData, {
      scope: state.scope,
      showCallouts: state.showCallouts,
      showSecrets: state.showSecrets,
      showOrphans: state.showOrphans,
      focusNodeId: state.focusNodeId
    });
    state.visibleNodes = filtered.nodes;
    state.visibleEdges = filtered.edges;

    if (state.pinnedNodeId && !findVisibleNodeById(state.pinnedNodeId)) {
      state.pinnedNodeId = "";
    }
    if (btnUnpin && !state.pinnedNodeId) {
      btnUnpin.classList.add("hidden");
      btnUnpin.textContent = "Unpin ×";
    }

    if (btnClearFocus) {
      btnClearFocus.classList.toggle("hidden", !state.focusNodeId);
    }

    if (statsEl) {
      statsEl.textContent = filtered.nodes.length + " nodes · " + filtered.edges.length + " edges";
    }

    const NS = "http://www.w3.org/2000/svg";
    svg.textContent = "";

    if (filtered.nodes.length === 0) {
      if (emptyEl) emptyEl.classList.remove("hidden");
      return;
    }
    if (emptyEl) emptyEl.classList.add("hidden");

    const layout = layoutDataflowGraph(filtered.nodes, filtered.edges, {
      compact: state.compact,
      expandedCards: state.expandedCards
    });
    state.bounds = layout.bounds;

    // SVG Arrowhead markers
    const defs = document.createElementNS(NS, "defs");
    [
      { id: "df-arr-def", fill: "var(--fg-muted)" },
      { id: "df-arr-del", fill: "var(--diff-del-border, #f85149)" },
      { id: "df-arr-add", fill: "var(--diff-add-border, #3fb950)" },
      { id: "df-arr-mod", fill: "var(--diff-mod-border, #a371f7)" },
      { id: "df-arr-call", fill: "var(--tok-unit, #ffb86c)" },
      { id: "df-arr-int", fill: "var(--accent)" }
    ].forEach(function(m) {
      const mk = document.createElementNS(NS, "marker");
      mk.setAttribute("id", m.id);
      mk.setAttribute("viewBox", "0 0 10 10");
      mk.setAttribute("refX", "8.5");
      mk.setAttribute("refY", "5");
      mk.setAttribute("markerWidth", "6");
      mk.setAttribute("markerHeight", "6");
      mk.setAttribute("orient", "auto-start-reverse");
      const p = document.createElementNS(NS, "path");
      p.setAttribute("d", "M 0 1.5 L 9 5 L 0 8.5 z");
      p.setAttribute("fill", m.fill);
      mk.appendChild(p);
      defs.appendChild(mk);
    });
    svg.appendChild(defs);

    const vp = document.createElementNS(NS, "g");
    vp.setAttribute("id", "df-viewport");
    vp.setAttribute("transform", "translate(" + state.tx + "," + state.ty + ") scale(" + state.scale + ")");
    svg.appendChild(vp);

    const edgeLayer = document.createElementNS(NS, "g");
    const nodeLayer = document.createElementNS(NS, "g");
    vp.appendChild(edgeLayer);
    vp.appendChild(nodeLayer);

    const needle = state.search.trim().toLowerCase();

    // Draw edges
    filtered.edges.forEach(function(e) {
      const fp = layout.pos[e.fromNode];
      const tp = layout.pos[e.toNode];
      if (!fp || !tp) return;

      let y1 = fp.y + layout.HDR_H / 2;
      if (!state.compact && e.fromSub && layout.subPos[e.fromNode + "::" + e.fromSub]) {
        const sp = layout.subPos[e.fromNode + "::" + e.fromSub];
        y1 = sp.y + sp.h / 2;
      }
      let y2 = tp.y + layout.HDR_H / 2;
      if (!state.compact && e.toSub && layout.subPos[e.toNode + "::" + e.toSub]) {
        const sp2 = layout.subPos[e.toNode + "::" + e.toSub];
        y2 = sp2.y + sp2.h / 2;
      }

      const isBack = !!layout.backEdgeSet[e.id] || tp.x <= fp.x;
      const x1 = fp.x + fp.w;
      const x2 = tp.x;
      let pathD = "";
      let lblX = 0, lblY = 0;

      if (isBack) {
        // Route feedback edge cleanly over top/bottom channel.
        const loopY = Math.min(fp.y, tp.y) - 28;
        pathD = "M " + x1 + " " + y1 + " C " + (x1 + 48) + " " + loopY + ", " + (x2 - 48) + " " + loopY + ", " + x2 + " " + y2;
        lblX = (x1 + x2) / 2;
        lblY = loopY + 4;
      } else {
        const rankSpan = Math.max(1, (tp.rank || 0) - (fp.rank || 0));
        const dx = Math.max(38, (x2 - x1) * 0.42);
        const lift = rankSpan > 1 ? -Math.min(72, 24 * rankSpan) : 0;
        pathD = "M " + x1 + " " + y1 + " C " + (x1 + dx) + " " + (y1 + lift) + ", " + (x2 - dx) + " " + (y2 + lift) + ", " + x2 + " " + y2;
        lblX = x1 + (x2 - x1) * 0.34;
        lblY = y1 + (y2 - y1) * 0.34 + lift * 0.65 - 6;
      }

      const g = document.createElementNS(NS, "g");
      const diffCls = "df-diff-" + (e.diff || "unchanged");
      g.setAttribute("class", "df-edge df-kind-" + e.kind + " " + diffCls);
      g.setAttribute("data-edge-id", e.id);

      const hit = document.createElementNS(NS, "path");
      hit.setAttribute("d", pathD);
      hit.setAttribute("fill", "none");
      hit.setAttribute("stroke", "transparent");
      hit.setAttribute("stroke-width", "12");
      g.appendChild(hit);

      const p = document.createElementNS(NS, "path");
      p.setAttribute("class", "df-edge-path");
      p.setAttribute("d", pathD);
      let mk = "df-arr-def";
      if (e.diff === "removed") mk = "df-arr-del";
      else if (e.diff === "added") mk = "df-arr-add";
      else if (e.diff === "modified") mk = "df-arr-mod";
      else if (e.kind === "callout") mk = "df-arr-call";
      else if (e.kind === "internal_hop") mk = "df-arr-int";
      else if (e.kind === "drop") mk = "df-arr-del";
      p.setAttribute("marker-end", "url(#" + mk + ")");
      g.appendChild(p);

      if (e.label) {
        const lblText = truncate(e.label, 18);
        const tw = lblText.length * 6.3 + 12;
        const bg = document.createElementNS(NS, "rect");
        bg.setAttribute("class", "df-edge-lbl-bg");
        bg.setAttribute("x", lblX - tw / 2);
        bg.setAttribute("y", lblY - 9);
        bg.setAttribute("width", tw);
        bg.setAttribute("height", 16);
        bg.setAttribute("rx", 8);
        if (e.diff && e.diff !== "unchanged") {
          bg.setAttribute("stroke", diffColorVar(e.diff));
        }
        g.appendChild(bg);

        const txt = document.createElementNS(NS, "text");
        txt.setAttribute("class", "df-edge-lbl-txt");
        txt.setAttribute("x", lblX);
        txt.setAttribute("y", lblY + 2.5);
        txt.setAttribute("text-anchor", "middle");
        if (e.diff && e.diff !== "unchanged") {
          txt.setAttribute("fill", diffColorVar(e.diff));
        }
        txt.textContent = lblText;
        g.appendChild(txt);
      }

      g.addEventListener("click", function(ev) {
        ev.stopPropagation();
        if (e.anchor) jumpToAnchor(e.anchor);
      });
      g.addEventListener("mouseenter", function(ev) {
        if (!state.pinnedNodeId) {
          const kn = Object.create(null);
          kn[e.fromNode] = true;
          kn[e.toNode] = true;
          const ke = Object.create(null);
          ke[e.id] = true;
          applyHighlight(kn, ke);
        }
        showTooltip(
          ev,
          e.kind.replace("_", " ").toUpperCase() + (e.label ? " · " + e.label : ""),
          e.diff && e.diff !== "unchanged" ? "Change: " + e.diff : "Dataflow connection",
          e.anchor ? "Click to jump to reference site" : ""
        );
      });
      g.addEventListener("mouseleave", clearHighlight);
      edgeLayer.appendChild(g);
    });

    // Draw compound node cards
    filtered.nodes.forEach(function(n) {
      const p = layout.pos[n.id];
      const meta = layout.cardMeta[n.id];
      if (!p || !meta) return;

      const matchQ = nodeMatchesSearch(n, needle);
      const clsParts = ["df-node", "df-diff-" + (n.diff || "unchanged")];
      if (n.external) clsParts.push("df-external");
      if (n.kind === "drop") clsParts.push("df-drop");
      if (state.selectedId === n.id) clsParts.push("df-selected");
      if (filtered.contextDim[n.id]) clsParts.push("df-ctx-muted");
      if (!matchQ) clsParts.push("df-search-dim");

      const g = document.createElementNS(NS, "g");
      g.setAttribute("class", clsParts.join(" "));
      g.setAttribute("data-node-id", n.id);
      if (n.anchor) g.setAttribute("data-df-anchor", n.anchor);

      const bg = document.createElementNS(NS, "rect");
      bg.setAttribute("class", "df-card-bg");
      bg.setAttribute("x", p.x);
      bg.setAttribute("y", p.y);
      bg.setAttribute("width", p.w);
      bg.setAttribute("height", p.h);
      bg.setAttribute("rx", 7);
      g.appendChild(bg);

      const stripe = document.createElementNS(NS, "rect");
      stripe.setAttribute("x", p.x);
      stripe.setAttribute("y", p.y);
      stripe.setAttribute("width", 4.5);
      stripe.setAttribute("height", p.h);
      stripe.setAttribute("rx", 2);
      stripe.setAttribute("fill", kindStripeColor(n));
      g.appendChild(stripe);

      const hasDiff = !!(n.diff && n.diff !== "unchanged");
      const titleReserve = hasDiff ? 55 : 41;
      const maxTitleChars = Math.max(8, Math.floor((p.w - titleReserve) / 7.3));
      const title = document.createElementNS(NS, "text");
      title.setAttribute("class", "df-txt-title" + (n.diff === "removed" ? " df-txt-strike" : ""));
      title.setAttribute("x", p.x + 12);
      title.setAttribute("y", p.y + 18);
      title.textContent = truncate(n.name, maxTitleChars);
      g.appendChild(title);

      const kindLbl = n.kind === "external" ? "" : n.kind.replace("_", " ");
      const subStr = kindLbl && n.subtitle ? (kindLbl + " · " + n.subtitle) : (n.subtitle || kindLbl);
      const sub = document.createElementNS(NS, "text");
      sub.setAttribute("class", "df-txt-sub");
      sub.setAttribute("x", p.x + 12);
      sub.setAttribute("y", p.y + 34);
      sub.textContent = truncate(subStr, Math.floor((p.w - 26) / 6.2));
      g.appendChild(sub);

      if (hasDiff) {
        const dg = document.createElementNS(NS, "text");
        dg.setAttribute("x", p.x + p.w - 34);
        dg.setAttribute("y", p.y + 19);
        dg.setAttribute("text-anchor", "middle");
        dg.setAttribute("fill", diffColorVar(n.diff));
        dg.setAttribute("font-family", "var(--font-mono)");
        dg.setAttribute("font-size", "13");
        dg.setAttribute("font-weight", "700");
        dg.textContent = diffGlyph(n.diff);
        g.appendChild(dg);
      }

      // Pin button in top-right header corner
      const pinX = p.x + p.w - 25;
      const pinY = p.y + 5;
      const pinBtn = document.createElementNS(NS, "g");
      pinBtn.setAttribute("class", "df-pin-btn");
      pinBtn.setAttribute("role", "button");
      pinBtn.setAttribute("tabindex", "0");
      pinBtn.setAttribute("data-pin-node", n.id);
      pinBtn.setAttribute("data-pin-name", n.name || n.id);
      pinBtn.setAttribute("aria-pressed", "false");
      pinBtn.setAttribute("aria-label", "Pin " + (n.name || n.id) + " dataflow");

      const pinBg = document.createElementNS(NS, "rect");
      pinBg.setAttribute("class", "df-pin-bg");
      pinBg.setAttribute("x", pinX);
      pinBg.setAttribute("y", pinY);
      pinBg.setAttribute("width", 20);
      pinBg.setAttribute("height", 20);
      pinBg.setAttribute("rx", 4);
      pinBtn.appendChild(pinBg);

      const pinIcon = document.createElementNS(NS, "path");
      pinIcon.setAttribute("class", "df-pin-icon");
      pinIcon.setAttribute("transform", "translate(" + (pinX + 2) + "," + (pinY + 2) + ")");
      pinIcon.setAttribute("d", "M 5 2.5 H 11 L 10.5 6.5 L 12.5 9.5 H 3.5 L 5.5 6.5 Z M 8 9.5 V 14");
      pinBtn.appendChild(pinIcon);

      pinBtn.addEventListener("mousedown", function(ev) { ev.stopPropagation(); });
      pinBtn.addEventListener("dblclick", function(ev) { ev.stopPropagation(); });
      pinBtn.addEventListener("click", function(ev) {
        ev.stopPropagation();
        togglePinNode(n.id);
      });
      pinBtn.addEventListener("keydown", function(ev) {
        if (ev.key === "Enter" || ev.key === " ") {
          ev.preventDefault();
          ev.stopPropagation();
          togglePinNode(n.id);
        }
      });
      pinBtn.addEventListener("mouseenter", function(ev) {
        ev.stopPropagation();
        const isPinned = state.pinnedNodeId === n.id;
        showTooltip(
          ev,
          (isPinned ? "Unpin " : "Pin ") + '"' + n.name + '"',
          isPinned ? "Restore full dataflow graph contrast" : "Gray out nodes not connected to this dataflow",
          "Click or press Enter · Esc to unpin"
        );
      });
      pinBtn.addEventListener("mouseleave", function(ev) {
        ev.stopPropagation();
        hideTooltip();
      });
      g.appendChild(pinBtn);

      // Clickable sub-node rows inside card
      if (!state.compact && meta.visSubs.length > 0) {
        meta.visSubs.forEach(function(s) {
          const sp = layout.subPos[n.id + "::" + s.id];
          if (!sp) return;
          const sg = document.createElementNS(NS, "g");
          const sCls = ["df-sub", "df-diff-" + (s.diff || "unchanged")];
          if (s.kind === "virtual_host" || s.kind === "matcher") sCls.push("df-sub-group");
          if (state.selectedId === s.id) sCls.push("df-selected");
          sg.setAttribute("class", sCls.join(" "));
          sg.setAttribute("data-sub-id", s.id);
          if (s.anchor) sg.setAttribute("data-df-anchor", s.anchor);

          const sr = document.createElementNS(NS, "rect");
          sr.setAttribute("class", "df-sub-bg");
          sr.setAttribute("x", sp.x);
          sr.setAttribute("y", sp.y);
          sr.setAttribute("width", sp.w);
          sr.setAttribute("height", sp.h);
          sr.setAttribute("rx", 4.5);
          sg.appendChild(sr);

          const prefix = (s.diff && s.diff !== "unchanged") ? (diffGlyph(s.diff) + " ") : "";
          const tagW = s.tag ? (s.tag.length * 6 + 10) : 0;
          const availChars = Math.max(10, Math.floor((sp.w - tagW - 14) / 6.7));
          const display = s.detail && (s.label.length + s.detail.length + 3 <= availChars)
            ? (s.label + " · " + s.detail)
            : s.label;

          const st = document.createElementNS(NS, "text");
          st.setAttribute("class", (s.kind === "virtual_host" ? "df-txt-row-muted" : "df-txt-row") + (s.diff === "removed" ? " df-txt-strike" : ""));
          st.setAttribute("x", sp.x + 7);
          st.setAttribute("y", sp.y + 15.5);
          st.textContent = truncate(prefix + display, availChars);
          sg.appendChild(st);

          if (s.tag) {
            const tg = document.createElementNS(NS, "text");
            tg.setAttribute("class", "df-txt-tag");
            tg.setAttribute("x", sp.x + sp.w - 6);
            tg.setAttribute("y", sp.y + 15);
            tg.setAttribute("text-anchor", "end");
            if (s.diff && s.diff !== "unchanged") tg.setAttribute("fill", diffColorVar(s.diff));
            tg.textContent = truncate(s.tag, 12);
            sg.appendChild(tg);
          }

          sg.addEventListener("click", function(ev) {
            ev.stopPropagation();
            if (maybeOpenProtoDoc(ev, s.protoType)) return;
            state.selectedId = s.id;
            updateSelectionClasses();
            if (s.anchor) jumpToAnchor(s.anchor);
          });
          sg.addEventListener("mouseenter", function(ev) {
            ev.stopPropagation();
            if (!state.pinnedNodeId) traceConnected(n.id);
            let metaLine = "Click to jump";
            if (s.indirectChange) metaLine = "Indirect %let change: " + s.indirectChange + " · Click to jump";
            else if (s.protoType) metaLine = "Click to jump · Shift+Click for Proto Docs";
            const body = [s.kind.replace("_", " "), s.detail, s.diff && s.diff !== "unchanged" ? ("diff: " + s.diff) : ""].filter(Boolean).join(" · ");
            showTooltip(ev, s.label, body, metaLine);
          });
          sg.addEventListener("mouseleave", clearHighlight);
          g.appendChild(sg);
        });

        // "+N more" expander row for collapsed large cards
        if (meta.hiddenCount > 0) {
          const my = p.y + layout.HDR_H + meta.visSubs.length * (layout.SUB_H + layout.SUB_GAP);
          const mg = document.createElementNS(NS, "g");
          mg.setAttribute("class", "df-sub df-sub-more");
          const mr = document.createElementNS(NS, "rect");
          mr.setAttribute("class", "df-sub-bg");
          mr.setAttribute("x", p.x + 8);
          mr.setAttribute("y", my);
          mr.setAttribute("width", p.w - 16);
          mr.setAttribute("height", layout.SUB_H);
          mr.setAttribute("rx", 4.5);
          mg.appendChild(mr);

          const mt = document.createElementNS(NS, "text");
          mt.setAttribute("class", "df-txt-row-muted");
          mt.setAttribute("x", p.x + p.w / 2);
          mt.setAttribute("y", my + 15.5);
          mt.setAttribute("text-anchor", "middle");
          mt.textContent = "+ " + meta.hiddenCount + " more (click to expand)";
          mg.appendChild(mt);

          mg.addEventListener("click", function(ev) {
            ev.stopPropagation();
            state.expandedCards[n.id] = true;
            renderGraph(false);
          });
          g.appendChild(mg);
        }
      }

      g.addEventListener("click", function(ev) {
        ev.stopPropagation();
        if (maybeOpenProtoDoc(ev, n.protoType)) return;
        state.selectedId = n.id;
        updateSelectionClasses();
        if (n.anchor) {
          jumpToAnchor(n.anchor);
        } else if (n.refAnchors && n.refAnchors.length > 0) {
          showRefPicker(ev, n);
        }
      });
      g.addEventListener("dblclick", function(ev) {
        ev.stopPropagation();
        state.focusNodeId = (state.focusNodeId === n.id) ? "" : n.id;
        renderGraph(true);
      });
      g.addEventListener("mouseenter", function(ev) {
        if (!state.pinnedNodeId) traceConnected(n.id);
        const hint = n.anchor
          ? "Click to jump · Pin to lock flow · Double-click to isolate" + (n.protoType ? " · Shift+Click for Proto Docs" : "")
          : "External/unmatched · Click to jump to caller · Pin to lock flow";
        showTooltip(ev, n.kind.replace("_", " ") + ' "' + n.name + '"', n.info || n.subtitle, hint);
      });
      g.addEventListener("mouseleave", clearHighlight);
      nodeLayer.appendChild(g);
    });

    applyPinVisuals();

    if (autoFit) fitToView();
  }

  function updateSelectionClasses() {
    svg.querySelectorAll(".df-selected").forEach(function(el) { el.classList.remove("df-selected"); });
    if (!state.selectedId) return;
    const hit = svg.querySelector('[data-node-id="' + state.selectedId + '"], [data-sub-id="' + state.selectedId + '"]');
    if (hit) hit.classList.add("df-selected");
  }

  function setOpen(open) {
    if (open && graphData.nodes.length === 0) return;
    state.open = open;
    panel.classList.toggle("hidden", !open);
    if (btnOpen) btnOpen.setAttribute("aria-expanded", String(open));
    if (open) {
      if (state.customHeight > 0 && !state.maximized) {
        panel.style.height = state.customHeight + "px";
      }
      renderGraph(!state.renderedOnce);
      state.renderedOnce = true;
    } else {
      closeRefPicker();
      hideTooltip();
    }
  }

  function setScope(nextScope) {
    state.scope = nextScope;
    scopeButtons.forEach(function(b) {
      b.setAttribute("aria-pressed", String(b.getAttribute("data-df-scope") === nextScope));
    });
    if (state.open) renderGraph(true);
  }

  // Wire toolbar & panel controls
  if (btnOpen) {
    btnOpen.addEventListener("click", function() { setOpen(!state.open); });
  }
  if (btnClose) {
    btnClose.addEventListener("click", function() { setOpen(false); });
  }
  if (btnMax) {
    btnMax.addEventListener("click", function() {
      state.maximized = !state.maximized;
      panel.classList.toggle("df-maximized", state.maximized);
      btnMax.setAttribute("aria-pressed", String(state.maximized));
      btnMax.textContent = state.maximized ? "⤡" : "⤢";
      if (!state.maximized && state.customHeight > 0) {
        panel.style.height = state.customHeight + "px";
      }
      fitToView();
    });
  }
  scopeButtons.forEach(function(b) {
    b.addEventListener("click", function() { setScope(b.getAttribute("data-df-scope")); });
  });
  function bindToggle(btn, stateKey) {
    if (!btn) return;
    btn.addEventListener("click", function() {
      state[stateKey] = !state[stateKey];
      btn.setAttribute("aria-pressed", String(state[stateKey]));
      if (state.open) renderGraph(true);
    });
  }
  bindToggle(btnCallouts, "showCallouts");
  bindToggle(btnSecrets, "showSecrets");
  bindToggle(btnOrphans, "showOrphans");
  bindToggle(btnCompact, "compact");
  if (btnUnpin) {
    btnUnpin.addEventListener("click", function() {
      state.pinnedNodeId = "";
      applyPinVisuals();
    });
  }
  if (btnClearFocus) {
    btnClearFocus.addEventListener("click", function() {
      state.focusNodeId = "";
      if (state.open) renderGraph(true);
    });
  }
  if (searchInput) {
    searchInput.addEventListener("input", function() {
      state.search = searchInput.value;
      if (state.open) renderGraph(false);
    });
  }
  if (btnZoomIn) {
    btnZoomIn.addEventListener("click", function() {
      state.scale = Math.min(2.4, state.scale * 1.18);
      applyTransform();
    });
  }
  if (btnZoomOut) {
    btnZoomOut.addEventListener("click", function() {
      state.scale = Math.max(0.25, state.scale / 1.18);
      applyTransform();
    });
  }
  if (btnFit) {
    btnFit.addEventListener("click", fitToView);
  }

  // Pan & mouse-wheel zoom on SVG canvas
  let panning = false, panStartX = 0, panStartY = 0;
  svg.addEventListener("mousedown", function(e) {
    if (e.target.closest(".df-node") || e.target.closest(".df-edge")) return;
    closeRefPicker();
    panning = true;
    panStartX = e.clientX - state.tx;
    panStartY = e.clientY - state.ty;
    svg.classList.add("panning");
  });
  window.addEventListener("mousemove", function(e) {
    if (!panning) return;
    state.tx = e.clientX - panStartX;
    state.ty = e.clientY - panStartY;
    applyTransform();
  });
  window.addEventListener("mouseup", function() {
    if (!panning) return;
    panning = false;
    svg.classList.remove("panning");
  });
  svg.addEventListener("dblclick", function(e) {
    if (e.target.closest(".df-node") || e.target.closest(".df-edge")) return;
    fitToView();
  });
  if (canvasWrap) {
    canvasWrap.addEventListener("wheel", function(e) {
      e.preventDefault();
      const factor = e.deltaY < 0 ? 1.09 : 0.92;
      const rect = canvasWrap.getBoundingClientRect();
      const mx = e.clientX - rect.left;
      const my = e.clientY - rect.top;
      const next = Math.min(2.5, Math.max(0.25, state.scale * factor));
      state.tx = mx - (mx - state.tx) * (next / state.scale);
      state.ty = my - (my - state.ty) * (next / state.scale);
      state.scale = next;
      applyTransform();
    }, { passive: false });
  }

  // Drag resizer + keyboard resize
  if (resizer) {
    let dragging = false;
    resizer.addEventListener("mousedown", function(e) {
      e.preventDefault();
      dragging = true;
      state.maximized = false;
      panel.classList.remove("df-maximized");
      if (btnMax) {
        btnMax.setAttribute("aria-pressed", "false");
        btnMax.textContent = "⤢";
      }
      resizer.classList.add("dragging");
    });
    window.addEventListener("mousemove", function(e) {
      if (!dragging) return;
      const minH = 180;
      const maxH = Math.round(window.innerHeight * 0.82);
      const h = Math.min(maxH, Math.max(minH, window.innerHeight - e.clientY));
      state.customHeight = h;
      panel.style.height = h + "px";
    });
    window.addEventListener("mouseup", function() {
      if (!dragging) return;
      dragging = false;
      resizer.classList.remove("dragging");
    });
    resizer.addEventListener("keydown", function(e) {
      if (e.key !== "ArrowUp" && e.key !== "ArrowDown") return;
      e.preventDefault();
      const cur = panel.getBoundingClientRect().height || Math.round(window.innerHeight * 0.4);
      const delta = e.key === "ArrowUp" ? 32 : -32;
      const h = Math.min(Math.round(window.innerHeight * 0.82), Math.max(180, cur + delta));
      state.customHeight = h;
      state.maximized = false;
      panel.classList.remove("df-maximized");
      panel.style.height = h + "px";
    });
  }

  // Keyboard shortcuts
  document.addEventListener("keydown", function(e) {
    const tag = (document.activeElement && document.activeElement.tagName) || "";
    const inField = tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
    if (e.shiftKey && (e.key === "G" || e.key === "g") && !inField) {
      e.preventDefault();
      setOpen(!state.open);
      return;
    }
    if (e.key === "Escape" && state.open) {
      if (refPickerEl && !refPickerEl.classList.contains("hidden")) {
        closeRefPicker();
      } else if (state.pinnedNodeId) {
        state.pinnedNodeId = "";
        applyPinVisuals();
      } else if (state.focusNodeId) {
        state.focusNodeId = "";
        renderGraph(true);
      } else if (panel.contains(document.activeElement)) {
        setOpen(false);
      }
    }
  });

  document.addEventListener("click", function(e) {
    if (refPickerEl && !refPickerEl.classList.contains("hidden") && !refPickerEl.contains(e.target)) {
      closeRefPicker();
    }
  });

  // Sync with host navigation & diff-mode toggles once host script initializes window.__ellNav.
  function bindHostBridge() {
    const nav = window.__ellNav;
    if (!nav) return;
    if (typeof nav.onDiffModeChange === "function" && graphData.mode === "diff") {
      nav.onDiffModeChange(function(mode) {
        setScope(mode === "changes" ? "paths" : "all");
      });
    }
    if (typeof nav.onNavigate === "function") {
      nav.onNavigate(function(anchorId) {
        const ids = state.anchorToIds[anchorId];
        if (!ids || ids.length === 0) return;
        state.selectedId = ids[0];
        if (state.open) updateSelectionClasses();
      });
    }
  }
  if (window.__ellNav) {
    bindHostBridge();
  } else {
    window.addEventListener("ell:nav-ready", bindHostBridge, { once: true });
  }
})();
