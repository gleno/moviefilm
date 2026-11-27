package film

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/speech"
)

func PlanScene(ctx context.Context, sceneIndex int, scene script.Scene) (PlannedScene, error) {
	return planSceneScoped(ctx, sceneIndex, scene, nil, nil)
}

func planSceneScoped(ctx context.Context, sceneIndex int, scene script.Scene, skipBefore *int, skipAfter *int) (PlannedScene, error) {
	loaded := ioc.GetProvided[script.Script](ctx)
	lines, err := (&_LineReader{script: loaded}).readScene(scene)
	if err != nil {
		return PlannedScene{}, err
	}
	tracks, err := planTracks(ctx, loaded, scene)
	if err != nil {
		return PlannedScene{}, err
	}
	groups := groupLines(lines)
	var scopedLines []_Line
	for stretchIndex, group := range groups {
		if isStretchIncluded(stretchIndex, skipBefore, skipAfter) {
			scopedLines = append(scopedLines, group.lines...)
		}
	}
	actionClips, err := synthesizeStepSounds(ctx, scopedLines)
	if err != nil {
		return PlannedScene{}, err
	}
	planned := PlannedScene{
		SceneIndex: sceneIndex,
		ScenePlay: ScenePlay{
			Scene:      scene,
			SceneIndex: sceneIndex,
			Captions:   loaded.Moviefilm.Captions,
		},
		Tracks:      tracks,
		actionClips: actionClips,
	}
	spokens := make([]speech.Spoken, len(groups))
	for stretchIndex, group := range groups {
		shouldSpeak := isStretchIncluded(stretchIndex, skipBefore, skipAfter)
		var spoken speech.Spoken
		if shouldSpeak {
			spoken, err = group.speak(ctx, loaded)
			if err != nil {
				return PlannedScene{}, err
			}
		}
		spokens[stretchIndex] = spoken
		stretch, err := group.stretchOver(spoken, loaded)
		if err != nil {
			return PlannedScene{}, err
		}
		var sounds []PlacedCue
		if shouldSpeak {
			sounds, err = group.soundsOver(ctx, spoken)
			if err != nil {
				return PlannedScene{}, err
			}
		}
		planned.ScenePlay.Stretches = append(planned.ScenePlay.Stretches, stretch)
		voice := Cue{Clip: spoken.Clip, Volume: loaded.Voices[group.joinedText.Voice].Loudness()}
		planned.Heard = append(planned.Heard, Heard{Voice: voice, Sounds: sounds})
	}
	if err := resolveParallelBlocks(groups, spokens, planned.ScenePlay.Stretches, loaded, skipBefore, skipAfter); err != nil {
		return PlannedScene{}, err
	}
	planned.Anchors = collectAnchors(planned.ScenePlay)
	return planned, nil
}

func isStretchIncluded(stretchIndex int, skipBefore *int, skipAfter *int) bool {
	if skipBefore != nil && stretchIndex < *skipBefore {
		return false
	}
	if skipAfter != nil && stretchIndex > *skipAfter {
		return false
	}
	return true
}

func collectAnchors(scenePlay ScenePlay) []PlannedAnchor {
	var anchors []PlannedAnchor
	var stretchStart time.Duration
	for stretchIndex, stretch := range scenePlay.Stretches {
		for stepIndex, stepPlay := range stretch.Steps {
			if stepPlay.Anchor != "" {
				anchors = append(anchors, PlannedAnchor{
					Name:     stepPlay.Anchor,
					Position: Position{Stretch: stretchIndex, Step: stepIndex},
					At:       stretchStart + stepPlay.At,
				})
			}
		}
		stretchStart += stretch.Length + stretch.Linger
	}
	return anchors
}

func synthesizeSound(ctx context.Context, name string) (sound.Clip, error) {
	declared := ioc.GetProvided[script.Script](ctx).Sounds[name]
	clip, err := ioc.GetProvided[sound.Synthesizer](ctx).SynthesizeSound(ctx, declared)
	return clip, fault.Wrapf(err, "sounds.%s", name)
}

func synthesizeStepSounds(ctx context.Context, lines []_Line) (map[string]sound.Clip, error) {
	clips := map[string]sound.Clip{}
	collect := func(name string) error {
		if _, exists := clips[name]; exists {
			return nil
		}
		clip, err := synthesizeSound(ctx, name)
		if err != nil {
			return err
		}
		clips[name] = clip
		return nil
	}
	var walk func(step script.Step) error
	walk = func(step script.Step) error {
		if step.Play != nil {
			if err := collect(step.Play.Sound); err != nil {
				return err
			}
		}
		if step.Type != nil && step.Type.Sound != nil {
			if err := collect(step.Type.Sound.Sound); err != nil {
				return err
			}
		}
		for _, branch := range step.Parallel {
			for _, child := range branch.Steps {
				if err := walk(child); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, line := range lines {
		if err := walk(line.stepPlay.Step); err != nil {
			return nil, err
		}
		for _, branch := range line.stepPlay.Branches {
			for _, child := range branch.Steps {
				if err := walk(child); err != nil {
					return nil, err
				}
			}
		}
	}
	return clips, nil
}

func mergeAudioTracks(loaded script.Script, scene script.Scene) map[string]script.AudioTrack {
	merged := map[string]script.AudioTrack{}
	for name, setting := range loaded.Moviefilm.Audio {
		if setting.Track != nil {
			merged[name] = *setting.Track
		}
	}
	for name, setting := range scene.Audio {
		if setting.Muted {
			delete(merged, name)
			continue
		}
		if setting.Track != nil {
			merged[name] = *setting.Track
		}
	}
	return merged
}

func planTracks(ctx context.Context, loaded script.Script, scene script.Scene) ([]*Track, error) {
	merged := mergeAudioTracks(loaded, scene)
	var tracks []*Track
	for _, name := range slices.Sorted(maps.Keys(merged)) {
		spec := merged[name]
		clip, err := synthesizeSound(ctx, spec.Sound)
		if err != nil {
			return nil, err
		}
		declared := loaded.Sounds[spec.Sound]
		tracks = append(tracks, &Track{
			Name:      name,
			SoundName: spec.Sound,
			Cue:       Cue{Clip: clip, Volume: spec.Loudness()},
			Loop:      spec.Loops(declared),
			Fade:      spec.Fade,
			End:       spec.End,
		})
	}
	return tracks, nil
}

type _SpokenGroup struct {
	joinedText speech.JoinedText
	sayIndices map[int]int
	lines      []_Line
}

func groupLines(lines []_Line) []_SpokenGroup {
	var groups []_SpokenGroup
	var pending []_Line

	flushSpoken := func(run []_Line) {
		var says []speech.Say
		sayToLine := map[int]int{}
		for lineIndex, line := range run {
			if line.say.Text != "" {
				sayToLine[len(says)] = lineIndex
				says = append(says, line.say)
			}
		}
		joined := speech.Join(says)
		if len(joined) == 0 {
			groups = append(groups, _SpokenGroup{lines: run})
			return
		}
		cursor := 0
		for joinedIndex, joinedText := range joined {
			lastSay := joinedText.Says[len(joinedText.Says)-1].Index
			endLine := sayToLine[lastSay] + 1
			if joinedIndex == len(joined)-1 {
				endLine = len(run)
			}
			slice := run[cursor:endLine]
			sayIndices := map[int]int{}
			for pos, joinedSay := range joinedText.Says {
				sayIndices[sayToLine[joinedSay.Index]-cursor] = pos
			}
			groups = append(groups, _SpokenGroup{
				joinedText: joinedText,
				sayIndices: sayIndices,
				lines:      slice,
			})
			cursor = endLine
		}
	}

	for _, line := range lines {
		if line.splitsBefore && len(pending) > 0 {
			flushSpoken(pending)
			pending = nil
		}
		switch {
		case line.say.Text != "":
			pending = append(pending, line)
			if line.splitsAfter {
				flushSpoken(pending)
				pending = nil
			}
		case line.instant:
			pending = append(pending, line)
			if line.splitsAfter {
				flushSpoken(pending)
				pending = nil
			}
		default:
			if len(pending) > 0 {
				flushSpoken(pending)
				pending = nil
			}
			groups = append(groups, _SpokenGroup{lines: []_Line{line}})
		}
	}
	if len(pending) > 0 {
		flushSpoken(pending)
	}
	return groups
}

func (group _SpokenGroup) speak(ctx context.Context, loaded script.Script) (speech.Spoken, error) {
	if group.joinedText.Text == "" {
		return speech.Spoken{}, nil
	}
	voice := loaded.Voices[group.joinedText.Voice]
	return ioc.GetProvided[speech.VoiceSynthesizer](ctx).SynthesizeVoice(ctx, voice, group.joinedText.Text)
}

func (group _SpokenGroup) soundsOver(ctx context.Context, spoken speech.Spoken) ([]PlacedCue, error) {
	var sounds []PlacedCue
	for lineIndex, line := range group.lines {
		for _, soundMark := range line.soundMarks {
			clip, err := synthesizeSound(ctx, soundMark.Sound)
			if err != nil {
				return nil, err
			}
			placed := PlacedCue{Cue: cueOf(clip, soundMark.SoundCue)}
			if sayPos, ok := group.sayIndices[lineIndex]; ok && group.joinedText.Text != "" {
				placed.At = spoken.TimeAt(group.joinedText.Says[sayPos], soundMark.Offset)
			}
			sounds = append(sounds, placed)
		}
	}
	return sounds, nil
}

func (group _SpokenGroup) stretchOver(spoken speech.Spoken, loaded script.Script) (Stretch, error) {
	lines := group.lines
	var linger time.Duration
	for _, line := range lines {
		linger += line.linger
	}
	stretch := Stretch{Length: spoken.Length, Linger: linger}
	nextSayAt := func(from int) time.Duration {
		for index := from; index < len(lines); index++ {
			if sayPos, ok := group.sayIndices[index]; ok && group.joinedText.Text != "" {
				return spoken.TimeAt(group.joinedText.Says[sayPos], 0)
			}
		}
		return stretch.Length
	}
	for index, line := range lines {
		stepPlay := line.stepPlay
		if sayPos, ok := group.sayIndices[index]; ok && group.joinedText.Text != "" {
			joinedSay := group.joinedText.Says[sayPos]
			stepPlay.At = spoken.TimeAt(joinedSay, 0)
		} else if group.joinedText.Text != "" {
			stepPlay.At = nextSayAt(index)
		}
		stretch.Steps = append(stretch.Steps, stepPlay)
	}
	if group.joinedText.Text == "" && len(stretch.Steps) == 1 {
		step := stretch.Steps[0]
		if step.Step.Act() != nil && step.Step.Wait == nil {
			if length, isKnown := step.Step.Act().Length(); isKnown {
				stretch.Length = length
			}
		} else if len(step.Branches) > 0 && lines[0].parallelId == 0 {
			stretch.Length = maxBranchesLength(step.Branches, loaded)
		}
	}
	return stretch, nil
}

type _ParallelSpan struct {
	id            int
	place         string
	launchStretch int
	launchStep    int
	lastStretch   int
	lastStep      int
	fastPath      bool
	branches      []script.Branch
}

func stretchStartAt(stretches []Stretch, target int) time.Duration {
	var total time.Duration
	for index := 0; index < target && index < len(stretches); index++ {
		total += stretches[index].Length + stretches[index].Linger
	}
	return total
}

func isDynamicSpeakingLine(line _Line) bool {
	if wait := line.stepPlay.Step.ResolvedWait(); wait != nil && wait.Ready != nil {
		return true
	}
	if open := line.stepPlay.Step.ResolvedOpen(); open != nil && open.Ready != nil {
		return true
	}
	return false
}

func resolveParallelBlocks(groups []_SpokenGroup, spokens []speech.Spoken, stretches []Stretch, loaded script.Script, skipBefore *int, skipAfter *int) error {
	var spans []*_ParallelSpan
	byId := map[int]*_ParallelSpan{}
	for stretchIndex, group := range groups {
		for stepIndex, line := range group.lines {
			if line.parallelId == 0 {
				continue
			}
			span, exists := byId[line.parallelId]
			if !exists {
				span = &_ParallelSpan{
					id:            line.parallelId,
					place:         line.parallelPlace,
					launchStretch: stretchIndex,
					launchStep:    stepIndex,
					lastStretch:   stretchIndex,
					lastStep:      stepIndex,
					fastPath:      line.parallelFastPath,
					branches:      line.parallelBranches,
				}
				byId[line.parallelId] = span
				spans = append(spans, span)
			} else {
				span.lastStretch = stretchIndex
				span.lastStep = stepIndex
			}
		}
	}

	for _, span := range spans {
		included := isStretchIncluded(span.launchStretch, skipBefore, skipAfter)
		launchStart := stretchStartAt(stretches, span.launchStretch) + stretches[span.launchStretch].Steps[span.launchStep].At
		cues := map[string]CueTiming{}
		speakingDynamic := false
		sayLinesCount := 0
		var aloudText string
		var aloudSpoken speech.Spoken
		var aloudJoinedSay speech.JoinedSay
		var aloudOffsetFromLaunch time.Duration

		for stretchIndex := span.launchStretch; stretchIndex <= span.lastStretch; stretchIndex++ {
			group := groups[stretchIndex]
			stretchStart := stretchStartAt(stretches, stretchIndex)
			for stepIndex, line := range group.lines {
				if line.parallelId != span.id {
					continue
				}
				if isDynamicSpeakingLine(line) {
					speakingDynamic = true
				}
				if sayPos, ok := group.sayIndices[stepIndex]; ok && group.joinedText.Text != "" {
					joinedSay := group.joinedText.Says[sayPos]
					sayLinesCount++
					aloudText = line.say.Text
					aloudSpoken = spokens[stretchIndex]
					aloudJoinedSay = joinedSay
					aloudOffsetFromLaunch = stretchStart + spokens[stretchIndex].TimeAt(joinedSay, 0) - launchStart
					for _, cueMark := range line.cueMarks {
						inStretch := spokens[stretchIndex].TimeAt(joinedSay, cueMark.Offset)
						cues[cueMark.Name] = CueTiming{
							At:        stretchStart + inStretch - launchStart,
							Static:    !speakingDynamic,
							Stretch:   stretchIndex,
							InStretch: inStretch,
						}
					}
				} else if len(line.cueMarks) > 0 {
					inStretch := stretches[stretchIndex].Steps[stepIndex].At
					for _, cueMark := range line.cueMarks {
						cues[cueMark.Name] = CueTiming{
							At:        stretchStart + inStretch - launchStart,
							Static:    !speakingDynamic,
							Stretch:   stretchIndex,
							InStretch: inStretch,
						}
					}
				}
			}
		}

		branches := span.branches
		if sayLinesCount == 1 {
			branches = branchesInTimeWith(aloudText, branches, aloudSpoken, aloudJoinedSay, aloudOffsetFromLaunch)
		}

		resolvedBranches := make([]script.Branch, len(branches))
		var maxBranchLength time.Duration
		for branchIndex, branch := range branches {
			var now time.Duration
			known := true
			steps := make([]script.Step, len(branch.Steps))
			for stepIndex, step := range branch.Steps {
				switch {
				case step.ResolvedWait() != nil && step.ResolvedWait().Cue != "":
					wait := step.ResolvedWait()
					cue, exists := cues[wait.Cue]
					if !exists {
						return fault.Errorf("%s: no cue named %q in this parallel block", span.place, wait.Cue)
					}
					if included && known && cue.Static {
						if now > cue.At {
							return fault.Errorf("%s: branch reaches wait for cue %q at %s, after cue occurs at %s", span.place, wait.Cue, now, cue.At)
						}
						step = step.BindStaticCueWait(cue.At - now)
						now = cue.At
						if wait.Ready != nil {
							known = false
						}
					} else {
						step = step.BindDynamicCueWait()
						known = false
					}
				case step.Layer != nil && step.Layer.Until != "":
					cue, exists := cues[step.Layer.Until]
					if !exists {
						return fault.Errorf("%s: no cue named %q in this parallel block", span.place, step.Layer.Until)
					}
					if !cue.Static {
						return fault.Errorf("%s: layer %q until cue %q cannot target a cue after a dynamic ready step in the speaking branch", span.place, step.Layer.Name, step.Layer.Until)
					}
					if included && known {
						if now > cue.At {
							return fault.Errorf("%s: branch reaches layer %q until cue %q at %s, after cue occurs at %s", span.place, step.Layer.Name, step.Layer.Until, now, cue.At)
						}
						step = step.BindLayerOver(cue.At - now)
						now = cue.At
					}
				case step.Play != nil && step.Play.Wait:
					now += time.Duration(loaded.Sounds[step.Play.Sound].Duration)
				case step.Act() != nil:
					length, isKnown := step.Act().Length()
					if isKnown {
						now += length
					} else {
						known = false
					}
				}
				steps[stepIndex] = step
			}
			resolvedBranches[branchIndex] = script.Branch{Steps: steps}
			maxBranchLength = max(maxBranchLength, now)
		}

		launchStep := &stretches[span.launchStretch].Steps[span.launchStep]
		launchStep.Branches = resolvedBranches
		launchStep.Parallel = &ParallelPlan{
			Id:     span.id,
			Cues:   cues,
			JoinAt: Position{Stretch: span.lastStretch, Step: span.lastStep + 1},
		}

		if !included {
			continue
		}

		nextSpokenIndex := -1
		if span.launchStretch == span.lastStretch {
			for index := span.lastStep + 1; index < len(stretches[span.lastStretch].Steps); index++ {
				if stretches[span.lastStretch].Steps[index].Speaks {
					nextSpokenIndex = index
					break
				}
			}
		}
		if nextSpokenIndex >= 0 {
			untilNext := stretches[span.lastStretch].Steps[nextSpokenIndex].At - launchStep.At
			if spokens[span.lastStretch].Length > 0 && maxBranchLength > untilNext {
				return fault.Errorf("%s: its parallel actions take %s but the next say starts %s after it; add a wait step to split the stretch", span.place, maxBranchLength, untilNext)
			}
			continue
		}

		speakingTotal := stretchStartAt(stretches, span.lastStretch) + stretches[span.lastStretch].Length + stretches[span.lastStretch].Linger - launchStart
		if maxBranchLength > speakingTotal {
			excess := maxBranchLength - speakingTotal
			stretches[span.lastStretch].Length += excess
			for index := span.lastStep + 1; index < len(stretches[span.lastStretch].Steps); index++ {
				if groups[span.lastStretch].lines[index].parallelId == 0 && !stretches[span.lastStretch].Steps[index].Speaks {
					stretches[span.lastStretch].Steps[index].At = stretches[span.lastStretch].Length
				}
			}
		}
	}
	return nil
}

func branchesInTimeWith(text string, branches []script.Branch, spoken speech.Spoken, joinedSay speech.JoinedSay, offsetFromLaunch time.Duration) []script.Branch {
	if len(branches) == 0 {
		return nil
	}
	stepStarts := spoken.TimeAt(joinedSay, 0)
	var lettersSaidAt []time.Duration
	for _, offset := range script.LettersSaid(text) {
		lettersSaidAt = append(lettersSaidAt, offsetFromLaunch+spoken.TimeAt(joinedSay, offset)-stepStarts)
	}
	timed := make([]script.Branch, len(branches))
	for index, branch := range branches {
		steps := make([]script.Step, len(branch.Steps))
		for stepIndex, step := range branch.Steps {
			steps[stepIndex] = step.InTimeWith(lettersSaidAt)
		}
		timed[index] = script.Branch{Steps: steps}
	}
	return timed
}

func maxBranchesLength(branches []script.Branch, loaded script.Script) time.Duration {
	var longest time.Duration
	for _, branch := range branches {
		var branchLength time.Duration
		for _, step := range branch.Steps {
			switch {
			case step.Play != nil && step.Play.Wait:
				branchLength += time.Duration(loaded.Sounds[step.Play.Sound].Duration)
			case step.Act() != nil:
				length, _ := step.Act().Length()
				branchLength += length
			}
		}
		longest = max(longest, branchLength)
	}
	return longest
}
