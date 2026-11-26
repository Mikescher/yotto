-- byte-level shape of the imported order file, kept so an unchanged order is exported as the same bytes
ALTER TABLE playlist_order ADD COLUMN src_bom INTEGER NOT NULL DEFAULT 0 CHECK (src_bom IN (0, 1));
-- first line terminator of the file
ALTER TABLE playlist_order ADD COLUMN src_eol TEXT NOT NULL DEFAULT 'lf' CHECK (src_eol IN ('lf', 'crlf', 'cr'));
-- 0 when the last line had no terminator
ALTER TABLE playlist_order ADD COLUMN src_final_eol INTEGER NOT NULL DEFAULT 1 CHECK (src_final_eol IN (0, 1));
