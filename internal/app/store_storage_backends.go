package app

import (
	"database/sql"
	"errors"
)

// StorageBackendRecord is the raw persisted storage backend row. ConfigJSON
// may contain encrypted secrets; the App layer decrypts it for runtime use.
type StorageBackendRecord struct {
	ID         int64
	Name       string
	Kind       string
	Enabled    bool
	ConfigJSON string
	CreatedAt  int64
	UpdatedAt  int64
}

func scanStorageBackend(sc interface{ Scan(...any) error }) (StorageBackendRecord, error) {
	var rec StorageBackendRecord
	var enabled int
	err := sc.Scan(&rec.ID, &rec.Name, &rec.Kind, &enabled, &rec.ConfigJSON, &rec.CreatedAt, &rec.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return rec, errNotFound
	}
	if err != nil {
		return rec, err
	}
	rec.Enabled = enabled != 0
	rec.Kind = normalizeStorageBackendKind(rec.Kind)
	return rec, nil
}

const storageBackendCols = `id,name,kind,enabled,config,created_at,updated_at`

func (s *Store) ListStorageBackends() ([]StorageBackendRecord, error) {
	rows, err := s.rdb().Query(`SELECT ` + storageBackendCols + ` FROM storage_backends ORDER BY LOWER(name), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StorageBackendRecord{}
	for rows.Next() {
		rec, err := scanStorageBackend(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *Store) GetStorageBackend(id int64) (StorageBackendRecord, error) {
	return scanStorageBackend(s.rdb().QueryRow(`SELECT `+storageBackendCols+` FROM storage_backends WHERE id=?`, id))
}

func (s *Store) CreateStorageBackend(name, kind string, enabled bool, configJSON string) (StorageBackendRecord, error) {
	ts := now()
	rec := StorageBackendRecord{
		Name: name, Kind: normalizeStorageBackendKind(kind), Enabled: enabled,
		ConfigJSON: configJSON, CreatedAt: ts, UpdatedAt: ts,
	}
	err := s.db.QueryRow(`INSERT INTO storage_backends(name,kind,enabled,config,created_at,updated_at)
		VALUES(?,?,?,?,?,?) RETURNING id`, rec.Name, rec.Kind, boolInt(rec.Enabled), rec.ConfigJSON, ts, ts).Scan(&rec.ID)
	if err != nil {
		return StorageBackendRecord{}, err
	}
	return rec, nil
}

func (s *Store) UpdateStorageBackend(id int64, name, kind string, enabled bool, configJSON string) error {
	res, err := s.db.Exec(`UPDATE storage_backends SET name=?, kind=?, enabled=?, config=?, updated_at=? WHERE id=?`,
		name, normalizeStorageBackendKind(kind), boolInt(enabled), configJSON, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	return nil
}

func (s *Store) DeleteStorageBackend(id int64) error {
	res, err := s.db.Exec(`DELETE FROM storage_backends WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	return nil
}

func (s *Store) GameBackendInUse(id int64) (int, error) {
	var n int
	err := s.rdb().QueryRow(`SELECT COUNT(*) FROM games WHERE storage_backend_id=?`, id).Scan(&n)
	return n, err
}
