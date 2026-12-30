package projectsfolder

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxHistoryVersions is how many versions History lists for one page. One more commit is
// read to report whether the list was cut short.
const MaxHistoryVersions = 50

// versionIDPattern matches a full commit id. Short ids are refused so that an id always names
// one commit.
var versionIDPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// historyLogFormat prints one version per record: id, date, author, subject and optional contributor data. What git
// adds after it, such as the line counts of --numstat, is the last field.
const historyLogFormat = "--format=%x00%H%x1f%aI%x1f%an <%ae>%x1f%s%x1f%(trailers:key=Factory-Contributors,valueonly,separator=%x2c)%x1f"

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

// PageHistory lists the versions of one page, newest first. A Keep that merged work into the
// page appears once, as one version. The list is bounded by MaxHistoryVersions.
func (f *Folder) PageHistory(ctx context.Context, name, pagePath string) (VersionList, error) {
	return f.pageHistory(ctx, name, pagePath, false)
}

// LatestPageVersion reads only the credit and metadata of the last save, without computing a diff.
func (f *Folder) LatestPageVersion(ctx context.Context, name, pagePath string) (VersionList, error) {
	return f.pageHistory(ctx, name, pagePath, true)
}

func (f *Folder) pageHistory(ctx context.Context, name, pagePath string, latest bool) (VersionList, error) {
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return VersionList{}, err
	}
	if !ValidPagePath(pagePath) {
		return VersionList{}, ErrBadPageName
	}
	args := []string{"log", "--first-parent"}
	if latest {
		args = append(args, "-1")
	} else {
		args = append(args, "-m", "--diff-merges=first-parent", "--numstat", "--ignore-blank-lines", "-n", strconv.Itoa(MaxHistoryVersions+1))
	}
	out, err := git(ctx, dir, append(args, historyLogFormat, "--", pagePath)...)
	if err != nil {
		return VersionList{}, historyFailure(err)
	}
	list := VersionList{Versions: []Version{}}
	for _, record := range strings.Split(out, "\x00") {
		if strings.TrimSpace(record) == "" {
			continue
		}
		version, err := parseVersionRecord(record)
		if err != nil {
			return VersionList{}, err
		}
		list.Versions = append(list.Versions, version)
	}
	if len(list.Versions) > MaxHistoryVersions {
		list.Versions = list.Versions[:MaxHistoryVersions]
		list.Truncated = true
	}
	return list, nil
}

// parseVersionRecord reads one record written with historyLogFormat.
func parseVersionRecord(record string) (Version, error) {
	fields := strings.SplitN(strings.Trim(record, "\x00\r\n"), "\x1f", 6)
	if len(fields) < 4 {
		return Version{}, ErrUnsupportedLayout
	}
	when, err := time.Parse(time.RFC3339, fields[1])
	if err != nil {
		return Version{}, ErrUnsupportedLayout
	}
	who := BeforeNames
	if fields[2] == factoryName+" <"+factoryEmail+">" {
		who = "Factory"
	}
	var credits string
	if len(fields) > 4 && DecodeContributors(fields[4]) != nil {
		credits = fields[4]
	}
	// A subject written outside Factory can be any length; cap it like Factory's own subjects so
	// fifty versions always fit in one Worker result.
	description := fields[3]
	if utf8.RuneCountInString(description) > 72 {
		description = string([]rune(description)[:72])
	}
	version := Version{Credits: credits, ID: fields[0], Time: when.UTC(), Who: who, Description: description}
	if len(fields) > 5 {
		if counts := strings.Fields(fields[5]); len(counts) > 1 {
			// Git writes "-" for a page that is not text, which counts as nothing.
			version.Added, _ = strconv.Atoi(counts[0])
			version.Removed, _ = strconv.Atoi(counts[1])
		}
	}
	return version, nil
}

// historyFailure keeps the refusal for an unsafe settings file and maps any other git failure
// to a layout error.
func historyFailure(err error) error {
	if errors.Is(err, ErrUnsafeGitConfig) {
		return err
	}
	return ErrUnsupportedLayout
}

// ReadVersion returns one page as it was in an earlier version. It changes nothing.
func (f *Folder) ReadVersion(ctx context.Context, name, pagePath, versionID string) (Version, string, error) {
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return Version{}, "", err
	}
	if !ValidPagePath(pagePath) {
		return Version{}, "", ErrBadPageName
	}
	version, content, err := versionOfPage(ctx, dir, pagePath, versionID)
	if err != nil {
		return Version{}, "", err
	}
	return version, content, nil
}

// RestoreVersion saves an earlier version of a page as a new save by the person. It uses the
// same stale-base check as SavePage: baseHash must be the hash of the page the person was
// looking at, or the restore is refused with ErrPageChanged. The commit records the version it
// restored in a Factory-Restored trailer.
func (f *Folder) RestoreVersion(ctx context.Context, name, pagePath, versionID, baseHash string, credits ...string) (Page, error) {
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return Page{}, err
	}
	if !ValidPagePath(pagePath) {
		return Page{}, ErrBadPageName
	}
	if baseHash == "" {
		return Page{}, ErrBadInput
	}
	_, content, err := versionOfPage(ctx, dir, pagePath, versionID)
	if err != nil {
		return Page{}, err
	}
	summary := "Restored an earlier version of " + pageTitle(pagePath, content)
	return savePageLocked(ctx, dir, pagePath, content, baseHash, ActorYou, summary, "restore", append([]string{"Factory-Restored: " + versionID}, contributorTrailers(credits)...))
}

// versionOfPage returns a version of a page and the page's content at that version. The
// version must be a commit that touches the page, so an id from another page's history is
// refused as not found.
func versionOfPage(ctx context.Context, dir, pagePath, versionID string) (Version, string, error) {
	if !ValidVersionID(versionID) {
		return Version{}, "", ErrVersionNotFound
	}
	out, err := git(ctx, dir, "log", "-n", "1", "--first-parent", "-m", "--diff-merges=first-parent", "--no-patch",
		historyLogFormat, versionID, "--", pagePath)
	if err != nil {
		if errors.Is(err, ErrUnsafeGitConfig) {
			return Version{}, "", err
		}
		return Version{}, "", ErrVersionNotFound
	}
	if strings.TrimSpace(out) == "" {
		return Version{}, "", ErrVersionNotFound
	}
	version, err := parseVersionRecord(out)
	if err != nil || version.ID != versionID {
		return Version{}, "", ErrVersionNotFound
	}
	content, err := versionContent(ctx, dir, pagePath, versionID)
	if err != nil {
		return Version{}, "", err
	}
	return version, content, nil
}

// versionContent reads a page's content at a version. A page over MaxPageBytes, or content that
// is not plain text, is refused, as it is for a current page.
func versionContent(ctx context.Context, dir, pagePath, versionID string) (string, error) {
	spec := versionID + ":" + pagePath
	sizeOut, err := git(ctx, dir, "cat-file", "-s", spec)
	if err != nil {
		return "", ErrVersionNotFound
	}
	size, err := strconv.ParseInt(sizeOut, 10, 64)
	if err != nil {
		return "", ErrVersionNotFound
	}
	if size > MaxPageBytes {
		return "", ErrPageTooLarge
	}
	data, err := gitRaw(ctx, dir, "cat-file", "blob", spec)
	if err != nil {
		return "", ErrVersionNotFound
	}
	if !utf8.ValidString(data) || bytes.IndexByte([]byte(data), 0) >= 0 {
		return "", ErrPageUnsupported
	}
	return data, nil
}
