package crud

import (
	"context"
	"gorm.io/gorm"
	"studak/internal/models"
)

const universityCatalogKey = "studak:university_catalog"

type universityCatalog struct{ Entries []catalogUniversity }
type catalogUniversity struct {
	University  models.University
	Short, Full string
}

// EnableUniversityCatalog loads and normalizes the small reference catalog once.
func EnableUniversityCatalog(ctx context.Context, db *gorm.DB) (*gorm.DB, error) {
	var universities []models.University
	if err := db.WithContext(ctx).Order("name").Find(&universities).Error; err != nil {
		return nil, err
	}
	catalog := &universityCatalog{}
	for _, u := range universities {
		catalog.Entries = append(catalog.Entries, catalogUniversity{u, normalizeUniversityName(u.ShortName), normalizeUniversityName(u.Name)})
	}
	return db.Set(universityCatalogKey, catalog).Session(&gorm.Session{}), nil
}
func universityEntries(db *gorm.DB, empty bool) ([]catalogUniversity, error) {
	if value, ok := db.Get(universityCatalogKey); ok {
		entries := value.(*universityCatalog).Entries
		if empty {
			entries = entries[:min(len(entries), universitySearchLimit)]
		}
		return entries, nil
	}
	var universities []models.University
	query := db.Order("name")
	if empty {
		query = query.Limit(universitySearchLimit)
	}
	if err := query.Find(&universities).Error; err != nil {
		return nil, err
	}
	entries := make([]catalogUniversity, 0, len(universities))
	for _, u := range universities {
		entries = append(entries, catalogUniversity{u, normalizeUniversityName(u.ShortName), normalizeUniversityName(u.Name)})
	}
	return entries, nil
}
