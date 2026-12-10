# tree-sitter-nix Go binding

Source: https://github.com/numtide/tree-sitter-nix at `v0.5.0` (MIT).
This copy contains only the Go binding and its C inputs. The cgo include path
is the only change: the scanner uses `<tree_sitter/parser.h>` and needs the
module's `src` directory on its compiler include path. The grammar and scanner
are unchanged. The highlight query and its notice live in `insight/syntax/queries`.

When the upstream module supplies the include path, remove the replacement
and verify the Nix fixture on Windows and Linux with the normal syntax suite.
