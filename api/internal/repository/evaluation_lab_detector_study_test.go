package repository

import (
	"reflect"
	"testing"
	"time"
)

func TestDetectorStudyUsesOneHistoryAndQuietEpisodes(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, evaluationReportingZone)
	var days []evaluationReplayDay
	for i := 0; i < 21; i++ {
		d := start.AddDate(0, 0, i)
		pass := 80.0
		if i == 14 || i == 15 || i >= 18 {
			pass = 40
		}
		days = append(days, evaluationReplayDay{Day: d, Available: d.Add(27 * time.Hour), Data: []evaluationReplayDatum{{Kind: "facts", Provider: "d1", Model: "synthetic", Fingerprint: "verified", Metric: "pass_rate", Numerator: pass, Denominator: 100}}})
	}
	incident := start.AddDate(0, 0, 18).Add(10 * time.Hour)
	o := EvaluationReplayOptions{Minimum: 100, Rules: defaultProductionDetectorRules, Study: true, IncidentAt: &incident, QuietWindows: []EvaluationQuietWindow{{Start: start.AddDate(0, 0, 14).Format(time.DateOnly), End: start.AddDate(0, 0, 17).Format(time.DateOnly), Evidence: "synthetic fixture"}}}
	rows := replayDetectorStudy(days, start.AddDate(0, 0, 13), start.AddDate(0, 0, 14), o)
	if len(rows) < 12 || !reflect.DeepEqual(rows, replayDetectorStudy(days, start.AddDate(0, 0, 13), start.AddDate(0, 0, 14), o)) {
		t.Fatalf("inconsistent study: %d rows", len(rows))
	}
	for _, r := range rows {
		if r.Mode == "fixed" {
			if r.QuietFalseAlerts == nil || *r.QuietFalseAlerts != 1 || r.QuietEvaluableDays != 4 || r.QuietAlertDays == nil || *r.QuietAlertDays != 4 || r.DetectionStatus != "detected" || r.DetectionDelayHours == nil || *r.DetectionDelayHours != 17 || r.ActualAlertAt != nil {
				t.Fatalf("fixed: %+v", r)
			}
		}
	}
	o.QuietWindows = nil
	rows = replayDetectorStudy(days, start.AddDate(0, 0, 13), start.AddDate(0, 0, 14), o)
	for _, r := range rows {
		if r.QuietFalseAlerts != nil || r.QuietAlertsPer30 != nil || r.QuietStatus != "unavailable" || r.QuietReason != "quiet_windows_missing" {
			t.Fatalf("unlabeled quiet results: %+v", r)
		}
	}
}

func TestStudyUnknownAndValidation(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, evaluationReportingZone)
	var days []evaluationReplayDay
	for i := 0; i < 15; i++ {
		d := start.AddDate(0, 0, i)
		days = append(days, evaluationReplayDay{Day: d, Available: d.Add(27 * time.Hour), Data: []evaluationReplayDatum{{Kind: "facts", Provider: "d1", Model: "synthetic", Fingerprint: "unknown:test", Metric: "pass_rate", Numerator: 80, Denominator: 100, Unknown: true}}})
	}
	o := EvaluationReplayOptions{Minimum: 100, Rules: defaultProductionDetectorRules, Study: true, QuietWindows: []EvaluationQuietWindow{{Start: "2026-01-15", End: "2026-01-15"}}}
	for _, r := range replayDetectorStudy(days, start.AddDate(0, 0, 13), start.AddDate(0, 0, 14), o) {
		if r.QuietEvaluableDays != 0 || r.QuietFalseAlerts != nil || r.EvaluableDays != 0 || r.QuietReason != "no_evaluable_quiet_days" {
			t.Fatalf("unknown treated as evaluable: %+v", r)
		}
	}
	dates := [4]time.Time{start, start.AddDate(0, 0, 13), start.AddDate(0, 0, 14), start.AddDate(0, 0, 20)}
	o.QuietWindows = append(o.QuietWindows, o.QuietWindows[0])
	if validateStudyOptions(o, dates) == nil {
		t.Fatal("overlapping quiet windows accepted")
	}
}

func TestDetectorStudyKeepsGoldenAndProductionSeparate(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, evaluationReportingZone)
	var days []evaluationReplayDay
	for i := 0; i < 12; i++ {
		day := start.AddDate(0, 0, i)
		entry := evaluationReplayDay{Day: day, Available: day.Add(27 * time.Hour)}
		if i < 11 {
			entry.Data = []evaluationReplayDatum{
				{Scope: "golden", Kind: "facts", Provider: "d1", Model: "synthetic", Fingerprint: "verified", Metric: "pass_rate", Numerator: 40, Denominator: 50},
				{Kind: "facts", Provider: "d1", Model: "synthetic", Fingerprint: "verified", Metric: "pass_rate", Numerator: 20, Denominator: 100},
			}
		}
		days = append(days, entry)
	}
	o := EvaluationReplayOptions{Minimum: 100, Rules: defaultProductionDetectorRules, Study: true}
	rows := replayDetectorStudy(days, start.AddDate(0, 0, 9), start.AddDate(0, 0, 10), o)
	scopes := map[string]bool{}
	for _, row := range rows {
		if row.Mode != "rolling" || row.Rolling.Window != 10 {
			continue
		}
		scopes[row.Scope] = true
		want := .2
		if row.Scope == "golden" {
			want = .8
		}
		if row.LatestRolling == nil || row.LatestRolling.Center == nil || *row.LatestRolling.Center != want || row.Exclusions["no_observation"] != 1 {
			t.Fatalf("incorrect series isolation or missing days: %+v", row)
		}
	}
	if !scopes["golden"] || !scopes["production"] {
		t.Fatalf("missing scopes: %v", scopes)
	}
}

func TestHybridDeduplicatesOnlyMatchingDirections(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, evaluationReportingZone)
	var days []evaluationReplayDay
	for i := 0; i < 12; i++ {
		day := start.AddDate(0, 0, i)
		pass := 50.0
		if i == 10 {
			pass = 20
		} else if i == 11 {
			pass = 80
		}
		days = append(days, evaluationReplayDay{Day: day, Available: day.Add(27 * time.Hour), Data: []evaluationReplayDatum{{Kind: "facts", Provider: "d1", Model: "synthetic", Fingerprint: "verified", Metric: "pass_rate", Numerator: pass, Denominator: 100}}})
	}
	o := EvaluationReplayOptions{Minimum: 100, Rules: defaultProductionDetectorRules, Study: true, QuietWindows: []EvaluationQuietWindow{{Start: "2026-01-11", End: "2026-01-12"}}}
	rows := replayDetectorStudy(days, start.AddDate(0, 0, 9), start.AddDate(0, 0, 10), o)
	for _, row := range rows {
		if row.Mode == "hybrid" && (row.QuietFalseAlerts == nil || *row.QuietFalseAlerts != 2 || row.QuietAlertDays == nil || *row.QuietAlertDays != 2) {
			t.Fatalf("hybrid counts: %+v", row)
		}
	}
}

func TestDetectorStudyRecoversAfterRollingHistoryExpires(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, evaluationReportingZone)
	var days []evaluationReplayDay
	for i := 0; i < 53; i++ {
		day := start.AddDate(0, 0, i)
		pass := 80.0
		if i >= 10 && i < 41 {
			pass = 40
		}
		days = append(days, evaluationReplayDay{Day: day, Available: day.Add(27 * time.Hour), Data: []evaluationReplayDatum{{Kind: "facts", Provider: "d1", Model: "synthetic", Fingerprint: "verified", Metric: "pass_rate", Numerator: pass, Denominator: 100}}})
	}
	o := EvaluationReplayOptions{Minimum: 100, Rules: defaultProductionDetectorRules, Study: true}
	rows := replayDetectorStudy(days, start.AddDate(0, 0, 9), start.AddDate(0, 0, 10), o)
	for _, row := range rows {
		if row.Mode == "fixed" {
			continue
		}
		if row.RecoveryDay != start.AddDate(0, 0, 42).Format(time.DateOnly) || row.LatestRolling == nil || row.LatestRolling.Frozen || row.LatestRolling.Status != "in_band" || row.LatestRolling.Center == nil || *row.LatestRolling.Center != .8 || row.UnavailableDays == 0 {
			t.Fatalf("expired rolling history did not recover: %+v", row)
		}
	}
}

func TestProductionRollingShadowEvidenceAndRevision(t *testing.T) {
	ctx, repo, user, _ := evaluationV3TestRepo(t)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, evaluationReportingZone)
	for i := 0; i < 11; i++ {
		d := start.AddDate(0, 0, i)
		p := 80
		if i == 10 {
			p = 30
		}
		if _, err := repo.db.Exec(ctx, `INSERT INTO eval_daily_signals(user_id,signal_source,local_date,evaluation_type,provider,model_id,comparison_fingerprint,config_unknown,valid_count,pass_count,pass_rate,sample_count,aggregated_at) VALUES($1,'production',$2::date,'facts','d1','fixture','verified',false,100,$3::int,$3::int::float8/100,100,$4)`, user, d.Format(time.DateOnly), p, d.Add(27*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	day := start.AddDate(0, 0, 10)
	cutoff := day.Add(27 * time.Hour)
	tx, err := repo.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err = recordProductionRollingShadow(ctx, tx, user, day.Format(time.DateOnly), cutoff); err != nil {
		t.Fatal(err)
	}
	var status, fixed, hybrid string
	var rev, alerts int
	if err = tx.QueryRow(ctx, `SELECT sh.evidence->'rolling_baseline'->>'status',sh.evidence->>'fixed_status',sh.evidence->>'hybrid_status',s.revision FROM eval_daily_signals s JOIN eval_production_rolling_shadow sh ON sh.signal_day_id=s.id AND sh.revision=s.revision WHERE s.user_id=$1 AND s.local_date=$2::date`, user, day.Format(time.DateOnly)).Scan(&status, &fixed, &hybrid, &rev); err != nil {
		t.Fatal(err)
	}
	if status != "candidate" || fixed != "baseline_missing" || hybrid != "not_ready" || rev != 1 {
		t.Fatalf("status: %s %s %s rev=%d", status, fixed, hybrid, rev)
	}
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM eval_change_points WHERE user_id=$1`, user).Scan(&alerts); err != nil || alerts != 0 {
		t.Fatalf("shadow emitted alert: %d %v", alerts, err)
	}
	if _, err = rollingShadowReadiness(ctx, tx, user, EvalLabAuditWindow{From: start, Until: day, AsOf: cutoff}); err != nil {
		t.Fatal(err)
	}
	if _, err = loadGoldenReplayDay(ctx, tx, user, day.Format(time.DateOnly), cutoff); err != nil {
		t.Fatal(err)
	}
}
