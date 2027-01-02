---
name: documentation
description: Make accurate, focused documentation changes grounded in current source and repository conventions.
---

# Documentation updates

1. **Establish scope and truth.** Identify the requested audience and claims. Read the relevant README, nearby docs, and current source/callers before describing behavior. Treat source and executable CLI help as authority for implemented behavior; do not infer capabilities from names, designs, or roadmap language.
2. **Separate current from future.** State what works today separately from proposals, planned direction, and open questions. Label aspirational capabilities clearly; do not imply commitments, release dates, or implementation where none exists.
3. **Make focused edits.** Follow repository terminology and structure. Replace or shorten; do not append. Use the folders, limits and [writing rules](../../../CONTRIBUTING.md#writing-documentation), and keep each fact once, in the page that owns it. Preserve unrelated and pre-existing user changes.
4. **Check paths and links.** After moves or edits, search for stale paths/references. Resolve relative Markdown links from the file that contains them and verify each local target exists. List each page once in the [index](../../../docs/README.md). Then run `go test ./internal/docscheck`, which checks links and length.
5. **Verify proportionately.** For docs-only changes, inspect the diff and run `go test ./internal/docscheck`; do not run code-formatting commands that can rewrite source. Run build/tests only when documentation changes affect generated artifacts, examples, or behavior requiring executable validation. Report exactly what was checked and any limitations.
