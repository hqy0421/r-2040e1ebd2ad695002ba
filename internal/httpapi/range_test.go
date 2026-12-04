package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clausechronicle/internal/model"
	"clausechronicle/internal/reports"
)

func rangeHTTPPlan() reports.RangePlan {
	return reports.RangePlan{
		Chronological: true,
		Clauses:       []string{"waterway-notice", "posted-hours"},
		Export:        true,
		Register: reports.RangeRegister{Cases: []model.RangeCase{
			{
				ID: "case-filing-cutoff",
				Context: model.CaseContext{
					Scope: "inner-bay", On: "2025-04-12", Known: "2025-05-12",
				},
				FiledRange: &model.Window{From: "2025-03-25", Through: "2025-04-05"},
			},
			{
				ID: "case-retain-cutoff",
				Context: model.CaseContext{
					Scope: "inner-bay", Known: "2025-05-12", Filed: "2025-03-31",
				},
				OnRange: &model.Window{From: "2025-05-25", Through: "2025-06-05"},
			},
			{
				ID: "case-upland-uniform",
				Context: model.CaseContext{
					Scope: "upland", On: "2025-04-12", Known: "2025-05-12",
				},
				FiledRange: &model.Window{From: "2025-03-20", Through: "2025-04-10"},
			},
		}},
	}
}

// rangeSeedHandler builds an in-memory server seeded with the frozen fixture.
func rangeSeedHandler(t *testing.T) http.Handler {
	t.Helper()
	h := server(t, "")
	for _, notice := range fixture(t) {
		send(t, h, http.MethodPost, "/v1/notices", notice, http.StatusCreated, nil)
	}
	return h
}

func rangePostRaw(t *testing.T, h http.Handler, route string, raw string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, route, strings.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	return rec
}

func TestRangeReviewHTTPBatchAndAlias(t *testing.T) {
	h := rangeSeedHandler(t)
	plan := rangeHTTPPlan()

	var review reports.RangeReview
	send(t, h, http.MethodPost, "/v1/range-review", plan, http.StatusOK, &review)
	if review.Sequence != 3 {
		t.Fatalf("sequence = %d, want 3", review.Sequence)
	}
	if review.Totals.Cases != 3 || review.Totals.Uniform != 1 || review.Totals.Branched != 2 ||
		review.Totals.Branches != 5 || review.Totals.EvidenceRequired != 2 ||
		review.Totals.BoundaryDates != 2 {
		t.Fatalf("totals = %+v", review.Totals)
	}
	if got := review.Cases[0].ID; got != "case-upland-uniform" {
		t.Fatalf("chronological first case = %q, want case-upland-uniform", got)
	}
	filing := review.Cases[1]
	if filing.ID != "case-filing-cutoff" || filing.Outcome != reports.RangeOutcomeBranched ||
		len(filing.Branches) != 2 {
		t.Fatalf("filing review = %+v", filing)
	}
	note := filing.Boundaries[0]
	if note.Date != "2025-04-01" || note.Kind != reports.BoundaryFilingCutoff ||
		!note.DecisionChanging || note.BranchIndex != 1 || note.ExactVersion != "water-2" {
		t.Fatalf("filing note = %+v", note)
	}
	if len(filing.EvidenceNeeds) != 1 || filing.EvidenceNeeds[0].Cutoff != "2025-04-01" {
		t.Fatalf("filing needs = %+v", filing.EvidenceNeeds)
	}

	// The date-range alias must route to the same analysis.
	var aliasReview reports.RangeReview
	send(t, h, http.MethodPost, "/v1/date-range-review", plan, http.StatusOK, &aliasReview)
	if len(aliasReview.Cases) != 3 || aliasReview.Cases[1].ID != "case-filing-cutoff" {
		t.Fatalf("alias review shape wrong: %+v", aliasReview.Cases)
	}
}

func TestRangeReviewHTTPExports(t *testing.T) {
	h := rangeSeedHandler(t)
	plan := rangeHTTPPlan()

	csvRec := export(t, h, "/v1/range-review/csv", plan)
	if ct := csvRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("csv content-type = %q", ct)
	}
	if cd := csvRec.Header().Get("Content-Disposition"); !strings.Contains(cd, "filename=range-review.csv") {
		t.Fatalf("csv content-disposition = %q", cd)
	}
	if seq := csvRec.Header().Get("X-Ledger-Sequence"); seq != "3" {
		t.Fatalf("csv X-Ledger-Sequence = %q", seq)
	}
	csvBody := csvRec.Body.String()
	for _, want := range []string{
		"case,label,dimension,range_from",
		"case-filing-cutoff",
		"2025-04-01:filing-cutoff",
		"harbor-gazette-008",
		"harbor-erratum-009",
		"Give five days' notice",
		"Give seven days' notice",
	} {
		if !strings.Contains(csvBody, want) {
			t.Errorf("CSV export missing %q", want)
		}
	}

	mdRec := export(t, h, "/v1/range-review/markdown", plan)
	if ct := mdRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/markdown") {
		t.Fatalf("md content-type = %q", ct)
	}
	if cd := mdRec.Header().Get("Content-Disposition"); !strings.Contains(cd, "filename=range-review.md") {
		t.Fatalf("md content-disposition = %q", cd)
	}
	if seq := mdRec.Header().Get("X-Ledger-Sequence"); seq != "3" {
		t.Fatalf("md X-Ledger-Sequence = %q", seq)
	}
	mdBody := mdRec.Body.String()
	for _, want := range []string{
		"# Date-range transition review",
		"strict inequality semantics",
		"Cutoff boundaries and the exact day",
		"Dates that still need evidence",
		"citations are never spliced across dates",
		"harbor-erratum-009",
	} {
		if !strings.Contains(mdBody, want) {
			t.Errorf("Markdown export missing %q", want)
		}
	}
}

func TestRangeApplicableHTTPEndpoint(t *testing.T) {
	h := rangeSeedHandler(t)
	caseBody := map[string]any{
		"id":          "one-filing",
		"label":       "single convenience query",
		"context":     map[string]string{"scope": "inner-bay", "on": "2025-04-12", "known": "2025-05-12"},
		"filed_range": map[string]string{"from": "2025-03-25", "through": "2025-04-05"},
	}

	// Wrapper shape: {"case": ..., "clauses": [...], "export": true}.
	var wrapped struct {
		Sequence uint64                  `json:"sequence"`
		Review   reports.RangeCaseReview `json:"review"`
	}
	send(t, h, http.MethodPost, "/v1/range-applicable", map[string]any{
		"case":    caseBody,
		"clauses": []string{"waterway-notice"},
		"export":  true,
	}, http.StatusOK, &wrapped)
	if wrapped.Sequence != 3 || wrapped.Review.ID != "one-filing" {
		t.Fatalf("wrapped applicable response = %+v", wrapped)
	}
	if wrapped.Review.Outcome != reports.RangeOutcomeBranched || len(wrapped.Review.Branches) != 2 {
		t.Fatalf("wrapped review = %+v", wrapped.Review)
	}
	if wrapped.Review.Branches[1].Export == nil ||
		wrapped.Review.Branches[1].Export.Context.Filed != "2025-04-01" {
		t.Fatalf("wrapper per-branch export missing: %+v", wrapped.Review.Branches[1].Export)
	}

	// Bare case body with top-level clause keys is accepted as a batch-import
	// friendly shorthand.
	raw := `{"id":"bare-on","context":{"scope":"inner-bay","known":"2025-05-12","filed":"2025-03-31"},` +
		`"on_range":{"from":"2025-05-25","through":"2025-06-05"},"clause":"waterway-notice"}`
	rec := rangePostRaw(t, h, "/v1/range-applicable", raw)
	if rec.Code != http.StatusOK {
		t.Fatalf("bare applicable HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var bare struct {
		Review reports.RangeCaseReview `json:"review"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &bare); err != nil {
		t.Fatal(err)
	}
	if bare.Review.ID != "bare-on" || bare.Review.Dimension != model.RangeOn ||
		len(bare.Review.Branches) != 2 || bare.Review.Boundaries[0].Date != "2025-06-01" {
		t.Fatalf("bare applicable review = %+v", bare.Review)
	}

	// Missing case object is a 400.
	bad := rangePostRaw(t, h, "/v1/range-applicable", `{"clauses":["waterway-notice"]}`)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("missing case status = %d, want 400", bad.Code)
	}
}

func TestRangeReviewHTTPRejectsBadInput(t *testing.T) {
	h := rangeSeedHandler(t)
	badPlan := reports.RangePlan{
		Clauses: []string{"waterway-notice"},
		Register: reports.RangeRegister{Cases: []model.RangeCase{{
			ID:      "bad-range",
			Context: model.CaseContext{Scope: "inner-bay", On: "2025-04-12", Known: "2025-05-12"},
		}}},
	}
	// Domain validation failure -> 400 on JSON and export routes alike.
	send(t, h, http.MethodPost, "/v1/range-review", badPlan, http.StatusBadRequest, nil)
	send(t, h, http.MethodPost, "/v1/range-review/csv", badPlan, http.StatusBadRequest, nil)
	send(t, h, http.MethodPost, "/v1/range-review/markdown", badPlan, http.StatusBadRequest, nil)

	// Malformed JSON -> 400.
	rec := rangePostRaw(t, h, "/v1/range-review", `{not valid json`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed JSON status = %d, want 400", rec.Code)
	}

	// Body over the 1 MiB ceiling -> 413 before parsing.
	oversized := strings.Repeat(" ", 1<<20+16)
	big := rangePostRaw(t, h, "/v1/range-review", oversized)
	if big.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized status = %d, want 413", big.Code)
	}
}
