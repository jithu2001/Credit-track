package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"wholeflow/internal/syncer"
	"wholeflow/internal/tally"
)

// Linking a new financial year's Tally company to an existing WholeFlow
// company, on the Cloud Sync page (web/static/link.js):
//
//	GET  /api/sync/link/companies    the WholeFlow companies to choose from
//	POST /api/sync/link/preview      {"tallyId", "companyId"}               changes nothing
//	POST /api/sync/link              {"tallyId", "companyId", "decisions"}

// linkTimeout covers reading the new company from Tally and the server's work.
const linkTimeout = 3 * time.Minute

type linkRequest struct {
	TallyID   string            `json:"tallyId"`
	CompanyID string            `json:"companyId"`
	Decisions map[string]string `json:"decisions"`
}

func readLink(w http.ResponseWriter, r *http.Request) (linkRequest, bool) {
	var in linkRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request.")
		return in, false
	}
	in.TallyID, in.CompanyID = strings.TrimSpace(in.TallyID), strings.TrimSpace(in.CompanyID)
	if in.TallyID == "" || in.CompanyID == "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "Choose the new Tally company and the WholeFlow company.")
		return in, false
	}
	return in, true
}

func (s *Server) linkFail(w http.ResponseWriter, err error) {
	if le, ok := syncer.IsLinkError(err); ok {
		writeErr(w, http.StatusConflict, le.Code, le.Message)
		return
	}
	var te *tally.Error
	if errors.As(err, &te) {
		writeErr(w, http.StatusBadGateway, string(te.Kind), tallyMessage(te))
		return
	}
	s.cloudFail(w, err)
}

func (s *Server) linkCompanies(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	list, err := s.Engine.CloudCompanies(ctx)
	if err != nil {
		s.linkFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"companies": list})
}

func (s *Server) linkPreview(w http.ResponseWriter, r *http.Request) {
	in, ok := readLink(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), linkTimeout)
	defer cancel()
	p, err := s.Engine.PreviewLink(ctx, in.TallyID, in.CompanyID)
	if err != nil {
		s.linkFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) linkApply(w http.ResponseWriter, r *http.Request) {
	in, ok := readLink(w, r)
	if !ok {
		return
	}
	// Not the request's context: closing the page must not stop it half way
	// between the server's change and this PC's settings.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), linkTimeout)
	defer cancel()
	res, err := s.Engine.LinkCompany(ctx, in.TallyID, in.CompanyID, in.Decisions)
	if res != nil {
		s.Scheduler.TriggerNow() // the new year's vouchers
	}
	if err != nil && res != nil {
		s.Log.Error("linked, but this PC is not up to date", "error", err.Error())
		writeErr(w, http.StatusInternalServerError, "LINKED_NOT_SAVED", err.Error())
		return
	}
	if err != nil {
		s.linkFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
