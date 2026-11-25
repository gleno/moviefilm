import { Component, createElement, type ComponentType, type ReactNode } from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";

type Box = { x: number; y: number; width: number; height: number };
type Shown = {
  args: Record<string, unknown>;
  state: string;
  at?: Box;
  over?: number;
  text?: string;
  previous?: string;
  duration?: number;
};
type TemplateModules = Record<string, Record<string, unknown>>;
type LayerRecord = {
  name: string;
  template: string;
  element: HTMLDivElement;
  root: Root;
  component: ComponentType<Shown>;
  shown: Shown;
  visible: boolean;
  fullStage: boolean;
  zIndex: number;
};
type RenderFailure = { layer: string; template: string; message: string };
type TransitionSpec = {
  kind?: string;
  template?: string;
  duration: number;
  direction?: string;
  easing?: string;
  args?: Record<string, unknown>;
};

const appName = "moviefilm-app";

const style = `
html, body { margin: 0; width: 100%; height: 100%; overflow: hidden; background: #000 }
.moviefilm-layer { position: absolute; inset: 0; overflow: hidden; pointer-events: none }
.moviefilm-layer[hidden] { display: none }
#moviefilm-app { pointer-events: auto }
#moviefilm-app iframe { width: 100%; height: 100%; border: 0; display: block; background: #fff }
.moviefilm-default-caption { width: 100%; height: 100%; display: flex; align-items: flex-end; justify-content: center; padding-bottom: 5vh; box-sizing: border-box }
.moviefilm-default-caption span { max-width: 80%; padding: 0.45em 0.9em; border-radius: 0.4em; background: rgba(0, 0, 0, 0.78); color: #fff; font: 500 4.4vh/1.35 system-ui, sans-serif; text-align: center }
.moviefilm-default-pointer svg { position: absolute; left: 0; top: 0; width: 3.4vh; min-width: 22px; overflow: visible; filter: drop-shadow(0 1px 2px rgba(0, 0, 0, 0.35)) }
#moviefilm-curtain img { display: block; width: 100%; height: 100% }
`;

type BoundaryProps = { layer: string; template: string; onError: (failure: RenderFailure) => void; children?: ReactNode };
type BoundaryState = { failed: boolean };

class LayerBoundary extends Component<BoundaryProps, BoundaryState> {
  state: BoundaryState = { failed: false };

  static getDerivedStateFromError(): BoundaryState {
    return { failed: true };
  }

  componentDidCatch(error: Error) {
    this.props.onError({ layer: this.props.layer, template: this.props.template, message: error.message || String(error) });
  }

  render() {
    if (this.state.failed) return null;
    return this.props.children;
  }
}

function DefaultCaption(props: Shown) {
  const text = props.text ?? String(props.args?.text ?? "");
  if (!text) return null;
  return createElement("div", { className: "moviefilm-default-caption" }, createElement("span", null, text));
}

function DefaultPointer(props: Shown) {
  const x = props.at ? props.at.x + props.at.width / 2 : 0;
  const y = props.at ? props.at.y + props.at.height / 2 : 0;
  const over = props.over ?? 0;
  const svgStyle: Record<string, string> = {
    transform: `translate(${x}px, ${y}px)`,
    transition: over > 0 ? `transform ${over}ms cubic-bezier(0.4, 0, 0.2, 1)` : "none",
  };
  return createElement(
    "div",
    { className: "moviefilm-default-pointer" },
    createElement(
      "svg",
      { viewBox: "0 0 16 25", style: svgStyle },
      createElement("path", {
        d: "M1 1v19l4.6-4.4 3.3 7.9 3-1.3-3.3-7.7H15z",
        fill: "#111",
        stroke: "#fff",
        strokeWidth: "1.4",
        strokeLinejoin: "round",
      }),
    ),
  );
}

function findComponent(name: string, templateModules: TemplateModules): ComponentType<Shown> {
  if (name === "__builtin_pointer__") return DefaultPointer;
  if (name === "__builtin_caption__") return DefaultCaption;
  const templateModule = templateModules[name];
  if (!templateModule) {
    throw new Error(`template ${name} is not loaded`);
  }
  const components = Object.values(templateModule).filter((exported) => typeof exported === "function");
  if (components.length !== 1) {
    throw new Error(`template ${name} exports ${components.length} components; it exports exactly one`);
  }
  return components[0] as ComponentType<Shown>;
}

function boxOf(element: Element): Box {
  const { x, y, width, height } = element.getBoundingClientRect();
  return { x, y, width, height };
}

function afterPaint(): Promise<void> {
  return new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve())));
}

function parseAlpha(color: string): number {
  if (!color || color === "transparent") return 0;
  const rgba = color.match(/rgba?\(\s*\d+\s*,\s*\d+\s*,\s*\d+(?:\s*,\s*([0-9.]+))?\s*\)/);
  if (!rgba) return 1;
  return rgba[1] === undefined ? 1 : parseFloat(rgba[1]);
}

function rectIntersectionArea(a: Box, b: Box): number {
  const left = Math.max(a.x, b.x);
  const top = Math.max(a.y, b.y);
  const right = Math.min(a.x + a.width, b.x + b.width);
  const bottom = Math.min(a.y + a.height, b.y + b.height);
  if (right <= left || bottom <= top) return 0;
  return (right - left) * (bottom - top);
}

function unionRenderedBox(root: HTMLElement): Box | null {
  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT);
  for (let node = walker.nextNode() as HTMLElement | null; node; node = walker.nextNode() as HTMLElement | null) {
    if (["STYLE", "SCRIPT", "LINK", "META"].includes(node.tagName)) continue;
    const style = getComputedStyle(node);
    if (style.display === "none" || style.visibility === "hidden") continue;
    const rect = node.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) continue;
    const hasVisual =
      node.tagName === "SVG" ||
      node.tagName === "IMG" ||
      node.tagName === "CANVAS" ||
      node.tagName === "VIDEO" ||
      parseAlpha(style.backgroundColor) > 0 ||
      parseFloat(style.borderTopWidth) > 0 ||
      parseFloat(style.borderLeftWidth) > 0 ||
      Array.from(node.childNodes).some((child) => child.nodeType === 3 && (child.textContent ?? "").trim().length > 0);
    if (!hasVisual && node.children.length > 0) continue;
    minX = Math.min(minX, rect.left);
    minY = Math.min(minY, rect.top);
    maxX = Math.max(maxX, rect.right);
    maxY = Math.max(maxY, rect.bottom);
  }
  if (!Number.isFinite(minX)) return null;
  return { x: minX, y: minY, width: maxX - minX, height: maxY - minY };
}

function hasOpaqueFill(root: HTMLElement): boolean {
  const candidates: HTMLElement[] = [root];
  if (root.firstElementChild instanceof HTMLElement) candidates.push(root.firstElementChild);
  for (const element of candidates) {
    const computed = getComputedStyle(element);
    if (parseAlpha(computed.backgroundColor) >= 0.9) return true;
  }
  return false;
}

function inspect(selector: string): unknown {
  function boxText(element: Element): string {
    const { x, y, width, height } = element.getBoundingClientRect();
    return `${Math.round(x)},${Math.round(y)} ${Math.round(width)}x${Math.round(height)}`;
  }
  function nameOf(element: Element): string {
    const testId = element.getAttribute("data-testid");
    const classes = typeof element.className === "string" ? element.className.trim().split(/\s+/).filter(Boolean).slice(0, 3) : [];
    return (
      element.tagName.toLowerCase() +
      (element.id ? `#${element.id}` : "") +
      classes.map((name) => `.${name}`).join("") +
      (testId ? `[data-testid=${testId}]` : "")
    );
  }
  function ownText(element: Element): string {
    return Array.from(element.childNodes)
      .filter((node) => node.nodeType === 3)
      .map((node) => node.textContent ?? "")
      .join(" ")
      .replace(/\s+/g, " ")
      .trim()
      .slice(0, 80);
  }
  function isHidden(element: Element): boolean {
    const computed = getComputedStyle(element);
    const { width, height } = element.getBoundingClientRect();
    return computed.display === "none" || computed.visibility === "hidden" || width === 0 || height === 0;
  }
  const lines: string[] = [];
  function outline(element: Element, depth: number) {
    if (lines.length >= 400 || depth > 9 || ["SCRIPT", "STYLE", "LINK", "META"].includes(element.tagName)) return;
    if (isHidden(element)) return;
    const text = ownText(element);
    lines.push(`${"  ".repeat(depth)}${nameOf(element)} ${boxText(element)}${text ? ` "${text}"` : ""}`);
    for (const child of Array.from(element.children)) outline(child, depth + 1);
  }
  if (!selector) {
    outline(document.body, 0);
    return { outline: lines.join("\n") };
  }
  const found = Array.from(document.querySelectorAll(selector));
  const elements = found.slice(0, 40).map((element) => {
    const computed = getComputedStyle(element);
    return {
      element: nameOf(element),
      box: boxText(element),
      hidden: isHidden(element),
      text: (element.textContent ?? "").replace(/\s+/g, " ").trim().slice(0, 160),
      style: {
        opacity: computed.opacity,
        transform: computed.transform,
        color: computed.color,
        background: computed.backgroundColor,
        font: `${computed.fontWeight} ${computed.fontSize} ${computed.fontFamily}`,
      },
      animations: element.getAnimations({ subtree: false }).map((animation) => ({
        name: (animation as CSSAnimation).animationName ?? (animation as CSSTransition).transitionProperty ?? "",
        state: animation.playState,
        at: animation.currentTime,
      })),
    };
  });
  return { found: found.length, elements };
}

function placeElement(element: HTMLElement, box: Box | null) {
  if (box) {
    element.style.inset = "auto";
    element.style.left = `${box.x}px`;
    element.style.top = `${box.y}px`;
    element.style.width = `${box.width}px`;
    element.style.height = `${box.height}px`;
  } else {
    element.style.inset = "0";
    element.style.left = "0";
    element.style.top = "0";
    element.style.width = "100%";
    element.style.height = "100%";
  }
}

export function startStage(initialModules: TemplateModules) {
  let templateModules = initialModules;
  document.head.insertAdjacentHTML("beforeend", `<style>${style}</style>`);

  const appLayer = document.createElement("div");
  appLayer.id = "moviefilm-app";
  appLayer.className = "moviefilm-layer";
  appLayer.hidden = true;
  appLayer.style.zIndex = "20";
  appLayer.innerHTML = `<iframe name="${appName}"></iframe>`;
  document.body.append(appLayer);

  const curtainLayer = document.createElement("div");
  curtainLayer.id = "moviefilm-curtain";
  curtainLayer.className = "moviefilm-layer";
  curtainLayer.hidden = true;
  curtainLayer.style.zIndex = "2000";
  document.body.append(curtainLayer);

  let curtainRoot: Root | null = null;
  let curtainTimer: number | null = null;

  const layers = new Map<string, LayerRecord>();
  const renderFailures: RenderFailure[] = [];

  function recordFailure(failure: RenderFailure) {
    renderFailures.push(failure);
  }

  function renderRecord(record: LayerRecord) {
    const child = createElement(record.component, record.shown);
    const wrapped = createElement(
      LayerBoundary,
      { layer: record.name, template: record.template, onError: recordFailure, key: `${record.template}-${record.name}` },
      child,
    );
    flushSync(() => record.root.render(wrapped));
  }

  function mountLayer(name: string, template: string, shown: Shown, box: Box | null | undefined, zIndex: number): Promise<void> {
    const existing = layers.get(name);
    if (existing && existing.template === template) {
      existing.shown = shown;
      existing.visible = true;
      existing.fullStage = box == null;
      existing.zIndex = zIndex;
      existing.element.style.zIndex = String(zIndex);
      placeElement(existing.element, box ?? null);
      existing.element.hidden = false;
      renderRecord(existing);
      return afterPaint();
    }
    unmountLayer(name);
    const component = findComponent(template, templateModules);
    const element = document.createElement("div");
    element.id = `moviefilm-layer-${name}`;
    element.className = "moviefilm-layer";
    element.dataset.moviefilmLayer = name;
    element.style.zIndex = String(zIndex);
    placeElement(element, box ?? null);
    document.body.append(element);
    const root = createRoot(element);
    const record: LayerRecord = {
      name,
      template,
      element,
      root,
      component,
      shown,
      visible: true,
      fullStage: box == null,
      zIndex,
    };
    layers.set(name, record);
    renderRecord(record);
    return afterPaint();
  }

  function updateLayer(name: string, shown: Shown, box: Box | null | undefined): Promise<void> {
    const record = layers.get(name);
    if (!record) return Promise.resolve();
    record.shown = shown;
    if (box != null) {
      record.fullStage = false;
      placeElement(record.element, box);
    }
    record.visible = true;
    record.element.hidden = false;
    renderRecord(record);
    return afterPaint();
  }

  function hideLayer(name: string) {
    const record = layers.get(name);
    if (!record) return;
    record.visible = false;
    record.element.hidden = true;
  }

  function unmountLayer(name: string) {
    const record = layers.get(name);
    if (!record) return;
    record.root.unmount();
    record.element.remove();
    layers.delete(name);
  }

  function clearLayers(keepNames: string[]) {
    const kept = new Set(keepNames);
    for (const name of Array.from(layers.keys())) {
      if (!kept.has(name)) unmountLayer(name);
    }
  }

  function placeApp(frameLayer: string, selector: string, zIndex: number) {
    appLayer.style.zIndex = String(zIndex);
    if (!frameLayer || !selector) {
      placeElement(appLayer, null);
      appLayer.hidden = false;
      return;
    }
    const container = layers.get(frameLayer)?.element;
    const target = container?.querySelector(selector);
    if (!target) {
      throw new Error(`layer ${frameLayer} has no element ${selector}`);
    }
    placeElement(appLayer, boxOf(target));
    appLayer.hidden = false;
  }

  function hideApp() {
    appLayer.hidden = true;
  }

  function resetApp() {
    appLayer.innerHTML = `<iframe name="${appName}"></iframe>`;
  }

  function appBox(): Box | null {
    if (appLayer.hidden) return null;
    return boxOf(appLayer);
  }

  function measureInLayer(layerName: string, selector: string): Box | null {
    const container = layers.get(layerName)?.element;
    if (!container || container.hidden) return null;
    const found = container.querySelector(selector);
    if (!found) return null;
    const box = boxOf(found);
    if (box.width <= 0 || box.height <= 0) return null;
    return box;
  }

  function setCaption(templateName: string, text: string): Promise<void> {
    if (!text) {
      hideLayer("__caption__");
      return Promise.resolve();
    }
    const template = templateName || "__builtin_caption__";
    return mountLayer("__caption__", template, { args: { text }, state: "", text }, null, 1800);
  }

  function drawCurtain(picture: string, spec: TransitionSpec): Promise<void> {
    dropCurtain();
    if (!picture || !spec || spec.kind === "cut") return Promise.resolve();
    if (spec.template) {
      const component = findComponent(spec.template, templateModules);
      curtainLayer.hidden = false;
      curtainRoot = createRoot(curtainLayer);
      const shown: Shown = {
        args: spec.args ?? {},
        state: "",
        previous: picture,
        duration: spec.duration,
      };
      flushSync(() => curtainRoot!.render(createElement(component, shown)));
      return afterPaint();
    }
    const drawn = new Image();
    drawn.src = picture;
    curtainLayer.replaceChildren(drawn);
    curtainLayer.hidden = false;
    return drawn.decode().then(afterPaint);
  }

  function liftCurtain(spec: TransitionSpec) {
    if (!spec || spec.kind === "cut" || curtainLayer.hidden) return;
    const duration = Math.max(1, spec.duration || 500);
    const easing = spec.easing || "linear";
    if (spec.template) {
      curtainTimer = window.setTimeout(() => dropCurtain(), duration);
      return;
    }
    const target = curtainLayer.firstElementChild as HTMLElement | null;
    if (!target) return;
    const direction = spec.direction || "left";
    let keyframes: Keyframe[] = [{ opacity: 1 }, { opacity: 0 }];
    if (spec.kind === "wipe") {
      const endInset =
        direction === "right"
          ? "inset(0 0 0 100%)"
          : direction === "up"
            ? "inset(0 0 100% 0)"
            : direction === "down"
              ? "inset(100% 0 0 0)"
              : "inset(0 100% 0 0)";
      keyframes = [{ clipPath: "inset(0 0 0 0)" }, { clipPath: endInset }];
    } else if (spec.kind === "slide") {
      const endTransform =
        direction === "right"
          ? "translateX(100%)"
          : direction === "up"
            ? "translateY(-100%)"
            : direction === "down"
              ? "translateY(100%)"
              : "translateX(-100%)";
      keyframes = [{ transform: "translate(0, 0)" }, { transform: endTransform }];
    }
    const anim = target.animate(keyframes, { duration, easing, fill: "forwards" });
    anim.onfinish = () => dropCurtain();
  }

  function dropCurtain() {
    if (curtainTimer !== null) {
      window.clearTimeout(curtainTimer);
      curtainTimer = null;
    }
    if (curtainRoot) {
      curtainRoot.unmount();
      curtainRoot = null;
    }
    curtainLayer.replaceChildren();
    curtainLayer.hidden = true;
  }

  function updateTemplates(nextModules: TemplateModules) {
    templateModules = nextModules;
    for (const record of layers.values()) {
      if (record.template.startsWith("__builtin_")) continue;
      record.component = findComponent(record.template, templateModules);
      if (record.visible) renderRecord(record);
    }
  }

  function takeRenderFailures(): RenderFailure[] {
    return renderFailures.splice(0, renderFailures.length);
  }

  function audit(): unknown {
    const stageBox: Box = { x: 0, y: 0, width: window.innerWidth, height: window.innerHeight };
    const hardErrors: Array<{ severity: string; code: string; layer: string; detail: string }> = [];
    const warnings: Array<{ severity: string; code: string; layer: string; detail: string }> = [];
    const layerSummaries: Array<Record<string, unknown>> = [];

    for (const failure of takeRenderFailures()) {
      hardErrors.push({
        severity: "error",
        code: "render-error",
        layer: failure.layer,
        detail: `template ${failure.template} threw: ${failure.message}`,
      });
    }

    const captionRecord = layers.get("__caption__");
    let captionBox: Box | null = null;
    if (captionRecord?.visible) {
      const span = captionRecord.element.querySelector("span");
      if (span) captionBox = boxOf(span);
    }

    const visibleStack: Array<{ name: string; zIndex: number; box: Box; opaque: boolean }> = [];
    if (!appLayer.hidden) {
      const box = boxOf(appLayer);
      layerSummaries.push({
        name: "app",
        kind: "browser",
        visible: true,
        box: [Math.round(box.x), Math.round(box.y), Math.round(box.width), Math.round(box.height)],
      });
      visibleStack.push({ name: "app", zIndex: Number(appLayer.style.zIndex || 20), box, opaque: true });
    }

    for (const record of layers.values()) {
      if (record.name === "__caption__") continue;
      if (!record.visible) {
        layerSummaries.push({ name: record.name, kind: "template", visible: false });
        continue;
      }
      const element = record.element;
      const computed = getComputedStyle(element);
      const containerBox = boxOf(element);
      const renderedBox = unionRenderedBox(element);
      const checkBox = record.fullStage && renderedBox ? renderedBox : containerBox;

      let overflowX = Math.max(0, Math.round(element.scrollWidth - element.clientWidth));
      let overflowY = Math.max(0, Math.round(element.scrollHeight - element.clientHeight));
      if (!record.fullStage) {
        const overflowWalker = document.createTreeWalker(element, NodeFilter.SHOW_ELEMENT);
        for (let node = overflowWalker.nextNode() as HTMLElement | null; node; node = overflowWalker.nextNode() as HTMLElement | null) {
          if (["STYLE", "SCRIPT", "LINK", "META"].includes(node.tagName)) continue;
          const nodeStyle = getComputedStyle(node);
          if (nodeStyle.overflowX === "hidden" || nodeStyle.overflowX === "clip") {
            overflowX = Math.max(overflowX, Math.round(node.scrollWidth - node.clientWidth));
          }
          if (nodeStyle.overflowY === "hidden" || nodeStyle.overflowY === "clip") {
            overflowY = Math.max(overflowY, Math.round(node.scrollHeight - node.clientHeight));
          }
        }
      }
      const offLeft = Math.max(0, Math.round(stageBox.x - checkBox.x));
      const offTop = Math.max(0, Math.round(stageBox.y - checkBox.y));
      const offRight = Math.max(0, Math.round(checkBox.x + checkBox.width - stageBox.width));
      const offBottom = Math.max(0, Math.round(checkBox.y + checkBox.height - stageBox.height));

      const opacity = parseFloat(computed.opacity || "1");
      layerSummaries.push({
        name: record.name,
        kind: "template",
        visible: true,
        box: [Math.round(checkBox.x), Math.round(checkBox.y), Math.round(checkBox.width), Math.round(checkBox.height)],
        opacity,
        overflow: { x: overflowX, y: overflowY },
        offscreen: { left: offLeft, top: offTop, right: offRight, bottom: offBottom },
      });

      const firstChild = Array.from(element.children).find(
        (child) => !["STYLE", "SCRIPT", "LINK", "META"].includes(child.tagName),
      ) as HTMLElement | null;
      const childStyle = firstChild ? getComputedStyle(firstChild) : null;
      if (computed.display === "none" || computed.visibility === "hidden" || childStyle?.display === "none" || childStyle?.visibility === "hidden") {
        hardErrors.push({ severity: "error", code: "hidden-style", layer: record.name, detail: "visible layer has display:none or visibility:hidden" });
        continue;
      }
      const activeAnimations = element.getAnimations({ subtree: true }).length;
      const childOpacity = childStyle ? parseFloat(childStyle.opacity || "1") : 1;
      if ((opacity === 0 || childOpacity === 0) && activeAnimations === 0) {
        hardErrors.push({ severity: "error", code: "static-opacity-zero", layer: record.name, detail: "visible layer has opacity:0 with no active animation" });
      }
      if (!renderedBox || renderedBox.width <= 0 || renderedBox.height <= 0) {
        hardErrors.push({ severity: "error", code: "zero-box", layer: record.name, detail: "visible layer rendered 0x0 DOM" });
        continue;
      }
      const area = checkBox.width * checkBox.height;
      const onStage = rectIntersectionArea(checkBox, stageBox);
      if (area > 0 && onStage === 0) {
        hardErrors.push({
          severity: "error",
          code: "offscreen-total",
          layer: record.name,
          detail: `layer box [${Math.round(checkBox.x)},${Math.round(checkBox.y)},${Math.round(checkBox.width)}x${Math.round(checkBox.height)}] has 0% intersection with stage ${stageBox.width}x${stageBox.height}`,
        });
      } else if (offLeft > 0 || offTop > 0 || offRight > 0 || offBottom > 0) {
        warnings.push({
          severity: "warn",
          code: "offscreen",
          layer: record.name,
          detail: `extends past stage edges (left:${offLeft} top:${offTop} right:${offRight} bottom:${offBottom})`,
        });
      }
      if (!record.fullStage && (overflowX > 2 || overflowY > 2)) {
        warnings.push({
          severity: "warn",
          code: "content-overflow",
          layer: record.name,
          detail: `content overflows container by ${overflowX}px horizontally and ${overflowY}px vertically`,
        });
      }
      for (const img of Array.from(element.querySelectorAll("img"))) {
        if (img.complete && img.naturalWidth === 0) {
          hardErrors.push({ severity: "error", code: "broken-image", layer: record.name, detail: `image ${img.src} failed to load (naturalWidth=0)` });
        }
      }
      if (!record.fullStage && captionBox && rectIntersectionArea(checkBox, captionBox) > 0) {
        warnings.push({
          severity: "warn",
          code: "caption-overlap",
          layer: record.name,
          detail: `intersects active caption box [${Math.round(captionBox.x)},${Math.round(captionBox.y)},${Math.round(captionBox.width)}x${Math.round(captionBox.height)}]`,
        });
      }

      visibleStack.push({
        name: record.name,
        zIndex: record.zIndex,
        box: checkBox,
        opaque: hasOpaqueFill(element),
      });
    }

    for (const lower of visibleStack) {
      if (lower.name === "app") continue;
      const lowerArea = lower.box.width * lower.box.height;
      if (lowerArea <= 0) continue;
      for (const higher of visibleStack) {
        if (higher.name === lower.name || higher.zIndex <= lower.zIndex || !higher.opaque) continue;
        const covered = rectIntersectionArea(lower.box, higher.box);
        if (covered >= lowerArea - 1) {
          hardErrors.push({
            severity: "error",
            code: "opaque-occlusion",
            layer: lower.name,
            detail: `100% covered by opaque higher layer ${higher.name}`,
          });
          break;
        }
      }
    }

    return { stage: { width: stageBox.width, height: stageBox.height }, layers: layerSummaries, hardErrors, warnings };
  }

  function inspectSource(): string {
    return inspect.toString();
  }

  Object.assign(window, {
    moviefilm: {
      mountLayer,
      updateLayer,
      hideLayer,
      unmountLayer,
      clearLayers,
      placeApp,
      hideApp,
      resetApp,
      appBox,
      measureInLayer,
      setCaption,
      drawCurtain,
      liftCurtain,
      dropCurtain,
      updateTemplates,
      takeRenderFailures,
      audit,
      afterPaint,
      inspect,
      inspectSource,
    },
  });
}
