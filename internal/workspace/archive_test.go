// SPDX-License-Identifier: AGPL-3.0-only

package workspace

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAnImportedNameInUseGetsTheNextFreeNumber(t *testing.T) {
	taken := map[string]bool{"swing": true, "swing (2)": true}
	if got := freeName("Swing", taken); got != "Swing (3)" {
		t.Errorf("freeName(Swing) = %q, want Swing (3)", got)
	}
	if got := freeName("swing", taken); got != "swing (4)" {
		t.Errorf("freeName(swing) again = %q, want swing (4)", got)
	}
	if got := freeName("Fresh", taken); got != "Fresh" {
		t.Errorf("freeName(Fresh) = %q, want it unchanged", got)
	}
	long := strings.Repeat("é", MaxName)
	taken[NameKey(long)] = true
	got := freeName(long, taken)
	if utf8.RuneCountInString(got) != MaxName || !strings.HasSuffix(got, " (2)") {
		t.Errorf("freeName of a %d-character name = %q, want %d characters ending in (2)", MaxName, got, MaxName)
	}
}
