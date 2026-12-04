package reports

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"

	"clausechronicle/internal/resolve"
)

// WriteRangeReviewCSV writes one row per case, date branch and clause. Every
// citation row carries its branch date span, so rows that only hold on
// different dates can never be read as one continuous basis.
func WriteRangeReviewCSV(dst io.Writer, review RangeReview) error {
	writer := csv.NewWriter(dst)
	header := []string{
		"case", "label", "dimension", "range_from", "range_through", "outcome", "evidence_status",
		"branch_index", "branch_from", "branch_through", "anchor_day", "boundary_dates",
		"clause", "applicable", "version", "scope", "original_notice", "correction_notice",
		"original_sequence", "retained_against", "evidence_cutoffs", "text",
	}
	if err := writer.Write(header); err != nil {
		return err
	}
	for _, file := range review.Cases {
		cutoffs := make([]string, 0, len(file.EvidenceNeeds))
		for _, need := range file.EvidenceNeeds {
			cutoffs = append(cutoffs, string(need.Cutoff))
		}
		cutoffCell := strings.Join(cutoffs, ";")
		for _, branch := range file.Branches {
			boundaryDates := []string{}
			for _, note := range file.Boundaries {
				if note.BranchIndex == branch.Index {
					boundaryDates = append(boundaryDates, string(note.Date)+":"+note.Kind)
				}
			}
			for _, row := range branch.Findings {
				original, correction, originalSeq := sourceColumns(row)
				record := []string{
					file.ID, textCell(file.Label), file.Dimension, string(file.Range.From), string(file.Range.Through),
					file.Outcome, file.EvidenceStatus, strconv.Itoa(branch.Index), string(branch.From), string(branch.Through),
					string(branch.Anchor), strings.Join(boundaryDates, ";"), row.Clause,
					strconv.FormatBool(row.Found), row.Version, row.Scope, original, correction, originalSeq,
					strings.Join(row.RetainedAgainst, ";"), cutoffCell, textCell(row.Text),
				}
				if err := writer.Write(record); err != nil {
					return err
				}
			}
		}
	}
	writer.Flush()
	return writer.Error()
}

// WriteRangeReviewMarkdown renders the batch review with separate dated
// branches, explicit cutoff-day attribution and the supplement-evidence list.
func WriteRangeReviewMarkdown(dst io.Writer, review RangeReview) error {
	var out strings.Builder
	fmt.Fprintf(&out, "# Date-range transition review\n\nLedger sequence: %d · %d cases (%d uniform, %d branched, %d branches total).\n\n",
		review.Sequence, review.Totals.Cases, review.Totals.Uniform, review.Totals.Branched, review.Totals.Branches)
	for _, file := range review.Cases {
		writeRangeCaseMarkdown(&out, file)
	}
	_, err := io.WriteString(dst, out.String())
	return err
}

func writeRangeCaseMarkdown(out *strings.Builder, file RangeCaseReview) {
	fmt.Fprintf(out, "## Case %s\n\n", file.ID)
	if file.Label != "" {
		fmt.Fprintf(out, "%s\n\n", literal(file.Label))
	}
	ctx := file.Context
	fmt.Fprintf(out, "- Jurisdiction: %s\n", ctx.Scope)
	fmt.Fprintf(out, "- Public record known by: %s\n", ctx.Known)
	if file.Dimension == "filed" {
		fmt.Fprintf(out, "- Fixed case date (on): %s\n", ctx.On)
		fmt.Fprintf(out, "- Uncertain acceptance (filed) range: %s .. %s\n", file.Range.From, file.Range.Through)
	} else {
		if ctx.Filed != "" {
			fmt.Fprintf(out, "- Fixed acceptance date (filed): %s\n", ctx.Filed)
		}
		fmt.Fprintf(out, "- Uncertain case date (on) range: %s .. %s\n", file.Range.From, file.Range.Through)
	}
	fmt.Fprintf(out, "- Outcome: **%s**; evidence status: **%s**\n\n", file.Outcome, file.EvidenceStatus)

	if file.Outcome == RangeOutcomeUniform && len(file.Conclusion) > 0 {
		fmt.Fprintf(out, "### One conclusion for every day in %s..%s\n\n", file.Range.From, file.Range.Through)
		for _, node := range file.Conclusion {
			writeFindingMarkdown(out, node, 0, "")
		}
	}

	if len(file.Boundaries) > 0 {
		out.WriteString("### Cutoff boundaries and the exact day\n\n")
		for _, note := range file.Boundaries {
			fmt.Fprintf(out, "- **%s** · %s (clause `%s`, gate version `%s`%s, branch %d): %s\n",
				note.Date, literal(humanKind(note.Kind)), note.Clause, note.Version, scopeSuffix(note.Scope),
				note.BranchIndex, literal(note.Message))
		}
		out.WriteString("\n")
	}

	if file.Outcome == RangeOutcomeBranched {
		out.WriteString("### Date branches\n\n")
		for _, branch := range file.Branches {
			fmt.Fprintf(out, "#### Branch %d — %s .. %s (evaluated at %s)\n\n",
				branch.Index, branch.From, branch.Through, branch.Anchor)
			for _, node := range branch.Findings {
				writeFindingMarkdown(out, node, branch.Index, string(branch.From)+".."+string(branch.Through))
			}
			if branch.Export != nil && len(branch.Export.Edges) > 0 {
				out.WriteString("\nReference graph for this branch only:\n\n")
				for _, edge := range branch.Export.Edges {
					fmt.Fprintf(out, "- `%s` → `%s` (%s)\n", edge.From, edge.To, edge.Status)
				}
			}
			if len(branch.Explanations) > 0 {
				out.WriteString("\nSelection reasons are available in the JSON response (`branches[].explanations`).\n")
			}
			out.WriteString("\n")
		}
	}

	if len(file.EvidenceNeeds) > 0 {
		out.WriteString("### Dates that still need evidence\n\n")
		for _, need := range file.EvidenceNeeds {
			kinds := make([]string, 0, len(need.GateKinds))
			for _, kind := range need.GateKinds {
				kinds = append(kinds, humanKind(kind))
			}
			fmt.Fprintf(out, "%d. Cutoff **%s** (%s; branches %v; exact day in branch %d). %s\n",
				need.Priority, need.Cutoff, strings.Join(kinds, ", "), formatInts(need.Branches),
				need.ExactDayBranch, literal(need.Question))
		}
		out.WriteString("\n")
	}

	out.WriteString("### Branch-scoped basis (citations are never spliced across dates)\n\n")
	for _, variant := range file.ClauseVariants {
		fmt.Fprintf(out, "Clause `%s` — same text across all branches: **%t**\n\n", variant.Clause, variant.Consistent)
		for _, cite := range variant.Citations {
			if !cite.Found {
				fmt.Fprintf(out, "- Branch %d (%s..%s, day %s): no applicable text.\n",
					cite.BranchIndex, cite.Range.From, cite.Range.Through, cite.Anchor)
				continue
			}
			source := ""
			if cite.Source != nil {
				source = cite.Source.Notice + " (entry " + strconv.FormatUint(cite.Source.Sequence, 10) + ")"
			}
			correction := ""
			if cite.Correction != nil {
				correction = "; corrected by " + cite.Correction.Notice
			}
			fmt.Fprintf(out, "- Branch %d (%s..%s, day %s): version `%s` in scope `%s` from %s%s. %s\n",
				cite.BranchIndex, cite.Range.From, cite.Range.Through, cite.Anchor, cite.Version, cite.Scope,
				source, correction, literal(cite.Text))
		}
		out.WriteString("\n")
	}
}

func writeFindingMarkdown(out *strings.Builder, node resolve.Result, branch int, span string) {
	if !node.Found {
		fmt.Fprintf(out, "#### Clause `%s`\n\nNo applicable text.\n\n", node.Clause)
		return
	}
	heading := fmt.Sprintf("#### Clause `%s` — version `%s`", node.Clause, node.Version)
	if branch >= 0 && span != "" {
		heading += fmt.Sprintf(" (branch %d, %s)", branch, span)
	}
	out.WriteString(heading + "\n\n")
	source, correction, _ := sourceColumns(node)
	fmt.Fprintf(out, "Source: `%s`", source)
	if correction != "" {
		fmt.Fprintf(out, ", corrected by `%s`", correction)
	}
	out.WriteString("\n\n")
	fmt.Fprintf(out, "%s\n\n", literal(node.Text))
	if len(node.RetainedAgainst) > 0 {
		fmt.Fprintf(out, "Transition retained this version against %s for this date branch.\n\n",
			strings.Join(node.RetainedAgainst, ", "))
	}
}

func scopeSuffix(scope string) string {
	if scope == "" {
		return ""
	}
	return " in scope `" + scope + "`"
}

func formatInts(values []int) string {
	parts := make([]string, 0, len(values))
	for _, v := range values {
		parts = append(parts, strconv.Itoa(v))
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}
