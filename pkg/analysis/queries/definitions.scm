; Control captures: namespace/use discovery and trait-use edges are handled
; during the same query walk instead of a separate full-tree traversal.
(namespace_definition) @namespace_control
(namespace_use_declaration) @namespace_use_control
(use_declaration) @trait_use_control

; Find class declarations
; Qualified names in extends/implements clauses are captured as usages by the
; global (qualified_name) @usage pattern below; short clause names are captured
; by the dedicated (base_clause (name))/(class_interface_clause (name)) rules.
(class_declaration
  name: (name) @class_name
  (base_clause (qualified_name) @parent_name)?
)

 ; Find trait declarations
 (trait_declaration
   name: (name) @trait_name
 )
 
 ; Find enum declarations
 (enum_declaration
   name: (name) @enum_name
 )
 
; Find interface declarations
(interface_declaration
  name: (name) @interface_name
)

; Find function declarations
(function_definition
  name: (name) @function_name
)

; Find method declarations
(method_declaration
  name: (name) @method_name
)

; Find property declarations
(property_declaration
  (property_element
    (variable_name) @property_name
  )
)

; Constructor promoted properties are properties too
(property_promotion_parameter
  name: (variable_name) @property_name
)

; By-reference promoted parameters wrap the variable_name in a by_ref node.
; Capture the inner variable so its range and declared type match ordinary
; promoted properties.
(property_promotion_parameter
  name: (by_ref (variable_name) @property_name)
)

; Find symbol usages
(qualified_name) @usage

; Type hints (parameters, return types, properties, union/nullable types)
(named_type (name) @usage)

(object_creation_expression
  (name) @usage)

; class constant references (capture class part for imports, constant part separately)
(class_constant_access_expression
  (name) @usage
  (name) @const_usage)

(class_constant_access_expression
  (qualified_name)
  (name) @const_usage)

; Static method calls, e.g. Foo::bar() or \Ns\Foo::bar()
(scoped_call_expression
  (name) @usage)

; Bare unqualified function calls, e.g. helper()
(function_call_expression
  function: (name) @usage)

; Every namespace import clause emits its canonical imported-name row here.
; The extractor validates the enclosing declaration/group and ignores
; malformed clauses so aliases and usages are never invented.
(namespace_use_clause) @import_clause

; Static property access, e.g. Foo::$property or \Ns\Foo::$property
(scoped_property_access_expression
  (name) @usage)

; Dynamic method calls, e.g. $obj->method() or $this->method()
(member_call_expression
  (name) @usage)

; Nullsafe dynamic method calls, e.g. $obj?->method() or $this?->method()
(nullsafe_member_call_expression
  (name) @usage)

; Dynamic property access, e.g. $obj->property or $this->property
(member_access_expression
  name: (name) @usage)

(nullsafe_member_access_expression
  name: (name) @usage)

; Attributes/Annotations (PHP 8+)
(attribute
  (name) @usage)

; Catch blocks with class names
(catch_clause
  (type_list
    (named_type (name) @usage)))

; Extends / implements clauses may use short names
(base_clause (name) @usage)
(class_interface_clause (name) @usage)

; Trait use inside class
(use_declaration (name) @usage)

; Instanceof expressions - right side of binary_expression
(binary_expression
  (name) @usage)
