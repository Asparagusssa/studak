package crud

import (
	"context"
	"gorm.io/gorm"
	"studak/internal/models"
	"sync/atomic"
	"testing"
	"time"
)

func TestCachedUniversitySearchDoesNotQueryDatabase(t *testing.T) {
	now := time.Now()
	db := feedDB(t, &now)
	for _, uni := range []models.University{{Name: "Удмуртский государственный университет", ShortName: "УдГУ"}, {Name: "Ижевский промышленно-экономический колледж", ShortName: "ИПЭК"}} {
		if err := db.Create(&uni).Error; err != nil {
			t.Fatal(err)
		}
	}
	cached, err := EnableUniversityCatalog(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	var queries atomic.Int64
	if err := db.Callback().Query().Before("gorm:query").Register("test:catalog_queries", func(*gorm.DB) { queries.Add(1) }); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"удгц", "ипек", "УдГУ", ""} {
		result, err := SearchUniversities(cached.WithContext(context.Background()), input)
		if err != nil || len(result) == 0 {
			t.Fatalf("search %q: %v", input, err)
		}
		result[0].Name = "changed by caller"
	}
	if queries.Load() != 0 {
		t.Fatalf("cached catalog executed %d queries", queries.Load())
	}
	result, err := SearchUniversities(cached, "удгу")
	if err != nil || result[0].Name == "changed by caller" {
		t.Fatal("caller mutated catalog")
	}
}
func TestEmptyFeedStatusUsesCurrentFiltersAndSkipExpiry(t *testing.T) {
	now := time.Now()
	db := feedDB(t, &now)
	me := feedUser(t, db, "Борис", "male", "female", 21)
	peer := feedUser(t, db, "Анна", "female", "male", 20)
	if _, err := ReactOnce(db, me.ID, peer.ID, false, false); err != nil {
		t.Fatal(err)
	}
	status, err := GetFeedStatus(db, me.ID)
	if err != nil || status.Matching != 1 || status.NextSkipEnds == nil || !status.NextSkipEnds.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("wrong skip status: %+v / %v", status, err)
	}
	gender := "male"
	if _, err := UpdateUser(db, me.ID, UpdateUserInput{SearchGender: &gender}); err != nil {
		t.Fatal(err)
	}
	status, err = GetFeedStatus(db, me.ID)
	if err != nil || status.Matching != 0 || status.NextSkipEnds != nil {
		t.Fatalf("status ignored filters: %+v / %v", status, err)
	}
}
