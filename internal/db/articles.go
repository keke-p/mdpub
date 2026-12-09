package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Article statuses.
const (
	StatusDraft     = "draft"
	StatusPublished = "published"
)

// Article is a Markdown document.
type Article struct {
	ID          int64
	Slug        string
	Title       string
	Description string
	Body        string
	Status      string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	PublishedAt time.Time // zero if never published
	// Unlisted keeps a published article out of the index and the feed.
	Unlisted bool
	// PasswordHash (Argon2id, "" = none) protects an unlisted article.
	PasswordHash string
}

// IsPublished reports whether the article can be reached at its URL
// (listed or unlisted).
func (a *Article) IsPublished() bool { return a.Status == StatusPublished }

// IsUnlisted reports whether the article is published but not listed.
func (a *Article) IsUnlisted() bool { return a.IsPublished() && a.Unlisted }

// IsListed reports whether the article appears in the index and the feed.
func (a *Article) IsListed() bool { return a.IsPublished() && !a.Unlisted }

// IsProtected reports whether reading the article requires its password.
func (a *Article) IsProtected() bool { return a.IsUnlisted() && a.PasswordHash != "" }

// HasPassword reports whether a password is stored (even if inactive).
func (a *Article) HasPassword() bool { return a.PasswordHash != "" }

// Visibility is the edit form's combined status value.
func (a *Article) Visibility() string {
	switch {
	case a.IsUnlisted():
		return VisibilityUnlisted
	case a.IsPublished():
		return StatusPublished
	}
	return StatusDraft
}

// VisibilityUnlisted is the edit form value for a published, unlisted article.
const VisibilityUnlisted = "unlisted"

const articleCols = `id, slug, title, description, body, status, created_at, updated_at, published_at, unlisted, password_hash`

type scanner interface{ Scan(...any) error }

func scanArticle(s scanner) (*Article, error) {
	var a Article
	var created, updated int64
	var published sql.NullInt64
	if err := s.Scan(&a.ID, &a.Slug, &a.Title, &a.Description, &a.Body, &a.Status, &created, &updated, &published, &a.Unlisted, &a.PasswordHash); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	a.CreatedAt = time.Unix(created, 0).UTC()
	a.UpdatedAt = time.Unix(updated, 0).UTC()
	if published.Valid {
		a.PublishedAt = time.Unix(published.Int64, 0).UTC()
	}
	return &a, nil
}

func nullTime(t time.Time) sql.NullInt64 {
	if t.IsZero() {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: t.Unix(), Valid: true}
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// GetArticle returns the article with the given id.
func (d *DB) GetArticle(ctx context.Context, id int64) (*Article, error) {
	return scanArticle(d.sql.QueryRowContext(ctx, `SELECT `+articleCols+` FROM articles WHERE id = ?`, id))
}

// GetArticleBySlug returns the article with the given slug.
func (d *DB) GetArticleBySlug(ctx context.Context, slug string) (*Article, error) {
	return scanArticle(d.sql.QueryRowContext(ctx, `SELECT `+articleCols+` FROM articles WHERE slug = ?`, slug))
}

func (d *DB) listArticles(ctx context.Context, query string, args ...any) ([]*Article, error) {
	rows, err := d.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Article
	for rows.Next() {
		a, err := scanArticle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListArticles returns every article, most recently updated first.
func (d *DB) ListArticles(ctx context.Context) ([]*Article, error) {
	return d.listArticles(ctx, `SELECT `+articleCols+` FROM articles ORDER BY updated_at DESC, id DESC`)
}

// ListPublished returns every published article, listed or not, newest first.
func (d *DB) ListPublished(ctx context.Context) ([]*Article, error) {
	return d.listArticles(ctx, `SELECT `+articleCols+` FROM articles WHERE status = 'published' ORDER BY published_at DESC, id DESC`)
}

// ListListed returns published, listed articles (index and feed), newest
// first. limit <= 0 means all.
func (d *DB) ListListed(ctx context.Context, limit int) ([]*Article, error) {
	q := `SELECT ` + articleCols + ` FROM articles WHERE status = 'published' AND unlisted = 0 ORDER BY published_at DESC, id DESC`
	if limit > 0 {
		return d.listArticles(ctx, q+` LIMIT ?`, limit)
	}
	return d.listArticles(ctx, q)
}

// CreateArticle inserts a new article. ID and timestamps are filled in.
func (d *DB) CreateArticle(ctx context.Context, a *Article) error {
	now := d.now().UTC().Truncate(time.Second)
	a.CreatedAt, a.UpdatedAt = now, now
	if a.IsPublished() && a.PublishedAt.IsZero() {
		a.PublishedAt = now
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO articles (slug, title, description, body, status, created_at, updated_at, published_at, unlisted, password_hash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.Slug, a.Title, a.Description, a.Body, a.Status, now.Unix(), now.Unix(), nullTime(a.PublishedAt), a.Unlisted, a.PasswordHash)
	if isUniqueViolation(err) {
		return ErrSlugTaken
	}
	if err != nil {
		return err
	}
	if a.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	// The new slug now belongs to this article; drop any redirect using it.
	if _, err := tx.ExecContext(ctx, `DELETE FROM redirects WHERE from_slug = ?`, a.Slug); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateArticle saves a. If the slug changed and the article had ever been
// published, a redirect from the old slug is recorded. It returns the
// previous state of the article.
func (d *DB) UpdateArticle(ctx context.Context, a *Article) (*Article, error) {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	prev, err := scanArticle(tx.QueryRowContext(ctx, `SELECT `+articleCols+` FROM articles WHERE id = ?`, a.ID))
	if err != nil {
		return nil, err
	}
	now := d.now().UTC().Truncate(time.Second)
	a.CreatedAt = prev.CreatedAt
	a.UpdatedAt = now
	a.PublishedAt = prev.PublishedAt
	if a.IsPublished() && a.PublishedAt.IsZero() {
		a.PublishedAt = now
	}
	_, err = tx.ExecContext(ctx, `UPDATE articles SET slug = ?, title = ?, description = ?, body = ?, status = ?, updated_at = ?, published_at = ?, unlisted = ?, password_hash = ? WHERE id = ?`,
		a.Slug, a.Title, a.Description, a.Body, a.Status, now.Unix(), nullTime(a.PublishedAt), a.Unlisted, a.PasswordHash, a.ID)
	if isUniqueViolation(err) {
		return nil, ErrSlugTaken
	}
	if err != nil {
		return nil, err
	}
	if prev.Slug != a.Slug {
		if _, err := tx.ExecContext(ctx, `DELETE FROM redirects WHERE from_slug = ?`, a.Slug); err != nil {
			return nil, err
		}
		if !prev.PublishedAt.IsZero() {
			if _, err := tx.ExecContext(ctx, `INSERT INTO redirects (from_slug, article_id, created_at) VALUES (?, ?, ?) ON CONFLICT (from_slug) DO UPDATE SET article_id = excluded.article_id`,
				prev.Slug, a.ID, now.Unix()); err != nil {
				return nil, err
			}
		}
	}
	return prev, tx.Commit()
}

// DeleteArticle removes the article (and, by cascade, its redirects).
func (d *DB) DeleteArticle(ctx context.Context, id int64) (*Article, error) {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	prev, err := scanArticle(tx.QueryRowContext(ctx, `SELECT `+articleCols+` FROM articles WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM articles WHERE id = ?`, id); err != nil {
		return nil, err
	}
	return prev, tx.Commit()
}

// ResolveRedirect returns the current slug of the published article that
// used to live at from. ErrNotFound if there is none.
func (d *DB) ResolveRedirect(ctx context.Context, from string) (string, error) {
	var slug string
	err := d.sql.QueryRowContext(ctx, `SELECT a.slug FROM redirects r JOIN articles a ON a.id = r.article_id WHERE r.from_slug = ? AND a.status = 'published'`, from).Scan(&slug)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return slug, err
}

// AllBodies returns the Markdown body of every article (drafts included).
func (d *DB) AllBodies(ctx context.Context) ([]string, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT body FROM articles`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var b string
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
