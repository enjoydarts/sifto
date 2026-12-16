package evaluationlab

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type rollingArticle struct {
	ID, SourceID, SourceTitle, Title, Content, Summary string
	Facts                                              []string
	Created                                            time.Time
}

func parseRollingFacts(raw []byte) []string {
	var facts []string
	if json.Unmarshal(raw, &facts) == nil {
		for _, fact := range facts {
			if strings.TrimSpace(fact) == "" {
				return nil
			}
		}
		return facts
	}
	var object struct {
		Facts []string `json:"facts"`
		Items []string `json:"items"`
	}
	if json.Unmarshal(raw, &object) != nil {
		return nil
	}
	facts = object.Facts
	if len(facts) == 0 {
		facts = object.Items
	}
	if len(facts) == 0 {
		return nil
	}
	for _, fact := range facts {
		if strings.TrimSpace(fact) == "" {
			return nil
		}
	}
	return facts
}

func validRollingFacts(facts []string) bool {
	if len(facts) == 0 || len(facts) > 200 {
		return false
	}
	for _, fact := range facts {
		if strings.TrimSpace(fact) == "" || len(fact) > 8000 {
			return false
		}
	}
	return true
}

type rollingStratum struct {
	Key                  string  `json:"key"`
	Population           int     `json:"population"`
	Allocated            int     `json:"allocated"`
	Selected             int     `json:"selected"`
	SelectionProbability float64 `json:"selection_probability"`
}

func rollingDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func rollingLanguage(text string) string {
	for _, r := range text {
		if r >= 'ぁ' && r <= 'ヿ' || r >= '一' && r <= '龯' {
			return "ja"
		}
	}
	return "other"
}

func rollingLength(text string) string {
	n := len([]rune(text))
	if n < 1000 {
		return "short"
	}
	if n < 5000 {
		return "medium"
	}
	return "long"
}

func rollingStratumKey(a rollingArticle) string {
	return a.SourceID + "|" + rollingLanguage(a.Content) + "|" + rollingLength(a.Content)
}

func semanticCaseHash(title string, facts []string, summary string) string {
	return hash(map[string]any{"title": title, "facts": facts, "summary": summary})
}

// apportionRolling implements proportional quotas with largest remainders.
// Stable key ordering breaks equal remainders reproducibly.
func apportionRolling(populations map[string]int, sample int) map[string]int {
	alloc := map[string]int{}
	total := 0
	for _, n := range populations {
		total += n
	}
	if total == 0 || sample <= 0 {
		return alloc
	}
	if sample > total {
		sample = total
	}
	type remainder struct {
		key   string
		value float64
	}
	rem := make([]remainder, 0, len(populations))
	used := 0
	for key, n := range populations {
		exact := float64(sample*n) / float64(total)
		base := int(math.Floor(exact))
		alloc[key] = base
		used += base
		rem = append(rem, remainder{key, exact - float64(base)})
	}
	sort.Slice(rem, func(i, j int) bool {
		if rem[i].value == rem[j].value {
			return rem[i].key < rem[j].key
		}
		return rem[i].value > rem[j].value
	})
	for i := 0; i < sample-used; i++ {
		alloc[rem[i].key]++
	}
	return alloc
}

func rollingSemanticHash(a rollingArticle) string {
	return semanticCaseHash(a.Title, a.Facts, a.Summary)
}

// CreateRollingVersion creates only draft snapshots. It neither assigns
// expected labels nor approves/publishes items, and uses no evaluator calls.
func (s Store) CreateRollingVersion(ctx context.Context, user, dataset, asOf, seed string) (Document, error) {
	if seed == "" || len(seed) > 200 {
		return nil, ErrInvalid
	}
	date, err := time.Parse(time.DateOnly, asOf)
	if err != nil {
		return nil, ErrInvalid
	}
	if asOf > time.Now().In(time.FixedZone("Asia/Tokyo", 9*3600)).Format(time.DateOnly) {
		return nil, ErrInvalid
	}
	end := date.AddDate(0, 0, -1)
	start := end.AddDate(0, 0, -29)
	return transact(ctx, s.DB, func(tx pgx.Tx) (Document, error) {
		var datasetID string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM eval_datasets WHERE id=$1 AND user_id=$2 AND evaluation_type='faithfulness' FOR UPDATE`, dataset, user).Scan(&datasetID); err != nil {
			return nil, err
		}
		var priorVersion, priorSeed string
		var priorMeta Document
		priorErr := tx.QueryRow(ctx, `SELECT r.dataset_version_id::text,r.seed,to_jsonb(r)-'user_id' FROM eval_rolling_versions r
			WHERE r.dataset_id=$1 AND r.month_key=date_trunc('month',$2::date)::date`, datasetID, asOf).Scan(&priorVersion, &priorSeed, &priorMeta)
		if priorErr == nil {
			if priorSeed != seed {
				return nil, fmt.Errorf("%w: a rolling draft already exists for this month with a different seed", ErrConflict)
			}
			selectedCount := 0
			if selected, ok := priorMeta["selected"].([]any); ok {
				selectedCount = len(selected)
			}
			priorMeta["selected_count"] = selectedCount
			priorMeta["shortfall"] = max(0, 40-selectedCount)
			var existing Document
			if err := tx.QueryRow(ctx, `SELECT to_jsonb(v)||jsonb_build_object('item_count',(SELECT count(*) FROM eval_dataset_items i WHERE i.dataset_version_id=v.id),'rolling_metadata',$2::jsonb) FROM eval_dataset_versions v WHERE id=$1`, priorVersion, priorMeta).Scan(&existing); err != nil {
				return nil, err
			}
			return existing, nil
		}
		if priorErr != pgx.ErrNoRows {
			return nil, priorErr
		}
		rows, err := tx.Query(ctx, `SELECT i.id::text,s.id::text,coalesce(s.title,''),coalesce(i.title,''),coalesce(i.content_text,''),sm.summary,coalesce(f.facts,'[]'::jsonb),coalesce(i.created_at,i.updated_at,now())
			FROM items i JOIN sources s ON s.id=i.source_id JOIN item_facts f ON f.item_id=i.id JOIN item_summaries sm ON sm.item_id=i.id
			WHERE s.user_id=$1 AND i.status='summarized' AND (i.created_at AT TIME ZONE 'Asia/Tokyo')::date BETWEEN $2::date AND $3::date
			AND coalesce(trim(i.content_text),'')<>'' AND coalesce(trim(sm.summary),'')<>'' ORDER BY i.id`, user, start.Format(time.DateOnly), end.Format(time.DateOnly))
		if err != nil {
			return nil, err
		}
		articles, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (rollingArticle, error) {
			var a rollingArticle
			var rawFacts []byte
			e := row.Scan(&a.ID, &a.SourceID, &a.SourceTitle, &a.Title, &a.Content, &a.Summary, &rawFacts, &a.Created)
			a.Facts = parseRollingFacts(rawFacts)
			return a, e
		})
		if err != nil {
			return nil, err
		}
		frozenDocs, err := documents(ctx, tx, `SELECT i.snapshot FROM eval_dataset_items i JOIN eval_dataset_versions v ON v.id=i.dataset_version_id JOIN eval_datasets d ON d.id=v.dataset_id WHERE d.user_id=$1 AND d.evaluation_type='faithfulness' AND v.status IN ('published','archived')`, user)
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for _, doc := range frozenDocs {
			var item ItemInput
			b, _ := json.Marshal(doc)
			if json.Unmarshal(b, &item) == nil {
				title, _ := item.ExtraContext["title"].(string)
				seen[semanticCaseHash(title, item.FactsSnapshot, item.CandidateSnapshot)] = true
			}
		}
		eligible := make([]rollingArticle, 0, len(articles))
		excluded := make([]Document, 0)
		for _, a := range articles {
			h := rollingSemanticHash(a)
			switch {
			case seen[h]:
				excluded = append(excluded, Document{"article_ref": a.ID, "reason": "duplicate_frozen_input"})
			case len(a.Content) > 120000 || len(a.Summary) > 24000 || len(a.Title) > 2000:
				excluded = append(excluded, Document{"article_ref": a.ID, "reason": "snapshot_size_limit"})
			case !validRollingFacts(a.Facts):
				excluded = append(excluded, Document{"article_ref": a.ID, "reason": "invalid_or_missing_facts"})
			default:
				seen[h] = true
				eligible = append(eligible, a)
			}
		}
		groups := map[string][]rollingArticle{}
		pops := map[string]int{}
		for _, a := range eligible {
			k := rollingStratumKey(a)
			groups[k] = append(groups[k], a)
			pops[k]++
		}
		quota := apportionRolling(pops, 40)
		selected := make([]rollingArticle, 0, 40)
		strata := make([]rollingStratum, 0, len(groups))
		selectedMeta := make([]Document, 0, 40)
		keys := make([]string, 0, len(groups))
		for k := range groups {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			group := groups[k]
			sort.Slice(group, func(i, j int) bool { return rollingDigest(seed+":"+group[i].ID) < rollingDigest(seed+":"+group[j].ID) })
			n := quota[k]
			strata = append(strata, rollingStratum{Key: k, Population: len(group), Allocated: n, Selected: n, SelectionProbability: float64(n) / float64(len(group))})
			for _, a := range group[:n] {
				selected = append(selected, a)
				selectedMeta = append(selectedMeta, Document{"article_ref": a.ID, "source_title": a.SourceTitle, "article_created_at": a.Created.UTC().Format(time.RFC3339), "stratum": k, "selection_probability": float64(n) / float64(len(group))})
			}
		}
		if len(selected) == 0 {
			return nil, fmt.Errorf("%w: no eligible articles in the 30 completed-day window", ErrConflict)
		}
		var version Document
		version, err = document(ctx, tx, `INSERT INTO eval_dataset_versions(dataset_id,version) SELECT $1,coalesce(max(version),0)+1 FROM eval_dataset_versions WHERE dataset_id=$1 RETURNING to_jsonb(eval_dataset_versions)||'{"item_count":0}'::jsonb`, datasetID)
		if err != nil {
			return nil, err
		}
		versionID := version["id"].(string)
		for _, a := range selected {
			key := "rolling-" + rollingDigest(seed + ":" + a.ID)[:20]
			context := Document{"title": a.Title}
			item := ItemInput{CaseKey: key, EvaluationType: "faithfulness", SourceSnapshot: a.Content, FactsSnapshot: a.Facts, CandidateSnapshot: a.Summary, ExtraContext: context,
				ExpectedTruth: "", ExpectedAction: "", Severity: "", IssueTags: []string{}, ExpectedReason: "", Origin: "production_log", OriginRef: a.ID, ReviewStatus: "draft"}
			if _, err = tx.Exec(ctx, `INSERT INTO eval_dataset_items(dataset_version_id,case_key,snapshot,input_hash) VALUES($1,$2,$3,$4)`, versionID, key, item, item.inputHash()); err != nil {
				return nil, err
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO eval_rolling_versions(dataset_version_id,dataset_id,user_id,month_key,period_start,period_end,seed,observed_count,population_count,target_count,strata,selected,excluded)
			VALUES($1,$2,$3,date_trunc('month',$4::date)::date,$5::date,$6::date,$7,$8,$9,40,$10,$11,$12)`, versionID, datasetID, user, asOf, start.Format(time.DateOnly), end.Format(time.DateOnly), seed, len(articles), len(eligible), strata, selectedMeta, excluded)
		if err != nil {
			return nil, err
		}
		if err = audit(ctx, tx, user, "rolling_dataset_draft_created", Document{"dataset_version_id": versionID, "period_start": start.Format(time.DateOnly), "period_end": end.Format(time.DateOnly), "seed": seed, "population_count": len(eligible), "selected_count": len(selected), "excluded_count": len(excluded)}); err != nil {
			return nil, err
		}
		version["item_count"] = len(selected)
		version["rolling_metadata"] = Document{"period_start": start.Format(time.DateOnly), "period_end": end.Format(time.DateOnly), "seed": seed, "observed_count": len(articles), "population_count": len(eligible), "target_count": 40, "selected_count": len(selected), "shortfall": 40 - len(selected), "strata": strata, "excluded": excluded}
		return version, nil
	})
}

func (s Store) RollingVersions(ctx context.Context, user, dataset string) ([]Document, error) {
	return documents(ctx, s.DB, `SELECT to_jsonb(r)-'user_id' FROM eval_rolling_versions r
		JOIN eval_dataset_versions v ON v.id=r.dataset_version_id JOIN eval_datasets d ON d.id=v.dataset_id
		WHERE r.user_id=$1 AND ($2='' OR d.id=NULLIF($2,'')::uuid) ORDER BY r.created_at DESC LIMIT 100`, user, dataset)
}
