package canoncheck

import (
	"bytes"
	"fmt"
	"io"

	"gopkg.in/yaml.v3"
)

type fields map[string]any

func parseYAML(data []byte, budget *int) (fields, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("expected one YAML document")
	}
	nodes := 200_000
	value, err := yamlValue(doc.Content[0], 1, &nodes, budget)
	if err != nil {
		return nil, err
	}
	m, ok := value.(fields)
	if !ok {
		return nil, fmt.Errorf("expected a YAML mapping")
	}
	return m, nil
}

// Keep scalar spelling, as the reference compiler does. The record schema
// interprets values such as inventory IDs and dates.
func yamlValue(n *yaml.Node, depth int, nodes, budget *int) (any, error) {
	*nodes--
	*budget--
	if *nodes < 0 || *budget < 0 {
		return nil, fmt.Errorf("YAML node budget exceeded")
	}
	if n.Anchor != "" || n.Kind == yaml.AliasNode || n.Style&yaml.TaggedStyle != 0 {
		return nil, fmt.Errorf("anchors, aliases and explicit tags are forbidden at line %d", n.Line)
	}
	if depth > 32 && n.Kind != yaml.ScalarNode {
		return nil, fmt.Errorf("YAML nesting deeper than 32")
	}
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Style == 0 && (n.Value == "" || n.Value == "~" || n.Value == "null") {
			return nil, nil
		}
		return n.Value, nil
	case yaml.MappingNode:
		m := make(fields)
		for i := 0; i < len(n.Content); i += 2 {
			key := n.Content[i]
			if _, err := yamlValue(key, depth+1, nodes, budget); err != nil {
				return nil, err
			}
			if key.Kind != yaml.ScalarNode || key.Tag == "!!merge" {
				return nil, fmt.Errorf("complex or merge key at line %d", key.Line)
			}
			if _, exists := m[key.Value]; exists {
				return nil, fmt.Errorf("duplicate YAML key %q at line %d", key.Value, key.Line)
			}
			value, err := yamlValue(n.Content[i+1], depth+1, nodes, budget)
			if err != nil {
				return nil, err
			}
			m[key.Value] = value
		}
		return m, nil
	case yaml.SequenceNode:
		list := make([]any, 0, len(n.Content))
		for _, item := range n.Content {
			value, err := yamlValue(item, depth+1, nodes, budget)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		return list, nil
	default:
		return nil, fmt.Errorf("unsupported YAML node at line %d", n.Line)
	}
}
