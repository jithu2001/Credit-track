package syncer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"wholeflow/internal/cloud"
	"wholeflow/internal/rollover"
	"wholeflow/internal/tally"
)

// Linking a new Tally company (a new financial year, e.g. after "Split company
// data") to a company already on WholeFlow. The PC reads the new company's
// masters; the server matches them to the existing shops and makes the link.

// LinkError is a refusal worked out on this PC, worded for the person linking.
type LinkError struct{ Code, Message string }

func (e *LinkError) Error() string { return e.Message }

func (e *Engine) linkProvider(ctx context.Context) (cloud.LinkProvider, error) {
	set := e.Settings.Get()
	// "No company ticked" does not matter here; everything else does.
	if ok, why := set.Configured(); !ok && len(set.EnabledCompanies()) > 0 {
		return nil, &LinkError{"NOT_CONFIGURED", why}
	}
	prov, err := e.Provider(set)
	if err != nil {
		return nil, err
	}
	lp, ok := prov.(cloud.LinkProvider)
	if !ok {
		return nil, &LinkError{"NOT_SUPPORTED", "Companies can only be linked on the WholeFlow server, not in a dry run."}
	}
	return lp, prov.Authenticate(ctx)
}

// CloudCompanies lists the companies a Tally company can be linked to.
func (e *Engine) CloudCompanies(ctx context.Context) ([]rollover.CloudCompany, error) {
	lp, err := e.linkProvider(ctx)
	if err != nil {
		return nil, err
	}
	return lp.ListCompanies(ctx)
}

// PreviewLink shows what linking Tally company tallyID to companyID would do.
func (e *Engine) PreviewLink(ctx context.Context, tallyID, companyID string) (*rollover.Preview, error) {
	lp, err := e.linkProvider(ctx)
	if err != nil {
		return nil, err
	}
	req, err := e.linkRequest(ctx, tallyID, companyID)
	if err != nil {
		return nil, err
	}
	return lp.PreviewLink(ctx, *req)
}

// LinkCompany makes the link and, on this PC, syncs the new Tally company in
// the old one's place. No sync runs meanwhile. The next one is a full read.
func (e *Engine) LinkCompany(ctx context.Context, tallyID, companyID string, decisions map[string]string) (*rollover.Result, error) {
	if !e.mu.TryLock() {
		return nil, &LinkError{"SYNC_RUNNING", "A sync is running. Wait for it to finish, then link."}
	}
	defer e.mu.Unlock()
	if os.Getenv("SYNC_COMPANIES") != "" {
		// It would tick the old company again at every start.
		return nil, &LinkError{"ENV_OVERRIDE", "SYNC_COMPANIES is set in the environment (.env). Remove it and restart WholeFlow first."}
	}
	lp, err := e.linkProvider(ctx)
	if err != nil {
		return nil, err
	}
	req, err := e.linkRequest(ctx, tallyID, companyID)
	if err != nil {
		return nil, err
	}
	req.Decisions = decisions
	res, err := lp.LinkCompany(ctx, *req)
	if err != nil {
		return nil, err
	}
	e.Log.Info("Tally company linked", "company", req.Company.Name, "cloud_id", res.CompanyID, "previous", res.PreviousTallyID,
		"shops_matched", res.Matched, "shops_archived", res.Archived, "already", res.Already)

	// The new company takes the old one's place in the list, so the number of
	// ticked companies, and which ones the plan's limit keeps, do not change.
	err = e.Settings.Update(func(s *Settings) error {
		s.Companies = replaceCompany(s.Companies, res.PreviousTallyID, CompanySetting{TallyID: req.Company.TallyID, Name: req.Company.Name, Enabled: true})
		return nil
	})
	if err != nil {
		return res, fmt.Errorf("the link was made, but this PC's settings could not be saved: untick the old company, tick %s and save (%w)", req.Company.Name, err)
	}
	// Cursors of either Tally company describe cloud rows that are gone.
	for _, id := range []string{res.PreviousTallyID, req.Company.TallyID} {
		if err := e.State.Forget(id); err != nil {
			return res, fmt.Errorf("the link was made, but the sync state could not be saved: %w", err)
		}
	}
	return res, nil
}

// replaceCompany puts next where the company with id old is (at the end when
// it is not listed) and drops any other entry for next.
func replaceCompany(list []CompanySetting, old string, next CompanySetting) []CompanySetting {
	out := make([]CompanySetting, 0, len(list)+1)
	placed := false
	for _, c := range list {
		switch c.TallyID {
		case old:
			out, placed = append(out, next), true
		case next.TallyID:
		default:
			out = append(out, c)
		}
	}
	if !placed {
		out = append(out, next)
	}
	return out
}

// linkRequest reads the new Tally company's masters.
func (e *Engine) linkRequest(ctx context.Context, tallyID, companyID string) (*rollover.Request, error) {
	companies, err := e.Tally.GetCompanies(ctx)
	if err != nil {
		return nil, err
	}
	var tc *tally.Company
	for i := range companies {
		if companies[i].GUID == tallyID {
			tc = &companies[i]
		}
	}
	if tc == nil {
		return nil, &LinkError{"COMPANY_NOT_OPEN", "Open the new company in TallyPrime, then try again."}
	}
	req := &rollover.Request{CompanyID: companyID, Company: rollover.Company{TallyID: tc.GUID, Name: tc.Name, Number: strings.TrimSpace(tc.Number),
		FinancialYear: tc.FinancialYear, BooksFrom: tc.BooksFrom, EndingAt: tc.EndingAt, PeriodFrom: tc.PeriodFrom, PeriodTo: tc.PeriodTo}}
	shops, err := e.Tally.GetCustomers(ctx, tc.Name)
	if err != nil {
		return nil, err
	}
	for _, c := range shops {
		req.Ledgers = append(req.Ledgers, rollover.Ledger{ID: c.ID, Name: c.Name, Aliases: c.Aliases, GSTIN: c.GSTIN, Phones: c.Phones,
			Opening: paise(c.OpeningBalance), Receivable: paise(c.Balance)})
	}
	set := e.Settings.Get().Sync
	if set.Suppliers {
		list, err := e.Tally.GetSuppliers(ctx, tc.Name)
		if err != nil {
			return nil, err
		}
		items := make([]rollover.Item, 0, len(list))
		for _, c := range list {
			items = append(items, rollover.Item{ID: c.ID, Name: c.Name})
		}
		req.Suppliers = &items
	}
	if set.Inventory {
		list, err := e.Tally.GetStockItems(ctx, tc.Name)
		if err != nil {
			return nil, err
		}
		items := make([]rollover.Item, 0, len(list))
		for _, it := range list {
			if it.ID != "" {
				items = append(items, rollover.Item{ID: it.ID, Name: it.Name})
			}
		}
		req.StockItems = &items
	}
	return req, nil
}

// paise is a Tally balance in paise, Dr positive.
func paise(b tally.Balance) int64 {
	n := int64(b.Amount*100 + 0.5)
	if b.Type == "CR" {
		return -n
	}
	return n
}

// IsLinkError reports whether err was worded for the person linking.
func IsLinkError(err error) (*LinkError, bool) {
	var le *LinkError
	ok := errors.As(err, &le)
	return le, ok
}
