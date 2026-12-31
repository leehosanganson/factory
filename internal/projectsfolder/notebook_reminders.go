package projectsfolder

import (
	"context"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxPageReminders caps the dated lines one notebook answers with. Truncated says more exist.
const MaxPageReminders = 200

// reminderTextMax is the most runes of a reminder's text. A longer line ends in an ellipsis.
const reminderTextMax = 120

// PageReminder is one dated line in a page: a line with an @YYYY-MM-DD marker, optionally followed by one
// space and a 24-hour HH:MM time. Page is the file name, such as plan.md. Line is 1-based. Text is the line
// without its list prefix and marker. Date is YYYY-MM-DD. Time is HH:MM, or empty when the marker has none.
type PageReminder struct {
	Page      string `json:"page"`
	PageTitle string `json:"page_title"`
	Line      int    `json:"line"`
	Text      string `json:"text"`
	Date      string `json:"date"`
	Time      string `json:"time,omitempty"`
}

// PageReminderList is a notebook's dated lines in page-name then line order.
type PageReminderList struct {
	Reminders []PageReminder `json:"reminders"`
	Truncated bool           `json:"truncated"`
}

// reminderMarker finds "@" followed by a date-shaped run. The caller checks the character before it and the date itself.
var reminderMarker = regexp.MustCompile(`@(\d{4}-\d{2}-\d{2})\b`)

// reminderTime matches a 24-hour time, one space after a marker's date. A time that does not match stays in the text.
var reminderTime = regexp.MustCompile(`^ ([01]\d|2[0-3]):[0-5]\d\b`)

// reminderPrefix matches a heading, quote, list or task prefix at the start of a line. Group 1 is the task box, if any.
var reminderPrefix = regexp.MustCompile(`^\s*(?:#{1,6}\s+)?(?:>\s*)*(?:(?:[-*+]|\d+[.)])\s+(?:\[([ xX])\]\s+)?)?`)

// PageReminders lists the dated lines of a notebook's saved pages. Pages are read with the same rules as
// ListPages, so a page that the list skips has no reminders either.
func (f *Folder) PageReminders(ctx context.Context, name string) (PageReminderList, error) {
	list, contents, err := f.scanPages(ctx, name, keepAll)
	if err != nil {
		return PageReminderList{}, err
	}
	return list.PageReminders(contents), nil
}

func (list PageList) PageReminders(contents map[string]string) PageReminderList {
	result := PageReminderList{Reminders: []PageReminder{}, Truncated: list.Truncated}
	for _, page := range list.Pages {
		file := strings.TrimPrefix(page.Path, notebookPagesDir+"/")
		for _, found := range pageReminderLines(contents[page.Path]) {
			if len(result.Reminders) == MaxPageReminders {
				result.Truncated = true
				return result
			}
			result.Reminders = append(result.Reminders, PageReminder{Page: file, PageTitle: page.Title, Line: found.line, Text: found.text, Date: found.date, Time: found.time})
		}
	}
	return result
}

type reminderLine struct {
	line int
	text string
	date string
	time string
}

// pageReminderLines finds the dated lines of one page's text. Checked tasks, fenced code and lines with
// no text left after the marker are skipped.
func pageReminderLines(content string) []reminderLine {
	var found []reminderLine
	// fence is the marker that opened the current code block, or empty outside one. Only the same marker closes it.
	fence := ""
	for index, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") {
			fence = "```"
			continue
		}
		if strings.HasPrefix(trimmed, "~~~") {
			fence = "~~~"
			continue
		}
		date, clock, start, end, ok := reminderDate(line)
		if !ok {
			continue
		}
		prefix := reminderPrefix.FindStringSubmatch(line)
		if prefix != nil && (prefix[1] == "x" || prefix[1] == "X") {
			continue
		}
		text := line[:start] + " " + line[end:]
		if strings.HasPrefix(trimmed, "|") {
			text = strings.ReplaceAll(text, "|", " ")
		} else {
			text = reminderPrefix.ReplaceAllString(text, "")
		}
		text = limitReminderText(strings.Join(strings.Fields(text), " "))
		if text == "" {
			continue
		}
		found = append(found, reminderLine{line: index + 1, text: text, date: date, time: clock})
	}
	return found
}

// reminderDate returns the first valid marker in a line, its date and time, and the byte span of the "@",
// date and time. A marker must start the line or follow a character that is not a letter, digit, underscore or "@".
func reminderDate(line string) (date, clock string, start, end int, ok bool) {
	for _, match := range reminderMarker.FindAllStringSubmatchIndex(line, -1) {
		if match[0] > 0 {
			before, _ := utf8.DecodeLastRuneInString(line[:match[0]])
			if before == '_' || before == '@' || unicode.IsLetter(before) || unicode.IsDigit(before) {
				continue
			}
		}
		value := line[match[2]:match[3]]
		if _, err := time.Parse("2006-01-02", value); err != nil {
			continue
		}
		end = match[1]
		if found := reminderTime.FindString(line[end:]); found != "" {
			clock, end = found[1:], end+len(found)
		}
		return value, clock, match[0], end, true
	}
	return "", "", 0, 0, false
}

// limitReminderText keeps the first reminderTextMax-1 runes and an ellipsis when the text is longer.
func limitReminderText(text string) string {
	if utf8.RuneCountInString(text) <= reminderTextMax {
		return text
	}
	return string([]rune(text)[:reminderTextMax-1]) + "…"
}
