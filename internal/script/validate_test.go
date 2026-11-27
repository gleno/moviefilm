package script

import (
	"os"
	"path/filepath"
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

func TestParallelRejectsNestingAndSameBranchSayForTypeAloud(test *testing.T) {
	nested := strings.Replace(minimalScript,
		`- key: Enter`,
		"- parallel:\n                    - wait: 100ms",
		1,
	)
	if _, err := loadScript(test, nested); err == nil || !strings.Contains(err.Error(), "nested") {
		test.Fatalf("nested parallel error = %v, want nested parallel error", err)
	}

	sameBranch := strings.Replace(minimalScript,
		`- parallel:
            - say: "The official types the idea <bang> in plain words."
            - steps:
                - layer: {name: pointer, show: true, at: "app [data-testid=idea-input]"}
                - play: bang:0.4
                - click: "[data-testid=idea-input]"
                - type: "We extend parental leave."
                - key: Enter`,
		`- parallel:
            - steps:
                - type: {text: "We extend parental leave.", aloud: true}
                - say: "The official types the idea in plain words."
            - wait: 1s`,
		1,
	)
	if _, err := loadScript(test, sameBranch); err == nil || !strings.Contains(err.Error(), "sibling say") {
		test.Fatalf("same-branch type aloud error = %v, want sibling say error", err)
	}
}

func TestCrossSceneHiddenArgsAndOverlayStatePropagateAcrossScenes(test *testing.T) {
	keepAfterHiddenArg := strings.Replace(minimalScript,
		`- layer: {name: callout, show: true, args: {text: Three clarifying questions}}`,
		`- layer: {name: callout, args: {text: Three clarifying questions}}`,
		1,
	)
	keepAfterHiddenArg = strings.Replace(keepAfterHiddenArg,
		`- keep: frame`,
		"- keep: frame\n        - keep: callout\n          show: true",
		1,
	)
	mustLoadScript(test, keepAfterHiddenArg)

	keepAfterReveal := strings.Replace(minimalScript,
		`- keep: frame`,
		"- keep: frame\n        - keep: callout",
		1,
	)
	keepAfterReveal = strings.Replace(keepAfterReveal,
		`- scroll: "[data-testid=done]"`,
		"- layer: {name: callout, show: true}\n        - scroll: \"[data-testid=done]\"",
		1,
	)
	mustLoadScript(test, keepAfterReveal)

	overlayAcrossScenes := strings.Replace(minimalScript,
		"      show: false",
		"      show: false\n    - name: badge\n      template: callout\n      show: false",
		1,
	)
	overlayAcrossScenes = strings.Replace(overlayAcrossScenes,
		`- wait: 2s`,
		"- layer: {name: badge, args: {text: Live}}\n        - wait: 2s",
		1,
	)
	overlayAcrossScenes = strings.Replace(overlayAcrossScenes,
		`- scroll: "[data-testid=done]"`,
		"- layer: {name: badge, show: true}\n        - scroll: \"[data-testid=done]\"",
		1,
	)
	mustLoadScript(test, overlayAcrossScenes)

	overlayStillMissingArgs := strings.Replace(minimalScript,
		"      show: false",
		"      show: false\n    - name: badge\n      template: callout\n      show: false",
		1,
	)
	overlayStillMissingArgs = strings.Replace(overlayStillMissingArgs,
		`- scroll: "[data-testid=done]"`,
		"- layer: {name: badge, show: true}\n        - scroll: \"[data-testid=done]\"",
		1,
	)
	if _, err := loadScript(test, overlayStillMissingArgs); err == nil || !strings.Contains(err.Error(), "text is missing") {
		test.Fatalf("overlay missing required args error = %v, want text is missing", err)
	}

	hiddenBeforeKeepIn := strings.Replace(minimalScript,
		`- wait: 2s
        - anchor: callout-in`,
		"- layer: {name: frame, show: false}\n        - wait: 2s\n        - anchor: callout-in",
		1,
	)
	hiddenBeforeKeepIn = strings.Replace(hiddenBeforeKeepIn,
		`- keep: app`,
		"- keep: app\n          in: \"frame #viewport\"",
		1,
	)
	if _, err := loadScript(test, hiddenBeforeKeepIn); err == nil || !strings.Contains(err.Error(), "visible") {
		test.Fatalf("kept hidden frame targeted by in error = %v, want visible error", err)
	}
}

func TestReadyValidationRejectsInvalidValuesAcrossAllSites(test *testing.T) {
	for _, badCase := range []struct {
		name     string
		old, new string
	}{
		{"setup empty string", `ready: "listening on"`, `ready: ""`},
		{"setup literal bool", `ready: "listening on"`, `ready: true`},
		{"setup expression bool", `ready: "listening on"`, `ready: ${ false }`},
		{"setup number", `ready: "listening on"`, `ready: 123`},
		{"setup mapping", `ready: "listening on"`, `ready: {a: 1}`},
		{"setup sequence", `ready: "listening on"`, `ready: [a, b]`},
		{"browser empty string", `ready: "[data-testid=board]"`, `ready: ""`},
		{"browser literal bool", `ready: "[data-testid=board]"`, `ready: true`},
		{"browser number", `ready: "[data-testid=board]"`, `ready: 42`},
		{"kept browser empty string", `ready: "[data-testid=done]"`, `ready: ""`},
		{"kept browser literal bool", `ready: "[data-testid=done]"`, `ready: false`},
		{"kept browser sequence", `ready: "[data-testid=done]"`, `ready: [one]`},
		{"wait empty string", `ready: "[data-testid=box-objective]"`, `ready: ""`},
		{"wait literal bool", `ready: "[data-testid=box-objective]"`, `ready: true`},
		{"wait mapping", `ready: "[data-testid=box-objective]"`, `ready: {ok: true}`},
		{"open empty string", `open: ${config.base + "/ideas"}`, `open: {url: "${{ config.base }}/ideas", ready: ""}`},
		{"open literal bool", `open: ${config.base + "/ideas"}`, `open: {url: "${{ config.base }}/ideas", ready: true}`},
		{"open number", `open: ${config.base + "/ideas"}`, `open: {url: "${{ config.base }}/ideas", ready: 99}`},
	} {
		test.Run(badCase.name, func(test *testing.T) {
			if !strings.Contains(minimalScript, badCase.old) {
				test.Fatalf("fixture missing %q", badCase.old)
			}
			edited := strings.Replace(minimalScript, badCase.old, badCase.new, 1)
			if _, err := loadScript(test, edited); err == nil {
				test.Fatalf("expected validation error for %s, got nil", badCase.name)
			}
		})
	}
}

func TestLayerInHiddenTargetAndOverlayOrCaptionCollisionsAreRejected(test *testing.T) {
	hiddenIn := strings.Replace(minimalScript,
		"        - name: frame\n          template: window\n          args: {title: Hello}",
		"        - name: frame\n          template: window\n          args: {title: Hello}\n          show: false",
		1,
	)
	if _, err := loadScript(test, hiddenIn); err == nil || !strings.Contains(err.Error(), "visible") {
		test.Fatalf("in hidden target error = %v, want visible error", err)
	}

	overlayCollision := strings.Replace(minimalScript,
		"      show: false",
		"      show: false\n    - name: watermark\n      template: callout\n      args: {text: Demo}",
		1,
	)
	overlayCollision = strings.Replace(overlayCollision,
		"- name: frame",
		"- name: watermark\n          template: window\n        - name: frame",
		1,
	)
	if _, err := loadScript(test, overlayCollision); err == nil || !strings.Contains(err.Error(), "overlay") {
		test.Fatalf("overlay collision error = %v, want overlay collision error", err)
	}

	captionScene := strings.Replace(minimalScript,
		"- name: frame",
		"- name: __caption__\n          template: window\n        - name: frame",
		1,
	)
	if _, err := loadScript(test, captionScene); err == nil || !strings.Contains(err.Error(), "__caption__") {
		test.Fatalf("reserved caption scene layer error = %v, want reserved error", err)
	}

	captionOverlay := strings.Replace(minimalScript,
		"      show: false",
		"      show: false\n    - name: __caption__\n      template: callout\n      args: {text: Hi}",
		1,
	)
	if _, err := loadScript(test, captionOverlay); err == nil || !strings.Contains(err.Error(), "__caption__") {
		test.Fatalf("reserved caption overlay error = %v, want reserved error", err)
	}
}

func TestKeptLayersValidateInheritedInAndPopoverTargets(test *testing.T) {
	omittedFrame := strings.Replace(minimalScript,
		"        - keep: frame\n        - keep: app",
		"        - keep: app",
		1,
	)
	if _, err := loadScript(test, omittedFrame); err == nil || !strings.Contains(err.Error(), `no template layer named "frame"`) {
		test.Fatalf("kept app inheriting omitted frame error = %v, want missing frame error", err)
	}

	hiddenFrameInheritedIn := strings.Replace(minimalScript,
		"- wait: 2s\n        - anchor: callout-in",
		"- layer: {name: frame, show: false}\n        - wait: 2s\n        - anchor: callout-in",
		1,
	)
	if _, err := loadScript(test, hiddenFrameInheritedIn); err == nil || !strings.Contains(err.Error(), "visible") {
		test.Fatalf("kept app inheriting hidden frame error = %v, want visible error", err)
	}

	detachedApp := strings.Replace(minimalScript,
		"        - keep: frame\n        - keep: app",
		"        - keep: app\n          in: \"\"",
		1,
	)
	mustLoadScript(test, detachedApp)

	omittedPopoverTarget := strings.Replace(minimalScript,
		"        - keep: frame\n        - keep: app\n          ready: \"[data-testid=done]\"\n      audio:\n        bed: false\n      steps:\n        - scroll: \"[data-testid=done]\"",
		"        - keep: frame\n        - keep: callout\n      audio:\n        bed: false\n      steps:\n        - wait: 200ms",
		1,
	)
	if _, err := loadScript(test, omittedPopoverTarget); err == nil || !strings.Contains(err.Error(), `no layer named "app"`) {
		test.Fatalf("kept callout inheriting missing popover target error = %v, want missing app error", err)
	}

	keptPopoverTarget := strings.Replace(minimalScript,
		"        - keep: app\n          ready: \"[data-testid=done]\"",
		"        - keep: app\n          ready: \"[data-testid=done]\"\n        - keep: callout",
		1,
	)
	mustLoadScript(test, keptPopoverTarget)

	overriddenPlace := strings.Replace(minimalScript,
		"        - keep: frame\n        - keep: app\n          ready: \"[data-testid=done]\"\n      audio:\n        bed: false\n      steps:\n        - scroll: \"[data-testid=done]\"",
		"        - keep: frame\n        - keep: callout\n          place: {size: {width: 420, height: 160}, of: top left}\n      audio:\n        bed: false\n      steps:\n        - wait: 200ms",
		1,
	)
	mustLoadScript(test, overriddenPlace)
}

func TestSceneIdsAndAnchorsRejectDurationOffsetSuffixes(test *testing.T) {
	for _, rejected := range []string{"pause-2s", "cut-500ms"} {
		sceneEdited := strings.Replace(minimalScript, "- id: intro", "- id: "+rejected, 1)
		if _, err := loadScript(test, sceneEdited); err == nil || !strings.Contains(err.Error(), "duration offset") {
			test.Fatalf("scene id %q error = %v, want duration offset error", rejected, err)
		}
		anchorEdited := strings.Replace(minimalScript, "- anchor: after-type", "- anchor: "+rejected, 1)
		if _, err := loadScript(test, anchorEdited); err == nil || !strings.Contains(err.Error(), "duration offset") {
			test.Fatalf("anchor %q error = %v, want duration offset error", rejected, err)
		}
	}

	for _, allowed := range []string{"callout-end", "scene-0", "scene-1", "step-0"} {
		sceneEdited := strings.Replace(minimalScript, "- id: intro", "- id: "+allowed, 1)
		mustLoadScript(test, sceneEdited)
		anchorEdited := strings.Replace(minimalScript, "- anchor: after-type", "- anchor: "+allowed, 1)
		mustLoadScript(test, anchorEdited)
	}
}

func TestBuiltinPointerRejectsArgumentsAndStates(test *testing.T) {
	noOverlayScript := strings.Replace(minimalScript,
		"  overlays:\n    - name: pointer\n      template: hand\n      args: {size: 32}\n      show: false\n",
		"",
		1,
	)
	mustLoadScript(test, noOverlayScript)

	withArgs := strings.Replace(noOverlayScript,
		`- layer: {name: pointer, show: true, at: "app [data-testid=idea-input]"}`,
		`- layer: {name: pointer, show: true, at: "app [data-testid=idea-input]", args: {size: 32}}`,
		1,
	)
	if _, err := loadScript(test, withArgs); err == nil || !strings.Contains(err.Error(), "no such argument") {
		test.Fatalf("built-in pointer with args error = %v, want no such argument error", err)
	}

	withState := strings.Replace(noOverlayScript,
		`- layer: {name: pointer, show: true, at: "app [data-testid=idea-input]"}`,
		`- layer: {name: pointer, show: true, at: "app [data-testid=idea-input]", state: active}`,
		1,
	)
	if _, err := loadScript(test, withState); err == nil || !strings.Contains(err.Error(), "declares no state") {
		test.Fatalf("built-in pointer with state error = %v, want declares no state error", err)
	}
}

func TestCrossSceneOverlayPopoverAndInheritedAtTargetsAreValidated(test *testing.T) {
	test.Run("visible overlay popover missing target is rejected", func(test *testing.T) {
		visibleOverlayPopover := strings.Replace(minimalScript,
			"      show: false",
			"      show: false\n    - name: tip\n      template: callout\n      args: {text: Tip}\n      place: {size: {width: 240, height: 80}, popover: {of: \"app [data-testid=box-objective]\", side: above}}",
			1,
		)
		if _, err := loadScript(test, visibleOverlayPopover); err == nil || !strings.Contains(err.Error(), `no layer named "app"`) {
			test.Fatalf("visible overlay popover missing target error = %v, want missing app error", err)
		}
	})

	test.Run("hidden overlay popover revealed in valid vs invalid scene", func(test *testing.T) {
		hiddenOverlayPopover := strings.Replace(minimalScript,
			"      show: false",
			"      show: false\n    - name: tip\n      template: callout\n      args: {text: Tip}\n      show: false\n      place: {size: {width: 240, height: 80}, popover: {of: \"app [data-testid=box-objective]\", side: above}}",
			1,
		)
		revealedInValidScene := strings.Replace(hiddenOverlayPopover,
			`- wait: 2s
        - anchor: callout-in`,
			"- layer: {name: tip, show: true}\n        - wait: 2s\n        - anchor: callout-in",
			1,
		)
		mustLoadScript(test, revealedInValidScene)

		revealedInInvalidScene := strings.Replace(hiddenOverlayPopover,
			`- wait: 2s`,
			"- layer: {name: tip, show: true}\n        - wait: 2s",
			1,
		)
		if _, err := loadScript(test, revealedInInvalidScene); err == nil || !strings.Contains(err.Error(), `no layer named "app"`) {
			test.Fatalf("hidden overlay popover revealed in invalid scene error = %v, want missing app error", err)
		}

		leftVisibleIntoSceneWithoutTarget := strings.Replace(revealedInValidScene,
			"        - keep: frame\n        - keep: app\n          ready: \"[data-testid=done]\"\n      audio:\n        bed: false\n      steps:\n        - scroll: \"[data-testid=done]\"",
			"        - keep: frame\n      audio:\n        bed: false\n      steps:\n        - wait: 200ms",
			1,
		)
		if _, err := loadScript(test, leftVisibleIntoSceneWithoutTarget); err == nil || !strings.Contains(err.Error(), `no layer named "app"`) {
			test.Fatalf("visible overlay popover carried into scene without target error = %v, want missing app error", err)
		}
	})

	test.Run("kept layer inheriting missing at vs kept target or hidden layer", func(test *testing.T) {
		withSceneAt := strings.Replace(minimalScript,
			`- layer: {name: callout, show: true, args: {text: Three clarifying questions}}`,
			`- layer: {name: callout, show: true, args: {text: Three clarifying questions}, at: "app [data-testid=box-objective]"}`,
			1,
		)
		withSceneAt = strings.Replace(withSceneAt,
			`place: {size: {width: 420, height: 160}, popover: {of: "app [data-testid=box-objective]", side: above}}`,
			`place: {size: {width: 420, height: 160}, of: top left}`,
			1,
		)

		missingTarget := strings.Replace(withSceneAt,
			"        - keep: frame\n        - keep: app\n          ready: \"[data-testid=done]\"\n      audio:\n        bed: false\n      steps:\n        - scroll: \"[data-testid=done]\"",
			"        - keep: frame\n        - keep: callout\n      audio:\n        bed: false\n      steps:\n        - wait: 200ms",
			1,
		)
		if _, err := loadScript(test, missingTarget); err == nil || !strings.Contains(err.Error(), `no layer named "app"`) {
			test.Fatalf("kept visible layer inheriting missing at error = %v, want missing app error", err)
		}

		keptTarget := strings.Replace(withSceneAt,
			"        - keep: app\n          ready: \"[data-testid=done]\"",
			"        - keep: app\n          ready: \"[data-testid=done]\"\n        - keep: callout",
			1,
		)
		mustLoadScript(test, keptTarget)

		keptHidden := strings.Replace(withSceneAt,
			"        - keep: frame\n        - keep: app\n          ready: \"[data-testid=done]\"\n      audio:\n        bed: false\n      steps:\n        - scroll: \"[data-testid=done]\"",
			"        - keep: frame\n        - keep: callout\n          show: false\n      audio:\n        bed: false\n      steps:\n        - wait: 200ms",
			1,
		)
		mustLoadScript(test, keptHidden)

		keptHiddenRevealedWithoutAt := strings.Replace(keptHidden,
			"- wait: 200ms",
			"- layer: {name: callout, show: true}\n        - wait: 200ms",
			1,
		)
		if _, err := loadScript(test, keptHiddenRevealedWithoutAt); err == nil || !strings.Contains(err.Error(), `no layer named "app"`) {
			test.Fatalf("kept hidden layer revealed with missing inherited at error = %v, want missing app error", err)
		}

		keptHiddenRevealedWithNewAt := strings.Replace(keptHidden,
			"- wait: 200ms",
			"- layer: {name: callout, show: true, at: \"frame #viewport\"}\n        - wait: 200ms",
			1,
		)
		mustLoadScript(test, keptHiddenRevealedWithNewAt)
	})

	test.Run("visible overlay carrying at into scene without target vs hidden before scene ends", func(test *testing.T) {
		noAppInContinued := strings.Replace(minimalScript,
			"        - keep: frame\n        - keep: app\n          ready: \"[data-testid=done]\"\n      audio:\n        bed: false\n      steps:\n        - scroll: \"[data-testid=done]\"",
			"        - keep: frame\n      audio:\n        bed: false\n      steps:\n        - wait: 200ms",
			1,
		)
		mustLoadScript(test, noAppInContinued)

		leftVisiblePointer := strings.Replace(noAppInContinued,
			"                - layer: {name: pointer, show: false}\n",
			"",
			1,
		)
		if _, err := loadScript(test, leftVisiblePointer); err == nil || !strings.Contains(err.Error(), `no layer named "app"`) {
			test.Fatalf("visible overlay carrying at into scene without target error = %v, want missing app error", err)
		}
	})
}

func TestParallelAllowsMultiStepSpeakingBranchesAndValidatesSpeechCues(test *testing.T) {
	multiStepSpeaking := strings.Replace(minimalScript,
		`- say: "The official types the idea <bang> in plain words."`,
		"- steps:\n                - wait: 200ms\n                - say: \"First <@in> line.\"\n                - say: \"Second <@out> line.\"",
		1,
	)
	multiStepSpeaking = strings.Replace(multiStepSpeaking,
		`- type: {text: "hello", aloud: true, sound: tap:0.4}`,
		`- type: {text: "hello", sound: tap:0.4}`,
		1,
	)
	mustLoadScript(test, multiStepSpeaking)

	validCues := `
voices:
  narrator: {provider: silent, model: none, id: none, default: true}

templates:
  slide:
    jsx: mfs/slide.tsx
    states: [title, detail, done]
  note:
    jsx: mfs/slide.tsx
    states: [a, b]

moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: one
      layers:
        - name: main
          template: slide
          state: title
        - name: side
          template: note
          state: a
          show: false
      steps:
        - parallel:
            - steps:
                - say: "First <@in> the input enters, <@mid> then it locks in."
                - wait: 300ms
                - say: "Finally <@out> we finish."
            - steps:
                - wait: {cue: in}
                - layer: {name: main, state: detail, until: mid}
                - layer: {name: main, state: done, until: out}
            - steps:
                - wait: {cue: in}
                - layer: {name: side, show: true}
                - wait: {cue: out}
                - layer: {name: side, show: false}
        - parallel:
            - say: "Second block reuses <@in> and <@out>."
            - steps:
                - wait: {cue: in}
                - layer: {name: side, show: true, until: out}
`
	loaded := mustLoadScript(test, validCues)
	firstParallel := loaded.Moviefilm.Scenes[0].Steps[0].Parallel
	if firstParallel[1].Steps[0].ResolvedWait().Cue != "in" {
		test.Fatalf("wait cue = %q, want in", firstParallel[1].Steps[0].ResolvedWait().Cue)
	}
	if firstParallel[1].Steps[1].Layer.Until != "mid" {
		test.Fatalf("layer until = %q, want mid", firstParallel[1].Steps[1].Layer.Until)
	}
	if !isDurationBearing(firstParallel[1].Steps[0]) || !isDurationBearing(firstParallel[1].Steps[1]) {
		test.Fatalf("wait.cue and layer.until must be duration-bearing")
	}

	invalidCases := []struct {
		name      string
		stepsYaml string
		wantError string
	}{
		{
			name:      "top-level cue marker",
			stepsYaml: `        - say: "Outside <@bad> parallel."`,
			wantError: "can only be used inside parallel",
		},
		{
			name:      "top-level wait cue",
			stepsYaml: `        - wait: {cue: a}`,
			wantError: "wait cue can only be used inside parallel",
		},
		{
			name:      "top-level layer until",
			stepsYaml: `        - layer: {name: main, state: detail, until: a}`,
			wantError: "layer until can only be used inside parallel",
		},
		{
			name: "duplicate cue in same say",
			stepsYaml: `        - parallel:
            - say: "Double <@hit> and <@hit>."
            - wait: {cue: hit}`,
			wantError: `duplicate cue "hit"`,
		},
		{
			name: "duplicate cue across says in same parallel",
			stepsYaml: `        - parallel:
            - steps:
                - say: "First <@hit>."
                - say: "Second <@hit>."
            - wait: {cue: hit}`,
			wantError: `duplicate cue "hit"`,
		},
		{
			name: "unresolved cue reference",
			stepsYaml: `        - parallel:
            - say: "Only <@a> here."
            - wait: {cue: missing}`,
			wantError: `no cue named "missing"`,
		},
		{
			name: "cross-block cue reference",
			stepsYaml: `        - parallel:
            - say: "Declares <@first>."
            - wait: {cue: first}
        - parallel:
            - say: "Declares <@second>."
            - wait: {cue: first}`,
			wantError: `no cue named "first"`,
		},
		{
			name: "speaking branch references cue",
			stepsYaml: `        - parallel:
            - steps:
                - say: "Has <@a>."
                - wait: {cue: a}
            - wait: {cue: a}`,
			wantError: `cannot be referenced inside the speaking branch`,
		},
		{
			name: "wait sets both cue and duration",
			stepsYaml: `        - parallel:
            - say: "Has <@a>."
            - wait: {cue: a, duration: 500ms}`,
			wantError: "cannot set both cue and duration",
		},
		{
			name: "layer sets both over and until",
			stepsYaml: `        - parallel:
            - say: "Has <@a>."
            - layer: {name: main, state: detail, over: 400ms, until: a}`,
			wantError: "cannot set both over and until",
		},
		{
			name: "malformed cue marker in say",
			stepsYaml: `        - parallel:
            - say: "Broken <@1bad> marker."
            - layer: {name: main, state: detail}`,
			wantError: "must start with a letter",
		},
		{
			name: "type aloud after layer until",
			stepsYaml: `        - parallel:
            - say: "Has <@a> words."
            - steps:
                - layer: {name: main, state: detail, until: a}
                - type: {text: "hi", aloud: true}`,
			wantError: "first duration-bearing step",
		},
	}

	base := `
voices:
  narrator: {provider: silent, model: none, id: none, default: true}

templates:
  slide:
    jsx: mfs/slide.tsx
    states: [title, detail]

moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: one
      layers:
        - name: main
          template: slide
          state: title
        - name: app
          browser: {url: "http://localhost:8080"}
      steps:
__STEPS__
`
	for _, tc := range invalidCases {
		test.Run(tc.name, func(sub *testing.T) {
			_, err := loadScript(sub, strings.Replace(base, "__STEPS__", tc.stepsYaml, 1))
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				sub.Fatalf("error = %v, want substring %q", err, tc.wantError)
			}
		})
	}
}

func TestReadmeScriptSnippetPassesValidation(test *testing.T) {
	readmeBytes, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		test.Fatal(err)
	}
	readme := string(readmeBytes)
	_, afterStart, found := strings.Cut(readme, "```yaml\n")
	if !found {
		test.Fatal("README.md has no yaml script block")
	}
	snippet, _, found := strings.Cut(afterStart, "\n```")
	if !found {
		test.Fatal("README.md yaml script block is unclosed")
	}
	mustLoadScript(test, snippet)
}
