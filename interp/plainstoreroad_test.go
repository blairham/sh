// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"
)

// theFullRoad is every method and field the full road of a bare assignment
// reaches on the runner, in `assign` and in `setVarAs`, as
// interp/plainstore.go was checked against it.
//
// The plain store answers each of these questions for the assignments it
// takes, so a question added to the full road is one it does not ask. This
// list is what makes that visible: change either function's calls and the
// test below fails, and the fix is to read storesAPlainScalar again — decide
// whether the new question can answer anything but "nothing to do" for an
// assignment it accepts, guard it there if so — and then update the list.
var theFullRoad = map[string][]string{
	"assign": {
		"appendScalarToArray", "appendedOldValue", "appendedValue", "arrayLiteralStartsTheNameOver",
		"arraysLookup", "assign", "assignArrayLiteral", "assignAssocElement", "assignAssocLiteral",
		"assignChainedElement", "assignCompoundBodyIntoElement", "assignCompoundVariable",
		"assignElemLiteral", "assignElementMember", "assignFlaggedSpan", "assignFlaggedTableElement",
		"assignPositional", "assignSpan", "assignSubscriptedCompound", "assignTableCompoundBase",
		"assignValue", "assignWholeArraySubscript", "assocDeclared", "assocsAt", "tracedElementPosition",
		"elementWriteThroughAChainToASelfReference",
		"clearAttributesAReCreationDrops", "clearTypeAttributes", "compoundAssignedFromAName",
		"containerWriteResolvesOutward",
		"disciplineWrite", "elementValue", "endHiddenWatch", "endProducerUnsetEnded",
		"fatal", "fatalQuiet", "fixedContainerKeepsItsKind", "fixedSlotRefusesABareArrayLiteral",
		"flaggedAssignPlace", "frozenNameTakesACompoundBody", "frozenScalarRetyped",
		"globbedElementIsAList", "globbedElementValue",
		"indirectElement", "isCompoundVariable", "isNameref", "markForAllexport",
		"namerefArrayLiteralTarget", "namerefCompoundBodyStore", "namerefTarget",
		"referredToParameter", "refuseNamerefAim", "refuseUnaimedReference",
		"refusesEmptyAssignSubscript", "resolvedSubscript", "scalarAssignValue",
		"scalarStoreReplacesACompound", "setArrayElem", "setAssocElem", "setVarAs",
		"spanIsBelowTheFirstElement", "spanReplacesElements", "spliceCharacterSpan",
		"spliceElementSpan", "storeGlobbedScalarAssign", "storePlainScalar", "storesAPlainScalar",
		"subscriptAsWritten", "subscriptSplicesCharacters",
		"suppressDiscipline", "tableRefusesAScalarStore",
		"unaimedReferenceBase", "watchHiddenKinds", "appendArrayElem", "arrayElemsOfTheName",
		"diag", "retypingFrozen", "unspecified", "assignmentGaveUp",
		// The freeze, which a plain store never meets: a frozen name carries
		// an attribute and a private one a shield (#6674).
		"heldFreeze", "refuseAFrozenAssignment", "refuseTheHeldFreeze",
		// And what it is spoken as through a reference (#6763), on the same road.
		"frozenWriteSpokenAs",
		// The element road only — storesAPlainScalar refuses every subscript (#6604).
		"armAssignSubscript", "expanded", "valueAheadOfTheSubscript",
		// A refused element's subscript as written (#6762), on the same road.
		"writtenIndex",
		// An indexed element's two readings of its subscript, and the
		// record of a prefix walk that made them ahead of the store — the
		// element road, which storesAPlainScalar refuses (#6771).
		"indexedAssignSubscriptText", "indexedAssignPosition", "subscriptReadAhead", "indexReadAhead",
		// A dotted name's missing parent — storesAPlainScalar takes only an
		// identifier, which has no dot in it (#6628).
		"refuseAStoreWithNoParent",
		// An element written through a reference aimed at an element, which
		// is the element road again: storesAPlainScalar refuses every
		// subscript (#7113).
		"elementWriteThroughAnElementReference", "assignThroughAnElementReference",
		// And the same write refused, as the statement's own refusal, in the
		// column that does not nest it — the indexed element road again
		// (#7367).
		"elementWriteThroughAnElementReferenceRefused",
		// An element written over a nameref cycle, which takes the name
		// back as an array — the element road again: storesAPlainScalar
		// refuses every subscript (#7891).
		"arrayWriteOverACycle", "outputParameterIsACycle", "warnAboutACycle",
		// A declaration's array literal starting the array's history over —
		// storesAPlainScalar refuses both a literal and an operand (#7393).
		"attrClear",
	},
	"setVarAs": {
		"registeredGuard", "attributeFolded", "chainEndsAtAnOutwardSelfReference", "compoundMemberThroughAReference",
		"compoundVariableRetyped", "disciplineWrite", "endProducerUnsetEnded", "fatal",
		"fatalQuiet", "forgetEveryHashedCommand", "ignoredNamesAssigned", "indirectElement",
		// A namespace member that is itself a reference (#8042): storesAPlainScalar
		// refuses inside a namespace body and wherever any reference exists.
		"isNameref",
		"localizeMemberWrite", "markForAllexport", "mirrorScalarToArray", "nameIsBack",
		"namerefAssignmentTarget", "namespaceWriteName", "noteHiddenWrite", "pipelineStatuses",
		"producersLookup", "refuseReadonly", "refuseTheValue", "refuseUnaimedReference", "scalarOverCompound",
		"scopeWarningsAreOff", "selfNameref", "selfNamerefAssignment", "settleCtypeBeforeChanging",
		"storeIntoSelectedFrame", "storeThroughNamerefElement", "tiedUniqueFold", "unaimedReferenceBase",
		"varsPut", "warnAboutTheScope", "assigned", "registeredAction", "attrClear", "releaseEnvCopy",
		"declaringWithoutAValue", "registeredArrayWriter", "dynamicWriters", "inBuiltin", "optindAssigned",
		"storingSelfNameref", "underscoreWritten", "viewIsAlreadyFolded",
		// OPTIND only, which storesAPlainScalar refuses by name (#6633, #6653).
		"optindCursorScope", "optScanInDoubt",
		// `0` only, which is no identifier and so never a plain store (#6809).
		"namesAPosition", "storeDollarZero",
		// A name with a declared base only, which carries the integer
		// attribute and so is never a plain store (#6758).
		"producedNumberOfRendered",
		// A produced parameter only — SECONDS, whose assignment restarts its
		// clock (#7776) — whose cell holds the producer and so is never a
		// plain store.
		"secondsBaseOf",
		// The scalar half of a tie only, which storesAPlainScalar refuses
		// through the tie table (#6838).
		"orphanedArrayHalfComesBack", "reviveTheArrayHalf",
	},
	// The fold, which the plain arithmetic store (interp/plainarithstore.go)
	// skips for an integer name because, for the decimal text an expression
	// hands it, the fold is a round trip.
	"attributeFolded": {
		"arrivingFloatValue", "attrHas", "caseFolded", "caseFoldsOnRead", "floatFormatted", "floatPrecision",
		"floatValue", "integerRenderedText", "integerValue", "learnIntegerBase", "rememberStoredFloat", "unspecified",
		"widthLearned", "widthPadded",
	},
}

// theRoadsPieces names the methods a road was split into for #7907, so that
// the road is still read whole: what any piece reaches is what the road
// reaches, and the pieces themselves are not questions of their own. A piece
// listed here and missing from runner.go fails the test, as a road does.
var theRoadsPieces = map[string][]string{
	"assign": {
		"refuseAnElementOverAnUnaimedReference", "assignCompoundBodyThroughAReference",
		"assignBareArrayLiteral", "assignFlaggedElement", "assignIndexedElement", "assignScalarValue",
	},
}

// TestTheFullRoadOfAnAssignmentIsTheOneThePlainStoreWasCheckedAgainst fails
// when what `assign` or `setVarAs` reaches on the runner changes. See theFullRoad.
func TestTheFullRoadOfAnAssignmentIsTheOneThePlainStoreWasCheckedAgainst(t *testing.T) {
	t.Parallel()
	f, err := parser.ParseFile(token.NewFileSet(), "runner.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	methods := map[string]*ast.FuncDecl{}
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv != nil && fn.Body != nil {
			methods[fn.Name.Name] = fn
		}
	}
	found := map[string]bool{}
	for name, want := range theFullRoad {
		fn, ok := methods[name]
		if !ok {
			continue
		}
		found[name] = true
		pieces := theRoadsPieces[name]
		bodies := []*ast.BlockStmt{fn.Body}
		for _, p := range pieces {
			pf, ok := methods[p]
			if !ok {
				t.Errorf("found no method %s, a piece of %s, in runner.go: update theRoadsPieces", p, name)
				continue
			}
			bodies = append(bodies, pf.Body)
		}
		calls := map[string]bool{}
		for _, body := range bodies {
			ast.Inspect(body, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "r" && !slices.Contains(pieces, sel.Sel.Name) {
					calls[sel.Sel.Name] = true
				}
				return true
			})
		}
		got := make([]string, 0, len(calls))
		for name := range calls {
			got = append(got, name)
		}
		slices.Sort(got)
		w := slices.Clone(want)
		slices.Sort(w)
		added, removed := difference(got, w), difference(w, got)
		if len(added) > 0 || len(removed) > 0 {
			t.Errorf("%s now reaches [%s] and no longer [%s]: read interp/plainstore.go's storesAPlainScalar against "+
				"the change, then update theFullRoad", fn.Name.Name, strings.Join(added, ", "), strings.Join(removed, ", "))
		}
	}
	for name := range theFullRoad {
		if !found[name] {
			t.Errorf("found no method %s in runner.go: the guard is looking in the wrong place", name)
		}
	}
}

func difference(a, b []string) []string {
	var out []string
	for _, x := range a {
		if !slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}
