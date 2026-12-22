// Package composefiles embeds the Compose definitions used by Factory.
package composefiles

import "embed"

//go:embed docker-compose.yaml docker-compose.sandbox.yaml docker-compose.public.yaml
var Files embed.FS
