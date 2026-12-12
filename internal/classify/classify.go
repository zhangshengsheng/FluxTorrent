// Package classify detects whether a torrent's payload can be handed to a player
// (SPEC §6.5).
package classify

import (
	"path"
	"regexp"
	"strings"
)

var compressedExt = map[string]bool{
	".rar": true, ".zip": true, ".7z": true, ".tar": true, ".gz": true,
}

// split-archive patterns: .r00-.r99 and .001-.999
var splitRe = regexp.MustCompile(`(?i)\.(r\d{2}|\d{3})$`)

// File is the minimal view classify needs.
type File struct {
	Path string
	Size int64
}

// Result reports playability and a human warning when relevant.
type Result struct {
	Playable bool
	Warning  string
}

// IsArchive reports whether one file is a compressed archive or a split volume,
// i.e. something a player cannot stream directly.
func IsArchive(p string) bool {
	return compressedExt[strings.ToLower(path.Ext(p))] || splitRe.MatchString(p)
}

// Classify decides whether a player can stream the payload.
//
// Extensions are deliberately NOT an allow-list: m2ts, mpg, wmv, ts rips and
// whatever else a player happens to support must not be judged unplayable just
// because FluxTorrent does not know the suffix. The payload is reported as
// unplayable only when it is archives — all of it, or most of it by size —
// because those a player genuinely cannot open.
func Classify(files []File) Result {
	var compressedBytes, totalBytes int64
	for _, f := range files {
		totalBytes += f.Size
		if IsArchive(f.Path) {
			compressedBytes += f.Size
		}
	}

	switch {
	case totalBytes <= 0:
		return Result{Playable: true}
	case compressedBytes >= totalBytes:
		return Result{Playable: false, Warning: "This release is a compressed archive (RAR/ZIP/split) and cannot be streamed. Extract it first or pick a non-archived release."}
	case compressedBytes*2 > totalBytes:
		return Result{Playable: false, Warning: "This release is mostly compressed archives; the video content is incomplete or packed."}
	}
	return Result{Playable: true}
}
