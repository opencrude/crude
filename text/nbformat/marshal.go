package nbformat

import "strconv"

// marshalCtx carries the notebook style while model values are turned back
// into JSON nodes.
type marshalCtx struct {
	st          *style
	cellOrder   []string
	outputOrder []string
}

// textNode returns multiline text as nbformat writes it: a list of lines in
// list style when split is true, otherwise one string.
func (ctx *marshalCtx) textNode(s string, split bool) *node {
	if !split || !ctx.st.lineLists {
		return stringNode(s)
	}
	lines := splitLines(s)
	items := make([]*node, len(lines))
	for i, l := range lines {
		items[i] = stringNode(l)
	}
	return arrayNode(items)
}

func intNode(v *int) *node {
	if v == nil {
		return nullNode
	}
	return numberNode(strconv.Itoa(*v))
}

func stringsNode(list []string) *node {
	items := make([]*node, len(list))
	for i, s := range list {
		items[i] = stringNode(s)
	}
	return arrayNode(items)
}

// fieldResult is the JSON of one modeled object key.
type fieldResult struct {
	n       *node
	modeled bool // the model owns the key; otherwise the saved value passes through
	emit    bool // write the key
	changed bool // the model differs from the saved value
}

// keep is the result for a value that equals its saved value. When the key
// was missing from the file, zero (if not nil) is written for a required key
// without counting as a change.
func keep(orig, zero *node) fieldResult {
	if orig != nil {
		return fieldResult{n: orig, modeled: true, emit: true}
	}
	return fieldResult{n: zero, modeled: true, emit: zero != nil}
}

// replace is the result for a changed value; nil omits the key.
func replace(n *node) fieldResult {
	return fieldResult{n: n, modeled: true, emit: n != nil, changed: true}
}

func objectResult(o *Object, orig *node) fieldResult {
	if !o.changed(orig) {
		return keep(orig, objectNode(nil))
	}
	if o.n == nil {
		return replace(objectNode(nil))
	}
	return replace(o.n)
}

// schema lists the keys a model owns in one kind of JSON object.
type schema struct {
	keys  []string
	index map[string]int
}

func newSchema(keys ...string) *schema {
	s := &schema{keys: keys, index: make(map[string]int, len(keys))}
	for i, k := range keys {
		s.index[k] = i
	}
	return s
}

// build writes the object: saved keys keep their order and unknown keys pass
// through; changed keys are replaced in place, dropped keys are removed and
// new keys follow in the given order. It returns raw itself when nothing
// changed.
func (s *schema) build(raw *node, res []fieldResult, order []string) (*node, bool) {
	changed := false
	for _, r := range res {
		changed = changed || r.changed
	}
	var present, emitted uint32
	var pairs []pair
	if raw != nil {
		pairs = make([]pair, 0, len(raw.pairs)+2)
		for _, p := range raw.pairs {
			f, ok := s.index[p.key]
			if !ok || !res[f].modeled {
				pairs = append(pairs, p)
				continue
			}
			present |= 1 << f
			r := res[f]
			if !r.changed {
				pairs = append(pairs, p)
				continue
			}
			if emitted&(1<<f) == 0 && r.emit {
				pairs = append(pairs, pair{key: p.key, keyRaw: p.keyRaw, val: r.n})
			}
			emitted |= 1 << f
		}
	}
	repaired := false
	for _, k := range order {
		f := s.index[k]
		r := res[f]
		if present&(1<<f) != 0 || !r.modeled || !r.emit {
			continue
		}
		repaired = repaired || !r.changed
		pairs = append(pairs, pair{key: k, val: r.n})
	}
	if !changed && !repaired && raw != nil {
		return raw, false
	}
	return objectNode(pairs), changed
}

// templateOrder returns the order for keys a model adds to an object: the
// order of an existing object of that kind, then the defaults.
func templateOrder(s *schema, sample *node, defaults []string) []string {
	if sample == nil {
		return defaults
	}
	order := make([]string, 0, len(s.keys))
	seen := map[string]bool{}
	for _, p := range sample.pairs {
		if _, ok := s.index[p.key]; ok && !seen[p.key] {
			seen[p.key] = true
			order = append(order, p.key)
		}
	}
	for _, k := range defaults {
		if !seen[k] {
			order = append(order, k)
		}
	}
	return order
}
