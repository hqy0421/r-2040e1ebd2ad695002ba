package reports

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"clausechronicle/internal/ledger"
	"clausechronicle/internal/model"
	"clausechronicle/internal/resolve"
)

// Outcome codes for a range case.
const (
	RangeOutcomeUniform  = "uniform"
	RangeOutcomeBranched = "branched"

	EvidenceSufficient = "range-sufficient"
	EvidenceRequired   = "proof-required"
)

// Boundary gate kinds. Every kind denotes a date at which the resolver's
// answer can change as the uncertain date moves.
const (
	BoundaryFilingCutoff    = "filing-cutoff"
	BoundaryRetentionCutoff = "retention-cutoff"
	BoundaryEffective       = "effective"
	BoundarySunset          = "sunset-cutoff"
	BoundaryCorrectionStart = "correction-start"
)

// RangePlan is the batch request for uncertain-date cases. It mirrors
// CasePlan: a named register plus the clauses to resolve for every case.
type RangePlan struct {
	Chronological bool          `json:"chronological,omitempty"`
	Register      RangeRegister `json:"register"`
	// Cases is a flat-input alias for Register.Cases.
	Cases   []model.RangeCase `json:"cases,omitempty"`
	Clauses []string          `json:"clauses"`
	// Export attaches a per-branch reference graph (reports.Export) using
	// each branch's own concrete date facts.
	Export bool `json:"export,omitempty"`
	// Explain attaches the full selection reasoning per branch and clause.
	Explain bool `json:"explain,omitempty"`
}

type RangeRegister struct {
	Cases []model.RangeCase `json:"cases"`
}

// UnmarshalJSON accepts the canonical {"register":{"cases":[...]}} shape
// and the flat {"cases":[...]} batch shape.
func (p *RangePlan) UnmarshalJSON(data []byte) error {
	type plain RangePlan
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*p = RangePlan(decoded)
	if len(p.Register.Cases) == 0 && len(p.Cases) > 0 {
		p.Register.Cases = p.Cases
	}
	return nil
}

func (p *RangePlan) normalize() {
	if len(p.Register.Cases) == 0 && len(p.Cases) > 0 {
		p.Register.Cases = p.Cases
	}
}

func (p RangePlan) validate() error {
	p.normalize()
	if len(p.Register.Cases) < 1 || len(p.Register.Cases) > 100 {
		return model.Invalid("supply between 1 and 100 range cases")
	}
	ids := make([]string, 0, len(p.Register.Cases))
	for _, item := range p.Register.Cases {
		if err := item.Validate(); err != nil {
			return err
		}
		ids = append(ids, item.ID)
	}
	if err := model.ValidateKeys(ids, 100, "range cases"); err != nil {
		return err
	}
	if err := model.ValidateKeys(p.Clauses, 20, "clauses"); err != nil {
		return err
	}
	if p.Explain && len(p.Register.Cases)*len(p.Clauses) > 100 {
		return model.Invalid("range explanation covers at most 100 case-clause pairs")
	}
	return nil
}

// RangeReview is the batch result.
type RangeReview struct {
	Sequence uint64            `json:"sequence"`
	Cases    []RangeCaseReview `json:"cases"`
	Totals   RangeTotals       `json:"totals"`
}

type RangeTotals struct {
	Cases            int `json:"cases"`
	Uniform          int `json:"uniform"`
	Branched         int `json:"branched"`
	Branches         int `json:"branches"`
	EvidenceRequired int `json:"evidence_required"`
	// BoundaryDates is the number of distinct gate dates carrying notes in
	// the whole batch; BoundaryNotes counts the per-gate notes (a date can
	// carry one note per clause/gate kind).
	BoundaryDates int `json:"boundary_dates"`
	BoundaryNotes int `json:"boundary_notes,omitempty"`
}

// BoundaryNote explains one gate date encountered inside the recorded range,
// including which side the exact cutoff day falls on.
type BoundaryNote struct {
	Date             model.Day         `json:"date"`
	Kind             string            `json:"kind"`
	Clause           string            `json:"clause"`
	Version          string            `json:"version,omitempty"`
	Scope            string            `json:"scope,omitempty"`
	Rule             string            `json:"rule"`
	BranchIndex      int               `json:"branch_index"`
	DecisionChanging bool              `json:"decision_changing"`
	ExactVersion     string            `json:"exact_version,omitempty"`
	ExactScope       string            `json:"exact_scope,omitempty"`
	ExactSource      *resolve.Evidence `json:"exact_source,omitempty"`
	ExactCorrection  *resolve.Evidence `json:"exact_correction,omitempty"`
	BeforeVersion    string            `json:"before_version,omitempty"`
	Message          string            `json:"message"`
}

// EvidenceNeed tells the officer which date fact must be proven to collapse
// the branches. Each need is anchored at a decisive gate date and names the
// branches that the proof would choose between.
type EvidenceNeed struct {
	Kind           string    `json:"kind"`
	Dimension      string    `json:"dimension"`
	Cutoff         model.Day `json:"cutoff"`
	GateKinds      []string  `json:"gate_kinds"`
	Question       string    `json:"question"`
	Branches       []int     `json:"branches"`
	ExactDayBranch int       `json:"exact_day_branch"`
	Rule           string    `json:"rule"`
	Priority       int       `json:"priority"`
}

// ClauseBranchCitation is one clause's citation inside one date branch.
// Citations are always scoped to their branch; the report never merges
// citations that only hold on different dates.
type ClauseBranchCitation struct {
	BranchIndex int               `json:"branch_index"`
	Range       model.Window      `json:"range"`
	Anchor      model.Day         `json:"anchor"`
	Version     string            `json:"version,omitempty"`
	Scope       string            `json:"scope,omitempty"`
	Text        string            `json:"text,omitempty"`
	Found       bool              `json:"found"`
	Source      *resolve.Evidence `json:"source,omitempty"`
	Correction  *resolve.Evidence `json:"correction,omitempty"`
	Retained    []string          `json:"retained_against,omitempty"`
}

// ClauseVariant pivots the per-branch citations of one requested clause so
// that two branches reading the same clause differently stay visibly separate
// and each keeps its own original source.
type ClauseVariant struct {
	Clause     string                 `json:"clause"`
	Consistent bool                   `json:"consistent"`
	Citations  []ClauseBranchCitation `json:"citations"`
}

type BranchExport struct {
	BranchIndex int       `json:"branch_index"`
	Anchor      model.Day `json:"anchor"`
	Export      Export    `json:"export"`
}

type RangeBranch struct {
	Index        int                   `json:"index"`
	From         model.Day             `json:"from"`
	Through      model.Day             `json:"through"`
	Anchor       model.Day             `json:"anchor"`
	Findings     []resolve.Result      `json:"findings"`
	Explanations []resolve.Explanation `json:"explanations,omitempty"`
	Export       *Export               `json:"export,omitempty"`
}

type RangeCaseReview struct {
	ID             string            `json:"id"`
	Label          string            `json:"label,omitempty"`
	Dimension      string            `json:"dimension"`
	Range          model.Window      `json:"range"`
	Context        model.CaseContext `json:"context"`
	Outcome        string            `json:"outcome"`
	EvidenceStatus string            `json:"evidence_status"`
	// Conclusion is the single ordinary answer set when every day in the
	// range yields the same decision; it is omitted for branched cases.
	Conclusion     []resolve.Result `json:"conclusion,omitempty"`
	Branches       []RangeBranch    `json:"branches"`
	Boundaries     []BoundaryNote   `json:"boundaries"`
	EvidenceNeeds  []EvidenceNeed   `json:"evidence_needs"`
	ClauseVariants []ClauseVariant  `json:"clause_variants"`
}

// ReviewRanges evaluates every range case in the batch and partitions each
// recorded window into date branches at every decision-changing gate date.
func ReviewRanges(s ledger.Snapshot, input RangePlan) (RangeReview, error) {
	if err := input.validate(); err != nil {
		return RangeReview{}, err
	}
	cases := slices.Clone(input.Register.Cases)
	if input.Chronological {
		sort.SliceStable(cases, func(i, j int) bool {
			_, wi := cases[i].UncertainWindow()
			_, wj := cases[j].UncertainWindow()
			return cmp.Or(
				cmp.Compare(string(wi.From), string(wj.From)),
				cmp.Compare(cases[i].Context.Scope, cases[j].Context.Scope),
				cmp.Compare(cases[i].ID, cases[j].ID),
			) < 0
		})
	}
	out := RangeReview{
		Sequence: s.Sequence,
		Cases:    make([]RangeCaseReview, 0, len(cases)),
		Totals:   RangeTotals{Cases: len(cases)},
	}
	boundaryDates := make(map[model.Day]struct{})
	for _, item := range cases {
		review, err := AnalyzeRangeCase(s, item, input.Clauses, input.Export, input.Explain)
		if err != nil {
			return RangeReview{}, err
		}
		out.Cases = append(out.Cases, review)
		switch review.Outcome {
		case RangeOutcomeUniform:
			out.Totals.Uniform++
		default:
			out.Totals.Branched++
		}
		out.Totals.Branches += len(review.Branches)
		out.Totals.BoundaryNotes += len(review.Boundaries)
		for _, note := range review.Boundaries {
			boundaryDates[note.Date] = struct{}{}
		}
		if review.EvidenceStatus == EvidenceRequired {
			out.Totals.EvidenceRequired++
		}
	}
	out.Totals.BoundaryDates = len(boundaryDates)
	return out, nil
}

// AnalyzeRangeCase runs the window analysis for one range case.
func AnalyzeRangeCase(s ledger.Snapshot, item model.RangeCase, clauses []string, withExport, withExplain bool) (RangeCaseReview, error) {
	if err := item.Validate(); err != nil {
		return RangeCaseReview{}, err
	}
	if err := model.ValidateKeys(clauses, 20, "clauses"); err != nil {
		return RangeCaseReview{}, err
	}
	dim, window := item.UncertainWindow()
	engine := rangeEngine{
		snapshot: s,
		item:     item,
		dim:      dim,
		window:   *window,
		clauses:  clauses,
		export:   withExport,
		explain:  withExplain,
	}
	pieces, eventsByDate, err := engine.buildPieces()
	if err != nil {
		return RangeCaseReview{}, err
	}
	if len(pieces) > 121 {
		return RangeCaseReview{}, model.Invalid("case %q: range crosses too many gate dates; narrow the window", item.ID)
	}
	if err := engine.evaluate(pieces); err != nil {
		return RangeCaseReview{}, err
	}
	notes := engine.buildNotes(pieces, eventsByDate)
	branches, pieceBranch := groupPieces(pieces, withExport)
	for i := range notes {
		notes[i].BranchIndex = pieceBranch[notes[i].Date]
	}
	needs := buildEvidenceNeeds(dim, notes, branches)
	variants := buildClauseVariants(clauses, branches)
	review := RangeCaseReview{
		ID:             item.ID,
		Label:          item.Label,
		Dimension:      dim,
		Range:          *window,
		Context:        item.Context,
		Branches:       branches,
		Boundaries:     notes,
		EvidenceNeeds:  needs,
		ClauseVariants: variants,
	}
	if len(branches) == 1 {
		review.Outcome = RangeOutcomeUniform
		review.Conclusion = branches[0].Findings
		if len(needs) == 0 {
			review.EvidenceStatus = EvidenceSufficient
		} else {
			review.EvidenceStatus = EvidenceRequired
		}
	} else {
		review.Outcome = RangeOutcomeBranched
		review.EvidenceStatus = EvidenceRequired
	}
	if review.Boundaries == nil {
		review.Boundaries = []BoundaryNote{}
	}
	if review.EvidenceNeeds == nil {
		review.EvidenceNeeds = []EvidenceNeed{}
	}
	return review, nil
}

// boundaryEvent is one gate date observed in the published prefix.
type boundaryEvent struct {
	date    model.Day
	kind    string
	clause  string
	version string
	scope   string
	rule    string
}

type rangePiece struct {
	from         model.Day
	through      model.Day
	day          model.Day
	singleton    bool
	events       []boundaryEvent
	findings     []resolve.Result
	explanations []resolve.Explanation
	export       *Export
	notes        []BoundaryNote
}

type rangeEngine struct {
	snapshot ledger.Snapshot
	item     model.RangeCase
	dim      string
	window   model.Window
	clauses  []string
	export   bool
	explain  bool
}

// collectEvents gathers every gate date that can move the decision while the
// selected date dimension varies, restricted to sources public by known.
// Gates for clauses the batch does not ask about, and gates attached to
// versions outside the case jurisdiction lineage, can never change this
// case's resolver answer and are therefore not events for this analysis.
func (e *rangeEngine) collectEvents() []boundaryEvent {
	known := e.item.Context.Known
	wanted := make(map[string]bool, len(e.clauses))
	for _, clause := range e.clauses {
		wanted[clause] = true
	}
	inLineage := make(map[string]bool)
	for _, scope := range model.Lineage(e.item.Context.Scope) {
		inLineage[scope] = true
	}
	versionClause := make(map[string]string)
	versionScope := make(map[string]string)
	for _, entry := range e.snapshot.Entries {
		for _, v := range entry.Notice.Versions {
			versionClause[v.ID] = v.Clause
			versionScope[v.ID] = v.Scope
		}
	}
	var events []boundaryEvent
	emit := func(day model.Day, kind, clause, version, scope, rule string) {
		if !day.Valid() || day < e.window.From || day > e.window.Through {
			return
		}
		if !wanted[clause] || !inLineage[scope] {
			return
		}
		events = append(events, boundaryEvent{
			date: day, kind: kind, clause: clause, version: version, scope: scope, rule: rule,
		})
	}
	for _, entry := range e.snapshot.Entries {
		n := entry.Notice
		if n.Published > known {
			continue
		}
		for _, v := range n.Versions {
			if !wanted[v.Clause] || !inLineage[v.Scope] {
				continue
			}
			switch e.dim {
			case model.RangeFiled:
				if rule := v.Transition; rule != nil {
					emit(rule.FiledBefore, BoundaryFilingCutoff, v.Clause, v.ID, v.Scope,
						fmt.Sprintf("filed < %s is required for transition retention; filed == %s is the strict boundary and uses the ordinary successor rule",
							rule.FiledBefore, rule.FiledBefore))
				}
			case model.RangeOn:
				emit(v.TakesEffect, BoundaryEffective, v.Clause, v.ID, v.Scope,
					fmt.Sprintf("version %s applies from %s inclusive", v.ID, v.TakesEffect))
				if v.EndsBefore != "" {
					emit(v.EndsBefore, BoundarySunset, v.Clause, v.ID, v.Scope,
						fmt.Sprintf("version %s is valid only while the case date is before %s; the exact day %s is already outside",
							v.ID, v.EndsBefore, v.EndsBefore))
				}
				if rule := v.Transition; rule != nil {
					emit(rule.RetainUntil, BoundaryRetentionCutoff, v.Clause, v.ID, v.Scope,
						fmt.Sprintf("on < %s is required for transition retention; on == %s is the strict boundary and uses the ordinary successor rule",
							rule.RetainUntil, rule.RetainUntil))
				}
			}
		}
		if e.dim == model.RangeOn {
			for _, correction := range n.Corrections {
				emit(correction.AppliesOn, BoundaryCorrectionStart,
					versionClause[correction.Target], correction.Target, versionScope[correction.Target],
					fmt.Sprintf("correction of %s states corrected text from %s inclusive", correction.Target, correction.AppliesOn))
			}
		}
	}
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].date != events[j].date {
			return events[i].date < events[j].date
		}
		if events[i].kind != events[j].kind {
			return events[i].kind < events[j].kind
		}
		return events[i].version < events[j].version
	})
	// Deduplicate identical gate events.
	out := events[:0]
	for _, ev := range events {
		if len(out) > 0 && out[len(out)-1] == ev {
			continue
		}
		out = append(out, ev)
	}
	return out
}

// buildPieces tiles the closed window into constant-decision regions plus one
// singleton probe for every exact gate date, so boundary days are evaluated
// separately and their inclusion side is never guessed.
func (e *rangeEngine) buildPieces() ([]rangePiece, map[model.Day][]boundaryEvent, error) {
	events := e.collectEvents()
	byDate := make(map[model.Day][]boundaryEvent)
	var dates []model.Day
	for _, ev := range events {
		if _, seen := byDate[ev.date]; !seen {
			dates = append(dates, ev.date)
		}
		byDate[ev.date] = append(byDate[ev.date], ev)
	}
	sort.Slice(dates, func(i, j int) bool { return dates[i] < dates[j] })

	var pieces []rangePiece
	addRegion := func(from, through, probe model.Day) {
		if from > through || !from.Valid() || !through.Valid() {
			return
		}
		pieces = append(pieces, rangePiece{from: from, through: through, day: probe})
	}
	if len(dates) == 0 {
		addRegion(e.window.From, e.window.Through, e.window.From)
		return pieces, byDate, nil
	}
	cursor := e.window.From
	for _, date := range dates {
		if date > cursor {
			addRegion(cursor, date.AddDays(-1), cursor)
		}
		pieces = append(pieces, rangePiece{
			from: date, through: date, day: date, singleton: true,
			events: slices.Clone(byDate[date]),
		})
		cursor = date.AddDays(1)
	}
	if cursor <= e.window.Through {
		addRegion(cursor, e.window.Through, cursor)
	}
	if len(pieces) == 0 {
		return nil, nil, model.Invalid("case %q: could not partition the date range", e.item.ID)
	}
	return pieces, byDate, nil
}

// queryAt builds the resolver query for a probe day.
func (e *rangeEngine) queryAt(clause string, day model.Day) model.Query {
	q := e.item.Context.Query(clause)
	if e.dim == model.RangeFiled {
		q.Filed = day
		q.On = e.item.Context.On
	} else {
		q.On = day
		q.Filed = e.item.Context.Filed
	}
	return q
}

func (e *rangeEngine) evaluate(pieces []rangePiece) error {
	for i := range pieces {
		piece := &pieces[i]
		piece.findings = make([]resolve.Result, 0, len(e.clauses))
		for _, clause := range e.clauses {
			q := e.queryAt(clause, piece.day)
			answer, err := resolve.Find(e.snapshot, q)
			if err != nil {
				return err
			}
			piece.findings = append(piece.findings, answer)
			if e.explain {
				explanation, err := resolve.Explain(e.snapshot, q)
				if err != nil {
					return err
				}
				piece.explanations = append(piece.explanations, explanation)
			}
		}
		if e.export {
			q := e.queryAt("", piece.day)
			q.Clause = ""
			export, err := Snapshot(e.snapshot, q, e.clauses)
			if err != nil {
				return err
			}
			piece.export = &export
		}
	}
	return nil
}

func resultKey(results []resolve.Result) string {
	raw, _ := json.Marshal(results)
	return string(raw)
}

func exportKey(export *Export) string {
	if export == nil {
		return ""
	}
	raw, _ := json.Marshal(struct {
		Nodes []resolve.Result `json:"nodes"`
		Edges []Edge           `json:"edges"`
	}{export.Nodes, export.Edges})
	return string(raw)
}

// groupPieces merges adjacent pieces with identical decisions into branches.
// It returns the branches and, for every note date, the index of the piece
// that probed the exact date (used to attribute notes to branches).
func groupPieces(pieces []rangePiece, withExport bool) ([]RangeBranch, map[model.Day]int) {
	var branches []RangeBranch
	pieceBranch := make(map[model.Day]int)
	runStart := 0
	runKey := ""
	flush := func(end int) {
		first := pieces[runStart]
		branch := RangeBranch{
			Index:        len(branches),
			From:         first.from,
			Through:      pieces[end].through,
			Anchor:       first.day,
			Findings:     slices.Clone(first.findings),
			Explanations: slices.Clone(first.explanations),
		}
		if first.export != nil {
			export := *first.export
			branch.Export = &export
		}
		branches = append(branches, branch)
		for k := runStart; k <= end; k++ {
			if pieces[k].singleton {
				for _, ev := range pieces[k].events {
					pieceBranch[ev.date] = branch.Index
				}
			}
		}
	}
	for i, piece := range pieces {
		key := resultKey(piece.findings) + "|" + exportKey(piece.export)
		if i == 0 {
			runKey = key
			runStart = 0
			continue
		}
		if key == runKey {
			continue
		}
		flush(i - 1)
		runStart = i
		runKey = key
	}
	flush(len(pieces) - 1)
	return branches, pieceBranch
}

func findingForClause(piece *rangePiece, clause string) *resolve.Result {
	for i := range piece.findings {
		if piece.findings[i].Clause == clause {
			return &piece.findings[i]
		}
	}
	return nil
}

// buildNotes turns gate events into explained boundary notes with exact-day
// side attribution derived from the actual resolver decisions.
func (e *rangeEngine) buildNotes(pieces []rangePiece, byDate map[model.Day][]boundaryEvent) []BoundaryNote {
	var notes []BoundaryNote
	for i := range pieces {
		piece := &pieces[i]
		if !piece.singleton {
			continue
		}
		var previous *rangePiece
		if i > 0 {
			previous = &pieces[i-1]
		}
		for _, ev := range piece.events {
			note := BoundaryNote{
				Date: ev.date, Kind: ev.kind, Clause: ev.clause, Version: ev.version,
				Scope: ev.scope, Rule: ev.rule,
			}
			at := findingForClause(piece, ev.clause)
			before := (*resolve.Result)(nil)
			if previous != nil {
				before = findingForClause(previous, ev.clause)
			}
			if at != nil && at.Found {
				note.ExactVersion = at.Version
				note.ExactScope = at.Scope
				note.ExactSource = at.Source
				note.ExactCorrection = at.Correction
			}
			if before != nil && before.Found {
				note.BeforeVersion = before.Version
			}
			note.DecisionChanging = at != nil && before != nil &&
				(resultKey([]resolve.Result{*at}) != resultKey([]resolve.Result{*before}))
			note.Message = e.noteMessage(ev, note, before, at)
			notes = append(notes, note)
		}
	}
	sort.SliceStable(notes, func(i, j int) bool {
		if notes[i].Date != notes[j].Date {
			return notes[i].Date < notes[j].Date
		}
		return notes[i].Kind < notes[j].Kind
	})
	return notes
}

func (e *rangeEngine) noteMessage(ev boundaryEvent, note BoundaryNote, before, at *resolve.Result) string {
	dimensionWord := "acceptance date"
	cutoffWord := "filing cutoff"
	if e.dim == model.RangeOn {
		dimensionWord = "case date"
		cutoffWord = "retention cutoff"
	}
	switch ev.kind {
	case BoundaryFilingCutoff, BoundaryRetentionCutoff:
		var sb strings.Builder
		fmt.Fprintf(&sb, "The %s at %s uses strict inequality semantics, so the exact day %s is attributed to the ordinary-rule (successor) side: the transition test requires a date strictly before the cutoff and the cutoff day itself does not qualify. ",
			cutoffWord, ev.date, ev.date)
		if !note.DecisionChanging {
			fmt.Fprintf(&sb, "The resolver reaches the same version on the exact day and on the days immediately before it (%s", note.ExactVersion)
			if at != nil && at.Correction != nil {
				fmt.Fprintf(&sb, ", text corrected by %s", at.Correction.Notice)
			}
			sb.WriteString("); this gate does not split the recorded range for this case. ")
			fmt.Fprintf(&sb, "Evidence fixing the exact %s is still useful to document why the cutoff does not change the answer.", dimensionWord)
			return sb.String()
		}
		if at != nil && at.Found {
			fmt.Fprintf(&sb, "On %s the conclusion is version %s", ev.date, at.Version)
			if at.Scope != "" {
				fmt.Fprintf(&sb, " in scope %s", at.Scope)
			}
			if at.Correction != nil {
				fmt.Fprintf(&sb, ", with the text corrected by %s", at.Correction.Notice)
			}
			if len(at.RetainedAgainst) > 0 {
				fmt.Fprintf(&sb, "; the transition version %s is withheld from the ordinary ranking", strings.Join(at.RetainedAgainst, ", "))
			}
			sb.WriteString(". ")
		}
		if before != nil && before.Found && before.Version != note.ExactVersion {
			fmt.Fprintf(&sb, "Every day strictly before %s kept the transition predecessor version %s", ev.date, before.Version)
			if before.Scope != "" {
				fmt.Fprintf(&sb, " in scope %s", before.Scope)
			}
			if before.Correction != nil {
				fmt.Fprintf(&sb, " (text corrected by %s)", before.Correction.Notice)
			}
			sb.WriteString(". ")
		}
		fmt.Fprintf(&sb, "Supplementary evidence fixing the exact %s selects which branch applies. Rule: %s.", dimensionWord, ev.rule)
		return sb.String()
	case BoundaryEffective:
		if note.DecisionChanging {
			return fmt.Sprintf("Version %s takes effect inclusively on %s; the exact day applies %s.",
				ev.version, ev.date, note.ExactVersion)
		}
		return fmt.Sprintf("Version %s becomes effective on %s inclusive, but on that exact day the selected answer remains %s under the transition and precedence rules.",
			ev.version, ev.date, note.ExactVersion)
	case BoundarySunset:
		return fmt.Sprintf("Version %s ends before %s: the exact day %s is already outside its validity window; the answer on that day is %s.",
			ev.version, ev.date, ev.date, note.ExactVersion)
	case BoundaryCorrectionStart:
		if note.DecisionChanging {
			return fmt.Sprintf("The correction to %s starts on %s inclusive; the exact day reads the corrected text (selected version %s).",
				ev.version, ev.date, note.ExactVersion)
		}
		return fmt.Sprintf("The correction to %s starts on %s inclusive, but that corrected text is not the selected answer on the exact day (selected version %s).",
			ev.version, ev.date, note.ExactVersion)
	default:
		return ev.rule
	}
}

// humanKind renders a machine gate kind for human-facing prose.
func humanKind(kind string) string {
	switch kind {
	case BoundaryFilingCutoff:
		return "filing cutoff"
	case BoundaryRetentionCutoff:
		return "retention cutoff"
	case BoundaryEffective:
		return "version effective date"
	case BoundarySunset:
		return "sunset/expiry date"
	case BoundaryCorrectionStart:
		return "correction start date"
	default:
		return strings.ReplaceAll(kind, "-", " ")
	}
}

// buildEvidenceNeeds turns decision-changing cutoff dates into explicit
// supplement-evidence requests. A fallback derives needs from every branch
// edge so a split is always explained even if gate attribution is incomplete.
func buildEvidenceNeeds(dim string, notes []BoundaryNote, branches []RangeBranch) []EvidenceNeed {
	byDate := make(map[model.Day]*EvidenceNeed)
	for _, note := range notes {
		if !note.DecisionChanging {
			continue
		}
		need, exists := byDate[note.Date]
		if !exists {
			need = &EvidenceNeed{
				Kind:           "prove-decisive-date",
				Dimension:      dim,
				Cutoff:         note.Date,
				GateKinds:      []string{},
				Branches:       []int{},
				ExactDayBranch: note.BranchIndex,
				Rule:           note.Rule,
			}
			byDate[note.Date] = need
		}
		if !slices.Contains(need.GateKinds, note.Kind) {
			need.GateKinds = append(need.GateKinds, note.Kind)
		}
		if need.Rule == "" {
			need.Rule = note.Rule
		}
	}
	// Branch-edge fallback: every edge between consecutive branches is rooted
	// at a gate date; make sure each split has an evidence request.
	for i := 0; i+1 < len(branches); i++ {
		date := branches[i+1].From
		if _, ok := byDate[date]; ok {
			continue
		}
		branchAt := branchAtDay(branches, date)
		byDate[date] = &EvidenceNeed{
			Kind:           "prove-decisive-date",
			Dimension:      dim,
			Cutoff:         date,
			GateKinds:      []string{},
			Branches:       []int{},
			ExactDayBranch: branchAt,
			Rule:           "branch boundary inside the recorded range",
		}
	}
	needs := make([]EvidenceNeed, 0, len(byDate))
	for _, need := range byDate {
		date := need.Cutoff
		branchSet := map[int]bool{}
		for _, b := range branches {
			if b.From <= date && date <= b.Through {
				branchSet[b.Index] = true
			}
			dayBefore := date.AddDays(-1)
			if b.From <= dayBefore && dayBefore <= b.Through {
				branchSet[b.Index] = true
			}
		}
		indices := make([]int, 0, len(branchSet))
		for idx := range branchSet {
			indices = append(indices, idx)
		}
		slices.Sort(indices)
		need.Branches = indices
		need.Question = evidenceQuestion(dim, date, need.GateKinds, branches)
		needs = append(needs, *need)
	}
	sort.SliceStable(needs, func(i, j int) bool { return needs[i].Cutoff < needs[j].Cutoff })
	for i := range needs {
		needs[i].Priority = i + 1
	}
	return needs
}

func branchAtDay(branches []RangeBranch, day model.Day) int {
	for _, b := range branches {
		if b.From <= day && day <= b.Through {
			return b.Index
		}
	}
	return -1
}

func evidenceQuestion(dim string, date model.Day, kinds []string, branches []RangeBranch) string {
	what := "acceptance date"
	if dim == model.RangeOn {
		what = "case date"
	}
	side := "the exact day"
	if len(branches) > 0 {
		for _, b := range branches {
			if b.From <= date && date <= b.Through {
				side = fmt.Sprintf("branch %d", b.Index)
				break
			}
		}
	}
	humanKinds := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		humanKinds = append(humanKinds, humanKind(kind))
	}
	return fmt.Sprintf("Obtain evidence fixing the exact %s relative to the cutoff %s (%s). "+
		"The recorded range currently permits different conclusions; proving the date falls before the cutoff selects the earlier branch, "+
		"while %s itself is decided on the cutoff side (%s).",
		what, date, strings.Join(humanKinds, ", "), date, side)
}

func buildClauseVariants(clauses []string, branches []RangeBranch) []ClauseVariant {
	out := make([]ClauseVariant, 0, len(clauses))
	for _, clause := range clauses {
		variant := ClauseVariant{Clause: clause, Consistent: true, Citations: []ClauseBranchCitation{}}
		signature := ""
		for _, branch := range branches {
			var found *resolve.Result
			for i := range branch.Findings {
				if branch.Findings[i].Clause == clause {
					found = &branch.Findings[i]
					break
				}
			}
			citation := ClauseBranchCitation{
				BranchIndex: branch.Index,
				Range:       model.Window{From: branch.From, Through: branch.Through},
				Anchor:      branch.Anchor,
			}
			if found != nil {
				citation.Found = found.Found
				citation.Version = found.Version
				citation.Scope = found.Scope
				citation.Text = found.Text
				citation.Source = found.Source
				citation.Correction = found.Correction
				citation.Retained = found.RetainedAgainst
				key := resultKey([]resolve.Result{*found})
				if signature == "" {
					signature = key
				} else if key != signature {
					variant.Consistent = false
				}
			} else {
				variant.Consistent = false
			}
			variant.Citations = append(variant.Citations, citation)
		}
		out = append(out, variant)
	}
	return out
}
