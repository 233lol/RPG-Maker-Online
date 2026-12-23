package main

import (
	"database/sql"
	"errors"
)

// StoredArchiveUploadSession is the persisted state of a resumable admin
// archive upload.
type StoredArchiveUploadSession struct {
	ID        string
	Filename  string
	Size      int64
	Received  int64
	SHA256    string
	CreatedAt int64
	UpdatedAt int64
}

func (s *Store) CreateArchiveUploadSession(sess StoredArchiveUploadSession) error {
	_, err := s.db.Exec(`INSERT INTO archive_upload_sessions(id,filename,size,received,sha256,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`,
		sess.ID, sess.Filename, sess.Size, sess.Received, sess.SHA256, sess.CreatedAt, sess.UpdatedAt)
	return err
}

func (s *Store) UpdateArchiveUploadSessionReceived(id string, received, ts int64) error {
	res, err := s.db.Exec(`UPDATE archive_upload_sessions SET received=?, updated_at=? WHERE id=?`, received, ts, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	return nil
}

func (s *Store) DeleteArchiveUploadSession(id string) error {
	_, err := s.db.Exec(`DELETE FROM archive_upload_sessions WHERE id=?`, id)
	return err
}

func (s *Store) GetArchiveUploadSession(id string) (StoredArchiveUploadSession, error) {
	var out StoredArchiveUploadSession
	err := s.rdb().QueryRow(`SELECT id,filename,size,received,sha256,created_at,updated_at FROM archive_upload_sessions WHERE id=?`, id).
		Scan(&out.ID, &out.Filename, &out.Size, &out.Received, &out.SHA256, &out.CreatedAt, &out.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return out, errNotFound
	}
	return out, err
}

func (s *Store) ListArchiveUploadSessions() ([]StoredArchiveUploadSession, error) {
	rows, err := s.rdb().Query(`SELECT id,filename,size,received,sha256,created_at,updated_at FROM archive_upload_sessions ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoredArchiveUploadSession
	for rows.Next() {
		var row StoredArchiveUploadSession
		if err := rows.Scan(&row.ID, &row.Filename, &row.Size, &row.Received, &row.SHA256, &row.CreatedAt, &row.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
