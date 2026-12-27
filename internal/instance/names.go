// Package instance defines the Windows names shared by the client, helper
// and service. Only a local build can select the development namespace.
package instance

const (
	ReleaseName    = "Tungsten"
	ServiceExe     = "TungstenService.exe"
	ClientClass    = ID + ".Client"
	InstallerMutex = `Global\` + ID + "Installer"
	ServiceName    = ID + "Service"
	ServiceDir     = Name + " Service"
	Pipe           = `\\.\pipe\` + ID + ".v2"
)
