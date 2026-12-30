package restjobs

import (
	"context"
	"net/http"
	"strings"
	"unicode"

	"github.com/leehosanganson/factory/internal/secretscan"
)

const MaxProofBytes = 4 << 20
const MaxProofTotal = 16 << 20

func ProofType(data []byte) string {
	kind := http.DetectContentType(data)
	switch kind {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "video/mp4":
		return kind
	case "video/webm":
		if strings.Contains(string(data[:min(len(data), 512)]), "webm") {
			return kind
		}
	}
	return ""
}

func ProofSafe(ctx context.Context, files []ProofFile) bool {
	if len(files) > MaxHandInFiles {
		return false
	}
	var values []string
	for _, f := range files {
		for _, value := range []string{f.Name, f.Caption, f.Requirement, f.Reason} {
			if len(value) > 512 || strings.IndexFunc(value, unicode.IsControl) >= 0 {
				return false
			}
			values = append(values, value)
		}
	}
	return ProofTextSafe(ctx, values)
}

// ProofTextSafe checks unabridged references before the Worker applies upload limits.
func ProofTextSafe(ctx context.Context, values []string) bool {
	pieces := make([]secretscan.Piece, len(values))
	for i, value := range values {
		pieces[i] = secretscan.Piece{Path: "proof.md", First: 1, Text: value}
	}
	return len(values) == 0 || secretscan.Scan(ctx, pieces).Clean()
}

// ProofLimits applies the same budget at the Worker and Controller. Neither trusts the supplied type.
type ProofLimits struct{ count, total int }

func (l *ProofLimits) Check(f *ProofFile) {
	f.Key = ""
	f.MediaType = ""
	switch {
	case f.Reason != "":
	case l.count >= 12:
		f.Reason = "more than 12 files"
	case len(f.Data) > MaxProofBytes:
		f.Reason = "over 4 MB"
	case l.total+len(f.Data) > MaxProofTotal:
		f.Reason = "over 16 MB together"
	default:
		f.MediaType = ProofType(f.Data)
		if f.MediaType == "" {
			f.Reason = "unsupported file type"
		} else {
			l.count++
			l.total += len(f.Data)
			return
		}
	}
	f.Data = nil
}
