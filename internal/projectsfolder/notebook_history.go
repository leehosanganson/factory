package projectsfolder

import (
	"regexp"
	"time"
)

// MaxHistoryVersions is how many versions History lists for one page. One more commit is
// read to report whether the list was cut short.
const MaxHistoryVersions = 50

// versionIDPattern matches a full commit id. Short ids are refused so that an id always names
// one commit.
var versionIDPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// ValidVersionID reports whether id is a full commit id of 40 lowercase hex characters.
func ValidVersionID(id string) bool {
	return versionIDPattern.MatchString(id)
}

// Version is one saved version of a page. The API resolves Credits for each reader.
type Version struct {
	Credits     string    `json:"credits,omitempty"`
	ID          string    `json:"id"`
	Time        time.Time `json:"time"`
	Who         string    `json:"who"`
	Description string    `json:"description"`
	// Added and Removed count the lines this version changed. A list has them; a single version does not.
	Added   int `json:"added,omitempty"`
	Removed int `json:"removed,omitempty"`
}

// VersionList is a page's versions, newest first. Truncated says whether more versions exist
// than the list returns.
type VersionList struct {
	Versions  []Version
	Truncated bool
}
