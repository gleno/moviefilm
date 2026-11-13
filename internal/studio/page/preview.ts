type Position = { screen: number; beat: number };
type Beat = { at: number; caption: string; actions: number };
type Screen = { kind: string; name: string; length: number; beats: Beat[] };
type State = { status: string; note?: string; problem?: string; position: Position; screens: Screen[]; clips?: string[] };
type Played = { kind: string; state?: State; clip?: string; volume?: number; offset?: number; delay?: number; loop?: boolean; fade?: number; sounds?: Played[] };
type Started = { source: AudioBufferSourceNode; gain: GainNode };
type Bed = { source: AudioBufferSourceNode; ending: GainNode };

function find<T extends HTMLElement>(id: string): T {
  return document.getElementById(id) as T;
}

const audio = new AudioContext();
const buffers = new Map<string, Promise<AudioBuffer>>();
const sounding = new Set<AudioBufferSourceNode>();
let bed: Promise<Bed | null> = Promise.resolve(null);
let state: State | null = null;
let drawnTimeline = "";
let shownBeat = "";

function bufferOf(clip: string): Promise<AudioBuffer> {
  let buffer = buffers.get(clip);
  if (!buffer) {
    buffer = fetch(`/clip/${clip}`)
      .then((response) => response.arrayBuffer())
      .then((bytes) => audio.decodeAudioData(bytes));
    buffers.set(clip, buffer);
  }
  return buffer;
}

async function startSource(played: Played, into: AudioNode = audio.destination): Promise<Started | null> {
  if (!played.clip) return null;
  const due = audio.currentTime + (played.delay ?? 0);
  const buffer = await bufferOf(played.clip);
  const late = Math.max(audio.currentTime - due, 0);
  const offset = (played.offset ?? 0) + (played.loop ? 0 : late);
  if (!played.loop && offset >= buffer.duration) return null;
  const source = audio.createBufferSource();
  const gain = audio.createGain();
  source.buffer = buffer;
  source.loop = played.loop ?? false;
  gain.gain.value = played.volume ?? 1;
  source.connect(gain).connect(into);
  source.addEventListener("ended", () => sounding.delete(source));
  sounding.add(source);
  source.start(Math.max(due, audio.currentTime), offset);
  return { source, gain };
}

function hush() {
  for (const source of sounding) source.stop();
  sounding.clear();
  bed = Promise.resolve(null);
}

async function startBed(played: Played): Promise<Bed | null> {
  const ending = audio.createGain();
  ending.connect(audio.destination);
  const started = await startSource(played, ending);
  if (!started) return null;
  const volume = played.volume ?? 1;
  if (played.fade) {
    started.gain.gain.setValueAtTime(0, audio.currentTime);
    started.gain.gain.linearRampToValueAtTime(volume, audio.currentTime + played.fade);
  }
  return { source: started.source, ending };
}

function endBed(played: Played) {
  const fadesFrom = audio.currentTime + (played.delay ?? 0);
  const silentAt = fadesFrom + (played.fade ?? 0);
  void bed.then((ended) => {
    if (!ended) return;
    const level = ended.ending.gain;
    const held = level.value;
    level.cancelScheduledValues(audio.currentTime);
    level.setValueAtTime(held, audio.currentTime);
    level.setValueAtTime(held, Math.max(fadesFrom, audio.currentTime));
    level.linearRampToValueAtTime(0, Math.max(silentAt, audio.currentTime));
    ended.source.stop(Math.max(silentAt, audio.currentTime));
  });
}

function hear(played: Played) {
  switch (played.kind) {
    case "voice":
      void startSource(played);
      for (const sound of played.sounds ?? []) void startSource(sound);
      break;
    case "sound":
      void startSource(played);
      break;
    case "bed":
      bed = startBed(played);
      break;
    case "bedEnd":
      endBed(played);
      break;
    case "hush":
      hush();
      break;
  }
}

function clockOf(seconds: number): string {
  const whole = Math.floor(seconds);
  return `${Math.floor(whole / 60)}:${String(whole % 60).padStart(2, "0")}`;
}

function drawTimeline(screens: Screen[]) {
  const timeline = find<HTMLOListElement>("timeline");
  timeline.replaceChildren();
  for (const [screenNumber, screen] of screens.entries()) {
    const row = document.createElement("li");
    const name = document.createElement("div");
    name.className = "screen-name";
    name.textContent = `${screenNumber} · ${screen.kind === "template" ? screen.name : "browser"} · ${clockOf(screen.length)}`;
    const beats = document.createElement("div");
    beats.className = "beats";
    for (const [beatNumber, beat] of screen.beats.entries()) {
      const chip = document.createElement("button");
      chip.type = "button";
      chip.className = "beat";
      chip.dataset.at = `${screenNumber}.${beatNumber}`;
      const time = document.createElement("small");
      time.textContent = clockOf(beat.at);
      chip.append(time, beat.caption || (beat.actions ? `${beat.actions} actions` : "silence"));
      chip.title = beat.caption;
      chip.addEventListener("click", () => void send(`/goto?at=${screenNumber}.${beatNumber}`));
      beats.append(chip);
    }
    row.append(name, beats);
    timeline.append(row);
  }
}

function draw(next: State) {
  state = next;
  const status = find<HTMLSpanElement>("status");
  status.textContent = next.status;
  status.dataset.status = next.status;
  find<HTMLDivElement>("veil").hidden = next.status !== "loading";
  find<HTMLParagraphElement>("note").textContent = next.note ?? "";
  const problem = find<HTMLPreElement>("problem");
  problem.hidden = !next.problem;
  problem.textContent = next.problem ?? "";
  find<HTMLButtonElement>("play").textContent = next.status === "playing" ? "Pause" : "Play";

  const timeline = JSON.stringify(next.screens);
  if (timeline !== drawnTimeline) {
    drawTimeline(next.screens);
    drawnTimeline = timeline;
  }
  const current = `${next.position.screen}.${next.position.beat}`;
  for (const chip of document.querySelectorAll<HTMLElement>(".beat")) {
    if (chip.dataset.at === current) chip.dataset.current = "";
    else delete chip.dataset.current;
  }
  if (current !== shownBeat) {
    shownBeat = current;
    document.querySelector<HTMLElement>(".beat[data-current]")?.scrollIntoView({ block: "center", behavior: "smooth" });
  }
  for (const [screenNumber, row] of Array.from(document.querySelectorAll<HTMLElement>("#timeline > li")).entries()) {
    if (screenNumber === next.position.screen) row.dataset.current = "";
    else delete row.dataset.current;
  }
  const beat = next.screens[next.position.screen]?.beats[next.position.beat];
  find<HTMLParagraphElement>("caption").textContent = beat?.caption ?? "";
  find<HTMLOutputElement>("where").textContent = next.screens.length
    ? `screen ${next.position.screen + 1} of ${next.screens.length} · beat ${next.position.beat + 1} of ${next.screens[next.position.screen]?.beats.length ?? 0}`
    : "";

  for (const clip of next.clips ?? []) void bufferOf(clip);
  if (next.status === "playing") void audio.resume();
  else void audio.suspend();
}

async function send(command: string) {
  await fetch(command, { method: "POST" });
}

function togglePlay() {
  void audio.resume();
  void send(state?.status === "playing" ? "/pause" : "/play");
}

function step(by: number) {
  if (!state) return;
  const flat: string[] = [];
  for (const [screenNumber, screen] of state.screens.entries()) {
    for (const beatNumber of screen.beats.keys()) flat.push(`${screenNumber}.${beatNumber}`);
  }
  const here = flat.indexOf(`${state.position.screen}.${state.position.beat}`);
  const there = flat[Math.min(Math.max(here + by, 0), flat.length - 1)];
  if (there) void send(`/goto?at=${there}`);
}

function pause(milliseconds: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, milliseconds));
}

async function watchThePicture() {
  const picture = find<HTMLCanvasElement>("picture");
  const drawing = picture.getContext("2d")!;
  let seen = 0;
  for (;;) {
    try {
      const response = await fetch(`/frame?after=${seen}`);
      const frame = await createImageBitmap(await response.blob());
      seen = Number(response.headers.get("X-Frame"));
      if (picture.width !== frame.width || picture.height !== frame.height) {
        picture.width = frame.width;
        picture.height = frame.height;
      }
      drawing.drawImage(frame, 0, 0);
      frame.close();
    } catch {
      seen = 0;
      await pause(1000);
    }
  }
}

void watchThePicture();
find<HTMLButtonElement>("play").addEventListener("click", togglePlay);
find<HTMLButtonElement>("restart").addEventListener("click", () => void send("/goto?at=0.0"));
find<HTMLButtonElement>("reload").addEventListener("click", () => void send("/reload"));
document.addEventListener("keydown", (pressed) => {
  if (pressed.target instanceof HTMLButtonElement && pressed.key === " ") return;
  if (pressed.key === " ") {
    pressed.preventDefault();
    togglePlay();
  }
  if (pressed.key === "ArrowRight") step(1);
  if (pressed.key === "ArrowLeft") step(-1);
});

const events = new EventSource("/events");
events.addEventListener("message", (message) => {
  const played = JSON.parse(message.data) as Played;
  if (played.kind === "state" && played.state) draw(played.state);
  else hear(played);
});
events.addEventListener("error", () => {
  find<HTMLSpanElement>("status").textContent = "disconnected";
});
