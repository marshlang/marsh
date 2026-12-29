; Comments
(comment) @comment

; Strings and chars
(string_literal) @string
(verbatim_string_literal) @string
(raw_string_literal) @string
(interpolated_string_expression) @string
(character_literal) @string

; Numbers
(integer_literal) @number
(real_literal) @number

; Booleans and null
(boolean_literal) @boolean
(null_literal) @constant.builtin

; Attributes (@error)
(attribute_list) @attribute

; Types and declarations
(class_declaration name: (identifier) @type)
(record_declaration name: (identifier) @type)
(interface_declaration name: (identifier) @type)
(enum_declaration name: (identifier) @type)
(generic_name (identifier) @type)
(predefined_type) @type.builtin

; Functions and methods
(method_declaration name: (identifier) @function.method)
(invocation_expression
  function: (identifier) @function)
(invocation_expression
  function: (member_access_expression
    name: (identifier) @function.method))

; Properties and fields
(property_declaration name: (identifier) @property)
(parameter name: (identifier) @variable.parameter)

; Keywords (C# grammar + Marsh-specific identifiers)
[
  "abstract"
  "as"
  "base"
  "break"
  "class"
  "continue"
  "else"
  "enum"
  "for"
  "foreach"
  "if"
  "in"
  "interface"
  "is"
  "new"
  "override"
  "record"
  "return"
  "static"
  "this"
  "var"
  "virtual"
  "when"
  "while"
] @keyword

((identifier) @keyword
  (#any-of? @keyword "pub" "priv" "prot" "use" "fail" "defer" "spawn" "or" "match"))

((identifier) @type.builtin
  (#any-of? @type.builtin "int" "float" "bool" "char" "string" "void" "any" "List" "Map" "Func" "Task" "Chan" "IoError" "ParseError"))

; Operators
[
  "+"
  "-"
  "*"
  "/"
  "%"
  "="
  "+="
  "-="
  "*="
  "/="
  "%="
  "=="
  "!="
  "<"
  "<="
  ">"
  ">="
  "&&"
  "||"
  "!"
  "?"
  "??"
  "=>"
  "++"
  "--"
  ".."
] @operator

; Punctuation
[
  "("
  ")"
  "{"
  "}"
  "["
  "]"
] @punctuation.bracket

[
  ","
  ";"
  ":"
  "."
] @punctuation.delimiter
