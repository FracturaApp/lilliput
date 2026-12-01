//go:build EMBED_DEPS && darwin
// +build EMBED_DEPS,darwin

// This file is never compiled into normal builds. It exists so that `go mod
// vendor` (which considers every build tag) copies the prebuilt native
// dependencies and ICC profiles alongside the Go sources.

package lilliput

import "embed"

//go:embed deps/linux/*
//go:embed deps/osx/*
//go:embed icc_profiles/*
var _ embed.FS
