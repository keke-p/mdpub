-- Unlisted ("非公開") articles: published (reachable by URL) but left out of
-- the index and the feed, optionally behind a per-article password.
-- Only meaningful when status = 'published'.
ALTER TABLE articles ADD COLUMN unlisted INTEGER NOT NULL DEFAULT 0 CHECK (unlisted IN (0, 1));
-- Argon2id PHC string; '' = no password. Kept while the article is listed or
-- a draft so that switching back to unlisted restores the protection.
ALTER TABLE articles ADD COLUMN password_hash TEXT NOT NULL DEFAULT '';
