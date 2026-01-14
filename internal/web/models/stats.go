package models

// DashboardStats represents dashboard statistics
type DashboardStats struct {
	Playbooks  int
	Hosts      int
	Executions int
	Jobs       int
	Health     string
}
