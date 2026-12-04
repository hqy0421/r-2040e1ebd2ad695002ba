package model

import (
	"encoding/json"
	"fmt"
	"time"
)

// Range dimension names the case date that a case file records only as a
// possible window. The acceptance (filing) date is the primary uncertain
// fact described by the transition rules; the case date can be ranged too.
const (
	RangeFiled = "filed"
	RangeOn    = "on"
)

// AddDays returns the day n days after d (negative values move backwards).
// An invalid receiver yields the empty Day.
func (d Day) AddDays(n int) Day {
	t, err := time.Parse(DayLayout, string(d))
	if err != nil {
		return ""
	}
	return Day(t.AddDate(0, 0, n).Format(DayLayout))
}

// InclusiveDays counts every calendar day in the closed window.
func (w Window) InclusiveDays() int {
	from, errFrom := time.Parse(DayLayout, string(w.From))
	through, errThrough := time.Parse(DayLayout, string(w.Through))
	if errFrom != nil || errThrough != nil {
		return 0
	}
	return int(through.Sub(from).Hours()/24) + 1
}

// ValidateClosed requires both endpoints of a date window and checks order.
func (w Window) ValidateClosed(label string) error {
	if w.From == "" || w.Through == "" {
		return Invalid("%s requires both from and through dates", label)
	}
	return w.Validate(label)
}

// RangeCase is one pending case whose acceptance date (or, alternatively,
// whose case date) is known only to lie within a closed window. All other
// case facts stay fixed in Context. Exactly one uncertain window is carried:
// FiledRange (the 受理日期范围) or OnRange. The generic Range field is an
// alias for FiledRange and is only used by wire inputs.
type RangeCase struct {
	ID         string      `json:"id"`
	Label      string      `json:"label,omitempty"`
	Context    CaseContext `json:"context"`
	Dimension  string      `json:"field,omitempty"`
	FiledRange *Window     `json:"filed_range,omitempty"`
	OnRange    *Window     `json:"on_range,omitempty"`
	Range      *Window     `json:"range,omitempty"`
}

// DimensionName normalizes the selected uncertain date dimension.
func (c RangeCase) DimensionName() string {
	if c.Dimension == RangeOn || c.Dimension == "case-date" || c.Dimension == "case_date" {
		return RangeOn
	}
	return RangeFiled
}

// UncertainWindow returns the closed window for the selected dimension.
// When no explicit field is given, the dimension is inferred from the window
// that was supplied so batch imports may use either key without a field tag.
func (c RangeCase) UncertainWindow() (string, *Window) {
	if c.DimensionName() == RangeOn {
		return RangeOn, c.OnRange
	}
	if c.FiledRange != nil {
		return RangeFiled, c.FiledRange
	}
	if c.Range != nil {
		return RangeFiled, c.Range
	}
	if c.OnRange != nil {
		return RangeOn, c.OnRange
	}
	return RangeFiled, nil
}

// Validate checks identity-adjacent facts and the date constraints that the
// resolver relies on. Batch identity uniqueness is enforced by the register.
func (c RangeCase) Validate() error {
	if c.ID == "" {
		return Invalid("range case requires an id")
	}
	if len(c.Label) > 200 {
		return Invalid("case %q has a label over 200 bytes", c.ID)
	}
	if len(Lineage(c.Context.Scope)) == 0 {
		return Invalid("case %q: scope must be a known jurisdiction", c.ID)
	}
	if !c.Context.Known.Valid() {
		return Invalid("case %q: known must be a valid YYYY-MM-DD day", c.ID)
	}
	if c.Context.Filed != "" && !c.Context.Filed.Valid() {
		return Invalid("case %q: context.filed is not a valid day", c.ID)
	}
	dim, w := c.UncertainWindow()
	if w == nil {
		return Invalid("case %q: supply filed_range {from, through} or on_range {from, through}", c.ID)
	}
	switch dim {
	case RangeFiled:
		if c.OnRange != nil {
			return Invalid("case %q: use only one uncertain date window", c.ID)
		}
		if c.Context.On == "" || !c.Context.On.Valid() {
			return Invalid("case %q: a filed range needs the fixed case date context.on", c.ID)
		}
		if c.Context.Filed != "" {
			return Invalid("case %q: context.filed is already fixed; submit an ordinary register review", c.ID)
		}
	case RangeOn:
		if c.FiledRange != nil || c.Range != nil {
			return Invalid("case %q: use only one uncertain date window", c.ID)
		}
		if c.Context.On != "" {
			return Invalid("case %q: context.on is already fixed; submit an ordinary register review", c.ID)
		}
		if c.Context.Filed != "" && c.Context.Filed > w.From {
			return Invalid("case %q: fixed filed %s is after the first possible case date %s",
				c.ID, c.Context.Filed, w.From)
		}
	}
	label := fmt.Sprintf("case %q date range", c.ID)
	if err := w.ValidateClosed(label); err != nil {
		return err
	}
	if w.InclusiveDays() > 3660 {
		return Invalid("case %q: date range may span at most ten years", c.ID)
	}
	if dim == RangeFiled && w.Through > c.Context.On {
		return Invalid("case %q: filed range through %s is after the case date %s",
			c.ID, w.Through, c.Context.On)
	}
	return nil
}

// UnmarshalJSON accepts the canonical shape plus common flat aliases used by
// batch imports: filed_from/filed_through/filed_to and the on_* equivalents.
func (c *RangeCase) UnmarshalJSON(data []byte) error {
	type canonical RangeCase
	var decoded canonical
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*c = RangeCase(decoded)

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if c.Dimension == "" {
		if value, ok := raw["dimension"]; ok {
			var dimension string
			if err := json.Unmarshal(value, &dimension); err == nil && dimension != "" {
				c.Dimension = dimension
			}
		}
	}
	day := func(keys ...string) (Day, bool) {
		for _, key := range keys {
			value, ok := raw[key]
			if !ok {
				continue
			}
			var text string
			if err := json.Unmarshal(value, &text); err == nil && Day(text).Valid() {
				return Day(text), true
			}
		}
		return "", false
	}
	if c.FiledRange == nil && c.Range == nil {
		from, hasFrom := day("filed_from")
		through, hasThrough := day("filed_through", "filed_to")
		if hasFrom || hasThrough {
			c.FiledRange = &Window{From: from, Through: through}
		}
	}
	if c.OnRange == nil {
		from, hasFrom := day("on_from")
		through, hasThrough := day("on_through", "on_to")
		if hasFrom || hasThrough {
			c.OnRange = &Window{From: from, Through: through}
		}
	}
	return nil
}
