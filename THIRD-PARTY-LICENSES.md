# Third-party licences

This list covers only the dashboard font, not the rest of the distribution.

## Inter 4.1

The Inter Project Authors license the font under the [SIL Open Font License, version 1.1](frontend/public/Inter-LICENSE.txt). The dashboard ships the full notice alongside the font.

| [Inter 4.1 release archive](https://github.com/rsms/inter/releases/download/v4.1/Inter-4.1.zip) | Factory source | Dashboard URL |
| --- | --- | --- |
| `web/InterVariable.woff2` | `frontend/public/InterVariable.woff2` | `/ui/assets/InterVariable.woff2` |
| `LICENSE.txt` | `frontend/public/Inter-LICENSE.txt` | `/ui/assets/Inter-LICENSE.txt` |

Both source files and the corresponding files in a clean production build matched the archive byte for byte. This comparison does not establish how Factory originally obtained the files or verify a release signature.

`make build` copies the public files into `internal/web/assets/` and embeds them in the Factory executable. Run `make frontend-check` to build into an empty temporary directory and compare both output files with the [SHA-256 hashes for this release](frontend/inter-assets.test.mjs). When updating Inter, compare both files with the new archive before updating the hashes and this entry.
