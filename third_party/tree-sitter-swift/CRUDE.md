# tree-sitter-swift Go binding

Source: https://github.com/alex-pinkus/tree-sitter-swift at
`82bb3a533e08` (`0.7.4-with-generated-files`, MIT). Only the Go binding and its
C inputs are included. The parser and scanner are unchanged. The binding
undefines the parser's `TOKEN_COUNT` before including the scanner, which
uses the same macro name for its own token count. The binding test imports
this module's actual path, rather than a path that does not exist.

The upstream default ref omits the generated parser. Switch to a Go module
pin once upstream ships the generated source and corrected binding together;
check the Windows scanner and the Swift fixture before dropping this copy.
The highlight query and its notice live in `insight/syntax/queries`.
