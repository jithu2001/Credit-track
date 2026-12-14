package cloud

import (
	"context"

	"wholeflow/internal/rollover"
)

// LinkProvider is implemented by backends that can link a new Tally company
// (a new financial year) to a company they already have.
type LinkProvider interface {
	// ListCompanies returns the business's companies.
	ListCompanies(ctx context.Context) ([]rollover.CloudCompany, error)
	// PreviewLink works out what LinkCompany would do; it changes nothing.
	PreviewLink(ctx context.Context, r rollover.Request) (*rollover.Preview, error)
	// LinkCompany makes the link, all or nothing. Repeating it is harmless.
	LinkCompany(ctx context.Context, r rollover.Request) (*rollover.Result, error)
}
