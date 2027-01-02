package projectsfolder

// ReviewRegion is one place where a page changed. Before is the text the result removed and
// After is the text it added. The line ranges are 1-based and inclusive. A side with no lines
// has an end one less than its start, and its start is the line the text would appear at.
type ReviewRegion struct {
	BeforeStart int    `json:"before_start"`
	BeforeEnd   int    `json:"before_end"`
	AfterStart  int    `json:"after_start"`
	AfterEnd    int    `json:"after_end"`
	Before      string `json:"before"`
	After       string `json:"after"`
}

// ReviewPage is one file a result changes. Status is "added", "removed" or "changed". Problem
// names why Factory cannot keep the file; a page with a problem has no regions.
type ReviewPage struct {
	Path    string         `json:"path"`
	Title   string         `json:"title"`
	Status  string         `json:"status"`
	Problem string         `json:"problem,omitempty"`
	Regions []ReviewRegion `json:"regions"`
}
