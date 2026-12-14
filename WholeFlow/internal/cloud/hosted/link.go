package hosted

import (
	"context"
	"net/http"

	"wholeflow/internal/cloud"
	"wholeflow/internal/rollover"
)

var _ cloud.LinkProvider = (*Storage)(nil)

func (s *Storage) ListCompanies(ctx context.Context) ([]rollover.CloudCompany, error) {
	var out rollover.Companies
	err := s.call(ctx, "list companies", http.MethodGet, "companies", nil, nil, &out)
	return out.Companies, err
}

func (s *Storage) PreviewLink(ctx context.Context, r rollover.Request) (*rollover.Preview, error) {
	var out rollover.Preview
	if err := s.call(ctx, "preview link", http.MethodPost, "link/preview", nil, r, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *Storage) LinkCompany(ctx context.Context, r rollover.Request) (*rollover.Result, error) {
	var out rollover.Result
	if err := s.call(ctx, "link company", http.MethodPost, "link", nil, r, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
