type Position = { scene: number; sceneId?: string; beat: number; time: number };
type Beat = { at: number; caption: string; actions: number };
type Scene = { id: string; length: number; beats: Beat[] };
type Anchor = { name: string; scene: number; at: number };
type State = { status: string; note?: string; problem?: string; position: Position; scenes: Scene[]; anchors?: Anchor[]; clips?: string[] };
type Played = { kind: string; track?: string; state?: State; clip?: string; volume?: number; offset?: number; delay?: number; loop?: boolean; fade?: number; sounds?: Played[] };
type Started = { source: AudioBufferSourceNode; gain: GainNode; startAt: number };
type Bed = { source: AudioBufferSourceNode; gain: GainNode; ending: GainNode };

function find<T extends HTMLElement>(id: string): T {
  return document.getElementById(id) as T;
}

const audio = new AudioContext();
const buffers = new Map<string, Promise<AudioBuffer>>();
const sounding = new Set<AudioBufferSourceNode>();
const tracks = new Map<string, Promise<Bed | null>>();
const trackEpochs = new Map<string, number>();
let hushEpoch = 0;
let state: State | null = null;
let drawnTimeline = "";
let drawnAnchors = "";
let shownBeat = "";

function bufferOf(clip: string): Promise<AudioBuffer> {
  let buffer = buffers.get(clip);
  if (!buffer) {
    buffer = fetch(`/clip/${clip}`)
      .then((response) => {
        if (!response.ok) throw new Error(`clip ${clip}: ${response.status}`);
        return response.arrayBuffer();
      })
      .then((bytes) => audio.decodeAudioData(bytes))
      .catch((error) => {
        if (buffers.get(clip) === buffer) buffers.delete(clip);
        throw error;
      });
    buffers.set(clip, buffer);
  }
  return buffer;
}

async function startSource(played: Played, into: AudioNode = audio.destination, isStale?: () => boolean): Promise<Started | null> {
  if (!played.clip) return null;
  const epoch = hushEpoch;
  const due = audio.currentTime + (played.delay ?? 0);
  let buffer: AudioBuffer;
  try {
    buffer = await bufferOf(played.clip);
  } catch {
    return null;
  }
  if (epoch !== hushEpoch || isStale?.()) return null;
  const late = Math.max(audio.currentTime - due, 0);
  const offset = (played.offset ?? 0) + (played.loop ? 0 : late);
  if (!played.loop && offset >= buffer.duration) return null;
  const source = audio.createBufferSource();
  const gain = audio.createGain();
  const volume = played.volume ?? 1;
  source.buffer = buffer;
  source.loop = played.loop ?? false;
  gain.gain.value = played.fade ? 0 : volume;
  source.connect(gain).connect(into);
  source.addEventListener("ended", () => {
    sounding.delete(source);
    gain.disconnect();
  });
  sounding.add(source);
  const startAt = Math.max(due, audio.currentTime);
  source.start(startAt, offset);
  return { source, gain, startAt };
}

function stopTrack(running: Promise<Bed | null>) {
  void running.then((bed) => {
    if (!bed) return;
    try {
      bed.source.stop();
    } catch {}
    bed.gain.disconnect();
    bed.ending.disconnect();
    sounding.delete(bed.source);
  });
}

function hush() {
  hushEpoch++;
  for (const source of sounding) {
    try {
      source.stop();
    } catch {}
  }
  sounding.clear();
  for (const running of tracks.values()) stopTrack(running);
  tracks.clear();
}

async function startTrack(
  played: Played,
  trackName: string,
  trackEpoch: number,
  onEnded: () => void,
): Promise<Bed | null> {
  const ending = audio.createGain();
  ending.connect(audio.destination);
  const started = await startSource(played, ending, () => trackEpochs.get(trackName) !== trackEpoch);
  if (!started) {
    ending.disconnect();
    onEnded();
    return null;
  }
  const volume = played.volume ?? 1;
  if (played.fade) {
    started.gain.gain.setValueAtTime(0, started.startAt);
    started.gain.gain.linearRampToValueAtTime(volume, started.startAt + played.fade);
  }
  started.source.addEventListener("ended", () => {
    started.gain.disconnect();
    ending.disconnect();
    onEnded();
  });
  return { source: started.source, gain: started.gain, ending };
}

function endTrack(played: Played) {
  const trackName = played.track || "bed";
  const running = tracks.get(trackName);
  if (!running) return;
  const epoch = hushEpoch;
  const fadesFrom = audio.currentTime + (played.delay ?? 0);
  const silentAt = fadesFrom + (played.fade ?? 0);
  void running.then((ended) => {
    if (!ended || epoch !== hushEpoch || tracks.get(trackName) !== running) return;
    const now = audio.currentTime;
    const level = ended.ending.gain;
    const held = level.value;
    level.cancelScheduledValues(now);
    level.setValueAtTime(held, now);
    level.setValueAtTime(held, Math.max(fadesFrom, now));
    level.linearRampToValueAtTime(0, Math.max(silentAt, now));
    try {
      ended.source.stop(Math.max(silentAt, now));
    } catch {}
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
    case "bed": {
      const trackName = played.track || "bed";
      const previous = tracks.get(trackName);
      if (previous) stopTrack(previous);
      const nextEpoch = (trackEpochs.get(trackName) ?? 0) + 1;
      trackEpochs.set(trackName, nextEpoch);
      const running = startTrack(played, trackName, nextEpoch, () => {
        if (tracks.get(trackName) === running) tracks.delete(trackName);
      });
      tracks.set(trackName, running);
      break;
    }
    case "bedEnd":
      endTrack(played);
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

function drawAnchors(anchors: Anchor[]) {
  const box = find<HTMLDivElement>("anchors");
  box.replaceChildren();
  for (const anchor of anchors) {
    const chip = document.createElement("button");
    chip.type = "button";
    chip.className = "anchor";
    chip.textContent = `#${anchor.name} · ${clockOf(anchor.at)}`;
    chip.addEventListener("click", () => void sendJson("/goto", { at: anchor.name }));
    box.append(chip);
  }
}

function drawTimeline(scenes: Scene[]) {
  const timeline = find<HTMLOListElement>("timeline");
  timeline.replaceChildren();
  for (const [sceneNumber, scene] of scenes.entries()) {
    const row = document.createElement("li");
    const name = document.createElement("div");
    name.className = "scene-name";
    name.textContent = `${sceneNumber} · ${scene.id || "scene"} · ${clockOf(scene.length)}`;
    const beats = document.createElement("div");
    beats.className = "beats";
    for (const [beatNumber, beat] of scene.beats.entries()) {
      const chip = document.createElement("button");
      chip.type = "button";
      chip.className = "beat";
      chip.dataset.at = `${sceneNumber}.${beatNumber}`;
      const time = document.createElement("small");
      time.textContent = clockOf(beat.at);
      chip.append(time, beat.caption || (beat.actions ? `${beat.actions} actions` : "silence"));
      chip.title = beat.caption;
      chip.addEventListener("click", () => void sendJson("/goto", { at: `${sceneNumber}.${beatNumber}` }));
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

  const anchorsKey = JSON.stringify(next.anchors ?? []);
  if (anchorsKey !== drawnAnchors) {
    drawAnchors(next.anchors ?? []);
    drawnAnchors = anchorsKey;
  }
  const timeline = JSON.stringify(next.scenes);
  if (timeline !== drawnTimeline) {
    drawTimeline(next.scenes);
    drawnTimeline = timeline;
  }
  const current = `${next.position.scene}.${next.position.beat}`;
  for (const chip of document.querySelectorAll<HTMLElement>(".beat")) {
    if (chip.dataset.at === current) chip.dataset.current = "";
    else delete chip.dataset.current;
  }
  if (current !== shownBeat) {
    shownBeat = current;
    document.querySelector<HTMLElement>(".beat[data-current]")?.scrollIntoView({ block: "center", behavior: "smooth" });
  }
  for (const [sceneNumber, row] of Array.from(document.querySelectorAll<HTMLElement>("#timeline > li")).entries()) {
    if (sceneNumber === next.position.scene) row.dataset.current = "";
    else delete row.dataset.current;
  }
  const beat = next.scenes[next.position.scene]?.beats[next.position.beat];
  find<HTMLParagraphElement>("caption").textContent = beat?.caption ?? "";
  find<HTMLOutputElement>("where").textContent = next.scenes.length
    ? `scene ${next.position.scene + 1} of ${next.scenes.length} · beat ${next.position.beat + 1} of ${next.scenes[next.position.scene]?.beats.length ?? 0}`
    : "";

  for (const clip of next.clips ?? []) void bufferOf(clip).catch(() => {});
  if (next.status === "playing") void audio.resume();
  else void audio.suspend();
}

async function send(command: string) {
  await fetch(command, { method: "POST" });
}

async function sendJson(command: string, payload: unknown) {
  await fetch(command, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
}

function togglePlay() {
  void audio.resume();
  void send(state?.status === "playing" ? "/pause" : "/play");
}

function step(by: number) {
  if (!state) return;
  const flat: string[] = [];
  for (const [sceneNumber, scene] of state.scenes.entries()) {
    for (const beatNumber of scene.beats.keys()) flat.push(`${sceneNumber}.${beatNumber}`);
  }
  const here = flat.indexOf(`${state.position.scene}.${state.position.beat}`);
  const there = flat[Math.min(Math.max(here + by, 0), flat.length - 1)];
  if (there) void sendJson("/goto", { at: there });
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
find<HTMLButtonElement>("restart").addEventListener("click", () => void sendJson("/goto", { at: "start" }));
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
