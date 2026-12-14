package rollover

import (
	"errors"
	"testing"
)

func reviewOf(t *testing.T, m Matches, ledger string) Review {
	t.Helper()
	for _, r := range m.Review {
		if r.Ledger.ID == ledger {
			return r
		}
	}
	t.Fatalf("%s is not in review: %+v", ledger, m)
	return Review{}
}

func TestMatchCertain(t *testing.T) {
	m := Match([]Ledger{
		{ID: "g1", Name: "Renamed Since"},                   // same GUID wins over the name
		{ID: "n2", Name: "Beta  Traders."},                  // same name but for spacing and case
		{ID: "n3", Name: "Gamma", GSTIN: "32AAAAA0000A1Z5"}, // the old shop had no GSTIN
	}, []Shop{
		{ID: "s1", LedgerID: "g1", Name: "Alpha"},
		{ID: "s2", LedgerID: "g2", Name: "BETA TRADERS"},
		{ID: "s3", LedgerID: "g3", Name: "Gamma"},
		{ID: "s4", LedgerID: "g4", Name: "Closed Down"},
	})
	got := map[string]string{}
	for _, p := range m.Certain {
		got[p.Ledger.ID] = p.Shop.ID
	}
	if len(got) != 3 || got["g1"] != "s1" || got["n2"] != "s2" || got["n3"] != "s3" {
		t.Fatalf("certain: %v", got)
	}
	if len(m.Review) != 0 || len(m.New) != 0 || len(m.Left) != 1 || m.Left[0].ID != "s4" {
		t.Fatalf("rest: %+v", m)
	}
}

func TestMatchUncertainIsNeverAutomatic(t *testing.T) {
	shops := []Shop{
		{ID: "gst", Name: "Old Trade Name", GSTIN: "32AAAAA0000A1Z5"},
		{ID: "phone", Name: "Something Else", Phones: []string{"+91 98765 43210"}},
		{ID: "typo", Name: "Krishna Stores Pala"},
		{ID: "alias", Name: "New Bazar", Aliases: []string{"NB Kumily"}},
		{ID: "diff", Name: "Same Name", GSTIN: "32BBBBB0000B1Z5"},
		{ID: "dup1", Name: "Twin"}, {ID: "dup2", Name: "TWIN"},
	}
	m := Match([]Ledger{
		{ID: "l-gst", Name: "Brand New Name", GSTIN: "32aaaaa0000a1z5"},
		{ID: "l-phone", Name: "Quite Different", Phones: []string{"9876543210"}},
		{ID: "l-typo", Name: "Krishna Store Pala"},
		{ID: "l-alias", Name: "NB KUMILY"},
		{ID: "l-diff", Name: "Same Name", GSTIN: "32CCCCC0000C1Z5"},
		{ID: "l-dup", Name: "Twin"},
		{ID: "l-new", Name: "Nobody Knows Me"},
	}, shops)
	if len(m.Certain) != 0 {
		t.Fatalf("nothing here is certain: %+v", m.Certain)
	}
	for ledger, want := range map[string]Candidate{
		"l-gst": {"gst", ReasonGSTIN}, "l-phone": {"phone", ReasonPhone}, "l-typo": {"typo", ReasonSimilarName},
		"l-alias": {"alias", ReasonAlias}, "l-diff": {"diff", ReasonOtherGSTIN},
	} {
		if r := reviewOf(t, m, ledger); len(r.Candidates) != 1 || r.Candidates[0] != want {
			t.Errorf("%s: %+v, want %+v", ledger, r.Candidates, want)
		}
	}
	if r := reviewOf(t, m, "l-dup"); len(r.Candidates) != 2 {
		t.Errorf("both twins should be offered: %+v", r.Candidates)
	}
	if len(m.New) != 1 || m.New[0].ID != "l-new" {
		t.Errorf("new: %+v", m.New)
	}
}

func TestResolve(t *testing.T) {
	m := Match([]Ledger{{ID: "a", Name: "Alpha"}, {ID: "b", Name: "Krishna Store Pala"}, {ID: "c", Name: "Zeta"}},
		[]Shop{{ID: "s1", Name: "Alpha"}, {ID: "s2", Name: "Krishna Stores Pala"}, {ID: "s3", Name: "Left Over"}})
	code := func(d map[string]string) string {
		_, err := m.Resolve(d)
		var e *Error
		if !errors.As(err, &e) {
			return ""
		}
		return e.Code
	}
	if c := code(nil); c != "REVIEW_NEEDED" {
		t.Errorf("undecided: %q", c)
	}
	if c := code(map[string]string{"b": "s1"}); c != "REVIEW_CHANGED" {
		t.Errorf("a shop already matched: %q", c)
	}
	if c := code(map[string]string{"b": "s2", "c": "s2"}); c != "SHOP_CHOSEN_TWICE" {
		t.Errorf("twice: %q", c)
	}
	got, err := m.Resolve(map[string]string{"b": "", "c": "s3"})
	if err != nil || len(got) != 2 || got["a"] != "s1" || got["c"] != "s3" {
		t.Errorf("resolved %v, %v", got, err)
	}
}

func TestMatchItems(t *testing.T) {
	got := MatchItems([]Item{{"g1", "Renamed"}, {"n2", "tyre 90/90"}, {"n3", "Dup"}, {"n4", "New"}},
		map[string]Item{"r1": {"g1", "Tube"}, "r2": {"g2", "Tyre 90/90"}, "r3": {"g3", "Dup"}, "r4": {"g4", "DUP"}})
	if len(got) != 2 || got["g1"] != "r1" || got["n2"] != "r2" {
		t.Fatalf("%v", got)
	}
}
