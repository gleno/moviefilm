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
	script, err := jaml.Resolve[Script](withConfig(ctx, config), document)
	if err != nil {
		return Script{}, fault.Wrap(err, "script: resolving")
	}
	script.config = config
	script.placeBeside(path)
	return script, script.validate(ctx, written)
}

func (script Script) ReadAct(ctx context.Context, written string) (Act, error) {
	node, err := parseWritten([]byte(written))
	if err != nil {
		return nil, fault.Wrap(err, "action")
	}
	sandbox, err := jaml.MakeTrustedSandbox(ctx)
	if err != nil {
		return nil, fault.Wrap(err, "action: making the sandbox")
	}
	document, err := sandbox.MakeExpressionFromJaml(ctx, written)
	if err != nil {
		return nil, fault.Wrap(err, "action: parsing")
	}
	action, err := jaml.Resolve[Action](withConfig(ctx, script.config), document)
	if err != nil {
		return nil, fault.Wrap(err, "action: resolving")
	}
	var problems []string
	place := _Place{path: "action", problems: &problems}
	reportUnknownKeys(place, _Written{node: node, shape: reflect.TypeFor[Action]()})
	act := _Check{ctx: ctx, script: script}.action(place, action)
	if len(problems) > 0 {
		return nil, fault.Errorf("%s", strings.Join(problems, "; "))
	}
	return act, nil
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

func readKeysInOrder(mapping *yaml.Node) []string {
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
	if mapping.Kind != yaml.MappingNode {
		return nil
	}
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value == key {
			return mapping.Content[index+1]
		}
	}
	return nil
}

func (script *Script) placeBeside(path string) {
	directory := filepath.Dir(path)
	script.directory = directory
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
	script.Moviefilm.Output = beside(script.Moviefilm.Output)
}
