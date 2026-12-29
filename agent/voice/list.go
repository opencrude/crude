package voice

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
)

// ModelList says how an account tells which models it serves for one job. A
// service without one has only the models of the catalog.
type ModelList struct {
	Path string `json:"path"`
	// Items is the path of the models in the answer, and ID and Name their
	// fields. Trim is a prefix that is not a part of the ID.
	Items string `json:"items,omitempty"`
	ID    string `json:"id,omitempty"`
	Name  string `json:"name,omitempty"`
	Trim  string `json:"trim,omitempty"`
	// Voices is the field with the voices of a model.
	Voices string `json:"voices,omitempty"`
	// An ID of this job holds one part of Match, and none of Skip. Each field
	// of Where must have the given value. A list for all jobs needs them.
	Match []string          `json:"match,omitempty"`
	Skip  []string          `json:"skip,omitempty"`
	Where map[string]string `json:"where,omitempty"`
}

// ListedModel is a model that an account serves.
type ListedModel struct {
	ID, Name string
	Voices   []string
}

// Models asks the account for the models of the client's service, in the
// account's order. It is empty when the provider has no such list.
func (c *Client) Models(ctx context.Context) ([]ListedModel, error) {
	list := c.service.List
	if list == nil {
		return nil, nil
	}
	u, err := c.endpoint(list.Path, false)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(ctx, http.MethodGet, u, "", nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONResponse))
	if err != nil {
		return nil, err
	}
	return list.read(data)
}

func (l ModelList) read(data []byte) ([]ListedModel, error) {
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, PlainError("The account sent a model list that Crude cannot read.")
	}
	items, _ := lookup(doc, cmp.Or(l.Items, "data"))
	rows, _ := items.([]any)
	var models []ListedModel
	for _, row := range rows {
		id := strings.TrimPrefix(lookupString(row, cmp.Or(l.ID, "id")), l.Trim)
		if id == "" || !l.has(row, id) || slices.ContainsFunc(models, func(m ListedModel) bool { return m.ID == id }) {
			continue
		}
		m := ListedModel{ID: id, Name: lookupString(row, cmp.Or(l.Name, "name"))}
		if l.Voices != "" {
			m.Voices = lookupAll(row, l.Voices)
		}
		models = append(models, m)
	}
	return models, nil
}

func (l ModelList) has(row any, id string) bool {
	in := func(part string) bool { return strings.Contains(strings.ToLower(id), part) }
	if len(l.Match) > 0 && !slices.ContainsFunc(l.Match, in) || slices.ContainsFunc(l.Skip, in) {
		return false
	}
	for path, want := range l.Where {
		if !slices.Contains(lookupAll(row, path), want) {
			return false
		}
	}
	return true
}

// lookupAll reads the strings at a dotted path. An array on the way stands for
// each of its elements.
func lookupAll(doc any, path string) []string {
	if array, ok := doc.([]any); ok {
		var all []string
		for _, element := range array {
			all = append(all, lookupAll(element, path)...)
		}
		return all
	}
	if path == "" {
		if s, ok := doc.(string); ok {
			return []string{s}
		}
		return nil
	}
	key, rest, _ := strings.Cut(path, ".")
	object, _ := doc.(map[string]any)
	value, ok := object[key]
	if !ok {
		return nil
	}
	return lookupAll(value, rest)
}
