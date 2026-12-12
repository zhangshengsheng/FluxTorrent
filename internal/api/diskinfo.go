package api

import (
	"net/http"
)

// diskInfo reports total/used/free bytes for the configured disk-cache path, so
// the UI can show available space before saving torrents to disk (SPEC §6.1).
// The platform-specific syscall lives in diskinfo_unix.go / diskinfo_windows.go.
func (s *Server) diskInfo(w http.ResponseWriter, _ *http.Request) {
	path := s.store.Get().Cache.Path

	total, free, used, ok := diskUsage(path)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"path": path, "available": false})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"path":       path,
		"available":  true,
		"totalBytes": total,
		"freeBytes":  free,
		"usedBytes":  used,
	})
}

// listOrphans previews on-disk items with no torrent in the listing (safe to
// remove), so the UI can confirm before deleting.
func (s *Server) listOrphans(w http.ResponseWriter, _ *http.Request) {
	items := s.eng.ListOrphans()
	var total int64
	for _, it := range items {
		total += it.SizeB
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "totalBytes": total})
}

// cleanOrphans deletes those items on demand and reports what was freed.
func (s *Server) cleanOrphans(w http.ResponseWriter, _ *http.Request) {
	removed, freed := s.eng.CleanOrphans()
	writeJSON(w, http.StatusOK, map[string]any{"removed": removed, "freedBytes": freed})
}
