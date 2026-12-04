package main

import (
	"fmt"
	"io"

	"clausechronicle/internal/ledger"
	"clausechronicle/internal/reports"
)

// rangeCommand runs the uncertain-date batch review from a JSON request file
// and writes JSON, CSV or Markdown. The request shape is reports.RangePlan.
func rangeCommand(snapshot ledger.Snapshot, format string, in io.Reader, dst io.Writer) error {
	var request reports.RangePlan
	if err := decodeReview(in, &request); err != nil {
		return err
	}
	review, err := reports.ReviewRanges(snapshot, request)
	if err != nil {
		return err
	}
	switch format {
	case "json":
		return jsonReview(dst, review)
	case "csv":
		return reports.WriteRangeReviewCSV(dst, review)
	case "md", "markdown":
		return reports.WriteRangeReviewMarkdown(dst, review)
	default:
		return fmt.Errorf("review-ranges supports json, csv and md")
	}
}
