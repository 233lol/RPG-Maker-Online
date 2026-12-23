package main

import (
	"archive/zip"
	"database/sql"
	"errors"
)

type zipFileMeta struct {
	name string
	sha  string
}

func writeZipEntry(zw *zip.Writer, name string, data []byte) error {
	fw, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = fw.Write(data)
	return err
}

// blobDataBySHA reads one content-addressed save payload. Storing blobs by
// SHA-256 lets zip exports stream one file at a time without holding all save
// data in memory (and without holding a DB cursor across network writes).
func (s *Store) blobDataBySHA(sha string) ([]byte, error) {
	var data []byte
	err := s.rdb().QueryRow(`SELECT data FROM save_blobs WHERE sha256=?`, sha).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return data, err
}

// WriteActiveSavesZip streams all active save files for user/game into zw. Data
// is fetched per file so peak memory stays bounded by one save file.
func (s *Store) WriteActiveSavesZip(zw *zip.Writer, userID, gameID int64) (int, error) {
	rows, err := s.rdb().Query(`SELECT name,sha256 FROM save_files
		WHERE user_id=? AND game_id=? AND deleted_at IS NULL ORDER BY name`, userID, gameID)
	if err != nil {
		return 0, err
	}
	metas := []zipFileMeta{}
	for rows.Next() {
		var m zipFileMeta
		if err := rows.Scan(&m.name, &m.sha); err != nil {
			rows.Close()
			return 0, err
		}
		metas = append(metas, m)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	count := 0
	for _, m := range metas {
		data, err := s.blobDataBySHA(m.sha)
		if errors.Is(err, errNotFound) {
			err = s.rdb().QueryRow(`SELECT COALESCE(b.data,f.data) FROM save_files f
				LEFT JOIN save_blobs b ON b.sha256=f.sha256
				WHERE f.user_id=? AND f.game_id=? AND f.name=? AND f.sha256=? AND f.deleted_at IS NULL`,
				userID, gameID, m.name, m.sha).Scan(&data)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
		}
		if err != nil {
			return count, err
		}
		if err := writeZipEntry(zw, m.name, data); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

// WriteSnapshotZip streams all files of a snapshot into zw one file at a time.
func (s *Store) WriteSnapshotZip(zw *zip.Writer, snapshotID int64) (int, error) {
	rows, err := s.rdb().Query(`SELECT name,sha256 FROM save_snapshot_files
		WHERE snapshot_id=? ORDER BY name`, snapshotID)
	if err != nil {
		return 0, err
	}
	metas := []zipFileMeta{}
	for rows.Next() {
		var m zipFileMeta
		if err := rows.Scan(&m.name, &m.sha); err != nil {
			rows.Close()
			return 0, err
		}
		metas = append(metas, m)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	count := 0
	for _, m := range metas {
		data, err := s.blobDataBySHA(m.sha)
		if errors.Is(err, errNotFound) {
			err = s.rdb().QueryRow(`SELECT COALESCE(b.data,f.data) FROM save_snapshot_files f
				LEFT JOIN save_blobs b ON b.sha256=f.sha256
				WHERE f.snapshot_id=? AND f.name=? AND f.sha256=?`, snapshotID, m.name, m.sha).Scan(&data)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
		}
		if err != nil {
			return count, err
		}
		if err := writeZipEntry(zw, m.name, data); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}
