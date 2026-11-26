type Timer = { id: number; run: () => void; due: number; every: number | null };
type FrameCallback = (time: number) => void;
type DateMaker = new (...given: unknown[]) => Date;

const liveStepsPerSecond = 60;
const shortestTimer = 1;
const patientReads = 10_000;
const impatientStep = 0.1;

function startPageClock() {
  if ("moviefilmClock" in window) return;
  const native = {
    now: performance.now.bind(performance),
    setInterval: window.setInterval.bind(window),
    clearInterval: window.clearInterval.bind(window),
    Date,
  };
  const dateOrigin = native.Date.now() - native.now();
  let now = native.now();
  let readsSinceStep = 0;

  function read(): number {
    readsSinceStep += 1;
    if (readsSinceStep > patientReads) now += impatientStep;
    return now;
  }

  function attempt(run: () => void) {
    try {
      run();
    } catch (thrown) {
      reportError(thrown);
    }
  }

  const timers = new Map<number, Timer>();
  let lastTimer = 0;

  function addTimer(handler: TimerHandler, delay: number | undefined, given: unknown[], repeats: boolean): number {
    const wait = Math.max(shortestTimer, Number(delay) || 0);
    const run = typeof handler === "function" ? () => handler(...given) : () => (0, eval)(String(handler));
    lastTimer += 1;
    timers.set(lastTimer, { id: lastTimer, run, due: now + wait, every: repeats ? wait : null });
    return lastTimer;
  }

  function earliestTimerDueBy(until: number): Timer | null {
    let earliest: Timer | null = null;
    for (const timer of timers.values()) {
      if (timer.due <= until && (earliest === null || timer.due < earliest.due)) earliest = timer;
    }
    return earliest;
  }

  function runTimersDueBy(until: number) {
    for (let timer = earliestTimerDueBy(until); timer !== null; timer = earliestTimerDueBy(until)) {
      now = Math.max(now, timer.due);
      if (timer.every === null) timers.delete(timer.id);
      else timer.due += timer.every;
      attempt(timer.run);
    }
  }

  let awaitingFrame = new Map<number, FrameCallback>();
  let inFrame = new Map<number, FrameCallback>();
  let lastFrameCallback = 0;

  function runFrameCallbacks() {
    inFrame = awaitingFrame;
    awaitingFrame = new Map();
    for (const callback of inFrame.values()) attempt(() => callback(now));
  }

  const steppedAnimations = new Set<Animation>();

  function takeOverNewAnimations() {
    for (const animation of document.getAnimations()) {
      if (steppedAnimations.has(animation) || animation.playState !== "running" || animation.timeline !== document.timeline) continue;
      animation.pause();
      animation.currentTime = 0;
      steppedAnimations.add(animation);
    }
  }

  function moveAnimation(animation: Animation, by: number) {
    if (animation.playState === "idle" || animation.playState === "finished") {
      steppedAnimations.delete(animation);
      return;
    }
    const end = Number(animation.effect?.getComputedTiming().endTime ?? Infinity);
    const next = Number(animation.currentTime ?? 0) + by * animation.playbackRate;
    const isOver = animation.playbackRate < 0 ? next <= 0 : next >= end;
    if (isOver) {
      steppedAnimations.delete(animation);
      animation.finish();
      return;
    }
    animation.pause();
    animation.currentTime = next;
  }

  function step(by: number) {
    readsSinceStep = 0;
    takeOverNewAnimations();
    const moving = [...steppedAnimations];
    const until = now + by;
    runTimersDueBy(until);
    now = Math.max(now, until);
    for (const animation of moving) attempt(() => moveAnimation(animation, by));
    runFrameCallbacks();
    takeOverNewAnimations();
  }

  let liveStepper = 0;
  let liveSteppedAt = 0;
  let held = false;

  function live() {
    held = false;
    if (liveStepper !== 0) return;
    liveSteppedAt = native.now();
    liveStepper = native.setInterval(() => {
      const at = native.now();
      step(at - liveSteppedAt);
      liveSteppedAt = at;
    }, 1000 / liveStepsPerSecond);
  }

  function finishAnimations() {
    for (const animation of document.getAnimations()) {
      const end = Number(animation.effect?.getComputedTiming().endTime ?? Infinity);
      if (Number.isFinite(end)) {
        steppedAnimations.delete(animation);
        attempt(() => animation.finish());
      }
    }
  }

  function hold() {
    held = true;
    native.clearInterval(liveStepper);
    liveStepper = 0;
  }

  function PageDate(this: unknown, ...given: unknown[]) {
    const NativeDate = native.Date as unknown as DateMaker;
    if (!new.target) return new NativeDate(dateOrigin + read()).toString();
    return Reflect.construct(NativeDate, given.length === 0 ? [dateOrigin + read()] : given, new.target);
  }
  PageDate.prototype = native.Date.prototype;
  Object.assign(PageDate, { now: () => Math.floor(dateOrigin + read()), parse: native.Date.parse, UTC: native.Date.UTC });

  performance.now = read;
  Object.assign(window, {
    Date: PageDate,
    setTimeout: (handler: TimerHandler, delay?: number, ...given: unknown[]) => addTimer(handler, delay, given, false),
    setInterval: (handler: TimerHandler, delay?: number, ...given: unknown[]) => addTimer(handler, delay, given, true),
    clearTimeout: (id?: number) => {
      timers.delete(id ?? 0);
    },
    clearInterval: (id?: number) => {
      timers.delete(id ?? 0);
    },
    requestAnimationFrame: (callback: FrameCallback) => {
      lastFrameCallback += 1;
      awaitingFrame.set(lastFrameCallback, callback);
      return lastFrameCallback;
    },
    cancelAnimationFrame: (id: number) => {
      awaitingFrame.delete(id);
      inFrame.delete(id);
    },
    moviefilmClock: {
      hold,
      isHeld() {
        return held;
      },
      takeOverAnimations: takeOverNewAnimations,
      step(by: number) {
        step(by);
      },
      stepHeld(by: number) {
        if (!held) return;
        step(by);
      },
      finishAnimations,
      live,
    },
  });
  try {
    const topClock =
      window.top && window.top !== window
        ? (window.top as unknown as { moviefilmClock?: { isHeld?: () => boolean } }).moviefilmClock
        : undefined;
    if (topClock?.isHeld?.()) hold();
    else live();
  } catch {
    live();
  }
}

startPageClock();
