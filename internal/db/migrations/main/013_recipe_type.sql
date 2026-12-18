-- Recipe type for specialized behavior (NULL = normal, 'cloud_build', 'github_action', etc.)
ALTER TABLE recipe ADD COLUMN type TEXT;
