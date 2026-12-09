(function() {
  const code = document.getElementById("ell-code");
  let protoDocsData = { messages: {}, enums: {}, language: {} };
  const protoDocsEl = document.getElementById("ell-protodocs");
  if (protoDocsEl) {
    try { protoDocsData = JSON.parse(protoDocsEl.textContent || "{}"); } catch (_) {}
  }
  if (!protoDocsData.messages) protoDocsData.messages = {};
  if (!protoDocsData.enums) protoDocsData.enums = {};
  if (!protoDocsData.language) protoDocsData.language = {};

  const docDrawer = document.getElementById("doc-drawer");
  const docDrawerTitle = document.getElementById("doc-drawer-title");
  const docDrawerBody = document.getElementById("doc-drawer-body");
  const btnDocBack = document.getElementById("btn-doc-back");
  const btnDocIndex = document.getElementById("btn-doc-index");
  const btnDocClose = document.getElementById("btn-doc-close");
  const btnProtoDocs = document.getElementById("btn-proto-docs");
  const scopeNoun = (docDrawer && docDrawer.getAttribute("data-doc-scope")) || "file";

  const docHistory = [];
  let currentDocState = null;
  let activeDocEl = null;
  let onlyPresentFields = false;
  let fileUsedFieldsCache = null;

  function getFileUsedFields(typeName) {
    if (!fileUsedFieldsCache) {
      fileUsedFieldsCache = {};
      if (code) {
        code.querySelectorAll(".has-doc[data-doc-type]").forEach(function(el) {
          const dt = el.getAttribute("data-doc-type");
          const df = el.getAttribute("data-doc-field");
          const dp = el.getAttribute("data-doc-present");
          if (dt && df) {
            if (!fileUsedFieldsCache[dt]) fileUsedFieldsCache[dt] = {};
            fileUsedFieldsCache[dt][df] = true;
          }
          if (dt && !df && dp) {
            if (!fileUsedFieldsCache[dt]) fileUsedFieldsCache[dt] = {};
            dp.split(",").forEach(function(fn) {
              if (fn) fileUsedFieldsCache[dt][fn] = true;
            });
          }
        });
      }
    }
    const map = fileUsedFieldsCache[typeName];
    return map ? Object.keys(map).sort() : [];
  }

  function updateDocBackBtn() {
    if (btnDocBack) btnDocBack.disabled = docHistory.length === 0;
  }

  function clearActiveDocToken() {
    if (activeDocEl) {
      activeDocEl.classList.remove("doc-active");
      activeDocEl = null;
    }
  }

  function closeDocDrawer() {
    if (docDrawer) docDrawer.classList.add("hidden");
    clearActiveDocToken();
  }

  function shortProtoName(fqn) {
    if (!fqn) return "";
    const idx = fqn.lastIndexOf(".");
    return idx >= 0 ? fqn.slice(idx + 1) : fqn;
  }

  function envoyDocsURLForFile(filePath) {
    if (!filePath) return "";
    if (filePath.indexOf("envoy/") === 0 || filePath.indexOf("xds/") === 0 || filePath.indexOf("udpa/") === 0) {
      return "https://www.envoyproxy.io/docs/envoy/latest/api-v3/" + filePath.replace(/\.proto$/, ".proto.html");
    }
    return "";
  }

  function appendInlineMarkdown(parent, text) {
    const tokenRe = /\[([^\]]+)\]\(([^)]+)\)|`([^`]+)`|\*\*([^*]+)\*\*/g;
    let last = 0;
    let m;
    while ((m = tokenRe.exec(text)) !== null) {
      if (m.index > last) {
        parent.appendChild(document.createTextNode(text.slice(last, m.index)));
      }
      if (m[1] !== undefined && m[2] !== undefined) {
        const label = m[1];
        const target = m[2];
        if (target.indexOf("lang:") === 0) {
          const langKey = target.slice(5);
          if (protoDocsData.language[langKey]) {
            const a = document.createElement("a");
            a.className = "doc-link";
            a.textContent = label;
            a.title = "ELL " + langKey;
            a.addEventListener("click", function(ev) {
              ev.preventDefault();
              openDocView({ kind: "lang", lang: langKey }, true);
            });
            parent.appendChild(a);
          } else {
            const c = document.createElement("code");
            c.textContent = label;
            parent.appendChild(c);
          }
        } else if (target.indexOf("proto:") === 0) {
          const rest = target.slice(6);
          const hash = rest.indexOf("#");
          const typeName = hash >= 0 ? rest.slice(0, hash) : rest;
          const member = hash >= 0 ? rest.slice(hash + 1) : "";
          const hasMsg = !!protoDocsData.messages[typeName];
          const hasEnum = !!protoDocsData.enums[typeName];
          if (hasMsg || hasEnum) {
            const a = document.createElement("a");
            a.className = "doc-link";
            a.textContent = label;
            a.title = rest;
            a.addEventListener("click", function(ev) {
              ev.preventDefault();
              if (hasEnum) {
                openDocView({ kind: "enum", type: typeName, enumVal: member }, true);
              } else {
                openDocView({ kind: member ? "field" : "message", type: typeName, field: member }, true);
              }
            });
            parent.appendChild(a);
          } else {
            const c = document.createElement("code");
            c.textContent = label;
            c.title = rest;
            parent.appendChild(c);
          }
        } else if (target.indexOf("https://") === 0 || target.indexOf("http://") === 0) {
          const a = document.createElement("a");
          a.className = "doc-link";
          a.href = target;
          a.target = "_blank";
          a.rel = "noopener noreferrer";
          a.textContent = label;
          parent.appendChild(a);
        } else {
          const c = document.createElement("code");
          c.textContent = label;
          parent.appendChild(c);
        }
      } else if (m[3] !== undefined) {
        const c = document.createElement("code");
        c.textContent = m[3];
        parent.appendChild(c);
      } else if (m[4] !== undefined) {
        const strong = document.createElement("strong");
        strong.textContent = m[4];
        parent.appendChild(strong);
      }
      last = tokenRe.lastIndex;
    }
    if (last < text.length) {
      parent.appendChild(document.createTextNode(text.slice(last)));
    }
  }

  function renderDocMarkdown(container, md) {
    if (!md) {
      const empty = document.createElement("div");
      empty.className = "doc-empty";
      empty.textContent = "No docstring available for this symbol.";
      container.appendChild(empty);
      return;
    }
    const wrap = document.createElement("div");
    wrap.className = "doc-prose";
    const lines = md.split("\n");
    let i = 0;
    while (i < lines.length) {
      const line = lines[i];
      if (!line.trim()) { i++; continue; }
      if (line.indexOf("```") === 0) {
        i++;
        const buf = [];
        while (i < lines.length && lines[i].indexOf("```") !== 0) {
          buf.push(lines[i]);
          i++;
        }
        if (i < lines.length) i++;
        const pre = document.createElement("pre");
        pre.textContent = buf.join("\n");
        wrap.appendChild(pre);
        continue;
      }
      if (line.indexOf("> ") === 0 || line === ">") {
        const bq = document.createElement("blockquote");
        const buf = [];
        while (i < lines.length && (lines[i].indexOf("> ") === 0 || lines[i] === ">")) {
          buf.push(lines[i] === ">" ? "" : lines[i].slice(2));
          i++;
        }
        buf.forEach(function(bl) {
          if (!bl.trim()) return;
          const p = document.createElement("p");
          appendInlineMarkdown(p, bl);
          bq.appendChild(p);
        });
        wrap.appendChild(bq);
        continue;
      }
      if (/^\s*([*-]|\d+\.)\s+/.test(line)) {
        const ul = document.createElement("ul");
        while (i < lines.length && /^\s*([*-]|\d+\.)\s+/.test(lines[i])) {
          const li = document.createElement("li");
          appendInlineMarkdown(li, lines[i].replace(/^\s*([*-]|\d+\.)\s+/, ""));
          ul.appendChild(li);
          i++;
        }
        wrap.appendChild(ul);
        continue;
      }
      const p = document.createElement("p");
      appendInlineMarkdown(p, line);
      wrap.appendChild(p);
      i++;
    }
    container.appendChild(wrap);
  }

  function addDocBadge(row, text, extraClass, onClick) {
    const el = document.createElement(onClick ? "button" : "span");
    el.className = "doc-badge" + (extraClass ? " " + extraClass : "");
    if (onClick) {
      el.type = "button";
      el.addEventListener("click", onClick);
    }
    el.textContent = text;
    row.appendChild(el);
  }

  function renderDocTypesIndex() {
    const totalCount = Object.keys(protoDocsData.language).length + Object.keys(protoDocsData.messages).length + Object.keys(protoDocsData.enums).length;
    docDrawerTitle.textContent = "Docs (" + totalCount + ")";
    docDrawerBody.textContent = "";

    const filter = document.createElement("input");
    filter.type = "search";
    filter.className = "doc-filter";
    filter.placeholder = "Filter ELL constructs, proto messages & enums...";
    docDrawerBody.appendChild(filter);

    const list = document.createElement("div");
    list.className = "doc-member-list";
    docDrawerBody.appendChild(list);

    const items = [];
    Object.keys(protoDocsData.language).sort().forEach(function(k) {
      const l = protoDocsData.language[k];
      items.push({ kind: "lang", fqn: k, tag: "ELL " + (l.category || "language"), summary: l.doc || "" });
    });
    Object.keys(protoDocsData.messages).sort().forEach(function(k) {
      const m = protoDocsData.messages[k];
      items.push({ kind: "message", fqn: k, tag: "message", summary: m.title || m.doc || "" });
    });
    Object.keys(protoDocsData.enums).sort().forEach(function(k) {
      const e = protoDocsData.enums[k];
      items.push({ kind: "enum", fqn: k, tag: "enum", summary: e.doc || "" });
    });

    function paint(q) {
      list.textContent = "";
      const needle = (q || "").trim().toLowerCase();
      items.forEach(function(it) {
        if (needle && it.fqn.toLowerCase().indexOf(needle) < 0 && it.summary.toLowerCase().indexOf(needle) < 0 && it.tag.toLowerCase().indexOf(needle) < 0) {
          return;
        }
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "doc-member";
        const top = document.createElement("div");
        top.className = "doc-member-top";
        const name = document.createElement("span");
        name.className = it.kind === "enum" ? "doc-member-enum" : (it.kind === "lang" ? "tok-directive" : "doc-member-name");
        name.textContent = it.kind === "lang" ? it.fqn : shortProtoName(it.fqn);
        const kindTag = document.createElement("span");
        kindTag.className = "doc-member-type";
        kindTag.textContent = it.tag;
        top.appendChild(name);
        top.appendChild(kindTag);
        btn.appendChild(top);
        if (it.kind !== "lang") {
          const fqnEl = document.createElement("div");
          fqnEl.className = "doc-member-type";
          fqnEl.textContent = it.fqn;
          btn.appendChild(fqnEl);
        }
        if (it.summary) {
          const sum = document.createElement("div");
          sum.className = "doc-member-summary";
          sum.textContent = it.summary;
          btn.appendChild(sum);
        }
        btn.addEventListener("click", function() {
          if (it.kind === "lang") {
            openDocView({ kind: "lang", lang: it.fqn }, true);
          } else {
            openDocView({ kind: it.kind, type: it.fqn }, true);
          }
        });
        list.appendChild(btn);
      });
    }
    filter.addEventListener("input", function() { paint(filter.value); });
    paint("");
  }

  function renderLangDocView(langKey) {
    const ld = protoDocsData.language[langKey];
    if (!ld) { renderDocTypesIndex(); return; }

    docDrawerTitle.textContent = ld.name || langKey;
    docDrawerBody.textContent = "";

    const fqn = document.createElement("div");
    fqn.className = "doc-fqn";
    fqn.textContent = "ELL language construct";
    docDrawerBody.appendChild(fqn);

    const h = document.createElement("h3");
    h.className = "doc-heading";
    h.textContent = ld.name || langKey;
    docDrawerBody.appendChild(h);

    const badges = document.createElement("div");
    badges.className = "doc-badges";
    addDocBadge(badges, "ELL " + (ld.category || "language"));
    docDrawerBody.appendChild(badges);

    if (ld.syntax) {
      const sec = document.createElement("div");
      sec.className = "doc-section-title";
      sec.textContent = "Syntax";
      docDrawerBody.appendChild(sec);
      const wrap = document.createElement("div");
      wrap.className = "doc-prose";
      const pre = document.createElement("pre");
      pre.textContent = ld.syntax;
      wrap.appendChild(pre);
      docDrawerBody.appendChild(wrap);
    }

    renderDocMarkdown(docDrawerBody, ld.doc);
  }

  function renderFieldsSection(container, msgType, highlightField, presentList, isInstanceScope, sectionLabel) {
    const md = protoDocsData.messages[msgType];
    const fields = (md && md.fields) ? md.fields : {};
    const allNames = Object.keys(fields).sort();
    if (allNames.length === 0) return;

    const effectivePresent = Array.isArray(presentList) ? presentList : getFileUsedFields(msgType);
    const presentSet = {};
    effectivePresent.forEach(function(fn) {
      if (fields[fn]) presentSet[fn] = true;
    });
    const setCount = Object.keys(presentSet).length;
    const shownNames = onlyPresentFields
      ? allNames.filter(function(fn) { return !!presentSet[fn]; })
      : allNames;

    const head = document.createElement("div");
    head.className = "doc-section-head";
    const sec = document.createElement("div");
    sec.className = "doc-section-title";
    const baseTitle = sectionLabel || "Fields";
    sec.textContent = onlyPresentFields
      ? baseTitle + " (" + shownNames.length + " / " + allNames.length + ")"
      : baseTitle + " (" + allNames.length + ")";
    head.appendChild(sec);

    const toggle = document.createElement("button");
    toggle.type = "button";
    toggle.className = "doc-toggle";
    toggle.setAttribute("aria-pressed", String(onlyPresentFields));
    toggle.setAttribute("data-doc-fields-toggle", "true");
    toggle.title = isInstanceScope
      ? "Show only fields present in this struct/field"
      : "Show only fields used in this " + scopeNoun;
    toggle.textContent = (isInstanceScope ? "Only set" : "Used in " + scopeNoun) + " (" + setCount + "/" + allNames.length + ")";
    toggle.addEventListener("click", function() {
      onlyPresentFields = !onlyPresentFields;
      if (currentDocState) openDocView(currentDocState, false);
    });
    head.appendChild(toggle);
    container.appendChild(head);

    if (shownNames.length === 0) {
      const empty = document.createElement("div");
      empty.className = "doc-empty";
      empty.textContent = isInstanceScope
        ? "No fields are set in this block. "
        : "No fields of this type are used in this " + scopeNoun + ". ";
      const showAll = document.createElement("a");
      showAll.className = "doc-link";
      showAll.textContent = "Show all " + allNames.length;
      showAll.addEventListener("click", function(ev) {
        ev.preventDefault();
        onlyPresentFields = false;
        if (currentDocState) openDocView(currentDocState, false);
      });
      empty.appendChild(showAll);
      container.appendChild(empty);
      return;
    }

    const list = document.createElement("div");
    list.className = "doc-member-list";
    shownNames.forEach(function(fn) {
      const fd = fields[fn];
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "doc-member" + (fn === highlightField ? " active" : "");
      const top = document.createElement("div");
      top.className = "doc-member-top";
      const nm = document.createElement("span");
      nm.className = "doc-member-name";
      nm.textContent = fn + (fd.deprecated ? " (deprecated)" : "");
      if (presentSet[fn] && !onlyPresentFields) {
        const pill = document.createElement("span");
        pill.className = "doc-set-pill";
        pill.textContent = "set";
        nm.appendChild(pill);
      }
      const tp = document.createElement("span");
      tp.className = "doc-member-type";
      tp.textContent = shortProtoName(fd.type || "");
      tp.title = fd.type || "";
      top.appendChild(nm);
      top.appendChild(tp);
      btn.appendChild(top);
      if (fd.doc) {
        const sum = document.createElement("div");
        sum.className = "doc-member-summary";
        sum.textContent = fd.doc;
        btn.appendChild(sum);
      }
      btn.addEventListener("click", function() {
        openDocView({ kind: "field", type: msgType, field: fn }, true);
      });
      list.appendChild(btn);
    });
    container.appendChild(list);
  }

  function renderMessageDocView(typeName, highlightField, presentFields) {
    const md = protoDocsData.messages[typeName];
    if (!md) { renderDocTypesIndex(); return; }

    docDrawerTitle.textContent = shortProtoName(typeName);
    docDrawerBody.textContent = "";

    const fqn = document.createElement("div");
    fqn.className = "doc-fqn";
    fqn.textContent = typeName;
    docDrawerBody.appendChild(fqn);

    const h = document.createElement("h3");
    h.className = "doc-heading";
    h.textContent = md.title || shortProtoName(typeName);
    docDrawerBody.appendChild(h);

    const badges = document.createElement("div");
    badges.className = "doc-badges";
    addDocBadge(badges, "message");
    if (md.extension) addDocBadge(badges, "ext: " + md.extension);
    if (md.extension_category) addDocBadge(badges, "category: " + md.extension_category);
    if (md.deprecated) addDocBadge(badges, "deprecated", "doc-badge-warn");
    if (md.not_implemented) addDocBadge(badges, "not implemented", "doc-badge-warn");
    docDrawerBody.appendChild(badges);

    renderDocMarkdown(docDrawerBody, md.doc);
    renderFieldsSection(docDrawerBody, typeName, highlightField, presentFields, Array.isArray(presentFields), "Fields");

    if (md.file) {
      const fm = document.createElement("div");
      fm.className = "doc-file-meta";
      const url = envoyDocsURLForFile(md.file);
      if (url) {
        const a = document.createElement("a");
        a.className = "doc-link";
        a.href = url;
        a.target = "_blank";
        a.rel = "noopener noreferrer";
        a.textContent = md.file;
        fm.appendChild(a);
      } else {
        fm.textContent = md.file;
      }
      docDrawerBody.appendChild(fm);
    }
  }

  function renderFieldDocView(typeName, fieldName, presentFields) {
    const md = protoDocsData.messages[typeName];
    const fd = md && md.fields ? md.fields[fieldName] : null;
    if (!fd) { renderMessageDocView(typeName, "", presentFields); return; }

    docDrawerTitle.textContent = shortProtoName(typeName) + "." + fieldName;
    docDrawerBody.textContent = "";

    const fqn = document.createElement("div");
    fqn.className = "doc-fqn";
    fqn.textContent = typeName + "." + fieldName;
    docDrawerBody.appendChild(fqn);

    const h = document.createElement("h3");
    h.className = "doc-heading";
    h.textContent = fieldName;
    docDrawerBody.appendChild(h);

    const badges = document.createElement("div");
    badges.className = "doc-badges";
    addDocBadge(badges, "parent: " + shortProtoName(typeName), "doc-badge-type", function() {
      openDocView({ kind: "message", type: typeName, field: fieldName }, true);
    });
    if (fd.type) {
      const targetMsg = fd.type_ref && protoDocsData.messages[fd.type_ref];
      const targetEnum = fd.type_ref && protoDocsData.enums[fd.type_ref];
      if (targetMsg || targetEnum) {
        addDocBadge(badges, fd.type, "doc-badge-type", function() {
          openDocView({
            kind: targetEnum ? "enum" : "message",
            type: fd.type_ref,
            present: targetMsg ? presentFields : undefined,
          }, true);
        });
      } else {
        addDocBadge(badges, fd.type);
      }
    }
    if (fd.oneof) addDocBadge(badges, "oneof " + fd.oneof);
    if (fd.ext_category) addDocBadge(badges, "category: " + fd.ext_category);
    if (fd.deprecated) addDocBadge(badges, "deprecated", "doc-badge-warn");
    if (fd.not_implemented) addDocBadge(badges, "not implemented", "doc-badge-warn");
    docDrawerBody.appendChild(badges);

    renderDocMarkdown(docDrawerBody, fd.doc);

    // If this field's type is a message in the pruned bundle, show its fields
    // inline with the same Only-set toggle.
    if (fd.type_ref && protoDocsData.messages[fd.type_ref]) {
      renderFieldsSection(
        docDrawerBody,
        fd.type_ref,
        "",
        presentFields,
        Array.isArray(presentFields),
        shortProtoName(fd.type_ref) + " fields"
      );
    }

    // If this field belongs to a oneof, show sibling options.
    if (fd.oneof && md.oneofs && md.oneofs[fd.oneof]) {
      const oo = md.oneofs[fd.oneof];
      const sec = document.createElement("div");
      sec.className = "doc-section-title";
      sec.textContent = "Oneof: " + fd.oneof;
      docDrawerBody.appendChild(sec);
      if (oo.doc) renderDocMarkdown(docDrawerBody, oo.doc);
      if (oo.fields && oo.fields.length > 0) {
        const list = document.createElement("div");
        list.className = "doc-member-list";
        oo.fields.forEach(function(sib) {
          const btn = document.createElement("button");
          btn.type = "button";
          btn.className = "doc-member" + (sib === fieldName ? " active" : "");
          const nm = document.createElement("span");
          nm.className = "doc-member-name";
          nm.textContent = sib;
          btn.appendChild(nm);
          btn.addEventListener("click", function() {
            openDocView({ kind: "field", type: typeName, field: sib }, true);
          });
          list.appendChild(btn);
        });
        docDrawerBody.appendChild(list);
      }
    }

    // If this field's type is an enum in the pruned bundle, display its values inline.
    if (fd.type_ref && protoDocsData.enums[fd.type_ref]) {
      renderEnumValuesSection(docDrawerBody, fd.type_ref, "");
    }

    if (md.file) {
      const fm = document.createElement("div");
      fm.className = "doc-file-meta";
      fm.textContent = md.file;
      docDrawerBody.appendChild(fm);
    }
  }

  function renderEnumValuesSection(container, enumName, highlightVal) {
    const ed = protoDocsData.enums[enumName];
    if (!ed || !ed.values) return;
    const vals = Object.keys(ed.values).sort(function(a, b) {
      return (ed.values[a].num || 0) - (ed.values[b].num || 0);
    });
    const sec = document.createElement("div");
    sec.className = "doc-section-title";
    sec.textContent = "Enum Values (" + vals.length + ")";
    container.appendChild(sec);

    const list = document.createElement("div");
    list.className = "doc-member-list";
    vals.forEach(function(vn) {
      const vd = ed.values[vn];
      const box = document.createElement("div");
      box.className = "doc-member" + (vn === highlightVal ? " active" : "");
      box.style.cursor = "default";
      const top = document.createElement("div");
      top.className = "doc-member-top";
      const nm = document.createElement("span");
      nm.className = "doc-member-enum";
      nm.textContent = vn + (vd.deprecated ? " (deprecated)" : "");
      const num = document.createElement("span");
      num.className = "doc-member-type";
      num.textContent = "= " + vd.num;
      top.appendChild(nm);
      top.appendChild(num);
      box.appendChild(top);
      if (vd.doc) {
        renderDocMarkdown(box, vd.doc);
      }
      list.appendChild(box);
    });
    container.appendChild(list);
  }

  function renderEnumDocView(enumName, highlightVal) {
    const ed = protoDocsData.enums[enumName];
    if (!ed) { renderDocTypesIndex(); return; }

    docDrawerTitle.textContent = highlightVal ? shortProtoName(enumName) + "." + highlightVal : shortProtoName(enumName);
    docDrawerBody.textContent = "";

    const fqn = document.createElement("div");
    fqn.className = "doc-fqn";
    fqn.textContent = highlightVal ? enumName + "." + highlightVal : enumName;
    docDrawerBody.appendChild(fqn);

    const h = document.createElement("h3");
    h.className = "doc-heading";
    h.textContent = highlightVal || shortProtoName(enumName);
    docDrawerBody.appendChild(h);

    const badges = document.createElement("div");
    badges.className = "doc-badges";
    addDocBadge(badges, "enum");
    if (ed.deprecated) addDocBadge(badges, "deprecated", "doc-badge-warn");
    docDrawerBody.appendChild(badges);

    if (highlightVal && ed.values && ed.values[highlightVal] && ed.values[highlightVal].doc) {
      renderDocMarkdown(docDrawerBody, ed.values[highlightVal].doc);
    } else {
      renderDocMarkdown(docDrawerBody, ed.doc);
    }
    renderEnumValuesSection(docDrawerBody, enumName, highlightVal);

    if (ed.file) {
      const fm = document.createElement("div");
      fm.className = "doc-file-meta";
      fm.textContent = ed.file;
      docDrawerBody.appendChild(fm);
    }
  }

  function openDocView(state, pushHistory) {
    if (!docDrawer || !docDrawerBody) return;
    if (pushHistory && currentDocState) {
      docHistory.push(currentDocState);
    }
    currentDocState = state;
    updateDocBackBtn();
    docDrawer.classList.remove("hidden");
    docDrawerBody.scrollTop = 0;

    if (!state || state.kind === "index") {
      renderDocTypesIndex();
    } else if (state.kind === "lang") {
      renderLangDocView(state.lang);
    } else if (state.kind === "field") {
      renderFieldDocView(state.type, state.field, state.present);
    } else if (state.kind === "enum") {
      renderEnumDocView(state.type, state.enumVal || "");
    } else {
      renderMessageDocView(state.type, state.field || "", state.present);
    }
  }

  if (code) {
    code.addEventListener("click", function(e) {
      if (
        e.target.closest(".fold-btn") ||
        e.target.closest(".fold-pill") ||
        e.target.closest("button.backref-badge[data-backrefs-for]") ||
        e.target.closest("a.sym-ref")
      ) {
        return;
      }
      const docEl = e.target.closest(".has-doc");
      if (!docEl) return;
      const dlang = docEl.getAttribute("data-doc-lang");
      const dtype = docEl.getAttribute("data-doc-type");
      if (!dlang && !dtype) return;

      clearActiveDocToken();
      activeDocEl = docEl;
      docEl.classList.add("doc-active");
      if (dlang) {
        openDocView({ kind: "lang", lang: dlang }, true);
        return;
      }
      const dfield = docEl.getAttribute("data-doc-field");
      const denumVal = docEl.getAttribute("data-doc-enum-val");
      const dpresentRaw = docEl.getAttribute("data-doc-present");
      const dpresent = dpresentRaw !== null ? dpresentRaw.split(",").filter(Boolean) : undefined;
      if (denumVal) {
        openDocView({ kind: "enum", type: dtype, enumVal: denumVal }, true);
      } else if (dfield) {
        openDocView({ kind: "field", type: dtype, field: dfield, present: dpresent }, true);
      } else if (protoDocsData.enums[dtype]) {
        openDocView({ kind: "enum", type: dtype }, true);
      } else {
        openDocView({ kind: "message", type: dtype, present: dpresent || [] }, true);
      }
    });
  }

  if (btnDocClose) btnDocClose.addEventListener("click", closeDocDrawer);
  if (btnDocIndex) btnDocIndex.addEventListener("click", function() { openDocView({ kind: "index" }, true); });
  if (btnDocBack) btnDocBack.addEventListener("click", function() {
    if (docHistory.length === 0) return;
    const prev = docHistory.pop();
    openDocView(prev, false);
  });
  if (btnProtoDocs) btnProtoDocs.addEventListener("click", function() {
    if (docDrawer && !docDrawer.classList.contains("hidden")) {
      closeDocDrawer();
    } else {
      openDocView(currentDocState || { kind: "index" }, false);
    }
  });
  document.addEventListener("keydown", function(e) {
    if (e.key === "Escape") {
      closeDocDrawer();
    }
  });

  if (typeof window !== "undefined") {
    window.__ellOpenProtoDoc = function(typeName) {
      if (!typeName) return;
      if (protoDocsData.enums[typeName]) {
        openDocView({ kind: "enum", type: typeName }, true);
      } else if (protoDocsData.messages[typeName]) {
        openDocView({ kind: "message", type: typeName }, true);
      } else {
        openDocView({ kind: "index" }, true);
      }
    };
  }
})();
