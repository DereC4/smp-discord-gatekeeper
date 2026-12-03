package main

import (
	"database/sql"
	"time"

	_ "modernc.org/sqlite"
)

// in go Uppercase means it's public, lowercase means it's private
type Link struct {
	DiscordID string
	MCUUID    string
	MCName    string
	Status    string
	AddedAt   string
}

type PendingDewhitelist struct {
	ID        int64
	DiscordID string
	MCUUID    string
	MCName    string
	Reason    string
	Attempts  int
	CreatedAt string
}

type Store struct {
	db *sql.DB
}

func OpenStore(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}

	schema := `
	CREATE TABLE IF NOT EXISTS links (
		discord_id TEXT PRIMARY KEY,
		mc_uuid    TEXT NOT NULL,
		mc_name    TEXT NOT NULL,
		status     TEXT NOT NULL,
		added_at   TEXT NOT NULL
	);
	CREATE TABLE IF NOT EXISTS pending_dewhitelists (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		discord_id TEXT NOT NULL UNIQUE,
		mc_uuid    TEXT NOT NULL,
		mc_name    TEXT NOT NULL,
		reason     TEXT NOT NULL,
		attempts   INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL
	);`

	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}

	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) UpsertLink(discordID, mcUUID, mcName string) error {
	_, err := s.db.Exec(`
		INSERT INTO links (discord_id, mc_uuid, mc_name, status, added_at)
		VALUES (?, ?, ?, 'active', ?)
		ON CONFLICT(discord_id) DO UPDATE SET
			mc_uuid  = excluded.mc_uuid,
			mc_name  = excluded.mc_name,
			status   = 'active',
			added_at = excluded.added_at
	`, discordID, mcUUID, mcName, time.Now().UTC().Format(time.RFC3339))
	return err
}

func (s *Store) GetActiveLinks() ([]Link, error) {
	rows, err := s.db.Query(`SELECT discord_id, mc_uuid, mc_name, status, added_at FROM links WHERE status = 'active'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var links []Link
	for rows.Next() {
		var l Link
		if err := rows.Scan(&l.DiscordID, &l.MCUUID, &l.MCName, &l.Status, &l.AddedAt); err != nil {
			return nil, err
		}
		links = append(links, l)
	}
	return links, rows.Err()
}

func (s *Store) MarkDewhitelisted(discordID string) error {
	_, err := s.db.Exec(`UPDATE links SET status = 'dewhitelisted' WHERE discord_id = ?`, discordID)
	return err
}

func (s *Store) EnqueueDewhitelist(discordID, mcUUID, mcName, reason string) error {
	_, err := s.db.Exec(`
		INSERT OR IGNORE INTO pending_dewhitelists (discord_id, mc_uuid, mc_name, reason, attempts, created_at)
		VALUES (?, ?, ?, ?, 0, ?)
	`, discordID, mcUUID, mcName, reason, time.Now().UTC().Format(time.RFC3339))
	return err
}

func (s *Store) GetPending() ([]PendingDewhitelist, error) {
	rows, err := s.db.Query(`SELECT id, discord_id, mc_uuid, mc_name, reason, attempts, created_at FROM pending_dewhitelists`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []PendingDewhitelist
	for rows.Next() {
		var p PendingDewhitelist
		if err := rows.Scan(&p.ID, &p.DiscordID, &p.MCUUID, &p.MCName, &p.Reason, &p.Attempts, &p.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func (s *Store) DeletePending(id int64) error {
	_, err := s.db.Exec(`DELETE FROM pending_dewhitelists WHERE id = ?`, id)
	return err
}

func (s *Store) IncrementAttempt(id int64) error {
	_, err := s.db.Exec(`UPDATE pending_dewhitelists SET attempts = attempts + 1 WHERE id = ?`, id)
	return err
}
