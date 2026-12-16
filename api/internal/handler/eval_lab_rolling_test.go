package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/enjoydarts/sifto/api/internal/evaluationlab"
	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/model"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestEvalLabRollingVersionsFilterByDataset(t *testing.T) {
	dsn := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	userID, legacyID, datasetID, versionID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,email) VALUES($1,$2)`, userID, userID+"@eval-lab.example.test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID); err != nil {
			t.Error(err)
		}
	})
	if _, err := pool.Exec(ctx, `
		WITH datasets AS (
			INSERT INTO eval_datasets(id,user_id,name,evaluation_type) VALUES
				($1,$3,'Legacy dataset','faithfulness'),($2,$3,'Rolling dataset','faithfulness') RETURNING id
		), versions AS (
			INSERT INTO eval_dataset_versions(id,dataset_id,version)
			SELECT $4,id,1 FROM datasets WHERE id=$2 RETURNING id,dataset_id
		)
		INSERT INTO eval_rolling_versions(dataset_version_id,dataset_id,user_id,month_key,period_start,period_end,seed,observed_count,population_count,target_count,strata,selected)
		SELECT id,dataset_id,$3,'2026-11-01','2026-10-02','2026-10-31','test-seed',1,1,1,'[]','[]' FROM versions`,
		legacyID, datasetID, userID, versionID); err != nil {
		t.Fatal(err)
	}

	const email = "rolling-admin@example.test"
	router := chi.NewRouter()
	users := &fakeAdminUserStore{user: &model.User{Email: email}}
	RegisterEvalLabRoutes(router, evaluationlab.Store{DB: pool}, nil, users, service.NewPromptAdminAuthService([]string{email}))
	for _, test := range []struct {
		name, query string
		wantStatus  int
		wantCount   int
	}{
		{"legacy dataset", "?dataset_id=" + legacyID, http.StatusOK, 0},
		{"rolling dataset", "?dataset_id=" + datasetID, http.StatusOK, 1},
		{"all datasets", "", http.StatusOK, 1},
		{"invalid dataset ID", "?dataset_id=invalid", http.StatusBadRequest, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/admin/eval-lab/rolling-versions"+test.query, nil)
			request = request.WithContext(context.WithValue(request.Context(), middleware.UserIDKey, userID))
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != test.wantStatus {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if test.wantStatus != http.StatusOK {
				return
			}
			var rows []evaluationlab.Document
			if err := json.Unmarshal(response.Body.Bytes(), &rows); err != nil || rows == nil || len(rows) != test.wantCount {
				t.Fatalf("unexpected rolling versions: %s (decode error: %v)", response.Body.String(), err)
			}
			if len(rows) != 0 && rows[0]["dataset_version_id"] != versionID {
				t.Fatalf("unexpected rolling version: %v", rows[0])
			}
		})
	}
}
