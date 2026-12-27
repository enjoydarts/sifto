package repository

import (
	"context"
	"crypto/sha256"
	"fmt"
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
	// Keep all scalars, including whitespace and supplementary-plane characters.
	long := strings.Repeat("あ😀 ", 1700) + "\n末尾"
	exec("UPDATE item_summaries SET summary=$2 WHERE item_id=$1", newest, long)
	pages, err := repo.LatestNews(ctx, owner, now, true)
	if err != nil || len(pages) != 3 || pages[0].ID != newest || pages[0].SummaryPart == nil || *pages[0].SummaryPart != 0 || *pages[0].SummaryParts != 3 {
		t.Fatalf("paged list failed: %v", err)
	}
	sum := sha256.Sum256([]byte(long))
	revision := fmt.Sprintf("%x", sum)
	if pages[0].SummaryRevision != revision || len([]rune(pages[0].Summary)) != 2048 {
		t.Fatal("bad first page or revision")
	}
	joined := pages[0].Summary
	for part := 1; part < 3; part++ {
		rows, err := repo.NewsPart(ctx, owner, now, newest, part, revision)
		if err != nil || len(rows) != 1 || *rows[0].SummaryPart != part || *rows[0].SummaryParts != 3 {
			t.Fatalf("part %d: %v", part, err)
		}
		joined += rows[0].Summary
	}
	if joined != long {
		t.Fatal("reassembled summary differs")
	}
	for _, bad := range []struct {
		user, id, rev string
		part          int
		at            time.Time
	}{
		{other, newest, revision, 0, now}, {owner, newest, strings.Repeat("0", 64), 0, now},
		{owner, newest, revision, 3, now}, {owner, newest, revision, 0, now.Add(25 * time.Hour)},
	} {
		rows, err := repo.NewsPart(ctx, bad.user, bad.at, bad.id, bad.part, bad.rev)
		if err != nil || len(rows) != 0 {
			t.Fatal("invalid part accessible", err)
		}
	}
	for _, part := range []int{-1, 1048576} {
		rows, err := repo.NewsPart(ctx, owner, now, newest, part, revision)
		if err != nil || len(rows) != 0 {
			t.Fatal("invalid offset accepted", err)
		}
	}
	// A matching article remains retrievable even after it falls outside the top ten.
	for i := 0; i < 10; i++ {
		add(source, &articleTime, now.Add(-time.Second), false)
	}
	rows, err := repo.NewsPart(ctx, owner, now, newest, 2, revision)
	if err != nil || len(rows) != 1 {
		t.Fatal("older eligible item not accessible", err)
	}
	exec("UPDATE item_summaries SET summary=$2 WHERE item_id=$1", newest, long+"変更")
	rows, err = repo.NewsPart(ctx, owner, now, newest, 1, revision)
	if err != nil || len(rows) != 0 {
		t.Fatal("old revision accessible", err)
	}
	legacy, err := repo.LatestNews(ctx, owner, now, false)
	if err != nil || len(legacy) != 10 || legacy[0].SummaryPart != nil || legacy[0].SummaryRevision != "" {
		t.Fatal("legacy response changed", err)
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
