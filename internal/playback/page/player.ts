import { CassettePlayer, type CassetteAsset } from "./cassette";

type Taped = [number, string, unknown[]];
type TapedCassette = [number, string, Record<string, unknown>];
type Scene = { id: string; starts: number; length: number; tape: Taped[]; cassette?: TapedCassette[] };
type Film = {
  width: number;
  height: number;
  fps: number;
  length: number;
  assets?: Record<string, CassetteAsset>;
  scenes: Scene[];
  clock: string;
  bundle: string;
};
type TimelineEvent =
  | { at: number; order: number; scene: number; channel: "stage"; call: string; args: unknown[] }
  | { at: number; order: number; scene: number; channel: "cassette"; kind: string; data: Record<string, unknown> };
type PageClock = { hold(): void; step(by: number): void };
type StageWindow = Window & { moviefilm: Record<string, (...given: unknown[]) => unknown>; moviefilmClock: PageClock };
type Stage = { frame: HTMLIFrameElement; view: StageWindow; cassette: CassettePlayer };

const blankStage = `<!doctype html><html><head><meta charset="utf-8"></head><body></body></html>`;
const coarseStep = 250;
const seekJump = 5000;
const seatingCalls = new Set(["placeApp", "resetApp"]);

function find<Found extends HTMLElement>(id: string): Found {
  return document.getElementById(id) as Found;
}

function blobOf(element: Element, type: string): string {
  const decoded = atob((element.textContent ?? "").trim());
  const bytes = new Uint8Array(decoded.length);
  for (let index = 0; index < decoded.length; index++) bytes[index] = decoded.charCodeAt(index);
  return URL.createObjectURL(new Blob([bytes], { type }));
}

const film = JSON.parse(find("film").textContent ?? "{}") as Film;
const frameLength = 1000 / film.fps;
const events: TimelineEvent[] = (() => {
  const merged: TimelineEvent[] = [];
  let seq = 0;
  film.scenes.forEach((scene, index) => {
    for (const [at, call, args] of scene.tape) {
      merged.push({
        at: scene.starts + Math.min(at, scene.length),
        order: seq++,
        scene: index,
        channel: "stage",
        call,
        args,
      });
    }
    if (scene.cassette) {
      for (const [at, kind, data] of scene.cassette) {
        merged.push({
          at: scene.starts + Math.min(at, scene.length),
          order: seq++,
          scene: index,
          channel: "cassette",
          kind,
          data,
        });
      }
    }
  });
  merged.sort((left, right) => {
    if (left.at !== right.at) return left.at - right.at;
    if (left.scene !== right.scene) return left.scene - right.scene;
    // At the exact same timestamp in a scene, run stage calls (e.g. placeApp) before cassette events (e.g. snapshot).
    if (left.channel !== right.channel) return left.channel === "stage" ? -1 : 1;
    return left.order - right.order;
  });
  return merged;
})();

const sound = new Audio(blobOf(find("soundtrack"), "audio/mp4"));
sound.preload = "auto";

const screen = find<HTMLDivElement>("screen");
const scaler = find<HTMLDivElement>("scaler");
const startButton = find<HTMLButtonElement>("start");
const veil = find<HTMLDivElement>("veil");
const toggleButton = find<HTMLButtonElement>("toggle");
const seekBar = find<HTMLInputElement>("seek");
const marks = find<HTMLDivElement>("marks");
const timeLabel = find<HTMLSpanElement>("time");
const fullscreenButton = find<HTMLButtonElement>("fullscreen");

let stage: Stage | null = null;
let position = 0;
let cursor = 0;
let playing = false;
let busy: Promise<void> = Promise.resolve();
let scrubbing = false;
let silent = false;
let silentFrom = 0;
let silentSince = 0;

function masterTime(): number {
  if (silent) return Math.min(silentFrom + (performance.now() - silentSince), film.length);
  return Math.min(sound.currentTime * 1000, film.length);
}

function masterEnded(): boolean {
  return silent ? masterTime() >= film.length : sound.ended;
}

function fitStage() {
  const scale = Math.min(screen.clientWidth / film.width, screen.clientHeight / film.height);
  scaler.style.width = `${film.width}px`;
  scaler.style.height = `${film.height}px`;
  scaler.style.transform = `scale(${scale}) translate(-50%, -50%)`;
}

function yieldToThePage(patient: boolean): Promise<void> {
  return new Promise((resolve) => {
    if (patient) {
      setTimeout(resolve, 4);
      return;
    }
    const channel = new MessageChannel();
    channel.port1.onmessage = () => resolve();
    channel.port2.postMessage(null);
  });
}

async function settle(built: Stage, pending: PromiseLike<unknown>) {
  let settled = false;
  const noteSettled = () => {
    settled = true;
  };
  pending.then(noteSettled, (thrown) => {
    console.error(thrown);
    noteSettled();
  });
  for (let turn = 0; !settled; turn++) {
    await yieldToThePage(turn > 20);
    if (!settled) built.view.moviefilmClock.step(0);
  }
}

function buildStage(): Promise<Stage> {
  return new Promise((resolve) => {
    const frame = document.createElement("iframe");
    frame.setAttribute("aria-hidden", "true");
    frame.tabIndex = -1;
    frame.addEventListener(
      "load",
      () => {
        const view = frame.contentWindow as StageWindow;
        for (const code of [film.clock, film.bundle]) {
          const script = view.document.createElement("script");
          script.textContent = code;
          view.document.body.append(script);
          if (code === film.clock) view.moviefilmClock.hold();
        }
        resolve({ frame, view, cassette: new CassettePlayer(film.assets) });
      },
      { once: true },
    );
    frame.srcdoc = blankStage;
    scaler.prepend(frame);
  });
}

async function apply(built: Stage, event: TimelineEvent, minCassetteScene: number) {
  if (event.channel === "cassette") {
    if (event.scene < minCassetteScene) return;
    if (built.cassette.scene() !== event.scene) {
      built.cassette.seat(built.view.document, event.scene);
    }
    built.cassette.apply(event.kind, event.data);
    return;
  }
  if (event.call === "key") {
    built.view.dispatchEvent(new Event("moviefilm:key"));
    return;
  }
  try {
    const answer = built.view.moviefilm[event.call](...event.args);
    if (seatingCalls.has(event.call) && event.scene >= minCassetteScene && film.scenes[event.scene]?.cassette) {
      built.cassette.seat(built.view.document, event.scene);
    } else if (event.call === "hideApp") {
      built.cassette.reset();
    }
    if (answer && typeof (answer as PromiseLike<unknown>).then === "function") await settle(built, answer as PromiseLike<unknown>);
  } catch (thrown) {
    console.error(thrown);
  }
}

async function advanceTo(built: Stage, target: number, longestStep: number, minCassetteScene = 0) {
  for (;;) {
    while (cursor < events.length && events[cursor].at <= position) {
      await apply(built, events[cursor], minCassetteScene);
      cursor++;
    }
    if (position >= target) return;
    const nextEvent = cursor < events.length ? events[cursor].at : Infinity;
    const upTo = Math.min(target, position + longestStep, nextEvent);
    const delta = upTo - position;
    built.view.moviefilmClock.step(delta);
    built.cassette.stepAnimations(delta);
    position = upTo;
  }
}

function sceneAt(time: number): number {
  for (let index = film.scenes.length - 1; index >= 0; index--) {
    if (time >= film.scenes[index].starts) return index;
  }
  return 0;
}

function clockText(time: number): string {
  const seconds = Math.floor(time / 1000);
  return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
}

function showTime(time: number) {
  timeLabel.textContent = `${clockText(time)} / ${clockText(film.length)}`;
}

function showProgress() {
  if (!scrubbing) {
    seekBar.value = String(film.length > 0 ? Math.round((position / film.length) * 1000) : 0);
    showTime(position);
  }
  toggleButton.toggleAttribute("data-playing", playing);
  document.body.dataset.position = String(Math.round(position));
  document.body.dataset.state = playing ? "playing" : "paused";
}

function queue(work: () => Promise<void>): Promise<void> {
  busy = busy.then(work).catch((thrown) => console.error(thrown));
  return busy;
}

async function moveTo(time: number) {
  const target = Math.min(Math.max(time, 0), film.length);
  veil.hidden = false;
  const leaving = stage;
  if (!stage || target < position) {
    stage = await buildStage();
    position = 0;
    cursor = 0;
  }
  const targetScene = sceneAt(target);
  const sceneStart = Math.min(film.scenes[targetScene]?.starts ?? 0, target);
  await advanceTo(stage, sceneStart, coarseStep, targetScene);
  await advanceTo(stage, target, frameLength, targetScene);
  if (leaving && leaving !== stage) leaving.frame.remove();
  if (!silent) sound.currentTime = target / 1000;
  veil.hidden = true;
  showProgress();
}

function seek(time: number): Promise<void> {
  const resume = playing;
  pause();
  return queue(async () => {
    await moveTo(time);
    if (resume && time < film.length) await startPlaying();
  });
}

async function startPlaying() {
  if (position >= film.length) await moveTo(0);
  startButton.hidden = true;
  if (!silent) {
    try {
      await sound.play();
    } catch (thrown) {
      if ((thrown as DOMException).name === "NotAllowedError") {
        startButton.hidden = false;
        return;
      }
      console.warn("moviefilm: this browser cannot play the soundtrack; playing without sound", thrown);
      silent = true;
    }
  }
  silentFrom = position;
  silentSince = performance.now();
  playing = true;
  showProgress();
  requestAnimationFrame(turn);
}

function play(): Promise<void> {
  return queue(async () => {
    if (!playing) await startPlaying();
  });
}

function pause() {
  if (!playing) return;
  playing = false;
  sound.pause();
  showProgress();
}

function toggle() {
  if (playing) pause();
  else play();
}

let turning = false;

async function turn() {
  if (!playing || turning || !stage) return;
  turning = true;
  const ended = masterEnded();
  const target = ended ? film.length : masterTime();
  if (target > position) await advanceTo(stage, target, Infinity, 0);
  turning = false;
  if (ended || position >= film.length) {
    playing = false;
    sound.pause();
  }
  showProgress();
  if (playing) requestAnimationFrame(turn);
}

sound.addEventListener("ended", () => {
  if (playing) turn();
});

function markScenes() {
  for (const scene of film.scenes.slice(1)) {
    const mark = document.createElement("i");
    mark.style.left = `${(scene.starts / film.length) * 100}%`;
    marks.append(mark);
  }
}

screen.addEventListener("click", toggle);
toggleButton.addEventListener("click", toggle);
seekBar.addEventListener("input", () => {
  scrubbing = true;
  showTime((Number(seekBar.value) / 1000) * film.length);
});
seekBar.addEventListener("change", () => {
  scrubbing = false;
  seek((Number(seekBar.value) / 1000) * film.length);
});
fullscreenButton.addEventListener("click", toggleFullscreen);

function toggleFullscreen() {
  if (document.fullscreenElement) document.exitFullscreen();
  else document.documentElement.requestFullscreen().catch(() => {});
}

document.addEventListener("keydown", (pressed) => {
  if (pressed.metaKey || pressed.ctrlKey || pressed.altKey) return;
  const onSeekBar = pressed.target === seekBar;
  if (pressed.key === " " || pressed.key === "k") {
    pressed.preventDefault();
    toggle();
  } else if (pressed.key === "ArrowLeft" && !onSeekBar) {
    pressed.preventDefault();
    seek(position - seekJump);
  } else if (pressed.key === "ArrowRight" && !onSeekBar) {
    pressed.preventDefault();
    seek(position + seekJump);
  } else if (pressed.key === "f") {
    toggleFullscreen();
  }
});

new ResizeObserver(fitStage).observe(screen);
fitStage();
markScenes();
Object.assign(window, { moviefilmPlayer: { play, pause, seek, settled: () => busy } });
queue(() => moveTo(0));
