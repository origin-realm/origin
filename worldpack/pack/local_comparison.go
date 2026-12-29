package pack

import "encoding/json"

// LocalComparisonRead is a choice of a public field and the ways to compare
// it. The host does not grant access to world metrics or arbitrary JSON paths.
type LocalComparisonRead struct {
	Field  string   `json:"field"`
	Prefer []string `json:"prefer"`
}

// LocalComparisonQuestion is implemented by a public question with a stable
// next-question projection. Only the already authorized public card may be
// supplied to LocalComparisonValue.
type LocalComparisonQuestion interface {
	LocalComparisonReads() []LocalComparisonRead
	LocalComparisonValue(field string, next json.RawMessage) (json.RawMessage, bool)
}
