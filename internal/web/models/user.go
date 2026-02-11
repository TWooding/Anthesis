package models

// User represents a system user used during authentication.
type User struct {
	ID           int64
	Username     string
	PasswordHash string
	Role         string
}
