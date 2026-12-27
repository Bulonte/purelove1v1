package server

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

var userNamePattern = regexp.MustCompile(`^[\p{Han}\p{L}\p{N}_-]{1,32}$`)

type ArchiveStore struct {
	persistentMemory *ArchiveStore
	root             string
	memoryMu         sync.Mutex
	clock            Clock
}

type ArchiveConversation struct {
	ID        int64  `json:"id"`
	StartedMS int64  `json:"started_ms"`
	EndedMS   *int64 `json:"ended_ms"`
	Turns     int    `json:"turns"`
}

type ArchiveTurn struct {
	AtMS      int64   `json:"at_ms"`
	Kind      string  `json:"kind"`
	Text      string  `json:"text"`
	Line      *string `json:"line"`
	SampleID  string  `json:"sample_id,omitempty"`
	ImagePath string  `json:"image_path,omitempty"`
}

func OpenArchiveStore(root string) (*ArchiveStore, error) {
	if root == "" {
		root = "data"
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	return &ArchiveStore{root: root}, nil
}

func normalizeUserName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if strings.EqualFold(name, "yeah14") {
		return "yeah14", nil
	}
	if !userNamePattern.MatchString(name) {
		return "", fmt.Errorf("用户名需为 1–32 位中文、字母、数字、下划线或连字符")
	}
	return name, nil
}

func (a *ArchiveStore) openUser(name string) (*sql.DB, string, error) {
	name, err := normalizeUserName(name)
	if err != nil {
		return nil, "", err
	}
	dir := filepath.Join(a.root, "users", name)
	if err := os.MkdirAll(filepath.Join(dir, "conversations"), 0700); err != nil {
		return nil, "", err
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "archive.sqlite"))
	if err != nil {
		return nil, "", err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON;
CREATE TABLE IF NOT EXISTS conversations (
 id INTEGER PRIMARY KEY, started_ms INTEGER NOT NULL, ended_ms INTEGER
);
CREATE TABLE IF NOT EXISTS turns (
 id INTEGER PRIMARY KEY, conversation_id INTEGER NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
 turn_key TEXT NOT NULL, at_ms INTEGER NOT NULL, kind TEXT NOT NULL, user_text TEXT NOT NULL,
 reply TEXT, action TEXT NOT NULL, sample_id TEXT NOT NULL DEFAULT '', image_path TEXT,
 UNIQUE(conversation_id, turn_key)
);
CREATE INDEX IF NOT EXISTS turns_conversation_time ON turns(conversation_id, at_ms);
CREATE TABLE IF NOT EXISTS long_memories (
 id TEXT PRIMARY KEY, origin TEXT NOT NULL, detail TEXT NOT NULL, key TEXT,
 evidence TEXT NOT NULL DEFAULT '[]', last_at_ms INTEGER NOT NULL, count INTEGER NOT NULL DEFAULT 1
);`); err != nil {
		db.Close()
		return nil, "", err
	}
	return db, name, nil
}

func (a *ArchiveStore) clearLongMemories(name string) error {
	store := a.memoryStore()
	store.memoryMu.Lock()
	defer store.memoryMu.Unlock()
	db, _, err := store.openUser(name)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(`DELETE FROM long_memories`); err != nil {
		return err
	}
	_, err = db.Exec(`DELETE FROM long_memory_events`)
	return err
}

func (a *ArchiveStore) latestActivity(name string) (int64, error) {
	db, _, err := a.openUser(name)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var at sql.NullInt64
	err = db.QueryRow(`SELECT MAX(COALESCE(ended_ms,started_ms)) FROM conversations`).Scan(&at)
	if err != nil || !at.Valid {
		return 0, err
	}
	return at.Int64, nil
}

func (a *ArchiveStore) createConversation(name string, at int64) (int64, error) {
	db, _, err := a.openUser(name)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	res, err := db.Exec(`INSERT INTO conversations(started_ms) VALUES(?)`, at)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (a *ArchiveStore) saveTurn(s *Session, turn Turn, image []byte) error {
	db, name, err := a.openUser(s.UserName)
	if err != nil {
		return err
	}
	defer db.Close()
	var imagePath any
	var imageFile string
	if len(image) > 0 {
		dir := filepath.Join(a.root, "users", name, "conversations", fmt.Sprintf("%d", s.ArchiveID))
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		file := turn.ID + ".jpg"
		full := filepath.Join(dir, file)
		imageFile = full
		if err := os.WriteFile(full, image, 0600); err != nil {
			return err
		}
		imagePath = filepath.ToSlash(filepath.Join("conversations", fmt.Sprintf("%d", s.ArchiveID), file))
	}
	var reply any
	if turn.Line != nil {
		reply = *turn.Line
	}
	_, err = db.Exec(`INSERT INTO turns(conversation_id,turn_key,at_ms,kind,user_text,reply,action,sample_id,image_path)
VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(conversation_id,turn_key) DO NOTHING`, s.ArchiveID, turn.ID, turn.AtMS, turn.Kind, turn.Text, reply, actionFor(turn.Line), turn.SampleID, imagePath)
	if err != nil && imageFile != "" {
		_ = os.Remove(imageFile)
	}
	return err
}

func actionFor(line *string) string {
	if line == nil {
		return ActionSilent
	}
	return ActionSpeak
}

func (a *ArchiveStore) deleteConversation(name string, id int64) error {
	db, name, err := a.openUser(name)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM turns WHERE conversation_id=?`, id); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.Exec(`DELETE FROM conversations WHERE id=?`, id); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(a.root, "users", name, "conversations", fmt.Sprintf("%d", id)))
}

func (a *ArchiveStore) endConversation(name string, id, at int64) error {
	db, _, err := a.openUser(name)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`UPDATE conversations SET ended_ms=? WHERE id=?`, at, id)
	return err
}

func (a *ArchiveStore) dialogue(name string, id int64) ([]DialogEntry, error) {
	db, _, err := a.openUser(name)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT at_ms,user_text,reply FROM turns WHERE conversation_id=? ORDER BY at_ms,id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DialogEntry{}
	for rows.Next() {
		var at int64
		var user string
		var reply sql.NullString
		if err := rows.Scan(&at, &user, &reply); err != nil {
			return nil, err
		}
		if user != "" {
			out = append(out, DialogEntry{Speaker: "user", Text: user, AtMS: at})
		}
		if reply.Valid && reply.String != "" {
			out = append(out, DialogEntry{Speaker: "linyao", Text: reply.String, AtMS: at})
		}
	}
	return out, rows.Err()
}

type ArchiveUser struct {
	Username      string `json:"username"`
	Conversations int    `json:"conversations"`
	Turns         int    `json:"turns"`
	LastActiveMS  int64  `json:"last_active_ms"`
}

func (a *ArchiveStore) users() ([]ArchiveUser, error) {
	root := filepath.Join(a.root, "users")
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return []ArchiveUser{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]ArchiveUser, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name, err := normalizeUserName(entry.Name())
		if err != nil {
			continue
		}
		db, _, err := a.openUser(name)
		if err != nil {
			return nil, err
		}
		var item ArchiveUser
		item.Username = name
		err = db.QueryRow(`SELECT COUNT(*),COALESCE(SUM(turns_count),0),COALESCE(MAX(activity),0) FROM (SELECT c.id,COUNT(t.id) turns_count,MAX(COALESCE(c.ended_ms,c.started_ms),COALESCE(MAX(t.at_ms),c.started_ms)) activity FROM conversations c LEFT JOIN turns t ON t.conversation_id=c.id GROUP BY c.id)`).Scan(&item.Conversations, &item.Turns, &item.LastActiveMS)
		_ = db.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastActiveMS > out[j].LastActiveMS })
	return out, nil
}

func (a *ArchiveStore) deleteUser(name string) error {
	name, err := normalizeUserName(name)
	if err != nil {
		return err
	}
	if name == "yeah14" {
		return errors.New("cannot delete superuser")
	}
	return os.RemoveAll(filepath.Join(a.root, "users", name))
}

func (a *ArchiveStore) list(name string) ([]ArchiveConversation, error) {
	db, _, err := a.openUser(name)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT c.id,c.started_ms,c.ended_ms,COUNT(t.id) FROM conversations c
LEFT JOIN turns t ON t.conversation_id=c.id GROUP BY c.id ORDER BY c.started_ms DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ArchiveConversation{}
	for rows.Next() {
		var item ArchiveConversation
		var ended sql.NullInt64
		if err := rows.Scan(&item.ID, &item.StartedMS, &ended, &item.Turns); err != nil {
			return nil, err
		}
		if ended.Valid {
			item.EndedMS = &ended.Int64
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (a *ArchiveStore) history(name string, id int64) ([]ArchiveTurn, error) {
	db, _, err := a.openUser(name)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT t.at_ms,t.kind,t.user_text,t.reply,t.sample_id,t.image_path FROM turns t
JOIN conversations c ON c.id=t.conversation_id WHERE c.id=? ORDER BY t.at_ms,t.id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ArchiveTurn{}
	for rows.Next() {
		var t ArchiveTurn
		var reply, image sql.NullString
		if err := rows.Scan(&t.AtMS, &t.Kind, &t.Text, &reply, &t.SampleID, &image); err != nil {
			return nil, err
		}
		if reply.Valid {
			t.Line = &reply.String
		}
		if image.Valid {
			t.ImagePath = image.String
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (a *ArchiveStore) serveImage(w http.ResponseWriter, r *http.Request, name string, id int64, image string) {
	name, err := normalizeUserName(name)
	if err != nil || id <= 0 || path.Base(image) != image || !strings.HasSuffix(image, ".jpg") {
		http.NotFound(w, r)
		return
	}
	db, name, err := a.openUser(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer db.Close()
	var rel string
	err = db.QueryRow(`SELECT t.image_path FROM turns t WHERE t.conversation_id=? AND t.image_path=?`, id, filepath.ToSlash(filepath.Join("conversations", fmt.Sprintf("%d", id), image))).Scan(&rel)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "存储读取失败", http.StatusInternalServerError)
		return
	}
	full := filepath.Join(a.root, "users", name, filepath.FromSlash(rel))
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, full)
}

func (a *ArchiveStore) Close() error { return nil }
