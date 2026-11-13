import { createElement, type ComponentType } from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";

type Shown = { args: Record<string, unknown>; state: string };
type TemplateLayer = "screen" | "frame" | "inlay";
type Box = { x: number; y: number; width: number; height: number };
type PointerMove = { visible: boolean; x: number; y: number; glide: number };
type TemplateModules = Record<string, Record<string, unknown>>;
type Mounted = { name: string; root: Root; component: ComponentType<Shown> };

const appName = "moviefilm-app";

const style = `
html, body { margin: 0; width: 100%; height: 100%; overflow: hidden; background: #000 }
.moviefilm-layer { position: absolute; inset: 0; overflow: hidden }
.moviefilm-layer[hidden] { display: none }
#moviefilm-app, #moviefilm-inlay { inset: auto }
#moviefilm-app iframe { width: 100%; height: 100%; border: 0; display: block; background: #fff }
#moviefilm-caption:not([hidden]) { display: flex; align-items: flex-end; justify-content: center; padding-bottom: 5vh; pointer-events: none }
#moviefilm-caption span { max-width: 80%; padding: 0.45em 0.9em; border-radius: 0.4em; background: rgba(0, 0, 0, 0.78); color: #fff; font: 500 4.4vh/1.35 system-ui, sans-serif; text-align: center }
#moviefilm-pointer { pointer-events: none; opacity: 0 }
#moviefilm-curtain { pointer-events: none }
#moviefilm-curtain img { display: block; width: 100%; height: 100% }
#moviefilm-pointer svg { position: absolute; left: 0; top: 0; width: 3.4vh; min-width: 22px; overflow: visible; filter: drop-shadow(0 1px 2px rgba(0, 0, 0, 0.35)) }
`;

function addLayer(name: string): HTMLDivElement {
  const layer = document.createElement("div");
  layer.id = `moviefilm-${name}`;
  layer.className = "moviefilm-layer";
  layer.hidden = true;
  document.body.append(layer);
  return layer;
}

function findComponent(name: string, templateModule: Record<string, unknown>): ComponentType<Shown> {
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

function place(layer: HTMLElement, box: Box | null) {
  layer.style.left = box ? `${box.x}px` : "0";
  layer.style.top = box ? `${box.y}px` : "0";
  layer.style.width = box ? `${box.width}px` : "100%";
  layer.style.height = box ? `${box.height}px` : "100%";
}

export function startStage(templateModules: TemplateModules) {
  document.head.insertAdjacentHTML("beforeend", `<style>${style}</style>`);
  const layers = {
    screen: addLayer("screen"),
    frame: addLayer("frame"),
    app: addLayer("app"),
    inlay: addLayer("inlay"),
    caption: addLayer("caption"),
    pointer: addLayer("pointer"),
    curtain: addLayer("curtain"),
  };
  layers.app.innerHTML = `<iframe name="${appName}"></iframe>`;
  layers.caption.innerHTML = "<span></span>";
  layers.pointer.hidden = false;
  layers.pointer.innerHTML =
    '<svg viewBox="0 0 16 25"><path d="M1 1v19l4.6-4.4 3.3 7.9 3-1.3-3.3-7.7H15z" fill="#111" stroke="#fff" stroke-width="1.4" stroke-linejoin="round"/></svg>';
  const pointer = layers.pointer.firstElementChild as SVGElement;
  const mounted: Partial<Record<TemplateLayer, Mounted>> = {};

  function resetApp() {
    layers.app.innerHTML = `<iframe name="${appName}"></iframe>`;
    layers.pointer.style.opacity = "0";
  }

  function show(layer: TemplateLayer, name: string, shown: Shown): Promise<void> {
    hide(layer);
    const component = findComponent(name, templateModules[name]);
    const root = createRoot(layers[layer]);
    mounted[layer] = { name, root, component };
    layers[layer].hidden = false;
    flushSync(() => root.render(createElement(component, shown)));
    return afterPaint();
  }

  function keep(layer: TemplateLayer, name: string, shown: Shown): Promise<void> {
    if (mounted[layer]?.name !== name) return show(layer, name, shown);
    change(layer, shown);
    return afterPaint();
  }

  function change(layer: TemplateLayer, shown: Shown) {
    const current = mounted[layer];
    if (current) flushSync(() => current.root.render(createElement(current.component, shown)));
  }

  function hide(layer: TemplateLayer) {
    mounted[layer]?.root.unmount();
    delete mounted[layer];
    layers[layer].hidden = true;
  }

  function placeApp(selector: string | null) {
    const element = selector ? layers.frame.querySelector(selector) : null;
    if (selector && !element) throw new Error(`the frame has no element ${selector}`);
    place(layers.app, element ? boxOf(element) : null);
    layers.app.hidden = false;
  }

  function hideApp() {
    layers.app.hidden = true;
  }

  function placeInlay(box: Box) {
    if (!box) throw new Error("an inlay was placed without a box");
    place(layers.inlay, box);
  }

  function caption(text: string) {
    layers.caption.firstElementChild!.textContent = text;
    layers.caption.hidden = text === "";
  }

  function movePointer(move: PointerMove): Promise<void> {
    const wasVisible = layers.pointer.style.opacity === "1";
    const target = `translate(${move.x}px, ${move.y}px)`;
    if (!move.visible) {
      layers.pointer.style.opacity = "0";
      return Promise.resolve();
    }
    if (!wasVisible || move.glide <= 0 || pointer.style.transform === target) {
      pointer.style.transition = "none";
      pointer.style.transform = target;
      layers.pointer.style.opacity = "1";
      return Promise.resolve();
    }
    return new Promise((resolve) => {
      pointer.addEventListener("transitionend", () => resolve(), { once: true });
      pointer.style.transition = `transform ${move.glide}ms cubic-bezier(0.4, 0, 0.2, 1)`;
      pointer.style.transform = target;
    });
  }

  function drawCurtain(picture: string): Promise<void> {
    const drawn = new Image();
    drawn.src = picture;
    layers.curtain.replaceChildren(drawn);
    layers.curtain.hidden = false;
    return drawn.decode().then(afterPaint);
  }

  function liftCurtain(over: number) {
    layers.curtain.firstElementChild?.animate([{ opacity: 1 }, { opacity: 0 }], { duration: over, fill: "forwards" });
  }

  function dropCurtain() {
    layers.curtain.replaceChildren();
    layers.curtain.hidden = true;
  }

  function inspectSource(): string {
    return inspect.toString();
  }
  Object.assign(window, {
    moviefilm: {
      show,
      keep,
      change,
      hide,
      placeApp,
      hideApp,
      resetApp,
      placeInlay,
      caption,
      movePointer,
      drawCurtain,
      liftCurtain,
      dropCurtain,
      afterPaint,
      inspect,
      inspectSource,
    },
  });
}
