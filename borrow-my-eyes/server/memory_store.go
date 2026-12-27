package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Keep demo conversations and images separate from persistent memories.
func OpenDemoArchiveStore(dir, root string) (*ArchiveStore, error) {
	a, err := OpenArchiveStore(dir)
	if err != nil {
		return nil, err
	}
	a.persistentMemory, err = OpenArchiveStore(root)
	return a, err
}

func (a *ArchiveStore) memoryStore() *ArchiveStore {
	if a.persistentMemory != nil {
		return a.persistentMemory
	}
	return a
}

func longMemoryLimit(name string) int {
	if strings.EqualFold(strings.TrimSpace(name), "yeah14") {
		return -1
	}
	return MaxLongMemories
}

func memoryRetentionDays(name string) int {
	if longMemoryLimit(name) < 0 {
		return 0
	}
	return 180
}

// Include returning users without exposing their local chat archives to a tunnel.
func (a *ArchiveStore) appendMemoryUsers(users []ArchiveUser, now int64) ([]ArchiveUser, error) {
	if a.persistentMemory == nil {
		return users, nil
	}
	seen := make(map[string]bool)
	for _, u := range users {
		seen[u.Username] = true
	}
	entries, err := os.ReadDir(filepath.Join(a.persistentMemory.root, "users"))
	if errors.Is(err, os.ErrNotExist) {
		return users, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		name, err := normalizeUserName(entry.Name())
		if err != nil || !entry.IsDir() || seen[name] {
			continue
		}
		items, err := a.loadLongMemories(name, now)
		if err != nil {
			return nil, err
		}
		if len(items) > 0 {
			users = append(users, ArchiveUser{Username: name, LastActiveMS: items[0].LastAtMS})
		}
	}
	return users, nil
}
