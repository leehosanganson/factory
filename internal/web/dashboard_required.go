//go:build dashboard

package restweb

import "embed"

// The dashboard tag names the files a dashboard cannot work without, so the compiler stops when one is missing.
//
//go:embed assets/* assets/index.html assets/dashboard.js assets/dashboard.css
var embedded embed.FS
