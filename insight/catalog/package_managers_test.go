package catalog

import (
	"reflect"
	"strings"
	"testing"
)

func TestPackageManagerRecipesPreserveCatalogIdentities(t *testing.T) {
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		pkg, command string
		want         PackageManagerRecipe
	}{
		{"ansible-language-server", "ansible-language-server", PackageManagerRecipe{
			Kind: "npm", Manager: "npm", Registry: "npm registry", Runtime: "Node.js", Manifest: "package.json",
			Name:        "@ansible/ansible-language-server",
			ProgramKind: "npm", Program: "ansible-language-server", Qualifiers: map[string]string{},
		}},
		{"perlnavigator", "perlnavigator", PackageManagerRecipe{
			Kind: "npm", Manager: "npm", Registry: "npm registry", Runtime: "Node.js", Manifest: "package.json",
			Name:        "perlnavigator-server",
			ProgramKind: "node", Program: "node_modules/perlnavigator-server/out/server.js", Qualifiers: map[string]string{},
		}},
		{"python-lsp-server", "pylsp", PackageManagerRecipe{
			Kind: "pypi", Manager: "pip", Registry: "PyPI", Runtime: "Python 3",
			Name:        "python-lsp-server",
			ProgramKind: "pypi", Program: "pylsp", Qualifiers: map[string]string{"extra": "all"},
		}},
		{"cue", "cue", PackageManagerRecipe{
			Kind: "golang", Manager: "go", Registry: "Go module proxy", Runtime: "Go",
			Name: "cuelang.org/go", Subpath: "cmd/cue",
			ProgramKind: "golang", Program: "cue", Qualifiers: map[string]string{},
		}},
		{"beancount-language-server", "beancount-language-server", PackageManagerRecipe{
			Kind: "cargo", Manager: "cargo", Registry: "Cargo registry", Runtime: "Rust",
			Name:        "beancount-language-server",
			ProgramKind: "cargo", Program: "beancount-language-server",
			Qualifiers: map[string]string{"repository_url": "https://github.com/polarmutex/beancount-language-server"},
		}},
	} {
		t.Run(tc.pkg, func(t *testing.T) {
			p, ok := c.Package(tc.pkg)
			if !ok {
				t.Fatal("catalog package is missing")
			}
			got, ok := p.PackageManagerFor(tc.command)
			// The version follows the pinned mason registry, which must stay
			// current (tools/catalogimport TestMasonPinIsCurrent); it must
			// be the one the package names.
			if !ok || got.Version == "" || !strings.Contains(p.Source.ID, "@"+got.Version) {
				t.Fatalf("recipe = %+v, %v; want the version of %s", got, ok, p.Source.ID)
			}
			tc.want.Version = got.Version
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("recipe = %+v; want %+v", got, tc.want)
			}
			got.Qualifiers["mutated"] = "value"
			again, ok := p.PackageManagerFor(tc.command)
			if !ok || !reflect.DeepEqual(again, tc.want) {
				t.Fatal("returned recipe aliases its catalog data")
			}
		})
	}
}

func TestPackageManagerRecipesRejectUnsafeOrAmbiguousMetadata(t *testing.T) {
	for _, tc := range []struct{ source, bin string }{
		{"pkg:npm/../../escape@1.0", "npm:server"},
		{"pkg:npm/%40scope/name@1.0?extra=unknown", "npm:server"},
		{"pkg:pypi/name@1.0?extra=a&extra=b", "pypi:server"},
		{"pkg:pypi/name@1.0?extra=all%3Btouch", "pypi:server"},
		{"pkg:cargo/name@1.0?repository_url=https://user:pass@example.test/repo", "cargo:server"},
		{"pkg:cargo/name@1.0?repository_url=https%3A%2F%2Fexample.test%2Frepo%3Ftoken%3Dsecret", "cargo:server"},
		{"pkg:golang/example.test/mod@v1.0.0#../escape", "golang:server"},
		{"pkg:npm/name@1.0", "node:../../escape"},
		{"pkg:npm/name@1.0", "npm:--danger"},
		{"pkg:npm/name@1.0", "cargo:server"},
		{"pkg:npm/name", "npm:server"},
		{"pkg:unknown/name@1.0", "unknown:server"},
	} {
		p := Package{Source: Source{ID: tc.source}, Bin: map[string]string{"server": tc.bin}}
		if recipe, ok := p.PackageManagerFor("server"); ok {
			t.Fatalf("unsafe metadata accepted: %q %q => %+v", tc.source, tc.bin, recipe)
		}
	}
}

func TestEmbeddedPackageManagerProgramsHaveDescriptions(t *testing.T) {
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{"npm": 0, "pypi": 0, "golang": 0, "cargo": 0}
	for name := range c.packages {
		p, ok := c.Package(name)
		if !ok {
			t.Fatalf("missing package %s", name)
		}
		kind := p.Source.Type()
		if _, supported := seen[kind]; !supported {
			continue
		}
		for command := range p.Bin {
			if _, ok := p.PackageManagerFor(command); !ok {
				t.Errorf("%s: no metadata for %s from %s", name, command, p.Source.ID)
			}
			seen[kind]++
		}
	}
	for kind, count := range seen {
		if count == 0 {
			t.Errorf("catalog has no %s programs", kind)
		}
	}
}
