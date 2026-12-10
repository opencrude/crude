(comment) @comment

(block . (identifier) @keyword)
(attribute . (identifier) @property)
(object_elem . (expression (variable_expr (identifier) @property)))
(function_call . (identifier) @function)
(get_attr (identifier) @property)

[
  (numeric_lit)
] @number
[(bool_lit) (null_lit)] @constant
[(string_lit) (quoted_template) (heredoc_template)] @string
[(template_interpolation) (template_directive)] @embedded
[(template_interpolation_start) (template_interpolation_end)
 (template_directive_start) (template_directive_end)] @punctuation.special

["for" "in" "if"] @keyword
["=" "==" "!=" "+" "-" "*" "/" "%" "&&" "||" "!"] @operator
