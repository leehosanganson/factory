package projectsfolder

// ResultPageText is one page of a saved result: its text when the job started (Base) and in the
// result (After). Changed says the result changes the page; OtherPages says it changes other
// files too. A page the result adds has an empty Base, and one it removes an empty After.
type ResultPageText struct {
	Base       string `json:"base"`
	After      string `json:"after"`
	Changed    bool   `json:"changed"`
	OtherPages bool   `json:"other_pages"`
}
