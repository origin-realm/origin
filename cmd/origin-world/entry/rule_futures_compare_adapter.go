package entry

// ComparePublicViewWindow compares aligned public observations starting at
// from. Nil maps are missing observations; an empty non-nil map is observed.
// The two windows must include the starting step. A longer window contributes
// an unpaired tail rather than unavailable observations in the shorter one.
func ComparePublicViewWindow(from int, left, right []map[string]any) (AuthorStepRange, AuthorPublicViewCompare, *AuthorUnpairedTail) {
	result := CompareAuthorHistoryViews(
		AuthorHistoryView{Head: len(left) - 1, views: left},
		AuthorHistoryView{Head: len(right) - 1, views: right},
	)

	result.Overlap.From += from
	result.Overlap.To += from
	if first := result.PublicView.FirstObservedDifference; first != nil {
		*first += from
	}
	if gap := result.PublicView.FirstGap; gap != nil {
		gap.Step += from
	}
	if result.Tail != nil {
		result.Tail.From += from
		result.Tail.To += from
	}
	return result.Overlap, result.PublicView, result.Tail
}
