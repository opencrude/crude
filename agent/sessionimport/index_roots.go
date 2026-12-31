package sessionimport

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"slices"
	"strings"
)

type indexRoot struct {
	extra            bool
	source           Source
	spec             ReaderSpec
	path, id, prefix string
	programs         []Program
}

func (c *Catalog) indexRoots() []*indexRoot {
	roots := make(map[string]*indexRoot)
	var list []*indexRoot
	for _, src := range c.Sources {
		for _, spec := range src.Readers {
			add := func(path string, p Program, extra bool) {
				if !filepath.IsAbs(path) || strings.ContainsAny(path, "\r\n") {
					return
				}
				path = filepath.Clean(path)
				key := src.ID + "\n" + spec.Reader + "\n" + path
				r := roots[key]
				if r == nil {
					sum := sha256.Sum256([]byte(key))
					r = &indexRoot{source: src, spec: spec, path: path, id: hex.EncodeToString(sum[:]), prefix: spec.Reader + "\n" + path + "\n"}
					roots[key] = r
					list = append(list, r)
				}
				r.extra = r.extra || extra
				if p.AccountID != "" && !slices.Contains(r.programs, p) {
					r.programs = append(r.programs, p)
				}
			}
			for _, path := range spec.candidates(c.Env) {
				add(path, Program{}, false)
			}
			for _, path := range c.ExtraRoots[src.ID] {
				add(path, Program{}, true)
			}
			for _, a := range c.Accounts {
				if a.Source != src.ID {
					continue
				}
				env := c.Env
				if a.Variable != "" {
					if !filepath.IsAbs(a.Directory) || strings.Contains(a.Directory, "{{") {
						continue
					}
					env.Home = ""
					env.Getenv = func(k string) string {
						if k == a.Variable {
							return a.Directory
						}
						return ""
					}
				}
				// A program uses its configured home instead of the default.
				if env.Getenv != nil {
					for _, platform := range []string{"all", env.GOOS} {
						for _, pattern := range spec.Roots[platform] {
							if strings.HasPrefix(pattern, "$") {
								if _, ok := expandRoot(pattern, env); ok {
									env.Home = ""
								}
							}
						}
					}
				}
				for _, path := range spec.candidates(env) {
					add(path, a.Program, false)
				}
			}
		}
	}
	return list
}

// A cache can predate a privacy change. Restrict its rows before counting,
// grouping or paging, without checking the disk or opening an agent store.
type indexScope map[string]*indexRoot

func (c *Catalog) scope() indexScope {
	if c == nil {
		return nil
	}
	scope := make(indexScope)
	for _, r := range c.indexRoots() {
		scope[r.id] = r
	}
	return scope
}

func (s indexScope) allowsProblem(p Problem) bool {
	if s == nil {
		return true
	}
	for _, r := range s {
		if p.Source != r.source.ID {
			continue
		}
		if p.Kind == "missing" && !r.extra {
			continue
		}
		if rel, err := filepath.Rel(r.path, p.Path); err == nil && filepath.IsLocal(rel) {
			return true
		}
	}
	return false
}
