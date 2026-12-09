(function() {
  const code = document.getElementById("ell-code");
  let protoDocsData = { messages: {}, enums: {}, language: {}, sugars: {}, field_hints: {} };
  const protoDocsEl = document.getElementById("ell-protodocs");
  if (protoDocsEl) {
    try { protoDocsData = JSON.parse(protoDocsEl.textContent || "{}"); } catch (_) {}
  }
  if (!protoDocsData.messages) protoDocsData.messages = {};
  if (!protoDocsData.enums) protoDocsData.enums = {};
  if (!protoDocsData.language) protoDocsData.language = {};
  if (!protoDocsData.sugars) protoDocsData.sugars = {};
  if (!protoDocsData.field_hints) protoDocsData.field_hints = {};

  const docDrawer = document.getElementById("doc-drawer");
  const docDrawerTitle = document.getElementById("doc-drawer-title");
  const docDrawerBody = document.getElementById("doc-drawer-body");
  const btnDocBack = document.getElementById("btn-doc-back");
  const btnDocIndex = document.getElementById("btn-doc-index");
  const btnDocClose = document.getElementById("btn-doc-close");
  const btnProtoDocs = document.getElementById("btn-proto-docs");
  const btnSugarHighlight = document.getElementById("btn-sugar-highlight");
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
    if (filePath.indexOf("envoy/") === 0) {
      const ver = protoDocsData.envoy_docs_version || "latest";
      const rel = filePath.slice("envoy/".length).replace(/\.proto$/, ".proto.html");
      return "https://www.envoyproxy.io/docs/envoy/" + ver + "/api-v3/" + rel;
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

  const WKT_VALUE_SUGAR = {
    "google.protobuf.BoolValue": {
      badge: "Unwraps BoolValue",
      text: "Bare `true`/`false` compiles to [google.protobuf.BoolValue](proto:google.protobuf.BoolValue)`{ value: … }`, preserving explicit `false` presence vs unset."
    },
    "google.protobuf.Int32Value": {
      badge: "Unwraps Int32Value",
      text: "Bare integer compiles to [google.protobuf.Int32Value](proto:google.protobuf.Int32Value)`{ value: … }`, preserving explicit `0` presence."
    },
    "google.protobuf.Int64Value": {
      badge: "Unwraps Int64Value",
      text: "Bare integer compiles to [google.protobuf.Int64Value](proto:google.protobuf.Int64Value)`{ value: … }`, preserving explicit `0` presence."
    },
    "google.protobuf.UInt32Value": {
      badge: "Unwraps UInt32Value",
      text: "Bare integer compiles to [google.protobuf.UInt32Value](proto:google.protobuf.UInt32Value)`{ value: … }`, preserving explicit `0` presence."
    },
    "google.protobuf.UInt64Value": {
      badge: "Unwraps UInt64Value",
      text: "Bare integer compiles to [google.protobuf.UInt64Value](proto:google.protobuf.UInt64Value)`{ value: … }`, preserving explicit `0` presence."
    },
    "google.protobuf.FloatValue": {
      badge: "Unwraps FloatValue",
      text: "Bare float compiles to [google.protobuf.FloatValue](proto:google.protobuf.FloatValue)`{ value: … }`, preserving explicit `0.0` presence."
    },
    "google.protobuf.DoubleValue": {
      badge: "Unwraps DoubleValue",
      text: "Bare float compiles to [google.protobuf.DoubleValue](proto:google.protobuf.DoubleValue)`{ value: … }`, preserving explicit `0.0` presence."
    },
    "google.protobuf.StringValue": {
      badge: "Unwraps StringValue",
      text: "Bare string compiles to [google.protobuf.StringValue](proto:google.protobuf.StringValue)`{ value: … }`, preserving explicit empty-string presence."
    },
    "google.protobuf.BytesValue": {
      badge: "Unwraps BytesValue",
      text: "Base64 string compiles to [google.protobuf.BytesValue](proto:google.protobuf.BytesValue)`{ value: … }`."
    },
    "google.protobuf.Duration": {
      badge: "Duration literal",
      text: "Unit literal (e.g. `5s`, `1m30s`, `500ms`) compiles directly to [google.protobuf.Duration](proto:google.protobuf.Duration)`{ seconds, nanos }`."
    },
    "google.protobuf.Timestamp": {
      badge: "RFC 3339 timestamp",
      text: "RFC 3339 UTC string compiles to [google.protobuf.Timestamp](proto:google.protobuf.Timestamp)."
    },
    "google.protobuf.Struct": {
      badge: "Native object literal",
      text: "ELL object `{ k = v }` compiles to [google.protobuf.Struct](proto:google.protobuf.Struct)."
    },
    "google.protobuf.Value": {
      badge: "Native value literal",
      text: "ELL scalar, list, object, or `null` compiles to [google.protobuf.Value](proto:google.protobuf.Value)."
    },
    "google.protobuf.ListValue": {
      badge: "Native list literal",
      text: "ELL list `[ ... ]` compiles to [google.protobuf.ListValue](proto:google.protobuf.ListValue)."
    },
    "google.protobuf.Empty": {
      badge: "Empty message literal",
      text: "Empty object `{}` preserves [google.protobuf.Empty](proto:google.protobuf.Empty) presence."
    }
  };

  const BYTE_SIZE_CURATED = {
    "envoy.config.core.v3.Http2ProtocolOptions.initial_stream_window_size": true,
    "envoy.config.core.v3.Http2ProtocolOptions.initial_connection_window_size": true,
    "envoy.config.core.v3.Http2ProtocolOptions.hpack_table_size": true,
    "envoy.config.core.v3.Http2ProtocolOptions.max_outbound_frame_size": true,
    "envoy.extensions.compression.gzip.compressor.v3.Gzip.chunk_size": true,
    "envoy.extensions.filters.http.compressor.v3.Compressor.CommonDirectionConfig.min_content_length": true,
    "envoy.extensions.filters.http.decompressor.v3.Decompressor.CommonDirectionConfig.min_content_length": true,
    "envoy.extensions.filters.http.compressor.v3.Compressor.content_length": true
  };

  function isByteSizeFieldDoc(msgType, fieldName, fd) {
    if (!fd || !fieldName) return false;
    const t = fd.type || "";
    if (t.indexOf("repeated ") === 0 || t.indexOf("map<") === 0) return false;
    const isIntType = /^(?:u?int(?:32|64)|sint(?:32|64)|s?fixed(?:32|64))$/.test(t) ||
      fd.type_ref === "google.protobuf.UInt32Value" ||
      fd.type_ref === "google.protobuf.UInt64Value" ||
      fd.type_ref === "google.protobuf.Int32Value" ||
      fd.type_ref === "google.protobuf.Int64Value";
    if (!isIntType) return false;
    if (/_(?:kb|mb|gb|kib|mib|gib)$/.test(fieldName)) return false;
    if (/_bytes$/.test(fieldName) || /_byte_size$/.test(fieldName)) return true;
    return !!BYTE_SIZE_CURATED[msgType + "." + fieldName];
  }

  function splitHostPort(raw) {
    if (!raw) return null;
    if (raw.charAt(0) === "[") {
      const end = raw.indexOf("]:");
      if (end > 0) {
        return { host: raw.slice(1, end), port: raw.slice(end + 2) };
      }
      return null;
    }
    const idx = raw.lastIndexOf(":");
    if (idx <= 0 || idx === raw.length - 1) return null;
    return { host: raw.slice(0, idx), port: raw.slice(idx + 1) };
  }

  function buildLiveDottedSugar(dottedParent, clickedEl) {
    const base = protoDocsData.sugars["dotted_key"] || {
      id: "dotted_key",
      kind: "dotted_key",
      tier: "B",
      badge: "Dotted path",
      title: "Dotted-Key Path Folding",
      summary: "Collapses chains of single-field nested protobuf objects into one dotted key (`a.b.c = value`). Sibling dotted keys sharing a prefix merge recursively on compile."
    };
    const fullPath = (dottedParent.textContent || "").trim();
    const parts = fullPath ? fullPath.split(".") : [];
    const segEls = dottedParent.querySelectorAll(".has-doc");
    const steps = [];
    const yamlLines = [];

    // Align segment elements to dotted path parts (some intermediate map-key parts may not be .has-doc).
    let elIdx = 0;
    for (let i = 0; i < parts.length; i++) {
      const segText = parts[i];
      let matchedEl = null;
      if (elIdx < segEls.length && segEls[elIdx].textContent === segText) {
        matchedEl = segEls[elIdx];
        elIdx++;
      }
      const stepType = matchedEl ? (matchedEl.getAttribute("data-doc-type") || "") : "";
      const stepField = matchedEl ? (matchedEl.getAttribute("data-doc-field") || segText) : segText;
      steps.push({
        field: stepField,
        type: stepType,
        note: !stepType ? "map key / untyped" : "",
        target: matchedEl === clickedEl
      });
      const indent = "  ".repeat(i);
      yamlLines.push(i === parts.length - 1 ? indent + segText + ": ..." : indent + segText + ":");
    }

    return {
      id: base.id,
      kind: base.kind,
      tier: "B",
      badge: parts.length > 1 ? ("Dotted path · " + parts.length + " levels") : (base.badge || "Dotted path"),
      title: fullPath || base.title,
      ell_name: fullPath || "",
      summary: parts.length > 1
        ? ("Collapses " + parts.length + " single-field nested protobuf objects into `" + fullPath + "`. Sibling dotted keys sharing a prefix merge recursively on compile.")
        : base.summary,
      path: steps,
      example_yaml: yamlLines.join("\n"),
      fallback: base.fallback || ""
    };
  }

  function resolveLiveSugar(sugarId, sugarVal) {
    if (!sugarId) return null;
    const base = protoDocsData.sugars[sugarId];
    if (!base) return null;
    if (!sugarVal) return base;

    const clone = Object.assign({}, base);
    if (sugarId === "folded_ext") {
      const p = sugarVal.split("|");
      const wrapperKw = p[0] || "filter";
      const wrapperType = p[1] || "";
      const label = p[2] || "";
      const foldedKw = p[3] || "typed";
      const innerType = p[4] || "";
      const isMapBlock = (wrapperKw === "protocol_option" || !wrapperType);
      clone.ell_name = wrapperKw + (label ? ' "' + label + '" ' : " ") + foldedKw + (innerType ? " " + shortProtoName(innerType) : "");
      clone.path = [];
      if (wrapperType) {
        clone.path.push({
          field: wrapperKw,
          type: wrapperType,
          note: label ? ('sets name = "' + label + '"') : ""
        });
      } else if (label) {
        clone.path.push({
          field: label,
          note: "map key"
        });
      }
      clone.path.push({
        field: isMapBlock ? "value" : "typed_config",
        type: innerType,
        note: foldedKw + " (Any wrapper)",
        target: true
      });
      if (isMapBlock && label) {
        clone.example_yaml = label + ":\n  \"@type\": type.googleapis.com/" + (innerType || "...") + "\n  ...";
      } else {
        clone.example_yaml = "name: " + (label || "...") + "\ntyped_config:\n  \"@type\": type.googleapis.com/" + (innerType || "...") + "\n  ...";
      }
      clone.example_ell = "";
      return clone;
    }

    if (sugarId === "addr.tcp_string") {
      const hp = splitHostPort(sugarVal);
      if (hp) {
        clone.example_yaml = "address:\n  socket_address:\n    address: " + JSON.stringify(hp.host) + "\n    port_value: " + hp.port;
      }
      return clone;
    }

    if (sugarId === "addr.unix_string") {
      const path = sugarVal.indexOf("unix://") === 0 ? sugarVal.slice(7) : sugarVal;
      clone.example_yaml = "address:\n  pipe:\n    path: " + JSON.stringify(path);
      return clone;
    }

    if (sugarId === "addr.additional_string") {
      if (sugarVal.indexOf("unix://") === 0) {
        clone.example_yaml = "additional_addresses:\n  - address:\n      pipe:\n        path: " + JSON.stringify(sugarVal.slice(7));
      } else {
        const hp = splitHostPort(sugarVal);
        if (hp) {
          clone.example_yaml = "additional_addresses:\n  - address:\n      socket_address:\n        address: " + JSON.stringify(hp.host) + "\n        port_value: " + hp.port;
        }
      }
      return clone;
    }

    if (sugarId === "endpoints.endpoint") {
      if (sugarVal.indexOf("unix://") === 0) {
        clone.example_yaml = "lb_endpoints:\n  - endpoint:\n      address:\n        pipe:\n          path: " + JSON.stringify(sugarVal.slice(7));
      } else {
        const hp = splitHostPort(sugarVal);
        if (hp) {
          clone.example_yaml = "lb_endpoints:\n  - endpoint:\n      address:\n        socket_address:\n          address: " + JSON.stringify(hp.host) + "\n          port_value: " + hp.port;
        }
      }
      return clone;
    }

    if (sugarId === "watched_directory.string") {
      clone.ell_form = "watched_directory = " + JSON.stringify(sugarVal);
      clone.proto_form = "WatchedDirectory { path: " + JSON.stringify(sugarVal) + " }";
      return clone;
    }

    if (sugarId === "direct_response.body_string") {
      clone.ell_form = "body = " + JSON.stringify(sugarVal);
      clone.proto_form = "DataSource { inline_string: " + JSON.stringify(sugarVal) + " }";
      return clone;
    }

    if (sugarId === "literal.duration") {
      const p = sugarVal.split("|");
      const raw = p[0] || "";
      const sec = p[1] || "0";
      const nanos = p[2] || "0";
      clone.title = raw || base.title;
      clone.ell_form = raw;
      clone.proto_form = nanos !== "0"
        ? ("Duration { seconds: " + sec + ", nanos: " + nanos + " }")
        : ("Duration { seconds: " + sec + " }");
      clone.path = [
        { field: "google.protobuf.Duration", type: "google.protobuf.Duration", note: "exact integer conversion", target: true }
      ];
      clone.example_yaml = nanos !== "0"
        ? ("# google.protobuf.Duration\nseconds: " + sec + "\nnanos: " + nanos)
        : ("# google.protobuf.Duration\nseconds: " + sec);
      return clone;
    }

    if (sugarId === "literal.bytesize") {
      const p = sugarVal.split("|");
      const raw = p[0] || "";
      const bytes = p[1] || "0";
      const wrapperType = p[2] || "";
      clone.title = raw || base.title;
      clone.ell_form = raw;
      clone.proto_form = bytes + " bytes";
      if (wrapperType && wrapperType.indexOf("google.protobuf.") === 0) {
        clone.path = [
          { field: "value", type: wrapperType, note: bytes + " bytes", target: true }
        ];
        clone.example_yaml = "# " + wrapperType + "\nvalue: " + bytes;
      } else {
        clone.example_yaml = bytes + " # exact integer byte count";
      }
      return clone;
    }

    return clone;
  }

  function renderSugarPathLadder(container, steps) {
    if (!steps || steps.length === 0) return;
    const wrap = document.createElement("div");
    wrap.className = "doc-sugar-ladder";
    steps.forEach(function(step, idx) {
      const row = document.createElement("div");
      row.className = "doc-ladder-row";
      row.style.paddingLeft = (idx * 10) + "px";
      if (idx > 0) {
        const conn = document.createElement("span");
        conn.className = "doc-ladder-conn";
        conn.textContent = "└─";
        row.appendChild(conn);
      }
      const hasMsg = step.type && !!protoDocsData.messages[step.type];
      const hasEnum = step.type && !!protoDocsData.enums[step.type];

      if (step.field) {
        const cleanField = step.field.replace(/\[\]$/, "");
        const fieldExists = hasMsg && protoDocsData.messages[step.type].fields && !!protoDocsData.messages[step.type].fields[cleanField];
        if (fieldExists && !step.target) {
          const a = document.createElement("a");
          a.className = "doc-link doc-ladder-field";
          a.textContent = step.field;
          a.title = step.type + "." + cleanField;
          a.addEventListener("click", function(ev) {
            ev.preventDefault();
            openDocView({ kind: "field", type: step.type, field: cleanField }, true);
          });
          row.appendChild(a);
        } else {
          const fs = document.createElement("span");
          fs.className = "doc-ladder-field" + (step.target ? " target" : "");
          fs.textContent = step.field;
          row.appendChild(fs);
        }
      }

      if (step.type && step.type !== step.field) {
        if (step.field) {
          const sep = document.createElement("span");
          sep.className = "doc-ladder-sep";
          sep.textContent = "·";
          row.appendChild(sep);
        }
        if (hasMsg || hasEnum) {
          const a = document.createElement("a");
          a.className = "doc-link doc-ladder-type";
          a.textContent = shortProtoName(step.type);
          a.title = step.type;
          a.addEventListener("click", function(ev) {
            ev.preventDefault();
            openDocView({ kind: hasEnum ? "enum" : "message", type: step.type }, true);
          });
          row.appendChild(a);
        } else {
          const ts = document.createElement("span");
          ts.className = "doc-ladder-type";
          ts.textContent = shortProtoName(step.type);
          ts.title = step.type;
          row.appendChild(ts);
        }
      }

      if (step.note) {
        const note = document.createElement("span");
        note.className = "doc-ladder-note";
        note.textContent = "(" + step.note + ")";
        row.appendChild(note);
      }

      if (step.target) {
        const here = document.createElement("span");
        here.className = "doc-ladder-here";
        here.textContent = "here";
        row.appendChild(here);
      }

      wrap.appendChild(row);
    });
    container.appendChild(wrap);
  }

  function toggleSugarDetails(el) {
    if (!el) return;
    const isOpen = !!el.open;
    el.open = !isOpen;
    if (!isOpen) {
      el.setAttribute("open", "");
    } else if (typeof el.removeAttribute === "function") {
      el.removeAttribute("open");
    }
  }

  function addSugarToggleBadge(badges, getCard) {
    addDocBadge(badges, "ELL sugar", "doc-badge-sugar", function() {
      toggleSugarDetails(getCard());
    });
  }

  function renderSugarCard(container, sugar, defaultOpen) {
    if (!sugar) return null;
    const card = document.createElement("details");
    card.className = "doc-sugar-card" + (sugar.kind === "literal" ? " doc-sugar-value" : "");
    card.setAttribute("data-doc-sugar-card", sugar.id || "sugar");
    if (defaultOpen) {
      card.open = true;
      card.setAttribute("open", "");
    }

    const head = document.createElement("summary");
    head.className = "doc-sugar-head";
    head.title = "Toggle ELL syntactic sugar transformation details";
    const kicker = document.createElement("span");
    kicker.className = "doc-sugar-kicker";
    kicker.textContent = "ELL Sugar · " + (sugar.badge || "Syntactic sugar");
    head.appendChild(kicker);
    card.appendChild(head);

    const cardBody = document.createElement("div");
    cardBody.className = "doc-sugar-body";

    if (sugar.ell_form && sugar.proto_form) {
      const strip = document.createElement("div");
      strip.className = "doc-sugar-strip";
      const left = document.createElement("span");
      left.className = "doc-sugar-ell";
      left.textContent = sugar.ell_form;
      const arr = document.createElement("span");
      arr.className = "doc-sugar-arrow";
      arr.textContent = "→";
      const right = document.createElement("span");
      right.className = "doc-sugar-proto";
      right.textContent = sugar.proto_form;
      strip.appendChild(left);
      strip.appendChild(arr);
      strip.appendChild(right);
      cardBody.appendChild(strip);
    }

    if (sugar.summary) {
      const p = document.createElement("p");
      p.className = "doc-sugar-summary";
      appendInlineMarkdown(p, sugar.summary);
      cardBody.appendChild(p);
    }

    if (sugar.path && sugar.path.length > 0) {
      renderSugarPathLadder(cardBody, sugar.path);
    }

    if (sugar.mappings && sugar.mappings.length > 0) {
      const det = document.createElement("details");
      det.className = "doc-sugar-details";
      const sum = document.createElement("summary");
      sum.textContent = "Flattened members (" + sugar.mappings.length + ")";
      det.appendChild(sum);

      const body = document.createElement("div");
      body.className = "doc-sugar-details-body doc-sugar-map-list";
      sugar.mappings.forEach(function(m) {
        const row = document.createElement("div");
        row.className = "doc-sugar-map-row";
        const ell = document.createElement("span");
        ell.className = "doc-sugar-map-ell";
        ell.textContent = m.ell;
        row.appendChild(ell);

        const proto = document.createElement("span");
        proto.className = "doc-sugar-map-proto";
        proto.appendChild(document.createTextNode("→ "));
        if (m.type && protoDocsData.messages[m.type]) {
          const a = document.createElement("a");
          a.className = "doc-link";
          a.textContent = m.proto_path;
          a.title = m.field ? (m.type + "." + m.field) : m.type;
          a.addEventListener("click", function(ev) {
            ev.preventDefault();
            openDocView(
              m.field ? { kind: "field", type: m.type, field: m.field } : { kind: "message", type: m.type },
              true
            );
          });
          proto.appendChild(a);
        } else {
          proto.appendChild(document.createTextNode(m.proto_path));
        }
        row.appendChild(proto);
        body.appendChild(row);
      });
      det.appendChild(body);
      cardBody.appendChild(det);
    }

    if (sugar.example_yaml) {
      // Auto-compact default: open inline when concise (<= 5 lines & no stacked ELL example),
      // collapse behind disclosure for longer multi-line / container examples.
      const lineCount = sugar.example_yaml.split("\n").length;
      const autoOpen = !sugar.example_ell && lineCount <= 5 && sugar.tier !== "C";
      const det = document.createElement("details");
      det.className = "doc-sugar-details";
      if (autoOpen) {
        det.open = true;
        det.setAttribute("open", "");
      }
      const sum = document.createElement("summary");
      sum.textContent = "Desugared Envoy xDS (YAML)";
      det.appendChild(sum);

      const body = document.createElement("div");
      body.className = "doc-sugar-details-body";
      if (sugar.example_ell) {
        const l1 = document.createElement("div");
        l1.className = "doc-sugar-code-label";
        l1.textContent = "ELL";
        body.appendChild(l1);
        const pre1 = document.createElement("pre");
        pre1.className = "doc-sugar-pre";
        pre1.textContent = sugar.example_ell;
        body.appendChild(pre1);

        const l2 = document.createElement("div");
        l2.className = "doc-sugar-code-label";
        l2.textContent = "Envoy xDS YAML";
        body.appendChild(l2);
      }
      const pre2 = document.createElement("pre");
      pre2.className = "doc-sugar-pre";
      pre2.textContent = sugar.example_yaml;
      body.appendChild(pre2);
      det.appendChild(body);
      cardBody.appendChild(det);
    }

    if (sugar.fallback) {
      const fb = document.createElement("div");
      fb.className = "doc-sugar-fallback";
      const st = document.createElement("strong");
      st.textContent = "Fallback: ";
      fb.appendChild(st);
      appendInlineMarkdown(fb, sugar.fallback);
      cardBody.appendChild(fb);
    }

    card.appendChild(cardBody);
    container.appendChild(card);
    return card;
  }

  function renderAutoValueSugarCard(container, msgType, fieldName, fd) {
    if (!fd) return null;
    const wkt = fd.type_ref ? WKT_VALUE_SUGAR[fd.type_ref] : null;
    const byteSize = isByteSizeFieldDoc(msgType, fieldName, fd);
    if (!wkt && !byteSize) return null;

    const card = document.createElement("details");
    card.className = "doc-sugar-card doc-sugar-value";
    card.setAttribute("data-doc-sugar-card", "value_sugar");

    const head = document.createElement("summary");
    head.className = "doc-sugar-head";
    head.title = "Toggle ELL value sugar details";
    const kicker = document.createElement("span");
    kicker.className = "doc-sugar-kicker";
    if (wkt && byteSize) {
      kicker.textContent = "ELL Value Sugar · " + wkt.badge + " + ByteSize";
    } else if (wkt) {
      kicker.textContent = "ELL Value Sugar · " + wkt.badge;
    } else {
      kicker.textContent = "ELL Value Sugar · ByteSize literal";
    }
    head.appendChild(kicker);
    card.appendChild(head);

    const cardBody = document.createElement("div");
    cardBody.className = "doc-sugar-body";
    const p = document.createElement("p");
    p.className = "doc-sugar-summary";
    let prose = wkt ? wkt.text : "";
    if (byteSize) {
      const bsNote = "Accepts IEC/SI byte-size literals (e.g. `64KiB`, `1MiB`) compiled to exact integer bytes.";
      prose = prose ? (prose + " " + bsNote) : bsNote;
    }
    appendInlineMarkdown(p, prose);
    cardBody.appendChild(p);
    card.appendChild(cardBody);
    container.appendChild(card);
    return card;
  }

  function renderSugarDocView(sugar) {
    if (!sugar) { renderDocTypesIndex(); return; }
    const heading = sugar.title || sugar.ell_name || sugar.id;
    docDrawerTitle.textContent = heading;
    docDrawerBody.textContent = "";

    const fqn = document.createElement("div");
    fqn.className = "doc-fqn";
    fqn.textContent = sugar.kind === "literal" ? "ELL value literal sugar" : "ELL syntactic sugar construct";
    docDrawerBody.appendChild(fqn);

    const h = document.createElement("h3");
    h.className = "doc-heading";
    h.textContent = heading;
    docDrawerBody.appendChild(h);

    let sugarCardEl = null;
    const badges = document.createElement("div");
    badges.className = "doc-badges";
    addSugarToggleBadge(badges, function() { return sugarCardEl; });
    if (sugar.badge) addDocBadge(badges, sugar.badge, "doc-badge-alias");
    docDrawerBody.appendChild(badges);

    sugarCardEl = renderSugarCard(docDrawerBody, sugar, true);
  }

  function renderDocTypesIndex() {
    const standaloneSugars = Object.keys(protoDocsData.sugars).sort().filter(function(k) {
      const s = protoDocsData.sugars[k];
      return s && (s.kind === "synthetic" || s.kind === "dotted_key" || s.kind === "folded_header");
    });
    const totalCount = Object.keys(protoDocsData.language).length + standaloneSugars.length + Object.keys(protoDocsData.messages).length + Object.keys(protoDocsData.enums).length;
    docDrawerTitle.textContent = "Docs (" + totalCount + ")";
    docDrawerBody.textContent = "";

    const filter = document.createElement("input");
    filter.type = "search";
    filter.className = "doc-filter";
    filter.placeholder = "Filter ELL constructs, sugars, proto messages & enums...";
    docDrawerBody.appendChild(filter);

    const list = document.createElement("div");
    list.className = "doc-member-list";
    docDrawerBody.appendChild(list);

    const items = [];
    Object.keys(protoDocsData.language).sort().forEach(function(k) {
      const l = protoDocsData.language[k];
      items.push({ kind: "lang", fqn: k, label: k, tag: "ELL " + (l.category || "language"), summary: l.doc || "" });
    });
    standaloneSugars.forEach(function(k) {
      const s = protoDocsData.sugars[k];
      items.push({ kind: "sugar", fqn: k, label: s.title || s.ell_name || k, tag: "ELL sugar", summary: s.summary || "" });
    });
    Object.keys(protoDocsData.messages).sort().forEach(function(k) {
      const m = protoDocsData.messages[k];
      items.push({ kind: "message", fqn: k, label: shortProtoName(k), tag: "message", summary: m.title || m.doc || "" });
    });
    Object.keys(protoDocsData.enums).sort().forEach(function(k) {
      const e = protoDocsData.enums[k];
      items.push({ kind: "enum", fqn: k, label: shortProtoName(k), tag: "enum", summary: e.doc || "" });
    });

    function paint(q) {
      list.textContent = "";
      const needle = (q || "").trim().toLowerCase();
      items.forEach(function(it) {
        if (needle && it.fqn.toLowerCase().indexOf(needle) < 0 && it.label.toLowerCase().indexOf(needle) < 0 && it.summary.toLowerCase().indexOf(needle) < 0 && it.tag.toLowerCase().indexOf(needle) < 0) {
          return;
        }
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "doc-member";
        const top = document.createElement("div");
        top.className = "doc-member-top";
        const name = document.createElement("span");
        name.className = it.kind === "enum" ? "doc-member-enum" : ((it.kind === "lang" || it.kind === "sugar") ? "tok-directive" : "doc-member-name");
        name.textContent = it.label;
        const kindTag = document.createElement("span");
        kindTag.className = "doc-member-type";
        kindTag.textContent = it.tag;
        top.appendChild(name);
        top.appendChild(kindTag);
        btn.appendChild(top);
        if (it.kind !== "lang" && it.kind !== "sugar") {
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
          } else if (it.kind === "sugar") {
            openDocView({ kind: "sugar", sugar: protoDocsData.sugars[it.fqn] }, true);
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

  function renderLangDocView(langKey, sugarObj) {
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

    const effSugar = sugarObj || (ld.sugar ? protoDocsData.sugars[ld.sugar] : null);
    let sugarCardEl = null;
    const badges = document.createElement("div");
    badges.className = "doc-badges";
    addDocBadge(badges, "ELL " + (ld.category || "language"));
    if (effSugar) addSugarToggleBadge(badges, function() { return sugarCardEl; });
    docDrawerBody.appendChild(badges);

    if (effSugar) {
      sugarCardEl = renderSugarCard(docDrawerBody, effSugar, false);
    }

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
      const msgHints = protoDocsData.field_hints[msgType];
      if (msgHints && msgHints[fn]) {
        const ellPill = document.createElement("span");
        ellPill.className = "doc-ell-pill";
        ellPill.textContent = "ELL: " + msgHints[fn];
        ellPill.title = "ELL syntactic sugar for this field";
        nm.appendChild(ellPill);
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

  function renderMessageDocView(typeName, highlightField, presentFields, sugarObj) {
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

    let sugarCardEl = null;
    const badges = document.createElement("div");
    badges.className = "doc-badges";
    addDocBadge(badges, "message");
    if (md.extension) addDocBadge(badges, "ext: " + md.extension);
    if (md.extension_category) addDocBadge(badges, "category: " + md.extension_category);
    if (md.deprecated) addDocBadge(badges, "deprecated", "doc-badge-warn");
    if (md.not_implemented) addDocBadge(badges, "not implemented", "doc-badge-warn");
    if (sugarObj) {
      addSugarToggleBadge(badges, function() { return sugarCardEl; });
      if (sugarObj.ell_name && sugarObj.ell_name.toLowerCase() !== shortProtoName(typeName).toLowerCase()) {
        addDocBadge(badges, "written as: " + sugarObj.ell_name, "doc-badge-alias");
      }
    }
    docDrawerBody.appendChild(badges);

    if (sugarObj) {
      sugarCardEl = renderSugarCard(docDrawerBody, sugarObj, false);
    }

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

  function renderFieldDocView(typeName, fieldName, presentFields, sugarObj) {
    const md = protoDocsData.messages[typeName];
    const fd = md && md.fields ? md.fields[fieldName] : null;
    if (!fd) { renderMessageDocView(typeName, "", presentFields, sugarObj); return; }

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

    let sugarCardEl = null;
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
    if (sugarObj) {
      addSugarToggleBadge(badges, function() { return sugarCardEl; });
      if (sugarObj.ell_name && sugarObj.ell_name !== fieldName) {
        addDocBadge(badges, "written as: " + sugarObj.ell_name, "doc-badge-alias");
      }
    }
    docDrawerBody.appendChild(badges);

    if (sugarObj) {
      sugarCardEl = renderSugarCard(docDrawerBody, sugarObj, false);
    } else {
      sugarCardEl = renderAutoValueSugarCard(docDrawerBody, typeName, fieldName, fd);
    }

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
    } else if (state.kind === "sugar") {
      renderSugarDocView(state.sugar);
    } else if (state.kind === "lang") {
      renderLangDocView(state.lang, state.sugar);
    } else if (state.kind === "field") {
      renderFieldDocView(state.type, state.field, state.present, state.sugar);
    } else if (state.kind === "enum") {
      renderEnumDocView(state.type, state.enumVal || "");
    } else {
      renderMessageDocView(state.type, state.field || "", state.present, state.sugar);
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
      const dsugarId = docEl.getAttribute("data-doc-sugar");
      const dsugarVal = docEl.getAttribute("data-doc-sugar-val") || "";
      if (!dlang && !dtype && !dsugarId) return;

      clearActiveDocToken();
      activeDocEl = docEl;
      docEl.classList.add("doc-active");

      let sugarObj = null;
      const dottedParent = docEl.closest(".doc-dotted-chain");
      if (dottedParent && (!dsugarId || dsugarId === "dotted_key")) {
        sugarObj = buildLiveDottedSugar(dottedParent, docEl);
      } else if (dsugarId) {
        sugarObj = resolveLiveSugar(dsugarId, dsugarVal);
      }

      if (dlang) {
        openDocView({ kind: "lang", lang: dlang, sugar: sugarObj }, true);
        return;
      }
      if (!dtype && sugarObj) {
        openDocView({ kind: "sugar", sugar: sugarObj }, true);
        return;
      }
      const dfield = docEl.getAttribute("data-doc-field");
      const denumVal = docEl.getAttribute("data-doc-enum-val");
      const dpresentRaw = docEl.getAttribute("data-doc-present");
      const dpresent = dpresentRaw !== null ? dpresentRaw.split(",").filter(Boolean) : undefined;
      if (denumVal) {
        openDocView({ kind: "enum", type: dtype, enumVal: denumVal }, true);
      } else if (dfield) {
        openDocView({ kind: "field", type: dtype, field: dfield, present: dpresent, sugar: sugarObj }, true);
      } else if (protoDocsData.enums[dtype]) {
        openDocView({ kind: "enum", type: dtype }, true);
      } else {
        openDocView({ kind: "message", type: dtype, present: dpresent || [], sugar: sugarObj }, true);
      }
    });
  }

  if (btnSugarHighlight && code) {
    btnSugarHighlight.addEventListener("click", function() {
      const on = code.classList.toggle("sugar-highlight");
      btnSugarHighlight.setAttribute("aria-pressed", String(on));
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
