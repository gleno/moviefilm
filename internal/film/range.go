package film

import (
	"context"
	"maps"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/script"
)

type ResolvedAnchor struct {
	SceneIndex int
	StepIndex  int
}

type ResolvedPoint struct {
	SceneIndex int
	Position   Position
	Offset     time.Duration
	FromLive   bool
}

type PlannedRange struct {
	HurryScenes []ScenePlay
	Scenes      []PlannedScene
	FromLabel   string
	ToLabel     string
}

func FindAnchor(loaded script.Script, name string) (ResolvedAnchor, bool) {
	for sceneIndex, scene := range loaded.Moviefilm.Scenes {
		if scene.Id == name {
			return ResolvedAnchor{SceneIndex: sceneIndex, StepIndex: 0}, true
		}
		for stepIndex, step := range scene.Steps {
			if step.Anchor != nil && *step.Anchor == name {
				return ResolvedAnchor{SceneIndex: sceneIndex, StepIndex: stepIndex}, true
			}
		}
	}
	return ResolvedAnchor{}, false
}

func FoldStateBefore(loaded script.Script, targetScene int) ([]FoldedLayer, map[string]FoldedLayer) {
	overlayMap := map[string]*FoldedLayer{}
	var overlayOrder []string
	for _, overlay := range loaded.Moviefilm.Overlays {
		folded := FoldedLayer{
			Name:      overlay.Name,
			Template:  overlay.Template,
			Arguments: maps.Clone(overlay.Arguments),
			State:     defaultState(loaded, overlay.Template, overlay.State),
			Visible:   overlay.Visible(),
			Place:     overlay.Place,
		}
		overlayMap[overlay.Name] = &folded
		overlayOrder = append(overlayOrder, overlay.Name)
	}
	if _, hasPointer := overlayMap[script.BuiltinPointer]; !hasPointer {
		pointer := FoldedLayer{Name: script.BuiltinPointer, Visible: false}
		overlayMap[script.BuiltinPointer] = &pointer
		overlayOrder = append(overlayOrder, script.BuiltinPointer)
	}

	var prevSceneLayers map[string]*FoldedLayer
	for sceneIndex := 0; sceneIndex < targetScene && sceneIndex < len(loaded.Moviefilm.Scenes); sceneIndex++ {
		scene := loaded.Moviefilm.Scenes[sceneIndex]
		currentLayers := map[string]*FoldedLayer{}
		for _, layer := range scene.Layers {
			if layer.Browser != nil {
				continue
			}
			if layer.Keep != "" {
				if prior, ok := prevSceneLayers[layer.Keep]; ok {
					copied := cloneFolded(*prior)
					applyLayerDecl(&copied, layer)
					currentLayers[copied.Name] = &copied
				}
				continue
			}
			folded := FoldedLayer{
				Name:      layer.Name,
				Template:  layer.Template,
				Arguments: maps.Clone(layer.Arguments),
				State:     defaultState(loaded, layer.Template, layer.State),
				Visible:   layer.Visible(),
				Place:     layer.Place,
			}
			currentLayers[folded.Name] = &folded
		}
		foldSteps(scene.Steps, currentLayers, overlayMap)
		prevSceneLayers = currentLayers
	}

	overlays := make([]FoldedLayer, 0, len(overlayOrder))
	for _, name := range overlayOrder {
		overlays = append(overlays, cloneFolded(*overlayMap[name]))
	}
	kept := map[string]FoldedLayer{}
	for name, layer := range prevSceneLayers {
		kept[name] = cloneFolded(*layer)
	}
	return overlays, kept
}

func defaultState(loaded script.Script, templateName string, explicit string) string {
	if explicit != "" {
		return explicit
	}
	if states := loaded.Templates[templateName].States; len(states) > 0 {
		return states[0]
	}
	return ""
}

func cloneFolded(layer FoldedLayer) FoldedLayer {
	layer.Arguments = maps.Clone(layer.Arguments)
	return layer
}

func applyLayerDecl(target *FoldedLayer, layer script.Layer) {
	if len(layer.Arguments) > 0 {
		if target.Arguments == nil {
			target.Arguments = map[string]any{}
		}
		maps.Copy(target.Arguments, layer.Arguments)
	}
	if layer.State != "" {
		target.State = layer.State
	}
	if layer.Show != nil {
		target.Visible = *layer.Show
	}
	if layer.Place != nil {
		target.Place = layer.Place
	}
}

func foldSteps(steps []script.Step, sceneLayers map[string]*FoldedLayer, overlays map[string]*FoldedLayer) {
	for _, step := range steps {
		if step.Layer != nil {
			update := *step.Layer
			target := sceneLayers[update.Name]
			if target == nil {
				target = overlays[update.Name]
			}
			if target != nil {
				if len(update.Arguments) > 0 {
					if target.Arguments == nil {
						target.Arguments = map[string]any{}
					}
					maps.Copy(target.Arguments, update.Arguments)
				}
				if update.State != "" {
					target.State = update.State
				}
				if update.Show != nil {
					target.Visible = *update.Show
				}
				if update.At != "" {
					target.At = update.At
				}
			}
		}
		for _, branch := range step.Parallel {
			foldSteps(branch.Steps, sceneLayers, overlays)
		}
	}
}

func BrowserScenesToHurryBefore(loaded script.Script, targetScene int) []int {
	if targetScene <= 0 || targetScene >= len(loaded.Moviefilm.Scenes) {
		return nil
	}
	browserName := make([]string, targetScene+1)
	isNew := make([]bool, targetScene+1)
	for index := 0; index <= targetScene; index++ {
		for _, layer := range loaded.Moviefilm.Scenes[index].Layers {
			if layer.Browser != nil {
				browserName[index] = layer.Name
				isNew[index] = true
				break
			}
			if index > 0 && browserName[index-1] != "" && layer.Keep == browserName[index-1] {
				browserName[index] = browserName[index-1]
				break
			}
		}
	}
	if browserName[targetScene] == "" || isNew[targetScene] {
		return nil
	}
	var hurried []int
	for earlier := targetScene - 1; earlier >= 0; earlier-- {
		if browserName[earlier] != browserName[targetScene] {
			break
		}
		hurried = append([]int{earlier}, hurried...)
		if isNew[earlier] {
			break
		}
	}
	return hurried
}

func PlanRange(ctx context.Context, chosen *script.Range) (PlannedRange, error) {
	loaded := ioc.GetProvided[script.Script](ctx)
	if chosen == nil {
		scenes, err := Plan(ctx)
		if err != nil {
			return PlannedRange{}, err
		}
		return PlannedRange{Scenes: scenes}, nil
	}
	if chosen.Scene != "" {
		return planSingleScene(ctx, loaded, chosen.Scene)
	}
	if chosen.From != nil && chosen.From.HasAnchor && chosen.From.Anchor == "here" {
		return PlannedRange{}, fault.Errorf("range starting at %q requires a live studio session", "here")
	}
	if chosen.To != nil && chosen.To.HasAnchor && chosen.To.Anchor == "here" {
		return PlannedRange{}, fault.Errorf("range ending at %q requires a live studio session", "here")
	}
	if needsFullTimeline(*chosen) {
		return planTimeRange(ctx, loaded, *chosen)
	}
	return planAnchorRange(ctx, loaded, *chosen)
}

func needsFullTimeline(chosen script.Range) bool {
	if chosen.RelativeTo != nil {
		return true
	}
	if chosen.From != nil && (!chosen.From.HasAnchor || chosen.From.Offset != 0) {
		return true
	}
	if chosen.To != nil && (!chosen.To.HasAnchor || chosen.To.Offset != 0) {
		return true
	}
	return false
}

func planSingleScene(ctx context.Context, loaded script.Script, sceneId string) (PlannedRange, error) {
	for index, scene := range loaded.Moviefilm.Scenes {
		if scene.Id == sceneId {
			planned, err := PlanScene(ctx, index, scene)
			if err != nil {
				return PlannedRange{}, fault.Wrapf(err, "moviefilm.scenes[%d]", index)
			}
			overlays, kept := FoldStateBefore(loaded, index)
			planned.ScenePlay.Overlays = overlays
			if index > 0 {
				planned.ScenePlay.KeptLayers = kept
			}
			plannedScenes := []PlannedScene{planned}
			markEdgeFades(loaded, plannedScenes)
			return PlannedRange{
				HurryScenes: BuildHurryScenes(loaded, index),
				Scenes:      plannedScenes,
				FromLabel:   sceneId,
				ToLabel:     sceneId,
			}, nil
		}
	}
	return PlannedRange{}, fault.Errorf("no scene with id %q", sceneId)
}

func planAnchorRange(ctx context.Context, loaded script.Script, chosen script.Range) (PlannedRange, error) {
	scenes := loaded.Moviefilm.Scenes
	fromScene, fromAnchor := 0, ""
	fromLabel, toLabel := "start", "end"
	if chosen.From != nil && chosen.From.Anchor != "start" {
		if chosen.From.Anchor == "end" {
			return PlannedRange{}, fault.Errorf("range starts at end and is empty")
		}
		found, ok := FindAnchor(loaded, chosen.From.Anchor)
		if !ok {
			return PlannedRange{}, fault.Errorf("no anchor or scene named %q", chosen.From.Anchor)
		}
		fromScene = found.SceneIndex
		if scenes[fromScene].Id != chosen.From.Anchor {
			fromAnchor = chosen.From.Anchor
		}
		fromLabel = chosen.From.Anchor
	}

	toScene, toAnchor := len(scenes), ""
	if chosen.To != nil && chosen.To.Anchor != "end" {
		if chosen.To.Anchor == "start" {
			return PlannedRange{}, fault.Errorf("range ends at start and is empty")
		}
		found, ok := FindAnchor(loaded, chosen.To.Anchor)
		if !ok {
			return PlannedRange{}, fault.Errorf("no anchor or scene named %q", chosen.To.Anchor)
		}
		toScene = found.SceneIndex
		if scenes[toScene].Id != chosen.To.Anchor {
			toAnchor = chosen.To.Anchor
		}
		toLabel = chosen.To.Anchor
	}

	if toScene < fromScene {
		return PlannedRange{}, fault.Errorf("range %s..%s is reversed", fromLabel, toLabel)
	}
	if toScene == fromScene && toAnchor == "" {
		return PlannedRange{}, fault.Errorf("range %s..%s is empty", fromLabel, toLabel)
	}

	lastIncluded := toScene
	if toAnchor == "" {
		lastIncluded = toScene - 1
	}
	if lastIncluded < fromScene {
		return PlannedRange{}, fault.Errorf("range %s..%s is empty", fromLabel, toLabel)
	}

	var planned []PlannedScene
	for index := fromScene; index <= lastIncluded; index++ {
		scene := scenes[index]
		lines, err := _LineReader{script: loaded}.readScene(scene)
		if err != nil {
			return PlannedSceneListErr(err, index)
		}
		groups := groupLines(lines)
		var fromPos Position
		var skipBefore *int
		if index == fromScene && fromAnchor != "" {
			pos, ok := findAnchorInGroups(groups, fromAnchor)
			if !ok {
				return PlannedRange{}, fault.Errorf("anchor %q not found in scene %d", fromAnchor, index)
			}
			fromPos = pos
			s := pos.Stretch
			skipBefore = &s
		}
		var toPos *Position
		var skipAfter *int
		if index == toScene && toAnchor != "" {
			position, ok := findAnchorInGroups(groups, toAnchor)
			if !ok {
				return PlannedRange{}, fault.Errorf("anchor %q not found in scene %d", toAnchor, index)
			}
			if index == fromScene && !fromPos.Before(position) {
				return PlannedRange{}, fault.Errorf("range %s..%s is empty or reversed", fromLabel, toLabel)
			}
			if position == (Position{}) && index != fromScene {
				continue
			}
			toPos = &position
			endStretch := position.Stretch
			if position.Step == 0 {
				endStretch = position.Stretch - 1
			}
			skipAfter = &endStretch
		}
		plannedScene, err := planSceneScoped(ctx, index, scene, skipBefore, skipAfter)
		if err != nil {
			return PlannedRange{}, fault.Wrapf(err, "moviefilm.scenes[%d]", index)
		}
		plannedScene.ScenePlay.From = fromPos
		plannedScene.ScenePlay.To = toPos
		overlays, kept := FoldStateBefore(loaded, index)
		plannedScene.ScenePlay.Overlays = overlays
		if index > 0 {
			plannedScene.ScenePlay.KeptLayers = kept
		}
		if hasStepsInSlice(plannedScene.ScenePlay) {
			planned = append(planned, plannedScene)
		}
	}
	if len(planned) == 0 {
		return PlannedRange{}, fault.Errorf("range %s..%s is empty", fromLabel, toLabel)
	}
	shareTracks(planned)
	markEdgeFades(loaded, planned)
	return PlannedRange{
		HurryScenes: BuildHurryScenes(loaded, planned[0].SceneIndex),
		Scenes:      planned,
		FromLabel:   fromLabel,
		ToLabel:     toLabel,
	}, nil
}

func PlannedSceneListErr(err error, index int) (PlannedRange, error) {
	return PlannedRange{}, fault.Wrapf(err, "moviefilm.scenes[%d]", index)
}

func planTimeRange(ctx context.Context, loaded script.Script, chosen script.Range) (PlannedRange, error) {
	allScenes, err := Plan(ctx)
	if err != nil {
		return PlannedRange{}, err
	}
	totalDuration := totalFilmLength(allScenes)
	fromTime := time.Duration(0)
	fromLabel := "start"
	if chosen.From != nil {
		resolved, err := ResolvePointTime(allScenes, *chosen.From)
		if err != nil {
			return PlannedRange{}, err
		}
		fromTime = clampDuration(resolved, 0, totalDuration)
		fromLabel = formatPointLabel(*chosen.From)
	}
	toTime := totalDuration
	toLabel := "end"
	if chosen.RelativeTo != nil {
		toTime = clampDuration(fromTime+*chosen.RelativeTo, 0, totalDuration)
		toLabel = "+" + chosen.RelativeTo.String()
	} else if chosen.To != nil {
		resolved, err := ResolvePointTime(allScenes, *chosen.To)
		if err != nil {
			return PlannedRange{}, err
		}
		toTime = clampDuration(resolved, 0, totalDuration)
		toLabel = formatPointLabel(*chosen.To)
	}
	if toTime <= fromTime {
		return PlannedRange{}, fault.Errorf("range %s..%s is empty or reversed", fromLabel, toLabel)
	}

	var planned []PlannedScene
	var cursor time.Duration
	for _, scene := range allScenes {
		length := scene.ScenePlay.TotalLength()
		sceneEnd := cursor + length
		if !sceneInTimeRange(cursor, length, fromTime, toTime) {
			cursor = sceneEnd
			continue
		}
		sliced := scene
		sliced.Tracks = cloneTracks(scene.Tracks)
		if fromTime > cursor {
			pos, rem := locateTimeInScene(scene.ScenePlay, fromTime-cursor)
			sliced.ScenePlay.From = pos
			sliced.ScenePlay.FromOffset = rem
		}
		if toTime < sceneEnd {
			position, remainder := locateEndTimeInScene(scene.ScenePlay, toTime-cursor)
			sliced.ScenePlay.To = &position
			sliced.ScenePlay.ToOffset = &remainder
		}
		overlays, kept := FoldStateBefore(loaded, sliced.SceneIndex)
		sliced.ScenePlay.Overlays = overlays
		if sliced.SceneIndex > 0 {
			sliced.ScenePlay.KeptLayers = kept
		}
		planned = append(planned, sliced)
		cursor = sceneEnd
	}
	if len(planned) == 0 {
		return PlannedRange{}, fault.Errorf("range %s..%s is empty", fromLabel, toLabel)
	}
	shareTracks(planned)
	markEdgeFades(loaded, planned)
	return PlannedRange{
		HurryScenes: BuildHurryScenes(loaded, planned[0].SceneIndex),
		Scenes:      planned,
		FromLabel:   fromLabel,
		ToLabel:     toLabel,
	}, nil
}

func sceneInTimeRange(cursor time.Duration, length time.Duration, fromTime time.Duration, toTime time.Duration) bool {
	if length == 0 {
		return cursor >= fromTime && cursor < toTime
	}
	return cursor+length > fromTime && cursor < toTime
}

func cloneTracks(tracks []*Track) []*Track {
	if len(tracks) == 0 {
		return nil
	}
	cloned := make([]*Track, len(tracks))
	for index, track := range tracks {
		if track != nil {
			copied := *track
			cloned[index] = &copied
		}
	}
	return cloned
}

func ResolvePointTime(scenes []PlannedScene, point script.Point) (time.Duration, error) {
	if !point.HasAnchor {
		return point.Offset, nil
	}
	if point.Anchor == "start" {
		return point.Offset, nil
	}
	if point.Anchor == "end" {
		return totalFilmLength(scenes) + point.Offset, nil
	}
	var cursor time.Duration
	for _, scene := range scenes {
		if scene.ScenePlay.Scene.Id == point.Anchor {
			return cursor + point.Offset, nil
		}
		for _, anchor := range scene.Anchors {
			if anchor.Name == point.Anchor {
				return cursor + anchor.At + point.Offset, nil
			}
		}
		cursor += scene.ScenePlay.TotalLength()
	}
	return 0, fault.Errorf("no anchor or scene named %q", point.Anchor)
}

func LocatePoint(scenes []PlannedScene, point script.Point) (ResolvedPoint, error) {
	if point.HasAnchor && point.Anchor == "here" {
		return ResolvedPoint{FromLive: true, Offset: point.Offset}, nil
	}
	if point.HasAnchor && point.Offset == 0 {
		if len(scenes) == 0 {
			return ResolvedPoint{}, fault.Errorf("script has no scenes")
		}
		if point.Anchor == "start" {
			return ResolvedPoint{SceneIndex: scenes[0].SceneIndex}, nil
		}
		if point.Anchor == "end" {
			last := scenes[len(scenes)-1]
			return ResolvedPoint{SceneIndex: last.SceneIndex, Position: last.ScenePlay.End()}, nil
		}
		for _, scene := range scenes {
			if scene.ScenePlay.Scene.Id == point.Anchor {
				return ResolvedPoint{SceneIndex: scene.SceneIndex}, nil
			}
			for _, anchor := range scene.Anchors {
				if anchor.Name == point.Anchor {
					return ResolvedPoint{SceneIndex: scene.SceneIndex, Position: anchor.Position}, nil
				}
			}
		}
		return ResolvedPoint{}, fault.Errorf("no anchor or scene named %q", point.Anchor)
	}
	targetTime, err := ResolvePointTime(scenes, point)
	if err != nil {
		return ResolvedPoint{}, err
	}
	total := totalFilmLength(scenes)
	targetTime = clampDuration(targetTime, 0, total)
	var cursor time.Duration
	for index, scene := range scenes {
		length := scene.ScenePlay.TotalLength()
		if targetTime < cursor+length || (length == 0 && targetTime == cursor) || index == len(scenes)-1 {
			pos, rem := locateTimeInScene(scene.ScenePlay, targetTime-cursor)
			return ResolvedPoint{SceneIndex: scene.SceneIndex, Position: pos, Offset: rem}, nil
		}
		cursor += length
	}
	return ResolvedPoint{}, fault.Errorf("script has no scenes")
}

func locateTimeInScene(scenePlay ScenePlay, at time.Duration) (Position, time.Duration) {
	if at <= 0 {
		return Position{}, 0
	}
	var cursor time.Duration
	for stretchIndex, stretch := range scenePlay.Stretches {
		stretchTotal := stretch.Length + stretch.Linger
		if at < cursor+stretchTotal {
			within := at - cursor
			if len(stretch.Steps) == 0 {
				return Position{Stretch: stretchIndex}, within
			}
			chosenStep := 0
			for stepIndex, stepPlay := range stretch.Steps {
				if stepPlay.At <= within {
					chosenStep = stepIndex
				}
			}
			rem := max(within-stretch.Steps[chosenStep].At, 0)
			return Position{Stretch: stretchIndex, Step: chosenStep}, rem
		}
		cursor += stretchTotal
	}
	return scenePlay.End(), 0
}

func locateEndTimeInScene(scenePlay ScenePlay, at time.Duration) (Position, time.Duration) {
	if at <= 0 {
		return Position{}, 0
	}
	var cursor time.Duration
	for stretchIndex, stretch := range scenePlay.Stretches {
		stretchTotal := stretch.Length + stretch.Linger
		if at < cursor+stretchTotal || (stretchTotal == 0 && at == cursor) {
			within := at - cursor
			if len(stretch.Steps) == 0 {
				return Position{Stretch: stretchIndex}, within
			}
			for stepIndex, stepPlay := range stretch.Steps {
				if stepPlay.At >= within {
					if stepPlay.At == within || stepIndex == 0 {
						return Position{Stretch: stretchIndex, Step: stepIndex}, 0
					}
					previousIndex := stepIndex - 1
					return Position{Stretch: stretchIndex, Step: previousIndex}, within - stretch.Steps[previousIndex].At
				}
			}
			lastIndex := len(stretch.Steps) - 1
			return Position{Stretch: stretchIndex, Step: lastIndex}, within - stretch.Steps[lastIndex].At
		}
		cursor += stretchTotal
	}
	return scenePlay.End(), 0
}

func totalFilmLength(scenes []PlannedScene) time.Duration {
	var total time.Duration
	for _, scene := range scenes {
		total += scene.ScenePlay.TotalLength()
	}
	return total
}

func clampDuration(value time.Duration, low time.Duration, high time.Duration) time.Duration {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

func formatPointLabel(point script.Point) string {
	if !point.HasAnchor {
		return point.Offset.String()
	}
	if point.Offset == 0 {
		return point.Anchor
	}
	if point.Offset > 0 {
		return point.Anchor + "+" + point.Offset.String()
	}
	return point.Anchor + point.Offset.String()
}

func findAnchorInGroups(groups []_SpokenGroup, anchor string) (Position, bool) {
	for stretchIndex, group := range groups {
		for stepIndex, line := range group.lines {
			if line.stepPlay.Anchor == anchor {
				return Position{Stretch: stretchIndex, Step: stepIndex}, true
			}
		}
	}
	return Position{}, false
}

func hasStepsInSlice(scenePlay ScenePlay) bool {
	if scenePlay.To == nil {
		return scenePlay.From.Stretch < len(scenePlay.Stretches)
	}
	if scenePlay.ToOffset != nil && *scenePlay.ToOffset > 0 {
		return true
	}
	return scenePlay.From.Before(*scenePlay.To)
}

func BuildHurryScenes(loaded script.Script, targetScene int) []ScenePlay {
	indices := BrowserScenesToHurryBefore(loaded, targetScene)
	var plays []ScenePlay
	for _, sceneIndex := range indices {
		lines, err := _LineReader{script: loaded}.readScene(loaded.Moviefilm.Scenes[sceneIndex])
		if err != nil {
			continue
		}
		var steps []StepPlay
		for _, line := range lines {
			steps = append(steps, line.stepPlay)
		}
		overlays, kept := FoldStateBefore(loaded, sceneIndex)
		plays = append(plays, ScenePlay{
			Scene:      loaded.Moviefilm.Scenes[sceneIndex],
			SceneIndex: sceneIndex,
			Overlays:   overlays,
			KeptLayers: kept,
			Stretches:  []Stretch{{Steps: steps}},
		})
	}
	return plays
}

func PlanLiveRange(loaded script.Script, allScenes []PlannedScene, from ResolvedPoint, chosen script.Range) (PlannedRange, error) {
	if from.SceneIndex < 0 || from.SceneIndex >= len(allScenes) {
		return PlannedRange{}, fault.Errorf("live scene index %d out of range", from.SceneIndex)
	}
	var fromTime time.Duration
	for index := 0; index < from.SceneIndex; index++ {
		fromTime += allScenes[index].ScenePlay.TotalLength()
	}
	fromTime += allScenes[from.SceneIndex].ScenePlay.PlannedTimeAt(from.Position) + from.Offset
	totalDuration := totalFilmLength(allScenes)
	fromTime = clampDuration(fromTime, 0, totalDuration)

	toTime := totalDuration
	toLabel := "end"
	if chosen.RelativeTo != nil {
		toTime = clampDuration(fromTime+*chosen.RelativeTo, 0, totalDuration)
		toLabel = "+" + chosen.RelativeTo.String()
	} else if chosen.To != nil {
		resolved, err := ResolvePointTime(allScenes, *chosen.To)
		if err != nil {
			return PlannedRange{}, err
		}
		toTime = clampDuration(resolved, 0, totalDuration)
		toLabel = formatPointLabel(*chosen.To)
	}
	if toTime <= fromTime {
		return PlannedRange{}, fault.Errorf("range here..%s is empty or reversed", toLabel)
	}

	var planned []PlannedScene
	var cursor time.Duration
	for _, scene := range allScenes {
		length := scene.ScenePlay.TotalLength()
		sceneEnd := cursor + length
		if !sceneInTimeRange(cursor, length, fromTime, toTime) || (length == 0 && from.Offset >= 0 && scene.SceneIndex < from.SceneIndex) {
			cursor = sceneEnd
			continue
		}
		sliced := scene
		sliced.Tracks = cloneTracks(scene.Tracks)
		if len(planned) == 0 && from.Offset == 0 && sliced.SceneIndex == from.SceneIndex {
			sliced.ScenePlay.From = from.Position
			sliced.ScenePlay.FromOffset = 0
			sliced.ScenePlay.FromLive = true
		} else if fromTime > cursor {
			pos, rem := locateTimeInScene(scene.ScenePlay, fromTime-cursor)
			sliced.ScenePlay.From = pos
			sliced.ScenePlay.FromOffset = rem
		}
		if toTime < sceneEnd {
			position, remainder := locateEndTimeInScene(scene.ScenePlay, toTime-cursor)
			sliced.ScenePlay.To = &position
			sliced.ScenePlay.ToOffset = &remainder
		}
		overlays, kept := FoldStateBefore(loaded, sliced.SceneIndex)
		sliced.ScenePlay.Overlays = overlays
		if sliced.SceneIndex > 0 {
			sliced.ScenePlay.KeptLayers = kept
		}
		planned = append(planned, sliced)
		cursor = sceneEnd
	}
	if len(planned) == 0 {
		return PlannedRange{}, fault.Errorf("range here..%s is empty", toLabel)
	}
	shareTracks(planned)
	markEdgeFades(loaded, planned)
	var hurry []ScenePlay
	if !planned[0].ScenePlay.FromLive {
		hurry = BuildHurryScenes(loaded, planned[0].SceneIndex)
	}
	return PlannedRange{
		HurryScenes: hurry,
		Scenes:      planned,
		FromLabel:   "here",
		ToLabel:     toLabel,
	}, nil
}

func markEdgeFades(loaded script.Script, planned []PlannedScene) {
	if len(planned) == 0 {
		return
	}
	for index := range planned {
		if planned[index].ScenePlay.To == nil {
			continue
		}
		var kept []*Track
		for _, track := range planned[index].Tracks {
			if track != nil && track.End == script.EndExit {
				continue
			}
			kept = append(kept, track)
		}
		planned[index].Tracks = kept
	}
	first := &planned[0]
	if first.SceneIndex > 0 || first.ScenePlay.From.Stretch > 0 || first.ScenePlay.From.Step > 0 || first.ScenePlay.FromOffset > 0 {
		var prevTracks map[string]script.AudioTrack
		if first.SceneIndex > 0 {
			prevTracks = mergeAudioTracks(loaded, loaded.Moviefilm.Scenes[first.SceneIndex-1])
		}
		for _, track := range first.Tracks {
			if track == nil || track.End == script.EndExit {
				continue
			}
			if first.ScenePlay.From.Stretch > 0 || first.ScenePlay.From.Step > 0 || first.ScenePlay.FromOffset > 0 {
				track.OmitFadeIn = true
			} else if prev, ok := prevTracks[track.Name]; ok && prev.End != script.EndExit && prev.Sound == track.SoundName && prev.Loudness() == track.Volume {
				track.OmitFadeIn = true
			}
		}
	}
	last := &planned[len(planned)-1]
	cutMid := last.ScenePlay.To != nil
	hasNext := last.SceneIndex+1 < len(loaded.Moviefilm.Scenes)
	var nextTracks map[string]script.AudioTrack
	if hasNext {
		nextTracks = mergeAudioTracks(loaded, loaded.Moviefilm.Scenes[last.SceneIndex+1])
	}
	for _, track := range last.Tracks {
		if track == nil || track.End == script.EndExit {
			continue
		}
		if cutMid {
			track.OmitFadeOut = true
		} else if next, ok := nextTracks[track.Name]; ok && next.End != script.EndExit && next.Sound == track.SoundName && next.Loudness() == track.Volume {
			track.OmitFadeOut = true
		}
	}
}
