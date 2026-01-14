package models

// User represents a system user
type User struct {
	Username string
	Password string // In production, this should be hashed
	Role     string
}
