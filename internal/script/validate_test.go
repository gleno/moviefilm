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
			rule:        "at most one voice is the default",
			old:         "bob: {provider: elevenlabs, model: eleven_v4, id: def, language: et}",
			new:         "bob: {provider: elevenlabs, model: eleven_v4, id: def, default: true}",
			expectError: `voices: bob and mascot are both the default`,
		},
		{
			rule:        "a voice names its provider, model and id",
			old:         "mascot: {provider: elevenlabs, model: eleven_v4, id: abc, default: true}",
			new:         "mascot: {provider: elevenlabs, default: true}",
			expectError: `voices.mascot: model is missing`,
		},
		{
			rule:        "a voice's volume is above 0 and at most 4",
			old:         "bob: {provider: elevenlabs, model: eleven_v4, id: def, language: et}",
			new:         "bob: {provider: elevenlabs, model: eleven_v4, id: def, language: et, volume: 5}",
			expectError: `voices.bob.volume: is not above 0 and at most 4`,
		},
		{
			rule:        "a film's density is above 0",
			old:         "size: {width: 1920, height: 1080}",
			new:         "size: {width: 1920, height: 1080}\n  density: 0",
			expectError: `moviefilm.density: is not above 0`,
		},
		{
			rule:        "a picture has a whole number of pixels each way",
			old:         "size: {width: 1920, height: 1080}",
			new:         "size: {width: 1920, height: 1080}\n  density: 1.33",
			expectError: `moviefilm: the picture is 2553.6x1436.4 pixels (its size at its density), and each side must be a whole, even number`,
		},
		{
			rule:        "a picture has an even number of pixels each way",
			old:         "size: {width: 1920, height: 1080}",
			new:         "size: {width: 1920, height: 1080}\n  density: 1.125",
			expectError: `moviefilm: the picture is 2160x1215 pixels (its size at its density), and each side must be a whole, even number`,
		},
		{
			rule:        "a picture without a density is as even as its size",
			old:         "size: {width: 1920, height: 1080}",
			new:         "size: {width: 1921, height: 1080}",
			expectError: `moviefilm: the picture is 1921x1080 pixels (its size at its density), and each side must be a whole, even number`,
		},
		{
			rule:        "a step names a voice that exists",
			old:         "voice: bob",
			new:         "voice: alice",
			expectError: `moviefilm.screens[0].template.steps[0].voice: no voice named "alice"`,
		},
		{
			rule:        "a step without a voice needs a default voice",
			old:         "id: abc, default: true}",
			new:         "id: abc}",
			expectError: `moviefilm.screens[0].template.steps[1]: names no voice and there is no default voice`,
		},
		{
			rule:        "a key nobody knows is refused",
			old:         "linger: 2s\n            state: title",
			new:         "lingr: 2s\n            state: title",
			expectError: `moviefilm.screens[0].template.steps[0].lingr: unknown key`,
		},
		{
			rule:        "a screen is a template or a browser",
			old:         "    - browser:\n        start: ${config.idea}",
			new:         "    - template: {name: slide, args: {title: Twice}, steps: [{say: Hi}]}\n      browser:\n        start: ${config.idea}",
			expectError: `moviefilm.screens[1]: declares browser and template; it declares exactly one`,
		},
		{
			rule:        "a template screen names a template that exists",
			old:         "name: slide\n        args: {title: Hello}",
			new:         "name: slid\n        args: {title: Hello}",
			expectError: `moviefilm.screens[0].template.name: no template named "slid"`,
		},
		{
			rule:        "a template gets every argument it requires",
			old:         "name: slide\n        args: {title: Hello}",
			new:         "name: slide\n        args: {}",
			expectError: `moviefilm.screens[0].template.args: title is missing`,
		},
		{
			rule:        "a template gets only arguments it declares",
			old:         "args: {subtitle: A mirror for ideas}",
			new:         "args: {subtitel: A mirror for ideas}",
			expectError: `moviefilm.screens[0].template.steps[1].args.subtitel: the template declares no such argument`,
		},
		{
			rule:        "an argument has its declared type",
			old:         "args: {subtitle: A mirror for ideas}",
			new:         "args: {subtitle: 7}",
			expectError: `moviefilm.screens[0].template.steps[1].args.subtitle: is not a string`,
		},
		{
			rule:        "a step moves to a state the template declares",
			old:         "state: detail",
			new:         "state: outro",
			expectError: `moviefilm.screens[0].template.steps[1].state: the template declares no state "outro"`,
		},
		{
			rule:        "a template step says something or lingers",
			old:         "- say: \"This is what it does.\"\n            args: {subtitle: A mirror for ideas}",
			new:         "- args: {subtitle: A mirror for ideas}",
			expectError: `moviefilm.screens[0].template.steps[1]: has no say and no linger`,
		},
		{
			rule:        "an action declares exactly one key",
			old:         "- pointer: {visible: false}\n              - navigate:",
			new:         "- pointer: {visible: false}\n                navigate:",
			expectError: `moviefilm.screens[1].browser.steps[1].actions[2]: declares navigate and pointer; it declares exactly one`,
		},
		{
			rule:        "a visible pointer points at something",
			old:         `- pointer: {visible: true, selector: "[data-testid=idea-input]"}`,
			new:         `- pointer: {visible: true}`,
			expectError: `moviefilm.screens[1].browser.steps[0].actions[0].pointer: selector is missing`,
		},
		{
			rule:        "an emitted event is one moviefilm knows",
			old:         `- emit: {event: key, key: Enter}`,
			new:         `- emit: {event: hover, selector: "#a"}`,
			expectError: `moviefilm.screens[1].browser.steps[0].actions[3].emit.event: "hover" is not click, type, key or scroll`,
		},
		{
			rule:        "a typed event carries its text",
			old:         `- emit: {event: type, text: "We extend parental leave."}`,
			new:         `- emit: {event: type}`,
			expectError: `moviefilm.screens[1].browser.steps[0].actions[2].emit: text is missing`,
		},
		{
			rule:        "only a type is aloud",
			old:         `- emit: {event: key, key: Enter}`,
			new:         `- emit: {event: key, key: Enter, aloud: true}`,
			expectError: `moviefilm.screens[1].browser.steps[0].actions[3].emit.aloud: only a type is aloud`,
		},
		{
			rule:        "a typing aloud is the first action of its step",
			old:         `- emit: {event: type, text: "We extend parental leave."}`,
			new:         `- emit: {event: type, text: "We extend parental leave.", aloud: true}`,
			expectError: `moviefilm.screens[1].browser.steps[0].actions[2].emit.aloud: a typing aloud is the first action of its step`,
		},
		{
			rule:        "a typing aloud has said words to follow",
			old:         "- say: \"The tool turns it into a hypothesis.\"\n            linger: 2s\n            actions:\n              - wait: 5s",
			new:         "- say: \"[sighs]\"\n            linger: 2s\n            actions:\n              - emit: {event: type, text: hi, aloud: true}",
			expectError: `moviefilm.screens[1].browser.steps[1].actions[0].emit.aloud: the step says no words for the typing to follow`,
		},
		{
			rule:        "a wait is a duration",
			old:         "- wait: 5s",
			new:         "- wait: soon",
			expectError: `moviefilm.screens[1].browser.steps[1].actions[0].wait`,
		},
		{
			rule:        "a key nobody knows is refused inside a wait too",
			old:         "- wait: {duration: 1500ms, ready:",
			new:         "- wait: {duration: 1500ms, redy:",
			expectError: `moviefilm.screens[1].browser.steps[1].actions[1].wait.redy: unknown key`,
		},
		{
			rule:        "an inlay step carries nothing else",
			old:         "          - inlay:\n              selector:",
			new:         "          - say: \"Look.\"\n            inlay:\n              selector:",
			expectError: `moviefilm.screens[1].browser.steps[2]: an inlay step carries no say, voice, linger or actions`,
		},
		{
			rule:        "an inlay has one position",
			old:         "popover: {side: above}",
			new:         "popover: {side: above}\n                absolute: {x: 1, y: 1, of: center}",
			expectError: `moviefilm.screens[1].browser.steps[2].inlay.position: declares absolute and popover; it declares exactly one`,
		},
		{
			rule:        "a popover has an element to pop over",
			old:         "selector: \"[data-testid=box-objective]\"\n              size:",
			new:         "size:",
			expectError: `moviefilm.screens[1].browser.steps[2].inlay: a popover needs a selector`,
		},
		{
			rule:        "a frame names where the page goes",
			old:         "selector: \"#viewport\"",
			new:         "",
			expectError: `moviefilm.screens[1].browser.frame: selector is missing`,
		},
		{
			rule:        "the first browser screen says where to start",
			old:         "start: ${config.idea}",
			new:         "",
			expectError: `moviefilm.screens[1].browser: start is missing, and no browser screen came before`,
		},
		{
			rule:        "a jsx file exists",
			old:         "jsx: mfs/callout.tsx",
			new:         "jsx: mfs/missing.tsx",
			expectError: `templates.callout.jsx: no file at`,
		},
		{
			rule:        "an argument type is one moviefilm knows",
			old:         "args: {text: string}",
			new:         "args: {text: words}",
			expectError: `"words" is not string, number or boolean`,
		},
		{
			rule:        "only a served command has a ready",
			old:         "serve: true\n    ready: \"listening on\"",
			new:         "ready: \"listening on\"",
			expectError: `setup[0]: ready is for a command with serve`,
		},
		{
			rule:        "the film has a size",
			old:         "size: {width: 1920, height: 1080}\n  fps: 30",
			new:         "fps: 30",
			expectError: `moviefilm.size: width is missing`,
		},
		{
			rule:        "a say marks only sounds that are declared",
			old:         "the idea <bang> in plain",
			new:         "the idea <boom> in plain",
			expectError: `moviefilm.screens[1].browser.steps[0].say: no sound named "boom"`,
		},
		{
			rule:        "a background plays a sound that is declared",
			old:         "background: {sound: music}",
			new:         "background: {sound: muzak}",
			expectError: `moviefilm.screens[1].browser.background.sound: no sound named "muzak"`,
		},
		{
			rule:        "a background is not louder than the sound itself",
			old:         "background: {sound: music, volume: 0.5,",
			new:         "background: {sound: music, volume: 1.5,",
			expectError: `moviefilm.screens[0].template.background.volume: is not above 0 and at most 1`,
		},
		{
			rule:        "a sound is described",
			old:         "description: a short wooden knock\n",
			new:         "",
			expectError: `sounds.bang: description is missing`,
		},
		{
			rule:        "a sound has a length the maker can make",
			old:         "duration: 10s",
			new:         "duration: 45s",
			expectError: `sounds.music.duration: is not between 500ms and 30s`,
		},
		{
			rule:        "a sound has a length",
			old:         "    duration: 1s\n",
			new:         "",
			expectError: `sounds.bang.duration: is not between 500ms and 30s`,
		},
		{
			rule:        "a sound's name can be written in a say",
			old:         "  bang:\n    description",
			new:         "  big bang:\n    description",
			expectError: `sounds.big bang: a name is letters, digits, - and _`,
		},
		{
			rule:        "an inlay plays no background of its own",
			old:         "name: callout\n                args: {text: Three clarifying questions}",
			new:         "name: callout\n                background: {sound: music}\n                args: {text: Three clarifying questions}",
			expectError: `moviefilm.screens[1].browser.steps[2].inlay.template.background: unknown key`,
		},
		{
			rule:        "a mark in a say can be read",
			old:         "the idea <bang> in plain",
			new:         "the idea <bang:loud> in plain",
			expectError: `moviefilm.screens[1].browser.steps[0].say: <bang:loud>: "loud" is neither a volume nor wait`,
		},
		{
			rule:        "an action starts only a sound that is declared",
			old:         "sound: bang:0.4",
			new:         "sound: boom:0.4",
			expectError: `moviefilm.screens[1].browser.steps[0].actions[1].sound: no sound named "boom"`,
		},
		{
			rule:        "an action does not wait for its sound",
			old:         "sound: bang:0.4",
			new:         "sound: bang:wait",
			expectError: `moviefilm.screens[1].browser.steps[0].actions[1].sound: an action does not wait for its sound`,
		},
		{
			rule:        "an action's sound can be read",
			old:         "sound: bang:0.4",
			new:         "sound: bang:7",
			expectError: `a volume is above 0 and at most 1`,
		},
		{
			rule:        "a fade is written as in and out",
			old:         "fade: {in: 300ms, out: 1s}",
			new:         "fade: {inn: 300ms, out: 1s}",
			expectError: `moviefilm.screens[0].template.background.fade.inn: unknown key`,
		},
	} {
		test.Run(broken.rule, func(test *testing.T) {
			if !strings.Contains(minimalScript, broken.old) {
				test.Fatalf("the minimal script has no %q to break", broken.old)
			}
			_, err := loadScript(test, strings.Replace(minimalScript, broken.old, broken.new, 1))
			if err == nil {
				test.Fatalf("the script loaded")
			}
			if !strings.Contains(err.Error(), broken.expectError) {
				test.Errorf("expected an error with\n  %s\ngot\n  %v", broken.expectError, err)
			}
		})
	}
}

func TestEveryBrokenRuleIsReportedAtOnce(test *testing.T) {
	broken := strings.Replace(minimalScript, "voice: bob", "voice: alice", 1)
	broken = strings.Replace(broken, "state: detail", "state: outro", 1)

	_, err := loadScript(test, broken)

	if err == nil || !strings.Contains(err.Error(), `no voice named "alice"`) || !strings.Contains(err.Error(), `no state "outro"`) {
		test.Errorf("expected both problems, got %v", err)
	}
}
