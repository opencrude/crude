[(line_comment) (block_comment) (shebang)] @comment
[(string_literal) (multiline_string_literal) (character_literal)] @string
(interpolation) @embedded
[(number_literal) (float_literal)] @number
((identifier) @constant
 (#any-of? @constant "true" "false" "null"))

(user_type (identifier) @type)
(class_declaration name: (identifier) @type)
(object_declaration name: (identifier) @type)
(annotation) @attribute
(function_declaration name: (identifier) @function)
(call_expression . (identifier) @function.call)
(parameter . (identifier) @variable.parameter)

[
  "package" "import" "class" "interface" "object" "fun" "val" "var"
  "typealias" "constructor" "init" "if" "else" "when" "for" "while" "do"
  "return" "throw" "try" "catch" "finally"
  "in" "is" "as" "this" "super"
] @keyword

[(class_modifier) (function_modifier) (inheritance_modifier)
 (member_modifier) (property_modifier) (visibility_modifier)] @keyword.modifier

["=" "==" "!=" "+" "-" "*" "/" "%" "&&" "||" "!" "?:" "?."] @operator
