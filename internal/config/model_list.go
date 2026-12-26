package config

import (
	"encoding/json"

	"gopkg.in/yaml.v3"
)

// ModelList is an ordered list of model IDs, "" for none. It is a string, the
// list's own JSON, so that Craft and Crafts stay comparable with ==.
type ModelList string

// NewModelList is the list of ids, as given: nothing here judges one.
func NewModelList(ids ...string) ModelList {
	if len(ids) == 0 {
		return ""
	}
	b, _ := json.Marshal(ids)
	return ModelList(b)
}

// IDs is the list's model IDs in order, nil for none.
func (l ModelList) IDs() []string {
	var ids []string
	_ = json.Unmarshal([]byte(l), &ids)
	return ids
}

// Or is every model a craft may run: the list's, or model alone where there is
// no list, nil for neither.
func (l ModelList) Or(model string) []string {
	if ids := l.IDs(); len(ids) > 0 || model == "" {
		return ids
	}
	return []string{model}
}

func (l ModelList) MarshalYAML() (any, error) { return l.IDs(), nil }

func (l *ModelList) UnmarshalYAML(n *yaml.Node) error {
	var ids []string
	if err := n.Decode(&ids); err != nil {
		return err
	}
	*l = NewModelList(ids...)
	return nil
}

func (l ModelList) MarshalJSON() ([]byte, error) { return json.Marshal(l.IDs()) }

func (l *ModelList) UnmarshalJSON(data []byte) error {
	var ids []string
	if err := json.Unmarshal(data, &ids); err != nil {
		return err
	}
	*l = NewModelList(ids...)
	return nil
}
