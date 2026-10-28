package models

import "time"

// UserInfo represents a user record from the database with full metadata.
type UserInfo struct {
	ID        int64      `json:"id"`
	Username  string     `json:"username"`
	Role      string     `json:"role"`
	CreatedAt time.Time  `json:"created_at"`
	LastLogin *time.Time `json:"last_login,omitempty"`
}

// User represents a system user used during authentication.
type User struct {
	ID           int64
	Username     string
	PasswordHash string
	Role         string
}
