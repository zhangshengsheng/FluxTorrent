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
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/jodacame/fluxtorrent/internal/config"
)

const taskTickInterval = 3 * time.Second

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
		if m.t.Info() == nil {
			continue
		}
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

		progress := 0.0
		if size > 0 {
			progress = float64(done) / float64(size)
			if progress > 1 {
				progress = 1
			}
		}
		completed := size > 0 && done >= size
		changed := completed || progress-rec.Progress >= 0.01 || rec.Name == "" || rec.SizeB != size
		if !changed {
			continue
		}
		rec.Progress = progress
		rec.SizeB = size
		if rec.Name == "" {
			rec.Name = m.t.Name()
		}
		rec.UpdatedAt = time.Now().Unix()
		if completed {
			rec.State = config.TaskCompleted
			rec.Progress = 1
			rec.CompletedAt = time.Now().Unix()
			// Stay pinned: a finished game is kept on disk (and keeps its session)
			// until the user deletes the record, so TSNX can install it later
			// without downloading a byte again.
			log.Printf("task: %s completed (%d bytes)", shortHash(rec.Hash), size)
		}
		_ = e.store.SaveTask(rec)
	}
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
