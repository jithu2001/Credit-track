package syncer

import (
	"context"
	"testing"

	"wholeflow/internal/cloud"
	"wholeflow/internal/cloud/memory"
	"wholeflow/internal/rollover"
)

// linkStore is the memory provider with a server that accepts links.
type linkStore struct {
	*memory.Store
	got    *rollover.Request
	result *rollover.Result
	err    error
}

func (l *linkStore) ListCompanies(context.Context) ([]rollover.CloudCompany, error) {
	return []rollover.CloudCompany{{ID: "cloud-1", TallyID: "OLD", Name: "Old"}}, nil
}
func (l *linkStore) PreviewLink(_ context.Context, r rollover.Request) (*rollover.Preview, error) {
	l.got = &r
	return &rollover.Preview{}, l.err
}
func (l *linkStore) LinkCompany(_ context.Context, r rollover.Request) (*rollover.Result, error) {
	l.got = &r
	if l.err != nil {
		return nil, l.err
	}
	return l.result, nil
}

func linkHarness(t *testing.T) (*harness, *linkStore) {
	h := newHarness(t, sampleCompany("OLD", "JMJ (2025-26)"), sampleCompany("OTHER", "Second Firm"), sampleCompany("NEW", "JMJ (2026-27)"))
	// The plan allows two companies; the new one is only discovered, and was
	// once ticked (stale state) before being unticked.
	h.enable("NEW", false)
	h.state.UpdateCompany("NEW", func(c *CompanyState) { c.VoucherCursor = 99 })
	ls := &linkStore{Store: h.store, result: &rollover.Result{CompanyID: "cloud-1", PreviousTallyID: "OLD", Matched: 3}}
	h.engine.Provider = func(Settings) (cloud.Provider, error) { return ls, nil }
	return h, ls
}

func TestLinkTakesTheOldCompanysPlace(t *testing.T) {
	h, ls := linkHarness(t)
	mustStatus(t, h.run(), "success")
	before := len(h.set.Get().EnabledCompanies())

	res, err := h.engine.LinkCompany(context.Background(), "NEW", "cloud-1", map[string]string{"x": ""})
	if err != nil || res.Matched != 3 {
		t.Fatalf("link: %+v, %v", res, err)
	}
	// What the server was sent: signed paise, all shops, the decisions.
	if ls.got.CompanyID != "cloud-1" || ls.got.Company.TallyID != "NEW" || ls.got.Company.BooksFrom != "2024-04-01" || len(ls.got.Ledgers) != 3 || len(ls.got.Decisions) != 1 {
		t.Fatalf("request: %+v", ls.got)
	}
	for _, l := range ls.got.Ledgers {
		switch l.ID {
		case "NEW-L1":
			if l.Opening != 10000 || l.Receivable != 4500000 {
				t.Errorf("Dr balances: %+v", l)
			}
		case "NEW-L2":
			if l.Receivable != -820000 {
				t.Errorf("Cr balance: %+v", l)
			}
		}
	}

	set := h.set.Get()
	list := set.EnabledCompanies()
	if len(list) != before || list[0].TallyID != "NEW" || list[1].TallyID != "OTHER" || len(set.Companies) != 2 {
		t.Fatalf("companies after the link: %+v", set.Companies)
	}
	if c := h.state.Company("NEW"); c.VoucherCursor != 0 {
		t.Fatalf("the next sync must be a full one, cursor = %d", c.VoucherCursor)
	}
	if c := h.state.Company("OLD"); c.CloudID != "" {
		t.Fatalf("the old company's state should be gone: %+v", c)
	}
}

func TestLinkRefusedChangesNothing(t *testing.T) {
	h, ls := linkHarness(t)
	want := h.set.Get().Companies
	same := func(label string) {
		t.Helper()
		got := h.set.Get().Companies
		if len(got) != len(want) {
			t.Fatalf("%s changed the companies: %+v", label, got)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s changed the companies: %+v", label, got)
			}
		}
	}
	code := func(err error) string {
		if le, ok := IsLinkError(err); ok {
			return le.Code
		}
		return ""
	}
	ctx := context.Background()

	ls.err = &cloud.Error{Kind: cloud.KindError, Op: "link company", Msg: "Decide which shop it is."}
	if _, err := h.engine.LinkCompany(ctx, "NEW", "cloud-1", nil); err == nil {
		t.Fatal("the server's refusal was lost")
	}
	same("a refusal")

	if _, err := h.engine.LinkCompany(ctx, "CLOSED", "cloud-1", nil); code(err) != "COMPANY_NOT_OPEN" {
		t.Fatalf("not open in Tally: %v", err)
	}
	h.engine.mu.Lock()
	_, err := h.engine.LinkCompany(ctx, "NEW", "cloud-1", nil)
	h.engine.mu.Unlock()
	if code(err) != "SYNC_RUNNING" {
		t.Fatalf("during a sync: %v", err)
	}
	t.Setenv("SYNC_COMPANIES", "OLD")
	if _, err := h.engine.LinkCompany(ctx, "NEW", "cloud-1", nil); code(err) != "ENV_OVERRIDE" {
		t.Fatalf("with SYNC_COMPANIES: %v", err)
	}
	same("local refusals")

	h.engine.Provider = func(Settings) (cloud.Provider, error) { return h.store, nil }
	if _, err := h.engine.PreviewLink(ctx, "NEW", "cloud-1"); code(err) != "NOT_SUPPORTED" {
		t.Fatalf("dry run: %v", err)
	}
}
