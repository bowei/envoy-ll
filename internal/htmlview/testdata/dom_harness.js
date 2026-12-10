const fs = require("node:fs");
const vm = require("node:vm");

const mode = process.argv[2]; // "rich" or "equiv"
const htmlPath = process.argv[3];
const html = fs.readFileSync(htmlPath, "utf8");

function assert(cond, msg) {
  if (!cond) {
    throw new Error("ASSERTION FAILED: " + msg);
  }
}

function decodeEntities(s) {
  return s
    .replace(/&quot;/g, '"')
    .replace(/&#34;/g, '"')
    .replace(/&#39;/g, "'")
    .replace(/&apos;/g, "'")
    .replace(/&lt;/g, "<")
    .replace(/&gt;/g, ">")
    .replace(/&amp;/g, "&");
}

const VOID_TAGS = new Set([
  "area","base","br","col","embed","hr","img","input","link","meta","param","source","track","wbr"
]);

class ClassList {
  constructor(el) { this.el = el; }
  _set() {
    const raw = this.el.attrs.get("class") || "";
    const out = new Set();
    for (const p of raw.trim().split(/\s+/)) {
      if (p) out.add(p);
    }
    return out;
  }
  _save(set) {
    this.el.attrs.set("class", Array.from(set).join(" "));
  }
  contains(c) { return this._set().has(c); }
  add(...cs) {
    const s = this._set();
    for (const c of cs) if (c) s.add(c);
    this._save(s);
  }
  remove(...cs) {
    const s = this._set();
    for (const c of cs) s.delete(c);
    this._save(s);
  }
  toggle(c, force) {
    const s = this._set();
    const has = s.has(c);
    const want = (force === undefined) ? !has : !!force;
    if (want) s.add(c); else s.delete(c);
    this._save(s);
    return want;
  }
}

function parseSimpleSelector(part) {
  // Parses tag, #id, .cls1.cls2, [attr], [attr="val"]
  let rest = part.trim();
  const cond = { tag: null, id: null, classes: [], attrs: [] };
  while (rest.length > 0) {
    if (rest[0] === "#") {
      const m = rest.match(/^#([a-zA-Z0-9_-]+)/);
      if (!m) throw new Error("Unsupported selector part: " + part);
      cond.id = m[1];
      rest = rest.slice(m[0].length);
    } else if (rest[0] === ".") {
      const m = rest.match(/^\.([a-zA-Z0-9_-]+)/);
      if (!m) throw new Error("Unsupported selector part: " + part);
      cond.classes.push(m[1]);
      rest = rest.slice(m[0].length);
    } else if (rest[0] === "[") {
      const m = rest.match(/^\[([a-zA-Z0-9_-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]*)))?\]/);
      if (!m) throw new Error("Unsupported attr selector: " + part);
      const val = m[2] !== undefined ? m[2] : (m[3] !== undefined ? m[3] : (m[4] !== undefined ? m[4] : null));
      cond.attrs.push({ name: m[1], val });
      rest = rest.slice(m[0].length);
    } else {
      const m = rest.match(/^([a-zA-Z][a-zA-Z0-9-]*)/);
      if (!m) throw new Error("Unsupported selector token: " + rest + " in " + part);
      cond.tag = m[1].toLowerCase();
      rest = rest.slice(m[0].length);
    }
  }
  return cond;
}

function matchesSimple(el, cond) {
  if (!el || el.nodeType !== 1) return false;
  if (cond.tag && el.tagName !== cond.tag) return false;
  if (cond.id && el.id !== cond.id) return false;
  for (const c of cond.classes) {
    if (!el.classList.contains(c)) return false;
  }
  for (const a of cond.attrs) {
    if (!el.attrs.has(a.name)) return false;
    if (a.val !== null && el.attrs.get(a.name) !== a.val) return false;
  }
  return true;
}

function tokenizeSelector(sel) {
  // Split into sequence of { combinator: null | " " | ">", simple }
  // Supports optional leading ":scope"
  const tokens = [];
  let i = 0;
  let pendingComb = null;
  let scoped = false;
  const s = sel.trim();
  while (i < s.length) {
    while (i < s.length && /\s/.test(s[i])) i++;
    if (i >= s.length) break;
    if (s[i] === ">") {
      pendingComb = ">";
      i++;
      continue;
    }
    let start = i;
    let inBracket = false;
    let inQuote = null;
    while (i < s.length) {
      const ch = s[i];
      if (inQuote) {
        if (ch === inQuote) inQuote = null;
        i++;
        continue;
      }
      if (ch === '"' || ch === "'") {
        inQuote = ch;
        i++;
        continue;
      }
      if (ch === "[") inBracket = true;
      else if (ch === "]") inBracket = false;
      else if (!inBracket && (/\s/.test(ch) || ch === ">")) break;
      i++;
    }
    const piece = s.slice(start, i);
    if (piece === ":scope") {
      scoped = true;
      pendingComb = " ";
      continue;
    }
    tokens.push({ comb: pendingComb, simple: parseSimpleSelector(piece) });
    pendingComb = " ";
  }
  return { scoped, tokens };
}

function matchesChain(el, parsed, scopeRoot) {
  const { scoped, tokens } = parsed;
  if (tokens.length === 0) return false;
  function matchAt(node, idx) {
    if (!matchesSimple(node, tokens[idx].simple)) return false;
    if (idx === 0) {
      if (!scoped) return true;
      if (tokens[0].comb === ">") return node.parentElement === scopeRoot;
      let p = node.parentElement;
      while (p) {
        if (p === scopeRoot) return true;
        p = p.parentElement;
      }
      return false;
    }
    const comb = tokens[idx].comb;
    if (comb === ">") {
      return node.parentElement ? matchAt(node.parentElement, idx - 1) : false;
    }
    let p = node.parentElement;
    while (p) {
      if (matchAt(p, idx - 1)) return true;
      p = p.parentElement;
    }
    return false;
  }
  return matchAt(el, tokens.length - 1);
}

function splitSelectorList(sel) {
  const parts = [];
  let start = 0;
  let inBracket = false;
  let inQuote = null;
  for (let i = 0; i < sel.length; i++) {
    const ch = sel[i];
    if (inQuote) {
      if (ch === inQuote) inQuote = null;
      continue;
    }
    if (ch === '"' || ch === "'") {
      inQuote = ch;
      continue;
    }
    if (ch === "[") inBracket = true;
    else if (ch === "]") inBracket = false;
    else if (!inBracket && ch === ",") {
      const piece = sel.slice(start, i).trim();
      if (piece) parts.push(piece);
      start = i + 1;
    }
  }
  const tail = sel.slice(start).trim();
  if (tail) parts.push(tail);
  return parts;
}

function parseSelectorList(sel) {
  return splitSelectorList(sel).map(tokenizeSelector);
}

function matchesAnyChain(el, chains, scopeRoot) {
  for (const ch of chains) {
    if (matchesChain(el, ch, scopeRoot)) return true;
  }
  return false;
}

class Element {
  constructor(tag, doc) {
    this.nodeType = 1;
    this.tagName = tag.toLowerCase();
    this.ownerDocument = doc;
    this.attrs = new Map();
    this.children = [];
    this.parentElement = null;
    this.style = { display: "", left: "", top: "" };
    this._text = "";
    this.value = "";
    this.listeners = new Map();
    this.classList = new ClassList(this);
    this.offsetWidth = 320;
    this.offsetHeight = 160;
    this.scrolledCount = 0;
  }
  get id() { return this.attrs.get("id") || ""; }
  set id(v) {
    const old = this.attrs.get("id");
    if (old && this.ownerDocument) this.ownerDocument._byId.delete(old);
    this.attrs.set("id", String(v));
    if (v && this.ownerDocument) this.ownerDocument._byId.set(String(v), this);
  }
  get className() { return this.attrs.get("class") || ""; }
  set className(v) { this.attrs.set("class", String(v)); }
  get href() { return this.attrs.get("href") || ""; }
  set href(v) { this.attrs.set("href", String(v)); }
  get disabled() { return this.attrs.has("disabled"); }
  set disabled(v) {
    if (v) this.attrs.set("disabled", "");
    else this.attrs.delete("disabled");
  }
  get textContent() {
    if (this.children.length === 0) return this._text;
    let out = this._text;
    for (const ch of this.children) out += ch.textContent;
    return out;
  }
  set textContent(v) {
    this.children = [];
    this._text = String(v);
  }
  getAttribute(k) {
    return this.attrs.has(k) ? this.attrs.get(k) : null;
  }
  setAttribute(k, v) {
    if (k === "id") { this.id = v; return; }
    this.attrs.set(k, String(v));
  }
  appendChild(child) {
    child.parentElement = this;
    this.children.push(child);
    if (child.id && this.ownerDocument) this.ownerDocument._byId.set(child.id, child);
    return child;
  }
  contains(other) {
    let cur = other;
    while (cur) {
      if (cur === this) return true;
      cur = cur.parentElement;
    }
    return false;
  }
  matches(sel) {
    const chains = parseSelectorList(sel);
    return matchesAnyChain(this, chains, null);
  }
  closest(sel) {
    const chains = parseSelectorList(sel);
    let cur = this;
    while (cur) {
      if (matchesAnyChain(cur, chains, null)) return cur;
      cur = cur.parentElement;
    }
    return null;
  }
  querySelectorAll(sel) {
    const chains = parseSelectorList(sel);
    const out = [];
    const walk = (node) => {
      for (const ch of node.children) {
        if (matchesAnyChain(ch, chains, this)) out.push(ch);
        walk(ch);
      }
    };
    walk(this);
    return out;
  }
  querySelector(sel) {
    const all = this.querySelectorAll(sel);
    return all.length > 0 ? all[0] : null;
  }
  getBoundingClientRect() {
    return { left: 120, top: 80, right: 200, bottom: 100, width: 80, height: 20 };
  }
  scrollIntoView() {
    this.scrolledCount++;
  }
  addEventListener(type, fn) {
    if (!this.listeners.has(type)) this.listeners.set(type, []);
    this.listeners.get(type).push(fn);
  }
  dispatchEvent(ev) {
    ev.target = ev.target || this;
    let cur = this;
    while (cur) {
      const fns = cur.listeners.get(ev.type) || [];
      for (const fn of fns) {
        fn.call(cur, ev);
      }
      if (ev._stopped) return;
      cur = cur.parentElement;
    }
    if (this.ownerDocument && !ev._stopped) {
      const dfns = this.ownerDocument.listeners.get(ev.type) || [];
      for (const fn of dfns) fn.call(this.ownerDocument, ev);
    }
  }
  click() {
    this.dispatchEvent(makeEvent("click"));
  }
}

function makeEvent(type, extra) {
  return Object.assign({
    type,
    _stopped: false,
    defaultPrevented: false,
    stopPropagation() { this._stopped = true; },
    preventDefault() { this.defaultPrevented = true; },
  }, extra || {});
}

class Document {
  constructor() {
    this._byId = new Map();
    this.listeners = new Map();
    this.root = new Element("#document", this);
    this.documentElement = null;
  }
  createElement(tag) {
    return new Element(tag, this);
  }
  createTextNode(text) {
    return { nodeType: 3, textContent: String(text), parentElement: null, children: [] };
  }
  getElementById(id) {
    return this._byId.get(id) || null;
  }
  querySelectorAll(sel) {
    return this.root.querySelectorAll(sel);
  }
  querySelector(sel) {
    return this.root.querySelector(sel);
  }
  addEventListener(type, fn) {
    if (!this.listeners.has(type)) this.listeners.set(type, []);
    this.listeners.get(type).push(fn);
  }
  dispatchEvent(ev) {
    const fns = this.listeners.get(ev.type) || [];
    for (const fn of fns) fn.call(this, ev);
  }
}

// Parse HTML into lightweight DOM and extract inline script.
function parseHTML(src) {
  const doc = new Document();
  const stack = [doc.root];
  let inlineScript = "";
  let pos = 0;

  while (pos < src.length) {
    const lt = src.indexOf("<", pos);
    if (lt < 0) {
      const txt = src.slice(pos);
      if (txt) stack[stack.length - 1]._text += decodeEntities(txt);
      break;
    }
    if (lt > pos) {
      const txt = src.slice(pos, lt);
      stack[stack.length - 1]._text += decodeEntities(txt);
    }
    if (src.startsWith("<!--", lt)) {
      const end = src.indexOf("-->", lt + 4);
      pos = end < 0 ? src.length : end + 3;
      continue;
    }
    if (src.slice(lt, lt + 9).toLowerCase() === "<!doctype") {
      const end = src.indexOf(">", lt);
      pos = end < 0 ? src.length : end + 1;
      continue;
    }
    const gt = src.indexOf(">", lt + 1);
    if (gt < 0) break;
    const rawTag = src.slice(lt + 1, gt);
    pos = gt + 1;

    if (rawTag.startsWith("/")) {
      const closeName = rawTag.slice(1).trim().toLowerCase();
      while (stack.length > 1) {
        const top = stack.pop();
        if (top.tagName === closeName) break;
      }
      continue;
    }

    const selfClose = rawTag.endsWith("/");
    const cleanTag = selfClose ? rawTag.slice(0, -1).trim() : rawTag.trim();
    const spaceIdx = cleanTag.search(/\s/);
    const tagName = (spaceIdx < 0 ? cleanTag : cleanTag.slice(0, spaceIdx)).toLowerCase();
    const attrStr = spaceIdx < 0 ? "" : cleanTag.slice(spaceIdx + 1);

    const el = doc.createElement(tagName);
    const attrRe = /([a-zA-Z0-9_-]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+)))?/g;
    let m;
    while ((m = attrRe.exec(attrStr)) !== null) {
      const k = m[1];
      const v = m[2] !== undefined ? decodeEntities(m[2])
              : m[3] !== undefined ? decodeEntities(m[3])
              : m[4] !== undefined ? decodeEntities(m[4])
              : "";
      el.setAttribute(k, v);
    }

    stack[stack.length - 1].appendChild(el);
    if (tagName === "html") doc.documentElement = el;

    if (tagName === "script" || tagName === "style") {
      const closeNeedle = "</" + tagName + ">";
      const closeIdx = src.toLowerCase().indexOf(closeNeedle, pos);
      const body = closeIdx < 0 ? src.slice(pos) : src.slice(pos, closeIdx);
      el._text = body;
      if (tagName === "script" && el.getAttribute("type") !== "application/json") {
        inlineScript += body + "\n";
      }
      pos = closeIdx < 0 ? src.length : closeIdx + closeNeedle.length;
      continue;
    }

    if (!selfClose && !VOID_TAGS.has(tagName)) {
      stack.push(el);
    }
  }

  // Initialize <select> value from selected <option>.
  for (const sel of doc.querySelectorAll("select")) {
    const opt = sel.querySelector("option[selected]") || sel.querySelector("option");
    if (opt) sel.value = opt.getAttribute("value") || opt.textContent;
  }

  return { doc, inlineScript };
}

const { doc, inlineScript } = parseHTML(html);
assert(inlineScript.trim().length > 0, "inline <script> must be present");

const historyLog = [];
const loc = { hash: "" };
const winListeners = new Map();
const win = {
  innerWidth: 1440,
  innerHeight: 900,
  addEventListener(t, fn) {
    if (!winListeners.has(t)) winListeners.set(t, []);
    winListeners.get(t).push(fn);
  },
};
const hist = {
  pushState(state, title, url) {
    historyLog.push({ state, url });
    if (typeof url === "string" && url.startsWith("#")) {
      loc.hash = url;
    }
  },
};

const scheduledTimers = [];
const sandbox = {
  document: doc,
  window: win,
  location: loc,
  history: hist,
  console,
  setTimeout(fn, ms) { scheduledTimers.push({ fn, ms }); return scheduledTimers.length; },
  clearTimeout() {},
};

