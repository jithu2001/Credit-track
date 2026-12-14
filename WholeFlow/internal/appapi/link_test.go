package appapi

import (
	"encoding/json"
	"testing"
	"time"
)

func TestFinancialYears(t *testing.T) {
	at := func(s string) *time.Time { v := d(s); return &v }
	list := financialYears(nil, at("2025-03-31"), d("2026-12-14"))
	if len(list) != 3 {
		t.Fatalf("%+v", list)
	}
	eq(t, list[0], financialYear{"2026-27", "2026-04-01", "2027-03-31", true}, "current")
	eq(t, list[2], financialYear{"2024-25", "2024-04-01", "2025-03-31", false}, "the last day of a year belongs to it")

	// January to December; no vouchers yet: only the current year.
	eq(t, financialYears(at("2024-01-01"), nil, d("2026-12-14"))[0], financialYear{"2026", "2026-01-01", "2026-12-31", true}, "calendar year")
	eq(t, len(financialYears(nil, nil, d("2026-12-14"))), 1, "no history")
	// A wrong date in Tally does not make an endless list.
	eq(t, len(financialYears(nil, at("1900-04-01"), d("2026-12-14"))), maxFinancialYears, "capped")
}

func parseJSON(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}
