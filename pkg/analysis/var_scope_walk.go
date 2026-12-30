package analysis

import treesitter "github.com/tree-sitter/go-tree-sitter"

func (r *localResolver) walk(n *treesitter.Node) {
	if n == nil {
		return
	}
	if r.astDeps != nil {
		if r.astDeps.consumePruned(n) {
			r.astDeps.mute++
			r.walkBody(n)
			r.astDeps.mute--
			return
		}
		r.astDeps.scanIntegratedNode(n)
	}
	r.walkBody(n)
}

// scansSkippedSubtrees reports whether any collector needs a subtree the
// resolver's custom walkers do not visit. Dependency collection stays muted
// inside pruned subtrees, while fused function-call collection always runs.
func (r *localResolver) scansSkippedSubtrees() bool {
	if r.functionCalls != nil {
		return true
	}
	return r.astDeps != nil && r.astDeps.mute == 0
}

// walkSkippedSubtree covers a subtree the resolver's custom walkers skip: it
// collects dependency effects with the same scanner and pruning rules as the
// standalone collector when Pass 1 collection is active, and collects
// function-call spans when fused Pass 2 collection is active. The two
// collectors share no state, so dependency scanning order and mute behavior are
// unchanged.
func (r *localResolver) walkSkippedSubtree(n *treesitter.Node) {
	if n == nil {
		return
	}
	if r.astDeps != nil && r.astDeps.mute == 0 {
		r.astDeps.walkStandalone(n)
	}
	if r.functionCalls != nil {
		r.functionCalls.walkSubtree(n)
	}
}

func (r *localResolver) walkBody(n *treesitter.Node) {
	kindID := n.KindId()
	if r.functionCalls != nil {
		r.functionCalls.recordNode(n, kindID)
	}
	switch kindID {
	case kindIDFunctionDefinition, kindIDMethodDeclaration, kindIDAnonymousFunction, kindIDArrowFunction:
		r.walkFunction(n)
		return
	case kindIDClassDeclaration, kindIDInterfaceDeclaration, kindIDTraitDeclaration, kindIDEnumDeclaration:
		old := r.class
		r.class = declaredClassName(n, r.doc, r.ns)
		r.walkChildren(n)
		r.class = old
		return
	case kindIDAnonymousClass:
		r.walkAnonymousClass(n)
		return
	case kindIDAssignmentExpression:
		r.walkAssignment(n, false)
		return
	case kindIDAugmentedAssignmentExpression:
		r.walkAssignment(n, true)
		return
	case kindIDIfStatement:
		r.walkIf(n)
		return
	case kindIDWhileStatement, kindIDForStatement, kindIDDoStatement, kindIDForeachStatement:
		r.walkLoop(n)
		return
	case kindIDSwitchStatement, kindIDMatchExpression:
		r.walkSwitch(n)
		return
	case kindIDTryStatement:
		r.walkTry(n)
		return
	case kindIDMemberCallExpression, kindIDNullsafeMemberCallExpression:
		r.recordMethodCall(n)
	case kindIDMemberAccessExpression, kindIDNullsafeMemberAccessExpression:
		r.recordPropertyAccess(n)
	case kindIDScopedCallExpression:
		r.recordScopedCall(n)
	case kindIDScopedPropertyAccessExpression:
		r.recordScopedPropertyAccess(n)
	}

	r.walkChildren(n)
}

func (r *localResolver) walkChildren(n *treesitter.Node) {
	count := n.NamedChildCount()
	for i := uint(0); i < count; i++ {
		r.walk(n.NamedChild(i))
	}
}

func declaredClassName(n *treesitter.Node, doc *Document, ns *NamespaceInfo) string {
	nameNode := childByFieldID(n, fieldIDName)
	if nameNode == nil {
		return ""
	}
	return resolveDeclarationNameWithNamespace(nodeText(nameNode, doc.Content), ns, "")
}

// functionScopeContext is the single declaration-context classification for a
// function-like scope. It is shared by the type-inference scope walker and by
// extractor provisional-owner decisions so both agree on which
// function_definition nodes are parser-recovered class methods versus genuine
// nested functions.
type functionScopeContext struct {
	// class is the nearest named class-like declaration that owns the scope.
	// It is empty when no class-like ancestor exists or when an anonymous-class
	// body boundary is crossed first.
	class string
	// recovered reports that a function_definition is a class method recovered
	// from a malformed class body (preceded by a modifier ERROR sibling).
	recovered bool
	// static reports whether the scope itself is static, including a static
	// modifier carried by a recovered method's modifier ERROR sibling.
	static bool
}

// classifyFunctionScope classifies a function-like node using the one recovery
// heuristic: a function_definition is a recovered class method only when a
// named class-like declaration encloses it without crossing an anonymous-class
// body and its immediate previous named sibling is an ERROR containing only
// declaration modifiers.
func classifyFunctionScope(n *treesitter.Node, doc *Document, ns *NamespaceInfo) functionScopeContext {
	if n == nil {
		return functionScopeContext{}
	}
	ctx := functionScopeContext{
		class:  enclosingNamedClass(n, doc, ns),
		static: scopeIsStatic(n),
	}
	if n.KindId() == kindIDFunctionDefinition {
		recovered, recoveredStatic := recoveredClassMethodModifiers(n)
		if recovered && ctx.class != "" {
			ctx.recovered = true
			if recoveredStatic {
				ctx.static = true
			}
		}
	}
	return ctx
}

// recoveredClassMethodModifiers inspects the immediate previous named sibling
// of a function_definition. Recovery leaves declaration modifiers in a
// preceding ERROR node; mixed, non-modifier and empty ERROR shapes are
// conservatively rejected so genuine nested functions are never promoted.
func recoveredClassMethodModifiers(fn *treesitter.Node) (recovered, static bool) {
	if fn == nil || fn.KindId() != kindIDFunctionDefinition {
		return false, false
	}
	prev := previousNamedSiblingNode(fn)
	if prev == nil || prev.KindId() != kindIDError {
		return false, false
	}
	count := prev.NamedChildCount()
	if count == 0 {
		return false, false
	}
	for i := uint(0); i < count; i++ {
		ch := prev.NamedChild(i)
		if ch == nil {
			return false, false
		}
		switch ch.KindId() {
		case kindIDVisibilityModifier, kindIDAbstractModifier, kindIDFinalModifier:
		case kindIDStaticModifier:
			static = true
		default:
			return false, false
		}
	}
	return true, static
}

func previousNamedSiblingNode(n *treesitter.Node) *treesitter.Node {
	if n == nil {
		return nil
	}
	return n.PrevNamedSibling()
}

// enclosingNamedClass returns the nearest named class-like declaration that
// owns n. An anonymous-class declaration_list boundary blocks the outer class;
// constructor arguments (siblings of declaration_list) still belong to the
// enclosing scope.
func enclosingNamedClass(n *treesitter.Node, doc *Document, ns *NamespaceInfo) string {
	if n == nil || doc == nil {
		return ""
	}
	child := n
	for parent := n.Parent(); parent != nil; parent = parent.Parent() {
		switch parent.KindId() {
		case kindIDAnonymousClass:
			if child.KindId() == kindIDDeclarationList {
				return ""
			}
		case kindIDClassDeclaration, kindIDInterfaceDeclaration, kindIDTraitDeclaration, kindIDEnumDeclaration:
			if nameNode := childByFieldID(parent, fieldIDName); nameNode != nil {
				if name := resolveDeclarationNameWithNamespace(nodeText(nameNode, doc.Content), ns, ""); name != "" {
					return name
				}
			}
		}
		child = parent
	}
	return ""
}

// scopeThisBinding derives the `$this` binding rule for a scope from the
// shared declaration context. Recovered non-static class methods bind `$this`
// to their enclosing class; recovered static methods stay unbound. All other
// scopes follow the existing thisBindingFor rules.
func scopeThisBinding(scope *treesitter.Node, ctx functionScopeContext) thisBinding {
	if scope == nil {
		return thisUnbound
	}
	if scope.KindId() == kindIDFunctionDefinition && ctx.recovered {
		if ctx.static {
			return thisUnbound
		}
		return thisFromClass
	}
	return thisBindingFor(scope, ctx.class != "")
}

// thisClassAtNode returns the class `$this` is bound to at node, walking the
// enclosing scope chain through closures, or "" when `$this` is unbound.
func thisClassAtNode(node *treesitter.Node, doc *Document, ns *NamespaceInfo) string {
	if node == nil {
		return ""
	}
	for parent := node.Parent(); parent != nil; parent = parent.Parent() {
		if !isScopeKindID(parent.KindId()) {
			continue
		}
		ctx := classifyFunctionScope(parent, doc, ns)
		switch scopeThisBinding(parent, ctx) {
		case thisUnbound:
			return ""
		case thisFromClass:
			return ctx.class
		case thisInherited:
			// Closures inherit `$this` from the enclosing scope; keep walking.
		}
	}
	return ""
}

// classScopeAtNode returns the class scope (self/static) available at node.
// Unlike `$this`, class scope survives in static methods and static closures,
// but is cut by genuine named functions and anonymous-class bodies.
func classScopeAtNode(node *treesitter.Node, doc *Document, ns *NamespaceInfo) string {
	if node == nil {
		return ""
	}
	for parent := node.Parent(); parent != nil; parent = parent.Parent() {
		kindID := parent.KindId()
		if !isScopeKindID(kindID) {
			continue
		}
		if isClosureKindID(kindID) {
			continue
		}
		ctx := classifyFunctionScope(parent, doc, ns)
		switch kindID {
		case kindIDMethodDeclaration:
			return ctx.class
		case kindIDFunctionDefinition:
			if ctx.recovered {
				return ctx.class
			}
			return ""
		}
	}
	return ""
}

// walkAnonymousClass walks an anonymous class without leaking the enclosing
// class scope into its body. The class name (and therefore any own-class
// binding) is unavailable, so `$this` and relative scopes inside its methods
// stay unbound instead of resolving against the outer class. Constructor
// arguments are evaluated in the enclosing scope.
func (r *localResolver) walkAnonymousClass(n *treesitter.Node) {
	old := r.class
	count := n.NamedChildCount()
	for i := uint(0); i < count; i++ {
		ch := n.NamedChild(i)
		if ch == nil {
			continue
		}
		if ch.KindId() == kindIDDeclarationList {
			r.class = ""
		}
		r.walk(ch)
	}
	r.class = old
}

func (r *localResolver) walkFunction(n *treesitter.Node) {
	outerEnv := r.env
	outerClass := r.class
	kindID := n.KindId()
	ctx := classifyFunctionScope(n, r.doc, r.ns)
	if kindID == kindIDFunctionDefinition {
		if ctx.recovered {
			// A parser-recovered method stays in its enclosing class scope.
			r.class = ctx.class
		} else {
			// A genuine named function declared inside a method is still a
			// global function: it does not inherit the enclosing class scope.
			r.class = ""
		}
	}

	env := ScopeTypes{}
	if kindID == kindIDArrowFunction {
		for k, v := range outerEnv {
			env[k] = v
		}
	}

	childCount := n.NamedChildCount()
	for i := uint(0); i < childCount; i++ {
		ch := n.NamedChild(i)
		switch ch.KindId() {
		case kindIDAnonymousFunctionUseClause:
			for _, name := range closureUseVariableNames(ch, r.doc.Content) {
				env[name] = outerEnv[name]
			}
		case kindIDFormalParameters:
			r.bindParams(ch, env)
		}
	}

	switch scopeThisBinding(n, ctx) {
	case thisUnbound:
		delete(env, "$this")
	case thisInherited:
		// A closure inherits $this from the scope where it is created, if any.
		if this, ok := outerEnv["$this"]; ok {
			env["$this"] = this
		}
	case thisFromClass:
		env["$this"] = namedClassType(ctx.class)
	}

	r.env = env
	if kindID == kindIDArrowFunction {
		if body := childByFieldID(n, fieldIDBody); body != nil {
			r.walk(body)
		}
	} else {
		for i := uint(0); i < childCount; i++ {
			ch := n.NamedChild(i)
			if ch.KindId() == kindIDCompoundStatement {
				r.walk(ch)
			}
		}
	}
	r.env = outerEnv
	r.class = outerClass
	if r.scansSkippedSubtrees() {
		if kindID == kindIDArrowFunction {
			body := childByFieldID(n, fieldIDBody)
			for i := uint(0); i < childCount; i++ {
				ch := n.NamedChild(i)
				if ch == nil || (body != nil && ch.Id() == body.Id()) {
					continue
				}
				r.walkSkippedSubtree(ch)
			}
		} else {
			for i := uint(0); i < childCount; i++ {
				ch := n.NamedChild(i)
				if ch == nil || ch.KindId() == kindIDCompoundStatement {
					continue
				}
				r.walkSkippedSubtree(ch)
			}
		}
	}
}

func (r *localResolver) bindParams(params *treesitter.Node, env ScopeTypes) {
	count := params.NamedChildCount()
	for i := uint(0); i < count; i++ {
		p := params.NamedChild(i)
		switch p.KindId() {
		case kindIDSimpleParameter, kindIDPropertyPromotionParameter, kindIDVariadicParameter:
		default:
			continue
		}
		name := normalizedVariableName(childByFieldID(p, fieldIDName), r.doc.Content)
		if name == "" {
			continue
		}

		var typ Type
		if typeNode := childByFieldID(p, fieldIDType); typeNode != nil {
			typ = ParseTypeExpr(nodeText(typeNode, r.doc.Content), r.ns, r.class)
		}
		if defaultNode := childByFieldID(p, fieldIDDefaultValue); defaultNode != nil {
			if typ.IsUnknown() {
				typ = r.exprType(defaultNode)
			} else {
				typ = unionTypes(typ, r.exprType(defaultNode))
			}
		}
		env[name] = typ
	}
}

func (r *localResolver) walkAssignment(n *treesitter.Node, augmented bool) {
	left := childByFieldID(n, fieldIDLeft)
	right := childByFieldID(n, fieldIDRight)

	if right != nil {
		r.walk(right)
	}

	value := Type{}
	if right != nil {
		value = r.exprType(right)
	}

	if left != nil && left.KindId() == kindIDVariableName {
		name := nodeText(left, r.doc.Content)
		if augmented {
			r.env[name] = unionTypes(r.env[name], value)
		} else {
			r.env[name] = value
		}
	} else if left != nil {
		r.walk(left)
	}

	if r.scansSkippedSubtrees() {
		leftID := nodeID(left)
		rightID := nodeID(right)
		walkLeft := left != nil && left.KindId() != kindIDVariableName
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			ch := n.NamedChild(i)
			if ch == nil {
				continue
			}
			id := ch.Id()
			if id == rightID || (walkLeft && id == leftID) {
				continue
			}
			r.walkSkippedSubtree(ch)
		}
	}
}

func (r *localResolver) walkIf(n *treesitter.Node) {
	if cond := childByFieldID(n, fieldIDCondition); cond != nil {
		r.walk(cond)
	}

	entry := cloneEnv(r.env)
	merged := cloneEnv(entry)

	if body := childByFieldID(n, fieldIDBody); body != nil {
		r.walk(body)
	}
	mergeEnvInto(merged, r.env)

	// Every elseif/else branch starts from the pre-if environment: the
	// preceding branches are alternatives, not predecessors.
	count := n.NamedChildCount()
	for i := uint(0); i < count; i++ {
		ch := n.NamedChild(i)
		switch ch.KindId() {
		case kindIDElseIfClause:
			r.env = cloneEnv(entry)
			if cond := childByFieldID(ch, fieldIDCondition); cond != nil {
				r.walk(cond)
			}
			if body := childByFieldID(ch, fieldIDBody); body != nil {
				r.walk(body)
			}
			mergeEnvInto(merged, r.env)
		case kindIDElseClause:
			r.env = cloneEnv(entry)
			r.walk(ch)
			mergeEnvInto(merged, r.env)
		}
	}

	if r.scansSkippedSubtrees() {
		condID := nodeID(childByFieldID(n, fieldIDCondition))
		bodyID := nodeID(childByFieldID(n, fieldIDBody))
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			ch := n.NamedChild(i)
			if ch == nil || ch.Id() == condID || ch.Id() == bodyID {
				continue
			}
			switch ch.KindId() {
			case kindIDElseIfClause:
				elseCondID := nodeID(childByFieldID(ch, fieldIDCondition))
				elseBodyID := nodeID(childByFieldID(ch, fieldIDBody))
				elseCount := ch.NamedChildCount()
				for j := uint(0); j < elseCount; j++ {
					e := ch.NamedChild(j)
					if e == nil || e.Id() == elseCondID || e.Id() == elseBodyID {
						continue
					}
					r.walkSkippedSubtree(e)
				}
			case kindIDElseClause:
				// r.walk already visited the full else clause subtree.
			default:
				r.walkSkippedSubtree(ch)
			}
		}
	}

	r.env = merged
}

// mergeEnvInto unions src into dst, keeping every possible type per variable.
func mergeEnvInto(dst, src ScopeTypes) {
	for k, v := range src {
		dst[k] = unionTypes(dst[k], v)
	}
}

func (r *localResolver) walkLoop(n *treesitter.Node) {
	entry := cloneEnv(r.env)
	body := loopBody(n)
	kindID := n.KindId()

	if kindID == kindIDDoStatement {
		// A do-while executes its body before evaluating the condition.
		if body != nil {
			r.walk(body)
		}
		r.walkChildrenExceptBody(n)
		r.env = mergeBranchEnvs(entry, r.env, nil)
		return
	}

	if kindID == kindIDForeachStatement {
		var collection *treesitter.Node
		var keyNode, valueNode *treesitter.Node
		seenAs := false
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			ch := n.NamedChild(i)
			chKindID := ch.KindId()
			if (body != nil && ch.Id() == body.Id()) || chKindID == kindIDColonBlock {
				continue
			}
			if chKindID == kindIDPair {
				seenAs = true
				if ch.NamedChildCount() >= 2 {
					keyNode = ch.NamedChild(0)
					valueNode = ch.NamedChild(1)
				}
				continue
			}
			if !seenAs {
				collection = ch
				seenAs = true
				continue
			}
			valueNode = ch
		}

		// The collection expression and loop targets are evaluated in the
		// environment from before the loop, not after the body ran.
		r.walkChildrenExceptBody(n)

		collectionType := Type{}
		if collection != nil {
			collectionType = r.exprType(collection)
		}
		if keyNode != nil {
			r.bindPattern(keyNode, r.keyType(collectionType))
		}
		if valueNode != nil {
			r.bindPattern(valueNode, r.elementType(collectionType))
		}

		if body != nil {
			r.walk(body)
		}
		r.env = mergeBranchEnvs(entry, r.env, nil)
		return
	}

	if kindID == kindIDForStatement {
		r.walkFor(n, entry)
		return
	}

	// while headers (the condition) run before the body, so walk them in the
	// pre-loop environment first.
	r.walkChildrenExceptBody(n)
	if body != nil {
		r.walk(body)
	}
	r.env = mergeBranchEnvs(entry, r.env, nil)
}

// walkFor models PHP for-loop evaluation order: initialize and condition run
// in the loop-entry environment, the body runs against that pre-update state,
// and the update expression only executes after the body. The loop exits
// either straight after the condition (entry and header state) or after an
// update, so post-loop flow merges the entry, update, and body results.
func (r *localResolver) walkFor(n *treesitter.Node, entry ScopeTypes) {
	initNode := childByFieldID(n, fieldIDInitialize)
	condNode := childByFieldID(n, fieldIDCondition)
	updateNode := childByFieldID(n, fieldIDUpdate)

	if initNode != nil {
		r.walk(initNode)
	}
	if condNode != nil {
		r.walk(condNode)
	}

	// Body statements are the named children outside the header. The
	// alternative `for (...): ... endfor;` syntax repeats the body field, so
	// walk every remaining child instead of only the first body node.
	count := n.NamedChildCount()
	for i := uint(0); i < count; i++ {
		ch := n.NamedChild(i)
		if ch == nil {
			continue
		}
		id := ch.Id()
		if (initNode != nil && id == initNode.Id()) ||
			(condNode != nil && id == condNode.Id()) ||
			(updateNode != nil && id == updateNode.Id()) {
			continue
		}
		r.walk(ch)
	}
	bodyEnv := cloneEnv(r.env)

	// The update expression runs after the body, so it observes body effects
	// and its own effects feed the loop's exit flow.
	if updateNode != nil {
		r.walk(updateNode)
	}
	updateEnv := cloneEnv(r.env)

	r.env = mergeBranchEnvs(entry, updateEnv, bodyEnv)
}

// loopBody returns the body statement of a loop, falling back to the last
// named child because the PHP grammar does not expose a body field for
// foreach.
func loopBody(n *treesitter.Node) *treesitter.Node {
	if body := childByFieldID(n, fieldIDBody); body != nil {
		return body
	}
	count := n.NamedChildCount()
	if count == 0 {
		return nil
	}
	return n.NamedChild(count - 1)
}

func (r *localResolver) walkChildrenExceptBody(n *treesitter.Node) {
	body := loopBody(n)
	count := n.NamedChildCount()
	for i := uint(0); i < count; i++ {
		ch := n.NamedChild(i)
		if body != nil && ch.Id() == body.Id() {
			continue
		}
		r.walk(ch)
	}
}

func (r *localResolver) walkSwitch(n *treesitter.Node) {
	entry := cloneEnv(r.env)

	if cond := childByFieldID(n, fieldIDCondition); cond != nil {
		r.walk(cond)
	}

	results := []ScopeTypes{}
	// `match_arm` and `match_default` are not node kinds in the PHP grammar
	// (IdForNodeKind returns 0 for both), so those historical cases could never
	// match a node and are omitted from the numeric dispatch.
	count := n.NamedChildCount()
	for i := uint(0); i < count; i++ {
		ch := n.NamedChild(i)
		switch ch.KindId() {
		case kindIDCaseStatement, kindIDDefaultStatement,
			kindIDMatchConditionalExpression, kindIDMatchDefaultExpression:
			r.env = cloneEnv(entry)
			r.walk(ch)
			results = append(results, r.env)
		case kindIDSwitchBlock:
			armCount := ch.NamedChildCount()
			for j := uint(0); j < armCount; j++ {
				r.env = cloneEnv(entry)
				r.walk(ch.NamedChild(j))
				results = append(results, r.env)
			}
		case kindIDMatchBlock:
			armCount := ch.NamedChildCount()
			for j := uint(0); j < armCount; j++ {
				arm := ch.NamedChild(j)
				r.env = cloneEnv(entry)
				r.walk(arm)
				results = append(results, r.env)
			}
		}
	}

	r.env = entry
	for _, res := range results {
		r.env = mergeBranchEnvs(r.env, res, r.env)
	}

	if r.scansSkippedSubtrees() {
		condID := nodeID(childByFieldID(n, fieldIDCondition))
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			ch := n.NamedChild(i)
			if ch == nil || ch.Id() == condID {
				continue
			}
			switch ch.KindId() {
			case kindIDCaseStatement, kindIDDefaultStatement,
				kindIDMatchConditionalExpression, kindIDMatchDefaultExpression,
				kindIDSwitchBlock, kindIDMatchBlock:
				// Resolver walkSwitch already visited these nodes or every
				// named child of the switch/match block wrapper.
			default:
				r.walkSkippedSubtree(ch)
			}
		}
	}
}

func (r *localResolver) walkTry(n *treesitter.Node) {
	entry := cloneEnv(r.env)

	results := []ScopeTypes{}
	count := n.NamedChildCount()
	for i := uint(0); i < count; i++ {
		ch := n.NamedChild(i)
		chKindID := ch.KindId()
		switch chKindID {
		case kindIDCompoundStatement, kindIDCatchClause, kindIDFinallyClause:
			r.env = cloneEnv(entry)
			if chKindID == kindIDCatchClause {
				childCount := ch.NamedChildCount()
				for j := uint(0); j < childCount; j++ {
					cc := ch.NamedChild(j)
					if cc.KindId() == kindIDVariableName {
						r.env[nodeText(cc, r.doc.Content)] = Type{}
					}
				}
			}
			r.walk(ch)
			results = append(results, r.env)
		}
	}

	r.env = entry
	for _, res := range results {
		r.env = mergeBranchEnvs(r.env, res, r.env)
	}

	if r.scansSkippedSubtrees() {
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			ch := n.NamedChild(i)
			if ch == nil {
				continue
			}
			switch ch.KindId() {
			case kindIDCompoundStatement, kindIDCatchClause, kindIDFinallyClause:
				// Resolver walkTry already visited these subtrees.
			default:
				r.walkSkippedSubtree(ch)
			}
		}
	}
}

// bindPattern assigns typ to the variable names in a foreach target.
// Destructuring patterns bind unknown: element-wise destructuring is out of
// scope, but outer names must not leak into the body.
func (r *localResolver) bindPattern(n *treesitter.Node, typ Type) {
	if n == nil {
		return
	}
	switch n.KindId() {
	case kindIDVariableName:
		r.env[nodeText(n, r.doc.Content)] = typ
	case kindIDByRef:
		if n.NamedChildCount() > 0 {
			r.bindPattern(n.NamedChild(0), typ)
		}
	case kindIDListLiteral:
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			r.bindPattern(n.NamedChild(i), Type{})
		}
	}
}
