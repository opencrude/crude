package syntax

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"crude/types/syntaxdata"
)

func TestExpandedNativeSyntaxCorpus(t *testing.T) {
	for _, tc := range []struct {
		language syntaxdata.LanguageID
		path     string
		source   string
		marks    map[string]syntaxdata.Kind
	}{
		{"bash", "build.sh", `# build
if [ "$MODE" = "café" ]; then
  printf '%s\n' "$MODE"
fi
`, map[string]syntaxdata.Kind{"if": Keyword, "# build": Comment, "\"café\"": String}},
		{"c", "unit.c", `// café
int sum(int a, int b) { return a + b; }
`, map[string]syntaxdata.Kind{"int": Type, "sum": Function, "// café": Comment}},
		{"c-sharp", "Main.cs", `// test
public class Program { public string Name { get; set; } = "café"; }
`, map[string]syntaxdata.Kind{"class": Keyword, "\"café\"": String, "// test": Comment}},
		{"cmake", "CMakeLists.txt", `# test
cmake_minimum_required(VERSION 3.28)
project(crude)
message(STATUS "café")
`, map[string]syntaxdata.Kind{"project": Builtin, "# test": Comment, "\"café\"": String}},
		{"cpp", "unit.cpp", `// test
template <class T> T add(T a, T b) { return a + b; }
int value = add(1, 2);
`, map[string]syntaxdata.Kind{"template": Keyword, "int": Type, "// test": Comment}},
		{"css", "style.css", `/* test */
.card { color: red; padding: 8px; }
`, map[string]syntaxdata.Kind{"/* test */": Comment, "color": Property, "8": Number}},
		{"dart", "main.dart", `// test
class Greeter { String greet() => 'café'; }
`, map[string]syntaxdata.Kind{"class": Keyword, "'café'": String, "// test": Comment}},
		{"dockerfile", "Dockerfile", `# test
FROM alpine:3.22
RUN ["echo", "café"]
`, map[string]syntaxdata.Kind{"FROM": Keyword, "# test": Comment}},
		{"hcl", "main.tf", `# test
resource "example" "web" { count = 2 }
output "text" { value = "café" }
`, map[string]syntaxdata.Kind{"# test": Comment, "\"café\"": String, "2": Number}},
		{"html", "page.html", `<!-- test -->
<main class="café">Text</main>
`, map[string]syntaxdata.Kind{"main": Tag, "class": Attribute, "<!-- test -->": Comment}},
		{"java", "Main.java", `// test
class Greeter { String greet() { return "café"; } }
`, map[string]syntaxdata.Kind{"class": Keyword, "\"café\"": String, "// test": Comment}},
		{"json", "tsconfig.json", `// test
{"compilerOptions": {"checkJs": true}, "value": 1}
`, map[string]syntaxdata.Kind{"compilerOptions": String, "1": Number, "// test": Comment}},
		{"kotlin", "build.gradle.kts", `// test
fun greet(name: String): String = "café $name"
`, map[string]syntaxdata.Kind{"fun": Keyword, "café ": String, "// test": Comment}},
		{"lua", "init.lua", `-- test
local function greet() return "café" end
`, map[string]syntaxdata.Kind{"local": Keyword, "\"café\"": String, "-- test": Comment}},
		{"make", "Makefile", `# test
message := $(strip café )
all:
	@echo $(message)
`, map[string]syntaxdata.Kind{"# test": Comment, "strip": Keyword}},
		{"nix", "flake.nix", `# test
let name = "café"; in { inherit name; }
`, map[string]syntaxdata.Kind{"# test": Comment, "let": Keyword, "\"café\"": String}},
		{"objc", "Greeter.m", `// test
#import <Foundation/Foundation.h>
@interface Greeter : NSObject
- (NSString *)greet;
@end
@implementation Greeter
- (NSString *)greet { return @"café"; }
@end
`, map[string]syntaxdata.Kind{"@interface": Keyword, "greet": Function, "// test": Comment}},
		{"php", "index.php", `<?php
// test
function greet(): string { return 'café'; }
`, map[string]syntaxdata.Kind{"function": Keyword, "'café'": String, "// test": Comment}},
		{"powershell", "deploy.ps1", `# test
function Say-Hello($Name) {
  Write-Output "café $Name"
}
`, map[string]syntaxdata.Kind{"function": Keyword, "$Name": Variable, "# test": Comment}},
		{"r", "analysis.R", `# test
greet <- function(name) paste("café", name)
`, map[string]syntaxdata.Kind{"function": Keyword, "# test": Comment, "\"café\"": String}},
		{"ruby", "Gemfile", `# test
def greeting(name)
  "café #{name}"
end
`, map[string]syntaxdata.Kind{"def": Keyword, "café ": String, "# test": Comment}},
		{"rust", "lib.rs", `// test
pub fn greet() -> &'static str { "café" }
`, map[string]syntaxdata.Kind{"fn": Keyword, "\"café\"": String, "// test": Comment}},
		{"sql", "schema.sql", `-- test
SELECT 'café' AS name FROM users WHERE id = 1;
`, map[string]syntaxdata.Kind{"SELECT": Keyword, "'café'": String, "-- test": Comment}},
		{"swift", "Package.swift", `// test
func greet(_ name: String) -> String { "café \(name)" }
`, map[string]syntaxdata.Kind{"func": Keyword, "café ": String, "// test": Comment}},
		{"toml", "Cargo.toml", `# test
[package]
name = "café"
edition = "2024"
`, map[string]syntaxdata.Kind{"edition": Property, "\"café\"": String, "# test": Comment}},
		{"xml", "app.csproj", `<!-- test -->
<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><RootNamespace>Café</RootNamespace></PropertyGroup></Project>
`, map[string]syntaxdata.Kind{"Project": Tag, "Sdk": Attribute, "<!-- test -->": Comment}},
		{"yaml", "compose.yaml", `# test
services:
  web:
    image: "café"
`, map[string]syntaxdata.Kind{"services": Property, "# test": Comment, "\"café\"": String}},
		{"zig", "build.zig", `// test
pub fn greet() []const u8 { return "café"; }
`, map[string]syntaxdata.Kind{"fn": Keyword, "\"café\"": String, "// test": Comment}},
	} {
		t.Run(string(tc.language), func(t *testing.T) {
			source := strings.ReplaceAll(tc.source, "\n", "\r\n")
			language, ok := LanguageForSource(tc.path, []byte(source))
			if !ok || language != tc.language {
				t.Errorf("%q selects %q, want %q", tc.path, language, tc.language)
			}
			session := newTestSession(t, tc.language)
			first := parseTest(t, session, 1, source)
			if first.HasError || len(first.Selections) == 0 {
				t.Fatalf("expected a clean source tree: %+v", first.Problems)
			}
			for text, kind := range tc.marks {
				requireKind(t, source, first, text, kind)
			}
			edited := strings.ReplaceAll(source, "café", "日本語")
			if edited == source {
				edited = strings.Replace(source, "test", "edited", 1)
			}
			if edited == source {
				t.Fatal("fixture did not exercise an edit")
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := session.Parse(ctx, 2, []byte(edited)); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancelled parse: %v", err)
			}
			next := parseTest(t, session, 2, edited)
			fresh := parseTest(t, newTestSession(t, tc.language), 2, edited)
			if next.HasError || !reflect.DeepEqual(next, fresh) {
				t.Fatal("cancelled and incremental edit differs from clean parse")
			}
			restored := parseTest(t, session, 3, source)
			first.Revision = restored.Revision
			if !reflect.DeepEqual(first, restored) {
				t.Fatal("restoring source did not restore syntax and structure")
			}
		})
	}
}
