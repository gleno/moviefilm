type SerializedNode = {
  id: number;
  t: "dt" | "el" | "txt" | "cmt";
  name?: string;
  publicId?: string;
  systemId?: string;
  tag?: string;
  ns?: "svg" | "math";
  attrs?: Record<string, string>;
  kids?: SerializedNode[];
  shadow?: SerializedNode[];
  shadowStyles?: string[];
  val?: string;
  chk?: boolean;
  ind?: boolean;
  sel?: [number, number];
  opts?: number[];
  scroll?: [number, number];
  css?: string;
  canvas?: string;
};

type CassetteEvent = {
  kind: "snapshot" | "mutation" | "input" | "scroll" | "state" | "css" | "canvas";
  data: Record<string, unknown>;
};

type SheetTarget = { kind: "style"; id: number } | { kind: "adopted"; host: number; index: number };

const SVG_NS = "http://www.w3.org/2000/svg";
const MATH_NS = "http://www.w3.org/1998/Math/MathML";
const SKIP_TAGS = new Set(["SCRIPT", "NOSCRIPT"]);
const URL_ATTRS = new Set(["src", "poster", "data"]);
const HREF_ASSET_TAGS = new Set(["image", "use", "feimage"]);

function resolveUrl(raw: string, base: string): string {
  const trimmed = raw.trim();
  if (!trimmed || trimmed.startsWith("data:") || trimmed.startsWith("blob:") || trimmed.startsWith("#") || trimmed.startsWith("about:") || trimmed.startsWith("javascript:")) {
    return trimmed;
  }
  try {
    return new URL(trimmed, base).href;
  } catch {
    return trimmed;
  }
}

function resolveSrcset(srcset: string, base: string): string {
  return srcset
    .split(",")
    .map((part) => {
      const trimmed = part.trim();
      if (!trimmed) return "";
      const space = trimmed.search(/\s/);
      if (space === -1) return resolveUrl(trimmed, base);
      return resolveUrl(trimmed.slice(0, space), base) + trimmed.slice(space);
    })
    .filter(Boolean)
    .join(", ");
}

function resolveCssUrls(css: string, base: string): string {
  return css.replace(/url\(\s*(?:"([^"]*)"|'([^']*)'|([^)"'\s][^)]*))\s*\)/gi, (full, dquoted, squoted, bare) => {
    const raw = (dquoted ?? squoted ?? bare ?? "").trim();
    if (!raw || raw.startsWith("data:") || raw.startsWith("blob:") || raw.startsWith("#") || raw.startsWith("about:")) {
      return full;
    }
    const resolved = resolveUrl(raw, base);
    return `url("${resolved.replace(/"/g, '\\"')}")`;
  });
}

function splitTopLevelCommas(input: string): string[] {
  const parts: string[] = [];
  let depthParen = 0;
  let depthBracket = 0;
  let quote = "";
  let start = 0;
  for (let i = 0; i < input.length; i++) {
    const ch = input[i];
    if (quote) {
      if (ch === "\\") {
        i++;
      } else if (ch === quote) {
        quote = "";
      }
      continue;
    }
    if (ch === '"' || ch === "'") {
      quote = ch;
    } else if (ch === "(") {
      depthParen++;
    } else if (ch === ")") {
      depthParen = Math.max(0, depthParen - 1);
    } else if (ch === "[") {
      depthBracket++;
    } else if (ch === "]") {
      depthBracket = Math.max(0, depthBracket - 1);
    } else if (ch === "," && depthParen === 0 && depthBracket === 0) {
      parts.push(input.slice(start, i).trim());
      start = i + 1;
    }
  }
  const tail = input.slice(start).trim();
  if (tail) parts.push(tail);
  return parts;
}

const PSEUDO_RE = /:(focus-visible|hover|focus|active)(?![\w-])/g;

function augmentPseudoSelectors(selectorText: string): string {
  const selectors = splitTopLevelCommas(selectorText);
  const out: string[] = [];
  for (const sel of selectors) {
    out.push(sel);
    PSEUDO_RE.lastIndex = 0;
    if (PSEUDO_RE.test(sel)) {
      PSEUDO_RE.lastIndex = 0;
      const synthetic = sel.replace(PSEUDO_RE, (_m, name: string) => `.mf-${name}`);
      if (synthetic !== sel) out.push(synthetic);
    }
  }
  return out.join(", ");
}

function serializeRule(rule: CSSRule, base: string): string {
  if (typeof CSSImportRule !== "undefined" && rule instanceof CSSImportRule) {
    const importHref = resolveUrl(rule.href, base);
    try {
      const sheet = rule.styleSheet;
      if (sheet && sheet.cssRules) {
        const innerBase = sheet.href || importHref;
        const body = serializeRuleList(sheet.cssRules, innerBase);
        const media = rule.media?.mediaText?.trim();
        return media ? `@media ${media} {\n${body}\n}` : body;
      }
    } catch {
      // Cross-origin @import: leave resolved @import for Go asset resolver to inline.
    }
    const media = rule.media?.mediaText?.trim();
    return media ? `@import url("${importHref}") ${media};` : `@import url("${importHref}");`;
  }
  if (typeof CSSStyleRule !== "undefined" && rule instanceof CSSStyleRule) {
    const selector = augmentPseudoSelectors(rule.selectorText);
    const raw = rule.cssText;
    const brace = raw.indexOf("{");
    const body = brace >= 0 ? raw.slice(brace) : `{ ${rule.style.cssText} }`;
    return `${selector} ${resolveCssUrls(body, base)}`;
  }
  const grouping = rule as CSSRule & { cssRules?: CSSRuleList };
  if (grouping.cssRules && grouping.cssRules.length > 0 && rule.type !== CSSRule.KEYFRAMES_RULE) {
    const raw = rule.cssText;
    const brace = raw.indexOf("{");
    if (brace >= 0) {
      const prelude = raw.slice(0, brace).trim();
      const inner = serializeRuleList(grouping.cssRules, base);
      return `${prelude} {\n${inner}\n}`;
    }
  }
  return resolveCssUrls(rule.cssText, base);
}

function serializeRuleList(rules: CSSRuleList, base: string): string {
  const lines: string[] = [];
  for (let i = 0; i < rules.length; i++) {
    lines.push(serializeRule(rules[i], base));
  }
  return lines.join("\n");
}

function serializeStyleSheet(sheet: CSSStyleSheet, fallbackBase: string): string | null {
  try {
    if (!sheet.cssRules) return null;
    const base = sheet.href || fallbackBase;
    return serializeRuleList(sheet.cssRules, base);
  } catch {
    return null;
  }
}

function rewriteRawCss(cssText: string, base: string): string {
  const resolved = resolveCssUrls(cssText, base);
  try {
    const scratch = new CSSStyleSheet();
    scratch.replaceSync(resolved);
    return serializeRuleList(scratch.cssRules, base);
  } catch {
    return resolved;
  }
}

function installCassetteRecorder() {
  const existing = (window as unknown as { moviefilmCassette?: unknown }).moviefilmCassette;
  if (existing) return;

  let active = false;
  let nextId = 1;
  let ids = new WeakMap<Node, number>();
  let attached = new Set<number>();
  let sheetTargets = new WeakMap<CSSStyleSheet, SheetTarget>();
  let pending: CassetteEvent[] = [];
  let flushScheduled = false;
  let dirtyCanvases = new Set<HTMLCanvasElement>();
  let canvasFlushScheduled = false;
  let observers: MutationObserver[] = [];
  let cleanups: Array<() => void> = [];
  let lastInputState = new WeakMap<Element, string>();
  let lastFocusId = -1;
  let lastSelection = "";
  let lastHoverKey = "";
  let lastActiveKey = "";

  function idOf(node: Node): number {
    let id = ids.get(node);
    if (id === undefined) {
      id = nextId++;
      ids.set(node, id);
    }
    return id;
  }

  function pushToHost(batch: CassetteEvent[]) {
    if (batch.length === 0) return;
    const push = (window as unknown as { __moviefilmCassettePush?: (payload: string) => void }).__moviefilmCassettePush;
    if (typeof push === "function") {
      try {
        push(JSON.stringify(batch));
      } catch {
        // Ignore if page is tearing down.
      }
    }
  }

  function scheduleFlush() {
    if (flushScheduled) return;
    flushScheduled = true;
    Promise.resolve().then(() => {
      flushScheduled = false;
      if (!active || pending.length === 0) return;
      const batch = pending;
      pending = [];
      pushToHost(batch);
    });
  }

  function emit(event: CassetteEvent) {
    if (!active) return;
    pending.push(event);
    scheduleFlush();
  }

  function sanitizeAttr(el: Element, name: string, value: string, base: string): string | null {
    const lower = name.toLowerCase();
    if (lower.startsWith("on")) return null;
    const trimmed = value.trim();
    if ((lower === "href" || lower === "src" || lower === "action" || lower === "formaction" || lower === "xlink:href") && /^javascript:/i.test(trimmed)) {
      return null;
    }
    if (lower === "srcset") {
      return resolveSrcset(value, base);
    }
    if (lower === "style") {
      return resolveCssUrls(value, base);
    }
    if (URL_ATTRS.has(lower)) {
      return resolveUrl(value, base);
    }
    if (lower === "href" || lower === "xlink:href") {
      const tagLower = el.tagName.toLowerCase();
      if (HREF_ASSET_TAGS.has(tagLower) || tagLower === "link") {
        return resolveUrl(value, base);
      }
    }
    return value;
  }

  function captureElementFormState(el: Element, out: SerializedNode) {
    if (el instanceof HTMLInputElement) {
      const type = (el.type || "text").toLowerCase();
      if (type === "checkbox" || type === "radio") {
        out.chk = el.checked;
        if (el.indeterminate) out.ind = true;
      } else if (type !== "file") {
        out.val = el.value;
      }
      if (document.activeElement === el && el.selectionStart !== null) {
        out.sel = [el.selectionStart, el.selectionEnd ?? el.selectionStart];
      }
    } else if (el instanceof HTMLTextAreaElement) {
      out.val = el.value;
      if (document.activeElement === el && el.selectionStart !== null) {
        out.sel = [el.selectionStart, el.selectionEnd ?? el.selectionStart];
      }
    } else if (el instanceof HTMLSelectElement) {
      out.val = el.value;
      const selected: number[] = [];
      for (let i = 0; i < el.options.length; i++) {
        if (el.options[i].selected) selected.push(i);
      }
      if (selected.length > 0) out.opts = selected;
    }
  }

  function observeRoot(root: Node) {
    const observer = new MutationObserver(handleMutations);
    observer.observe(root, { subtree: true, childList: true, attributes: true, characterData: true });
    observers.push(observer);
  }

  function serializeNode(node: Node, base: string): SerializedNode | null {
    if (node.nodeType === Node.DOCUMENT_TYPE_NODE) {
      const dt = node as DocumentType;
      const id = idOf(dt);
      attached.add(id);
      return { id, t: "dt", name: dt.name, publicId: dt.publicId || undefined, systemId: dt.systemId || undefined };
    }
    if (node.nodeType === Node.TEXT_NODE) {
      const id = idOf(node);
      attached.add(id);
      return { id, t: "txt", v: node.textContent ?? "" };
    }
    if (node.nodeType === Node.COMMENT_NODE) {
      const id = idOf(node);
      attached.add(id);
      return { id, t: "cmt", v: node.textContent ?? "" };
    }
    if (node.nodeType !== Node.ELEMENT_NODE) return null;

    const el = node as Element;
    if (SKIP_TAGS.has(el.tagName.toUpperCase())) return null;

    const id = idOf(el);
    attached.add(id);

    if (el instanceof HTMLLinkElement && (el.rel || "").toLowerCase().split(/\s+/).includes("stylesheet") && el.href) {
      const href = resolveUrl(el.getAttribute("href") || el.href, base);
      const attrs: Record<string, string> = {};
      if (el.media) attrs.media = el.media;
      const sheet = el.sheet;
      const css = sheet ? serializeStyleSheet(sheet, href) : null;
      if (css !== null) {
        if (sheet) sheetTargets.set(sheet, { kind: "style", id });
        return { id, t: "el", tag: "style", attrs: Object.keys(attrs).length ? attrs : undefined, css };
      }
      attrs["data-mf-link-css"] = href;
      return { id, t: "el", tag: "style", attrs };
    }

    if (el instanceof HTMLStyleElement) {
      const attrs: Record<string, string> = {};
      for (const attr of Array.from(el.attributes)) {
        const clean = sanitizeAttr(el, attr.name, attr.value, base);
        if (clean !== null) attrs[attr.name] = clean;
      }
      const sheet = el.sheet;
      if (sheet) sheetTargets.set(sheet, { kind: "style", id });
      let css = sheet ? serializeStyleSheet(sheet, base) : null;
      if (css === null || (css.trim() === "" && (el.textContent ?? "").trim() !== "")) {
        css = rewriteRawCss(el.textContent ?? "", base);
      }
      return { id, t: "el", tag: "style", attrs: Object.keys(attrs).length ? attrs : undefined, css };
    }

    let ns: "svg" | "math" | undefined;
    let tag = el.tagName.toLowerCase();
    if (el.namespaceURI === SVG_NS) {
      ns = "svg";
      tag = el.tagName;
    } else if (el.namespaceURI === MATH_NS) {
      ns = "math";
      tag = el.tagName;
    }

    const attrs: Record<string, string> = {};
    for (const attr of Array.from(el.attributes)) {
      const clean = sanitizeAttr(el, attr.name, attr.value, base);
      if (clean !== null) attrs[attr.name] = clean;
    }

    const out: SerializedNode = { id, t: "el", tag };
    if (ns) out.ns = ns;
    if (Object.keys(attrs).length > 0) out.attrs = attrs;
    captureElementFormState(el, out);

    if (el instanceof HTMLElement && (el.scrollLeft !== 0 || el.scrollTop !== 0)) {
      out.scroll = [el.scrollLeft, el.scrollTop];
    }

    if (el instanceof HTMLCanvasElement) {
      try {
        out.canvas = el.toDataURL("image/png");
      } catch {
        // Tainted canvas cannot be exported.
      }
    }

    const kids: SerializedNode[] = [];
    for (const child of Array.from(el.childNodes)) {
      const serialized = serializeNode(child, base);
      if (serialized) kids.push(serialized);
    }
    if (kids.length > 0) out.kids = kids;

    if (el.shadowRoot && el.shadowRoot.mode === "open") {
      observeRoot(el.shadowRoot);
      const shadowKids: SerializedNode[] = [];
      for (const child of Array.from(el.shadowRoot.childNodes)) {
        const serialized = serializeNode(child, base);
        if (serialized) shadowKids.push(serialized);
      }
      out.shadow = shadowKids;
      if (el.shadowRoot.adoptedStyleSheets && el.shadowRoot.adoptedStyleSheets.length > 0) {
        out.shadowStyles = serializeAdoptedSheets(el.shadowRoot.adoptedStyleSheets, id, base);
      }
    }

    return out;
  }

  function serializeAdoptedSheets(sheets: readonly CSSStyleSheet[], hostId: number, base: string): string[] {
    const out: string[] = [];
    for (let i = 0; i < sheets.length; i++) {
      const sheet = sheets[i];
      sheetTargets.set(sheet, { kind: "adopted", host: hostId, index: i });
      const css = serializeStyleSheet(sheet, base);
      out.push(css ?? "");
    }
    return out;
  }

  function markSubtreeDetached(node: Node) {
    const id = ids.get(node);
    if (id !== undefined) attached.delete(id);
    for (const child of Array.from(node.childNodes)) {
      markSubtreeDetached(child);
    }
    if (node instanceof Element && node.shadowRoot) {
      for (const child of Array.from(node.shadowRoot.childNodes)) {
        markSubtreeDetached(child);
      }
    }
  }

  function findNextAttachedId(start: Node | null): number | null {
    for (let cur = start; cur; cur = cur.nextSibling) {
      if (cur.nodeType === Node.ELEMENT_NODE && SKIP_TAGS.has((cur as Element).tagName.toUpperCase())) continue;
      const id = ids.get(cur);
      if (id !== undefined && attached.has(id)) return id;
    }
    return null;
  }

  function handleMutations(records: MutationRecord[]) {
    if (!active || records.length === 0) return;
    const base = document.baseURI;
    const removes: number[] = [];
    const adds: Array<{ parent: number; next: number | null; shadow?: boolean; node: SerializedNode }> = [];
    const attrs: Array<{ id: number; name: string; value: string | null }> = [];
    const texts: Array<{ id: number; value: string }> = [];
    const styleUpdates = new Set<HTMLStyleElement>();

    for (const record of records) {
      if (record.type === "childList") {
        const target = record.target;
        if (target instanceof HTMLStyleElement) {
          styleUpdates.add(target);
          continue;
        }
        const isShadow = target instanceof ShadowRoot;
        const parentNode: Node | null = isShadow ? target.host : target;
        if (!parentNode) continue;
        const parentId = ids.get(parentNode);
        if (parentId === undefined || !attached.has(parentId)) continue;

        for (const removed of Array.from(record.removedNodes)) {
          const rid = ids.get(removed);
          if (rid !== undefined && attached.has(rid)) {
            markSubtreeDetached(removed);
            removes.push(rid);
          }
        }
        for (const added of Array.from(record.addedNodes)) {
          if (added.nodeType === Node.ELEMENT_NODE && SKIP_TAGS.has((added as Element).tagName.toUpperCase())) continue;
          const existingId = ids.get(added);
          if (existingId !== undefined && attached.has(existingId)) continue;
          const nextId = findNextAttachedId(record.nextSibling);
          const serialized = serializeNode(added, base);
          if (serialized) {
            const entry: { parent: number; next: number | null; shadow?: boolean; node: SerializedNode } = {
              parent: parentId,
              next: nextId,
              node: serialized,
            };
            if (isShadow) entry.shadow = true;
            adds.push(entry);
          }
        }
      } else if (record.type === "attributes" && record.target instanceof Element && record.attributeName) {
        const el = record.target;
        const id = ids.get(el);
        if (id === undefined || !attached.has(id)) continue;
        const raw = el.getAttribute(record.attributeName);
        if (raw === null) {
          if (!record.attributeName.toLowerCase().startsWith("on")) {
            attrs.push({ id, name: record.attributeName, value: null });
          }
        } else {
          const clean = sanitizeAttr(el, record.attributeName, raw, base);
          if (clean !== null) attrs.push({ id, name: record.attributeName, value: clean });
        }
      } else if (record.type === "characterData") {
        const node = record.target;
        if (node.parentElement instanceof HTMLStyleElement) {
          styleUpdates.add(node.parentElement);
          continue;
        }
        const id = ids.get(node);
        if (id === undefined || !attached.has(id)) continue;
        texts.push({ id, value: node.textContent ?? "" });
      }
    }

    if (removes.length || adds.length || attrs.length || texts.length) {
      const data: Record<string, unknown> = {};
      if (removes.length) data.removes = removes;
      if (adds.length) data.adds = adds;
      if (attrs.length) data.attrs = attrs;
      if (texts.length) data.texts = texts;
      emit({ kind: "mutation", data });
    }

    for (const styleEl of styleUpdates) {
      const id = ids.get(styleEl);
      if (id === undefined || !attached.has(id)) continue;
      const css = (styleEl.sheet ? serializeStyleSheet(styleEl.sheet, base) : null) ?? rewriteRawCss(styleEl.textContent ?? "", base);
      emit({ kind: "css", data: { op: "replace", target: { kind: "style", id }, text: css } });
    }
  }

  function recordInput(el: Element) {
    if (!active) return;
    const id = ids.get(el);
    if (id === undefined || !attached.has(id)) return;
    const data: Record<string, unknown> = { id };
    if (el instanceof HTMLInputElement) {
      const type = (el.type || "text").toLowerCase();
      if (type === "checkbox" || type === "radio") {
        data.chk = el.checked;
        data.ind = el.indeterminate;
      } else if (type !== "file") {
        data.val = el.value;
      }
      if (document.activeElement === el && el.selectionStart !== null) {
        data.sel = [el.selectionStart, el.selectionEnd ?? el.selectionStart];
      }
    } else if (el instanceof HTMLTextAreaElement) {
      data.val = el.value;
      if (document.activeElement === el && el.selectionStart !== null) {
        data.sel = [el.selectionStart, el.selectionEnd ?? el.selectionStart];
      }
    } else if (el instanceof HTMLSelectElement) {
      data.val = el.value;
      const selected: number[] = [];
      for (let i = 0; i < el.options.length; i++) {
        if (el.options[i].selected) selected.push(i);
      }
      data.opts = selected;
    } else {
      return;
    }
    const key = JSON.stringify(data);
    if (lastInputState.get(el) === key) return;
    lastInputState.set(el, key);
    emit({ kind: "input", data });
  }

  function ancestorIds(target: EventTarget | null): number[] {
    const chain: number[] = [];
    let cur = target instanceof Element ? target : null;
    while (cur) {
      const id = ids.get(cur);
      if (id !== undefined && attached.has(id)) chain.push(id);
      cur = cur.parentElement;
    }
    return chain;
  }

  function recordFocusState() {
    if (!active) return;
    const el = document.activeElement;
    const focusId = el && el !== document.body && el !== document.documentElement ? (ids.get(el) ?? 0) : 0;
    let sel: [number, number] | undefined;
    if ((el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) && el.selectionStart !== null) {
      sel = [el.selectionStart, el.selectionEnd ?? el.selectionStart];
    }
    const selKey = sel ? `${sel[0]}:${sel[1]}` : "";
    if (focusId === lastFocusId && selKey === lastSelection) return;
    lastFocusId = focusId;
    lastSelection = selKey;
    const data: Record<string, unknown> = { focus: focusId };
    if (sel) data.sel = sel;
    emit({ kind: "state", data });
  }

  function recordHover(target: EventTarget | null) {
    if (!active) return;
    const hover = ancestorIds(target);
    const key = hover.join(",");
    if (key === lastHoverKey) return;
    lastHoverKey = key;
    emit({ kind: "state", data: { hover } });
  }

  function recordActive(target: EventTarget | null) {
    if (!active) return;
    const act = ancestorIds(target);
    const key = act.join(",");
    if (key === lastActiveKey) return;
    lastActiveKey = key;
    emit({ kind: "state", data: { active: act } });
  }

  function hookProperty<T extends object>(proto: T, prop: string, onSet: (instance: Element) => void) {
    const desc = Object.getOwnPropertyDescriptor(proto, prop);
    if (!desc || !desc.set || !desc.configurable) return;
    Object.defineProperty(proto, prop, {
      configurable: true,
      enumerable: desc.enumerable,
      get: desc.get,
      set(this: Element, value: unknown) {
        desc.set!.call(this, value);
        if (active) onSet(this);
      },
    });
    cleanups.push(() => Object.defineProperty(proto, prop, desc));
  }

  function hookCssom() {
    const proto = CSSStyleSheet.prototype;
    const origInsert = proto.insertRule;
    const origDelete = proto.deleteRule;
    const origReplace = proto.replace;
    const origReplaceSync = proto.replaceSync;

    proto.insertRule = function (this: CSSStyleSheet, rule: string, index?: number): number {
      const insertedAt = origInsert.call(this, rule, index);
      if (active) {
        const target = sheetTargets.get(this);
        if (target) {
          const base = this.href || document.baseURI;
          let text = rewriteRawCss(rule, base);
          try {
            if (this.cssRules[insertedAt]) text = serializeRule(this.cssRules[insertedAt], base);
          } catch {
            // Keep rewritten raw text.
          }
          emit({ kind: "css", data: { op: "insert", target, index: insertedAt, rule: text } });
        }
      }
      return insertedAt;
    };

    proto.deleteRule = function (this: CSSStyleSheet, index: number): void {
      origDelete.call(this, index);
      if (active) {
        const target = sheetTargets.get(this);
        if (target) emit({ kind: "css", data: { op: "delete", target, index } });
      }
    };

    if (typeof origReplaceSync === "function") {
      proto.replaceSync = function (this: CSSStyleSheet, text: string): void {
        origReplaceSync.call(this, text);
        if (active) {
          const target = sheetTargets.get(this);
          if (target) {
            const base = this.href || document.baseURI;
            const css = serializeStyleSheet(this, base) ?? rewriteRawCss(text, base);
            emit({ kind: "css", data: { op: "replace", target, text: css } });
          }
        }
      };
    }

    if (typeof origReplace === "function") {
      proto.replace = function (this: CSSStyleSheet, text: string): Promise<CSSStyleSheet> {
        return origReplace.call(this, text).then((sheet) => {
          if (active) {
            const target = sheetTargets.get(this);
            if (target) {
              const base = this.href || document.baseURI;
              const css = serializeStyleSheet(this, base) ?? rewriteRawCss(text, base);
              emit({ kind: "css", data: { op: "replace", target, text: css } });
            }
          }
          return sheet;
        });
      };
    }

    cleanups.push(() => {
      proto.insertRule = origInsert;
      proto.deleteRule = origDelete;
      proto.replace = origReplace;
      proto.replaceSync = origReplaceSync;
    });

    for (const hostProto of [Document.prototype, ShadowRoot.prototype]) {
      const desc = Object.getOwnPropertyDescriptor(hostProto, "adoptedStyleSheets");
      if (!desc || !desc.set || !desc.configurable) continue;
      Object.defineProperty(hostProto, "adoptedStyleSheets", {
        configurable: true,
        enumerable: desc.enumerable,
        get: desc.get,
        set(this: Document | ShadowRoot, sheets: CSSStyleSheet[]) {
          desc.set!.call(this, sheets);
          if (active) {
            const hostId = this instanceof ShadowRoot ? (ids.get(this.host) ?? 0) : 0;
            const serialized = serializeAdoptedSheets(sheets ?? [], hostId, document.baseURI);
            emit({ kind: "css", data: { op: "adopted", host: hostId, sheets: serialized } });
          }
        },
      });
      cleanups.push(() => Object.defineProperty(hostProto, "adoptedStyleSheets", desc));
    }
  }

  function hookCanvas() {
    const proto = CanvasRenderingContext2D.prototype as unknown as Record<string, (...args: unknown[]) => unknown>;
    const methods = ["fillRect", "strokeRect", "clearRect", "fill", "stroke", "drawImage", "putImageData", "fillText", "strokeText"];
    const originals = new Map<string, (...args: unknown[]) => unknown>();
    for (const name of methods) {
      const orig = proto[name];
      if (typeof orig !== "function") continue;
      originals.set(name, orig);
      proto[name] = function (this: CanvasRenderingContext2D, ...args: unknown[]) {
        const result = orig.apply(this, args);
        if (active && this.canvas) {
          dirtyCanvases.add(this.canvas);
          if (!canvasFlushScheduled) {
            canvasFlushScheduled = true;
            Promise.resolve().then(() => {
              canvasFlushScheduled = false;
              if (!active) return;
              for (const canvas of dirtyCanvases) {
                const id = ids.get(canvas);
                if (id === undefined || !attached.has(id)) continue;
                try {
                  emit({ kind: "canvas", data: { id, url: canvas.toDataURL("image/png") } });
                } catch {
                  // Ignore tainted canvas.
                }
              }
              dirtyCanvases.clear();
            });
          }
        }
        return result;
      };
    }
    cleanups.push(() => {
      for (const [name, orig] of originals) proto[name] = orig;
    });
  }

  function hookShadowDom() {
    const origAttach = Element.prototype.attachShadow;
    Element.prototype.attachShadow = function (this: Element, init: ShadowRootInit): ShadowRoot {
      const root = origAttach.call(this, init);
      if (active && init.mode === "open") {
        observeRoot(root);
      }
      return root;
    };
    cleanups.push(() => {
      Element.prototype.attachShadow = origAttach;
    });
  }

  function addListener(target: EventTarget, type: string, handler: EventListener, capture = true) {
    target.addEventListener(type, handler, { capture, passive: true });
    cleanups.push(() => target.removeEventListener(type, handler, { capture }));
  }

  function buildSnapshot(): CassetteEvent {
    const base = document.baseURI;
    const doctype = document.doctype ? serializeNode(document.doctype, base) : null;
    const root = document.documentElement ? serializeNode(document.documentElement, base) : null;
    const adopted =
      document.adoptedStyleSheets && document.adoptedStyleSheets.length > 0
        ? serializeAdoptedSheets(document.adoptedStyleSheets, 0, base)
        : undefined;
    const data: Record<string, unknown> = { base, root };
    if (doctype) data.doctype = doctype;
    if (adopted && adopted.length > 0) data.adopted = adopted;
    if (window.scrollX !== 0 || window.scrollY !== 0) data.scroll = [window.scrollX, window.scrollY];
    const activeEl = document.activeElement;
    if (activeEl && activeEl !== document.body && activeEl !== document.documentElement) {
      const focusId = ids.get(activeEl);
      if (focusId !== undefined) {
        data.focus = focusId;
        lastFocusId = focusId;
      }
    }
    return { kind: "snapshot", data };
  }

  function disconnectAll() {
    for (const observer of observers) observer.disconnect();
    observers = [];
    for (let i = cleanups.length - 1; i >= 0; i--) {
      try {
        cleanups[i]();
      } catch {
        // Ignore cleanup errors during teardown.
      }
    }
    cleanups = [];
    dirtyCanvases.clear();
  }

  function start(): string {
    disconnectAll();
    active = true;
    nextId = 1;
    ids = new WeakMap();
    attached = new Set();
    sheetTargets = new WeakMap();
    pending = [];
    lastInputState = new WeakMap();
    lastFocusId = -1;
    lastSelection = "";
    lastHoverKey = "";
    lastActiveKey = "";

    const snapshot = buildSnapshot();
    observeRoot(document);

    addListener(document, "input", (ev) => {
      if (ev.target instanceof Element) recordInput(ev.target);
    });
    addListener(document, "change", (ev) => {
      if (ev.target instanceof Element) recordInput(ev.target);
    });
    addListener(document, "scroll", (ev) => {
      if (!active) return;
      if (ev.target === document || ev.target === document.documentElement || ev.target === document.body) {
        emit({ kind: "scroll", data: { id: 0, x: window.scrollX, y: window.scrollY } });
      } else if (ev.target instanceof Element) {
        const id = ids.get(ev.target);
        if (id !== undefined && attached.has(id)) {
          emit({ kind: "scroll", data: { id, x: ev.target.scrollLeft, y: ev.target.scrollTop } });
        }
      }
    });
    addListener(window, "scroll", () => {
      if (!active) return;
      emit({ kind: "scroll", data: { id: 0, x: window.scrollX, y: window.scrollY } });
    }, false);
    addListener(document, "focusin", () => recordFocusState());
    addListener(document, "focusout", () => Promise.resolve().then(() => recordFocusState()));
    addListener(document, "selectionchange", () => recordFocusState());
    addListener(document, "mouseover", (ev) => recordHover(ev.target));
    addListener(document, "mouseleave", () => recordHover(null));
    addListener(document, "mousedown", (ev) => recordActive(ev.target));
    addListener(document, "mouseup", () => recordActive(null));

    hookProperty(HTMLInputElement.prototype, "value", recordInput);
    hookProperty(HTMLInputElement.prototype, "checked", recordInput);
    hookProperty(HTMLInputElement.prototype, "indeterminate", recordInput);
    hookProperty(HTMLTextAreaElement.prototype, "value", recordInput);
    hookProperty(HTMLSelectElement.prototype, "value", recordInput);
    hookProperty(HTMLSelectElement.prototype, "selectedIndex", recordInput);
    hookCssom();
    hookCanvas();
    hookShadowDom();

    return JSON.stringify(snapshot);
  }

  function flush(): string {
    for (const observer of observers) {
      const records = observer.takeRecords();
      if (records.length > 0) handleMutations(records);
    }
    if (dirtyCanvases.size > 0) {
      for (const canvas of dirtyCanvases) {
        const id = ids.get(canvas);
        if (id !== undefined && attached.has(id)) {
          try {
            pending.push({ kind: "canvas", data: { id, url: canvas.toDataURL("image/png") } });
          } catch {
            // Ignore tainted canvas.
          }
        }
      }
      dirtyCanvases.clear();
    }
    const batch = pending;
    pending = [];
    return JSON.stringify(batch);
  }

  function stop(): string {
    const flushed = flush();
    active = false;
    disconnectAll();
    return flushed;
  }

  Object.assign(window, {
    moviefilmCassette: { start, flush, stop },
  });
}

installCassetteRecorder();
