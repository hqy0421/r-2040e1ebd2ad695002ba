package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"clausechronicle/internal/model"
	"clausechronicle/internal/reports"
)

func (a api) rangeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/range-review", a.rangeReviewJSON)
	mux.HandleFunc("POST /v1/range-review/csv", a.rangeReviewCSV)
	mux.HandleFunc("POST /v1/range-review/markdown", a.rangeReviewMarkdown)
	// Alias for callers that name the capability after the uncertain window.
	mux.HandleFunc("POST /v1/date-range-review", a.rangeReviewJSON)
	// Single-case, single/multi-clause convenience query.
	mux.HandleFunc("POST /v1/range-applicable", a.rangeApplicable)
}

// decodeRangePayload reads the 1 MiB request body and parses the batch plan,
// tolerating the plan-level flat aliases accepted by RangePlan.
func decodeRangePayload(w http.ResponseWriter, r *http.Request) (reports.RangePlan, *uint64, bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
	if err != nil {
		reply(w, 0, nil, model.Invalid("cannot read range request"))
		return reports.RangePlan{}, nil, false
	}
	if len(raw) > 1<<20 {
		write(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request exceeds 1 MiB"})
		return reports.RangePlan{}, nil, false
	}
	var envelope struct {
		Sequence *uint64 `json:"sequence"`
	}
	_ = json.Unmarshal(raw, &envelope)
	var plan reports.RangePlan
	if err := json.Unmarshal(raw, &plan); err != nil {
		reply(w, 0, nil, model.Invalid("invalid JSON range request: %v", err))
		return reports.RangePlan{}, nil, false
	}
	return plan, envelope.Sequence, true
}

func (a api) rangeReviewJSON(w http.ResponseWriter, r *http.Request) {
	plan, sequence, ok := decodeRangePayload(w, r)
	if !ok {
		return
	}
	snapshot, err := selectSequence(a.ledger.Snapshot(), sequence)
	if err != nil {
		reply(w, 0, nil, err)
		return
	}
	review, err := reports.ReviewRanges(snapshot, plan)
	reply(w, http.StatusOK, review, err)
}

func (a api) rangeReviewCSV(w http.ResponseWriter, r *http.Request) {
	plan, sequence, ok := decodeRangePayload(w, r)
	if !ok {
		return
	}
	plan.Explain = false
	snapshot, err := selectSequence(a.ledger.Snapshot(), sequence)
	if err != nil {
		reply(w, 0, nil, err)
		return
	}
	review, err := reports.ReviewRanges(snapshot, plan)
	if err != nil {
		reply(w, 0, nil, err)
		return
	}
	var buffer bytes.Buffer
	if err := reports.WriteRangeReviewCSV(&buffer, review); err != nil {
		reply(w, 0, nil, err)
		return
	}
	sendExport(w, "text/csv", "range-review.csv", review.Sequence, buffer.Bytes())
}

func (a api) rangeReviewMarkdown(w http.ResponseWriter, r *http.Request) {
	plan, sequence, ok := decodeRangePayload(w, r)
	if !ok {
		return
	}
	plan.Explain = false
	snapshot, err := selectSequence(a.ledger.Snapshot(), sequence)
	if err != nil {
		reply(w, 0, nil, err)
		return
	}
	review, err := reports.ReviewRanges(snapshot, plan)
	if err != nil {
		reply(w, 0, nil, err)
		return
	}
	var buffer bytes.Buffer
	if err := reports.WriteRangeReviewMarkdown(&buffer, review); err != nil {
		reply(w, 0, nil, err)
		return
	}
	sendExport(w, "text/markdown", "range-review.md", review.Sequence, buffer.Bytes())
}

type rangeApplicableWire struct {
	Sequence *uint64          `json:"sequence"`
	Case     *model.RangeCase `json:"case"`
	Clauses  []string         `json:"clauses"`
	Clause   string           `json:"clause"`
	Export   bool             `json:"export,omitempty"`
	Explain  bool             `json:"explain,omitempty"`
}

func (a api) rangeApplicable(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
	if err != nil {
		reply(w, 0, nil, model.Invalid("cannot read range request"))
		return
	}
	if len(raw) > 1<<20 {
		write(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request exceeds 1 MiB"})
		return
	}
	var wire rangeApplicableWire
	if err := json.Unmarshal(raw, &wire); err != nil {
		reply(w, 0, nil, model.Invalid("invalid JSON range request: %v", err))
		return
	}
	item := wire.Case
	if item == nil {
		var direct model.RangeCase
		if err := json.Unmarshal(raw, &direct); err == nil && direct.ID != "" {
			item = &direct
		}
	}
	if item == nil {
		reply(w, 0, nil, model.Invalid("range-applicable requires a case object"))
		return
	}
	clauses := wire.Clauses
	if len(clauses) == 0 && wire.Clause != "" {
		clauses = []string{wire.Clause}
	}
	snapshot, err := selectSequence(a.ledger.Snapshot(), wire.Sequence)
	if err != nil {
		reply(w, 0, nil, err)
		return
	}
	review, err := reports.AnalyzeRangeCase(snapshot, *item, clauses, wire.Export, wire.Explain)
	reply(w, http.StatusOK, struct {
		Sequence uint64                  `json:"sequence"`
		Review   reports.RangeCaseReview `json:"review"`
	}{snapshot.Sequence, review}, err)
}
