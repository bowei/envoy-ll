(function() {
  const code = document.getElementById("ell-code");
  const sidebar = document.getElementById("sidebar");
  const selTheme = document.getElementById("sel-theme");
  const btnModeFull = document.getElementById("btn-mode-full");
  const btnModeChanges = document.getElementById("btn-mode-changes");
  const btnPrevChange = document.getElementById("btn-prev-change");
  const btnNextChange = document.getElementById("btn-next-change");
  const btnBack = document.getElementById("btn-nav-back");
  const btnFwd = document.getElementById("btn-nav-fwd");
  const emptyBanner = document.getElementById("empty-changes-banner");
  const popover = document.getElementById("backref-popover");
  const popoverTitle = document.getElementById("backref-popover-title");
  const popoverBody = document.getElementById("backref-popover-body");
  const popoverClose = document.getElementById("backref-popover-close");
  const filterInput = document.getElementById("outline-filter");

  const isDiffMode = !!(code && code.getAttribute("data-mode") !== null);
  const hasChanges = !!(code && code.getAttribute("data-has-changes") === "true");

  let backrefsData = {};
  const backrefsEl = document.getElementById("ell-backrefs");
  if (backrefsEl) {
    try { backrefsData = JSON.parse(backrefsEl.textContent || "{}"); } catch (_) {}
  }

  let activePopoverBtn = null;
  const backStack = [];
  const fwdStack = [];
  const navListeners = [];
  const modeListeners = [];
  let currentAnchor = (typeof location !== "undefined" && location.hash && location.hash.length > 1) ? location.hash.slice(1) : "";
  let currentChangeIdx = -1;

  function clampBox(x, y, boxW, boxH, maxW, maxH, pad, fallbackY) {
    let left = x;
    let top = y;
    if (left + boxW > maxW - pad) left = Math.max(pad, maxW - boxW - pad);
    if (top + boxH > maxH - pad) {
      top = Math.max(pad, typeof fallbackY === "number" ? fallbackY : (maxH - boxH - pad));
    }
    return { left: Math.max(pad, left), top: Math.max(pad, top) };
  }

  function updateNavButtons() {
    if (btnBack) btnBack.disabled = backStack.length === 0;
    if (btnFwd) btnFwd.disabled = fwdStack.length === 0;
  }

  function formatRefLine(ref) {
    if (ref.diff === "removed") return ref.lineA ? ("A:L" + ref.lineA) : "A";
    if (ref.diff === "added") return ref.lineB ? ("B:L" + ref.lineB) : "B";
    if (ref.line) return "L" + ref.line;
    if (ref.lineB) return "L" + ref.lineB;
    if (ref.lineA) return "L" + ref.lineA;
    return "ref";
  }

  function setCollapsed(wrap, collapsed) {
    wrap.classList.toggle("collapsed", collapsed);
    let head = null;
    const children = wrap.children || [];
    for (let i = 0; i < children.length; i++) {
      if (children[i].classList && children[i].classList.contains("fold-head")) {
        head = children[i];
        break;
      }
    }
    if (!head) {
      const btn = wrap.querySelector(":scope > .fold-btn");
      if (btn) btn.setAttribute("aria-expanded", String(!collapsed));
      return;
    }
    const btn = head.querySelector(".fold-btn");
    if (btn) btn.setAttribute("aria-expanded", String(!collapsed));
    const foldDiff = wrap.getAttribute("data-fold-diff");
    if (foldDiff) {
      let sign = null;
      const hch = head.children || [];
      for (let i = 0; i < hch.length; i++) {
        if (hch[i].classList && hch[i].classList.contains("diff-sign")) {
          sign = hch[i];
          break;
        }
      }
      if (sign) {
        if (sign.getAttribute("data-orig-sign") === null) {
          sign.setAttribute("data-orig-sign", sign.textContent);
        }
        if (collapsed) {
          if (foldDiff === "mixed") sign.textContent = "\u00b1";
          else if (foldDiff === "added") sign.textContent = "+";
          else if (foldDiff === "removed") sign.textContent = "-";
        } else {
          const orig = sign.getAttribute("data-orig-sign");
          if (orig !== null) sign.textContent = orig;
        }
      }
    }
  }

  function expandAncestors(el) {
    let cur = el ? el.parentElement : null;
    while (cur) {
      if (cur.classList && cur.classList.contains("fold-wrap") && cur.classList.contains("collapsed")) {
        setCollapsed(cur, false);
      }
      cur = cur.parentElement;
    }
  }

  function clearForceVisible() {
    if (!code) return;
    code.querySelectorAll(".diff-node.diff-unchanged.force-visible").forEach(function(n) {
      n.classList.remove("force-visible");
    });
  }

  function revealIfHidden(el) {
    if (!isDiffMode || !el || !code || !code.classList.contains("changes-only")) return;
    let cur = el;
    while (cur && cur !== code) {
      if (cur.classList && cur.classList.contains("diff-node") && cur.classList.contains("diff-unchanged")) {
        cur.classList.add("force-visible");
      }
      cur = cur.parentElement;
    }
  }

  function applyOutlineFilters() {
    const q = filterInput ? filterInput.value.trim().toLowerCase() : "";
    const changesOnly = !!(isDiffMode && code && code.classList.contains("changes-only"));
    document.querySelectorAll("#outline-list .outline-group").forEach(function(grp) {
      const entries = grp.querySelectorAll(".outline-entry");
      let total = entries.length;
      let visible = 0;
      entries.forEach(function(entry) {
        const lbl = entry.getAttribute("data-label") || "";
        const matchSearch = !q || lbl.indexOf(q) >= 0;
        const matchMode = !changesOnly || entry.getAttribute("data-diff") !== "unchanged";
        const show = matchSearch && matchMode;
        entry.style.display = show ? "" : "none";
        if (show) visible++;
      });
      grp.style.display = visible > 0 ? "" : "none";
      if (isDiffMode) {
        const cnt = grp.querySelector(".outline-count");
        if (cnt) {
          cnt.textContent = (visible === total) ? String(total) : (visible + "/" + total);
        }
      }
    });
  }

  function setDiffMode(mode) {
    if (!isDiffMode) return;
    const changesOnly = mode === "changes";
    clearForceVisible();
    if (code) {
      code.classList.toggle("changes-only", changesOnly);
      code.setAttribute("data-mode", changesOnly ? "changes" : "full");
    }
    if (btnModeFull) btnModeFull.setAttribute("aria-pressed", String(!changesOnly));
    if (btnModeChanges) btnModeChanges.setAttribute("aria-pressed", String(changesOnly));
    if (changesOnly && code) {
      code.querySelectorAll('[data-change-hunk="true"]').forEach(function(h) {
        expandAncestors(h);
      });
    }
    if (emptyBanner) {
      emptyBanner.classList.toggle("hidden", !(changesOnly && !hasChanges));
    }
    applyOutlineFilters();
    modeListeners.forEach(function(fn) { try { fn(changesOnly ? "changes" : "full"); } catch (_) {} });
  }

  function closePopover() {
    if (!popover) return;
    popover.classList.add("hidden");
    if (activePopoverBtn) {
      activePopoverBtn.setAttribute("aria-expanded", "false");
      activePopoverBtn = null;
    }
  }

  function openPopover(defId, anchorEl) {
    if (!popover || !popoverBody || !popoverTitle) return;
    const grp = backrefsData[defId];
    if (!grp || !grp.refs || grp.refs.length === 0) return;

    if (activePopoverBtn === anchorEl && !popover.classList.contains("hidden")) {
      closePopover();
      return;
    }
    closePopover();

    activePopoverBtn = anchorEl;
    anchorEl.setAttribute("aria-expanded", "true");
    popoverTitle.textContent = grp.label + " \u2014 " + grp.refs.length + (grp.refs.length === 1 ? " reference" : " references");
    popoverBody.textContent = "";

    grp.refs.forEach(function(ref) {
      const a = document.createElement("a");
      a.className = "popover-ref";
      a.href = "#" + ref.refId;
      a.setAttribute("data-target", ref.refId);
      a.setAttribute("data-from", defId);

      if (ref.diff === "removed" || ref.diff === "added") {
        const pill = document.createElement("span");
        pill.className = "br-diff " + (ref.diff === "removed" ? "br-diff-del" : "br-diff-add");
        pill.textContent = ref.diff === "removed" ? "-" : "+";
        a.appendChild(pill);
      }

      const ln = document.createElement("span");
      ln.className = "backref-line";
      ln.textContent = formatRefLine(ref);
      a.appendChild(ln);

      const meta = document.createElement("span");
      meta.className = "backref-meta";
      if (ref.context) {
        const ctx = document.createElement("span");
        ctx.className = "backref-ctx";
        ctx.textContent = ref.context;
        meta.appendChild(ctx);
      }
      if (ref.snippet) {
        const snip = document.createElement("span");
        snip.className = "backref-snip";
        snip.textContent = ref.snippet;
        meta.appendChild(snip);
      }
      a.appendChild(meta);
      popoverBody.appendChild(a);
    });

    popover.classList.remove("hidden");
    if (anchorEl.getBoundingClientRect) {
      const rect = anchorEl.getBoundingClientRect();
      const pw = popover.offsetWidth || 340;
      const ph = popover.offsetHeight || 200;
      const vw = (typeof window !== "undefined" && window.innerWidth) ? window.innerWidth : 1280;
      const vh = (typeof window !== "undefined" && window.innerHeight) ? window.innerHeight : 800;
      const pos = clampBox(rect.left || 0, (rect.bottom || 0) + 6, pw, ph, vw, vh, 12, (rect.top || 0) - ph - 6);
      popover.style.left = pos.left + "px";
      popover.style.top = pos.top + "px";
    }
  }

  function flashElement(el) {
    if (!el) return;
    if (el.scrollIntoView) el.scrollIntoView({ behavior: "smooth", block: "center" });
    el.classList.remove("jump-flash");
    void el.offsetWidth;
    el.classList.add("jump-flash");
    if (typeof setTimeout === "function") {
      setTimeout(function() { el.classList.remove("jump-flash"); }, 1400);
    }
  }

  function jumpToTarget(id) {
    if (!id) return;
    const el = document.getElementById(id);
    if (!el) return;
    revealIfHidden(el);
    expandAncestors(el);
    flashElement(el);
    currentAnchor = id;
    navListeners.forEach(function(fn) { try { fn(id); } catch (_) {} });
  }

  function pushHash(targetId) {
    if (typeof history !== "undefined" && history.pushState) {
      history.pushState({ target: targetId }, "", "#" + targetId);
    } else if (typeof location !== "undefined") {
      location.hash = targetId;
    }
  }

  function navigateTo(targetId, originId) {
    if (!targetId) return;
    const prev = originId || currentAnchor;
    if (prev && prev !== targetId) {
      backStack.push(prev);
      fwdStack.length = 0;
      updateNavButtons();
    }
    closePopover();
    pushHash(targetId);
    jumpToTarget(targetId);
  }

  function goBack() {
    if (backStack.length === 0) return;
    const prev = backStack.pop();
    if (currentAnchor) fwdStack.push(currentAnchor);
    updateNavButtons();
    closePopover();
    pushHash(prev);
    jumpToTarget(prev);
  }

  function goForward() {
    if (fwdStack.length === 0) return;
    const next = fwdStack.pop();
    if (currentAnchor) backStack.push(currentAnchor);
    updateNavButtons();
    closePopover();
    pushHash(next);
    jumpToTarget(next);
  }

  function stepChange(delta) {
    if (!code) return;
    const hunks = code.querySelectorAll('[data-change-hunk="true"]');
    if (!hunks || hunks.length === 0) return;
    if (currentChangeIdx < 0) {
      currentChangeIdx = delta > 0 ? 0 : hunks.length - 1;
    } else {
      currentChangeIdx = (currentChangeIdx + delta + hunks.length) % hunks.length;
    }
    const target = hunks[currentChangeIdx];
    revealIfHidden(target);
    expandAncestors(target);
    flashElement(target);
  }

  if (code) {
    code.addEventListener("click", function(e) {
      const foldBtn = e.target.closest(".fold-btn");
      if (foldBtn) {
        const wrap = foldBtn.closest(".fold-wrap");
        if (wrap) setCollapsed(wrap, !wrap.classList.contains("collapsed"));
        return;
      }
      const pill = e.target.closest(".fold-pill");
      if (pill) {
        const wrap = pill.closest(".fold-wrap");
        if (wrap) setCollapsed(wrap, false);
        return;
      }
      const brBtn = e.target.closest("button.backref-badge[data-backrefs-for]");
      if (brBtn) {
        e.stopPropagation();
        openPopover(brBtn.getAttribute("data-backrefs-for"), brBtn);
        return;
      }
    });
  }

  document.addEventListener("click", function(e) {
    const toggleBtn = e.target.closest("button[data-toggle-refs]");
    if (toggleBtn) {
      const defId = toggleBtn.getAttribute("data-toggle-refs");
      const list = document.getElementById("refs-list-" + defId);
      if (list) {
        const open = list.classList.toggle("open");
        toggleBtn.setAttribute("aria-expanded", String(open));
      }
      return;
    }
    const link = e.target.closest("a[data-target]");
    if (link) {
      const id = link.getAttribute("data-target");
      if (!id) return;
      e.preventDefault();
      const origin = link.getAttribute("data-from") || link.id || currentAnchor;
      navigateTo(id, origin);
      return;
    }
    if (popover && !popover.classList.contains("hidden") && !popover.contains(e.target)) {
      closePopover();
    }
  });

  if (popoverClose) popoverClose.addEventListener("click", closePopover);
  if (btnModeFull) btnModeFull.addEventListener("click", function() { setDiffMode("full"); });
  if (btnModeChanges) btnModeChanges.addEventListener("click", function() { setDiffMode("changes"); });
  if (btnPrevChange) btnPrevChange.addEventListener("click", function() { stepChange(-1); });
  if (btnNextChange) btnNextChange.addEventListener("click", function() { stepChange(1); });
  if (btnBack) btnBack.addEventListener("click", goBack);
  if (btnFwd) btnFwd.addEventListener("click", goForward);

  document.addEventListener("keydown", function(e) {
    if (e.key === "Escape") {
      closePopover();
    } else if (e.altKey && e.key === "ArrowLeft") {
      e.preventDefault();
      goBack();
    } else if (e.altKey && e.key === "ArrowRight") {
      e.preventDefault();
      goForward();
    }
  });

  if (typeof window !== "undefined" && window.addEventListener) {
    window.addEventListener("hashchange", function() {
      if (location.hash && location.hash.length > 1) jumpToTarget(location.hash.slice(1));
    });
    window.addEventListener("popstate", function(e) {
      const id = (e.state && e.state.target) || (location.hash && location.hash.length > 1 ? location.hash.slice(1) : "");
      if (id) jumpToTarget(id);
    });
  }

  const btnExpandAll = document.getElementById("btn-expand-all");
  if (btnExpandAll) btnExpandAll.addEventListener("click", function() {
    if (!code) return;
    code.querySelectorAll(".fold-wrap.collapsed").forEach(function(w) { setCollapsed(w, false); });
  });
  const btnCollapseAll = document.getElementById("btn-collapse-all");
  if (btnCollapseAll) btnCollapseAll.addEventListener("click", function() {
    if (!code) return;
    code.querySelectorAll(".fold-wrap").forEach(function(w) { setCollapsed(w, true); });
  });
  const btnCollapseTop = document.getElementById("btn-collapse-top");
  if (btnCollapseTop) btnCollapseTop.addEventListener("click", function() {
    if (!code) return;
    code.querySelectorAll(".fold-wrap").forEach(function(w) {
      setCollapsed(w, w.getAttribute("data-depth") === "0");
    });
  });
  const btnLineNums = document.getElementById("btn-line-nums");
  if (btnLineNums) btnLineNums.addEventListener("click", function() {
    if (code) code.classList.toggle("hide-ln");
  });
  const btnOutline = document.getElementById("btn-outline");
  if (btnOutline) btnOutline.addEventListener("click", function() {
    if (sidebar) sidebar.classList.toggle("hidden");
  });
  if (selTheme) selTheme.addEventListener("change", function() {
    document.documentElement.setAttribute("data-theme", selTheme.value);
  });
  if (filterInput) {
    filterInput.addEventListener("input", applyOutlineFilters);
  }

  if (typeof window !== "undefined") {
    window.__ellNav = {
      navigateTo: navigateTo,
      jumpToTarget: jumpToTarget,
      getCurrentAnchor: function() { return currentAnchor; },
      onNavigate: function(fn) { if (typeof fn === "function") navListeners.push(fn); },
      onDiffModeChange: function(fn) { if (typeof fn === "function") modeListeners.push(fn); },
      clampBox: clampBox,
      openProtoDoc: function(typeName) {
        if (typeof window.__ellOpenProtoDoc === "function") window.__ellOpenProtoDoc(typeName);
      }
    };
    if (typeof window.dispatchEvent === "function" && typeof Event === "function") {
      window.dispatchEvent(new Event("ell:nav-ready"));
    }
  }

  updateNavButtons();
  if (currentAnchor) {
    jumpToTarget(currentAnchor);
  }
})();
