; Find class declarations
(class_declaration
  name: (name) @class_name
  (base_clause (qualified_name) @parent_name)?
  (class_interface_clause (qualified_name) @interface_name)*
) @class_def

; Find interface declarations
(interface_declaration
  name: (name) @interface_name
) @interface_def

; Find method declarations
(method_declaration
  name: (name) @method_name
) @method_def

; Find property declarations
(property_declaration
  (property_element
    (variable_name) @property_name
  )
) @property_def

; Find symbol usages
(qualified_name) @usage

(object_creation_expression
  (name) @usage)

(object_creation_expression
  (qualified_name) @usage)

; class constant references, e.g. Foo::class or \Ns\Foo::class
(class_constant_access_expression
  (name) @usage)

(class_constant_access_expression
  (qualified_name) @usage)
