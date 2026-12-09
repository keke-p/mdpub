package db

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Image is an uploaded (processed) image stored as /_media/<Hash>.<Ext>.
type Image struct {
	Hash      string
	Ext       string
	Size      int64
	Width     int
	Height    int
	CreatedAt time.Time
}

// FileName returns "<hash>.<ext>".
func (i *Image) FileName() string { return i.Hash + "." + i.Ext }

// InsertImage records an image; it is a no-op if the hash already exists.
func (d *DB) InsertImage(ctx context.Context, img *Image) error {
	if img.CreatedAt.IsZero() {
		img.CreatedAt = d.now().UTC().Truncate(time.Second)
	}
	_, err := d.sql.ExecContext(ctx, `INSERT INTO images (hash, ext, size, width, height, created_at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (hash) DO NOTHING`,
		img.Hash, img.Ext, img.Size, img.Width, img.Height, img.CreatedAt.Unix())
	return err
}

// GetImage returns an image by hash.
func (d *DB) GetImage(ctx context.Context, hash string) (*Image, error) {
	var img Image
	var created int64
	err := d.sql.QueryRowContext(ctx, `SELECT hash, ext, size, width, height, created_at FROM images WHERE hash = ?`, hash).
		Scan(&img.Hash, &img.Ext, &img.Size, &img.Width, &img.Height, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	img.CreatedAt = time.Unix(created, 0).UTC()
	return &img, nil
}

// ListImages returns every image, newest first.
func (d *DB) ListImages(ctx context.Context) ([]*Image, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT hash, ext, size, width, height, created_at FROM images ORDER BY created_at DESC, hash`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Image
	for rows.Next() {
		var img Image
		var created int64
		if err := rows.Scan(&img.Hash, &img.Ext, &img.Size, &img.Width, &img.Height, &created); err != nil {
			return nil, err
		}
		img.CreatedAt = time.Unix(created, 0).UTC()
		out = append(out, &img)
	}
	return out, rows.Err()
}

// DeleteImage removes the image row.
func (d *DB) DeleteImage(ctx context.Context, hash string) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM images WHERE hash = ?`, hash)
	return err
}
