export type SerializedNode = {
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

export type CassetteAsset = {
  mime: string;
  data: string;
};

const SVG_NS = "http://www.w3.org/2000/svg";
const MATH_NS = "http://www.w3.org/1998/Math/MathML";
const ASSET_RE = /mf-asset:\/\/([a-f0-9]+)/g;

export class CassettePlayer {
  private readonly assetUris: Map<string, string>;
  private iframe: HTMLIFrameElement | null = null;
  private doc: Document | null = null;
  private nodes = new Map<number, Node>();
  private focusId = 0;
  private hoverIds: number[] = [];
  private activeIds: number[] = [];
  private steppedAnimations = new Set<Animation>();
  private mountedScene = -1;

  constructor(assets: Record<string, CassetteAsset> | undefined) {
    this.assetUris = new Map();
    if (assets) {
      for (const [key, asset] of Object.entries(assets)) {
        this.assetUris.set(key, `data:${asset.mime};base64,${asset.data}`);
      }
    }
  }

  scene(): number {
    return this.mountedScene;
  }

  reset() {
    this.iframe = null;
    this.doc = null;
    this.nodes.clear();
    this.focusId = 0;
    this.hoverIds = [];
    this.activeIds = [];
    this.steppedAnimations.clear();
    this.mountedScene = -1;
  }

  seat(stageDoc: Document, sceneIndex: number) {
    const appLayer = stageDoc.getElementById("moviefilm-app");
    if (!appLayer) {
      this.reset();
      return;
    }
    const iframe = stageDoc.createElement("iframe");
    iframe.setAttribute("aria-hidden", "true");
    iframe.tabIndex = -1;
    iframe.style.pointerEvents = "none";
    appLayer.replaceChildren(iframe);
    const doc = iframe.contentDocument;
    if (doc) {
      doc.open();
      doc.write("<!doctype html><html><head></head><body></body></html>");
      doc.close();
    }
    this.iframe = iframe;
    this.doc = doc;
    this.nodes.clear();
    this.focusId = 0;
    this.hoverIds = [];
    this.activeIds = [];
    this.steppedAnimations.clear();
    this.mountedScene = sceneIndex;
  }

  private hydrate(text: string): string {
    if (!text.includes("mf-asset://")) return text;
    return text.replace(ASSET_RE, (full, key: string) => this.assetUris.get(key) ?? full);
  }

  private drawCanvas(canvas: HTMLCanvasElement, url: string) {
    const ctx = canvas.getContext("2d");
    if (!ctx) return;
    const img = new Image();
    img.onload = () => {
      try {
        ctx.clearRect(0, 0, canvas.width, canvas.height);
        ctx.drawImage(img, 0, 0, canvas.width, canvas.height);
      } catch {
        // Ignore draw errors on detached canvas.
      }
    };
    img.src = this.hydrate(url);
  }

  private applyFormState(el: Element, spec: { val?: string; chk?: boolean; ind?: boolean; opts?: number[] }) {
    if (el instanceof (el.ownerDocument.defaultView?.HTMLInputElement ?? HTMLInputElement)) {
      if (typeof spec.chk === "boolean") el.checked = spec.chk;
      if (typeof spec.ind === "boolean") el.indeterminate = spec.ind;
      if (typeof spec.val === "string") el.value = spec.val;
    } else if (el instanceof (el.ownerDocument.defaultView?.HTMLTextAreaElement ?? HTMLTextAreaElement)) {
      if (typeof spec.val === "string") el.value = spec.val;
    } else if (el instanceof (el.ownerDocument.defaultView?.HTMLSelectElement ?? HTMLSelectElement)) {
      if (typeof spec.val === "string") el.value = spec.val;
      if (Array.isArray(spec.opts)) {
        const chosen = new Set(spec.opts);
        for (let i = 0; i < el.options.length; i++) {
          el.options[i].selected = chosen.has(i);
        }
      }
    }
  }

  private applyAdopted(target: Document | ShadowRoot, sheets: string[]) {
    const view = this.doc?.defaultView;
    const SheetCtor = view?.CSSStyleSheet;
    if (SheetCtor && "adoptedStyleSheets" in target) {
      try {
        const built: CSSStyleSheet[] = [];
        for (const css of sheets) {
          const sheet = new SheetCtor();
          sheet.replaceSync(this.hydrate(css));
          built.push(sheet);
        }
        target.adoptedStyleSheets = built;
        return;
      } catch {
        // Fall through to inline <style> fallback.
      }
    }
    if (!this.doc) return;
    const container = target instanceof ShadowRoot ? target : this.doc.head ?? this.doc.documentElement;
    if (!container) return;
    for (const old of Array.from(container.querySelectorAll("style[data-mf-adopted]"))) {
      old.remove();
    }
    for (const css of sheets) {
      const style = this.doc.createElement("style");
      style.setAttribute("data-mf-adopted", "1");
      style.textContent = this.hydrate(css);
      container.append(style);
    }
  }

  private buildNode(doc: Document, spec: SerializedNode, deferredScrolls: Array<{ el: Element; x: number; y: number }>): Node | null {
    if (spec.t === "dt") {
      const dt = doc.implementation.createDocumentType(spec.name || "html", spec.publicId || "", spec.systemId || "");
      this.nodes.set(spec.id, dt);
      return dt;
    }
    if (spec.t === "txt") {
      const text = doc.createTextNode(spec.v ?? "");
      this.nodes.set(spec.id, text);
      return text;
    }
    if (spec.t === "cmt") {
      const comment = doc.createComment(spec.v ?? "");
      this.nodes.set(spec.id, comment);
      return comment;
    }
    if (spec.t !== "el" || !spec.tag) return null;
    const upper = spec.tag.toUpperCase();
    if (upper === "SCRIPT" || upper === "NOSCRIPT") return null;

    let el: Element;
    if (spec.ns === "svg") {
      el = doc.createElementNS(SVG_NS, spec.tag);
    } else if (spec.ns === "math") {
      el = doc.createElementNS(MATH_NS, spec.tag);
    } else {
      el = doc.createElement(spec.tag);
    }
    this.nodes.set(spec.id, el);

    if (spec.attrs) {
      for (const [name, raw] of Object.entries(spec.attrs)) {
        const lower = name.toLowerCase();
        if (lower.startsWith("on")) continue;
        try {
          el.setAttribute(name, this.hydrate(raw));
        } catch {
          // Ignore malformed attribute names.
        }
      }
    }

    if (typeof spec.css === "string") {
      el.textContent = this.hydrate(spec.css);
    }

    if (spec.kids) {
      for (const childSpec of spec.kids) {
        const child = this.buildNode(doc, childSpec, deferredScrolls);
        if (child) el.append(child);
      }
    }

    if (spec.shadow) {
      try {
        const shadowRoot = el.attachShadow({ mode: "open" });
        for (const childSpec of spec.shadow) {
          const child = this.buildNode(doc, childSpec, deferredScrolls);
          if (child) shadowRoot.append(child);
        }
        if (spec.shadowStyles && spec.shadowStyles.length > 0) {
          this.applyAdopted(shadowRoot, spec.shadowStyles);
        }
      } catch {
        // Ignore shadow attachment failures on non-shadowable elements.
      }
    }

    this.applyFormState(el, spec);

    if (spec.canvas && upper === "CANVAS") {
      this.drawCanvas(el as HTMLCanvasElement, spec.canvas);
    }

    if (spec.scroll && (spec.scroll[0] !== 0 || spec.scroll[1] !== 0)) {
      deferredScrolls.push({ el, x: spec.scroll[0], y: spec.scroll[1] });
    }

    return el;
  }

  private toggleClassSet(previous: number[], next: number[], className: string): number[] {
    for (const id of previous) {
      const node = this.nodes.get(id);
      if (node && "classList" in node) (node as Element).classList.remove(className);
    }
    for (const id of next) {
      const node = this.nodes.get(id);
      if (node && "classList" in node) (node as Element).classList.add(className);
    }
    return next;
  }

  apply(kind: string, data: Record<string, unknown>) {
    if (!this.doc) return;
    const doc = this.doc;
    switch (kind) {
      case "snapshot": {
        this.nodes.clear();
        this.focusId = 0;
        this.hoverIds = [];
        this.activeIds = [];
        this.steppedAnimations.clear();
        const deferredScrolls: Array<{ el: Element; x: number; y: number }> = [];
        const rootSpec = data.root as SerializedNode | undefined;
        if (rootSpec) {
          const built = this.buildNode(doc, rootSpec, deferredScrolls);
          if (built && doc.documentElement) {
            doc.replaceChild(built, doc.documentElement);
          } else if (built) {
            doc.append(built);
          }
        }
        if (Array.isArray(data.adopted)) {
          this.applyAdopted(doc, data.adopted as string[]);
        }
        for (const item of deferredScrolls) {
          item.el.scrollLeft = item.x;
          item.el.scrollTop = item.y;
        }
        if (Array.isArray(data.scroll) && data.scroll.length === 2) {
          doc.defaultView?.scrollTo(Number(data.scroll[0]) || 0, Number(data.scroll[1]) || 0);
        }
        if (typeof data.focus === "number" && data.focus > 0) {
          this.focusId = data.focus;
          const el = this.nodes.get(data.focus);
          if (el && "classList" in el) {
            (el as Element).classList.add("mf-focus");
          }
        }
        this.takeOverAnimations();
        break;
      }

      case "mutation": {
        const removes = data.removes as number[] | undefined;
        if (removes) {
          for (const id of removes) {
            const node = this.nodes.get(id);
            if (node && node.parentNode) node.parentNode.removeChild(node);
            this.nodes.delete(id);
          }
        }
        const deferredScrolls: Array<{ el: Element; x: number; y: number }> = [];
        const adds = data.adds as Array<{ parent: number; next: number | null; shadow?: boolean; node: SerializedNode }> | undefined;
        if (adds) {
          for (const entry of adds) {
            const parent = this.nodes.get(entry.parent);
            if (!parent) continue;
            const container: Node | null = entry.shadow ? (parent as Element).shadowRoot : parent;
            if (!container) continue;
            const built = this.buildNode(doc, entry.node, deferredScrolls);
            if (!built) continue;
            const anchor = entry.next != null ? this.nodes.get(entry.next) ?? null : null;
            if (anchor && anchor.parentNode === container) {
              container.insertBefore(built, anchor);
            } else {
              container.appendChild(built);
            }
          }
        }
        for (const item of deferredScrolls) {
          item.el.scrollLeft = item.x;
          item.el.scrollTop = item.y;
        }
        const attrs = data.attrs as Array<{ id: number; name: string; value: string | null }> | undefined;
        if (attrs) {
          for (const change of attrs) {
            const node = this.nodes.get(change.id);
            if (!node || !("setAttribute" in node)) continue;
            if (change.name.toLowerCase().startsWith("on")) continue;
            const el = node as Element;
            if (change.value === null) {
              el.removeAttribute(change.name);
            } else {
              try {
                el.setAttribute(change.name, this.hydrate(change.value));
              } catch {
                // Ignore invalid attributes.
              }
            }
          }
        }
        const texts = data.texts as Array<{ id: number; value: string }> | undefined;
        if (texts) {
          for (const change of texts) {
            const node = this.nodes.get(change.id);
            if (node) node.textContent = change.value;
          }
        }
        this.takeOverAnimations();
        break;
      }

      case "input": {
        const id = Number(data.id);
        const node = this.nodes.get(id);
        if (!node || !("tagName" in node)) return;
        this.applyFormState(node as Element, {
          val: typeof data.val === "string" ? data.val : undefined,
          chk: typeof data.chk === "boolean" ? data.chk : undefined,
          ind: typeof data.ind === "boolean" ? data.ind : undefined,
          opts: Array.isArray(data.opts) ? (data.opts as number[]) : undefined,
        });
        break;
      }

      case "scroll": {
        const id = Number(data.id);
        const x = Number(data.x) || 0;
        const y = Number(data.y) || 0;
        if (id === 0) {
          doc.defaultView?.scrollTo(x, y);
        } else {
          const node = this.nodes.get(id);
          if (node && "scrollLeft" in node) {
            (node as Element).scrollLeft = x;
            (node as Element).scrollTop = y;
          }
        }
        break;
      }

      case "state": {
        if ("focus" in data) {
          const next = Number(data.focus) || 0;
          if (this.focusId > 0) {
            const oldEl = this.nodes.get(this.focusId);
            if (oldEl && "classList" in oldEl) {
              (oldEl as Element).classList.remove("mf-focus", "mf-focus-visible");
            }
          }
          this.focusId = next;
          if (next > 0) {
            const nextEl = this.nodes.get(next);
            if (nextEl && "classList" in nextEl) {
              (nextEl as Element).classList.add("mf-focus", "mf-focus-visible");
            }
          }
        }
        if (Array.isArray(data.hover)) {
          this.hoverIds = this.toggleClassSet(this.hoverIds, data.hover as number[], "mf-hover");
        }
        if (Array.isArray(data.active)) {
          this.activeIds = this.toggleClassSet(this.activeIds, data.active as number[], "mf-active");
        }
        this.takeOverAnimations();
        break;
      }

      case "css": {
        this.applyCssEvent(doc, data);
        this.takeOverAnimations();
        break;
      }

      case "canvas": {
        const node = this.nodes.get(Number(data.id));
        if (node && typeof data.url === "string" && (node as Element).tagName?.toUpperCase() === "CANVAS") {
          this.drawCanvas(node as HTMLCanvasElement, data.url);
        }
        break;
      }
    }
  }

  private resolveTargetSheet(doc: Document, target: Record<string, unknown> | undefined): CSSStyleSheet | null {
    if (!target) return null;
    if (target.kind === "style") {
      const node = this.nodes.get(Number(target.id));
      return (node as HTMLStyleElement | undefined)?.sheet ?? null;
    }
    if (target.kind === "adopted") {
      const hostId = Number(target.host) || 0;
      const index = Number(target.index) || 0;
      const host = hostId === 0 ? doc : (this.nodes.get(hostId) as Element | undefined)?.shadowRoot;
      return host?.adoptedStyleSheets?.[index] ?? null;
    }
    return null;
  }

  private applyCssEvent(doc: Document, data: Record<string, unknown>) {
    const op = String(data.op || "");
    if (op === "adopted") {
      const hostId = Number(data.host) || 0;
      const host = hostId === 0 ? doc : (this.nodes.get(hostId) as Element | undefined)?.shadowRoot;
      if (host && Array.isArray(data.sheets)) {
        this.applyAdopted(host, data.sheets as string[]);
      }
      return;
    }
    const target = data.target as Record<string, unknown> | undefined;
    if (op === "replace" && target?.kind === "style") {
      const node = this.nodes.get(Number(target.id));
      if (node && typeof data.text === "string") {
        node.textContent = this.hydrate(data.text);
      }
      return;
    }
    const sheet = this.resolveTargetSheet(doc, target);
    if (!sheet) return;
    try {
      if (op === "insert" && typeof data.rule === "string") {
        const idx = typeof data.index === "number" ? Math.min(Math.max(0, data.index), sheet.cssRules.length) : sheet.cssRules.length;
        sheet.insertRule(this.hydrate(data.rule), idx);
      } else if (op === "delete" && typeof data.index === "number") {
        if (data.index >= 0 && data.index < sheet.cssRules.length) {
          sheet.deleteRule(data.index);
        }
      } else if (op === "replace" && typeof data.text === "string") {
        sheet.replaceSync(this.hydrate(data.text));
      }
    } catch {
      // Ignore CSSOM replay errors on mismatched rules.
    }
  }

  takeOverAnimations() {
    if (!this.doc || typeof this.doc.getAnimations !== "function") return;
    for (const animation of this.doc.getAnimations()) {
      if (this.steppedAnimations.has(animation) || animation.playState !== "running" || animation.timeline !== this.doc.timeline) continue;
      try {
        animation.pause();
        animation.currentTime = 0;
        this.steppedAnimations.add(animation);
      } catch {
        // Ignore non-controllable animations.
      }
    }
  }

  stepAnimations(by: number) {
    if (!this.doc || by <= 0) return;
    this.takeOverAnimations();
    for (const animation of [...this.steppedAnimations]) {
      if (animation.playState === "idle" || animation.playState === "finished") {
        this.steppedAnimations.delete(animation);
        continue;
      }
      try {
        const end = Number(animation.effect?.getComputedTiming().endTime ?? Infinity);
        const next = Number(animation.currentTime ?? 0) + by * animation.playbackRate;
        const isOver = animation.playbackRate < 0 ? next <= 0 : next >= end;
        if (isOver) {
          this.steppedAnimations.delete(animation);
          animation.finish();
        } else {
          animation.pause();
          animation.currentTime = next;
        }
      } catch {
        this.steppedAnimations.delete(animation);
      }
    }
  }
}
