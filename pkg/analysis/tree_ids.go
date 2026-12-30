package analysis

import treesitter "github.com/tree-sitter/go-tree-sitter"

// This file centralizes the numeric tree-sitter node-kind and field IDs used by
// the hot extraction and local-resolution paths. Comparing numeric IDs avoids
// the per-call `C.GoString` conversion of Node.Kind and the per-call
// `C.CString` allocation of Node.ChildByFieldName. Every ID is resolved once
// from the PHP language during package initialization, so helpers that receive
// nodes from Parse (including direct unit tests that never call
// ExtractSymbolsTreeSitter) always observe the initialized values.
//
// Only node kinds that exist as named kinds in the PHP grammar are cached here.
// Anonymous-only names (`as`, `clone`, `const`, `function`, `static`) and
// missing names (`const_usage`, `match_arm`, `match_default`, `usage`) resolve
// to 0 with IdForNodeKind(name, true), so they must never be compared
// numerically against a node: ID 0 is not a node kind and would risk matching
// unintended nodes. Code that checked one of those names keeps its exact
// string comparison, unless the check is provably unreachable (for example
// `static` compared against a named child, since `static` is an anonymous
// token and NamedChild only yields named nodes).
var (
	kindIDAbstractModifier               uint16
	kindIDAnonymousClass                 uint16
	kindIDAnonymousFunction              uint16
	kindIDAnonymousFunctionUseClause     uint16
	kindIDArgument                       uint16
	kindIDArguments                      uint16
	kindIDArrowFunction                  uint16
	kindIDAssignmentExpression           uint16
	kindIDAttribute                      uint16
	kindIDAugmentedAssignmentExpression  uint16
	kindIDBaseClause                     uint16
	kindIDBinaryExpression               uint16
	kindIDBoolean                        uint16
	kindIDByRef                          uint16
	kindIDCaseStatement                  uint16
	kindIDCastType                       uint16
	kindIDCatchClause                    uint16
	kindIDClassConstantAccessExpression  uint16
	kindIDClassDeclaration               uint16
	kindIDClassInterfaceClause           uint16
	kindIDCloneExpression                uint16
	kindIDColonBlock                     uint16
	kindIDComment                        uint16
	kindIDCompoundStatement              uint16
	kindIDConditionalExpression          uint16
	kindIDDeclarationList                uint16
	kindIDDefaultStatement               uint16
	kindIDDoStatement                    uint16
	kindIDElseClause                     uint16
	kindIDElseIfClause                   uint16
	kindIDEmptyStatement                 uint16
	kindIDEscapeSequence                 uint16
	kindIDEnumDeclaration                uint16
	kindIDError                          uint16
	kindIDFinalModifier                  uint16
	kindIDFloat                          uint16
	kindIDFinallyClause                  uint16
	kindIDForStatement                   uint16
	kindIDForeachStatement               uint16
	kindIDFormalParameters               uint16
	kindIDFunctionCallExpression         uint16
	kindIDFunctionDefinition             uint16
	kindIDHeredocEnd                     uint16
	kindIDHeredocStart                   uint16
	kindIDIfStatement                    uint16
	kindIDInteger                        uint16
	kindIDInterfaceDeclaration           uint16
	kindIDListLiteral                    uint16
	kindIDMatchBlock                     uint16
	kindIDMatchConditionalExpression     uint16
	kindIDMatchDefaultExpression         uint16
	kindIDMatchExpression                uint16
	kindIDMemberAccessExpression         uint16
	kindIDMemberCallExpression           uint16
	kindIDMethodDeclaration              uint16
	kindIDName                           uint16
	kindIDNamedType                      uint16
	kindIDNamespaceDefinition            uint16
	kindIDNamespaceName                  uint16
	kindIDNamespaceUseClause             uint16
	kindIDNamespaceUseDeclaration        uint16
	kindIDNamespaceUseGroup              uint16
	kindIDNowdocString                   uint16
	kindIDNull                           uint16
	kindIDOperation                      uint16
	kindIDNullsafeMemberAccessExpression uint16
	kindIDNullsafeMemberCallExpression   uint16
	kindIDObjectCreationExpression       uint16
	kindIDPair                           uint16
	kindIDParenthesizedExpression        uint16
	kindIDPhpEndTag                      uint16
	kindIDPhpTag                         uint16
	kindIDPrimitiveType                  uint16
	kindIDPropertyDeclaration            uint16
	kindIDPropertyElement                uint16
	kindIDPropertyPromotionParameter     uint16
	kindIDQualifiedName                  uint16
	kindIDReadonlyModifier               uint16
	kindIDReferenceModifier              uint16
	kindIDRelativeName                   uint16
	kindIDRelativeScope                  uint16
	kindIDReturnStatement                uint16
	kindIDScopedCallExpression           uint16
	kindIDScopedPropertyAccessExpression uint16
	kindIDSimpleParameter                uint16
	kindIDStaticModifier                 uint16
	kindIDStringContent                  uint16
	kindIDSubscriptExpression            uint16
	kindIDSwitchBlock                    uint16
	kindIDSwitchStatement                uint16
	kindIDText                           uint16
	kindIDTraitDeclaration               uint16
	kindIDTryStatement                   uint16
	kindIDUseDeclaration                 uint16
	kindIDUseInsteadOfClause             uint16
	kindIDVariableName                   uint16
	kindIDVariadicParameter              uint16
	kindIDVariadicPlaceholder            uint16
	kindIDVariadicUnpacking              uint16
	kindIDVarModifier                    uint16
	kindIDVisibilityModifier             uint16
	kindIDWhileStatement                 uint16
)

var (
	fieldIDAlias            uint16
	fieldIDAlternative      uint16
	fieldIDArguments        uint16
	fieldIDBody             uint16
	fieldIDCondition        uint16
	fieldIDConsequence      uint16
	fieldIDDefaultValue     uint16
	fieldIDFunction         uint16
	fieldIDInitialize       uint16
	fieldIDLeft             uint16
	fieldIDName             uint16
	fieldIDObject           uint16
	fieldIDOperator         uint16
	fieldIDParameters       uint16
	fieldIDPrefix           uint16
	fieldIDReturnExpression uint16
	fieldIDReturnType       uint16
	fieldIDRight            uint16
	fieldIDScope            uint16
	fieldIDType             uint16
	fieldIDUpdate           uint16
)

// initTreeIDs resolves every cached node-kind and field ID once. It runs during
// package initialization, before any test or helper can observe the nodes
// produced by Parse.
func initTreeIDs() {
	lang := phpLanguage()

	kindIDAbstractModifier = lang.IdForNodeKind("abstract_modifier", true)
	kindIDAnonymousClass = lang.IdForNodeKind("anonymous_class", true)
	kindIDAnonymousFunction = lang.IdForNodeKind("anonymous_function", true)
	kindIDAnonymousFunctionUseClause = lang.IdForNodeKind("anonymous_function_use_clause", true)
	kindIDArgument = lang.IdForNodeKind("argument", true)
	kindIDArguments = lang.IdForNodeKind("arguments", true)
	kindIDArrowFunction = lang.IdForNodeKind("arrow_function", true)
	kindIDAssignmentExpression = lang.IdForNodeKind("assignment_expression", true)
	kindIDAttribute = lang.IdForNodeKind("attribute", true)
	kindIDAugmentedAssignmentExpression = lang.IdForNodeKind("augmented_assignment_expression", true)
	kindIDBaseClause = lang.IdForNodeKind("base_clause", true)
	kindIDBinaryExpression = lang.IdForNodeKind("binary_expression", true)
	kindIDBoolean = lang.IdForNodeKind("boolean", true)
	kindIDByRef = lang.IdForNodeKind("by_ref", true)
	kindIDCaseStatement = lang.IdForNodeKind("case_statement", true)
	kindIDCastType = lang.IdForNodeKind("cast_type", true)
	kindIDCatchClause = lang.IdForNodeKind("catch_clause", true)
	kindIDClassConstantAccessExpression = lang.IdForNodeKind("class_constant_access_expression", true)
	kindIDClassDeclaration = lang.IdForNodeKind("class_declaration", true)
	kindIDClassInterfaceClause = lang.IdForNodeKind("class_interface_clause", true)
	kindIDCloneExpression = lang.IdForNodeKind("clone_expression", true)
	kindIDColonBlock = lang.IdForNodeKind("colon_block", true)
	kindIDComment = lang.IdForNodeKind("comment", true)
	kindIDCompoundStatement = lang.IdForNodeKind("compound_statement", true)
	kindIDConditionalExpression = lang.IdForNodeKind("conditional_expression", true)
	kindIDDeclarationList = lang.IdForNodeKind("declaration_list", true)
	kindIDDefaultStatement = lang.IdForNodeKind("default_statement", true)
	kindIDDoStatement = lang.IdForNodeKind("do_statement", true)
	kindIDElseClause = lang.IdForNodeKind("else_clause", true)
	kindIDElseIfClause = lang.IdForNodeKind("else_if_clause", true)
	kindIDEmptyStatement = lang.IdForNodeKind("empty_statement", true)
	kindIDEscapeSequence = lang.IdForNodeKind("escape_sequence", true)
	kindIDEnumDeclaration = lang.IdForNodeKind("enum_declaration", true)
	kindIDError = lang.IdForNodeKind("ERROR", true)
	kindIDFinalModifier = lang.IdForNodeKind("final_modifier", true)
	kindIDFloat = lang.IdForNodeKind("float", true)
	kindIDFinallyClause = lang.IdForNodeKind("finally_clause", true)
	kindIDForStatement = lang.IdForNodeKind("for_statement", true)
	kindIDForeachStatement = lang.IdForNodeKind("foreach_statement", true)
	kindIDFormalParameters = lang.IdForNodeKind("formal_parameters", true)
	kindIDFunctionCallExpression = lang.IdForNodeKind("function_call_expression", true)
	kindIDFunctionDefinition = lang.IdForNodeKind("function_definition", true)
	kindIDHeredocEnd = lang.IdForNodeKind("heredoc_end", true)
	kindIDHeredocStart = lang.IdForNodeKind("heredoc_start", true)
	kindIDIfStatement = lang.IdForNodeKind("if_statement", true)
	kindIDInteger = lang.IdForNodeKind("integer", true)
	kindIDInterfaceDeclaration = lang.IdForNodeKind("interface_declaration", true)
	kindIDListLiteral = lang.IdForNodeKind("list_literal", true)
	kindIDMatchBlock = lang.IdForNodeKind("match_block", true)
	kindIDMatchConditionalExpression = lang.IdForNodeKind("match_conditional_expression", true)
	kindIDMatchDefaultExpression = lang.IdForNodeKind("match_default_expression", true)
	kindIDMatchExpression = lang.IdForNodeKind("match_expression", true)
	kindIDMemberAccessExpression = lang.IdForNodeKind("member_access_expression", true)
	kindIDMemberCallExpression = lang.IdForNodeKind("member_call_expression", true)
	kindIDMethodDeclaration = lang.IdForNodeKind("method_declaration", true)
	kindIDName = lang.IdForNodeKind("name", true)
	kindIDNamedType = lang.IdForNodeKind("named_type", true)
	kindIDNamespaceDefinition = lang.IdForNodeKind("namespace_definition", true)
	kindIDNamespaceName = lang.IdForNodeKind("namespace_name", true)
	kindIDNamespaceUseClause = lang.IdForNodeKind("namespace_use_clause", true)
	kindIDNamespaceUseDeclaration = lang.IdForNodeKind("namespace_use_declaration", true)
	kindIDNamespaceUseGroup = lang.IdForNodeKind("namespace_use_group", true)
	kindIDNowdocString = lang.IdForNodeKind("nowdoc_string", true)
	kindIDNull = lang.IdForNodeKind("null", true)
	kindIDOperation = lang.IdForNodeKind("operation", true)
	kindIDNullsafeMemberAccessExpression = lang.IdForNodeKind("nullsafe_member_access_expression", true)
	kindIDNullsafeMemberCallExpression = lang.IdForNodeKind("nullsafe_member_call_expression", true)
	kindIDObjectCreationExpression = lang.IdForNodeKind("object_creation_expression", true)
	kindIDPair = lang.IdForNodeKind("pair", true)
	kindIDParenthesizedExpression = lang.IdForNodeKind("parenthesized_expression", true)
	kindIDPhpEndTag = lang.IdForNodeKind("php_end_tag", true)
	kindIDPhpTag = lang.IdForNodeKind("php_tag", true)
	kindIDPrimitiveType = lang.IdForNodeKind("primitive_type", true)
	kindIDPropertyDeclaration = lang.IdForNodeKind("property_declaration", true)
	kindIDPropertyElement = lang.IdForNodeKind("property_element", true)
	kindIDPropertyPromotionParameter = lang.IdForNodeKind("property_promotion_parameter", true)
	kindIDQualifiedName = lang.IdForNodeKind("qualified_name", true)
	kindIDReadonlyModifier = lang.IdForNodeKind("readonly_modifier", true)
	kindIDReferenceModifier = lang.IdForNodeKind("reference_modifier", true)
	kindIDRelativeName = lang.IdForNodeKind("relative_name", true)
	kindIDRelativeScope = lang.IdForNodeKind("relative_scope", true)
	kindIDReturnStatement = lang.IdForNodeKind("return_statement", true)
	kindIDScopedCallExpression = lang.IdForNodeKind("scoped_call_expression", true)
	kindIDScopedPropertyAccessExpression = lang.IdForNodeKind("scoped_property_access_expression", true)
	kindIDSimpleParameter = lang.IdForNodeKind("simple_parameter", true)
	kindIDStaticModifier = lang.IdForNodeKind("static_modifier", true)
	kindIDStringContent = lang.IdForNodeKind("string_content", true)
	kindIDSubscriptExpression = lang.IdForNodeKind("subscript_expression", true)
	kindIDSwitchBlock = lang.IdForNodeKind("switch_block", true)
	kindIDSwitchStatement = lang.IdForNodeKind("switch_statement", true)
	kindIDText = lang.IdForNodeKind("text", true)
	kindIDTraitDeclaration = lang.IdForNodeKind("trait_declaration", true)
	kindIDTryStatement = lang.IdForNodeKind("try_statement", true)
	kindIDUseDeclaration = lang.IdForNodeKind("use_declaration", true)
	kindIDUseInsteadOfClause = lang.IdForNodeKind("use_instead_of_clause", true)
	kindIDVariableName = lang.IdForNodeKind("variable_name", true)
	kindIDVariadicParameter = lang.IdForNodeKind("variadic_parameter", true)
	kindIDVariadicPlaceholder = lang.IdForNodeKind("variadic_placeholder", true)
	kindIDVariadicUnpacking = lang.IdForNodeKind("variadic_unpacking", true)
	kindIDVarModifier = lang.IdForNodeKind("var_modifier", true)
	kindIDVisibilityModifier = lang.IdForNodeKind("visibility_modifier", true)
	kindIDWhileStatement = lang.IdForNodeKind("while_statement", true)

	fieldIDAlias = lang.FieldIdForName("alias")
	fieldIDAlternative = lang.FieldIdForName("alternative")
	fieldIDArguments = lang.FieldIdForName("arguments")
	fieldIDBody = lang.FieldIdForName("body")
	fieldIDCondition = lang.FieldIdForName("condition")
	// `consequence` is not a field in the PHP grammar and resolves to 0.
	// childByFieldID treats 0 as absent, matching ChildByFieldName returning nil
	// for a nonexistent field.
	fieldIDConsequence = lang.FieldIdForName("consequence")
	fieldIDDefaultValue = lang.FieldIdForName("default_value")
	fieldIDFunction = lang.FieldIdForName("function")
	fieldIDInitialize = lang.FieldIdForName("initialize")
	fieldIDLeft = lang.FieldIdForName("left")
	fieldIDName = lang.FieldIdForName("name")
	fieldIDObject = lang.FieldIdForName("object")
	fieldIDOperator = lang.FieldIdForName("operator")
	fieldIDParameters = lang.FieldIdForName("parameters")
	fieldIDPrefix = lang.FieldIdForName("prefix")
	fieldIDReturnExpression = lang.FieldIdForName("return_expression")
	fieldIDReturnType = lang.FieldIdForName("return_type")
	fieldIDRight = lang.FieldIdForName("right")
	fieldIDScope = lang.FieldIdForName("scope")
	fieldIDType = lang.FieldIdForName("type")
	fieldIDUpdate = lang.FieldIdForName("update")
}

func init() {
	initTreeIDs()
}

// childByFieldID returns the node's child for a precomputed field ID. A missing
// field name resolves to field ID 0; returning nil for it keeps the exact
// semantics of ChildByFieldName for a nonexistent field.
func childByFieldID(n *treesitter.Node, fieldID uint16) *treesitter.Node {
	if fieldID == 0 {
		return nil
	}
	return n.ChildByFieldId(fieldID)
}

// isScopeKindID reports whether kind opens a new variable scope.
func isScopeKindID(kindID uint16) bool {
	switch kindID {
	case kindIDFunctionDefinition, kindIDMethodDeclaration, kindIDAnonymousFunction, kindIDArrowFunction:
		return true
	}
	return false
}

// isNamedScopeKindID reports whether kind is a named function or method.
func isNamedScopeKindID(kindID uint16) bool {
	return kindID == kindIDFunctionDefinition || kindID == kindIDMethodDeclaration
}

// isClosureKindID reports whether kind is a closure or an arrow function.
func isClosureKindID(kindID uint16) bool {
	return kindID == kindIDAnonymousFunction || kindID == kindIDArrowFunction
}

// isClassLikeNodeKindID reports whether kind names a class-like declaration
// whose body can hold trait-use adaptation blocks.
func isClassLikeNodeKindID(kindID uint16) bool {
	switch kindID {
	case kindIDClassDeclaration, kindIDAnonymousClass, kindIDTraitDeclaration, kindIDEnumDeclaration, kindIDInterfaceDeclaration:
		return true
	}
	return false
}
