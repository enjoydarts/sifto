package repository

import (
	"context"
	"crypto/sha256"
	"github.com/google/uuid"
	"testing"
	"time"
)

func TestPixovueNewsRepoOwnerScopeAndAge(t *testing.T) {
	ctx := context.Background()
	db, err := NewPool(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	owner, other := uuid.NewString(), uuid.NewString()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO users(id,email) VALUES($1,$2),($3,$4)", owner, owner+"@fixture.test", other, other+"@fixture.test")
	defer func() { _, _ = db.Exec(ctx, "DELETE FROM users WHERE id IN ($1,$2)", owner, other) }()
	source, otherSource := uuid.NewString(), uuid.NewString()
	exec("INSERT INTO sources(id,user_id,url,type,title) VALUES($1,$2,$3,'rss','Publisher'),($4,$5,$6,'rss','Other')", source, owner, "https://fixture.test/"+source, otherSource, other, "https://fixture.test/"+otherSource)
	now := time.Now().UTC()
	add := func(source string, at time.Time, deleted bool) string {
		id := uuid.NewString()
		exec("INSERT INTO items(id,source_id,url,title,status,published_at,deleted_at) VALUES($1,$2,$3,'Headline','summarized',$4,CASE WHEN $5 THEN NOW() ELSE NULL END)", id, source, "https://fixture.test/"+id, at, deleted)
		exec("INSERT INTO item_summaries(item_id,summary) VALUES($1,'Summary')", id)
		return id
	}
	expected := add(source, now.Add(-time.Hour), false)
	add(source, now.Add(-25*time.Hour), false)
	add(source, now.Add(-2*time.Hour), true)
	add(otherSource, now.Add(-time.Minute), false)
	repo := NewPixovueNewsRepo(db)
	items, err := repo.LatestNews(ctx, owner, now)
	if err != nil || len(items) != 1 || items[0].ID != expected || items[0].Publisher != "Publisher" {
		t.Fatalf("unexpected scoped result: %d, %v", len(items), err)
	}
	newsHash := sha256.Sum256([]byte("synthetic-news-" + owner))
	costHash := sha256.Sum256([]byte("synthetic-cost-" + owner))
	if _, err = repo.ReplaceToken(ctx, owner, newsHash[:], "test"); err != nil {
		t.Fatal(err)
	}
	if _, err = NewPixovueIntegrationRepo(db).ReplaceToken(ctx, owner, costHash[:], "test"); err != nil {
		t.Fatal(err)
	}
	if actual, err := repo.UserIDForTokenHash(ctx, newsHash[:]); err != nil || actual != owner {
		t.Fatal("news credential not bound to owner")
	}
	if _, err := repo.UserIDForTokenHash(ctx, costHash[:]); err == nil {
		t.Fatal("cost credential authorized for news")
	}
	if err := repo.RevokeToken(ctx, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.UserIDForTokenHash(ctx, newsHash[:]); err == nil {
		t.Fatal("revoked news credential authorized")
	}
	if actual, err := NewPixovueIntegrationRepo(db).UserIDForTokenHash(ctx, costHash[:]); err != nil || actual != owner {
		t.Fatal("existing cost credential changed")
	}
}
