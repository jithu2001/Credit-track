package appapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"wholeflow/internal/rollover"
)

// Linking a new Tally company (a new financial year) to a company WholeFlow
// already has, from the Tally PC (see migration 0010_company_years.sql):
//
//	GET  /b/{slug}/api/v1/pc/companies       → rollover.Companies
//	POST /b/{slug}/api/v1/pc/link/preview    rollover.Request → rollover.Preview   (changes nothing)
//	POST /b/{slug}/api/v1/pc/link            rollover.Request → rollover.Result    (one transaction)
//
// The company keeps its id, and so its staff access, sites, pins, visits and
// place in the plan. Vouchers dated before the new Tally company's books
// begin stay as history; later ones are replaced by the new company's. The
// same link sent again (the answer was lost) changes nothing.

// refuse is a rollover refusal as an API answer.
func refuse(code, message string) *apiError { return fail(http.StatusConflict, code, message) }

func (s *Server) pcCompanies(r *request) (any, error) {
	rows, err := r.tx.Query(r.Context(), `select id::text, tally_company_id, company_name from public.tally_companies order by company_name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := rollover.Companies{Companies: []rollover.CloudCompany{}}
	for rows.Next() {
		var c rollover.CloudCompany
		if err := rows.Scan(&c.ID, &c.TallyID, &c.Name); err != nil {
			return nil, err
		}
		out.Companies = append(out.Companies, c)
	}
	return out, rows.Err()
}

// closedYear refuses a Tally company whose year has been closed by a link:
// syncing it again would make a second company of it.
func closedYear(r *request, tallyID string) error {
	var name string
	err := r.tx.QueryRow(r.Context(), `select c.company_name from public.company_books b
		join public.tally_companies c on c.id = b.company_id
		where b.tally_company_id = $1 and b.ends_on is not null`, tallyID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	return refuse("YEAR_CLOSED", "This Tally company is an earlier year of “"+name+"” and is kept as history. Untick it and sync the current year's company.")
}

// closedKey starts the Tally key of every row of a closed year, followed by
// the company_books id; Tally GUIDs never start like this.
const closedKey = "closed:"

// linkPlan is what a link would do, worked out from the database as it is now.
type linkPlan struct {
	rollover.Preview
	oldTallyID string
	oldName    string
	startsOn   time.Time
	copyID     string // the separate copy to remove, or ""
}

// planLink checks the request and works out the plan. It locks the company.
// already is true when the link has been made before.
func planLink(r *request, in *rollover.Request) (p *linkPlan, already bool, err error) {
	ctx := r.Context()
	nc := in.Company
	if in.CompanyID == "" || nc.TallyID == "" || nc.Name == "" {
		return nil, false, fail(http.StatusBadRequest, "INVALID_INPUT", "Choose the existing company and the new Tally company.")
	}
	if len(in.Ledgers) == 0 {
		return nil, false, refuse("NO_SHOPS", "The new Tally company has no shops. Check its shop groups in Tally.")
	}
	seen := map[string]bool{}
	for _, l := range in.Ledgers {
		if l.ID == "" || seen[l.ID] {
			return nil, false, fail(http.StatusBadRequest, "INVALID_INPUT", "The shops sent are not valid.")
		}
		seen[l.ID] = true
	}

	p = &linkPlan{}
	var books *time.Time
	err = r.tx.QueryRow(ctx, `select tally_company_id, company_name, books_from from public.tally_companies
		where id = $1::uuid for update`, in.CompanyID).Scan(&p.oldTallyID, &p.oldName, &books)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, fail(http.StatusNotFound, "NOT_FOUND", "No such company.")
	} else if err != nil {
		return nil, false, err
	}
	p.CompanyName = p.oldName
	if p.oldTallyID == nc.TallyID {
		var linked bool
		if err := r.tx.QueryRow(ctx, `select exists (select 1 from public.company_books
			where company_id = $1::uuid and tally_company_id = $2 and starts_on is not null)`, in.CompanyID, nc.TallyID).Scan(&linked); err != nil {
			return nil, false, err
		}
		if linked {
			return p, true, nil
		}
		return nil, false, refuse("SAME_COMPANY", "This Tally company is already the one synced as “"+p.oldName+"”.")
	}
	if err := closedYear(r, nc.TallyID); err != nil {
		return nil, false, err
	}

	p.startsOn, err = time.Parse("2006-01-02", nc.BooksFrom)
	if err != nil {
		return nil, false, refuse("NO_START_DATE", "Tally did not say when the new company's books begin.")
	}
	p.StartsOn = nc.BooksFrom
	var first *time.Time
	if err := r.tx.QueryRow(ctx, `select min(transaction_date),
			count(*) filter (where transaction_date < $2), count(*) filter (where transaction_date >= $2)
		from public.transactions where company_id = $1::uuid and deleted_at is null`, in.CompanyID, p.startsOn).
		Scan(&first, &p.TransactionsKept, &p.TransactionsReplaced); err != nil {
		return nil, false, err
	}
	if first == nil {
		first = books
	}
	if first != nil && !p.startsOn.After(*first) {
		return nil, false, refuse("NOT_A_LATER_YEAR", "The books of “"+nc.Name+"” begin on "+p.startsOn.Format("2 Jan 2006")+
			", not after the start of “"+p.oldName+"”. Only a later financial year can be linked.")
	}

	// Already synced as a company of its own: its data is read again from
	// Tally after the link, unless people have set things up in it.
	err = r.tx.QueryRow(ctx, `select id::text from public.tally_companies where tally_company_id = $1 for update`, nc.TallyID).Scan(&p.copyID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, false, err
	}
	if p.copyID != "" {
		p.SeparateCopy = true
		var used bool
		if err := r.tx.QueryRow(ctx, `select exists (select 1 from public.sites where company_id = $1::uuid)
			or exists (select 1 from public.staff_company_access where company_id = $1::uuid)
			or exists (select 1 from public.shop_locations where company_id = $1::uuid)
			or exists (select 1 from public.shop_location_suggestions where company_id = $1::uuid)
			or exists (select 1 from public.visit_tasks where company_id = $1::uuid)
			or exists (select 1 from public.stock_minimums where company_id = $1::uuid)
			or exists (select 1 from public.company_books where company_id = $1::uuid)`, p.copyID).Scan(&used); err != nil {
			return nil, false, err
		}
		if used {
			return nil, false, refuse("ALREADY_IN_USE", "“"+nc.Name+"” is already a company of its own with sites, staff, visits or minimum stock. "+
				"Linking would lose them, so ask WholeFlow support.")
		}
	}

	rows, err := r.tx.Query(ctx, `select s.id::text, s.tally_ledger_id, s.name, s.aliases, coalesce(s.gstin, ''), s.phones,
			round((s.ledger_opening + coalesce(t.net, 0)) * 100)::bigint
		from public.shops s
		left join (select shop_id, sum(amount) as net from public.transactions
		           where company_id = $1::uuid and deleted_at is null and transaction_date < $2 group by shop_id) t on t.shop_id = s.id
		where s.company_id = $1::uuid and s.deleted_at is null
		order by s.name, s.id`, in.CompanyID, p.startsOn)
	if err != nil {
		return nil, false, err
	}
	shops, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (s rollover.Shop, err error) {
		err = row.Scan(&s.ID, &s.LedgerID, &s.Name, &s.Aliases, &s.GSTIN, &s.Phones, &s.Closing)
		return s, err
	})
	if err != nil {
		return nil, false, err
	}
	p.Matches = rollover.Match(in.Ledgers, shops)
	p.Differences = []rollover.Difference{}
	for _, c := range p.Certain {
		if c.Shop.Closing != c.Ledger.Opening {
			p.Differences = append(p.Differences, rollover.Difference{Name: c.Ledger.Name, Closing: c.Shop.Closing, Opening: c.Ledger.Opening})
		}
	}
	return p, false, nil
}

func (s *Server) pcLinkPreview(r *request) (any, error) {
	var in rollover.Request
	if err := readPC(r, &in); err != nil {
		return nil, err
	}
	p, already, err := planLink(r, &in)
	if err != nil {
		return nil, err
	}
	if already {
		return nil, refuse("ALREADY_LINKED", "This Tally company is already linked to “"+p.oldName+"”.")
	}
	return p.Preview, nil
}

func (s *Server) pcLink(r *request) (any, error) {
	ctx := r.Context()
	var in rollover.Request
	if err := readPC(r, &in); err != nil {
		return nil, err
	}
	p, already, err := planLink(r, &in)
	if err != nil {
		return nil, err
	}
	res := rollover.Result{CompanyID: in.CompanyID, PreviousTallyID: p.oldTallyID, Already: already}
	if already {
		err := r.tx.QueryRow(ctx, `select tally_company_id from public.company_books
			where company_id = $1::uuid and ends_on is not null order by ends_on desc limit 1`, in.CompanyID).Scan(&res.PreviousTallyID)
		return res, err
	}
	matched, err := p.Matches.Resolve(in.Decisions)
	var re *rollover.Error
	if errors.As(err, &re) {
		return nil, refuse(re.Code, re.Message)
	} else if err != nil {
		return nil, err
	}
	res.Matched = len(matched)
	exec := func(what, sql string, args ...any) (int64, error) {
		tag, err := r.tx.Exec(ctx, sql, args...)
		if err != nil {
			return 0, fmt.Errorf("link %s: %w", what, err)
		}
		return tag.RowsAffected(), nil
	}

	if p.copyID != "" {
		if _, err := exec("remove copy", `delete from public.tally_companies where id = $1::uuid`, p.copyID); err != nil {
			return nil, err
		}
	}

	// The years: close the old one, open the new one.
	var oldBook string
	if err := r.tx.QueryRow(ctx, `insert into public.company_books (business_id, company_id, tally_company_id, company_name, ends_on)
		values ($1::uuid, $2::uuid, $3, $4, $5::date - 1)
		on conflict (business_id, tally_company_id) do update set ends_on = excluded.ends_on, company_name = excluded.company_name
		returning id::text`, r.tenant.BusinessID, in.CompanyID, p.oldTallyID, p.oldName, p.startsOn).Scan(&oldBook); err != nil {
		return nil, fmt.Errorf("link close year: %w", err)
	}
	if _, err := exec("open year", `insert into public.company_books (business_id, company_id, tally_company_id, company_name, starts_on)
		values ($1::uuid, $2::uuid, $3, $4, $5)`, r.tenant.BusinessID, in.CompanyID, in.Company.TallyID, in.Company.Name, p.startsOn); err != nil {
		return nil, err
	}

	// History: the old Tally company's vouchers and bills leave the sync's
	// sight. Those from the new year on are superseded.
	for table, dateCol := range map[string]string{"transactions": "transaction_date", "purchases": "purchase_date"} {
		if _, err := exec(table, `update public.`+table+` set closed_book_id = $2::uuid,
				tally_voucher_id = $4::text || tally_voucher_id,
				deleted_at = case when `+dateCol+` >= $3 then coalesce(deleted_at, now()) else deleted_at end
			where company_id = $1::uuid and closed_book_id is null`, in.CompanyID, oldBook, p.startsOn, closedKey+oldBook+":"); err != nil {
			return nil, err
		}
	}

	// Shops: matched ones move to their new ledger and opening balance; the
	// rest belong to the old year only. Every key is first put out of the way,
	// so a new ledger id can never meet an old one.
	if _, err := exec("shop keys", `update public.shops set tally_ledger_id = $2::text || tally_ledger_id
		where company_id = $1::uuid and tally_ledger_id not like 'closed:%'`, in.CompanyID, closedKey+oldBook+":"); err != nil {
		return nil, err
	}
	type shopLink struct {
		ShopID     string `json:"shop_id"`
		LedgerID   string `json:"ledger_id"`
		Opening    int64  `json:"opening"`
		Receivable int64  `json:"receivable"`
	}
	links := make([]shopLink, 0, len(matched))
	for _, l := range in.Ledgers {
		if id := matched[l.ID]; id != "" {
			links = append(links, shopLink{id, l.ID, l.Opening, l.Receivable})
		}
	}
	raw, _ := json.Marshal(links)
	n, err := exec("shops", `update public.shops s set tally_ledger_id = x.ledger_id,
			opening_balance_amount = abs(x.opening) / 100.0,
			opening_balance_type = case when x.opening > 0 then 'DR' when x.opening < 0 then 'CR' else '' end,
			balance_amount = abs(x.receivable) / 100.0,
			balance_type = case when x.receivable > 0 then 'DR' when x.receivable < 0 then 'CR' else '' end,
			receivable = x.receivable / 100.0,
			prior_net = coalesce((select sum(t.amount) from public.transactions t
			                      where t.shop_id = s.id and t.closed_book_id is not null and t.deleted_at is null), 0)
		from jsonb_to_recordset($2::jsonb) as x(shop_id uuid, ledger_id text, opening bigint, receivable bigint)
		where s.id = x.shop_id and s.company_id = $1::uuid`, in.CompanyID, string(raw))
	if err != nil {
		return nil, err
	}
	if int(n) != len(links) {
		return nil, fmt.Errorf("link shops: %d of %d updated", n, len(links))
	}
	archived, err := exec("old shops", `update public.shops set deleted_at = now()
		where company_id = $1::uuid and deleted_at is null and tally_ledger_id like 'closed:%'`, in.CompanyID)
	if err != nil {
		return nil, err
	}
	res.Archived = int(archived)

	if err := linkItems(r, "suppliers", "tally_ledger_id", in.CompanyID, oldBook, in.Suppliers); err != nil {
		return nil, err
	}
	if err := linkItems(r, "stock_items", "tally_item_id", in.CompanyID, oldBook, in.StockItems); err != nil {
		return nil, err
	}

	c := in.Company
	if _, err := exec("company", `update public.tally_companies set tally_company_id = $2, company_name = $3, company_number = $4,
			financial_year_from = nullif($5, '')::date, books_from = nullif($6, '')::date, ending_at = nullif($7, '')::date,
			period_from = nullif($8, '')::date, period_to = nullif($9, '')::date, sync_status = 'PENDING'
		where id = $1::uuid`, in.CompanyID, c.TallyID, c.Name, c.Number, c.FinancialYear, c.BooksFrom, c.EndingAt, c.PeriodFrom, c.PeriodTo); err != nil {
		return nil, err
	}
	s.Log.Info("Tally company linked", "business", r.tenant.slug, "company", in.CompanyID, "from", p.oldTallyID, "to", c.TallyID,
		"starts_on", p.StartsOn, "shops_matched", res.Matched, "shops_archived", res.Archived,
		"transactions_kept", p.TransactionsKept, "transactions_replaced", p.TransactionsReplaced)
	return res, nil
}

// linkItems moves suppliers or stock items (and what hangs on them: bills,
// minimum stock) to their ids in the new Tally company, by id or exact name.
// The others are soft-deleted, as the next sync would.
func linkItems(r *request, table, keyCol, companyID, oldBook string, list *[]rollover.Item) error {
	if list == nil {
		return nil // this part of the sync is off
	}
	ctx := r.Context()
	rows, err := r.tx.Query(ctx, `select id::text, `+keyCol+`, name from public.`+table+`
		where company_id = $1::uuid and deleted_at is null`, companyID)
	if err != nil {
		return err
	}
	have := map[string]rollover.Item{}
	for rows.Next() {
		var id string
		var it rollover.Item
		if err := rows.Scan(&id, &it.ID, &it.Name); err != nil {
			rows.Close()
			return err
		}
		have[id] = it
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var ids, keys []string
	for key, id := range rollover.MatchItems(*list, have) {
		ids, keys = append(ids, id), append(keys, key)
	}
	if _, err := r.tx.Exec(ctx, `update public.`+table+` set `+keyCol+` = $2::text || `+keyCol+`
		where company_id = $1::uuid and `+keyCol+` not like 'closed:%'`, companyID, closedKey+oldBook+":"); err != nil {
		return fmt.Errorf("link %s keys: %w", table, err)
	}
	if _, err := r.tx.Exec(ctx, `update public.`+table+` t set `+keyCol+` = x.key
		from unnest($2::uuid[], $3::text[]) as x(id, key) where t.id = x.id and t.company_id = $1::uuid`, companyID, ids, keys); err != nil {
		return fmt.Errorf("link %s: %w", table, err)
	}
	if _, err := r.tx.Exec(ctx, `update public.`+table+` set deleted_at = now()
		where company_id = $1::uuid and deleted_at is null and `+keyCol+` like 'closed:%'`, companyID); err != nil {
		return fmt.Errorf("link %s old: %w", table, err)
	}
	return nil
}

// ---------------------------------------------------------------- financial years

// financialYear is one year of the app's year selector.
type financialYear struct {
	Label   string `json:"label"` // "2025-26"
	From    string `json:"from"`
	To      string `json:"to"`
	Current bool   `json:"current"`
}

const maxFinancialYears = 20

// financialYears lists the years from the one first falls in up to today's,
// newest first. start gives the day and month a year begins (nil = 1 April).
func financialYears(start, first *time.Time, today time.Time) []financialYear {
	month, dayOf := time.April, 1
	if start != nil {
		month, dayOf = start.Month(), start.Day()
	}
	begin := func(t time.Time) time.Time {
		b := time.Date(t.Year(), month, dayOf, 0, 0, 0, 0, time.UTC)
		if b.After(day(t)) {
			b = time.Date(t.Year()-1, month, dayOf, 0, 0, 0, 0, time.UTC)
		}
		return b
	}
	now := begin(today)
	oldest := now
	if first != nil && first.Before(now) {
		oldest = begin(*first)
	}
	out := []financialYear{}
	for y := now; !y.Before(oldest) && len(out) < maxFinancialYears; y = time.Date(y.Year()-1, month, dayOf, 0, 0, 0, 0, time.UTC) {
		end := time.Date(y.Year()+1, month, dayOf, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -1)
		label := fmt.Sprint(y.Year())
		if end.Year() != y.Year() {
			label = fmt.Sprintf("%d-%02d", y.Year(), end.Year()%100)
		}
		out = append(out, financialYear{Label: label, From: date(y), To: date(end), Current: y.Equal(now)})
	}
	return out
}
