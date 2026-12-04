package reports_test

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"

	"clausechronicle/internal/ledger"
	"clausechronicle/internal/model"
	"clausechronicle/internal/publish"
	"clausechronicle/internal/reports"
	"clausechronicle/internal/resolve"
)

func rangeFixtureNotices(t *testing.T) []model.Notice {
	t.Helper()
	raw, err := os.ReadFile("../../fixtures/gazettes.json")
	if err != nil {
		t.Fatal(err)
	}
	var notices []model.Notice
	if err := json.Unmarshal(raw, &notices); err != nil {
		t.Fatal(err)
	}
	return notices
}

// rangeSnapshot seeds an in-memory ledger with the frozen gazette fixture,
// the same data the HTTP and CLI smoke checks use.
func rangeSnapshot(t *testing.T) ledger.Snapshot {
	t.Helper()
	store, err := ledger.Open("")
	if err != nil {
		t.Fatal(err)
	}
	service := publish.Service{Ledger: store}
	for _, notice := range rangeFixtureNotices(t) {
		if _, err := service.Submit(notice); err != nil {
			t.Fatalf("seed notice %s: %v", notice.ID, err)
		}
	}
	return store.Snapshot()
}

func rangeWindow(from, through string) *model.Window {
	return &model.Window{From: model.Day(from), Through: model.Day(through)}
}

func rangeInnerContext(on string) model.CaseContext {
	return model.CaseContext{Scope: "inner-bay", On: model.Day(on), Known: "2025-05-12"}
}

func rangeUniformOld() model.RangeCase {
	return model.RangeCase{
		ID:         "case-uniform-old",
		Label:      "Range entirely inside retention zone",
		Context:    rangeInnerContext("2025-04-12"),
		FiledRange: rangeWindow("2025-03-01", "2025-03-31"),
	}
}

func rangeFilingCutoff() model.RangeCase {
	return model.RangeCase{
		ID:         "case-filing-cutoff",
		Label:      "Range crosses the filing cutoff 2025-04-01",
		Context:    rangeInnerContext("2025-04-12"),
		FiledRange: rangeWindow("2025-03-25", "2025-04-05"),
	}
}

func rangeRetentionCutoff() model.RangeCase {
	return model.RangeCase{
		ID:      "case-retain-cutoff",
		Label:   "Case-date range crosses retention end 2025-06-01",
		Context: model.CaseContext{Scope: "inner-bay", Known: "2025-05-12", Filed: "2025-03-31"},
		OnRange: rangeWindow("2025-05-25", "2025-06-05"),
	}
}

func rangeUplandUniform() model.RangeCase {
	return model.RangeCase{
		ID:         "case-upland-uniform",
		Label:      "Upland uses Union text regardless",
		Context:    model.CaseContext{Scope: "upland", On: "2025-04-12", Known: "2025-05-12"},
		FiledRange: rangeWindow("2025-03-20", "2025-04-10"),
	}
}

func rangeBatchPlan(cases ...model.RangeCase) reports.RangePlan {
	return reports.RangePlan{
		Chronological: true,
		Register:      reports.RangeRegister{Cases: cases},
		Clauses:       []string{"waterway-notice", "posted-hours"},
		Export:        true,
	}
}

func findRangeCase(t *testing.T, review reports.RangeReview, id string) reports.RangeCaseReview {
	t.Helper()
	for _, caseReview := range review.Cases {
		if caseReview.ID == id {
			return caseReview
		}
	}
	t.Fatalf("case %s missing from review (have %d cases)", id, len(review.Cases))
	return reports.RangeCaseReview{}
}

func rangeFinding(t *testing.T, branch reports.RangeBranch, clause string) resolve.Result {
	t.Helper()
	for _, result := range branch.Findings {
		if result.Clause == clause {
			return result
		}
	}
	t.Fatalf("branch %d has no finding for %s", branch.Index, clause)
	return resolve.Result{}
}

func rangeExportNode(t *testing.T, branch reports.RangeBranch, clause string) resolve.Result {
	t.Helper()
	if branch.Export == nil {
		t.Fatalf("branch %d has no export graph", branch.Index)
	}
	for _, node := range branch.Export.Nodes {
		if node.Clause == clause {
			return node
		}
	}
	t.Fatalf("export graph of branch %d has no node %s", branch.Index, clause)
	return resolve.Result{}
}

// TestRangeReviewBatchScenarios exercises the five required behaviors against
// the frozen fixture: uniform single conclusion, filing cutoff split with
// exact-day attribution, retention cutoff split, out-of-lineage uniform case,
// chronological ordering and batch totals.
func TestRangeReviewBatchScenarios(t *testing.T) {
	snapshot := rangeSnapshot(t)
	plan := rangeBatchPlan(
		rangeFilingCutoff(), // input order is deliberately non-chronological
		rangeRetentionCutoff(),
		rangeUplandUniform(),
		rangeUniformOld(),
	)
	review, err := reports.ReviewRanges(snapshot, plan)
	if err != nil {
		t.Fatalf("ReviewRanges: %v", err)
	}
	if review.Sequence != 3 {
		t.Fatalf("sequence = %d, want 3", review.Sequence)
	}

	// Chronological sort: window from asc, then scope, then id.
	gotOrder := make([]string, 0, len(review.Cases))
	for _, caseReview := range review.Cases {
		gotOrder = append(gotOrder, caseReview.ID)
	}
	wantOrder := []string{
		"case-uniform-old",    // filed window from 2025-03-01
		"case-upland-uniform", // filed window from 2025-03-20
		"case-filing-cutoff",  // filed window from 2025-03-25
		"case-retain-cutoff",  // on window from 2025-05-25
	}
	if strings.Join(gotOrder, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("chronological order = %v, want %v", gotOrder, wantOrder)
	}
	wantTotals := reports.RangeTotals{
		Cases: 4, Uniform: 2, Branched: 2, Branches: 6,
		EvidenceRequired: 2, BoundaryDates: 2, BoundaryNotes: 2,
	}
	if review.Totals != wantTotals {
		t.Fatalf("totals = %+v, want %+v", review.Totals, wantTotals)
	}

	// --- Uniform case entirely inside the transition-retained zone ----------
	uniform := findRangeCase(t, review, "case-uniform-old")
	if uniform.Outcome != reports.RangeOutcomeUniform || uniform.EvidenceStatus != reports.EvidenceSufficient {
		t.Fatalf("uniform case outcome=%s status=%s", uniform.Outcome, uniform.EvidenceStatus)
	}
	if len(uniform.Branches) != 1 || len(uniform.Conclusion) != 2 {
		t.Fatalf("uniform case branches=%d conclusion=%d", len(uniform.Branches), len(uniform.Conclusion))
	}
	if len(uniform.Boundaries) != 0 || len(uniform.EvidenceNeeds) != 0 {
		t.Fatalf("uniform case should have no gates/needs, got %d notes %d needs",
			len(uniform.Boundaries), len(uniform.EvidenceNeeds))
	}
	water := rangeFinding(t, uniform.Branches[0], "waterway-notice")
	if water.Version != "water-1" || water.Scope != "union" || water.Source == nil ||
		water.Source.Notice != "union-gazette-001" || water.Source.Sequence != 1 {
		t.Fatalf("uniform waterway = %+v", water)
	}
	if !strings.Contains(water.Text, "seven days") {
		t.Fatalf("uniform text = %q, want seven-day text", water.Text)
	}
	if len(water.RetainedAgainst) != 1 || water.RetainedAgainst[0] != "water-2" {
		t.Fatalf("uniform retained = %v, want [water-2]", water.RetainedAgainst)
	}
	if uniform.Branches[0].Export == nil || uniform.Branches[0].Export.Context.Filed != "2025-03-01" {
		t.Fatalf("uniform branch export missing or wrong filed context: %+v", uniform.Branches[0].Export)
	}

	// --- Upland case crossing the harbor gate stays uniformly union ---------
	upland := findRangeCase(t, review, "case-upland-uniform")
	if upland.Outcome != reports.RangeOutcomeUniform || upland.EvidenceStatus != reports.EvidenceSufficient {
		t.Fatalf("upland outcome=%s status=%s", upland.Outcome, upland.EvidenceStatus)
	}
	if len(upland.Branches) != 1 || len(upland.Boundaries) != 0 || len(upland.EvidenceNeeds) != 0 {
		t.Fatalf("upland must be one clean conclusion with no irrelevant harbor gate: branches=%d notes=%d needs=%d",
			len(upland.Branches), len(upland.Boundaries), len(upland.EvidenceNeeds))
	}
	uplandWater := rangeFinding(t, upland.Branches[0], "waterway-notice")
	if uplandWater.Version != "water-1" || uplandWater.Scope != "union" {
		t.Fatalf("upland waterway = %s/%s, want water-1/union", uplandWater.Version, uplandWater.Scope)
	}

	// --- Filing cutoff split ----------------------------------------------
	filing := findRangeCase(t, review, "case-filing-cutoff")
	if filing.Outcome != reports.RangeOutcomeBranched || filing.EvidenceStatus != reports.EvidenceRequired {
		t.Fatalf("filing outcome=%s status=%s", filing.Outcome, filing.EvidenceStatus)
	}
	if len(filing.Branches) != 2 {
		t.Fatalf("filing branches = %d, want 2", len(filing.Branches))
	}
	early := filing.Branches[0]
	later := filing.Branches[1]
	if early.From != "2025-03-25" || early.Through != "2025-03-31" || early.Anchor != "2025-03-25" {
		t.Fatalf("early branch span = %s..%s anchor %s", early.From, early.Through, early.Anchor)
	}
	if later.From != "2025-04-01" || later.Through != "2025-04-05" || later.Anchor != "2025-04-01" {
		t.Fatalf("later branch span = %s..%s anchor %s (exact cutoff must anchor its own branch)",
			later.From, later.Through, later.Anchor)
	}
	earlyWater := rangeFinding(t, early, "waterway-notice")
	laterWater := rangeFinding(t, later, "waterway-notice")
	if earlyWater.Version != "water-1" || !strings.Contains(earlyWater.Text, "seven days") ||
		earlyWater.Source == nil || earlyWater.Source.Notice != "union-gazette-001" ||
		earlyWater.Correction != nil {
		t.Fatalf("early citation wrong: %+v", earlyWater)
	}
	if len(earlyWater.RetainedAgainst) != 1 || earlyWater.RetainedAgainst[0] != "water-2" {
		t.Fatalf("early retained = %v", earlyWater.RetainedAgainst)
	}
	if laterWater.Version != "water-2" || laterWater.Scope != "harbor" ||
		!strings.Contains(laterWater.Text, "five days") {
		t.Fatalf("later citation wrong: %+v", laterWater)
	}
	if laterWater.Source == nil || laterWater.Source.Notice != "harbor-gazette-008" ||
		laterWater.Source.Sequence != 2 {
		t.Fatalf("later original source = %+v, want harbor-gazette-008 entry 2", laterWater.Source)
	}
	if laterWater.Correction == nil || laterWater.Correction.Notice != "harbor-erratum-009" ||
		laterWater.Correction.Sequence != 3 {
		t.Fatalf("later correction = %+v, want harbor-erratum-009 entry 3", laterWater.Correction)
	}

	// Exact-cutoff note carries the strict-side attribution.
	if len(filing.Boundaries) != 1 {
		t.Fatalf("filing notes = %d, want 1", len(filing.Boundaries))
	}
	note := filing.Boundaries[0]
	if note.Date != "2025-04-01" || note.Kind != reports.BoundaryFilingCutoff ||
		note.Clause != "waterway-notice" || note.Version != "water-2" || note.Scope != "harbor" {
		t.Fatalf("filing note identity = %+v", note)
	}
	if !note.DecisionChanging || note.BranchIndex != 1 ||
		note.ExactVersion != "water-2" || note.BeforeVersion != "water-1" {
		t.Fatalf("filing note attribution wrong: changing=%v branch=%d exact=%s before=%s",
			note.DecisionChanging, note.BranchIndex, note.ExactVersion, note.BeforeVersion)
	}
	for _, want := range []string{"strict", "2025-04-01", "ordinary-rule", "water-2", "water-1", "harbor-erratum-009"} {
		if !strings.Contains(note.Message, want) {
			t.Fatalf("filing note message %q missing %q", note.Message, want)
		}
	}

	// Evidence need names the decisive date and both branches the proof selects.
	if len(filing.EvidenceNeeds) != 1 {
		t.Fatalf("filing needs = %d, want 1", len(filing.EvidenceNeeds))
	}
	need := filing.EvidenceNeeds[0]
	if need.Dimension != model.RangeFiled || need.Cutoff != "2025-04-01" ||
		len(need.GateKinds) != 1 || need.GateKinds[0] != reports.BoundaryFilingCutoff ||
		len(need.Branches) != 2 || need.Branches[0] != 0 || need.Branches[1] != 1 ||
		need.ExactDayBranch != 1 || need.Priority != 1 {
		t.Fatalf("filing evidence need = %+v", need)
	}
	if !strings.Contains(need.Question, "acceptance date") || !strings.Contains(need.Question, "branch 1") {
		t.Fatalf("filing question = %q", need.Question)
	}

	// Clause variant pivots keep the two same-clause readings structurally apart.
	if len(filing.ClauseVariants) != 2 {
		t.Fatalf("variants = %d", len(filing.ClauseVariants))
	}
	variant := rangeVariant(t, filing, "waterway-notice")
	if variant.Consistent || len(variant.Citations) != 2 {
		t.Fatalf("waterway variant = %+v", variant)
	}
	c0, c1 := variant.Citations[0], variant.Citations[1]
	if c0.BranchIndex != 0 || c0.Version != "water-1" || c0.Source == nil || c0.Source.Notice != "union-gazette-001" ||
		c0.Correction != nil || c0.Range.From != "2025-03-25" || c0.Range.Through != "2025-03-31" {
		t.Fatalf("variant citation 0 must stay on branch 0 with union source: %+v", c0)
	}
	if c1.BranchIndex != 1 || c1.Version != "water-2" || c1.Source == nil || c1.Source.Notice != "harbor-gazette-008" ||
		c1.Correction == nil || c1.Correction.Notice != "harbor-erratum-009" ||
		c1.Range.From != "2025-04-01" {
		t.Fatalf("variant citation 1 must stay on branch 1 with harbor+erratum sources: %+v", c1)
	}
	hours := rangeVariant(t, filing, "posted-hours")
	if !hours.Consistent || len(hours.Citations) != 2 ||
		hours.Citations[0].Version != "hours-1" || hours.Citations[1].Version != "hours-1" {
		t.Fatalf("posted-hours variant should be consistent hours-1: %+v", hours)
	}

	// Each branch export is a separate graph rooted at that branch's own facts.
	earlyNode := rangeExportNode(t, early, "waterway-notice")
	laterNode := rangeExportNode(t, later, "waterway-notice")
	if earlyNode.Version != "water-1" || earlyNode.Source == nil || earlyNode.Source.Notice != "union-gazette-001" {
		t.Fatalf("early export node = %+v", earlyNode)
	}
	if len(earlyNode.RetainedAgainst) != 1 || earlyNode.RetainedAgainst[0] != "water-2" {
		t.Fatalf("early export retained = %v", earlyNode.RetainedAgainst)
	}
	if laterNode.Version != "water-2" || laterNode.Source == nil || laterNode.Source.Notice != "harbor-gazette-008" ||
		laterNode.Correction == nil || laterNode.Correction.Notice != "harbor-erratum-009" {
		t.Fatalf("later export node = %+v", laterNode)
	}
	if early.Export.Context.Filed != "2025-03-25" || later.Export.Context.Filed != "2025-04-01" {
		t.Fatalf("export contexts must carry branch anchor filed dates: %q vs %q",
			early.Export.Context.Filed, later.Export.Context.Filed)
	}
	if len(later.Export.Edges) != 4 {
		t.Fatalf("later export edges = %d", len(later.Export.Edges))
	}

	// --- Retention cutoff on the case-date dimension ----------------------
	retention := findRangeCase(t, review, "case-retain-cutoff")
	if retention.Dimension != model.RangeOn || retention.Outcome != reports.RangeOutcomeBranched {
		t.Fatalf("retention dimension=%s outcome=%s", retention.Dimension, retention.Outcome)
	}
	if len(retention.Branches) != 2 {
		t.Fatalf("retention branches = %d", len(retention.Branches))
	}
	rEarly, rLater := retention.Branches[0], retention.Branches[1]
	if rEarly.From != "2025-05-25" || rEarly.Through != "2025-05-31" || rEarly.Anchor != "2025-05-25" {
		t.Fatalf("retention early span = %s..%s", rEarly.From, rEarly.Through)
	}
	if rLater.From != "2025-06-01" || rLater.Through != "2025-06-05" || rLater.Anchor != "2025-06-01" {
		t.Fatalf("retention exact-day branch span = %s..%s anchor %s", rLater.From, rLater.Through, rLater.Anchor)
	}
	rEarlyWater := rangeFinding(t, rEarly, "waterway-notice")
	rLaterWater := rangeFinding(t, rLater, "waterway-notice")
	if rEarlyWater.Version != "water-1" || !strings.Contains(rEarlyWater.Text, "seven") {
		t.Fatalf("retention early water = %s/%s", rEarlyWater.Version, rEarlyWater.Text)
	}
	if rLaterWater.Version != "water-2" || !strings.Contains(rLaterWater.Text, "five") ||
		rLaterWater.Correction == nil || rLaterWater.Correction.Notice != "harbor-erratum-009" {
		t.Fatalf("retention exact-day water = %+v", rLaterWater)
	}
	if len(retention.Boundaries) != 1 {
		t.Fatalf("retention notes = %d", len(retention.Boundaries))
	}
	rNote := retention.Boundaries[0]
	if rNote.Date != "2025-06-01" || rNote.Kind != reports.BoundaryRetentionCutoff ||
		!rNote.DecisionChanging || rNote.BranchIndex != 1 || rNote.ExactVersion != "water-2" {
		t.Fatalf("retention note = %+v", rNote)
	}
	if !strings.Contains(rNote.Message, "retention cutoff") || !strings.Contains(rNote.Message, "2025-06-01") {
		t.Fatalf("retention message = %q", rNote.Message)
	}
	if len(retention.EvidenceNeeds) != 1 {
		t.Fatalf("retention needs = %d", len(retention.EvidenceNeeds))
	}
	rNeed := retention.EvidenceNeeds[0]
	if rNeed.Dimension != model.RangeOn || rNeed.Cutoff != "2025-06-01" ||
		len(rNeed.GateKinds) != 1 || rNeed.GateKinds[0] != reports.BoundaryRetentionCutoff ||
		!strings.Contains(rNeed.Question, "case date") {
		t.Fatalf("retention need = %+v", rNeed)
	}
	if rLater.Export == nil || rLater.Export.Context.On != "2025-06-01" || rLater.Export.Context.Filed != "2025-03-31" {
		t.Fatalf("retention branch export context = %+v", rLater.Export.Context)
	}
}

func rangeVariant(t *testing.T, review reports.RangeCaseReview, clause string) reports.ClauseVariant {
	t.Helper()
	for _, variant := range review.ClauseVariants {
		if variant.Clause == clause {
			return variant
		}
	}
	t.Fatalf("variant for %s missing", clause)
	return reports.ClauseVariant{}
}

// TestRangeExactCutoffParityWithResolver pins the strict boundary semantics
// of the range engine to direct resolve.Find calls at every probe day.
func TestRangeExactCutoffParityWithResolver(t *testing.T) {
	snapshot := rangeSnapshot(t)
	filedDays := []struct {
		day  model.Day
		want string
	}{
		{"2025-03-31", "water-1"}, // day before the filing cutoff
		{"2025-04-01", "water-2"}, // exact cutoff day -> ordinary successor
		{"2025-04-02", "water-2"},
	}
	for _, tc := range filedDays {
		result, err := resolve.Find(snapshot, model.Query{
			Clause: "waterway-notice", Scope: "inner-bay",
			On: "2025-04-12", Known: "2025-05-12", Filed: tc.day,
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Version != tc.want {
			t.Fatalf("filed %s: version %s, want %s", tc.day, result.Version, tc.want)
		}
	}
	onDays := []struct {
		day  model.Day
		want string
	}{
		{"2025-05-31", "water-1"}, // day before the retention cutoff
		{"2025-06-01", "water-2"}, // exact retention day -> ordinary successor
		{"2025-06-02", "water-2"},
	}
	for _, tc := range onDays {
		result, err := resolve.Find(snapshot, model.Query{
			Clause: "waterway-notice", Scope: "inner-bay",
			On: tc.day, Known: "2025-05-12", Filed: "2025-03-31",
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Version != tc.want {
			t.Fatalf("on %s: version %s, want %s", tc.day, result.Version, tc.want)
		}
	}
}

// TestRangeExplainAttachesPerBranchReasoning verifies the optional explanation
// payload is carried on each merged branch.
func TestRangeExplainAttachesPerBranchReasoning(t *testing.T) {
	snapshot := rangeSnapshot(t)
	review, err := reports.AnalyzeRangeCase(snapshot, rangeFilingCutoff(),
		[]string{"waterway-notice"}, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(review.Branches) != 2 {
		t.Fatalf("branches = %d", len(review.Branches))
	}
	for _, branch := range review.Branches {
		if len(branch.Explanations) != 1 || branch.Explanations[0].Result.Version == "" {
			t.Fatalf("branch %d explanations = %+v", branch.Index, branch.Explanations)
		}
	}
}

// TestRangePlanWireAliases covers the batch-import shapes the prompt calls
// for: nested register cases, flat cases, dimension tags and flat date keys.
func TestRangePlanWireAliases(t *testing.T) {
	body := `{
	  "chronological": true,
	  "cases": [
	    {"id": "flat-filed", "context": {"scope": "inner-bay", "on": "2025-04-12", "known": "2025-05-12"},
	     "field": "filed", "filed_from": "2025-03-01", "filed_to": "2025-03-31"},
	    {"id": "flat-on", "context": {"scope": "inner-bay", "known": "2025-05-12", "filed": "2025-03-31"},
	     "dimension": "case_date", "on_from": "2025-05-25", "on_through": "2025-06-05"}
	  ],
	  "clauses": ["waterway-notice"]
	}`
	var plan reports.RangePlan
	if err := json.Unmarshal([]byte(body), &plan); err != nil {
		t.Fatalf("unmarshal flat plan: %v", err)
	}
	if !plan.Chronological || len(plan.Register.Cases) != 2 {
		t.Fatalf("plan = %+v", plan)
	}
	dim, window := plan.Register.Cases[0].UncertainWindow()
	if dim != model.RangeFiled || window.From != "2025-03-01" || window.Through != "2025-03-31" {
		t.Fatalf("flat filed window = %s %+v", dim, window)
	}
	dim, window = plan.Register.Cases[1].UncertainWindow()
	if dim != model.RangeOn || window.From != "2025-05-25" || window.Through != "2025-06-05" {
		t.Fatalf("flat on window = %s %+v", dim, window)
	}
	// The aliased plan must also analyze end to end.
	review, err := reports.ReviewRanges(rangeSnapshot(t), plan)
	if err != nil {
		t.Fatalf("ReviewRanges with aliases: %v", err)
	}
	if review.Totals.Cases != 2 || review.Totals.Branched != 1 || review.Totals.Uniform != 1 {
		t.Fatalf("alias review totals = %+v", review.Totals)
	}
}

// TestRangePlanValidation rejects the malformed imports the batch path must
// turn into 400-class errors.
func TestRangePlanValidation(t *testing.T) {
	snapshot := rangeSnapshot(t)
	validCase := rangeFilingCutoff()

	tests := []struct {
		name string
		plan reports.RangePlan
	}{
		{
			name: "no cases",
			plan: reports.RangePlan{Clauses: []string{"waterway-notice"}},
		},
		{
			name: "missing window",
			plan: reports.RangePlan{
				Clauses: []string{"waterway-notice"},
				Register: reports.RangeRegister{Cases: []model.RangeCase{{
					ID: "no-window", Context: rangeInnerContext("2025-04-12"),
				}}},
			},
		},
		{
			name: "inverted window",
			plan: reports.RangePlan{
				Clauses: []string{"waterway-notice"},
				Register: reports.RangeRegister{Cases: []model.RangeCase{{
					ID: "inverted", Context: rangeInnerContext("2025-04-12"),
					FiledRange: rangeWindow("2025-04-10", "2025-03-01"),
				}}},
			},
		},
		{
			name: "filed range after case date",
			plan: reports.RangePlan{
				Clauses: []string{"waterway-notice"},
				Register: reports.RangeRegister{Cases: []model.RangeCase{{
					ID: "after-on", Context: rangeInnerContext("2025-04-12"),
					FiledRange: rangeWindow("2025-04-20", "2025-04-25"),
				}}},
			},
		},
		{
			name: "two uncertain windows",
			plan: reports.RangePlan{
				Clauses: []string{"waterway-notice"},
				Register: reports.RangeRegister{Cases: []model.RangeCase{{
					ID: "dual", Context: rangeInnerContext("2025-04-12"),
					FiledRange: rangeWindow("2025-03-01", "2025-03-31"),
					OnRange:    rangeWindow("2025-05-01", "2025-05-31"),
				}}},
			},
		},
		{
			name: "unknown scope",
			plan: reports.RangePlan{
				Clauses: []string{"waterway-notice"},
				Register: reports.RangeRegister{Cases: []model.RangeCase{{
					ID:         "bad-scope",
					Context:    model.CaseContext{Scope: "marsh", On: "2025-04-12", Known: "2025-05-12"},
					FiledRange: rangeWindow("2025-03-01", "2025-03-31"),
				}}},
			},
		},
		{
			name: "fixed on with on range",
			plan: reports.RangePlan{
				Clauses: []string{"waterway-notice"},
				Register: reports.RangeRegister{Cases: []model.RangeCase{{
					ID:      "fixed-on",
					Context: model.CaseContext{Scope: "inner-bay", On: "2025-04-12", Known: "2025-05-12", Filed: "2025-03-31"},
					OnRange: rangeWindow("2025-05-25", "2025-06-05"),
				}}},
			},
		},
		{
			name: "window too wide",
			plan: reports.RangePlan{
				Clauses: []string{"waterway-notice"},
				Register: reports.RangeRegister{Cases: []model.RangeCase{{
					ID: "too-wide", Context: rangeInnerContext("2025-01-01"),
					FiledRange: rangeWindow("2010-01-01", "2022-01-01"),
				}}},
			},
		},
		{
			name: "bad clause key",
			plan: reports.RangePlan{
				Clauses:  []string{"Bad Clause!"},
				Register: reports.RangeRegister{Cases: []model.RangeCase{validCase}},
			},
		},
		{
			name: "too many clauses",
			plan: func() reports.RangePlan {
				clauses := make([]string, 21)
				for i := range clauses {
					clauses[i] = "clause-" + strings.Repeat("a", i+1)
				}
				return reports.RangePlan{
					Clauses:  clauses,
					Register: reports.RangeRegister{Cases: []model.RangeCase{validCase}},
				}
			}(),
		},
		{
			name: "duplicate case ids",
			plan: reports.RangePlan{
				Clauses: []string{"waterway-notice"},
				Register: reports.RangeRegister{Cases: []model.RangeCase{
					rangeUniformOld(), rangeUniformOld(),
				}},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := reports.ReviewRanges(snapshot, tc.plan)
			if !errors.Is(err, model.ErrInvalid) {
				t.Fatalf("expected model.Invalid error, got %v", err)
			}
		})
	}

	t.Run("more than 100 cases", func(t *testing.T) {
		cases := make([]model.RangeCase, 101)
		for i := range cases {
			c := rangeUniformOld()
			c.ID = "bulk-" + strconv.Itoa(i)
			cases[i] = c
		}
		_, err := reports.ReviewRanges(snapshot, reports.RangePlan{
			Clauses:  []string{"waterway-notice"},
			Register: reports.RangeRegister{Cases: cases},
		})
		if !errors.Is(err, model.ErrInvalid) {
			t.Fatalf("expected model.Invalid for 101 cases, got %v", err)
		}
	})
}

// TestRangeReviewCSVShapeAndGuard checks the branch×finding row shape,
// branch-scoped source columns and CSV injection guarding of free-text labels.
func TestRangeReviewCSVShapeAndGuard(t *testing.T) {
	snapshot := rangeSnapshot(t)
	plan := rangeBatchPlan(rangeFilingCutoff())
	review, err := reports.ReviewRanges(snapshot, plan)
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	if err := reports.WriteRangeReviewCSV(&buffer, review); err != nil {
		t.Fatal(err)
	}
	reader := csv.NewReader(&buffer)
	records, err := reader.ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	wantHeader := []string{
		"case", "label", "dimension", "range_from", "range_through", "outcome", "evidence_status",
		"branch_index", "branch_from", "branch_through", "anchor_day", "boundary_dates",
		"clause", "applicable", "version", "scope", "original_notice", "correction_notice",
		"original_sequence", "retained_against", "evidence_cutoffs", "text",
	}
	if len(records) != 1+2*2 { // header + 2 branches × 2 clauses
		t.Fatalf("CSV rows = %d, want %d (header + 4)", len(records), 5)
	}
	if strings.Join(records[0], "|") != strings.Join(wantHeader, "|") {
		t.Fatalf("header = %v", records[0])
	}
	var earlyWater, lateWater []string
	for _, record := range records[1:] {
		if record[0] != "case-filing-cutoff" || record[12] != "waterway-notice" {
			continue
		}
		switch record[7] {
		case "0":
			earlyWater = record
		case "1":
			lateWater = record
		}
	}
	if earlyWater == nil || lateWater == nil {
		t.Fatalf("missing waterway rows: early=%v late=%v", earlyWater, lateWater)
	}
	if earlyWater[14] != "water-1" || earlyWater[15] != "union" || earlyWater[16] != "union-gazette-001" ||
		earlyWater[17] != "" || earlyWater[18] != "1" || earlyWater[19] != "water-2" ||
		earlyWater[20] != "2025-04-01" {
		t.Fatalf("early CSV water row wrong: %v", earlyWater)
	}
	if lateWater[14] != "water-2" || lateWater[15] != "harbor" || lateWater[16] != "harbor-gazette-008" ||
		lateWater[17] != "harbor-erratum-009" || lateWater[18] != "2" || lateWater[19] != "" ||
		lateWater[20] != "2025-04-01" {
		t.Fatalf("late CSV water row wrong: %v", lateWater)
	}
	if !strings.Contains(lateWater[21], "five days") || !strings.Contains(earlyWater[21], "seven days") {
		t.Fatalf("CSV texts not branch-specific: %q / %q", earlyWater[21], lateWater[21])
	}
	if lateWater[11] != "2025-04-01:filing-cutoff" {
		t.Fatalf("late row boundary column wrong: %q", lateWater[11])
	}

	// Formula-like label must be neutralized with the leading apostrophe.
	guarded := rangeFilingCutoff()
	guarded.ID = "case-formula"
	guarded.Label = "=HYPERLINK(\"http://example.invalid\",\"x\")"
	guardReview, err := reports.ReviewRanges(snapshot, reports.RangePlan{
		Clauses:  []string{"waterway-notice"},
		Register: reports.RangeRegister{Cases: []model.RangeCase{guarded}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var guardBuffer bytes.Buffer
	if err := reports.WriteRangeReviewCSV(&guardBuffer, guardReview); err != nil {
		t.Fatal(err)
	}
	guardRecords, err := csv.NewReader(&guardBuffer).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(guardRecords) < 2 || !strings.HasPrefix(guardRecords[1][1], "'=HYPERLINK") {
		t.Fatalf("formula label not guarded: %v", guardRecords[1])
	}
}

// TestRangeReviewMarkdownContent asserts the human-facing report carries the
// exact-day attribution, evidence list and no-splicing basis section, while
// the clean upland case gets the uniform conclusion without a gate section.
func TestRangeReviewMarkdownContent(t *testing.T) {
	snapshot := rangeSnapshot(t)
	review, err := reports.ReviewRanges(snapshot, rangeBatchPlan(
		rangeFilingCutoff(), rangeUplandUniform()))
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	if err := reports.WriteRangeReviewMarkdown(&buffer, review); err != nil {
		t.Fatal(err)
	}
	md := buffer.String()
	// Prose passes through the Markdown escaper, which backslash-escapes
	// hyphens inside generated sentences; compare against the unescaped view.
	plain := strings.ReplaceAll(md, `\-`, "-")
	for _, want := range []string{
		"# Date-range transition review",
		"One conclusion for every day in 2025-03-20..2025-04-10",
		"### Cutoff boundaries and the exact day",
		"strict inequality semantics",
		"2025-04-01",
		"ordinary-rule",
		"### Dates that still need evidence",
		"filing cutoff",
		"### Branch-scoped basis (citations are never spliced across dates)",
		"harbor-gazette-008",
		"harbor-erratum-009",
		"union-gazette-001",
		"same text across all branches: **false**",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("markdown missing %q", want)
		}
	}
	// The upland section must not render a cutoff subsection for the
	// out-of-lineage harbor gate.
	uplandSection := plain[strings.Index(plain, "## Case case-upland-uniform"):]
	if idx := strings.Index(uplandSection, "## Case case-filing-cutoff"); idx >= 0 {
		uplandSection = uplandSection[:idx]
	}
	if strings.Contains(uplandSection, "Cutoff boundaries") {
		t.Fatalf("upland markdown section must omit irrelevant gate notes:\n%s", uplandSection)
	}
	if !strings.Contains(uplandSection, "One conclusion for every day") ||
		!strings.Contains(uplandSection, "water-1") {
		t.Fatalf("upland section must show its single uniform conclusion:\n%s", uplandSection)
	}
}
