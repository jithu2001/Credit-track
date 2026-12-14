// Package rollover links a new Tally company (a new financial year, e.g. after
// Tally's "Split company data") to a company WholeFlow already has. It holds
// the messages between the Tally PC and the server, and the matching of the
// new company's ledgers to the existing shops. Nothing here touches Tally or
// the database.
package rollover

import (
	"sort"
	"strings"
	"unicode"
)

// Ledger is a shop ledger of the new Tally company. Amounts are in paise, Dr positive.
type Ledger struct {
	ID         string   `json:"id"` // Tally ledger GUID
	Name       string   `json:"name"`
	Aliases    []string `json:"aliases,omitempty"`
	GSTIN      string   `json:"gstin,omitempty"`
	Phones     []string `json:"phones,omitempty"`
	Opening    int64    `json:"opening"`
	Receivable int64    `json:"receivable"`
}

// Shop is a shop WholeFlow has. Closing is its balance in paise on the last
// day before the new company starts.
type Shop struct {
	ID       string   `json:"id"`
	LedgerID string   `json:"-"`
	Name     string   `json:"name"`
	Aliases  []string `json:"-"`
	GSTIN    string   `json:"gstin,omitempty"`
	Phones   []string `json:"phones,omitempty"`
	Closing  int64    `json:"closing"`
}

// Item is a supplier or stock item: matched by GUID or exact name only.
type Item struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Company describes the new Tally company.
type Company struct {
	TallyID       string `json:"tally_company_id"`
	Name          string `json:"company_name"`
	Number        string `json:"company_number"`
	FinancialYear string `json:"financial_year_from"` // YYYY-MM-DD or ""
	BooksFrom     string `json:"books_from"`
	EndingAt      string `json:"ending_at"`
	PeriodFrom    string `json:"period_from"`
	PeriodTo      string `json:"period_to"`
}

// Request asks to preview or make a link.
type Request struct {
	CompanyID string   `json:"company_id"` // the existing WholeFlow company
	Company   Company  `json:"company"`
	Ledgers   []Ledger `json:"ledgers"`
	// Nil when that part of the sync is off: the rows are then left alone.
	Suppliers  *[]Item `json:"suppliers"`
	StockItems *[]Item `json:"stock_items"`
	// Decisions on ledgers that are not certain: ledger id → shop id, or ""
	// for "a new shop". Every uncertain ledger needs one to make the link.
	Decisions map[string]string `json:"decisions,omitempty"`
}

// CloudCompany is an existing WholeFlow company a Tally company can be linked to.
type CloudCompany struct {
	ID      string `json:"id"`
	TallyID string `json:"tally_company_id"`
	Name    string `json:"company_name"`
}

// Companies answers GET /pc/companies.
type Companies struct {
	Companies []CloudCompany `json:"companies"`
}

// Pair is a ledger matched to a shop for certain.
type Pair struct {
	Ledger Ledger `json:"ledger"`
	Shop   Shop   `json:"shop"`
	Reason string `json:"reason"`
}

// Candidate is a shop a ledger may be.
type Candidate struct {
	ShopID string `json:"shop_id"`
	Reason string `json:"reason"`
}

// Review is a ledger a person must decide on, best candidate first.
type Review struct {
	Ledger     Ledger      `json:"ledger"`
	Candidates []Candidate `json:"candidates"`
}

// Matches is the outcome of Match.
type Matches struct {
	Certain []Pair   `json:"certain"`
	Review  []Review `json:"review"`
	New     []Ledger `json:"new"`  // nothing like them among the shops
	Left    []Shop   `json:"left"` // shops without a certain match (the candidates are among them)
}

// Difference is a matched shop whose balance at the end of the old year is
// not the new year's opening balance.
type Difference struct {
	Name    string `json:"name"`
	Closing int64  `json:"closing"`
	Opening int64  `json:"opening"`
}

// Preview answers POST /pc/link/preview. Nothing has changed yet.
type Preview struct {
	Matches
	CompanyName      string `json:"company_name"` // the existing company
	StartsOn         string `json:"starts_on"`    // first day taken from the new Tally company
	TransactionsKept int    `json:"transactions_kept"`
	// TransactionsReplaced are on or after StartsOn in the old Tally company:
	// the new Tally company's vouchers take their place.
	TransactionsReplaced int          `json:"transactions_replaced"`
	Differences          []Difference `json:"differences"`
	// SeparateCopy: the new Tally company was already synced as a company of
	// its own; that copy is removed and read again from Tally.
	SeparateCopy bool `json:"separate_copy"`
}

// Result answers POST /pc/link.
type Result struct {
	CompanyID       string `json:"company_id"`
	PreviousTallyID string `json:"previous_tally_company_id"`
	Matched         int    `json:"matched"`
	Archived        int    `json:"archived"` // shops only the old year had
	Already         bool   `json:"already"`  // it was linked before (a repeated request)
}

// ---------------------------------------------------------------- matching

// Reasons shown to the person reviewing.
const (
	ReasonSameID      = "Same ledger in Tally"
	ReasonSameName    = "Same name"
	ReasonOtherGSTIN  = "Same name, but a different GSTIN"
	ReasonSeveral     = "More than one ledger has this name"
	ReasonAlias       = "The name is an alias of the other"
	ReasonGSTIN       = "Same GSTIN, different name"
	ReasonPhone       = "Same phone number, different name"
	ReasonSimilarName = "Similar name"
)

const maxCandidates = 5

// Key is a name without case, punctuation and spacing.
func Key(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func gstin(s string) string { return strings.ToUpper(strings.Join(strings.Fields(s), "")) }

// phone is the last ten digits, or "" when there are fewer.
func phone(s string) string {
	var d []rune
	for _, r := range s {
		if r >= '0' && r <= '9' {
			d = append(d, r)
		}
	}
	if len(d) < 10 {
		return ""
	}
	return string(d[len(d)-10:])
}

// Match pairs ledgers with shops. Only the same Tally GUID, or a name that
// exactly one ledger and one shop have without contradicting GSTINs, is
// certain. A ledger that resembles a shop in any other way goes to Review.
func Match(ledgers []Ledger, shops []Shop) Matches {
	m := Matches{Certain: []Pair{}, Review: []Review{}, New: []Ledger{}, Left: []Shop{}}
	taken := make([]bool, len(shops))
	done := make([]bool, len(ledgers))
	pair := func(l, s int, reason string) {
		taken[s], done[l] = true, true
		m.Certain = append(m.Certain, Pair{ledgers[l], shops[s], reason})
	}

	byID := map[string]int{}
	for i, s := range shops {
		if s.LedgerID != "" {
			byID[s.LedgerID] = i
		}
	}
	for i, l := range ledgers {
		if s, ok := byID[l.ID]; ok && !taken[s] {
			pair(i, s, ReasonSameID)
		}
	}

	shopsByName, ledgersByName := map[string][]int{}, map[string][]int{}
	for i, s := range shops {
		if k := Key(s.Name); k != "" && !taken[i] {
			shopsByName[k] = append(shopsByName[k], i)
		}
	}
	for i, l := range ledgers {
		if k := Key(l.Name); k != "" && !done[i] {
			ledgersByName[k] = append(ledgersByName[k], i)
		}
	}
	for i, l := range ledgers {
		if done[i] {
			continue
		}
		k := Key(l.Name)
		if len(shopsByName[k]) != 1 || len(ledgersByName[k]) != 1 {
			continue
		}
		s := shopsByName[k][0]
		if a, b := gstin(l.GSTIN), gstin(shops[s].GSTIN); a != "" && b != "" && a != b {
			continue
		}
		pair(i, s, ReasonSameName)
	}

	for i, l := range ledgers {
		if done[i] {
			continue
		}
		cands := candidates(l, shops, taken, len(ledgersByName[Key(l.Name)]) > 1)
		if len(cands) == 0 {
			m.New = append(m.New, l)
		} else {
			m.Review = append(m.Review, Review{l, cands})
		}
	}
	for i, s := range shops {
		if !taken[i] {
			m.Left = append(m.Left, s)
		}
	}
	sort.SliceStable(m.Left, func(i, j int) bool { return strings.ToLower(m.Left[i].Name) < strings.ToLower(m.Left[j].Name) })
	return m
}

// candidates lists the free shops a ledger may be, most likely first.
func candidates(l Ledger, shops []Shop, taken []bool, nameShared bool) []Candidate {
	type scored struct {
		Candidate
		score float64
	}
	lk, lg := Key(l.Name), gstin(l.GSTIN)
	aliases, phones := map[string]bool{}, map[string]bool{}
	for _, a := range l.Aliases {
		if k := Key(a); k != "" {
			aliases[k] = true
		}
	}
	for _, p := range l.Phones {
		if p = phone(p); p != "" {
			phones[p] = true
		}
	}
	var list []scored
	for i, s := range shops {
		if taken[i] {
			continue
		}
		sk := Key(s.Name)
		sameAlias := aliases[sk]
		for _, a := range s.Aliases {
			sameAlias = sameAlias || (lk != "" && Key(a) == lk)
		}
		samePhone := false
		for _, p := range s.Phones {
			samePhone = samePhone || phones[phone(p)]
		}
		sg := gstin(s.GSTIN)
		similar := similarity(lk, sk)
		c := scored{Candidate: Candidate{ShopID: s.ID}}
		switch {
		case lk != "" && lk == sk:
			c.score, c.Reason = 5, ReasonSeveral
			if lg != "" && sg != "" && lg != sg {
				c.score, c.Reason = 2, ReasonOtherGSTIN
			} else if !nameShared && lg != "" && lg == sg {
				c.score = 6
			}
		case sameAlias:
			c.score, c.Reason = 4, ReasonAlias
		case lg != "" && lg == sg:
			c.score, c.Reason = 3+similar, ReasonGSTIN
		case samePhone:
			c.score, c.Reason = 2+similar, ReasonPhone
		case similar >= 0.82:
			c.score, c.Reason = similar, ReasonSimilarName
		default:
			continue
		}
		list = append(list, c)
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].score > list[j].score })
	if len(list) > maxCandidates {
		list = list[:maxCandidates]
	}
	out := make([]Candidate, len(list))
	for i, c := range list {
		out[i] = c.Candidate
	}
	return out
}

// similarity is 1 - edit distance / longer length (0 for an empty name).
func similarity(a, b string) float64 {
	x, y := []rune(a), []rune(b)
	if len(x) < len(y) {
		x, y = y, x
	}
	if len(y) == 0 || float64(len(y)) < 0.82*float64(len(x)) {
		return 0 // the lengths alone put it under the threshold
	}
	row := make([]int, len(y)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(x); i++ {
		diag := row[0]
		row[0] = i
		for j := 1; j <= len(y); j++ {
			cost := diag
			if x[i-1] != y[j-1] {
				cost++
			}
			diag = row[j]
			row[j] = min(cost, row[j]+1, row[j-1]+1)
		}
	}
	return 1 - float64(row[len(y)])/float64(len(x))
}

// Error is a refusal a person can act on.
type Error struct{ Code, Message string }

func (e *Error) Error() string { return e.Message }

// Resolve applies the decisions to m: ledger id → shop id for every matched
// ledger. Every ledger in Review needs a decision, only shops that are free
// may be chosen, and no shop twice.
func (m Matches) Resolve(decisions map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(m.Certain)+len(decisions))
	for _, p := range m.Certain {
		out[p.Ledger.ID] = p.Shop.ID
	}
	free := map[string]string{}
	for _, s := range m.Left {
		free[s.ID] = s.Name
	}
	used := map[string]string{}
	choose := func(l Ledger, shopID string) error {
		if shopID == "" {
			return nil
		}
		name, ok := free[shopID]
		if !ok {
			return &Error{"REVIEW_CHANGED", "The shops have changed since the review (" + l.Name + "). Please review again."}
		}
		if other := used[shopID]; other != "" {
			return &Error{"SHOP_CHOSEN_TWICE", name + " is chosen for both " + other + " and " + l.Name + ". Choose it once."}
		}
		used[shopID] = l.Name
		out[l.ID] = shopID
		return nil
	}
	for _, r := range m.Review {
		id, ok := decisions[r.Ledger.ID]
		if !ok {
			return nil, &Error{"REVIEW_NEEDED", "Decide which shop “" + r.Ledger.Name + "” is, then link."}
		}
		if err := choose(r.Ledger, id); err != nil {
			return nil, err
		}
	}
	for _, l := range m.New {
		if err := choose(l, decisions[l.ID]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// MatchItems pairs suppliers or stock items by GUID, else by a name only one
// of each side has: new Tally id → existing row id. have is keyed row id → item
// (Item.ID being the Tally GUID it has now).
func MatchItems(list []Item, have map[string]Item) map[string]string {
	out := map[string]string{}
	used := map[string]bool{}
	byGUID, byName := map[string]string{}, map[string][]string{}
	for row, it := range have {
		byGUID[it.ID] = row
	}
	for _, it := range list {
		if row, ok := byGUID[it.ID]; ok && !used[row] {
			out[it.ID], used[row] = row, true
		}
	}
	for row, it := range have {
		if k := Key(it.Name); k != "" && !used[row] {
			byName[k] = append(byName[k], row)
		}
	}
	count := map[string]int{}
	for _, it := range list {
		if out[it.ID] == "" {
			count[Key(it.Name)]++
		}
	}
	for _, it := range list {
		k := Key(it.Name)
		if rows := byName[k]; out[it.ID] == "" && len(rows) == 1 && count[k] == 1 {
			out[it.ID] = rows[0]
		}
	}
	return out
}
