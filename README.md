# moviefilm

```sh
moviefilm check script.jaml
moviefilm preview script.jaml
moviefilm control script.jaml
moviefilm take script.jaml
moviefilm film --rehearse script.jaml
moviefilm film script.jaml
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
    ready: ${ (stdout, stderr) => stdout.includes("ready in") }   # both build up; asked again on each new output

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

moviefilm:
  output: out/film.mp4
  size: {width: 1920, height: 1080}
  fps: 30
  captions: {burn: true, file: true}
  screens:
    - template:
        name: slide
        args: {title: Hello}
        background: {sound: music, volume: 0.5, fade: {in: 300ms, out: 300ms}}
        steps:
          - say: "[excited] Hello, and welcome!"
            voice: bob
            linger: 2s
            state: title
          - say: "This is what it does."
            args: {subtitle: A mirror for ideas}
            state: detail

    - browser:
        start: ${config.idea}
        frame:
          template: {name: window, args: {title: Hello}}
          selector: "#viewport"
        ready: "[data-testid=board]"
        background:
          sound: music
          volume: 0.5
        steps:
          - say: "The official types the idea <bang:0.5> in plain words."
            actions:
              - pointer: {visible: true, selector: "[data-testid=idea-input]"}
              - emit: {event: click, selector: "[data-testid=idea-input]"}
                sound: bang:0.3                   # starts when the click starts
              - emit: {event: type, text: "We extend parental leave by three months."}
              - emit: {event: key, key: Enter}
          - say: "The tool turns it <bang:0.5:wait> into a hypothesis."   # the voice stops for the sound
            linger: 2s
            actions:
              - pointer: {visible: true, selector: "[data-testid=box-objective]"}
              - wait: 5s
              - wait: {duration: 2s, ready: "[data-testid=box-objective]"}
              - pointer: {visible: false}
              - navigate: ${config.base + "/ideas"}
          - inlay:
              selector: "[data-testid=box-objective]"
              size: {width: 420, height: 160}
              position:
                popover: {side: above}
              template:
                name: callout
                args: {text: Three clarifying questions}
                steps:
                  - say: "It asks at least three questions of substance."
```
