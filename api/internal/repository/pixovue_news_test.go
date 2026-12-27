package repository

import (
	"context"
	"crypto/sha256"
	"github.com/google/uuid"
	"strings"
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
	now := time.Now().UTC().Truncate(time.Microsecond)
	add := func(source string, publishedAt *time.Time, ingestedAt time.Time, deleted bool) string {
		id := uuid.NewString()
		exec("INSERT INTO items(id,source_id,url,title,status,published_at,created_at,deleted_at) VALUES($1,$2,$3,'Headline','summarized',$4,$5,CASE WHEN $6 THEN NOW() ELSE NULL END)", id, source, "https://fixture.test/"+id, publishedAt, ingestedAt, deleted)
		exec("INSERT INTO item_summaries(item_id,summary) VALUES($1,'Summary')", id)
		return id
	}
	articleTime := now.Add(-72 * time.Hour)
	newest := add(source, &articleTime, now.Add(-time.Minute), false)
	older := add(source, &articleTime, now.Add(-time.Hour), false)
	add(source, &articleTime, now.Add(-25*time.Hour), false)
	add(source, &articleTime, now.Add(-2*time.Hour), true)
	add(otherSource, &articleTime, now.Add(-time.Minute), false)
	noArticleDate := add(source, nil, now.Add(-2*time.Minute), false)
	repo := NewPixovueNewsRepo(db)
	items, err := repo.LatestNews(ctx, owner, now, false)
	if err != nil || len(items) != 3 || items[0].ID != newest || items[1].ID != noArticleDate || items[2].ID != older || items[0].Publisher != "Publisher" {
		t.Fatalf("unexpected scoped result: %d, %v", len(items), err)
	}
	if items[0].PublishedAt == nil || !items[0].PublishedAt.Equal(articleTime) || !items[0].IngestedAt.Equal(now.Add(-time.Minute)) || items[1].PublishedAt != nil {
		t.Fatalf("published and intake timestamps were not preserved: %#v", items)
	}
	// The opt-in mode returns all of a bounded summary, never a prefix.
	long := strings.Repeat("あ", 4096)
	exec("UPDATE item_summaries SET summary=$2 WHERE item_id=$1", newest, long)
	tooLong := add(source, &articleTime, now.Add(-30*time.Second), false)
	exec("UPDATE item_summaries SET summary=$2 WHERE item_id=$1", tooLong, long+"終")
	full, err := repo.LatestNews(ctx, owner, now, true)
	if err != nil || len(full) != 3 || full[0].ID != newest || full[0].Summary != long || !full[0].SummaryComplete {
		t.Fatalf("unexpected full summary result: count=%d err=%v", len(full), err)
	}
	legacy, err := repo.LatestNews(ctx, owner, now, false)
	if err != nil || len(legacy) != 4 || legacy[0].ID != tooLong || len([]rune(legacy[0].Summary)) != 512 || legacy[0].SummaryComplete {
		t.Fatalf("unexpected legacy summary result: count=%d err=%v", len(legacy), err)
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
