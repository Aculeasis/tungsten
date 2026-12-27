//go:build !tungstendev

package instance

const (
	Dev  = false
	Name = ReleaseName
	ID   = ReleaseName
)
