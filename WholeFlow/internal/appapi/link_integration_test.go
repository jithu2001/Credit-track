package appapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"wholeflow/internal/cloud"
	"wholeflow/internal/cloud/hosted"
	"wholeflow/internal/control"
	"wholeflow/internal/rollover"
)

// A whole rollover against a real database (see integration_test.go):
// FY 2025-26 in Tally company "fy25", then a split makes "fy26".
func TestIntegrationLink(t *testing.T) {
	admin := os.Getenv("WF_TEST_PG")
	if admin == "" {
		t.Skip("set WF_TEST_PG (see integration_test.go)")
	}
	const (
		biz, owner = "b0000000-0000-0000-0000-00000000c001", "a0000000-0000-0000-0000-00000000c001"
		staff      = "a0000000-0000-0000-0000-00000000c002"
		co, copyCo = "c0000000-0000-0000-0000-00000000c001", "c0000000-0000-0000-0000-00000000c002"
		site       = "e0000000-0000-0000-0000-00000000c001"
		alpha      = "d0000000-0000-0000-0000-00000000c001"
		krishna    = "d0000000-0000-0000-0000-00000000c002"
		closed     = "d0000000-0000-0000-0000-00000000c003"
		item       = "f0000000-0000-0000-0000-00000000c001"
	)
	ctx := context.Background()
	db, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close(ctx) })
	mustExec(t, db, `do $$ begin
		if not exists (select 1 from pg_roles where rolname = 'wftest_api') then
			create role wftest_api login noinherit password 'pw';
		end if; end $$`)
	mustExec(t, db, `grant anon, authenticated, service_role to wftest_api`)
	cleanup := func() { // also checks that a linked company can still be deleted
		mustExec(t, db, `delete from public.businesses where id = $1`, biz)
		mustExec(t, db, `delete from auth.users where id in ($1, $2)`, owner, staff)
	}
	cleanup()
	t.Cleanup(cleanup)

	mustExec(t, db, `insert into public.businesses (id, name) values ($1, 'Rollover Biz')`, biz)
	mustExec(t, db, `insert into auth.users (id, email) values ($1, 'o@roll.test'), ($2, 's@roll.test')`, owner, staff)
	mustExec(t, db, `insert into public.users (id, business_id, role, name) values ($1, $3, 'OWNER', 'O'), ($2, $3, 'STAFF', 'S')`, owner, staff, biz)
	mustExec(t, db, `insert into public.tally_companies (id, business_id, tally_company_id, company_name, books_from, financial_year_from, period_from)
		values ($1, $2, 'fy25', 'JMJ (2025-26)', '2025-04-01', '2025-04-01', '2025-04-01')`, co, biz)
	mustExec(t, db, `insert into public.sites (id, business_id, company_id, name) values ($1, $2, $3, 'Town')`, site, biz, co)
	mustExec(t, db, `insert into public.staff_company_access (user_id, business_id, company_id, full_company) values ($1, $2, $3, false)`, staff, biz, co)
	mustExec(t, db, `insert into public.staff_site_access (user_id, business_id, site_id) values ($1, $2, $3)`, staff, biz, site)
	// Alpha: opening 1000 + bill 500 (Mar 2026) = 1500 on 31 Mar; a 200 bill in
	// April was entered in the old company too. Krishna: 300. Closed Down: 0.
	mustExec(t, db, `insert into public.shops (id, business_id, company_id, tally_ledger_id, name, opening_balance_amount, opening_balance_type, receivable, site_id, synced_at) values
		($1, $4, $5, 'l1', 'Alpha', 1000, 'DR', 1700, $6, now()),
		($2, $4, $5, 'l2', 'Krishna Stores Pala', 300, 'DR', 300, $6, now()),
		($3, $4, $5, 'l3', 'Closed Down', 0, '', 0, null, now())`, alpha, krishna, closed, biz, co, site)
	mustExec(t, db, `insert into public.transactions (business_id, company_id, shop_id, tally_voucher_id, tally_ledger_id, transaction_date,
			voucher_type, voucher_number, category, debit, credit, amount, synced_at) values
		($1, $2, $3, 'v1', 'l1', '2026-03-10', 'Sales', '1', 'sales', 500, 0, 500, now()),
		($1, $2, $3, 'v2', 'l1', '2026-04-05', 'Sales', '2', 'sales', 200, 0, 200, now())`, biz, co, alpha)
	mustExec(t, db, `insert into public.shop_locations (shop_id, business_id, company_id, latitude, longitude) values ($1, $2, $3, 9.7, 76.6)`, alpha, biz, co)
	mustExec(t, db, `insert into public.stock_items (id, business_id, company_id, tally_item_id, name, synced_at) values ($1, $2, $3, 'i1', 'TYRE A', now())`, item, biz, co)
	mustExec(t, db, `insert into public.stock_minimums (stock_item_id, business_id, company_id, min_qty) values ($1, $2, $3, 5)`, item, biz, co)
	mustExec(t, db, `insert into public.purchases (business_id, company_id, tally_voucher_id, purchase_date, synced_at) values
		($1, $2, 'p1', '2026-03-01', now()), ($1, $2, 'p2', '2026-04-02', now())`, biz, co)
	// The new company had been ticked on its own for a while.
	mustExec(t, db, `insert into public.tally_companies (id, business_id, tally_company_id, company_name) values ($1, $2, 'fy26', 'JMJ (2026-27)')`, copyCo, biz)

	u, _ := url.Parse(admin)
	u.User = url.UserPassword("wftest_api", "pw")
	srv := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return time.Date(2026, 7, 20, 6, 0, 0, 0, time.UTC) },
		Resolve: func(context.Context, string) (TenantInfo, error) {
			return TenantInfo{Secret: secret, DBURL: u.String(), AuthDBURL: admin, BusinessID: biz}, nil
		}}
	defer srv.Close()
	ts := httptest.NewServer(srv.Routes())
	defer ts.Close()
	exp := time.Now().Add(time.Hour).Unix()
	key, _ := control.SignJWT(secret, map[string]any{"role": "service_role", "device_id": "00000000-0000-0000-0000-00000000c0de", "exp": exp})
	ownerTok, _ := control.SignJWT(secret, map[string]any{"sub": owner, "role": "authenticated", "exp": exp})
	pc, err := hosted.New(hosted.Config{URL: ts.URL + "/b/x", Key: key, BusinessID: biz}, srv.Log)
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) map[string]any {
		t.Helper()
		req, _ := http.NewRequest("GET", ts.URL+"/b/x/api/v1/"+path, nil)
		req.Header.Set("Authorization", "Bearer "+ownerTok)
		return decodeOK(t, req)
	}
	count := func(query string, args ...any) (n int) {
		t.Helper()
		if err := db.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	req := rollover.Request{CompanyID: co,
		Company: rollover.Company{TallyID: "fy26", Name: "JMJ (2026-27)", FinancialYear: "2026-04-01", BooksFrom: "2026-04-01", PeriodFrom: "2026-04-01"},
		Ledgers: []rollover.Ledger{
			{ID: "l1", Name: "Alpha", Opening: 150000, Receivable: 185000}, // the split kept this ledger's GUID
			{ID: "n2", Name: "Krishna Store Pala", Opening: 30000, Receivable: 30000},
			{ID: "n9", Name: "Brand New"}},
		StockItems: &[]rollover.Item{{ID: "j1", Name: "Tyre A"}}}

	early := req
	early.Company.BooksFrom = "2025-04-01"
	if _, err := pc.PreviewLink(ctx, early); err == nil || !strings.Contains(err.Error(), "later financial year") {
		t.Fatalf("a company that is not a later year: %v", err)
	}
	p, err := pc.PreviewLink(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Certain) != 1 || len(p.Review) != 1 || len(p.New) != 1 || len(p.Differences) != 0 || p.TransactionsKept != 1 ||
		p.TransactionsReplaced != 1 || !p.SeparateCopy || p.Certain[0].Shop.Closing != 150000 {
		t.Fatalf("preview: %+v", p)
	}
	if _, err := pc.LinkCompany(ctx, req); err == nil || !strings.Contains(err.Error(), "Krishna") {
		t.Fatalf("an undecided shop must stop the link: %v", err)
	}
	if n := count(`select count(*) from public.company_books where business_id = $1`, biz); n != 0 {
		t.Fatal("a refused link left something behind")
	}
	req.Decisions = map[string]string{"n2": krishna}
	for _, again := range []bool{false, true} { // the second time the answer had been lost
		res, err := pc.LinkCompany(ctx, req)
		if err != nil || res.Already != again || res.PreviousTallyID != "fy25" || res.CompanyID != co {
			t.Fatalf("link (again %v): %+v, %v", again, res, err)
		}
	}

	// The next sync of the new company.
	id, err := pc.UpsertCompany(ctx, cloud.Company{BusinessID: biz, TallyCompanyID: "fy26", Name: "JMJ (2026-27)", FinancialYearFrom: "2026-04-01",
		BooksFrom: "2026-04-01", PeriodFrom: "2026-04-01", Enabled: true, SyncEnabled: true, SyncStatus: "SYNCED"})
	if err != nil || id != co {
		t.Fatalf("the company must keep its id: %s, %v", id, err)
	}
	now := time.Now()
	ids, err := pc.UpsertShops(ctx, []cloud.Shop{
		{BusinessID: biz, CompanyID: co, TallyLedgerID: "l1", Name: "Alpha", OpeningAmount: 1500, OpeningType: "DR", BalanceAmount: 1850, BalanceType: "DR", Receivable: 1850, SyncedAt: now},
		{BusinessID: biz, CompanyID: co, TallyLedgerID: "n2", Name: "Krishna Store Pala", OpeningAmount: 300, OpeningType: "DR", BalanceAmount: 300, BalanceType: "DR", Receivable: 300, SyncedAt: now},
		{BusinessID: biz, CompanyID: co, TallyLedgerID: "n9", Name: "Brand New", SyncedAt: now}})
	if err != nil || ids["l1"] != alpha || ids["n2"] != krishna || ids["n9"] == closed {
		t.Fatalf("shops must keep their ids: %v, %v", ids, err)
	}
	refs, err := pc.ListTransactions(ctx, co, nil)
	if err != nil || len(refs) != 0 {
		t.Fatalf("the sync must not see history: %+v, %v", refs, err)
	}
	// The split kept the April voucher's GUID; a May bill follows.
	txn := func(v, date string, amount float64) cloud.Transaction {
		return cloud.Transaction{BusinessID: biz, CompanyID: co, ShopID: alpha, TallyVoucherID: v, TallyLedgerID: "l1", Date: date,
			VoucherType: "Sales", VoucherNumber: v, Category: "sales", Debit: amount, Amount: amount, SyncedAt: now}
	}
	if err := pc.UpsertTransactions(ctx, []cloud.Transaction{txn("v2", "2026-04-05", 200), txn("v3", "2026-05-06", 150)}); err != nil {
		t.Fatal(err)
	}

	all := get("shops/" + alpha + "/statement")
	eqv(t, all["ledger_opening"], "1000.00", "opening before the first voucher")
	eqv(t, all["reconciled"], true, "1000 + 500 + 200 + 150 = 1850, nothing twice")
	eqv(t, len(all["lines"].([]any)), 3, "lines of both years")
	last := get("shops/" + alpha + "/statement?from=2025-04-01&to=2026-03-31")
	eqv(t, last["opening"], "1000.00", "last year's opening")
	eqv(t, last["closing"], "1500.00", "last year's closing")
	this := get("shops/" + alpha + "/statement?from=2026-04-01&to=2027-03-31")
	eqv(t, this["opening"], "1500.00", "carried forward")

	eqv(t, get("reports/outstanding?company=" + co)["total"], "2150.00", "outstanding is Tally's balance once")
	pay := get("payments/shops/" + alpha)
	eqv(t, pay["reconciled"], true, "payments reconcile")
	eqv(t, pay["open_amount"], "1850.00", "unpaid bills")
	over := get("reports/overdue?company=" + co + "&credit_days=30")
	eqv(t, over["total"], "2150.00", "every bill is past 30 days on 20 July")
	bill := over["groups"].([]any)[0].(map[string]any)["shops"].([]any)[0].(map[string]any)["bills"].([]any)[1].(map[string]any)
	eqv(t, bill["date"], "2026-03-10", "last year's bill keeps its date")

	companies := get("companies")["companies"].([]any)
	eqv(t, len(companies), 1, "still one company")
	years := companies[0].(map[string]any)["financial_years"].([]any)
	eqv(t, len(years), 2, "two years to choose from")
	eqv(t, years[1].(map[string]any)["label"], "2025-26", "the old year")

	eqv(t, count(`select count(*) from public.staff_site_access where user_id = $1 and site_id = $2`, staff, site), 1, "staff keep their site")
	eqv(t, count(`select count(*) from public.shops where site_id = $1 and deleted_at is null`, site), 2, "shops keep their site")
	eqv(t, count(`select count(*) from public.shop_locations where shop_id = $1`, alpha), 1, "pins stay")
	eqv(t, count(`select count(*) from public.stock_minimums m join public.stock_items i on i.id = m.stock_item_id where i.tally_item_id = 'j1'`), 1, "minimum stock stays")
	eqv(t, count(`select count(*) from public.shops where id = $1 and deleted_at is not null`, closed), 1, "a shop of the old year only is archived")
	eqv(t, count(`select count(*) from public.purchases where company_id = $1 and deleted_at is null`, co), 1, "bills from April are read again")
	bills, err := pc.ListPurchases(ctx, co)
	if err != nil || len(bills) != 0 {
		t.Fatalf("the sync must not see old bills: %+v, %v", bills, err)
	}

	// Another PC still syncing the old company must not make a second one.
	if _, err := pc.UpsertCompany(ctx, cloud.Company{BusinessID: biz, TallyCompanyID: "fy25", Name: "JMJ (2025-26)"}); err == nil ||
		!strings.Contains(err.Error(), "earlier year") {
		t.Fatalf("the closed year: %v", err)
	}

	// The year after: prior_net must cover both closed years.
	mustExec(t, db, `update public.transactions set transaction_date = '2026-06-01' where company_id = $1 and tally_voucher_id = 'v3'`, co)
	next := rollover.Request{CompanyID: co, Company: rollover.Company{TallyID: "fy27", Name: "JMJ (2027-28)", BooksFrom: "2027-04-01"},
		Ledgers: []rollover.Ledger{{ID: "m1", Name: "Alpha", Opening: 185000, Receivable: 185000}, {ID: "m2", Name: "Krishna Store Pala", Opening: 30000, Receivable: 30000}}}
	if res, err := pc.LinkCompany(ctx, next); err != nil || res.Matched != 2 {
		t.Fatalf("second rollover: %+v, %v", res, err)
	}
	all = get("shops/" + alpha + "/statement")
	eqv(t, all["ledger_opening"], "1000.00", "opening after two rollovers")
	eqv(t, all["reconciled"], true, "reconciles after two rollovers")
}

func decodeOK(t *testing.T, req *http.Request) map[string]any {
	t.Helper()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 {
		t.Fatalf("%s: %d %s", req.URL.Path, res.StatusCode, raw)
	}
	return parseJSON(t, raw)
}
