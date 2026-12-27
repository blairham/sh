// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import (
	"runtime"
	"strconv"
	"testing"
)

// TestDefiningAWidgetDoesNotCopyTheTable pins the cost of one more `zle -N`
// when five hundred widgets are already defined, which is what a plugin
// manager's start does (#6363). Copying the table out and storing it back made
// each definition cost the whole table, so defining them all was quadratic,
// and a lookup — asked on every printable keystroke — paid the same copy.
func TestDefiningAWidgetDoesNotCopyTheTable(t *testing.T) {
	r := optionStateRunner(t)
	for i := range 500 {
		writeWidget(r, "w"+strconv.Itoa(i), widgetDefinition{function: "f" + strconv.Itoa(i)})
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := range 100 {
		writeWidget(r, "w"+strconv.Itoa(i), widgetDefinition{function: "g"})
		if _, ok := widgetDefinitionOf(r, "w"+strconv.Itoa(i)); !ok {
			t.Fatalf("w%d is not a widget after being redefined", i)
		}
	}
	runtime.ReadMemStats(&after)
	if per := (after.TotalAlloc - before.TotalAlloc) / 100; per > 1024 {
		t.Errorf("redefining one widget beside five hundred allocated %d bytes; the table is being copied", per)
	}
	if got, _ := widgetDefinitionOf(r, "w7"); got != (widgetDefinition{function: "g"}) {
		t.Errorf("w7 reads back as %+v", got)
	}
	if got, _ := widgetDefinitionOf(r, "w499"); got != (widgetDefinition{function: "f499"}) {
		t.Errorf("w499 reads back as %+v", got)
	}
	if !removeWidget(r, "w7") {
		t.Error("removing a defined widget reported nothing removed")
	}
	if _, ok := widgetDefinitionOf(r, "w7"); ok {
		t.Error("a removed widget still reads back")
	}
	if removeWidget(r, "w7") {
		t.Error("removing it twice reported a removal")
	}
	if n := len(readWidgets(r)); n != 499 {
		t.Errorf("the table holds %d widgets, want 499", n)
	}
}

// TestAWidgetElementReadsBackWhateverItsFunctionIsCalled covers the encoding:
// a function name that starts with either tag byte, holds a NUL, or is empty
// comes back as written, with and without a completer.
func TestAWidgetElementReadsBackWhateverItsFunctionIsCalled(t *testing.T) {
	t.Parallel()
	for _, fn := range []string{"f", "", "Cx", "Nx", "C", "a\x00b", "\x00", "Ccomplete-word\x00f"} {
		for _, completer := range []string{"", "complete-word"} {
			def := widgetDefinition{function: fn, completer: completer}
			if got := decodeWidget(encodeWidget(def)); got != def {
				t.Errorf("%+v reads back as %+v", def, got)
			}
		}
	}
}
