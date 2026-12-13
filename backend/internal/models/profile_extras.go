package models

// ProfilePhoto is messenger-specific and must never be returned by public APIs.
type ProfilePhoto struct {
	Order int64  `json:"order,omitempty"`
	Token string `json:"token,omitempty"`
	URL   string `json:"url,omitempty"`
}

func (u *User) ProfilePhotos() []ProfilePhoto {
	if len(u.Photos) > 0 {
		return append([]ProfilePhoto(nil), u.Photos...)
	}
	if u.TelegramPhotoID != "" {
		return []ProfilePhoto{{Token: u.TelegramPhotoID}}
	}
	if u.MaxPhotoToken != "" {
		return []ProfilePhoto{{Token: u.MaxPhotoToken}}
	}
	if u.PhotoURL != "" {
		return []ProfilePhoto{{URL: u.PhotoURL}}
	}
	return nil
}

// RegistrationCounter contains aggregates only, with no profile or contact data.
type RegistrationCounter struct {
	Channel string `gorm:"primaryKey;size:16"`
	Stage   string `gorm:"primaryKey;size:32"`
	Count   int64  `gorm:"not null;default:0"`
}
