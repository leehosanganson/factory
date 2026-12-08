package restjobs

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateVerificationEvidenceChangedFiles(t *testing.T) {
	full := make([]ChangedFile, MaxChangedFiles)
	for i := range full {
		full[i] = ChangedFile{Path: "dir/file-" + strings.Repeat("x", i%5) + string(rune('a'+i%26)) + "-" + string(rune('A'+i/26)), Added: 1}
	}
	good := []ChangedFile{
		{Path: "README.md", Added: 3, Deleted: 1},
		{Path: "docs/new file.md", Added: 4},
		{Path: "assets/logo.png", Binary: true},
		{Path: "a..b/c", Added: 1},
	}
	for name, evidence := range map[string]VerificationEvidence{
		"good list":           {Changes: good},
		"full truncated list": {Changes: full, ChangesTruncated: true},
		"full list":           {Changes: full},
	} {
		if err := validateVerificationEvidence(evidence); err != nil {
			t.Errorf("%s rejected: %v", name, err)
		}
	}
	tooMany := append(append([]ChangedFile(nil), full...), ChangedFile{Path: "extra"})
	long := strings.Repeat("p", MaxChangedFilePathBytes+1)
	bad := map[string]VerificationEvidence{
		"absolute path":         {Changes: []ChangedFile{{Path: "/etc/passwd", Added: 1}}},
		"parent segment":        {Changes: []ChangedFile{{Path: "../escape", Added: 1}}},
		"nested parent segment": {Changes: []ChangedFile{{Path: "a/../../b", Added: 1}}},
		"empty path":            {Changes: []ChangedFile{{Path: "", Added: 1}}},
		"control character":     {Changes: []ChangedFile{{Path: "a\nb", Added: 1}}},
		"invalid UTF-8":         {Changes: []ChangedFile{{Path: string([]byte{0xff}), Added: 1}}},
		"path over 512 bytes":   {Changes: []ChangedFile{{Path: long, Added: 1}}},
		"51 entries":            {Changes: tooMany},
		"truncated under 50":    {Changes: good, ChangesTruncated: true},
		"negative added":        {Changes: []ChangedFile{{Path: "a", Added: -1}}},
		"negative deleted":      {Changes: []ChangedFile{{Path: "a", Deleted: -1}}},
		"binary with added":     {Changes: []ChangedFile{{Path: "a.bin", Added: 1, Binary: true}}},
		"binary with deleted":   {Changes: []ChangedFile{{Path: "a.bin", Deleted: 2, Binary: true}}},
	}
	for name, evidence := range bad {
		if err := validateVerificationEvidence(evidence); err != ErrInvalidInput {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
}

func TestVerificationEvidenceChangedFilesRoundTripAndOldRowsDecode(t *testing.T) {
	encoded, err := json.Marshal(VerificationEvidence{Checks: []VerificationCheck{}, Limitations: []string{}, Changes: []ChangedFile{{Path: "a.txt", Added: 2, Deleted: 1}, {Path: "b.bin", Binary: true}}, ChangesTruncated: false})
	if err != nil {
		t.Fatal(err)
	}
	var decoded VerificationEvidence
	if err := json.Unmarshal(encoded, &decoded); err != nil || validateVerificationEvidence(decoded) != nil {
		t.Fatalf("round trip failed: %v %s", err, encoded)
	}
	if len(decoded.Changes) != 2 || decoded.Changes[0] != (ChangedFile{Path: "a.txt", Added: 2, Deleted: 1}) || !decoded.Changes[1].Binary {
		t.Fatalf("changes did not round trip: %+v", decoded.Changes)
	}
	var legacy VerificationEvidence
	if err := json.Unmarshal([]byte(`{"checks":[],"limitations":[],"reply":"hi"}`), &legacy); err != nil || len(legacy.Changes) != 0 || validateVerificationEvidence(legacy) != nil {
		t.Fatalf("legacy evidence without changes failed: %v %+v", err, legacy)
	}
}
