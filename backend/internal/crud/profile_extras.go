package crud

import (
	"net/url"
	"studak/internal/models"
)

const MaxProfilePhotos = 5

var InterestLabels = map[string]string{"music": "Музыка", "games": "Игры", "sport": "Спорт", "walks": "Прогулки", "books": "Книги", "movies": "Кино", "travel": "Путешествия", "art": "Творчество", "tech": "Технологии", "cooking": "Готовка"}
var InterestOrder = []string{"music", "games", "sport", "walks", "books", "movies", "travel", "art", "tech", "cooking"}
var GoalLabels = map[string]string{"relationship": "Отношения", "friendship": "Дружба", "chat": "Общение"}

func prepareProfileExtras(u *models.User) error {
	if len(u.Interests) > 5 {
		return invalid("choose at most five interests")
	}
	unique := map[string]bool{}
	for _, tag := range u.Interests {
		if InterestLabels[tag] == "" || unique[tag] {
			return invalid("invalid or duplicate interest")
		}
		unique[tag] = true
	}
	if u.Interests == nil {
		u.Interests = []string{}
	}
	if u.Goal != "" && GoalLabels[u.Goal] == "" {
		return invalid("invalid dating goal")
	}
	if len(u.Photos) > MaxProfilePhotos {
		return invalid("at most five photos are allowed")
	}
	seen := map[string]bool{}
	for _, p := range u.Photos {
		if (p.Token == "") == (p.URL == "") || len(p.Token) > 4096 {
			return invalid("invalid photo source")
		}
		if p.URL != "" {
			uri, err := url.ParseRequestURI(p.URL)
			if err != nil || uri.Host == "" || (uri.Scheme != "https" && uri.Scheme != "http") || len(p.URL) > 512 {
				return invalid("invalid photo URL")
			}
		}
		key := p.Token + "\x00" + p.URL
		if seen[key] {
			return invalid("duplicate photo")
		}
		seen[key] = true
	}
	if u.Photos == nil {
		u.Photos = []models.ProfilePhoto{}
	}
	if len(u.Photos) > 0 {
		first := u.Photos[0]
		u.PhotoURL = first.URL
		u.TelegramPhotoID = ""
		u.MaxPhotoToken = ""
		if first.Token != "" {
			switch u.Platform() {
			case "telegram":
				u.TelegramPhotoID = first.Token
			case "max":
				u.MaxPhotoToken = first.Token
			default:
				return invalid("photo token requires a messenger profile")
			}
		}
	}
	// Existing single-photo profiles remain valid until their gallery is edited.
	return nil
}
