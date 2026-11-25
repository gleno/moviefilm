package script

import (
	"strings"
	"testing"
)

func TestAScriptThatBreaksARuleIsRefusedWithItsPlace(test *testing.T) {
	for _, broken := range []struct {
		rule        string
		old, new    string
		expectError string
	}{
		{
			rule:        "legacy screens key is refused",
			old:         "  scenes:",
			new:         "  screens:",
			expectError: `moviefilm.screens: unknown key`,
		},
		{
			rule:        "legacy output key is refused",
			old:         "  fps: 30",
			new:         "  output: out/film.mp4\n  fps: 30",
			expectError: `moviefilm.output: unknown key`,
		},
		{
			rule:        "at most one voice is the default",
			old:         "bob: {provider: elevenlabs, model: eleven_v4, id: def, language: et}",
			new:         "bob: {provider: elevenlabs, model: eleven_v4, id: def, default: true}",
			expectError: `voices: bob and mascot are both the default`,
		},
		{
			rule:        "a scene id cannot be numeric or contain a dot",
			old:         "- id: intro",
			new:         "- id: 1.intro",
			expectError: `moviefilm.scenes[0].id:`,
		},
		{
			rule:        "a scene id cannot be reserved",
			old:         "- id: intro",
			new:         "- id: here",
			expectError: `moviefilm.scenes[0].id: "here" is a reserved name`,
		},
		{
			rule:        "anchor shares unique namespace with scene ids",
			old:         "- anchor: after-type",
			new:         "- anchor: intro",
			expectError: `duplicate identifier "intro"`,
		},
		{
			rule:        "anchor cannot appear inside parallel",
			old:         `- click: "[data-testid=idea-input]"`,
			new:         `- anchor: inner`,
			expectError: `an anchor cannot be inside parallel`,
		},
		{
			rule:        "a scene has at most one browser layer",
			old:         `in: "frame #viewport"`,
			new:         "in: \"frame #viewport\"\n        - name: second\n          browser: {url: \"http://localhost:8080\"}",
			expectError: `moviefilm.scenes[1].layers: a scene declares at most one browser layer`,
		},
		{
			rule:        "a new browser layer requires url",
			old:         `browser: {url: "${{ config.idea }}", ready: "[data-testid=board]"}`,
			new:         `browser: {ready: "[data-testid=board]"}`,
			expectError: `moviefilm.scenes[1].layers[1].browser: url is missing`,
		},
		{
			rule:        "keep requires layer from previous scene",
			old:         `- keep: frame`,
			new:         `- keep: nonexistent`,
			expectError: `moviefilm.scenes[2].layers[0].keep: no layer named "nonexistent" in the previous scene`,
		},
		{
			rule:        "hidden layer missing required arg on reveal fails",
			old:         `- layer: {name: callout, show: true, args: {text: Three clarifying questions}}`,
			new:         `- layer: {name: callout, show: true}`,
			expectError: `text is missing`,
		},
		{
			rule:        "step with two verbs is refused",
			old:         "- wait: 2s",
			new:         "- wait: 2s\n          say: oops",
			expectError: `declares say and wait; it declares exactly one`,
		},
		{
			rule:        "browser step in template-only scene is refused",
			old:         `- say: "This is what it does."`,
			new:         `- click: "#go"`,
			expectError: `click needs a browser layer in this scene`,
		},
		{
			rule:        "parallel rejects two speaking branches",
			old:         `- layer: {name: pointer, show: true, at: "app [data-testid=idea-input]"}`,
			new:         `- say: "Two voices at once"`,
			expectError: `at most one branch in parallel may speak`,
		},
		{
			rule:        "parallel rejects two branches updating the same layer",
			old:         `- say: "The official types the idea <bang> in plain words."`,
			new:         `- layer: {name: pointer, show: false}`,
			expectError: `layer "pointer" is also updated by branch 0`,
		},
		{
			rule:        "type aloud requires parallel sibling say and first duration step",
			old:         `- type: "We extend parental leave."`,
			new:         `- type: {text: "We extend parental leave.", aloud: true}`,
			expectError: `type aloud must be the first duration-bearing step of its branch`,
		},
		{
			rule:        "film audio cannot be false",
			old:         `bed: {sound: music, volume: 0.5, fade: {in: 300ms, out: 1s}}`,
			new:         `bed: false`,
			expectError: `moviefilm.audio.bed: film audio cannot be false`,
		},
		{
			rule:        "exit cue cannot loop",
			old:         `riser: {sound: swell, volume: 0.6, end: exit}`,
			new:         `riser: {sound: music, volume: 0.6, end: exit}`,
			expectError: `an exit cue cannot loop`,
		},
		{
			rule:        "dissolve transition requires duration",
			old:         `transition: {kind: dissolve, duration: 500ms}`,
			new:         `transition: {kind: dissolve}`,
			expectError: `duration is missing`,
		},
		{
			rule:        "unknown key inside step is caught",
			old:         `- wait: 2s`,
			new:         `- wiat: 2s`,
			expectError: `unknown key`,
		},
	} {
		test.Run(broken.rule, func(test *testing.T) {
			if !strings.Contains(minimalScript, broken.old) {
				test.Fatalf("test fixture does not contain %q", broken.old)
			}
			edited := strings.Replace(minimalScript, broken.old, broken.new, 1)
			_, err := loadScript(test, edited)
			if err == nil {
				test.Fatalf("expected error containing %q, got nil", broken.expectError)
			}
			if !strings.Contains(err.Error(), broken.expectError) {
				test.Fatalf("error = %q, want substring %q", err.Error(), broken.expectError)
			}
		})
	}
}

func TestTypeAloudAsFirstDurationStepInParallelIsAccepted(test *testing.T) {
	edited := strings.Replace(minimalScript,
		`- layer: {name: pointer, show: true, at: "app [data-testid=idea-input]"}
                - play: bang:0.4
                - click: "[data-testid=idea-input]"
                - type: "We extend parental leave."`,
		`- layer: {name: pointer, show: true, at: "app [data-testid=idea-input]"}
                - play: bang:0.4
                - type: {text: "We extend parental leave.", aloud: true, sound: bang:0.2}`,
		1,
	)
	mustLoadScript(test, edited)
}

func TestPerScenePointerOverrideValidates(test *testing.T) {
	edited := strings.Replace(minimalScript,
		`- name: frame`,
		"- name: pointer\n          template: hand\n          show: false\n        - name: frame",
		1,
	)
	mustLoadScript(test, edited)
}
