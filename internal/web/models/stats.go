package models

// DashboardStats represents dashboard statistics
type DashboardStats struct {
	Playbooks  int    `json:"playbooks"`
	Hosts      int    `json:"hosts"`
	Executions int    `json:"executions"`
	Jobs       int    `json:"jobs"`
	Health     string `json:"health"`
}
