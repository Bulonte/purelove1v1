package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
)

// Long-term memory persistence for §4.1/§4.2. Uses an independent table and
// generation guard so existing chat archives and legacy rows are never migrated
// or deleted, while new writes are idempotent and clear-safe under concurrency.

const longMemoryEventsSchema = `
CREATE TABLE IF NOT EXISTS long_memory_generation (
 id INTEGER PRIMARY KEY CHECK (id = 1),
 generation TEXT NOT NULL,
 cleared_at_ms INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS long_memory_events (
 event_id TEXT PRIMARY KEY,
 user_name TEXT NOT NULL,
 origin TEXT NOT NULL,
 detail TEXT NOT NULL,
 memory_key TEXT,
 evidence TEXT NOT NULL DEFAULT '[]',
 created_ms INTEGER NOT NULL,
 last_at_ms INTEGER NOT NULL,
 count INTEGER NOT NULL DEFAULT 1,
 source_ref TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS long_memory_events_user_time ON long_memory_events(user_name, last_at_ms DESC);
`

var errStaleGeneration = errors.New("stale memory generation")

func (a *ArchiveStore) ensureLongMemoryEvents(tx *sql.Tx) error {
	_, err := tx.Exec(longMemoryEventsSchema)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`CREATE TABLE IF NOT EXISTS long_memories (id TEXT PRIMARY KEY, origin TEXT NOT NULL, detail TEXT NOT NULL, key TEXT, evidence TEXT NOT NULL DEFAULT '[]', last_at_ms INTEGER NOT NULL, count INTEGER NOT NULL DEFAULT 1)`)
	return err
}

func (a *ArchiveStore) readGeneration(tx *sql.Tx) (memoryGeneration, error) {
	var raw string
	err := tx.QueryRow(`SELECT generation FROM long_memory_generation WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return memoryGeneration{}, nil
	}
	if err != nil {
		return memoryGeneration{}, err
	}
	return parseGeneration(raw), nil
}

// memoryGeneration returns the persisted clear generation for a user.
func (a *ArchiveStore) memoryGeneration(name string) (memoryGeneration, error) {
	store := a.memoryStore()
	store.memoryMu.Lock()
	defer store.memoryMu.Unlock()
	db, _, err := store.openUser(name)
	if err != nil {
		return memoryGeneration{}, err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return memoryGeneration{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := a.ensureLongMemoryEvents(tx); err != nil {
		return memoryGeneration{}, err
	}
	return a.readGeneration(tx)
}

// CommitMemoryEvents atomically verifies the caller's generation, inserts only
// new event IDs, enforces per-user capacity, and returns the resulting rows.
// A clear that happened after the caller's snapshot aborts with errStaleGeneration.
func (a *ArchiveStore) CommitMemoryEvents(name string, gen memoryGeneration, events []MemoryEvent, atMS int64) ([]LongRecord, memoryGeneration, error) {
	store := a.memoryStore()
	store.memoryMu.Lock()
	defer store.memoryMu.Unlock()
	db, _, err := store.openUser(name)
	if err != nil {
		return nil, gen, err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return nil, gen, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := a.ensureLongMemoryEvents(tx); err != nil {
		return nil, gen, err
	}
	current, err := a.readGeneration(tx)
	if err != nil {
		return nil, gen, err
	}
	if current.after(gen) {
		return nil, current, errStaleGeneration
	}
	for _, e := range events {
		if e.EventID == "" || e.Detail == "" || !isAdmissibleEvent(e) {
			continue
		}
		evidence, err := json.Marshal(nonNilStrings(e.Evidence))
		if err != nil {
			return nil, current, err
		}
		var key any
		if e.Key != nil {
			key = *e.Key
		}
		created := e.AtMS
		if created <= 0 {
			created = atMS
		}
		if _, err := tx.Exec(`INSERT INTO long_memory_events
(event_id,user_name,origin,detail,memory_key,evidence,created_ms,last_at_ms,count,source_ref)
VALUES(?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(event_id) DO NOTHING`,
			e.EventID, name, e.Origin, e.Detail, key, string(evidence), created, created, 1, e.SourceRef); err != nil {
			return nil, current, err
		}
	}
	if limit := longMemoryLimit(name); limit >= 0 {
		if _, err := tx.Exec(`DELETE FROM long_memory_events
WHERE user_name=? AND event_id NOT IN (
 SELECT event_id FROM long_memory_events WHERE user_name=? ORDER BY last_at_ms DESC LIMIT ?
)`, name, name, limit); err != nil {
			return nil, current, err
		}
	}
	rows, err := tx.Query(`SELECT event_id,origin,detail,memory_key,evidence,created_ms,last_at_ms,count,source_ref
FROM long_memory_events WHERE user_name=? ORDER BY last_at_ms DESC`, name)
	if err != nil {
		return nil, current, err
	}
	out := make([]LongRecord, 0, MaxLongMemories+8)
	for rows.Next() {
		var r LongRecord
		var key sql.NullString
		var evidence string
		if err := rows.Scan(&r.EventID, &r.Origin, &r.Detail, &key, &evidence, &r.CreatedMS, &r.LastAtMS, &r.Count, &r.SourceRef); err != nil {
			rows.Close()
			return nil, current, err
		}
		if key.Valid {
			r.Key = &key.String
		}
		if err := json.Unmarshal([]byte(evidence), &r.Evidence); err != nil {
			rows.Close()
			return nil, current, err
		}
		r.ID = r.EventID
		r.LongTerm = true
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, current, err
	}
	rows.Close()
	if err := tx.Commit(); err != nil {
		return nil, current, err
	}
	return out, current, nil
}

func isAdmissibleEvent(e MemoryEvent) bool {
	if e.Origin != OriginSeen && e.Origin != OriginSaid && e.Origin != OriginShared {
		return false
	}
	if len(e.Evidence) == 0 {
		return false
	}
	if e.Origin == OriginSeen && (e.Key == nil || *e.Key == "" || e.Kind != MemoryEventSeen) {
		return false
	}
	if e.Origin == OriginSaid && !ExplicitPreference(e.Detail) {
		return false
	}
	if e.Origin == OriginShared && isTransientText(e.Detail) {
		return false
	}
	if containsDisallowedRequest(e.Detail) || isSafetySensitive(e.Detail) {
		return false
	}
	return true
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// ClearLongMemoriesWithGeneration bumps the persisted generation and removes
// both legacy and event-backed long-term rows for one user in one transaction.
func (a *ArchiveStore) ClearLongMemoriesWithGeneration(name string, atMS int64) (memoryGeneration, error) {
	store := a.memoryStore()
	store.memoryMu.Lock()
	defer store.memoryMu.Unlock()
	db, _, err := store.openUser(name)
	if err != nil {
		return memoryGeneration{}, err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return memoryGeneration{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := a.ensureLongMemoryEvents(tx); err != nil {
		return memoryGeneration{}, err
	}
	current, err := a.readGeneration(tx)
	if err != nil {
		return memoryGeneration{}, err
	}
	next := newMemoryGeneration(atMS, current.seq+1)
	if !next.after(current) {
		next = memoryGeneration{seq: current.seq + 1}
	}
	if _, err := tx.Exec(`INSERT INTO long_memory_generation(id,generation,cleared_at_ms) VALUES(1,?,?)
ON CONFLICT(id) DO UPDATE SET generation=excluded.generation,cleared_at_ms=excluded.cleared_at_ms`,
		next.string(), atMS); err != nil {
		return memoryGeneration{}, err
	}
	for _, table := range []string{"long_memories", "long_memory_events"} {
		if _, err := tx.Exec(fmt.Sprintf(`DELETE FROM %s`, table)); err != nil {
			return memoryGeneration{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return memoryGeneration{}, err
	}
	return next, nil
}

// long_memories table for schema/retention compatibility tests. Production turn
// commits use CommitMemoryEvents instead.
func (a *ArchiveStore) saveLongMemories(name string, memories []Memory) error {
	store := a.memoryStore()
	store.memoryMu.Lock()
	defer store.memoryMu.Unlock()
	db, _, err := store.openUser(name)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	for _, m := range memories {
		if !m.LongTerm || m.Detail == "" {
			continue
		}
		evidence, _ := json.Marshal(nonNilStrings(m.Evidence))
		var key any
		if m.Key != nil {
			key = *m.Key
		}
		if _, err := tx.Exec(`INSERT INTO long_memories(id,origin,detail,key,evidence,last_at_ms,count) VALUES(?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET detail=excluded.detail,key=excluded.key,evidence=excluded.evidence,last_at_ms=MAX(long_memories.last_at_ms,excluded.last_at_ms),count=MAX(long_memories.count,excluded.count)`,
			m.ID, m.Origin, m.Detail, key, string(evidence), m.LastAtMS, m.Count); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if limit := longMemoryLimit(name); limit >= 0 {
		if _, err := tx.Exec(`DELETE FROM long_memories WHERE id NOT IN (SELECT id FROM long_memories ORDER BY last_at_ms DESC LIMIT ?)`, limit); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (a *ArchiveStore) nowMS() int64 {
	if a.clock != nil {
		return a.clock().UnixMilli()
	}
	return time.Now().UnixMilli()
}

// loadLongRecords reads both event-backed and legacy rows in one transaction
// and returns the current clear generation, so sessions, HTTP views and prompt
// recall share the same authorization snapshot.
func (a *ArchiveStore) loadLongRecords(name string, nowMS int64) ([]LongRecord, memoryGeneration, error) {
	store := a.memoryStore()
	store.memoryMu.Lock()
	defer store.memoryMu.Unlock()
	db, _, err := store.openUser(name)
	if err != nil {
		return nil, memoryGeneration{}, err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return nil, memoryGeneration{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := a.ensureLongMemoryEvents(tx); err != nil {
		return nil, memoryGeneration{}, err
	}
	gen, err := a.readGeneration(tx)
	if err != nil {
		return nil, gen, err
	}
	if days := memoryRetentionDays(name); days > 0 {
		cutoff := nowMS - int64(days)*86400000
		if _, err := tx.Exec(`DELETE FROM long_memory_events WHERE last_at_ms < ?`, cutoff); err != nil {
			return nil, gen, err
		}
		if _, err := tx.Exec(`DELETE FROM long_memories WHERE last_at_ms < ?`, cutoff); err != nil {
			return nil, gen, err
		}
	}
	limit := longMemoryLimit(name)
	if limit < 0 {
		limit = MaxLongMemories * 4
	}
	rows, err := tx.Query(`SELECT event_id,origin,detail,memory_key,evidence,created_ms,last_at_ms,count,source_ref
FROM long_memory_events WHERE user_name=? ORDER BY last_at_ms DESC LIMIT ?`, name, limit)
	if err != nil {
		return nil, gen, err
	}
	out := make([]LongRecord, 0, limit)
	for rows.Next() {
		var r LongRecord
		var key sql.NullString
		var evidence string
		if err := rows.Scan(&r.EventID, &r.Origin, &r.Detail, &key, &evidence, &r.CreatedMS, &r.LastAtMS, &r.Count, &r.SourceRef); err != nil {
			rows.Close()
			return nil, gen, err
		}
		if key.Valid {
			r.Key = &key.String
		}
		if err := json.Unmarshal([]byte(evidence), &r.Evidence); err != nil {
			rows.Close()
			return nil, gen, err
		}
		r.ID = r.EventID
		r.LongTerm = true
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, gen, err
	}
	rows.Close()
	// Legacy rows remain readable without migration or deletion.
	legacyRows, err := tx.Query(`SELECT id,origin,detail,key,evidence,last_at_ms,count FROM long_memories ORDER BY last_at_ms DESC LIMIT ?`, limit)
	if err != nil {
		return nil, gen, err
	}
	for legacyRows.Next() {
		var r LongRecord
		var key sql.NullString
		var evidence string
		if err := legacyRows.Scan(&r.ID, &r.Origin, &r.Detail, &key, &evidence, &r.LastAtMS, &r.Count); err != nil {
			legacyRows.Close()
			return nil, gen, err
		}
		if key.Valid {
			r.Key = &key.String
		}
		if err := json.Unmarshal([]byte(evidence), &r.Evidence); err != nil {
			legacyRows.Close()
			return nil, gen, err
		}
		r.CreatedMS = r.LastAtMS
		r.LongTerm = true
		out = append(out, r)
	}
	if err := legacyRows.Err(); err != nil {
		legacyRows.Close()
		return nil, gen, err
	}
	legacyRows.Close()
	if err := tx.Commit(); err != nil {
		return nil, gen, err
	}
	return out, gen, nil
}

// loadLongMemories presents both event-backed and legacy rows as Memory views.
func (a *ArchiveStore) loadLongMemories(name string, nowMS int64) ([]Memory, error) {
	records, _, err := a.loadLongRecords(name, nowMS)
	if err != nil {
		return nil, err
	}
	out := make([]Memory, 0, len(records))
	for _, r := range records {
		out = append(out, r.ToMemory())
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].LastAtMS > out[j].LastAtMS })
	if limit := longMemoryLimit(name); limit >= 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
