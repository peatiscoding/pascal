-- External ID for deduplication/upsert by recipe (e.g. Cloud Build UUID)
ALTER TABLE record ADD COLUMN ext_id TEXT;
CREATE UNIQUE INDEX idx_record_recipe_ext_id ON record(r, ext_id) WHERE ext_id IS NOT NULL;
