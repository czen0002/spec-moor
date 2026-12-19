package specdiff

type Report struct {
	BreakingCount     int                `json:"breakingCount"`
	RemovedOperations []RemovedOperation `json:"-"`
	Changes           []Change           `json:"changes"`
}

type Change struct {
	Code             string          `json:"code"`
	Summary          string          `json:"summary"`
	Breaking         bool            `json:"breaking"`
	OperationAnchors []string        `json:"operationAnchors"`
	BaseLocation     *SourceLocation `json:"baseLocation"`
	RevisionLocation *SourceLocation `json:"revisionLocation"`

	// The same ID can refer to different Operations on opposite sides of the diff.
	BaseOperationAnchors     []string `json:"-"`
	RevisionOperationAnchors []string `json:"-"`
}

type SourceLocation struct {
	SpecFile   string `json:"specFile,omitempty"`
	SpecLine   int    `json:"specLine,omitempty"`
	SpecColumn int    `json:"specColumn,omitempty"`
}

// RemovedOperation keeps the baseline identity for Orphaned Rule suggestions.
type RemovedOperation struct {
	Anchor string
	Method string
	Path   string
}
