package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"hustorbit-backend/internal/academic"
	"hustorbit-backend/internal/competition"
)

var ErrCatalogConflict = errors.New("catalog changed or review action is out of order")

type CatalogItem struct {
	ID      string          `json:"id"`
	Status  string          `json:"status"`
	Payload json.RawMessage `json:"payload"`
}

type CatalogReview struct {
	CatalogItem
	Kind     string `json:"kind"`
	BaseHash string `json:"-"`
	Version  int64  `json:"version"`
}

type CatalogAudit struct {
	ID        int64           `json:"id"`
	Actor     string          `json:"actor"`
	Kind      string          `json:"kind"`
	EntityID  string          `json:"entityId"`
	Action    string          `json:"action"`
	Previous  json.RawMessage `json:"previous,omitempty"`
	Next      json.RawMessage `json:"next,omitempty"`
	CreatedAt time.Time       `json:"createdAt"`
}

func catalogTable(kind string) (table, idColumn, statusColumn string) {
	switch kind {
	case "competitions":
		return "current_competition_editions", "edition_id", "publication_status"
	case "curricula":
		return "academic_curricula", "id", "status"
	case "policies":
		return "academic_policies", "id", "status"
	default:
		return "", "", ""
	}
}

func (s *Store) CatalogItems(ctx context.Context, kind string) ([]CatalogItem, []CatalogReview, error) {
	table, id, status := catalogTable(kind)
	if table == "" {
		return nil, nil, sql.ErrNoRows
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+id+","+status+",payload FROM "+table+" ORDER BY "+id)
	if err != nil {
		return nil, nil, err
	}
	items := []CatalogItem{}
	for rows.Next() {
		var item CatalogItem
		var raw []byte
		if err := rows.Scan(&item.ID, &item.Status, &raw); err != nil {
			rows.Close()
			return nil, nil, err
		}
		item.Payload = raw
		items = append(items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, nil, err
	}

	rows, err = s.db.QueryContext(ctx, "SELECT entity_id,status,payload,version FROM catalog_reviews WHERE kind=? ORDER BY updated_at DESC,entity_id", kind)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	reviews := []CatalogReview{}
	for rows.Next() {
		item := CatalogReview{Kind: kind}
		var raw []byte
		if err := rows.Scan(&item.ID, &item.Status, &raw, &item.Version); err != nil {
			return nil, nil, err
		}
		item.Payload = raw
		reviews = append(reviews, item)
	}
	return items, reviews, rows.Err()
}

func catalogPayload(ctx context.Context, db queryer, kind, id string) (json.RawMessage, error) {
	table, column, _ := catalogTable(kind)
	if table == "" {
		return nil, sql.ErrNoRows
	}
	var raw []byte
	err := db.QueryRowContext(ctx, "SELECT payload FROM "+table+" WHERE "+column+"=?", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return raw, err
}

func readCatalogReview(ctx context.Context, db queryer, kind, id string) (CatalogReview, error) {
	item := CatalogReview{Kind: kind}
	var raw []byte
	err := db.QueryRowContext(ctx, "SELECT entity_id,status,payload,base_hash,version FROM catalog_reviews WHERE kind=? AND entity_id=?", kind, id).
		Scan(&item.ID, &item.Status, &raw, &item.BaseHash, &item.Version)
	item.Payload = raw
	return item, err
}

func catalogHash(raw json.RawMessage) string {
	hash := sha256.Sum256(raw)
	return fmt.Sprintf("%x", hash[:])
}

func (s *Store) CatalogItem(ctx context.Context, kind, id string) (json.RawMessage, *CatalogReview, error) {
	live, err := catalogPayload(ctx, s.db, kind, id)
	if err != nil {
		return nil, nil, err
	}
	review, err := readCatalogReview(ctx, s.db, kind, id)
	if errors.Is(err, sql.ErrNoRows) {
		if live == nil {
			return nil, nil, err
		}
		return live, nil, nil
	}
	return live, &review, err
}

func auditCatalog(ctx context.Context, tx *sql.Tx, actor, kind, id, action string, previous, next json.RawMessage) error {
	var before, after *string
	if len(previous) > 0 {
		value := string(previous)
		before = &value
	}
	if len(next) > 0 {
		value := string(next)
		after = &value
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO catalog_audit(actor,kind,entity_id,action,previous_payload,next_payload,created_at)
		VALUES (?,?,?,?,?,?,?)`, actor, kind, id, action, before, after, time.Now().UnixMilli())
	return err
}

func (s *Store) SaveCatalogDraft(ctx context.Context, actor, kind, id string, draft json.RawMessage, expected int64) (CatalogReview, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CatalogReview{}, err
	}
	defer tx.Rollback()
	item, err := saveCatalogDraft(ctx, tx, actor, kind, id, draft, expected)
	if err != nil {
		return item, err
	}
	return item, tx.Commit()
}

func saveCatalogDraft(ctx context.Context, tx *sql.Tx, actor, kind, id string, draft json.RawMessage, expected int64) (CatalogReview, error) {
	item, err := readCatalogReview(ctx, tx, kind, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return item, err
	}
	if expected != item.Version || (item.Version > 0 && item.Status != "draft") {
		return item, ErrCatalogConflict
	}
	live, err := catalogPayload(ctx, tx, kind, id)
	if err != nil {
		return item, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO catalog_reviews (kind,entity_id,status,payload,base_hash,version,updated_at)
		VALUES (?,?,'draft',?,?,1,?) ON CONFLICT (kind,entity_id) DO UPDATE SET
		payload=excluded.payload,base_hash=excluded.base_hash,version=catalog_reviews.version+1,updated_at=excluded.updated_at`,
		kind, id, string(draft), catalogHash(live), time.Now().UnixMilli())
	if err != nil {
		return item, err
	}
	if err := auditCatalog(ctx, tx, actor, kind, id, "draft", item.Payload, draft); err != nil {
		return item, err
	}
	return readCatalogReview(ctx, tx, kind, id)
}

func (s *Store) TransitionCatalog(ctx context.Context, actor, kind, id, action string, version, auditID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	live, err := catalogPayload(ctx, tx, kind, id)
	if err != nil {
		return err
	}
	item, err := readCatalogReview(ctx, tx, kind, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	switch action {
	case "submit", "approve", "reopen":
		transitions := map[string][2]string{"submit": {"draft", "pending_review"}, "approve": {"pending_review", "approved"}}
		if action == "reopen" {
			transitions[action] = [2]string{item.Status, "draft"}
		}
		step := transitions[action]
		if item.Version == 0 || item.Version != version || item.Status != step[0] || item.Status == step[1] {
			return ErrCatalogConflict
		}
		if _, err := tx.ExecContext(ctx, `UPDATE catalog_reviews SET status=?,version=version+1,updated_at=?
			WHERE kind=? AND entity_id=?`, step[1], time.Now().UnixMilli(), kind, id); err != nil {
			return err
		}
		if err := auditCatalog(ctx, tx, actor, kind, id, action, item.Payload, item.Payload); err != nil {
			return err
		}
	case "publish", "expire", "rollback":
		raw, status := item.Payload, "published"
		switch action {
		case "publish":
			if item.Status != "approved" || item.Version != version || item.BaseHash != catalogHash(live) {
				return ErrCatalogConflict
			}
		case "expire":
			if live == nil || id == "general" {
				return sql.ErrNoRows
			}
			raw, status = live, "expired"
			if kind == "competitions" {
				status = "withdrawn"
			}
		case "rollback":
			if live == nil {
				return sql.ErrNoRows
			}
			var previous, next []byte
			err := tx.QueryRowContext(ctx, `SELECT previous_payload,next_payload FROM catalog_audit
				WHERE id=? AND kind=? AND entity_id=? AND action IN ('publish','expire','rollback')`, auditID, kind, id).Scan(&previous, &next)
			if err != nil {
				return err
			}
			if catalogHash(live) != catalogHash(next) {
				return ErrCatalogConflict
			}
			raw, status = previous, ""
			if len(raw) == 0 {
				raw, status = live, "expired"
				if kind == "competitions" {
					status = "withdrawn"
				}
			}
		}
		if err := writeCatalogPayload(ctx, tx, kind, raw, status); err != nil {
			return err
		}
		next, err := catalogPayload(ctx, tx, kind, id)
		if err != nil {
			return err
		}
		if action == "publish" {
			if _, err := tx.ExecContext(ctx, "DELETE FROM catalog_reviews WHERE kind=? AND entity_id=?", kind, id); err != nil {
				return err
			}
		}
		if err := auditCatalog(ctx, tx, actor, kind, id, action, live, next); err != nil {
			return err
		}
	default:
		return sql.ErrNoRows
	}
	return tx.Commit()
}

func writeCatalogPayload(ctx context.Context, tx *sql.Tx, kind string, raw json.RawMessage, status string) error {
	switch kind {
	case "competitions":
		var item competition.Edition
		if err := json.Unmarshal(raw, &item); err != nil {
			return err
		}
		if status != "" {
			if item.PublicationStatus != "cancelled" || status != "published" {
				item.PublicationStatus = status
			}
		}
		if err := item.Validate(); err != nil {
			return err
		}
		writes, err := planAgainstCatalog(ctx, tx, []competition.Edition{item}, "")
		if err != nil {
			return err
		}
		if writes[0].change.Action != "unchanged" {
			return writes[0].apply(ctx, tx, "")
		}
		return nil
	case "curricula", "policies":
		bundle := academic.Bundle{SchemaVersion: 1}
		if kind == "curricula" {
			var item academic.Curriculum
			if err := json.Unmarshal(raw, &item); err != nil {
				return err
			}
			if item.DurationYears != 0 {
				bundle.SchemaVersion = 2
			}
			if status != "" {
				item.Status = status
			}
			bundle.Curricula = []academic.Curriculum{item}
		} else {
			var item academic.Policy
			if err := json.Unmarshal(raw, &item); err != nil {
				return err
			}
			if status != "" {
				item.Status = status
			}
			bundle.Policies = []academic.Policy{item}
		}
		if err := bundle.Validate(); err != nil {
			return err
		}
		return writeAcademicBundle(ctx, tx, bundle)
	default:
		return sql.ErrNoRows
	}
}

func (s *Store) CatalogAudit(ctx context.Context, kind, id string, limit int, includePayloads, includeUsers bool) ([]CatalogAudit, error) {
	columns := "NULL,NULL"
	if includePayloads {
		columns = "previous_payload,next_payload"
	}
	rows, err := s.db.QueryContext(ctx, "SELECT id,actor,kind,entity_id,action,created_at,"+columns+
		" FROM catalog_audit WHERE (?='' OR kind=?) AND (?='' OR entity_id=?) AND (? OR kind!='users') ORDER BY id DESC LIMIT ?", kind, kind, id, id, includeUsers, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []CatalogAudit{}
	for rows.Next() {
		var item CatalogAudit
		var at int64
		var previous, next []byte
		if err := rows.Scan(&item.ID, &item.Actor, &item.Kind, &item.EntityID, &item.Action, &at, &previous, &next); err != nil {
			return nil, err
		}
		item.CreatedAt = time.UnixMilli(at)
		item.Previous, item.Next = previous, next
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) ReviewCompetitionLead(ctx context.Context, actor, id, status, reply string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var old []byte
	if err := tx.QueryRowContext(ctx, "SELECT json_object('status',status,'reply',reply) FROM competition_leads WHERE id=?", id).Scan(&old); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE competition_leads SET status=?,reply=? WHERE id=?", status, reply, id); err != nil {
		return err
	}
	new, _ := json.Marshal(map[string]string{"status": status, "reply": reply})
	if err := auditCatalog(ctx, tx, actor, "leads", id, "review", old, new); err != nil {
		return err
	}
	return tx.Commit()
}

type CatalogPreview struct {
	ID      string   `json:"id"`
	Action  string   `json:"action"`
	Fields  []string `json:"fields,omitempty"`
	College string   `json:"college,omitempty"`
	Major   string   `json:"major,omitempty"`
	Cohort  int      `json:"cohort,omitempty"`
}

func previewCatalogChange(id, action string, live, payload []byte) CatalogPreview {
	item := CatalogPreview{ID: id, Action: action}
	var scope struct {
		College        string
		Major          string
		Cohort         int
		EnrollmentYear int
	}
	_ = json.Unmarshal(payload, &scope)
	item.College, item.Major, item.Cohort = scope.College, scope.Major, scope.Cohort
	if item.Cohort == 0 {
		item.Cohort = scope.EnrollmentYear
	}
	if action == "update" {
		var old, next map[string]json.RawMessage
		_ = json.Unmarshal(live, &old)
		_ = json.Unmarshal(payload, &next)
		for key, after := range next {
			if !bytes.Equal(old[key], after) {
				item.Fields = append(item.Fields, key)
			}
			delete(old, key)
		}
		for key := range old {
			item.Fields = append(item.Fields, key)
		}
		sort.Strings(item.Fields)
	}
	return item
}

func (s *Store) BatchCatalogDrafts(ctx context.Context, actor, kind string, drafts []CatalogItem, commit bool, expected string) ([]CatalogPreview, string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback()
	items := []CatalogPreview{}
	fingerprints := []string{}
	for _, draft := range drafts {
		live, err := catalogPayload(ctx, tx, kind, draft.ID)
		if err != nil {
			return nil, "", err
		}
		review, err := readCatalogReview(ctx, tx, kind, draft.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, "", err
		}
		action := "update"
		switch {
		case catalogHash(live) == catalogHash(draft.Payload):
			action = "unchanged"
		case review.Version != 0:
			action = "existing_draft"
		case len(live) == 0:
			action = "new"
		}
		items = append(items, previewCatalogChange(draft.ID, action, live, draft.Payload))
		fingerprints = append(fingerprints, draft.ID+action+catalogHash(live)+catalogHash(draft.Payload)+catalogHash(review.Payload))
	}
	encoded, _ := json.Marshal(fingerprints)
	hash := catalogHash(encoded)
	if !commit {
		return items, hash, nil
	}
	if expected != hash {
		return nil, "", ErrCatalogConflict
	}
	for index, draft := range drafts {
		if items[index].Action == "unchanged" {
			continue
		}
		if items[index].Action == "existing_draft" {
			return nil, "", ErrCatalogConflict
		}
		if _, err := saveCatalogDraft(ctx, tx, actor, kind, draft.ID, draft.Payload, 0); err != nil {
			return nil, "", err
		}
	}
	return items, hash, tx.Commit()
}
