// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

// TestCorporateActions runs the CorporateActionRepository contract.
func TestCorporateActions(t *testing.T, newRepo func(t *testing.T) marketdata.CorporateActionRepository) {
	repo := newRepo(t)
	read := func(id int32) []marketdata.CorporateAction {
		t.Helper()
		as, err := repo.CorporateActions(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return as
	}
	split := marketdata.CorporateAction{ExDate: "2024-06-10", Kind: marketdata.Split, Value: 10}
	dividend := marketdata.CorporateAction{ExDate: "2024-03-01", Kind: marketdata.Dividend, Value: 0.04}
	same := marketdata.CorporateAction{ExDate: "2024-06-10", Kind: marketdata.Dividend, Value: 0.01}
	if err := repo.ReplaceCorporateActions(t.Context(), 42, []marketdata.CorporateAction{split, same, dividend}); err != nil {
		t.Fatal(err)
	}
	if err := repo.ReplaceCorporateActions(t.Context(), 43, []marketdata.CorporateAction{split}); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]marketdata.CorporateAction{dividend, same, split}, read(42)); diff != "" {
		t.Errorf("read by ex-date and kind (-want +got):\n%s", diff)
	}
	if err := repo.ReplaceCorporateActions(t.Context(), 42, []marketdata.CorporateAction{dividend}); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]marketdata.CorporateAction{dividend}, read(42)); diff != "" {
		t.Errorf("after a replace (-want +got):\n%s", diff)
	}
	if got := read(43); len(got) != 1 {
		t.Errorf("another instrument's actions = %v, want them kept", got)
	}
	if got := read(44); len(got) != 0 {
		t.Errorf("an instrument without actions has %v", got)
	}
}
