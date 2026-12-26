# Built dashboard

`make build` puts the built dashboard here, from `frontend/`, and Go embeds it in the `factory` program. Git ignores the built files. This file is tracked only so that Go code compiles without them; Factory never serves it.
