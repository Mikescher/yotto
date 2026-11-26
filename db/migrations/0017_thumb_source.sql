-- source of the generated thumbnail (models.ThumbSig): 'f' without sidecar image, else extension, size and mtime of
-- the sidecar; part of the thumbnail cache variant. NULL while a known sidecar was not scanned with this column yet.
ALTER TABLE videos ADD COLUMN thumb_sig TEXT NULL;

UPDATE videos SET thumb_sig = 'f' WHERE thumb_path IS NULL;

-- the next scan parses videos with a sidecar again and records its signature
UPDATE videos SET scan_sig = '' WHERE thumb_path IS NOT NULL;

-- thumbnail variants were 's'/'m' without source; the reconcile queued below deletes their files
INSERT INTO settings (key, value, updated_at)
SELECT 'cache.old_layout_cleanup', '1', CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
WHERE EXISTS (SELECT 1 FROM cache_entries WHERE kind = 'thumb')
ON CONFLICT (key) DO NOTHING;

DELETE FROM cache_entries WHERE kind = 'thumb';
