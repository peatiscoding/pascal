package db

import (
	"database/sql"
	"fmt"
	"strings"
)

type Record struct {
	ID      []byte  `json:"id"`
	Title   string  `json:"tl"`
	Detail  *string `json:"dt,omitempty"`
	Status  int     `json:"st"`
	Created string  `json:"ct"`
	Recipe  *string `json:"r,omitempty"`
	ExtID   *string `json:"ext_id,omitempty"`
	DoneAt  *string `json:"da,omitempty"`
}

type RecordValue struct {
	Key           string  `json:"k"`
	Value         float64 `json:"v"`
	DecimalPlaces int     `json:"dp"`
}

type RecordTag struct {
	Tag       string  `json:"t"`
	ScopePath *string `json:"sp,omitempty"`
}

type RecordFull struct {
	Record
	Tags       []string      `json:"tags"`
	Values     []RecordValue `json:"values"`
	ScopePaths []string      `json:"scope_paths,omitempty"`
	TagInfo    []RecordTag   `json:"tag_info,omitempty"`
}

// InsertRecord inserts a record with tags and values.
// Enforces tag exclusivity: only one child tag per parent group.
// Computes scope_path for each scoped tag.
func InsertRecord(db *sql.DB, r *RecordFull) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.Exec(
		`INSERT INTO record (id, tl, dt, st, r, ext_id) VALUES (?, ?, ?, ?, ?, ?)`,
		r.ID, r.Title, r.Detail, r.Status, r.Recipe, r.ExtID,
	)
	if err != nil {
		return fmt.Errorf("insert record: %w", err)
	}

	if err := insertTagsExclusive(tx, r.ID, r.Tags); err != nil {
		return err
	}

	for _, v := range r.Values {
		if _, err := tx.Exec(`INSERT INTO record_values (id, k, v) VALUES (?, ?, ?)`, r.ID, v.Key, v.Value); err != nil {
			return fmt.Errorf("insert value %s: %w", v.Key, err)
		}
	}

	// Initial status log
	if _, err := tx.Exec(`INSERT INTO record_log (id, sst) VALUES (?, ?)`, r.ID, r.Status); err != nil {
		return fmt.Errorf("insert log: %w", err)
	}

	return tx.Commit()
}

// UpsertRecord inserts or updates a record by (recipe, ext_id).
// If a record with matching recipe+ext_id exists, updates title/detail/status.
// Returns the record ID and whether it was created (true) or updated (false).
func UpsertRecord(db *sql.DB, r *RecordFull) ([]byte, bool, error) {
	if r.Recipe == nil || r.ExtID == nil {
		return nil, false, fmt.Errorf("recipe and ext_id required for upsert")
	}

	tx, err := db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	// Check for existing record
	var existingID []byte
	err = tx.QueryRow(`SELECT id FROM record WHERE r=? AND ext_id=?`, r.Recipe, r.ExtID).Scan(&existingID)

	if err == sql.ErrNoRows {
		// Insert new record
		_, err = tx.Exec(
			`INSERT INTO record (id, tl, dt, st, r, ext_id) VALUES (?, ?, ?, ?, ?, ?)`,
			r.ID, r.Title, r.Detail, r.Status, r.Recipe, r.ExtID,
		)
		if err != nil {
			return nil, false, fmt.Errorf("insert record: %w", err)
		}

		if err := insertTagsExclusive(tx, r.ID, r.Tags); err != nil {
			return nil, false, err
		}

		for _, v := range r.Values {
			if _, err := tx.Exec(`INSERT INTO record_values (id, k, v) VALUES (?, ?, ?)`, r.ID, v.Key, v.Value); err != nil {
				return nil, false, fmt.Errorf("insert value %s: %w", v.Key, err)
			}
		}

		if _, err := tx.Exec(`INSERT INTO record_log (id, sst) VALUES (?, ?)`, r.ID, r.Status); err != nil {
			return nil, false, fmt.Errorf("insert log: %w", err)
		}

		return r.ID, true, tx.Commit()
	} else if err != nil {
		return nil, false, fmt.Errorf("lookup existing: %w", err)
	}

	// Update existing record
	_, err = tx.Exec(`UPDATE record SET tl=?, dt=?, st=? WHERE id=?`, r.Title, r.Detail, r.Status, existingID)
	if err != nil {
		return nil, false, fmt.Errorf("update record: %w", err)
	}

	// Update values: delete + re-insert
	if len(r.Values) > 0 {
		if _, err := tx.Exec(`DELETE FROM record_values WHERE id=?`, existingID); err != nil {
			return nil, false, fmt.Errorf("clear values: %w", err)
		}
		for _, v := range r.Values {
			if _, err := tx.Exec(`INSERT INTO record_values (id, k, v) VALUES (?, ?, ?)`, existingID, v.Key, v.Value); err != nil {
				return nil, false, fmt.Errorf("insert value %s: %w", v.Key, err)
			}
		}
	}

	// Log status change
	if _, err := tx.Exec(`INSERT INTO record_log (id, sst) VALUES (?, ?)`, existingID, r.Status); err != nil {
		return nil, false, fmt.Errorf("insert log: %w", err)
	}

	return existingID, false, tx.Commit()
}

// BuildScopePath walks scope.parent_id chain to build materialized path.
func BuildScopePath(tx *sql.Tx, scopeID int) (string, error) {
	var parts []string
	current := scopeID
	for {
		var name string
		var parentID sql.NullInt64
		err := tx.QueryRow("SELECT name, parent_id FROM scope WHERE id=?", current).Scan(&name, &parentID)
		if err != nil {
			return "", fmt.Errorf("scope %d: %w", current, err)
		}
		parts = append([]string{name}, parts...)
		if !parentID.Valid {
			break
		}
		current = int(parentID.Int64)
	}
	return strings.Join(parts, "|"), nil
}

// insertTagsExclusive inserts tags enforcing: max one tag per scope group.
// Computes scope_path for scoped tags.
// Tags may use scope:tag format — if tag doesn't exist it is auto-created
// (with scope FK when scope name is provided and exists).
func insertTagsExclusive(tx *sql.Tx, recordID []byte, tags []string) error {
	scopeSeen := map[int]string{} // scope_id -> tag already used
	for _, raw := range tags {
		// Parse optional scope:tag format
		scopeHint := ""
		tagName := raw
		if idx := strings.Index(raw, ":"); idx >= 0 {
			scopeHint = raw[:idx]
			tagName = raw[idx+1:]
		}

		var scopeID sql.NullInt64
		err := tx.QueryRow(`SELECT s FROM tag WHERE t=?`, tagName).Scan(&scopeID)
		if err == sql.ErrNoRows {
			// Auto-create tag in same transaction
			var sPtr *int64
			if scopeHint != "" {
				var sid int64
				if err := tx.QueryRow(`SELECT id FROM scope WHERE name=?`, scopeHint).Scan(&sid); err == nil {
					sPtr = &sid
				}
				// If scope not found, create tag without scope
			}
			if _, err := tx.Exec(`INSERT INTO tag (t, s, d) VALUES (?, ?, '')`, tagName, sPtr); err != nil {
				return fmt.Errorf("create tag %s: %w", tagName, err)
			}
			if sPtr != nil {
				scopeID = sql.NullInt64{Int64: *sPtr, Valid: true}
			}
		} else if err != nil {
			return fmt.Errorf("lookup tag %s: %w", tagName, err)
		}

		var scopePath *string
		if scopeID.Valid {
			sid := int(scopeID.Int64)
			if existing, ok := scopeSeen[sid]; ok {
				return fmt.Errorf("tag conflict: '%s' and '%s' share scope (only one per scope allowed)", existing, tagName)
			}
			scopeSeen[sid] = tagName
			path, err := BuildScopePath(tx, sid)
			if err != nil {
				return fmt.Errorf("build scope path for tag %s: %w", tagName, err)
			}
			scopePath = &path
		}

		if _, err := tx.Exec(`INSERT INTO record_tags (record_id, tag, scope_path) VALUES (?, ?, ?)`, recordID, tagName, scopePath); err != nil {
			return fmt.Errorf("insert tag %s: %w", tagName, err)
		}
	}
	return nil
}

func UpdateRecord(d *sql.DB, id []byte, title string, detail *string, status int, recipe *string, tags []string, values []RecordValue) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`UPDATE record SET tl=?, dt=?, st=?, r=? WHERE id=?`, title, detail, status, recipe, id)
	if err != nil {
		return fmt.Errorf("update record: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("record not found")
	}

	// Re-insert tags (cascade not available on junction, delete manually)
	if _, err := tx.Exec(`DELETE FROM record_tags WHERE record_id=?`, id); err != nil {
		return fmt.Errorf("clear tags: %w", err)
	}
	if err := insertTagsExclusive(tx, id, tags); err != nil {
		return err
	}

	// Re-insert values
	if _, err := tx.Exec(`DELETE FROM record_values WHERE id=?`, id); err != nil {
		return fmt.Errorf("clear values: %w", err)
	}
	for _, v := range values {
		if _, err := tx.Exec(`INSERT INTO record_values (id, k, v) VALUES (?, ?, ?)`, id, v.Key, v.Value); err != nil {
			return fmt.Errorf("insert value %s: %w", v.Key, err)
		}
	}

	// Log status change
	if _, err := tx.Exec(`INSERT INTO record_log (id, sst) VALUES (?, ?)`, id, status); err != nil {
		return fmt.Errorf("insert log: %w", err)
	}

	return tx.Commit()
}

func UpdateRecordStatus(db *sql.DB, id []byte, status int, info string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`UPDATE record SET st=? WHERE id=?`, status, id)
	if err != nil {
		return fmt.Errorf("update status: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("record not found")
	}

	if _, err := tx.Exec(`INSERT INTO record_log (id, sst, inf) VALUES (?, ?, ?)`, id, status, info); err != nil {
		return fmt.Errorf("insert log: %w", err)
	}

	return tx.Commit()
}

func GetRecord(db *sql.DB, id []byte) (*RecordFull, error) {
	r := &RecordFull{}
	err := db.QueryRow(
		`SELECT id, tl, dt, st, ct, r, ext_id, (SELECT MAX(at) FROM record_log rl WHERE rl.id=record.id AND rl.sst=3) FROM record WHERE id=?`, id,
	).Scan(&r.ID, &r.Title, &r.Detail, &r.Status, &r.Created, &r.Recipe, &r.ExtID, &r.DoneAt)
	if err != nil {
		return nil, err
	}
	return hydrateRecord(db, r)
}

type RecordFilter struct {
	Scope  *string
	Status *int
	Tag    *string
	Recipe *string
	From   *string
	To     *string
	Limit  int
	Offset int
}

func ListRecords(db *sql.DB, f RecordFilter) ([]RecordFull, error) {
	query := `SELECT DISTINCT r.id, r.tl, r.dt, r.st, r.ct, r.r, r.ext_id, (SELECT MAX(at) FROM record_log rl WHERE rl.id=r.id AND rl.sst=3) FROM record r`
	var args []any
	var where []string
	var joins []string

	if f.Tag != nil {
		joins = append(joins, `JOIN record_tags rt ON r.id = rt.record_id`)
		where = append(where, "rt.tag = ?")
		args = append(args, *f.Tag)
	}
	if f.Scope != nil {
		if f.Tag == nil {
			joins = append(joins, `JOIN record_tags rt_sc ON r.id = rt_sc.record_id`)
			where = append(where, "rt_sc.scope_path LIKE ?")
		} else {
			where = append(where, "rt.scope_path LIKE ?")
		}
		args = append(args, *f.Scope+"%")
	}
	if f.Recipe != nil {
		where = append(where, "r.r = ?")
		args = append(args, *f.Recipe)
	}
	if f.Status != nil {
		where = append(where, "r.st = ?")
		args = append(args, *f.Status)
	}
	if f.From != nil {
		where = append(where, "r.ct >= ?")
		args = append(args, *f.From)
	}
	if f.To != nil {
		where = append(where, "r.ct <= ?")
		args = append(args, *f.To)
	}
	// Default: hide done records older than 7 days (skip when filtering by tag to show all usage)
	if f.Status == nil && f.Tag == nil {
		where = append(where, "(r.st != 3 OR r.ct >= datetime('now', '-7 days'))")
	}

	for _, j := range joins {
		query += " " + j
	}
	if len(where) > 0 {
		query += " WHERE " + joinAnd(where)
	}
	query += " ORDER BY CASE r.st WHEN 2 THEN 0 WHEN 1 THEN 1 WHEN 0 THEN 2 WHEN 3 THEN 3 ELSE 4 END, r.ct DESC"

	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	query += fmt.Sprintf(" LIMIT %d OFFSET %d", limit, f.Offset)

	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var records []RecordFull
	for rows.Next() {
		var r RecordFull
		if err := rows.Scan(&r.ID, &r.Title, &r.Detail, &r.Status, &r.Created, &r.Recipe, &r.ExtID, &r.DoneAt); err != nil {
			return nil, err
		}
		records = append(records, r)
	}

	for i := range records {
		full, err := hydrateRecord(db, &records[i])
		if err != nil {
			return nil, err
		}
		records[i] = *full
	}

	return records, nil
}

func hydrateRecord(d *sql.DB, r *RecordFull) (*RecordFull, error) {
	rows, err := d.Query(`SELECT tag, scope_path FROM record_tags WHERE record_id=?`, r.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		var sp sql.NullString
		if err := rows.Scan(&t, &sp); err != nil {
			return nil, err
		}
		r.Tags = append(r.Tags, t)
		ti := RecordTag{Tag: t}
		if sp.Valid {
			r.ScopePaths = append(r.ScopePaths, sp.String)
			ti.ScopePath = &sp.String
		}
		r.TagInfo = append(r.TagInfo, ti)
	}

	vrows, err := d.Query(`SELECT rv.k, rv.v, COALESCE(mv.dp, 0) FROM record_values rv LEFT JOIN master_value mv ON rv.k = mv.k WHERE rv.id=?`, r.ID)
	if err != nil {
		return nil, err
	}
	defer vrows.Close()
	for vrows.Next() {
		var rv RecordValue
		if err := vrows.Scan(&rv.Key, &rv.Value, &rv.DecimalPlaces); err != nil {
			return nil, err
		}
		r.Values = append(r.Values, rv)
	}

	return r, nil
}

func DeleteRecord(db *sql.DB, id []byte) error {
	res, err := db.Exec(`DELETE FROM record WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("record not found")
	}
	return nil
}

// TagInUse returns true if the tag is referenced by any record.
func TagInUse(db *sql.DB, tag string) (bool, error) {
	var count int
	err := db.QueryRow(`SELECT COUNT(*) FROM record_tags WHERE tag=?`, tag).Scan(&count)
	return count > 0, err
}

func joinAnd(clauses []string) string {
	result := clauses[0]
	for _, c := range clauses[1:] {
		result += " AND " + c
	}
	return result
}
