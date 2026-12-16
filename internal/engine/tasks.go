package engine

// Network task ledger (durable, idempotent, no client dependency).
//
// A "task" is a torrent submitted over the network — native POST /api/torrents,
// TorrServer POST /torrents {action:add}, Stremio, or POST /api/tasks. The
// semantics are deliberately different from a player stream:
//
//   - The task is recorded in bbolt the moment it is accepted (TASK ledger), so
//     it survives restarts and the submitting client going away.
//   - It keeps downloading to completion even when nobody is reading it: the
//     engine pins it (see managed.task) so drop-after-playback, the idle reaper
//     and the active-torrent cap never dispose of it while it runs.
//   - Tasks always use disk storage: a bounded RAM ring buffer discards old
//     pieces, so a task could never reach 100% in RAM.
//   - Submitting the same task again is idempotent: running → "keep going"
//     (nothing restarts), completed → answered from the ledger immediately,
//     failed → retried.
//   - On startup, running tasks are resumed (ResumeTasks).

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anacrolix/torrent"

	"github.com/zhangshengsheng/FluxTorrent/internal/config"
)

const (
	taskTickInterval = 3 * time.Second
	// taskStallTimeout is how long a running task may go without a single new
	// byte before its swarm is considered dead and it is revived.
	taskStallTimeout = 10 * time.Minute
	// taskReviveInterval keeps a revive from repeating: after dropping the peers
	// and re-announcing, the task gets the same window again to find data.
	taskReviveInterval = 10 * time.Minute
	// taskTorrentDir is the subdirectory of the disk download dir that keeps one
	// saved .torrent per task (excluded from disk retention).
	taskTorrentDir = ".torrents"
)

// Errors reported by the task priority endpoint (api/tasks.go turns them into
// 404 / 400 answers).
var (
	ErrTaskNotFound   = errors.New("task not found")
	ErrTaskNotRunning = errors.New("only a running task can be pinned")
)

// taskReattachInterval is how often a running task whose session vanished may be
// put back to work (never faster, so a dead swarm cannot spin).
const taskReattachInterval = 30 * time.Second

// Failed tasks retry themselves until they can run: a submission is a standing
// request, so an unreachable tracker or a swarm that has not appeared yet must
// not end the task. The wait grows with the attempt count (a dead link is not
// hammered every minute), and a manual retry from the UI never waits.
const (
	taskRetryInterval   = 60 * time.Second
	taskRetryBackoffMax = 10 * time.Minute
	taskMaxAttempts     = 0 // 0 = unlimited: wait for sources for as long as it takes
	// taskMetadataTimeout is how long one submission may wait for metadata. Tasks
	// are less time-sensitive than a player, so this is longer than the API's.
	taskMetadataTimeout = 180 * time.Second
)

// startTaskWatcher launches the periodic ledger/progress loop.
func (e *Engine) startTaskWatcher() {
	go func() {
		t := time.NewTicker(taskTickInterval)
		defer t.Stop()
		for range t.C {
			e.trackTasks()
		}
	}()
}

// trackTasks updates the ledger with live progress and flips a running task to
// completed once its content is fully on disk. It also resumes DownloadAll for
// a task that has no reader (after a restart, or once playback stops).
func (e *Engine) trackTasks() {
	recs, err := e.store.Tasks()
	if err != nil {
		return
	}
	e.mu.Lock()
	live := make(map[string]*managed, len(e.managed))
	for h, m := range e.managed {
		live[h] = m
	}
	e.mu.Unlock()

	// Manual priority: the highest-priority running task gets the download; with
	// none pinned, every running task downloads normally.
	pinned, pinnedPrio := "", 0
	for _, rec := range recs {
		if rec.State == config.TaskRunning && rec.Priority > pinnedPrio {
			pinned, pinnedPrio = rec.Hash, rec.Priority
		}
	}

	revived := false // at most one revive per tick, so a stall cannot storm
	for _, rec := range recs {
		if rec.State == config.TaskFailed {
			// A failed task picks itself up again: an unreachable tracker or a swarm
			// that has not appeared yet must not end a submission. Only cancelling
			// from the UI ends a task.
			if (rec.Link != "" || rec.Hash != "") && (taskMaxAttempts <= 0 || rec.Attempts < taskMaxAttempts) {
				e.scheduleRetry(rec)
			}
			continue
		}
		if rec.State != config.TaskRunning {
			continue
		}
		m, ok := live[rec.Hash]
		if !ok {
			// The session is gone but the ledger still says running: put it back
			// in the background. A task only ends when the user cancels it from
			// the UI, never because of a restart, an idle sweep or a seed target.
			e.scheduleReattach(rec)
			continue
		}
		now := time.Now().Unix()

		// Only the pinned task downloads; the others keep serving readers but stop
		// pulling pieces. A task someone is playing is never throttled.
		e.gateTaskDownload(m, pinned == "" || rec.Hash == pinned)

		// Diagnostics: peers/trackers even before metadata (a magnet waiting for
		// sources may already have peers connected).
		peers := len(m.t.PeerConns())
		trackers := 0
		if m.t.Info() != nil {
			trackers = len(m.t.Metainfo().AnnounceList)
		}
		diagChanged := peers != rec.Peers || trackers != rec.Trackers
		rec.Peers, rec.Trackers = peers, trackers
		if m.t.Info() == nil {
			if diagChanged {
				rec.UpdatedAt = now
				_ = e.store.SaveTask(rec)
			}
			continue
		}

		// Keep a local copy of the .torrent once the metadata is known.
		e.saveTaskTorrent(m, rec.Hash)

		size := m.t.Length()
		done := m.t.BytesCompleted()

		m.mu.Lock()
		idle := m.readers == 0
		all := m.downloadAllSet
		if idle && !all {
			m.downloadAllSet = true
		}
		m.mu.Unlock()
		if idle && !all {
			// Nobody is playing: fetch every piece so the task can finish.
			m.t.DownloadAll()
		}

		// LastDataAt only moves when the byte count grows, so a task stuck at 0%
		// keeps saying how long it has been stuck.
		prevDone, seen := e.taskBytesSeen(rec.Hash)
		e.setTaskBytesSeen(rec.Hash, done)
		prevData := rec.LastDataAt
		if done > 0 && (!seen || done > prevDone) {
			rec.LastDataAt = now
		}

		progress := 0.0
		if size > 0 {
			progress = float64(done) / float64(size)
			if progress > 1 {
				progress = 1
			}
		}
		completed := size > 0 && done >= size

		// Stalled: nothing new for 10 minutes. Drop the peers we have and announce
		// again so the task can find a different swarm.
		if !revived && !completed {
			stalledSince := rec.LastDataAt
			if stalledSince == 0 {
				stalledSince = rec.CreatedAt // never received a byte: since submission
			}
			stalled := stalledSince > 0 && now-stalledSince >= int64(taskStallTimeout/time.Second)
			if stalled && (rec.LastReviveAt == 0 || now-rec.LastReviveAt >= int64(taskReviveInterval/time.Second)) {
				dropped := reviveTask(m.t)
				rec.LastReviveAt = now
				revived = true
				log.Printf("task: %s stalled for 10m — dropped %d peers and re-announced", rec.Hash, dropped)
			}
		}

		changed := completed || progress-rec.Progress >= 0.01 || rec.Name == "" || rec.SizeB != size ||
			diagChanged || rec.LastDataAt != prevData || revived
		if !changed {
			continue
		}
		rec.Progress = progress
		rec.SizeB = size
		if rec.Name == "" {
			rec.Name = m.t.Name()
		}
		rec.UpdatedAt = now
		if completed {
			rec.State = config.TaskCompleted
			rec.Progress = 1
			rec.CompletedAt = now
			rec.Priority = 0 // a finished task cannot be pinned
			// Stay pinned: a finished game is kept on disk (and keeps its session)
			// until the user deletes the record, so TSNX can install it later
			// without downloading a byte again.
			log.Printf("task: %s completed (%d bytes)", shortHash(rec.Hash), size)
		}
		_ = e.store.SaveTask(rec)
	}
}

// gateTaskDownload applies the priority decision to one session, calling the
// torrent API only when the decision actually changed (the loop runs every 3s).
// A session with active readers is always allowed to download.
func (e *Engine) gateTaskDownload(m *managed, allow bool) {
	m.mu.Lock()
	if m.readers > 0 {
		allow = true // never throttle what a player is reading right now
	}
	known, applied := m.dlKnown, m.dlAllowed
	m.dlKnown, m.dlAllowed = true, allow
	m.mu.Unlock()
	if known && applied == allow {
		return
	}
	if allow {
		m.t.AllowDataDownload()
		return
	}
	m.t.DisallowDataDownload()
}

// reviveTask disconnects every peer and announces the torrent's trackers again,
// so a stalled task can reach a different set of peers. It returns how many
// connections were dropped.
func reviveTask(t *torrent.Torrent) int {
	conns := t.PeerConns()
	for _, pc := range conns {
		_ = pc.Close()
	}
	t.AddTrackers(t.Metainfo().AnnounceList)
	return len(conns)
}

// saveTaskTorrent writes the task's metainfo to
// <disk download dir>/.torrents/<hash>.torrent the first time its metadata is
// known, so the exact torrent can be reused later. An existing file is kept.
func (e *Engine) saveTaskTorrent(m *managed, hash string) {
	m.mu.Lock()
	saved := m.torrentSaved
	m.mu.Unlock()
	if saved {
		return
	}
	p := e.taskTorrentPath(hash)
	if _, err := os.Stat(p); err == nil {
		m.mu.Lock()
		m.torrentSaved = true
		m.mu.Unlock()
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		log.Printf("task: %s metainfo: %v", shortHash(hash), err)
		return
	}
	f, err := os.Create(p)
	if err != nil {
		log.Printf("task: %s metainfo: %v", shortHash(hash), err)
		return
	}
	mi := m.t.Metainfo() // a value: Write has a pointer receiver
	if err := mi.Write(f); err != nil {
		_ = f.Close()
		_ = os.Remove(p)
		log.Printf("task: %s metainfo: %v", shortHash(hash), err)
		return
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(p)
		log.Printf("task: %s metainfo: %v", shortHash(hash), err)
		return
	}
	m.mu.Lock()
	m.torrentSaved = true
	m.mu.Unlock()
	log.Printf("task: %s metainfo saved to %s", shortHash(hash), p)
}

// taskTorrentPath is where a task's .torrent is kept: a hidden directory under
// the disk download dir (Settings.Cache.Path).
func (e *Engine) taskTorrentPath(hash string) string {
	root := filepath.Clean(e.store.Get().Cache.Path)
	return filepath.Join(root, taskTorrentDir, strings.ToLower(hash)+".torrent")
}

// TaskTorrentFile returns the saved .torrent of a task (ok=false if none). The
// hash must be a plain 40-char infohash, so a crafted path cannot escape the
// .torrents directory.
func (e *Engine) TaskTorrentFile(hash string) (string, bool) {
	hash = strings.ToLower(strings.TrimSpace(hash))
	if !isHexInfoHash(hash) {
		return "", false
	}
	p := e.taskTorrentPath(hash)
	if fi, err := os.Stat(p); err != nil || fi.IsDir() {
		return "", false
	}
	return p, true
}

// isHexInfoHash reports whether s is a 40-character hexadecimal infohash.
func isHexInfoHash(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// taskBytesSeen returns BytesCompleted as recorded on the previous tick.
func (e *Engine) taskBytesSeen(hash string) (int64, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	n, ok := e.taskBytes[hash]
	return n, ok
}

// setTaskBytesSeen records BytesCompleted for the next tick's comparison.
func (e *Engine) setTaskBytesSeen(hash string, n int64) {
	e.mu.Lock()
	if e.taskBytes == nil {
		e.taskBytes = map[string]int64{}
	}
	e.taskBytes[hash] = n
	e.mu.Unlock()
}

// SetTaskPriority pins (1) or unpins (0) a running task and returns the updated
// ledger entry. Only a running task can be pinned: a finished or cancelled one
// has nothing left to prioritize.
func (e *Engine) SetTaskPriority(hash string, priority int) (config.TaskRecord, error) {
	hash = strings.ToLower(hash)
	rec, ok := e.store.GetTask(hash)
	if !ok {
		return rec, ErrTaskNotFound
	}
	if rec.State != config.TaskRunning {
		return rec, fmt.Errorf("%w (this task is %s)", ErrTaskNotRunning, rec.State)
	}
	if priority > 0 {
		priority = 1
	} else {
		priority = 0
	}
	rec.Priority = priority
	rec.UpdatedAt = time.Now().Unix()
	if err := e.store.SaveTask(rec); err != nil {
		return rec, err
	}
	log.Printf("task: %s priority set to %d", shortHash(hash), priority)
	return rec, nil
}

// SubmitTask accepts a network-submitted torrent and returns its result.
// reused reports that the answer came from the ledger without restarting
// anything (already running, or already completed).
func (e *Engine) SubmitTask(ctx context.Context, link, source string) (res *AddResult, reused bool, err error) {
	link = strings.TrimSpace(link)
	if link == "" {
		return nil, false, fmt.Errorf("empty link")
	}

	// Best-effort hash before adding, so a repeated submission is recognized
	// without touching the swarm. An HTTP .torrent URL cannot be hashed without
	// fetching it, so that case falls back to matching the submitted link.
	hash := taskHashFromLink(link)
	var rec config.TaskRecord
	found := false
	if hash != "" {
		rec, found = e.store.GetTask(strings.ToLower(hash))
	} else {
		if all, e2 := e.store.Tasks(); e2 == nil {
			for _, r := range all {
				if r.Link == link {
					rec, found = r, true
					break
				}
			}
		}
	}

	if found && rec.State == config.TaskCompleted {
		if !e.taskDataIntact(rec) {
			// The ledger promised a finished game but the bytes are missing or
			// short (container killed mid-write, disk trouble, manual cleanup):
			// answering "completed" would make TSNX install a broken package, so
			// the task goes back to failed and is downloaded again.
			log.Printf("task: %s ledger says completed but the data is incomplete — downloading again", shortHash(rec.Hash))
			rec.State = config.TaskFailed
			rec.Progress = 0
			rec.Files = nil
			rec.Error = "completed data is missing or incomplete"
			rec.UpdatedAt = time.Now().Unix()
			_ = e.store.SaveTask(rec)
			// fall through: add it again below
		} else {
			log.Printf("task: %s already completed — answering from ledger", shortHash(rec.Hash))
			// The answer is "completed" without restarting anything, but the files
			// must still be servable if the client asks to play them: re-attach the
			// torrent in the background so its (already complete) data can be read.
			e.ensureActive(rec)
			return taskResult(rec), true, nil
		}
	}
	if found && rec.State == config.TaskRunning {
		if info, ok := e.Get(rec.Hash); ok {
			return resultFromInfo(info), true, nil
		}
		// Recorded but no longer active (restart, drop): fall through and resume.
	}

	out, aerr := e.add(ctx, link, true)
	if aerr != nil {
		// Leave a trace even for a first attempt: a failed task can be retried
		// (POST /api/tasks/{hash}/retry) and answers "failed" to a re-submission.
		if !found && hash != "" {
			rec = config.TaskRecord{Hash: hash, Link: link, CreatedAt: time.Now().Unix()}
			found = true
		}
		if found {
			rec.State = config.TaskFailed
			rec.Error = aerr.Error()
			rec.Attempts++
			rec.UpdatedAt = time.Now().Unix()
			_ = e.store.SaveTask(rec)
			log.Printf("task: %s failed: %v", shortHash(rec.Hash), aerr)
		}
		return nil, false, aerr
	}

	// Ledger upsert. A bare hash never replaces a stored magnet/URL: the latter
	// carries the trackers (and private passkeys) a later resume needs.
	now := time.Now().Unix()
	nr := config.TaskRecord{
		Hash:      out.Hash,
		Link:      link,
		Name:      out.Name,
		State:     config.TaskRunning,
		SizeB:     totalSize(out.Files),
		Files:     toTaskFiles(out.Files),
		Source:    source,
		Attempts:  1,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if found {
		nr.CreatedAt = rec.CreatedAt
		nr.Attempts = rec.Attempts + 1
		nr.CompletedAt = 0
		nr.Error = ""
		nr.Priority = rec.Priority // a re-submission keeps the user's pin
		if isBareInfoHash(link) && rec.Link != "" {
			nr.Link = rec.Link
		}
	}
	if nr.CreatedAt == 0 {
		nr.CreatedAt = now
	}
	if info, ok := e.Get(out.Hash); ok {
		nr.Progress = info.Stats.Progress
		nr.SizeB = info.SizeB
		if len(nr.Files) == 0 {
			nr.Files = toTaskFiles(info.Files)
		}
		if nr.SizeB > 0 && nr.Progress >= 0.999 {
			// Already complete (a resumed/re-added task): record it as done now.
			nr.State = config.TaskCompleted
			nr.Progress = 1
			nr.CompletedAt = now
			out.State = config.TaskCompleted
			out.CompletedAt = now
		}
	}
	_ = e.store.SaveTask(nr)

	// A session that was already streaming in RAM cannot reach 100% (the ring
	// buffer discards old pieces), so promote it to a disk task. Playback reconnects
	// on its own; the ledger entry above already forces disk on the next add.
	if info, ok := e.Get(out.Hash); ok && info.Mode == "ram" {
		if err := e.Drop(out.Hash); err == nil {
			if promoted, err := e.add(ctx, link, true); err == nil {
				out = promoted
			} else {
				log.Printf("task: promote %s to disk failed: %v", shortHash(out.Hash), err)
			}
		}
	}
	// Pin the live session: nobody is reading it, but it must not be released.
	e.pinTask(out.Hash)

	if out.State == "" {
		out.State = config.TaskRunning
	}
	return out, false, nil
}

// ensureActive re-attaches a completed task in the background so its files can
// be streamed again. The data is already on disk, so this is a verify, not a
// download; failure only means playback of that task is unavailable.
func (e *Engine) ensureActive(rec config.TaskRecord) {
	if rec.Link == "" {
		return
	}
	if _, ok := e.Get(rec.Hash); ok {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		if _, err := e.add(ctx, rec.Link, true); err != nil {
			log.Printf("task: re-attach %s failed: %v", shortHash(rec.Hash), err)
		}
	}()
}

// scheduleReattach puts a running task whose session disappeared back to work,
// at most once per taskReattachInterval. It is what makes "a task only ends when
// the user cancels it" hold against restarts, sweeps and seeding targets.
func (e *Engine) scheduleReattach(rec config.TaskRecord) {
	now := time.Now()
	e.mu.Lock()
	if e.taskRetry == nil {
		e.taskRetry = map[string]time.Time{}
	}
	if next, ok := e.taskRetry[rec.Hash]; ok && now.Before(next) {
		e.mu.Unlock()
		return
	}
	e.taskRetry[rec.Hash] = now.Add(taskReattachInterval)
	e.mu.Unlock()
	log.Printf("task: %s lost its session — re-attaching", shortHash(rec.Hash))
	e.ensureActive(rec)
}

// scheduleRetry re-submits a failed task, at most once per interval and only
// while it still has attempts left. Used by the ledger loop so a transient
// metadata timeout heals on its own.
func (e *Engine) scheduleRetry(rec config.TaskRecord) {
	now := time.Now()
	e.mu.Lock()
	if e.taskRetry == nil {
		e.taskRetry = map[string]time.Time{}
	}
	if next, ok := e.taskRetry[rec.Hash]; ok && now.Before(next) {
		e.mu.Unlock()
		return
	}
	wait := taskRetryInterval * time.Duration(rec.Attempts+1)
	if wait > taskRetryBackoffMax {
		wait = taskRetryBackoffMax
	}
	e.taskRetry[rec.Hash] = now.Add(wait)
	e.mu.Unlock()
	log.Printf("task: %s retrying (attempt %d/%d)", shortHash(rec.Hash), rec.Attempts+1, taskMaxAttempts)
	link := rec.Link
	if link == "" {
		link = rec.Hash
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), taskMetadataTimeout)
		defer cancel()
		if _, _, err := e.SubmitTask(ctx, link, rec.Source); err != nil {
			log.Printf("task: retry %s failed: %v", shortHash(rec.Hash), err)
		}
	}()
}

// CancelTask stops a running task and keeps its ledger entry as history: only an
// explicit user action from the UI ends a task, and the record of it stays.
// The downloaded files are left on disk unless the caller deletes them.
func (e *Engine) CancelTask(hash string) (config.TaskRecord, bool) {
	hash = strings.ToLower(hash)
	rec, ok := e.store.GetTask(hash)
	if !ok {
		return rec, false
	}
	if rec.State != config.TaskRunning {
		return rec, true // already finished: nothing to stop, history untouched
	}
	e.mu.Lock()
	delete(e.taskRetry, hash)
	e.mu.Unlock()
	_ = e.Drop(hash) // stop the swarm work, keep what is already on disk
	rec.State = config.TaskCancelled
	rec.Priority = 0 // a cancelled task cannot stay pinned
	rec.UpdatedAt = time.Now().Unix()
	_ = e.store.SaveTask(rec)
	log.Printf("task: %s cancelled by the user", shortHash(hash))
	return rec, true
}

// IsRunningTask reports a task the user has not cancelled or that is not done —
// the routes that clients can call (drop, remove) must leave these alone.
func (e *Engine) IsRunningTask(hash string) bool {
	rec, ok := e.store.GetTask(strings.ToLower(hash))
	return ok && rec.State == config.TaskRunning
}

// pinTask marks an active session as a task (never disposed of before it ends).
func (e *Engine) pinTask(hash string) {
	e.mu.Lock()
	m := e.managed[hash]
	e.mu.Unlock()
	if m == nil {
		return
	}
	m.mu.Lock()
	m.task = true
	m.mu.Unlock()
}

// TaskList returns every ledger entry, refreshing progress for the ones that are
// active right now so the UI shows live numbers.
func (e *Engine) TaskList() []config.TaskRecord {
	recs, _ := e.store.Tasks()
	if recs == nil {
		recs = []config.TaskRecord{} // JSON [] instead of null
	}
	for i := range recs {
		if recs[i].State != config.TaskRunning {
			continue
		}
		if info, ok := e.Get(recs[i].Hash); ok {
			recs[i].Progress = info.Stats.Progress
			recs[i].SizeB = info.SizeB
		}
	}
	return recs
}

// TaskGet returns one ledger entry (live progress when active).
func (e *Engine) TaskGet(hash string) (config.TaskRecord, bool) {
	rec, ok := e.store.GetTask(strings.ToLower(hash))
	if !ok {
		return rec, false
	}
	if rec.State == config.TaskRunning {
		if info, ok := e.Get(rec.Hash); ok {
			rec.Progress = info.Stats.Progress
			rec.SizeB = info.SizeB
		}
	}
	return rec, true
}

// DeleteTask stops the torrent and forgets the ledger entry.
func (e *Engine) DeleteTask(hash string, withFiles bool) error {
	hash = strings.ToLower(hash)
	_ = e.Delete(hash, withFiles)
	return e.store.DeleteTask(hash)
}

// RetryTask resets a failed task and submits it again.
func (e *Engine) RetryTask(ctx context.Context, hash, source string) (*config.TaskRecord, error) {
	rec, ok := e.store.GetTask(strings.ToLower(hash))
	if !ok {
		return nil, fmt.Errorf("task not found")
	}
	if rec.State == config.TaskCompleted {
		return &rec, nil
	}
	// Older records may carry an empty link: the infohash still works over
	// tracker/DHT, so a retry must not dead-end on an empty string.
	link := rec.Link
	if link == "" {
		link = rec.Hash
	}
	if _, _, err := e.SubmitTask(ctx, link, source); err != nil {
		return nil, err
	}
	out, _ := e.store.GetTask(rec.Hash)
	return &out, nil
}

// taskDataIntact reports whether a completed task's bytes are still on disk.
// It compares the payload directory against the size recorded when the task
// finished, with a 1% tolerance (filesystem block/overhead noise). Unknown
// sizes are trusted rather than triggered into a pointless re-download.
func (e *Engine) taskDataIntact(rec config.TaskRecord) bool {
	if rec.SizeB <= 0 || rec.Name == "" {
		return true
	}
	p, ok := e.safeDataPath(rec.Name)
	if !ok {
		return true
	}
	return dirSize(p)*100 >= rec.SizeB*99
}

// markTaskDataGone is called when the disk janitor deletes a torrent's files. A
// completed task whose data is gone must not keep answering "completed": TSNX
// would try to install files that no longer exist. It drops back to failed, so
// the next submission downloads it again instead of trusting a stale ledger.
func (e *Engine) markTaskDataGone(hash string) {
	rec, ok := e.store.GetTask(strings.ToLower(hash))
	if !ok || rec.State != config.TaskCompleted {
		return
	}
	rec.State = config.TaskFailed
	rec.Progress = 0
	rec.Files = nil
	rec.SizeB = 0
	rec.Error = "files were removed by the disk cache janitor"
	rec.UpdatedAt = time.Now().Unix()
	_ = e.store.SaveTask(rec)
	log.Printf("task: %s data evicted — the next submission downloads it again", shortHash(hash))
}

// ResumeTasks re-adds running tasks on startup so a restart never loses work.
func (e *Engine) ResumeTasks(ctx context.Context) {
	recs, err := e.store.Tasks()
	if err != nil {
		return
	}
	for _, r := range recs {
		if r.State == config.TaskCompleted {
			// A finished game is kept on disk, so put it back in the client on
			// startup: it shows up in the library (and the sharing filter) right
			// away and is instantly playable, instead of only waking up the next
			// time the same link is submitted.
			e.ensureActive(r)
			continue
		}
		if r.State != config.TaskRunning {
			continue
		}
		actx, cancel := context.WithTimeout(ctx, 120*time.Second)
		if _, _, err := e.SubmitTask(actx, r.Link, r.Source); err != nil {
			log.Printf("resume task %s: %v", shortHash(r.Hash), err)
		}
		cancel()
	}
}

// taskHashFromLink extracts the infohash without any network I/O. An HTTP
// .torrent URL returns "" (its metadata is only known after fetching it).
func taskHashFromLink(link string) string {
	if isHTTPURL(link) {
		return ""
	}
	spec, err := specFromLink(link)
	if err != nil {
		return ""
	}
	return spec.InfoHash.HexString()
}

func resultFromInfo(info *Info) *AddResult {
	playable := false
	for _, f := range info.Files {
		if f.Playable {
			playable = true
			break
		}
	}
	return &AddResult{
		Hash: info.Hash, Name: info.Name, Files: info.Files,
		Playable: playable, State: config.TaskRunning,
	}
}

// taskResult answers a repeated submission of an already-completed task from
// the ledger, without re-adding the torrent.
func taskResult(rec config.TaskRecord) *AddResult {
	files := make([]File, 0, len(rec.Files))
	playable := false
	for _, f := range rec.Files {
		files = append(files, File{Index: f.Index, Path: f.Path, SizeB: f.SizeB, Playable: f.Playable})
		if f.Playable {
			playable = true
		}
	}
	return &AddResult{
		Hash: rec.Hash, Name: rec.Name, Files: files, Playable: playable,
		State: config.TaskCompleted, CompletedAt: rec.CompletedAt,
	}
}

func toTaskFiles(files []File) []config.TaskFile {
	out := make([]config.TaskFile, 0, len(files))
	for _, f := range files {
		out = append(out, config.TaskFile{
			Index: f.Index, Path: f.Path, SizeB: f.SizeB, Playable: f.Playable,
		})
	}
	return out
}

func totalSize(files []File) int64 {
	var n int64
	for _, f := range files {
		n += f.SizeB
	}
	return n
}
