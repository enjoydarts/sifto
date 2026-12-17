package evaluationlab

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct{ DB *pgxpool.Pool }

var (
	ErrInvalid  = errors.New("invalid evaluation lab request")
	ErrConflict = errors.New("evaluation lab state conflict")
	caseKey     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,119}$`)
)

type Document = map[string]any

type queryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func documents(ctx context.Context, db queryer, sql string, args ...any) ([]Document, error) {
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Document, 0)
	for rows.Next() {
		var doc Document
		if err := rows.Scan(&doc); err != nil {
			return nil, err
		}
		out = append(out, doc)
	}
	return out, rows.Err()
}

func document(ctx context.Context, db queryer, sql string, args ...any) (Document, error) {
	var doc Document
	err := db.QueryRow(ctx, sql, args...).Scan(&doc)
	return doc, err
}

func hash(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func transact[T any](ctx context.Context, db *pgxpool.Pool, fn func(pgx.Tx) (T, error)) (T, error) {
	var out T
	tx, err := db.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	out, err = fn(tx)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func audit(ctx context.Context, tx pgx.Tx, user, action string, details Document) error {
	_, err := tx.Exec(ctx, `INSERT INTO eval_audit(user_id,action,details) VALUES ($1,$2,$3)`, user, action, details)
	return err
}

func oneOf(s string, values ...string) bool {
	for _, value := range values {
		if s == value {
			return true
		}
	}
	return false
}

type DatasetInput struct {
	Name           string `json:"name"`
	Description    string `json:"description"`
	EvaluationType string `json:"evaluation_type"`
}

type ItemInput struct {
	CaseKey           string   `json:"case_key"`
	EvaluationType    string   `json:"evaluation_type,omitempty"`
	SourceSnapshot    string   `json:"source_snapshot"`
	FactsSnapshot     []string `json:"facts_snapshot"`
	CandidateSnapshot string   `json:"candidate_snapshot"`
	ExtraContext      Document `json:"extra_context"`
	ExpectedTruth     string   `json:"expected_truth"`
	ExpectedAction    string   `json:"expected_action"`
	Severity          string   `json:"severity"`
	IssueTags         []string `json:"issue_tags"`
	ExpectedReason    string   `json:"expected_reason"`
	Origin            string   `json:"origin"`
	OriginRef         string   `json:"origin_ref,omitempty"`
	ReviewStatus      string   `json:"review_status,omitempty"`
}

func (i *ItemInput) normalize(kind string) error {
	if !caseKey.MatchString(i.CaseKey) || (i.EvaluationType != "" && i.EvaluationType != kind) ||
		!oneOf(i.ExpectedTruth, "supported", "unsupported", "ambiguous") ||
		!oneOf(i.ExpectedAction, "pass", "review", "unspecified") ||
		!oneOf(i.Severity, "critical", "major", "minor", "normal") ||
		!oneOf(i.Origin, "synthetic", "production_log", "manual") ||
		strings.TrimSpace(i.SourceSnapshot) == "" || len(i.SourceSnapshot) > 120000 ||
		strings.TrimSpace(i.CandidateSnapshot) == "" || len(i.CandidateSnapshot) > 24000 ||
		strings.TrimSpace(i.ExpectedReason) == "" || len(i.ExpectedReason) > 4000 ||
		len(i.FactsSnapshot) > 200 || len(i.IssueTags) > 20 || len(i.OriginRef) > 500 {
		return fmt.Errorf("%w: invalid case %q", ErrInvalid, i.CaseKey)
	}
	for _, fact := range i.FactsSnapshot {
		if strings.TrimSpace(fact) == "" || len(fact) > 8000 {
			return fmt.Errorf("%w: invalid fact", ErrInvalid)
		}
	}
	if kind == "faithfulness" && len(i.FactsSnapshot) == 0 {
		return fmt.Errorf("%w: faithfulness requires fixed facts", ErrInvalid)
	}
	for _, tag := range i.IssueTags {
		if !caseKey.MatchString(tag) {
			return fmt.Errorf("%w: invalid issue tag", ErrInvalid)
		}
	}
	for key, value := range i.ExtraContext {
		title, ok := value.(string)
		if key != "title" || !ok || len(title) > 2000 {
			return fmt.Errorf("%w: extra_context accepts only a title", ErrInvalid)
		}
	}
	if i.IssueTags == nil {
		i.IssueTags = []string{}
	}
	if i.FactsSnapshot == nil {
		i.FactsSnapshot = []string{}
	}
	if i.ExtraContext == nil {
		i.ExtraContext = Document{}
	}
	i.EvaluationType = kind
	i.ReviewStatus = ""
	return nil
}

func (i ItemInput) inputHash() string {
	return hash(Document{"source_snapshot": i.SourceSnapshot, "facts_snapshot": i.FactsSnapshot,
		"candidate_snapshot": i.CandidateSnapshot, "extra_context": i.ExtraContext, "evaluation_type": i.EvaluationType})
}

func (s Store) Datasets(ctx context.Context, user string) ([]Document, error) {
	return documents(ctx, s.DB, `SELECT to_jsonb(d) - 'user_id' FROM eval_datasets d WHERE user_id=$1 ORDER BY created_at DESC LIMIT 200`, user)
}

func (s Store) CreateDataset(ctx context.Context, user string, in DatasetInput) (Document, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 200 || len(in.Description) > 4000 || !oneOf(in.EvaluationType, "faithfulness", "facts") {
		return nil, ErrInvalid
	}
	return transact(ctx, s.DB, func(tx pgx.Tx) (Document, error) {
		doc, err := document(ctx, tx, `INSERT INTO eval_datasets AS d(user_id,name,description,evaluation_type) VALUES ($1,$2,$3,$4) RETURNING to_jsonb(d)-'user_id'`,
			user, in.Name, in.Description, in.EvaluationType)
		if err != nil {
			return nil, err
		}
		return doc, audit(ctx, tx, user, "dataset_created", Document{"dataset_id": doc["id"]})
	})
}

const versionDocument = `to_jsonb(v) || jsonb_build_object('item_count',(SELECT count(*) FROM eval_dataset_items WHERE dataset_version_id=v.id))`

func (s Store) Versions(ctx context.Context, user, dataset string) ([]Document, error) {
	return documents(ctx, s.DB, `SELECT `+versionDocument+` FROM eval_dataset_versions v JOIN eval_datasets d ON d.id=v.dataset_id
		WHERE d.user_id=$1 AND d.id=$2 ORDER BY version DESC`, user, dataset)
}

func (s Store) CreateVersion(ctx context.Context, user, dataset, copyFrom string) (Document, error) {
	return transact(ctx, s.DB, func(tx pgx.Tx) (Document, error) {
		var locked string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM eval_datasets WHERE user_id=$1 AND id=$2 FOR UPDATE`, user, dataset).Scan(&locked); err != nil {
			return nil, err
		}
		doc, err := document(ctx, tx, `INSERT INTO eval_dataset_versions AS v(dataset_id,version)
			SELECT $1,coalesce(max(version),0)+1 FROM eval_dataset_versions WHERE dataset_id=$1
			RETURNING to_jsonb(v) || '{"item_count":0}'::jsonb`, dataset)
		if err != nil {
			return nil, err
		}
		if copyFrom != "" {
			var rollingSource bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM eval_rolling_versions WHERE dataset_version_id=$1)`, copyFrom).Scan(&rollingSource); err != nil {
				return nil, err
			}
			if rollingSource {
				return nil, fmt.Errorf("%w: rolling versions cannot be copied into another dataset version", ErrConflict)
			}
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM eval_dataset_versions WHERE id=$1 AND dataset_id=$2)`, copyFrom, dataset).Scan(&exists); err != nil {
				return nil, err
			}
			if !exists {
				return nil, pgx.ErrNoRows
			}
			tag, err := tx.Exec(ctx, `INSERT INTO eval_dataset_items(dataset_version_id,case_key,snapshot,input_hash)
				SELECT $1,case_key,snapshot,input_hash FROM eval_dataset_items WHERE dataset_version_id=$2`, doc["id"], copyFrom)
			if err != nil {
				return nil, err
			}
			doc["item_count"] = tag.RowsAffected()
		}
		return doc, audit(ctx, tx, user, "dataset_version_created", Document{"version_id": doc["id"], "copy_from_version_id": copyFrom})
	})
}

const itemDocument = `i.snapshot || (to_jsonb(i)-'snapshot') || jsonb_build_object('review_status',CASE WHEN reviewed_at IS NULL THEN 'draft' ELSE 'approved' END)`

func (s Store) Items(ctx context.Context, user, version string) ([]Document, error) {
	return documents(ctx, s.DB, `SELECT `+itemDocument+` FROM eval_dataset_items i
		JOIN eval_dataset_versions v ON v.id=i.dataset_version_id JOIN eval_datasets d ON d.id=v.dataset_id
		WHERE d.user_id=$1 AND v.id=$2 ORDER BY case_key`, user, version)
}

func lockVersion(ctx context.Context, tx pgx.Tx, user, version string) (status, kind string, err error) {
	err = tx.QueryRow(ctx, `SELECT v.status,d.evaluation_type FROM eval_dataset_versions v
		JOIN eval_datasets d ON d.id=v.dataset_id WHERE d.user_id=$1 AND v.id=$2 FOR UPDATE OF v`, user, version).Scan(&status, &kind)
	return
}

func (s Store) WriteItems(ctx context.Context, user, version, itemID string, in []ItemInput, preview bool) ([]Document, error) {
	if len(in) == 0 || len(in) > 200 || (itemID != "" && len(in) != 1) {
		return nil, ErrInvalid
	}
	return transact(ctx, s.DB, func(tx pgx.Tx) ([]Document, error) {
		status, kind, err := lockVersion(ctx, tx, user, version)
		if err != nil {
			return nil, err
		}
		if status != "draft" {
			return nil, ErrConflict
		}
		var rolling bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM eval_rolling_versions WHERE dataset_version_id=$1)`, version).Scan(&rolling); err != nil {
			return nil, err
		}
		if rolling && (itemID == "" || len(in) != 1) {
			return nil, fmt.Errorf("%w: rolling candidates are immutable except for human label fields", ErrConflict)
		}
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM eval_dataset_items WHERE dataset_version_id=$1`, version).Scan(&count); err != nil {
			return nil, err
		}
		if itemID == "" && count+len(in) > 200 {
			return nil, ErrInvalid
		}
		out := make([]Document, 0, len(in))
		seen := make(map[string]bool, len(in))
		for _, item := range in {
			if err := item.normalize(kind); err != nil {
				return nil, err
			}
			if seen[item.CaseKey] {
				return nil, fmt.Errorf("%w: duplicate case %q", ErrInvalid, item.CaseKey)
			}
			seen[item.CaseKey] = true
			if preview {
				var exists bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM eval_dataset_items WHERE dataset_version_id=$1 AND case_key=$2)`, version, item.CaseKey).Scan(&exists); err != nil {
					return nil, err
				}
				if exists {
					return nil, fmt.Errorf("%w: duplicate case %q", ErrConflict, item.CaseKey)
				}
				out = append(out, Document{"case_key": item.CaseKey, "input_hash": item.inputHash(), "review_status": "draft"})
				continue
			}
			if rolling {
				var prior ItemInput
				if err := tx.QueryRow(ctx, `SELECT snapshot FROM eval_dataset_items WHERE dataset_version_id=$1 AND id=$2 FOR UPDATE`, version, itemID).Scan(&prior); err != nil {
					return nil, err
				}
				if prior.CaseKey != item.CaseKey || prior.SourceSnapshot != item.SourceSnapshot || hash(prior.FactsSnapshot) != hash(item.FactsSnapshot) ||
					prior.CandidateSnapshot != item.CandidateSnapshot || hash(prior.ExtraContext) != hash(item.ExtraContext) || prior.EvaluationType != item.EvaluationType || prior.Origin != item.Origin || prior.OriginRef != item.OriginRef {
					return nil, fmt.Errorf("%w: rolling sample inputs are fixed; only human labels can change", ErrConflict)
				}
			}
			var doc Document
			if itemID == "" {
				doc, err = document(ctx, tx, `INSERT INTO eval_dataset_items AS i(dataset_version_id,case_key,snapshot,input_hash)
					VALUES ($1,$2,$3,$4) RETURNING `+itemDocument, version, item.CaseKey, item, item.inputHash())
			} else {
				doc, err = document(ctx, tx, `UPDATE eval_dataset_items i SET case_key=$2,snapshot=$3,input_hash=$4,reviewed_at=NULL,reviewed_by=NULL
					WHERE dataset_version_id=$1 AND id=$5 RETURNING `+itemDocument, version, item.CaseKey, item, item.inputHash(), itemID)
			}
			if err != nil {
				return nil, err
			}
			out = append(out, doc)
		}
		if preview {
			return out, nil
		}
		return out, audit(ctx, tx, user, "dataset_items_written", Document{"version_id": version, "count": len(out)})
	})
}

func (s Store) Approve(ctx context.Context, user, id string) (Document, error) {
	return transact(ctx, s.DB, func(tx pgx.Tx) (Document, error) {
		var version string
		if err := tx.QueryRow(ctx, `SELECT i.dataset_version_id::text FROM eval_dataset_items i JOIN eval_dataset_versions v ON v.id=i.dataset_version_id
			JOIN eval_datasets d ON d.id=v.dataset_id WHERE d.user_id=$1 AND i.id=$2`, user, id).Scan(&version); err != nil {
			return nil, err
		}
		status, kind, err := lockVersion(ctx, tx, user, version)
		if err != nil {
			return nil, err
		}
		if status != "draft" {
			return nil, ErrConflict
		}
		var item ItemInput
		if err := tx.QueryRow(ctx, `SELECT snapshot FROM eval_dataset_items WHERE id=$1 AND dataset_version_id=$2 FOR UPDATE`, id, version).Scan(&item); err != nil {
			return nil, err
		}
		if err := item.normalize(kind); err != nil {
			return nil, fmt.Errorf("%w: cannot approve a case without complete human labels", ErrConflict)
		}
		doc, err := document(ctx, tx, `UPDATE eval_dataset_items i SET reviewed_by=$1,reviewed_at=now()
			WHERE id=$2 RETURNING `+itemDocument, user, id)
		if err != nil {
			return nil, err
		}
		return doc, audit(ctx, tx, user, "dataset_item_approved", Document{"item_id": id})
	})
}

func (s Store) SetVersionStatus(ctx context.Context, user, version, next string) (Document, error) {
	return transact(ctx, s.DB, func(tx pgx.Tx) (Document, error) {
		status, _, err := lockVersion(ctx, tx, user, version)
		if err != nil {
			return nil, err
		}
		if next == "published" && status == "draft" {
			var total, unapproved int
			if err := tx.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE reviewed_at IS NULL OR reviewed_by IS NULL)
				FROM eval_dataset_items WHERE dataset_version_id=$1`, version).Scan(&total, &unapproved); err != nil {
				return nil, err
			}
			if total == 0 || unapproved != 0 {
				return nil, fmt.Errorf("%w: all cases need human approval", ErrConflict)
			}
			var rolling bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM eval_rolling_versions WHERE dataset_version_id=$1)`, version).Scan(&rolling); err != nil {
				return nil, err
			}
			if rolling && total < 36 {
				return nil, fmt.Errorf("%w: rolling datasets require at least 36 approved cases", ErrConflict)
			}
			items, err := documents(ctx, tx, `SELECT snapshot FROM eval_dataset_items WHERE dataset_version_id=$1 ORDER BY case_key`, version)
			if err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, `UPDATE eval_dataset_versions SET status='published',published_at=now(),published_by=$2,content_hash=$3 WHERE id=$1`,
				version, user, hash(items)); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, `UPDATE eval_rolling_versions SET status='published',published_at=now() WHERE dataset_version_id=$1`, version); err != nil {
				return nil, err
			}
		} else if next == "archived" && status == "published" {
			var active bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM eval_schedules WHERE enabled AND dataset_version_id=$1)`, version).Scan(&active); err != nil {
				return nil, err
			}
			if active {
				return nil, fmt.Errorf("%w: dataset version has an enabled schedule", ErrConflict)
			}
			if _, err := tx.Exec(ctx, `UPDATE eval_dataset_versions SET status='archived',archived_at=now() WHERE id=$1`, version); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, `UPDATE eval_rolling_versions SET status='archived' WHERE dataset_version_id=$1`, version); err != nil {
				return nil, err
			}
		} else {
			return nil, ErrConflict
		}
		doc, err := document(ctx, tx, `SELECT `+versionDocument+` FROM eval_dataset_versions v WHERE v.id=$1`, version)
		if err != nil {
			return nil, err
		}
		return doc, audit(ctx, tx, user, "dataset_version_"+next, Document{"version_id": version})
	})
}

// ImportArticle captures the current tenant-owned article and never copies its
// automated quality judgment into the human label fields.
func (s Store) ImportArticle(ctx context.Context, user, version, article string, labels ItemInput, preview bool) ([]Document, error) {
	var source, title, summary string
	var facts []string
	err := s.DB.QueryRow(ctx, `SELECT coalesce(i.content_text,''),coalesce(i.title,''),sm.summary,f.facts
		FROM items i JOIN sources src ON src.id=i.source_id
		JOIN item_facts f ON f.item_id=i.id JOIN item_summaries sm ON sm.item_id=i.id
		WHERE src.user_id=$1 AND i.id=$2 AND i.deleted_at IS NULL`, user, article).Scan(&source, &title, &summary, &facts)
	if err != nil {
		return nil, err
	}
	if labels.SourceSnapshot == "" {
		labels.SourceSnapshot = source
	}
	if len(labels.FactsSnapshot) == 0 {
		labels.FactsSnapshot = facts
	}
	if labels.CandidateSnapshot == "" {
		labels.CandidateSnapshot = summary
	}
	if labels.ExtraContext == nil {
		labels.ExtraContext = Document{"title": title}
	}
	labels.Origin, labels.OriginRef = "production_log", article
	return s.WriteItems(ctx, user, version, "", []ItemInput{labels}, preview)
}
