package projectsfolder

import (
	"context"
	"strings"
)

// trailerRecord maps each requested trailer key to the values git reads for it in one commit.
type trailerRecord map[string][]string

// trailerRecords lists the trailers of the commits git log selects with args, newest first. A
// grep, when given, only narrows the candidates: git reads trailers from the message's final
// paragraph, so text in the subject or a save summary cannot forge one.
func trailerRecords(ctx context.Context, dir, grep string, args []string, keys ...string) ([]trailerRecord, error) {
	logArgs := []string{"log"}
	if grep != "" {
		logArgs = append(logArgs, "--fixed-strings", "--grep", grep)
	}
	format := "--format=%x1e"
	for _, key := range keys {
		format += "%x1f%(trailers:key=" + key + ",valueonly)"
	}
	logArgs = append(logArgs, format)
	logArgs = append(logArgs, args...)
	logArgs = append(logArgs, "--")
	out, err := git(ctx, dir, logArgs...)
	if err != nil {
		return nil, err
	}
	var records []trailerRecord
	for _, commit := range strings.Split(out, "\x1e") {
		if strings.TrimSpace(commit) == "" {
			continue
		}
		fields := strings.Split(commit, "\x1f")
		record := trailerRecord{}
		for i, key := range keys {
			if i+1 >= len(fields) {
				break
			}
			for _, line := range strings.Split(fields[i+1], "\n") {
				if value := strings.TrimSpace(line); value != "" {
					record[key] = append(record[key], value)
				}
			}
		}
		records = append(records, record)
	}
	return records, nil
}

// hasTrailer reports whether a record holds value under key.
func (r trailerRecord) hasTrailer(key, value string) bool {
	for _, got := range r[key] {
		if got == value {
			return true
		}
	}
	return false
}
