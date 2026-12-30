; Text between two JSX tags. "//" is plain text there.
((jsx_element) @place
 (#set! open "{/*")
 (#set! close "*/}"))

; JavaScript again: a tag with its attributes, and an expression in braces.
(jsx_opening_element) @code
(jsx_self_closing_element) @code
(jsx_expression) @code
