package script

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/gleno/fault"
	"github.com/gleno/jaml"
	"go.yaml.in/yaml/v3"
)

func Load(ctx context.Context, path string) (Script, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return Script{}, fault.Wrap(err, "script: finding")
	}
	text, err := os.ReadFile(path)
	if err != nil {
		return Script{}, fault.Wrap(err, "script: reading")
	}
	sandbox, err := jaml.MakeTrustedSandbox(ctx)
	if err != nil {
		return Script{}, fault.Wrap(err, "script: making the sandbox")
	}
	document, err := sandbox.MakeExpressionFromJaml(ctx, string(text))
	if err != nil {
		return Script{}, fault.Wrap(err, "script: parsing")
	}
	written, err := parseWritten(text)
	if err != nil {
		return Script{}, err
	}
	config, err := resolveConfig(ctx, document, readKeysInOrder(findMappingValue(written, "config")))
	if err != nil {
		return Script{}, err
	}
	loaded, err := jaml.Resolve[Script](withConfig(ctx, config), document)
	if err != nil {
		return Script{}, fault.Wrap(err, "script: resolving")
	}
	loaded.config = config
	loaded.readyForms = newReadyForms()
	loaded.placeBeside(path)
	if err := loaded.validate(ctx, sandbox, written); err != nil {
		return Script{}, err
	}
	return loaded, nil
}

func (script Script) ReadStep(ctx context.Context, written string) (Step, error) {
	node, err := parseWritten([]byte(written))
	if err != nil {
		return Step{}, fault.Wrap(err, "step")
	}
	sandbox, err := jaml.MakeTrustedSandbox(ctx)
	if err != nil {
		return Step{}, fault.Wrap(err, "step: making the sandbox")
	}
	document, err := sandbox.MakeExpressionFromJaml(ctx, written)
	if err != nil {
		return Step{}, fault.Wrap(err, "step: parsing")
	}
	step, err := jaml.Resolve[Step](withConfig(ctx, script.config), document)
	if err != nil {
		return Step{}, fault.Wrap(err, "step: resolving")
	}
	var problems []string
	place := _Place{path: "step", problems: &problems}
	reportUnknownKeys(place, _Written{node: node, shape: reflect.TypeFor[Step]()})
	check := _Check{ctx: ctx, script: &script, sandbox: sandbox}
	layerCandidates := map[string][]_SceneLayer{}
	addCandidate := func(candidate _SceneLayer) {
		for _, existing := range layerCandidates[candidate.name] {
			if existing.isBrowser == candidate.isBrowser && existing.template == candidate.template {
				return
			}
		}
		layerCandidates[candidate.name] = append(layerCandidates[candidate.name], candidate)
	}
	if check.overlayTemplate(BuiltinPointer) == "" {
		addCandidate(_SceneLayer{name: BuiltinPointer, isPointer: true, visible: true})
	}
	for _, overlay := range script.Moviefilm.Overlays {
		addCandidate(_SceneLayer{name: overlay.Name, template: overlay.Template, isPointer: overlay.Name == BuiltinPointer, visible: true})
	}
	for _, scene := range script.Moviefilm.Scenes {
		for _, layer := range scene.Layers {
			name := layer.LayerName()
			if layer.Browser != nil {
				addCandidate(_SceneLayer{name: name, isBrowser: true, visible: true})
			} else if layer.Template != "" {
				addCandidate(_SceneLayer{name: name, template: layer.Template, isPointer: name == BuiltinPointer, visible: true})
			}
		}
	}
	sceneState := &_SceneCheck{
		hasBrowser:      true,
		layers:          map[string]_SceneLayer{},
		layerCandidates: layerCandidates,
		hiddenArgs:      map[string]map[string]any{},
		revealed:        map[string]bool{},
		seenMarks:       map[string]string{},
	}
	check.step(place, sceneState, &step, node, false)
	if step.Anchor != nil || step.Say != nil || step.Play != nil || step.Parallel != nil {
		place.report("live /act accepts a single layer, wait, click, type, key, scroll or open step")
	}
	if len(problems) > 0 {
		return Step{}, fault.Errorf("%s", strings.Join(problems, "; "))
	}
	return step, nil
}

func withConfig(ctx context.Context, config map[string]any) context.Context {
	return jaml.WithValues(ctx, map[string]any{"config": config})
}

func resolveConfig(ctx context.Context, document *jaml.Expression, keys []string) (map[string]any, error) {
	config := map[string]any{}
	for _, key := range keys {
		value, err := jaml.Resolve[any](withConfig(ctx, config), document.At("config", key))
		if err != nil {
			return nil, fault.Wrap(err, "script: resolving config")
		}
		config[key] = value
	}
	return config, nil
}

func parseWritten(text []byte) (*yaml.Node, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(text, &document); err != nil {
		return nil, fault.Wrap(err, "script: parsing")
	}
	if len(document.Content) == 0 {
		return &yaml.Node{Kind: yaml.MappingNode}, nil
	}
	return document.Content[0], nil
}

func derefNode(node *yaml.Node) *yaml.Node {
	for node != nil && node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	return node
}

func readKeysInOrder(mapping *yaml.Node) []string {
	mapping = derefNode(mapping)
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}
	var keys []string
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		keys = append(keys, mapping.Content[index].Value)
	}
	return keys
}

func findMappingValue(mapping *yaml.Node, key string) *yaml.Node {
	mapping = derefNode(mapping)
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value == key {
			return derefNode(mapping.Content[index+1])
		}
	}
	return nil
}

func findSequenceItem(sequence *yaml.Node, index int) *yaml.Node {
	sequence = derefNode(sequence)
	if sequence == nil || sequence.Kind != yaml.SequenceNode || index < 0 || index >= len(sequence.Content) {
		return nil
	}
	return derefNode(sequence.Content[index])
}

func (script *Script) placeBeside(path string) {
	directory := filepath.Dir(path)
	script.directory = directory
	script.path = path
	beside := func(file string) string {
		if file == "" || filepath.IsAbs(file) {
			return file
		}
		return filepath.Join(directory, file)
	}
	for name, template := range script.Templates {
		template.Jsx = beside(template.Jsx)
		script.Templates[name] = template
	}
}
