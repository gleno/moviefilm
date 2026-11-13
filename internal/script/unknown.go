package script

import (
	"maps"
	"reflect"
	"strings"

	"github.com/gleno/jaml"
	"go.yaml.in/yaml/v3"
)

type _Written struct {
	node  *yaml.Node
	shape reflect.Type
}

var expressionShape = reflect.TypeFor[*jaml.Expression]()

var shapesWrittenAsExpressions = map[string]reflect.Type{
	"wait": reflect.TypeFor[Wait](),
}

func reportUnknownKeys(place _Place, written _Written) {
	node, shape := written.node, written.shape
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	if shape == expressionShape {
		return
	}
	switch shape.Kind() {
	case reflect.Pointer:
		reportUnknownKeys(place, _Written{node: node, shape: shape.Elem()})
	case reflect.Slice:
		if node.Kind != yaml.SequenceNode {
			return
		}
		for index, item := range node.Content {
			reportUnknownKeys(place.index(index), _Written{node: item, shape: shape.Elem()})
		}
	case reflect.Map:
		for _, key := range readKeysInOrder(node) {
			reportUnknownKeys(place.key(key), _Written{node: findMappingValue(node, key), shape: shape.Elem()})
		}
	case reflect.Struct:
		shapes := readShapesByKey(shape)
		for _, key := range readKeysInOrder(node) {
			keyShape, isKnown := shapes[key]
			if !isKnown {
				place.key(key).report("unknown key")
				continue
			}
			reportUnknownKeys(place.key(key), _Written{node: findMappingValue(node, key), shape: keyShape})
		}
	}
}

func readShapesByKey(shape reflect.Type) map[string]reflect.Type {
	shapes := map[string]reflect.Type{}
	for index := range shape.NumField() {
		field := shape.Field(index)
		if field.Anonymous {
			maps.Copy(shapes, readShapesByKey(field.Type))
			continue
		}
		key, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if !field.IsExported() || key == "" {
			continue
		}
		shapes[key] = field.Type
		if writtenShape, isWrittenAsExpression := shapesWrittenAsExpressions[key]; isWrittenAsExpression && field.Type == expressionShape {
			shapes[key] = writtenShape
		}
	}
	return shapes
}
