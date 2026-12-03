# moviefilm

```sh
moviefilm check script.jaml
moviefilm shot --at demo_callout script.jaml
moviefilm shot --only demo_callout..demo_end --every 500ms script.jaml
moviefilm shot --template callout --size 380x84 --args '{"text":"Hello"}' script.jaml
moviefilm film --only demo_callout..demo_end --draft script.jaml
moviefilm film --rehearse -o out/film.mp4 script.jaml
moviefilm film -o out/film.mp4 script.jaml
moviefilm film --html script.jaml                  # writes script.html only: one file to share
moviefilm film -o out/film.html script.jaml        # .html output implies HTML-only mode
moviefilm studio --open script.jaml
```

## The Script

```yaml
config:                                   # free globals, read as ${config.key}
  base: http://localhost:8080
  idea: "${{ config.base }}/idea/new"

setup:                                    # run in order before filming
  - cmd: go run ./cmd/server
    env: {PORT: "8080"}
    serve: true                           # stays up; if it exits, filming stops; killed in reverse order of start
    ready: "listening on"                 # text found in stdout or stderr
  - cmd: npm run dev
    serve: true
    ready: ${ (stdout, stderr) => stdout.includes("ready in") }

voices:                                   # at most one default
  mascot: {provider: elevenlabs, model: eleven_v4, id: "...", default: true}
  bob:    {provider: elevenlabs, model: eleven_v4, id: "..."}

sounds:                                   # made from a description; made again only when its declaration changes
  bang:
    description: a short wooden knock
    duration: 1s
  music:
    description: calm acoustic guitar, slow, no drums
    duration: 10s
    loop: true                            # made to repeat without a seam
  sting:
    description: rising shimmer
    duration: 1500ms

templates:
  slide:
    jsx: mfs/slide.tsx                    # relative to the script
    args:
      title: string
      subtitle: string?
    states: [title, detail]               # the first one starts
    libraries: [three@0.170.0]
  callout:
    jsx: mfs/callout.tsx
    args: {text: string}
  window:
    jsx: mfs/window.tsx
    args:
      title: string?
  hand:
    jsx: mfs/hand.tsx                     # custom pointer override ({ args, state, at, over })

moviefilm:
  size: {width: 1920, height: 1080}
  fps: 30
  captions: {burn: true, file: true}      # optional template: <name> overrides built-in caption renderer
  overlays:                               # persistent across scenes; pointer overrides the built-in cursor
    - name: pointer
      template: hand
      show: false
  audio:                                  # named concurrent tracks inherited by every scene
    bed: {sound: music, volume: 0.3, fade: {in: 300ms, out: 1s}}
  scenes:
    - id: intro
      layers:                             # ordered bottom-to-top
        - name: slide
          template: slide
          args: {title: Hello}
          state: title
      steps:
        - say: {text: "[excited] Hello, and welcome!", voice: bob}
        - wait: 2s
        - anchor: detail
        - layer: {name: slide, state: detail, args: {subtitle: A mirror for ideas}}
        - say: "This is what it does."

    - id: demo
      transition: {kind: dissolve, duration: 400ms}   # cut (default), dissolve, wipe, slide, or {template, duration}
      audio:
        swell: {sound: sting, volume: 0.7, end: exit} # ends right when the scene exits; <track>: false mutes inherited tracks
      layers:
        - name: frame
          template: window
          args: {title: Hello}
        - name: app
          browser:
            url: ${config.idea}
            ready: "[data-testid=board]"
          in: "frame #viewport"
        - name: note
          template: callout
          show: false
          args: {text: Three clarifying questions}
          place: {size: {width: 420, height: 160}, popover: {of: "app [data-testid=box-objective]", side: above}}
      steps:
        - parallel:
            - say: "The official types the idea <bang:0.5> in plain words."
            - steps:
                - layer: {name: pointer, show: true, at: "app [data-testid=idea-input]"}
                - click: "[data-testid=idea-input]"
                - play: bang:0.3
                - type: "We extend parental leave by three months."
                - key: Enter
        - anchor: objective
        - parallel:
            - steps:                              # speaking branch may have multiple says, waits, and <@name> cues
                - say: "The tool turns it <bang:0.5:wait> into a <@box> hypothesis."
                - wait: 300ms
                - say: "It asks at least <@note> three questions of substance."
            - steps:
                - wait: {cue: box}                # blocks until <@box> in this parallel block
                - layer: {name: pointer, at: "app [data-testid=box-objective]", until: note} # over = time until <@note>
                - layer: {name: pointer, show: false}
            - steps:
                - wait: {cue: note}
                - layer: {name: note, show: true}
        - wait: 2s
```

## Speech Cues

Inside a `parallel` block, place `<@name>` cue markers in `say` text to synchronize sibling branches with speech alignment (`Spoken.CharacterStarts`). Cue markers are stripped before TTS synthesis and captions, scoped to their enclosing `parallel` block, and re-timed automatically when narration is re-voiced or rehearsed.

- `wait: {cue: <name>}` blocks a sibling branch until `<@name>` fires (mutually exclusive with `duration`; may combine with `ready`).
- `layer: {..., until: <name>}` sets `over` automatically to the time remaining until `<@name>` (mutually exclusive with `over`).
- A speaking branch inside `parallel` may contain multiple `say` steps, `wait` steps, `<sound:wait>` splits, and instant steps while sibling branches run concurrently across the full block.
- Known-duration sibling steps that overrun a cue fail at plan time; after a dynamic `ready` wait, runtime overruns clamp to `0` and emit a `cue-overrun` warning diagnostic (failing under `--strict`).

## HTML Player

`moviefilm film --html script.jaml` (or `-o out/film.html`) writes a single self-contained HTML file without encoding an MP4 (`script.jaml` -> `script.html`). Open it from disk or send it to someone: it needs no server and no network.

- The stage plays live: the script's templates, captions, pointer and transitions are replayed from a tape of the shoot.
- Each scene's `browser` layer is captured into a **DOM cassette**: initial DOM snapshots, timed DOM/CSSOM mutations, form values, scrolls, focus/hover states, and mid-scene navigations, with stylesheets, fonts, images, and SVGs captured from Chromium's network layer into a deduplicated asset pool. It replays as crisp, inert HTML inside `#moviefilm-app` under the live overlay layers — no video cassettes and no captured app JavaScript run at playback.
- The film's mixed soundtrack is baked in as base64 `.m4a` (audio-only ffmpeg mix).
- Controls: play/pause, seek bar with scene marks, time, fullscreen; Space / K, Left / Right (5s), F.
- Assets a template fetches over the network at run time are not inlined; import them so the bundle carries them.
